import { type LSPClient, LSPPlugin, Workspace, type WorkspaceFile } from "@codemirror/lsp-client";
import type { Text } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";
import { uriToPath } from "./uri";

/** How long a file the server points to may take to show in an editor. */
export const DISPLAY_TIMEOUT_MS = 15000;

class EditorFile implements WorkspaceFile {
  views: EditorView[];
  constructor(
    readonly uri: string,
    readonly languageId: string,
    public version: number,
    public doc: Text,
    view: EditorView,
  ) {
    this.views = [view];
  }
  getView(): EditorView | null {
    return this.views[this.views.length - 1] ?? null;
  }
}

/** Same file: servers escape URIs each their own way. */
function sameFile(a: string, b: string): boolean {
  return a === b || uriToPath(a) === uriToPath(b);
}

/**
 * The files the editor has open for one language server. A file can show in
 * more than one editor (two panes); it is open on the server while any
 * shows it. A file the server points to that no editor shows is opened in
 * a tab through display, which says whether it could.
 */
export class EditorWorkspace extends Workspace {
  files: EditorFile[] = [];
  private versions = new Map<string, number>();
  private waiting = new Map<string, Array<(view: EditorView | null) => void>>();

  constructor(
    client: LSPClient,
    private display: (path: string) => boolean,
    private timeoutMs = DISPLAY_TIMEOUT_MS,
  ) {
    super(client);
  }

  getFile(uri: string): EditorFile | null {
    return this.files.find((f) => sameFile(f.uri, uri)) ?? null;
  }

  private nextVersion(uri: string): number {
    const v = (this.versions.get(uri) ?? -1) + 1;
    this.versions.set(uri, v);
    return v;
  }

  syncFiles(): ReturnType<Workspace["syncFiles"]> {
    const out: Array<ReturnType<Workspace["syncFiles"]>[number]> = [];
    for (const file of this.files) {
      const view = file.getView()!;
      const plugin = LSPPlugin.get(view);
      if (!plugin) continue;
      const changes = plugin.unsyncedChanges;
      if (changes.empty) continue;
      out.push({ changes, file, prevDoc: file.doc });
      file.doc = view.state.doc;
      file.version = this.nextVersion(file.uri);
      plugin.clear();
    }
    return out;
  }

  openFile(uri: string, languageId: string, view: EditorView): void {
    const file = this.getFile(uri);
    if (file) {
      file.views.push(view);
    } else {
      const created = new EditorFile(uri, languageId, this.nextVersion(uri), view.state.doc, view);
      this.files.push(created);
      this.client.didOpen(created);
    }
    this.settle(uri, view);
  }

  closeFile(uri: string, view: EditorView): void {
    const file = this.getFile(uri);
    if (!file) return;
    file.views = file.views.filter((v) => v !== view);
    if (file.views.length > 0) return;
    this.files = this.files.filter((f) => f !== file);
    this.client.didClose(file.uri);
  }

  displayFile(uri: string): Promise<EditorView | null> {
    const view = this.getFile(uri)?.getView();
    if (view) return Promise.resolve(view);
    const path = uriToPath(uri);
    if (path === null || !this.display(path)) return Promise.resolve(null);
    return new Promise((resolve) => {
      const timer = setTimeout(() => this.resolveWaiting(path, null), this.timeoutMs);
      const list = this.waiting.get(path) ?? [];
      list.push((v) => {
        clearTimeout(timer);
        // The jump goes on in the new view, keys included; it comes up
        // inside its constructor, before it's in the page.
        if (v) queueMicrotask(() => v.focus());
        resolve(v);
      });
      this.waiting.set(path, list);
    });
  }

  /** Hands a view to the jumps waiting for its file. */
  private settle(uri: string, view: EditorView) {
    this.resolveWaiting(uriToPath(uri) ?? uri, view);
  }

  private resolveWaiting(key: string, view: EditorView | null) {
    const list = this.waiting.get(key);
    if (!list) return;
    this.waiting.delete(key);
    for (const done of list) done(view);
  }
}
