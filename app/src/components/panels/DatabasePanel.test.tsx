import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { type DbObject, type DbSchema, fetchDbSchema } from "../../api/database";
import { searchFiles } from "../../api/files";
import { DATABASE_OPEN_EVENT, DB_EXTENSIONS, recentDatabases, rememberDatabase } from "../../utils/databaseOpen";
import { DatabasePanel, objectTip, tabsKey } from "./DatabasePanel";

vi.mock("../../api/database", () => ({ fetchDbSchema: vi.fn() }));
vi.mock("../../api/files", () => ({ searchFiles: vi.fn() }));
// The console and table views have their own tests; stand in what they're given.
vi.mock("./DbConsole", () => ({
  DbConsole: ({ target, objects }: { target: { path: string }; objects: DbObject[] }) => <div data-testid="console-stub" data-path={target.path} data-objects={objects.map((o) => o.name).join(",")} />,
}));
vi.mock("./DbTableView", () => ({
  DbTableView: ({ table, reload }: { table: string; reload: number }) => <div data-testid="table-stub" data-table={table} data-reload={reload} />,
}));

const A = { root: 0, path: "a.db" };
const B = { root: 1, path: "data/b.sqlite" };

const schema: DbSchema = {
  objects: [
    { type: "table", name: "notes", columns: [{ name: "id", type: "INTEGER", pk: 1, not_null: true }], foreign_keys: [] },
    { type: "table", name: "tags" },
    { type: "view", name: "recent" },
    { type: "index", name: "notes_by_id", table: "notes", sql: "CREATE INDEX notes_by_id ON notes(id)" },
    { type: "trigger", name: "touch", table: "notes" },
  ],
} as DbSchema;

function files(...paths: [number, string][]) {
  return paths.map(([root_index, rel_path]) => ({ root_index, rel_path })) as never;
}

const objectNames = () => screen.queryAllByTestId("db-object").map((o) => o.dataset.name);
const activeTab = () => screen.getAllByRole("tab").find((t) => t.getAttribute("aria-selected") === "true")!;

beforeEach(() => {
  localStorage.clear();
  vi.mocked(fetchDbSchema).mockReset();
  vi.mocked(searchFiles).mockReset();
  vi.mocked(searchFiles).mockResolvedValue([]);
});

/** A request that waits until its signal, the last argument, aborts it. */
const untilAborted = (...args: unknown[]) => new Promise<never>((_, reject) => (args.at(-1) as AbortSignal).addEventListener("abort", () => reject(new DOMException("aborted", "AbortError"))));

describe("objectTip", () => {
  it("lists a table's columns with their keys", () => {
    expect(
      objectTip({
        type: "table",
        name: "notes",
        columns: [
          { name: "id", type: "INTEGER", pk: 1, not_null: true },
          { name: "tag", type: "TEXT", pk: 0, not_null: false },
          { name: "owner", type: "", pk: 0, not_null: false },
        ],
        foreign_keys: [
          { from: "tag", table: "tags", to: "name" },
          { from: "owner", table: "users", to: "" },
        ],
      } as DbObject),
    ).toBe("notes\nid integer pk not null\ntag text → tags.name\nowner → users");
  });

  it("names a view with no columns", () => {
    expect(objectTip({ type: "view", name: "v" })).toBe("v");
  });

  it("shows an index's or trigger's SQL", () => {
    expect(objectTip({ type: "index", name: "i", table: "t", sql: "CREATE INDEX i ON t(a)" })).toBe("i on t\nCREATE INDEX i ON t(a)");
    expect(objectTip({ type: "index", name: "i", table: "t" })).toBe("i on t\n");
  });

  it("shows why an object couldn't be read", () => {
    expect(objectTip({ type: "table", name: "broken", error: "malformed" })).toBe("broken\nmalformed");
  });
});

