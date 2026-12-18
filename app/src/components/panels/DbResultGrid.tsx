import { type ColumnDef, flexRender, getCoreRowModel, useReactTable } from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import { type KeyboardEvent, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { DbValue } from "../../api/database";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { writeClipboard } from "../../utils/copyToClipboard";
import { cellLabel, columnWidth, copyText, detailText } from "./dbValues";

const ROW_HEIGHT = 22;
const NUM_WIDTH = 48;

export interface DbGridSort {
  column: string;
  desc: boolean;
}

interface DbResultGridProps {
  columns: { name: string; type?: string }[];
  rows: DbValue[][];
  /** The first row's number, less one: the page's offset. */
  rowOffset?: number;
  /** The order the rows are in, shown on its column's header. */
  sort?: DbGridSort | null;
  /** Called with a header's column on its click; headers don't sort without it. */
  onSort?: (column: string) => void;
  testId?: string;
  /** Writes a copied value; the clipboard's by default. */
  copy?: (text: string) => Promise<void>;
}

type Row = DbValue[];

/**
 * The rows of a table or a statement's result, drawn only as they scroll
 * into view. A click selects a cell, which the arrow keys move and
 * Cmd/Ctrl+C copies; a double-click shows its value in full.
 */
export function DbResultGrid({ columns, rows, rowOffset = 0, sort, onSort, testId = "db-grid", copy = (t) => writeClipboard(t) }: DbResultGridProps) {
  const { colors } = useTheme();
  const scrollRef = useRef<HTMLDivElement>(null);
  const [selected, setSelected] = useState<{ row: number; col: number } | null>(null);
  const [detail, setDetail] = useState<{ column: string; value: DbValue } | null>(null);

  // Each page and each "Load more" sends the columns anew: key the
  // definitions on what they are, so the widths stay put while paging.
  const columnsKey = columns.map((c) => `${c.name}\u0000${c.type}`).join("\u0001");
  const defs = useMemo<ColumnDef<Row>[]>(
    () =>
      columns.map((c, i) => ({
        id: String(i),
        header: c.name,
        accessorFn: (row) => row[i],
        size: columnWidth(c.name, c.type, rows, i),
        minSize: 40,
      })),
    [columnsKey],
  );
  const table = useReactTable({ data: rows, columns: defs, getCoreRowModel: getCoreRowModel(), columnResizeMode: "onChange", enableSorting: false });
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 10,
  });
  const width = NUM_WIDTH + table.getTotalSize();

  // The selection is of a row and column that may no longer be there.
  const sel = selected && selected.row < rows.length && selected.col < columns.length ? selected : null;

  const onKeyDown = (e: KeyboardEvent) => {
    // Keys in the detail popup, a portal under the grid, are the popup's.
    if (!sel || e.target !== e.currentTarget) return;
    if ((e.metaKey || e.ctrlKey) && e.key === "c") {
      e.preventDefault();
      void copy(copyText(rows[sel.row]![sel.col]!)).catch(() => {});
      return;
    }
    const moves: Record<string, [number, number]> = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] };
    const move = moves[e.key];
    if (move) {
      e.preventDefault();
      const row = Math.max(0, Math.min(rows.length - 1, sel.row + move[0]));
      const col = Math.max(0, Math.min(columns.length - 1, sel.col + move[1]));
      setSelected({ row, col });
      virtualizer.scrollToIndex(row);
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      setDetail({ column: columns[sel.col]!.name, value: rows[sel.row]![sel.col]! });
    }
  };

  const cellBase = { boxSizing: "border-box" as const, padding: "0 6px", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" as const, borderRight: `1px solid ${colors.border}` };

  return (
    <div
      ref={scrollRef}
      role="grid"
      aria-rowcount={rows.length}
      tabIndex={0}
      data-testid={testId}
      onKeyDown={onKeyDown}
      style={{ flex: 1, minHeight: 0, overflow: "auto", outline: "none", fontFamily: fonts.mono, fontSize: 12, color: colors.text, position: "relative" }}
    >
      <div style={{ width, minWidth: "100%" }}>
        <div role="row" style={{ display: "flex", position: "sticky", top: 0, zIndex: 1, background: colors.surface, borderBottom: `1px solid ${colors.border}`, height: ROW_HEIGHT + 2 }}>
          <div style={{ ...cellBase, width: NUM_WIDTH, flexShrink: 0 }} />
          {table.getFlatHeaders().map((header) => {
            const col = columns[Number(header.column.id)]!;
            const sorted = sort?.column === col.name ? (sort.desc ? " ▼" : " ▲") : "";
            return (
              <div
                key={header.id}
                role="columnheader"
                aria-sort={sorted ? (sort!.desc ? "descending" : "ascending") : undefined}
                data-testid="db-grid-header"
                onClick={onSort ? () => onSort(col.name) : undefined}
                style={{
                  ...cellBase,
                  width: header.getSize(),
                  flexShrink: 0,
                  position: "relative",
                  display: "flex",
                  alignItems: "center",
                  gap: 4,
                  fontWeight: 600,
                  cursor: onSort ? "pointer" : "default",
                  userSelect: "none",
                }}
              >
                <span style={{ overflow: "hidden", textOverflow: "ellipsis" }}>
                  {flexRender(header.column.columnDef.header, header.getContext())}
                  {sorted}
                </span>
                {col.type && <span style={{ color: colors.textDim, fontWeight: 400, fontSize: 10 }}>{col.type.toLowerCase()}</span>}
                <div
                  data-testid="db-grid-resize"
                  onMouseDown={header.getResizeHandler()}
                  onClick={(e) => e.stopPropagation()}
                  style={{ position: "absolute", right: 0, top: 0, bottom: 0, width: 5, cursor: "col-resize" }}
                />
              </div>
            );
          })}
        </div>
        <div style={{ height: virtualizer.getTotalSize(), position: "relative" }}>
          {virtualizer.getVirtualItems().map((item) => {
            const row = table.getRowModel().rows[item.index]!;
            return (
              <div
                key={item.key}
                role="row"
                data-testid="db-grid-row"
                style={{ display: "flex", position: "absolute", top: 0, left: 0, height: ROW_HEIGHT, transform: `translateY(${item.start}px)`, borderBottom: `1px solid ${colors.border}` }}
              >
                <div style={{ ...cellBase, width: NUM_WIDTH, flexShrink: 0, color: colors.textDim, textAlign: "right", lineHeight: `${ROW_HEIGHT}px` }}>{rowOffset + item.index + 1}</div>
                {row.getVisibleCells().map((cell) => {
                  const col = Number(cell.column.id);
                  const { text, kind } = cellLabel(cell.getValue() as DbValue);
                  const isSel = sel?.row === item.index && sel.col === col;
                  return (
                    <div
                      key={cell.id}
                      role="gridcell"
                      aria-selected={isSel}
                      data-kind={kind}
                      onClick={() => setSelected({ row: item.index, col })}
                      onDoubleClick={() => setDetail({ column: columns[col]!.name, value: rows[item.index]![col]! })}
                      style={{
                        ...cellBase,
                        width: cell.column.getSize(),
                        flexShrink: 0,
                        lineHeight: `${ROW_HEIGHT}px`,
                        textAlign: kind === "number" ? "right" : "left",
                        color: kind === "null" || kind === "blob" ? colors.textDim : undefined,
                        fontStyle: kind === "null" ? "italic" : undefined,
                        background: isSel ? colors.selectedBg : undefined,
                        outline: isSel ? `1px solid ${colors.active}` : undefined,
                        outlineOffset: -1,
                      }}
                    >
                      {text}
                    </div>
                  );
                })}
              </div>
            );
          })}
        </div>
      </div>
      {detail && <DbValueDetail column={detail.column} value={detail.value} copy={copy} onClose={() => setDetail(null)} />}
    </div>
  );
}

