package db

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/types"
)

// Channel represents a chat platform channel where the bot operates.
type Channel struct {
	ID          int64             `json:"id"`
	ChannelID   string            `json:"channel_id"`
	GuildID     string            `json:"guild_id"`
	Name        string            `json:"name"`
	DirPath     string            `json:"dir_path"`
	ParentID    string            `json:"parent_id"`
	Platform    types.Platform    `json:"platform"`
	Active      bool              `json:"active"`
	SessionID   string            `json:"session_id"`
	Permissions types.Permissions `json:"permissions"`
	Worktree    bool              `json:"worktree"`
	// BaseBranch is the branch a worktree thread was created from. Empty for
	// non-worktree channels and for worktrees created before this was tracked.
	BaseBranch string `json:"base_branch"`
	Locked     bool   `json:"locked"`
	// ModelOverride / EffortOverride replace the config's claude_model /
	// claude_effort for this channel's agent runs when non-empty. Set from the
	// chat UI per channel/thread/worktree; empty means inherit from config.
	ModelOverride  string `json:"model_override"`
	EffortOverride string `json:"effort_override"`
	// TaskID is the scheduled task whose thread this is; 0 for any other
	// channel or thread. Set when a task creates its thread and kept when the
	// thread is renamed or the task deleted.
	TaskID int64 `json:"task_id"`
	// Description says what a thread is for, in a line or two. Set from the
	// sidebar or by the thread's agent; empty when there's none.
	Description string `json:"description"`
	// TicketURL links the channel or thread to its ticket in Jira, GitHub
	// or any other tracker; empty when there's none.
	TicketURL string `json:"ticket_url"`
	// Tags label the channel or thread for the sidebar's tag: search;
	// sorted, lowercase and without duplicates. Empty when there's none.
	Tags []string `json:"tags"`
	// LearnOverride turns the end-of-run learn pass on ("on") or off ("off")
	// for this channel; empty inherits the config's learn.enabled.
	LearnOverride string `json:"learn_override"`
	// ExplainOverride turns explaining each finished turn on ("on") or off
	// ("off") for this channel; empty inherits the config's explain.enabled.
	ExplainOverride string `json:"explain_override"`
	// Kind is ChannelKindLearn or ChannelKindExplain for the hidden thread a
	// channel's learn passes or explanations run in, PluginKind(id) for the
	// one a plugin's agent runs use; empty for every other channel and
	// thread.
	Kind string `json:"kind"`
	// Position orders the channel among its siblings, those with the same
	// ParentID, in the sidebar: lowest first.
	Position  int64     `json:"position"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Kinds of hidden thread. ChannelKindLearn runs a channel's learn passes,
// ChannelKindExplain its explanations, ChannelKindPromptEdit the composer's
// edits by voice. A plugin's agent runs use a kind of their own,
// ChannelKindPluginPrefix followed by the plugin's id (see PluginKind).
const (
	ChannelKindLearn        = "learn"
	ChannelKindExplain      = "explain"
	ChannelKindPromptEdit   = "prompt-edit"
	ChannelKindPluginPrefix = "plugin:"
)

// PluginKind is the kind of the hidden thread plugin pluginID's agent runs
// use.
func PluginKind(pluginID string) string {
	return ChannelKindPluginPrefix + pluginID
}

// PluginOfKind returns the plugin id kind names and true when kind is a
// plugin's hidden thread kind, "" and false otherwise.
func PluginOfKind(kind string) (string, bool) {
	id, ok := strings.CutPrefix(kind, ChannelKindPluginPrefix)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// ChannelKindSide marks a side chat: a thread of its parent the user chats
// in from a pane of its own, either a fork of the parent's session or a
// fresh one. Unlike a hidden thread it is a plain chat, but like one it is
// never listed in the sidebar or search.
const ChannelKindSide = "side"

// IsUnlistedKind reports whether kind marks a channel the sidebar and search
// never list: a hidden thread or a side chat.
func IsUnlistedKind(kind string) bool {
	return kind == ChannelKindSide || IsHiddenKind(kind)
}

// IsHiddenKind reports whether kind marks a hidden thread, one the user
// never sees in the sidebar, search or session import.
func IsHiddenKind(kind string) bool {
	switch kind {
	case ChannelKindLearn, ChannelKindExplain, ChannelKindPromptEdit:
		return true
	}
	_, ok := PluginOfKind(kind)
	return ok
}

// Values of Channel.LearnOverride and Channel.ExplainOverride; empty inherits
// the config.
const (
	LearnOn  = "on"
	LearnOff = "off"
)

// LearnEnabled is the channel's effective learn switch: its override when it
// has one, else def, the config's learn.enabled.
func (c *Channel) LearnEnabled(def bool) bool {
	return overrideEnabled(c.LearnOverride, def)
}

// ExplainEnabled is the channel's effective explain switch: its override
// when it has one, else def, the config's explain.enabled.
func (c *Channel) ExplainEnabled(def bool) bool {
	return overrideEnabled(c.ExplainOverride, def)
}

// overrideEnabled resolves an on/off/inherit switch against its default.
func overrideEnabled(override string, def bool) bool {
	switch override {
	case LearnOn:
		return true
	case LearnOff:
		return false
	}
	return def
}

// StaleRunningMessage describes a (channel_id, msg_id) pair returned by
// ResetStaleRunningMessages so the caller can broadcast per-channel
// messages.processed events for rows it cleaned up at startup.
type StaleRunningMessage struct {
	ChannelID string
	MsgID     string
}

// Paused-channel kinds: the card type a channel is parked on.
const (
	PausedKindAsk  = "ask"
	PausedKindPlan = "plan"
)

// PausedChannel is a persisted ask/plan card park. It mirrors the
// orchestrator's in-memory parked state so a daemon restart can restore it —
// otherwise the card can't rehydrate and the startup pending-message resume
// re-runs the trigger past the unanswered card. Mode preserves the triggering
// run's composer mode (e.g. "plan") so an ask answered mid-plan resumes in
// plan mode; Data is the broadcast event payload JSON used to rehydrate the
// card.
// TagCount is a tag in use and how many channels and threads carry it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type PausedChannel struct {
	ChannelID string
	Kind      string
	Mode      string
	Data      string
}

// MessageKind discriminates real chat messages from JSONL-backed agent events
// stored in the same table.
type MessageKind string

const (
	MessageKindMessage    MessageKind = "message"
	MessageKindThinking   MessageKind = "thinking"
	MessageKindToolUse    MessageKind = "tool_use"
	MessageKindToolResult MessageKind = "tool_result"
	MessageKindCompacting MessageKind = "compacting"
	// MessageKindRewind marks where the user rewound the conversation; its
	// Content is the msg_id of the message it was rewound to.
	MessageKindRewind MessageKind = "rewind"
	// MessageKindFork marks where a forked thread's own conversation
	// starts. Its SessionID is the session it was forked from, and its Tags
	// name the channel or thread it was forked from (origin_channel,
	// origin_channel_name) and, for a fork at a message, that message
	// (origin_message).
	MessageKindFork MessageKind = "fork"
)

// TagImages is the tag of a tool result's row that names the saved images it
// carries, separated by commas.
const TagImages = "images"

// Message represents either a chat message or an agent event row. Agent event
// rows (kind != "message") carry inline content captured from the docker
// stream at run time; ToolName / IsError add the metadata that doesn't fit in
// Content.
//
// IsTriggered / IsRunning / Priority / Mode drive the DB-pull processor: the
// orchestrator's per-channel processor loop reads these to claim the next
// eligible row (ORDER BY priority DESC, id ASC). IsTriggered marks rows the
// agent should run on (bot mention, DM, prefix, reply). IsRunning is the
// per-row claim flag. Priority lets an interrupt-prompt insert in front of
// queued rows without deleting them. Mode persists "plan" vs "" so the
// processor can rebuild the agent request.
type Message struct {
	ID            int64       `json:"id"`
	ChatID        int64       `json:"chat_id"`
	ChannelID     string      `json:"channel_id"`
	MsgID         string      `json:"msg_id"`
	AuthorID      string      `json:"author_id"`
	AuthorName    string      `json:"author_name"`
	Content       string      `json:"content"`
	IsBot         bool        `json:"is_bot"`
	IsProcessed   bool        `json:"is_processed"`
	IsTriggered   bool        `json:"is_triggered,omitempty"`
	IsRunning     bool        `json:"is_running,omitempty"`
	Priority      int         `json:"priority,omitempty"`
	Mode          string      `json:"mode,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	Kind          MessageKind `json:"kind"`
	ChainPosition int64       `json:"chain_position"`
	ToolUseID     string      `json:"tool_use_id,omitempty"`
	ToolName      string      `json:"tool_name,omitempty"`
	IsError       bool        `json:"is_error,omitempty"`
	// TriggerMsgID is the msg_id of the user message that triggered the agent
	// run that produced this row. Set on bot replies and agent-event rows
	// (thinking, tool_use, tool_result, compacting). Empty for user-authored
	// rows and for legacy pre-migration rows.
	TriggerMsgID string `json:"trigger_msg_id,omitempty"`
	// Tags are key/value facts about the message, such as the channel it was
	// sent from. Empty for most rows.
	Tags map[string]string `json:"tags,omitempty"`
	// NotBefore is a unix-seconds timestamp before which the drain/claim must
	// not run this row. 0 (the common case) means eligible immediately. Set via
	// the delayed queue_message path to schedule a follow-up turn for later.
	NotBefore int64 `json:"not_before,omitempty"`
	// EditHoldUntil is a unix-seconds lease taken while the user edits this
	// queued row. Until it passes (or is released) the claim won't start the
	// row, and — to keep queue order — won't start anything queued behind it.
	EditHoldUntil int64 `json:"edit_hold_until,omitempty"`
	// AddUUID is set while the message waits to be taken into the running
	// turn it was added to: Loop wrote it to the live session under this
	// uuid, and the row is marked processed when the session echoes it back.
	// Such a row is neither claimable nor editable; if the session ends first
	// the row is requeued as an ordinary triggered message and this is
	// cleared.
	AddUUID string `json:"add_uuid,omitempty"`
	// QuickReply is Claude Code's short answer to a message added to a
	// running turn, given while the message waited for the turn to take it
	// in. The turn reads the message with it, so it is no reply of its own.
	QuickReply string `json:"quick_reply,omitempty"`
	// QuickReplyAt is when the quick reply arrived; nil while there is none.
	QuickReplyAt *time.Time `json:"quick_reply_at,omitempty"`
	// SessionID and TranscriptUUID locate a chat message in Claude Code's
	// session transcript: a bot text turn's entry (see agent.TurnRef), or a
	// user message's prompt entry, recorded once its run ends. Empty on
	// other rows and older messages.
	SessionID      string `json:"-"`
	TranscriptUUID string `json:"-"`
	// ContainerID is the container the agent run that wrote the row ran in:
	// a path in it names a file there. Empty on rows no run wrote and on
	// older rows.
	ContainerID string `json:"container_id,omitempty"`
	// Forkable reports that the conversation can be forked at this message:
	// it records where it sits in the transcript.
	Forkable bool `json:"forkable,omitempty"`
}

