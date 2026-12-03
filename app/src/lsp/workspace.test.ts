// @vitest-environment jsdom
import { LSPClient } from "@codemirror/lsp-client";
import { EditorView } from "@codemirror/view";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EditorWorkspace } from "./workspace";

const URI = "file:///proj/a%20b.go";

describe("EditorWorkspace", () => {
  let display: ReturnType<typeof vi.fn<(path: string) => boolean>>;
  let ws!: EditorWorkspace;
  let client: LSPClient;
  let views: EditorView[];

  beforeEach(() => {
    display = vi.fn<(path: string) => boolean>(() => true);
    client = new LSPClient({
      workspace: (c) => {
        ws = new EditorWorkspace(c, display, 50);
        return ws;
      },
    });
    vi.spyOn(client, "didOpen");
    vi.spyOn(client, "didClose");
    views = [];
  });

  afterEach(() => {
    for (const v of views) v.destroy();
  });

  const view = (uri = URI, doc = "package a\n", parent?: HTMLElement) => {
    const v = new EditorView({ doc, extensions: client.plugin(uri, "go"), parent });
    views.push(v);
    return v;
  };

  it("keeps a file open on the server while any editor shows it", () => {
    const a = view();
    const b = view("file:///proj/a b.go");
    expect(client.didOpen).toHaveBeenCalledTimes(1);
    expect(ws.files).toHaveLength(1);
    expect(ws.getFile(URI)!.getView()).toBe(b);

    b.destroy();
    expect(client.didClose).not.toHaveBeenCalled();
    expect(ws.getFile(URI)!.getView()).toBe(a);
    const file = ws.getFile(URI)!;
    a.destroy();
    expect(file.getView()).toBeNull();
    expect(client.didClose).toHaveBeenCalledExactlyOnceWith(URI);
    expect(ws.getFile(URI)).toBeNull();
    ws.closeFile(URI, a);
    expect(client.didClose).toHaveBeenCalledTimes(1);
  });

  it("reports each editor's unsent edits once", () => {
    const a = view();
    expect(ws.syncFiles()).toEqual([]);
    a.dispatch({ changes: { from: 0, insert: "// x\n" } });
    const [update] = ws.syncFiles();
    if (!update) throw new Error("no update");
    expect(update.prevDoc.toString()).toBe("package a\n");
    expect(update.file.doc.toString()).toBe("// x\npackage a\n");
    expect(update.file.version).toBe(1);
    expect(ws.syncFiles()).toEqual([]);
  });

  it("skips an editor without the plugin", () => {
    const plain = new EditorView({ doc: "x" });
    views.push(plain);
    ws.openFile("file:///proj/plain.go", "go", plain);
    expect(ws.syncFiles()).toEqual([]);
  });

  it("shows a file an editor already has", async () => {
    const a = view();
    await expect(ws.displayFile("file:///proj/a b.go")).resolves.toBe(a);
    expect(display).not.toHaveBeenCalled();
  });

  it("opens another file in a tab, waits for its editor and focuses it", async () => {
    const shown = ws.displayFile("file:///proj/b.go");
    expect(display).toHaveBeenCalledWith("/proj/b.go");
    const second = ws.displayFile("file:///proj/b.go");
    const b = view("file:///proj/b.go", "package b\n", document.body);
    await expect(shown).resolves.toBe(b);
    await expect(second).resolves.toBe(b);
    expect(b.hasFocus).toBe(true);
  });

  it("gives up on a file no editor shows", async () => {
    await expect(ws.displayFile("file:///proj/c.go")).resolves.toBeNull();
    display.mockReturnValue(false);
    await expect(ws.displayFile("file:///elsewhere/d.go")).resolves.toBeNull();
    await expect(ws.displayFile("jdt://x")).resolves.toBeNull();
    expect(display).toHaveBeenCalledTimes(2);
  });

  it("settles editors for files that aren't paths", () => {
    const plain = new EditorView({ doc: "x" });
    views.push(plain);
    ws.openFile("untitled:1", "go", plain);
    expect(ws.getFile("untitled:1")!.getView()).toBe(plain);
  });
});
