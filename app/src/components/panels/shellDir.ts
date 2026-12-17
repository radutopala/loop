import type { PanelType } from "../../types/panels";

/** A shell "Open terminal here" can take somewhere: one on the host, or one
 * in the channel's container, where the workspace sits at its host paths. */
export type ShellKind = "host" | "docker";

/** A running shell pane, as "Open terminal here" reaches it. */
export interface Shell {
  send: (data: string) => void;
  focus: () => void;
}

const SHELL_PANEL: Record<ShellKind, PanelType> = { host: "host-shell", docker: "docker-shell" };

/** The shells running, by kind and channel, in the order they started. */
const shells = new Map<string, Map<string, Shell>>();
/** A dir waiting for the next shell of a kind and channel to start. */
const pendingDirs = new Map<string, string>();

const slot = (kind: ShellKind, channelId: string) => `${kind}:${channelId}`;

/** Makes a running shell reachable; the returned function undoes it. */
export function registerShell(kind: ShellKind, channelId: string, paneId: string, shell: Shell): () => void {
  const key = slot(kind, channelId);
  let panes = shells.get(key);
  if (!panes) {
    panes = new Map();
    shells.set(key, panes);
  }
  panes.set(paneId, shell);
  return () => {
    const now = shells.get(key);
    if (now?.get(paneId) !== shell) return;
    now.delete(paneId);
    if (now.size === 0) shells.delete(key);
  };
}

/** The dir a shell starting now should go to, once: then it's gone. */
export function takePendingShellDir(kind: ShellKind, channelId: string): string | undefined {
  const key = slot(kind, channelId);
  const dir = pendingDirs.get(key);
  pendingDirs.delete(key);
  return dir;
}

/** The line that takes a POSIX shell, or fish, to dir. */
export function cdCommand(dir: string): string {
  return `cd '${dir.replaceAll("'", "'\\''")}'\r`;
}

/**
 * Takes a shell of the kind to dir: the first one running goes there and
 * takes the focus; with none, the next one to start does, and its pane
 * opens beside anchorPanel. The pane is shown either way.
 */
export function openTerminalAt(kind: ShellKind, channelId: string, dir: string, anchorPanel: PanelType, events: EventTarget = window): void {
  const shell = shells.get(slot(kind, channelId))?.values().next().value;
  if (shell) {
    shell.send(cdCommand(dir));
    shell.focus();
  } else {
    pendingDirs.set(slot(kind, channelId), dir);
  }
  events.dispatchEvent(new CustomEvent("loop:open-panel", { detail: { channelId, panel: SHELL_PANEL[kind], anchorPanel } }));
}
