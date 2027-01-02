// types.go holds the public Config struct and all supporting type declarations
// for the config package, including their tightly-bound marshal/resolve helpers.
package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/types"
)

// MCPServerConfig represents a single MCP server entry in the config.
type MCPServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// TaskTemplate represents a reusable task template with schedule and prompt.
type TaskTemplate struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	Schedule        string `json:"schedule"`
	Type            string `json:"type"`
	Prompt          string `json:"prompt"`
	PromptPath      string `json:"prompt_path"`
	AutoDeleteSec   int    `json:"auto_delete_sec"`
	Worktree        bool   `json:"worktree,omitempty"`
	OriginBranch    string `json:"origin_branch,omitempty"`
	UpdateBeforeRun bool   `json:"update_before_run,omitempty"`
}

// ResolvePrompt returns the prompt text for the template.
// If Prompt is set, it is returned directly.
// If PromptPath is set, the file is read from {loopDir}/templates/{prompt_path}.
// Exactly one of Prompt or PromptPath must be set.
func (t *TaskTemplate) ResolvePrompt(loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	return resolvePromptField(t.Name, t.Prompt, t.PromptPath, filepath.Join(loopDir, "templates"), readFile)
}

// NodeType represents the type of workflow node.
type NodeType string

const (
	NodeTypePrompt   NodeType = "prompt"
	NodeTypeBash     NodeType = "bash"
	NodeTypeLoop     NodeType = "loop"
	NodeTypeApproval NodeType = "approval"
	NodeTypePlugin   NodeType = "plugin"
)

// WorkflowInput defines a workflow input parameter.
type WorkflowInput struct {
	Description string `json:"description" jsonschema:"Human-readable description of the input parameter"`
	Required    bool   `json:"required,omitempty" jsonschema:"If true, the workflow cannot start without this input"`
	Default     string `json:"default,omitempty" jsonschema:"Default value when the input is not provided"`
}

// RetryConfig controls per-node retry behavior.
type RetryConfig struct {
	MaxRetries  int    `json:"max_retries" jsonschema:"Maximum number of retry attempts after the first failure"`
	BackoffBase string `json:"backoff_base,omitempty" jsonschema:"Base backoff duration (Go time.Duration e.g. '5s'); retries double from this up to backoff_max"`
	BackoffMax  string `json:"backoff_max,omitempty" jsonschema:"Maximum backoff duration between retries (Go time.Duration e.g. '5m')"`
}

// NodeDef defines a single node in a workflow DAG.
type NodeDef struct {
	ID            string          `json:"id" jsonschema:"required,Unique node identifier within the workflow"`
	Type          NodeType        `json:"type" jsonschema:"required,Node type: 'prompt' (AI agent), 'bash' (shell script), 'loop' (prompt repeated until condition), 'approval' (human decision), or 'plugin' (a plugin's action or tool)"`
	DependsOn     []string        `json:"depends_on,omitempty" jsonschema:"IDs of nodes that must complete before this one starts"`
	When          string          `json:"when,omitempty" jsonschema:"Go template expression; node is skipped when it renders 'false'"`
	TriggerRule   string          `json:"trigger_rule,omitempty" jsonschema:"How dependencies gate this node: 'all_success' (default), 'all_done', or 'one_success'"`
	Prompt        string          `json:"prompt,omitempty" jsonschema:"Inline prompt text for 'prompt'/'loop' nodes. Supports Go text/template. Mutually exclusive with prompt_path."`
	PromptPath    string          `json:"prompt_path,omitempty" jsonschema:"Path to a prompt file, resolved as {loopDir}/workflows/{prompt_path}. Mutually exclusive with prompt."`
	SystemPrompt  string          `json:"system_prompt,omitempty" jsonschema:"Optional system prompt for 'prompt' nodes; supports templates"`
	Model         string          `json:"model,omitempty" jsonschema:"Optional Claude model override (e.g. 'claude-sonnet-4-6')"`
	Script        string          `json:"script,omitempty" jsonschema:"Shell command(s) for 'bash' nodes, passed to /bin/sh -c. Any sh-compatible content works: a one-liner, a multi-line script, pipelines, heredocs. To execute a script file on disk, just invoke it (e.g. 'bash workflows/build.sh') — the bash container shares the same mounts as agent containers. Supports Go text/template rendering against workflow inputs and upstream node outputs."`
	MaxIterations int             `json:"max_iterations,omitempty" jsonschema:"Maximum iterations for 'loop' nodes (default 10)"`
	Condition     string          `json:"condition,omitempty" jsonschema:"Go template evaluated after each 'loop' iteration; stops when it renders 'true'"`
	Body          []*NodeDef      `json:"body,omitempty" jsonschema:"Child nodes executed in order per iteration. For 'loop' nodes only. Empty body keeps the legacy self-prompt behavior."`
	Review        bool            `json:"review,omitempty" jsonschema:"For 'loop' nodes with a body: parse the output of the body's bash child with id 'review', which runs 'loop review:run --wait', into {{.Review.*}} after each iteration"`
	Message       string          `json:"message,omitempty" jsonschema:"Approval message shown to the human for 'approval' nodes; supports templates"`
	Plugin        string          `json:"plugin,omitempty" jsonschema:"Installed plugin id for 'plugin' nodes"`
	Action        string          `json:"action,omitempty" jsonschema:"Action id from the plugin's manifest for 'plugin' nodes. Mutually exclusive with tool."`
	Tool          string          `json:"tool,omitempty" jsonschema:"Tool name from the plugin's manifest for 'plugin' nodes. Mutually exclusive with action."`
	Input         json.RawMessage `json:"input,omitempty" jsonschema:"JSON object passed as a 'plugin' node's tool or action input; every string in it supports templates"`
	Timeout       string          `json:"timeout,omitempty" jsonschema:"Per-node timeout as a Go time.Duration (e.g. '5m'). For 'approval' nodes: deadline for human response."`
	Retry         *RetryConfig    `json:"retry,omitempty" jsonschema:"Optional retry policy for transient failures"`
}

