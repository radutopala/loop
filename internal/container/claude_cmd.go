// claude_cmd.go holds ClaudeCmdBuilder and the helpers that assemble the Claude
// CLI command for both batch (stream-json) and interactive terminal sessions.
package container

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/osutil"
)

// claudeTranscriptMissing reports whether Claude Code definitely has no
// transcript for sessionID under workDir.
//
// Claude keys session files by CWD
// (~/.claude/projects/<encoded cwd>/<id>.jsonl) and prunes them once they
// pass cleanupPeriodDays (30 by default), while Loop pins a channel's
// session id in the database forever and only rewrites it after a
// *successful* run. A channel that sat idle for a month therefore points
// at a file that no longer exists, and `--resume` fails the whole turn
// with "No conversation found with session ID" — every turn, permanently.
//
// Only a definitive "not there" counts. A stat that fails for any other
// reason (unreadable home dir, permissions) leaves the flag alone rather
// than silently dropping the user's conversation.
func claudeTranscriptMissing(stat func(string) (os.FileInfo, error), homeDir func() (string, error), workDir, sessionID string) bool {
	if sessionID == "" || workDir == "" {
		return false
	}
	home, err := homeDir()
	if err != nil {
		return false
	}
	path := filepath.Join(home, ".claude", "projects", osutil.EncodeClaudeProjectPath(workDir), filepath.Base(sessionID)+".jsonl")
	if _, err := stat(path); err != nil {
		return os.IsNotExist(err)
	}
	return false
}

// oneMContextSuffix marks a model id that asks Claude Code for its 1M-token
// context window, e.g. "claude-opus-5-5[1m]".
const oneMContextSuffix = "[1m]"

// withModelSettings adds what the model needs to a --settings payload. A
// [1m] model only gets its 1M window while CLAUDE_CODE_DISABLE_1M_CONTEXT is
// unset or "0", and a host ~/.claude/settings.json that sets it would cap the
// run at 200k — so the run's flag settings, which win over it, set "0".
func withModelSettings(settings, model string) string {
	if !strings.HasSuffix(model, oneMContextSuffix) {
		return settings
	}
	return strings.Replace(settings, `{"env":{`, `{"env":{"CLAUDE_CODE_DISABLE_1M_CONTEXT":"0",`, 1)
}

// buildBaseClaudeCmd returns the common Claude CLI flags shared by both
// batch and interactive modes. When continueSession is true, sessionID is
// ignored and `--continue` is emitted instead — used to relaunch a terminal
// pane after its Claude process died without knowing which (possibly forked)
// session id it was running. resumeAt cuts a fork at that transcript entry
// (see agent.AgentRequest.ResumeAt); it only applies to a forked resume, and
// only batch (print mode) runs pass it: the flag is print-mode only.
func buildBaseClaudeCmd(cfg *config.Config, mcpConfigPath, sessionID, resumeAt string, forkSession, continueSession bool, extraDirs []string) []string {
	cmd := []string{cfg.ClaudeBinPath, "--mcp-config", mcpConfigPath}
	if cfg.ClaudeModel != "" {
		cmd = append(cmd, "--model", cfg.ClaudeModel)
	}
	if cfg.ClaudeEffort != "" {
		cmd = append(cmd, "--effort", cfg.ClaudeEffort)
	}
	cmd = append(cmd, "--dangerously-skip-permissions")
	switch {
	case continueSession:
		cmd = append(cmd, "--continue")
	case sessionID != "":
		cmd = append(cmd, "--resume", sessionID)
		if forkSession {
			cmd = append(cmd, "--fork-session")
			if resumeAt != "" {
				cmd = append(cmd, "--resume-session-at="+resumeAt)
			}
		}
	}
	for _, dir := range extraDirs {
		cmd = append(cmd, "--add-dir", dir)
	}
	return cmd
}

// planModePromptPrefix is prepended to the user's prompt when req.PlanMode is
// true. Calling EnterPlanMode flips the session's permission context to
// "plan", which causes Claude Code's per-turn attachment loop to inject the
// full pair-planning prompt (with a computed planFilePath and read-only
// restrictions) from the next turn onward.
const planModePromptPrefix = "Call the EnterPlanMode tool before doing anything else, then follow the plan-mode instructions that follow.\n\n"

