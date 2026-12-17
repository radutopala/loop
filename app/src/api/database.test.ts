import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { exportDbCsv, fetchDbRows, fetchDbSchema, runDbQuery } from "./database";

const API = "http://localhost:8222";
const BASE = `${API}/api/channels/ch1/db`;

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.stubGlobal("window", { location: { hash: "" } });
  vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {} });
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function respond(body: string | null, init: ResponseInit = {}) {
  fetchMock.mockImplementation(() => Promise.resolve(new Response(body, init)));
}

function sent(): { url: string; method?: string; body?: unknown } {
  const [url, init] = fetchMock.mock.calls[0]!;
  return { url: String(url), method: (init as RequestInit | undefined)?.method, body: (init as RequestInit | undefined)?.body };
}

describe("fetchDbSchema", () => {
  it("reads the schema of a file under the first root", async () => {
    respond(JSON.stringify({ objects: [] }));
    await expect(fetchDbSchema("ch1", { root: 0, path: "a b.db" })).resolves.toEqual({ objects: [] });
    expect(sent().url).toBe(`${BASE}/schema?path=a+b.db`);
  });

  it("names another root", async () => {
    respond(JSON.stringify({ objects: [] }));
    await fetchDbSchema("ch1", { root: 2, path: "x.db" });
    expect(sent().url).toBe(`${BASE}/schema?path=x.db&root=2`);
  });

  it("throws the daemon's message", async () => {
    respond("database not found\n", { status: 404 });
    await expect(fetchDbSchema("ch1", { root: 0, path: "x.db" })).rejects.toThrow("database not found");
  });

  it("throws the status text when the daemon says nothing", async () => {
    respond("", { status: 500, statusText: "Bad" });
    await expect(fetchDbSchema("ch1", { root: 0, path: "x.db" })).rejects.toThrow("Bad");
  });
});

describe("fetchDbRows", () => {
  it("sends only the table by default", async () => {
    respond(JSON.stringify({ rows: [] }));
    await fetchDbRows("ch1", { root: 0, path: "x.db" }, { table: "t" });
    expect(sent().url).toBe(`${BASE}/rows?path=x.db&table=t`);
  });

  it("sends the filter, order, page and limit", async () => {
    respond(JSON.stringify({ rows: [] }));
    await fetchDbRows("ch1", { root: 0, path: "x.db" }, { table: "t", where: "id > 1", order: "id", desc: true, offset: 500, limit: 10 });
    expect(sent().url).toBe(`${BASE}/rows?path=x.db&table=t&where=id+%3E+1&order=id&dir=desc&offset=500&limit=10`);
  });
});

describe("runDbQuery", () => {
  it("posts the statement and limit", async () => {
    respond(JSON.stringify({ rows: [[1]] }));
    await expect(runDbQuery("ch1", { root: 0, path: "x.db" }, "SELECT 1", 5)).resolves.toEqual({ rows: [[1]] });
    expect(sent()).toEqual({ url: `${BASE}/query?path=x.db`, method: "POST", body: JSON.stringify({ sql: "SELECT 1", limit: 5 }) });
  });
});

describe("exportDbCsv", () => {
  it("returns the CSV", async () => {
    respond("a\n1\n");
    const blob = await exportDbCsv("ch1", { root: 0, path: "x.db" }, { table: "t" });
    expect(await blob.text()).toBe("a\n1\n");
    expect(sent().body).toBe(JSON.stringify({ table: "t" }));
  });

  it("throws the daemon's message", async () => {
    respond("the Database panel only reads", { status: 400 });
    await expect(exportDbCsv("ch1", { root: 0, path: "x.db" }, { sql: "DELETE FROM t" })).rejects.toThrow("only reads");
  });
});

describe("aborting", () => {
  it("hands each call's signal to the request", async () => {
    respond(JSON.stringify({ objects: [], rows: [] }));
    const target = { root: 0, path: "x.db" };
    const signal = new AbortController().signal;
    await fetchDbSchema("ch1", target, signal);
    await fetchDbRows("ch1", target, { table: "t" }, signal);
    await runDbQuery("ch1", target, "SELECT 1", 5, signal);
    await exportDbCsv("ch1", target, { table: "t" }, signal);
    expect(fetchMock.mock.calls.map(([, init]) => (init as RequestInit).signal)).toEqual([signal, signal, signal, signal]);
  });
});