// ResolvePrompt returns the prompt text for the node.
// If Prompt is set, it is returned directly.
// If PromptPath is set, the file is read from {loopDir}/workflows/{prompt_path}.
// For prompt/loop nodes, exactly one of Prompt or PromptPath must be set.
func (n *NodeDef) ResolvePrompt(loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	return resolvePromptField(n.ID, n.Prompt, n.PromptPath, filepath.Join(loopDir, "workflows"), readFile)
}

// WorkflowConcurrency controls how many workflows and nodes run in parallel.
type WorkflowConcurrency struct {
	MaxConcurrentRuns  int `json:"max_concurrent_runs"`
	MaxConcurrentNodes int `json:"max_concurrent_nodes"`
}

// WorkflowDef defines a declarative workflow as a DAG of nodes.
type WorkflowDef struct {
	Name        string                   `json:"name" jsonschema:"required,Workflow name (unique within its scope)"`
	Description string                   `json:"description,omitempty" jsonschema:"Human-readable description of what the workflow does"`
	Timeout     string                   `json:"timeout,omitempty" jsonschema:"Optional whole-DAG timeout as a Go time.Duration (e.g. '30m')"`
	Inputs      map[string]WorkflowInput `json:"inputs,omitempty" jsonschema:"Named input parameters the workflow expects at run time"`
	Nodes       []NodeDef                `json:"nodes" jsonschema:"required,Ordered list of DAG nodes; execution order is derived from depends_on"`
}

// PromptShortcut defines a reusable prompt that auto-sends in the chat UI.
type PromptShortcut struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	PromptPath  string `json:"prompt_path"`
}

// ResolvePrompt returns the prompt text for the shortcut.
// If Prompt is set, it is returned directly.
// If PromptPath is set, the file is read from {loopDir}/shortcuts/{prompt_path}.
func (s *PromptShortcut) ResolvePrompt(loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	return resolvePromptField(s.Name, s.Prompt, s.PromptPath, filepath.Join(loopDir, "shortcuts"), readFile)
}

// PromptFile is the file the shortcut's prompt is read from under loopDir,
// "" for an inline prompt.
func (s *PromptShortcut) PromptFile(loopDir string) string {
	return promptFile(s.PromptPath, filepath.Join(loopDir, "shortcuts"))
}

// BashShortcut defines a reusable bash command that auto-runs in a terminal
// (host or agent) when picked from the footer "$" menu.
type BashShortcut struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Command     string `json:"command"`
	CommandPath string `json:"command_path"`
}

// ResolveCommand returns the command text for the shortcut.
// If Command is set, it is returned directly.
// If CommandPath is set, the file is read from {loopDir}/bash-shortcuts/{command_path}.
func (s *BashShortcut) ResolveCommand(loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	return resolvePromptField(s.Name, s.Command, s.CommandPath, filepath.Join(loopDir, "bash-shortcuts"), readFile)
}

// ChatComponent is a template an agent fills with its own HTML, CSS and JS to
// show a component in the desktop chat (the chat_component MCP tool). Its files
// live in {loopDir}/components/{path}/: shell.html (with a {{content}} slot),
// style.css and guide.md, each optional. A name matching a built-in template
// (math, canvas, react) replaces it.
type ChatComponent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// Dir returns the template's directory under loopDir: path, or the name
// when path is unset. It stays inside {loopDir}/components: a project's
// config is the agent's to write, so a path with ".." in it can't make the
// daemon read template files from elsewhere on the host.
func (c *ChatComponent) Dir(loopDir string) string {
	p := c.Path
	if p == "" {
		p = c.Name
	}
	return filepath.Join(loopDir, "components", filepath.Clean("/"+p))
}

// resolvePromptField resolves a prompt from either an inline value or a file path.
// Exactly one of prompt or promptPath must be set.
func resolvePromptField(name, prompt, promptPath, baseDir string, readFile func(string) ([]byte, error)) (string, error) {
	if prompt != "" && promptPath != "" {
		return "", fmt.Errorf("%q: prompt and prompt_path are mutually exclusive", name)
	}
	if prompt == "" && promptPath == "" {
		return "", fmt.Errorf("%q: one of prompt or prompt_path is required", name)
	}
	if prompt != "" {
		return prompt, nil
	}
	path := filepath.Join(baseDir, promptPath)
	if !strings.HasPrefix(path, filepath.Clean(baseDir)+string(filepath.Separator)) {
		return "", fmt.Errorf("%q: prompt path %q escapes %s", name, promptPath, baseDir)
	}
	data, err := readFile(path)
	if err != nil {
		return "", fmt.Errorf("reading prompt file for %q: %w", name, err)
	}
	return string(data), nil
}

// promptFile is the file a prompt_path names under baseDir, "" when there
// is no prompt_path.
func promptFile(promptPath, baseDir string) string {
	if promptPath == "" {
		return ""
	}
	return filepath.Join(baseDir, promptPath)
}

// EmbeddingsConfig configures the embedding provider for semantic memory search.
type EmbeddingsConfig struct {
	Provider  string `json:"provider"`   // "ollama"
	Model     string `json:"model"`      // e.g. "nomic-embed-text"
	OllamaURL string `json:"ollama_url"` // default "http://localhost:11434"
	// OllamaCPUs caps the CPUs the Ollama container may use; 0 means the
	// embedder's default (2).
	OllamaCPUs float64 `json:"ollama_cpus"`
}

