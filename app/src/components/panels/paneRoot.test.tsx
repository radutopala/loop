import { beforeEach, describe, expect, it } from "vitest";
import { loadPaneRoot, PANE_ROOT_KEY, savePaneRoot } from "./paneRoot";

describe("paneRoot", () => {
  beforeEach(() => localStorage.clear());

  it("keeps a non-primary root per channel and pane", () => {
    savePaneRoot("ch-1", "L1", 2);
    savePaneRoot("ch-2", "L1", 1);
    expect(loadPaneRoot("ch-1", "L1")).toBe(2);
    expect(loadPaneRoot("ch-2", "L1")).toBe(1);
    expect(loadPaneRoot("ch-1", "L2")).toBe(0);
  });

  it("drops the entry when the pane goes back to the primary root", () => {
    savePaneRoot("ch-1", "L1", 2);
    savePaneRoot("ch-1", "L1", 0);
    expect(localStorage.getItem(PANE_ROOT_KEY)).toBe("{}");
    expect(loadPaneRoot("ch-1", "L1")).toBe(0);
  });

  it("writes nothing for root 0 with no entry, or without a channel or pane", () => {
    savePaneRoot("ch-1", "L1", 0);
    savePaneRoot(null, "L1", 1);
    savePaneRoot("ch-1", undefined, 1);
    expect(localStorage.getItem(PANE_ROOT_KEY)).toBeNull();
    expect(loadPaneRoot(null, "L1")).toBe(0);
    expect(loadPaneRoot("ch-1", undefined)).toBe(0);
  });

  it.each([["x"], [-1], [1.5], [0]])("reads %j as the primary root", (saved) => {
    localStorage.setItem(PANE_ROOT_KEY, JSON.stringify({ "ch-1:L1": saved }));
    expect(loadPaneRoot("ch-1", "L1")).toBe(0);
  });
});
