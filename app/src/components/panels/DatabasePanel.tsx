import { useEffect, useMemo, useRef, useState } from "react";
import { type DbObject, type DbSchema, type DbTarget, fetchDbSchema } from "../../api/database";
import { searchFiles } from "../../api/files";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { DATABASE_OPEN_EVENT, type DatabaseOpenDetail, DB_EXTENSIONS, forgetDatabase, isDatabasePath, recentDatabases, rememberDatabase, targetKey } from "../../utils/databaseOpen";
import { storageGetJSON, storageRemove, storageSetJSON } from "../../utils/storage";
import { HoverTip } from "../chat/HoverTip";
import { DbConsole } from "./DbConsole";
import { DbTableView } from "./DbTableView";

const CONSOLE = "";
const GROUPS: { type: DbObject["type"]; label: string }[] = [
  { type: "table", label: "Tables" },
  { type: "view", label: "Views" },
  { type: "index", label: "Indexes" },
  { type: "trigger", label: "Triggers" },
];

/** A database's open table tabs and the one shown, kept under key. */
interface TabsState {
  key: string | null;
  tabs: string[];
  active: string;
}

export function tabsKey(channelId: string, target: DbTarget): string {
  return `loop:db-tabs:${channelId}:${targetKey(target)}`;
}

/** The tabs last open on target, or just its console. */
function loadTabs(channelId: string, target: DbTarget | null): TabsState {
  if (!target) return { key: null, tabs: [], active: CONSOLE };
  const key = tabsKey(channelId, target);
  const saved = storageGetJSON<{ tabs?: unknown; active?: unknown }>(key);
  const tabs = Array.isArray(saved?.tabs) ? saved.tabs.filter((t): t is string => typeof t === "string") : [];
  const active = typeof saved?.active === "string" && tabs.includes(saved.active) ? saved.active : CONSOLE;
  return { key, tabs, active };
}

interface DatabasePanelProps {
  channelId: string;
}

/** What hovering an object in the schema tree shows: its columns, or its SQL. */
export function objectTip(o: DbObject): string {
  if (o.error) return `${o.name}\n${o.error}`;
  if (o.type === "table" || o.type === "view") {
    const fks = new Map((o.foreign_keys ?? []).map((fk) => [fk.from, `→ ${fk.table}${fk.to ? `.${fk.to}` : ""}`]));
    const lines = (o.columns ?? []).map((c) => [c.name, c.type?.toLowerCase(), c.pk ? "pk" : "", c.not_null ? "not null" : "", fks.get(c.name) ?? ""].filter(Boolean).join(" "));
    return [o.name, ...lines].join("\n");
  }
  return [`${o.name} on ${o.table}`, o.sql ?? ""].join("\n");
}

/**
 * The Database panel: a SQLite file from the channel's folders, its
 * schema, its tables' rows and a SQL console. It only reads.
 */
