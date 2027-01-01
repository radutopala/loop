// @vitest-environment jsdom
import { forEachDiagnostic } from "@codemirror/lint";
import { EditorView } from "@codemirror/view";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { asWebSocket, FakeSocket } from "../test/lsp-fake-socket";
import { installRangeRects } from "../test/panels-browser-memory-codemirror";
import { LspConnection } from "./connection";
import { isDefinitionClick, lspEditorExtension, PULL_DELAY_MS } from "./editorExtension";

const lsp = vi.hoisted(() => ({
  findReferences: vi.fn(() => true),
  closeReferencePanel: vi.fn(() => true),
}));
const definition = vi.hoisted(() => ({ goToDefinition: vi.fn(() => true) }));
vi.mock("./definition", async (orig) => ({ ...(await orig<object>()), ...definition }));
vi.mock("@codemirror/lsp-client", async (orig) => ({ ...(await orig<object>()), ...lsp }));

const click = (init: MouseEventInit) => new MouseEvent("mousedown", { button: 0, bubbles: true, cancelable: true, ...init });

describe("isDefinitionClick", () => {
  it.each([
    [{ metaKey: true }, true, true],
    [{ ctrlKey: true }, true, false],
    [{ ctrlKey: true }, false, true],
    [{ metaKey: true }, false, false],
    [{ metaKey: true, altKey: true }, true, false],
    [{ metaKey: true, shiftKey: true }, true, false],
    [{ metaKey: true, button: 1 }, true, false],
  ])("%o on mac=%s is %s", (init, mac, want) => {
    expect(isDefinitionClick(click(init), mac)).toBe(want);
  });
});

describe("lspEditorExtension", () => {
  let removeRects: () => void;
  beforeAll(() => {
    removeRects = installRangeRects();
  });
  afterAll(() => removeRects());

  let conn: LspConnection;
  let onJump: ReturnType<typeof vi.fn<() => void>>;
  let view: EditorView;

  beforeEach(() => {
    conn = new LspConnection({ channelId: "ch-1", language: "go", rootPath: "/p", openSocket: () => ({}) as WebSocket });
    vi.spyOn(conn, "ensure").mockImplementation(() => {});
    onJump = vi.fn<() => void>();
    view = new EditorView({ doc: "package a\n", extensions: lspEditorExtension(conn, "file:///p/a.go", "go", onJump, true), parent: document.body });
  });

  afterEach(() => {
    view.destroy();
    vi.clearAllMocks();
  });

  const key = (k: string, init: KeyboardEventInit = {}) => view.contentDOM.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init }));

  it("starts the server and opens the file on it", () => {
    expect(conn.ensure).toHaveBeenCalled();
    expect(conn.client.workspace.getFile("file:///p/a.go")).not.toBeNull();
  });

  it.each([
    ["F12", {}, "goToDefinition"],
    // jsdom isn't a Mac, so Mod is Ctrl.
    ["b", { ctrlKey: true }, "goToDefinition"],
    ["F12", { shiftKey: true }, "findReferences"],
    ["F7", { altKey: true }, "findReferences"],
    ["Escape", {}, "closeReferencePanel"],
  ] as const)("binds %s %o to %s", (k, init, fn) => {
    key(k, init);
    expect({ ...lsp, ...definition }[fn]).toHaveBeenCalledTimes(1);
    expect(onJump).toHaveBeenCalledTimes(fn === "goToDefinition" ? 1 : 0);
  });

  it("jumps from a Cmd-click at the clicked place", () => {
    vi.spyOn(view, "posAtCoords").mockReturnValue(3);
    const e = click({ metaKey: true });
    view.contentDOM.dispatchEvent(e);
    expect(e.defaultPrevented).toBe(true);
    expect(view.state.selection.main.head).toBe(3);
    expect(onJump).toHaveBeenCalled();
    expect(definition.goToDefinition).toHaveBeenCalledWith(view);
  });

  it("leaves other clicks, and clicks off the text, alone", () => {
    const pos = vi.spyOn(view, "posAtCoords").mockReturnValue(null);
    view.contentDOM.dispatchEvent(click({ metaKey: true }));
    view.contentDOM.dispatchEvent(click({}));
    expect(pos).toHaveBeenCalledTimes(1);
    expect(definition.goToDefinition).not.toHaveBeenCalled();
  });

  it("takes the platform from the browser by default", () => {
    expect(lspEditorExtension(conn, "file:///p/b.go", "go", onJump)).toHaveLength(6);
  });
});