// ReviewConfig configures the review-panel agent prompt. Either Prompt
// (inline) or PromptPath ({loopDir}/review/{prompt_path}) may be set;
// both empty means the daemon uses its built-in default prompt.
// Enabled gates the review panel feature: false (the default) makes the
// FE hide the panel from the picker and the backend reject /review/*
// requests with 403. The flag is per global/project/worktree, layered
// the same way as github.gh_user.
//
// Verify (on by default) runs the verification step once a review is over:
// the dedup pass, then an agent that judges each agent comment against the
// code and posts a summary to the channel. VerifyPrompt replaces that
// agent's built-in instructions (review.DefaultVerifyPrompt).
//
// MaxIterations is the number of passes a review runs when its start gives
// none, and the Review panel's starting value (DefaultReviewMaxIterations
// by default, MaxReviewIterations at most).
type ReviewConfig struct {
	Enabled       bool   `json:"enabled"`
	Prompt        string `json:"prompt"`
	PromptPath    string `json:"prompt_path"`
	Verify        bool   `json:"verify"`
	VerifyPrompt  string `json:"verify_prompt"`
	MaxIterations int    `json:"max_iterations"`
	// UpdateBase lets a review fast-forward the local base branch where it
	// is checked out (in a clean worktree), not only where it isn't.
	UpdateBase bool `json:"update_base"`
}

// DefaultReviewMaxIterations is review.max_iterations when not set, and
// MaxReviewIterations its most.
const (
	DefaultReviewMaxIterations = 3
	MaxReviewIterations        = 10
)

// ReviewIterations returns MaxIterations, or the default when it's out of
// range.
func (r ReviewConfig) ReviewIterations() int {
	if r.MaxIterations < 1 || r.MaxIterations > MaxReviewIterations {
		return DefaultReviewMaxIterations
	}
	return r.MaxIterations
}

// jsonReviewConfig is the JSON representation of ReviewConfig with optional
// Enabled and Verify pointers so we can distinguish "unset" (inherit parent
// layer) from "explicitly false" (force-disable at this layer).
type jsonReviewConfig struct {
	Enabled       *bool  `json:"enabled"`
	Prompt        string `json:"prompt"`
	PromptPath    string `json:"prompt_path"`
	Verify        *bool  `json:"verify"`
	VerifyPrompt  string `json:"verify_prompt"`
	MaxIterations int    `json:"max_iterations"`
	UpdateBase    *bool  `json:"update_base"`
}

// ResolvePrompt returns the configured prompt text. When neither field
// is set returns ("", nil) so the caller can fall back to a built-in
// default. When both are set returns an error (same exclusivity as
// PromptShortcut).
func (r *ReviewConfig) ResolvePrompt(loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	if r.Prompt == "" && r.PromptPath == "" {
		return "", nil
	}
	return resolvePromptField("review", r.Prompt, r.PromptPath, filepath.Join(loopDir, "review"), readFile)
}

// LearnConfig configures the learn pass: after a chat run finishes, a hidden
// forked session reviews the run and proposes Loop changes (shortcuts,
// scheduled tasks, gate rules, mounts, thread name and description) that the
// user applies one by one. Enabled is the default for the composer's Learn
// switch, which each channel can override. MinTurns skips short runs. Model
// and Effort, when set, replace the channel's for the learn run; Prompt, when
// set, is added to the built-in learn instructions.
type LearnConfig struct {
	Enabled  bool   `json:"enabled"`
	MinTurns int    `json:"min_turns"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Prompt   string `json:"prompt"`
}

// DefaultLearnMinTurns is how many turns a run needs before it's learned from.
const DefaultLearnMinTurns = 3

// jsonLearnConfig is the JSON representation of LearnConfig; the pointers
// tell "unset" (inherit the parent layer) from an explicit value.
type jsonLearnConfig struct {
	Enabled  *bool  `json:"enabled"`
	MinTurns *int   `json:"min_turns"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Prompt   string `json:"prompt"`
}

// ExplainConfig configures explanations: a hidden forked session writes up
// one chat turn (what changed, commands and results, decisions, risks, how
// to review) for the engineer. Enabled is the default for the composer's
// Explain switch, which explains every finished turn and which each channel
// can override; any turn can be explained on demand either way. Model and
// Effort, when set, replace the channel's for the explain run; Prompt, when
// set, is added to the built-in explain instructions.
type ExplainConfig struct {
	Enabled bool   `json:"enabled"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Prompt  string `json:"prompt"`
}

// jsonExplainConfig is the JSON representation of ExplainConfig; the
// pointer tells "unset" (inherit the parent layer) from an explicit value.
type jsonExplainConfig struct {
	Enabled *bool  `json:"enabled"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Prompt  string `json:"prompt"`
}

// ShellHistoryConfig sets the history a channel's terminal shells share in
// Loop's database. A kind of shell that's off keeps the history its own
// startup files set.
type ShellHistoryConfig struct {
	// Docker makes a channel's Docker shells share their history.
	Docker bool
	// Host makes a channel's Host shells share theirs.
	Host bool
	// Shared makes a channel's Docker and Host shells share one history,
	// when both are on; off, each kind keeps its own.
	Shared bool
	// Size is how many commands each kind keeps; 0 turns both off.
	Size int
}

// DockerOn reports whether a channel's Docker shells share their history.
func (c ShellHistoryConfig) DockerOn() bool { return c.Docker && c.Size > 0 }

