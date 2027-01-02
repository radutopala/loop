package config

import (
	"runtime"
	"strconv"
	"sync"
)

// SchemaProperty describes a single configuration field for UI rendering.
type SchemaProperty struct {
	Type        string `json:"type"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Enum        []any  `json:"enum,omitempty"`
	// XEnumLabels names enum values in the settings dropdown.
	XEnumLabels          map[string]string          `json:"x-enum-labels,omitempty"`
	Default              any                        `json:"default,omitempty"`
	Minimum              *float64                   `json:"minimum,omitempty"`
	Maximum              *float64                   `json:"maximum,omitempty"`
	Pattern              string                     `json:"pattern,omitempty"`
	Items                *SchemaProperty            `json:"items,omitempty"`
	Properties           map[string]*SchemaProperty `json:"properties,omitempty"`
	AdditionalProperties *SchemaProperty            `json:"additionalProperties,omitempty"`
	XSection             string                     `json:"x-section,omitempty"`
	XGlobalOnly          bool                       `json:"x-global-only,omitempty"`
	XProjectOnly         bool                       `json:"x-project-only,omitempty"`
	XSecret              bool                       `json:"x-secret,omitempty"`
	XOrder               int                        `json:"x-order,omitempty"`
	XStep                float64                    `json:"x-step,omitempty"`
	XPlaceholder         string                     `json:"x-placeholder,omitempty"`
	XWidget              string                     `json:"x-widget,omitempty"`
	// XBuiltin is the text Loop uses when the field is empty. The settings
	// form shows it in the empty field and can copy it in for editing.
	XBuiltin string `json:"x-builtin,omitempty"`
	// XFileField names the sibling field holding a file used in place of
	// this text, and XFileDir the dir under .loop/ that file is in: while
	// the text is empty, the settings form says which file is sent.
	XFileField string `json:"x-file-field,omitempty"`
	XFileDir   string `json:"x-file-dir,omitempty"`
	// XProjectDescription replaces Description in the project settings
	// form, for a field that works differently there.
	XProjectDescription string `json:"x-project-description,omitempty"`
	XAutoSave           bool   `json:"x-auto-save,omitempty"`
	// XMount is the mounts entry a boolean field adds when on and removes
	// when off; XMountSource names a field whose value, when set, replaces
	// the entry's host path.
	XMount       string `json:"x-mount,omitempty"`
	XMountSource string `json:"x-mount-source,omitempty"`
}

// ConfigSchema is the top-level JSON schema for the config file.
type ConfigSchema struct {
	Type       string                     `json:"type"`
	Properties map[string]*SchemaProperty `json:"properties"`
}

var (
	globalSchema     *ConfigSchema
	globalSchemaOnce sync.Once
)

// GlobalConfigSchema returns the singleton config schema describing all
// configuration fields with their types and UI metadata.
func GlobalConfigSchema() *ConfigSchema {
	globalSchemaOnce.Do(func() {
		globalSchema = buildSchema(runtime.GOOS)
	})
	return globalSchema
}

// Models lists the model ids Loop offers: the settings form's claude_model
// choices and, through the channel agent-config API, the chat composer's and
// review panel's pickers. A "[1m]" id runs the model with its 1M-token context
// window. Any other id still works as a custom one: it is passed to the Claude
// CLI verbatim, never checked against this list.
func Models() []string {
	return []string{
		"claude-opus-5-6", "claude-opus-5-6[1m]", "claude-opus-5-5", "claude-opus-5-5[1m]", "claude-opus-5", "claude-opus-5[1m]",
		"claude-sonnet-5-6", "claude-sonnet-5-6[1m]", "claude-sonnet-5-5", "claude-sonnet-5-5[1m]", "claude-sonnet-5", "claude-sonnet-5[1m]",
		"claude-fable-5-2", "claude-fable-5-2[1m]", "claude-fable-5-1", "claude-fable-5-1[1m]", "claude-fable-5", "claude-fable-5[1m]",
		"claude-opus-4-8", "claude-opus-4-8[1m]",
		"claude-haiku-5-5", "claude-haiku-5-5[1m]",
	}
}

// modelEnum lists the models offered by the settings form; "" means no override.
// DictationModels lists the whisper models live dictation can download.
func DictationModels() []string {
	return []string{DefaultDictationModel, "large-v3-turbo"}
}

func dictationModelEnum() []any {
	enum := []any{}
	for _, m := range DictationModels() {
		enum = append(enum, m)
	}
	return enum
}

func modelEnum() []any {
	enum := []any{""}
	for _, m := range Models() {
		enum = append(enum, m)
	}
	return enum
}

// effortEnum lists the --effort levels; "" leaves it unset.
func effortEnum() []any {
	return []any{"", "low", "medium", "high", "xhigh", "max"}
}

// buildSchema builds the schema for a daemon running on goos, which picks
// glab's default config dir.
func buildSchema(goos string) *ConfigSchema {
	languageEnum, languageLabels := dictationLanguageEnum()
	return &ConfigSchema{
		Type: "object",
		Properties: map[string]*SchemaProperty{
			// ── Claude section ──
			"claude_model": {
				Type:        "string",
				Title:       "Model",
				Description: "Claude model override",
				Enum:        modelEnum(),
				Default:     "claude-sonnet-5-5",
				XSection:    "Claude",
				XOrder:      1,
			},
			"claude_effort": {
				Type:        "string",
				Title:       "Effort",
				Description: "Reasoning-effort level passed to the Claude CLI as --effort. Empty leaves it unset (model default).",
				Enum:        effortEnum(),
				Default:     "",
				XSection:    "Claude",
				XOrder:      2,
			},
			"claude_bin_path": {
				Type:         "string",
				Title:        "Binary Path",
				XSection:     "Claude",
				XOrder:       3,
				XPlaceholder: "claude",
			},
			"claude_prompt_suggestions": {
				Type:        "boolean",
				Title:       "Prompt Suggestions",
				Description: "After each chat turn, ask Claude for a predicted next prompt and offer it in the composer (Tab accepts). Costs one small extra request per turn.",
				Default:     true,
				XSection:    "Claude",
				XOrder:      4,
			},
			"claude_batch_disallowed_tools": {
				Type:        "array",
				Title:       "Batch Disallowed Tools",
				Description: "Tools passed as --disallowedTools in batch (--print) agent runs. These rely on a persistent interactive harness that one-shot mode lacks.",
				Items:       &SchemaProperty{Type: "string"},
				XSection:    "Claude",
				XOrder:      5,
			},
			"claude_retry": {
				Type:     "object",
				Title:    "Retry",
				XSection: "Claude",
				XOrder:   6,
				Properties: map[string]*SchemaProperty{
					"max_attempts": {
						Type:         "integer",
						Title:        "Max Attempts",
						Description:  "Additional attempts after a transient API failure (rate limit, overload, 5xx)",
						XPlaceholder: "5",
					},
					"backoff_base_sec": {
						Type:         "integer",
						Title:        "Backoff Base (sec)",
						Description:  "First retry delay; doubles each attempt",
						XPlaceholder: "5",
					},
					"backoff_max_sec": {
						Type:         "integer",
						Title:        "Backoff Max (sec)",
						XPlaceholder: "120",
					},
					"session_limit_auto_continue": {
						Type:        "boolean",
						Title:       "Session Limit Auto-continue",
						Description: "Schedule a one-shot retry at the reset time announced in a session-limit error so the run continues automatically",
						Default:     true,
					},
				},
			},

			// ── Authentication section ──
			"claude_code_oauth_token": {
				Type:     "string",
				Title:    "OAuth Token",
				XSecret:  true,
				XSection: "Authentication",
				XOrder:   1,
			},
			"anthropic_api_key": {
				Type:        "string",
				Title:       "API Key",
				Description: "Used if OAuth not set",
				XSecret:     true,
				XSection:    "Authentication",
				XOrder:      2,
			},
			"anthropic_base_url": {
				Type:         "string",
				Title:        "API Base URL",
				Description:  "Send Claude's API calls to a gateway or proxy (ANTHROPIC_BASE_URL). localhost means this machine.",
				XSection:     "Authentication",
				XOrder:       3,
				XPlaceholder: "https://api.anthropic.com",
			},

			// ── Container section ──
			"container_image": {
				Type:         "string",
				Title:        "Image",
				XSection:     "Container",
				XOrder:       1,
				XPlaceholder: "loop-agent:latest",
			},
			"container_memory_mb": {
				Type:         "integer",
				Title:        "Memory (MB)",
				Default:      2048,
				XSection:     "Container",
				XOrder:       2,
				XPlaceholder: "2048",
			},
			"container_cpus": {
				Type:         "number",
				Title:        "CPUs",
				Default:      1.0,
				XStep:        0.5,
				XSection:     "Container",
				XOrder:       3,
				XPlaceholder: "1.0",
			},
			"container_timeout_sec": {
				Type:         "integer",
				Title:        "Timeout (sec)",
				XSection:     "Container",
				XOrder:       4,
				XGlobalOnly:  true,
				XPlaceholder: "21600",
			},
			"container_keep_alive_sec": {
				Type:         "integer",
				Title:        "Keep Alive (sec)",
				Description:  "Seconds to keep container alive after run",
				XSection:     "Container",
				XOrder:       5,
				XGlobalOnly:  true,
				XPlaceholder: "300",
			},
			"shell_idle_sec": {
				Type:         "integer",
				Title:        "Docker Shell Idle (sec)",
				Description:  "Seconds a Docker Shell pane that isn't on screen keeps its shell with nothing running in it (0 = always); back on screen, the pane starts a new shell with the same text and folder",
				Default:      1800,
				XSection:     "Container",
				XOrder:       5,
				XPlaceholder: "1800",
			},
			"live_session_idle_sec": {
				Type:         "integer",
				Title:        "Live Session Idle (sec)",
				Description:  "Seconds a chat's live session may sit idle before it stops (0 = never); the next message starts it again",
				XSection:     "Container",
				XOrder:       5,
				XGlobalOnly:  true,
				XPlaceholder: "600",
			},
			"live_sessions": {
				Type:        "boolean",
				Title:       "Live Sessions",
				Description: "Run chat turns in one long-lived claude process per channel, so background tasks and monitors can wake it; off runs each turn in its own container",
				XSection:    "Container",
				XOrder:      5,
				XGlobalOnly: true,
				Default:     true,
			},
			"live_session_platforms": {
				Type:        "array",
				Title:       "Live Session Platforms",
				Description: "Platforms whose channels get live sessions (empty = all)",
				Items:       &SchemaProperty{Type: "string", Enum: []any{"local", "discord", "slack"}},
				XSection:    "Container",
				XOrder:      5,
				XGlobalOnly: true,
			},
			"keep_mcp_configs": {
				Type:        "boolean",
				Title:       "Keep MCP Configs",
				Description: "Preserve MCP config files after runs",
				XSection:    "Container",
				XOrder:      6,
			},
			"container_image_autobuild": {
				Type:        "boolean",
				Title:       "Auto-rebuild Image",
				Description: "Rebuild this project's container_image automatically whenever Loop's base agent image is rebuilt (requires a .loop/container/Dockerfile based on Loop's image)",
				Default:     true,
				XSection:    "Container",
				XOrder:      7,
			},

			// ── Shell History section (nested object) ──
			"shell_history": {
				Type:        "object",
				XSection:    "Shell History",
				XOrder:      8,
				XGlobalOnly: true,
				Properties: map[string]*SchemaProperty{
					"docker": {
						Type:        "boolean",
						Title:       "Docker Shells",
						Description: "A channel's Docker shells share one history, with its threads and worktree threads, so ↑ and Ctrl-R find a command run in another pane. Off, each shell keeps its own, gone with its container",
						Default:     true,
						XOrder:      1,
					},
					"host": {
						Type:        "boolean",
						Title:       "Host Shells",
						Description: "A channel's Host shells share one history. Off, they use your own history file, such as ~/.zsh_history",
						Default:     true,
						XOrder:      2,
					},
					"shared": {
						Type:        "boolean",
						Title:       "Docker and Host Together",
						Description: "A channel's Docker and Host shells share one history, so ↑ in a Docker shell finds a command run in a Host shell, and back. Off, each kind keeps its own",
						Default:     true,
						XOrder:      3,
					},
					"size": {
						Type:         "integer",
						Title:        "Size (commands)",
						Description:  "Commands a channel's Docker and Host shell history each keep (0 = both off)",
						Default:      10000,
						XOrder:       4,
						XPlaceholder: "10000",
					},
				},
			},

			// ── Proxies section (nested object) ──
			"proxies": {
				Type:     "object",
				XSection: "Proxies",
				XOrder:   8,
				Properties: map[string]*SchemaProperty{
					"http_proxy": {
						Type:         "string",
						Title:        "HTTP Proxy",
						Description:  "Proxy for http:// traffic in containers and image builds. Overrides the daemon's own environment, which is fixed at daemon start; leave empty to inherit it",
						XOrder:       1,
						XPlaceholder: "http://127.0.0.1:3128",
					},
					"https_proxy": {
						Type:         "string",
						Title:        "HTTPS Proxy",
						Description:  "Proxy for https:// traffic in containers and image builds. Overrides the daemon's own environment, which is fixed at daemon start; leave empty to inherit it",
						XOrder:       2,
						XPlaceholder: "http://127.0.0.1:3128",
					},
					"no_proxy": {
						Type:        "array",
						Title:       "No Proxy",
						Description: "Extra hostnames, suffixes or CIDRs that bypass the proxy, added to Loop's own bypasses. Name every compose service the agent reaches by bare name — a hostname is never covered by an IP range",
						Items:       &SchemaProperty{Type: "string"},
						XOrder:      3,
					},
				},
			},

			// ── Browser section (nested object) ──
			"browser": {
				Type:     "object",
				XSection: "Browser",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:    "boolean",
						Title:   "Enabled",
						Default: true,
					},
					"chrome_image": {
						Type:         "string",
						Title:        "Chrome Image",
						XPlaceholder: "loop-chrome:latest",
					},
					"mode": {
						Type:    "string",
						Title:   "Mode",
						Enum:    []any{"docker", "host"},
						Default: "docker",
					},
					"host_cdp_port": {
						Type:         "integer",
						Title:        "Host CDP Port",
						Description:  "Chrome DevTools port (when mode is host)",
						XPlaceholder: "9222",
					},
					"persist_profile": {
						Type:        "boolean",
						Title:       "Persist Profile",
						Description: "Keep the agent's cookies and logins across browser restarts",
						Default:     true,
					},
					"devtools": {
						Type:        "boolean",
						Title:       "DevTools Tools",
						Description: "Let the agent read cookies (HttpOnly included), request headers and site storage, record a NetLog and send raw CDP commands. Docker mode only.",
						Default:     false,
					},
					"extensions": {
						Type:        "array",
						Title:       "Extensions",
						Description: "Host directories holding unpacked Chrome extensions to load into the sidecar. Empty runs Chrome with extensions disabled.",
						Items:       &SchemaProperty{Type: "string"},
					},
					"memory_mb": {
						Type:         "integer",
						Title:        "Memory (MB)",
						Description:  "Memory cap per browser container; 0 for no cap. Applies to the next sidecar, not one already running.",
						Default:      2048,
						XPlaceholder: "2048",
					},
					"cpus": {
						Type:         "number",
						Title:        "CPUs",
						Description:  "CPU cap per browser container, in cores; 0 for no cap. Applies to the next sidecar, not one already running.",
						Default:      1.0,
						XStep:        0.5,
						XPlaceholder: "1.0",
					},
					"cookie_import": {
						Type:     "object",
						Title:    "Cookie Import",
						XSection: "Browser",
						Properties: map[string]*SchemaProperty{
							"source": {
								Type:         "string",
								Title:        "Source Profile",
								Description:  "Browser profile to import cookies from, e.g. chrome:Default",
								XPlaceholder: "chrome:Default",
							},
							"domains": {
								Type:        "array",
								Title:       "Domains",
								Description: "Cookie scopes to bring over, exactly as shown in the picker",
								Items:       &SchemaProperty{Type: "string"},
							},
							"auto": {
								Type:        "boolean",
								Title:       "Auto Import",
								Description: "Re-import the chosen cookies into every new sidecar",
								Default:     false,
							},
						},
					},
				},
			},

			"playground_share": {
				Type:     "object",
				XSection: "Playground Share",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Allow exposing a playground publicly over a cloudflared quick tunnel. Off by default.",
						Default:     false,
					},
				},
			},

			"editor": {
				Type:     "object",
				XSection: "Editor",
				Properties: map[string]*SchemaProperty{
					"follow_active_file": {
						Type:        "boolean",
						Title:       "Follow Active File",
						Description: "Reveal the active tab's file in the file tree as you switch tabs. The tree's toolbar button overrides it per channel.",
						Default:     true,
					},
					"format_on_save": {
						Type:        "boolean",
						Title:       "Format On Save",
						Description: "Run the first matching formatter over a file when the editor saves it.",
						Default:     false,
					},
					"formatters": {
						Type:        "array",
						Title:       "Formatters",
						Description: "Tried in order, a project's before the global ones. The command runs on the host in the file's root, reads the content on stdin and prints the formatted content; {file} stands for the file's path.",
						Items: &SchemaProperty{
							Type: "object",
							Properties: map[string]*SchemaProperty{
								"glob":    {Type: "string", Title: "Glob", Description: "Matches the file name, or the root-relative path when it holds a /. Braces list alternatives: *.{ts,tsx}"},
								"command": {Type: "string", Title: "Command", Description: "For example: gofmt, or npx prettier --stdin-filepath {file}"},
							},
						},
					},
					"tab_size": {
						Type:        "integer",
						Title:       "Tab Size",
						Description: "How wide a tab shows, and how many spaces an indent is: 1 to 16.",
						Default:     4,
					},
					"insert_spaces": {
						Type:        "boolean",
						Title:       "Insert Spaces",
						Description: "Indent with spaces; off indents with a tab.",
						Default:     true,
					},
					"trim_trailing_whitespace": {
						Type:        "boolean",
						Title:       "Trim Trailing Whitespace",
						Description: "Strip spaces and tabs from the end of each line when the editor saves a file.",
						Default:     false,
					},
					"insert_final_newline": {
						Type:        "boolean",
						Title:       "Insert Final Newline",
						Description: "End a file with a newline when the editor saves it.",
						Default:     false,
					},
					"search_exclude": {
						Type:        "array",
						Title:       "Search Exclude",
						Description: "Globs the file and content searches skip, on top of .gitignore. Each matches a file or directory name, or the root-relative path when it holds a /. A project's add to the global ones.",
						Items:       &SchemaProperty{Type: "string"},
					},
					"auto_save_on_blur": {
						Type:        "boolean",
						Title:       "Auto-save on Blur",
						Description: "Save open editor tabs when the window loses focus.",
						Default:     false,
					},
					"preview_tabs": {
						Type:        "boolean",
						Title:       "Preview Tabs",
						Description: "Single-click opens files in a transient preview tab. Double-click or an edit keeps it.",
						Default:     true,
					},
					"code_intelligence": {
						Type:        "boolean",
						Title:       "Code Intelligence",
						Description: "Go to definition, references, hover, completion and diagnostics from language servers, run in the channel's shell container from the project's image.",
						Default:     true,
					},
					"language_servers": {
						Type:        "object",
						Title:       "Language Servers",
						Description: "Turn single languages' servers off (or back on): a project's entries override the global ones. A language not listed is on.",
						Properties: map[string]*SchemaProperty{
							"blood":      {Type: "boolean", Title: "Blood (blood lsp)", Default: true},
							"go":         {Type: "boolean", Title: "Go (gopls)", Default: true},
							"python":     {Type: "boolean", Title: "Python (basedpyright)", Default: true},
							"rust":       {Type: "boolean", Title: "Rust (rust-analyzer)", Default: true},
							"typescript": {Type: "boolean", Title: "TypeScript and JavaScript (tsgo)", Default: true},
						},
					},
				},
			},

			"pr": {
				Type:     "object",
				XSection: "PR",
				Properties: map[string]*SchemaProperty{
					"events": {
						Type:   "object",
						Title:  "Events",
						XOrder: 1,
						Properties: map[string]*SchemaProperty{
							PREventChecksFailed: prEventSchema(PREventChecksFailed, "Failed checks", "Send a failing check on the agent's own commit back to the thread's agent to fix. On by default.", true, 1),
							PREventConflict:     prEventSchema(PREventConflict, "Conflict", "Send the agent a prompt when its PR/MR conflicts with the base branch. Off by default.", false, 2),
							PREventComments:     prCommentsSchema(),
							PREventBehind: {
								Type:   "object",
								Title:  "Branch behind its base",
								XOrder: 4,
								Properties: map[string]*SchemaProperty{
									"enabled": {Type: "boolean", Title: "Enabled", Default: false, XOrder: 1,
										Description: "When the base requires PRs/MRs to be up to date before they merge and the agent's branch is behind it, " +
											"Loop updates the branch itself, as the forge's Update branch (GitHub) or Rebase (GitLab) button does; the agent gets no prompt. Off by default."},
								},
							},
						},
					},
					"max_attempts": {
						Type:         "integer",
						Title:        "Max Attempts",
						Description:  "Fixes a PR/MR gets before Loop stops and flags it. 3 by default.",
						Default:      DefaultPRMaxAttempts,
						XPlaceholder: strconv.Itoa(DefaultPRMaxAttempts),
					},
					"merge_method": {
						Type:        "string",
						Title:       "Merge Method",
						Description: "How \"merge when ready\" merges. Empty: the first the repo allows, squash first.",
						Enum:        []any{"", "squash", "merge", "rebase"},
					},
					"poll_sec": {
						Type:         "integer",
						Title:        "Poll Interval (sec)",
						Description:  "How often a PR/MR's checks are polled while they run. 30 by default.",
						Default:      DefaultPRPollSec,
						XPlaceholder: strconv.Itoa(DefaultPRPollSec),
					},
					"idle_poll_sec": {
						Type:         "integer",
						Title:        "Idle Poll Interval (sec)",
						Description:  "How often an open PR/MR is polled otherwise, to catch a merge conflict or a push from elsewhere. 300 by default.",
						Default:      DefaultPRIdlePollSec,
						XPlaceholder: strconv.Itoa(DefaultPRIdlePollSec),
					},
				},
			},

			// ── Backup section (nested object) ──
			"backup": {
				Type:        "object",
				XSection:    "Backup",
				XGlobalOnly: true,
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Copy the Loop database and the playgrounds to the backup directory on a schedule. Off by default.",
						XOrder:      1,
						Default:     false,
					},
					"path": {
						Type:         "string",
						Title:        "Directory",
						Description:  "Where the backups go, such as a folder Dropbox or OneDrive syncs. A leading ~/ is your home directory.",
						XPlaceholder: "~/Dropbox/loop-backups",
						XOrder:       2,
					},
					"times_per_day": {
						Type:         "integer",
						Title:        "Times per Day",
						Description:  "Backups a day, spaced evenly; at most one an hour.",
						Default:      DefaultBackupTimesPerDay,
						XOrder:       3,
						XPlaceholder: "1",
					},
					"keep_last": {
						Type:         "integer",
						Title:        "Keep Last",
						Description:  "Keep the newest this many backups. 0 keeps none on this count; the other counts still apply.",
						Default:      DefaultBackupKeepLast,
						XPlaceholder: "3",
						XOrder:       4,
					},
					"keep_daily": {
						Type:         "integer",
						Title:        "Keep Daily",
						Description:  "Keep the newest backup of each of the last this many days. 0 turns it off.",
						Default:      DefaultBackupKeepDaily,
						XPlaceholder: "7",
						XOrder:       5,
					},
					"keep_weekly": {
						Type:         "integer",
						Title:        "Keep Weekly",
						Description:  "Keep the newest backup of each of the last this many weeks. 0 turns it off.",
						Default:      DefaultBackupKeepWeekly,
						XPlaceholder: "4",
						XOrder:       6,
					},
					"keep_monthly": {
						Type:         "integer",
						Title:        "Keep Monthly",
						Description:  "Keep the newest backup of each of the last this many months. 0 turns it off.",
						Default:      DefaultBackupKeepMonthly,
						XPlaceholder: "6",
						XOrder:       7,
					},
					"recipient": {
						Type:         "string",
						Title:        "Encryption Public Key",
						Description:  "The age public key backups are encrypted to: a post-quantum key (age1pq1...), or a classic one (age1...), which isn't post-quantum. Create a key above, or paste one made with age-keygen 1.4 or later. Empty writes unencrypted backups.",
						XPlaceholder: "age1pq1...",
						XOrder:       8,
					},
				},
			},

			// ── Profiling section (nested object) ──
			"pprof": {
				Type:        "object",
				XSection:    "Profiling",
				XGlobalOnly: true,
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Serve the daemon's Go pprof profiles at /debug/pprof/ on the address below. Off by default; turning it on or off takes effect without a restart.",
						XOrder:      1,
						Default:     false,
					},
					"addr": {
						Type:         "string",
						Title:        "Address",
						Description:  "The host:port the pprof listener binds. Keep it on loopback: the profiles show the daemon's command line and code.",
						Default:      DefaultPprofAddr,
						XPlaceholder: DefaultPprofAddr,
						XOrder:       2,
					},
				},
			},

			// ── Dictation section (nested object) ──
			"dictation": {
				Type:        "object",
				XSection:    "Dictation",
				XGlobalOnly: true,
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Dictate in the composer by holding the right Option (Alt) key or with the mic button. Turning it on downloads the model; macOS asks for the microphone the first time you dictate.",
						Default:     false,
						XOrder:      1,
					},
					"model": {
						Type:        "string",
						Title:       "Model",
						Description: "The whisper model live dictation transcribes with. It is downloaded to ~/.loop/models on first use; the quantized q5_0 model is a third of the size with the same accuracy.",
						Enum:        dictationModelEnum(),
						Default:     DefaultDictationModel,
						XOrder:      2,
					},
					"language": {
						Type:        "string",
						Title:       "Language",
						Description: "The language you dictate in, or auto to detect it. Detected, a dictation keeps to the first language it is sure of; pick yours if short ones come out in another language or translated.",
						Enum:        languageEnum,
						XEnumLabels: languageLabels,
						Default:     DefaultDictationLanguage,
						XOrder:      3,
					},
					"send_phrases": {
						Type:        "array",
						Title:       "Send Phrases",
						Description: "Words that send the message when they are the last thing you dictate, such as send; they are left out of the message. None by default.",
						Items:       &SchemaProperty{Type: "string"},
						XOrder:      4,
					},
					"idle_stop_sec": {
						Type:        "integer",
						Title:       "Idle Stop (seconds)",
						Description: "How long the transcriber stays loaded after the last dictation. Starting it again takes a second or two.",
						Default:     DefaultDictationIdleStopSec,
						XOrder:      5,
					},
					"threads": {
						Type:        "integer",
						Title:       "Threads",
						Description: "CPU threads the transcriber uses; 0 picks one from the number of cores.",
						Default:     0,
						XOrder:      6,
					},
				},
			},

			// ── Review section (nested object) ──
			"review": {
				Type:     "object",
				XSection: "Review",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Show the Review panel and enable the /review API. Off by default; layered per global/project/worktree.",
						Default:     false,
					},
					"prompt": {
						Type:        "string",
						Title:       "Prompt",
						Description: "Inline review-agent prompt (mutually exclusive with Prompt Path)",
						XWidget:     "textarea",
					},
					"prompt_path": {
						Type:         "string",
						Title:        "Prompt Path",
						Description:  "Prompt file under {loopDir}/review/",
						XPlaceholder: "prompt.md",
					},
					"verify": {
						Type:        "boolean",
						Title:       "Verify",
						Description: "Once a review is over (a single run, or a review loop's last iteration), dedup the comments, have an agent judge each agent comment against the code, and post a summary to the channel. On by default.",
						Default:     true,
					},
					"verify_prompt": {
						Type:        "string",
						Title:       "Verify Prompt",
						Description: "Instructions for the verification agent, in place of the built-in ones; the PR, commit, checkout and dedup outcome are added after them",
						XWidget:     "textarea",
					},
					"max_iterations": {
						Type:         "integer",
						Title:        "Max Iterations",
						Description:  "Passes a review runs, 1-10: the Review panel's starting value, and the default of run_review and the review/start API. 3 by default.",
						Default:      DefaultReviewMaxIterations,
						XPlaceholder: strconv.Itoa(DefaultReviewMaxIterations),
					},
					"update_base": {
						Type:        "boolean",
						Title:       "Update Base",
						Description: "Before each review pass the local base branch is fast-forwarded to origin's when no worktree has it checked out, since the review agent may diff against it. It's also fast-forwarded where it is checked out, when that worktree is clean, as a pull would; off leaves a checked-out base alone. On by default.",
						Default:     true,
					},
				},
			},

			// ── Learn section (nested object) ──
			"learn": {
				Type:     "object",
				XSection: "Learn",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Default for the composer's Learn switch: after a chat run, a hidden forked session proposes shortcuts, tasks, gate rules, mounts and thread names for you to apply. Each channel can override it.",
						Default:     false,
					},
					"min_turns": {
						Type:        "integer",
						Title:       "Min Turns",
						Description: "Skip runs with fewer turns than this",
						Default:     DefaultLearnMinTurns,
					},
					"model": {
						Type:        "string",
						Title:       "Model",
						Description: "Model for the learn run; empty uses the channel's",
						Enum:        modelEnum(),
					},
					"effort": {
						Type:        "string",
						Title:       "Effort",
						Description: "Effort for the learn run; empty uses the channel's",
						Enum:        effortEnum(),
					},
					"prompt": {
						Type:        "string",
						Title:       "Prompt",
						Description: "Extra instructions added to the built-in learn prompt",
						XWidget:     "textarea",
					},
				},
			},

			// ── Explain section (nested object) ──
			"explain": {
				Type:     "object",
				XSection: "Explain",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Default for the composer's Explain switch: after each chat turn, a hidden forked session writes up what changed, what ran, the decisions and risks, and how to review it. Each channel can override it; any turn can be explained on demand.",
						Default:     false,
					},
					"model": {
						Type:        "string",
						Title:       "Model",
						Description: "Model for the explain run; empty uses the channel's",
						Enum:        modelEnum(),
					},
					"effort": {
						Type:        "string",
						Title:       "Effort",
						Description: "Effort for the explain run; empty uses the channel's",
						Enum:        effortEnum(),
					},
					"prompt": {
						Type:        "string",
						Title:       "Prompt",
						Description: "Extra instructions added to the built-in explain prompt",
						XWidget:     "textarea",
					},
				},
			},

			// ── Quality section (nested object) ──
			"quality": {
				Type:     "object",
				XSection: "Quality",
				Properties: map[string]*SchemaProperty{
					"max_files": {
						Type:         "integer",
						Title:        "Max Files",
						Description:  "Refuse to scan when scannable file count exceeds this (0 = engine default of 25000)",
						XPlaceholder: "25000",
					},
					"exclude_paths": {
						Type:        "array",
						Title:       "Exclude Paths",
						Description: "Additional path patterns to skip during scan (applied after built-in defaults and .gitignore)",
						Items:       &SchemaProperty{Type: "string"},
					},
					"rules": {
						Type:        "object",
						Title:       "Rules",
						Description: "Per-rule overrides (built-in: no_import_cycles, signal_floor, parse_fail)",
						AdditionalProperties: &SchemaProperty{
							Type: "object",
							Properties: map[string]*SchemaProperty{
								"enabled": {
									Type:  "boolean",
									Title: "Enabled",
								},
								"threshold": {
									Type:        "number",
									Title:       "Threshold",
									Description: "Numeric threshold (e.g. signal_floor=5000, parse_fail=0.01)",
								},
							},
						},
					},
				},
			},

			// ── Memory section (nested object) ──
			"memory": {
				Type:     "object",
				XSection: "Memory",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:  "boolean",
						Title: "Enabled",
					},
					"paths": {
						Type:        "array",
						Title:       "Paths",
						Description: "Memory file paths (prefix with ! to exclude)",
						Items:       &SchemaProperty{Type: "string"},
					},
					"max_chunk_chars": {
						Type:         "integer",
						Title:        "Max Chunk Chars",
						Description:  "Characters per embedding chunk",
						XPlaceholder: "5000",
					},
					"reindex_interval_sec": {
						Type:         "integer",
						Title:        "Reindex Interval (sec)",
						XPlaceholder: "300",
					},
					"embeddings": {
						Type: "object",
						Properties: map[string]*SchemaProperty{
							"provider": {
								Type:  "string",
								Title: "Provider",
								Enum:  []any{"ollama"},
							},
							"model": {
								Type:         "string",
								Title:        "Model",
								XPlaceholder: "nomic-embed-text",
							},
							"ollama_url": {
								Type:         "string",
								Title:        "Ollama URL",
								XPlaceholder: "http://localhost:11434",
							},
							"ollama_cpus": {
								Type:         "number",
								Title:        "Ollama CPUs",
								Description:  "CPUs the Ollama container may use",
								XPlaceholder: "2",
							},
						},
					},
				},
			},

			// ── Workspace section ──
			"extra_dirs": {
				Type:        "array",
				Title:       "Extra Directories",
				Description: "Additional workspace directories",
				Items:       &SchemaProperty{Type: "string"},
				XSection:    "Workspace",
				XOrder:      1,
			},
			"mounts": {
				Type:        "array",
				Title:       "Mounts",
				Description: "Container bind mounts (host:container[:ro])",
				Items:       &SchemaProperty{Type: "string"},
				XSection:    "Workspace",
				XOrder:      2,
			},
			"inherit_mounts": {
				Type:         "boolean",
				Title:        "Inherit Global Mounts",
				Description:  "Add this project's mounts to the global ones (a mount at the same container path replaces the global one). Turn off to make them replace the global list instead.",
				Default:      true,
				XSection:     "Workspace",
				XOrder:       3,
				XProjectOnly: true,
			},
			"copy_files": {
				Type:        "array",
				Title:       "Copy Files",
				Description: "Files copied into containers",
				Items:       &SchemaProperty{Type: "string"},
				XSection:    "Workspace",
				XOrder:      4,
			},

			// ── Platforms section ──
			"platforms": {
				Type:        "array",
				Title:       "Platforms",
				Description: "Enabled platforms",
				Items:       &SchemaProperty{Type: "string", Enum: []any{"local", "discord", "slack"}},
				XSection:    "Platforms",
				XGlobalOnly: true,
			},

			// ── Discord section ──
			"discord_token": {
				Type:        "string",
				Title:       "Token",
				XSecret:     true,
				XSection:    "Discord",
				XGlobalOnly: true,
			},
			"discord_app_id": {
				Type:        "string",
				Title:       "App ID",
				XSection:    "Discord",
				XGlobalOnly: true,
			},
			"discord_guild_id": {
				Type:        "string",
				Title:       "Guild ID",
				XSection:    "Discord",
				XGlobalOnly: true,
			},

			// ── Slack section ──
			"slack_bot_token": {
				Type:        "string",
				Title:       "Bot Token",
				XSecret:     true,
				XSection:    "Slack",
				XGlobalOnly: true,
			},
			"slack_app_token": {
				Type:        "string",
				Title:       "App Token",
				XSecret:     true,
				XSection:    "Slack",
				XGlobalOnly: true,
			},

			// ── Environment section ──
			"envs": {
				Type:                 "object",
				Title:                "Environment Variables",
				AdditionalProperties: &SchemaProperty{Type: "string"},
				XSection:             "Environment",
			},

			// ── Logging section ──
			"log_level": {
				Type:        "string",
				Title:       "Level",
				Enum:        []any{"info", "debug", "warn", "error"},
				XSection:    "Logging",
				XGlobalOnly: true,
			},
			"log_format": {
				Type:        "string",
				Title:       "Format",
				Enum:        []any{"text", "json"},
				XSection:    "Logging",
				XGlobalOnly: true,
			},
			"log_file": {
				Type:         "string",
				Title:        "File",
				XSection:     "Logging",
				XGlobalOnly:  true,
				XPlaceholder: "~/.loop/loop.log",
			},

			// ── API section ──
			"api_addr": {
				Type:         "string",
				Title:        "Listen Address",
				XSection:     "API",
				XGlobalOnly:  true,
				XPlaceholder: ":8222",
			},
			"api_advertise_url": {
				Type:         "string",
				Title:        "Advertise URL",
				Description:  "External base URL agents use to reach the daemon's API (defaults to the listen address)",
				XSection:     "API",
				XGlobalOnly:  true,
				XPlaceholder: "http://host.docker.internal:8222",
			},
			"db_path": {
				Type:         "string",
				Title:        "Database Path",
				XSection:     "API",
				XGlobalOnly:  true,
				XPlaceholder: "~/.loop/loop.db",
			},
			"poll_interval_sec": {
				Type:         "integer",
				Title:        "Poll Interval (sec)",
				XSection:     "API",
				XGlobalOnly:  true,
				XPlaceholder: "30",
			},

			// ── MCP section (nested object) ──
			"mcp": {
				Type:     "object",
				XSection: "MCP Servers",
				Properties: map[string]*SchemaProperty{
					"servers": {
						Type:  "object",
						Title: "Servers",
						AdditionalProperties: &SchemaProperty{
							Type: "object",
							Properties: map[string]*SchemaProperty{
								"command": {Type: "string", Title: "Command"},
								"args":    {Type: "array", Title: "Args", Items: &SchemaProperty{Type: "string"}},
								"env":     {Type: "object", Title: "Env", AdditionalProperties: &SchemaProperty{Type: "string"}},
							},
						},
					},
				},
			},

			// ── Task Templates section ──
			"task_templates": {
				Type:     "array",
				Title:    "Task Templates",
				XSection: "Task Templates",
				Items: &SchemaProperty{
					Type: "object",
					Properties: map[string]*SchemaProperty{
						"name":            {Type: "string", Title: "Name"},
						"description":     {Type: "string", Title: "Description"},
						"schedule":        {Type: "string", Title: "Schedule", Description: "Cron expression, Go duration, or RFC3339 timestamp"},
						"type":            {Type: "string", Title: "Type", Enum: []any{"cron", "interval", "once", "manual"}},
						"prompt":          {Type: "string", Title: "Prompt"},
						"prompt_path":     {Type: "string", Title: "Prompt Path", Description: "Relative to ~/.loop/templates/"},
						"auto_delete_sec": {Type: "integer", Title: "Auto Delete (sec)"},
					},
				},
			},

			// ── Workflows section ──
			"workflows": {
				Type:     "array",
				Title:    "Workflows",
				XSection: "Workflows",
				Items: &SchemaProperty{
					Type: "object",
					Properties: map[string]*SchemaProperty{
						"name":        {Type: "string", Title: "Name"},
						"description": {Type: "string", Title: "Description"},
						"timeout":     {Type: "string", Title: "Timeout"},
						"inputs": {
							Type:  "object",
							Title: "Inputs",
							AdditionalProperties: &SchemaProperty{
								Type: "object",
								Properties: map[string]*SchemaProperty{
									"description": {Type: "string", Title: "Description"},
									"required":    {Type: "boolean", Title: "Required"},
									"default":     {Type: "string", Title: "Default"},
								},
							},
						},
						"nodes": {
							Type:  "array",
							Title: "Nodes",
							Items: &SchemaProperty{
								Type: "object",
								Properties: map[string]*SchemaProperty{
									"id":             {Type: "string", Title: "ID"},
									"type":           {Type: "string", Title: "Type", Enum: []any{"prompt", "bash", "loop", "approval", "plugin"}},
									"depends_on":     {Type: "array", Title: "Depends On", Items: &SchemaProperty{Type: "string"}},
									"when":           {Type: "string", Title: "When Condition"},
									"trigger_rule":   {Type: "string", Title: "Trigger Rule", Enum: []any{"all_success", "all_done", "one_success"}},
									"prompt":         {Type: "string", Title: "Prompt", XWidget: "textarea"},
									"prompt_path":    {Type: "string", Title: "Prompt Path", Description: "Relative to ~/.loop/workflows/"},
									"system_prompt":  {Type: "string", Title: "System Prompt", XWidget: "textarea"},
									"model":          {Type: "string", Title: "Model"},
									"script":         {Type: "string", Title: "Script", XWidget: "textarea"},
									"max_iterations": {Type: "integer", Title: "Max Iterations"},
									"condition":      {Type: "string", Title: "Loop Condition"},
									"review":         {Type: "boolean", Title: "Review Loop", Description: "Parse the body's 'review' bash child (loop review:run --wait) into {{.Review.*}}"},
									"message":        {Type: "string", Title: "Approval Message"},
									"timeout":        {Type: "string", Title: "Timeout"},
									"plugin":         {Type: "string", Title: "Plugin", Description: "Plugin id, for plugin nodes"},
									"action":         {Type: "string", Title: "Plugin Action", Description: "Set this or Plugin Tool"},
									"tool":           {Type: "string", Title: "Plugin Tool", Description: "Set this or Plugin Action; edit its input in the config file"},
									"retry": {
										Type:  "object",
										Title: "Retry",
										Properties: map[string]*SchemaProperty{
											"max_retries":  {Type: "integer", Title: "Max Retries"},
											"backoff_base": {Type: "string", Title: "Backoff Base"},
											"backoff_max":  {Type: "string", Title: "Backoff Max"},
										},
									},
								},
							},
						},
					},
				},
			},

			"workflow_bash_local": {
				Type:        "boolean",
				Title:       "Workflow Local Bash",
				Description: "Execute workflow bash nodes locally instead of in Docker containers",
				XSection:    "Workflows",
				XGlobalOnly: true,
			},

			// ── Workflow Concurrency section ──
			"workflow_concurrency": {
				Type:     "object",
				Title:    "Workflow Concurrency",
				XSection: "Workflows",
				Properties: map[string]*SchemaProperty{
					"max_concurrent_runs":  {Type: "integer", Title: "Max Concurrent Runs", Description: "Maximum number of workflow runs executing in parallel (0 = unlimited)"},
					"max_concurrent_nodes": {Type: "integer", Title: "Max Concurrent Nodes", Description: "Maximum number of workflow nodes executing in parallel across all runs (0 = unlimited)"},
				},
			},

			// ── Prompt Shortcuts section ──
			"prompt_shortcuts": {
				Type:     "array",
				Title:    "Prompt Shortcuts",
				XSection: "Prompt Shortcuts",
				Items: &SchemaProperty{
					Type: "object",
					Properties: map[string]*SchemaProperty{
						"name":        {Type: "string", Title: "Name"},
						"description": {Type: "string", Title: "Description"},
						"prompt":      {Type: "string", Title: "Prompt", XWidget: "textarea"},
						"prompt_path": {Type: "string", Title: "Prompt Path", Description: "Relative to ~/.loop/shortcuts/"},
					},
				},
			},

			// ── Bash Shortcuts section ──
			"bash_shortcuts": {
				Type:     "array",
				Title:    "Bash Shortcuts",
				XSection: "Bash Shortcuts",
				Items: &SchemaProperty{
					Type: "object",
					Properties: map[string]*SchemaProperty{
						"name":         {Type: "string", Title: "Name"},
						"description":  {Type: "string", Title: "Description"},
						"command":      {Type: "string", Title: "Command", XWidget: "textarea"},
						"command_path": {Type: "string", Title: "Command Path", Description: "Relative to ~/.loop/bash-shortcuts/"},
					},
				},
			},

			// ── Chat Components section ──
			"chat_components": {
				Type:        "array",
				Title:       "Chat Components",
				Description: "Templates an agent fills with HTML, CSS and JS to show a component in the desktop chat. Built-ins: math, canvas, react.",
				XSection:    "Chat Components",
				Items: &SchemaProperty{
					Type: "object",
					Properties: map[string]*SchemaProperty{
						"name":        {Type: "string", Title: "Name"},
						"description": {Type: "string", Title: "Description", Description: "Tells the agent when to use this template"},
						"path":        {Type: "string", Title: "Path", Description: "Directory under ~/.loop/components/ (or .loop/components/ in a project) with shell.html, style.css and guide.md; defaults to the name"},
					},
				},
			},

			// ── Desktop section (Electron app preferences) ──
			"desktop": {
				Type:        "object",
				XSection:    "Desktop",
				XGlobalOnly: true,
				XAutoSave:   true,
				XOrder:      -100,
				Properties: map[string]*SchemaProperty{
					"stop_daemon_on_quit": {
						Type:        "boolean",
						Title:       "Stop Daemon on Quit",
						Description: "Uninstalls the daemon service on quit. It will be re-installed on next app launch.",
					},
					"islands": {
						Type:        "boolean",
						Title:       "Islands Layout",
						Description: "Panels float as rounded cards over a deep canvas background with gaps between them.",
						Default:     true,
					},
					"theme": {
						Type:    "string",
						Title:   "Theme",
						Enum:    []any{"dark", "light", "claude"},
						XWidget: "theme-picker",
						XOrder:  1,
					},
					"font_sizes": {
						Type:   "object",
						Title:  "Font Sizes",
						XOrder: 2,
						Properties: map[string]*SchemaProperty{
							"sidebar":  {Type: "integer", Title: "Sidebar", Default: 12, XWidget: "stepper", XOrder: 1},
							"chat":     {Type: "integer", Title: "Chat", Default: 13, XWidget: "stepper", XOrder: 2},
							"terminal": {Type: "integer", Title: "Terminal", Default: 13, XWidget: "stepper", XOrder: 3},
							"editor":   {Type: "integer", Title: "Editor", Default: 13, XWidget: "stepper", XOrder: 4},
							"panels":   {Type: "integer", Title: "Panels", Default: 12, XWidget: "stepper", XOrder: 5},
						},
					},
					"hidden_pills": {
						Type:        "array",
						Title:       "Hidden Sidebar Pills",
						Description: "Pills that neither show in the sidebar nor count as needing you. Also picked by right-clicking the sidebar's bell.",
						Items:       &SchemaProperty{Type: "string", Enum: []any{"gate", "rev", "ask", "plan", "trust", "ci", "conflict", "comment"}},
						XOrder:      3,
					},
					"send_mode": {
						Type:        "string",
						Title:       "Send Mode",
						Description: "How a message meets a running agent: queued behind its run, added to its running turn, or steering it. Also picked from the composer's send chip. A message another agent sends follows it too, adding instead of steering.",
						Enum:        []any{"queue", "add", "steer"},
						Default:     "queue",
						XOrder:      4,
					},
				},
			},

			// ── GitHub section ──
			"github": {
				Type:     "object",
				XSection: "GitHub",
				Properties: map[string]*SchemaProperty{
					"gh_user": {
						Type:        "string",
						Title:       "gh CLI User",
						Description: "Named gh CLI account to use for PR lookups (see `gh auth status`). Per-project override goes in .loop/config.json. Empty uses gh's currently-active account.",
					},
					"mount_gh_config": {
						Type:        "boolean",
						Title:       "Mount gh Config",
						Description: "Mount the host's ~/.config/gh into agent containers, so gh there uses the host's accounts. Turning it on adds the mount to Workspace › Mounts, turning it off removes it. Tokens kept only in the macOS keychain don't come along. A project override needs the project's config trusted.",
						Default:     false,
						XMount:      GHConfigMount,
					},
				},
			},

			// ── GitLab section ──
			"gitlab": {
				Type:     "object",
				XSection: "GitLab",
				Properties: map[string]*SchemaProperty{
					"glab_config_dir": {
						Type:        "string",
						Title:       "glab Config Dir",
						Description: "glab config directory with the account to use for MR lookups (passed as GLAB_CONFIG_DIR; log in there with `GLAB_CONFIG_DIR=<dir> glab auth login`). glab keeps one account per host, so a second account needs its own dir. Per-project override goes in .loop/config.json and needs the project's config trusted. Empty uses glab's default config.",
					},
					"mount_glab_config": {
						Type:         "boolean",
						Title:        "Mount glab Config",
						Description:  "Mount the host's glab config directory (the glab config dir above, or glab's default: ~/Library/Application Support/glab-cli on macOS, ~/.config/glab-cli elsewhere) into agent containers at ~/.config/glab-cli. Turning it on adds the mount to Workspace › Mounts, turning it off removes it. Tokens kept only in the macOS keychain don't come along. A project override needs the project's config trusted.",
						Default:      false,
						XMount:       GlabConfigMount(goos, ""),
						XMountSource: "gitlab.glab_config_dir",
					},
				},
			},

			// ── Plugins section ──
			"plugins": {
				Type:     "object",
				XSection: "Plugins",
				Properties: map[string]*SchemaProperty{
					"enabled": {
						Type:        "boolean",
						Title:       "Enabled",
						Description: "Let the daemon install and run plugins.",
						Default:     false,
						XGlobalOnly: true,
					},
					"gate_binary": {
						Type:        "string",
						Title:       "Gate Binary",
						XGlobalOnly: true,
						Description: "A linux build of loop (make build-linux) that plugin containers run agentgate from. Empty downloads the release matching the daemon's version; a dev build needs this set.",
					},
					"daily_runs": {
						Type:        "integer",
						Title:       "Daily Agent Runs",
						Description: "How many agent runs each plugin may start in 24 hours; past it, its run requests are refused.",
						Default:     DefaultPluginDailyRuns,
						XGlobalOnly: true,
					},
				},
			},

			// ── Permissions section (nested object) ──
			"permissions": {
				Type:     "object",
				XSection: "Permissions",
				Properties: map[string]*SchemaProperty{
					"owners": {
						Type:  "object",
						Title: "Owners",
						Properties: map[string]*SchemaProperty{
							"users": {Type: "array", Title: "Users", Items: &SchemaProperty{Type: "string"}},
							"roles": {Type: "array", Title: "Roles", Items: &SchemaProperty{Type: "string"}},
						},
					},
					"members": {
						Type:  "object",
						Title: "Members",
						Properties: map[string]*SchemaProperty{
							"users": {Type: "array", Title: "Users", Items: &SchemaProperty{Type: "string"}},
							"roles": {Type: "array", Title: "Roles", Items: &SchemaProperty{Type: "string"}},
						},
					},
				},
			},

			// ── Gates section (nested object) ──
			// Two enforcement layers — the seccomp-based agentgate and the
			// Docker HTTP proxy — share rate limits, audit config, and a
			// per-container approval Manager. Decision values across all
			// rules: "allow" (silent), "deny" (silent block), "approve"
			// (prompt user).
			"gates": {
				Type:     "object",
				XSection: "Gates",
				Properties: map[string]*SchemaProperty{
					"rate_limits": {
						Type:  "object",
						Title: "Rate Limits",
						Properties: map[string]*SchemaProperty{
							"pending":    {Type: "integer", Title: "Pending", Description: "Maximum approvals queued at once per container"},
							"per_minute": {Type: "integer", Title: "Per Minute", Description: "Approvals allowed per minute per container"},
							"total":      {Type: "integer", Title: "Total", Description: "Lifetime approval cap per container"},
						},
					},
					"audit": {
						Type:  "object",
						Title: "Audit",
						Properties: map[string]*SchemaProperty{
							"retention_days": {Type: "integer", Title: "Retention Days", Description: "Days to keep gate decision logs"},
							"verbose":        {Type: "boolean", Title: "Verbose", Description: "Log every decision (including silent allows and cache hits)"},
						},
					},
					"agentgate": {
						Type:  "object",
						Title: "Agentgate (seccomp)",
						Properties: map[string]*SchemaProperty{
							"enabled":          {Type: "boolean", Title: "Enabled"},
							"default_decision": {Type: "string", Title: "Default Decision", Enum: []any{"allow", "deny", "approve"}},
							"path_rules": {
								Type:        "array",
								Title:       "Path Rules",
								Description: "Match unix-socket connect targets by absolute path",
								Items: &SchemaProperty{
									Type: "object",
									Properties: map[string]*SchemaProperty{
										"pattern":  {Type: "string", Title: "Pattern"},
										"decision": {Type: "string", Title: "Decision", Enum: []any{"allow", "deny", "approve"}},
										"message":  {Type: "string", Title: "Message"},
									},
								},
							},
							"command_rules": {
								Type:        "array",
								Title:       "Command Rules",
								Description: "Match exec calls by basename and argv pattern",
								Items: &SchemaProperty{
									Type: "object",
									Properties: map[string]*SchemaProperty{
										"commands":      {Type: "array", Title: "Commands", Items: &SchemaProperty{Type: "string"}},
										"args_patterns": {Type: "array", Title: "Args Patterns", Items: &SchemaProperty{Type: "string"}},
										"decision":      {Type: "string", Title: "Decision", Enum: []any{"allow", "deny", "approve"}},
										"message":       {Type: "string", Title: "Message"},
									},
								},
							},
							"file_rules": {
								Type:        "array",
								Title:       "File Rules",
								Description: "Match openat/renameat/unlinkat by resolved path and operation",
								Items: &SchemaProperty{
									Type: "object",
									Properties: map[string]*SchemaProperty{
										"paths":      {Type: "array", Title: "Paths", Items: &SchemaProperty{Type: "string"}},
										"operations": {Type: "array", Title: "Operations", Items: &SchemaProperty{Type: "string"}},
										"decision":   {Type: "string", Title: "Decision", Enum: []any{"allow", "deny", "approve"}},
										"message":    {Type: "string", Title: "Message"},
									},
								},
							},
						},
					},
					"docker_proxy": {
						Type:  "object",
						Title: "Docker Proxy",
						Properties: map[string]*SchemaProperty{
							"enabled":          {Type: "boolean", Title: "Enabled"},
							"default_decision": {Type: "string", Title: "Default Decision", Enum: []any{"allow", "deny", "approve"}},
							"http_rules": {
								Type:        "array",
								Title:       "HTTP Rules",
								Description: "Match Docker HTTP requests by method and path regex",
								Items: &SchemaProperty{
									Type: "object",
									Properties: map[string]*SchemaProperty{
										"methods":  {Type: "array", Title: "Methods", Items: &SchemaProperty{Type: "string"}},
										"paths":    {Type: "array", Title: "Paths", Items: &SchemaProperty{Type: "string"}},
										"decision": {Type: "string", Title: "Decision", Enum: []any{"allow", "deny", "approve"}},
										"message":  {Type: "string", Title: "Message"},
									},
								},
							},
							"body_rules": {
								Type:        "array",
								Title:       "Body Rules",
								Description: "Inspect JSON bodies of Docker requests for container-escape shapes",
								Items: &SchemaProperty{
									Type: "object",
									Properties: map[string]*SchemaProperty{
										"applies_to":     {Type: "string", Title: "Applies To", Description: "Method + path regex (e.g. \"POST ^/containers/create$\")"},
										"content_types":  {Type: "array", Title: "Content Types", Items: &SchemaProperty{Type: "string"}},
										"max_body_bytes": {Type: "integer", Title: "Max Body Bytes"},
										"json_checks": {
											Type:  "array",
											Title: "JSON Checks",
											Items: &SchemaProperty{
												Type: "object",
												Properties: map[string]*SchemaProperty{
													"path":             {Type: "string", Title: "Path", Description: "JSON path (e.g. \"HostConfig.Binds[*]\")"},
													"op":               {Type: "string", Title: "Op", Enum: []any{"source_path_in", "source_path_not_in", "path_in", "equals", "contains_any", "starts_with_any", "not_in", "capability_not_in", "present", "empty_array"}},
													"values":           {Type: "array", Title: "Values", Items: &SchemaProperty{Type: "string"}},
													"except":           {Type: "array", Title: "Except", Description: "source_path_in only: path regexes whose resolved sources don't fire the check", Items: &SchemaProperty{Type: "string"}},
													"read_only_values": {Type: "array", Title: "Read-only values", Description: "source_path_not_in only: path regexes that count as inside for read-only binds", Items: &SchemaProperty{Type: "string"}},
												},
											},
										},
										"decision": {Type: "string", Title: "Decision", Enum: []any{"allow", "deny", "approve"}},
										"message":  {Type: "string", Title: "Message"},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

// prEventSchema is the schema of one PR event: its switch and its text,
// which shows the event's built-in prompt while empty.
// prCommentsSchema is the comments event's schema: an event's, with the
// reviewers whose comments are sent besides those of people with write
// access.
func prCommentsSchema() *SchemaProperty {
	s := prEventSchema(PREventComments, "Review comments",
		"Send the agent new review comments from people with write access to the repo, and from Authors. Off by default.", false, 3)
	s.Properties["authors"] = &SchemaProperty{
		Type:  "array",
		Title: "Authors",
		Description: "Usernames whose review comments are sent too, though they can't push to the repo. A GitHub bot is its login with [bot] appended. " +
			"Copilot's review by default; an empty list sends only those with write access.",
		Items:   &SchemaProperty{Type: "string"},
		Default: []string{DefaultPRCommentAuthor},
		XOrder:  4,
	}
	return s
}

func prEventSchema(event, title, description string, on bool, order int) *SchemaProperty {
	return &SchemaProperty{
		Type:   "object",
		Title:  title,
		XOrder: order,
		Properties: map[string]*SchemaProperty{
			"enabled": {Type: "boolean", Title: "Enabled", Description: description, Default: on, XOrder: 1},
			"prompt": {
				Type:        "string",
				Title:       "Prompt",
				Description: "The prompt the agent gets, a Go template (see docs/pr.md#your-own-prompts). Empty: the built-in one, shown in the field.",
				XWidget:     "textarea",
				XBuiltin:    PREventBuiltinPrompt(event),
				XFileField:  "prompt_path",
				XFileDir:    "pr-events",
				XOrder:      2,
			},
			"prompt_path": {
				Type:        "string",
				Title:       "Prompt Path",
				Description: "A file under ~/.loop/pr-events/ holding the prompt, in place of Prompt.",
				XProjectDescription: "A file under the project's .loop/pr-events/ holding the prompt, in place of Prompt; " +
					"when it isn't there, ~/.loop/pr-events/ (see docs/pr.md#your-own-prompts).",
				XOrder: 3,
			},
		},
	}
}
