import type { AskUserQuestionData, Channel, ExitPlanModeData, Message, PluginBadge, TimelineResponse } from "../types";
import { apiFetch, apiFetchFresh, getApiUrl, getWsUrl, wsProtocols } from "./api";
import type { PRInfo } from "./git";
import type { PRAttention } from "./pr";

/** Open a one-shot WebSocket to send a kill message for a channel's agent container. */
export function killAgentContainer(channelId: string): void {
  const ws = new WebSocket(`${getWsUrl()}/api/ws/terminal`, wsProtocols());
  ws.onopen = () => {
    ws.send(JSON.stringify({ type: "kill", channel_id: channelId }));
  };
  ws.onmessage = () => {
    ws.close();
  };
  ws.onerror = () => {
    ws.close();
  };
}

/** Open a one-shot WebSocket to close a terminal session no pane is attached to. */
export function closeTerminalSessionById(sessionId: string, target: "agent" | "host"): void {
  const ws = new WebSocket(`${getWsUrl()}/api/ws/terminal`, wsProtocols());
  ws.onopen = () => {
    ws.send(JSON.stringify({ type: "close", session_id: sessionId, target }));
  };
  ws.onmessage = () => {
    ws.close();
  };
  ws.onerror = () => {
    ws.close();
  };
}

interface ChannelAPIResponse {
  channel_id: string;
  name: string;
  dir_path: string;
  /** dir_path with the daemon user's home shown as ~. */
  display_path?: string;
  parent_id: string;
  position?: number;
  session_id: string;
  active: boolean;
  container_running: boolean;
  agent_running: boolean;
  agent_task_id?: number;
  review_running?: boolean;
  branch?: string;
  commit?: string;
  subject?: string;
  upstream?: string;
  ahead?: number;
  behind?: number;
  sync_base?: string;
  base_ahead?: number;
  base_behind?: number;
  worktree?: boolean;
  base_branch?: string;
  root_dir_path?: string;
  locked?: boolean;
  diff_additions?: number;
  diff_deletions?: number;
  review_enabled?: boolean;
  review_max_iterations?: number;
  model_override?: string;
  effort_override?: string;
  last_activity_at?: string;
  task_id?: number;
  description?: string;
  ticket_url?: string;
  tags?: string[];
  trust_pending?: boolean;
  plugin_badges?: PluginBadge[];
  pr_attention?: PRAttention;
  unresolved_threads?: number;
  pr_kind?: string;
  pr_number?: number;
  pr_title?: string;
  saved_pr?: PRInfo;
}

export async function fetchChannels(): Promise<Channel[]> {
  const res = await apiFetch(`${getApiUrl()}/api/channels?platform=local`);
  if (!res.ok) throw new Error(`Failed to fetch channels: ${res.statusText}`);
  const data: ChannelAPIResponse[] = await res.json();
  return data.map((c) => ({
    id: c.channel_id,
    name: c.name,
    dir_path: c.dir_path,
    display_path: c.display_path,
    parent_id: c.parent_id,
    position: c.position,
    session_id: c.session_id || "",
    active: c.active,
    container_running: c.container_running,
    agent_running: c.agent_running,
    agent_task_id: c.agent_task_id,
    review_running: c.review_running ?? false,
    branch: c.branch || "",
    commit: c.commit || "",
    subject: c.subject,
    upstream: c.upstream,
    ahead: c.ahead,
    behind: c.behind,
    sync_base: c.sync_base,
    base_ahead: c.base_ahead,
    base_behind: c.base_behind,
    worktree: c.worktree ?? false,
    base_branch: c.base_branch ?? "",
    root_dir_path: c.root_dir_path,
    locked: c.locked ?? false,
    diff_additions: c.diff_additions ?? 0,
    diff_deletions: c.diff_deletions ?? 0,
    review_enabled: c.review_enabled ?? false,
    review_max_iterations: c.review_max_iterations,
    model_override: c.model_override,
    effort_override: c.effort_override,
    last_activity_at: c.last_activity_at ? Date.parse(c.last_activity_at) : undefined,
    task_id: c.task_id,
    description: c.description,
    ticket_url: c.ticket_url,
    tags: c.tags,
    trust_pending: c.trust_pending,
    plugin_badges: c.plugin_badges,
    pr_attention: c.pr_attention,
    unresolved_threads: c.unresolved_threads,
    pr_kind: c.pr_kind,
    pr_number: c.pr_number,
    pr_title: c.pr_title,
    saved_pr: c.saved_pr,
  }));
}