/** A value in full, over the panel, with a button to copy it. */
function DbValueDetail({ column, value, copy, onClose }: { column: string; value: DbValue; copy: (text: string) => Promise<void>; onClose: () => void }) {
  const { colors } = useTheme();
  const { text, note } = detailText(value);
  const button = { background: "none", border: `1px solid ${colors.border}`, borderRadius: 4, color: colors.text, cursor: "pointer", fontSize: 12, padding: "3px 10px" };
  return createPortal(
    <div
      data-testid="db-value-detail"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") onClose();
      }}
      style={{ position: "fixed", inset: 0, zIndex: 1000, background: colors.overlay, display: "flex", alignItems: "center", justifyContent: "center" }}
    >
      <div
        role="dialog"
        aria-label={column}
        style={{
          width: "min(720px, 90vw)",
          maxHeight: "80vh",
          display: "flex",
          flexDirection: "column",
          background: colors.surface,
          border: `1px solid ${colors.border}`,
          borderRadius: 8,
          boxShadow: colors.islandShadow,
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 8, padding: "8px 12px", borderBottom: `1px solid ${colors.border}` }}>
          <span style={{ flex: 1, fontWeight: 600, color: colors.text, fontSize: 13 }}>{column}</span>
          <button type="button" style={button} onClick={() => void copy(copyText(value)).catch(() => {})}>
            Copy
          </button>
          <button type="button" autoFocus style={button} onClick={onClose}>
            Close
          </button>
        </div>
        {note && <div style={{ padding: "6px 12px 0", color: colors.textDim, fontSize: 11 }}>{note}</div>}
        <pre style={{ margin: 0, padding: 12, overflow: "auto", fontFamily: fonts.mono, fontSize: 12, color: colors.text, whiteSpace: "pre-wrap", wordBreak: "break-all" }}>{text}</pre>
      </div>
    </div>,
    document.body,
  );
}
