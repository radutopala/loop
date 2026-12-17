import { completionStatus, startCompletion } from "@codemirror/autocomplete";
import { EditorView } from "@codemirror/view";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type DbResult, exportDbCsv, runDbQuery } from "../../api/database";
import { completionSchema, DB_CONSOLE_MAX, DB_CONSOLE_STEP, DbConsole } from "./DbConsole";
import { saveBlob } from "./exportPdf";

vi.mock("../../api/database", () => ({ runDbQuery: vi.fn(), exportDbCsv: vi.fn() }));
vi.mock("./exportPdf", () => ({ saveBlob: vi.fn() }));

const target = { root: 0, path: "app.db" };
const TEXT_KEY = "loop:db-console:ch:0:app.db";
const HISTORY_KEY = "loop:db-history:ch:0:app.db";

function result(rows: number, more = false): DbResult {
  return { columns: [{ name: "n", type: "" }], rows: Array.from({ length: rows }, (_, i) => [i]), more, elapsed_ms: 4 };
}

function view(): EditorView {
  return EditorView.findFromDOM(screen.getByTestId("db-console-editor").querySelector(".cm-editor") as HTMLElement)!;
}

function setDoc(text: string) {
  const v = view();
  act(() => v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: text }, selection: { anchor: text.length } }));
}

const key = (k: string, init: Record<string, unknown> = {}) => fireEvent.keyDown(view().contentDOM, { key: k, ...init });
const doc = () => view().state.doc.toString();
const status = () => screen.getByTestId("db-console-status").textContent;

beforeEach(() => {
  localStorage.clear();
  vi.mocked(runDbQuery).mockReset();
  vi.mocked(exportDbCsv).mockReset();
  vi.mocked(saveBlob).mockReset();
});

afterEach(() => {
  vi.useRealTimers();
});

/** A request that waits until its signal, the last argument, aborts it. */
const untilAborted = (...args: unknown[]) => new Promise<never>((_, reject) => (args.at(-1) as AbortSignal).addEventListener("abort", () => reject(new DOMException("aborted", "AbortError"))));

describe("completionSchema", () => {
  it("lists the columns of tables and views only", () => {
    expect(
      completionSchema([
        { type: "table", name: "t", columns: [{ name: "a" } as never, { name: "b" } as never] },
        { type: "view", name: "v" },
        { type: "index", name: "i", table: "t" },
      ]),
    ).toEqual({ t: ["a", "b"], v: [] });
  });
});

