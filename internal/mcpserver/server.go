package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/radutopala/loop/internal/plugin"
)

// HTTPClient abstracts HTTP calls for testability.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// Server wraps the MCP server with tools for task scheduling.
type Server struct {
	channelID        string
	apiURL           string
	authorID         string
	agentID          string
	agentSender      bool
	dirPath          string
	memoryEnabled    bool
	workflowsEnabled bool
	learnTools       bool
	pluginID         string
	pluginTools      []plugin.Tool
	mcpServer        *mcp.Server
	httpClient       HTTPClient
	logger           *slog.Logger
}

// MemoryOption configures optional memory search for the MCP server.
type MemoryOption func(*Server)

// WithMemoryAPI enables memory search tools via the daemon's HTTP API.
// dirPath is the project directory; if empty, the server falls back to channel_id for lookups.
func WithMemoryAPI(dirPath string) MemoryOption {
	return func(s *Server) {
		s.memoryEnabled = true
		s.dirPath = dirPath
	}
}

// WithWorkflowAPI enables workflow-related MCP tools.
func WithWorkflowAPI() MemoryOption {
	return func(s *Server) {
		s.workflowsEnabled = true
	}
}

// DirPath returns the project directory used for memory lookups.
func (s *Server) DirPath() string { return s.dirPath }