// ScheduledTask represents a task scheduled for execution.
type ScheduledTask struct {
	ID              int64     `json:"id"`
	ChannelID       string    `json:"channel_id"`
	GuildID         string    `json:"guild_id"`
	Schedule        string    `json:"schedule"`
	Type            TaskType  `json:"type"`
	Prompt          string    `json:"prompt"`
	Enabled         bool      `json:"enabled"`
	NextRunAt       time.Time `json:"next_run_at"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	TemplateName    string    `json:"template_name"`
	AutoDeleteSec   int       `json:"auto_delete_sec"`
	ThreadID        string    `json:"thread_id"`
	Worktree        bool      `json:"worktree"`
	OriginBranch    string    `json:"origin_branch"`
	UpdateBeforeRun bool      `json:"update_before_run"`
	Running         bool      `json:"running"`
	WorkflowName    string    `json:"workflow_name"`
	WorkflowInputs  string    `json:"workflow_inputs"`
	// BashScript, when non-empty, makes the task run this script in the
	// channel's agent container instead of an agent prompt or workflow.
	BashScript string `json:"bash_script"`
	// PluginID and PluginAction, when set, make the task ask the plugin's
	// container in the channel to run the action. Loop creates these tasks
	// as a project enables the plugin.
	PluginID     string `json:"plugin_id,omitempty"`
	PluginAction string `json:"plugin_action,omitempty"`
}

// TaskType represents the type of scheduled task.
type TaskType string

const (
	TaskTypeCron     TaskType = "cron"
	TaskTypeInterval TaskType = "interval"
	TaskTypeOnce     TaskType = "once"
	// TaskTypeManual tasks have no schedule and are never auto-run by the
	// poller; they only execute when triggered explicitly ("run now").
	TaskTypeManual TaskType = "manual"
)

// TaskRunLog records the execution history of a scheduled task.
type TaskRunLog struct {
	ID           int64     `json:"id"`
	TaskID       int64     `json:"task_id"`
	Status       RunStatus `json:"status"`
	ResponseText string    `json:"response_text"`
	ErrorText    string    `json:"error_text"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
}

