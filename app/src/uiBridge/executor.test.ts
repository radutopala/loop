import { beforeEach, describe, expect, it } from "vitest";
import type { Walkthrough } from "../api/walkthroughs";
import type { SideView } from "../components/layout/LearnSplit";
import type { PluginPaneOption } from "../plugins/PluginPanelsContext";
import type { SessionStatus } from "../types";
import type { PanelType } from "../types/panels";
import { INPUT_QUIET_MS, MAX_LINES, runSteps, WAIT_QUIET_MS } from "./executor";
import type { ChatLine, ChatPaneInput, MemoryOpener, PaneInfo, PaneOptions, PlaygroundPick, SideReader, TerminalInput, UiHost, UiStep, WorkspaceController } from "./types";

/** A workspace that keeps its panes in a list. */
class FakeWorkspace implements WorkspaceController {
  tab = "Chat";
  tabs = ["Chat", "Git"];
  canvas = false;
  panes: PaneInfo[] = [{ id: "chat", panel: "chat" }];
  calls: string[] = [];
  next = 0;
  fail = "";
  maximized: string | null = null;
  opts: (PaneOptions | undefined)[] = [];
  plugins: PluginPaneOption[] | null = [
    { key: "quiz/today", ref: { id: "quiz", panel: "today", label: "Quiz" }, description: "Quiz plugin", disabled: false },
    { key: "stats/a", ref: { id: "stats", panel: "a", label: "A" }, description: "Stats plugin", disabled: false },
    { key: "stats/b", ref: { id: "stats", panel: "b", label: "B" }, description: "Stats plugin", disabled: true },
  ];

  side: SideView | undefined;
  /** Opening or closing a side view shows once the window renders: the
   *  next sleep. */
  sideAfter: SideView | null | undefined;

  view() {
    return { tab: this.tab, tabs: this.tabs, canvas: this.canvas, panes: this.panes, ...(this.maximized ? { maximized: this.maximized } : {}), ...(this.side ? { side: this.side } : {}) };
  }
  openSide(view: SideView) {
    this.calls.push(`openSide ${view}`);
    this.sideAfter = view;
  }
  closeSide() {
    this.calls.push("closeSide");
    this.sideAfter = null;
  }
  peekSubagent() {
    throw new Error("steps don't peek");
  }
  peekedSubagent() {
    return undefined;
  }
  maximize(id: string | null) {
    if (this.fail) throw new Error(this.fail);
    this.calls.push(`maximize ${id ?? "-"}`);
    this.maximized = id;
  }
  /** The panes other tabs show once opened. */
  tabPanes: Record<string, PaneInfo[]> = {};
  setTab(name: string) {
    this.calls.push(`setTab ${name}`);
    this.tab = name;
    if (this.tabPanes[name]) this.panes = this.tabPanes[name];
  }
  tabWith(panel: PanelType) {
    return Object.entries(this.tabPanes).find(([t, panes]) => t !== this.tab && panes.some((p) => p.panel === panel))?.[0] ?? null;
  }
  replacePane(id: string, panel: PanelType, opts?: PaneOptions) {
    if (this.fail) throw new Error(this.fail);
    this.opts.push(opts);
    const openMode = opts?.openMode;
    const pane = { id: `${panel}-${this.next++}`, panel };
    this.panes = this.panes.map((p) => (p.id === id ? pane : p));
    this.calls.push(`replace ${id} ${panel} ${openMode ?? ""}`.trim());
    return pane.id;
  }
  addPane(panel: PanelType, nextTo: string | undefined, direction: string, before: boolean, opts?: PaneOptions) {
    if (this.fail) throw new Error(this.fail);
    this.opts.push(opts);
    const openMode = opts?.openMode;
    const pane = { id: `${panel}-${this.next++}`, panel };
    this.panes = [...this.panes, pane];
    this.calls.push(`add ${panel} ${nextTo ?? "-"} ${direction}${before ? " before" : ""} ${openMode ?? ""}`.trim());
    return pane.id;
  }
  replacing: (string | undefined)[] = [];
  pluginPanes(replacing?: string) {
    this.replacing.push(replacing);
    return this.plugins;
  }
  removePane(id: string) {
    if (this.fail) throw new Error(this.fail);
    this.panes = this.panes.filter((p) => p.id !== id);
    this.calls.push(`remove ${id}`);
  }
  createTab(name?: string, canvas?: boolean) {
    const tab = name ?? `${canvas ? "Canvas" : "Layout"} ${this.tabs.length + 1}`;
    this.calls.push(`createTab ${tab}`);
    this.tabs = [...this.tabs, tab];
    this.tab = tab;
    this.canvas = !!canvas;
    this.panes = [];
    return tab;
  }
  renameTab(name: string, newName: string) {
    this.calls.push(`renameTab ${name} ${newName}`);
    this.tabs = this.tabs.map((t) => (t === name ? newName : t));
    if (this.tab === name) this.tab = newName;
  }
  removeTab(name: string) {
    this.calls.push(`removeTab ${name}`);
    this.tabs = this.tabs.filter((t) => t !== name);
    if (this.tab === name) this.tab = this.tabs[0] as string;
  }
}

class FakeTerminal implements TerminalInput {
  sent: string[] = [];
  text = "";
  reads: number[] = [];
  constructor(
    public kind: "agent" | "shell",
    public st: SessionStatus = "running",
    public outputAt = 1,
  ) {}
  status() {
    return this.st;
  }
  lastOutputAt() {
    return this.outputAt;
  }
  busy() {
    return false;
  }
  read(lines: number) {
    this.reads.push(lines);
    return this.text;
  }
  send(data: string) {
    this.sent.push(data);
  }
}

class FakeSide implements SideReader {
  reads: string[] = [];
  text = "write-up";
  running = false;
  read(view: "learn" | "explain" | "edits", lines: number) {
    this.reads.push(`${view} ${lines}`);
    return this.text;
  }
  explaining() {
    return this.running;
  }
}

class FakeChat implements ChatPaneInput {
  sent: string[] = [];
  lines: ChatLine[] = [{ id: 1, author: "Ann", bot: false, content: "hi" }];
  running = false;
  waitsOn: string | null = null;
  fail = "";
  busy() {
    return this.running;
  }
  blocked() {
    return this.waitsOn;
  }
  messages() {
    return this.lines;
  }
  async send(text: string) {
    if (this.fail) throw new Error(this.fail);
    this.sent.push(text);
  }
  reply(id: number, content: string) {
    this.lines = [...this.lines, { id, author: "Loop", bot: true, content }];
  }
}

/** A host with a clock that moves on only when steps sleep. */
class FakeHost implements UiHost {
  clock = 10_000;
  selected: string | null = "c1";
  workspaces = new Map<string, FakeWorkspace>();
  terminals = new Map<string, FakeTerminal>();
  chats = new Map<string, FakeChat>();
  sides = new Map<string, FakeSide>();
  channels = new Set(["c1", "c2"]);
  onSleep: (() => void) | null = null;
  selected_: string[] = [];
  opened: string[] = [];
  files = new Set(["main.go"]);
  memory = ["/m/notes.md", "/m/user.md"];
  memoryFails = "";
  /** The channels whose memory panel is mounted: a memory pane mounts one
   *  the next sleep. */
  memoryPanels = new Map<string, MemoryOpener>();
  memoryOpened: string[] = [];
  messages = new Set([7]);
  shown: string[] = [];
  showing: "hangs" | "fails" | null = null;
  walkthroughs = new Map<number, Walkthrough>([
    [
      12,
      {
        id: 12,
        channel_id: "c1",
        title: "How the cache works",
        created_at: "2026-10-29T10:00:00Z",
        step_count: 3,
        steps: [
          { path: "main.go", start_line: 1, end_line: 4, title: "Entry" },
          { path: "main.go", start_line: 10, end_line: 12 },
          { path: "gone.go", start_line: 1, end_line: 2 },
        ],
      },
    ],
    [13, { id: 13, channel_id: "c1", title: "Empty", created_at: "2026-10-29T10:00:00Z", step_count: 0, steps: [] }],
  ]);
  walkthroughFails = "";
  shownWalkthroughs: string[] = [];
  closedWalkthroughs: string[] = [];
  pgs: PlaygroundPick[] = [
    { name: "board", scope: "global" },
    { name: "both", scope: "global" },
    { name: "both", scope: "project" },
  ];