// New creates a new MCP server with scheduler tools. Every request a tool
// sends is checked against the API's routes and handlers by
// internal/api/mcp_parity_spec_test.go.
func New(channelID, apiURL, authorID string, httpClient HTTPClient, logger *slog.Logger, opts ...MemoryOption) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		channelID:  channelID,
		apiURL:     apiURL,
		authorID:   authorID,
		httpClient: httpClient,
		logger:     logger,
	}

	// Apply options first so agentID is set before creating the MCP server.
	for _, opt := range opts {
		opt(s)
	}

	serverOpts := &mcp.ServerOptions{Logger: logger}
	switch {
	case s.agentSender:
		serverOpts.Instructions = "You are one of this channel's chats. Other agents run in its terminals and its other chats.\n" +
			"Use `list_agents` to discover them; your own chat is marked with *.\n" +
			"Use `send_agent_message` to send one a message by ID: it's typed into a terminal agent's prompt, or queued as a chat's next message.\n" +
			"Messages from other agents arrive as your next message, \"[from <agent id>] <message>\". " +
			"Your reply stays in your chat; to answer the sender, use `send_agent_message`.\n" +
			"To message another channel or thread, use `send_message` with its channel_id."
	case s.agentID != "":
		serverOpts.Instructions = fmt.Sprintf("You are agent %q connected to Loop's inter-agent communication channel.\n", s.agentID) +
			"Your agent ID is marked with * in list_agents output.\n" +
			"Messages from other agents arrive typed into your prompt as \"[from <agent id>] <message>\".\n\n" +
			"IMPORTANT: When you receive a message from another agent, RESPOND IMMEDIATELY. " +
			"Pause what you are doing, act on the message, then resume your work. " +
			"Treat incoming messages like a coworker tapping you on the shoulder.\n\n" +
			"Use `list_agents` to discover other running agents in this channel.\n" +
			"Use `send_agent_message` to send a message to another agent by ID.\n" +
			"To message another channel or thread, use `send_message` with its channel_id.\n" +
			"Use `update_agent_status` to set your name and work summary."
	}
	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    "loop",
		Version: "1.0.0",
	}, serverOpts)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "schedule_task",
		Description: "Create a scheduled task. Use cron expressions (e.g. '0 9 * * *' for daily at 9am) with type 'cron', Go time.Duration (e.g. '5m', '1h') with type 'interval', or RFC3339 timestamp (e.g. '2026-02-09T14:30:00Z') with type 'once' for one-time execution. When using 'once', first check the user's local time to compute the correct offset. Prefer RFC3339 timestamps for absolute scheduling. Optionally set template_name to associate the task with a named template for identification and deduplication.",
	}, s.handleScheduleTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_tasks",
		Description: "List all scheduled tasks for this channel, including those of its worktree threads; set threads to also include its plain threads.",
	}, s.handleListTasks)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "show_task",
		Description: "Show full details of a scheduled task by its ID, including the complete prompt text.",
	}, s.handleShowTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "cancel_task",
		Description: "Cancel a scheduled task by its ID.",
	}, s.handleCancelTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "toggle_task",
		Description: "Enable or disable a scheduled task by its ID.",
	}, s.handleToggleTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "edit_task",
		Description: "Edit a scheduled task's schedule, type, and/or prompt.",
	}, s.handleEditTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "move_task",
		Description: "Move a scheduled task to another thread, worktree thread or the root channel of the same project (e.g. from a worktree thread to the root channel, or back), keeping all its settings. Its thread moves along with it. Tasks can't move to another project.",
	}, s.handleMoveTask)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "create_channel",
		Description: "Create a new channel. The channel will be registered and the bot will auto-join it.",
	}, s.handleCreateChannel)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "create_thread",
		Description: "Create a new thread in the current channel. The thread will be registered and the bot will auto-join it. If a message is provided, the bot posts it as a self-mention to trigger a runner immediately with that task.",
	}, s.handleCreateThread)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "create_worktree_thread",
		Description: "Create a new thread backed by a fresh git worktree, forked from an existing BASE branch (the `branch` arg, e.g. 'main'). Like the +wt button, a new 'worktree/<name>' branch is created off that base and checked out — pass the base to start from, NOT a new branch name (a non-existent ref fails). The thread's working directory is the worktree path. If a message is provided, the bot posts it as a self-mention to trigger a runner immediately with that task.",
	}, s.handleCreateWorktreeThread)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "delete_thread",
		Description: "Delete a thread by its ID. This removes the thread from the platform and the database.",
	}, s.handleDeleteThread)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "fork_thread",
		Description: "Fork a thread by its ID, like the sidebar +fork action: creates a sibling thread that continues the source thread's conversation on a forked Claude session, so the two diverge and the source is left untouched. For a worktree thread, the fork also gets a fresh git worktree branched from the source's committed state. No agent is triggered — call send_message with the returned thread ID to task the fork.",
	}, s.handleForkThread)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "rename_thread",
		Description: "Rename a thread or channel's display name. Only updates the name — sessions and directory are preserved. thread_id is optional — omit it to rename the thread this agent is running in; pass one only to rename another thread or channel, since an ID from earlier in the session may not be this thread's.",
	}, s.handleRenameThread)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "set_thread_description",
		Description: "Set a thread or worktree thread's description: a line or two on what it's for, shown when hovering it in the desktop app's sidebar. thread_id is optional — omit it to describe the thread this agent is running in; pass one only to describe another thread, since an ID from earlier in the session may not be this thread's. An empty description clears it. At most 500 characters.",
	}, s.handleSetThreadDescription)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "set_ticket_url",
		Description: "Link a channel, thread or worktree thread to its ticket: the URL of a Jira issue, GitHub issue or PR, Linear issue or any other tracker's page for the work. Shown when hovering it in the desktop app's sidebar. channel_id is optional — omit it to link the channel or thread this agent is running in. Must be an absolute http(s) URL; an empty ticket_url clears it.",
	}, s.handleSetTicketURL)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "set_tags",
		Description: "Add tags to or remove tags from a channel, thread or worktree thread. Tags group work across the desktop app's sidebar, whose search filters by them (tag:x tag:y text), and show when hovering a row. channel_id is optional — omit it to tag the channel or thread this agent is running in. Tags are lowercased; each holds letters, digits and - _ . /, at most 32 characters, and a row carries at most 20. Call list_tags first and reuse an existing tag over coining a near-duplicate. Returns the tags after.",
	}, s.handleSetTags)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_tags",
		Description: "List the tags in use across every channel and thread, each with how many carry it. Use it to pick an existing tag before set_tags.",
	}, s.handleListTags)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "search_channels",
		Description: "Search for channels and threads. Returns channel IDs, names, directory paths, and active status. Use the query parameter to filter by name.",
	}, s.handleSearchChannels)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "channel_status",
		Description: "Show a channel's tree: the channel, its threads and worktree threads, and theirs, each with what the desktop app's sidebar shows when hovering it. That's its description, ticket, directory, branch (and the base a worktree was cut from), its PR/MR's number, checks and URL, why its ci, cnf and cmt pills are lit (failing checks and why the watcher acted as it did, a merge conflict and its base, unresolved review threads), which PR events send its agent a prompt, its commit, how far it is from its base and upstream, model/effort overrides, and whether its agent is running or it's locked. channel_id is optional — omit it for the tree this agent's channel or thread is in.",
	}, s.handleChannelStatus)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "send_message",
		Description: "Send a message to a channel or thread. channel_id is optional — omit it to target the current channel/thread this agent is running in; use search_channels to find another channel's ID. To trigger the bot in the target channel, include @BotName (e.g. @LoopBot) as plain text in the message — it will be converted to a proper mention automatically. The agent in another channel or thread reads your message with a label naming your channel and how to answer it, unless it is a slash command. If that agent is running, the message is queued behind its run or added to its running turn, whichever send mode the user picked in the composer (a steer mode adds). A message to your own channel/thread is always queued as a follow-up turn.",
	}, s.handleSendMessage)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "queue_message",
		Description: "Queue a follow-up prompt for yourself in the current channel/thread/worktree. The prompt is enqueued as a new turn behind any currently-running or already-queued work and appears in the chat's queued-messages list. Set interrupt=true to cancel the active run and jump the queue so it runs next. Set delay_seconds to defer the prompt by that many seconds (the chat UI shows a live countdown until it runs); a delay takes precedence over interrupt. Use this to chain your own follow-up tasks — optionally on a timer — without discovering your channel ID. A delayed prompt's result includes its msg_id, for delete_queued_message.",
	}, s.handleQueueMessage)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_queued_messages",
		Description: "List the messages waiting in the current channel/thread/worktree's queue: each one's msg_id, whether it's running, queued or delayed (and until when, in UTC), and the start of its text.",
	}, s.handleListQueuedMessages)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "delete_queued_message",
		Description: "Remove a message waiting in the current channel/thread/worktree's queue by msg_id, e.g. a delayed follow-up you queued with queue_message that's no longer needed. The running message can't be removed.",
	}, s.handleDeleteQueuedMessage)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "monitor",
		Description: "Wait for something in the background without holding the channel: a CI run, a PR merge, a deploy, a file or log line appearing. The command runs with /bin/sh -c in a fresh agent container with this project's mounts, while your turn ends; when the script exits (or times out), the channel gets a message starting with [monitor <id>] with its exit status and the tail of its output, which starts your next turn. The message waits behind any run in progress; set interrupt to cancel that run instead, for results that change what you are doing. Write the command as a loop that exits once the condition holds, e.g. `until gh pr view 7 --json state -q .state | grep -q MERGED; do sleep 60; done`. Prefer this over sleep loops or background shells in your own turn. End your turn right after calling it. A channel runs at most 10 monitors at once.",
	}, s.handleMonitor)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_monitors",
		Description: "List the monitors running in the current channel/thread/worktree: each one's monitor_id, description, start time (UTC), timeout and command.",
	}, s.handleListMonitors)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "cancel_monitor",
		Description: "Stop a monitor running in the current channel/thread/worktree by monitor_id. A cancelled monitor sends no wake-up message.",
	}, s.handleCancelMonitor)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_sessions",
		Description: "List the Claude Code sessions in a channel's project dir, newest first, as the Sessions panel does: each one's session_id, when it was last written (UTC) and the start of its last message. The channel's current session is marked *, and one a thread already holds [thread].",
	}, s.handleListSessions)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "resume_session",
		Description: "Make another of the project's sessions (from list_sessions) the channel's, like the Sessions panel's resume here, so its next message resumes that conversation. The chat's messages are left as they are. Switching the channel this agent is running in takes effect when the current run ends, since the run saves its own session then. A session a thread also holds is forked on the next run rather than shared.",
	}, s.handleResumeSession)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "get_readme",
		Description: "Get the Loop README documentation. Returns the full project README with setup instructions, configuration, commands, and architecture details.",
	}, s.handleGetReadme)

	// Internal: named by Claude's --permission-prompt-tool so the interactive
	// tools (AskUserQuestion, EnterPlanMode, ExitPlanMode) work in headless
	// --print mode. Loop runs under --dangerously-skip-permissions, so this
	// always allows and echoes the input unchanged. Agents should not call it.
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "permission_prompt",
		Description: "Internal Loop permission gate (used by --permission-prompt-tool). Do not call directly; it always approves.",
	}, s.handlePermissionPrompt)

	if s.memoryEnabled {
		mcp.AddTool(s.mcpServer, &mcp.Tool{
			Name:        "search_memory",
			Description: "Semantic search across memory files. Returns the most relevant chunks ranked by similarity to the query.",
		}, s.handleSearchMemory)

		mcp.AddTool(s.mcpServer, &mcp.Tool{
			Name:        "index_memory",
			Description: "Force re-index all memory files. Useful after editing memory files to update the search index.",
		}, s.handleIndexMemory)
	}

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "prompt_shortcut",
		Description: "Manage prompt shortcuts — quick-access prompts triggered via # in the chat input. Actions: list (show all shortcuts), add (create new), update (modify existing), delete (remove by name). Scope: 'global' (default, ~/.loop/config.json) or 'project' (project .loop/config.json).",
	}, s.handlePromptShortcut)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "bash_shortcut",
		Description: "Manage bash shortcuts — quick-access commands triggered via $ in the terminal shortcuts bar. Actions: list (show all shortcuts), add (create new), update (modify existing), delete (remove by name). Scope: 'global' (default, ~/.loop/config.json) or 'project' (project .loop/config.json).",
	}, s.handleBashShortcut)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "chat_component",
		Description: "Show a rich visual component inline in the Loop desktop chat — math worked step by step on a math notebook page, a canvas plot or diagram, an interactive React app, or a template the project defines. You pick a template and fill it with your own HTML, CSS and JS; it renders in a sandboxed frame where the call was made. Actions: templates (list the templates and how to fill them — call it first), show (template + title + html, optional css/js). Desktop app only; on Slack or Discord answer in text. For a standalone app the user keeps, use playground instead.",
	}, s.handleChatComponent)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "ui_state",
		Description: "Read the Loop desktop app's windows: which is focused, the channel each shows, its layout tabs, the panes of the open tab (id, panel, session status, busy) and the side view open beside the chat (side: learn, explain or shell), the walkthrough open in the editor (walkthrough: id, title, step, steps, and playing with autoplay_sec while it plays) and the text the user has selected in the editor (selection: path, start_line, end_line, text). A window showing a channel outside this project shows no state. Call it before ui_run to learn the pane ids.",
	}, s.handleUIState)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "ui_run",
		Description: "Drive the Loop desktop app window the user last focused: open a channel of this project, switch layout tabs, add, replace, remove or maximize panes, open a file in the editor, open a memory file in the memory pane (open_memory_file, with the path search_memory gives), scroll the chat to a message (show_message; for a loop://channel/<channel-id>/<message-id> link, select_channel then show_message), show a playground in a pane, and type into, read or wait on an agent terminal (docker-agent or docker-shell panes, never host shells), or queue a message in a chat pane (chat or chat-side) and read or wait for its reply, or open the side view beside the chat (open_side: learn, explain or shell, a shell in the chat's own container) and read it as the pane side. The steps run in order until one fails; without a select_channel first, they run in this channel. Desktop app only. Moving the user's window is visible to them: do it when they asked to see something.",
		InputSchema: uiRunSchema(),
	}, s.handleUIRun)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "ui_walkthrough",
		Description: "Walk the user through code or text in the Loop desktop app's editor: each step highlights lines of a file in this project, with your explanation on a card over them, and the user steps through with next and previous, or it plays at a pace you set (autoplay_sec). Use it when the user asks you to explain or walk them through code, a change you made, or a document. It opens in the window the user last focused, in this channel; it's kept until the channel is deleted, so the user can reopen it from the editor's walkthroughs menu (or you, with ui_run open_walkthrough). Desktop app only; on Slack or Discord answer in text.",
		InputSchema: uiWalkthroughSchema(),
	}, s.handleUIWalkthrough)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "playground",
		Description: "Manage playgrounds — live interactive sandboxes for HTML/CSS/JS that render in the user's Playground panel. Actions: create (new playground with html + title + description), update (modify html/title/description), delete (remove entirely). After creating, use playground_file to add script.js, style.css, and other files. JS runs as ES module — use import for npm packages via esm.sh CDN.",
	}, s.handlePlayground)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "playground_file",
		Description: "Manage files within a playground. Actions: create/update (write a file), read (get content), delete (remove a file), list (show all files). Use for script.js, style.css, importmap.json, lib/utils.js, assets, etc. Files are served at relative URLs — use import './lib/utils.js' between JS modules.",
	}, s.handlePlaygroundFile)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "playground_share",
		Description: "Expose a playground publicly over the internet through a cloudflared quick tunnel, or stop sharing. Actions: share (returns a unique public URL, tunnel started on demand), unshare (revokes the URL). Requires playground_share.enabled in config. Multiple playgrounds can be shared in parallel; the tunnel stops when the last share is removed.",
	}, s.handlePlaygroundShare)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_scan",
		Description: "Trigger a quality scan of the current channel's working directory. Returns immediately; the scan runs asynchronously and fires a 'quality.scanned' event with the full result (signal value, metric breakdown, rule pass/fail). Use quality_snapshot to read the most recent persisted result.",
	}, s.handleQualityScan)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_snapshot",
		Description: "Read the persisted quality snapshot for the current channel: the signal value (0-10000 band), per-metric scores, and the scanned-at timestamp. Returns 'no snapshot yet' when the channel has never been scanned — call quality_scan first.",
	}, s.handleQualitySnapshot)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_cycles",
		Description: "List import cycles in the current channel's codebase — strongly connected components of size > 1 in the import graph. Each cycle is the set of files that mutually depend on each other. Requires a prior quality_scan.",
	}, s.handleQualityCycles)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_metrics",
		Description: "Read the per-metric breakdown from the latest quality snapshot — modularity, cycles, depth, equality, redundancy. Each entry has score (0..1, higher is better) and raw value. Returns 'no snapshot yet' when no scan has run.",
	}, s.handleQualityMetrics)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_diagnostics",
		Description: "List the files contributing most to the quality signal's deficit — sorted descending by per-file deficit, with the worst-offending metric named per file. Optional 'limit' caps the list size (default = all). Requires a prior quality_scan.",
	}, s.handleQualityDiagnostics)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_rules",
		Description: "Run the quality rules engine against the cached graph for the current channel and return the pass/fail outcome of each built-in rule with file/line citations on failures. Built-in rules: no_import_cycles, signal_floor, parse_fail. Requires a prior quality_scan.",
	}, s.handleQualityRules)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_whatif",
		Description: "Simulate one or more refactor mutations against the cached graph and return the predicted quality_signal delta. Each mutation has op = 'delete' (drop a file) or 'split' (slice a file into N parts). Use to A/B candidate refactors before touching the codebase.",
	}, s.handleQualityWhatif)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_evolution",
		Description: "Mine git history for the current channel's working directory and return coupling pairs (files that change together), churn hotspots (most-changed files), and bus-factor risks (single-author files). Default scope: last 12 months, capped at 1000 commits. Requires the workdir to be a git repo.",
	}, s.handleQualityEvolution)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_bugfactor",
		Description: "Surface bus-factor risks only — files whose change history is concentrated on a single author above the configured threshold. Useful for ownership reviews and offboarding planning. Requires the workdir to be a git repo.",
	}, s.handleQualityBugFactor)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_c4",
		Description: "Emit a C4 component-level diagram (Mermaid syntax) for the cached graph — clusters by top-level package, draws cross-package import edges. Returns a fenced Mermaid block ready to render in chat or paste into a markdown doc. Requires a prior quality_scan.",
	}, s.handleQualityC4)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_complexity",
		Description: "List the per-function complexity hotspots from the cached graph — cyclomatic, cognitive, max nesting, parameter count, and LOC per function. Optional 'limit' (default 50, max 100) and 'offset' (default 0) page through the worst-first list. Requires a prior quality_scan.",
	}, s.handleQualityComplexity)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "quality_clones",
		Description: "List clone clusters detected by SimHash + Hamming distance — groups of functions that share near-duplicate AST shape. Each cluster lists its members, total LOC, and worst pairwise distance. Optional 'limit' (default 25, max 50) and 'offset' page through the largest-first list. Requires a prior quality_scan.",
	}, s.handleQualityClones)

	if s.workflowsEnabled {
		s.registerWorkflowTools()
	}

	s.registerReviewTools()

	if s.learnTools {
		s.registerLearnTools()
	}

	s.registerPluginTools()

	// Register agent tools after mcpServer is created.
	if s.agentID != "" {
		s.registerAgentTools()
	}

	return s
}

