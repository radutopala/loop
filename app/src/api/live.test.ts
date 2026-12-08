import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { fetchLive, fetchSubagent, stopLiveTask, warmLive } from "./live";

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.stubGlobal("window", { location: { hash: "" } });
  vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {} });
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("warmLive", () => {
  it.each([true, false])("reports started=%s", async (started) => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ started })));
    await expect(warmLive("c 1")).resolves.toBe(started);
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/c%201/live");
    expect(fetchMock.mock.calls[0]![1].method).toBe("POST");
  });

  it("throws on an error", async () => {
    fetchMock.mockResolvedValue(new Response("boom", { status: 500, statusText: "Internal Server Error" }));
    await expect(warmLive("c1")).rejects.toThrow("Internal Server Error");
  });
});

describe("stopLiveTask", () => {
  it("posts to the task's stop route", async () => {
    fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
    await stopLiveTask("c 1", "b/1");
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/c%201/live/tasks/b%2F1/stop");
    expect(fetchMock.mock.calls[0]![1].method).toBe("POST");
  });

  it("throws on an error", async () => {
    fetchMock.mockResolvedValue(new Response("gone", { status: 404, statusText: "Not Found" }));
    await expect(stopLiveTask("c1", "b1")).rejects.toThrow("Not Found");
  });
});

describe("fetchLive", () => {
  it("returns the live session", async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ running: true, busy: false })));
    await expect(fetchLive("c 1")).resolves.toEqual({ running: true, busy: false });
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/c%201/live");
  });

  it("throws on an error", async () => {
    fetchMock.mockResolvedValue(new Response("", { status: 500, statusText: "Internal Server Error" }));
    await expect(fetchLive("c1")).rejects.toThrow("Failed to fetch the live session: Internal Server Error");
  });
});

describe("fetchSubagent", () => {
  it("reads the subagent's transcript", async () => {
    const body = { session_id: "s/1", description: "Review", finished: false, items: [] };
    fetchMock.mockResolvedValue(new Response(JSON.stringify(body)));
    await expect(fetchSubagent("c 1", "a1", "s/1")).resolves.toEqual(body);
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/c%201/live/tasks/a1/transcript?session=s%2F1");
  });

  it("leaves the session to the daemon when it's not known", async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ session_id: "s1", finished: true, items: [] })));
    await fetchSubagent("c1", "a1");
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/c1/live/tasks/a1/transcript");
  });

  it.each([
    [404, "Not Found", "it hasn't written one yet"],
    [500, "Internal Server Error", "Internal Server Error"],
  ])("throws on a %i", async (status, statusText, want) => {
    fetchMock.mockResolvedValue(new Response("", { status, statusText }));
    await expect(fetchSubagent("c1", "a1", "s1")).rejects.toThrow(`Failed to read the subagent's transcript: ${want}`);
  });
});
