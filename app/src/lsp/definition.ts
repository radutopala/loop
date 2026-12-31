import { LSPPlugin } from "@codemirror/lsp-client";
import { StateEffect, StateField } from "@codemirror/state";
import { type Command, type EditorView, showTooltip, type Tooltip } from "@codemirror/view";

interface Location {
  uri: string;
  range: { start: { line: number; character: number } };
}

/** How long the note that there's no definition shows. */
export const NOTE_MS = 3000;

const setNote = StateEffect.define<Tooltip>();
const dropNote = StateEffect.define<Tooltip>();

/** The note over the cursor when a jump finds no definition, until the
 *  cursor moves, the text changes or NOTE_MS pass. */
export const definitionNote = StateField.define<Tooltip | null>({
  create: () => null,
  update(note, tr) {
    let next = tr.docChanged || tr.selection ? null : note;
    for (const e of tr.effects) {
      if (e.is(setNote)) next = e.value;
      else if (e.is(dropNote) && e.value === next) next = null;
    }
    return next;
  },
  provide: (f) => showTooltip.from(f),
});

function showNote(view: EditorView, pos: number) {
  const note: Tooltip = {
    pos,
    above: true,
    create: () => {
      const dom = document.createElement("div");
      dom.className = "cm-lsp-note";
      dom.setAttribute("role", "status");
      dom.textContent = "No definition found";
      return { dom };
    },
  };
  view.dispatch({ effects: setNote.of(note) });
  setTimeout(() => view.dispatch({ effects: dropNote.of(note) }), NOTE_MS);
}

/** Jumps to the definition of the symbol at the cursor, as the client
 *  library's jumpToDefinition does, and says so when the server has none:
 *  the library's does nothing then. */
export const goToDefinition: Command = (view) => {
  const plugin = LSPPlugin.get(view);
  if (!plugin) return false;
  const { client, uri } = plugin;
  if (client.serverCapabilities && !client.serverCapabilities.definitionProvider) return false;
  const { doc, selection } = view.state;
  const pos = selection.main.head;
  client.sync();
  client.withMapping(async (mapping) => {
    let response: Location | Location[] | null;
    try {
      response = await client.request<object, Location | Location[] | null>("textDocument/definition", { textDocument: { uri }, position: plugin.toPosition(pos) });
    } catch (e) {
      plugin.reportError("Find definition failed", e);
      return;
    }
    const loc = Array.isArray(response) ? response[0] : response;
    if (!loc) {
      if (view.state.doc === doc && view.state.selection.main.head === pos) showNote(view, pos);
      return;
    }
    const target = loc.uri === uri ? view : await client.workspace.displayFile(loc.uri);
    if (!target) return;
    const anchor = mapping.getMapping(loc.uri) ? mapping.mapPosition(loc.uri, loc.range.start) : plugin.fromPosition(loc.range.start, target.state.doc);
    target.dispatch({ selection: { anchor }, scrollIntoView: true, userEvent: "select.definition" });
  });
  return true;
};
