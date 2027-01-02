import type { PRInfo as ForgePR } from "../api/git";
import type { PRAttention } from "../api/pr";

export type { PanelType } from "./panels";
export { EXCLUSIVE_PANELS, SINGLETON_PANELS } from "./panels";

export interface Channel {
  id: string;
  name: string;
  parent_id: string;
  /** Order among the rows with the same parent_id, lowest first. */
  position?: number;
  dir_path: string;
  /** dir_path with the daemon user's home shown as ~. */
  display_path?: string;
  session_id: string;
  active: boolean;
  container_running: boolean;
  agent_running: boolean;
  /** The scheduled task whose run holds the channel, while agent_running. */
  agent_task_id?: number;
  /** A review (or a dedup pass) is running on the channel's review session. */
  review_running?: boolean;
  branch: string;
  commit: string;
  /** The commit's subject line. */
  subject?: string;
  /** The branch's tracking branch, e.g. origin/main, and the commits it's ahead of and behind it. */
  upstream?: string;
  ahead?: number;
  behind?: number;
  /** Inside a worktree chain: the branch the worktree was cut from, set while it still exists, and the commits it's ahead of and behind it. */
  sync_base?: string;
  base_ahead?: number;
  base_behind?: number;
  worktree: boolean;
  /** For worktree threads: the branch this worktree was created from. */
  base_branch?: string;
  /** Inside a worktree chain (the worktree thread or a thread under it): the dir of the checkout it was cut from. */
  root_dir_path?: string;
  locked: boolean;
  diff_additions: number;
  diff_deletions: number;
  review_enabled: boolean;
  /** The project's review.max_iterations: the Review panel's starting pass count. */
  review_max_iterations?: number;
  /** The model this channel's agent runs with instead of the config's; unset inherits it. */
  model_override?: string;
  /** The reasoning effort this channel's agent runs with instead of the config's; unset inherits it. */
  effort_override?: string;
  /** When the channel's newest message was written (ms since the epoch); unset when it has none. */
  last_activity_at?: number;
  /** For a thread a scheduled task created for its output: that task's id. */
  task_id?: number;
  /** What the thread is for, in a line or two; unset when it has none. */
  description?: string;
  /** The URL of the channel or thread's ticket (Jira, GitHub, …); unset when it has none. */
  ticket_url?: string;
  /** The channel or thread's tags, sorted; unset when it has none. */
  tags?: string[];
  /** The project config's host-reaching fields wait for the owner's trust (for a worktree chain, the root checkout's config). */
  trust_pending?: boolean;
  /** The badges plugins show on the row, by plugin id. */
  plugin_badges?: PluginBadge[];
  /** The PR/MR's CI failure or merge conflict: "failed"/"conflict" need you, "fixing" is with the agent; unset when none. */
  pr_attention?: PRAttention;
  /** The PR/MR's unresolved review threads; unset when none. */
  unresolved_threads?: number;
  /** The thread's PR/MR as the PR watcher last saw it: "pr" or "mr", its number and title; unset when it hasn't seen one. */
  pr_kind?: string;
  pr_number?: number;
  pr_title?: string;
  /** The PR of the last lookup of the branch checked out now, shown while it's looked up again; unset without one. */
  saved_pr?: ForgePR;
}

/** A plugin's badge on a sidebar row: a short label and its tooltip. */
export interface PluginBadge {
  plugin_id: string;
  text: string;
  title?: string;
}

export interface Message {
  id: number;
  channel_id: string;
  msg_id: string;
  author_id: string;
  author_name: string;
  content: string;
  is_bot: boolean;
  is_processed: boolean;
  // Priority governs processing order (higher first). Missing/0 = default.
  // Used by ChatMessages to render queue position ("1/3").
  priority?: number;
  // Key/value facts about the message, such as the channel it was sent from.
  tags?: Record<string, string>;
  // For bot replies, the msg_id of the user message whose agent run produced
  // this reply. Empty for user messages and pre-feature rows. Used to group
  // agent events with their triggering user message at reload time.
  trigger_msg_id?: string;
  // Set on bot text rows that recorded where they sit in Claude's transcript:
  // the conversation can be forked at them. Pre-feature rows lack it.
  forkable?: boolean;
  // The container the agent run that wrote the row ran in: a path in it
  // names a file there. Missing on rows no run wrote and on older rows.
  container_id?: string;
  // Unix-seconds timestamp before which a delayed (queue_message with a delay)
  // message runs. Missing/0 = immediate. While in the future the UI shows a
  // live countdown until it fires.
  not_before?: number;
  // Set by /api/channels/{id}/queued on the row a chat run has claimed.
  is_running?: boolean;
  // Set by /api/channels/{id}/queued on a row added to the running turn of a
  // live session, until the agent takes it in.
  adding?: boolean;
  // Claude Code's short answer to a message added to the running turn, given
  // while the message waited for the turn to take it in.
  quick_reply?: string;
  // When the quick reply arrived (RFC 3339).
  quick_reply_at?: string;
  // Unix-seconds end of the edit hold while the user edits this queued row;
  // until then neither it nor anything queued behind it starts.
  edit_hold_until?: number;
  created_at: string;
}

