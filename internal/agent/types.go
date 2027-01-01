package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AgentRequest is the input sent to the agent runner.
// ChatAgentID is the agent ID of chat runs: the batch runs that answer
// channel messages and scheduled tasks.
const ChatAgentID = "chat"

// PluginAgentPrefix starts the agent ID of a run a plugin asked for (see
// PluginAgentID).
const PluginAgentPrefix = "plugin-"

// PluginAgentID is the agent ID of a run of the plugin pluginID's agent.
func PluginAgentID(pluginID, agentID string) string {
	return PluginAgentPrefix + pluginID + "-" + agentID
}

type AgentRequest struct {
	SessionID   string `json:"session_id"`
	ForkSession bool   `json:"fork_session,omitempty"`
	// ResumeAt is the transcript uuid a forked batch run resumes SessionID
	// at: the fork keeps the session's messages up to and including that
	// entry and drops the rest (--resume-session-at). Only honoured with
	// ForkSession; a learn pass or an explanation uses it to see a session
	// that ends with the turn it reviews.
	ResumeAt     string         `json:"resume_at,omitempty"`
	Messages     []AgentMessage `json:"messages"`
	SystemPrompt string         `json:"system_prompt"`
	// SubagentSystemPrompt is appended to the system prompt of every
	// Task-tool subagent the run spawns (and to nested ones), separately
	// from SystemPrompt — which the CLI applies to the main agent only.
	// Review runs need this: /code-review derives its candidate findings
	// in fan-out subagents, so context that only reaches the orchestrator
	// (the line rule) never reaches the agents doing the reviewing.
	SubagentSystemPrompt string `json:"subagent_system_prompt,omitempty"`
	ChannelID            string `json:"channel_id"`
	AuthorID             string `json:"author_id,omitempty"`
	DirPath              string `json:"dir_path,omitempty"`
	ParentDirPath        string `json:"parent_dir_path,omitempty"`
	PlanMode             bool   `json:"plan_mode,omitempty"`
	Prompt               string `json:"prompt,omitempty"`
	AgentID              string `json:"agent_id,omitempty"`
	// Model / Effort override the merged config's claude_model / claude_effort
	// for this run when non-empty (per-channel on-demand override).
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// ReviewMode runs the request as a code-review pass, so that the built-in
	// /code-review command executes in the main session instead of forking a
	// subagent. It takes ReportFindings out of claude_batch_disallowed_tools
	// and passes --settings with two env keys (see reviewModeSettings):
	//
	//   - CLAUDE_CODE_REPORT_FINDINGS=1. The command runs inline only when
	//     this is set AND ReportFindings is available AND the output format is
	//     stream-json (batch runs always are); otherwise it forks. A fork emits
	//     nothing on the parent stream — the run looks hung for minutes — and
	//     its findings never reach a tool call the parent can see.
	//   - CLAUDE_CODE_SUBAGENT_MODEL=inherit, which every run passes (see
	//     runSettings), so any subagent that does get spawned runs on this
	//     request's model rather than a host ~/.claude/settings.json value.
	ReviewMode bool `json:"review_mode,omitempty"`
	// ReadOnly runs the request as a learn pass or an explanation over a
	// chat run: its built-in tools are limited to the read-only --tools
	// allowlist, and on top of the batch denials every Loop tool that
	// changes state is denied, so the run can only look (and a learn pass
	// propose).
	ReadOnly bool `json:"read_only,omitempty"`
	// AllowMonitor takes Claude's Monitor tool out of
	// claude_batch_disallowed_tools for this one-shot run. A scheduled task
	// run sets it: the CLI keeps a --print run going while a monitor
	// watches, and starts a turn for each event it reports.
	AllowMonitor bool `json:"allow_monitor,omitempty"`
	// AllowTools are Loop MCP tools a ReadOnly run may call after all, out
	// of the ones it is denied: the review verification step records
	// verdicts through update_review_comment.
	AllowTools []string `json:"allow_tools,omitempty"`
	// MCPArgs are added to the built-in loop MCP server's args; a plugin's
	// agent run gets the plugin's tools through them.
	MCPArgs []string `json:"mcp_args,omitempty"`
	// OnTurn is called for each assistant turn's text content during streaming,
	// with where that text sits in the session's transcript (see TurnRef).
	// When set, the runner follows container logs in real-time instead of waiting
	// for the container to exit. When nil, the runner uses the existing
	// wait-then-read behavior.
	OnTurn func(text string, ref TurnRef) `json:"-"`
	// OnToolUse is called for each tool invocation in an assistant turn.
	// toolUseID is the per-block id from the assistant message; pairs with
	// the toolUseID delivered by OnToolResult.
	OnToolUse func(toolUseID, name, input string) `json:"-"`
	// OnToolUseRaw sees the same invocations as OnToolUse, but rawInput is the
	// tool's argument JSON verbatim instead of the chat-facing summary — which
	// is lossy, and empty for tools whose schema the summarizer doesn't know.
	// Set this (not OnToolUse) when the arguments have to be decoded.
	OnToolUseRaw func(toolUseID, name, rawInput string) `json:"-"`
	// OnActivity is called for model detection and system events (subagent progress).
	OnActivity func(activity, detail string) `json:"-"`
	// OnBackgroundTasks is called with every task the run has running in the
	// background each time that set changes, mid-turn too; empty when none
	// are left.
	OnBackgroundTasks func(tasks []BackgroundTask) `json:"-"`
	// OnSuggestion is called with the next prompt the CLI predicts the user
	// will send, after the turn's result, when Suggest asked for one.
	OnSuggestion func(text string) `json:"-"`
	// OnThinking is called for each "thinking" content block emitted by the
	// assistant (extended thinking). Empty blocks are not delivered.
	OnThinking func(text string) `json:"-"`
	// OnToolResult is called for each tool_result block emitted on a "user"
	// stream-json line. output is already truncated by the runner; isError
	// reflects the upstream is_error flag, and images are the base64-encoded
	// images the result carries.
	OnToolResult func(toolUseID, output string, isError bool, images []string) `json:"-"`
	// OnSession is called with the session the run writes to, as soon as an
	// assistant event reports it and again whenever it changes. A forked run
	// writes to a new session before it has said anything, and a run stopped
	// at an ask or plan card may never send a text turn or a final result.
	OnSession func(sessionID string) `json:"-"`
	// OnContainer is called with the id of the container the run's agent
	// runs in, before any of the run's events: a new container's, or the
	// live session's when the run is one of its turns.
	OnContainer func(containerID string) `json:"-"`
	// Live runs the request as a turn of the channel's live session when one
	// is running (see LiveHooks); without one it runs as usual.
	Live bool `json:"live,omitempty"`
	// Suggest asks the CLI to predict the user's next prompt after each
	// turn, when the config's claude_prompt_suggestions allows.
	Suggest bool `json:"suggest,omitempty"`
}