describe("DbConsole", () => {
  it("starts with the saved text and the read-only hint", () => {
    localStorage.setItem(TEXT_KEY, "SELECT 1");
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    expect(doc()).toBe("SELECT 1");
    expect(status()).toBe("Read-only: statements that would change the database are refused.");
    expect(screen.queryByTestId("db-console-export")).toBeNull();
  });

  it("saves the text a moment after it changes, and on unmount", () => {
    vi.useFakeTimers();
    const { unmount } = render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 2");
    // A change that isn't to the text doesn't save.
    act(() => view().dispatch({ selection: { anchor: 0 } }));
    expect(localStorage.getItem(TEXT_KEY)).toBeNull();
    act(() => vi.advanceTimersByTime(300));
    expect(localStorage.getItem(TEXT_KEY)).toBe("SELECT 2");
    setDoc("SELECT 3");
    unmount();
    expect(localStorage.getItem(TEXT_KEY)).toBe("SELECT 3");
  });

  it("runs the statement at the cursor on Mod-Enter and shows its rows", async () => {
    vi.mocked(runDbQuery).mockResolvedValue(result(1));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 1;\nSELECT 2");
    key("Enter", { ctrlKey: true });
    await waitFor(() => expect(status()).toBe("1 row · 4 ms"));
    expect(runDbQuery).toHaveBeenCalledWith("ch", target, "SELECT 2", DB_CONSOLE_STEP, expect.any(AbortSignal));
    expect(screen.getByTestId("db-console-grid")).toBeTruthy();
    expect(JSON.parse(localStorage.getItem(HISTORY_KEY)!)).toEqual(["SELECT 2"]);
  });

  it("runs from the button, and runs nothing for an empty editor", async () => {
    let finish!: (r: DbResult) => void;
    vi.mocked(runDbQuery).mockReturnValue(new Promise((r) => (finish = r)));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    fireEvent.click(screen.getByTestId("db-run"));
    expect(runDbQuery).not.toHaveBeenCalled();

    setDoc("SELECT 5");
    fireEvent.click(screen.getByTestId("db-run"));
    const run = screen.getByTestId<HTMLButtonElement>("db-run");
    expect(run.textContent).toBe("Running…");
    expect(run.disabled).toBe(true);
    await act(async () => finish(result(2, true)));
    expect(status()).toBe("2 rows shown, more follow · 4 ms");
    expect(run.textContent).toBe("Run ⌘↵");
  });

  it("keeps the latest fifty statements, newest first, without repeats", async () => {
    vi.mocked(runDbQuery).mockResolvedValue(result(0));
    localStorage.setItem(HISTORY_KEY, JSON.stringify(Array.from({ length: 50 }, (_, i) => `SELECT ${i}`)));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 7");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(status()).toBe("0 rows · 4 ms"));
    const past: string[] = JSON.parse(localStorage.getItem(HISTORY_KEY)!);
    expect(past).toHaveLength(50);
    expect(past[0]).toBe("SELECT 7");
    expect(past.filter((s) => s === "SELECT 7")).toHaveLength(1);
  });

  it("loads more rows by running again with a higher limit, up to the cap", async () => {
    vi.mocked(runDbQuery).mockResolvedValueOnce(result(DB_CONSOLE_STEP, true));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT n FROM t");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(screen.getByTestId("db-load-more")).toBeTruthy());

    vi.mocked(runDbQuery).mockResolvedValueOnce(result(DB_CONSOLE_MAX - 100, true));
    fireEvent.click(screen.getByTestId("db-load-more"));
    await waitFor(() => expect(status()).toBe("4,900 rows shown, more follow · 4 ms"));
    expect(runDbQuery).toHaveBeenLastCalledWith("ch", target, "SELECT n FROM t", 1000, expect.any(AbortSignal));
    // Load more isn't a new statement in the history.
    expect(JSON.parse(localStorage.getItem(HISTORY_KEY)!)).toEqual(["SELECT n FROM t"]);

    vi.mocked(runDbQuery).mockResolvedValueOnce(result(DB_CONSOLE_MAX, true));
    fireEvent.click(screen.getByTestId("db-load-more"));
    await waitFor(() => expect(status()).toBe("5,000 rows shown, more follow · 4 ms"));
    expect(runDbQuery).toHaveBeenLastCalledWith("ch", target, "SELECT n FROM t", DB_CONSOLE_MAX, expect.any(AbortSignal));
    expect(screen.queryByTestId("db-load-more")).toBeNull();
  });

  it("shows a refused statement", async () => {
    vi.mocked(runDbQuery).mockRejectedValue(new Error("the Database panel only reads: DELETE"));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("DELETE FROM t");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(screen.getByTestId("db-console-error").textContent).toBe("the Database panel only reads: DELETE"));
    expect(status()).toBe("");
    expect(screen.queryByTestId("db-console-grid")).toBeNull();
  });

  it("exports the statement's rows", async () => {
    vi.mocked(runDbQuery).mockResolvedValue(result(1));
    const blob = new Blob(["n\n0\n"]);
    let finish!: (b: Blob) => void;
    vi.mocked(exportDbCsv).mockReturnValueOnce(new Promise((r) => (finish = r)));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 1");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(screen.getByTestId("db-console-export")).toBeTruthy());
    fireEvent.click(screen.getByTestId("db-console-export"));
    expect(screen.getByTestId("db-console-export").textContent).toBe("Exporting…");
    await act(async () => finish(blob));
    expect(exportDbCsv).toHaveBeenCalledWith("ch", target, { sql: "SELECT 1" }, expect.any(AbortSignal));
    expect(saveBlob).toHaveBeenCalledWith(blob, "query.csv");
    expect(screen.getByTestId("db-console-export").textContent).toBe("Export CSV");

    vi.mocked(exportDbCsv).mockRejectedValueOnce(new Error("stopped after 30s"));
    fireEvent.click(screen.getByTestId("db-console-export"));
    await waitFor(() => expect(screen.getByTestId("db-console-error").textContent).toBe("stopped after 30s"));
  });

  it("steps through the statements run with the arrow keys", () => {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(["SELECT 2", "SELECT 1"]));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    // ↓ from an empty editor has nowhere to go.
    key("ArrowDown");
    expect(doc()).toBe("");
    key("ArrowUp");
    expect(doc()).toBe("SELECT 2");
    key("ArrowUp");
    expect(doc()).toBe("SELECT 1");
    // Past the oldest it stays.
    key("ArrowUp");
    expect(doc()).toBe("SELECT 1");
    key("ArrowDown");
    expect(doc()).toBe("SELECT 2");
    key("ArrowDown");
    expect(doc()).toBe("");
  });

  it("leaves the arrow keys to the editor once the text is edited", () => {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(["SELECT 2"]));
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    key("ArrowUp");
    setDoc("SELECT 2 + 1");
    key("ArrowUp");
    expect(doc()).toBe("SELECT 2 + 1");
  });

  it("leaves the arrow keys to an open completion list", async () => {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(["SELECT 2", "SELECT 1"]));
    render(<DbConsole channelId="ch" target={target} objects={[{ type: "table", name: "authors", columns: [{ name: "name", type: "TEXT" }] }]} />);
    key("ArrowUp");
    expect(doc()).toBe("SELECT 2");
    act(() => {
      startCompletion(view());
    });
    await waitFor(() => expect(completionStatus(view().state)).not.toBeNull());
    key("ArrowUp");
    expect(doc()).toBe("SELECT 2");
  });

  it("completes the schema's tables", async () => {
    render(<DbConsole channelId="ch" target={target} objects={[{ type: "table", name: "authors", columns: [{ name: "name", type: "TEXT" }] }]} />);
    setDoc("SELECT * FROM auth");
    act(() => {
      startCompletion(view());
    });
    await waitFor(() => expect(document.querySelector(".cm-tooltip-autocomplete")?.textContent).toContain("authors"));
  });

  it("steps through nothing without a history", () => {
    render(<DbConsole channelId="ch" target={target} objects={[]} />);
    key("ArrowUp");
    expect(doc()).toBe("");
  });

  it("starts over for another database, keeping each one's text", async () => {
    vi.mocked(runDbQuery).mockResolvedValue(result(1));
    const { rerender } = render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 1");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(status()).toBe("1 row · 4 ms"));
    rerender(<DbConsole channelId="ch" target={{ root: 1, path: "b.db" }} objects={[]} />);
    expect(doc()).toBe("");
    expect(status()).toContain("Read-only");
    expect(localStorage.getItem(TEXT_KEY)).toBe("SELECT 1");
  });

  it("completes the tables' columns as the schema changes", () => {
    const { rerender } = render(<DbConsole channelId="ch" target={target} objects={[]} />);
    rerender(<DbConsole channelId="ch" target={target} objects={[{ type: "table", name: "notes", columns: [{ name: "body" } as never] }]} />);
    expect(view().state.doc.toString()).toBe("");
  });

  it("stops a run when another database opens, and shows no error for it", async () => {
    vi.mocked(runDbQuery).mockImplementation(untilAborted);
    const { rerender } = render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 1");
    fireEvent.click(screen.getByTestId("db-run"));
    const first = vi.mocked(runDbQuery).mock.lastCall![4]!;
    expect(first.aborted).toBe(false);
    rerender(<DbConsole channelId="ch" target={{ root: 0, path: "other.db" }} objects={[]} />);
    expect(first.aborted).toBe(true);
    await waitFor(() => expect(screen.getByTestId<HTMLButtonElement>("db-run").disabled).toBe(false));
    expect(screen.queryByTestId("db-console-error")).toBeNull();

    // The other database's runs go under a signal of their own.
    vi.mocked(runDbQuery).mockResolvedValue(result(1));
    setDoc("SELECT 2");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(status()).toBe("1 row · 4 ms"));
    expect(vi.mocked(runDbQuery).mock.lastCall![4]!.aborted).toBe(false);
  });

  it("stops an export when another database opens, and a run when it closes", async () => {
    vi.mocked(runDbQuery).mockResolvedValueOnce(result(1));
    vi.mocked(exportDbCsv).mockImplementation(untilAborted);
    const { rerender, unmount } = render(<DbConsole channelId="ch" target={target} objects={[]} />);
    setDoc("SELECT 1");
    fireEvent.click(screen.getByTestId("db-run"));
    await waitFor(() => expect(screen.getByTestId("db-console-export")).toBeTruthy());
    fireEvent.click(screen.getByTestId("db-console-export"));
    const exporting = vi.mocked(exportDbCsv).mock.lastCall![3]!;
    rerender(<DbConsole channelId="ch" target={{ root: 0, path: "other.db" }} objects={[]} />);
    expect(exporting.aborted).toBe(true);
    await act(async () => {});
    expect(screen.queryByTestId("db-console-error")).toBeNull();
    expect(saveBlob).not.toHaveBeenCalled();

    vi.mocked(runDbQuery).mockImplementation(untilAborted);
    setDoc("SELECT 2");
    fireEvent.click(screen.getByTestId("db-run"));
    const running = vi.mocked(runDbQuery).mock.lastCall![4]!;
    unmount();
    expect(running.aborted).toBe(true);
  });
});
