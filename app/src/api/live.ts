import type { BackgroundTask, TimelineItem } from "../types";
import { apiFetch, getApiUrl } from "./api";

/** The channel's live session: one claude process that takes its chat turns
 *  and stays up between them. Running is false once it ended; reason says why.
 *  Enabled says the channel's chat turns run live at all (the session starts
 *  with the next one); a live.status event leaves it out. */
export interface LiveStatus {
  running: boolean;
  enabled?: boolean;
  channel_id?: string;
  started_at?: string;
  session_id?: string;
  busy: boolean;
  background?: string;
  background_tasks?: BackgroundTask[];
  reason?: string;
}

function liveUrl(channelId: string): string {
  return `${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/live`;
}

/** fetchLive returns the channel's live session. */
export async function fetchLive(channelId: string): Promise<LiveStatus> {
  const res = await apiFetch(liveUrl(channelId));
  if (!res.ok) throw new Error(`Failed to fetch the live session: ${res.statusText}`);
  return res.json();
}

/** warmLive starts the channel's live session ahead of the turn being typed,
 *  and reports whether it started one. */
export async function warmLive(channelId: string): Promise<boolean> {
  const res = await apiFetch(liveUrl(channelId), { method: "POST" });
  if (!res.ok) throw new Error(`Failed to start the live session: ${res.statusText}`);
  const body: { started: boolean } = await res.json();
  return body.started;
}

/** stopLiveTask stops one background task of the channel's live session. */
export async function stopLiveTask(channelId: string, taskId: string): Promise<void> {
  const res = await apiFetch(`${liveUrl(channelId)}/tasks/${encodeURIComponent(taskId)}/stop`, { method: "POST" });
  if (!res.ok) throw new Error(`Failed to stop the background task: ${res.statusText}`);
}

/** What a subagent of the channel did so far: its prompt, thinking, tool
 *  calls and replies, read from the transcript Claude Code writes for it.
 *  Finished is set once it ended. */
export interface SubagentTranscript {
  /** The Claude session that started the subagent. */
  session_id: string;
  description?: string;
  finished: boolean;
  items: TimelineItem[];
}

/** fetchSubagent reads the transcript of the channel's subagent taskId,
 *  which Claude session sessionId started; without sessionId, the daemon
 *  looks for it among the project's sessions. */
export async function fetchSubagent(channelId: string, taskId: string, sessionId?: string): Promise<SubagentTranscript> {
  const session = sessionId ? `?session=${encodeURIComponent(sessionId)}` : "";
  const res = await apiFetch(`${liveUrl(channelId)}/tasks/${encodeURIComponent(taskId)}/transcript${session}`);
  if (!res.ok) throw new Error(`Failed to read the subagent's transcript: ${res.status === 404 ? "it hasn't written one yet" : res.statusText}`);
  return res.json();
}