// HostOn reports whether a channel's Host shells share their history.
func (c ShellHistoryConfig) HostOn() bool { return c.Host && c.Size > 0 }

// jsonShellHistoryConfig is ShellHistoryConfig as the config file has it,
// unset fields taking their defaults.
type jsonShellHistoryConfig struct {
	Docker *bool `json:"docker"`
	Host   *bool `json:"host"`
	Shared *bool `json:"shared"`
	Size   *int  `json:"size"`
}

// PlaygroundShareConfig gates the public playground-share feature: when
// Enabled is false (the default), the share endpoints and the
// playground_share MCP tool reject requests, and the FE hides the Share
// toggle. Enabling it lets a playground be exposed over the internet through a
// cloudflared quick tunnel. Layered per global/project the same way as
// ReviewConfig.
type PlaygroundShareConfig struct {
	Enabled bool `json:"enabled"`
}

// jsonPlaygroundShareConfig is the JSON representation with an optional
// Enabled pointer so we can distinguish "unset" (inherit parent layer) from
// "explicitly false" (force-disable at this layer).
type jsonPlaygroundShareConfig struct {
	Enabled *bool `json:"enabled"`
}

// Config layers a value can come from, as EditorConfig reports them.
const (
	FromDefault = "default"
	FromGlobal  = "global"
	FromProject = "project"
)

// EditorConfig holds the editor panel's settings. Layered global → project
// → worktree; the *From fields name the layer each value came from, which
// the editor shows next to its own per-channel override.
type EditorConfig struct {
	// FollowActiveFile reveals the active tab's file in the file tree as
	// tabs switch. On by default.
	FollowActiveFile     bool
	FollowActiveFileFrom string
	// FormatOnSave runs the first matching formatter over a file the
	// editor saves. Off by default.
	FormatOnSave     bool
	FormatOnSaveFrom string
	// Formatters are tried in order, a project's before the global ones.
	Formatters []Formatter
	// TabSize is how wide a tab shows and how many spaces an indent is;
	// 4 by default.
	TabSize int
	// InsertSpaces indents with spaces rather than a tab. On by default.
	InsertSpaces bool
	// TrimTrailingWhitespace strips spaces and tabs from the end of each
	// line of a file the editor saves. Off by default.
	TrimTrailingWhitespace bool
	// InsertFinalNewline ends a file the editor saves with a newline. Off
	// by default.
	InsertFinalNewline bool
	// SearchExclude are globs the file and content searches skip, a
	// project's and the global ones together.
	SearchExclude []string
	// AutoSaveOnBlur saves the open tabs when the window loses focus. Off by
	// default.
	AutoSaveOnBlur bool
	// PreviewTabs opens a single-clicked file in a transient tab, which a
	// double-click or an edit keeps. On by default.
	PreviewTabs bool
	// CodeIntelligence runs language servers for the editor's files, in
	// the channel's shell container. On by default.
	CodeIntelligence     bool
	CodeIntelligenceFrom string
	// LanguageServers turns single languages' servers on or off, by
	// language (blood, go, python, rust, typescript); a project's entries override the
	// global ones. A language not listed is on.
	LanguageServers map[string]bool
}

// Formatter formats the files its glob matches: Command runs on the host
// in the file's root, gets the content on stdin and prints the formatted
// content; {file} in it stands for the file's absolute path.
type Formatter struct {
	// Glob matches the file's name, or its root-relative path when it holds
	// a "/". Braces list alternatives: "*.{ts,tsx}".
	Glob    string `json:"glob"`
	Command string `json:"command"`
}

// jsonEditorConfig is the JSON form of EditorConfig, with pointers telling
// "unset" (inherit the outer layer) from an explicit value.
type jsonEditorConfig struct {
	FollowActiveFile       *bool           `json:"follow_active_file"`
	FormatOnSave           *bool           `json:"format_on_save"`
	Formatters             []Formatter     `json:"formatters"`
	TabSize                *int            `json:"tab_size"`
	InsertSpaces           *bool           `json:"insert_spaces"`
	TrimTrailingWhitespace *bool           `json:"trim_trailing_whitespace"`
	InsertFinalNewline     *bool           `json:"insert_final_newline"`
	SearchExclude          []string        `json:"search_exclude"`
	AutoSaveOnBlur         *bool           `json:"auto_save_on_blur"`
	PreviewTabs            *bool           `json:"preview_tabs"`
	CodeIntelligence       *bool           `json:"code_intelligence"`
	LanguageServers        map[string]bool `json:"language_servers"`
}

// PprofConfig serves Go's net/http/pprof profiles of the daemon on their own
// listener. Global only; the daemon picks a change up without a restart.
type PprofConfig struct {
	Enabled bool   `json:"enabled"`
	Addr    string `json:"addr"`
}

// DictationConfig configures live dictation in the app's composer: speech is
// transcribed on the host by a local whisper-server the daemon starts on
// first use and stops after IdleStopSec without requests. Global only.
type DictationConfig struct {
	// Enabled turns dictation on: the composer's mic button and the hold
	// key, and the configured model's download. Off by default.
	Enabled bool `json:"enabled"`
	// Model names the whisper model file, ggml-<model>.bin under
	// ~/.loop/models.
	Model string `json:"model"`
	// Language is a whisper language code, or "auto" to detect it.
	Language string `json:"language"`
	// SendPhrases are words that, said at the end of a dictation, are
	// dropped and send the message. None by default.
	SendPhrases []string `json:"send_phrases"`
	// IdleStopSec is how long whisper-server stays up without a request.
	IdleStopSec int `json:"idle_stop_sec"`
	// Threads is whisper-server's CPU thread count; 0 picks one from the
	// machine's core count.
	Threads int `json:"threads"`
}