describe("DatabasePanel", () => {
  it("asks for a database when none was opened", () => {
    render(<DatabasePanel channelId="ch" />);
    expect(screen.getByTestId("db-empty").textContent).toContain(".db, .sqlite, .sqlite3, .db3, .csv, .tsv");
    expect(screen.getByTestId("db-picker").textContent).toBe("Open a database… ▾");
    expect(screen.getByTestId<HTMLButtonElement>("db-refresh").disabled).toBe(true);
    expect(fetchDbSchema).not.toHaveBeenCalled();
  });

  it("opens the latest database and groups its schema, indexes and triggers folded", async () => {
    rememberDatabase("ch", B);
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    expect(fetchDbSchema).toHaveBeenCalledWith("ch", A, expect.any(AbortSignal));
    expect(screen.getByTestId("db-picker").textContent).toBe("a.db ▾");
    expect(screen.getByTestId("db-group-table").textContent).toBe("▾ Tables (2)");
    expect(screen.getByTestId("db-group-index").textContent).toBe("▸ Indexes (1)");
    expect(objectNames()).toEqual(["notes", "tags", "recent"]);
    expect(screen.getByTestId("console-stub").dataset.objects).toBe("notes,tags,recent");

    fireEvent.click(screen.getByTestId("db-group-index"));
    fireEvent.click(screen.getByTestId("db-group-table"));
    expect(objectNames()).toEqual(["recent", "notes_by_id"]);
    // An index doesn't open as a tab.
    fireEvent.click(screen.getByText("notes_by_id"));
    expect(screen.queryAllByTestId("db-tab")).toHaveLength(0);
  });

  it("reopens a database on the tabs it last had", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    const first = render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    fireEvent.click(screen.getByText("notes"));
    fireEvent.click(screen.getByText("recent"));
    fireEvent.click(screen.getAllByTestId("db-tab")[0]!);
    expect(JSON.parse(localStorage.getItem(tabsKey("ch", A))!)).toEqual({ tabs: ["notes", "recent"], active: "notes" });
    first.unmount();

    const again = render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    expect(screen.getAllByTestId("db-tab").map((t) => t.dataset.name)).toEqual(["notes", "recent"]);
    expect(activeTab().dataset.name).toBe("notes");

    // Closing the last tab forgets them.
    fireEvent.click(screen.getByLabelText("Close notes"));
    fireEvent.click(screen.getByLabelText("Close recent"));
    expect(localStorage.getItem(tabsKey("ch", A))).toBeNull();
    again.unmount();
  });

  it("keeps each database's tabs apart", async () => {
    rememberDatabase("ch", A);
    localStorage.setItem(tabsKey("ch", B), JSON.stringify({ tabs: ["gone", "tags"], active: "tags" }));
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    fireEvent.click(screen.getByText("notes"));

    act(() => {
      window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: B } }));
    });
    await waitFor(() => expect(screen.getAllByTestId("db-tab").map((t) => t.dataset.name)).toEqual(["tags"]));
    expect(activeTab().dataset.name).toBe("tags");
    expect(JSON.parse(localStorage.getItem(tabsKey("ch", A))!)).toEqual({ tabs: ["notes"], active: "notes" });
  });

  it("closes saved tabs on tables that are gone, and ignores a broken save", async () => {
    rememberDatabase("ch", A);
    localStorage.setItem(tabsKey("ch", A), JSON.stringify({ tabs: ["dropped", 7, "notes"], active: "dropped" }));
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    const first = render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getAllByTestId("db-tab").map((t) => t.dataset.name)).toEqual(["notes"]));
    expect(activeTab().dataset.testid).toBe("db-tab-console");
    first.unmount();

    // The trimmed list is what's kept; a save in the wrong shape opens on the console.
    expect(JSON.parse(localStorage.getItem(tabsKey("ch", A))!)).toEqual({ tabs: ["notes"], active: "" });
    localStorage.setItem(tabsKey("ch", A), JSON.stringify({ tabs: "notes", active: 3 }));
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    expect(screen.queryAllByTestId("db-tab")).toHaveLength(0);
    expect(activeTab().dataset.testid).toBe("db-tab-console");
  });

  it("says when the database has no tables", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue({ objects: [] } as unknown as DbSchema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema").textContent).toBe("No tables"));
  });

  it("marks an object that couldn't be read", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue({ objects: [{ type: "table", name: "broken", error: "malformed" }] } as DbSchema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(objectNames()).toEqual(["broken"]));
    expect(screen.getByText("broken").style.color).not.toBe(screen.getByTestId("db-group-table").style.color);
  });

  it("opens tables as tabs beside the console, and closes them", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    expect(activeTab().dataset.testid).toBe("db-tab-console");

    fireEvent.click(screen.getByText("notes"));
    fireEvent.click(screen.getByText("recent"));
    fireEvent.click(screen.getAllByText("notes")[0]!);
    expect(screen.getAllByTestId("db-tab").map((t) => t.dataset.name)).toEqual(["notes", "recent"]);
    expect(activeTab().dataset.name).toBe("notes");
    expect(screen.getAllByTestId("table-stub").map((t) => t.dataset.table)).toEqual(["notes", "recent"]);

    fireEvent.click(screen.getByTestId("db-tab-console"));
    expect(activeTab().dataset.testid).toBe("db-tab-console");
    fireEvent.click(screen.getAllByTestId("db-tab")[1]!);
    expect(activeTab().dataset.name).toBe("recent");

    // Closing a tab that isn't shown keeps the one that is.
    fireEvent.click(screen.getByLabelText("Close notes"));
    expect(activeTab().dataset.name).toBe("recent");
    // Closing the shown one goes back to the console.
    fireEvent.click(screen.getByLabelText("Close recent"));
    expect(activeTab().dataset.testid).toBe("db-tab-console");
    expect(screen.queryAllByTestId("db-tab")).toHaveLength(0);
  });

  it("reads the schema and the views again on Refresh", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    fireEvent.click(screen.getByText("notes"));
    fireEvent.click(screen.getByTestId("db-refresh"));
    await waitFor(() => expect(fetchDbSchema).toHaveBeenCalledTimes(2));
    expect(screen.getByTestId("table-stub").dataset.reload).toBe("1");
  });

  it("shows a schema that can't be read, and clears it once it can", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockRejectedValueOnce(new Error("not a SQLite database")).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-error").textContent).toBe("not a SQLite database"));
    expect(recentDatabases("ch")).toEqual([A]);
    fireEvent.click(screen.getByTestId("db-refresh"));
    await waitFor(() => expect(screen.queryByTestId("db-error")).toBeNull());
    expect(screen.getByTestId("db-schema")).toBeTruthy();
  });

  it("forgets a database that's gone", async () => {
    rememberDatabase("ch", B);
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockRejectedValue(new Error("database not found"));
    render(<DatabasePanel channelId="ch" />);
    await waitFor(() => expect(screen.getByTestId("db-error")).toBeTruthy());
    expect(recentDatabases("ch")).toEqual([B]);
    fireEvent.click(screen.getByTestId("db-picker"));
    expect(screen.getAllByTestId("db-recent").map((r) => r.textContent)).toEqual(["data/b.sqlite"]);
  });

  it("drops the schema of a database it no longer shows", async () => {
    rememberDatabase("ch", A);
    let resolveA!: (s: DbSchema) => void;
    let rejectB!: (e: Error) => void;
    vi.mocked(fetchDbSchema)
      .mockReturnValueOnce(new Promise((r) => (resolveA = r)))
      .mockReturnValueOnce(new Promise((_, r) => (rejectB = r)))
      .mockResolvedValue({ objects: [{ type: "table", name: "c_only" }] } as DbSchema);
    render(<DatabasePanel channelId="ch" />);
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: B } })));
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: { root: 0, path: "c.db" } } })));
    await waitFor(() => expect(objectNames()).toEqual(["c_only"]));
    await act(async () => {
      resolveA(schema);
      rejectB(new Error("database not found"));
    });
    expect(objectNames()).toEqual(["c_only"]);
    expect(screen.queryByTestId("db-error")).toBeNull();
  });

  it("opens what another panel asks for in this channel, starting on the console", async () => {
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    render(<DatabasePanel channelId="ch" />);
    // Another channel's request isn't this panel's.
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "other", target: A } })));
    expect(screen.getByTestId("db-empty")).toBeTruthy();

    rememberDatabase("ch", A);
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: A } })));
    await waitFor(() => expect(screen.getByTestId("db-schema")).toBeTruthy());
    fireEvent.click(screen.getByText("notes"));

    // The same database again keeps its tabs.
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: { ...A } } })));
    expect(screen.getAllByTestId("db-tab")).toHaveLength(1);
    expect(fetchDbSchema).toHaveBeenCalledTimes(1);

    // Another one starts over.
    act(() => window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: B } })));
    await waitFor(() => expect(screen.getByTestId("console-stub").dataset.path).toBe("data/b.sqlite"));
    expect(screen.queryAllByTestId("db-tab")).toHaveLength(0);
  });

  it("stops reading a schema when another database opens, or the panel closes", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockImplementation(untilAborted);
    const { unmount } = render(<DatabasePanel channelId="ch" />);
    const first = vi.mocked(fetchDbSchema).mock.lastCall![2]!;
    act(() => {
      window.dispatchEvent(new CustomEvent(DATABASE_OPEN_EVENT, { detail: { channelId: "ch", target: B } }));
    });
    expect(first.aborted).toBe(true);
    await act(async () => {});
    // A stopped read neither shows an error nor forgets the database.
    expect(screen.queryByTestId("db-error")).toBeNull();
    expect(recentDatabases("ch")).toContainEqual(A);
    const second = vi.mocked(fetchDbSchema).mock.lastCall![2]!;
    unmount();
    expect(second.aborted).toBe(true);
  });
});

