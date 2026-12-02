import { describe, expect, it, vi } from "vitest";
import {
  getChatInput,
  getMemoryPanel,
  getSideReader,
  getTerminalInput,
  getWorkspace,
  notifyUiChanged,
  registerChatInput,
  registerMemoryPanel,
  registerSideReader,
  registerTerminalInput,
  registerWorkspace,
  subscribeUiChanged,
} from "./registry";
import type { ChatPaneInput, MemoryOpener, SideReader, TerminalInput, WorkspaceController } from "./types";

const workspace = () => ({}) as WorkspaceController;
const terminal = () => ({}) as TerminalInput;
const chat = () => ({}) as ChatPaneInput;

describe("registry", () => {
  it("registers a workspace and says so", () => {
    const changed = vi.fn();
    const unsubscribe = subscribeUiChanged(changed);
    const a = workspace();
    const unregister = registerWorkspace("c1", a);
    expect(getWorkspace("c1")).toBe(a);
    expect(changed).toHaveBeenCalledTimes(1);
    unregister();
    expect(getWorkspace("c1")).toBeUndefined();
    expect(changed).toHaveBeenCalledTimes(2);
    unsubscribe();
    notifyUiChanged();
    expect(changed).toHaveBeenCalledTimes(2);
  });

  it("keeps a newer workspace when an older one unregisters", () => {
    const unregisterOld = registerWorkspace("c1", workspace());
    const b = workspace();
    const unregister = registerWorkspace("c1", b);
    unregisterOld();
    expect(getWorkspace("c1")).toBe(b);
    unregister();
  });

  it("registers a terminal's input by channel and pane", () => {
    const old = terminal();
    const unregisterOld = registerTerminalInput("c1", "docker-agent-0", old);
    const t = terminal();
    const unregister = registerTerminalInput("c1", "docker-agent-0", t);
    unregisterOld();
    expect(getTerminalInput("c1", "docker-agent-0")).toBe(t);
    expect(getTerminalInput("c2", "docker-agent-0")).toBeUndefined();
    unregister();
    expect(getTerminalInput("c1", "docker-agent-0")).toBeUndefined();
  });

  it("registers a chat pane's input by channel and pane", () => {
    const old = chat();
    const unregisterOld = registerChatInput("c1", "chat-side-0", old);
    const c = chat();
    const unregister = registerChatInput("c1", "chat-side-0", c);
    unregisterOld();
    expect(getChatInput("c1", "chat-side-0")).toBe(c);
    expect(getChatInput("c2", "chat-side-0")).toBeUndefined();
    expect(getTerminalInput("c1", "chat-side-0")).toBeUndefined();
    unregister();
    expect(getChatInput("c1", "chat-side-0")).toBeUndefined();
  });

  it("registers a channel's side reader", () => {
    const old = {} as SideReader;
    const unregisterOld = registerSideReader("c1", old);
    const r = {} as SideReader;
    const unregister = registerSideReader("c1", r);
    unregisterOld();
    expect(getSideReader("c1")).toBe(r);
    expect(getSideReader("c2")).toBeUndefined();
    unregister();
    expect(getSideReader("c1")).toBeUndefined();
  });

  it("registers a channel's memory panel", () => {
    const old: MemoryOpener = { open: () => {} };
    const unregisterOld = registerMemoryPanel("c1", old);
    const p: MemoryOpener = { open: () => {} };
    const unregister = registerMemoryPanel("c1", p);
    unregisterOld();
    expect(getMemoryPanel("c1")).toBe(p);
    expect(getMemoryPanel("c2")).toBeUndefined();
    unregister();
    expect(getMemoryPanel("c1")).toBeUndefined();
  });
});