  selectedChannelId() {
    return this.selected;
  }
  async selectChannel(id: string) {
    if (!this.channels.has(id)) throw new Error(`no channel ${id}`);
    this.selected_.push(id);
    this.selected = id;
  }
  workspace(channelId: string) {
    return this.workspaces.get(channelId);
  }
  terminal(channelId: string, paneId: string) {
    return this.terminals.get(`${channelId}:${paneId}`);
  }
  chat(channelId: string, paneId: string) {
    return this.chats.get(`${channelId}:${paneId}`);
  }
  side(channelId: string) {
    return this.sides.get(channelId);
  }
  async openFile(channelId: string, path: string, line?: number, preview?: boolean) {
    if (!this.files.has(path)) throw new Error(`no file "${path}" in the channel's roots`);
    this.opened.push(`${channelId} ${path}${line ? `:${line}` : ""}${preview ? " (preview)" : ""}`);
  }
  async memoryFiles(_channelId: string) {
    if (this.memoryFails) throw new Error(this.memoryFails);
    return this.memory;
  }
  memoryPanel(channelId: string) {
    return this.memoryPanels.get(channelId);
  }
  async walkthrough(_channelId: string, id: number) {
    if (this.walkthroughFails) throw new Error(this.walkthroughFails);
    return this.walkthroughs.get(id) ?? null;
  }
  async showWalkthrough(channelId: string, w: Walkthrough, index: number, autoplaySec?: number) {
    const step = w.steps?.[index];
    if (!step || !this.files.has(step.path)) throw new Error(`no file "${step?.path}" in the channel's roots`);
    this.shownWalkthroughs.push(`${channelId} ${w.id} ${index}${autoplaySec ? ` every ${autoplaySec}s` : ""}`);
  }
  closeWalkthrough(channelId: string) {
    this.closedWalkthroughs.push(channelId);
  }
  showMessage(channelId: string, messageId: number) {
    if (this.showing === "hangs") return new Promise<boolean>(() => {});
    if (this.showing === "fails") return Promise.reject(new Error("chat went away"));
    this.shown.push(`${channelId} ${messageId}`);
    // The chat scrolls a moment later, as it pages back to the message.
    return Promise.resolve().then(() => this.messages.has(messageId));
  }
  async playgrounds() {
    return this.pgs;
  }
  now() {
    return this.clock;
  }
  async sleep(ms: number) {
    this.clock += ms;
    for (const [channelId, w] of this.workspaces) {
      if (w.panes.some((p) => p.panel === "memory") && !this.memoryPanels.has(channelId)) {
        this.memoryPanels.set(channelId, { open: (path, line) => this.memoryOpened.push(`${channelId} ${path}${line ? `:${line}` : ""}`) });
      }
      if (w.sideAfter === undefined) continue;
      w.side = w.sideAfter ?? undefined;
      w.sideAfter = undefined;
    }
    this.onSleep?.();
  }
}

let host: FakeHost;
let ws: FakeWorkspace;

beforeEach(() => {
  host = new FakeHost();
  ws = new FakeWorkspace();
  host.workspaces.set("c1", ws);
});

const run = (steps: UiStep[], timeoutMs = 5_000) => runSteps(steps, host, timeoutMs);