// Dictation defaults.
const (
	DefaultDictationModel       = "large-v3-turbo-q5_0"
	DefaultDictationLanguage    = "auto"
	DefaultDictationIdleStopSec = 300
)

// DefaultPprofAddr is where the pprof listener binds when pprof.addr is unset:
// loopback only, since the profiles show the daemon's command line and code.
const DefaultPprofAddr = "127.0.0.1:6060"

// Default backup schedule: one backup a day, at most one an hour, and the
// retention tiers' defaults: the newest 3, then the newest of each of the
// last 7 days, 4 weeks and 6 months.
const (
	DefaultBackupTimesPerDay = 1
	MaxBackupTimesPerDay     = 24
	DefaultBackupKeepLast    = 3
	DefaultBackupKeepDaily   = 7
	DefaultBackupKeepWeekly  = 4
	DefaultBackupKeepMonthly = 6
)

// BackupConfig schedules copies of the Loop database and the playgrounds to
// a directory, such as one a Dropbox or OneDrive client syncs. It's global
// only.
type BackupConfig struct {
	Enabled bool
	// Path is the directory the backups go to; a leading ~/ is the home
	// directory.
	Path string
	// TimesPerDay spaces the backups evenly over a day; 0 uses
	// DefaultBackupTimesPerDay, and it's capped at MaxBackupTimesPerDay.
	TimesPerDay int
	// The retention tiers: a backup is kept while any tier keeps it. A tier
	// set to 0 keeps none.
	Retention BackupRetention
	// Recipient is the age public key the backups are encrypted to: a
	// post-quantum one (age1pq1...) or a classic one (age1...), which still
	// works but isn't post-quantum. Empty writes them unencrypted.
	Recipient string
}

// BackupRetention is how many backups each tier keeps: the newest
// KeepLast, and the newest of each of the last KeepDaily days, KeepWeekly
// weeks and KeepMonthly months.
type BackupRetention struct {
	KeepLast    int
	KeepDaily   int
	KeepWeekly  int
	KeepMonthly int
}

type jsonBackupConfig struct {
	Enabled     bool   `json:"enabled"`
	Path        string `json:"path"`
	TimesPerDay int    `json:"times_per_day"`
	KeepLast    *int   `json:"keep_last"`
	KeepDaily   *int   `json:"keep_daily"`
	KeepWeekly  *int   `json:"keep_weekly"`
	KeepMonthly *int   `json:"keep_monthly"`
	Recipient   string `json:"recipient"`
}

// BrowserConfig groups all browser-related settings.
type BrowserConfig struct {
	Enabled     bool
	ChromeImage string
	Mode        string // "docker" (default) or "host"
	HostCDPPort int    // default 9222

	// PersistProfile keeps each channel's Chrome profile on a named Docker
	// volume, so logins survive the sidecar being idle-stopped and removed.
	// Default true; set false to get a throwaway profile every time.
	PersistProfile bool

	// DevTools gives the agent the browser tools that read past the page:
	// cookies including HttpOnly ones, request and response headers, NetLog,
	// raw CDP and site storage. Docker mode only: in host mode they would
	// reach the user's own Chrome. Default false, since a sidecar can hold
	// cookies imported from the user's browser.
	DevTools bool

	// Extensions lists host directories holding unpacked Chrome extensions to
	// load into every sidecar. Empty (the default) runs Chrome with
	// --disable-extensions.
	//
	// Unpacked directories are the only workable install route: the Web Store's
	// "Add to Chrome" ends in a native confirmation bubble and "Load unpacked"
	// opens a native file picker, and neither is reachable through the
	// screencast, which only streams the page.
	Extensions []string

	// MemoryMB caps each channel's Chrome sidecar, in megabytes. Default
	// 2048: a page-heavy web app like a chat client exhausts less than that,
	// and an exhausted container is OOM-killed with the pane's tab inside it.
	// Zero lifts the cap entirely — the sidecar can then take as much as the
	// Docker VM has, and the kernel picks which container dies when it runs
	// out, so a cap is what keeps a runaway page attributable to one tab.
	// Docker fixes a container's limit when it is created, so a change takes
	// effect on the next sidecar, not the running one.
	MemoryMB int64

	// CPUs caps each channel's Chrome sidecar, in cores; fractions allowed.
	// Default 1.0. Zero lifts the cap. Fixed at container creation, like
	// MemoryMB.
	CPUs float64

	// CookieImport configures importing cookies out of the user's own
	// browser into a channel's sidecar. loop never writes this block back —
	// the panel remembers the last picker selection client-side so hand-
	// written HJSON comments survive.
	CookieImport CookieImportConfig
}

// CookieImportConfig controls the browser cookie import.
type CookieImportConfig struct {
	// Source is the browser profile to import from, e.g. "chrome:Default".
	Source string
	// Domains lists the cookie scopes to bring over, matched exactly against
	// the scope shown in the picker (a leading dot is ignored).
	Domains []string
	// Auto re-imports Source/Domains into every new sidecar. Off by default:
	// moving credentials around while nobody is watching deserves an
	// explicit opt-in.
	Auto bool
}

// AgentRetryConfig controls automatic backoff-retry of batch agent runs that
// fail with a transient API error (rate limiting, overload, transient 5xx).
// Terminal errors (usage/quota, auth, billing) are never retried.
type AgentRetryConfig struct {
	MaxAttempts int           // additional attempts after the first failure (0 disables)
	BackoffBase time.Duration // first-retry delay; doubles each attempt
	BackoffMax  time.Duration // ceiling for the per-attempt delay
	// SessionLimitAutoContinue, when true, schedules a one-shot retry at the
	// reset time announced in a "session limit" error so the run continues
	// automatically. Persisted via the scheduler so it survives daemon restarts.
	SessionLimitAutoContinue bool
}