export async function createThread(channelId: string, name: string, sessionId?: string): Promise<string> {
  const body: Record<string, string> = {
    channel_id: channelId,
    name,
    author_id: "desktop",
  };
  if (sessionId) body.session_id = sessionId;
  const res = await apiFetch(`${getApiUrl()}/api/threads`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to create thread: ${res.statusText}`);
  const data: { thread_id: string } = await res.json();
  return data.thread_id;
}

export async function deleteThread(threadId: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/threads/${threadId}`, {
    method: "DELETE",
  });
  if (!res.ok) throw new Error(`Failed to delete thread: ${res.statusText}`);
}

export async function removeWorktree(channelId: string, worktreePath: string, threadId?: string): Promise<void> {
  const body: Record<string, string> = { channel_id: channelId, worktree_path: worktreePath };
  if (threadId) body.thread_id = threadId;
  const res = await apiFetch(`${getApiUrl()}/api/worktrees`, {
    method: "DELETE",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to remove worktree: ${res.statusText}`);
}

export async function setWorktreeLocked(channelId: string, worktreePath: string, locked: boolean): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/worktrees/lock`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ channel_id: channelId, worktree_path: worktreePath, locked }),
  });
  if (!res.ok) throw new Error(`Failed to update worktree lock: ${res.statusText}`);
}

/** Reads the response body as an error message, falling back to statusText. */
async function errorText(res: Response): Promise<string> {
  const body = (await res.text().catch(() => "")).trim();
  return body || res.statusText;
}

/** Rename a thread/channel's display name (no side effects on disk). */
export async function renameChannel(channelId: string, name: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/rename`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name }),
  });
  if (!res.ok) throw new Error(`Failed to rename thread: ${await errorText(res)}`);
}

/** Set what a thread is for; an empty description clears it. */
export async function setChannelDescription(channelId: string, description: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/description`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ description }),
  });
  if (!res.ok) throw new Error(`Failed to set description: ${await errorText(res)}`);
}

/** Link a channel or thread to its ticket; an empty URL clears it. */
export async function setChannelTicketURL(channelId: string, ticketURL: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/ticket`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ticket_url: ticketURL }),
  });
  if (!res.ok) throw new Error(`Failed to set ticket: ${await errorText(res)}`);
}

/** Adds and removes a channel's or thread's tags; returns the tags it then has. */
export async function editChannelTags(channelId: string, add: string[], remove: string[]): Promise<string[]> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/tags`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ add, remove }),
  });
  if (!res.ok) throw new Error(`Failed to edit tags: ${await errorText(res)}`);
  return ((await res.json()) as { tags: string[] }).tags;
}

/** A tag in use, with how many channels and threads carry it. */
export interface TagCount {
  tag: string;
  count: number;
}

/** The tags in use across every project, by name. */
export async function listTags(): Promise<TagCount[]> {
  const res = await apiFetch(`${getApiUrl()}/api/tags`);
  if (!res.ok) throw new Error(`Failed to list tags: ${await errorText(res)}`);
  return ((await res.json()) as { tags: TagCount[] }).tags;
}

export async function deleteChannel(channelId: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}`, {
    method: "DELETE",
  });
  if (!res.ok) throw new Error(`Failed to delete channel: ${res.statusText}`);
}

export async function setChannelLocked(channelId: string, locked: boolean): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/lock`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ locked }),
  });
  if (!res.ok) throw new Error(`Failed to update lock: ${res.statusText}`);
}

export type PlanResolveAction = "approve" | "reject" | "deny";

