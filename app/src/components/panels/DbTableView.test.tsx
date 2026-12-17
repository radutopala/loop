import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { type DbPage, exportDbCsv, fetchDbRows } from "../../api/database";
import { DB_PAGE_SIZE, DbTableView } from "./DbTableView";
import { saveBlob } from "./exportPdf";

vi.mock("../../api/database", () => ({ fetchDbRows: vi.fn(), exportDbCsv: vi.fn() }));
vi.mock("./exportPdf", () => ({ saveBlob: vi.fn() }));

const target = { root: 0, path: "app.db" };
const columns = [
  { name: "id", type: "INTEGER" },
  { name: "name", type: "TEXT" },
];

function page(rows: number, more = false, total = rows): DbPage {
  return { columns, rows: Array.from({ length: rows }, (_, i) => [i, `n${i}`]), more, total, elapsed_ms: 1 };
}

const status = () => screen.getByTestId("db-page-status").textContent;
const lastQuery = () => vi.mocked(fetchDbRows).mock.lastCall![2];

beforeEach(() => {
  localStorage.clear();
  vi.mocked(fetchDbRows).mockReset();
  vi.mocked(exportDbCsv).mockReset();
  vi.mocked(saveBlob).mockReset();
});

/** A request that waits until its signal, the last argument, aborts it. */
const untilAborted = (...args: unknown[]) => new Promise<never>((_, reject) => (args.at(-1) as AbortSignal).addEventListener("abort", () => reject(new DOMException("aborted", "AbortError"))));