// RunStatus represents the execution status of a task run.
type RunStatus string

const (
	RunStatusRunning RunStatus = "running"
	RunStatusSuccess RunStatus = "success"
	RunStatusFailed  RunStatus = "failed"
	// RunStatusStopped is a run the user stopped, with Stop or by steering
	// a queued message past it.
	RunStatusStopped RunStatus = "stopped"
)

// WorkflowRunStatus represents the status of a workflow run.
type WorkflowRunStatus string

const (
	WorkflowRunStatusRunning   WorkflowRunStatus = "running"
	WorkflowRunStatusCompleted WorkflowRunStatus = "completed"
	WorkflowRunStatusFailed    WorkflowRunStatus = "failed"
	WorkflowRunStatusPaused    WorkflowRunStatus = "paused"
	WorkflowRunStatusCancelled WorkflowRunStatus = "cancelled"
)

// NodeRunStatus represents the status of a workflow node run.
type NodeRunStatus string

const (
	NodeRunStatusPending NodeRunStatus = "pending"
	NodeRunStatusRunning NodeRunStatus = "running"
	NodeRunStatusSuccess NodeRunStatus = "success"
	NodeRunStatusFailed  NodeRunStatus = "failed"
	NodeRunStatusSkipped NodeRunStatus = "skipped"
)

