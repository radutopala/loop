import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HOVER_REREAD_MS, RereadClient } from "./rereadClient";

interface Message {
  id?: number;
  method: string;
  params: unknown;
}

const params = { textDocument: { uri: "file:///proj/a.blood" }, position: { line: 1, character: 2 } };
const LOCATION = { uri: "file:///proj/b.blood" };

describe("RereadClient", () => {
  let now: number;
  let sent: Message[];
  let answers: unknown[];
  let client: RereadClient;

  beforeEach(async () => {
    now = 0;
    sent = [];
    answers = [];
    vi.spyOn(performance, "now").mockImplementation(() => now);
    client = new RereadClient({});
    let receive: (msg: string) => void = () => {};
    client.connect({
      send: (msg) => {
        const m = JSON.parse(msg) as Message;
        if (m.id === undefined) {
          if (m.method !== "initialized") sent.push(m);
          return;
        }
        if (m.method !== "initialize") sent.push(m);
        const result = m.method === "initialize" ? { capabilities: {} } : answers.shift();
        queueMicrotask(() => receive(JSON.stringify({ jsonrpc: "2.0", id: m.id, result })));
      },
      subscribe: (handler) => {
        receive = handler;
      },
      unsubscribe: () => {},
    });
    await client.initializing;
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  const methods = () => sent.map((m) => m.method.replace("textDocument/", ""));

  it("passes an answer on without a re-read", async () => {
    answers = [LOCATION];
    expect(await client.request("textDocument/definition", params)).toEqual(LOCATION);
    expect(methods()).toEqual(["definition"]);
  });

  it.each(["definition", "hover"])("asks for a %s without an answer again once the server re-read the files", async (method) => {
    answers = [null, LOCATION];
    expect(await client.request(`textDocument/${method}`, params)).toEqual(LOCATION);
    expect(methods()).toEqual([method, "didSave", method]);
    expect(sent[1]!.params).toEqual({ textDocument: { uri: "file:///proj/a.blood" } });
    expect(sent[2]!.params).toEqual(params);
  });

  it("has no answer when the server still has none", async () => {
    answers = [null, null];
    expect(await client.request("textDocument/definition", params)).toBeNull();
    expect(methods()).toEqual(["definition", "didSave", "definition"]);
  });

  it("re-reads for hovers only now and then, for definitions each time", async () => {
    answers = Array(8).fill(null);
    await client.request("textDocument/hover", params);
    now = HOVER_REREAD_MS - 1;
    sent = [];
    await client.request("textDocument/hover", params);
    expect(methods()).toEqual(["hover"]);
    now = HOVER_REREAD_MS;
    sent = [];
    await client.request("textDocument/hover", params);
    expect(methods()).toEqual(["hover", "didSave", "hover"]);
    sent = [];
    await client.request("textDocument/definition", params);
    expect(methods()).toEqual(["definition", "didSave", "definition"]);
  });

  it("leaves other requests without an answer alone", async () => {
    answers = [null];
    expect(await client.request("textDocument/references", params)).toBeNull();
    expect(methods()).toEqual(["references"]);
  });
});