// reportFindingsTool is Claude Code's built-in code-review reporting tool.
// Denied by default in batch runs (see config.DefaultBatchDisallowedTools),
// re-enabled for review runs.
const reportFindingsTool = "ReportFindings"

// withoutTool returns tools with name removed, preserving order. The input
// slice is never mutated — it belongs to the cached config.
func withoutTool(tools []string, name string) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		if t != name {
			out = append(out, t)
		}
	}
	return out
}

// readOnlyTools is the whole built-in tool set of a read-only run (a learn
// pass or an explanation), passed as --tools. Such a run only reads the chat
// and the checkout; a learn pass also files proposals through
// propose_learnings, which the user applies. So every
// built-in tool that edits files, runs commands, reaches the network, spawns
// subagents, switches worktrees, schedules or notifies anything (Bash, Edit,
// Write, WebFetch, WebSearch, Agent, Skill, EnterWorktree, RemoteTrigger,
// PushNotification, SendMessage, Cron*, ...) is left out, including ones a
// later Claude Code release adds. ToolSearch stays so deferred MCP tools can
// still be loaded. --tools doesn't reach MCP tools; readOnlyDisallowedTools
// covers those.
var readOnlyTools = []string{"Read", "Grep", "Glob", "TodoWrite", "ToolSearch"}

// readOnlyDisallowedTools are the Loop MCP tools denied on top of the batch
// denials in a read-only run. They may not change Loop's config, tasks, threads,
// workflows, playgrounds, quality snapshots, review comments, memory index or agent status,
// or talk to anyone. The loop tools that only read (list_*, show_task,
// get_*, search_*, the quality_* reports besides quality_scan, and
// quality_whatif, which only simulates) stay allowed. Its MCP config holds
// the loop server alone (see buildMCPConfig) and --strict-mcp-config keeps
// any other server out, so no other server's tools reach it either.
var readOnlyDisallowedTools = []string{
	"mcp__loop__prompt_shortcut", "mcp__loop__bash_shortcut",
	"mcp__loop__schedule_task", "mcp__loop__edit_task", "mcp__loop__move_task", "mcp__loop__toggle_task", "mcp__loop__cancel_task",
	"mcp__loop__rename_thread", "mcp__loop__set_thread_description", "mcp__loop__set_ticket_url", "mcp__loop__set_tags",
	"mcp__loop__send_message", "mcp__loop__queue_message", "mcp__loop__delete_queued_message", "mcp__loop__monitor", "mcp__loop__cancel_monitor", "mcp__loop__resume_session", "mcp__loop__send_agent_message", "mcp__loop__update_agent_status",
	"mcp__loop__create_channel", "mcp__loop__create_thread", "mcp__loop__create_worktree_thread",
	"mcp__loop__fork_thread", "mcp__loop__delete_thread",
	"mcp__loop__save_workflow", "mcp__loop__delete_workflow", "mcp__loop__run_workflow",
	"mcp__loop__cancel_workflow_run", "mcp__loop__delete_workflow_run",
	"mcp__loop__resume_workflow_run", "mcp__loop__retry_workflow_run",
	"mcp__loop__playground", "mcp__loop__playground_file", "mcp__loop__playground_share",
	"mcp__loop__chat_component", "mcp__loop__index_memory", "mcp__loop__quality_scan",
	"mcp__loop__run_review", "mcp__loop__report_review_findings", "mcp__loop__dedup_review_findings",
	"mcp__loop__delete_review_comment", "mcp__loop__update_review_comment", "mcp__loop__assess_review_thread",
	"mcp__loop__push_review_comment", "mcp__loop__push_all_review_comments",
}