describe("DbTableView", () => {
  it("reads the first page and shows where it is", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(3));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    expect(status()).toBe("Loading…");
    await waitFor(() => expect(status()).toBe("1–3 of 3"));
    expect(fetchDbRows).toHaveBeenCalledWith("ch", target, { table: "notes", where: "", order: undefined, desc: undefined, offset: 0, limit: DB_PAGE_SIZE }, expect.any(AbortSignal));
    expect(screen.getByLabelText<HTMLButtonElement>("Previous page").disabled).toBe(true);
    expect(screen.getByLabelText<HTMLButtonElement>("Next page").disabled).toBe(true);
  });

  it("pages forward and back", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(DB_PAGE_SIZE, true, 1200));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–500 of 1,200"));
    fireEvent.click(screen.getByLabelText("Next page"));
    await waitFor(() => expect(status()).toBe("501–1,000 of 1,200"));
    expect(lastQuery().offset).toBe(500);
    fireEvent.click(screen.getByLabelText("Previous page"));
    await waitFor(() => expect(lastQuery().offset).toBe(0));
  });

  it("filters on Enter and says when nothing matches", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(0));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("No rows"));
    const input = screen.getByTestId("db-where");
    fireEvent.change(input, { target: { value: "  id > 5 " } });
    fireEvent.keyDown(input, { key: "a" });
    expect(fetchDbRows).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(status()).toBe("No rows match"));
    expect(lastQuery().where).toBe("id > 5");
  });

  it("keeps the applied filter per table, and forgets a cleared one", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    const first = render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    const input = screen.getByTestId<HTMLInputElement>("db-where");
    fireEvent.change(input, { target: { value: " id > 5 " } });
    // Typed but not applied: nothing is kept yet.
    expect(localStorage.length).toBe(0);
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(lastQuery().where).toBe("id > 5"));
    first.unmount();

    // The same table opens with it applied; another table doesn't.
    const again = render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    expect(screen.getByTestId<HTMLInputElement>("db-where").value).toBe("id > 5");
    await waitFor(() => expect(lastQuery().where).toBe("id > 5"));
    again.unmount();
    render(<DbTableView channelId="ch" target={target} table="tags" reload={0} />);
    expect(screen.getByTestId<HTMLInputElement>("db-where").value).toBe("");
    await waitFor(() => expect(lastQuery()).toMatchObject({ table: "tags", where: "" }));
  });

  it("forgets a filter that's cleared and applied", async () => {
    localStorage.setItem("loop:db-where:ch:0:app.db:notes", "id > 5");
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    const input = screen.getByTestId("db-where");
    fireEvent.change(input, { target: { value: "  " } });
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(lastQuery().where).toBe(""));
    expect(localStorage.getItem("loop:db-where:ch:0:app.db:notes")).toBeNull();
  });

  it("sorts ascending, descending, then not at all, and by another column", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(2));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–2 of 2"));
    const header = (i: number) => screen.getAllByTestId("db-grid-header")[i]!;
    fireEvent.click(header(0));
    await waitFor(() => expect(lastQuery()).toMatchObject({ order: "id", desc: false }));
    fireEvent.click(header(0));
    await waitFor(() => expect(lastQuery()).toMatchObject({ order: "id", desc: true }));
    fireEvent.click(header(0));
    await waitFor(() => expect(lastQuery()).toMatchObject({ order: undefined, desc: undefined }));
    fireEvent.click(header(1));
    await waitFor(() => expect(lastQuery()).toMatchObject({ order: "name", desc: false }));
  });

  it("reads again on a reload", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    const { rerender } = render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–1 of 1"));
    rerender(<DbTableView channelId="ch" target={target} table="notes" reload={1} />);
    await waitFor(() => expect(fetchDbRows).toHaveBeenCalledTimes(2));
  });

  it("shows a failed read, and clears it on the next good one", async () => {
    vi.mocked(fetchDbRows).mockRejectedValueOnce(new Error("no such column: x"));
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(screen.getByTestId("db-table-error").textContent).toBe("no such column: x"));
    fireEvent.keyDown(screen.getByTestId("db-where"), { key: "Enter" });
    fireEvent.change(screen.getByTestId("db-where"), { target: { value: "id = 1" } });
    fireEvent.keyDown(screen.getByTestId("db-where"), { key: "Enter" });
    await waitFor(() => expect(screen.queryByTestId("db-table-error")).toBeNull());
  });

  it("drops the answer for a table it no longer shows", async () => {
    let resolveOld!: (p: DbPage) => void;
    let rejectOld!: (e: Error) => void;
    vi.mocked(fetchDbRows)
      .mockReturnValueOnce(new Promise((r) => (resolveOld = r)))
      .mockReturnValueOnce(new Promise((_, r) => (rejectOld = r)))
      .mockResolvedValue(page(1));
    const { rerender } = render(<DbTableView channelId="ch" target={target} table="a" reload={0} />);
    rerender(<DbTableView channelId="ch" target={target} table="b" reload={0} />);
    rerender(<DbTableView channelId="ch" target={target} table="c" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–1 of 1"));
    await act(async () => {
      resolveOld(page(9));
      rejectOld(new Error("stale"));
    });
    expect(status()).toBe("1–1 of 1");
    expect(screen.queryByTestId("db-table-error")).toBeNull();
  });

  it("exports the rows as they're filtered and sorted", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(2));
    const blob = new Blob(["id\n"]);
    let finish!: (b: Blob) => void;
    vi.mocked(exportDbCsv).mockReturnValue(new Promise((r) => (finish = r)));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–2 of 2"));
    fireEvent.click(screen.getAllByTestId("db-grid-header")[0]!);
    fireEvent.change(screen.getByTestId("db-where"), { target: { value: "id > 0" } });
    fireEvent.keyDown(screen.getByTestId("db-where"), { key: "Enter" });
    fireEvent.click(screen.getByTestId("db-export"));
    const button = screen.getByTestId<HTMLButtonElement>("db-export");
    expect(button.textContent).toBe("Exporting…");
    expect(button.disabled).toBe(true);
    await act(async () => finish(blob));
    expect(exportDbCsv).toHaveBeenCalledWith("ch", target, { table: "notes", where: "id > 0", order: "id", desc: false }, expect.any(AbortSignal));
    expect(saveBlob).toHaveBeenCalledWith(blob, "notes.csv");
    expect(button.textContent).toBe("Export CSV");
  });

  it("shows a failed export", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    vi.mocked(exportDbCsv).mockRejectedValue(new Error("stopped after 30s"));
    render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    fireEvent.click(screen.getByTestId("db-export"));
    await waitFor(() => expect(screen.getByTestId("db-table-error").textContent).toBe("stopped after 30s"));
    expect(saveBlob).not.toHaveBeenCalled();
  });

  it("stops a read a newer one replaces, and the one running when it closes", async () => {
    vi.mocked(fetchDbRows).mockImplementation(untilAborted);
    const { unmount } = render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    const first = vi.mocked(fetchDbRows).mock.lastCall![3]!;
    fireEvent.change(screen.getByTestId("db-where"), { target: { value: "id > 1" } });
    fireEvent.keyDown(screen.getByTestId("db-where"), { key: "Enter" });
    expect(first.aborted).toBe(true);
    const second = vi.mocked(fetchDbRows).mock.lastCall![3]!;
    expect(second.aborted).toBe(false);
    await act(async () => {});
    // The stopped read leaves no error and keeps the newer one loading.
    expect(screen.queryByTestId("db-table-error")).toBeNull();
    expect(status()).toBe("Loading…");
    unmount();
    expect(second.aborted).toBe(true);
  });

  it("stops an export when the tab closes", async () => {
    vi.mocked(fetchDbRows).mockResolvedValue(page(1));
    vi.mocked(exportDbCsv).mockImplementation(untilAborted);
    const { unmount } = render(<DbTableView channelId="ch" target={target} table="notes" reload={0} />);
    await waitFor(() => expect(status()).toBe("1–1 of 1"));
    fireEvent.click(screen.getByTestId("db-export"));
    const signal = vi.mocked(exportDbCsv).mock.lastCall![3]!;
    unmount();
    expect(signal.aborted).toBe(true);
    await act(async () => {});
    expect(saveBlob).not.toHaveBeenCalled();
  });
});