// MemoryConfig groups all memory-related settings: enable flag, paths, and embeddings.
type MemoryConfig struct {
	Enabled            bool
	Paths              []string
	MaxChunkChars      int
	ReindexIntervalSec int
	Embeddings         EmbeddingsConfig
}

// QualityConfig groups all architectural-quality settings. Scans are
// triggered manually (via the panel's "Scan now" button or `loop quality
// scan`) or by the agent (via the `quality_scan` MCP tool); there is no
// live-rescan loop.
//
// MaxFiles, ExcludePaths, Rules, Complexity, and Clones are all
// hot-reloaded on every Scan: the engine pulls them via config.Reload,
// and the API server pulls Rules via the api.WithQuality RulesLoader.
// Project-level `.loop/config.json` overrides (including the worktree →
// parent → global layering) are picked up the same way. No daemon
// restart needed.
type QualityConfig struct {
	MaxFiles     int
	ExcludePaths []string
	Rules        map[string]QualityRuleConfig

	// Complexity carries the soft-threshold knobs the per-function
	// complexity score uses. Zero values fall back to
	// metrics.DefaultComplexityConfig() at scan time.
	Complexity QualityComplexityConfig

	// Clones carries the clone-detector knobs (minimum function LOC,
	// SimHash hamming-distance ceiling). Zero values fall back to
	// metrics.DefaultClonesConfig() at scan time.
	Clones QualityClonesConfig
}

// QualityComplexityConfig mirrors metrics.ComplexityConfig in the
// project-config layer. Per-dimension threshold T means "score 1.0 at
// or below T, decay linearly to 0 at 2·T". Zero on any field reverts
// the dimension to its default.
type QualityComplexityConfig struct {
	CyclomaticT int
	CognitiveT  int
	NestingT    int
	ParamsT     int
	LOCT        int
}

// QualityClonesConfig mirrors metrics.ClonesConfig in the project-config
// layer. MinLOC zero falls back to the default. MaxDistance is a pointer
// because 0 is a legitimate setting (exact-shape duplicates only); nil
// means not configured, which falls back to the default.
type QualityClonesConfig struct {
	MinLOC      int
	MaxDistance *int
	// IncludeTests counts test files' functions as clone candidates.
	IncludeTests bool
}

// QualityRuleConfig is the project-config override for one built-in rule.
// Threshold zero means "use the rule's default"; the rules engine treats
// it as unset (see rules.ruleThreshold).
type QualityRuleConfig struct {
	Enabled   bool
	Threshold float64
}

// GatesConfig groups all approval-based enforcement layers: the kernel
// syscall gate ("agentgate") and the Docker HTTP proxy gate. They share a
// single per-container Manager, bearer token, and approval endpoint — so
// settings that belong to both (RateLimits, Audit) live at the umbrella
// level rather than being duplicated per layer.
type GatesConfig struct {
	RateLimits  types.RateLimits
	Audit       types.AuditConfig
	Agentgate   AgentgateConfig
	DockerProxy DockerProxyConfig
}

// AgentgateConfig groups the kernel seccomp-gate layer settings.
type AgentgateConfig struct {
	Enabled         bool                `json:"enabled"`
	DefaultDecision types.Decision      `json:"default_decision"`
	PathRules       []types.PathRule    `json:"path_rules"`
	CommandRules    []types.CommandRule `json:"command_rules"`
	FileRules       []types.FileRule    `json:"file_rules"`
}

// DockerProxyConfig groups the Docker HTTP proxy gate layer settings.
type DockerProxyConfig struct {
	Enabled         bool                    `json:"enabled"`
	DefaultDecision types.Decision          `json:"default_decision"`
	HTTPRules       []types.HTTPServiceRule `json:"http_rules"`
	BodyRules       []types.BodyRule        `json:"body_rules"`
}