describe("runSteps", () => {
  it("runs steps in order and reports the panes they made", async () => {
    const results = await run([
      { op: "set_tab", tab: "Git" },
      { op: "replace_pane", pane: "chat", panel: "docker-agent", open_mode: "fresh" },
      { op: "add_pane", panel: "playground", next_to: "docker-agent", direction: "vertical" },
      { op: "add_pane", panel: "notes" },
      { op: "add_pane", panel: "git", next_to: "docker-agent", side: "before" },
      { op: "remove_pane", pane: "notes" },
    ]);
    expect(results).toEqual([
      { op: "set_tab", ok: true },
      { op: "replace_pane", ok: true, pane: "docker-agent-0" },
      { op: "add_pane", ok: true, pane: "playground-1" },
      { op: "add_pane", ok: true, pane: "notes-2" },
      { op: "add_pane", ok: true, pane: "git-3" },
      { op: "remove_pane", ok: true },
    ]);
    expect(ws.calls).toEqual([
      "setTab Git",
      "replace chat docker-agent fresh",
      "add playground docker-agent-0 vertical",
      "add notes - horizontal",
      "add git docker-agent-0 horizontal before",
      "remove notes-2",
    ]);
  });

  it("stops at the first step that fails", async () => {
    const results = await run([{ op: "nope" }, { op: "set_tab", tab: "Git" }]);
    expect(results).toEqual([{ op: "nope", ok: false, error: 'unknown op "nope"' }]);
    expect(ws.calls).toEqual([]);
  });

  it.each<{ name: string; step: UiStep; error: string }>([
    { name: "set_tab without a tab", step: { op: "set_tab" }, error: "tab is required" },
    { name: "set_tab to no such tab", step: { op: "set_tab", tab: "Nope" }, error: 'no tab "Nope"; tabs: Chat, Git' },
    { name: "create_tab with a blank name", step: { op: "create_tab", tab: "  " }, error: "tab can't be empty" },
    { name: "create_tab with a taken name", step: { op: "create_tab", tab: "Git" }, error: 'there\'s already a tab "Git"' },
    { name: "rename_tab without a tab", step: { op: "rename_tab", name: "X" }, error: "tab is required" },
    { name: "rename_tab without a name", step: { op: "rename_tab", tab: "Git", name: " " }, error: "name is required" },
    { name: "rename_tab of no such tab", step: { op: "rename_tab", tab: "Nope", name: "X" }, error: 'no tab "Nope"; tabs: Chat, Git' },
    { name: "rename_tab to a taken name", step: { op: "rename_tab", tab: "Git", name: "Chat" }, error: 'there\'s already a tab "Chat"' },
    { name: "remove_tab without a tab", step: { op: "remove_tab" }, error: "tab is required" },
    { name: "remove_tab of no such tab", step: { op: "remove_tab", tab: "Nope" }, error: 'no tab "Nope"; tabs: Chat, Git' },
    { name: "a pane step without a pane", step: { op: "remove_pane" }, error: "pane is required" },
    { name: "no such pane", step: { op: "remove_pane", pane: "git" }, error: 'no pane "git" in the open tab; panes: chat' },
    { name: "without a panel", step: { op: "add_pane" }, error: "panel is required" },
    { name: "an unknown panel", step: { op: "add_pane", panel: "clock" }, error: 'unknown panel "clock"' },
    { name: "an unknown open mode", step: { op: "add_pane", panel: "docker-agent", open_mode: "new" }, error: 'unknown open_mode "new"; use resume, fork or fresh' },
    { name: "a side chat resuming", step: { op: "add_pane", panel: "chat-side", open_mode: "resume" }, error: "a chat-side pane is a fork or a fresh session; use fork or fresh" },
    { name: "an unknown side", step: { op: "add_pane", panel: "notes", side: "left" }, error: 'unknown side "left"; use before or after' },
    { name: "an unknown direction", step: { op: "add_pane", panel: "notes", direction: "left" }, error: 'unknown direction "left"; use horizontal or vertical' },
    { name: "a missing next_to", step: { op: "add_pane", panel: "notes", next_to: "git" }, error: 'no pane "git" in the open tab; panes: chat' },
    { name: "select_channel without an id", step: { op: "select_channel" }, error: "channel_id is required" },
    { name: "select_channel to no such channel", step: { op: "select_channel", channel_id: "c9" }, error: "no channel c9" },
  ])("refuses $name", async ({ step, error }) => {
    expect(await run([step])).toEqual([{ op: step.op, ok: false, error }]);
  });

  it("reports what the workspace refuses", async () => {
    ws.fail = "the tab can't have another chat pane";
    for (const step of [
      { op: "replace_pane", pane: "chat", panel: "chat" },
      { op: "add_pane", panel: "chat" },
      { op: "remove_pane", pane: "chat" },
    ]) {
      expect(await run([step])).toEqual([{ op: step.op, ok: false, error: ws.fail }]);
    }
  });

  it("reports a thrown non-Error", async () => {
    ws.removePane = () => {
      throw "boom";
    };
    expect(await run([{ op: "remove_pane", pane: "chat" }])).toEqual([{ op: "remove_pane", ok: false, error: "boom" }]);
    host.selectChannel = () => Promise.reject("gone");
    expect(await run([{ op: "select_channel", channel_id: "c2" }])).toEqual([{ op: "select_channel", ok: false, error: "gone" }]);
  });

  it("needs an open channel", async () => {
    host.selected = null;
    expect(await run([{ op: "set_tab", tab: "Git" }])).toEqual([{ op: "set_tab", ok: false, error: "no channel is open; select_channel first" }]);
    host.selected = "c2"; // selected, its workspace not mounted
    expect(await run([{ op: "add_pane", panel: "notes" }])).toEqual([{ op: "add_pane", ok: false, error: "no channel is open; select_channel first" }]);
  });

  it("does pane steps on a canvas tab's tiles", async () => {
    const results = await run([
      { op: "create_tab", canvas: true },
      { op: "add_pane", panel: "notes" },
      { op: "add_pane", panel: "docker-agent", next_to: "notes", direction: "vertical" },
      { op: "maximize_pane", pane: "docker-agent" },
      { op: "restore_pane" },
      { op: "replace_pane", pane: "notes", panel: "git" },
      { op: "remove_pane", pane: "git" },
    ]);
    expect(results.every((r) => r.ok)).toBe(true);
    expect(results[0]).toEqual({ op: "create_tab", ok: true, tab: "Canvas 3" });
    expect(ws.view()).toMatchObject({ canvas: true, panes: [{ id: "docker-agent-1", panel: "docker-agent" }] });
    expect(ws.calls).toEqual(["createTab Canvas 3", "add notes - horizontal", "add docker-agent notes-0 vertical", "maximize docker-agent-1", "maximize -", "replace notes-0 git", "remove git-2"]);
  });

  it("leaves the open tab alone", async () => {
    expect(await run([{ op: "set_tab", tab: "Chat" }])).toEqual([{ op: "set_tab", ok: true }]);
    expect(ws.calls).toEqual([]);
  });

  it("waits for a tab to open", async () => {
    ws.setTab = (name) => {
      host.onSleep = () => {
        ws.tab = name;
      };
    };
    expect(await run([{ op: "set_tab", tab: "Git" }])).toEqual([{ op: "set_tab", ok: true }]);
  });

  it("creates a named tab and adds a pane to it", async () => {
    const results = await run([
      { op: "create_tab", tab: " Bridge " },
      { op: "add_pane", panel: "notes" },
    ]);
    expect(results).toEqual([
      { op: "create_tab", ok: true, tab: "Bridge" },
      { op: "add_pane", ok: true, pane: "notes-0" },
    ]);
    expect(ws.calls).toEqual(["createTab Bridge", "add notes - horizontal"]);
  });

  it("creates a tab with the next name and waits for it to open", async () => {
    ws.createTab = (name) => {
      host.onSleep = () => {
        ws.tab = "Layout 3";
      };
      expect(name).toBeUndefined();
      return "Layout 3";
    };
    expect(await run([{ op: "create_tab" }])).toEqual([{ op: "create_tab", ok: true, tab: "Layout 3" }]);
  });

  it("renames a tab", async () => {
    expect(await run([{ op: "rename_tab", tab: "Chat", name: " Talk " }])).toEqual([{ op: "rename_tab", ok: true, tab: "Talk" }]);
    expect(ws.calls).toEqual(["renameTab Chat Talk"]);
    expect(ws.view()).toMatchObject({ tab: "Talk", tabs: ["Talk", "Git"] });
  });

  it("leaves a tab renamed to its own name", async () => {
    expect(await run([{ op: "rename_tab", tab: "Git", name: "Git" }])).toEqual([{ op: "rename_tab", ok: true, tab: "Git" }]);
    expect(ws.calls).toEqual([]);
  });

  it("waits for a renamed tab", async () => {
    ws.renameTab = (name, newName) => {
      host.onSleep = () => {
        ws.tabs = ws.tabs.map((t) => (t === name ? newName : t));
      };
    };
    expect(await run([{ op: "rename_tab", tab: "Git", name: "Diff" }])).toEqual([{ op: "rename_tab", ok: true, tab: "Diff" }]);
  });

  it("removes a tab and waits for it to close", async () => {
    ws.removeTab = (name) => {
      host.onSleep = () => {
        ws.tabs = ws.tabs.filter((t) => t !== name);
      };
    };
    expect(await run([{ op: "remove_tab", tab: "Git" }])).toEqual([{ op: "remove_tab", ok: true }]);
    expect(ws.tabs).toEqual(["Chat"]);
  });

  it("doesn't remove the last tab", async () => {
    ws.tabs = ["Chat"];
    expect(await run([{ op: "remove_tab", tab: "Chat" }])).toEqual([{ op: "remove_tab", ok: false, error: "the last tab can't be removed" }]);
    expect(ws.calls).toEqual([]);
  });

  it("selects a channel and waits for its workspace", async () => {
    const ws2 = new FakeWorkspace();
    host.onSleep = () => host.workspaces.set("c2", ws2);
    const results = await run([
      { op: "select_channel", channel_id: "c2" },
      { op: "add_pane", panel: "notes" },
    ]);
    expect(results.map((r) => r.ok)).toEqual([true, true]);
    expect(host.selected_).toEqual(["c2"]);
    expect(ws2.calls).toEqual(["add notes - horizontal"]);
    expect(ws.calls).toEqual([]);
  });

  it("doesn't select the open channel again", async () => {
    expect(await run([{ op: "select_channel", channel_id: "c1" }])).toEqual([{ op: "select_channel", ok: true }]);
    expect(host.selected_).toEqual([]);
  });

  it("gives up on a channel that doesn't open", async () => {
    const started = host.clock;
    expect(await run([{ op: "select_channel", channel_id: "c2" }], 1_000)).toEqual([{ op: "select_channel", ok: false, error: "timed out waiting for channel c2 to open" }]);
    expect(host.clock - started).toBe(1_000);
  });

  it("stays in the channel the command found open", async () => {
    ws.setTab = (name) => {
      host.onSleep = () => {
        host.selected = "c2"; // the user opens another channel meanwhile
        ws.tab = name;
      };
    };
    expect(await run([{ op: "set_tab", tab: "Git" }])).toEqual([{ op: "set_tab", ok: false, error: "the window left channel c1 for c2; a command's steps stay in its channel" }]);
  });

  it("stays in the channel select_channel opened", async () => {
    const ws2 = new FakeWorkspace();
    host.workspaces.set("c2", ws2);
    ws2.setTab = () => {
      host.selected = null;
    };
    const results = await run([
      { op: "select_channel", channel_id: "c2" },
      { op: "set_tab", tab: "Git" },
      { op: "add_pane", panel: "notes" },
    ]);
    expect(results).toEqual([
      { op: "select_channel", ok: true },
      { op: "set_tab", ok: false, error: "the window left channel c2 for no channel; a command's steps stay in its channel" },
    ]);
  });

  it("moves to each channel select_channel opens", async () => {
    host.workspaces.set("c2", new FakeWorkspace());
    const results = await run([
      { op: "add_pane", panel: "notes" },
      { op: "select_channel", channel_id: "c2" },
      { op: "add_pane", panel: "notes" },
      { op: "select_channel", channel_id: "c1" },
      { op: "add_pane", panel: "git" },
    ]);
    expect(results.map((r) => r.ok)).toEqual([true, true, true, true, true]);
    expect(ws.calls).toEqual(["add notes - horizontal", "add git - horizontal"]);
  });

  it("doesn't add a pane once the window left the channel", async () => {
    host.workspaces.set("c2", new FakeWorkspace());
    host.playgrounds = async () => {
      host.selected = "c2";
      return host.pgs;
    };
    for (const step of [
      { op: "add_pane", panel: "playground", item: "board" },
      { op: "replace_pane", pane: "chat", panel: "playground", item: "board" },
    ]) {
      host.selected = "c1";
      expect(await run([step])).toEqual([{ op: step.op, ok: false, error: "the window left channel c1 for c2; a command's steps stay in its channel" }]);
    }
    expect(ws.calls).toEqual([]);
  });

  it("uses a minute when there's no timeout", async () => {
    const started = host.clock;
    await runSteps([{ op: "select_channel", channel_id: "c2" }], host);
    expect(host.clock - started).toBe(60_000);
  });
});

