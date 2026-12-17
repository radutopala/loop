import { afterEach, describe, expect, it, vi } from "vitest";
import { cdCommand, openTerminalAt, registerShell, takePendingShellDir } from "./shellDir";

describe("cdCommand", () => {
  it.each([
    ["/w/app", "cd '/w/app'\r"],
    ["/w/it's here", "cd '/w/it'\\''s here'\r"],
  ])("quotes %s", (dir, want) => {
    expect(cdCommand(dir)).toBe(want);
  });
});

describe("openTerminalAt", () => {
  const undo: (() => void)[] = [];
  afterEach(() => {
    for (const u of undo.splice(0)) u();
    takePendingShellDir("host", "ch");
  });
  const opened = () => {
    const events = new EventTarget();
    const seen: unknown[] = [];
    events.addEventListener("loop:open-panel", (e) => seen.push((e as CustomEvent).detail));
    return { events, seen };
  };

  it("takes the first running shell there and shows its pane", () => {
    const first = { send: vi.fn(), focus: vi.fn() };
    const second = { send: vi.fn(), focus: vi.fn() };
    undo.push(registerShell("host", "ch", "a", first), registerShell("host", "ch", "b", second));
    const { events, seen } = opened();
    openTerminalAt("host", "ch", "/w/app", "file-tree", events);
    expect(first.send).toHaveBeenCalledWith("cd '/w/app'\r");
    expect(first.focus).toHaveBeenCalled();
    expect(second.send).not.toHaveBeenCalled();
    expect(takePendingShellDir("host", "ch")).toBeUndefined();
    expect(seen).toEqual([{ channelId: "ch", panel: "host-shell", anchorPanel: "file-tree" }]);
  });

  it("keeps the dir for the next shell when none runs", () => {
    const other = { send: vi.fn(), focus: vi.fn() };
    undo.push(registerShell("host", "other", "a", other));
    const { events, seen } = opened();
    openTerminalAt("host", "ch", "/w/lib", "file-tree", events);
    expect(other.send).not.toHaveBeenCalled();
    expect(seen).toHaveLength(1);
    expect(takePendingShellDir("host", "ch")).toBe("/w/lib");
    expect(takePendingShellDir("host", "ch")).toBeUndefined();
  });

  it("keeps host and Docker shells apart, and opens a Docker pane", () => {
    const host = { send: vi.fn(), focus: vi.fn() };
    undo.push(registerShell("host", "ch", "h", host));
    const { events, seen } = opened();
    openTerminalAt("docker", "ch", "/w/app", "file-tree", events);
    expect(host.send).not.toHaveBeenCalled();
    expect(seen).toEqual([{ channelId: "ch", panel: "docker-shell", anchorPanel: "file-tree" }]);
    expect(takePendingShellDir("host", "ch")).toBeUndefined();
    expect(takePendingShellDir("docker", "ch")).toBe("/w/app");
  });

  it("dispatches on the window by default", () => {
    const seen = vi.fn();
    window.addEventListener("loop:open-panel", seen);
    openTerminalAt("host", "ch", "/w", "file-tree");
    window.removeEventListener("loop:open-panel", seen);
    expect(seen).toHaveBeenCalledTimes(1);
  });
});

describe("registerShell", () => {
  it("unregisters only what it registered", () => {
    const old = { send: vi.fn(), focus: vi.fn() };
    const fresh = { send: vi.fn(), focus: vi.fn() };
    const undoOld = registerShell("host", "ch", "p", old);
    const undoFresh = registerShell("host", "ch", "p", fresh);
    undoOld();
    openTerminalAt("host", "ch", "/w", "file-tree", new EventTarget());
    expect(fresh.send).toHaveBeenCalled();
    undoFresh();
    undoFresh();
    openTerminalAt("host", "ch", "/x", "file-tree", new EventTarget());
    expect(fresh.send).toHaveBeenCalledTimes(1);
    expect(takePendingShellDir("host", "ch")).toBe("/x");
  });
});
