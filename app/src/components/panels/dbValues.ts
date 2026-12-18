import { ensureSyntaxTree } from "@codemirror/language";
import type { EditorState } from "@codemirror/state";
import type { DbBlob, DbLongText, DbValue } from "../../api/database";
import { formatBytes } from "../../utils/formatBytes";

// How the Database panel shows the values the daemon sends, and which
// statement of the console's script a run means.

export function isBlob(v: DbValue): v is DbBlob {
  return typeof v === "object" && v !== null && "$blob" in v;
}

export function isLongText(v: DbValue): v is DbLongText {
  return typeof v === "object" && v !== null && "$text" in v;
}

export type CellKind = "null" | "number" | "text" | "blob";

/** A value as a grid cell shows it: on one line, a blob as its size. */
export function cellLabel(v: DbValue): { text: string; kind: CellKind } {
  if (v === null) return { text: "NULL", kind: "null" };
  if (typeof v === "number") return { text: String(v), kind: "number" };
  if (isBlob(v)) return { text: `BLOB ${formatBytes(v.$blob)}`, kind: "blob" };
  const text = isLongText(v) ? `${v.$text}…` : v;
  return { text: text.replace(/\r?\n/g, "↵"), kind: "text" };
}

/** How many of a result's first rows set its columns' starting widths. */
const WIDTH_SAMPLE = 200;
/** One character of the grid's 12px monospace font, in pixels. */
const CHAR_WIDTH = 7.3;
export const MIN_COLUMN_WIDTH = 80;
export const MAX_COLUMN_WIDTH = 400;

/**
 * A column's starting width: wide enough for its header (name and type)
 * and the longest value among the first rows, within the grid's bounds.
 */
export function columnWidth(name: string, type: string | undefined, rows: DbValue[][], index: number): number {
  // The header's type label is smaller and set apart from the name.
  let chars = name.length + (type ? Math.ceil(type.length * 0.85) + 1 : 0);
  const sample = Math.min(rows.length, WIDTH_SAMPLE);
  for (let r = 0; r < sample; r++) {
    chars = Math.max(chars, cellLabel(rows[r]![index] ?? null).text.length);
  }
  return Math.round(Math.min(MAX_COLUMN_WIDTH, Math.max(MIN_COLUMN_WIDTH, chars * CHAR_WIDTH + 20)));
}

/** A value as copied: NULL as nothing, a blob as the hex the daemon sent. */
export function copyText(v: DbValue): string {
  if (v === null) return "";
  if (typeof v === "number") return String(v);
  if (isBlob(v)) return v.hex;
  if (isLongText(v)) return v.$text;
  return v;
}

/** A value in full, for the detail popup: JSON pretty-printed, and a note
 *  where only part of it came. */
export function detailText(v: DbValue): { text: string; note?: string } {
  if (v === null) return { text: "NULL" };
  if (isBlob(v)) {
    const shown = v.hex.length / 2;
    return { text: v.hex, note: shown < v.$blob ? `BLOB of ${formatBytes(v.$blob)}: its first ${shown} bytes, as hex` : `BLOB of ${formatBytes(v.$blob)}, as hex` };
  }
  if (isLongText(v)) return { text: v.$text, note: `Text of ${formatBytes(v.size)}: its start` };
  const text = String(v);
  const trimmed = text.trim();
  if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
    try {
      return { text: JSON.stringify(JSON.parse(trimmed), null, 2) };
    } catch {
      // Not JSON after all: shown as it is.
    }
  }
  return { text };
}

/**
 * The statement a run means: the selection, else the statement the cursor
 * is in or ends, else the nearest one before it, else the first. Without a
 * trailing semicolon, and "" in a script with none.
 */
export function statementAt(state: EditorState): string {
  const sel = state.selection.main;
  if (!sel.empty) return trimStatement(state.sliceDoc(sel.from, sel.to));
  const tree = ensureSyntaxTree(state, state.doc.length, 1000)!;
  let before: { from: number; to: number } | null = null;
  let first: { from: number; to: number } | null = null;
  for (let node = tree.topNode.firstChild; node; node = node.nextSibling) {
    if (node.name !== "Statement") continue;
    first ??= node;
    if (node.from <= sel.head && sel.head <= node.to) return trimStatement(state.sliceDoc(node.from, node.to));
    if (node.to <= sel.head) before = { from: node.from, to: node.to };
  }
  const pick = before ?? first;
  return pick ? trimStatement(state.sliceDoc(pick.from, pick.to)) : "";
}

function trimStatement(text: string): string {
  return text.trim().replace(/;+$/, "").trim();
}
