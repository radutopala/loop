---
title: Code Editor Panel
---
The editor panel provides a full-featured code editor with a file tree sidebar, multi-tab interface, and syntax highlighting. It uses CodeMirror 6 with a Darcula (dark) theme and communicates with the Go backend API for all file operations.

Related docs: [Layouts](layouts.md) | [Desktop App](desktop-app.md)

---

## Architecture

The `EditorPanel` component (`src/components/panels/EditorPanel.tsx`) combines:
- A resizable **file tree sidebar** on the left
- A **tab bar** for open files
- A **CodeMirror 6 editor** for the active file
- An optional **markdown preview** pane for `.md`/`.mdx` files
- An **HTML preview** for `.html`/`.htm` files, with a switch to the source

All file I/O goes through the backend REST API (`/api/channels/{id}/files`, `/api/channels/{id}/file`), not direct filesystem access. This ensures path traversal protection, Docker container support, and compatibility with browser development mode.

---

## CodeMirror 6 Configuration

### Theme

The editor uses a custom **Darcula** dark theme:

- Font: JetBrains Mono (loaded via `@fontsource/jetbrains-mono`), 13px
- Background: `colors.sidebar` (`#171717`)
- Text: `#a9b7c6`
- Caret: `#bbbbbb`
- Selection: `#214283`
- Active line: `rgba(255,255,255,0.04)`
- Matching bracket: `#3b514d` background, `#ffef28` text
- Gutter: same background as editor, `#606366` text
- Active gutter line: `colors.selectedBg` background

The highlight style covers keywords (`#cc7832`), strings (`#6a8759`), numbers (`#6897bb`), comments (`#808080` italic), doc comments (`#629755` italic), function names (`#ffc66d`), types (`#ffc66d`), properties (`#9876aa`), and more.

### Extensions