// runSettings is the --settings payload for every Loop run, batch and
// interactive. It carries env, not container env vars, because Claude Code
// applies each settings scope over process.env with a plain assign, in the
// fixed order userSettings → flagSettings → policySettings. A container-level
// env var is therefore *lower* precedence than ~/.claude/settings.json, which
// Loop bind-mounts from the host into every agent container: a host setting
// of e.g. CLAUDE_CODE_SUBAGENT_MODEL=sonnet silently overwrote it. --settings
// is the flagSettings scope, so it lands after the user's file and wins.
//
// CLAUDE_CODE_SUBAGENT_MODEL=inherit makes a subagent run on the session's
// model unless the Agent call or the agent's definition names one.
const runSettings = `{"env":{"CLAUDE_CODE_SUBAGENT_MODEL":"inherit"}}`

// reviewModeSettings replaces runSettings in a review run. Both keys are
// load-bearing; see agent.AgentRequest.ReviewMode.
const reviewModeSettings = `{"env":{"CLAUDE_CODE_REPORT_FINDINGS":"1","CLAUDE_CODE_SUBAGENT_MODEL":"inherit"}}`

// buildClaudeCmd assembles the Claude CLI command with all flags for batch mode.
func buildClaudeCmd(cfg *config.Config, mcpConfigPath string, req *agent.AgentRequest) []string {
	// Per-channel on-demand overrides beat the merged config's model/effort.
	// Shallow-copy so the cached config is never mutated.
	if req.Model != "" || req.Effort != "" || req.ReviewMode || req.ReadOnly || req.AllowMonitor {
		override := *cfg
		if req.Model != "" {
			override.ClaudeModel = req.Model
		}
		if req.Effort != "" {
			override.ClaudeEffort = req.Effort
		}
		// A review run is the one batch case that wants ReportFindings: it's
		// how the built-in code-review command hands its findings back, and
		// keeping it available is half of what makes that command run inline
		// rather than fork. See agent.AgentRequest.ReviewMode.
		if req.ReviewMode {
			override.ClaudeBatchDisallowedTools = withoutTool(cfg.ClaudeBatchDisallowedTools, reportFindingsTool)
		}
		// A task run may watch with Monitor; see agent.AgentRequest.AllowMonitor.
		if req.AllowMonitor {
			override.ClaudeBatchDisallowedTools = withoutTool(override.ClaudeBatchDisallowedTools, monitorTool)
		}
		// A read-only run looks (and a learn run proposes); it never
		// changes anything itself. See readOnlyDisallowedTools. The tools
		// the request allows stay available.
		if req.ReadOnly {
			denied := slices.DeleteFunc(slices.Clone(readOnlyDisallowedTools), func(t string) bool { return slices.Contains(req.AllowTools, t) })
			override.ClaudeBatchDisallowedTools = slices.Concat(override.ClaudeBatchDisallowedTools, denied)
		}
		cfg = &override
	}
	cmd := buildBaseClaudeCmd(cfg, mcpConfigPath, req.SessionID, req.ResumeAt, req.ForkSession, false, cfg.ExtraDirs)
	settings := runSettings
	if req.ReviewMode {
		settings = reviewModeSettings
	}
	cmd = append(cmd, "--settings", withModelSettings(settings, cfg.ClaudeModel))
	// A read-only run's --mcp-config has only the loop server; this makes Claude
	// ignore every other MCP config too (~/.claude.json, the project's
	// .mcp.json), so the user's own servers can't act for it.
	// --tools is variadic like --disallowedTools (see below), so it's
	// emitted before other flags.
	if req.ReadOnly {
		cmd = append(cmd, "--strict-mcp-config", "--tools", strings.Join(readOnlyTools, ","))
	}
	// Deny tools that only make sense in a persistent interactive harness.
	// In one-shot `--print` mode the container exits at end of turn, so tools
	// like ScheduleWakeup / Cron* schedule re-invocations that never fire —
	// the agent silently "parks" work that never resumes. Batch-only: the
	// interactive terminal path (BuildInteractiveClaudeCmd) keeps them.
	//
	// `--disallowedTools` is variadic (`<tools...>`): it must be emitted BEFORE
	// another flag (here `--print`) so the parser stops consuming at that flag.
	// Emitted last (adjacent to the trailing positional prompt) it would swallow
	// the prompt and split it into bogus tool names, leaving an empty prompt.
	if len(cfg.ClaudeBatchDisallowedTools) > 0 {
		cmd = append(cmd, "--disallowedTools", strings.Join(cfg.ClaudeBatchDisallowedTools, ","))
	}
	// Claude Code gates the interactive tools (AskUserQuestion, EnterPlanMode,
	// ExitPlanMode) behind a configured --permission-prompt-tool in headless
	// --print mode. It must name a *registered* MCP tool — an empty value leaves
	// the tools gated. Claude invokes it with a {tool_name, input, tool_use_id}
	// payload when one of those tools fires, so the tool's schema must accept
	// that payload and return an allow decision — a tool with a stricter schema
	// (e.g. get_readme) rejects the payload and the interactive tool errors.
	// mcp__loop__permission_prompt accepts any object and always allows; Loop
	// runs under --dangerously-skip-permissions, so ordinary tools never reach
	// this gate, and Loop surfaces the interactive tools via stream interception.
	// Batch-only: the interactive terminal already exposes these.
	cmd = append(cmd, "--permission-prompt-tool", "mcp__loop__permission_prompt")
	cmd = append(cmd, "--print", "--verbose", "--output-format", "stream-json")
	// The CLI writes the predicted next prompt after the turn's result, so
	// only a run that asks gets one: it costs a request and keeps the
	// process up until it's written. The flag takes an optional value, so
	// it carries one: bare, it would take the prompt that may come next.
	if cfg.ClaudePromptSuggestions && req.Suggest {
		cmd = append(cmd, "--prompt-suggestions=true")
	}
	if req.SystemPrompt != "" {
		cmd = append(cmd, "--append-system-prompt", req.SystemPrompt)
	}
	// --append-system-prompt reaches the main agent only; subagents spawned
	// through the Task tool get their own system prompt. This is the flag
	// that seeds those (and nested ones). It requires --print, which the
	// line above always sets, and implies
	// CLAUDE_CODE_ENABLE_APPEND_SUBAGENT_PROMPT=1, so no env var is needed.
	if req.SubagentSystemPrompt != "" {
		cmd = append(cmd, "--append-subagent-system-prompt", req.SubagentSystemPrompt)
	}
	prompt := req.BuildPrompt()
	if req.PlanMode {
		prompt = planModePromptPrefix + prompt
	}
	return append(cmd, prompt)
}

