// @vitest-environment jsdom
import { EditorView } from "@codemirror/view";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { asWebSocket, FakeSocket } from "../test/lsp-fake-socket";
import { installRangeRects } from "../test/panels-browser-memory-codemirror";
import { LspConnection } from "./connection";
import { definitionNote, goToDefinition, NOTE_MS } from "./definition";

const URI = "file:///p/a.go";

describe("goToDefinition", () => {
  let removeRects: () => void;
  beforeAll(() => {
    removeRects = installRangeRects();
  });
  afterAll(() => removeRects());

  let socket: FakeSocket;
  let conn: LspConnection;
  let view: EditorView;

  beforeEach(() => {
    vi.useFakeTimers();
    conn = new LspConnection({
      channelId: "ch-1",
      language: "go",
      rootPath: "/p",
      openSocket: () => {
        socket = new FakeSocket();
        return asWebSocket(socket);
      },
      fetchStatus: async () => ({ languages: {}, container_id: "sh-1" }),
    });
    view = new EditorView({ doc: "package a\nfunc f() {}\n", selection: { anchor: 3 }, extensions: [conn.client.plugin(URI, "go"), definitionNote], parent: document.body });
  });

  afterEach(() => {
    view.destroy();
    conn.dispose();
    vi.useRealTimers();
  });

  const settle = async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
  };
  const start = async (capabilities: object = { definitionProvider: true, textDocumentSync: 2 }) => {
    conn.ensure();
    socket.open();
    const init = socket.messages().find((m) => m.method === "initialize")!;
    socket.receive(JSON.stringify({ jsonrpc: "2.0", id: init.id, result: { capabilities } }));
    await settle();
  };
  const go = async () => {
    expect(goToDefinition(view)).toBe(true);
    await settle();
  };
  const asked = () => socket.messages().filter((m) => m.method === "textDocument/definition");
  const reply = async (body: object) => {
    socket.receive(JSON.stringify({ jsonrpc: "2.0", id: asked().at(-1)!.id, ...body }));
    await settle();
  };
  const at = (uri: string, line: number, character: number) => ({ uri, range: { start: { line, character }, end: { line, character } } });
  const note = () => view.dom.querySelector(".cm-lsp-note")?.textContent ?? null;

  it.each([
    ["a location", at(URI, 1, 5)],
    ["the first of several", [at(URI, 1, 5), at(URI, 0, 0)]],
  ])("jumps to %s in the same file", async (_name, result) => {
    await start();
    await go();
    expect(asked()[0]!.params).toEqual({ textDocument: { uri: URI }, position: { line: 0, character: 3 } });
    await reply({ result });
    expect(view.state.selection.main.head).toBe(15);
    expect(note()).toBeNull();
  });

  it("jumps past text typed while the server answers", async () => {
    await start();
    await go();
    view.dispatch({ changes: { from: 0, insert: "// x\n" } });
    await reply({ result: at(URI, 1, 5) });
    expect(view.state.selection.main.head).toBe(20);
  });

  it("jumps in another file's editor, when it can be shown", async () => {
    await start();
    const other = new EditorView({ doc: "x\ny\n" });
    const display = vi.spyOn(conn.client.workspace, "displayFile").mockResolvedValueOnce(other).mockResolvedValueOnce(null);
    await go();
    await reply({ result: at("file:///p/b.go", 1, 0) });
    expect(display).toHaveBeenCalledWith("file:///p/b.go");
    expect(other.state.selection.main.head).toBe(2);
    await go();
    await reply({ result: at("file:///p/c.go", 1, 0) });
    expect(view.state.selection.main.head).toBe(3);
    expect(note()).toBeNull();
    other.destroy();
  });

  it.each([[null], [[]]])("says there's none for %o, for a while", async (result) => {
    await start();
    await go();
    await reply({ result });
    expect(note()).toBe("No definition found");
    vi.advanceTimersByTime(NOTE_MS);
    expect(note()).toBeNull();
  });

  it.each([
    ["the cursor moves", { selection: { anchor: 1 } }],
    ["the text changes", { changes: { from: 0, insert: "x" } }],
  ])("drops the note when %s", async (_name, change) => {
    await start();
    await go();
    await reply({ result: null });
    view.dispatch(change);
    expect(note()).toBeNull();
  });

  it("keeps a newer note when an older one's time is up", async () => {
    await start();
    await go();
    await reply({ result: null });
    vi.advanceTimersByTime(NOTE_MS - 1);
    await go();
    await reply({ result: null });
    vi.advanceTimersByTime(1);
    expect(note()).toBe("No definition found");
  });

  it.each([
    ["the cursor moved", { selection: { anchor: 1 } }],
    ["the text changed", { changes: { from: 5, insert: "x" } }],
  ])("says nothing once %s", async (_name, change) => {
    await start();
    await go();
    view.dispatch(change);
    await reply({ result: null });
    expect(note()).toBeNull();
  });

  it("shows the server's error", async () => {
    await start();
    await go();
    await reply({ error: { code: -32603, message: "boom" } });
    expect(view.dom.textContent).toContain("Find definition failed");
    expect(note()).toBeNull();
  });

  it("does nothing without a server that finds definitions", async () => {
    await start({});
    expect(goToDefinition(view)).toBe(false);
    const plain = new EditorView({ doc: "x" });
    expect(goToDefinition(plain)).toBe(false);
    plain.destroy();
    expect(asked()).toHaveLength(0);
  });
});