// TimelineItem is the discriminated union returned by /api/channels/{id}/timeline.
// Real chat messages and agent events (thinking, tool_use, tool_result,
// compacting) are interleaved by chain_position so reload renders the same
// canonical order the user saw live. The `compacting` kind is a marker
// (no payload fields) emitted whenever the runner reports a /compact pass.
// The `rewind` kind marks where the conversation was rewound; its text is the
// msg_id of the message it was rewound to, and session_id the session the
// channel held before. The `fork` kind opens a forked thread's own
// conversation; its session_id is the session it was forked from, and its
// tags name the channel or thread (and message) it was forked from.
export type TimelineItem =
  | { kind: "message"; position: number; id: number; data: Message; trigger_msg_id?: string; container_id?: string }
  | { kind: "thinking"; position: number; id: number; text: string; truncated?: boolean; trigger_msg_id?: string; container_id?: string }
  | { kind: "tool_use"; position: number; id: number; tool_use_id: string; tool_name: string; tool_input: string; truncated?: boolean; trigger_msg_id?: string; container_id?: string }
  | { kind: "tool_result"; position: number; id: number; tool_use_id: string; text: string; is_error?: boolean; truncated?: boolean; images?: string[]; trigger_msg_id?: string; container_id?: string }
  | { kind: "compacting"; position: number; id: number; trigger_msg_id?: string; container_id?: string }
  | { kind: "rewind"; position: number; id: number; text: string; session_id?: string; trigger_msg_id?: string; container_id?: string }
  | { kind: "fork"; position: number; id: number; session_id?: string; tags?: Record<string, string>; trigger_msg_id?: string; container_id?: string };

export interface TimelineCursor {
  position: number;
  id: number;
}

export interface TimelineResponse {
  items: TimelineItem[];
  next_cursor: TimelineCursor | null;
}

// Event stream types from /api/ws
export interface WSEvent {
  type: string;
  channel_id: string;
  data: unknown;
  timestamp: number;
}

export interface MessageCreatedData {
  // The message's row id in the database. Missing when the row isn't stored
  // by this backend.
  id?: number;
  msg_id: string;
  author_id: string;
  author_name: string;
  content: string;
  is_bot: boolean;
  is_processed: boolean;
  priority?: number;
  tags?: Record<string, string>;
  trigger_msg_id?: string;
  forkable?: boolean;
  not_before?: number;
  container_id?: string;
}

export interface MessageUpdatedData {
  msg_id: string;
  content: string;
}

export interface MessageTakenData {
  msg_id: string;
}

export interface MessageQuickReplyData {
  msg_id: string;
  text: string;
  at: string;
}

export interface MessagesProcessedData {
  msg_ids: string[];
}

export interface MessageStreamingData {
  content: string;
}

export interface AgentStatusData {
  status: "running" | "completed" | "error";
  run_id?: string;
  error?: string;
  duration_ms?: number;
  num_turns?: number;
  stop_reason?: string;
  model?: string;
  trigger_content?: string;
  thread_id?: string;
  trigger?: string;
  msg_id?: string;
  /** The scheduled task a "scheduled" run is of. */
  task_id?: number;
}

export interface ToolUseData {
  tool_use_id?: string;
  tool_name: string;
  input: string;
  // The container the run's agent runs in.
  container_id?: string;
}

export interface AgentThinkingData {
  text: string;
  // The container the run's agent runs in.
  container_id?: string;
}

export interface ToolResultData {
  tool_use_id?: string;
  output: string;
  is_error?: boolean;
  // Names of the saved images the result carries.
  images?: string[];
  // The container the run's agent runs in.
  container_id?: string;
}

export interface AgentActivityData {
  activity:
    | "model"
    | "subagent_started"
    | "subagent_progress"
    | "compacting"
    | "thinking"
    | "rate_limited"
    | "tool_progress"
    | "task_notification"
    | "api_retry"
    | "background_tasks"
    | "image_build"
    | "image_ready";
  model?: string;
  description?: string;
  /** On a background_tasks activity: the run's background tasks, all of
   *  them; none once the last one ended. */
  tasks?: BackgroundTask[];
}