// Run starts the MCP server on the given transport.
func (s *Server) Run(ctx context.Context, transport mcp.Transport) error {
	return s.mcpServer.Run(ctx, transport)
}

// MCPServer returns the underlying MCP server for testing.
func (s *Server) MCPServer() *mcp.Server {
	return s.mcpServer
}

// RegisterAgent registers this agent in the backend registry.
// Called on MCP server startup so the agent is discoverable by others.
func (s *Server) RegisterAgent() {
	if s.agentID == "" || s.agentSender {
		return
	}
	body, _ := json.Marshal(map[string]string{
		"channel_id": s.channelID,
		"agent_id":   s.agentID,
		"name":       s.agentID,
		"status":     "idle",
	})
	url := s.apiURL + "/api/agents"
	_, status, err := s.doRequest("POST", url, body)
	switch {
	case err != nil:
		s.logger.Warn("mcp: agent register failed", "error", err)
	case status >= 400:
		s.logger.Warn("mcp: agent register unexpected status", "status", status)
	default:
		s.logger.Info("mcp: agent registered", "agent_id", s.agentID)
	}
}

// UnregisterAgent removes this agent from the backend registry.
// Called on MCP server shutdown so other agents see it as gone.
func (s *Server) UnregisterAgent() {
	if s.agentID == "" || s.agentSender {
		return
	}
	url := s.apiURL + "/api/agents/" + s.agentID + "?channel_id=" + s.channelID
	_, status, err := s.doRequest("DELETE", url, nil)
	switch {
	case err != nil:
		s.logger.Warn("mcp: agent unregister failed", "error", err)
	case status >= 400:
		s.logger.Warn("mcp: agent unregister unexpected status", "status", status)
	default:
		s.logger.Info("mcp: agent unregistered on shutdown", "agent_id", s.agentID)
	}
}

