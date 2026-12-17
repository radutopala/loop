import { apiFetch, getApiUrl } from "./api";

/** What a thread's sidebar pills show of its PR/MR's CI failure or merge conflict. */
export type PRAttention = "failed" | "fixing" | "conflict";

/** Why the watcher last acted as it did on a failure. */
export type PRReason =
  | "not_agent_commit"
  | "auto_fix_off"
  | "max_attempts"
  | "no_new_commit"
  | "same_failure"
  | "infra_rerun"
  | "infra_again"
  | "fix_sent"
  | "fix_asked"
  | "conflict_sent"
  | "conflict_asked"
  | "alerted_elsewhere";

/** What on a PR/MR the watcher acts on: each but "behind" sends the thread's agent a prompt; Loop itself updates a branch behind its base. */
export type PREvent = "checks_failed" | "conflict" | "comments" | "behind";

/** The PR events, in the order the PR/MR tab lists them. */
export const PR_EVENTS: PREvent[] = ["checks_failed", "conflict", "comments", "behind"];

/** Whether a PR event sends the thread's agent a prompt, and whether the config has it do so. */
export interface PREventSwitch {
  enabled: boolean;
  default: boolean;
}

/** A head's checks: cancelled or skipped ones count only toward total. */
export interface PRChecks {
  total: number;
  passed: number;
  failed: number;
  pending: number;
}

/** One failed check (GitHub) or job (GitLab). */
export interface PRFailedCheck {
  id: string;
  name: string;
  /** The workflow (GitHub) or stage (GitLab). */
  group?: string;
  url?: string;
  run_id?: string;
  /** A GitLab failure the runner caused, not the code. */
  infra?: boolean;
}

/** The status of a thread's PR (kind "pr") or MR (kind "mr"): the channel.pr payload. */
export interface PRStatus {
  channel_id: string;
  kind: string;
  number: number;
  url?: string;
  title?: string;
  head_sha: string;
  /** The branch the PR/MR merges into. */
  base_ref?: string;
  checks: PRChecks;
  failed?: PRFailedCheck[];
  merge_state: string;
  auto_merge: boolean;
  merged?: boolean;
  closed?: boolean;
  /** The method "merge when ready" was armed with. */
  merge_armed?: string;
  merge_methods?: string[];
  /** The method a merge would use now. */
  merge_method?: string;
  pr_attention: PRAttention | "";
  /** The thread's PR event switches. */
  events?: Partial<Record<PREvent, PREventSwitch>>;
  attempts: number;
  max_attempts: number;
  reason?: PRReason;
  /** The commit the thread's checkout is at. */
  checkout_sha?: string;
  /** The checkout is on the commit Loop updated with the base, so it's behind only because of that update. */
  checkout_updated?: boolean;
  /** The PR/MR's unresolved review threads. */
  unresolved_threads?: number;
  /** A new failure the owner is told of; a merge conflict and review threads show in the sidebar and PR/MR tab only. */
  alert?: string;
  /** The newest entry of the thread's PR history: a new one means it grew. */
  log_id?: number;
  /** When the watcher last polled the PR/MR, in Unix ms. Events fire on a poll. */
  checked_at?: number;
  /** When the watcher polls the PR/MR next, in Unix ms; absent when none is scheduled. */
  next_check_at?: number;
}

/** What Loop did on a PR/MR: a PR event's prompt or update, or a re-run, stop or merge. */
export type PRLogKind = PREvent | "rerun" | "stopped" | "merge";

/** One entry of a thread's PR history. */
export interface PRLogEntry {
  id: number;
  kind: PRLogKind;
  head_sha?: string;
  text: string;
  /** The row id of the chat message the entry posted, while it's still there. */
  message_id?: number;
  created_at: string;
}

/** The status of a channel's PR/MR, null when its branch has none. */
export async function getPRStatus(channelId: string): Promise<PRStatus | null> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/pr/status`);
  if (!res.ok) throw new Error((await res.text()) || `Failed to fetch the PR/MR status: ${res.statusText}`);
  const data: { present: boolean; pr?: PRStatus } = await res.json();
  return data.present && data.pr ? data.pr : null;
}

async function send(path: string, method: string, what: string, body?: unknown): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}${path}`, {
    method,
    ...(body !== undefined ? { headers: { "content-type": "application/json" }, body: JSON.stringify(body) } : {}),
  });
  if (!res.ok) throw new Error((await res.text()) || `Failed to ${what}: ${res.statusText}`);
}

/** Sends the current failure to the thread's agent now. */
export function fixPR(channelId: string): Promise<void> {
  return send(`/api/channels/${channelId}/pr/fix`, "POST", "fix it");
}

/** Re-runs the failed checks now. */
export function rerunPRChecks(channelId: string): Promise<void> {
  return send(`/api/channels/${channelId}/pr/rerun`, "POST", "re-run the checks");
}

/** The tail of a failed check's log. */
export async function getPRCheckLog(channelId: string, checkId: string): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/pr/log?check=${encodeURIComponent(checkId)}`);
  if (!res.ok) throw new Error((await res.text()) || `Failed to fetch the log: ${res.statusText}`);
  const data: { log: string } = await res.json();
  return data.log;
}

/** What Loop did on the thread's PR/MR, newest first. */
export async function getPRHistory(channelId: string, number: number): Promise<PRLogEntry[]> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/pr/history?number=${number}`);
  if (!res.ok) throw new Error((await res.text()) || `Failed to fetch the PR history: ${res.statusText}`);
  return res.json();
}

/** Turns a PR event on or off for the thread; null goes back to the config's. */
export function setPREvent(channelId: string, event: PREvent, enabled: boolean | null): Promise<void> {
  return send(`/api/channels/${channelId}/pr/events/${event}`, "PUT", "set the PR event", { enabled });
}

/** Merges the thread's PR/MR now, or arms "merge when ready". */
export function mergePR(channelId: string, whenReady: boolean, method?: string): Promise<void> {
  return send(`/api/channels/${channelId}/pr/merge`, "POST", "merge", { when_ready: whenReady, ...(method ? { method } : {}) });
}

/** Cancels "merge when ready". */
export function cancelMerge(channelId: string): Promise<void> {
  return send(`/api/channels/${channelId}/pr/merge`, "DELETE", "cancel the merge");
}