export async function resolvePlan(channelId: string, action: PlanResolveAction, prompt?: string, mode?: string): Promise<void> {
  const body: Record<string, string> = { action };
  if (prompt) body.prompt = prompt;
  if (mode) body.mode = mode;
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/plan/resolve`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to resolve plan: ${res.statusText}`);
}

/**
 * The answer sent for an AskUserQuestion card: each answered question in
 * full with the labels picked. The agent may read it in a fresh turn that no
 * longer has the question in context, so a short header alone would be
 * ambiguous.
 */
export function formatAskAnswers(answers: { question: string; labels: string[] }[]): string {
  if (answers.length === 0) return "No specific answers provided.";
  return "Here are my answers:\n\n" + answers.map((a) => `Q: ${a.question}\nA: ${a.labels.join(", ")}`).join("\n\n");
}

// "skip" unparks the channel without inserting anything, so queued messages
// run next in their own order.
export type AskResolveAction = "answer" | "cancel" | "skip";

export async function resolveAsk(channelId: string, action: AskResolveAction, answer?: string, mode?: string): Promise<void> {
  const body: Record<string, string> = { action };
  if (answer) body.answer = answer;
  if (mode) body.mode = mode;
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/ask/resolve`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to resolve ask: ${res.statusText}`);
}

export interface PendingAsk {
  channel_id: string;
  data: AskUserQuestionData;
}

/**
 * Snapshot every channel currently parked on an AskUserQuestion card.
 * Used on WS reconnect to rehydrate the ask card after a renderer
 * reload — agent.ask_user only fires on the original tool call, so
 * without this snapshot the card never reappears even though the
 * backend keeps blocking the channel's drain.
 */
export async function listPendingAsks(): Promise<PendingAsk[]> {
  const res = await apiFetch(`${getApiUrl()}/api/asks/pending`);
  if (!res.ok) throw new Error(`Failed to list pending asks: ${res.statusText}`);
  const body = (await res.json()) as { asks?: PendingAsk[] };
  return Array.isArray(body.asks) ? body.asks : [];
}

export interface PendingPlan {
  channel_id: string;
  data: ExitPlanModeData;
}

/**
 * Snapshot every channel currently parked on an ExitPlanMode card.
 * Used on WS reconnect to rehydrate the plan card after a renderer
 * reload — agent.exit_plan only fires on the original tool call, so
 * without this snapshot the card never reappears even though the
 * backend keeps blocking the channel's drain.
 */
export async function listPendingPlans(): Promise<PendingPlan[]> {
  const res = await apiFetch(`${getApiUrl()}/api/plans/pending`);
  if (!res.ok) throw new Error(`Failed to list pending plans: ${res.statusText}`);
  const body = (await res.json()) as { plans?: PendingPlan[] };
  return Array.isArray(body.plans) ? body.plans : [];
}

export async function ensureChannel(dirPath: string): Promise<Channel> {
  const res = await apiFetch(`${getApiUrl()}/api/channels`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ dir_path: dirPath, platform: "local" }),
  });
  if (!res.ok) throw new Error(await res.text());
  const data: ChannelAPIResponse = await res.json();
  return {
    id: data.channel_id,
    name: data.name,
    dir_path: data.dir_path,
    parent_id: data.parent_id,
    session_id: data.session_id || "",
    active: data.active,
    container_running: data.container_running,
    agent_running: data.agent_running,
    branch: data.branch || "",
    commit: data.commit || "",
    worktree: data.worktree ?? false,
    base_branch: data.base_branch ?? "",
    locked: data.locked ?? false,
    diff_additions: data.diff_additions ?? 0,
    diff_deletions: data.diff_deletions ?? 0,
    review_enabled: data.review_enabled ?? false,
  };
}