// WorkflowRun records the execution of a workflow.
type WorkflowRun struct {
	ID           string            `json:"id"`
	WorkflowName string            `json:"workflow_name"`
	ChannelID    string            `json:"channel_id"`
	DirPath      string            `json:"dir_path"`
	WorktreePath string            `json:"worktree_path"`
	Status       WorkflowRunStatus `json:"status"`
	Inputs       string            `json:"inputs"`
	PausedNodeID string            `json:"paused_node_id"`
	ErrorText    string            `json:"error_text"`
	WorkflowDef  string            `json:"workflow_def,omitempty"` // JSON snapshot of definition at start
	StartedAt    time.Time         `json:"started_at"`
	FinishedAt   *time.Time        `json:"finished_at"`
}

// NodeRun records the execution of a single workflow node.
type NodeRun struct {
	ID        int64         `json:"id"`
	RunID     string        `json:"run_id"`
	NodeID    string        `json:"node_id"`
	Iteration int           `json:"iteration"`
	Status    NodeRunStatus `json:"status"`
	// Input is the node's rendered input: the bash script for bash nodes, the
	// resolved prompt for prompt nodes. Empty for loop/approval nodes.
	Input string `json:"input"`
	// SessionID is the Claude session id a prompt node's agent run produced, so
	// its transcript is locatable and resumable. Empty for non-prompt nodes.
	SessionID string `json:"session_id"`
	Output    string `json:"output"`
	// Data is a plugin tool node's structured result, a JSON object; nil
	// for other nodes.
	Data            json.RawMessage `json:"data,omitempty"`
	ErrorText       string          `json:"error_text"`
	Attempt         int             `json:"attempt"`
	StartedAt       *time.Time      `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at"`
	LastHeartbeatAt *time.Time      `json:"last_heartbeat_at,omitempty"`
}

// MemoryFileInfo holds a distinct file_path + dir_path pair from the memory_files table.
type MemoryFileInfo struct {
	FilePath string `json:"file_path"`
	DirPath  string `json:"dir_path"`
}