| Extension | Purpose |
|-----------|---------|
| `lineNumbers()` | Line number gutter |
| `highlightActiveLine()` | Highlights the current line |
| `highlightActiveLineGutter()` | Highlights the gutter for the current line |
| `drawSelection()` | Custom selection rendering |
| `EditorView.lineWrapping` | Soft line wrapping |
| `bracketMatching()` | Matching bracket highlighting |
| `foldGutter()` | Code folding controls in gutter |
| `gitChangeGutter` | VCS change bars in the gutter — added/modified/deleted lines vs git HEAD (see [VCS Change Markers](#vcs-change-markers)) |
| `history()` | Undo/redo |
| `search({ top: true })` | Search panel at the top |
| Language extension | Syntax-specific highlighting (see below) |

---

## Language Support

Language extensions are selected based on the file's name:

| Extensions | Language |
|------------|----------|
| `.js`, `.jsx`, `.mjs`, `.cjs` | JavaScript |
| `.ts`, `.mts`, `.cts`, `.tsx` | TypeScript (with JSX for `.tsx`) |
| `.go` | Go |
| `.py`, `.pyi` | Python |
| `.json`, `.jsonl` | JSON |
| `.md`, `.mdx` | Markdown |
| `.css`, `.scss` | CSS |
| `.html`, `.htm`, `.svg` | HTML |
| `.yaml`, `.yml` | YAML |
| `.rs` | Rust |
| `.sql` | SQL |
| `.toml` | TOML |
| `.sh`, `.bash`, `.zsh`, `.bashrc`, `.bash_profile`, `.zshrc`, `.zprofile`, `.profile` | Shell |
| `Dockerfile`, `Containerfile`, `Dockerfile.*`, `*.Dockerfile`, `.containerfile` | Dockerfile |
| `.feature` | Gherkin |
| `.blood` | Blood |

A file whose name doesn't say, such as a script with no extension, is highlighted from its `#!` line: `sh`, `bash`, `zsh`, `ksh` and `dash` as Shell, `python` as Python and `node` as JavaScript, named directly or through `env` (`#!/usr/bin/env bash`). Other files are opened without syntax highlighting.

---

## Code Intelligence

Go, Python, Rust, TypeScript and JavaScript files get go-to-definition, references, hover, completion, signature help and diagnostics from a language server. Blood files get go-to-definition, hover and diagnostics, which is what its server offers:

| Language | Server | In the base image |
|----------|--------|-------------------|
| Blood | `blood lsp` | No: a project's image installs it |
| Go | `gopls` | Yes |
| Python | `basedpyright-langserver` | Yes |
| Rust | `rust-analyzer` | No: a project's image installs it |
| TypeScript, JavaScript | `tsgo` (TypeScript 7, the native compiler) | Yes |

One `tsgo` serves the `.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs` and `.cjs` files; it reads the project's `tsconfig.json` or `jsconfig.json`. It is installed apart from the project's own `tsc`, which it doesn't replace. It reports a file's diagnostics only when asked, so the editor asks once the file opens and after each edit.

`basedpyright` checks in pyright's `standard` mode, which the editor sets when the server starts, not in its own stricter default, which warns wherever a type is `Any` or unknown. A project chooses another mode with `typeCheckingMode` in its `pyrightconfig.json` or `[tool.basedpyright]` in its `pyproject.toml`, which wins over the editor's.

Rust isn't in the base image: `rust-analyzer` needs the toolchain, `cargo` and the standard library's sources, about a gigabyte. A Rust project adds them in its [custom image](containers.md#custom-project-images), `.loop/container/Dockerfile`:

```dockerfile
FROM loop-agent:latest
ENV RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo PATH=/usr/local/cargo/bin:$PATH
RUN curl -fsSL https://sh.rustup.rs | sh -s -- -y --no-modify-path --profile minimal \
        --component rust-src,rust-analyzer \
    && chmod -R a+rwX "$RUSTUP_HOME" "$CARGO_HOME"
```

`rust-analyzer` runs as your user, not root, so the directories are left writable: `cargo` writes the crates it downloads there.

Blood isn't in the base image either. A Blood project adds the toolchain, and Clang, which `blood` needs to build and run programs:

```dockerfile
FROM loop-agent:latest
ENV PATH=/usr/local/blood/bin:$PATH
RUN apt-get update && apt-get install -y --no-install-recommends clang \
    && rm -rf /var/lib/apt/lists/* \
    && curl -fsSL https://blood-lang.org/install.sh | sh -s -- --root /usr/local/blood
```

The server runs in the channel's shell container, the one the terminal uses, built from the project's image. It runs in the channel's directory, which the container mounts at the same path, so it sees the project's toolchain, modules and virtualenv as the agent does. The project's [extra directories](#multi-root-file-tree) are folders of its workspace too, so a file in any of the channel's roots gets code intelligence, with that directory's own configuration (a `pyrightconfig.json`, for example). `blood lsp` reads only the project at its root, so it's rooted at the open file's instead: the nearest directory above it with a `workspace.blood`, else with a `package.blood`, and one server runs per project. It also misses changes on disk, and has no answers at all when it starts while a file in the project has a syntax error, so the editor has it read the project again when a definition or hover comes back empty (for hovers, at most every 10 seconds). The editor talks to it over [`GET /api/channels/{id}/lsp?language=`](api.md#get-apichannelsidlsplanguage), a WebSocket carrying one JSON-RPC message per text frame; the daemon tells it about files changed on disk under the channel's directory and its extra directories, so a module created after the server started resolves without a restart.

- **Starting:** a server starts when the editor first shows a file in its language, and runs while an editor pane for the channel is open. It holds the shell container like a terminal pane does: a closed terminal doesn't remove the container while a server runs in it.
- **While it's busy:** a spinner at the end of the tab bar shows while the server starts, which includes starting the shell container, and while it reports work, such as loading packages or indexing. Hovering over it says which.
- **Going to a definition:** a definition in another project file opens in a tab. A definition outside the project, in the Go root or the module cache for example, opens read-only, read from the shell container. When the server has none, a "No definition found" note shows at the cursor; `blood lsp` has none for the standard library.
- **When it stops:** a line above the editor says so when the project's image doesn't have the server, or when the server stopped, with **Restart** for the latter.
- **Resources:** each server is a process in the shell container, using its CPU and memory. `gopls`, `rust-analyzer` and `tsgo` load the whole workspace when they start, which takes a while, and `tsgo` a lot of memory, on a big project.

Renaming a symbol isn't offered: the editor only holds the open files, so a rename would miss the others.

[`GET /api/channels/{id}/lsp/status`](api.md#get-apichannelsidlspstatus) reports, for each language, `available`, `not_installed`, `disabled` (the config turns it off) or `unknown` (no shell container runs yet to look in).

---

## File Tree Sidebar

![The Editor layout: file tree, code editor, host shell, and chat side by side](static/images/features/editor.png)

### Layout

The sidebar occupies the left side of the editor panel with:

| Property | Value |
|----------|-------|
| Default width | 280px |
| Minimum width | 120px |
| Maximum width | 500px |
| Persisted in | `localStorage` key `loop-editor-tree-width` |

### Header

The tree header contains:
- **"FILES" label** -- uppercase, dimmed
- **Follow active file button** (target icon) -- when on, the tree opens the folders of the active tab's file and scrolls to it on every tab switch. It's on by default and set by [`editor.follow_active_file`](#editor-settings) in the global or project config. A click overrides it for this channel only (each thread and worktree thread is a channel of its own), kept in the browser's storage; clicking back to the config's value drops the override, so the config applies again. The hover tip says where the value comes from: the default, the global config, the project config, or this channel
- **Collapse all button** -- folds every open folder, leaving the roots open
- **Refresh button** -- reloads the root and all expanded directories, and re-reads the currently open file from disk
- **New file button** (`+`) -- opens an inline input for creating a new file
- **Add directory button** (desktop app) -- adds another folder as a root of the channel's workspace

The toolbar buttons explain themselves in a hover tip; they have no native tooltip, which shows late or not at all.

A file or directory whose name runs past the edge of the tree shows its full name in a hover tip. Names that fit show none.

### Search

The search input under the header (`Search files and directories`) finds entries by name across every root of the tree, the same fuzzy match as the chat's `@` picker (`GET /api/channels/{id}/files/search?dirs=1`). While it holds a query, results replace the tree: each shows its name and its folder, with the root's name when there is more than one root.

- **Click** opens a file in a preview tab; **double-click** (or Cmd/Ctrl+Enter) pins it
- **A directory** closes the search onto the tree, with that directory and the ones above it expanded, selected and scrolled into view
- **ArrowUp / ArrowDown** move through the results; **Enter** opens the highlighted one
- **Escape** clears the query and brings the tree back

### Search in File Contents

The lines button beside the search input switches it to searching inside the files (`GET /api/channels/{id}/files/grep`), across every root. Two more toggles show beside it: **`.*`** reads the query as a regular expression and **`Aa`** matches case; both are off by default (a literal, case-insensitive match). The search runs a moment after the last keystroke, from two characters on.

Results replace the tree, grouped by file: the file's name, its folder (with the root's name when there is more than one) and how many lines match, then each matching line with its number and the match highlighted.

- **Click** a line to open its file in a preview tab with the cursor on that line; **double-click** pins the tab
- **ArrowUp / ArrowDown** move through the lines; **Enter** opens the highlighted one
- **Escape** clears the query; the button again goes back to the name search

The daemon searches with [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`) when it's on the host's `PATH`, and with a built-in walk otherwise. Either way it skips what the name search skips (`.git`, `node_modules`, `vendor` and the like, `.gitignore`d paths and the [`search_exclude`](#editor-settings) globs), hidden files and binary files. It returns at most 200 files, 50 lines per file and 2000 lines in all; when a cap cuts the results short, the summary under them says so.

### Directory Listing

Files are fetched from the API (`GET /api/channels/{id}/files?path=<dir>`). The root directory (`.`) is loaded on mount.

- **Directories** show a chevron icon that rotates on expand/collapse
- **Clicking a directory** toggles its expanded state and lazy-loads its contents if not yet fetched
- **Files** display with their name; clicking opens them in a tab
- **Coming back** to a channel, the tree shows the same folders open and is scrolled where you left it. With [follow active file](#header) on, the open file is in view too, unless its folder is closed. Closing a search also returns the tree to its place
- The tree tracks expanded directories in a `Set<string>` and directory contents in a `Map<string, FileEntry[]>`

### Git Status Marks

Rows in a git repository show their state, from `GET /api/channels/{id}/files/git-status`. The tree asks every root when it shows, then every 5 seconds, and shortly after a listing changes (a file made, moved or deleted).

| Mark | Colour | Meaning |
|------|--------|---------|
| `M` | yellow | Modified |
| `R` | yellow | Renamed |
| `A` | green | Added to the index |
| `U` | green | Untracked |
| `D` | red | Deleted |
| `C` | red | Conflicted (unmerged) |

A file's name takes its mark's colour, with the letter after it; the letter's hover tip says what it means. A folder with a change somewhere below it shows a small dot. A file or folder git ignores shows in grey, without a letter. Inside a folder git reports whole (untracked or ignored), every row takes the folder's mark. A root outside git shows no marks.

### Drag and Drop

- **Within a root**, dragging a file or folder onto a folder moves it there (as Rename does: open tabs, unsaved edits and expanded folders follow it). Dropped on a file, it lands in the file's folder; on a root, at the root's top.
- **Onto another root**, or with **Alt** held, it copies instead, as Copy and Paste do, with the same ` copy` names when one is taken.
- **From Finder** (or any file manager), dropped files and folders upload into the folder via `POST /api/channels/{id}/file/upload`, folders with everything in them, empty ones too. A top-level name already taken there gets ` copy`, ` copy 2` and so on; nothing is overwritten.

The folder a drop would land in is outlined while dragging. A folder can't move into one of its own folders; a drop where the item already is does nothing.

### Right-Click Context Menu

Right-clicking a file or directory opens a context menu with:

| Item | Available On | Action |
|------|-------------|--------|
| Copy relative path | File, Directory | Copies relative path to clipboard |
| Copy absolute path | File, Directory | Copies `dirPath + "/" + relativePath` to clipboard |
| Open host terminal here | File, Directory | Takes the channel's host shell to the directory (the file's directory, for a file) with `cd`, and shows it. With no host shell running, a Shell pane opens beside the tree and starts there. |
| Open Docker terminal here | File, Directory | The same for a Docker shell, in the channel's container, where the workspace sits at the same paths as on the host |
| Reveal in Finder | File, Directory (desktop app) | Shows it selected in Finder |
| New file here | Directory only | Opens inline input prefilled with directory path |
| New directory here | Directory only | Opens inline input prefilled with directory path; creates via `POST /api/channels/{id}/dir` which supports nested creation (`MkdirAll`) |
| Copy | File, Directory (not a root) | Remembers the entry for Paste. Cmd/Ctrl+C on the focused tree row does the same (text selected in the tree still copies as text). |
| Paste | Anything, once something is copied | Copies what Copy picked into the directory or root (beside the file, for a file) via `POST /api/channels/{id}/file/copy`, across roots too. A directory is copied with everything in it. A name already taken there gets ` copy`, then ` copy 2` and so on, before the extension (`main copy.txt`). The tree opens onto the copy. Cmd/Ctrl+V on the focused tree row does the same. What was copied stays picked, so it can be pasted again. |
| Rename | File, Directory (not a root) | Opens an inline input holding the relative path, with the name (without its extension) selected. Enter renames or moves it within its root (`POST /api/channels/{id}/file/rename`); a path into another folder moves it. Open tabs, unsaved edits, expanded folders and the selection follow the new path. A name that's taken fails inline (`<name> already exists`). Escape cancels. |
| Delete | File, Directory (not a root) | Asks first in a Yes / No bubble under the menu item (`Delete <name>?`, or `Delete <name> and everything in it?` for a directory); Yes deletes via API, No keeps it, Escape closes the menu. For directories, uses recursive removal (`RemoveAll`). Closes any open tabs whose paths fall within a deleted directory. |

### Multi-Root File Tree

When a project has extra directories configured (via Settings or `.loop/config.json` → `extra_dirs`), the file tree displays multiple roots. Each root appears as a top-level entry labeled with its directory name. File operations within each root use the corresponding `root` query parameter index (0 for the primary directory, 1+ for extras).

Only the primary root starts expanded; extra roots start collapsed and list their entries when expanded.

This is useful for multi-root projects where related code lives in separate directories — for example, a backend service and a shared library, or a monorepo with multiple packages.

**Worktree threads** inherit the parent channel's roots. A worktree thread has its own working directory, but its file tree is resolved with a three-layer merge (global → parent → worktree), so it shows the worktree dir plus the parent channel's configured `extra_dirs` (and the parent project dir itself) — the same roots the agent container gets, not just the worktree's own directory.

### Resize Handle

A 4px-wide handle on the right edge of the tree allows horizontal resizing:
- Cursor changes to `col-resize` on hover
- Drag updates width live (clamped to min/max)
- Final width is saved to `localStorage`
- `user-select: none` is applied during resize to prevent text selection

---

## Tab System

### Opening Tabs

- Clicking a file in the tree opens it in a new tab (or switches to it if already open)
- Tabs are displayed horizontally above the editor
- The active tab is highlighted

### Dirty Tracking

- Any edit marks the tab as dirty (tracked in `dirtyTabs` Set)
- Dirty tabs show a dot indicator next to the filename
- The `dirtyContentRef` Map caches unsaved content in memory so it survives tab switches without triggering auto-save

### Closing Tabs

- Each tab has a close button
- Closing the active tab auto-selects the adjacent tab
- If auto-save is enabled, the file is saved before closing
- Dirty content cache is cleared for the closed tab

### Tab Context Menu

Right-clicking a tab opens a menu for that tab:

| Item | Action |
|------|--------|
| Close | Closes the tab, as its close button does |
| Close others | Closes every other tab |
| Close to the right | Closes the tabs after it in the strip |
| Close saved | Closes every tab without unsaved changes |
| Pin tab | On the preview tab: keeps it open when another file opens, as a double-click does |
| Unpin tab | On a clean pinned tab, with preview tabs on: makes it the preview tab, so the next file opened replaces it; the previous preview tab closes |
| Reveal in tree | Makes the tab active, opens its file's folders in the tree and scrolls to it |
| Copy relative path / Copy absolute path | Copies the file's path to the clipboard |

The bulk closes keep tabs with unsaved changes, and tabs whose file was deleted on disk, since closing them would lose what only the tab holds. An item that would close nothing is left out of the menu.

### Persistence

Tab state (open tabs, selected tab and the preview tab) is persisted in `localStorage`:
- Key: `loop-editor-tabs` (standalone) or `loop-layout-editor-tabs` (embedded in layout)
- Format: `Record<channelId, { tabs: string[]; selected: string | null; preview?: string | null }>`
- The preview tab comes back as a preview tab, so the next file opened with a click still replaces it
- Saved on every tab open, close, or switch

Each open tab also keeps its view, so it opens where it was left after a tab switch, a channel switch, or a reload from disk:
- Key: `loop-editor-tab-views`
- Format: `Record<channelId, Record<pathKey, { anchor; head; top }>>` (the cursor and the first visible line, as document offsets)
- Entries for closed tabs are dropped

The tab strip scrolls the active tab into view when it changes, when tabs open or close, and when the strip or its tabs resize, so coming back to a channel shows the selected tab.

---

## Auto-Save on Blur

Auto-save is controlled by the `editor.auto_save_on_blur` setting (default: `false`, configurable in [Settings](settings.md) and per project; see [Editor Settings](#editor-settings)). The memory editor, which belongs to no project, reads the global value.

### Behavior

| Trigger | Action |
|---------|--------|
| Window blur | If auto-save enabled, saves all dirty tabs |
| Tab switch | If auto-save enabled, saves the current tab; otherwise, caches content in `dirtyContentRef` |
| Tab close | If auto-save enabled, saves before closing |
| Component unmount | If auto-save enabled, saves all dirty tabs |

### The `autoSaveOnBlurRef` Pattern

The auto-save setting can change at any time. To avoid stale closures in cleanup functions and callbacks, the setting is stored in a `useRef` (`autoSaveOnBlurRef`) that is updated on every render. Cleanup functions and event handlers read from the ref instead of the state value.

### Live Reload From Disk

Open tabs follow changes made outside the editor, whoever makes them: an agent's `Edit`/`Write`, a shell command, another channel's agent or another program. The editor keeps a WebSocket to [`GET /api/channels/{id}/files/watch`](api.md#get-apichannelsidfileswatch) that watches the open tabs and, while a file tree is on screen, its expanded directories.

- **A changed file** is read again. If its bytes match what the editor last read or saved, nothing happens (so a save's own echo is a no-op). A tab without unsaved edits is replaced and marked with a dot until it's viewed; a tab with unsaved edits keeps them and shows a "This file changed on disk" banner to Replace or Keep mine.
- **Compare** in that banner shows the unsaved edits against the disk version, inline: the disk text in red above the lines that differ. Each change has **Use disk** (take the disk text for it) and **Keep mine**; edits made while comparing keep the disk version pending. **Keep this** keeps the result, **Replace** takes the whole disk version, and saving writes the result and ends the comparison. **Hide diff** closes it with the banner still up.
- **A deleted file** stays open with its last content. Its tab name is struck through and a "This file was deleted on disk" banner offers Restore, which writes the content back (as does Cmd/Ctrl+S), or Close. Save on blur never recreates a deleted file.
- **A changed directory** (an entry added, removed or renamed) is listed again, if it's still expanded.
- **Window focus** re-reads the active tab the same way, as a fallback for changes the watcher missed.
- **Very large directories** aren't watched once a connection reaches its [watch budget](api.md#get-apichannelsidfileswatch). On macOS every entry of a watched directory holds a file descriptor, so an expanded directory with tens of thousands of files would otherwise hold that many. Open tabs in such a directory are watched one by one; the tree there doesn't refresh live.

---

## Dirty Content Cache

The `dirtyContentRef` is a `Map<string, string>` that stores unsaved editor content in memory.

**Purpose:** When switching tabs, if a file has been edited but not saved (and auto-save is disabled), the unsaved content must be preserved. Since CodeMirror creates a new editor state on tab switch, the dirty content is snapshot into this map before switching away and restored when switching back.

**Lifecycle:**
1. On tab switch away: if dirty, snapshot `view.state.doc.toString()` into the map
2. On tab switch to: if the path exists in the map, use cached content instead of fetching from disk
3. On save: remove the path from the map
4. On tab close: remove the path from the map

---

## File Operations

All operations go through the Go backend API for security.

| Operation | API | Notes |
|-----------|-----|-------|
| List directory | `GET /api/channels/{id}/files?path=<dir>` | Returns `FileEntry[]` with name, type, size |
| Read file | `GET /api/channels/{id}/file?path=<path>` | Returns text content; images, videos and PDFs as raw bytes with their MIME type; `X-File-Binary: true` header for other binary files |
| Save file | `PUT /api/channels/{id}/file?path=<path>` | Body is raw file content. Appends trailing newline if missing. |
| Delete file | `DELETE /api/channels/{id}/file?path=<path>` | Removes file from disk |
| Rename / move | `POST /api/channels/{id}/file/rename?path=<from>&to=<to>` | Within one root; `409` when `to` exists |
| Copy | `POST /api/channels/{id}/file/copy?path=<from>&to=<to>&to_root=<n>` | Recursive for directories; across roots with `to_root`; `409` when `to` exists |
| Create file | `PUT` with empty body | Same as save with empty content |
| Read lines | `GET /api/channels/{id}/file/lines?path=<path>&start=<n>&count=<n>` | Lines of a file too large for `/file`, or a binary file's strings with `view=strings`; see [Large files](#large-files) |
| Search lines | `GET /api/channels/{id}/file/search?path=<path>&q=<q>&from=<n>` | The next line of the whole file that matches |
| Read bytes | `GET /api/channels/{id}/file/bytes?path=<path>&offset=<n>&count=<n>` | A binary file's bytes, for the hex view |
| Search bytes | `GET /api/channels/{id}/file/bytesearch?path=<path>&q=<q>&from=<n>` | The next offset of a binary file that matches text or hex bytes |
| Export PDF | `POST /api/pdf` | Body `{"name", "html"}`, at most 32 MiB; streams `application/pdf` as an attachment named `<name>.pdf`. `502` with the reason when printing fails, `501` without Docker. Owner only; see [Markdown preview](#markdown-preview) |

### Binary File Detection

The backend checks the first 512 bytes for null bytes. If detected, the response includes `X-File-Binary: true` header and the editor shows the file in the read-only [hex view](#binary-files) instead of attempting to render it as text. A binary file in an agent container still shows a "Binary file" message.

### Large files

A text file over 5 MB is too large for `/file` (`413`). The editor shows it read-only, a few thousand lines at a time, and reads more as you scroll up or down:

- **Lines:** `GET /api/channels/{id}/file/lines` returns `count` lines (default 2000, at most 20000) from line `start` (0-based), with the file's size and its exact line count. The first read of a file indexes its line starts; later reads seek, so the count is exact even for multi-GB files. A line longer than 1 MB is cut short, and the header says "long lines cut short".
- **Line numbers** are the file's own. The scrollbar beside the view covers the whole file: press or drag to go anywhere in it.
- **Go to line** in the header jumps to a line.
- **Search** (Cmd/Ctrl+F) first finds in the loaded lines, then asks the daemon (`GET /api/channels/{id}/file/search`) for the next or previous match in the whole file, wrapping past its end. Regular expression, match case and whole word work as in any tab. A search stops after 10 seconds, and the status says the line it got to; searching again goes on from there.

The view follows changes to the file on disk, reading again where it was.

### Binary files

A binary file opens in the **Hex** view, with a **Hex / Strings** switch in the header.

A SQLite file (`.db`, `.sqlite`, `.sqlite3`, `.db3`) also gets an **Open in Database** button there, which opens it in the [Database panel](database.md). A CSV or TSV file gets the same button over the top right of its text, or in the header of the [large file](#large-files) view. The Files panel's right-click menu has the same item.

- **Hex:** a row for every 16 bytes, with the offset, the bytes in hex and their ASCII (`GET /api/channels/{id}/file/bytes`, up to 1 MiB a read). **Go to offset (hex)** jumps to a byte. Search runs from the cursor over the whole file (`GET /api/channels/{id}/file/bytesearch`) and selects the match's bytes. Pairs of hex digits separated by spaces (`de ad be ef`), or `0x` followed by them (`0xdeadbeef`), search for those bytes; anything else searches for its text, ignoring ASCII case unless match case is on.
- **Strings:** every run of 4 or more printable ASCII characters, one per line, as `strings` prints them (`file/lines` and `file/search` with `view=strings`). Search, go to line and the scrollbar work as for [large files](#large-files).

### Image Files

For files whose extension is `.png`, `.jpg`/`.jpeg`, `.gif`, or `.webp`, the backend skips the binary header and returns the raw bytes with a real `image/*` `Content-Type` (see [API: `GET /api/channels/{id}/file`](api.md#get-apichannelsidfile)). In the editor, `useEditorState` recognises the extension at every fetch site — initial mount, tab switch, refresh tree, window focus, and agent-driven refresh — and skips the text fetch entirely. Instead it exposes an `imageURL` pointing back at the same endpoint; `CodeEditor` renders it as `<img src={imageURL}>` (centered, `object-fit: contain`, scrollable container) in place of the CodeMirror surface.

The URL carries an `imageVersionRef` cache-buster (`?t=<n>`). It starts at the time the pane opened, so a reopened pane never reuses an earlier one's URLs. It bumps when an open media file changes on disk (also one in a background tab), when the window regains focus, and on the manual refresh button — forcing the browser to re-fetch even though the URL would otherwise be byte-identical. `imageURL` is cleared on close or when switching to a non-image tab so the placeholder slot doesn't leak across tabs.

Pairs with [Chat: Paste Images](chat.md#paste-images) — pasted images land under `.loop/pastes/` and their path renders as a clickable [file link](chat.md#file-links); clicking opens this image tab.

### Video Files

`.mp4`, `.webm` and `.mov` files follow the same URL-backed path as images and render as a `<video controls>` player. The backend streams them with `Range` support so the player can seek.

### PDF Files

`.pdf` files also take the URL-backed path, but `CodeEditor` hands the URL to `PdfViewer`, a pdf.js ([`pdfjs-dist`](https://github.com/mozilla/pdf.js)) viewer loaded with `React.lazy` so pdf.js stays out of the main bundle until the first PDF tab opens. The backend streams PDFs like videos, so they aren't subject to the 5MB cap below.

- **Pages:** stacked vertically on a scrollable pane. Each page renders to a canvas only while it's near the viewport and frees its bitmap when scrolled far away, so long documents stay light. Canvases render at the screen's pixel ratio, capped at pdf.js's 2²⁵-pixel limit per page.
- **Text:** a pdf.js text layer sits over each canvas, so page text can be selected and copied.
- **Toolbar:** zoom out / zoom in (steps 25%–400%), **Fit width** (the default, re-fitting as the pane resizes), and a `Page N / M` indicator that follows the scroll position. Ctrl/Cmd + wheel (and trackpad pinch) zooms too.
- **Refresh:** the same `imageVersionRef` cache-buster as images. When the file changes, the viewer reloads it and keeps the previous render on screen until the new one is ready.
- Password-protected PDFs aren't supported; the viewer shows an error instead.

### Maximum File Size

The backend enforces a **5MB** maximum file size (`maxFileSize = 5 * 1024 * 1024`). Files exceeding this limit return an error. The editor displays file sizes formatted as B, KB, or MB.

### Path Validation

The Go backend's `validateFilePath()` function rejects:
- Empty paths
- Absolute paths (starting with `/`)
- Path traversal (`..` segments)
- Symlinks that escape the project root directory

---

## Markdown Preview

For `.md` and `.mdx` files, the editor shows a split view with:
- CodeMirror editor on the left
- Rendered HTML preview on the right (using the `marked` library)

The preview updates with a 300ms debounce after each edit. Each heading gets GitHub's id: its text lowercased, without punctuation, spaces as hyphens, and `-1`, `-2` on repeats. So `[Report](#monthly-report-december-2026)` reaches `# Monthly report, December 2026`. As on GitHub, the rendered ids and their links carry a `user-content-` prefix, so a document's id can't clash with the app's. A click on such a link scrolls the preview, and in the exported PDF it jumps to the heading's page. An **Edit / Split / Preview** switch in the tab bar picks the editor only, both side by side (the default), or the preview only. The Markdown and HTML modes are each remembered per channel, so they survive switching channels.

**PDF**, next to the switch (`data-testid="export-pdf"`), exports the rendered preview, unsaved edits included, as a PDF download named after the Markdown file. The editor posts the preview's HTML to `POST /api/pdf`; the daemon prints it in a headless Chrome and streams the PDF back as it's made. The pages are A4 and light whatever the app's theme, with the file's name at the top of each page, the export's date at the bottom left and the page number out of the total (`2/5`) at the bottom right. The button reads **PDF…** while an export runs; if one fails, it turns red and its tooltip says why. Large files, shown a window of lines at a time, have no preview and so no PDF.

The Chrome is a sidecar of the daemon's own, `loop-pdf`, from the [`browser.chrome_image`](configuration.md) image, so a channel's browser pane is never touched. It starts on the first export, which takes a couple of seconds more, and is removed after 5 minutes without one, and when the daemon stops. It prints with scripts off and every request the page makes refused, so an export fetches nothing: images in the PDF are the ones inlined as `data:` URLs, and any other image prints as a broken one.

---

## HTML Preview

`.html` and `.htm` files open rendered, with a **Source / Split / Preview** switch in the tab bar (`data-testid="preview-mode-{editor,both,preview}"`). HTML files default to **Preview**; markdown and HTML each remember their own mode.

- **Rendering:** the editor buffer is shown in an `<iframe sandbox="allow-scripts" srcdoc>` (`data-testid="html-preview"`), updated with the same 300ms debounce as markdown, so unsaved edits show up live. Without `allow-same-origin` the page runs in an opaque origin: its scripts run, but they can't reach the app's DOM, storage or API.
- **Relative assets:** `htmlPreview.ts` injects a `<base href>` pointing at the file's directory on [`GET /api/channels/{id}/raw/{root}/{path...}`](api.md#get-apichannelsidrawrootpath), so `css/style.css` or `img/logo.png` load from disk. A page that declares its own `<base>` keeps it.
- **In-page links:** with a `<base>`, `#section` links would navigate the frame to the base URL, so a small injected script turns them into in-page scrolls.
- There's no scroll sync between source and preview; the frame's opaque origin rules it out.

---

## VCS Change Markers

Git change markers highlight uncommitted edits to the open file (relative to git `HEAD`), in two places:

### Gutter Stripe

A thin per-line bar in the rightmost gutter column (hugging the code) marks each changed line:

| Marker | Meaning |
|--------|---------|
| Green bar | Added line |
| Blue bar | Modified line |
| Grey triangle | Lines were deleted at this point |

### Overview Ruler

A 10px full-height strip to the right of the editor (`data-testid="git-overview-ruler"`) maps **every** change onto the whole document — a bird's-eye view of all changes regardless of scroll position. Consecutive same-kind lines are coalesced into one proportional block. Clicking anywhere on the ruler jumps the editor to the corresponding line. The ruler is hidden when the file has no uncommitted changes, and in markdown or HTML preview-only mode.

### Data Source

Markers are derived client-side from the channel's unified diff (`GET /api/channels/{id}/diff` — the same patch the [Git panel](git.md) renders), combining staged, unstaged, and untracked hunks. They refresh on file open, save, agent edit (`tool.use` for `Write`/`Edit`/`MultiEdit`), and window focus — so they reflect the on-disk (last-saved) state versus `HEAD`, not live per-keystroke edits.

The gutter extension and its `StateField` live in `editorGitGutter.ts`; the overview ruler is `editorGitOverview.tsx`. Both share a single source of truth for the bar colours (`gitGutterColors`), which the editor theme also consumes so the colours track the active palette.

### Diff Against HEAD

The diff button to the right of the tab strip (`data-testid="editor-diff-head"`) shows the whole file against its committed version, in the same inline view as [Compare](#live-reload-from-disk): HEAD's text in red above the lines that differ. Unlike the markers, it covers unsaved edits too, since it compares the editor's text, not the file on disk. HEAD's version is read once, when the diff opens (`GET /api/channels/{id}/file?ref=HEAD`).

- Each change has **Revert** (take HEAD's text for it) and **Keep**; a revert is an edit like any other, saved with Cmd/Ctrl+S
- **Hide diff** in the banner, the button again, or switching tabs closes it
- While a disk-change Compare is open, it takes the editor's diff view and the button is hidden; binary files don't have it either
- A file HEAD doesn't have (new, or outside a git repository) shows a notice instead

---

## Format on Save

With format on save on, saving a file in the editor (Cmd/Ctrl+S, save on blur, or a save while comparing) runs the first configured formatter whose glob matches it, and writes what the formatter prints. It's off by default, and set per project or globally under [`editor`](#editor-settings).

```json
"editor": {
  "format_on_save": true,
  "formatters": [
    { "glob": "*.go", "command": "gofmt" },
    { "glob": "*.{ts,tsx,js,json,css,md}", "command": "npx --no-install prettier --stdin-filepath {file}" }
  ]
}
```

- **The command** runs on the host through `sh -c`, in the file's root directory. It reads the content on stdin and prints the formatted content on stdout; `{file}` is replaced by the file's absolute path, shell-quoted, for formatters that pick their settings by file name. It has 15 seconds.
- **A glob** matches the file's name (`*.go`), or its root-relative path when it holds a `/` (`web/*.ts`); a `*` doesn't cross a `/`. Braces list alternatives: `*.{ts,tsx}`.
- **The order:** the project's formatters are tried before the global ones, each list in order; the first match runs, and a file nothing matches is saved as it is.
- **The editor** gets the formatted text back in the save's response and puts it in the tab with the cursor kept where it was, as long as nothing was typed while the save ran. The tab's agent-edit dot isn't set by the save's own write.
- **A formatter that fails**, times out or prints nothing leaves the file saved as typed, and a notice over the editor says why (`Saved without formatting: gofmt failed: …`). The next save that formats, or the notice's ×, clears it.

The daemon decides whether to format: the editor always asks (`PUT /api/channels/{id}/file?format=1`), so a config change applies on the next save. The agent's own writes, and other API clients, aren't formatted.

A project config's `editor.formatters` runs commands on the host, so like `mounts` it needs the owner's [trust](configuration.md#project-config-trust) before it applies; until then the trusted version's formatters (or none) are used.

---

## Editor Settings

The `editor` section of the global config (`~/.loop/config.json`) and of a project's `.loop/config.json`:

| Key | Default | Description |
|-----|---------|-------------|
| `follow_active_file` | `true` | The file tree reveals the active tab's file on every tab switch. The tree's [toggle](#header) overrides it per channel. |
| `format_on_save` | `false` | Saving a file in the editor runs its [formatter](#format-on-save). |
| `formatters` | `[]` | `{ "glob", "command" }` pairs, tried in order, the project's before the global ones. Trusted in a project config. |
| `tab_size` | `4` | How wide a tab shows, and how many spaces an indent is (1 to 16). |
| `insert_spaces` | `true` | **Tab** and auto-indent insert spaces; `false` inserts a tab. |
| `trim_trailing_whitespace` | `false` | Saving strips spaces and tabs from the end of each line (a `\r` before the newline stays). |
| `insert_final_newline` | `false` | Saving ends a non-empty file with a newline. |
| `search_exclude` | `[]` | Globs the [name](#search) and [content](#search-in-file-contents) searches skip, on top of `.gitignore`. Each matches a file or directory name, or the root-relative path when it holds a `/`; braces list alternatives. A project's add to the global ones. |
| `auto_save_on_blur` | `false` | The open tabs [save](#auto-save-on-blur) when the window loses focus. |
| `preview_tabs` | `true` | A click opens a file in a preview tab, which the next file opened replaces; a double-click or an edit keeps it. Off, every file opens in its own tab. |
| `code_intelligence` | `true` | Run [language servers](#code-intelligence) for the editor. |
| `language_servers` | `{}` | Per language (`blood`, `go`, `python`, `rust`, `typescript`: TypeScript and JavaScript), `false` turns its server off while `code_intelligence` is on. A project's entries go over the global ones, language by language. |

The save cleanups run in the daemon before the formatter, on the editor's saves only; when they change the file, the editor shows the saved content. A project sets each flag and `tab_size` over the global value; a key it leaves out inherits it. The daemon reports the result, with the layer each value came from, at `GET /api/channels/{id}/editor-config`, which the editor reads on open and on window focus.

---

## Keyboard Shortcuts

| Shortcut | Context | Action |
|----------|---------|--------|
| `Cmd+S` / `Ctrl+S` | Editor focused or window-level | Save the active file immediately |
| `Cmd+F` / `Ctrl+F` | Editor focused | Open the search panel |
| `Cmd+H` / `Ctrl+H` | Editor focused (via search keymap) | Open search and replace |
| `Cmd+G` / `Ctrl+G` | Search panel open | Find next match |
| Fold/unfold shortcuts | Editor focused (via fold keymap) | Collapse/expand code blocks |
| `Tab` | Editor focused | Insert indentation (`indentWithTab`) |
| `Cmd+Z` / `Ctrl+Z` | Editor focused | Undo |
| `Cmd+Shift+Z` / `Ctrl+Y` | Editor focused | Redo |
| `F12`, `Cmd+B` / `Ctrl+B`, `Cmd`-click / `Ctrl`-click | [Code intelligence](#code-intelligence) | Go to the definition |
| `Shift+F12`, `Alt+F7` | Code intelligence | List the references (`Escape` closes the list) |
| `Ctrl+Space` | Code intelligence | Complete |
| `Cmd+Alt+Left` / `Ctrl+Alt+Left`, mouse back button | Editor focused | Go back to where the last jump left from |
| `Cmd+Alt+Right` / `Ctrl+Alt+Right`, mouse forward button | Editor focused | Go forward again |

### Editor Context Menu

Right-clicking inside the CodeMirror editor area opens a custom context menu with:

| Item | Condition | Action |
|------|-----------|--------|
| Copy | Text selected | Copy selection to clipboard |
| Cut | Text selected | Copy and remove selection |
| Select All | Always | Select entire document |
| Find... | Always | Open the search panel |
| Ask the agent about this | Text selected | Send the selection, with its file and lines, to the chat |

## Walkthroughs

An agent's `ui_walkthrough` walks you through code or text: each step highlights lines of a file, with the agent's explanation on a card above them. The editor opens each step's file in turn.

- **Card:** Prev / Next (Alt+← / Alt+→), Play / Pause, Close (Esc), and Ask, which sends the step's lines to the chat.
- **Play** moves to the next step on its own, at the pace the agent set or the last one (10 seconds a step by default), and stops on the last step; Play there starts over. Prev, Next, Close and typing in the file pause it.
- **Changed code:** a step finds its lines by the text they held when the walkthrough was made; when that text is gone, it shows where the lines were, with a note.
- **Walkthroughs menu:** the label at the right of the editor's header (`walkthroughs`, or `walkthrough 2/5` while one shows) lists the channel's walkthroughs, newest first, to reopen or delete. They're kept until the channel is deleted.
