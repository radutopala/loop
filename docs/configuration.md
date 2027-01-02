---
title: Configuration Reference
---
Loop is configured via HJSON files (JSON with comments and trailing commas). This document covers all configuration fields, their defaults, and the merge rules for project-level overrides.

Config files can be edited directly on disk, or through the HTTP API (`GET/PUT /api/config` for global, `GET/PUT /api/config/project` for per-project). The desktop app Settings panel uses the API to provide a schema-driven form editor and a raw JSON editor. See [API Reference: Configuration](api.md#configuration) for endpoint details.

See also: [Docker Container Lifecycle](containers.md), [Task Scheduling](scheduling.md).

---

## Global Config

**Location:** `~/.loop/config.json`

This is the primary configuration file, loaded at startup. All paths below are relative to the `~/.loop/` directory (referred to as `loopDir`).

### All Fields

#### Platforms & Credentials

| Field | Type | Default | Description |
|---|---|---|---|
| `platforms` | `string[]` | **(required)** | One or more of `"discord"`, `"slack"`, `"local"`. Multiple platforms can run simultaneously. |
| `discord_token` | `string` | `""` | Discord bot token. Required when `"discord"` is in `platforms`. |
| `discord_app_id` | `string` | `""` | Discord application ID. Required when `"discord"` is in `platforms`. |
| `discord_guild_id` | `string` | `""` | Discord guild (server) ID. Enables auto-creation of Discord channels via `loop mcp --dir`. |
| `slack_bot_token` | `string` | `""` | Slack bot token (`xoxb-...`). Required when `"slack"` is in `platforms`. |
| `slack_app_token` | `string` | `""` | Slack app-level token (`xapp-...`). Required when `"slack"` is in `platforms`. |

The `"local"` platform requires no external credentials -- it runs with the Electron desktop app as the UI.

#### Authentication

Exactly one of these should be set. OAuth takes precedence if both are provided.

| Field | Type | Default | Description |
|---|---|---|---|
| `claude_code_oauth_token` | `string` | `""` | OAuth token from `claude setup-token`. Uses your Claude subscription. |
| `anthropic_api_key` | `string` | `""` | Anthropic API key. Uses pay-per-token API pricing. |
| `anthropic_base_url` | `string` | `""` | Send Claude's API calls to a gateway or proxy instead of Anthropic's API; passed to agents as `ANTHROPIC_BASE_URL`. A `localhost` or `127.0.0.1` URL is rewritten to `host.docker.internal`, so a gateway running on the host is reachable from the container. Settings → Authentication → API Base URL. |

#### Claude & Agent

| Field | Type | Default | Description |
|---|---|---|---|
| `claude_bin_path` | `string` | `"claude"` | Path to the Claude CLI binary inside containers. |
| `claude_model` | `string` | `"claude-sonnet-5-5"` | Claude model to use. Options: `"claude-opus-5-6"`, `"claude-opus-5-5"`, `"claude-opus-5"`, `"claude-sonnet-5-6"`, `"claude-sonnet-5-5"`, `"claude-sonnet-5"`, `"claude-fable-5-2"`, `"claude-fable-5-1"`, `"claude-fable-5"`, `"claude-opus-4-8"`, `"claude-haiku-5-5"`. Append `[1m]` (e.g. `"claude-opus-5-5[1m]"`) for the 1M-token context window; Loop then sets `CLAUDE_CODE_DISABLE_1M_CONTEXT=0` for the run so a host `~/.claude/settings.json` that disables it can't cap it at 200k. |
| `claude_effort` | `string` | `""` | Reasoning-effort level passed to the Claude CLI as `--effort`. Empty leaves it unset (model default). Options: `"low"`, `"medium"`, `"high"`, `"xhigh"`, `"max"`. |
| `claude_prompt_suggestions` | `bool` | `true` | After each chat turn, run the Claude CLI with `--prompt-suggestions` and offer its predicted next prompt in the chat composer, where Tab accepts it — see [Chat: Prompt suggestions](chat.md#prompt-suggestions). Each suggestion is one small extra request, and the run ends when it arrives. Only app chats and their scheduled task runs ask for one: reviews, learn and explain runs, and Discord or Slack channels don't. |

Both `claude_model` and `claude_effort` can additionally be **overridden per channel/thread/worktree on demand** from the chat composer's model pill (persisted on the channel row, applied from the next run) — see [Chat: Model / Effort Override](chat.md#model--effort-override). The per-channel override beats the merged config value. Subagents a run spawns use the same model unless the Agent call or the agent definition names another: Loop passes `CLAUDE_CODE_SUBAGENT_MODEL=inherit` through `--settings`, so a value in `~/.claude/settings.json` (which agent containers mount) does not apply.
| `claude_batch_disallowed_tools` | `[]string` | `["ScheduleWakeup", "CronCreate", "CronDelete", "CronList", "Monitor", "ReportFindings"]` | Claude Code tool names passed to `--disallowedTools` for **batch** (`--print`) agent runs only — the interactive terminal is unaffected. The defaults rely on a persistent harness that one-shot containers lack: `ScheduleWakeup`/`Cron*` schedule re-invocations that never fire, so they silently park work that never resumes; `Monitor` keeps the run, and so the channel, busy for as long as the watch lasts — Loop's own [`monitor`](mcpserver.md#communication) MCP tool waits outside the run instead. A [live session](chat.md#live-sessions) drops `Monitor` from the list, since its process outlives the turn, and so does a scheduled task run, which keeps its channel busy until the watch ends. `ReportFindings` reports code-review findings into a harness UI channel batch runs don't render. Review runs are the exception: they drop `ReportFindings` from this list, because the built-in `/code-review` command only runs inline (rather than forking a silent subagent) when it can call that tool, and the daemon reads the findings off the stream. Override to tune the list (e.g. to re-enable a tool). |
| `claude_retry` | `object` | see below | Automatic recovery from Claude API limits on batch agent runs. Keys: `max_attempts` (`5`) extra attempts after the first failure (`0` disables), `backoff_base_sec` (`5`) first-retry delay that doubles each attempt, `backoff_max_sec` (`120`) per-attempt delay ceiling — these govern in-process exponential backoff for **transient** errors (rate limiting, overload, 5xx). `session_limit_auto_continue` (`true`) handles a **session limit** error (`You've hit your session limit · resets <time>`) by scheduling a one-shot retry at the announced reset time that resumes the session with `continue`; it is persisted via the scheduler so it survives daemon restarts. Terminal errors (usage/quota exhaustion, auth, billing) are never retried. |
| `keep_mcp_configs` | `bool` | `false` | When true, preserves MCP config JSON files after container runs. Useful for debugging MCP server configuration. |

#### Storage & Logging

| Field | Type | Default | Description |
|---|---|---|---|
| `db_path` | `string` | `"~/.loop/loop.db"` | SQLite database path. |
| `log_file` | `string` | `"~/.loop/loop.log"` | Log file path. |
| `log_level` | `string` | `"info"` | Log level (`debug`, `info`, `warn`, `error`). |
| `log_format` | `string` | `"text"` | Log format (`text` or `json`). |

#### Container Settings

| Field | Type | Default | Description |
|---|---|---|---|
| `container_image` | `string` | `"loop-agent:latest"` | Docker image for agent containers. |
| `container_timeout_sec` | `int` | `3600` | Maximum execution time per container run (seconds). |
| `container_memory_mb` | `int` | `2048` | Memory limit per container (MB); `0` for no cap. Builds and test runs under the agent are what reach it. |
| `container_cpus` | `float` | `1.0` | CPU limit per container (fractional cores). |
| `container_keep_alive_sec` | `int` | `300` | Seconds to keep a finished container before removal (for `docker logs` debugging). |
| `shell_idle_sec` | `int` | `1800` | Close a Docker Shell pane's shell after this many seconds off screen with no input, no output and nothing running in it; the pane starts a new one, with the same text and folder, when it's [back on screen](terminal.md#idle-docker-shells). `0` keeps it. |
| `live_sessions` | `bool` | `true` | Run plain chat turns in a [live session](chat.md#live-sessions): one long-lived Claude process per channel that reads each turn on its input, so background tasks and the `Monitor` tool outlive a turn. `false` runs every turn in a container of its own, as a one-shot `--print` run. Learn, Explain, reviews, plugin and read-only runs, workflow steps and scheduled tasks are always one-shot. |
| `live_session_platforms` | `[]string` | `[]` | Platforms whose channels get live sessions (`"local"`, `"discord"`, `"slack"`). Empty means all. |
| `live_session_idle_sec` | `int` | `600` | Stop a live session after this many seconds without a turn or background task; the next message starts it again on the same session. `0` never stops it. |

#### Shell History

A channel's terminal shells, with its threads' and worktree threads', share one history in Loop's database, its Docker and its Host shells together. See [Shell History](terminal.md#shell-history). Global only, grouped under `"shell_history"`:

| Field | Type | Default | Description |
|---|---|---|---|
| `shell_history.docker` | `bool` | `true` | Docker shells share their channel's history. `false` leaves each its own, gone with its container. |
| `shell_history.host` | `bool` | `true` | Host shells share their channel's history. `false` leaves them your own history file, such as `~/.zsh_history`. |
| `shell_history.shared` | `bool` | `true` | Docker and Host shells share one history: ↑ in one finds a command run in the other. `false` keeps each kind's apart. Only shells whose kind is on share. |
| `shell_history.size` | `int` | `10000` | Commands a channel's Docker and Host shells each keep. `0` turns both off. |

#### Browser Automation

Browser settings are grouped under `"browser"`:

| Field | Type | Default | Description |
|---|---|---|---|
| `browser.enabled` | `bool` | `true` | Enable Chrome browser automation. When disabled, no Chrome container is started and the `loop-browser` MCP server is not registered. The global value decides what the daemon builds at startup (providers, idle monitor, sidecar image); a project may set `false` to keep a browser from starting for its own channels, but cannot set `true` to get one back when the global value is `false`. |
| `browser.chrome_image` | `string` | `"loop-chrome:latest"` | Docker image for Chrome sidecar containers. |
| `browser.host_cdp_port` | `int` | `9222` | CDP port for Host mode. Requires `chrome://inspect/#remote-debugging` enabled in Chrome. Resolved per channel, but a port discovered from a Chrome already running for that channel wins over the configured one. |
| `browser.persist_profile` | `bool` | `true` | Keep the agent's cookies and logins across browser restarts, in a per-channel Docker volume. Docker mode only. |
| `browser.devtools` | `bool` | `false` | Give the agent tools that read cookies (HttpOnly included), request and response headers and site storage, record a NetLog and send raw CDP commands. Docker mode only. See [DevTools tools](browser.md#devtools-tools). |
| `browser.memory_mb` | `int` | `2048` | Memory cap per Chrome sidecar (MB); `0` for no cap. Docker fixes the limit at container creation, so a change applies to the next sidecar, not a running one — delete the channel's container to pick up a new value. Docker mode only. |
| `browser.cpus` | `float` | `1.0` | CPU cap per Chrome sidecar, in cores; `0` for no cap. Rendering is bursty, so a starved sidecar shows up as a pane that stutters under input. Fixed at container creation, like `memory_mb`. Docker mode only. |
| `browser.extensions` | `[]string` | `[]` | Host directories holding unpacked Chrome extensions, loaded into every sidecar. Empty runs Chrome with `--disable-extensions`. Docker mode only. See [Browser](browser.md#extensions). |
| `browser.cookie_import.source` | `string` | `""` | Browser profile to import cookies from, e.g. `"chrome:Default"`. See [Browser](browser.md#importing-cookies-from-your-own-browser). |
| `browser.cookie_import.domains` | `[]string` | `[]` | Cookie scopes to bring over, matched exactly against the scope shown in the picker. |
| `browser.cookie_import.auto` | `bool` | `false` | Re-import `source` + `domains` into every newly started sidecar. Off by default: importing unattended is an explicit opt-in. |

#### Networking & Scheduling

| Field | Type | Default | Description |
|---|---|---|---|
| `api_addr` | `string` | `":8222"` | HTTP API listen address. |
| `poll_interval_sec` | `int` | `30` | How often the scheduler checks for due tasks (seconds). |

#### GitHub

| Field | Type | Default | Description |
|---|---|---|---|
| `github.gh_user` | `string` | `""` | Named `gh` CLI account to use for PR lookups (see `gh auth status`). Empty falls back to whichever account `gh` currently has active. Used by `GET /api/channels/{id}/pr` and the Git panel's PR chip. |
| `github.mount_gh_config` | `bool` | `false` | Mounts the host's `~/.config/gh` into agent containers at the same path, so `gh` there uses your accounts. In Settings, turning it on adds `~/.config/gh:~/.config/gh` to `mounts` (unless a mount at that path, or inside it, is already there) and turning it off removes the mounts there. Tokens `gh` keeps in the OS keychain don't come along; only those in its `hosts.yml` do. A project override needs trust. |

#### GitLab

| Field | Type | Default | Description |
|---|---|---|---|
| `gitlab.glab_config_dir` | `string` | `""` | `glab` config dir for MR lookups, passed as `GLAB_CONFIG_DIR`. Each dir holds one account per host, so a second dir picks another account. Empty uses `glab`'s default. A project override needs trust. |
| `gitlab.mount_glab_config` | `bool` | `false` | Mounts the host's `glab` config dir (`gitlab.glab_config_dir`, else `~/Library/Application Support/glab-cli` on macOS and `~/.config/glab-cli` on Linux) into agent containers at `~/.config/glab-cli`. In Settings, turning it on adds that mount to `mounts` (unless a mount at `~/.config/glab-cli`, or inside it such as a `config.yml` file mount, is already there), turning it off removes the mounts there, and changing `glab_config_dir` while it is on updates the entry. A project override needs trust. |

A row's branch shows its GitLab merge request instead of a GitHub PR when the repo's `origin` points at a GitLab host: one whose name contains `gitlab`, or one listed in the `glab` config's `hosts`. That needs `glab` on the daemon's `PATH`.

#### Plugins

| Field | Type | Default | Description |
|---|---|---|---|
| `plugins.enabled` | `bool` | `false` | Lets the daemon install and run plugins (`loop plugin`). Global only: a project config can't turn it on. |
| `plugins.gate_binary` | `string` | `""` | A linux build of loop (`make build-linux`) that plugin containers run agentgate from. Empty downloads the release matching the daemon's version; a dev build needs this set. |
| `plugins.daily_runs` | `integer` | `50` | How many agent runs each plugin may start in 24 hours; past it, its run requests are refused (`429`). Global only. |
| `plugins.<id>.enabled` | `bool` | `false` | Runs the installed plugin `<id>` in a project. Set globally for every project; a project config overrides it once trusted. See [Plugins](plugins.md#enabling-a-plugin). |
| `plugins.<id>.schedules.<action>` | `object` | — | Asks for a scheduled task of the plugin's action in each channel: `enabled` (default `true`), `type` (`cron` or `interval`) and `schedule`, both defaulting to the action's `default_schedule`. A project's entry replaces the global one once trusted. See [Plugins](plugins.md#scheduled-actions). |

#### Mounts

```jsonc
"mounts": [
  "~/.claude:~/.claude",
  "~/.gitconfig:~/.gitconfig:ro",
  "~/.ssh:~/.ssh:ro",
  "/var/run/docker.sock:/var/run/docker.sock",
  "loop-npmcache:~/.npm",  // Docker named volume
  "loop-gocache:/go"        // Docker named volume
]
```

Format: `host_path:container_path[:mode]`

- `~` is expanded to the host user's home directory on both sides.
- Named volumes (no `/`, `~`, or `.` prefix) are passed to Docker directly.
- Non-existent host paths are silently skipped.
- See [Containers: Mount Processing](containers.md#mount-processing) for full details.

#### Copy Files

```jsonc
"copy_files": ["~/.claude.json"]
```

| Field | Type | Default | Description |
|---|---|---|---|
| `copy_files` | `string[]` | `[]` | Extra files copied into each container (not mounted); each gets its own copy. `~/.claude.json` is always copied automatically (flag-merged) regardless of this list — see [Containers — File Copying](containers.md#file-copying). |

See [Containers: File Copying](containers.md#file-copying).

#### Proxy

```jsonc
"proxies": {
  "http_proxy": "http://127.0.0.1:3128",
  "https_proxy": "http://127.0.0.1:3128",
  "no_proxy": ["my-service", "my-cache", "*.internal"]
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `proxies.http_proxy` | `string` | `""` | Proxy for `http://` traffic in containers, image builds and the daemon's own connections. Empty inherits the daemon's own `HTTP_PROXY`/`http_proxy`. |
| `proxies.https_proxy` | `string` | `""` | Proxy for `https://` traffic in containers, image builds and the daemon's own connections. Empty inherits the daemon's own `HTTPS_PROXY`/`https_proxy`. |
| `proxies.no_proxy` | `string[]` | `[]` | Entries added to the container's `NO_PROXY` (both letter cases) and to the `proxies.noProxy` Loop writes for the Docker CLI. Hostnames, suffixes or CIDRs. |

Set per variable and resolved per container: config wins where it is set, the daemon's environment fills the rest. Localhost addresses are rewritten to `host.docker.internal` on the way in, so the value here is the one you would use on the host.

The daemon's own connections to Discord, Slack and other services, and the `gh` and `git fetch` calls it makes for pull request lookups and reviews, resolve the same settings per connection, so the proxy can be switched on or off in config with no restart. `daemon:start` does not copy the shell's proxy variables into the service, so config is the place to set it. See [Daemon — Proxy](daemon.md#proxy).

Prefer `proxies.http_proxy`/`https_proxy` over exporting the variables for the daemon. The daemon's environment is fixed at `loop serve` start and a container's is fixed at create, so a daemon started before the proxy was exported creates proxy-less containers until it restarts — and the containers it already created stay broken. Config is re-read per run. See [Containers — Proxy Forwarding](containers.md#prefer-config-over-the-daemon-environment).

`no_proxy` is additive rather than a replacement: Loop's own required bypasses and the daemon's own `NO_PROXY` are kept, and these entries are appended. It is only consulted when a proxy is configured. Name every container the agent reaches by hostname — `NO_PROXY` is matched against the hostname before DNS resolves it, so the default `172.16.0.0/12` entry covers a container dialled by IP but never one dialled as `http://my-service:8080`. See [Containers — Proxy Forwarding](containers.md#the-cidr-does-not-cover-sibling-containers-reached-by-name).

`no_proxy_hosts`, the key v2026.9.16 and v2026.9.17 shipped, is renamed to `no_proxy` by a filesystem migration on the first daemon start after the upgrade — in the global config and in the `.loop/config.json` of every project Loop has a channel for. The rename happens on the parsed document, so entries, ordering and comments survive it; a config carrying both keys has the old entries appended to the new list.

The three keys used to sit at the top level of the config. A later filesystem migration moves top-level `http_proxy`, `https_proxy` and `no_proxy` into the `proxies` block, in the same configs and keeping their comments. Where a `proxies` block already exists, its values win, keys it lacks are added, and the two `no_proxy` lists are joined.

#### Custom Environment Variables

```jsonc
"envs": {
  "BASH_ENV": "~/.bashrc",
  "ENABLE_LSP_TOOL": false
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `envs` | `map[string]any` | `null` | Extra environment variables passed to all containers. Values can be any JSON type; non-strings are stringified. `~` in values is expanded. |

#### MCP Servers

```jsonc
"mcp": {
  "servers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": {
        "GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_your_token"
      }
    }
  }
}
```

Each server entry has:

| Field | Type | Description |
|---|---|---|
| `command` | `string` | Executable to run the MCP server. |
| `args` | `string[]` | Command-line arguments. |
| `env` | `map[string]string` | Environment variables for the server process. |

A built-in `"loop"` server is always added unless the user defines one with the same name. See [Containers: MCP Config Generation](containers.md#mcp-config-generation).

#### Task Templates

```jsonc
"task_templates": [
  {
    "name": "daily-summary",
    "description": "Generate a daily summary",
    "schedule": "0 17 * * *",
    "type": "cron",
    "prompt": "Summarize today's activity",
    "auto_delete_sec": 60
  },
  {
    "name": "heartbeat",
    "description": "Periodic health check",
    "schedule": "30m",
    "type": "interval",
    "prompt_path": "heartbeat.md"
  }
]
```

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Unique template identifier. |
| `description` | `string` | Human-readable description shown in template listings. |
| `schedule` | `string` | Cron expression, Go duration, or RFC3339 timestamp (depends on `type`). |
| `type` | `string` | One of `"cron"`, `"interval"`, `"once"`, `"manual"` (manual tasks have no schedule and only run on demand). |
| `prompt` | `string` | Inline prompt text. Mutually exclusive with `prompt_path`. |
| `prompt_path` | `string` | Path to a prompt file, resolved as `~/.loop/templates/{prompt_path}`. Mutually exclusive with `prompt`. |
| `origin_branch` | `string` | Base branch for worktree tasks. If omitted, auto-detected from the parent repo on first run. |
| `update_before_run` | `bool` | When `true`, prepends git fetch/rebase instructions to the prompt before each run. Default: `false`. |
| `auto_delete_sec` | `int` | Seconds after execution to auto-delete the task's thread. `0` disables. |

See [Task Scheduling](scheduling.md) for full details.

#### Prompt Shortcuts

```jsonc
"prompt_shortcuts": [
  {
    "name": "coverage",
    "description": "Run coverage check",
    "prompt": "Run make coverage-check and report results"
  },
  {
    "name": "review",
    "description": "Review uncommitted and branch changes",
    "prompt_path": "review-code.md"
  }
]
```

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Unique shortcut identifier. Shown in the `#` picker in chat. |
| `description` | `string` | Human-readable description shown below the name. |
| `prompt` | `string` | Inline prompt text. Mutually exclusive with `prompt_path`. |
| `prompt_path` | `string` | Path to a prompt file, resolved as `~/.loop/shortcuts/{prompt_path}` (global) or `.loop/shortcuts/{prompt_path}` (project). Mutually exclusive with `prompt`. |

Shortcuts appear in the chat input when the user types `#`. Selecting a shortcut sends its resolved prompt as a message, below a `#<name>` line that also names the file a `prompt_path` prompt came from: `#review (<file>)`. The API endpoint `GET /api/shortcuts` returns all shortcuts with resolved prompts; pass `?channel_id=<id>` to merge project-level shortcuts. Agents can manage shortcuts via the `prompt_shortcut` MCP tool or the `POST /api/shortcuts` endpoint — add, update, or delete shortcuts in either global or project scope.

#### Bash Shortcuts

```jsonc
"bash_shortcuts": [
  {
    "name": "make lint",
    "description": "Run the linter",
    "command": "make lint"
  },
  {
    "name": "tests",
    "description": "Run unit tests",
    "command_path": "run-tests.sh"
  }
]
```

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Unique shortcut identifier. Shown in the `$` picker on terminal panes. |
| `description` | `string` | Human-readable description shown below the name. |
| `command` | `string` | Inline shell command. Mutually exclusive with `command_path`. |
| `command_path` | `string` | Path to a script file, resolved as `~/.loop/bash-shortcuts/{command_path}` (global) or `.loop/bash-shortcuts/{command_path}` (project). The file contents become the command body. Mutually exclusive with `command`. |

Shortcuts appear in the terminal footer `$` picker. They mount on **Docker Shell** and **Host Shell** panes (raw bash, sent with a trailing newline) and on **Chat Terminal** panes (Claude TUI, sent as a bracketed paste + `\r` so multi-line scripts arrive as a single paste buffer). The `#` prompt picker and the `$` bash picker are mutually exclusive on a given pane — Chat Terminal panes show `#`, raw-shell panes show `$`. The API endpoint `GET /api/bash-shortcuts` returns shortcuts with resolved command text; pass `?channel_id=<id>` to merge project-level shortcuts. Agents can manage them via the `bash_shortcut` MCP tool or the `POST /api/bash-shortcuts` endpoint.

#### Chat Components

```jsonc
"chat_components": [
  {
    "name": "reaction",
    "description": "A chemical reaction, balanced step by step",
    "path": "reaction"
  }
]
```

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Template name the agent passes to the `chat_component` tool. Lowercase letters, digits, `-` and `_`. |
| `description` | `string` | What the template is for, shown to the agent. |
| `path` | `string` | Folder of the template's files, under `.loop/components/` (project) or `~/.loop/components/` (global). Defaults to `name`. |

A template is up to three files, each optional: `shell.html`, the markup the agent's HTML goes into at its `{{content}}` slot; `style.css`; and `guide.md`, which tells the agent which classes and markup to use. A file is read from the project's `.loop/components/<path>/` first, then `~/.loop/components/<path>/`, then from the built-in template of the same name. `math` (a squared math notebook page), `canvas` and `react` are built in; an entry with one of those names replaces it, keeping whichever built-in files it doesn't supply. See [Components](chat.md#components). The API endpoint `GET /api/components` lists the templates; pass `?channel_id=<id>` to merge project-level ones.

#### Review

Enables and configures the Review panel (see [review.md](review.md)).

```jsonc
"review": {
  "enabled": true,
  "prompt_path": "review.md"
}
```

| Field | Type | Description |
|---|---|---|
| `enabled` | `bool` | Gates the Review panel. `false` (the default) hides the panel in the FE picker and makes the backend reject `/review/*` requests with `403`. Layered per-global/per-project/per-worktree like `github.gh_user`. |
| `prompt` | `string` | Inline prompt text. Mutually exclusive with `prompt_path`. |
| `prompt_path` | `string` | Path to a prompt file, resolved as `~/.loop/review/{prompt_path}`. Mutually exclusive with `prompt`. |
| `verify` | `bool` | Run the [verification step](review.md#lifecycle) once a review is over: the dedup pass, then a read-only agent that records a verdict on each agent comment and posts a summary to the channel. `true` by default. `loop review:run --no-verify` skips it for one run. |
| `verify_prompt` | `string` | Replaces the verification agent's built-in instructions. Loop still appends the PR, the reviewed commit, the checkout and the dedup pass's outcome. |
| `max_iterations` | `int` | Passes a review runs, 1–10 (default `3`). The Review panel's input starts at it, and `run_review` and `POST /api/channels/{id}/review/start` use it when given no `max_iterations`. |
| `update_base` | `bool` | Before each pass a review fast-forwards the local base branch to `origin`'s when no worktree has it checked out (see [Load](review.md#lifecycle)). It also fast-forwards it where it is checked out, when that worktree is clean, which moves that checkout's files as a pull would; `false` leaves a checked-out base alone. `true` by default. |

Both prompt fields empty (the default) uses the daemon's built-in default prompt: the `/code-review` slash command with the run's effort as its level (e.g. `/code-review high`; bare when no effort is set), with the output contract (report actionable findings via the built-in `ReportFindings` tool, each carrying a file and a 1-based line) carried in the system prompt. A configured non-slash prompt gets no system prompt, so it must carry its own contract — see [review.md](review.md#required-output-format).

#### PR watching

How Loop watches a thread's PR/MR, which events on it send the agent a prompt, and whether Loop updates a branch behind its base (see [pr.md](pr.md)).

```jsonc
"pr": {
  "events": {
    "checks_failed": {"enabled": true},
    "conflict": {"enabled": false},
    "comments": {"enabled": false, "prompt_path": "comments.md", "authors": ["copilot-pull-request-reviewer[bot]"]},
    "behind": {"enabled": false}
  },
  "max_attempts": 3,
  "merge_method": "squash",
  "poll_sec": 30,
  "idle_poll_sec": 300
}
```

| Field | Type | Description |
|---|---|---|
| `events.checks_failed` | `object` | Failed checks on a commit the thread's agent made go to that agent to fix. `enabled` is `true` by default; with it off, a failure lights the thread's `ci` pill instead. |
| `events.conflict` | `object` | A merge conflict with the base on the agent's commit goes to the agent, once per head. Off by default, which lights the `cnf` pill instead. |
| `events.comments` | `object` | New review comments from people who can push, and from `authors`, go to the agent, once a review is done. Off by default. |
| `events.comments.authors` | `string[]` | Reviewers whose comments are sent though they can't push; a GitHub bot is its login with `[bot]` appended. `["copilot-pull-request-reviewer[bot]"]` by default; `[]` sends only those who can push. |
| `events.behind` | `object` | Loop updates the agent's commit with the base when the base requires the PR/MR up to date, as the forge's update button does, once per head; the agent gets no prompt. Only `enabled`, off by default. |
| `events.*.prompt` / `events.*.prompt_path` | `string` | The event's own prompt: the text, or a file, not both. A global file is under `~/.loop/pr-events/`; a project's is under its `.loop/pr-events/`, else `~/.loop/pr-events/`. It's a Go template; see [Your own prompts](pr.md#your-own-prompts) for its fields. With neither, the built-in text is sent; Settings shows it in the empty field. The PR/MR tab's toggles override each `enabled` per thread. |
| `max_attempts` | `int` | Failure and conflict prompts a PR/MR gets before they stop and the `ci` pill lights (default `3`). The count resets when the checks pass. |
| `merge_method` | `string` | `squash`, `merge` or `rebase`: the method "merge when ready" and *Merge now* use when the repo allows it. Empty (the default) picks the first the repo allows, in that order. Any other value is ignored. |
| `poll_sec` | `int` | Seconds between polls of a watched PR/MR (default `30`). |
| `idle_poll_sec` | `int` | Seconds between polls of an open PR/MR that isn't watched (default `300`), to catch a merge conflict with its moving base. |

#### Playground share

Gates the public playground-share feature — exposing a playground over the internet through a [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/do-more-with-tunnels/trycloudflare/) quick tunnel.

```jsonc
"playground_share": {
  "enabled": true
}
```

| Field | Type | Description |
|---|---|---|
| `enabled` | `bool` | Gates the feature. `false` (the default) makes the share endpoints and the `playground_share` MCP tool return `403`/error, and hides the Share toggle in the FE. Layered per-global/per-project like `review.enabled`. Also toggleable from **Settings → Playground Share** (the config schema surfaces it as a form field). |

When enabled, sharing a playground starts a cloudflared quick tunnel (anonymous — no Cloudflare account) that points at a **dedicated, playground-only listener**; the main API is never exposed. The `cloudflared` binary is downloaded lazily to `~/.loop/bin` on first use and verified against a pinned sha256. Each share gets a unique opaque URL (`https://<random>.trycloudflare.com/p/<token>`), idempotent per playground; revoking it (Unshare, or the global **Playground Shares** panel) returns `404` immediately. Multiple playgrounds share in parallel over one tunnel, which stops when the last share is removed. See [playground.md](playground.md#public-sharing).

#### Profiling

Serves the daemon's Go [pprof](https://pkg.go.dev/net/http/pprof) profiles on a listener of their own, separate from the API.

```jsonc
"pprof": {
  "enabled": true,
  "addr": "127.0.0.1:6060"
}
```

| Field | Type | Description |
|---|---|---|
| `enabled` | `bool` | Serves the profiles at `http://<addr>/debug/pprof/`. `false` by default. Global only; also toggleable from **Settings → Profiling**. |
| `addr` | `string` | The `host:port` the listener binds. `127.0.0.1:6060` by default. Keep it on loopback: the profiles show the daemon's command line and code, and the listener has no auth. |

The daemon re-reads the config every few seconds, so turning pprof on or off, or changing `addr`, takes effect without a restart. For example, `go tool pprof http://127.0.0.1:6060/debug/pprof/heap` profiles the heap, and `/debug/pprof/goroutine?debug=2` dumps every goroutine's stack.

#### Learn

Configures the learn pass: after a chat run, a hidden forked session reviews it and proposes shortcuts, scheduled tasks, gate rules, mounts and a thread name or description for you to apply from the Learn view (see [Chat: Learn from a run](chat.md#learn-from-a-run)).

```jsonc
"learn": {
  "enabled": true,
  "min_turns": 3,
  "model": "",
  "effort": "",
  "prompt": "Also look for commands that needed an approval click."
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `enabled` | `bool` | `false` | Default for the composer's Learn switch. A channel that has been switched on or off keeps its own setting. |
| `min_turns` | `int` | `3` | Runs with fewer turns than this don't start a learn pass. |
| `model` | `string` | `""` | Model for the learn run. Empty uses the channel's model override, else `claude_model`. |
| `effort` | `string` | `""` | Effort for the learn run. Empty uses the channel's effort override, else `claude_effort`. |
| `prompt` | `string` | `""` | Extra instructions appended to the built-in learn prompt under "Additional instructions". |

Layered global → project like `review`: each field overrides only when set in the project config. The Learn switch in the composer and the [`GET /api/channels/{id}/learn`](api.md#get-apichannelsidlearn) default read the global → project → worktree merge for the channel's dir; the daemon deciding whether to run a pass (and with what model, effort and prompt) reads the same merge its runs use: global → root checkout → worktree for a worktree thread, global → the channel's dir otherwise. Also editable from **Settings → Learn**.

##### Where learn proposals are written

Applying a proposal of a config kind appends to the project config, `.loop/config.json` in the channel's directory. For a worktree thread, or a thread under one, that's the root checkout's `.loop/config.json`, not the worktree's. The file (and its `.loop` folder) is created when missing. The edit keeps the file's comments, key order and formatting, and the write is atomic. Edits of one file are serialized, so proposals applied at once (Apply all) each land. Before you apply one, its card in the Learn pane shows the edit as a diff of the file.

| Kind | Written to | Notes |
|---|---|---|
| `prompt_shortcut` | `prompt_shortcuts` | Fails if a prompt shortcut of that name already exists in the merged config. |
| `bash_shortcut` | `bash_shortcuts` | Fails if a bash shortcut of that name already exists in the merged config. |
| `gate_rule` | `gates.agentgate.path_rules`, `command_rules` or `file_rules` | Picked by the rule's type (`path`, `command`, `file`). Project rules match before every global rule except the denies; that's why a proposed rule must name what it matches (`commands` or `args_patterns`, `paths`, `pattern`) and can't be a catch-all. A rule the merged config already has is left as it is, and the apply succeeds. |
| `mount` | `mounts` | Fails if the merged config already has the exact mount (a relative host path is resolved against the project dir first, as project mounts are). Project mounts are added to the global ones, so only the new mount is written. |

A `memory` proposal doesn't touch config either: it adds a memory to Claude Code's auto-memory for the project, `~/.claude/projects/<project>/memory/` (for a worktree thread, the root checkout's, which the worktree's agents read too). Apply writes the memory's own `<name>.md`, with the `name`, `description` and `metadata.type` frontmatter Claude Code writes, and appends a pointer line `- [<name>](<name>.md) — <description>` to `MEMORY.md`, unless the index already has one. It fails if a memory file of that name exists. Applies to the same `MEMORY.md` are serialized like config edits.

`scheduled_task`, `rename`, `description` and `ticket_url` proposals don't touch config: they create an enabled task in the channel and update the channel's name, description or ticket URL, as `POST /api/tasks`, `/rename`, `/description` and `/ticket` do.

#### Explain

Configures explanations: a hidden forked session writes up a chat turn (what changed, commands and results, decisions, risks, how to review it) for the Explain pane (see [Chat: Explain a turn](chat.md#explain-a-turn)). Any turn can be explained from its Explain button whatever `enabled` says.

```jsonc
"explain": {
  "enabled": false,
  "model": "",
  "effort": "",
  "prompt": "Call out any change to the public API."
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `enabled` | `bool` | `false` | Default for the composer's Explain switch, which explains every completed turn. A channel that has been switched on or off keeps its own setting. |
| `model` | `string` | `""` | Model for the explain run. Empty uses the channel's model override, else `claude_model`. |
| `effort` | `string` | `""` | Effort for the explain run. Empty uses the channel's effort override, else `claude_effort`. |
| `prompt` | `string` | `""` | Extra instructions appended to the built-in explain prompt under "Additional instructions". |

Layered global → project like `learn`, and resolved for a channel the same way. Also editable from **Settings → Explain**.

#### Workflows

```jsonc
"workflows": [
  {
    "name": "fix-issue",
    "description": "Analyze an issue, plan, implement, and create a PR",
    "inputs": {
      "issue_url": { "description": "Issue URL", "required": true }
    },
    "nodes": [
      { "id": "analyze", "type": "bash", "script": "gh issue view {{.Inputs.issue_url}} --json title,body,labels" },
      { "id": "plan", "type": "prompt", "depends_on": ["analyze"], "prompt": "Create a plan:\n\n{{.NodeOutputs.analyze}}" },
      { "id": "implement", "type": "prompt", "depends_on": ["plan"], "prompt": "Implement:\n\n{{.NodeOutputs.plan}}" },
      { "id": "pr", "type": "prompt", "depends_on": ["implement"], "prompt": "Commit and create a PR" }
    ]
  }
]
```

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Unique workflow identifier. |
| `description` | `string` | Human-readable description. |
| `timeout` | `string` | Go duration (e.g. `"30m"`) that caps total DAG execution time. Run fails with `"workflow timeout exceeded"` on expiry. |
| `inputs` | `map[string]WorkflowInput` | Named inputs with `description`, `required`, and `default` fields. |
| `nodes` | `NodeDef[]` | Ordered list of DAG nodes. |

**Node fields:**

| Field | Type | Description |
|---|---|---|
| `id` | `string` | Unique node identifier within the workflow. |
| `type` | `string` | `"prompt"`, `"bash"`, `"loop"`, `"approval"`, or `"plugin"`. |
| `depends_on` | `string[]` | IDs of nodes that must complete before this one starts. |
| `prompt` | `string` | Prompt text for `prompt`/`loop` nodes. Supports Go `text/template`. Mutually exclusive with `prompt_path`. |
| `prompt_path` | `string` | Path to a prompt file, resolved as `{loopDir}/workflows/{prompt_path}`. Mutually exclusive with `prompt`. |
| `system_prompt` | `string` | Optional system prompt for `prompt` nodes. Supports templates. |
| `script` | `string` | Shell command(s) for `bash` nodes, passed to `/bin/sh -c`. Any sh-compatible content — one-liners, multi-line scripts, pipelines, heredocs. To run a script file on disk, just invoke it (e.g. `bash workflows/build.sh`); the bash container shares the same mounts as agent containers. Supports templates. |
| `max_iterations` | `int` | Max iterations for `loop` nodes (default: 10). |
| `condition` | `string` | Template for `loop` nodes; stops when it renders `"true"`. |
| `review` | `bool` | For `loop` nodes with a `body`: after each iteration's `bash` child with id `review` (which runs `loop review:run --wait`), parse its output into `{{.Review.*}}`. See [Review loops](workflows.md#review-loops). |
| `body` | `NodeDef[]` | Optional child nodes for `loop` nodes. When set, each iteration runs the body sequentially instead of re-running the loop node's own prompt. Children may be `prompt`, `bash` or `plugin` only — nested `loop` and `approval` are rejected by the validator. Mutually exclusive with `prompt`/`prompt_path` on the loop node itself. |
| `message` | `string` | Approval message for `approval` nodes. Supports templates. |
| `plugin` | `string` | Plugin id for `plugin` nodes. |
| `action` | `string` | Action id from the plugin's manifest, for `plugin` nodes. Mutually exclusive with `tool`. |
| `tool` | `string` | Tool name from the plugin's manifest, for `plugin` nodes. Mutually exclusive with `action`. |
| `input` | `object` | The tool's input, for `plugin` nodes with a `tool`. Every string in it supports templates. |
| `timeout` | `string` | Go duration (e.g. `"5m"`, `"1h"`). For `approval` nodes: deadline for human response. For `prompt`/`bash`/`loop`/`plugin` nodes: enforced execution deadline via context cancellation. |
| `retry` | `RetryConfig` | Optional retry with `max_retries`, `backoff_base`, `backoff_max`. |
| `when` | `string` | Template that must evaluate to `"true"` for the node to run. Skipped otherwise. |
| `trigger_rule` | `string` | `"all_success"` (default), `"all_done"`, or `"one_success"`. Controls how dependency failures affect this node. |

See [Workflows](workflows.md) for architecture details and the DAG execution model.

#### Workflow Concurrency

```jsonc
"workflow_concurrency": {
  "max_concurrent_runs": 5,
  "max_concurrent_nodes": 10
}
```

| Field | Type | Description |
|---|---|---|
| `max_concurrent_runs` | `int` | Maximum workflow runs executing in parallel. `0` = unlimited. Default: `0`. |
| `max_concurrent_nodes` | `int` | Maximum node goroutines across all active runs. `0` = unlimited. Default: `0`. |

Available at both global and project level. Project values override global values when > 0.

#### Memory

```jsonc
"memory": {
  "enabled": true,
  "paths": ["./memory", "!./memory/plans"],
  "max_chunk_chars": 5000,
  "reindex_interval_sec": 300,
  "embeddings": {
    "provider": "ollama",
    "model": "nomic-embed-text",
    "ollama_url": "http://localhost:11434",
    "ollama_cpus": 2
  }
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `memory.enabled` | `bool` | `false` | Must be explicitly `true` to enable semantic memory search. |
| `memory.paths` | `string[]` | `["./memory"]` | Directories to index. Paths can be absolute or relative to the project work dir. Prefix with `!` to exclude. |
| `memory.max_chunk_chars` | `int` | `5000` | Maximum characters per embedding chunk. |
| `memory.reindex_interval_sec` | `int` | `300` | Periodic re-index interval in seconds (5 minutes default). |
| `memory.embeddings.provider` | `string` | `""` | Embedding provider. Currently only `"ollama"` is supported. |
| `memory.embeddings.model` | `string` | `""` | Embedding model name (e.g. `"nomic-embed-text"`). |
| `memory.embeddings.ollama_url` | `string` | `"http://localhost:11434"` | Ollama API endpoint. |
| `memory.embeddings.ollama_cpus` | `number` | `2` | CPUs the Ollama container may use. Ollama also runs at a lower CPU priority than agent containers, so a re-index doesn't take over the machine. A change applies when the container next starts. |

#### Dictation

Dictation is off until you set `dictation.enabled` (Settings › Dictation). Turning it on makes the daemon download the selected model, and shows the composer's mic button. On macOS the system asks for microphone access the first time you dictate, not before.

Hold the right Option key (right Alt on Linux and Windows) in the app's composer to dictate: text appears while you speak and is finalized when you release the key. You can also click the composer's mic button to start and click it again to stop, or press and hold it to talk. Speech is transcribed on the host by a local [whisper.cpp](https://github.com/ggml-org/whisper.cpp) `whisper-server`, which ships next to the `loop` binary in the app. The daemon starts it on first use and stops it once it has been idle. No audio leaves the machine. The model (about 574 MB for the default) is downloaded once to `~/.loop/models` when dictation is turned on; if that download fails, the composer's Download prompt retries it.

When you stop, the whole recording (up to two minutes) is transcribed once more and replaces the live text, which was pieced together from short passes. To send by voice, list words in `dictation.send_phrases`: a dictation that ends with one of them, such as "…fix the test, send", sends the message without it. Case, accents and punctuation don't matter.

To edit the draft by voice instead, hold Shift with the right Option/Alt key, or use the pencil button next to the mic at the composer's top right. What you say is an instruction, such as "make it shorter", "add that the tests must pass" or "turn this into a list". It shows above the composer as you speak and never goes into the draft. When you release, one read-only agent run applies it to the whole draft, or to the selection when there is one, and writes an empty composer's prompt from scratch. The run uses the model and effort picked in the composer. The rewritten text comes back selected. Undo, or Cmd/Ctrl+Z before you type anything else, puts the draft back. Esc drops an edit that is still running. Send phrases don't apply to edits. Each edit runs in a hidden thread of the channel's that keeps its chat: the message with the draft and the instruction, the run's tool calls and its reply. The **edits** label in the chat's header opens that chat beside yours, as the Learn view does.

```jsonc
"dictation": {
  "enabled": true,
  "model": "large-v3-turbo-q5_0",
  "language": "auto",
  "send_phrases": ["send", "trimite"],
  "idle_stop_sec": 300,
  "threads": 0
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `dictation.enabled` | `bool` | `false` | Turns dictation on: the mic button, the hold key, and the model's download. Off, the right Option/Alt key types as usual. |
| `dictation.model` | `string` | `"large-v3-turbo-q5_0"` | Whisper model: `"large-v3-turbo-q5_0"` (quantized, 574 MB) or `"large-v3-turbo"` (1.6 GB). A change applies to the next dictation. |
| `dictation.language` | `string` | `"auto"` | A whisper language code (`"en"`, `"ro"`, `"de"`, … any of the 100 whisper knows; Settings lists them by name), or `"auto"` to detect it. Detected, a dictation keeps to the first language it is sure of; set yours if short dictations come out in another language or translated. |
| `dictation.send_phrases` | `[]string` | `[]` | Words that, said last, send the message and are left out of it. None by default. |
| `dictation.idle_stop_sec` | `int` | `300` | Seconds `whisper-server` stays running without a request. |
| `dictation.threads` | `int` | `0` | CPU threads for `whisper-server`; `0` keeps its default. |

#### Quality

```jsonc
"quality": {
  "max_files": 25000,
  "exclude_paths": ["docs/**"],
  "complexity": {
    "cyclomatic_t": 10,
    "cognitive_t":  15,
    "nesting_t":    4,
    "params_t":     5,
    "loc_t":        60
  },
  "clones": {
    "min_loc":       5,
    "max_distance":  3,
    "include_tests": false
  },
  "rules": {
    "signal_floor":            { "enabled": true, "threshold": 5000 },
    "parse_fail":              { "enabled": true, "threshold": 0.01 },
    "no_import_cycles":        { "enabled": true },
    "complexity_ceiling":      { "enabled": true, "threshold": 10 },
    "complexity_score_floor":  { "enabled": true, "threshold": 0.5 },
    "duplication_ceiling":     { "enabled": true, "threshold": 0.10 }
  }
}
```

Scans are manual: panel "Scan now" button, `loop quality:scan`, or the `quality_scan` MCP tool.

| Field | Type | Default | Description |
|---|---|---|---|
| `quality.max_files` | `int` | `25000` | Hard cap on scannable files after exclusions. Over the cap returns a structured `RepoTooLarge` error; no partial scan is produced. |
| `quality.exclude_paths` | `string[]` | `[]` | Doublestar globs appended to the built-in defaults (`.git/` and a `.git` file, `node_modules/`, `dist/`, `build/`, `target/`, `vendor/`, `*.min.js`, `*.generated.go`) and git's ignore files: the repo's `.git/info/exclude` and every `.gitignore` from the repo root down, including those above a scanned subdirectory, with git's anchoring, negation and precedence. `core.excludesFile` is not read. |
| `quality.complexity.cyclomatic_t` | `int` | `10` | Soft threshold for McCabe cyclomatic complexity. Above T the dimension scores `T/raw` (0.50 at 2T, 0.10 at 10T, asymptotic to 0). `0` disables the dimension. |
| `quality.complexity.cognitive_t` | `int` | `15` | Soft threshold for Sonar cognitive load. Same `T/raw` curve. |
| `quality.complexity.nesting_t` | `int` | `4` | Soft threshold for max nesting depth. |
| `quality.complexity.params_t` | `int` | `5` | Soft threshold for parameter count. |
| `quality.complexity.loc_t` | `int` | `60` | Soft threshold for function LOC. |
| `quality.clones.min_loc` | `int` | `5` | Minimum function LOC to be considered for clone clustering. Below this, functions are skipped to avoid trivial getter/setter clusters. |
| `quality.clones.max_distance` | `int` | `3` | Max SimHash Hamming distance between two functions in the same cluster. `0` requires exact-shape duplicates; `64` clusters anything. |
| `quality.clones.include_tests` | `bool` | `false` | Count functions in test files (Go `*_test.go`; JS/TS `*.test.*`, `*.spec.*`, `__tests__/`; any file under `testdata/`) as clone candidates. Off by default so table-driven tests don't dominate `duplication_ceiling`. |
| `quality.rules.<name>.enabled` | `bool` | `true` | Per-rule on/off. Built-in rules: `no_import_cycles`, `signal_floor`, `parse_fail`, `complexity_ceiling`, `complexity_score_floor`, `duplication_ceiling`. |
| `quality.rules.signal_floor.threshold` | `float` | `5000` | Lower bound on `quality_signal` (0–10000). Below this, the rule fails. |
| `quality.rules.parse_fail.threshold` | `float` | `0.01` | Maximum fraction of files allowed to fail to parse (0.01 = 1%). |
| `quality.rules.complexity_ceiling.threshold` | `int` | `10` | Maximum number of functions allowed to breach any complexity soft threshold before this rule fails. |
| `quality.rules.complexity_score_floor.threshold` | `float` | `0.5` | Lower bound on the complexity metric's headline score (0–1). |
| `quality.rules.duplication_ceiling.threshold` | `float` | `0.10` | Maximum tolerated `duplicated_loc / total_loc` ratio across clone clusters. |

Config changes drop the engine's parser/graph cache for the affected channel but **do not auto-trigger a rescan** — the panel keeps rendering the previous snapshot until the next manual or live scan rebuilds with the new config. See [Quality](quality.md) for the full surface.

#### Permissions (RBAC)

```jsonc
"permissions": {
  "owners": { "users": ["U12345678"], "roles": ["1234567890123456789"] },
  "members": { "users": [], "roles": [] }
}
```

| Field | Type | Description |
|---|---|---|
| `permissions.owners.users` | `string[]` | User IDs with owner access (full control including permission management). |
| `permissions.owners.roles` | `string[]` | Role IDs with owner access. |
| `permissions.members.users` | `string[]` | User IDs with member access (can trigger bot and manage tasks). |
| `permissions.members.roles` | `string[]` | Role IDs with member access. |

If all config and DB permissions are empty, everyone is treated as an owner (bootstrap mode).

#### Security Gate

The gate runs a seccomp `RET_USER_NOTIF` filter inside each agent container and forwards approve-rule traps to Discord / Slack / the desktop. See [HTTP API: Gate Approvals](api.md#gate-approvals) for the resolve endpoint and [Events: gate.approval_requested](events.md#gateapproval_requested) for the WebSocket payload.

```jsonc
"gates": {
  "rate_limits": { "pending": 30, "per_minute": 60, "total": 500 },
  "audit":       { "retention_days": 30, "verbose": false },

  "agentgate": {
    "enabled": true,
    "default_decision": "allow",
    "path_rules":    [ /* unix-socket connect rules */ ],
    "command_rules": [ /* execve/execveat rules */ ],
    "file_rules":    [ /* openat/renameat2/unlinkat rules */ ]
  },

  "docker_proxy": {
    "enabled": true,
    "default_decision": "allow",
    "http_rules": [ /* per-method/path rules */ ],
    "body_rules": [ /* JSON-body inspection for container-create etc. */ ]
  }
}
```

`gates` is the single umbrella for both enforcement layers — the kernel-level `agentgate` (seccomp) and the application-level `docker_proxy` (Docker HTTP). Shared resources (`rate_limits`, `audit`) live at the umbrella level because both layers feed into the same `agentgate.Manager` for approvals.

| Field | Type | Default | Description |
|---|---|---|---|
| `gates.rate_limits.pending` | `int` | `30` | Max simultaneously-pending prompts per container; new requests over this auto-deny. Shared across both gate layers. |
| `gates.rate_limits.per_minute` | `int` | `60` | Max distinct-target prompts per minute per container. |
| `gates.rate_limits.total` | `int` | `500` | Per-container lifetime cap; exceeded = deny-by-default for the rest of the run. |
| `gates.audit.retention_days` | `int` | `30` | Days of gate decision logs to retain on disk. `FileAuditor` prunes older `agentgate-YYYY-MM-DD.jsonl` files on each rotation; `0` or negative disables pruning. Surfaced into the container as `LOOP_GATE_AUDIT_RETENTION_DAYS`. |
| `gates.audit.verbose` | `bool` | `false` | When `false` (default), `FileAuditor` drops silent allows (policy said allow, nobody was prompted) and cache-hit allows — only denies (silent or prompted) and user-clicked decisions are logged, keeping the trail focused on events operators actually want to review. When `true`, every decision is logged, including silent allows and cache hits — use for debugging rule authoring or exporting a full trace to a SIEM. Surfaced into the container as `LOOP_GATE_AUDIT_VERBOSE=1`. |
| `gates.agentgate.enabled` | `bool` | `true` | Master switch for the seccomp gate. When false, no filter is installed and no gate policy file is bind-mounted. Transitively disables `gates.docker_proxy` unless explicitly overridden. |
| `gates.agentgate.default_decision` | `string` | `"allow"` | `"allow"` or `"approve"`. Fallback when no rule matches. |
| `gates.agentgate.path_rules` | `[]PathRule` | 2 rules (`/var/run/docker.sock.host` deny, `/var/run/docker.sock` allow) | Rules for unix-socket connects, matched by absolute socket path. A non-empty global list **replaces** the shipped baseline. |
| `gates.agentgate.command_rules` | `[]CommandRule` | 2 rules (`rm` under `/tmp` allow, `rm -rf` on an absolute path deny) | Rules for `execve`/`execveat`, matched by basename glob and argv regex. A non-empty global list **replaces** the baseline. |
| `gates.agentgate.file_rules` | `[]FileRule` | 9 rules | Rules for file ops (`openat`, `renameat2`, `unlinkat`, `linkat`, `symlinkat`, `fchmodat`, `fchownat`, `mkdirat`), matched by doublestar path glob × operation set. A non-empty global list **replaces** the baseline. |

**Rule field shapes:**

```jsonc
// PathRule
{ "pattern": "/var/run/docker.sock", "decision": "approve", "message": "agent wants to use docker" }

// CommandRule — empty commands or args_patterns means "match any"
{ "commands": ["git"], "args_patterns": ["^(push|remote add|reset --hard) .*"], "decision": "approve", "message": "git write op" }

// FileRule — empty paths or operations means "match any"
{ "paths": ["**/.ssh/**"], "operations": ["read","write","create","delete","chmod"], "decision": "deny", "message": "credentials blocked" }
```

`decision` is one of `"allow"`, `"deny"`, or `"approve"`. `approve` blocks the syscall and broadcasts a `gate.approval_requested` event; the UI's three-button card resolves it via [`POST /api/gate/approvals/{id}`](api.md#post-apigateapprovalsid).

| Field | Type | Default | Description |
|---|---|---|---|
| `gates.docker_proxy.enabled` | `bool` | mirrors `gates.agentgate.enabled` | Replaces the container's direct `/var/run/docker.sock` bind with an in-container HTTP proxy (`loop dockerproxy`) that listens on `/var/run/docker.sock` (tmpfs) and reverse-proxies to the real daemon socket at `/var/run/docker.sock.host` while enforcing `http_rules` + `body_rules`. Containers the agent starts with the docker socket mounted get a second proxy socket instead of the daemon's (see [Nested docker socket](gates.md#nested-docker-socket)). |
| `gates.docker_proxy.default_decision` | `string` | `"allow"` | Fallback when no `http_rules` entry matches. `"allow"`, `"approve"`, or `"deny"`. |
| `gates.docker_proxy.http_rules` | `[]HTTPServiceRule` | 3 rules | Method × path-regex rules: exec and `docker cp` approve, swarm/nodes/secrets/configs/plugins deny; everything else falls through to `default_decision`. A non-empty global list **replaces** the baseline. |
| `gates.docker_proxy.body_rules` | `[]BodyRule` | 5 rules | JSON-body inspection on `POST /containers/create`, `/containers/{id}/update` and `/volumes/create`. The baseline denies bind sources under system paths, the docker socket and Docker Desktop's VM paths (`/host_mnt`, `/run/host-services`), `Privileged`, host namespaces (PID, network, IPC, user, cgroup, UTS), `CgroupParent`, runtimes other than runc, `CapAdd` outside an allowlist (Docker's defaults plus `SYS_NICE`, `IPC_LOCK`), `*unconfined` security opts, `Devices`/`DeviceCgroupRules`/`VolumesFrom`, and empty `MaskedPaths`/`ReadonlyPaths`; it asks before joining another container's PID/IPC namespace or mounting a device-backed volume. Loop also appends a rule per container that asks before binds outside the agent's own mounts (read-only binds of its read-only mounts pass). A non-empty global list **replaces** the baseline; the per-container rule is added either way. Keys match case-insensitively, like the daemon. Decisions follow `http_rules`: `deny` returns 403 with no prompt, `approve` blocks and prompts the user, `allow` passes through silently. See [Default policy](gates.md#default-policy) for the full list, and [Binds are pinned to the agent's mounts](gates.md#binds-are-pinned-to-the-agents-mounts). |

#### Editor

The desktop app's [editor](editor.md#editor-settings): whether the file tree follows the active tab, formatting and cleanups on save, indentation, and what the searches skip. A project sets each flag and `tab_size` over the global value; its formatters go before the global ones, and its `search_exclude` globs add to them.

```json
"editor": {
  "follow_active_file": true,
  "format_on_save": true,
  "formatters": [
    { "glob": "*.go", "command": "gofmt" }
  ],
  "tab_size": 4,
  "insert_spaces": true,
  "trim_trailing_whitespace": true,
  "insert_final_newline": true,
  "search_exclude": ["*.min.js", "testdata"],
  "auto_save_on_blur": false,
  "preview_tabs": true
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `editor.follow_active_file` | `bool` | `true` | The file tree reveals the active tab's file on every tab switch. The tree's toggle overrides it per channel. |
| `editor.format_on_save` | `bool` | `false` | Saving a file in the editor runs the first formatter whose glob matches it (see [Format on save](editor.md#format-on-save)). |
| `editor.formatters` | `object[]` | `[]` | `{ "glob", "command" }` pairs. The command runs on the host in the file's root, reads the content on stdin and prints the formatted content; `{file}` is the file's path. |
| `editor.tab_size` | `int` | `4` | How wide a tab shows, and how many spaces an indent is (1 to 16; other values are ignored). |
| `editor.insert_spaces` | `bool` | `true` | Indent with spaces; `false` indents with a tab. |
| `editor.trim_trailing_whitespace` | `bool` | `false` | Saving a file in the editor strips spaces and tabs from the end of each line. |
| `editor.insert_final_newline` | `bool` | `false` | Saving a file in the editor ends it with a newline. |
| `editor.search_exclude` | `string[]` | `[]` | Globs the file and content searches skip, on top of `.gitignore`. Each matches a file or directory name, or the root-relative path when it holds a `/`. |
| `editor.auto_save_on_blur` | `bool` | `false` | Save the open editor tabs when the window loses focus. |
| `editor.preview_tabs` | `bool` | `true` | A single click opens a file in a transient preview tab, which the next file opened replaces. A double-click or an edit keeps it. |

#### Desktop (Electron App)

```jsonc
"desktop": {
  "theme": "dark",
  "islands": true,
  "stop_daemon_on_quit": false,
  "font_sizes": {
    "sidebar": 12,
    "chat": 13,
    "terminal": 13,
    "editor": 13,
    "panels": 12
  },
  "hidden_pills": [],
  "send_mode": "queue"
}
```

| Field | Type | Default | Description |
|---|---|---|---|
| `desktop.theme` | `string` | `"dark"` | Color theme. One of `"dark"`, `"light"`, `"claude"`. |
| `desktop.islands` | `bool` | `true` | Islands layout — panels float as rounded cards over a deep canvas with gaps between them. |
| `desktop.stop_daemon_on_quit` | `bool` | `false` | Uninstalls the daemon service on quit. Re-installed on next app launch. |
| `desktop.font_sizes` | `object` | See above | Per-area font size overrides (in px). Keys: `sidebar`, `chat`, `terminal`, `editor`, `panels`. |
| `desktop.hidden_pills` | `[]string` | `[]` | Sidebar pills that neither show nor count as [needing you](sidebar.md#showing-only-what-needs-you). Any of `gate`, `rev`, `ask`, `plan`, `trust`, `ci`, `conflict`, `comment`. Also set by right-clicking the sidebar's bell. |
| `desktop.send_mode` | `string` | `"queue"` | How a message meets a running agent: `"queue"`, `"add"` or `"steer"` (see [Send Mode](chat.md#send-mode-queue-add-steer)). Also set from the composer's send chip. A message another agent sends with `send_message` follows it too, with `"steer"` read as `"add"`. |

These settings are global-only (not available in project configs). Changes are applied live when saving the config — no restart required. `preview_tabs` and `auto_save_on_blur` were desktop settings before; they are [editor settings](#editor) now, and an upgrade moves them there.

---

## Project Config

**Location:** `{workDir}/.loop/config.json`

Project-level configs allow per-project overrides. They are loaded and merged with the global config whenever a container is created for a channel that has a custom work directory.

### Available Fields

Not all global fields are available in project configs. The following fields can be set:

| Field | Merge Behavior |
|---|---|
| `mounts` | **Added** to the global mounts. A project mount at the same container path as a global one replaces it (a trailing `/` is ignored). Relative host paths are resolved relative to `workDir`. |
| `inherit_mounts` | Project only, default `true`. Set `false` to make the project's `mounts` **replace** the global list instead of adding to it; with no `mounts` the project then gets none. |
| `copy_files` | **Replaces** global `copy_files` entirely when set. |
| `extra_dirs` | **Replaces** global value when set. In **worktree** configs the parent project's `extra_dirs` are **unioned** with the worktree's (deduped, parent first), so a worktree inherits the same extra roots as its parent channel. |
| `proxies.http_proxy`, `proxies.https_proxy` | **Override** the global value when set. Two proxy URLs cannot be combined, so a project behind its own proxy replaces the global one outright. |
| `proxies.no_proxy` | **Appended** to the global list, so a project adds its own compose service names without losing the global ones. |
| `mcp.servers` | **Merged** with global servers. Project servers override global servers with the same name. |
| `envs` | **Merged** with global envs. Project values override global values with the same key. |
| `claude_model` | **Overrides** global value when set. |
| `claude_bin_path` | **Overrides** global value when set. |
| `claude_batch_disallowed_tools` | **Overrides** global value when set (non-empty). |
| `claude_code_oauth_token` | **Overrides** global auth entirely. Clears `anthropic_api_key`. |
| `anthropic_api_key` | **Overrides** global auth entirely. Clears `claude_code_oauth_token`. |
| `anthropic_base_url` | **Overrides** global value when set, once the project config is trusted. Leaves the auth fields alone. |
| `container_image` | **Overrides** global value when set. |
| `container_memory_mb` | **Overrides** global value when set. |
| `container_cpus` | **Overrides** global value when set. |
| `shell_idle_sec` | **Overrides** global value when set, `0` included. |
| `keep_mcp_configs` | **Overrides** global value when set. |
| `memory.paths` | **Appended** to global memory paths. |
| `memory.max_chunk_chars` | **Overrides** global value when set (> 0). |
| `memory.embeddings` | **Overrides** global embeddings config entirely when set. |
| `permissions` | **Replaces** global permissions entirely when set. |
| `task_templates` | **Merged** by name. Project templates override global templates with the same name; new names are appended. |
| `prompt_shortcuts` | **Merged** by name. Project shortcuts override global shortcuts with the same name; new names are appended. |
| `chat_components` | **Merged** by name. Project templates override global and built-in templates with the same name; new names are appended. |
| `workflows` | **Merged** by name. Project workflows override global workflows with the same name; new names are appended. |
| `workflow_concurrency.max_concurrent_runs` | **Overrides** global value when > 0. |
| `workflow_concurrency.max_concurrent_nodes` | **Overrides** global value when > 0. |
| `browser.enabled` | **Narrows only**: a project may set `false` to stop a browser starting for its channels. It **cannot** re-enable one when global `browser.enabled` is `false` — the providers and the `loop-browser` MCP server are only built at daemon startup. |
| `browser.chrome_image` | **Overrides** global value when set. Read when the channel's sidecar is created. |
| `browser.host_cdp_port` | **Overrides** global value when set, unless a port was discovered from a Chrome already running for the channel. |
| `browser.persist_profile` | **Overrides** global value when set. Read when the channel's sidecar is created. |
| `browser.devtools` | **Overrides** global value when set, once you trust the project config. |
| `browser.memory_mb` | **Overrides** global value when set. Read when the channel's sidecar is created. |
| `browser.cpus` | **Overrides** global value when set. Read when the channel's sidecar is created. |
| `browser.extensions` | **Replaces** the global list when set (entries are not merged). Read when the channel's sidecar is created. |
| `browser.cookie_import` | **Overrides** per key: `source` and `auto` when set, `domains` **replaces** the global list when present. |
| `github.gh_user` | **Overrides** global value when set. |
| `github.mount_gh_config` | **Overrides** global value when set, once the project config is trusted. Set to `false`, it also drops the global mounts at `~/.config/gh`. |
| `gitlab.glab_config_dir` / `gitlab.mount_glab_config` | Each **overrides** the global value when set, once the project config is trusted. `mount_glab_config: false` also drops the global mounts at `~/.config/glab-cli`. |
| `review.enabled` / `review.prompt` / `review.prompt_path` / `review.verify` / `review.verify_prompt` / `review.max_iterations` / `review.update_base` | Each field **overrides** the global value only when explicitly set (see [Review](#review)). |
| `pr.events.*` / `pr.max_attempts` / `pr.merge_method` / `pr.poll_sec` / `pr.idle_poll_sec` | Each field **overrides** the global value when set, once the project config is trusted: an event's `enabled` when present, its `prompt` or `prompt_path` replacing the global one's text, `comments.authors` replacing the global list when present (`[]` clears it), the counts when positive, `merge_method` when it's a known value (see [PR watching](#pr-watching)). |
| `learn.enabled` / `learn.min_turns` / `learn.model` / `learn.effort` / `learn.prompt` | Each field **overrides** the global value only when set: `enabled` and `min_turns` when present, the strings when non-empty (see [Learn](#learn)). |
| `explain.enabled` / `explain.model` / `explain.effort` / `explain.prompt` | Each field **overrides** the global value only when set: `enabled` when present, the strings when non-empty (see [Explain](#explain)). |
| `editor.*` | The flags and `tab_size` **override** the global value when set. The formatters are **added** before the global ones, once the project config is trusted (see [Format on save](editor.md#format-on-save)); the `search_exclude` globs are **added** to the global ones. |
| `gates.agentgate.enabled` | **Ignored**: the global setting decides, so a project can neither switch the gate off nor on. |
| `gates.agentgate.path_rules` / `command_rules` / `file_rules` | **Layered**: the global `deny` rules you wrote and Loop's pinned default denies first, then the project rules, then the rest of the global rules (first-match-wins). Once the project config is trusted, the overridable default denies (credential dirs such as `~/.aws` and `~/.kube`, registry credential writes, `rm -rf` on an absolute path) move after the project rules, so a trusted project can allow them; until it is trusted, or after it changes, they stay first. A project can loosen a global `approve` or `allow`, never a deny you wrote. |
| `gates.agentgate.default_decision` | **Ignored** — global wins unconditionally. |
| `gates.docker_proxy.enabled` | **Ignored**, like `gates.agentgate.enabled`. |
| `gates.docker_proxy.http_rules` / `body_rules` | **Layered**: global denies first, then the project rules, then the rest. None of the docker proxy defaults is overridable. |
| `gates.docker_proxy.default_decision` | **Ignored** — global wins. |
| `gates.rate_limits` / `gates.audit` | **Ignored** — global wins unconditionally. |

### Project Config Merge Rules

The merge follows these principles:

- **Replace**: The project value completely replaces the global value (copy_files, permissions).
- **Merge**: Both global and project values are combined, with project taking precedence on conflicts (MCP servers, envs, task templates, workflows).
- **Append**: Project values are added to the global list (memory paths, proxies.no_proxy, and mounts, where one at the same container path replaces the global one).
- **Override**: A single scalar value replaces the global one (claude_model, container_image, etc.).
- **Narrow merge**: Security-sensitive fields under `gates` (`agentgate`, `docker_proxy`) have a locked-down merge: project rules go after the global denies (a trusted project's go before the overridable default denies) and before the other global rules, `enabled` is the global setting's, and `default_decision` / `rate_limits` / `audit` are ignored.
- **Absent = inherit**: If a field is not set in the project config, the global value is used unchanged.

### Project Config Trust

The project config lives in the workspace, so an agent can edit it. The fields that reach past the agent's container wait for you to trust them, like `direnv allow`:

- `mounts`, `inherit_mounts`, `extra_dirs`, `copy_files`, `envs`
- `permissions`, `gates`, `bash_shortcuts`
- `workflows` (their bash nodes run on the host under `workflow_bash_local`, and a project workflow replaces the global one of the same name)
- `container_image`, `container_image_autobuild` and the files in `.loop/container`, the image's build context (the gate and the docker proxy run from inside the agent's image, and its container gets the host's docker socket). The diff shows each file by its digest; Loop builds the image only from files that match the digests you trusted
- `anthropic_base_url` (the global credentials are sent there)
- `browser.mode`, `browser.host_cdp_port`, `browser.extensions`, `browser.cookie_import`
- `memory.paths`
- `editor.formatters` (they run on the host when the editor saves a file)
- `github.mount_gh_config`, `gitlab.glab_config_dir`, `gitlab.mount_glab_config` (they hand the host's `gh`/`glab` credentials to the agent)
- `ci` (a failing check sends the agent a prompt, which starts a run unattended, and it picks how "merge when ready" merges)

Everything else (model, prompt shortcuts, MCP servers and so on) only shapes the agent's own container and applies as written.

When those fields differ from the version you last trusted, Loop keeps using that version: none of the fields apply for a project you never trusted, and a project whose config sets none of them needs no trust, unless you trusted a version that did: removing them, or the whole file, keeps the trusted values until you trust again. The project's row in the sidebar shows a `trust` pill, and its chats show a banner above the composer whose **Review** button opens **Settings → Project**. There, a *Project config changed* notice shows what changed as a diff from the last trusted version to the current one (from nothing, for a project you never trusted), with a **Trust this config** button. If the file changes again while you review it, trusting fails and the notice shows the new version.

Your own edits stay trusted. Saving the project config in Settings, adding a project shortcut, applying a learn proposal and `loop onboard:local` all keep a trusted project trusted. An edit you make to a project that's waiting for review leaves it waiting, so it can't approve what an agent changed elsewhere in the file. Edits in a text editor count like an agent's: trust them in Settings afterwards.

Projects you set up before Loop asked for trust keep working: the upgrade trusts the config of every project with a channel as it is at that moment, once. A project that already has a trusted version keeps it. Workflows joined the trusted fields later, with a second upgrade step that works the same way: it adds each project's workflows, as they are at that moment, to its trusted version, once, and leaves the project's other trusted fields as you approved them. A project whose trusted version already has workflows keeps them. `container_image`, `container_image_autobuild` and the `.loop/container` files joined after that, with a third step that works the same way for them.

A worktree's own `.loop/config.json` follows the same rule, except for the parent project dir Loop seeds into its `extra_dirs`, which always applies.

Symlinks in a project's `.loop` dir can't lead out of the project. Every read and write of a file there goes through the project dir, which refuses a link that leaves it at the moment of the call, so a link swapped in after a check is refused too:

- Shortcut, bash shortcut and component files that lead out are skipped as if missing.
- A project config write (Settings, a project shortcut or workflow, a learn proposal, a history restore) is refused with a `400` when `.loop` or `.loop/config.json` is a symlink out of the project, so it can't change another file, such as the global config, as the project's. The temp file a learn proposal is written through can't be redirected either.
- A project config that leads out isn't read. Runs in the project fail with a `loading project config` error, as they do when the file is malformed, and the Settings, history and trust views show nothing of the file it points to.

Relative links that stay inside the project work as before. An absolute link is refused, even one to a file in the project: point it at the file with a relative path instead. `internal/osutil/within_spec_test.go` checks this on random trees of links (out of the project, to a parent, out and back in, chains, loops, dangling) and names (`.`, `..`, `//`, trailing slashes): nothing outside the project is read, created, changed or removed, and a relative link that stays inside still works.

Trusted versions are kept in `loop/project-trust.json` under your OS user config dir (`~/Library/Application Support` on macOS, `~/.config` on Linux), next to the API token, where containers can't reach them. The API routes are [`GET` and `POST /api/config/project/trust`](api.md#get-apiconfigprojecttrust).

### Example: aws and kubectl

Loop's default file rules deny the credential dirs `~/.aws` and `~/.kube`, even when you mount them. A project that runs `aws` or `kubectl` can allow them in its own `.loop/config.json`; the rules apply once you trust the config:

```jsonc
{
  "mounts": ["~/.aws:~/.aws", "~/.kube:~/.kube"],
  "gates": {
    "agentgate": {
      "file_rules": [
        // Read the config and credentials, write the token caches.
        {"paths": ["**/.aws/**", "**/.kube/**"], "operations": ["read", "write", "create"], "decision": "allow"},
        // Clean up a cache temp file an interrupted write left behind.
        {"paths": ["**/.aws/**/tmp*.tmp"], "operations": ["delete"], "decision": "allow"}
      ]
    }
  }
}
```

The AWS CLI saves a token in `~/.aws/sso/cache` or `~/.aws/cli/cache` by writing a temp file (`tmp<random>.tmp`) and renaming it over the cache file, and kubectl writes `~/.kube/cache` the same way. The gate checks a rename within one directory as a `write` of the temp file and a `create` of the cache file, so the first rule covers it. Deleting a file is a `delete`, which the second rule allows only for those temp files, so nothing else in `~/.aws` or `~/.kube` can be deleted. See [Project config merge](gates.md#project-config-merge) for where project rules go.

---

## Complete Example Config

```jsonc
{
  // Required: platform(s) to run
  "platforms": ["local"],

  // Discord credentials (required when platform is "discord")
  "discord_token": "your-discord-bot-token-here",
  "discord_app_id": "your-discord-app-id-here",
  "discord_guild_id": "your-discord-guild-id-here",

  // Slack credentials (required when platform is "slack")
  //"slack_bot_token": "xoxb-your-slack-bot-token",
  //"slack_app_token": "xapp-your-slack-app-token",

  // Authentication (use one; OAuth takes precedence)
  //"claude_code_oauth_token": "sk-ant-your-oauth-token-here",
  //"anthropic_api_key": "sk-ant-your-api-key-here",
  // Route Claude's API calls through a gateway or proxy (localhost = this machine)
  //"anthropic_base_url": "https://llm-gateway.example.com",

  // Storage & logging
  //"db_path": "~/.loop/loop.db",
  //"log_file": "~/.loop/loop.log",
  //"log_level": "info",
  //"log_format": "text",

  // Container settings
  //"container_image": "loop-agent:latest",
  //"container_timeout_sec": 3600,
  //"container_memory_mb": 2048,
  //"container_cpus": 1.0,
  //"container_keep_alive_sec": 300,
  //"shell_idle_sec": 1800, // close a Docker Shell pane's shell after this long off screen with nothing running; back on screen it starts again with the same text and folder; 0 = never
  // Terminal shell history: a channel's shells, with its threads' and worktree
  // threads', share one history in Loop's database, Docker and Host shells apart.
  //"shell_history": {
  //  "docker": true, // false = each Docker shell keeps its own, gone with its container
  //  "host": true, // false = Host shells use your own history file, e.g. ~/.zsh_history
  //  "size": 10000 // commands each keeps; 0 = both off
  //},
  //"live_sessions": true, // run chat turns in one long-lived claude process per channel; false = a container per turn
  //"live_session_platforms": [], // platforms whose channels get live sessions ("local", "discord", "slack"); empty = all
  //"live_session_idle_sec": 600, // stop an idle live session after this long (the next message starts it again); 0 = never

  // Scheduling & networking
  //"poll_interval_sec": 30,
  //"api_addr": ":8222",

  // Agent settings
  //"claude_model": "",
  //"claude_bin_path": "claude",
  //"keep_mcp_configs": false, // preserve MCP config files after container runs for debugging

  // Browser automation
  //"browser": {
  //  "enabled": true,
  //  "chrome_image": "loop-chrome:latest",
  //  "host_cdp_port": 9222,
  //  "persist_profile": true,
  //  "devtools": false,                 // cookie, header, NetLog, raw CDP and storage tools (Docker mode)
  //  "memory_mb": 2048,                  // memory cap per sidecar; 0 for no cap
  //  "cpus": 1.0,                        // CPU cap per sidecar, in cores; 0 for no cap
  //  "extensions": ["/Users/me/chrome-extensions/ublock"],
  //  "cookie_import": {
  //    "source": "chrome:Default",       // browser profile to import cookies from
  //    "domains": ["github.com"],        // cookie scopes to bring over
  //    "auto": false                     // re-import into every new sidecar
  //  }
  //},

  // GitHub integration (used by the Git panel's PR chip)
  //"github": {
  //  "gh_user": "", // named gh CLI account; empty = gh's currently-active account
  //  "mount_gh_config": false // mount ~/.config/gh into agent containers
  //},

  // GitLab integration (MR lookups via glab)
  //"gitlab": {
  //  "glab_config_dir": "", // GLAB_CONFIG_DIR for lookups; empty = glab's default
  //  "mount_glab_config": false // mount the glab config dir into agent containers
  //},

  // RBAC permissions
  //"permissions": {
  //  "owners":  { "users": ["U12345678"], "roles": ["1234567890123456789"] },
  //  "members": { "users": [], "roles": [] }
  //},

  // Live dictation in the app's composer, transcribed locally
  //"dictation": {
  //  "enabled": false,
  //  "model": "large-v3-turbo-q5_0",
  //  "language": "auto",
  //  "send_phrases": [],
  //  "idle_stop_sec": 300,
  //  "threads": 0
  //},

  // Semantic memory search
  "memory": {
    "enabled": true,
    "paths": ["./memory", "!./memory/plans"],
    //"max_chunk_chars": 5000,
    //"reindex_interval_sec": 300,
    "embeddings": {
      "provider": "ollama",
      "model": "nomic-embed-text"
      //"ollama_url": "http://localhost:11434",
      //"ollama_cpus": 2
    }
  },

  // MCP servers
  "mcp": {
    //"servers": {
    //  "github": {
    //    "command": "npx",
    //    "args": ["-y", "@modelcontextprotocol/server-github"],
    //    "env": { "GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_your_token" }
    //  }
    //}
  },

  // Custom environment variables for containers
  "envs": {
    "BASH_ENV": "~/.bashrc",
    "ENABLE_LSP_TOOL": false
  },

  // Files copied into containers (not mounted)
  "copy_files": ["~/.claude.json"],

  // Proxy for containers and image builds (empty inherits the daemon's own
  // environment, which is fixed when the daemon starts — these are re-read
  // per run)
  "proxies": {
    "http_proxy": "",
    "https_proxy": "",

    // Extra entries that bypass the proxy, added to loop's own bypasses. Name
    // every host reached by name: a hostname never matches a CIDR
    "no_proxy": []
  },

  // Container mounts
  "mounts": [
    "~/.claude:~/.claude",
    "~/.gitconfig:~/.gitconfig:ro",
    "~/.ssh:~/.ssh:ro",
    "~/.aws:~/.aws",
    "/var/run/docker.sock:/var/run/docker.sock",
    "~/.loop/.bashrc:~/.bashrc:ro",
    "loop-npmcache:~/.npm",
    "loop-uvcache:~/.local/share/uv",
    "loop-cache:~/.cache",
    "loop-gocache:/go",
    "loop-ollama:~/.ollama"
  ],

  // Task templates
  "task_templates": [
    {
      "name": "daily-summary",
      "description": "Generate a daily summary of completed tickets",
      "schedule": "0 17 * * *",
      "type": "cron",
      "prompt": "Generate a summary of all tickets closed today."
    },
    {
      "name": "heartbeat",
      "description": "Periodic health check",
      "schedule": "30m",
      "type": "interval",
      "prompt_path": "heartbeat.md",
      "auto_delete_sec": 60
    }
  ],

  // Prompt shortcuts (triggered via # in chat)
  "prompt_shortcuts": [
    {
      "name": "coverage",
      "description": "Run coverage check",
      "prompt": "Run make coverage-check and report the results"
    },
    {
      "name": "review",
      "description": "Review uncommitted and branch changes",
      "prompt_path": "review-code.md"
    }
  ],

  // Chat component templates (the chat_component MCP tool); math, canvas and react are built in
  "chat_components": [
    {
      "name": "reaction",
      "description": "A chemical reaction, balanced step by step"
    }
  ],

  // Workflows — declarative DAG pipelines
  "workflows": [],

  // Workflow concurrency limits (0 = unlimited)
  "workflow_concurrency": {
    "max_concurrent_runs": 0,
    "max_concurrent_nodes": 0
  },

  // Security gates umbrella. Both layers enabled by default with a baseline
  // deny-list; uncomment to extend. User rules append to the shipped baseline.
  //"gates": {
  //  //"rate_limits": { "pending": 30, "per_minute": 60, "total": 500 },
  //  //"audit":       { "retention_days": 30, "verbose": false },
  //
  //  // Kernel-level seccomp gate.
  //  //"agentgate": {
  //  //  "enabled": true,
  //  //  "default_decision": "allow",
  //  //  //"path_rules":    [ { "pattern": "/custom/socket", "decision": "deny" } ],
  //  //  //"command_rules": [ { "commands": ["curl"], "args_patterns": ["evil\\.com"], "decision": "deny" } ],
  //  //  //"file_rules":    [ { "paths": ["/project-secret/**"], "operations": ["read","write"], "decision": "deny" } ]
  //  //},
  //
  //  // Docker HTTP proxy (enabled automatically when agentgate.enabled). Replaces the
  //  // direct docker.sock bind with an in-container proxy that enforces per-method
  //  // and body-level rules.
  //  //"docker_proxy": {
  //  //  "enabled": true,
  //  //  "default_decision": "approve"
  //  //  //"http_rules": [ { "methods": ["POST"], "paths": ["^/my/route$"], "decision": "deny" } ]
  //  //}
  //}
}
```

---

## Project Example Config

```jsonc
{
  // Claude model override for this project
  //"claude_model": "claude-opus-5",

  // Claude binary path override
  //"claude_bin_path": "/usr/local/bin/claude",

  // Auth override (overrides global auth entirely)
  //"claude_code_oauth_token": "sk-ant-project-oauth-token",
  //"anthropic_api_key": "sk-ant-project-api-key",
  // Gateway for this project's Claude API calls (needs trust)
  //"anthropic_base_url": "https://llm-gateway.example.com",

  // Container overrides
  //"container_image": "loop-agent:latest",
  //"container_memory_mb": 2048,
  //"container_cpus": 2.0,
  // How long a Docker Shell pane off screen keeps a shell with nothing running; 0 = always
  //"shell_idle_sec": 1800,

  // Preserve MCP config files after container runs for debugging
  //"keep_mcp_configs": false,

  // Browser automation override
  //"browser": {
  //  "enabled": false,
  //  "chrome_image": "loop-chrome:latest",
  //  "persist_profile": true,
  //  "devtools": false,                 // cookie, header, NetLog, raw CDP and storage tools (Docker mode)
  //  "memory_mb": 2048,                  // memory cap per sidecar; 0 for no cap
  //  "cpus": 1.0,                        // CPU cap per sidecar, in cores; 0 for no cap
  //  "extensions": ["/Users/me/chrome-extensions/ublock"],
  //  "cookie_import": {
  //    "source": "chrome:Default",       // browser profile to import cookies from
  //    "domains": ["github.com"],        // cookie scopes to bring over
  //    "auto": false                     // re-import into every new sidecar
  //  }
  //},

  // GitHub override (per-project gh CLI account; mount_gh_config needs trust)
  //"github": {
  //  "gh_user": "",
  //  "mount_gh_config": false
  //},

  // GitLab override (needs trust)
  //"gitlab": {
  //  "glab_config_dir": "",
  //  "mount_glab_config": false
  //},

  // Memory config (paths appended to global; embeddings override global)
  //"memory": {
  //  "paths": ["./docs/architecture.md", "!./docs/wip"],
  //  "max_chunk_chars": 5000,
  //  "embeddings": { "provider": "ollama", "model": "nomic-embed-text" }
  //},

  // Files copied into containers (replaces global when set)
  //"copy_files": ["~/.claude.json"],

  // Project-specific MCP servers (merged with global; project overrides by name)
  //"mcp": {
  //  "servers": {
  //    "my-tool": {
  //      "command": "/path/to/binary",
  //      "args": ["--flag"],
  //      "env": { "API_KEY": "secret" }
  //    }
  //  }
  //},

  // Extra env vars (merged with global; project overrides by key)
  //"envs": {},

  // Project mounts (added to the global mounts; one at the same container
  // path replaces the global one; relative paths resolved to project dir)
  //"mounts": [
  //  "~/dev/shared-lib:~/dev/shared-lib:ro",
  //  "./fixtures:/fixtures:ro"
  //],
  // Make the mounts above replace the global list instead
  //"inherit_mounts": false,

  // Proxy for this project (replaces the global one when set)
  //"proxies": {
  //  "http_proxy": "http://127.0.0.1:3128",
  //  "https_proxy": "http://127.0.0.1:3128",
  //  // Extra no-proxy entries for this project (appended to the global list).
  //  // Name the compose services the agent talks to: a sibling reached as
  //  // http://my-service:8080 is matched by name, which no IP range covers.
  //  "no_proxy": ["my-service", "my-cache"]
  //},

  // Permissions override (replaces global permissions when set)
  //"permissions": {
  //  "owners":  { "users": [], "roles": [] },
  //  "members": { "users": [], "roles": [] }
  //},

  // Task templates (merged by name; project overrides global templates with same name)
  //"task_templates": [
  //  {
  //    "name": "daily-summary",
  //    "description": "Project-specific daily summary",
  //    "schedule": "0 18 * * *",
  //    "type": "cron",
  //    "prompt": "Summarize today's project activity"
  //  }
  //],

  // Prompt shortcuts (merged by name; project overrides global shortcuts with same name)
  //"prompt_shortcuts": [
  //  {
  //    "name": "lint",
  //    "description": "Run linter",
  //    "prompt": "Run make lint and fix any issues"
  //  }
  //],

  // Chat component templates (merged by name; project overrides global and built-in templates with same name)
  // Files load from .loop/components/<path>/, falling back to ~/.loop/components/<path>/
  //"chat_components": [
  //  {
  //    "name": "reaction",
  //    "description": "A chemical reaction, balanced step by step"
  //  }
  //],

  // Workflows (merged by name; project overrides global workflows with same name)
  //"workflows": [
  //  {
  //    "name": "code-review",
  //    "description": "Review branch changes",
  //    "nodes": [
  //      { "id": "diff", "type": "bash", "script": "git diff main...HEAD" },
  //      { "id": "review", "type": "prompt", "depends_on": ["diff"], "prompt": "Review:\n\n{{.NodeOutputs.diff}}" }
  //    ]
  //  }
  //],

  // Workflow concurrency limits (overrides global values)
  //"workflow_concurrency": {
  //  "max_concurrent_runs": 5,
  //  "max_concurrent_nodes": 10
  //},

  // Security gate rules for this project, applied once you trust the config.
  // Rules may use any decision (allow/deny/approve) and go after the global
  // denies, before the other global rules (first-match-wins). "enabled" and
  // "default_decision" are ignored: the global config decides.
  //"gates": {
  //  //"agentgate": {
  //  //  //"command_rules": [ { "commands": ["npm"], "args_patterns": ["^publish"], "decision": "deny" } ],
  //  //  //"file_rules":    [ { "paths": ["./secret-vault/**"], "operations": ["read"], "decision": "deny" } ]
  //  //  // Let aws and kubectl use the mounted ~/.aws and ~/.kube, and clean up
  //  //  // the cache temp files the AWS CLI renames into place:
  //  //  //"file_rules":    [
  //  //  //  { "paths": ["**/.aws/**", "**/.kube/**"], "operations": ["read", "write", "create"], "decision": "allow" },
  //  //  //  { "paths": ["**/.aws/**/tmp*.tmp"], "operations": ["delete"], "decision": "allow" }
  //  //  //]
  //  //},
  //
  //  //"docker_proxy": {
  //  //  //"http_rules": [ /* project-specific Docker API restrictions */ ]
  //  //}
  //}
}
```