describe("send_input", () => {
  beforeEach(() => {
    ws.panes = [
      { id: "chat", panel: "chat" },
      { id: "host-shell-0", panel: "host-shell" },
      { id: "docker-agent-1", panel: "docker-agent" },
      { id: "docker-shell-2", panel: "docker-shell" },
    ];
  });

  it("pastes into the agent and submits", async () => {
    const t = new FakeTerminal("agent");
    host.terminals.set("c1:docker-agent-1", t);
    expect(await run([{ op: "send_input", pane: "docker-agent", text: "hi\nthere" }])).toEqual([{ op: "send_input", ok: true, pane: "docker-agent-1" }]);
    expect(await run([{ op: "send_input", pane: "docker-agent-1", text: "draft", submit: false }])).toEqual([{ op: "send_input", ok: true, pane: "docker-agent-1" }]);
    expect(t.sent).toEqual(["\x1b[200~hi\nthere\x1b[201~\r", "\x1b[200~draft\x1b[201~"]);
  });

  it("types into the pane an earlier step made, named $n", async () => {
    const t = new FakeTerminal("shell");
    host.terminals.set("c1:docker-shell-0", t);
    expect(
      await run([
        { op: "add_pane", panel: "docker-shell" },
        { op: "send_input", pane: "$1", text: "ls" },
        { op: "add_pane", panel: "notes", next_to: "$1" },
      ]),
    ).toEqual([
      { op: "add_pane", ok: true, pane: "docker-shell-0" },
      { op: "send_input", ok: true, pane: "docker-shell-0" },
      { op: "add_pane", ok: true, pane: "notes-1" },
    ]);
    expect(t.sent).toEqual(["ls\n"]);
  });

  it.each([
    { name: "a step that made no pane", steps: [{ op: "restore_pane" }, { op: "send_input", pane: "$1", text: "ls" }] },
    {
      name: "a step after it",
      steps: [
        { op: "send_input", pane: "$2", text: "ls" },
        { op: "add_pane", panel: "docker-shell" },
      ],
    },
    { name: "itself", steps: [{ op: "send_input", pane: "$1", text: "ls" }] },
  ])("refuses a $$n pane of $name", async ({ steps }) => {
    const results = await run(steps);
    const last = results[results.length - 1]!;
    expect(last.ok).toBe(false);
    expect(last.error).toMatch(/names step \d's pane, but no step before this one by that number made a pane/);
  });

  it("types into a container shell", async () => {
    const t = new FakeTerminal("shell");
    host.terminals.set("c1:docker-shell-2", t);
    await run([{ op: "send_input", pane: "docker-shell", text: "ls" }]);
    await run([{ op: "send_input", pane: "docker-shell", text: "cd", submit: false }]);
    expect(t.sent).toEqual(["ls\n", "cd"]);
  });

  it.each([
    { pane: "host-shell", panel: "host-shell" },
    { pane: "host-shell-0", panel: "host-shell" },
  ])("never types into $pane", async ({ pane, panel }) => {
    // Even with a terminal there, which a host shell never registers.
    const t = new FakeTerminal("shell");
    host.terminals.set(`c1:${pane}`, t);
    expect(await run([{ op: "send_input", pane, text: "ls" }])).toEqual([
      { op: "send_input", ok: false, error: `send_input only types into docker-agent, docker-shell, chat and chat-side panes and the side view, not ${panel}` },
    ]);
    expect(t.sent).toEqual([]);
  });

  it("doesn't paste a paste marker into the agent", async () => {
    const t = new FakeTerminal("agent");
    host.terminals.set("c1:docker-agent-1", t);
    for (const text of ["a\x1b[201~\x1b[Z", "\x1b[200~b"]) {
      expect(await run([{ op: "send_input", pane: "docker-agent", text }])).toEqual([{ op: "send_input", ok: false, error: "text can't contain a bracketed-paste marker (ESC [200~ or ESC [201~)" }]);
    }
    expect(t.sent).toEqual([]);
  });

  it("needs text", async () => {
    expect(await run([{ op: "send_input", pane: "docker-agent" }])).toEqual([{ op: "send_input", ok: false, error: "text is required" }]);
  });

  it("waits for a new pane's session to start and go quiet", async () => {
    const t = new FakeTerminal("agent", "connecting", 0);
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      if (sleeps === 2) host.terminals.set("c1:docker-agent-1", t);
      if (sleeps === 4) t.st = "running";
      if (sleeps === 6) t.outputAt = host.clock; // the TUI prints
    };
    const results = await run([{ op: "send_input", pane: "docker-agent", text: "go" }]);
    expect(results).toEqual([{ op: "send_input", ok: true, pane: "docker-agent-1" }]);
    expect(host.clock - t.outputAt).toBeGreaterThanOrEqual(INPUT_QUIET_MS);
    expect(t.sent).toEqual(["\x1b[200~go\x1b[201~\r"]);
  });

  it.each<{ status: SessionStatus; word: string }>([
    { status: "completed", word: "ended" },
    { status: "failed", word: "failed" },
  ])("fails when the session has $status", async ({ status, word }) => {
    host.terminals.set("c1:docker-agent-1", new FakeTerminal("agent", status));
    expect(await run([{ op: "send_input", pane: "docker-agent", text: "go" }])).toEqual([{ op: "send_input", ok: false, error: `pane docker-agent-1's session has ${word}` }]);
  });

  it("gives up on a pane that isn't ready", async () => {
    expect(await run([{ op: "send_input", pane: "docker-agent", text: "go" }], 500)).toEqual([
      { op: "send_input", ok: false, error: "timed out waiting for pane docker-agent-1 to be ready for input" },
    ]);
  });
});

