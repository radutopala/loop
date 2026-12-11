import { describe, expect, it } from "vitest";
import { classifyDiffLines, numberColumns } from "./diffLines";

const rows = (diff: string) => classifyDiffLines(diff).map((l) => [l.kind, l.text, l.oldNum, l.newNum]);

describe("classifyDiffLines", () => {
  it("classifies each unified diff line and numbers its hunks", () => {
    const diff = "--- a/config\n+++ b/config\n@@ -4,2 +6,3 @@\n [core]\n-\tbare = false\n+\tfsmonitor = sh x\n+\n@@ -20 +23 @@\n-a\n+b\n";
    expect(rows(diff)).toEqual([
      ["meta", "--- a/config", null, null],
      ["meta", "+++ b/config", null, null],
      ["hunk", "@@ -4,2 +6,3 @@", null, null],
      ["context", " [core]", 4, 6],
      ["del", "-\tbare = false", 5, null],
      ["add", "+\tfsmonitor = sh x", null, 7],
      ["add", "+", null, 8],
      ["hunk", "@@ -20 +23 @@", null, null],
      ["del", "-a", 20, null],
      ["add", "+b", null, 23],
    ]);
  });

  it("tells changed lines that start with -- or ++ from the next file's header", () => {
    const diff = "--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n----\n-y\n\\ No newline at end of file\n+++i\n+z\n--- a/y\n+++ b/y\n";
    expect(rows(diff).slice(3)).toEqual([
      ["del", "----", 1, null],
      ["del", "-y", 2, null],
      ["context", "\\ No newline at end of file", null, null],
      ["add", "+++i", null, 1],
      ["add", "+z", null, 2],
      ["meta", "--- a/y", null, null],
      ["meta", "+++ b/y", null, null],
    ]);
  });

  it("leaves lines without a hunk header it can read unnumbered", () => {
    expect(rows("@@ ... @@\n+x")).toEqual([
      ["hunk", "@@ ... @@", null, null],
      ["add", "+x", null, null],
    ]);
  });

  it("returns nothing for an empty diff", () => {
    expect(classifyDiffLines("")).toEqual([]);
  });
});

describe("numberColumns", () => {
  it.each([
    [
      "both",
      [
        { oldNum: 9, newNum: 9 },
        { oldNum: null, newNum: 10 },
      ],
      [
        { key: "oldNum", digits: 1 },
        { key: "newNum", digits: 2 },
      ],
    ],
    ["only the new", [{ oldNum: null, newNum: 1 }], [{ key: "newNum", digits: 1 }]],
    ["only the old", [{ oldNum: 120, newNum: null }], [{ key: "oldNum", digits: 3 }]],
    ["neither", [], []],
  ])("returns %s", (_, lines, want) => {
    expect(numberColumns(lines)).toEqual(want);
  });
});
