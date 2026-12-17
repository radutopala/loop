import "@fontsource/jetbrains-mono/400.css";
import { autocompletion, completionStatus } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { SQLite, sql } from "@codemirror/lang-sql";
import { bracketMatching } from "@codemirror/language";
import { Compartment, EditorState, Prec } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, keymap, placeholder } from "@codemirror/view";
import { useEffect, useRef, useState } from "react";
import { type DbObject, type DbResult, type DbTarget, exportDbCsv, runDbQuery } from "../../api/database";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { targetKey } from "../../utils/databaseOpen";
import { storageGet, storageGetJSON, storageSet, storageSetJSON } from "../../utils/storage";
import { DbResultGrid } from "./DbResultGrid";
import { statementAt } from "./dbValues";
import { buildEditorTheme } from "./editorTheme";
import { saveBlob } from "./exportPdf";

/** The rows a run asks for first, and how many more each Load more adds. */
export const DB_CONSOLE_STEP = 500;
/** The most rows a statement shows; the daemon caps it there too. */
export const DB_CONSOLE_MAX = 5000;
const MAX_HISTORY = 50;
const SAVE_DELAY_MS = 300;

interface DbConsoleProps {
  channelId: string;
  target: DbTarget;
  /** The tables and views, whose names and columns the editor completes. */
  objects: DbObject[];
}

function textKey(channelId: string, target: DbTarget): string {
  return `loop:db-console:${channelId}:${targetKey(target)}`;
}

function historyKey(channelId: string, target: DbTarget): string {
  return `loop:db-history:${channelId}:${targetKey(target)}`;
}

/** The tables' and views' columns, as lang-sql's completion takes them. */
export function completionSchema(objects: DbObject[]): Record<string, string[]> {
  const schema: Record<string, string[]> = {};
  for (const o of objects) {
    if (o.type === "table" || o.type === "view") schema[o.name] = (o.columns ?? []).map((c) => c.name);
  }
  return schema;
}

interface Run {
  statement: string;
  result?: DbResult;
  error?: string;
}

/**
 * A SQL editor over the database. Cmd/Ctrl+Enter runs the selection, else
 * the statement at the cursor, and shows its rows below. The text and the
 * statements run are kept per database; ↑ and ↓ in an empty editor, or
 * while stepping, go through those statements.
 */
