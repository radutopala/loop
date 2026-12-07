// File-path detection and async validation for chat messages.
//
// `findCandidatePaths` extracts plausible file paths from a string. Validation
// happens via `validatePaths`, which batches HEAD-style checks against the loop
// fs and caches the answers per channel. Subscribers (e.g. <FileLink/>) call
// `getValidationStatus` to render conditionally and `subscribe` to update once
// the result lands.

import { checkContainerFilesExist, checkFilesExist } from "../api/files";

export interface FileLinkTarget {
  rootIndex: number;
  relPath: string;
  /** Set when the file is in an agent container, not under a root: it
   * opens read-only from there. */
  container?: { id: string; path: string };
}

export interface ParsedCandidate {
  /** The raw path token as it appears in the source text, without any line suffix. */
  raw: string;
  /** Optional 1-based line number parsed from a trailing `:N` suffix. */
  line: number | null;
  /** The last line of a `:N-M` range, else null. */
  endLine: number | null;
  /** Position of `raw` in the original input string. */
  start: number;
  /** Length of the entire matched token (including the optional `:N` or `:N-M` suffix). */
  length: number;
}

// File path heuristic. Matches:
//   - relative paths with at least one `/` and a file extension (src/foo.ts)
//   - absolute paths starting with `/` (e.g. /Users/.../file.go)
//   - absolute paths of two or more segments without an extension
//     (/tmp/out1202), when the last doesn't end in "."
// Optional `:NNN` (or `:LNNN`) line suffix is captured separately so callers can jump;
// a range (`:NNN-MMM`) stays in the link and jumps to its first line.
//
// Notes:
//   - Two-segment minimum prevents matching common URLs ("foo.com")
//   - Limit chars to filename-safe set (no spaces / quotes / parens)
//   - Trailing punctuation (".", ",", ")", "]", "'", '"', ";", ":") is excluded
//   - A match never starts right after `/`, `.` or a word char, so a path
//     inside a URL (https://host/a/b.txt) isn't taken
const PATH_REGEX = /(?<![\w./])((?:\/|(?:[\w.\-+@]+\/)+)[\w.\-+@]+(?:\/[\w.\-+@]+)*\.[a-zA-Z0-9]{1,8}|\/[\w.\-+@]+(?:\/[\w.\-+@]+)*\/[\w.\-+@]*[\w\-+@])(?::L?(\d+)(?:-L?(\d+))?)?(?![\w/])/g;

export function findCandidatePaths(text: string): ParsedCandidate[] {
  const out: ParsedCandidate[] = [];
  if (!text) return out;
  PATH_REGEX.lastIndex = 0;
  for (;;) {
    const m = PATH_REGEX.exec(text);
    if (!m) break;
    // Group 1 is required by the regex, so it's always a non-empty match.
    const raw = m[1]!;
    const lineStr = m[2];
    const endStr = m[3];
    out.push({
      raw,
      line: lineStr ? parseInt(lineStr, 10) : null,
      endLine: endStr ? parseInt(endStr, 10) : null,
      start: m.index,
      length: m[0].length,
    });
  }
  return out;
}

// A code span that is a path and nothing else: relative or absolute, with a
// file extension or absolute of two or more segments, and an optional :line
// (or :Lline, and :column). Unlike text, a bare name (`README.md`) counts
// too: the backticks already mark it as a name.
const CODE_PATH_REGEX = /^(\/?(?:[\w.\-+@]+\/)*[\w.\-+@]+\.[a-zA-Z0-9]{1,8}|\/[\w.\-+@]+(?:\/[\w.\-+@]+)+)(?::L?(\d+)(?::\d+)?)?$/;

/** The file an inline code span names, with its line, when the span is a
 *  path and nothing else; null otherwise. */
export function codeSpanPath(code: string): { path: string; line: number | null } | null {
  const m = code.trim().match(CODE_PATH_REGEX);
  if (!m) return null;
  return { path: m[1]!, line: m[2] ? parseInt(m[2], 10) : null };
}

/** The file a markdown link's href points at, with the line it names:
 *  path:12, path#L12 (or #L12-L20), file:///path, or, with none of those,
 *  a label ending in :12. Null for a link with another scheme, an anchor,
 *  or nothing. */
