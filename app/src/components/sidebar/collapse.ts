import { useCallback, useState } from "react";
import { storageGetJSON, storageSetJSON } from "../../utils/storage";

// The tree rows the user collapsed, by channel id, so a folded project stays
// folded across reloads. Client-side only, like the channel order.
export const COLLAPSED_STORAGE_KEY = "loop-sidebar-collapsed";

function loadCollapsed(): string[] {
  const ids = storageGetJSON<unknown>(COLLAPSED_STORAGE_KEY);
  return Array.isArray(ids) ? ids.filter((id): id is string => typeof id === "string") : [];
}

function storeCollapsed(id: string, collapsed: boolean): void {
  const ids = loadCollapsed().filter((x) => x !== id);
  if (collapsed) ids.push(id);
  storageSetJSON(COLLAPSED_STORAGE_KEY, ids);
}

/** Drops the ids of rows that no longer exist, e.g. deleted threads. */
export function pruneCollapsed(known: ReadonlySet<string>): void {
  const ids = loadCollapsed();
  const kept = ids.filter((id) => known.has(id));
  if (kept.length !== ids.length) storageSetJSON(COLLAPSED_STORAGE_KEY, kept);
}

/** Whether a tree row is collapsed, remembered across reloads. */
export function useCollapsed(id: string): [boolean, (collapsed: boolean) => void] {
  const [collapsed, setState] = useState(() => loadCollapsed().includes(id));
  const set = useCallback(
    (next: boolean) => {
      setState(next);
      storeCollapsed(id, next);
    },
    [id],
  );
  return [collapsed, set];
}