// Config holds all application configuration loaded from config.json.
type Config struct {
	Platforms      []types.Platform
	DiscordToken   string
	DiscordAppID   string
	SlackBotToken  string
	SlackAppToken  string
	ClaudeBinPath  string
	DBPath         string
	LogFile        string
	LogLevel       string
	LogFormat      string
	ContainerImage string
	// ContainerImageAutobuild opts a project's container_image override into
	// the automatic child-image rebuild cascade when Loop's base agent image
	// changes. Defaults to true; only consulted when container_image is set
	// and .loop/container/Dockerfile is FROM the base image.
	ContainerImageAutobuild bool
	ContainerTimeout        time.Duration
	ContainerMemoryMB       int64
	ContainerCPUs           float64
	ContainerKeepAlive      time.Duration
	// ShellIdle is how long a Docker Shell pane that isn't on screen keeps a
	// shell with nothing running and no input or output. The pane gets a new
	// one, with the same text and folder, when it's back on screen. Zero
	// keeps the shell.
	ShellIdle    time.Duration
	ShellHistory ShellHistoryConfig
	// LiveSessionIdle is how long a channel's live session may sit idle,
	// with no turn and no background task running, before it is stopped.
	// Zero keeps it until it is stopped by hand.
	LiveSessionIdle time.Duration
	// LiveSessions runs chat turns in live sessions (see LiveFor).
	LiveSessions bool
	// LiveSessionPlatforms limits live sessions to the channels of these
	// platforms; empty means every platform.
	LiveSessionPlatforms []types.Platform
	PollInterval         time.Duration
	APIAddr              string
	// APIAdvertiseURL is the base URL advertised to agent containers for reaching
	// the loop API (default "http://host.docker.internal" + APIAddr). This is the
	// advertise counterpart to the APIAddr bind address: set it when the daemon
	// itself runs in a container, so agents reach it over the Docker network
	// instead of the host.
	APIAdvertiseURL      string
	ClaudeCodeOAuthToken string
	AnthropicAPIKey      string
	AnthropicBaseURL     string
	DiscordGuildID       string
	LoopDir              string
	MCPServers           map[string]MCPServerConfig
	TaskTemplates        []TaskTemplate
	Workflows            []WorkflowDef
	WorkflowConcurrency  WorkflowConcurrency
	PromptShortcuts      []PromptShortcut
	BashShortcuts        []BashShortcut
	ChatComponents       []ChatComponent
	Mounts               []string
	Proxies              ProxiesConfig
	CopyFiles            []string
	Envs                 map[string]string
	ClaudeModel          string
	// ClaudeEffort is passed to the Claude CLI as `--effort` when non-empty,
	// selecting the model's reasoning-effort level (e.g. low, medium, high,
	// xhigh, max). Empty by default (no flag). Hierarchy: global → project →
	// worktree.
	ClaudeEffort string
	// ClaudePromptSuggestions has a chat run ask the Claude CLI for a
	// predicted next prompt after each turn (--prompt-suggestions), which the
	// chat composer offers. On by default. Hierarchy: global → project →
	// worktree.
	ClaudePromptSuggestions bool
	// ClaudeBatchDisallowedTools lists Claude Code tool names passed to
	// `--disallowedTools` for batch (`--print`) agent runs only. Defaults to the
	// persistent-harness tools (ScheduleWakeup, Cron*) that no-op in one-shot
	// mode. The interactive terminal path is unaffected. Hierarchy: global →
	// project → worktree.
	ClaudeBatchDisallowedTools []string
	AgentRetry                 AgentRetryConfig
	KeepMCPConfigs             bool
	WorkflowBashLocal          bool
	Browser                    BrowserConfig
	Memory                     MemoryConfig
	Quality                    QualityConfig
	Permissions                types.Permissions
	ExtraDirs                  []string
	Desktop                    DesktopConfig
	Gates                      GatesConfig
	GitHub                     GitHubConfig
	GitLab                     GitLabConfig
	Review                     ReviewConfig
	PlaygroundShare            PlaygroundShareConfig
	Editor                     EditorConfig
	PR                         PRConfig
	Backup                     BackupConfig
	Pprof                      PprofConfig
	Dictation                  DictationConfig
	Learn                      LearnConfig
	Explain                    ExplainConfig
	Plugins                    PluginsConfig
}

// PluginsConfig configures plugins. Enabled lets the daemon install and run
// them; it's global only, since installing a plugin is the owner's call.
type PluginsConfig struct {
	Enabled bool `json:"enabled"`
	// GateBinary is a linux build of loop that plugin containers run
	// agentgate from. Unset, the release matching the daemon's version is
	// downloaded; a dev build has none, so it needs this set.
	GateBinary string `json:"gate_binary"`
	// DailyRuns caps the agent runs each plugin starts in 24 hours; 0 uses
	// DefaultPluginDailyRuns.
	DailyRuns int `json:"daily_runs"`
	// ByID configures each installed plugin, keyed by its id: every key of
	// the plugins block but the ones above.
	ByID map[string]PluginConfig `json:"-"`
}

// PluginConfig configures one plugin.
type PluginConfig struct {
	// Enabled turns the plugin on. The global value is every project's
	// default; a project's own value overrides it.
	Enabled *bool `json:"enabled,omitempty"`
	// Settings are the plugin's settings, as its manifest declares them. A
	// project's values override the global ones, setting by setting.
	Settings map[string]any `json:"settings,omitempty"`
	// Schedules asks for a scheduled task of the plugin's actions, keyed
	// by action id. A project's entry replaces the global one, action by
	// action.
	Schedules map[string]PluginSchedule `json:"schedules,omitempty"`
}

// PluginSchedule asks for the scheduled task of a plugin action in each
// channel of the project.
type PluginSchedule struct {
	// Enabled turns the task on or off; unset is on.
	Enabled *bool `json:"enabled,omitempty"`
	// Type is cron or interval, and Schedule its cron expression or
	// duration. Unset, they're the action's default_schedule.
	Type     string `json:"type,omitempty"`
	Schedule string `json:"schedule,omitempty"`
}

// On reports whether the task is on.
func (s PluginSchedule) On() bool {
	return s.Enabled == nil || *s.Enabled
}

// pluginsReserved are the plugins block's own keys, which no plugin id
// can be.
var pluginsReserved = []string{"enabled", "gate_binary", "daily_runs"}

// DefaultPluginDailyRuns is the agent runs each plugin starts in 24 hours
// when plugins.daily_runs is unset.
const DefaultPluginDailyRuns = 50

// DailyRunsFor returns how many agent runs each plugin starts in 24 hours.
func (p PluginsConfig) DailyRunsFor() int {
	if p.DailyRuns > 0 {
		return p.DailyRuns
	}
	return DefaultPluginDailyRuns
}

// PluginIDReserved reports whether id is one of the plugins block's own
// keys, so a plugin can't be configured by it.
func PluginIDReserved(id string) bool {
	return slices.Contains(pluginsReserved, id)
}

// EnabledFor reports whether the plugin id is enabled.
func (p PluginsConfig) EnabledFor(id string) bool {
	e := p.ByID[id].Enabled
	return e != nil && *e
}