export async function createChannel(name: string, platform = "local"): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/create`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name, platform }),
  });
  if (!res.ok) throw new Error(`Failed to create channel: ${res.statusText}`);
  const data: { channel_id: string } = await res.json();
  return data.channel_id;
}

// steer stops the active run before the message is queued in front of it —
// the wire field keeps its original `interrupt` name, which is what the
// backend's cancel-then-claim path has always been called.
/**
 * How a message meets an active run: queued behind it, added to its running
 * turn (the backend queues it when no turn runs), or steering it.
 */
export type MessageDelivery = "queue" | "add" | "steer";

export async function sendMessage(channelId: string, content: string, mode?: "agent" | "plan", delivery?: MessageDelivery): Promise<void> {
  const body: Record<string, string | boolean> = { channel_id: channelId, content };
  if (mode && mode !== "agent") body.mode = mode;
  if (delivery && delivery !== "queue") body.delivery = delivery;
  const res = await apiFetch(`${getApiUrl()}/api/messages`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to send message: ${res.statusText}`);
}

export async function pasteImage(channelId: string, base64Data: string, mediaType: string): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/paste-image`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ data: base64Data, media_type: mediaType }),
  });
  if (!res.ok) throw new Error(`Failed to paste image: ${res.statusText}`);
  const data: { path: string } = await res.json();
  return data.path;
}

export async function deleteQueuedMessage(channelId: string, msgId: string): Promise<void> {
  const url = `${getApiUrl()}/api/messages/${encodeURIComponent(msgId)}?channel_id=${encodeURIComponent(channelId)}`;
  const res = await apiFetch(url, { method: "DELETE" });
  if (!res.ok) throw new Error(`Failed to delete queued message: ${res.statusText}`);
}

// steerQueuedMessage promotes one queued message to the front of the queue and
// stops the active run, so the agent takes that message next instead of when
// the current turn ends. Server-side it is the same trade as the composer's
// steer send mode: the run is cancelled, and its session resumes on the next
// turn, so the work so far is redirected rather than thrown away.
export async function steerQueuedMessage(channelId: string, msgId: string): Promise<void> {
  const url = `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/queued/${encodeURIComponent(msgId)}/steer`;
  const res = await apiFetch(url, { method: "POST" });
  if (!res.ok) throw new Error(`Failed to steer queued message: ${res.statusText}`);
}

// holdQueuedMessage starts (or renews) an edit of a queued message: while the
// hold lasts the backend won't start that message or anything queued behind
// it. Resolves false when a run already started the message — too late to
// edit.
export async function holdQueuedMessage(channelId: string, msgId: string): Promise<boolean> {
  const url = `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/queued/${encodeURIComponent(msgId)}/hold`;
  const res = await apiFetch(url, { method: "POST" });
  if (res.status === 409) return false;
  if (!res.ok) throw new Error(`Failed to hold queued message: ${res.statusText}`);
  return true;
}

// releaseQueuedHold cancels an edit, leaving the queued message unchanged.
export async function releaseQueuedHold(channelId: string, msgId: string): Promise<void> {
  const url = `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/queued/${encodeURIComponent(msgId)}/hold`;
  const res = await apiFetch(url, { method: "DELETE" });
  if (!res.ok) throw new Error(`Failed to release queued message: ${res.statusText}`);
}

// updateQueuedMessage saves an edit to a queued message and lets the queue
// move again. Resolves false when a run already started the message, in which
// case nothing was changed.
export async function updateQueuedMessage(channelId: string, msgId: string, content: string): Promise<boolean> {
  const url = `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/queued/${encodeURIComponent(msgId)}`;
  const res = await apiFetch(url, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ content }),
  });
  if (res.status === 409) return false;
  if (!res.ok) throw new Error(`Failed to update queued message: ${res.statusText}`);
  return true;
}

// reorderQueuedMessages persists a new order for the channel's queued messages
// (first id = highest priority / runs next).
export async function reorderQueuedMessages(channelId: string, orderedMsgIds: string[]): Promise<void> {
  const url = `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/queued/reorder`;
  const res = await apiFetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ order: orderedMsgIds }),
  });
  if (!res.ok) throw new Error(`Failed to reorder queued messages: ${res.statusText}`);
}

// setChannelOrder saves the sidebar order of a parent's threads, or of the
// top-level channels when parentId is empty (first id = position 0).
export async function setChannelOrder(parentId: string, orderedIds: string[]): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/order`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ parent_id: parentId, order: orderedIds }),
  });
  if (!res.ok) throw new Error(`Failed to save the channel order: ${res.statusText}`);
}

