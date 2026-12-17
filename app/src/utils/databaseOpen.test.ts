// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DATABASE_OPEN_EVENT, forgetDatabase, isDatabasePath, openDatabase, recentDatabases, rememberDatabase, targetKey } from "./databaseOpen";

beforeEach(() => localStorage.clear());

describe("isDatabasePath", () => {
  it.each([
    ["app.db", true],
    ["data/App.SQLITE", true],
    ["x.sqlite3", true],
    ["x.db3", true],
    ["data/Sales.CSV", true],
    ["x.tsv", true],
    ["x.dbx", false],
    ["notes.txt", false],
  ])("%s → %s", (path, want) => {
    expect(isDatabasePath(path)).toBe(want);
  });
});

describe("recent databases", () => {
  it("starts empty", () => {
    expect(recentDatabases("ch")).toEqual([]);
  });

  it("puts the latest first without repeats, keeping ten", () => {
    for (let i = 0; i < 12; i++) rememberDatabase("ch", { root: 0, path: `${i}.db` });
    const list = rememberDatabase("ch", { root: 0, path: "5.db" });
    expect(list).toHaveLength(10);
    expect(list[0]).toEqual({ root: 0, path: "5.db" });
    expect(list.filter((t) => t.path === "5.db")).toHaveLength(1);
    expect(recentDatabases("ch")).toEqual(list);
    expect(recentDatabases("other")).toEqual([]);
  });

  it("tells roots apart", () => {
    rememberDatabase("ch", { root: 0, path: "a.db" });
    rememberDatabase("ch", { root: 1, path: "a.db" });
    expect(recentDatabases("ch").map(targetKey)).toEqual(["1:a.db", "0:a.db"]);
  });

  it("forgets one", () => {
    rememberDatabase("ch", { root: 0, path: "a.db" });
    rememberDatabase("ch", { root: 0, path: "b.db" });
    expect(forgetDatabase("ch", { root: 0, path: "a.db" })).toEqual([{ root: 0, path: "b.db" }]);
    expect(recentDatabases("ch")).toEqual([{ root: 0, path: "b.db" }]);
  });
});

describe("openDatabase", () => {
  it("remembers it, asks for the pane and tells the pane", () => {
    const events = new EventTarget();
    const seen: [string, unknown][] = [];
    const listen = (type: string) => events.addEventListener(type, (e) => seen.push([type, (e as CustomEvent).detail]));
    listen("loop:open-panel");
    listen(DATABASE_OPEN_EVENT);
    openDatabase("ch", { root: 1, path: "a.db" }, "file-tree", events);
    expect(recentDatabases("ch")).toEqual([{ root: 1, path: "a.db" }]);
    expect(seen).toEqual([
      ["loop:open-panel", { channelId: "ch", panel: "database", anchorPanel: "file-tree" }],
      [DATABASE_OPEN_EVENT, { channelId: "ch", target: { root: 1, path: "a.db" } }],
    ]);
  });

  it("dispatches on the window by default", () => {
    const spy = vi.fn();
    window.addEventListener(DATABASE_OPEN_EVENT, spy);
    openDatabase("ch", { root: 0, path: "a.db" }, "editor");
    window.removeEventListener(DATABASE_OPEN_EVENT, spy);
    expect(spy).toHaveBeenCalledOnce();
  });
});