describe("more steps", () => {
  it("maximizes a pane and puts it back", async () => {
    expect(await run([{ op: "maximize_pane", pane: "chat" }, { op: "restore_pane" }])).toEqual([
      { op: "maximize_pane", ok: true, pane: "chat" },
      { op: "restore_pane", ok: true },
    ]);
    expect(ws.calls).toEqual(["maximize chat", "maximize -"]);
  });

  it("opens a file", async () => {
    expect(
      await run([
        { op: "open_file", path: "main.go", line: 12 },
        { op: "open_file", path: "main.go" },
        { op: "open_file", path: "main.go", preview: true },
      ]),
    ).toEqual([
      { op: "open_file", ok: true },
      { op: "open_file", ok: true },
      { op: "open_file", ok: true },
    ]);
    expect(host.opened).toEqual(["c1 main.go:12", "c1 main.go", "c1 main.go (preview)"]);
  });

  it("opens a memory file in the memory pane the tab shows", async () => {
    ws.panes = [...ws.panes, { id: "mem", panel: "memory" }];
    expect(
      await run([
        { op: "open_memory_file", path: "/m/notes.md", line: 3 },
        { op: "open_memory_file", path: "/m/user.md" },
      ]),
    ).toEqual([
      { op: "open_memory_file", ok: true, pane: "mem" },
      { op: "open_memory_file", ok: true, pane: "mem" },
    ]);
    expect(host.memoryOpened).toEqual(["c1 /m/notes.md:3", "c1 /m/user.md"]);
    expect(ws.calls).toEqual([]);
  });

  it("adds a memory pane to open a memory file in, and shows it", async () => {
    ws.side = "learn";
    ws.maximized = "chat";
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: true, pane: "memory-0" }]);
    expect(ws.calls).toEqual(["closeSide", "add memory - horizontal", "maximize -"]);
    expect(host.memoryOpened).toEqual(["c1 /m/notes.md"]);
  });

  it("opens the first tab with a memory pane to open a memory file in", async () => {
    ws.side = "learn";
    ws.tabs = ["Chat", "Git", "Memory"];
    ws.tabPanes = { Git: [{ id: "git", panel: "git" }], Memory: [{ id: "mem", panel: "memory" }] };
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md", line: 2 }])).toEqual([{ op: "open_memory_file", ok: true, pane: "mem" }]);
    expect(ws.calls).toEqual(["setTab Memory", "closeSide"]);
    expect(host.memoryOpened).toEqual(["c1 /m/notes.md:2"]);
  });

  it("keeps the open tab when it shows a memory pane", async () => {
    ws.panes = [...ws.panes, { id: "mem", panel: "memory" }];
    ws.tabPanes = { Memory: [{ id: "mem2", panel: "memory" }] };
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: true, pane: "mem" }]);
    expect(ws.calls).toEqual([]);
  });

  it("keeps the memory pane maximized", async () => {
    ws.panes = [...ws.panes, { id: "mem", panel: "memory" }];
    ws.maximized = "mem";
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: true, pane: "mem" }]);
    expect(ws.calls).toEqual([]);
  });

  it("times out when the memory panel doesn't mount", async () => {
    ws.panes = [...ws.panes, { id: "mem", panel: "memory" }];
    host.memoryPanel = () => undefined;
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }], 1_000)).toEqual([{ op: "open_memory_file", ok: false, error: "timed out waiting for the memory panel to open" }]);
  });

  it("fails opening a memory file when a memory pane can't be added", async () => {
    ws.fail = "the tab is full";
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: false, error: "the tab is full" }]);
  });

  it("fails opening a memory file when listing them does", async () => {
    host.memoryFails = "Failed to fetch memory files: Internal Server Error";
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: false, error: "Failed to fetch memory files: Internal Server Error" }]);
  });

  it("opens a walkthrough of the open channel at a step", async () => {
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 12 }, { op: "open_walkthrough", walkthrough_id: 12, walkthrough_step: 2, autoplay_sec: 5 }, { op: "close_walkthrough" }])).toEqual([
      { op: "open_walkthrough", ok: true },
      { op: "open_walkthrough", ok: true },
      { op: "close_walkthrough", ok: true },
    ]);
    expect(host.shownWalkthroughs).toEqual(["c1 12 0", "c1 12 1 every 5s"]);
    expect(host.closedWalkthroughs).toEqual(["c1"]);
  });

  it("closes no walkthrough without an error", async () => {
    expect(await run([{ op: "close_walkthrough" }])).toEqual([{ op: "close_walkthrough", ok: true }]);
  });

  it("fails opening a walkthrough when loading it does", async () => {
    host.walkthroughFails = "Failed to load walkthrough 12: Internal Server Error";
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 12 }])).toEqual([{ op: "open_walkthrough", ok: false, error: "Failed to load walkthrough 12: Internal Server Error" }]);
  });

  it.each<{ name: string; step: UiStep; error: string }>([
    { name: "without a walkthrough_id", step: { op: "open_walkthrough" }, error: "walkthrough_id is required" },
    { name: "of walkthrough 0", step: { op: "open_walkthrough", walkthrough_id: 0 }, error: "walkthrough_id must be a whole number from 1" },
    { name: "of a fraction", step: { op: "open_walkthrough", walkthrough_id: 1.5 }, error: "walkthrough_id must be a whole number from 1" },
    { name: "at step 0", step: { op: "open_walkthrough", walkthrough_id: 12, walkthrough_step: 0 }, error: "walkthrough_step must be a whole number from 1" },
    { name: "at a fractional step", step: { op: "open_walkthrough", walkthrough_id: 12, walkthrough_step: 1.5 }, error: "walkthrough_step must be a whole number from 1" },
    { name: "playing every 0s", step: { op: "open_walkthrough", walkthrough_id: 12, autoplay_sec: 0 }, error: "autoplay_sec must be a whole number from 1 to 600" },
    { name: "playing every 1.5s", step: { op: "open_walkthrough", walkthrough_id: 12, autoplay_sec: 1.5 }, error: "autoplay_sec must be a whole number from 1 to 600" },
    { name: "playing every 601s", step: { op: "open_walkthrough", walkthrough_id: 12, autoplay_sec: 601 }, error: "autoplay_sec must be a whole number from 1 to 600" },
    { name: "past its last step", step: { op: "open_walkthrough", walkthrough_id: 12, walkthrough_step: 4 }, error: "walkthrough 12 has 3 steps; walkthrough_step must be from 1 to 3" },
    { name: "of another channel's", step: { op: "open_walkthrough", walkthrough_id: 7 }, error: "no walkthrough 7 in channel c1" },
    { name: "with no steps", step: { op: "open_walkthrough", walkthrough_id: 13 }, error: "walkthrough 13 has no steps" },
    { name: "at a step whose file is gone", step: { op: "open_walkthrough", walkthrough_id: 12, walkthrough_step: 3 }, error: `no file "gone.go" in the channel's roots` },
  ])("refuses open_walkthrough $name", async ({ step, error }) => {
    expect(await run([step])).toEqual([{ op: step.op, ok: false, error }]);
    expect(host.shownWalkthroughs).toEqual([]);
  });

  it("refuses walkthrough ops with no channel open", async () => {
    host.selected = null;
    expect(await run([{ op: "close_walkthrough" }])).toEqual([{ op: "close_walkthrough", ok: false, error: "no channel is open; select_channel first" }]);
  });

  it("shows a message of the open channel's chat", async () => {
    expect(await run([{ op: "show_message", message_id: 7 }])).toEqual([{ op: "show_message", ok: true }]);
    expect(host.shown).toEqual(["c1 7"]);
  });

  it("times out showing a message the chat doesn't get to", async () => {
    host.showing = "hangs";
    expect(await run([{ op: "show_message", message_id: 7 }], 1_000)).toEqual([{ op: "show_message", ok: false, error: "timed out waiting for message 7 to show" }]);
  });

  it("fails showing a message when the chat does", async () => {
    host.showing = "fails";
    expect(await run([{ op: "show_message", message_id: 7 }])).toEqual([{ op: "show_message", ok: false, error: "chat went away" }]);
  });

  it.each<{ name: string; step: UiStep; error: string }>([
    { name: "show_message without a message_id", step: { op: "show_message" }, error: "message_id is required" },
    { name: "show_message of message 0", step: { op: "show_message", message_id: 0 }, error: "message_id must be a whole number from 1" },
    { name: "show_message of a fraction", step: { op: "show_message", message_id: 1.5 }, error: "message_id must be a whole number from 1" },
    { name: "show_message of another chat's message", step: { op: "show_message", message_id: 8 }, error: "no message 8 in channel c1's chat" },
    { name: "open_file without a path", step: { op: "open_file" }, error: "path is required" },
    { name: "open_file at line 0", step: { op: "open_file", path: "main.go", line: 0 }, error: "line must be a whole number from 1" },
    { name: "open_file of no such file", step: { op: "open_file", path: "nope.go" }, error: `no file "nope.go" in the channel's roots` },
    { name: "open_memory_file without a path", step: { op: "open_memory_file" }, error: "path is required" },
    { name: "open_memory_file at line 0", step: { op: "open_memory_file", path: "/m/notes.md", line: 0 }, error: "line must be a whole number from 1" },
    { name: "open_memory_file of no such file", step: { op: "open_memory_file", path: "/m/nope.md" }, error: `no memory file "/m/nope.md" in channel c1's memory` },
    { name: "item on a non-playground pane", step: { op: "add_pane", panel: "notes", item: "board" }, error: "item and scope are for playground and plugin panes" },
    { name: "a plugin pane without an item", step: { op: "add_pane", panel: "plugin" }, error: "item is required for a plugin pane: plugin/panel, or the plugin's id" },
    { name: "scope on a plugin pane", step: { op: "add_pane", panel: "plugin", item: "quiz", scope: "global" }, error: "scope is for playground panes" },
    { name: "no such plugin panel", step: { op: "add_pane", panel: "plugin", item: "nope" }, error: 'no plugin panel "nope"; plugin panels: quiz/today, stats/a, stats/b' },
    { name: "a plugin of several panels by its id", step: { op: "add_pane", panel: "plugin", item: "stats" }, error: 'plugin "stats" has several panels; give plugin/panel: stats/a, stats/b' },
    { name: "a shown once plugin panel shown", step: { op: "replace_pane", pane: "chat", panel: "plugin", item: "stats/b" }, error: "the tab already shows stats/b, which shows once" },
    { name: "scope without an item", step: { op: "add_pane", panel: "playground", scope: "global" }, error: "item is required with scope" },
    { name: "an unknown scope", step: { op: "add_pane", panel: "playground", item: "board", scope: "team" }, error: 'unknown scope "team"; use global or project' },
    { name: "no such playground", step: { op: "add_pane", panel: "playground", item: "nope" }, error: 'no playground "nope"; playgrounds: board (global), both (global), both (project)' },
    { name: "a playground in both scopes", step: { op: "replace_pane", pane: "chat", panel: "playground", item: "both" }, error: 'playground "both" is both global and project; give scope' },
  ])("refuses $name", async ({ step, error }) => {
    expect(await run([step])).toEqual([{ op: step.op, ok: false, error }]);
  });

  it("names no playgrounds when there are none", async () => {
    host.pgs = [];
    expect(await run([{ op: "add_pane", panel: "playground", item: "x" }])).toEqual([{ op: "add_pane", ok: false, error: 'no playground "x"; playgrounds: none' }]);
  });

  it("opens a playground pane on a playground", async () => {
    expect(
      await run([
        { op: "add_pane", panel: "playground", item: "board" },
        { op: "replace_pane", pane: "chat", panel: "playground", item: "both", scope: "project" },
        { op: "add_pane", panel: "docker-agent", open_mode: "fresh" },
      ]),
    ).toEqual([
      { op: "add_pane", ok: true, pane: "playground-0" },
      { op: "replace_pane", ok: true, pane: "playground-1" },
      { op: "add_pane", ok: true, pane: "docker-agent-2" },
    ]);
    expect(ws.opts).toEqual([{ playground: { name: "board", scope: "global" } }, { playground: { name: "both", scope: "project" } }, { openMode: "fresh" }]);
  });

  it("opens a chat forked or started fresh as a side chat", async () => {
    expect(
      await run([
        { op: "add_pane", panel: "chat", open_mode: "fork" },
        { op: "replace_pane", pane: "chat-side-0", panel: "chat", open_mode: "fresh" },
        { op: "replace_pane", pane: "chat", panel: "chat", open_mode: "resume" },
      ]),
    ).toEqual([
      { op: "add_pane", ok: true, pane: "chat-side-0" },
      { op: "replace_pane", ok: true, pane: "chat-side-1" },
      { op: "replace_pane", ok: true, pane: "chat-2" },
    ]);
    expect(ws.calls).toEqual(["add chat-side - horizontal fork", "replace chat-side-0 chat-side fresh", "replace chat chat resume"]);
  });

  it("opens a plugin pane on a plugin panel", async () => {
    expect(
      await run([
        { op: "add_pane", panel: "plugin", item: "quiz" },
        { op: "replace_pane", pane: "chat", panel: "plugin", item: "stats/a" },
      ]),
    ).toEqual([
      { op: "add_pane", ok: true, pane: "plugin-0" },
      { op: "replace_pane", ok: true, pane: "plugin-1" },
    ]);
    expect(ws.opts).toEqual([{ plugin: { id: "quiz", panel: "today", label: "Quiz" } }, { plugin: { id: "stats", panel: "a", label: "A" } }]);
    expect(ws.replacing).toEqual([undefined, "chat"]);
  });

  it("waits for the plugins to be listed", async () => {
    const listed = ws.plugins;
    ws.plugins = null;
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      if (sleeps === 3) ws.plugins = listed;
    };
    expect(await run([{ op: "add_pane", panel: "plugin", item: "quiz" }])).toEqual([{ op: "add_pane", ok: true, pane: "plugin-0" }]);
    expect(sleeps).toBe(3);
  });

  it("refuses a plugin pane until there is a plugin panel", async () => {
    ws.plugins = null;
    expect(await run([{ op: "add_pane", panel: "plugin", item: "quiz" }], 500)).toEqual([{ op: "add_pane", ok: false, error: "timed out waiting for the plugins to be listed" }]);
    ws.plugins = [];
    expect(await run([{ op: "add_pane", panel: "plugin", item: "quiz" }])).toEqual([{ op: "add_pane", ok: false, error: 'no plugin panel "quiz"; plugin panels: none' }]);
  });

  it.each(["maximize_pane", "restore_pane"])("fails %s the tab refuses", async (op) => {
    ws.fail = "the canvas isn't shown yet";
    expect(await run([{ op, pane: "chat" }])).toEqual([{ op, ok: false, error: "the canvas isn't shown yet" }]);
  });
});