// MemoryFile represents an indexed memory file (or chunk) with its embedding.
// ChunkIndex 0 is the header row (stores content_hash for the whole file).
// ChunkIndex 1+ are content chunks with embeddings for large files.
// Small files use a single row with ChunkIndex 0 that has both hash and embedding.
type MemoryFile struct {
	ID          int64     `json:"id"`
	FilePath    string    `json:"file_path"`
	ChunkIndex  int       `json:"chunk_index"`
	Content     string    `json:"content"`
	ContentHash string    `json:"content_hash"`
	Embedding   []byte    `json:"embedding"`
	Dimensions  int       `json:"dimensions"`
	DirPath     string    `json:"dir_path"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Kinds of learn proposal.
const (
	LearnKindPromptShortcut = "prompt_shortcut"
	LearnKindBashShortcut   = "bash_shortcut"
	LearnKindScheduledTask  = "scheduled_task"
	LearnKindGateRule       = "gate_rule"
	LearnKindMount          = "mount"
	LearnKindRename         = "rename"
	LearnKindDescription    = "description"
	LearnKindTicketURL      = "ticket_url"
	LearnKindMemory         = "memory"
)

// Statuses of a learn proposal. Applying is held while it's being applied,
// so a double click can't apply it twice; a failed one can be retried.
// Withdrawn is set by a later learn pass that found the proposal stale.
const (
	LearnPending   = "pending"
	LearnApplying  = "applying"
	LearnApplied   = "applied"
	LearnDismissed = "dismissed"
	LearnFailed    = "failed"
	LearnWithdrawn = "withdrawn"
)

// LearnProposal is one change a learn pass suggests for a channel. Payload is
// the kind's JSON body; nothing is applied until the user accepts it.
type LearnProposal struct {
	ID             int64  `json:"id"`
	ChannelID      string `json:"channel_id"`
	LearnChannelID string `json:"learn_channel_id"`
	// MessageID is the turn (its last bot message) whose learn pass filed
	// the proposal; empty when it isn't known.
	MessageID string `json:"message_id,omitempty"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Rationale string `json:"rationale"`
	Payload   string `json:"payload"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	// WithdrawnReason says why a learn pass withdrew the proposal.
	WithdrawnReason string    `json:"withdrawn_reason,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Statuses of a learn pass. Passes queue in their learn thread and each
// runs in turn; superseded is only found on passes from before they did,
// when a newer run's pass replaced one still waiting.
const (
	LearnPassQueued     = "queued"
	LearnPassRunning    = "running"
	LearnPassDone       = "done"
	LearnPassFailed     = "failed"
	LearnPassSuperseded = "superseded"
)

// ConfigRevision is the content a config file had at one point.
type ConfigRevision struct {
	ID      int64  `json:"id"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Hash    string `json:"hash"`
	// Source is what wrote the content: the Loop surface that saved it
	// ("settings", "learn", "restore:<id>", …), ConfigSourceExternal for an
	// edit Loop didn't make, or ConfigSourceInitial for the content Loop
	// first saw.
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

// ConfigRevisionFile is a file with recorded revisions: how many it has
// and when its newest one was stored.
type ConfigRevisionFile struct {
	Path      string    `json:"path"`
	Revisions int       `json:"revisions"`
	UpdatedAt time.Time `json:"updated_at"`
}

// The ConfigRevision sources Loop doesn't write itself.
const (
	ConfigSourceExternal = "external"
	ConfigSourceInitial  = "initial"
)

// LearnPass is one learn pass over a turn in a channel, the turn whose last
// bot message is MessageID. It runs in the channel's hidden learn thread,
// started by the message TriggerMsgID there.
type LearnPass struct {
	ID             int64     `json:"id"`
	ChannelID      string    `json:"channel_id"`
	MessageID      string    `json:"message_id"`
	LearnChannelID string    `json:"learn_channel_id"`
	TriggerMsgID   string    `json:"-"`
	Status         string    `json:"status"`
	Error          string    `json:"error,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	// MessageRowID is the reviewed turn's bot message row id, filled in by
	// ListLearnPasses; zero when the message is gone.
	MessageRowID int64 `json:"message_row_id,omitempty"`
}

// LearnWithdrawal is an open proposal a learn pass withdraws, and why.
type LearnWithdrawal struct {
	ID     int64
	Reason string
}

// Statuses of an explanation. Queued and running are held while its run is
// pending, so a second click can't start it twice; done and failed ones can
// be explained again.
const (
	ExplainQueued  = "queued"
	ExplainRunning = "running"
	ExplainDone    = "done"
	ExplainFailed  = "failed"
)

// Explanation is the write-up of one turn in a channel, the turn whose last
// bot message is MessageID. It's written by a run in the channel's hidden
// explain thread, the one started by the message TriggerMsgID there.
type Explanation struct {
	ID               int64     `json:"id"`
	ChannelID        string    `json:"channel_id"`
	MessageID        string    `json:"message_id"`
	ExplainChannelID string    `json:"explain_channel_id"`
	TriggerMsgID     string    `json:"-"`
	Status           string    `json:"status"`
	Content          string    `json:"content"`
	Error            string    `json:"error,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	// The explained turn, filled in by ListExplanations: the bot message's
	// row id (for linking to it) and the start of its prompt and reply.
	// Zero or empty when the message is gone.
	MessageRowID int64  `json:"message_row_id,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
	Reply        string `json:"reply,omitempty"`
}

// Walkthrough is a guided tour over files that an agent shows in the app's
// editor: steps shown one at a time, each a highlighted line range with an
// explanation on top. Steps is nil in a listing, which has StepCount.
type Walkthrough struct {
	ID        int64             `json:"id"`
	ChannelID string            `json:"channel_id"`
	Title     string            `json:"title"`
	StepCount int               `json:"step_count"`
	Steps     []WalkthroughStep `json:"steps,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

// WalkthroughStep is one step of a Walkthrough: lines StartLine to EndLine
// (from 1, inclusive) of the file at Path, as the agent named it. Anchor is
// the text those lines held when the walkthrough was made, which the editor
// finds the step by once the file has changed.
type WalkthroughStep struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Anchor    string `json:"anchor"`
	Title     string `json:"title,omitempty"`
	Body      string `json:"body"`
}
