import { SQLite, sql } from "@codemirror/lang-sql";
import { EditorSelection, EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";
import { cellLabel, columnWidth, copyText, detailText, isBlob, isLongText, MAX_COLUMN_WIDTH, MIN_COLUMN_WIDTH, statementAt } from "./dbValues";

const blob = { $blob: 2048, hex: "0aff" };
const long = { $text: "abc", size: 20000 };

describe("value kinds", () => {
  it("tells blobs and long text apart", () => {
    expect(isBlob(blob)).toBe(true);
    expect(isBlob(long)).toBe(false);
    expect(isBlob(null)).toBe(false);
    expect(isLongText(long)).toBe(true);
    expect(isLongText("x")).toBe(false);
    expect(isLongText(null)).toBe(false);
  });
});

describe("cellLabel", () => {
  it.each([
    [null, { text: "NULL", kind: "null" }],
    [42, { text: "42", kind: "number" }],
    [blob, { text: "BLOB 2.0 KB", kind: "blob" }],
    [long, { text: "abc…", kind: "text" }],
    ["a\nb\r\nc", { text: "a↵b↵c", kind: "text" }],
  ])("%j", (v, want) => {
    expect(cellLabel(v)).toEqual(want);
  });
});

describe("columnWidth", () => {
  it("fits a short column's header, within the least width", () => {
    expect(columnWidth("id", "", [[1]], 0)).toBe(MIN_COLUMN_WIDTH);
  });

  it("fits the longest value among the first rows", () => {
    const rows = [["2026-11-01"], ["2026-11-01T09:00:00Z"], [null]];
    const wide = columnWidth("key", "TEXT", rows, 0);
    expect(wide).toBeGreaterThan(columnWidth("key", "TEXT", [["2026-11-01"]], 0));
    expect(wide).toBeGreaterThan(MIN_COLUMN_WIDTH);
    expect(wide).toBeLessThan(MAX_COLUMN_WIDTH);
  });

  it("fits a long header with its type", () => {
    expect(columnWidth("a_rather_long_column_name", "INTEGER", [], 0)).toBeGreaterThan(columnWidth("a_rather_long_column_name", "", [], 0));
  });

  it("stops at the most width for long values", () => {
    expect(columnWidth("data", "TEXT", [[{ $text: "x".repeat(500), size: 20000 }]], 0)).toBe(MAX_COLUMN_WIDTH);
  });

  it("reads a missing cell as NULL and only the first rows", () => {
    const rows: (string | null)[][] = [[], ...Array.from({ length: 300 }, (_, i) => [i === 250 ? "y".repeat(80) : "z"])];
    expect(columnWidth("c", "", rows, 0)).toBe(MIN_COLUMN_WIDTH);
  });
});

describe("copyText", () => {
  it.each([
    [null, ""],
    [7, "7"],
    [blob, "0aff"],
    [long, "abc"],
    ["x", "x"],
  ])("%j → %s", (v, want) => {
    expect(copyText(v)).toBe(want);
  });
});

describe("detailText", () => {
  it("shows NULL", () => {
    expect(detailText(null)).toEqual({ text: "NULL" });
  });

  it("notes a blob cut short, or whole", () => {
    expect(detailText(blob)).toEqual({ text: "0aff", note: "BLOB of 2.0 KB: its first 2 bytes, as hex" });
    expect(detailText({ $blob: 2, hex: "0aff" })).toEqual({ text: "0aff", note: "BLOB of 2 B, as hex" });
  });

  it("notes long text", () => {
    expect(detailText(long)).toEqual({ text: "abc", note: "Text of 20 KB: its start" });
  });

  it("pretty-prints JSON", () => {
    expect(detailText(' {"a":[1]}')).toEqual({ text: '{\n  "a": [\n    1\n  ]\n}' });
    expect(detailText("[1]").text).toBe("[\n  1\n]");
  });

  it("shows other text and numbers as they are", () => {
    expect(detailText("{not json")).toEqual({ text: "{not json" });
    expect(detailText("plain")).toEqual({ text: "plain" });
    expect(detailText(3.5)).toEqual({ text: "3.5" });
  });
});

describe("statementAt", () => {
  const doc = "select 1;\n\nselect 'a;b' from t;;\n-- c\nselect\n 3";
  const at = (pos: number, text = doc) => statementAt(EditorState.create({ doc: text, selection: { anchor: pos }, extensions: [sql({ dialect: SQLite })] }));

  it("runs the selection", () => {
    const state = EditorState.create({ doc, selection: EditorSelection.single(0, 8), extensions: [sql({ dialect: SQLite })] });
    expect(statementAt(state)).toBe("select 1");
  });

  it("runs the statement the cursor is in or ends", () => {
    expect(at(3)).toBe("select 1");
    expect(at(9)).toBe("select 1");
    expect(at(15)).toBe("select 'a;b' from t");
    expect(at(doc.length)).toBe("select\n 3");
  });

  it("runs the one before the cursor between statements", () => {
    expect(at(10)).toBe("select 1");
  });

  it("runs the first when the cursor is before every statement", () => {
    expect(at(0, "\n\nselect 2;")).toBe("select 2");
  });

  it("runs nothing in a script with no statement", () => {
    expect(at(0, "")).toBe("");
    expect(at(0, "-- only a comment")).toBe("");
  });
});
