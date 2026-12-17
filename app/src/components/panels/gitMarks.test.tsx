import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type FileEntry, fetchGitStatus, type GitMark, type RootEntry } from "../../api/files";
import { darkColors } from "../../theme";
import { EMPTY_GIT_INDEX, GIT_STATUS_DEBOUNCE_MS, GIT_STATUS_POLL_MS, indexGitStatus, MARK_LABEL, markColor, rowMark, useGitStatus } from "./gitMarks";

vi.mock("../../api/files", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/files")>()),
  fetchGitStatus: vi.fn(),
}));

describe("indexGitStatus and rowMark", () => {
  const index = indexGitStatus({ "src/a.ts": "M", "src/deep/b.ts": "A", "build/": "I", "new/": "U", "x.log": "I", "top.go": "D" });

  it.each([
    ["a file's own mark", "src/a.ts", false, { mark: "M" }],
    ["a dir with changes below", "src", true, { changed: true }],
    ["a dir with changes deeper down", "src/deep", true, { changed: true }],
    ["a dir git reports whole", "build", true, { mark: "I" }],
    ["a file inside a whole dir", "new/sub/c.txt", false, { mark: "U" }],
    ["an ignored file", "x.log", false, { mark: "I" }],
    ["a clean file", "src/c.ts", false, {}],
    ["a clean dir", "docs", true, {}],
    ["a file named like a changed dir", "src", false, {}],
  ])("gives %s", (_name, rel, isDir, want) => {
    expect(rowMark(index, rel, isDir)).toEqual(want);
  });

  it("doesn't count ignored paths as changes", () => {
    const only = indexGitStatus({ "a/b.log": "I", "c/": "I" });
    expect(only.changedDirs.size).toBe(0);
    expect(rowMark(only, "a", true)).toEqual({});
  });

  it("gives nothing without a status", () => {
    expect(rowMark(EMPTY_GIT_INDEX, "a", false)).toEqual({});
  });
});

describe("markColor", () => {
  it.each([
    ["M", darkColors.warning],
    ["R", darkColors.warning],
    ["A", darkColors.diffAddText],
    ["U", darkColors.diffAddText],
    ["D", darkColors.diffDelText],
    ["C", darkColors.diffDelText],
    ["I", darkColors.textDim],
    [undefined, undefined],
  ] as [GitMark | undefined, string | undefined][])("colours %s", (mark, want) => {
    expect(markColor(mark, darkColors)).toBe(want);
  });

  it("labels every mark", () => {
    expect(Object.keys(MARK_LABEL).sort()).toEqual(["A", "C", "D", "I", "M", "R", "U"]);
  });
});

describe("useGitStatus", () => {
  const roots: RootEntry[] = [
    { index: 0, path: "/w/a", name: "a" },
    { index: 1, path: "/w/b", name: "b" },
  ];
  beforeEach(() => {
    vi.useFakeTimers();
    vi.mocked(fetchGitStatus).mockReset();
  });
  afterEach(() => vi.useRealTimers());
  const flush = () => act(async () => {});

  it("loads every root, then again on the poll", async () => {
    vi.mocked(fetchGitStatus).mockImplementation((_ch, root) => (root === 1 ? Promise.reject(new Error("no")) : Promise.resolve({ "a.go": "M" })));
    const { result } = renderHook(() => useGitStatus("ch", roots, new Map()));
    await flush();
    expect(result.current.get(0)!.files.get("a.go")).toBe("M");
    expect(result.current.get(1)).toBe(EMPTY_GIT_INDEX);
    expect(fetchGitStatus).toHaveBeenCalledTimes(2);
    await act(async () => vi.advanceTimersByTime(GIT_STATUS_POLL_MS));
    expect(fetchGitStatus).toHaveBeenCalledTimes(4);
  });

  it("loads root 0 before the roots are known", async () => {
    vi.mocked(fetchGitStatus).mockResolvedValue({});
    renderHook(() => useGitStatus("ch", [], new Map()));
    await flush();
    expect(vi.mocked(fetchGitStatus).mock.calls.map((c) => c[1])).toEqual([0]);
  });

  it("asks again shortly after a listing changes, not on mount", async () => {
    vi.mocked(fetchGitStatus).mockResolvedValue({});
    const { rerender } = renderHook(({ contents }) => useGitStatus("ch", roots.slice(0, 1), contents), { initialProps: { contents: new Map<string, FileEntry[]>() } });
    await flush();
    await act(async () => vi.advanceTimersByTime(GIT_STATUS_DEBOUNCE_MS));
    expect(fetchGitStatus).toHaveBeenCalledTimes(1);
    rerender({ contents: new Map() });
    rerender({ contents: new Map() });
    await act(async () => vi.advanceTimersByTime(GIT_STATUS_DEBOUNCE_MS));
    expect(fetchGitStatus).toHaveBeenCalledTimes(2);
  });

  it("doesn't ask again while a load is out, and drops what lands after unmount", async () => {
    let resolve: (v: Record<string, GitMark>) => void = () => {};
    vi.mocked(fetchGitStatus).mockImplementation(() => new Promise((r) => (resolve = r)));
    const { result, unmount } = renderHook(() => useGitStatus("ch", roots.slice(0, 1), new Map()));
    await act(async () => vi.advanceTimersByTime(GIT_STATUS_POLL_MS));
    expect(fetchGitStatus).toHaveBeenCalledTimes(1);
    unmount();
    await act(async () => resolve({ "a.go": "M" }));
    expect(result.current.size).toBe(0);
  });

  it("does nothing on a listing change after unmount", async () => {
    vi.mocked(fetchGitStatus).mockResolvedValue({});
    const { rerender, unmount } = renderHook(({ contents }) => useGitStatus("ch", roots.slice(0, 1), contents), { initialProps: { contents: new Map<string, FileEntry[]>() } });
    await flush();
    rerender({ contents: new Map() });
    unmount();
    await act(async () => vi.advanceTimersByTime(GIT_STATUS_DEBOUNCE_MS));
    expect(fetchGitStatus).toHaveBeenCalledTimes(1);
  });
});
