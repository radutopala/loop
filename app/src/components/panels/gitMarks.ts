import { useEffect, useRef, useState } from "react";
import { type FileEntry, fetchGitStatus, type GitMark, type RootEntry } from "../../api/files";
import type { ColorPalette } from "../../theme";

/** How often the tree asks git again while it shows. */
export const GIT_STATUS_POLL_MS = 5000;
/** How long after a listing changes the tree asks git again. */
export const GIT_STATUS_DEBOUNCE_MS = 300;

/** One root's git status, ready for the tree's lookups. */
export interface GitIndex {
  /** Files git reports one by one. */
  files: Map<string, GitMark>;
  /** Dirs git reports whole (untracked or ignored), without the "/". */
  wholeDirs: Map<string, GitMark>;
  /** Dirs with a change somewhere below them; ignored files don't count. */
  changedDirs: Set<string>;
}

/** What the tree shows on a row: the file's mark, or for a dir only that
 * something below it changed. */
export interface RowMark {
  mark?: GitMark;
  changed?: boolean;
}

export const EMPTY_GIT_INDEX: GitIndex = { files: new Map(), wholeDirs: new Map(), changedDirs: new Set() };

export function indexGitStatus(status: Record<string, GitMark>): GitIndex {
  const index: GitIndex = { files: new Map(), wholeDirs: new Map(), changedDirs: new Set() };
  for (const [path, mark] of Object.entries(status)) {
    const whole = path.endsWith("/");
    const rel = whole ? path.slice(0, -1) : path;
    if (whole) index.wholeDirs.set(rel, mark);
    else index.files.set(rel, mark);
    if (mark === "I") continue;
    const parts = rel.split("/");
    for (let i = 1; i < parts.length; i++) index.changedDirs.add(parts.slice(0, i).join("/"));
  }
  return index;
}

/** The mark of the row at rel: its own, else that of a dir git reports
 * whole around it, else, for a dir, whether anything below it changed. */
export function rowMark(index: GitIndex, rel: string, isDir: boolean): RowMark {
  const own = index.files.get(rel);
  if (own) return { mark: own };
  if (index.wholeDirs.size > 0) {
    for (let at = rel; at; at = at.includes("/") ? at.slice(0, at.lastIndexOf("/")) : "") {
      const whole = index.wholeDirs.get(at);
      if (whole) return { mark: whole };
    }
  }
  return isDir && index.changedDirs.has(rel) ? { changed: true } : {};
}

/** The colour a mark gives a row's name and letter. */
export function markColor(mark: GitMark | undefined, colors: ColorPalette): string | undefined {
  switch (mark) {
    case "M":
    case "R":
      return colors.warning;
    case "A":
    case "U":
      return colors.diffAddText;
    case "D":
    case "C":
      return colors.diffDelText;
    case "I":
      return colors.textDim;
    default:
      return undefined;
  }
}

/** What each mark means, for the letter's hover. */
export const MARK_LABEL: Record<GitMark, string> = {
  M: "Modified",
  A: "Added",
  R: "Renamed",
  D: "Deleted",
  U: "Untracked",
  C: "Conflicted",
  I: "Ignored",
};

/**
 * The git status of every root, by root index. It loads as the tree shows,
 * then again every GIT_STATUS_POLL_MS and shortly after a listing changes
 * (a file made, renamed or deleted). A root outside git, or a failed load,
 * has no marks.
 */
export function useGitStatus(channelId: string, roots: RootEntry[], dirContents: Map<string, FileEntry[]>): Map<number, GitIndex> {
  const [indexes, setIndexes] = useState<Map<number, GitIndex>>(() => new Map());
  const rootKey = roots.map((r) => r.index).join(",");
  // Set by the loading effect, which runs before any listing change.
  const loadRef = useRef<(() => void) | undefined>(undefined);

  useEffect(() => {
    const ctrl = new AbortController();
    const indices = rootKey ? rootKey.split(",").map(Number) : [0];
    let pending = false;
    const load = () => {
      if (pending) return;
      pending = true;
      Promise.all(
        indices.map((i) =>
          fetchGitStatus(channelId, i, ctrl.signal).then(
            (s) => [i, indexGitStatus(s)] as const,
            () => [i, EMPTY_GIT_INDEX] as const,
          ),
        ),
      ).then((entries) => {
        pending = false;
        if (!ctrl.signal.aborted) setIndexes(new Map(entries));
      });
    };
    loadRef.current = load;
    load();
    const timer = setInterval(load, GIT_STATUS_POLL_MS);
    return () => {
      ctrl.abort();
      clearInterval(timer);
    };
  }, [channelId, rootKey]);

  // A changed listing: something was made, moved or removed.
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    const timer = setTimeout(() => loadRef.current!(), GIT_STATUS_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [dirContents]);

  return indexes;
}