export function markdownFileTarget(href: string, label: string): { path: string; line: number | null } | null {
  let h = href.trim();
  if (/^file:\/\//i.test(h)) {
    try {
      h = decodeURIComponent(h.slice("file://".length));
    } catch {
      return null;
    }
  } else if (/^[a-z][a-z0-9+.-]*:/i.test(h)) {
    return null;
  }
  let line: number | null = null;
  const anchor = h.match(/#L(\d+)(?:-L?\d+)?$/);
  if (anchor) {
    h = h.slice(0, anchor.index);
    line = parseInt(anchor[1]!, 10);
  } else {
    const suffix = h.match(/:(\d+)(?::\d+)?$/);
    if (suffix) {
      h = h.slice(0, suffix.index);
      line = parseInt(suffix[1]!, 10);
    }
  }
  if (!h || h.startsWith("#")) return null;
  if (line === null) {
    const fromLabel = label.match(/:(\d+)(?::\d+)?$/);
    if (fromLabel) line = parseInt(fromLabel[1]!, 10);
  }
  return { path: h, line };
}

// A `cd <dir>` starting a shell command: at the start, after a newline, or
// after `&&`, `||`, `;` or `|`. The dir may be quoted.
const CD_REGEX = /(?:^|[\n;&|(])\s*cd\s+(?:"([^"]+)"|'([^']+)'|([^\s;&|)]+))/g;

/** Where each `cd` to an absolute directory in a shell command takes it,
 * by the offset the `cd` ends at; a `cd` to a relative directory moves on
 * from the one before it, when there is one. */
export function commandDirs(command: string): { end: number; dir: string }[] {
  const out: { end: number; dir: string }[] = [];
  CD_REGEX.lastIndex = 0;
  for (;;) {
    const m = CD_REGEX.exec(command);
    if (!m) break;
    // One of the three alternatives always matches.
    const arg = (m[1] ?? m[2] ?? m[3])!.replace(/\/+$/, "");
    const prev = out[out.length - 1]?.dir;
    const dir = arg.startsWith("/") ? arg : prev && arg && !arg.startsWith("~") && !arg.startsWith("$") ? joinPath(prev, arg) : null;
    if (dir) out.push({ end: m.index + m[0].length, dir });
  }
  return out;
}

/** The path to check for raw: as written when absolute or no `cd` comes
 * before it, else joined to the dir the last `cd` before it moved to. */
export function pathInDir(raw: string, start: number, dirs: { end: number; dir: string }[]): string {
  if (raw.startsWith("/")) return raw;
  let dir: string | null = null;
  for (const d of dirs) if (d.end <= start) dir = d.dir;
  return dir ? joinPath(dir, raw) : raw;
}

function joinPath(dir: string, rel: string): string {
  const parts = dir.split("/");
  for (const seg of rel.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (parts.length > 1) parts.pop();
    } else parts.push(seg);
  }
  return parts.join("/") || "/";
}

// ── Per-channel validation cache ──
//
// A path shown in a message an agent run wrote is looked up in the channel's
// roots first, then, when absolute, in the container the run ran in. Such
// paths are cached apart from the same path with no container.

type Status = { kind: "unknown" } | { kind: "pending" } | { kind: "valid"; target: FileLinkTarget } | { kind: "invalid" };

interface ChannelCache {
  statuses: Map<string, Status>;
  // How many links on screen show each key.
  shown: Map<string, number>;
  pending: Set<string>;
  flushTimer: ReturnType<typeof setTimeout> | null;
  listeners: Set<() => void>;
}

const channelCaches = new Map<string, ChannelCache>();
const FLUSH_DELAY_MS = 50;
const BATCH_LIMIT = 100;

// A container id holds no newline, so the key splits back unambiguously.
function cacheKey(raw: string, containerId: string): string {
  return containerId ? `${containerId}\n${raw}` : raw;
}

function splitKey(key: string): { containerId: string; raw: string } {
  const i = key.indexOf("\n");
  return i < 0 ? { containerId: "", raw: key } : { containerId: key.slice(0, i), raw: key.slice(i + 1) };
}

function getCache(channelId: string): ChannelCache {
  let c = channelCaches.get(channelId);
  if (!c) {
    c = { statuses: new Map(), shown: new Map(), pending: new Set(), flushTimer: null, listeners: new Set() };
    channelCaches.set(channelId, c);
  }
  return c;
}

