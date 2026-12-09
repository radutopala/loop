// The editor shows a file too large to open whole as a window of its lines,
// read in chunks as the view scrolls toward either edge. Lines are 0-based
// here; the editor shows them 1-based.

import type { FileLines } from "../../api/files";

/** How many lines one read asks for. */
export const CHUNK_LINES = 2000;
/** How many chunks the window holds; past it the far end drops. */
export const MAX_CHUNKS = 3;
/** Lines of context loaded above a line jumped to. */
export const JUMP_CONTEXT = 200;
/** Reads one chunk may take, when long lines cut reads short. */
export const MAX_READS = 16;

/** Lines [start, end) of the file; text keeps their newlines. */
export interface Chunk {
  start: number;
  end: number;
  text: string;
  clipped: boolean;
}

/** Contiguous chunks, in order. */
export type LinesWindow = Chunk[];

export const windowStart = (w: LinesWindow) => w[0]?.start ?? 0;
export const windowEnd = (w: LinesWindow) => w[w.length - 1]?.end ?? 0;

/** The editor's document for the window: its lines without the newline
 * after the last one, which would show as an extra empty line. */
export function windowText(w: LinesWindow): string {
  return w
    .map((c) => c.text)
    .join("")
    .replace(/\r?\n$/, "");
}

/** Adds a chunk before or after the window, dropping chunks from the other
 * end past MAX_CHUNKS. An empty chunk changes nothing. */
export function addChunk(w: LinesWindow, chunk: Chunk, at: "before" | "after"): LinesWindow {
  if (chunk.end === chunk.start) return w;
  if (at === "before") return [chunk, ...w].slice(0, MAX_CHUNKS);
  return [...w, chunk].slice(-MAX_CHUNKS);
}

/** Reads one line window of the file. */
export type ReadLines = (start: number, count: number) => Promise<FileLines>;

/** Reads lines [start, end), in more than one read when long lines cut
 * one short, giving up after MAX_READS. total is the file's line count as
 * of the last read; binary says the file isn't text, and no lines come. */
export async function readChunk(read: ReadLines, start: number, end: number): Promise<{ chunk: Chunk; total: number; size: number; binary: boolean }> {
  const chunk: Chunk = { start, end: start, text: "", clipped: false };
  let total = 0;
  let size = 0;
  let binary = false;
  for (let reads = 0; reads < MAX_READS; reads++) {
    const got = await read(chunk.end, end - chunk.end);
    total = got.total_lines;
    size = got.size;
    binary = !!got.binary;
    chunk.text += got.text;
    chunk.end = got.end;
    chunk.clipped ||= !!got.clipped;
    // The file may have shrunk under the read; an empty read ends it.
    if (got.end >= Math.min(end, got.total_lines) || got.end === got.start) break;
  }
  return { chunk, total, size, binary };
}

/** Where to start reading for a jump to line: a little above it. */
export const jumpStart = (line: number) => Math.max(0, line - JUMP_CONTEXT);

/** The thumb of the whole-file scrollbar: its top and height as fractions
 * of the track. It never shrinks below minFrac. */
export function thumbFor(topLine: number, visibleLines: number, total: number, minFrac: number): { top: number; height: number } {
  if (total <= 0) return { top: 0, height: 1 };
  const height = Math.min(1, Math.max(minFrac, visibleLines / total));
  const scrollable = Math.max(1, total - visibleLines);
  const top = Math.min(1, Math.max(0, topLine / scrollable)) * (1 - height);
  return { top, height };
}

/** The line a press at fraction frac of the track points to. */
export function lineAtFraction(frac: number, total: number): number {
  return Math.max(0, Math.min(total - 1, Math.floor(Math.min(1, Math.max(0, frac)) * total)));
}

/** How close, in lines, the view may come to either end of the window
 * before the next chunk on that side loads. */
export const EDGE_LINES = 200;

/** Which side of the window to load next, if any, with lines [top, bottom]
 * of the window (0-based) on screen. */
export function edgeToLoad(top: number, bottom: number, w: LinesWindow, total: number): "before" | "after" | null {
  const start = windowStart(w);
  const end = windowEnd(w);
  if (bottom >= end - start - EDGE_LINES && end < total) return "after";
  if (top < EDGE_LINES && start > 0) return "before";
  return null;
}