describe("read_output and wait_for", () => {
  let t: FakeTerminal;
  beforeEach(() => {
    ws.panes = [
      { id: "host-shell-0", panel: "host-shell" },
      { id: "docker-agent-1", panel: "docker-agent" },
    ];
    t = new FakeTerminal("agent");
    t.text = "done";
    host.terminals.set("c1:docker-agent-1", t);
  });

  it("reads the last lines", async () => {
    expect(
      await run([
        { op: "read_output", pane: "docker-agent" },
        { op: "read_output", pane: "docker-agent", lines: 3 },
      ]),
    ).toEqual([
      { op: "read_output", ok: true, pane: "docker-agent-1", output: "done" },
      { op: "read_output", ok: true, pane: "docker-agent-1", output: "done" },
    ]);
    expect(t.reads).toEqual([50, 3]);
  });

  it.each<{ name: string; step: UiStep; error: string }>([
    { name: "a host shell", step: { op: "read_output", pane: "host-shell" }, error: "read_output only reads docker-agent, docker-shell, chat and chat-side panes and the side view, not host-shell" },
    {
      name: "wait_for on a host shell",
      step: { op: "wait_for", pane: "host-shell" },
      error: "wait_for only reads docker-agent, docker-shell, chat and chat-side panes and the side view, not host-shell",
    },
    { name: "0 lines", step: { op: "read_output", pane: "docker-agent", lines: 0 }, error: `lines must be a whole number from 1 to ${MAX_LINES}` },
    { name: "too many lines", step: { op: "wait_for", pane: "docker-agent", lines: MAX_LINES + 1 }, error: `lines must be a whole number from 1 to ${MAX_LINES}` },
    { name: "a bad match", step: { op: "wait_for", pane: "docker-agent", match: "(" }, error: "match: error parsing regexp: missing closing ): `(?m)(`" },
    { name: "a match RE2 can't run", step: { op: "wait_for", pane: "docker-agent", match: "(?=x)" }, error: "match: error parsing regexp: invalid or unsupported Perl syntax: `(?=`" },
    { name: "a negative quiet_ms", step: { op: "wait_for", pane: "docker-agent", quiet_ms: -1 }, error: "quiet_ms must be a whole number from 0" },
  ])("refuses $name", async ({ step, error }) => {
    expect(await run([step])).toEqual([{ op: step.op, ok: false, error }]);
  });

  it("waits for a pane's session to start before reading", async () => {
    t.st = "connecting";
    host.onSleep = () => {
      t.st = "running";
    };
    expect(await run([{ op: "read_output", pane: "docker-agent" }])).toEqual([{ op: "read_output", ok: true, pane: "docker-agent-1", output: "done" }]);
    host.onSleep = null;
    t.st = "connecting";
    expect(await run([{ op: "read_output", pane: "docker-agent" }], 100)).toEqual([{ op: "read_output", ok: false, error: "timed out waiting for pane docker-agent-1 to be started" }]);
  });

  it("waits for the output to go quiet", async () => {
    t.outputAt = host.clock;
    const started = host.clock;
    expect(await run([{ op: "wait_for", pane: "docker-agent" }])).toEqual([{ op: "wait_for", ok: true, pane: "docker-agent-1", output: "done" }]);
    expect(host.clock - started).toBe(WAIT_QUIET_MS);
  });

  it("waits for what a send_input brings", async () => {
    t.outputAt = 1; // long quiet
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      // The reply prints well after the prompt was sent.
      if (sleeps === 10) {
        t.outputAt = host.clock;
        t.text = "> 42";
      }
    };
    const results = await run([
      { op: "send_input", pane: "docker-agent", text: "6*7" },
      { op: "wait_for", pane: "docker-agent", match: "^> \\d+$", lines: 5 },
    ]);
    expect(results).toEqual([
      { op: "send_input", ok: true, pane: "docker-agent-1" },
      { op: "wait_for", ok: true, pane: "docker-agent-1", output: "> 42" },
    ]);
    expect(sleeps).toBe(10);
  });

  it("matches in linear time, so a pattern can't stall the window", async () => {
    // A backtracking RegExp takes tens of seconds on one such line.
    t.text = `${"a".repeat(30)}!\n`.repeat(2000);
    t.outputAt = host.clock;
    host.onSleep = () => {
      t.status = () => "completed";
    };
    const started = Date.now();
    const results = await run([{ op: "wait_for", pane: "docker-agent", match: "^(a+)+$", lines: 2000 }]);
    expect(Date.now() - started).toBeLessThan(1000);
    expect(results).toEqual([{ op: "wait_for", ok: true, pane: "docker-agent-1", output: t.text }]);
  });

  it("fails when the window leaves the channel while it waits", async () => {
    const other = new FakeTerminal("agent");
    other.text = "another project's output";
    host.workspaces.set("c2", Object.assign(new FakeWorkspace(), { panes: ws.panes }));
    host.terminals.set("c2:docker-agent-1", other);
    t.outputAt = host.clock;
    host.onSleep = () => {
      host.selected = "c2";
    };
    const results = await run([
      { op: "select_channel", channel_id: "c1" },
      { op: "wait_for", pane: "docker-agent" },
      { op: "read_output", pane: "docker-agent" },
      { op: "send_input", pane: "docker-agent", text: "x" },
    ]);
    expect(results).toEqual([
      { op: "select_channel", ok: true },
      { op: "wait_for", ok: false, error: "the window left channel c1 for c2; a command's steps stay in its channel" },
    ]);
    expect(other.reads).toEqual([]);
    expect(other.sent).toEqual([]);
  });

  it("fails a step after the window left the channel", async () => {
    host.workspaces.set("c2", Object.assign(new FakeWorkspace(), { panes: ws.panes }));
    const other = new FakeTerminal("agent");
    host.terminals.set("c2:docker-agent-1", other);
    t.send = (data) => {
      t.sent.push(data);
      host.selected = "c2"; // the user opens another channel meanwhile
    };
    const results = await run([
      { op: "send_input", pane: "docker-agent", text: "go" },
      { op: "read_output", pane: "docker-agent" },
      { op: "send_input", pane: "docker-agent", text: "more" },
    ]);
    expect(results).toEqual([
      { op: "send_input", ok: true, pane: "docker-agent-1" },
      { op: "read_output", ok: false, error: "the window left channel c1 for c2; a command's steps stay in its channel" },
    ]);
    expect(other.reads).toEqual([]);
    expect(other.sent).toEqual([]);
  });

  it("reads the new terminal of a pane that remounted", async () => {
    const remounted = new FakeTerminal("agent");
    remounted.text = "> 42";
    t.outputAt = host.clock;
    t.text = "stale";
    host.onSleep = () => {
      remounted.outputAt = host.clock;
      host.terminals.set("c1:docker-agent-1", remounted);
    };
    expect(await run([{ op: "wait_for", pane: "docker-agent", match: "42" }])).toEqual([{ op: "wait_for", ok: true, pane: "docker-agent-1", output: "> 42" }]);
  });

  it("fails when the pane closes while it waits", async () => {
    t.outputAt = host.clock;
    host.onSleep = () => {
      host.terminals.delete("c1:docker-agent-1");
    };
    expect(await run([{ op: "wait_for", pane: "docker-agent", match: "never" }])).toEqual([{ op: "wait_for", ok: false, error: "pane docker-agent-1 is no longer open" }]);
  });

  it("is done when the session ends", async () => {
    t.st = "completed";
    expect(await run([{ op: "wait_for", pane: "docker-agent", match: "never" }])).toEqual([{ op: "wait_for", ok: true, pane: "docker-agent-1", output: "done" }]);
  });

  it("gives up on output that never comes", async () => {
    t.outputAt = host.clock;
    expect(await run([{ op: "wait_for", pane: "docker-agent", match: "never" }], 500)).toEqual([{ op: "wait_for", ok: false, error: "timed out waiting for pane docker-agent-1 to print /never/" }]);
    t.text = "busy";
    expect(await run([{ op: "wait_for", pane: "docker-agent", quiet_ms: 10_000 }], 500)).toEqual([{ op: "wait_for", ok: false, error: "timed out waiting for pane docker-agent-1 to be quiet" }]);
  });
});

