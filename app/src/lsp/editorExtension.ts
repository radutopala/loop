import { type Diagnostic, setDiagnostics } from "@codemirror/lint";
import { closeReferencePanel, findReferences, LSPPlugin } from "@codemirror/lsp-client";
import { type Extension, Prec } from "@codemirror/state";
import { type Command, EditorView, keymap, ViewPlugin, type ViewUpdate } from "@codemirror/view";
import type { LspConnection } from "./connection";
import { definitionNote, goToDefinition } from "./definition";

/** Whether a click asks for the definition: Cmd-click on macOS, Ctrl-click
 *  elsewhere. */
export function isDefinitionClick(event: MouseEvent, mac: boolean): boolean {
  return event.button === 0 && (mac ? event.metaKey : event.ctrlKey) && !event.altKey && !event.shiftKey;
}

const isMac = typeof navigator !== "undefined" && /Mac/.test(navigator.platform);

/** How long after an edit the editor asks for diagnostics again. */
export const PULL_DELAY_MS = 500;

/** A textDocument/diagnostic reply: a full report, or (for a request
 *  naming the last one's resultId, which this client doesn't send) unchanged. */
interface DiagnosticReport {
  kind: "full" | "unchanged";
  items?: Array<{ range: { start: LspPosition; end: LspPosition }; severity?: number; message: string }>;
}
type LspPosition = { line: number; character: number };

const SEVERITIES: Diagnostic["severity"][] = ["error", "error", "warning", "info", "hint"];

/** Asks conn's server for the file's diagnostics, for a server that only
 *  answers when asked: once it's ready (again, after a restart), then after
 *  each edit. A reply for text since edited is dropped: the next ask
 *  follows. */
function pullDiagnostics(conn: LspConnection, uri: string): Extension {
  return ViewPlugin.fromClass(
    class {
      private timer: ReturnType<typeof setTimeout> | undefined;
      private ready = conn.state === "ready";
      private done = false;
      private unsubscribe: () => void;

      constructor(private view: EditorView) {
        this.unsubscribe = conn.subscribe(() => {
          const ready = conn.state === "ready";
          if (ready && !this.ready) this.schedule();
          this.ready = ready;
        });
        if (this.ready) this.schedule();
      }

      update(update: ViewUpdate) {
        if (update.docChanged) this.schedule();
      }

      private schedule() {
        clearTimeout(this.timer);
        this.timer = setTimeout(() => void this.pull(), PULL_DELAY_MS);
      }

      private async pull() {
        if (conn.state !== "ready") return;
        // The client's plugin is in this extension, ahead of this one.
        const plugin = LSPPlugin.get(this.view)!;
        conn.client.sync();
        const doc = plugin.syncedDoc;
        let report: DiagnosticReport;
        try {
          report = await conn.client.request<object, DiagnosticReport>("textDocument/diagnostic", { textDocument: { uri } });
        } catch {
          return;
        }
        if (this.done || plugin.syncedDoc !== doc || report.kind !== "full") return;
        const at = (pos: LspPosition) => plugin.unsyncedChanges.mapPos(plugin.fromPosition(pos, doc));
        this.view.dispatch(
          setDiagnostics(
            this.view.state,
            (report.items ?? []).map((d) => ({ from: at(d.range.start), to: at(d.range.end), severity: SEVERITIES[d.severity ?? 1] ?? "hint", message: d.message })),
          ),
        );
      }

      destroy() {
        this.done = true;
        clearTimeout(this.timer);
        this.unsubscribe();
      }
    },
  );
}

/**
 * An editor's code intelligence for the file at uri, opened on the server
 * as languageId: completion, hover, signature help and diagnostics from
 * conn's server, plus GoLand's keys: F12 / Mod-b / Cmd-click jump to the
 * definition, Shift-F12 / Alt-F7 list the references. onJump is called
 * before a jump, so the place it leaves can be gone back to.
 */
export function lspEditorExtension(conn: LspConnection, uri: string, languageId: string, onJump: () => void, mac = isMac): Extension {
  const jump: Command = (view) => {
    onJump();
    return goToDefinition(view);
  };
  return [
    conn.client.plugin(uri, languageId),
    definitionNote,
    conn.pullsDiagnostics ? pullDiagnostics(conn, uri) : [],
    ViewPlugin.define(() => {
      conn.ensure();
      return {};
    }),
    Prec.high(
      keymap.of([
        { key: "F12", run: jump, preventDefault: true },
        { key: "Mod-b", run: jump, preventDefault: true },
        { key: "Shift-F12", run: findReferences, preventDefault: true },
        { key: "Alt-F7", run: findReferences, preventDefault: true },
        { key: "Escape", run: closeReferencePanel },
      ]),
    ),
    EditorView.domEventHandlers({
      mousedown(event, view) {
        if (!isDefinitionClick(event, mac)) return false;
        const pos = view.posAtCoords({ x: event.clientX, y: event.clientY });
        if (pos === null) return false;
        event.preventDefault();
        view.dispatch({ selection: { anchor: pos } });
        jump(view);
        return true;
      },
    }),
  ];
}
