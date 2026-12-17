import { useEffect, useRef, useState } from "react";
import { type DbPage, type DbTarget, exportDbCsv, fetchDbRows } from "../../api/database";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { targetKey } from "../../utils/databaseOpen";
import { storageGet, storageRemove, storageSet } from "../../utils/storage";
import { type DbGridSort, DbResultGrid } from "./DbResultGrid";
import { saveBlob } from "./exportPdf";

export const DB_PAGE_SIZE = 500;

interface DbTableViewProps {
  channelId: string;
  target: DbTarget;
  table: string;
  /** Changes when the panel's Refresh asks every view to read again. */
  reload: number;
}

/**
 * A table's or view's rows, a page at a time, sorted by a header's click
 * and filtered by a WHERE clause; both run in the database.
 */
export function DbTableView({ channelId, target, table, reload }: DbTableViewProps) {
  const { colors } = useTheme();
  const whereKey = `loop:db-where:${channelId}:${targetKey(target)}:${table}`;
  // The filter last applied to this table, kept across reloads.
  const [whereText, setWhereText] = useState(() => storageGet(whereKey) ?? "");
  const [where, setWhere] = useState(whereText);
  const [sort, setSort] = useState<DbGridSort | null>(null);
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<DbPage | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [exporting, setExporting] = useState(false);

  // A newer read, or closing the tab, stops the one before.
  useEffect(() => {
    const abort = new AbortController();
    setLoading(true);
    fetchDbRows(channelId, target, { table, where, order: sort?.column, desc: sort?.desc, offset, limit: DB_PAGE_SIZE }, abort.signal)
      .then((p) => {
        if (abort.signal.aborted) return;
        setPage(p);
        setError(null);
      })
      .catch((e: Error) => !abort.signal.aborted && setError(e.message))
      .finally(() => !abort.signal.aborted && setLoading(false));
    return () => abort.abort();
  }, [channelId, target, table, where, sort, offset, reload]);

  // Closing the tab stops an export still running.
  const exportAbort = useRef<AbortController | null>(null);
  useEffect(() => () => exportAbort.current?.abort(), []);

  // A header's click sorts by it ascending, then descending, then not at all.
  const onSort = (column: string) => {
    setOffset(0);
    setSort((s) => (s?.column !== column ? { column, desc: false } : s.desc ? null : { column, desc: true }));
  };

  const exportCsv = async () => {
    const abort = new AbortController();
    exportAbort.current = abort;
    setExporting(true);
    try {
      saveBlob(await exportDbCsv(channelId, target, { table, where, order: sort?.column, desc: sort?.desc }, abort.signal), `${table}.csv`);
    } catch (e) {
      if (!abort.signal.aborted) setError((e as Error).message);
    } finally {
      setExporting(false);
    }
  };

  const total = page?.total ?? 0;
  const shown = page?.rows.length ?? 0;
  const button = (disabled: boolean) => ({
    background: "none",
    border: `1px solid ${colors.border}`,
    borderRadius: 4,
    color: disabled ? colors.textDisabled : colors.text,
    cursor: disabled ? "default" : "pointer",
    fontSize: 12,
    padding: "2px 8px",
  });

  return (
    <div data-testid="db-table-view" style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
      <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "4px 8px", borderBottom: `1px solid ${colors.border}` }}>
        <span style={{ color: colors.textDim, fontFamily: fonts.mono, fontSize: 12 }}>WHERE</span>
        <input
          aria-label="Filter"
          data-testid="db-where"
          value={whereText}
          placeholder="id > 10 AND name LIKE 'a%'"
          onChange={(e) => setWhereText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            const next = whereText.trim();
            setOffset(0);
            setWhere(next);
            if (next) storageSet(whereKey, next);
            else storageRemove(whereKey);
          }}
          style={{
            flex: 1,
            minWidth: 0,
            fontFamily: fonts.mono,
            fontSize: 12,
            background: colors.bg,
            color: colors.text,
            border: `1px solid ${colors.inputBorder}`,
            borderRadius: 4,
            padding: "3px 6px",
            outline: "none",
          }}
        />
        <button type="button" data-testid="db-export" disabled={exporting} onClick={() => void exportCsv()} style={button(exporting)}>
          {exporting ? "Exporting…" : "Export CSV"}
        </button>
      </div>
      {error && (
        <div data-testid="db-table-error" style={{ padding: "6px 10px", color: colors.error, fontFamily: fonts.mono, fontSize: 12, whiteSpace: "pre-wrap" }}>
          {error}
        </div>
      )}
      {page && <DbResultGrid columns={page.columns} rows={page.rows} rowOffset={offset} sort={sort} onSort={onSort} />}
      <div style={{ display: "flex", alignItems: "center", gap: 8, padding: "4px 8px", borderTop: `1px solid ${colors.border}`, fontSize: 12, color: colors.textDim }}>
        <span data-testid="db-page-status" style={{ flex: 1 }}>
          {loading ? "Loading…" : shown === 0 ? `No rows${where ? " match" : ""}` : `${(offset + 1).toLocaleString()}–${(offset + shown).toLocaleString()} of ${total.toLocaleString()}`}
        </span>
        <button type="button" aria-label="Previous page" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - DB_PAGE_SIZE))} style={button(offset === 0)}>
          ‹
        </button>
        <button type="button" aria-label="Next page" disabled={!page?.more} onClick={() => setOffset(offset + DB_PAGE_SIZE)} style={button(!page?.more)}>
          ›
        </button>
      </div>
    </div>
  );
}