describe("chat panes", () => {
  let chat: FakeChat;
  let side: FakeChat;
  beforeEach(() => {
    ws.panes = [
      { id: "chat-0", panel: "chat" },
      { id: "chat-side-1", panel: "chat-side" },
    ];
    chat = new FakeChat();
    side = new FakeChat();
    host.chats.set("c1:chat-0", chat);
    host.chats.set("c1:chat-side-1", side);
  });

  it("queues a message in the chat and in a side chat", async () => {
    expect(
      await run([
        { op: "send_input", pane: "chat", text: "hello" },
        { op: "send_input", pane: "chat-side-1", text: "and you" },
      ]),
    ).toEqual([
      { op: "send_input", ok: true, pane: "chat-0" },
      { op: "send_input", ok: true, pane: "chat-side-1" },
    ]);
    expect(chat.sent).toEqual(["hello"]);
    expect(side.sent).toEqual(["and you"]);
  });

  it("waits for a side chat to start", async () => {
    host.chats.delete("c1:chat-side-1");
    host.onSleep = () => host.chats.set("c1:chat-side-1", side);
    expect(await run([{ op: "send_input", pane: "chat-side", text: "hi" }])).toEqual([{ op: "send_input", ok: true, pane: "chat-side-1" }]);
    expect(side.sent).toEqual(["hi"]);
    host.onSleep = null;
    host.chats.delete("c1:chat-side-1");
    expect(await run([{ op: "read_output", pane: "chat-side" }], 100)).toEqual([{ op: "read_output", ok: false, error: "timed out waiting for pane chat-side-1's chat to start" }]);
  });

  it.each<{ name: string; step: UiStep; setup?: () => void; error: string }>([
    { name: "empty text", step: { op: "send_input", pane: "chat", text: "  " }, error: "text can't be empty for a chat pane" },
    { name: "submit: false", step: { op: "send_input", pane: "chat", text: "draft", submit: false }, error: "a chat pane sends what it's given; submit: false is for terminals" },
    {
      name: "a chat waiting on an answer",
      step: { op: "send_input", pane: "chat", text: "go" },
      setup: () => {
        chat.waitsOn = "a question";
      },
      error: "pane chat-0's chat waits on an answer to a question; answer it in the window",
    },
    {
      name: "a send that fails",
      step: { op: "send_input", pane: "chat", text: "go" },
      setup: () => {
        chat.fail = "Failed to send message: Bad Gateway";
      },
      error: "Failed to send message: Bad Gateway",
    },
  ])("refuses $name", async ({ step, setup, error }) => {
    setup?.();
    expect(await run([step])).toEqual([{ op: step.op, ok: false, error }]);
    expect(chat.sent).toEqual([]);
  });

  it("reads the last lines of the messages", async () => {
    chat.reply(2, "one\ntwo");
    expect(
      await run([
        { op: "read_output", pane: "chat" },
        { op: "read_output", pane: "chat", lines: 2 },
        { op: "read_output", pane: "chat", lines: 3 },
      ]),
    ).toEqual([
      { op: "read_output", ok: true, pane: "chat-0", output: "Ann: hi\n\nLoop: one\ntwo" },
      { op: "read_output", ok: true, pane: "chat-0", output: "Loop: one\ntwo" },
      { op: "read_output", ok: true, pane: "chat-0", output: "Loop: one\ntwo" },
    ]);
  });

  it("waits for the reply to a message it queued", async () => {
    chat.reply(2, "an old reply");
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      if (sleeps === 2) chat.lines = [...chat.lines, { id: 3, author: "Ann", bot: false, content: "6*7" }];
      if (sleeps === 3) chat.running = true;
      if (sleeps === 6) chat.reply(4, "42");
      if (sleeps === 9) chat.running = false;
    };
    const results = await run([
      { op: "send_input", pane: "chat", text: "6*7" },
      { op: "wait_for", pane: "chat", lines: 3 },
    ]);
    expect(results).toEqual([
      { op: "send_input", ok: true, pane: "chat-0" },
      { op: "wait_for", ok: true, pane: "chat-0", output: "Ann: 6*7\n\nLoop: 42" },
    ]);
    expect(sleeps).toBe(9);
  });

  it("waits for a reply that matches", async () => {
    chat.reply(2, "42 earlier");
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      if (sleeps === 2) chat.lines = [...chat.lines, { id: 3, author: "Ann", bot: false, content: "say it's 42" }];
      if (sleeps === 4) chat.reply(4, "working on it");
      if (sleeps === 7) chat.reply(5, "it's 42");
    };
    chat.running = true;
    const results = await run([
      { op: "send_input", pane: "chat-side-1", text: "x" },
      { op: "send_input", pane: "chat", text: "say it's 42" },
      { op: "wait_for", pane: "chat", match: "it's \\d+" },
    ]);
    expect(results.at(-1)).toEqual({ op: "wait_for", ok: true, pane: "chat-0", output: "Ann: hi\n\nLoop: 42 earlier\n\nAnn: say it's 42\n\nLoop: working on it\n\nLoop: it's 42" });
    expect(sleeps).toBe(7);
  });

  it("without a send_input, waits for the chat to be idle a while", async () => {
    chat.running = true;
    host.onSleep = () => {
      if (host.clock >= 10_500) chat.running = false;
    };
    const started = host.clock;
    expect(await run([{ op: "wait_for", pane: "chat", quiet_ms: 300 }])).toEqual([{ op: "wait_for", ok: true, pane: "chat-0", output: "Ann: hi" }]);
    expect(host.clock - started).toBe(500 + 300);
  });

  it("fails when the chat pane closes while it waits", async () => {
    host.onSleep = () => host.chats.delete("c1:chat-0");
    expect(await run([{ op: "wait_for", pane: "chat", match: "never" }])).toEqual([{ op: "wait_for", ok: false, error: "pane chat-0 is no longer open" }]);
  });

  it("reads the new chat of a pane that remounted", async () => {
    const remounted = new FakeChat();
    remounted.reply(2, "42");
    host.onSleep = () => host.chats.set("c1:chat-0", remounted);
    expect(await run([{ op: "wait_for", pane: "chat", match: "42" }])).toEqual([{ op: "wait_for", ok: true, pane: "chat-0", output: "Ann: hi\n\nLoop: 42" }]);
  });

  it("gives up on a reply that never comes", async () => {
    expect(
      await run(
        [
          { op: "send_input", pane: "chat", text: "hi" },
          { op: "wait_for", pane: "chat" },
        ],
        300,
      ),
    ).toEqual([
      { op: "send_input", ok: true, pane: "chat-0" },
      { op: "wait_for", ok: false, error: "timed out waiting for pane chat-0's chat to reply" },
    ]);
    expect(await run([{ op: "wait_for", pane: "chat", match: "never" }], 300)).toEqual([{ op: "wait_for", ok: false, error: "timed out waiting for pane chat-0's chat to reply /never/" }]);
  });
});