func (s *Server) doRequest(method, url string, body []byte) ([]byte, int, error) {
	s.logger.Info("mcp api request", "method", method, "url", url, "body", string(body))

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		s.logger.Error("mcp api error", "method", method, "url", url, "error", err)
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.logger.Info("mcp api response", "method", method, "url", url, "status", resp.StatusCode, "body", string(respBody))
	return respBody, resp.StatusCode, nil
}

func errorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: msg},
		},
	}
}

// doAPICall performs an HTTP request, checks the status code, and unmarshals the JSON response into T.
// On any failure it returns an errorResult suitable for returning directly from a tool handler.
func doAPICall[T any](s *Server, method, url string, expectedStatus int, body []byte) (*T, *mcp.CallToolResult, error) {
	respBody, status, err := s.doRequest(method, url, body)
	if err != nil {
		return nil, errorResult(fmt.Sprintf("calling API: %v", err)), nil
	}
	if status != expectedStatus {
		return nil, errorResult(fmt.Sprintf("API error (status %d): %s", status, string(respBody))), nil
	}
	var result T
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, errorResult(fmt.Sprintf("decoding response: %v", err)), nil
	}
	return &result, nil, nil
}

// doAPICallNoBody performs an HTTP request and checks the status code, without decoding a response body.
// Suitable for DELETE/POST endpoints that return no content (e.g. 204).
func doAPICallNoBody(s *Server, method, url string, expectedStatus int, body []byte) (*mcp.CallToolResult, error) {
	respBody, status, err := s.doRequest(method, url, body)
	if err != nil {
		return errorResult(fmt.Sprintf("calling API: %v", err)), nil
	}
	if status != expectedStatus {
		return errorResult(fmt.Sprintf("API error (status %d): %s", status, string(respBody))), nil
	}
	return nil, nil
}