describe("pulled diagnostics", () => {
  let socket: FakeSocket;
  let conn: LspConnection;
  let view: EditorView | null;

  beforeEach(() => {
    vi.useFakeTimers();
    conn = new LspConnection({
      channelId: "ch-1",
      language: "typescript",
      rootPath: "/p",
      openSocket: () => {
        socket = new FakeSocket();
        return asWebSocket(socket);
      },
      fetchStatus: async () => ({ languages: {}, container_id: "sh-1" }),
    });
    view = null;
  });

  afterEach(() => {
    view?.destroy();
    conn.dispose();
    vi.useRealTimers();
  });

  const settle = async () => {
    for (let i = 0; i < 10; i++) await Promise.resolve();
  };
  const start = async () => {
    conn.ensure();
    socket.open();
    const init = socket.messages().find((m) => m.method === "initialize")!;
    socket.receive(JSON.stringify({ jsonrpc: "2.0", id: init.id, result: { capabilities: { textDocumentSync: 2 } } }));
    await settle();
  };
  const open = (doc = "let a = 1;\nlet b = 2;\n") => {
    view = new EditorView({ doc, extensions: lspEditorExtension(conn, "file:///p/a.ts", "typescript", () => {}, true), parent: document.body });
    return view;
  };
  const pulls = () => socket.messages().filter((m) => m.method === "textDocument/diagnostic");
  const pull = (i: number) => pulls()[i]!;
  const reply = async (id: number | undefined, result: unknown) => {
    socket.receive(JSON.stringify({ jsonrpc: "2.0", id, result }));
    await settle();
  };
  const shown = (v: EditorView) => {
    const out: Array<[number, number, string, string]> = [];
    forEachDiagnostic(v.state, (d, from, to) => out.push([from, to, d.severity, d.message]));
    return out;
  };
  const range = (line: number, from: number, to: number) => ({ start: { line, character: from }, end: { line, character: to } });

  it("are asked for once the server is ready, and shown", async () => {
    const v = open();
    await start();
    expect(pulls()).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    expect(pulls()).toHaveLength(1);
    expect(pull(0).params).toEqual({ textDocument: { uri: "file:///p/a.ts" } });
    await reply(pull(0).id, {
      kind: "full",
      items: [
        { range: range(0, 4, 5), message: "unused", severity: 2 },
        { range: range(1, 4, 5), message: "no severity" },
        { range: range(1, 8, 9), message: "info", severity: 3 },
        { range: range(1, 0, 3), message: "hint", severity: 4 },
        { range: range(1, 0, 1), message: "odd", severity: 9 },
      ],
    });
    expect(shown(v)).toEqual([
      [4, 5, "warning", "unused"],
      [11, 12, "hint", "odd"],
      [11, 14, "hint", "hint"],
      [15, 16, "error", "no severity"],
      [19, 20, "info", "info"],
    ]);
  });

  it("are asked for at once when the server is already ready, and again after an edit", async () => {
    await start();
    const v = open();
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    expect(pulls()).toHaveLength(1);
    await reply(pull(0).id, { kind: "full" });
    expect(shown(v)).toEqual([]);
    v.dispatch({ changes: { from: 0, insert: "// x\n" } });
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    expect(pulls()).toHaveLength(2);
    expect(socket.messages().some((m) => m.method === "textDocument/didChange")).toBe(true);
  });

  it("drops a reply for text edited since, and unchanged or failed replies", async () => {
    await start();
    const v = open();
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    v.dispatch({ changes: { from: 0, insert: "x" } });
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    const [stale, fresh] = [pull(0), pull(1)];
    await reply(fresh.id, { kind: "unchanged", resultId: "1" });
    v.dispatch({ changes: { from: 0, insert: "y" } });
    conn.client.sync();
    await reply(stale.id, { kind: "full", items: [{ range: range(0, 0, 1), message: "old" }] });
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    socket.receive(JSON.stringify({ jsonrpc: "2.0", id: pull(2).id, error: { code: -32603, message: "boom" } }));
    await settle();
    expect(shown(v)).toEqual([]);
  });

  it("are asked for again after a restart, not while the server is down, nor once the editor is gone", async () => {
    await start();
    const v = open();
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    socket.end(4500, "exited");
    v.dispatch({ changes: { from: 0, insert: "x" } });
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    await start();
    await vi.advanceTimersByTimeAsync(PULL_DELAY_MS);
    expect(pulls()).toHaveLength(1);
    const again = pull(0);
    v.destroy();
    view = null;
    await reply(again.id, { kind: "full", items: [{ range: range(0, 0, 1), message: "late" }] });
  });
});
