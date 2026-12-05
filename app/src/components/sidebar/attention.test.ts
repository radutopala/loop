import { describe, expect, it } from "vitest";
import { pruneToLit, rollupBelow } from "./attention";

const t = (id: string) => ({ id });

describe("pruneToLit", () => {
  const tree = {
    proj: [t("a"), t("b"), t("c")],
    a: [t("a1"), t("a2")],
    a1: [t("a1x")],
    b: [t("b1")],
  };

  it.each([
    { name: "nothing lit drops every parent", lit: [] as string[], want: {} },
    { name: "a lit leaf keeps its ancestors only", lit: ["a1x"], want: { proj: [t("a")], a: [t("a1")], a1: [t("a1x")] } },
    { name: "a lit thread doesn't keep its unlit children", lit: ["b"], want: { proj: [t("b")] } },
    { name: "siblings are each judged", lit: ["a2", "c"], want: { proj: [t("a"), t("c")], a: [t("a2")] } },
    { name: "a lit top-level row alone keeps no threads", lit: ["proj"], want: {} },
  ])("$name", ({ lit, want }) => {
    expect(pruneToLit(tree, (id) => lit.includes(id))).toEqual(want);
  });

  it("survives a parent cycle", () => {
    const cyclic = { x: [t("y")], y: [t("x")] };
    expect(pruneToLit(cyclic, (id) => id === "y").x).toEqual([t("y")]);
  });
});

describe("rollupBelow", () => {
  type S = { id: string; run?: boolean };
  const s = (id: string, run = false): S => ({ id, run });
  const lit: Record<string, string[]> = { gate: ["a1", "b"], ci: ["a1x"], ask: [] };
  const has = (kind: string, id: string) => lit[kind]?.includes(id) ?? false;
  const kinds = ["gate", "ask", "ci"];

  it("counts each pill at any depth, in display order", () => {
    const got = rollupBelow([s("a"), s("b")], { a: [s("a1")], a1: [s("a1x")] }, kinds, has, (t) => !!t.run);
    expect(got).toEqual({
      pills: [
        { kind: "gate", count: 2 },
        { kind: "ci", count: 1 },
      ],
      running: false,
    });
  });

  it.each<[string, S[], Record<string, S[]> | undefined, boolean]>([
    ["a running thread", [s("a", true)], undefined, true],
    ["a running grandchild", [s("a")], { a: [s("a1", true)] }, true],
    ["nothing running", [s("a")], { a: [s("a1")] }, false],
  ])("reports %s", (_, threads, byParent, want) => {
    expect(rollupBelow(threads, byParent, kinds, has, (t) => !!t.run).running).toBe(want);
  });

  it("counts a session once through a cycle", () => {
    const got = rollupBelow([s("b")], { b: [s("b")] }, kinds, has, () => false);
    expect(got.pills).toEqual([{ kind: "gate", count: 1 }]);
  });

  it("is empty with no threads", () => {
    expect(rollupBelow([], {}, kinds, has, () => true)).toEqual({ pills: [], running: false });
  });
});
