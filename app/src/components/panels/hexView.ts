import type { ByteSearch, ByteSearchSpec, FileBytes, LineSearchSpec } from "../../api/files";
import type { FoundLine, SearchLines } from "./LargeFileView";
import type { ReadLines } from "./largeFileWindow";

/** Bytes a hex row shows. */
export const HEX_ROW = 16;

/** How a file's hex rows lay out, as of the last read: width is how many
 * digits their offsets take, enough for the file's last. */
export interface HexLayout {
  width: number;
  size: number;
}

/** The digits a file's offsets take: 8, or more past 4 GiB. */
export function offsetWidth(size: number): number {
  return Math.max(8, (Math.max(size, 1) - 1).toString(16).length);
}

/** The column byte i of a row starts at, in hex: two spaces past the
 * offset, a space between bytes, two between the row's halves. */
export function hexCol(i: number, width: number): number {
  return width + 2 + 3 * i + (i >= HEX_ROW / 2 ? 1 : 0);
}

/** The column a row's text starts at, past the hex and a "|". */
function textCol(width: number): number {
  return hexCol(HEX_ROW - 1, width) + 5;
}

/** A row of a hex dump: the offset, the bytes in hex, and as text, where
 * those that aren't printable ASCII show as ".". A short last row keeps its
 * text where the others' is. */
export function formatHexRow(offset: number, bytes: Uint8Array, width: number): string {
  const cells: string[] = [];
  let text = "";
  for (let i = 0; i < HEX_ROW; i++) {
    const b = bytes[i];
    if (b === undefined) {
      cells.push("  ");
      continue;
    }
    cells.push(b.toString(16).padStart(2, "0"));
    text += b >= 0x20 && b < 0x7f ? String.fromCharCode(b) : ".";
  }
  const half = HEX_ROW / 2;
  return `${offset.toString(16).padStart(width, "0")}  ${cells.slice(0, half).join(" ")}  ${cells.slice(half).join(" ")}  |${text}|`;
}

/** Which byte of a row a place in it falls before, going on (a match ends
 * there), or at, going back (one starts there); 16 is past the row. */
export function byteAtCol(col: number, width: number, back: boolean): number {
  const text = textCol(width);
  if (col >= text) return Math.min(col - text, HEX_ROW);
  let rel = col - hexCol(0, width);
  if (rel <= 0) return 0;
  // The second half starts a column further on.
  if (rel > 3 * (HEX_ROW / 2) - 1) rel -= 1;
  return Math.min(HEX_ROW, back ? Math.floor(rel / 3) : Math.ceil(rel / 3));
}

/** Reads a file's hex rows as lines, noting the layout's offset width. */
export function hexLines(readBytes: (offset: number, count: number) => Promise<FileBytes>, layout: HexLayout): ReadLines {
  return async (start, count) => {
    const got = await readBytes(start * HEX_ROW, count * HEX_ROW);
    layout.width = offsetWidth(got.size);
    layout.size = got.size;
    let text = "";
    for (let i = 0; i < got.data.length; i += HEX_ROW) {
      text += `${formatHexRow(got.offset + i, got.data.subarray(i, i + HEX_ROW), layout.width)}\n`;
    }
    return {
      size: got.size,
      total_lines: Math.ceil(got.size / HEX_ROW),
      start,
      end: start + Math.ceil(got.data.length / HEX_ROW),
      text,
    };
  };
}

// Hex bytes as a search takes them: pairs set apart by spaces, or run
// together after 0x.
const HEX_PAIRS = /^\s*[0-9a-f]{2}(\s+[0-9a-f]{2})+\s*$/i;
const HEX_0X = /^\s*0x((?:[0-9a-f]{2})+)\s*$/i;

/** What a byte search looks for, from the search panel's query, and how
 * many bytes that is: hex bytes such as "de ad be ef" or "0xdeadbeef",
 * else the text. */
export function byteSpecOf(spec: LineSearchSpec): { spec: ByteSearchSpec; length: number } {
  const hex = HEX_0X.exec(spec.query)?.[1] ?? (HEX_PAIRS.test(spec.query) ? spec.query : null);
  if (hex !== null) {
    return { spec: { query: hex, hex: true, caseSensitive: true }, length: hex.replace(/\s/g, "").length / 2 };
  }
  return {
    spec: { query: spec.query, hex: false, caseSensitive: spec.caseSensitive },
    length: new TextEncoder().encode(spec.query).length,
  };
}

/** Searches a file's bytes from a place in its hex rows: the row, and the
 * column in it the selection ends at going on, or starts at going back. A
 * match comes back as its row and the columns of its bytes in that row; a
 * search out of time as the row and column to go on from. */
export function hexSearch(searchBytes: (spec: ByteSearchSpec, from: number, back: boolean) => Promise<ByteSearch>, layout: HexLayout): SearchLines {
  return async (query, line, back, col) => {
    const { spec, length } = byteSpecOf(query);
    const byte = byteAtCol(col, layout.width, back);
    let from = line * HEX_ROW + (back ? byte - 1 : byte);
    // Just past either end, the search goes on from the other.
    if (back && from < 0) from = Math.max(0, layout.size - 1);
    if (!back && from >= layout.size) from = 0;
    return toFound(await searchBytes(spec, from, back), layout.width, length);
  };
}

/** A byte search's answer as a hex row and the columns of the match. */
function toFound(got: ByteSearch, width: number, length: number): FoundLine {
  const total = Math.ceil(got.size / HEX_ROW);
  if (!got.found && !got.stopped) return { found: false, line: 0, total_lines: total };
  const at = got.found ? got.offset : (got.stopped_at ?? 0);
  const line = Math.floor(at / HEX_ROW);
  const i = at % HEX_ROW;
  if (!got.found) return { found: false, stopped: true, stopped_at: line, line, total_lines: total, range: [hexCol(i, width), hexCol(i, width)] };
  // The match's bytes in its row; the rest run on into the next.
  const last = Math.min(i + length, HEX_ROW) - 1;
  return { found: true, wrapped: got.wrapped, line, total_lines: total, range: [hexCol(i, width), hexCol(last, width) + 2] };
}