// UnmarshalJSON reads the plugins block: its own keys, and each plugin's
// config under the plugin's id.
func (p *PluginsConfig) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	var own struct {
		Enabled    bool   `json:"enabled"`
		GateBinary string `json:"gate_binary"`
		DailyRuns  int    `json:"daily_runs"`
	}
	if err := json.Unmarshal(data, &own); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	p.Enabled, p.GateBinary, p.DailyRuns, p.ByID = own.Enabled, own.GateBinary, own.DailyRuns, nil
	for id, v := range raw {
		if PluginIDReserved(id) {
			continue
		}
		var c PluginConfig
		if err := json.Unmarshal(v, &c); err != nil {
			return fmt.Errorf("plugins.%s: %w", id, err)
		}
		if p.ByID == nil {
			p.ByID = map[string]PluginConfig{}
		}
		p.ByID[id] = c
	}
	return nil
}

// GitHubConfig holds GitHub integration settings. GHUser names a `gh` CLI
// account (per `gh auth status`); when set, PR lookups read its token via
// `gh auth token --user <name>` and invoke `gh` with GH_TOKEN env override —
// avoiding the racy mutation of global gh state via `gh auth switch`.
// MountGHConfig mounts the host's ~/.config/gh into agent
// containers so gh works there with the host's accounts.
type GitHubConfig struct {
	GHUser        string `json:"gh_user"`
	MountGHConfig bool   `json:"mount_gh_config"`
}

// GitLabConfig holds GitLab integration settings. A project override of
// either needs trust (see trustedFields): both hand glab's credentials over.
// glab keeps one account per host, so GlabConfigDir picks the account by
// pointing glab at a config directory (GLAB_CONFIG_DIR) that has it logged
// in. MountGlabConfig mounts that directory (or glab's default one) into
// agent containers at ~/.config/glab-cli.
type GitLabConfig struct {
	GlabConfigDir   string `json:"glab_config_dir"`
	MountGlabConfig bool   `json:"mount_glab_config"`
}

// GHConfigMount is the mount github.mount_gh_config adds.
const GHConfigMount = "~/.config/gh:~/.config/gh"

// GlabConfigTarget is where gitlab.mount_glab_config mounts glab's config
// dir: glab's default on Linux, which the agent containers run.
const GlabConfigTarget = "~/.config/glab-cli"

// GlabConfigMount is the mount gitlab.mount_glab_config adds: dir, else
// glab's default config dir on goos, at GlabConfigTarget.
func GlabConfigMount(goos, dir string) string {
	if dir == "" {
		dir = GlabConfigTarget
		if goos == "darwin" {
			dir = "~/Library/Application Support/glab-cli"
		}
	}
	return dir + ":" + GlabConfigTarget
}

// DesktopConfig holds Electron desktop app preferences.
type DesktopConfig struct {
	StopDaemonOnQuit bool              `json:"stop_daemon_on_quit"`
	Islands          bool              `json:"islands"`
	Theme            string            `json:"theme,omitempty"`
	FontSizes        *DesktopFontSizes `json:"font_sizes,omitempty"`
	// HiddenPills are the sidebar pill kinds that neither show nor count as
	// needing you.
	HiddenPills []string `json:"hidden_pills,omitempty"`
	// SendMode is how the composer delivers a message while a run is active:
	// "queue" (the default), "add" or "steer". A send_message from another
	// agent follows it too, reading "steer" as "add".
	SendMode string `json:"send_mode,omitempty"`
}

// DesktopFontSizes holds per-area font size preferences.
type DesktopFontSizes struct {
	Sidebar  *int `json:"sidebar,omitempty"`
	Chat     *int `json:"chat,omitempty"`
	Terminal *int `json:"terminal,omitempty"`
	Editor   *int `json:"editor,omitempty"`
	Panels   *int `json:"panels,omitempty"`
}

// HasPlatform returns true if the given platform is enabled.
func (c *Config) HasPlatform(p types.Platform) bool {
	return slices.Contains(c.Platforms, p)
}

// ProxiesConfig is the proxy a container is created with, and that image
// builds get as build args. It takes precedence over the daemon's own
// environment, which is frozen at `loop serve` launch: a daemon started before
// the proxy was exported hands every container it creates an empty proxy, for
// the life of that container, with no way to fix it short of a restart. Config
// is re-read per run, so setting it here makes the proxy a property of the
// project rather than of how the daemon happened to be launched. Hierarchy:
// global → project → worktree.
type ProxiesConfig struct {
	// HTTPProxy and HTTPSProxy fall back to the daemon environment when empty.
	HTTPProxy  string `json:"http_proxy"`
	HTTPSProxy string `json:"https_proxy"`

	// NoProxy holds entries added to the container's NO_PROXY, and to the
	// proxies.noProxy Loop writes for the Docker CLI: hostnames, suffixes or
	// CIDRs. Additive — Loop's own required bypasses (host.docker.internal,
	// loopback, the Docker bridge CIDR, the Chrome sidecar) and the daemon's
	// own NO_PROXY are kept, so this need only name what the project adds.
	// Sibling containers on a shared Docker network have to be named here:
	// they are reached by bare name, which no CIDR entry can cover, because
	// Go's proxy matcher compares the URL host before DNS resolves it.
	NoProxy []string `json:"no_proxy"`
}

// LiveFor reports whether chat turns in a channel of platform p run in a
// live session.
func (c *Config) LiveFor(p types.Platform) bool {
	return c.LiveSessions && (len(c.LiveSessionPlatforms) == 0 || slices.Contains(c.LiveSessionPlatforms, p))
}
