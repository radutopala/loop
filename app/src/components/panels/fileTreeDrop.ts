import { createDir, fetchFiles, uploadFile } from "../../api/files";
import { copyName } from "../../hooks/editorPaths";
import { makePathKey, parsePathKey } from "./EditorFileTree";

/** The drag data type a tree row carries: JSON of a TreeDragSource. */
export const TREE_DRAG_TYPE = "application/x-loop-tree-path";

export interface TreeDragSource {
  pathKey: string;
  isDir: boolean;
}

/** Most copies a dropped name is tried with before giving up. */
const MAX_DROP_SUFFIX = 100;

/** The dir a drop over row lands in: the root, the dir, or a file's own dir. */
export function dropDirKey(row: HTMLElement): string {
  if (row.dataset.testid === "file-tree-root") return makePathKey(Number(row.dataset.root), "");
  const pathKey = row.dataset.path as string;
  if (row.dataset.dir !== undefined) return pathKey;
  const { rootIndex, relativePath } = parsePathKey(pathKey);
  const slash = relativePath.lastIndexOf("/");
  return makePathKey(rootIndex, slash < 0 ? "" : relativePath.slice(0, slash));
}

/** The tree row an event happened on, if any. */
export function treeRowOf(target: EventTarget | null): HTMLElement | null {
  return target instanceof Element ? target.closest<HTMLElement>('[data-testid="file-tree-entry"], [data-testid="file-tree-root"]') : null;
}

/** Reads the tree row a drag carries, if it carries one. */
export function readDragSource(dt: DataTransfer): TreeDragSource | null {
  const raw = dt.getData(TREE_DRAG_TYPE);
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as TreeDragSource;
    return typeof v.pathKey === "string" ? { pathKey: v.pathKey, isDir: !!v.isDir } : null;
  } catch {
    return null;
  }
}

export type DropPlan = { kind: "none" } | { kind: "move"; to: string } | { kind: "copy" } | { kind: "error"; message: string };

/** What dropping source into the dir destDirKey does: a move within its
 * root, else (another root, or copy asked for) a copy. A dir can't go
 * into one of its own dirs; a drop onto itself or its own dir does nothing. */
export function planTreeDrop(source: TreeDragSource, destDirKey: string, copy: boolean): DropPlan {
  const src = parsePathKey(source.pathKey);
  const dest = parsePathKey(destDirKey);
  const sameRoot = src.rootIndex === dest.rootIndex;
  if (sameRoot && source.isDir && dest.relativePath === src.relativePath) return { kind: "none" };
  if (sameRoot && source.isDir && dest.relativePath.startsWith(`${src.relativePath}/`)) {
    return { kind: "error", message: "Can't move a folder into itself" };
  }
  if (copy || !sameRoot) return { kind: "copy" };
  const name = src.relativePath.split("/").pop() as string;
  const to = dest.relativePath ? `${dest.relativePath}/${name}` : name;
  return to === src.relativePath ? { kind: "none" } : { kind: "move", to };
}

/** What was dropped from the desktop: files with their paths inside the
 * drop, and every dir, so empty ones arrive too. */
export interface DroppedItems {
  files: { path: string; file: File }[];
  dirs: string[];
}

/** Reads a desktop drop, walking into dropped folders. The entries must be
 * taken while the drop event runs; the walk may finish later. */
export function readDroppedItems(dt: DataTransfer): Promise<DroppedItems> {
  const entries: FileSystemEntry[] = [];
  const loose: File[] = [];
  for (const item of Array.from(dt.items)) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry?.();
    if (entry) entries.push(entry);
    else {
      const file = item.getAsFile();
      if (file) loose.push(file);
    }
  }
  const out: DroppedItems = { files: loose.map((file) => ({ path: file.name, file })), dirs: [] };
  return Promise.all(entries.map((e) => walkEntry(e, e.name, out))).then(() => out);
}

function walkEntry(entry: FileSystemEntry, path: string, out: DroppedItems): Promise<void> {
  if (entry.isFile) {
    return new Promise((resolve, reject) =>
      (entry as FileSystemFileEntry).file((file) => {
        out.files.push({ path, file });
        resolve();
      }, reject),
    );
  }
  out.dirs.push(path);
  const reader = (entry as FileSystemDirectoryEntry).createReader();
  // readEntries hands out a dir in batches, until an empty one.
  const readAll = (): Promise<void> =>
    new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject)).then((batch) =>
      batch.length === 0 ? undefined : Promise.all(batch.map((e) => walkEntry(e, `${path}/${e.name}`, out))).then(readAll),
    );
  return readAll();
}

/**
 * Uploads a desktop drop into the dir destDirKey. Each top-level name taken
 * there gets " copy", " copy 2" and so on, as a paste does; nothing is
 * overwritten. Resolves with the key of the last top-level item made.
 */
export async function uploadDropped(channelId: string, destDirKey: string, dropped: DroppedItems): Promise<string | null> {
  const { rootIndex, relativePath: destRel } = parsePathKey(destDirKey);
  const at = (p: string) => (destRel ? `${destRel}/${p}` : p);
  const taken = new Set((await fetchFiles(channelId, destRel || ".", rootIndex)).map((e) => e.name));
  const dirTops = new Set(dropped.dirs.filter((d) => !d.includes("/")));
  const renamed = new Map<string, string>();
  const topOf = (p: string) => (p.includes("/") ? p.slice(0, p.indexOf("/")) : p);
  for (const top of new Set([...dropped.dirs, ...dropped.files.map((f) => f.path)].map(topOf))) {
    let name = top;
    for (let n = 1; taken.has(name) && n <= MAX_DROP_SUFFIX; n++) name = copyName(top, n, dirTops.has(top));
    taken.add(name);
    renamed.set(top, name);
  }
  const place = (p: string) => {
    const top = topOf(p);
    return at(`${renamed.get(top)}${p.slice(top.length)}`);
  };
  for (const dir of dropped.dirs) await createDir(channelId, place(dir), rootIndex);
  for (const { path, file } of dropped.files) await uploadFile(channelId, place(path), file, rootIndex);
  const last = [...renamed.values()].pop();
  return last === undefined ? null : makePathKey(rootIndex, at(last));
}
