import type { MemoryFileInfo } from "../../api/loopApi";

/** Whether path holds every word of query, ignoring case. */
export function pathMatches(path: string, query: string): boolean {
  const lower = path.toLowerCase();
  return query
    .toLowerCase()
    .split(/\s+/)
    .every((w) => lower.includes(w));
}

/** The memory files whose path holds every word of query, ignoring case,
 * in path order; null while the query is empty. */
export function matchMemoryFiles(files: MemoryFileInfo[], query: string): MemoryFileInfo[] | null {
  if (!query.trim()) return null;
  return files.filter((f) => pathMatches(f.file_path, query)).sort((a, b) => a.file_path.localeCompare(b.file_path));
}

/** A memory file's name and where it is: the last two directories of its
 * absolute path. */
export function memoryFileLabel(path: string): { name: string; where: string } {
  const parts = path.split("/").filter(Boolean);
  // A memory file's path is absolute, so it has at least its name.
  const name = parts.pop() as string;
  return { name, where: parts.slice(-2).join("/") };
}
