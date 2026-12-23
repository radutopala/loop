import type { Channel } from "../../types";

// The sidebar's Recent section lists sessions (channels and threads alike)
// above the channel tree, newest first, so a running agent or one waiting on
// the user is visible however deep it sits in the tree: an active session
// counts as active now, so it tops the list.

/** How far back Recent looks. */
export const RECENT_WINDOW_MS = 48 * 60 * 60 * 1000;

const TASK_PREFIX = /^(\[ephemeral] )?(🧵 |⏱ )?/;

/** Whether a thread is one a scheduled task created for its output. */
export function isTaskThread(channel: Channel): boolean {
  return !!channel.task_id;
}

/** A session's name as the sidebar shows it: task threads lose their marker prefix. */
export function sessionName(channel: Channel): string {
  if (/^(\[ephemeral] )?(🧵 |⏱ )?task #/.test(channel.name)) return channel.name.replace(TASK_PREFIX, "");
  return channel.name || channel.dir_path?.split("/").pop() || channel.id;
}

/** The sidebar's search, split into its tag:x filters and its free text. */
export interface SessionSearch {
  /** Tags a session must all carry, lowercased and without a leading '#'. */
  tags: string[];
  /** The rest of the query, lowercased. */
  text: string;
}

const TAG_TOKEN = /^tag:#?(.*)$/i;

/** Splits a search like "tag:web tag:api login" into its tags and its text. */
export function parseSearch(query: string): SessionSearch {
  const tags: string[] = [];
  const words: string[] = [];
  for (const token of query.trim().split(/\s+/)) {
    const tag = TAG_TOKEN.exec(token);
    if (tag) {
      // A bare "tag:" is one still being typed: it filters nothing yet.
      if (tag[1]) tags.push(tag[1].toLowerCase());
    } else if (token) {
      words.push(token);
    }
  }
  return { tags, text: words.join(" ").toLowerCase() };
}

/** Whether a search filters anything. */
export function isSearching(query: string): boolean {
  const { tags, text } = parseSearch(query);
  return tags.length > 0 || !!text;
}

/** The fewest characters of an ID a search matches, so short words don't hit random IDs. */
const MIN_ID_SEARCH = 6;

/** Whether a search's text is a session's ID, or the start of it. */
export function matchesId(channel: Channel, query: string): boolean {
  const { text } = parseSearch(query);
  return text.length >= MIN_ID_SEARCH && channel.id.toLowerCase().startsWith(text);
}

/**
 * Whether a session matches the sidebar's search: it carries every tag:x the
 * search names, and the rest of the search is in its name, description,
 * ticket URL, branch, its PR/MR's title or reference (#12, !12 for a merge
 * request), or the context given (where the session lives), or starts its ID.
 */
export function matchesSearch(channel: Channel, query: string, context = ""): boolean {
  const { tags, text } = parseSearch(query);
  if (!tags.every((t) => channel.tags?.includes(t))) return false;
  if (!text || matchesId(channel, query)) return true;
  const pr = channel.pr_number ? `${channel.pr_kind === "mr" ? "!" : "#"}${channel.pr_number}` : "";
  const branch = channel.branch === "HEAD" ? "" : channel.branch;
  return [sessionName(channel), channel.description, channel.ticket_url, branch, pr, channel.pr_title, context].some((f) => !!f && f.toLowerCase().includes(text));
}

/** Where a thread lives: its ancestors' names, outermost first. Empty for a top-level channel. */
export function sessionContext(channel: Channel, byId: Map<string, Channel>): string {
  const names: string[] = [];
  const seen = new Set<string>([channel.id]);
  let parent = byId.get(channel.parent_id);
  while (parent && !seen.has(parent.id)) {
    seen.add(parent.id);
    names.unshift(sessionName(parent));
    parent = byId.get(parent.parent_id);
  }
  return names.join(" › ");
}

/** Channels the tree shows at all: top-level ones need a name or a dir. */
function listed(channel: Channel): boolean {
  return !!channel.parent_id || !!channel.name || !!channel.dir_path;
}

/**
 * The sessions that top Recent: those holding an agent or review on the
 * user (an approval, a question, a plan, a ready review), then those with an
 * agent or a review running. A container that's only idling doesn't count:
 * nothing is happening in it, and neither does a PR waiting on a CI fix, a
 * conflict or review comments, which can sit for days.
 */
export function activeSessions(channels: Channel[], isRunning: (id: string) => boolean, held: (id: string) => boolean): Channel[] {
  const waiting: Channel[] = [];
  const running: Channel[] = [];
  for (const c of channels) {
    if (!listed(c)) continue;
    if (held(c.id)) waiting.push(c);
    else if (isRunning(c.id)) running.push(c);
  }
  return [...waiting, ...running];
}

/**
 * The Recent section: sessions active within the window, newest first.
 */
export function recentSessions(channels: Channel[], lastActivity: (channel: Channel) => number | undefined, now: number, windowMs = RECENT_WINDOW_MS): Channel[] {
  return channels
    .filter(listed)
    .map((c) => ({ c, at: lastActivity(c) ?? 0 }))
    .filter(({ at }) => at > 0 && now - at <= windowMs)
    .sort((a, b) => b.at - a.at)
    .map(({ c }) => c);
}

/**
 * A compact age: "now", "5m", "30h", "3d". Hours cover Recent's whole
 * window, so its rows never collapse into the same "1d".
 */
export function relativeTime(ms: number): string {
  const min = Math.floor(Math.max(0, ms) / 60_000);
  if (min < 1) return "now";
  if (min < 60) return `${min}m`;
  const h = Math.floor(min / 60);
  if (h < RECENT_WINDOW_MS / 3_600_000) return `${h}h`;
  return `${Math.floor(h / 24)}d`;
}
