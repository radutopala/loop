import { describe, expect, it } from "vitest";
import { matchMemoryFiles, memoryFileLabel } from "./memorySearch";

const files = [
  { file_path: "/home/u/.claude/projects/p/memory/zeta.md", dir_path: "/p" },
  { file_path: "/home/u/.claude/projects/p/memory/Alpha_notes.md", dir_path: "/p" },
  { file_path: "/home/u/dev/p/CLAUDE.md", dir_path: "/p" },
];

describe("matchMemoryFiles", () => {
  it.each([
    ["an empty query", "  ", null],
    ["a word, ignoring case, in path order", "MEMORY", [files[1]!.file_path, files[0]!.file_path]],
    ["every word", "memory alpha", [files[1]!.file_path]],
    ["no file", "nope", []],
  ])("matches %s", (_name, query, want) => {
    const got = matchMemoryFiles(files, query);
    expect(got === null ? null : got.map((f) => f.file_path)).toEqual(want);
  });
});

describe("memoryFileLabel", () => {
  it.each([
    ["/home/u/.claude/projects/p/memory/a.md", { name: "a.md", where: "p/memory" }],
    ["/CLAUDE.md", { name: "CLAUDE.md", where: "" }],
  ])("labels %s", (path, want) => {
    expect(memoryFileLabel(path)).toEqual(want);
  });
});
