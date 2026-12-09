import { describe, expect, it, vi } from "vitest";
import type { ByteSearch, FileBytes } from "../../api/files";
import { byteAtCol, byteSpecOf, formatHexRow, HEX_ROW, type HexLayout, hexCol, hexLines, hexSearch, offsetWidth } from "./hexView";

const bytes = (...b: number[]) => Uint8Array.from(b);
const plain = (query: string, caseSensitive = false) => ({ query, regexp: false, caseSensitive, wholeWord: false });

describe("hex rows", () => {
  it("lays a row out as offset, the bytes in two halves, and their text", () => {
    const row = formatHexRow(0x10, bytes(0x7f, 0x45, 0x4c, 0x46, 0, 1, 0x20, 0x7e, 0x7f, 0x61, 0x62, 0x63, 0x64, 0x65, 0x66, 0x0a), 8);
    expect(row).toBe("00000010  7f 45 4c 46 00 01 20 7e  7f 61 62 63 64 65 66 0a  |.ELF.. ~.abcdef.|");
    // Each byte sits where hexCol says.
    expect(row.slice(hexCol(0, 8), hexCol(0, 8) + 2)).toBe("7f");
    expect(row.slice(hexCol(7, 8), hexCol(7, 8) + 2)).toBe("7e");
    expect(row.slice(hexCol(8, 8), hexCol(8, 8) + 2)).toBe("7f");
    expect(row.slice(hexCol(15, 8), hexCol(15, 8) + 2)).toBe("0a");
  });

  it("keeps a short row's text in line with the others'", () => {
    const full = formatHexRow(0, new Uint8Array(HEX_ROW), 8);
    const short = formatHexRow(0x20, bytes(0x41, 0x42), 8);
    expect(short).toBe("00000020  41 42                                             |AB|");
    expect(short.indexOf("|")).toBe(full.indexOf("|"));
  });

  it.each([
    [0, 8],
    [1, 8],
    [2 ** 32, 8],
    [2 ** 32 + 1, 9],
  ])("gives offsets in a file of %i bytes %i digits", (size, width) => {
    expect(offsetWidth(size)).toBe(width);
  });

  it.each([
    // The offset: the row's first byte.
    [0, false, 0],
    [10, false, 0],
    [10, true, 0],
    // A match of byte 0 ends after its two digits: the next is byte 1.
    [12, false, 1],
    [13, true, 1],
    [11, true, 0],
    // The second half starts a column further on.
    [35, true, 8],
    [37, false, 9],
    [58, false, 16],
    [58, true, 15],
    // The text: a column a byte.
    [61, false, 0],
    [64, true, 3],
    [77, false, 16],
    [99, false, 16],
  ])("puts column %i, going back %s, at byte %i", (col, back, byte) => {
    expect(byteAtCol(col, 8, back)).toBe(byte);
  });

  it("reads a file's bytes as rows of lines, and notes their layout", async () => {
    const data = Uint8Array.from({ length: 20 }, (_, i) => 0x41 + i);
    const readBytes = vi.fn(async (offset: number, count: number): Promise<FileBytes> => ({ size: 2 ** 32 + 20, offset, data: data.subarray(0, count) }));
    const layout: HexLayout = { width: 8, size: 0 };
    const got = await hexLines(readBytes, layout)(3, 2);
    expect(readBytes).toHaveBeenCalledWith(48, 32);
    expect(layout).toEqual({ width: 9, size: 2 ** 32 + 20 });
    expect(got).toEqual({
      size: 2 ** 32 + 20,
      total_lines: 2 ** 28 + 2,
      start: 3,
      end: 5,
      text: `${formatHexRow(48, data.subarray(0, 16), 9)}\n${formatHexRow(64, data.subarray(16, 20), 9)}\n`,
    });
  });
});

describe("hex search", () => {
  it.each([
    ["de ad BE ef", { query: "de ad BE ef", hex: true, caseSensitive: true }, 4],
    [" 0xDEADbeef ", { query: "DEADbeef", hex: true, caseSensitive: true }, 4],
    ["0x00", { query: "00", hex: true, caseSensitive: true }, 1],
    // One pair alone, or run together, is text.
    ["de", { query: "de", hex: false, caseSensitive: false }, 2],
    ["deadbeef", { query: "deadbeef", hex: false, caseSensitive: false }, 8],
    ["0xabc", { query: "0xabc", hex: false, caseSensitive: false }, 5],
    ["héllo", { query: "héllo", hex: false, caseSensitive: false }, 6],
  ])("takes %j as %j, %i bytes", (query, spec, length) => {
    expect(byteSpecOf(plain(query))).toEqual({ spec, length });
  });

  it("keeps the case of text the panel matches by case", () => {
    expect(byteSpecOf(plain("ELF", true)).spec.caseSensitive).toBe(true);
  });

  const layout = (): HexLayout => ({ width: 8, size: 100 });
  const answer = (got: Partial<ByteSearch>) => vi.fn(async (): Promise<ByteSearch> => ({ found: false, offset: 0, size: 100, ...got }));

  it("searches on from the byte after the selection, and selects the match's bytes in its row", async () => {
    const searchBytes = answer({ found: true, offset: 0x23 });
    const got = await hexSearch(searchBytes, layout())(plain("de ad"), 1, false, hexCol(2, 8) + 2);
    expect(searchBytes).toHaveBeenCalledWith({ query: "de ad", hex: true, caseSensitive: true }, 16 + 3, false);
    expect(got).toEqual({ found: true, wrapped: undefined, line: 2, total_lines: 7, range: [hexCol(3, 8), hexCol(4, 8) + 2] });
  });

  it("selects only the row's part of a match that runs into the next", async () => {
    const got = await hexSearch(answer({ found: true, offset: 0x1e, wrapped: true }), layout())(plain("abcd"), 0, false, 0);
    expect(got).toEqual({ found: true, wrapped: true, line: 1, total_lines: 7, range: [hexCol(14, 8), hexCol(15, 8) + 2] });
  });

  it("searches back from the byte before the selection", async () => {
    const searchBytes = answer({});
    const got = await hexSearch(searchBytes, layout())(plain("x"), 2, true, hexCol(5, 8));
    expect(searchBytes).toHaveBeenCalledWith(expect.anything(), 32 + 4, true);
    expect(got).toEqual({ found: false, line: 0, total_lines: 7 });
  });

  it.each([
    ["back from the first byte, from the last", 0, true, 0, 99],
    ["on from past the last byte, from the first", 6, false, hexCol(4, 8), 0],
  ])("goes %s", async (_name, line, back, col, from) => {
    const searchBytes = answer({});
    await hexSearch(searchBytes, layout())(plain("x"), line, back, col);
    expect(searchBytes).toHaveBeenCalledWith(expect.anything(), from, back);
  });

  it("goes back from nowhere in an empty file", async () => {
    const searchBytes = answer({ size: 0 });
    await hexSearch(searchBytes, { width: 8, size: 0 })(plain("x"), 0, true, 0);
    expect(searchBytes).toHaveBeenCalledWith(expect.anything(), 0, true);
  });

  it.each([
    ["where it stopped", { stopped: true, stopped_at: 0x31 }, 3, hexCol(1, 8)],
    ["at the start, without a place", { stopped: true }, 0, hexCol(0, 8)],
  ])("puts the cursor %s, to go on from", async (_name, got, line, col) => {
    expect(await hexSearch(answer(got), layout())(plain("x"), 0, false, 0)).toEqual({ found: false, stopped: true, stopped_at: line, line, total_lines: 7, range: [col, col] });
  });
});
