---
title: Browser
---
Manages Chrome browser instances for screencast streaming and MCP browser automation tools. Supports two modes: Docker (headless Chrome container per channel) and Host (user's local Chrome).

![The agent driving a real Chrome through its browser tools — navigating a page and reading it back via the console](static/images/features/browser-agent.png)

**Packages:** `internal/browser`, `internal/api` (handler), `internal/mcpbrowser` (MCP server)

## Architecture

```
Frontend (Electron)
  BrowserPanel ─── useBrowserWs
    │ WS: start/stop/screencast/input     │ HTTP: /api/browser/action
    ▼                                     ▼
┌──────────────────────────────────────────────────┐
│  browser_handler.go                              │
│  WS handler + action dispatcher                  │
│  Mode switching (Docker ↔ Host pill)             │
│  Idle monitoring                                 │
├──────────────────────────────────────────────────┤
│  BrowserProvider          CDPManager             │
│  (lifecycle only)         (CDP state)            │
│  ├─ DockerProvider        ├─ One browser WS conn │
│  │  Container CRUD        ├─ activeClient (tab)  │
│  │  Port mapping          ├─ Tab tracking        │
│  └─ HostProvider          ├─ Pane counting       │
│     DevToolsActivePort    └─ Notifications       │
├──────────────────────────────────────────────────┤
│  CDPClient / CDPSession                          │
│  Per-target chromedp context                     │
│  Navigate, screencast, input, tabs, JS, etc.     │
└──────────────────────────────────────────────────┘
                      │
                      ▼
                Chrome (CDP)
                Docker: headless container per channel
                Host: user's Chrome via DevToolsActivePort
```

## Two Modes

### Docker Mode (default)
- Headless Chrome in a dedicated container per channel (`loop-chrome-{channelID}`)
- Its user agent is the one Chromium reports with a window, `Chrome/<major>.0.0.0` on Linux, not `HeadlessChrome`: people use this browser from the browser panel, and some sites turn a `HeadlessChrome` away even when the person answers their challenge. The client hints already name plain Chromium on Linux
- Container created on first browser pane open, idle-stopped after timeout
- CDP endpoint: `ws://127.0.0.1:{hostPort}` (random mapped port)
- All tabs shown in UI (only agent-tracked tabs)
- Persistent per-channel profile (see [Agent profile](#agent-profile))
- Downloads land where the agent can read them (see [Downloads](#downloads))

### Host Mode
- Connects to user's local Chrome via CDP
- Requires `chrome://inspect/#remote-debugging` enabled
- Discovery: reads `DevToolsActivePort` from Chrome's user data directory
- CDP endpoint: `ws://127.0.0.1:{port}/devtools/browser/{guid}`
- Only agent-created tabs shown (user's personal tabs hidden)
- Mode persisted per channel in localStorage
- The agent can reach every tab in that Chrome, hidden ones included, and every site you're signed in to. Don't keep a Loop web UI tab open there: its owner token gives a shell on your machine. See [Security Model](security.md#the-desktop-app).

### Mode Switching
- Frontend pill toggle sends `POST /api/browser/mode`
- WS "start" message includes `mode` field (restores mode after daemon restart)
- Each mode has its own `CDPManager` (keyed `channelID|mode`)
- Switching preserves both tab sets

## Agent profile

In Docker mode the sidecar runs Chromium against `--user-data-dir=/profile`, backed
by a Docker **named** volume `loop-chrome-profile-{sanitized-channel-id}`. Named
volumes are not removed by `RemoveOptions{RemoveVolumes: true}`, so the profile
survives the idle stop and the container removal that follow it. Cookies, logins
and site data therefore persist across sidecar restarts and daemon restarts.

This gives the agent a durable identity that is *its own*, isolated from the
user's real Chrome profile — the thing Host mode cannot offer. The intended flow
is: the agent hits a login wall, calls `AskUserQuestion`, the channel parks, the
user signs in by driving the same tab through the browser pane, and answers. Every
later run reuses that session.

The volume is per channel, not shared with its threads: a channel and its threads
can run sidecars concurrently, and two Chromium processes on one `--user-data-dir`
collide on the profile singleton lock.

- Toggle with `browser.persist_profile` (default `true`). With it off, Chromium
  falls back to a throwaway in-container profile and nothing is mounted.
- **Reset profile** in the browser pane (`POST /api/browser/profile/reset`) stops
  the sidecar, removes the container and deletes the volume. It is docker-mode
  only — host mode returns `409`, since that profile belongs to the user.
- Deleting a channel removes its profile volume too; nothing else collects them.
- Chromium migrates a profile forward on upgrade but refuses to start on one
  written by a *newer* Chromium. That only comes up if `browser.chrome_image` is
  pinned back to an older tag — **Reset profile** is the recovery path.

## Importing cookies from your own browser

A fresh sidecar profile is signed out of everything. **Import cookies** in the
browser pane copies cookies out of the browser you already use — Chrome, Edge or
Firefox — so pages the agent opens are already authenticated, without anyone
driving a login form through the screencast.

The promises the dialog makes are the feature's boundaries:

- **Cookies only.** Passwords, autofill, history and bookmarks are never read.
- **You choose the sites.** Nothing is imported that was not ticked.
- **Nothing leaves this computer.** The values go straight from the local
  profile into the local sidecar. The import never logs them, returns them or
  writes them into loop's own storage. Once they are in the sidecar the agent
  uses them as any page would, and with [`browser.devtools`](#devtools-tools) on
  it can also read their values.

### The site picker

The second step lists one row per **cookie scope** — the cookie's own
`host_key` — folded under the parent scope it sits beneath. A site's session is
usually split across several: the cookies that sign you in tend to sit on the
parent scope, while the subdomain an app is served from holds that app's own
cookies and nothing that authenticates. Ticking the parent takes every scope
under it; expanding the row picks them one at a time. Either way a tick grants
exactly the scopes printed, and the import sends those scopes, not the group.

The parent is only ever another scope from the same jar, so no public suffix
list is involved and no group is invented: a site whose parent is a public
suffix stands alone, because nothing sets cookies there — browsers refuse to.

**Nothing is checked when the dialog opens.** Every scope that crosses into the
sidecar is one the user picked out by name, and the search box is there to find
it. Rows come sorted by cookie count, busiest first.

The picker used to guess instead: it classified mailboxes, banks and identity
providers from a built-in list, left those unchecked, and ticked everything
else. That default was the problem — a site no list had heard of went over
without being asked, and no list closes that set. Starting empty closes it.

**Select all** reaches every row, because there is no longer a class of row it
steps around. Clearing clears everything.

### Where the data lives

Nowhere. loop stores the chosen **domain list**, never the cookies: values are
re-read from the live browser on every import. A domain list is not a
credential, and rotating a session in Chrome means the next import picks up the
new value instead of replaying a stale one.

The panel remembers the last profile and selection client-side. To have the
import replay into every new sidecar unattended, put it in config:

```json
"browser": {
  "cookie_import": {
    "source": "chrome:Default",
    "domains": ["github.com", "example.com"],
    "auto": true
  }
}
```

`auto` is off by default: moving credentials around while nobody is watching
deserves an explicit opt-in. When it is on, the import runs once per freshly
connected sidecar, and any failure is a warning — a cookie problem never stops
the browser from starting.

### Limits

- **macOS only** for Chrome and Edge. Their cookie values are encrypted with a
  key held in the login Keychain, and reading it shells out to
  `/usr/bin/security`, which makes macOS show its own consent prompt: an
  OS-level gate loop cannot fake or bypass. Linux (libsecret) and Windows
  (DPAPI) return a clear "unsupported on this platform" rather than silently
  importing nothing. Firefox stores cookies in the clear and works anywhere.
- **Safari is not offered.** Its store is a proprietary binary format behind TCC.
- **Docker mode only.** Host mode already uses your own profile, cookies
  included, so both endpoints return `409` there.
- **Session cookies are skipped.** They are meaningless outside the browser
  session that owns them.
- The daemon must be running as a **host binary** to see your profile
  directories at all. A daemon inside a container reports no browsers found.
- Cookies are installed over CDP (`Storage.setCookies`), browser-wide, so Chrome
  writes them into the persistent profile volume itself — loop never touches the
  profile's files. With `browser.persist_profile` off there is nothing to
  persist into, and the import lasts only as long as the sidecar.

`GET /api/browser/cookies/sources` lists the profiles and their scopes (this is
the call that triggers the Keychain prompt);
`POST /api/browser/cookies/import` `{channel_id, source, domains[]}` performs
the import.

## Extensions

Chromium in the sidecar runs `--headless=new`, which supports extensions — but
loop starts it with `--disable-extensions` unless `browser.extensions` is set.

The list holds **host directories, each containing an unpacked extension's
`manifest.json`**. Every entry is bind-mounted read-only into the sidecar and
handed to Chrome via `--load-extension`:

```json
"browser": {
  "extensions": ["/Users/me/chrome-extensions/ublock"]
}
```

Unpacked directories are the only route that works here. The Chrome Web Store's
"Add to Chrome" ends in a native confirmation bubble and `chrome://extensions`'
"Load unpacked" opens a native file picker; neither is part of the page, and the
screencast only streams the page — so neither can be driven from the browser
pane. A Web Store extension has to be unpacked to a directory on the host first.

Notes:

- Changing the list takes effect on the next sidecar start (**Reset profile**, or
  let it idle out), not on a running one.
- Order matters and is worth keeping stable: an unpacked extension's ID is
  derived from its path, and paths are assigned by position.
- `--disable-extensions` moved out of the image's entrypoint into the sidecar's
  args, because Chrome has no switch that undoes it — `--enable-extensions`
  alongside it still leaves extensions off. An install whose chrome image
  predates that change ignores the setting until the image is rebuilt, which
  happens automatically on the next loop version bump (see below) or immediately
  with `make docker-build`.

## Chrome image freshness

The sidecar image (`browser.chrome_image`, default `loop-chrome:latest`) is built
from `chrome.Dockerfile` at daemon start and stamped with `loop.version` /
`loop.built_at` labels. It is rebuilt when it is missing, unlabelled, or labelled
with a different loop version — so upgrading loop also pulls in the current
Chromium instead of freezing whatever Alpine shipped on the day of first install.

The rebuild uses `docker build --pull --no-cache`. Both flags are required:
`apk add --no-cache` only keeps apk's index out of the layer, and Alpine ships
Chromium patches into the branch repo without always republishing the base image,
so a cached or `--pull`-only build would silently re-tag the same old browser. The
image is a single `RUN`, so this costs a package re-download on version change
only, in the background. `make docker-build` is the manual escape hatch.

Dev builds (`dev`, `-g…`, `-dirty` versions) never trigger the version check —
the image is only built when it is missing.

## BrowserProvider

Thin interface for Chrome lifecycle — 6 methods, no CDP state.

```go
type BrowserProvider interface {
    EnsureBrowser(ctx, channelID, containerID) error
    StopBrowser(ctx, channelID) error
    IsRunning(ctx, channelID) bool
    GetCDPEndpoint(channelID) string
    GetContainerID(channelID) (string, bool)
    IsHostMode() bool
    RemoveProfile(ctx, channelID) error
}
```

### DockerProvider
- Creates/reuses Chrome containers with `docker create` + `docker start`
- Mounts the per-channel profile volume and passes `--user-data-dir`
- `RemoveProfile` deletes that volume
- Discovers mapped host port via `ContainerInspect`
- Reachability check via TCP dial (no `/json` HTTP API)

### HostProvider
- Discovers Chrome via `DevToolsActivePort` file
- Falls back to TCP dial on configured port
- `StopBrowser` clears session state only (does not kill Chrome)
- `RemoveProfile` is a no-op — the profile is the user's own

## CDPManager

Manages a single browser-level CDP connection and per-tab contexts. One CDPManager per `(channelID, mode)` pair.

### Connection Model

```
Connect() ──► cdpFactory (NewCDPClient)
                  │
                  ▼
              One WebSocket to Chrome browser endpoint
                  │
GetOrCreate() ──► NewContextForTarget(targetID)
                  │ (Target.attachToTarget over same WS)
                  ▼
              One CDPSession per tab (cached)
```

- `Connect()` creates the initial connection via factory (with retries for Docker)
- `GetOrCreate(targetID)` attaches a child context from the initial connection via `NewContextForTarget` the first time a tab is asked for — no new WebSocket dial, no Chrome permission prompt
- One client per tab, reused on every later switch and let go when the tab closes. A second session can't be released while its tab lives: cancelling an attached chromedp context closes the tab

### Key Methods

| Method | Description |
|--------|-------------|
| `Connect(ctx)` | Initial CDP connection with retries |
| `GetOrCreate(targetID)` | Fresh context for target via existing WS |
| `ActiveClient()` | Current tab's CDPSession |
| `SwitchActive(targetID)` | Set active target ID |
| `TrackTab/UntrackTab` | Tab order management |
| `NotifyTargetSwitch/TabAdded/TabRemoved` | WS handler notifications |
| `PaneConnected/PaneDisconnected` | Pane count for idle monitoring |

## CDPClient (CDPSession interface)

Wraps a chromedp context attached to a single page target.

### Construction

```go
// Initial connection (used by CDPManager.Connect):
client, err := NewCDPClient(ctx, wsURL, logger, opts...)

// Child context for different target (used by CDPManager.GetOrCreate):
child, err := client.NewContextForTarget(targetID)
// Uses Target.attachToTarget over same browser WS — no new dial
```

### Operations

| Category | Methods |
|----------|---------|
| Navigation | `Navigate`, `Reload`, `GoBack`, `GoForward`, `GetPageInfo` |
| Screencast | `StartScreencast`, `StopScreencast`, `ResetScreencast` |
| Screenshots | `Screenshot` |
| Input | `MouseClick`, `MouseMove`, `MouseScroll`, `MouseDown`, `MouseUp`, `KeyPress`, `TypeText`, `InsertText` |
| Clipboard | `ReadSelection` |
| Accessibility | `GetElementRefs`, `ClickRef`, `ScrollIntoView` |
| Tabs | `ListTabs`, `NewTab`, `CloseTab`, `SwitchTarget` |
| JavaScript | `EvaluateJS` |
| Capture | `EnableConsoleCapture`, `EnableNetworkCapture` |
| Window | `ResizeWindow` |

## Clipboard

The sidecar has its own clipboard, inside the container, that the host cannot
read or write. Copy and paste in the browser pane therefore go over the
WebSocket rather than through the OS.

- **Paste** — the panel intercepts <kbd>Ctrl/Cmd</kbd>+<kbd>V</kbd>, reads the
  host clipboard with `navigator.clipboard.readText()` and sends
  `{"input_type": "paste", "text": ...}`. The handler calls `InsertText`, which
  maps to CDP `Input.insertText` — one shot, not a key event per character.
- **Copy** — <kbd>Ctrl/Cmd</kbd>+<kbd>C</kbd> sends `{"input_type": "copy"}`.
  The handler calls `ReadSelection` and replies with a `clipboard` message that
  the panel writes to the host clipboard. <kbd>Ctrl/Cmd</kbd>+<kbd>X</kbd> does
  the same and then dispatches the real key event so the page performs the cut.
- **Other shortcuts** — every other key event carries a `modifiers` bitmask
  (Alt=1, Ctrl=2, Meta=4, Shift=8). The sidecar runs Linux, so a macOS
  <kbd>Cmd</kbd> is sent as Ctrl.

`KeyPress` also sets `code` and the virtual key code, and — for keys that
produce input, currently only <kbd>Enter</kbd> — the `text` field. Chrome raises
`keydown` without `text`, but never generates the char event, so an Enter
missing it submits a form yet fails to insert a newline in a textarea. Text is
suppressed when a non-Shift modifier is held, so <kbd>Ctrl</kbd>+<kbd>Enter</kbd>
stays a shortcut instead of typing a newline.

## Downloads

In Docker mode the browser downloads by default. When the daemon connects to
the sidecar, it sends CDP `Browser.setDownloadBehavior` with `allow` and
`/downloads`, which applies to every tab in that Chrome, including tabs opened
later.

- On the host, `/downloads` is `<LoopDir>/downloads/<channel>`. The daemon
  creates it before it starts the sidecar and binds it there read-write.
- The agent container mounts the same dir read-only at the same host path, so
  the agent reads a file by the path `list_downloads` gives it.
- `list_downloads` lists the files with their full paths and sizes. Chrome
  writes a file as `<name>.crdownload` until it is complete, and the tool shows
  those as still downloading.
- Files stay until you delete them. The dir isn't cleared when the sidecar
  stops.
- A sidecar created before downloads were on has no `/downloads` mount, and
  Chrome would save into the container's own filesystem. The daemon removes
  such a container instead of starting it again, and creates a new one. Logins
  survive, since the profile is a named volume.

Host mode is left alone: your own Chrome saves downloads wherever it is set to,
which the agent can't see, and `list_downloads` says so. `loop mcp-host-browser`
has no `list_downloads` tool.

## Uploads

`upload_file` takes paths on the agent's machine and either a ref or a CSS
`selector`. The ref is the file input, or the button or label that opens it.
`selector` is for an input `find_elements` doesn't list, since pages often hide it
behind a styled button. From the element at the ref's center point, or the one
the selector matches, the tool takes the input itself, the one a label points
at, or the nearest one inside an ancestor. It reads the files (20 MB in all at most), sends them
base64-encoded in one `evaluate_js` script, sets them on the input through a
`DataTransfer` and fires `input` and `change`, as a real pick would. It refuses
several files for an input without `multiple`.

The files travel inside the script because in Docker mode Chrome runs in its
own container and can't read the agent's paths, which CDP
`DOM.setFileInputFiles` would need.

### File choosers in the pane

Every tab the daemon attaches to runs CDP
`Page.setInterceptFileChooserDialog`, so a click on a file input opens no
native picker in Chrome. Chrome sends `Page.fileChooserOpened` instead, and the
daemon keeps that chooser for the tab and tells the panes about it (WebSocket
`file_chooser`, and on a reconnect `start` sends it again).

The pane then shows a bar above the page. Choose files... opens the picker on
your own machine (browsers only open one after a click, so the pane can't open
it on its own), and you can also drop files on the bar. Cancel, or Escape,
cancels the pick. The pane reads the files (20 MB in all at most, checked again
by the daemon) and sends them base64-encoded in `file_chooser_answer`; an empty
list is a cancel. The daemon resolves the input from the chooser's backend
node, sets the files through a `DataTransfer` and fires `input` and `change`,
or `cancel` for a cancel, then tells every pane `file_chooser_closed`.

An agent should not click a file input: the chooser waits for a person at the
pane. `upload_file` sets the files directly instead.

## MCP Browser Tools

### Proxy Mode (agent containers)
Agent containers run `loop mcp-browser` which proxies all tool calls via `POST /api/browser/action` to the host. The handler routes through CDPManager.

### Direct Mode (standalone)
`loop mcp-host-browser` connects directly to Chrome via CDPClient (no CDPManager). Auto-discovers Chrome's DevTools endpoint via the `DevToolsActivePort` file. Can be used as a standalone MCP server for any Claude Code session:

```json
{
  "mcpServers": {
    "browser": {
      "command": "loop",
      "args": ["mcp-host-browser"]
    }
  }
}
```

Requires `chrome://inspect/#remote-debugging` enabled in Chrome.

### Available Tools
`navigate`, `find_elements`, `computer`, `form_input`, `upload_file`, `screenshot`, `save_screenshot`, `reload`, `evaluate`, `list_tabs`, `new_tab`, `switch_tab`, `close_tab`, `page_info`, `get_page_text`, `read_console_messages`, `read_network_requests`, `resize_window`, `list_downloads` (proxy mode only)

`evaluate` awaits a promise, so `fetch("/api").then(r => r.json())` returns the data itself.

With `browser.devtools` on, proxy mode adds the [DevTools tools](#devtools-tools).

### Pointing and scrolling
`computer` targets an element by `ref` from `find_elements`, or a point by `x` and `y`. It also takes the point as `coordinate`, `[x, y]` (or the string `"[x, y]"`), and `left_click` as another name for `click`, as agents used to computer-use tools send them. `scroll` takes `delta_x`/`delta_y` in CSS pixels (positive scrolls right/down), or `direction` (`up`, `down`, `left`, `right`) with `amount` in notches of 100 pixels; with neither it scrolls down 3 notches.

A ref outside the viewport is scrolled into it before `computer`, `form_input` or `upload_file` acts on it. `form_input` on a `<select>` picks the option whose value or text matches, and fires `input` and `change` as a user's pick would; a select inside a cross-origin frame is typed into instead.

### Waiting for a page
Pages that build their content with script after loading can be read too early. `navigate`, `screenshot`, `save_screenshot` and `computer` take `wait_for_selector` and/or `wait_for_text`, with `wait_timeout_ms` (default 10000, max 60000). The tool polls the page every 250 ms through `evaluate_js` until it matches, and fails with a timeout error if it never does. `computer` waits after acting, except for `wait` and `screenshot`, which wait first; `computer` `wait` without either pauses for `duration` ms.

### Full-page screenshots
`screenshot`, `save_screenshot` and `computer` `screenshot` capture the viewport. With `full_page: true` they capture the whole page beyond it: `screenshot` and `computer` down to 8000 pixels, `save_screenshot` down to 16384. When a page is taller than that, the reply gives its height and says how much the screenshot shows. Only the page's own scroll counts: a page that scrolls inside an inner panel comes out viewport-sized.

### Tabs
`list_tabs` numbers the tabs `[1]`, `[2]`, …; `switch_tab` and `close_tab` take that number as `index`, or the tab's `target_id` (also accepted as `tab_id`). `switch_tab` also brings the tab to the front in Chrome, since Chrome throttles a tab in the background.

The Docker sidecar starts Chrome with `--disable-background-timer-throttling`, `--disable-renderer-backgrounding` and `--disable-backgrounding-occluded-windows`, so pages keep running their timers and rendering when nobody looks at them.

### Daemon restarts
The container's tools reach Chrome through the Loop daemon. While the daemon is down they fail with a message saying so.

The daemon stops the Docker sidecars when it exits, and Chrome comes back on `about:blank`, so it first writes down each channel's tabs in `~/.loop/browser-tabs/<channel>.json`: their URLs, titles and which one was active, leaving out blank tabs. The next time that channel's browser connects, whether from the pane or an agent's tool, the tabs open again in the same order and the one that was active comes back to the front. The list is used once and then deleted.

- A browser that already shows a page is left as it is: the daemon died without stopping its sidecar, so the tabs are still there.
- The first tab loads into the tab Chrome came up with; past 3 seconds it goes on loading in the background.
- A signed-in Loop UI link is never reopened.
- Host mode is the user's own Chrome, so nothing is saved for it. Neither is a browser stopped for being idle.

## DevTools tools

`"browser": {"devtools": true}` gives the agent tools for debugging what a page's own JavaScript can't see. It is off by default because they return secrets: every cookie in the agent's browser, `HttpOnly` ones included, and the headers that carry them. A project's config can turn it on only once you trust it. Docker mode only: in Host mode the tools refuse, as that browser is your own.

| Tool | What it does |
|------|--------------|
| `get_cookies` | Cookies with their value, domain, path, expiry, flags and partition key, filtered by `url`, `domain` or `name` |
| `set_cookies` | Sets cookies, `HttpOnly` and partitioned ones included |
| `network_log` | Records requests from every tab, frame and worker with the headers as sent and received, `Cookie` and `Set-Cookie` included. `op`: `start`, `read` (filter with `url_pattern` and `header_pattern`), `body` for one response's body, `stop` |
| `net_export` | Records Chrome's NetLog. `op`: `start`, then `stop`, which saves the file in the channel's [downloads dir](#downloads) and returns its path |
| `cdp_send` | Sends any CDP command to the active tab, another `target`, or the whole `browser` |
| `cdp_events` | Reads the events of domains enabled with `cdp_send`, such as `Page.enable`; the last 1000 are kept |
| `storage` | Reads and changes `localStorage` and `sessionStorage`, and lists, reads and empties IndexedDB stores |

`navigate` also opens `chrome://net-export`, `chrome://net-internals` and `chrome://inspect`.

Good to know:

- **Network log:** it keeps the last 1000 requests, and each hop of a redirect is an entry of its own. The first request of a tab opened straight on a URL can be missed, so open `about:blank` and then navigate. Chrome keeps response bodies only for a while, and `stop` drops them.
- **NetLog:** it also covers requests the browser makes for itself, which the network log may not show. The file is in Chrome's trace format (`{"traceEvents": [...]}`): it opens in Perfetto or `chrome://tracing`, not in the NetLog viewer. Chrome leaves cookie values out of it, but keeps full URLs and custom headers, which can hold tokens: treat the file as a secret.
- **Storage:** the site has to be open in the active tab, as the page or a frame. CDP can't write IndexedDB records; `evaluate` can.
- The tools use a CDP connection of their own, so a domain an agent turns on or off doesn't affect the browser pane.

## Idle Monitoring

`Server.RunBrowserIdleMonitor(ctx, timeout)` — single goroutine checks all CDPManagers. When a CDPManager has no connected panes and exceeds the timeout:
- CDPManager is closed (CDP connections cleaned up)
- For Docker mode: container is stopped and removed

## Last Tab Close

When the last tab is closed, a replacement `about:blank` tab is created **before** closing the old one (the active CDP client's context dies with the closed tab).

## Related Docs

- [Containers](containers.md) — Docker container lifecycle
- [Desktop App](desktop-app.md) — Electron architecture