/** A task a run's claude process runs in the background: a shell command, a
 *  Monitor, a subagent or a workflow. started_at is when it was first
 *  reported running. */
export interface BackgroundTask {
  id: string;
  type?: string;
  description?: string;
  /** The shell command a background command or a Monitor runs. */
  command?: string;
  started_at: string;
  /** The file the task's output goes to, in the chat's container. */
  output_path?: string;
  /** The Claude session that started the task. */
  session_id?: string;
}

export interface AskUserOption {
  label: string;
  description?: string;
  /** Optional mockup / code snippet / visual comparison shown when the option is focused. */
  preview?: string;
}

export interface AskUserQuestion {
  question: string;
  header?: string;
  options?: AskUserOption[];
  /** When true the question is a checkbox list (multiple options selectable). */
  multiSelect?: boolean;
}

export interface AskUserQuestionData {
  questions: AskUserQuestion[];
}

export interface ExitPlanModeData {
  plan: string;
  planFilePath?: string;
}

export interface TaskItem {
  id: string;
  subject: string;
  description?: string;
  activeForm?: string;
  status: "pending" | "in_progress" | "completed";
  blocks?: string[];
  blockedBy?: string[];
}

export interface AgentTasksData {
  tasks: TaskItem[];
}

export interface PRInfo {
  number: number;
  url: string;
  base_ref: string;
  head_ref: string;
  state: string;
  title?: string;
  is_draft?: boolean;
}

export interface PRResponse {
  present: boolean;
  pr?: PRInfo;
}

export interface ChannelUpdatedData {
  channel_id: string;
  branch: string;
  commit: string;
  diff_additions: number;
  diff_deletions: number;
  subject?: string;
  upstream?: string;
  ahead?: number;
  behind?: number;
  sync_base?: string;
  base_ahead?: number;
  base_behind?: number;
  /**
   * Set by a rename, a description, a ticket or a tags change, which carry
   * nothing else: the git fields are then empty and must be left alone. An
   * empty description or ticket_url clears it; empty tags clear them all.
   */
  name?: string;
  description?: string;
  ticket_url?: string;
  tags?: string[];
}

/** A channel's model/effort overrides after they change; empty clears one. */
export interface ChannelAgentConfigData {
  model_override: string;
  effort_override: string;
}

export interface GateApprovalRequestedData {
  req_id: string;
  kind: string;
  target: string;
  /** Where the prompt originated inside the agent container. The desktop
   * uses it verbatim to decide which UI surface should render the card:
   *   "chat"               — the chat agent (container entrypoint).
   *   "terminal:<leafId>"  — a specific terminal pane (leaf id from the
   *                          layout tree, stamped via LOOP_TERMINAL_LEAF
   *                          on the exec). */
  source?: string;
  message?: string;
  details?: Record<string, string>;
  /** Gate deadline (RFC3339). After it the request auto-denies daemon-side
   * and the card renders as expired even if the resolved event was missed. */
  expires_at?: string;
}

export interface GateApprovalResolvedData {
  req_id: string;
  decision?: string;
  actor?: string;
}

// UI-level session status (mapped from server message types).
export type SessionStatus = "connecting" | "running" | "completed" | "failed";

// Terminal target: Docker agent, host shell, or a shell in the chat's own
// container.
export type TerminalTarget = "agent" | "host" | "chat";

// --- Client → Server messages ---

export interface CreateMessage {
  type: "create";
  channel_id: string;
  cmd?: string[];
  target?: TerminalTarget;
}

export interface AttachMessage {
  type: "attach";
  session_id: string;
  /** The manager the session lives in; the server attaches only there. */
  target?: TerminalTarget;
}

export interface InputMessage {
  type: "input";
  data: string; // base64-encoded
}

export interface ResizeMessage {
  type: "resize";
  rows: number;
  cols: number;
}

export interface StopMessage {
  type: "stop";
}

export type ClientMessage = CreateMessage | AttachMessage | InputMessage | ResizeMessage | StopMessage;

// --- Server → Client messages ---

export interface ServerStatusMessage {
  type: "created" | "attached" | "stopped" | "closed";
  session_id?: string;
  message?: string;
}

export interface ServerErrorMessage {
  type: "error";
  message: string;
  error_code?: string;
}

export type ServerMessage = ServerStatusMessage | ServerErrorMessage;

export interface UpdateStatus {
  available: boolean;
  version?: string;
  downloading: boolean;
  downloaded: boolean;
  error?: string;
}

