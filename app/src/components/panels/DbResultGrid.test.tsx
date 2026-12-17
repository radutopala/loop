import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import type { DbValue } from "../../api/database";
import { DbResultGrid } from "./DbResultGrid";

// jsdom has no layout; give the grid a viewport so the virtualizer draws rows.
const sizes = {
  clientHeight: Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight"),
  clientWidth: Object.getOwnPropertyDescriptor(Element.prototype, "clientWidth"),
};
beforeAll(() => {
  Object.defineProperty(Element.prototype, "clientHeight", { configurable: true, get: () => 220 });
  Object.defineProperty(Element.prototype, "clientWidth", { configurable: true, get: () => 600 });
});
afterAll(() => {
  Object.defineProperty(Element.prototype, "clientHeight", sizes.clientHeight!);
  Object.defineProperty(Element.prototype, "clientWidth", sizes.clientWidth!);
});

const columns = [
  { name: "id", type: "INTEGER" },
  { name: "body", type: "" },
];
const rows: DbValue[][] = [
  [1, "one"],
  [2, null],
  [3, { $blob: 4, hex: "00ff00ff" }],
];

const cells = () => screen.getAllByRole("gridcell");
const selectedCell = () => cells().find((c) => c.getAttribute("aria-selected") === "true");

describe("DbResultGrid", () => {
  it("draws headers, row numbers and typed cells", () => {
    render(<DbResultGrid columns={columns} rows={rows} rowOffset={500} />);
    const headers = screen.getAllByTestId("db-grid-header");
    expect(headers.map((h) => h.textContent)).toEqual(["idinteger", "body"]);
    const first = screen.getAllByTestId("db-grid-row")[0]!;
    expect(first.textContent).toContain("501");
    expect(cells().map((c) => c.dataset.kind)).toEqual(["number", "text", "number", "null", "number", "blob"]);
    expect(cells()[3]!.textContent).toBe("NULL");
    expect(screen.getByTestId("db-grid").getAttribute("aria-rowcount")).toBe("3");
  });

  it("marks the sorted column and sorts on a header click", () => {
    const onSort = vi.fn();
    const { rerender } = render(<DbResultGrid columns={columns} rows={rows} sort={{ column: "id", desc: false }} onSort={onSort} />);
    let [id, body] = screen.getAllByTestId("db-grid-header");
    expect(id!.textContent).toContain("id ▲");
    expect(id!.getAttribute("aria-sort")).toBe("ascending");
    expect(body!.getAttribute("aria-sort")).toBeNull();
    fireEvent.click(body!);
    expect(onSort).toHaveBeenCalledWith("body");

    rerender(<DbResultGrid columns={columns} rows={rows} sort={{ column: "id", desc: true }} onSort={onSort} />);
    [id] = screen.getAllByTestId("db-grid-header");
    expect(id!.textContent).toContain("id ▼");
    expect(id!.getAttribute("aria-sort")).toBe("descending");

    // A click on the resize handle isn't a sort.
    onSort.mockClear();
    fireEvent.click(screen.getAllByTestId("db-grid-resize")[0]!);
    expect(onSort).not.toHaveBeenCalled();
  });

  it("doesn't sort without a handler", () => {
    render(<DbResultGrid columns={columns} rows={rows} />);
    fireEvent.click(screen.getAllByTestId("db-grid-header")[0]!);
    expect(screen.getAllByTestId("db-grid-header")[0]!.getAttribute("aria-sort")).toBeNull();
  });

  it("resizes a column by its handle", () => {
    render(<DbResultGrid columns={columns} rows={rows} />);
    const header = screen.getAllByTestId("db-grid-header")[0]!;
    const before = Number.parseInt(header.style.width, 10);
    fireEvent.mouseDown(screen.getAllByTestId("db-grid-resize")[0]!, { clientX: 100 });
    fireEvent.mouseMove(document, { clientX: 160 });
    fireEvent.mouseUp(document, { clientX: 160 });
    expect(Number.parseInt(screen.getAllByTestId("db-grid-header")[0]!.style.width, 10)).toBe(before + 60);
  });

  it("moves the selection with the arrow keys, clamped to the grid", () => {
    render(<DbResultGrid columns={columns} rows={rows} />);
    const grid = screen.getByTestId("db-grid");
    // Keys do nothing before a cell is selected.
    fireEvent.keyDown(grid, { key: "ArrowDown" });
    expect(selectedCell()).toBeUndefined();

    fireEvent.click(cells()[0]!);
    expect(selectedCell()).toBe(cells()[0]);
    fireEvent.keyDown(grid, { key: "ArrowUp" });
    fireEvent.keyDown(grid, { key: "ArrowLeft" });
    expect(selectedCell()).toBe(cells()[0]);
    fireEvent.keyDown(grid, { key: "ArrowRight" });
    fireEvent.keyDown(grid, { key: "ArrowRight" });
    fireEvent.keyDown(grid, { key: "ArrowDown" });
    fireEvent.keyDown(grid, { key: "ArrowDown" });
    fireEvent.keyDown(grid, { key: "ArrowDown" });
    expect(selectedCell()).toBe(cells()[5]);
    // Other keys leave it be.
    fireEvent.keyDown(grid, { key: "x" });
    expect(selectedCell()).toBe(cells()[5]);
  });

  it("drops a selection whose row is gone", () => {
    const { rerender } = render(<DbResultGrid columns={columns} rows={rows} />);
    fireEvent.click(cells()[5]!);
    rerender(<DbResultGrid columns={columns} rows={rows.slice(0, 1)} />);
    expect(selectedCell()).toBeUndefined();
    fireEvent.keyDown(screen.getByTestId("db-grid"), { key: "Enter" });
    expect(screen.queryByTestId("db-value-detail")).toBeNull();
  });

  it("drops a selection whose column is gone", () => {
    const { rerender } = render(<DbResultGrid columns={columns} rows={rows} />);
    fireEvent.click(cells()[1]!);
    rerender(<DbResultGrid columns={columns.slice(0, 1)} rows={rows.map((r) => r.slice(0, 1))} />);
    expect(selectedCell()).toBeUndefined();
  });

  it("copies the selected value with Cmd or Ctrl+C", () => {
    const copy = vi.fn().mockResolvedValue(undefined);
    render(<DbResultGrid columns={columns} rows={rows} copy={copy} />);
    const grid = screen.getByTestId("db-grid");
    fireEvent.click(cells()[5]!);
    fireEvent.keyDown(grid, { key: "c", metaKey: true });
    expect(copy).toHaveBeenLastCalledWith("00ff00ff");
    fireEvent.click(cells()[3]!);
    copy.mockRejectedValueOnce(new Error("denied"));
    fireEvent.keyDown(grid, { key: "c", ctrlKey: true });
    expect(copy).toHaveBeenLastCalledWith("");
  });

  it("copies with the clipboard by default", () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    render(<DbResultGrid columns={columns} rows={rows} />);
    fireEvent.click(cells()[1]!);
    fireEvent.keyDown(screen.getByTestId("db-grid"), { key: "c", metaKey: true });
    expect(writeText).toHaveBeenCalledWith("one");
  });

  it("shows a value in full on Enter or a double-click, and copies it", () => {
    const copy = vi.fn().mockResolvedValue(undefined);
    render(<DbResultGrid columns={columns} rows={rows} copy={copy} />);
    fireEvent.click(cells()[5]!);
    fireEvent.keyDown(screen.getByTestId("db-grid"), { key: "Enter" });
    const dialog = screen.getByRole("dialog", { name: "body" });
    expect(dialog.textContent).toContain("BLOB of 4 B, as hex");
    expect(dialog.querySelector("pre")!.textContent).toBe("00ff00ff");

    // Keys inside the popup stay there: arrows don't move the selection.
    fireEvent.keyDown(within(dialog).getByText("Copy"), { key: "ArrowUp" });
    expect(selectedCell()).toBe(cells()[5]);

    fireEvent.click(within(dialog).getByText("Copy"));
    expect(copy).toHaveBeenCalledWith("00ff00ff");
    copy.mockRejectedValueOnce(new Error("denied"));
    fireEvent.click(within(dialog).getByText("Copy"));
    fireEvent.click(within(dialog).getByText("Close"));
    expect(screen.queryByTestId("db-value-detail")).toBeNull();

    fireEvent.doubleClick(cells()[1]!);
    const text = screen.getByRole("dialog", { name: "body" });
    expect(text.querySelector("pre")!.textContent).toBe("one");
    expect(text.textContent).not.toContain("as hex");
  });

  it("closes the detail on Escape or a click outside it", () => {
    render(<DbResultGrid columns={columns} rows={rows} />);
    fireEvent.doubleClick(cells()[0]!);
    const backdrop = screen.getByTestId("db-value-detail");
    fireEvent.keyDown(backdrop, { key: "a" });
    fireEvent.mouseDown(screen.getByRole("dialog"));
    expect(screen.getByTestId("db-value-detail")).toBeTruthy();
    fireEvent.keyDown(backdrop, { key: "Escape" });
    expect(screen.queryByTestId("db-value-detail")).toBeNull();

    fireEvent.doubleClick(cells()[0]!);
    fireEvent.mouseDown(screen.getByTestId("db-value-detail"));
    expect(screen.queryByTestId("db-value-detail")).toBeNull();
  });
});
