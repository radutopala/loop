---
title: Terminal WebSocket System
---
The terminal system provides interactive PTY sessions inside Docker containers or directly on the host machine, accessible via a WebSocket connection at `GET /api/ws/terminal`.

**Related docs:** [HTTP API](api.md) | [Events System](events.md)

---

## In the app

![A Chat Terminal split below a shell, resuming the channel's Claude session in the container](static/images/features/docker-agent-terminal.png)

Terminals open as panels in any layout (see [Layouts](layouts.md)). Each pane is one of:

- **Chat Terminal** — an interactive Claude session inside the channel's container. The open mode (**Resume** / **Fork** / **Fresh**) decides how it relates to the channel's stored session: *Resume* continues the same conversation in place, so you can talk to the very same agent straight from a terminal — no context lost.
- **Docker Shell** — a plain `/bin/bash` inside the container, for running commands next to the agent.
- **Host Shell** — a shell on your machine.

In a channel with [extra directories](editor.md#multi-root-file-tree), a Docker or Host Shell pane has a root picker in its header that picks which directory the shell opens in. Each pane keeps its pick, so after you switch channels or views it reattaches with the same root still selected.

The terminal WebSocket is owner-only: it needs the owner API token (see [Authentication](api.md#authentication)), and an agent container's token gets a 403. That's what keeps a host shell out of an agent's reach, since a host shell runs as you, outside any container.

### Idle Docker shells

A Docker Shell pane starts its shell as soon as it's on screen. A shell you leave, by going to another channel or tab, runs on and is there when you come back. Once it has been off screen for `shell_idle_sec` (default 1800, half an hour) with no input or output and nothing running in it, Loop closes it, so the channel's [container](containers.md) isn't kept running for an idle prompt. A background job, a stopped one, or a daemon you started counts as running, and keeps the shell.

Back on screen, the pane starts a new shell by itself, below the text the old one showed, and in the folder it was in. Its command history is there too (see [Shell History](#shell-history)). Variables and functions you set by hand are gone, and so is a command typed but not run. The old text is kept in the daemon's memory only, so it doesn't outlast a daemon restart.

Set `"shell_idle_sec": 0` to keep shells open, in the global config or a project's. Chat Terminals and Host Shells never close this way.

### Image paste

Paste an image into any terminal pane (⌘/Ctrl-V). Loop saves it under the workspace's `.loop/pastes/` directory and inserts the saved **absolute path** into the pane, so the in-pane Claude session (or shell) can read it. Same UX as the [chat input](chat.md#image-paste).

![Pasting an image into the Chat Terminal drops the saved file path into the prompt](static/images/features/terminal-image-paste.png)

### Continue

While a Chat Terminal pane's session is running, its footer has the same **»** button as the chat composer, next to the `#` prompt-shortcut picker. Clicking it types `continue` into the agent and presses Enter, so it carries on where it stopped. Shell panes don't run Claude, so they don't get it.

### Shell History

A channel's shells keep one history between them, in Loop's database, so ↑ and Ctrl-R find a command run in another pane, even one still open, or before a restart. Its threads and worktree threads share it, and so do its Docker and Host shells: ↑ in a Docker shell finds a command run in a Host shell, and back. Since a command from one often doesn't run in the other, [`shell_history.shared: false`](configuration.md#shell-history) keeps the Docker shells' history apart from the Host shells'; both kinds still keep their own commands, so turning it back on joins them again. The history goes when the channel is deleted.

- Each prompt stores the command just run and adds the ones the channel's other shells ran since. ↑ and Ctrl-R sync first too, at most once a second, so a command typed in one pane is a ↑ away in the next.
  - zsh syncs on ↑ only from an empty line, not while you walk the history or search for a typed prefix.
  - bash 3 (macOS's `/bin/bash`) can't sync from a key: there, the other shells' commands arrive at the next prompt. Press Enter on an empty line to fetch them.
- The history isn't kept in the project, so a command with a secret in it can't end up in a commit. A command starting with a space isn't kept when the shell ignores those (`HISTCONTROL=ignorespace` in bash, `HIST_IGNORE_SPACE` in zsh).
- [`shell_history`](configuration.md#shell-history) turns it off for Docker shells (`docker: false`) or Host shells (`host: false`): those keep their own history again, the container's going when the container does, and a Host shell's being your usual `~/.zsh_history` or `~/.bash_history`. A shell already open keeps what it loaded until it's reopened. `size` (default `10000`) is how many commands each kind of shell keeps; `0` turns both off.
- A shell loads the shared history at its first prompt, after your own startup files: until Loop answers, it keeps the history file they set. A Host shell opened outside a channel keeps its own history.
- A Docker shell's bash runs `loop history:init bash` from `/etc/loop/bashrc`, after your `.bashrc`. A Host shell's zsh reads your own `.zshenv`, `.zprofile` and `.zshrc` (from your `ZDOTDIR` too) through a startup dir Loop writes to `~/.loop/zsh/`, then loads the history; a Host shell's bash loads it from `PROMPT_COMMAND`. Both sync through [`POST /api/shell-history/sync`](api.md#post-apishell-historysync). Windows shells keep their own history.

---

## WebSocket Protocol

The terminal WebSocket uses a bidirectional JSON-based control protocol layered on top of the standard WebSocket framing:

- **Client to server:** JSON text frames (control messages)
- **Server to client:** JSON text frames (status messages) and binary frames (terminal output)

The WebSocket upgrader accepts all origins (`CheckOrigin` returns `true`).

---

## Client-to-Server Messages

All messages are JSON objects with a `type` field that determines the operation.

### `create`

Create a new terminal session. Detaches any currently attached session first.

```json
{
  "type": "create",
  "container_id": "abc123def",
  "channel_id": "chan_001",
  "cmd": ["/bin/bash", "-l"],
  "target": "agent",
  "rows": 24,
  "cols": 80,
  "open_mode": "fork",
  "terminal_id": "0123456789abcdef0123456789abcdef"
}
```

| Field          | Type     | Required | Description |
|----------------|----------|----------|-------------|
| `type`         | string   | yes      | Must be `"create"` |
| `container_id` | string   | no       | Docker container ID (for agent target) |
| `channel_id`   | string   | no       | Channel ID; used to resolve container via `ContainerFinder` |
| `cmd`          | string[] | no       | Command to execute; defaults to `/bin/sh`. Agent target only: a host session with a `cmd` is rejected |
| `target`       | string   | no       | `"host"`, `"chat"` or `"agent"` (default) |
| `rows`         | uint     | no       | Initial terminal rows; applied via resize after creation |
| `cols`         | uint     | no       | Initial terminal columns |
| `open_mode`    | string   | no       | Agent session boot mode: `"resume"`, `"fork"`, `"fresh"`. Empty preserves legacy auto-fork heuristic. |
| `terminal_id`  | string   | no       | ID the new session gets, picked by the client: 16 to 64 lowercase hex characters, otherwise `invalid_input`. Empty lets the server pick one |

With a `terminal_id` the client knows the session before it's `created`. An `attach` or `close` naming a session that's still starting, on any connection, waits for it. So a pane left while its container starts is back in the same shell when you return, with whatever you typed there already run.

**Agent target behavior:**
- If `container_id` is empty and `channel_id` is provided, resolves the container via `ContainerFinder.FindContainerByChannel`.
- Looks up the channel's `dir_path` and `session_id` from the database.
- `open_mode` selects how the channel's stored Claude session is consumed when launching the interactive command:
  - `"resume"` — resume the channel session in place (no fork). Falls back to a fresh session if the channel has no `session_id`.
  - `"fork"` — resume the channel session with the fork flag, so the new run gets its own session id. Auto-disabled (treated as `"resume"`) when the channel has no `session_id`.
  - `"fresh"` — ignore the stored `session_id` entirely; Claude starts a new conversation.
  - Empty / missing — preserves the legacy behavior: threads that share the parent's session set the fork flag automatically; channels resume in place.
  - Any mode that would resume falls back to a fresh session when the stored id's transcript is no longer on disk — resuming a pruned transcript kills the pane on launch. See [Pruned transcripts](sessions.md#pruned-transcripts).
- When no explicit `cmd` is given and a `cmdBuilder` is configured, sends the interactive Claude command as shell input after session creation.
- Maximum of 64 command arguments; empty arguments are rejected.

**Host target behavior:**
- Resolves the working directory from the channel's `dir_path`. Falls back to parent channel's `dir_path` for threads, then to `~/.loop/{channel_id}/work`, and finally to `$HOME`.
- Default shell: `$SHELL` env var, then `/bin/zsh` if available, then `/bin/sh`. On Windows: `$COMSPEC`, then `powershell.exe`, then `cmd.exe`.
- Default shell arguments: `-l` (login shell) on Unix; none on Windows.
- Always the user's shell: a `cmd` is rejected with `invalid_input`.

**Chat target behavior:**
- A shell in the container the channel's chat runs in, beside its agent, rather than in the shell container agent panes share. The UI opens it from the chat header's `shell` badge, as the Shell view; a fork or fresh side chat's header has one too, for a shell in the side chat's own container. The badge shows only while that container is running; a Shell view that opens while it isn't running says so, and starts its shell once the container does.
- Needs `channel_id`; the container is the channel's running chat (`loop-type=agent`) container. With none running, it's a `session_failed` error.
- Runs `cmd`, `/bin/bash` by default, and never boots Claude: the chat's agent already runs there.

---

### `attach`

Re-attach to an existing session. Provides ring buffer history replay.

```json
{
  "type": "attach",
  "session_id": "a1b2c3d4"
}
```

| Field        | Type   | Required | Description |
|--------------|--------|----------|-------------|
| `type`       | string | yes      | Must be `"attach"` |
| `session_id` | string | yes      | Session ID to attach to |
| `target`     | string | no       | `"agent"` (default), `"chat"` or `"host"`: the manager that owns the session |

**Behavior:**
- Detaches any currently attached session first.
- Attaches only through the `target` manager, the agent one if `target` is empty. A host session needs `"target": "host"`; any other value is an `invalid_input` error.
- A session still starting under its `terminal_id` is waited for.
- A Docker shell closed for being idle is started again, in the channel's container, under the same session ID. The reply is `attached`, as for a session that was there, or `session_failed`.
- On success, replays the ring buffer contents as binary output before streaming live output.

---

### `input`

Send user input to the active terminal session.

```json
{
  "type": "input",
  "data": "bHMgLWxhCg=="
}
```

| Field  | Type   | Required | Description |
|--------|--------|----------|-------------|
| `type` | string | yes      | Must be `"input"` |
| `data` | string | yes      | Base64-encoded input bytes |

**Errors:** Returns `no_session` if no active session; `invalid_input` if base64 decoding fails.

**Client keybindings (xterm.js renderer):**
- **Shift+Enter** in agent and host shell panes emits `\<CR>` (backslash + carriage return) via `input` instead of a plain `\r`. This matches Claude Code's `/terminal-setup` iTerm2 binding and bash readline line continuation, letting users compose multi-line prompts without submitting. A bare Enter still submits.
- **Clicked URLs** (via the xterm `WebLinksAddon`) route through `window.loopAPI.openExternal` in Electron, which calls `shell.openExternal` on the main process and opens the link in the OS default browser only. In a plain web browser, links fall back to `window.open(url, "_blank", "noopener,noreferrer")`. The Electron main process also denies `about:blank` and non-http(s) popups via `setWindowOpenHandler`, so links never spawn an in-app Loop window.

---

### `resize`

Resize the PTY of the active session.

```json
{
  "type": "resize",
  "rows": 40,
  "cols": 120
}
```

| Field  | Type | Required | Description |
|--------|------|----------|-------------|
| `type` | string | yes    | Must be `"resize"` |
| `rows` | uint | yes      | New terminal height |
| `cols` | uint | yes      | New terminal width |

**Errors:** Returns `no_session` if no active session; `missing_field` if rows or cols is 0.

---

### `stop`

Stop the active session and remove its container (agent sessions only). Used when shutting down a channel's terminal entirely.

```json
{
  "type": "stop",
  "session_id": "a1b2c3d4"
}
```

| Field        | Type   | Required | Description |
|--------------|--------|----------|-------------|
| `type`       | string | yes      | Must be `"stop"` |
| `session_id` | string | no       | Can target a detached session; defaults to current active session |

**Behavior:**
- Calls `StopSession` on the appropriate manager to close the exec connection.
- For agent sessions, removes the container via `ContainerStopper.ContainerRemove` so the channel list API reflects the updated state.
- For host sessions, skips container removal.
- A chat's own container is never removed: the chat still runs there. A `chat` session's process group is killed instead, which ends the shell.

---

### `close`

Close the exec session without removing the container. Used when closing an individual terminal pane while keeping the container alive.

```json
{
  "type": "close",
  "session_id": "a1b2c3d4"
}
```

| Field        | Type   | Required | Description |
|--------------|--------|----------|-------------|
| `type`       | string | yes      | Must be `"close"` |
| `session_id` | string | no       | Defaults to current active session |

**Response:** Sends a `stopped` status message.

---

### `kill`

Remove the container for a channel without requiring an active terminal session. Used when the terminal panel is closed and no panes are open.

```json
{
  "type": "kill",
  "channel_id": "chan_001"
}
```

| Field        | Type   | Required | Description |
|--------------|--------|----------|-------------|
| `type`       | string | yes      | Must be `"kill"` |
| `channel_id` | string | yes      | Channel whose container should be removed |

**Behavior:**
- If there is an active agent session, stops it first.
- Resolves the channel to a container via `ContainerFinder` and removes it.
- If no container is found, still reports success.
- Suppresses "already in progress" errors from concurrent removal.

---

## Server-to-Client Messages

### Status Messages (JSON text frames)

```json
{
  "type": "created",
  "session_id": "a1b2c3d4",
  "message": "",
  "error_code": ""
}
```

| Type       | Description |
|------------|-------------|
| `created`  | Session created successfully; includes `session_id` |
| `attached` | Session attached successfully; includes `session_id` |
| `error`    | Operation failed; includes `message` and `error_code` |
| `closed`   | Session output stream ended (exec process exited or done channel closed) |
| `stopped`  | Session explicitly stopped via `stop`, `close`, or `kill` message |

### Terminal Output (binary frames)

Raw PTY output is sent as WebSocket binary frames. The client should render these bytes in a terminal emulator (e.g., xterm.js).

---

## Error Codes

| Code              | Description |
|-------------------|-------------|
| `invalid_json`    | Could not parse the control message as JSON |
| `no_session`      | Operation requires an active session but none is attached |
| `missing_field`   | A required field is missing (e.g., `session_id`, `rows`, `cols`, `channel_id`) |
| `invalid_input`   | Input data is invalid (e.g., bad base64, empty command argument, too many args) |
| `session_failed`  | Session operation failed (container not found, exec error, etc.) |
| `session_gone`    | `attach` named a session the server no longer has, after a daemon restart say. The app starts a new session in the pane without showing an error |
| `unknown_message` | Unrecognized message type |

---

## Session Lifecycle

```
create ──> readLoop starts ──> fan-out to attached clients
                                    │
                              WS disconnect
                                    │
                              detachCurrent()
                              (session survives)
                                    │
                              WS reconnect
                                    │
                              attach ──> replay ring buffer ──> resume streaming
                                    │
                              explicit close/stop
                                    │
                              StopSession() ──> exec connection closed
                                              ──> all client channels closed
                                              ──> session removed from registry
```

1. **Create:** A new Docker exec (or host PTY) is started with a TTY. The session is registered in the manager and a read loop goroutine begins.
2. **Read loop:** Reads from the exec connection in 4096-byte chunks. Each chunk is written to the ring buffer and fanned out to all attached client channels (buffered, capacity 64). Slow consumers have output dropped with a warning log.
3. **Attach:** Registers a new client channel on the session. The ring buffer contents are replayed immediately, followed by live output streaming.
4. **Detach on WS close:** When the WebSocket disconnects, the session is detached (not stopped). The exec process and ring buffer continue running so the session can be reattached later.
5. **Reattach:** A new WebSocket connection can attach to the same session ID. The ring buffer provides the scrollback history. The app keeps each pane's session ID in `sessionStorage`, from the moment it asks for the session, so a reload reattaches too, and so does a pane left before its shell was ready.
6. **Kill on explicit close:** Only `stop`, `close`, or `kill` messages terminate the exec process. `StopSession` closes the exec connection, closes all client channels, and removes the session from the manager. For a Docker session, `close` first kills every process in the shell's session inside the container, its background jobs included.
7. **Reaping:** Every app window claims the sessions it holds, on tabs it isn't showing too, through [`POST /api/terminal/claims`](api.md#post-apiterminalclaims) once a minute. A session no client is attached to and no window has claimed for 5 minutes, one of a closed or crashed window say, is closed as `close` would close it. A session is never reaped while a client is attached, and a sweep gap far longer than a minute (the machine slept) counts every session as held.
8. **Closing idle shells:** The same sweep closes a [Docker Shell pane's shell](#idle-docker-shells) that no client is attached to, once it had no input or output for `shell_idle_sec` and a look at the container's `/proc` finds nothing running in it but the shell. The ring buffer's contents and the shell's folder are kept under the session ID, for the next `attach`, until a `close` or `stop` names it or no window has claimed it for 5 minutes.

---

## Docker Exec Sessions

![A Docker Shell pane in the container with the $ bash-shortcut picker open](static/images/features/docker-shell.png)

Managed by `DockerExecClient` which wraps the Docker SDK exec API.

- **ExecCreate:** Creates an exec process inside a running container with `Tty: true`, stdin/stdout/stderr attached. Runs as the host user (`$USER` env var) matching the container's non-root `agent` user. Default command is `/bin/sh`.
- **ExecAttach:** Attaches to the exec process and returns an `io.ReadWriteCloser` wrapping the Docker `HijackedResponse`. Reads use the buffered reader; writes go to the underlying connection.
- **ExecResize:** Changes PTY dimensions via the Docker exec resize API.

The `hijackedConn` adapter wraps the Docker SDK's `HijackedResponse` as a standard `io.ReadWriteCloser`.

---

## Host PTY Sessions

Managed by `HostExecClient` which runs shell processes directly on the host machine.

### Unix (Darwin/Linux)

Uses `creack/pty` to start processes with a pseudo-terminal:

- **ExecCreate:** Prepares the command with `Setsid: true` (new process group). Validates the command via `exec.LookPath`. When a session names a channel's [shell history](#shell-history), sets the shell to load it: `PROMPT_COMMAND` for bash, and for zsh a `ZDOTDIR` startup dir it writes first.
- **ExecAttach:** Starts the process via `pty.Start` and returns a `hostPTYConn` wrapping the PTY file descriptor.
- **ExecResize:** Uses `pty.Setsize` to change the PTY window size.
- **Cleanup (hostPTYConn.Close):**
  1. Sends `SIGHUP` to the process group (`syscall.Kill(-pid, SIGHUP)`)
  2. Waits up to 3 seconds for the process to exit
  3. If still running, sends `SIGKILL` to the process group
  4. Closes the PTY file descriptor
  5. Uses `sync.Once` to ensure cleanup runs exactly once

### Windows

Uses `UserExistsError/conpty` for Windows ConPTY support:

- **ExecCreate:** Builds a command line string with proper quoting. Validates via `exec.LookPath`.
- **ExecAttach:** Starts the process via `conpty.Start` with working directory and environment options. Requires Windows 10 1809+.
- **ExecResize:** Uses `conpty.Resize(width, height)` (note: width before height).
- **Cleanup (hostConPTYConn.Close):** Calls `conpty.Close` with `sync.Once`.

---

## Ring Buffer

`RingBuffer` is a fixed-size circular byte buffer used for terminal scrollback. Default size is **1 MB** (1,048,576 bytes).

- **Thread-safe:** All operations are protected by a `sync.Mutex`.
- **Circular writes:** When full, new data overwrites the oldest bytes. The write position wraps around.
- **History replay:** `Bytes()` returns all buffered data in chronological order, handling the wrap-around case.
- **Methods:** `Write(p []byte)`, `Bytes() []byte`, `Len() int`, `Reset()`.

When data larger than the buffer is written, only the last `size` bytes are kept.

---

## Session Registry

Sessions are stored in a `map[string]*Session` within the `Manager`, keyed by the `terminal_id` the client picked, or by a randomly generated 8-character hex ID (4 random bytes) when it named none.

The `ManagerAdapter` bridges the internal `terminal.Manager` to the `api.TerminalManager` interface:

- `CreateSession` creates the session, immediately attaches a client channel, and returns all fields decomposed.
- `AttachSession` re-attaches to an existing session and returns the output channel, history, and done channel.
- `DetachSession`, `SendInput`, `Resize`, `StopSession` delegate directly.

---

## Agent vs Host Terminal Differences

| Aspect | Agent (Docker) | Host |
|--------|---------------|------|
| Backend | Docker exec API | `creack/pty` (Unix) / ConPTY (Windows) |
| Container ID | Docker container ID | Working directory path |
| Default shell | `/bin/sh` | `$SHELL` / `/bin/zsh` / `/bin/sh` |
| Default args | none | `-l` (login shell) |
| Container removal | Yes (on `stop`/`kill`) | No |
| User | `$USER` env var | Current process user |
| Cleanup | Exec connection close | SIGHUP -> 3s -> SIGKILL |
| Interactive cmd | Auto-injects Claude command | None |

---

## Container Ensurer

The `ContainerFinder` interface resolves a `channel_id` (and optional `dir_path`) to a running Docker container ID. This allows the terminal handler to create sessions by channel rather than requiring the client to know the container ID.

The `ContainerStopper` interface removes containers by ID, used during `stop` and `kill` operations.

---

## Idle Timeout

Sessions can be configured with an idle timeout via `Manager.SetIdleTimeout`. When set, a timer resets on each output read. If no output is received within the timeout duration, the session automatically closes by closing the exec connection.