export interface ImageBuildStatusData {
  state: "idle" | "building" | "completed" | "failed";
  phase?: string;
  error?: string;
  /** The images still being built: project images go on after "completed". */
  images?: string[];
  /** The project images whose last build failed, without those being built again. */
  failed?: ImageBuildFailure[];
}

/** A project image whose last build failed. */
export interface ImageBuildFailure {
  image: string;
  /** The few lines of the build's output that tell why. */
  reason: string;
  /** The project the image was built for. */
  dir_path: string;
  /** The build was refused: the owner hasn't trusted the project's .loop/container as it is now. */
  untrusted?: boolean;
  failed_at: string;
}

export interface ImageUpdateAvailableData {
  current_version: string;
  latest_version: string;
  component: string;
}

export interface ImageStatusResponse {
  status: ImageBuildStatusData;
  versions: {
    loop_version: string;
    claude_version: string;
    built_at: string;
  };
  update_available?: ImageUpdateAvailableData;
}

export interface DockerReclaimable {
  /** Whether the volume rows are sized: sizing volumes takes minutes on a large daemon. */
  volumes_sized: boolean;
  build_cache: number;
  dangling_images: number;
  unused_images: number;
  unused_image_tags: string[];
  anonymous_volumes: number;
  orphan_volumes: number;
  orphan_volume_names: string[];
}

export interface DockerReclaimResult {
  build_cache_reclaimed: number;
  images_reclaimed: number;
  unused_images_reclaimed: number;
  volumes_reclaimed: number;
  total_reclaimed: number;
  /** A count: Docker doesn't say what removing a volume frees. */
  orphan_volumes_removed: number;
}

export interface DaemonInfo {
  running: boolean;
  binaryPath: string | null;
}

declare global {
  interface Window {
    /** Test-observability flag (see loop:test-event): false while the events
     *  WS is down or its onOpen rehydrates are still in flight, true once
     *  they have settled. The BDD harness waits on this before dispatching
     *  synthetic events — rehydrateGateApprovals & co. reconcile against the
     *  backend and would otherwise wipe injected cards that raced the
     *  initial connect on slow runners. */
    __loopWsRehydrated?: boolean;
    loopAPI: {
      getApiUrl: () => Promise<string>;
      getApiToken?: () => Promise<string>;
      showOpenDirectoryDialog?: () => Promise<string | null>;
      showItemInFolder?: (path: string) => Promise<void>;
      onboardLocal?: (dirPath: string) => Promise<{ ok: boolean; output?: string; error?: string }>;
      onNavigateChannel: (callback: (channelId: string) => void) => () => void;
      getDaemonInfo: () => Promise<DaemonInfo>;
      restartDaemon: () => Promise<DaemonInfo>;
      onOpenSettings: (callback: () => void) => () => void;
      getUpdateStatus?: () => Promise<UpdateStatus>;
      downloadUpdate?: () => Promise<void>;
      installUpdate?: () => Promise<void>;
      onUpdateStatus?: (callback: (status: UpdateStatus) => void) => () => void;
      openChannel?: (channelId: string) => void;
      notifyTurnEnd?: () => void;
      notifyApprovalNeeded?: (reqId?: string) => void;
      notifyApprovalResolved?: (reqId?: string) => void;
      /** Replace the dock-bouncer's pending-approval set with this canonical
       *  list of req_ids. Called on WS reconnect so the renderer's view of
       *  reality wins over any stale entries left over from a prior session. */
      reconcileApprovals?: (reqIds: string[]) => void;
      setTheme?: (name: string) => void;
      onThemeChanged?: (callback: (name: string) => void) => () => void;
      openExternal?: (url: string) => Promise<void>;
      /** The OS microphone access state; with ask, prompts when undecided (macOS). */
      microphoneAccess?: (ask?: boolean) => Promise<string>;
      /** Menu bar inbox: what waits on the owner, for the tray icon. */
      inboxReport?: (report: { count: number; flash: boolean }) => void;
      /** Menu bar inbox: pinned stays up on every Space; unpinned hides on blur. */
      setInboxPinned?: (pinned: boolean) => void;
      /** Menu bar inbox: opens a channel in an app window. */
      openChannelFromInbox?: (channelId: string) => void;
      /** Menu bar inbox: hides it. */
      moveInbox?: (x: number, y: number) => void;
      closeInbox?: () => void;
      /** Menu bar inbox: called when it's shown or hidden. */
      onInboxShown?: (callback: (shown: boolean) => void) => () => void;
    };
  }
}
