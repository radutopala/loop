import { storageGetJSON, storageSetJSON } from "../../utils/storage";

/**
 * Keeps the workspace root a pane (a shell or the Git panel) has selected, per
 * channel and pane, so it survives the remount that switching channels or
 * views does. Only a non-primary root is stored: root 0 is the default.
 */
export const PANE_ROOT_KEY = "loop-pane-root";

function paneKey(channelId: string, paneId: string): string {
  return `${channelId}:${paneId}`;
}

export function loadPaneRoot(channelId: string | null | undefined, paneId: string | undefined): number {
  if (!channelId || !paneId) return 0;
  const saved = storageGetJSON<Record<string, unknown>>(PANE_ROOT_KEY)?.[paneKey(channelId, paneId)];
  return typeof saved === "number" && Number.isInteger(saved) && saved > 0 ? saved : 0;
}

export function savePaneRoot(channelId: string | null | undefined, paneId: string | undefined, rootIndex: number): void {
  if (!channelId || !paneId) return;
  const all = storageGetJSON<Record<string, number>>(PANE_ROOT_KEY) ?? {};
  const key = paneKey(channelId, paneId);
  if (rootIndex > 0) all[key] = rootIndex;
  else if (key in all) delete all[key];
  else return;
  storageSetJSON(PANE_ROOT_KEY, all);
}