export async function sendCommand(channelId: string, command: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/commands`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ channel_id: channelId, command }),
  });
  if (!res.ok) throw new Error(`Failed to send command: ${res.statusText}`);
}

/**
 * createWorktreeThread makes a worktree thread on a new branch from branch,
 * or, with pr, on that PR's (or MR's) own branch, with branch its base.
 */
export async function createWorktreeThread(channelId: string, branch: string, name?: string, pr?: number): Promise<{ threadId: string; worktreePath: string }> {
  const body: Record<string, string | number> = { channel_id: channelId, branch };
  if (name) body.name = name;
  if (pr) body.pr = pr;
  const res = await apiFetch(`${getApiUrl()}/api/worktrees`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`Failed to create worktree: ${(await res.text()).trim() || res.statusText}`);
  const data: { thread_id: string; worktree_path: string } = await res.json();
  return { threadId: data.thread_id, worktreePath: data.worktree_path };
}

export async function importWorktree(channelId: string, worktreePath: string): Promise<{ threadId: string; worktreePath: string }> {
  const res = await apiFetch(`${getApiUrl()}/api/worktrees/import`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ channel_id: channelId, worktree_path: worktreePath }),
  });
  if (!res.ok) throw new Error(`Failed to import worktree: ${res.statusText}`);
  const data: { thread_id: string; worktree_path: string } = await res.json();
  return { threadId: data.thread_id, worktreePath: data.worktree_path };
}

interface MessagesResponse {
  messages: Message[];
  next_cursor: number | null;
}

export async function fetchMessages(channelId: string, opts?: { limit?: number; cursor?: number; around?: number }): Promise<MessagesResponse> {
  const params = new URLSearchParams();
  if (opts?.limit) params.set("limit", String(opts.limit));
  if (opts?.around) params.set("around", String(opts.around));
  else if (opts?.cursor) params.set("cursor", String(opts.cursor));
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/messages?${params}`);
  if (!res.ok) throw new Error(`Failed to fetch messages: ${res.statusText}`);
  return res.json();
}

/**
 * Fetches the canonical queue of unprocessed user messages for a channel,
 * already ordered by (priority DESC, id ASC) on the backend. The FE uses this
 * list — rather than filtering the loaded chat history — so the queue stays
 * correct even when older pages are out of view.
 */
export async function fetchQueuedMessages(channelId: string): Promise<Message[]> {
  const res = await apiFetchFresh(`${getApiUrl()}/api/channels/${channelId}/queued`);
  if (!res.ok) throw new Error(`Failed to fetch queued messages: ${res.statusText}`);
  const data: { messages: Message[] } = await res.json();
  return data.messages ?? [];
}

export async function fetchTimeline(channelId: string, opts?: { limit?: number; cursorPosition?: number; cursorId?: number }): Promise<TimelineResponse> {
  const params = new URLSearchParams();
  if (opts?.limit) params.set("limit", String(opts.limit));
  if (opts?.cursorPosition !== undefined) params.set("cursor_position", String(opts.cursorPosition));
  if (opts?.cursorId !== undefined) params.set("cursor_id", String(opts.cursorId));
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/timeline?${params}`);
  if (!res.ok) throw new Error(`Failed to fetch timeline: ${res.statusText}`);
  return res.json();
}

export async function fetchReadme(): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/readme`);
  if (!res.ok) throw new Error(`Failed to fetch README: ${res.statusText}`);
  return res.text();
}

/**
 * Recent user-typed message contents for the composer's ArrowUp history,
 * chronological (oldest first) — independent of timeline pagination.
 */