// mcpConfigPathForAgent returns the MCP config file path. When agentID is set,
// a per-agent config is used so each agent gets its own --agent-id flag.
func mcpConfigPathForAgent(workDir, channelID, agentID string) string {
	if agentID != "" {
		return filepath.Join(workDir, ".loop", "mcp-"+channelID+"-"+agentID+".json")
	}
	return filepath.Join(workDir, ".loop", "mcp-"+channelID+".json")
}

// ClaudeExitMarkerPrefix prefixes the exit-code line an interactive Claude
// terminal command emits to its own pty when the Claude process exits. The
// terminal handler scans live output for this marker to detect a dead Claude
// process (e.g. OOM-killed) and relaunch it. See claudeExitTrailer.
const ClaudeExitMarkerPrefix = "__LOOP_CLAUDE_EXIT:"

// claudeExitTrailer is appended to an interactive Claude command so that,
// once Claude exits for any reason, the shell resets any mouse-tracking
// modes Claude may have left enabled (a dead TUI can leave xterm mouse
// reporting on, flooding the shell with unusable input) and reports Claude's
// exit code via ClaudeExitMarkerPrefix.
const claudeExitTrailer = `; __lec=$?; printf '\033[?1000l\033[?1002l\033[?1003l\033[?1006l\n` + ClaudeExitMarkerPrefix + `%d\n' "$__lec"`