export function getValidationStatus(channelId: string, raw: string, containerId = ""): Status {
  const c = getCache(channelId);
  return c.statuses.get(cacheKey(raw, containerId)) ?? { kind: "unknown" };
}

export function subscribe(channelId: string, listener: () => void): () => void {
  const c = getCache(channelId);
  c.listeners.add(listener);
  return () => c.listeners.delete(listener);
}

function notify(c: ChannelCache) {
  for (const l of c.listeners) l();
}

function requestKey(channelId: string, key: string): void {
  const c = getCache(channelId);
  if (c.statuses.has(key)) return;
  c.statuses.set(key, { kind: "pending" });
  c.pending.add(key);
  if (c.flushTimer) return;
  c.flushTimer = setTimeout(() => flush(channelId), FLUSH_DELAY_MS);
}

export function requestValidation(channelId: string, raw: string, containerId = ""): void {
  requestKey(channelId, cacheKey(raw, containerId));
}

/** Marks raw as shown by a link on screen, until the returned release
 * runs; revalidateMissing checks only paths that are shown. */
export function retain(channelId: string, raw: string, containerId = ""): () => void {
  const c = getCache(channelId);
  const key = cacheKey(raw, containerId);
  c.shown.set(key, (c.shown.get(key) ?? 0) + 1);
  return () => {
    const n = (c.shown.get(key) ?? 1) - 1;
    if (n > 0) c.shown.set(key, n);
    else c.shown.delete(key);
  };
}

/** Checks again the shown paths that weren't found: a tool that just ran
 * may have made them. */
export function revalidateMissing(channelId: string): void {
  const c = channelCaches.get(channelId);
  if (!c) return;
  for (const key of c.shown.keys()) {
    if (c.statuses.get(key)?.kind !== "invalid") continue;
    c.statuses.delete(key);
    requestKey(channelId, key);
  }
}

async function flush(channelId: string) {
  const c = getCache(channelId);
  c.flushTimer = null;
  if (c.pending.size === 0) return;

  const batch = Array.from(c.pending).slice(0, BATCH_LIMIT);
  for (const p of batch) c.pending.delete(p);

  const keys = batch.map((key) => ({ key, ...splitKey(key) }));
  const rootHits = new Map<string, FileLinkTarget>();
  try {
    const results = await checkFilesExist(channelId, [...new Set(keys.map((k) => k.raw))]);
    for (const r of results) {
      if (r.exists && r.rel_path !== undefined && r.root_index !== undefined) rootHits.set(r.path, { rootIndex: r.root_index, relPath: r.rel_path });
    }
  } catch {
    // Every path is missing from the roots; container paths are still checked.
  }
  const byContainer = new Map<string, typeof keys>();
  for (const k of keys) {
    const target = rootHits.get(k.raw);
    if (target) {
      c.statuses.set(k.key, { kind: "valid", target });
    } else if (k.containerId && k.raw.startsWith("/")) {
      byContainer.set(k.containerId, [...(byContainer.get(k.containerId) ?? []), k]);
    } else {
      c.statuses.set(k.key, { kind: "invalid" });
    }
  }
  await Promise.all(
    Array.from(byContainer, async ([containerId, ks]) => {
      let found = new Set<string>();
      try {
        const results = await checkContainerFilesExist(
          channelId,
          containerId,
          ks.map((k) => k.raw),
        );
        found = new Set(results.filter((r) => r.exists).map((r) => r.path));
      } catch {
        // The container is gone: its paths stay plain text.
      }
      for (const k of ks) {
        c.statuses.set(k.key, found.has(k.raw) ? { kind: "valid", target: { rootIndex: 0, relPath: k.raw, container: { id: containerId, path: k.raw } } } : { kind: "invalid" });
      }
    }),
  );
  notify(c);

  if (c.pending.size > 0) {
    c.flushTimer = setTimeout(() => flush(channelId), FLUSH_DELAY_MS);
  }
}

// Test/dev hook to drop cache state for a specific channel.
export function resetFileLinkCache(channelId?: string): void {
  if (channelId === undefined) {
    channelCaches.clear();
    return;
  }
  channelCaches.delete(channelId);
}