export function DbConsole({ channelId, target, objects }: DbConsoleProps) {
  const { colors, fontSizes } = useTheme();
  const hostRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);
  const themeCompartment = useRef(new Compartment());
  const langCompartment = useRef(new Compartment());
  const [run, setRun] = useState<Run | null>(null);
  const [running, setRunning] = useState(false);
  const [exporting, setExporting] = useState(false);
  const stepRef = useRef<{ at: number; text: string } | null>(null);
  // Runs and exports go under this database's signal: switching databases,
  // or closing the panel, stops them.
  const abortRef = useRef(new AbortController());
  useEffect(() => {
    const abort = new AbortController();
    abortRef.current = abort;
    return () => abort.abort();
  }, [channelId, target]);

  const exec = async (statement: string, limit: number) => {
    if (!statement) return;
    setRunning(true);
    if (limit === DB_CONSOLE_STEP) {
      const past = storageGetJSON<string[]>(historyKey(channelId, target)) ?? [];
      storageSetJSON(historyKey(channelId, target), [statement, ...past.filter((s) => s !== statement)].slice(0, MAX_HISTORY));
    }
    const { signal } = abortRef.current;
    try {
      setRun({ statement, result: await runDbQuery(channelId, target, statement, limit, signal) });
    } catch (e) {
      if (!signal.aborted) setRun({ statement, error: (e as Error).message });
    } finally {
      setRunning(false);
    }
  };
  // The editor is built once per database, so its keys call the latest exec and step.
  const execRef = useRef(exec);
  execRef.current = exec;

  // ↑ (back) or ↓ (forward) through the statements run, when the editor is
  // empty or still shows the one stepped to.
  const step = (view: EditorView, back: boolean): boolean => {
    // The arrows move through an open completion list, not the history.
    if (completionStatus(view.state) !== null) return false;
    const doc = view.state.doc.toString();
    const at = stepRef.current;
    if (doc !== "" && at?.text !== doc) return false;
    const past = storageGetJSON<string[]>(historyKey(channelId, target)) ?? [];
    const next = (at?.text === doc ? at.at : -1) + (back ? 1 : -1);
    if (next < -1 || next >= past.length) return true;
    const text = next === -1 ? "" : past[next]!;
    stepRef.current = next === -1 ? null : { at: next, text };
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text }, selection: { anchor: text.length } });
    return true;
  };
  const stepRefFn = useRef(step);
  stepRefFn.current = step;

  useEffect(() => {
    let saveTimer: number | undefined;
    const key = textKey(channelId, target);
    const view = new EditorView({
      parent: hostRef.current!,
      state: EditorState.create({
        doc: storageGet(key) ?? "",
        extensions: [
          highlightActiveLine(),
          drawSelection(),
          bracketMatching(),
          history(),
          placeholder("SELECT * FROM … — Cmd/Ctrl+Enter runs the statement at the cursor"),
          langCompartment.current.of(sql({ dialect: SQLite, upperCaseKeywords: true })),
          // Shows the keywords, tables and columns the SQL language offers.
          autocompletion(),
          EditorView.theme({ "&": { height: "100%" }, ".cm-scroller": { overflow: "auto" } }),
          themeCompartment.current.of(buildEditorTheme(colors, fontSizes.panels)),
          Prec.highest(
            keymap.of([
              {
                key: "Mod-Enter",
                preventDefault: true,
                run: (v) => {
                  void execRef.current(statementAt(v.state), DB_CONSOLE_STEP);
                  return true;
                },
              },
              { key: "ArrowUp", run: (v) => stepRefFn.current(v, true) },
              { key: "ArrowDown", run: (v) => stepRefFn.current(v, false) },
            ]),
          ),
          keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
          EditorView.updateListener.of((update) => {
            if (!update.docChanged) return;
            window.clearTimeout(saveTimer);
            saveTimer = window.setTimeout(() => storageSet(key, update.state.doc.toString()), SAVE_DELAY_MS);
          }),
        ],
      }),
    });
    viewRef.current = view;
    setRun(null);
    stepRef.current = null;
    return () => {
      window.clearTimeout(saveTimer);
      storageSet(key, view.state.doc.toString());
      view.destroy();
      viewRef.current = null;
    };
    // colors, fontSizes and objects sync in below.
  }, [channelId, target]);

  useEffect(() => {
    viewRef.current?.dispatch({ effects: langCompartment.current.reconfigure(sql({ dialect: SQLite, upperCaseKeywords: true, schema: completionSchema(objects) })) });
  }, [objects]);

  useEffect(() => {
    viewRef.current?.dispatch({ effects: themeCompartment.current.reconfigure(buildEditorTheme(colors, fontSizes.panels)) });
  }, [colors, fontSizes.panels]);

  const exportCsv = async (statement: string) => {
    setExporting(true);
    const { signal } = abortRef.current;
    try {
      saveBlob(await exportDbCsv(channelId, target, { sql: statement }, signal), "query.csv");
    } catch (e) {
      if (!signal.aborted) setRun({ statement, error: (e as Error).message });
    } finally {
      setExporting(false);
    }
  };

  const result = run?.result;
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
    <div data-testid="db-console" style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
      <div ref={hostRef} data-testid="db-console-editor" style={{ height: "35%", minHeight: 80, borderBottom: `1px solid ${colors.border}`, overflow: "hidden" }} />
      <div style={{ display: "flex", alignItems: "center", gap: 8, padding: "4px 8px", borderBottom: `1px solid ${colors.border}`, fontSize: 12, color: colors.textDim }}>
        <button
          type="button"
          data-testid="db-run"
          disabled={running}
          onClick={() => {
            const view = viewRef.current!;
            void execRef.current(statementAt(view.state), DB_CONSOLE_STEP);
            view.focus();
          }}
          style={button(running)}
        >
          {running ? "Running…" : "Run ⌘↵"}
        </button>
        <span data-testid="db-console-status" style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
          {result
            ? `${result.rows.length.toLocaleString()} row${result.rows.length === 1 ? "" : "s"}${result.more ? " shown, more follow" : ""} · ${result.elapsed_ms} ms`
            : run?.error
              ? ""
              : "Read-only: statements that would change the database are refused."}
        </span>
        {result?.more && result.rows.length < DB_CONSOLE_MAX && (
          <button
            type="button"
            data-testid="db-load-more"
            disabled={running}
            onClick={() => void execRef.current(run!.statement, Math.min(DB_CONSOLE_MAX, result.rows.length + DB_CONSOLE_STEP))}
            style={button(running)}
          >
            Load more
          </button>
        )}
        {result && (
          <button type="button" data-testid="db-console-export" disabled={exporting} onClick={() => void exportCsv(run!.statement)} style={button(exporting)}>
            {exporting ? "Exporting…" : "Export CSV"}
          </button>
        )}
      </div>
      {run?.error && (
        <div data-testid="db-console-error" style={{ padding: "6px 10px", color: colors.error, fontFamily: fonts.mono, fontSize: 12, whiteSpace: "pre-wrap" }}>
          {run.error}
        </div>
      )}
      {result && <DbResultGrid columns={result.columns} rows={result.rows} testId="db-console-grid" />}
    </div>
  );
}
