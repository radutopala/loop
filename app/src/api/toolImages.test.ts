import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchToolImage } from "./toolImages";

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

describe("fetchToolImage", () => {
  it("returns the image", async () => {
    fetchMock.mockResolvedValue(new Response("png"));
    await expect((await fetchToolImage("a/b", "x.png")).text()).resolves.toBe("png");
    expect(fetchMock.mock.calls[0]![0]).toBe("http://localhost:8222/api/channels/a%2Fb/tool-images/x.png");
  });

  it("throws the server's error", async () => {
    fetchMock.mockResolvedValue(new Response("image not found", { status: 404 }));
    await expect(fetchToolImage("ch", "x.png")).rejects.toThrow("image not found");
  });
});