export async function fetchComposerHistory(channelId: string, limit = 100): Promise<string[]> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/composer-history?limit=${limit}`);
  if (!res.ok) throw new Error(`Failed to fetch composer history: ${res.statusText}`);
  const data = await res.json();
  return data.messages ?? [];
}

/** The channel's latest prompt suggestion, kept by the daemon until its next
 *  run starts; "" when it has none. */
export async function fetchPromptSuggestion(channelId: string): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/prompt-suggestion`);
  if (!res.ok) throw new Error(`Failed to fetch the prompt suggestion: ${res.statusText}`);
  const data = await res.json();
  return data.suggestion ?? "";
}

/** A channel's model/effort overrides plus the config defaults they fall back to. */
export interface AgentConfig {
  model: string;
  effort: string;
  default_model: string;
  default_effort: string;
  /** Model ids to offer, from the daemon's config.Models. */
  models: string[];
}

export async function fetchAgentConfig(channelId: string): Promise<AgentConfig> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/agent-config`);
  if (!res.ok) throw new Error(`Failed to fetch agent config: ${res.statusText}`);
  return res.json();
}

/**
 * Set the channel's per-channel model/effort overrides (empty string clears —
 * inherit from config). Takes effect on the channel's next agent run.
 */
export async function updateAgentConfig(channelId: string, model: string, effort: string): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/agent-config`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ model, effort }),
  });
  if (!res.ok) {
    const body = (await res.text().catch(() => "")).trim();
    throw new Error(body || `Failed to update agent config: ${res.statusText}`);
  }
}

/** One running container's live resource usage (GET …/container-stats). */
export interface ContainerStatsEntry {
  container_id: string;
  type: string; // "agent" | "shell" | …
  cpu_percent: number;
  mem_usage: number;
  mem_limit: number;
}

/** Fetches CPU/memory usage for the channel's running containers. */
export async function fetchContainerStats(channelId: string): Promise<ContainerStatsEntry[]> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/container-stats`);
  if (!res.ok) throw new Error(`Failed to fetch container stats: ${res.statusText}`);
  return res.json();
}

/**
 * Forks a thread: creates a sibling thread continuing the source's Claude
 * session (worktree threads also get a new git worktree branched from the
 * source's branch). Returns the new thread id.
 */
export async function forkThread(threadId: string): Promise<string> {
  const res = await apiFetch(`${getApiUrl()}/api/threads/${encodeURIComponent(threadId)}/fork`, { method: "POST" });
  if (!res.ok) throw new Error(`Failed to fork thread: ${(await res.text()) || res.statusText}`);
  const data = await res.json();
  return data.thread_id;
}

/** The thread a message fork created, and for a user message the prompt to prefill its composer with. */
export interface ForkAtMessageResult {
  thread_id: string;
  prompt?: string;
}

/**
 * Forks the channel's conversation at a message into a new thread. At a bot
 * reply the thread's conversation ends with it; at a user message it ends
 * just before it, and the message's text comes back as `prompt` for the user
 * to edit and send. msgId is the message's msg_id.
 */
export async function forkAtMessage(channelId: string, msgId: string): Promise<ForkAtMessageResult> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/messages/${encodeURIComponent(msgId)}/fork`, { method: "POST" });
  if (!res.ok) throw new Error((await res.text()) || res.statusText);
  return res.json();
}

/** Whether a rewind waits for the run in progress, and for a user message the prompt to prefill the composer with. */
export interface RewindAtMessageResult {
  deferred: boolean;
  prompt?: string;
}

/**
 * Rewinds the channel's conversation to a message: its next run forks the
 * session there, so the agent no longer remembers what came after. At a bot
 * reply the conversation ends with it; at a user message it ends just before
 * it, and the message's text comes back as `prompt`. The chat keeps its
 * messages and gains a marker; `deferred` means a run was in progress and the
 * rewind lands when it ends. msgId is the message's msg_id.
 */
export async function rewindAtMessage(channelId: string, msgId: string): Promise<RewindAtMessageResult> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/messages/${encodeURIComponent(msgId)}/rewind`, { method: "POST" });
  if (!res.ok) throw new Error((await res.text()) || res.statusText);
  return res.json();
}
