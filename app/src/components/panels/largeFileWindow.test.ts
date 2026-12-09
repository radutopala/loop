import { describe, expect, it, vi } from "vitest";
import type { FileLines } from "../../api/files";
import {
  addChunk,
  CHUNK_LINES,
  type Chunk,
  EDGE_LINES,
  edgeToLoad,
  JUMP_CONTEXT,
  jumpStart,
  lineAtFraction,
  MAX_CHUNKS,
  MAX_READS,
  readChunk,
  thumbFor,
  windowEnd,
  windowStart,
  windowText,
} from "./largeFileWindow";

const chunk = (start: number, end: number, clipped = false): Chunk => ({
  start,
  end,
  clipped,
  text: Array.from({ length: end - start }, (_, i) => `line ${start + i}\n`).join(""),
});

const lines = (start: number, end: number, total: number, extra: Partial<FileLines> = {}): FileLines => ({
  size: 100,
  total_lines: total,
  start,
  end,
  text: chunk(start, end).text,
  ...extra,
});

describe("largeFileWindow", () => {
  it("knows an empty window's bounds", () => {
    expect(windowStart([])).toBe(0);
    expect(windowEnd([])).toBe(0);
    expect(windowText([])).toBe("");
  });

  it("joins a window's chunks without the last newline", () => {
    const w = [chunk(10, 12), chunk(12, 13)];
    expect(windowStart(w)).toBe(10);
    expect(windowEnd(w)).toBe(13);
    expect(windowText(w)).toBe("line 10\nline 11\nline 12");
    expect(windowText([{ start: 0, end: 1, clipped: false, text: "a\r\n" }])).toBe("a");
    expect(windowText([{ start: 0, end: 1, clipped: false, text: "no newline" }])).toBe("no newline");
  });

  it("adds chunks on either side, dropping the far end", () => {
    let w = [chunk(4000, 6000)];
    w = addChunk(w, chunk(6000, 8000), "after");
    w = addChunk(w, chunk(8000, 10000), "after");
    expect(w.map((c) => c.start)).toEqual([4000, 6000, 8000]);
    w = addChunk(w, chunk(10000, 12000), "after");
    expect(w).toHaveLength(MAX_CHUNKS);
    expect(w.map((c) => c.start)).toEqual([6000, 8000, 10000]);
    w = addChunk(w, chunk(4000, 6000), "before");
    expect(w.map((c) => c.start)).toEqual([4000, 6000, 8000]);
  });

  it("ignores an empty chunk", () => {
    const w = [chunk(0, 10)];
    expect(addChunk(w, chunk(10, 10), "after")).toBe(w);
  });

  it("reads a chunk in one read", async () => {
    const read = vi.fn(async (start: number, count: number) => lines(start, start + count, 5000));
    const got = await readChunk(read, 100, 100 + CHUNK_LINES);
    expect(read).toHaveBeenCalledWith(100, CHUNK_LINES);
    expect(got.chunk).toMatchObject({ start: 100, end: 2100, clipped: false });
    expect(got.total).toBe(5000);
    expect(got.size).toBe(100);
    expect(got.binary).toBe(false);
  });

  it("says a binary file is binary", async () => {
    const read = vi.fn(async () => ({ size: 9, total_lines: 1, start: 0, end: 0, text: "", binary: true }));
    const got = await readChunk(read, 0, CHUNK_LINES);
    expect(read).toHaveBeenCalledTimes(1);
    expect(got.binary).toBe(true);
  });

  it("reads a chunk long lines cut short in more reads", async () => {
    const read = vi.fn(async (start: number) => lines(start, start + 1, 5000, start === 1 ? { clipped: true } : {}));
    const got = await readChunk(read, 0, 3);
    expect(read.mock.calls).toEqual([
      [0, 3],
      [1, 2],
      [2, 1],
    ]);
    expect(got.chunk).toMatchObject({ start: 0, end: 3, clipped: true, text: "line 0\nline 1\nline 2\n" });
  });

  it("stops at the file's end", async () => {
    const read = vi.fn(async (start: number) => lines(start, 10, 10));
    const got = await readChunk(read, 5, 2005);
    expect(read).toHaveBeenCalledTimes(1);
    expect(got.chunk.end).toBe(10);
  });

  it("stops on an empty read", async () => {
    const read = vi.fn(async (start: number) => lines(start, start, 3));
    const got = await readChunk(read, 50, 60);
    expect(read).toHaveBeenCalledTimes(1);
    expect(got.chunk).toMatchObject({ start: 50, end: 50, text: "" });
  });

  it("gives up after MAX_READS", async () => {
    const read = vi.fn(async (start: number) => lines(start, start + 1, 1000));
    const got = await readChunk(read, 0, 100);
    expect(read).toHaveBeenCalledTimes(MAX_READS);
    expect(got.chunk.end).toBe(MAX_READS);
  });

  it("starts a jump a little above its line", () => {
    expect(jumpStart(5)).toBe(0);
    expect(jumpStart(5000)).toBe(5000 - JUMP_CONTEXT);
  });

  it.each([
    { name: "empty file", top: 0, visible: 0, total: 0, want: { top: 0, height: 1 } },
    { name: "fits", top: 0, visible: 50, total: 40, want: { top: 0, height: 1 } },
    { name: "start", top: 0, visible: 50, total: 1000, want: { top: 0, height: 0.05 } },
    { name: "end", top: 950, visible: 50, total: 1000, want: { top: 0.95, height: 0.05 } },
    { name: "tiny thumb", top: 0, visible: 50, total: 1_000_000, want: { top: 0, height: 0.03 } },
    { name: "past the end", top: 2000, visible: 50, total: 1000, want: { top: 0.95, height: 0.05 } },
  ])("places the thumb: $name", ({ top, visible, total, want }) => {
    const got = thumbFor(top, visible, total, 0.03);
    expect(got.top).toBeCloseTo(want.top);
    expect(got.height).toBeCloseTo(want.height);
  });

  it.each([
    { frac: 0, want: 0 },
    { frac: 0.5, want: 500 },
    { frac: 1, want: 999 },
    { frac: -1, want: 0 },
    { frac: 2, want: 999 },
  ])("maps track fraction $frac to a line", ({ frac, want }) => {
    expect(lineAtFraction(frac, 1000)).toBe(want);
  });

  it.each([
    { name: "middle", top: 1000, bottom: 1050, w: [chunk(0, 2000), chunk(2000, 4000)], total: 10000, want: null },
    { name: "near the end", top: 3800 - 50, bottom: 3800, w: [chunk(0, 2000), chunk(2000, 4000)], total: 10000, want: "after" },
    { name: "at the file's end", top: 3900, bottom: 3999, w: [chunk(0, 2000), chunk(2000, 4000)], total: 4000, want: null },
    { name: "near the start", top: 10, bottom: 60, w: [chunk(2000, 4000)], total: 10000, want: "before" },
    { name: "at the file's start", top: 10, bottom: 60, w: [chunk(0, 2000)], total: 10000, want: null },
    { name: "edge", top: EDGE_LINES, bottom: EDGE_LINES + 50, w: [chunk(2000, 4000)], total: 10000, want: null },
  ])("loads the next chunk: $name", ({ top, bottom, w, total, want }) => {
    expect(edgeToLoad(top, bottom, w, total)).toBe(want);
  });
});