// buildInteractiveClaudeCmd assembles the Claude CLI shell command for interactive
// terminal sessions (no --print, --verbose, --output-format flags).
//
// It is typed into a terminal shell, which with the seccomp gate enabled
// already runs under `loop syscallwrap` (see terminal.interactiveExecScript),
// so the command needs no wrapper of its own: the shell's filter carries over
// to claude.
func buildInteractiveClaudeCmd(cfg *config.Config, channelID, workDir, sessionID, agentID string, forkSession, continueSession bool) string {
	mcpConfigPath := mcpConfigPathForAgent(workDir, channelID, agentID)
	cmd := buildBaseClaudeCmd(cfg, mcpConfigPath, sessionID, "", forkSession, continueSession, cfg.ExtraDirs)
	// Single-quoted for the shell: the model's "[1m]" is a glob, and the
	// settings JSON holds no single quote.
	if i := slices.Index(cmd, "--model"); i >= 0 {
		cmd[i+1] = "'" + strings.ReplaceAll(cmd[i+1], "'", `'\''`) + "'"
	}
	cmd = append(cmd, "--settings", "'"+withModelSettings(runSettings, cfg.ClaudeModel)+"'")
	return "CLAUDE_CODE_NO_FLICKER=1 " + strings.Join(cmd, " ") + claudeExitTrailer
}

// BuildInteractiveClaudeCmd assembles the Claude CLI shell command for interactive
// terminal sessions. See buildInteractiveClaudeCmd for details.
func BuildInteractiveClaudeCmd(cfg *config.Config, channelID, workDir, sessionID, agentID string, forkSession bool) string {
	return buildInteractiveClaudeCmd(cfg, channelID, workDir, sessionID, agentID, forkSession, false)
}

// ClaudeCmdBuilder builds the interactive Claude command for terminal sessions.
// It implements api.InteractiveCmdBuilder.
type ClaudeCmdBuilder struct {
	cfg                       atomic.Pointer[config.Config]
	configLoad                func() (*config.Config, error)
	loadProjectConfig         func(string, *config.Config) (*config.Config, error)
	loadWorktreeProjectConfig func(string, string, *config.Config) (*config.Config, error)
	// writeFileIn and mkdirAllIn write under a root, as osutil.WriteFileIn.
	writeFileIn func(root, name string, data []byte, perm os.FileMode) error
	mkdirAllIn  func(root, name string, perm os.FileMode) error
	// transcriptMissing reports whether Claude Code has no transcript on
	// disk for a (workDir, sessionID) pair. Injectable for tests.
	transcriptMissing func(workDir, sessionID string) bool
}

// NewClaudeCmdBuilder creates a builder that uses the given config.
func NewClaudeCmdBuilder(cfg *config.Config, configLoad func() (*config.Config, error)) *ClaudeCmdBuilder {
	b := &ClaudeCmdBuilder{
		configLoad:                configLoad,
		loadProjectConfig:         config.LoadProjectConfig,
		loadWorktreeProjectConfig: config.LoadWorktreeProjectConfig,
		writeFileIn:               osutil.WriteFileIn,
		mkdirAllIn:                osutil.MkdirAllIn,
		transcriptMissing: func(workDir, sessionID string) bool {
			return claudeTranscriptMissing(os.Stat, os.UserHomeDir, workDir, sessionID)
		},
	}
	b.cfg.Store(cfg)
	return b
}

// currentConfig returns a fresh config by calling configLoad, falling back
// to the last-known-good config on error or when configLoad is nil.
func (b *ClaudeCmdBuilder) currentConfig() *config.Config {
	if b.configLoad == nil {
		return b.cfg.Load()
	}
	fresh, err := b.configLoad()
	if err != nil {
		return b.cfg.Load()
	}
	b.cfg.Store(fresh)
	return fresh
}

// BuildInteractiveCmd returns the interactive Claude shell command for the given channel.
// It loads the project-specific config (if any) to apply per-project overrides
// such as claude_model before building the command.
// When agentID is set, a per-agent MCP config is written with --agent-id so
// the agent can identify itself via the MCP tools.
func (b *ClaudeCmdBuilder) BuildInteractiveCmd(channelID, dirPath, parentDirPath, sessionID, agentID string, forkSession bool) string {
	cfg, workDir := b.resolveCmdConfig(channelID, dirPath, parentDirPath, agentID)
	// A pruned transcript makes `--resume` kill the pane on launch with
	// "No conversation found with session ID". An empty session id opens a
	// fresh one instead, which is what the user can actually work in.
	if b.transcriptMissing(workDir, sessionID) {
		sessionID = ""
		forkSession = false
	}
	return buildInteractiveClaudeCmd(cfg, channelID, workDir, sessionID, agentID, forkSession, false)
}

