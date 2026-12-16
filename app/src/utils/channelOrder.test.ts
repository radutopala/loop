// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { channel } from "../test/chat-bits-sidebar-list-channel";
import { applyOrder, LEGACY_CHANNEL_ORDER_KEY, LEGACY_THREAD_ORDER_KEY, legacyOrders, moveTo, sortByPosition, uploadLegacyOrders } from "./channelOrder";

const ids = (list: { id: string }[]) => list.map((c) => c.id);

// Top-level a, b, c (by name, as the migration backfills them) and a's threads.
const rows = [
  channel({ id: "a", name: "a", position: 0 }),
  channel({ id: "b", name: "b", position: 1 }),
  channel({ id: "c", name: "c", position: 2 }),
  channel({ id: "t1", parent_id: "a", position: 0 }),
  channel({ id: "t2", parent_id: "a", position: 1 }),
  channel({ id: "t3", parent_id: "a", position: 2 }),
];

beforeEach(() => localStorage.clear());

describe("sortByPosition", () => {
  it("sorts by position and keeps ties, and rows without one, in their order", () => {
    const list = [channel({ id: "x", position: 1 }), channel({ id: "y" }), channel({ id: "z", position: 0 }), channel({ id: "w", position: 1 })];
    expect(ids(sortByPosition(list))).toEqual(["y", "z", "x", "w"]);
    expect(ids(list)).toEqual(["x", "y", "z", "w"]);
  });
});

describe("moveTo", () => {
  it.each([
    ["down", "a", "c", ["b", "c", "a"]],
    ["up", "c", "a", ["c", "a", "b"]],
    ["onto itself", "b", "b", null],
    ["a missing source", "x", "a", null],
    ["a missing target", "a", "x", null],
  ])("moves %s", (_name, source, target, want) => {
    expect(moveTo(["a", "b", "c"], source, target)).toEqual(want);
  });
});

describe("applyOrder", () => {
  it("sets a listed row's position to its index and leaves the rest", () => {
    const c = channel({ id: "b", position: 7 });
    expect(applyOrder(c, ["a", "b"]).position).toBe(1);
    expect(applyOrder(c, ["a"])).toBe(c);
  });
});

describe("legacyOrders", () => {
  it("is empty when nothing was saved", () => {
    expect(legacyOrders(rows)).toEqual(new Map());
  });

  it("puts the saved ids first and the rest after them by position", () => {
    localStorage.setItem(LEGACY_CHANNEL_ORDER_KEY, JSON.stringify(["c", "gone", "a", "c"]));
    localStorage.setItem(LEGACY_THREAD_ORDER_KEY, JSON.stringify({ a: ["t3"], gone: ["x"], b: [], "": ["a"], c: "bad" }));
    expect(legacyOrders(rows)).toEqual(
      new Map([
        ["", ["c", "a", "b"]],
        ["a", ["t3", "t1", "t2"]],
      ]),
    );
  });

  it("ignores saved values of the wrong shape", () => {
    localStorage.setItem(LEGACY_CHANNEL_ORDER_KEY, JSON.stringify({ a: 1 }));
    localStorage.setItem(LEGACY_THREAD_ORDER_KEY, JSON.stringify(5));
    expect(legacyOrders(rows)).toEqual(new Map());
  });
});

describe("uploadLegacyOrders", () => {
  it("saves each order and then removes the keys", async () => {
    localStorage.setItem(LEGACY_CHANNEL_ORDER_KEY, JSON.stringify(["b"]));
    localStorage.setItem(LEGACY_THREAD_ORDER_KEY, JSON.stringify({ a: ["t2"] }));
    const save = vi.fn().mockResolvedValue(undefined);
    const sent = await uploadLegacyOrders(rows, save);
    expect(save.mock.calls).toEqual([
      ["", ["b", "a", "c"]],
      ["a", ["t2", "t1", "t3"]],
    ]);
    expect(sent.size).toBe(2);
    expect(localStorage.getItem(LEGACY_CHANNEL_ORDER_KEY)).toBeNull();
    expect(localStorage.getItem(LEGACY_THREAD_ORDER_KEY)).toBeNull();
  });

  it("removes keys that hold nothing to send", async () => {
    localStorage.setItem(LEGACY_CHANNEL_ORDER_KEY, JSON.stringify(["gone"]));
    const save = vi.fn();
    expect((await uploadLegacyOrders(rows, save)).size).toBe(0);
    expect(save).not.toHaveBeenCalled();
    expect(localStorage.getItem(LEGACY_CHANNEL_ORDER_KEY)).toBeNull();
  });

  it("keeps the keys for the next launch when a save fails", async () => {
    localStorage.setItem(LEGACY_CHANNEL_ORDER_KEY, JSON.stringify(["b"]));
    await expect(uploadLegacyOrders(rows, vi.fn().mockRejectedValue(new Error("down")))).rejects.toThrow("down");
    expect(localStorage.getItem(LEGACY_CHANNEL_ORDER_KEY)).toBe('["b"]');
  });
});