describe("the side view", () => {
  let side: FakeSide;
  beforeEach(() => {
    side = new FakeSide();
    host.sides.set("c1", side);
  });

  it("opens a side view, as the pane side", async () => {
    expect(await run([{ op: "open_side", view: "shell" }])).toEqual([{ op: "open_side", ok: true, pane: "side" }]);
    expect(ws.side).toBe("shell");
    // Open already, it stays as it is.
    expect(await run([{ op: "open_side", view: "shell" }])).toEqual([{ op: "open_side", ok: true, pane: "side" }]);
    expect(ws.calls).toEqual(["openSide shell"]);
  });

  it("swaps the open side view for another", async () => {
    ws.side = "learn";
    expect(await run([{ op: "open_side", view: "explain" }])).toEqual([{ op: "open_side", ok: true, pane: "side" }]);
    expect(ws.side).toBe("explain");
  });

  it.each([
    { name: "no view", view: undefined, error: "view is required: learn, explain, edits, shell" },
    { name: "an unknown view", view: "git", error: 'unknown view "git"; use learn, explain, edits, shell' },
    { name: "the Subagent view", view: "subagent", error: 'unknown view "subagent"; use learn, explain, edits, shell' },
  ])("refuses to open $name", async ({ view, error }) => {
    expect(await run([{ op: "open_side", view }])).toEqual([{ op: "open_side", ok: false, error }]);
  });

  it("closes the side view", async () => {
    ws.side = "learn";
    expect(await run([{ op: "close_side" }])).toEqual([{ op: "close_side", ok: true }]);
    expect(ws.side).toBeUndefined();
    // Closed already, it stays as it is.
    expect(await run([{ op: "close_side" }])).toEqual([{ op: "close_side", ok: true }]);
    expect(ws.calls).toEqual(["closeSide"]);
  });

  it.each(["read_output", "send_input", "wait_for"])("refuses %s with no side view open", async (op) => {
    expect(await run([{ op, pane: "side", text: "ls" }])).toEqual([{ op, ok: false, error: "no side view is open; open_side {view} first" }]);
  });

  it.each(["read_output", "send_input", "wait_for"])("refuses %s with the Subagent view open", async (op) => {
    ws.side = "subagent";
    expect(await run([{ op, pane: "side", text: "ls" }])).toEqual([{ op, ok: false, error: "the Subagent view is open: steps don't reach it; close_side, or open_side another view" }]);
  });

  it.each(["learn", "explain", "edits"] as const)("reads the %s view's text", async (view) => {
    ws.side = view;
    expect(await run([{ op: "read_output", pane: "side", lines: 7 }])).toEqual([{ op: "read_output", ok: true, pane: "side", output: "write-up" }]);
    expect(side.reads).toEqual([`${view} 7`]);
  });

  it("refuses to read a side view that isn't shown yet", async () => {
    ws.side = "explain";
    host.sides.delete("c1");
    expect(await run([{ op: "read_output", pane: "side" }])).toEqual([{ op: "read_output", ok: false, error: "the side view isn't shown yet" }]);
  });

  it("opens the Shell view, types into its shell and reads it", async () => {
    const t = new FakeTerminal("shell");
    t.text = "/work";
    host.terminals.set("c1:side", t);
    expect(
      await run([
        { op: "open_side", view: "shell" },
        { op: "send_input", pane: "$1", text: "pwd" },
        { op: "wait_for", pane: "side", match: "work" },
        { op: "read_output", pane: "side", lines: 3 },
      ]),
    ).toEqual([
      { op: "open_side", ok: true, pane: "side" },
      { op: "send_input", ok: true, pane: "side" },
      { op: "wait_for", ok: false, error: "timed out waiting for pane side to print /work/" },
    ]);
    expect(t.sent).toEqual(["pwd\n"]);
    t.outputAt = host.clock + 1;
    expect(
      await run([
        { op: "wait_for", pane: "side", match: "work" },
        { op: "read_output", pane: "side", lines: 3 },
      ]),
    ).toEqual([
      { op: "wait_for", ok: true, pane: "side", output: "/work" },
      { op: "read_output", ok: true, pane: "side", output: "/work" },
    ]);
  });

  it("asks the Learn view's learn thread and waits for its reply", async () => {
    ws.side = "learn";
    const chat = new FakeChat();
    host.chats.set("c1:side", chat);
    host.onSleep = () => chat.reply(2, "done");
    expect(
      await run([
        { op: "send_input", pane: "side", text: "drop the gate rule" },
        { op: "wait_for", pane: "side" },
      ]),
    ).toEqual([
      { op: "send_input", ok: true, pane: "side" },
      { op: "wait_for", ok: true, pane: "side", output: "Ann: hi\n\nLoop: done" },
    ]);
    expect(chat.sent).toEqual(["drop the gate rule"]);
  });

  it("refuses input to the Explain view", async () => {
    ws.side = "explain";
    expect(await run([{ op: "send_input", pane: "side", text: "hi" }])).toEqual([
      { op: "send_input", ok: false, error: "send_input on the side view types into the Shell view or asks the Learn view's learn thread; the Explain view takes no input" },
    ]);
  });

  it("refuses input to the Edits view", async () => {
    ws.side = "edits";
    expect(await run([{ op: "send_input", pane: "side", text: "hi" }])).toEqual([{ op: "send_input", ok: false, error: "the Edits view's chat is read-only: only edits by voice run in it" }]);
  });

  it("waits for the Explain view to be idle", async () => {
    ws.side = "explain";
    side.running = true;
    let sleeps = 0;
    host.onSleep = () => {
      sleeps++;
      if (sleeps === 3) side.running = false;
    };
    expect(await run([{ op: "wait_for", pane: "side", quiet_ms: 100 }])).toEqual([{ op: "wait_for", ok: true, pane: "side", output: "write-up" }]);
    expect(sleeps).toBeGreaterThan(3);
  });

  it("waits for the Explain view to show a match", async () => {
    ws.side = "explain";
    side.text = "pending";
    host.onSleep = () => {
      side.text = "## turn #4 (done)";
    };
    expect(await run([{ op: "wait_for", pane: "side", match: "done" }])).toEqual([{ op: "wait_for", ok: true, pane: "side", output: "## turn #4 (done)" }]);
    expect(side.reads).toEqual(["explain 50", "explain 50", "explain 50"]);
  });

  it("fails when the Explain view closes while it waits", async () => {
    ws.side = "explain";
    host.onSleep = () => {
      ws.side = "learn";
    };
    expect(await run([{ op: "wait_for", pane: "side", match: "never" }])).toEqual([{ op: "wait_for", ok: false, error: "the Explain view is no longer open" }]);
  });
});

describe("runSteps, with a host that rejects with a non-Error", () => {
  it("reports the rejection of each host call as its text", async () => {
    host.openFile = () => Promise.reject("file gone");
    host.walkthrough = () => Promise.reject("load failed");
    expect(await run([{ op: "open_file", path: "main.go" }])).toEqual([{ op: "open_file", ok: false, error: "file gone" }]);
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 12 }])).toEqual([{ op: "open_walkthrough", ok: false, error: "load failed" }]);
    host.memoryFiles = () => Promise.reject("list failed");
    expect(await run([{ op: "open_memory_file", path: "/m/notes.md" }])).toEqual([{ op: "open_memory_file", ok: false, error: "list failed" }]);
  });

  it("reports a non-Error from showing a walkthrough", async () => {
    host.showWalkthrough = () => Promise.reject("show failed");
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 12 }])).toEqual([{ op: "open_walkthrough", ok: false, error: "show failed" }]);
  });

  it.each([
    ["a string", "chat went away", "chat went away"],
    ["nothing", undefined, "failed"],
  ])("reports showing a message rejected with %s", async (_name, reason, error) => {
    host.showMessage = () => Promise.reject(reason);
    expect(await run([{ op: "show_message", message_id: 7 }])).toEqual([{ op: "show_message", ok: false, error }]);
  });

  it("reports a chat send rejected with a non-Error", async () => {
    const chat = new FakeChat();
    chat.send = () => Promise.reject("send failed");
    host.chats.set("c1:chat", chat);
    expect(await run([{ op: "send_input", pane: "chat", text: "go" }])).toEqual([{ op: "send_input", ok: false, error: "send failed" }]);
  });
});

describe("runSteps, walkthrough step counts", () => {
  it("treats a walkthrough without steps as empty", async () => {
    host.walkthroughs.set(14, { id: 14, channel_id: "c1", title: "Bare", created_at: "2026-10-29T10:00:00Z", step_count: 0 });
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 14 }])).toEqual([{ op: "open_walkthrough", ok: false, error: "walkthrough 14 has no steps" }]);
  });

  it("says step in the singular for a one-step walkthrough", async () => {
    host.walkthroughs.set(15, { id: 15, channel_id: "c1", title: "One", created_at: "2026-10-29T10:00:00Z", step_count: 1, steps: [{ path: "main.go", start_line: 1, end_line: 2 }] });
    expect(await run([{ op: "open_walkthrough", walkthrough_id: 15, walkthrough_step: 2 }])).toEqual([
      { op: "open_walkthrough", ok: false, error: "walkthrough 15 has 1 step; walkthrough_step must be from 1 to 1" },
    ]);
  });
});

describe("runSteps, a tab with no panes", () => {
  it("lists none when the pane isn't there", async () => {
    ws.panes = [];
    expect(await run([{ op: "remove_pane", pane: "git" }])).toEqual([{ op: "remove_pane", ok: false, error: 'no pane "git" in the open tab; panes: none' }]);
  });
});