// BuildContinueCmd returns the interactive Claude shell command that
// relaunches a terminal pane's Claude process after it exits unexpectedly
// (e.g. OOM-killed). sessionID is the session the pane was running, when
// Loop knows it: that one is resumed. Otherwise (the pane forked or started
// a fresh session, whose id Loop never learns) or when its transcript is
// gone, it falls back to `claude --continue`, the most recently modified
// session for the working directory. That can be another one: every learn
// pass forks a new session into the channel's directory.
func (b *ClaudeCmdBuilder) BuildContinueCmd(channelID, dirPath, parentDirPath, sessionID, agentID string) string {
	cfg, workDir := b.resolveCmdConfig(channelID, dirPath, parentDirPath, agentID)
	if sessionID != "" && !b.transcriptMissing(workDir, sessionID) {
		return buildInteractiveClaudeCmd(cfg, channelID, workDir, sessionID, agentID, false, false)
	}
	return buildInteractiveClaudeCmd(cfg, channelID, workDir, "", agentID, false, true)
}

// resolveCmdConfig loads the effective project config (applying worktree/project
// overrides) and resolves the working directory for a channel's interactive
// Claude command, writing the per-agent MCP config file as a side effect when
// agentID is set.
func (b *ClaudeCmdBuilder) resolveCmdConfig(channelID, dirPath, parentDirPath, agentID string) (*config.Config, string) {
	baseCfg := b.currentConfig()
	workDir := dirPath
	if workDir == "" {
		workDir = filepath.Join(baseCfg.LoopDir, channelID, "work")
	}
	cfg := baseCfg
	if parentDirPath != "" {
		if merged, err := b.loadWorktreeProjectConfig(workDir, parentDirPath, baseCfg); err == nil {
			cfg = merged
		}
	} else if merged, err := b.loadProjectConfig(workDir, baseCfg); err == nil {
		cfg = merged
	}
	if agentID != "" {
		b.writeAgentMCPConfig(cfg, workDir, channelID, agentID)
	}
	return cfg, workDir
}

// writeAgentMCPConfig writes a per-agent MCP config file with --agent-id. It
// stays in workDir, where a symlink the agent planted can't redirect it.
func (b *ClaudeCmdBuilder) writeAgentMCPConfig(cfg *config.Config, workDir, channelID, agentID string) {
	apiURL := AgentAPIBase(cfg)
	loopDir := filepath.Join(workDir, ".loop")
	_ = b.mkdirAllIn(workDir, loopDir, 0o755)
	mcpCfg := buildMCPConfig(channelID, apiURL, workDir, "", agentID, nil, cfg.Memory.Enabled, cfg.Browser.Enabled, cfg.MCPServers)
	data, _ := json.MarshalIndent(mcpCfg, "", "  ")
	configPath := mcpConfigPathForAgent(workDir, channelID, agentID)
	_ = b.writeFileIn(workDir, configPath, data, 0o644)
}

// monitorTool is the CLI's Monitor tool. A one-shot run denies it by
// default, since the run, and so the channel, stays busy for as long as
// the watch lasts. Live sessions and task runs allow it.
const monitorTool = "Monitor"

// buildLiveClaudeCmd builds the command of a live session: one long-lived
// claude process that reads its turns as stream-json lines on stdin, so it
// gets no prompt argument. It lives on after a result, so background tasks
// and Monitor work there: the process starts a turn by itself when one ends.
func buildLiveClaudeCmd(cfg *config.Config, mcpConfigPath string, req *agent.AgentRequest) []string {
	live := *cfg
	live.ClaudeBatchDisallowedTools = withoutTool(cfg.ClaudeBatchDisallowedTools, monitorTool)
	cmd := buildClaudeCmd(&live, mcpConfigPath, req)
	cmd = cmd[:len(cmd)-1] // the prompt
	return append(cmd, "--input-format", "stream-json", "--replay-user-messages")
}