// LiveHooks is how a live session reports what happens between the turns it
// is given: one long-lived claude process can start turns by itself, when a
// background task it started ends.
type LiveHooks struct {
	// BeginTurn is called when the process starts a turn by itself. The
	// returned request's callbacks get the turn's events, and done gets its
	// outcome. A nil request leaves the turn unstreamed; done still gets
	// the outcome.
	BeginTurn func() (req *AgentRequest, done func(*AgentResponse, error))
	// Activity gets the activity reported while no turn runs.
	Activity func(activity, detail string)
	// BackgroundTasks gets the background tasks, as OnBackgroundTasks does,
	// while no turn runs.
	BackgroundTasks func(tasks []BackgroundTask)
	// Ended is called once, when the session ends, with why.
	Ended func(reason string)
	// Restarted is called when the session's process was replaced by a new
	// one, with why; what was set on the old process, such as by control
	// requests, is gone.
	Restarted func(reason string)
	// System gets the session's "system" events but a turn's "init", by
	// subtype, as the CLI wrote them.
	System func(subtype string, event json.RawMessage)
	// Prompt gets the user message of a turn started from outside Loop.
	Prompt func(text string)
	// AddTaken gets the uuid of a message added to the running turn (see
	// AddToLiveTurn) once the process has taken it in.
	AddTaken func(uuid string)
	// QuickReply gets the short answer Claude Code gives a person's message
	// added to the running turn (see AddToLiveTurn) while the message waits
	// for the turn to take it in, with the uuid the message was written
	// under. A later one for the same message replaces it. Set, it makes the
	// session ask the process whether it gives quick replies at all.
	QuickReply func(uuid, text string)
	// Suggestion gets the next prompt the process predicts after a turn,
	// as OnSuggestion does; it comes after the turn's result, so no turn
	// is running to take it.
	Suggestion func(text string)
}

