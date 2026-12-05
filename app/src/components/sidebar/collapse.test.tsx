import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { COLLAPSED_STORAGE_KEY, pruneCollapsed, useCollapsed } from "./collapse";

const stored = () => JSON.parse(localStorage.getItem(COLLAPSED_STORAGE_KEY) ?? "null");

describe("useCollapsed", () => {
  beforeEach(() => localStorage.clear());

  it.each<[string, string | null, boolean]>([
    ["nothing stored", null, false],
    ["the id stored", JSON.stringify(["a", "c1"]), true],
    ["another id stored", JSON.stringify(["a"]), false],
    ["a non-list", JSON.stringify({ c1: true }), false],
    ["non-string entries", JSON.stringify([1, null, "c1"]), true],
  ])("starts from %s", (_, raw, want) => {
    if (raw !== null) localStorage.setItem(COLLAPSED_STORAGE_KEY, raw);
    const { result } = renderHook(() => useCollapsed("c1"));
    expect(result.current[0]).toBe(want);
  });

  it("remembers a collapse across mounts and forgets it on expand", () => {
    localStorage.setItem(COLLAPSED_STORAGE_KEY, JSON.stringify(["other"]));
    const first = renderHook(() => useCollapsed("c1"));
    act(() => first.result.current[1](true));
    expect(first.result.current[0]).toBe(true);
    expect(stored()).toEqual(["other", "c1"]);
    first.unmount();

    const second = renderHook(() => useCollapsed("c1"));
    expect(second.result.current[0]).toBe(true);
    act(() => second.result.current[1](false));
    expect(second.result.current[0]).toBe(false);
    expect(stored()).toEqual(["other"]);
  });

  it("stores an id once however often it's collapsed", () => {
    const { result } = renderHook(() => useCollapsed("c1"));
    act(() => result.current[1](true));
    act(() => result.current[1](true));
    expect(stored()).toEqual(["c1"]);
  });
});

describe("pruneCollapsed", () => {
  beforeEach(() => localStorage.clear());

  it("drops the ids of rows that are gone", () => {
    localStorage.setItem(COLLAPSED_STORAGE_KEY, JSON.stringify(["a", "gone", "b"]));
    pruneCollapsed(new Set(["a", "b", "c"]));
    expect(stored()).toEqual(["a", "b"]);
  });

  it("leaves storage alone when every id still exists", () => {
    localStorage.setItem(COLLAPSED_STORAGE_KEY, JSON.stringify(["a"]));
    const spy = vi.spyOn(Storage.prototype, "setItem");
    pruneCollapsed(new Set(["a"]));
    expect(spy).not.toHaveBeenCalled();
    spy.mockRestore();
  });
});