export function DatabasePanel({ channelId }: DatabasePanelProps) {
  const { colors } = useTheme();
  const [recents, setRecents] = useState(() => recentDatabases(channelId));
  const [target, setTarget] = useState<DbTarget | null>(() => recents[0] ?? null);
  const [schema, setSchema] = useState<DbSchema | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [view, setView] = useState<TabsState>(() => loadTabs(channelId, target));
  const { tabs, active } = view;
  const setActive = (name: string) => setView((v) => ({ ...v, active: name }));
  const [reload, setReload] = useState(0);
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set(["index", "trigger"]));

  const open = (t: DbTarget) => {
    setRecents(rememberDatabase(channelId, t));
    setTarget(t);
  };

  // Another panel's "Open in Database" picks the database here.
  useEffect(() => {
    const handler = (ev: Event) => {
      const { detail } = ev as CustomEvent<DatabaseOpenDetail>;
      if (detail.channelId !== channelId) return;
      setRecents(recentDatabases(channelId));
      setTarget((cur) => (cur && targetKey(cur) === targetKey(detail.target) ? cur : detail.target));
    };
    window.addEventListener(DATABASE_OPEN_EVENT, handler);
    return () => window.removeEventListener(DATABASE_OPEN_EVENT, handler);
  }, [channelId]);

  // A database opens on the tabs it last had, with its schema read afresh.
  useEffect(() => {
    setView(loadTabs(channelId, target));
    setSchema(null);
    setError(null);
  }, [target]);

  useEffect(() => {
    if (!view.key) return;
    if (view.tabs.length === 0) storageRemove(view.key);
    else storageSetJSON(view.key, { tabs: view.tabs, active: view.active });
  }, [view]);

  useEffect(() => {
    if (!target) return;
    // Leaving the database, or the panel, stops its read.
    const abort = new AbortController();
    fetchDbSchema(channelId, target, abort.signal)
      .then((s) => {
        if (abort.signal.aborted) return;
        setSchema(s);
        setError(null);
        // Tabs on tables that are gone close.
        const names = new Set(s.objects.filter((o) => o.type === "table" || o.type === "view").map((o) => o.name));
        setView((v) => {
          const kept = v.tabs.filter((n) => names.has(n));
          return kept.length === v.tabs.length ? v : { ...v, tabs: kept, active: kept.includes(v.active) ? v.active : CONSOLE };
        });
      })
      .catch((e: Error) => {
        if (abort.signal.aborted) return;
        setSchema(null);
        setError(e.message);
        // A file that's gone leaves the recent list.
        if (e.message === "database not found") setRecents(forgetDatabase(channelId, target));
      });
    return () => {
      abort.abort();
    };
  }, [channelId, target, reload]);

  const objects = schema?.objects ?? [];
  const browsable = useMemo(() => objects.filter((o) => o.type === "table" || o.type === "view"), [objects]);

  const openTable = (name: string) => setView((v) => ({ ...v, tabs: v.tabs.includes(name) ? v.tabs : [...v.tabs, name], active: name }));
  const closeTable = (name: string) => setView((v) => ({ ...v, tabs: v.tabs.filter((n) => n !== name), active: v.active === name ? CONSOLE : v.active }));

  const tabStyle = (on: boolean) => ({
    display: "flex",
    alignItems: "center",
    gap: 6,
    padding: "4px 10px",
    fontSize: 12,
    cursor: "pointer",
    color: on ? colors.text : colors.textDim,
    borderBottom: on ? `2px solid ${colors.active}` : "2px solid transparent",
    whiteSpace: "nowrap" as const,
  });

  return (
    <div data-testid="database-panel" style={{ flex: 1, height: "100%", display: "flex", flexDirection: "column", overflow: "hidden", background: colors.bg, color: colors.text }}>
      <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "4px 8px", borderBottom: `1px solid ${colors.border}`, flexShrink: 0 }}>
        <DatabasePicker channelId={channelId} target={target} recents={recents} onPick={open} />
        <HoverTip text="Refresh\nReads the schema and the open views again">
          <button
            type="button"
            aria-label="Refresh"
            data-testid="db-refresh"
            disabled={!target}
            onClick={() => setReload((n) => n + 1)}
            style={{ background: "none", border: "none", color: colors.textDim, cursor: target ? "pointer" : "default", fontSize: 14, padding: "0 4px" }}
          >
            ↻
          </button>
        </HoverTip>
      </div>
      {!target && (
        <div data-testid="db-empty" style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>
          Pick a SQLite, CSV or TSV file ({DB_EXTENSIONS.join(", ")}) above, or choose “Open in Database” on one in the Files panel.
        </div>
      )}
      {target && error && (
        <div data-testid="db-error" style={{ padding: 16, color: colors.error, fontSize: 13, fontFamily: fonts.mono, whiteSpace: "pre-wrap" }}>
          {error}
        </div>
      )}
      {target && schema && (
        <div style={{ flex: 1, minHeight: 0, display: "flex" }}>
          <div data-testid="db-schema" style={{ flex: "0 0 30%", minWidth: 90, maxWidth: 240, overflow: "auto", borderRight: `1px solid ${colors.border}`, fontSize: 12, padding: "4px 0" }}>
            {GROUPS.map(({ type, label }) => {
              const items = objects.filter((o) => o.type === type);
              if (items.length === 0) return null;
              const isCollapsed = collapsed.has(type);
              return (
                <div key={type}>
                  <div
                    role="button"
                    data-testid={`db-group-${type}`}
                    onClick={() =>
                      setCollapsed((c) => {
                        const next = new Set(c);
                        if (!next.delete(type)) next.add(type);
                        return next;
                      })
                    }
                    style={{ padding: "3px 8px", fontSize: 10, fontWeight: 700, color: colors.textDim, textTransform: "uppercase", letterSpacing: 1, cursor: "pointer", userSelect: "none" }}
                  >
                    {isCollapsed ? "▸" : "▾"} {label} ({items.length})
                  </div>
                  {!isCollapsed &&
                    items.map((o) => {
                      const canOpen = o.type === "table" || o.type === "view";
                      return (
                        <HoverTip key={o.name} text={objectTip(o)} mono width={320}>
                          <div
                            role={canOpen ? "button" : undefined}
                            data-testid="db-object"
                            data-name={o.name}
                            onClick={canOpen ? () => openTable(o.name) : undefined}
                            style={{
                              flex: 1,
                              minWidth: 0,
                              padding: "2px 8px 2px 22px",
                              fontFamily: fonts.mono,
                              overflow: "hidden",
                              textOverflow: "ellipsis",
                              whiteSpace: "nowrap",
                              cursor: canOpen ? "pointer" : "default",
                              color: o.error ? colors.error : canOpen ? colors.text : colors.textDim,
                              background: active === o.name && canOpen ? colors.selectedBg : undefined,
                            }}
                          >
                            {o.name}
                          </div>
                        </HoverTip>
                      );
                    })}
                </div>
              );
            })}
            {objects.length === 0 && <div style={{ padding: "4px 8px", color: colors.textDim }}>No tables</div>}
          </div>
          <div style={{ flex: 1, minWidth: 0, display: "flex", flexDirection: "column" }}>
            <div role="tablist" style={{ display: "flex", overflowX: "auto", borderBottom: `1px solid ${colors.border}`, flexShrink: 0 }}>
              <div role="tab" aria-selected={active === CONSOLE} data-testid="db-tab-console" onClick={() => setActive(CONSOLE)} style={tabStyle(active === CONSOLE)}>
                Console
              </div>
              {tabs.map((name) => (
                <div key={name} role="tab" aria-selected={active === name} data-testid="db-tab" data-name={name} onClick={() => setActive(name)} style={tabStyle(active === name)}>
                  <span style={{ fontFamily: fonts.mono }}>{name}</span>
                  <button
                    type="button"
                    aria-label={`Close ${name}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      closeTable(name);
                    }}
                    style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: 0, fontSize: 12, lineHeight: 1 }}
                  >
                    ×
                  </button>
                </div>
              ))}
            </div>
            {/* Every tab stays mounted, so each keeps its page, filter and run. */}
            <div style={{ flex: 1, minHeight: 0, display: active === CONSOLE ? "flex" : "none", flexDirection: "column" }}>
              <DbConsole channelId={channelId} target={target} objects={browsable} />
            </div>
            {tabs.map((name) => (
              // Keyed on the database too: another file's table of the same name starts afresh.
              <div key={`${targetKey(target)}\u0000${name}`} style={{ flex: 1, minHeight: 0, display: active === name ? "flex" : "none", flexDirection: "column" }}>
                <DbTableView channelId={channelId} target={target} table={name} reload={reload} />
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

const SEARCH_LIMIT = 50;

/** The database's name, with a list of recent ones and a search of the channel's folders for others. */
function DatabasePicker({ channelId, target, recents, onPick }: { channelId: string; target: DbTarget | null; recents: DbTarget[]; onPick: (t: DbTarget) => void }) {
  const { colors } = useTheme();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [found, setFound] = useState<DbTarget[]>([]);
  const boxRef = useRef<HTMLDivElement>(null);

  // With no query, the folders' files of each database extension; else the files the query finds.
  useEffect(() => {
    if (!open) return;
    let live = true;
    const queries = query.trim() ? [query.trim()] : DB_EXTENSIONS;
    Promise.all(queries.map((q) => searchFiles(channelId, q, SEARCH_LIMIT))).then((lists) => {
      if (!live) return;
      const seen = new Set<string>();
      const next: DbTarget[] = [];
      for (const r of lists.flat()) {
        const t = { root: r.root_index, path: r.rel_path };
        if (!isDatabasePath(r.rel_path) || seen.has(targetKey(t))) continue;
        seen.add(targetKey(t));
        next.push(t);
      }
      setFound(next);
    });
    return () => {
      live = false;
    };
  }, [open, query, channelId]);

  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (!boxRef.current!.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, [open]);

  const pick = (t: DbTarget) => {
    setOpen(false);
    setQuery("");
    onPick(t);
  };
  const recentKeys = new Set(recents.map(targetKey));
  const others = found.filter((t) => !recentKeys.has(targetKey(t)));
  const row = (t: DbTarget, testId: string) => (
    <div
      key={`${testId}-${targetKey(t)}`}
      role="option"
      aria-selected={target !== null && targetKey(t) === targetKey(target)}
      data-testid={testId}
      onClick={() => pick(t)}
      style={{ padding: "3px 10px", fontFamily: fonts.mono, fontSize: 12, cursor: "pointer", whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}
    >
      {t.path}
    </div>
  );
  const heading = (text: string) => <div style={{ padding: "4px 10px 2px", fontSize: 10, fontWeight: 700, color: colors.textDim, textTransform: "uppercase", letterSpacing: 1 }}>{text}</div>;

  return (
    <div ref={boxRef} style={{ position: "relative", flex: 1, minWidth: 0 }}>
      <button
        type="button"
        data-testid="db-picker"
        onClick={() => setOpen((o) => !o)}
        style={{
          maxWidth: "100%",
          background: "none",
          border: `1px solid ${colors.border}`,
          borderRadius: 4,
          color: target ? colors.text : colors.textDim,
          cursor: "pointer",
          fontFamily: fonts.mono,
          fontSize: 12,
          padding: "2px 8px",
          overflow: "hidden",
          textOverflow: "ellipsis",
          whiteSpace: "nowrap",
        }}
      >
        {target ? target.path : "Open a database…"} ▾
      </button>
      {open && (
        <div
          role="listbox"
          data-testid="db-picker-menu"
          style={{
            position: "absolute",
            top: "100%",
            left: 0,
            zIndex: 20,
            marginTop: 4,
            width: 360,
            maxWidth: "90vw",
            maxHeight: 320,
            overflow: "auto",
            background: colors.surface,
            border: `1px solid ${colors.border}`,
            borderRadius: 6,
            boxShadow: colors.islandShadow,
            color: colors.text,
            paddingBottom: 4,
          }}
        >
          <input
            autoFocus
            aria-label="Find a database"
            data-testid="db-picker-search"
            value={query}
            placeholder="Find a database file…"
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setOpen(false);
            }}
            style={{
              width: "100%",
              boxSizing: "border-box",
              border: "none",
              borderBottom: `1px solid ${colors.border}`,
              background: "transparent",
              color: colors.text,
              fontSize: 12,
              padding: "6px 10px",
              outline: "none",
            }}
          />
          {recents.length > 0 && !query.trim() && (
            <>
              {heading("Recent")}
              {recents.map((t) => row(t, "db-recent"))}
            </>
          )}
          {others.length > 0 && (
            <>
              {heading(query.trim() ? "Found" : "In this channel's folders")}
              {others.map((t) => row(t, "db-found"))}
            </>
          )}
          {others.length === 0 && (query.trim() || recents.length === 0) && <div style={{ padding: "6px 10px", color: colors.textDim, fontSize: 12 }}>No database files found</div>}
        </div>
      )}
    </div>
  );
}