describe("DatabasePicker", () => {
  it("lists recent databases and the folders' database files", async () => {
    rememberDatabase("ch", B);
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    vi.mocked(searchFiles).mockImplementation(async (_ch, q) =>
      q === ".db" ? files([0, "a.db"], [0, "x/app.db"], [0, "x/app.db"], [0, "notes.db.txt"]) : q === ".sqlite" ? files([2, "x/app.db"]) : [],
    );
    render(<DatabasePanel channelId="ch" />);
    fireEvent.click(screen.getByTestId("db-picker"));
    await waitFor(() => expect(screen.getAllByTestId("db-found").map((r) => r.textContent)).toEqual(["x/app.db", "x/app.db"]));
    expect(searchFiles).toHaveBeenCalledTimes(DB_EXTENSIONS.length);
    expect(searchFiles).toHaveBeenCalledWith("ch", ".sqlite3", 50);
    expect(searchFiles).toHaveBeenCalledWith("ch", ".tsv", 50);
    const menu = screen.getByTestId("db-picker-menu");
    expect(within(menu).getByText("Recent")).toBeTruthy();
    expect(within(menu).getByText("In this channel's folders")).toBeTruthy();
    expect(screen.getAllByTestId("db-recent").map((r) => [r.textContent, r.getAttribute("aria-selected")])).toEqual([
      ["a.db", "true"],
      ["data/b.sqlite", "false"],
    ]);

    fireEvent.click(screen.getAllByTestId("db-found")[1]!);
    expect(screen.queryByTestId("db-picker-menu")).toBeNull();
    expect(screen.getByTestId("db-picker").textContent).toBe("x/app.db ▾");
    await waitFor(() => expect(fetchDbSchema).toHaveBeenLastCalledWith("ch", { root: 2, path: "x/app.db" }, expect.any(AbortSignal)));
    expect(recentDatabases("ch")[0]).toEqual({ root: 2, path: "x/app.db" });
  });

  it("finds files by name and says when there are none", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    vi.mocked(searchFiles).mockImplementation(async (_ch, q) => (q === "app" ? files([0, "app.db"], [0, "app.ts"]) : []));
    render(<DatabasePanel channelId="ch" />);
    fireEvent.click(screen.getByTestId("db-picker"));
    fireEvent.change(screen.getByTestId("db-picker-search"), { target: { value: " app " } });
    await waitFor(() => expect(screen.getAllByTestId("db-found").map((r) => r.textContent)).toEqual(["app.db"]));
    expect(searchFiles).toHaveBeenLastCalledWith("ch", "app", 50);
    expect(within(screen.getByTestId("db-picker-menu")).getByText("Found")).toBeTruthy();
    expect(screen.queryAllByTestId("db-recent")).toHaveLength(0);

    fireEvent.change(screen.getByTestId("db-picker-search"), { target: { value: "zzz" } });
    await waitFor(() => expect(screen.getByText("No database files found")).toBeTruthy());
  });

  it("says there are none when nothing is recent or found", async () => {
    render(<DatabasePanel channelId="ch" />);
    fireEvent.click(screen.getByTestId("db-picker"));
    await waitFor(() => expect(searchFiles).toHaveBeenCalled());
    expect(screen.getByText("No database files found")).toBeTruthy();
    expect(screen.queryAllByRole("option")).toHaveLength(0);
  });

  it("shows only recents when nothing else is found", async () => {
    rememberDatabase("ch", A);
    vi.mocked(fetchDbSchema).mockResolvedValue(schema);
    vi.mocked(searchFiles).mockResolvedValue(files([0, "a.db"]));
    render(<DatabasePanel channelId="ch" />);
    fireEvent.click(screen.getByTestId("db-picker"));
    await waitFor(() => expect(searchFiles).toHaveBeenCalledTimes(DB_EXTENSIONS.length));
    expect(screen.getAllByTestId("db-recent")).toHaveLength(1);
    expect(screen.queryByTestId("db-found")).toBeNull();
    expect(screen.queryByText("No database files found")).toBeNull();
  });

  it("closes on the button, Escape or a click outside, and drops late search results", async () => {
    let finish!: (r: never) => void;
    vi.mocked(searchFiles).mockReturnValue(new Promise((r) => (finish = r)));
    render(<DatabasePanel channelId="ch" />);
    const picker = screen.getByTestId("db-picker");
    fireEvent.click(picker);
    fireEvent.click(picker);
    expect(screen.queryByTestId("db-picker-menu")).toBeNull();
    await act(async () => finish(files([0, "late.db"])));

    fireEvent.click(picker);
    const search = screen.getByTestId("db-picker-search");
    fireEvent.keyDown(search, { key: "a" });
    fireEvent.mouseDown(search);
    expect(screen.getByTestId("db-picker-menu")).toBeTruthy();
    fireEvent.keyDown(search, { key: "Escape" });
    expect(screen.queryByTestId("db-picker-menu")).toBeNull();

    fireEvent.click(picker);
    fireEvent.mouseDown(document.body);
    expect(screen.queryByTestId("db-picker-menu")).toBeNull();
  });
});
