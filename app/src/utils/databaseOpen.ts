import type { DbTarget } from "../api/database";
import { storageGetJSON, storageSetJSON } from "./storage";

/** The text files the Database panel opens, each as a table. */
export const CSV_EXTENSIONS = [".csv", ".tsv"];

/** The file extensions the Database panel offers to open. */
export const DB_EXTENSIONS = [".db", ".sqlite", ".sqlite3", ".db3", ...CSV_EXTENSIONS];

/** The event a Database pane listens for to show the database just opened. */
export const DATABASE_OPEN_EVENT = "loop:open-database";

export interface DatabaseOpenDetail {
  channelId: string;
  target: DbTarget;
}

const MAX_RECENTS = 10;

/** Whether relPath names a file the Database panel opens. */
export function isDatabasePath(relPath: string): boolean {
  const lower = relPath.toLowerCase();
  return DB_EXTENSIONS.some((ext) => lower.endsWith(ext));
}

/** A database's place in the panel's lists. */
export function targetKey(t: DbTarget): string {
  return `${t.root}:${t.path}`;
}

function recentsKey(channelId: string): string {
  return `loop:db-recents:${channelId}`;
}

/** The channel's recently opened databases, the latest first. */
export function recentDatabases(channelId: string): DbTarget[] {
  return storageGetJSON<DbTarget[]>(recentsKey(channelId)) ?? [];
}

/** Puts target first in the channel's recent databases. */
export function rememberDatabase(channelId: string, target: DbTarget): DbTarget[] {
  const rest = recentDatabases(channelId).filter((t) => targetKey(t) !== targetKey(target));
  const next = [target, ...rest].slice(0, MAX_RECENTS);
  storageSetJSON(recentsKey(channelId), next);
  return next;
}

/** Drops target from the channel's recent databases, as one that's gone. */
export function forgetDatabase(channelId: string, target: DbTarget): DbTarget[] {
  const next = recentDatabases(channelId).filter((t) => targetKey(t) !== targetKey(target));
  storageSetJSON(recentsKey(channelId), next);
  return next;
}

/**
 * Opens the database in the channel's Database pane: it becomes the latest
 * recent one, which a pane that's still to mount opens, the layout shows
 * the pane, beside the pane of anchorPanel if it adds one, and a pane
 * that's mounted switches to it.
 */
export function openDatabase(channelId: string, target: DbTarget, anchorPanel: string, events: EventTarget = window): void {
  rememberDatabase(channelId, target);
  events.dispatchEvent(new CustomEvent("loop:open-panel", { detail: { channelId, panel: "database", anchorPanel } }));
  events.dispatchEvent(new CustomEvent<DatabaseOpenDetail>(DATABASE_OPEN_EVENT, { detail: { channelId, target } }));
}