// LiveInfo describes a channel's live session.
type LiveInfo struct {
	ChannelID string    `json:"channel_id,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
	SessionID string    `json:"session_id,omitempty"`
	// Busy is set while a turn runs.
	Busy bool `json:"busy"`
	// Background describes the background tasks the process waits on, ""
	// when there are none.
	Background string `json:"background,omitempty"`
	// BackgroundTasks are those tasks.
	BackgroundTasks []BackgroundTask `json:"background_tasks,omitempty"`
	// HeldQuickReplies is set when the process gives quick replies to the
	// messages held behind its running turn (set_message_waiting).
	HeldQuickReplies bool `json:"-"`
}

// BackgroundTask is a task a claude process runs in the background: a shell
// command, a Monitor, a subagent or a workflow.
type BackgroundTask struct {
	// ID is the CLI's task id, which stops the task in a live session.
	ID string `json:"id"`
	// Type is the CLI's task type, e.g. local_bash or local_agent, or
	// monitor for a task Claude's Monitor tool started.
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	// Command is the shell command a background command or a Monitor
	// runs; "" for other tasks, and until the CLI names the tool call that
	// started the task.
	Command string `json:"command,omitempty"`
	// StartedAt is when the task was first reported running. The CLI says
	// no more: a foreground task sent to the background starts then.
	StartedAt time.Time `json:"started_at"`
	// OutputPath is the file the CLI writes the task's output to, where
	// the claude process runs; "" until the tool call that started the
	// task reports it.
	OutputPath string `json:"output_path,omitempty"`
	// SessionID is the Claude session that started the task. The CLI keeps
	// every task's output under a folder named after it, so the file of a
	// task that never reports one (a Monitor's) can still be found there.
	SessionID string `json:"session_id,omitempty"`
}

// BackgroundSummary describes background tasks in a line, e.g.
// "2 background tasks: watch CI, build image"; "" when there are none.
func BackgroundSummary(tasks []BackgroundTask) string {
	if len(tasks) == 0 {
		return ""
	}
	noun := "background task"
	if len(tasks) > 1 {
		noun += "s"
	}
	var descs []string
	for _, t := range tasks {
		if t.Description != "" {
			descs = append(descs, t.Description)
		}
	}
	if len(descs) == 0 {
		return fmt.Sprintf("%d %s", len(tasks), noun)
	}
	return fmt.Sprintf("%d %s: %s", len(tasks), noun, strings.Join(descs, ", "))
}

// TurnRef locates an assistant text event in Claude Code's session
// transcript: the session it was written to and its entry's uuid. A turn's
// last text is the last entry of its chain, so resuming a fork at that uuid
// (see AgentRequest.ResumeAt) gives the session as it was when the turn
// ended. Both are empty when the event didn't carry them (a subagent's text,
// or an older CLI).
type TurnRef struct {
	SessionID string
	UUID      string
}

// AgentMessage represents a single message in the conversation context.
type AgentMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AgentResponse is the output from the agent runner.
type AgentResponse struct {
	Response   string `json:"response"`
	SessionID  string `json:"session_id"`
	Error      string `json:"error,omitempty"`
	DurationMs int    `json:"duration_ms,omitempty"`
	NumTurns   int    `json:"num_turns,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	Model      string `json:"model,omitempty"`
	// ContainerID is the container the run's agent ran in, as reported to
	// AgentRequest.OnContainer; the orchestrator sets it.
	ContainerID string `json:"-"`
}

// BuildPrompt returns the prompt text for this request.
// When resuming a session, only the latest message is sent to avoid redundancy.
func (r *AgentRequest) BuildPrompt() string {
	switch {
	case r.SessionID != "" && r.Prompt != "":
		return r.Prompt
	case r.SessionID != "" && len(r.Messages) > 0:
		return r.Messages[len(r.Messages)-1].Content
	default:
		if len(r.Messages) == 0 {
			return r.Prompt
		}
		// A lone slash-command message must stay bare: a "role: " prefix
		// stops the CLI from expanding it as a user-invoked skill, which is
		// the only way to run skills shipped with disable-model-invocation.
		if len(r.Messages) == 1 && strings.HasPrefix(r.Messages[0].Content, "/") {
			return r.Messages[0].Content
		}
		var prompt string
		for _, msg := range r.Messages {
			prompt += fmt.Sprintf("%s: %s\n", msg.Role, msg.Content)
		}
		return prompt
	}
}
