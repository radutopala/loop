import type { Channel } from "../types";
import { storageGetJSON, storageRemove } from "./storage";

/** Where older versions of the app kept the sidebar order, before the daemon did. */
export const LEGACY_CHANNEL_ORDER_KEY = "loop-channel-order";
export const LEGACY_THREAD_ORDER_KEY = "loop-thread-order";

/**
 * Sorts sibling rows by their position, lowest first. The sort is stable, so
 * rows with the same position keep the daemon's order (by name).
 */
export function sortByPosition(channels: Channel[]): Channel[] {
  return [...channels].sort((a, b) => (a.position ?? 0) - (b.position ?? 0));
}

/**
 * Returns ids with source taken out and put at target's place, or null when
 * either isn't in the list or they're the same row.
 */
export function moveTo(ids: string[], source: string, target: string): string[] | null {
  const from = ids.indexOf(source);
  const to = ids.indexOf(target);
  if (from === -1 || to === -1 || from === to) return null;
  const next = [...ids];
  next.splice(from, 1);
  next.splice(to, 0, source);
  return next;
}

/** Sets each listed row's position to its index in ids. */
export function applyOrder(c: Channel, ids: string[]): Channel {
  const i = ids.indexOf(c.id);
  return i === -1 ? c : { ...c, position: i };
}

/**
 * The orders older versions of the app saved in localStorage, as the full
 * sibling list of each parent ("" for the top-level channels): the saved ids
 * that still exist under that parent first, in their saved order, then the
 * rest by position. Parents with nothing saved that still exists are left out.
 */
export function legacyOrders(channels: Channel[]): Map<string, string[]> {
  const saved = new Map<string, string[]>();
  const top = storageGetJSON<string[]>(LEGACY_CHANNEL_ORDER_KEY);
  if (Array.isArray(top)) saved.set("", top);
  const threads = storageGetJSON<Record<string, string[]>>(LEGACY_THREAD_ORDER_KEY);
  for (const [parent, ids] of Object.entries(threads ?? {})) {
    if (parent && Array.isArray(ids)) saved.set(parent, ids);
  }
  const orders = new Map<string, string[]>();
  for (const [parent, ids] of saved) {
    const siblings = sortByPosition(channels.filter((c) => c.parent_id === parent));
    const known = new Set(siblings.map((c) => c.id));
    const first = [...new Set(ids)].filter((id) => known.has(id));
    if (first.length === 0) continue;
    const placed = new Set(first);
    orders.set(parent, [...first, ...siblings.filter((c) => !placed.has(c.id)).map((c) => c.id)]);
  }
  return orders;
}

/**
 * Sends the orders older versions of the app saved in localStorage to the
 * daemon, once: the keys are removed when every order is saved, and kept
 * for the next launch to try again when one fails. Returns the orders sent.
 */
export async function uploadLegacyOrders(channels: Channel[], save: (parentId: string, ids: string[]) => Promise<void>): Promise<Map<string, string[]>> {
  const orders = legacyOrders(channels);
  await Promise.all([...orders].map(([parent, ids]) => save(parent, ids)));
  storageRemove(LEGACY_CHANNEL_ORDER_KEY);
  storageRemove(LEGACY_THREAD_ORDER_KEY);
  return orders;
}
