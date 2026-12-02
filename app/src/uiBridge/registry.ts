import type { ChatPaneInput, MemoryOpener, SideReader, TerminalInput, WorkspaceController } from "./types";

// Where the mounted workspace, its agent terminals and its chats make themselves
// reachable to UI commands, and say when what a window reports changed.

const workspaces = new Map<string, WorkspaceController>();
const terminals = new Map<string, TerminalInput>();
const chats = new Map<string, ChatPaneInput>();
const sides = new Map<string, SideReader>();
const memoryPanels = new Map<string, MemoryOpener>();
const listeners = new Set<() => void>();

/** Registers the workspace of channelId; the returned function unregisters
 *  it, unless another has registered since. */
export function registerWorkspace(channelId: string, controller: WorkspaceController): () => void {
  workspaces.set(channelId, controller);
  notifyUiChanged();
  return () => {
    if (workspaces.get(channelId) !== controller) return;
    workspaces.delete(channelId);
    notifyUiChanged();
  };
}

export function getWorkspace(channelId: string): WorkspaceController | undefined {
  return workspaces.get(channelId);
}

const terminalKey = (channelId: string, paneId: string) => `${channelId}:${paneId}`;

/** Registers an agent terminal's input; the returned function unregisters
 *  it, unless another has registered since. */
export function registerTerminalInput(channelId: string, paneId: string, input: TerminalInput): () => void {
  const key = terminalKey(channelId, paneId);
  terminals.set(key, input);
  return () => {
    if (terminals.get(key) === input) terminals.delete(key);
  };
}

export function getTerminalInput(channelId: string, paneId: string): TerminalInput | undefined {
  return terminals.get(terminalKey(channelId, paneId));
}

/** Registers the chat of a chat or chat-side pane; the returned function
 *  unregisters it, unless another has registered since. */
export function registerChatInput(channelId: string, paneId: string, input: ChatPaneInput): () => void {
  const key = terminalKey(channelId, paneId);
  chats.set(key, input);
  return () => {
    if (chats.get(key) === input) chats.delete(key);
  };
}

export function getChatInput(channelId: string, paneId: string): ChatPaneInput | undefined {
  return chats.get(terminalKey(channelId, paneId));
}

/** Registers what channelId's Learn and Explain views show; the returned
 *  function unregisters it, unless another has registered since. */
export function registerSideReader(channelId: string, reader: SideReader): () => void {
  sides.set(channelId, reader);
  return () => {
    if (sides.get(channelId) === reader) sides.delete(channelId);
  };
}

export function getSideReader(channelId: string): SideReader | undefined {
  return sides.get(channelId);
}

/** Registers channelId's mounted memory panel; the returned function
 *  unregisters it, unless another has registered since. */
export function registerMemoryPanel(channelId: string, opener: MemoryOpener): () => void {
  memoryPanels.set(channelId, opener);
  return () => {
    if (memoryPanels.get(channelId) === opener) memoryPanels.delete(channelId);
  };
}

export function getMemoryPanel(channelId: string): MemoryOpener | undefined {
  return memoryPanels.get(channelId);
}

/** Says the open channel, its tabs or its panes changed. */
export function notifyUiChanged(): void {
  for (const fn of listeners) fn();
}

export function subscribeUiChanged(fn: () => void): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}
