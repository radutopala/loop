import { defaultKeymap } from "@codemirror/commands";
import { getSearchQuery, type SearchQuery, search, searchKeymap } from "@codemirror/search";
import { Compartment, EditorSelection, EditorState, Prec, type SelectionRange } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers } from "@codemirror/view";
import { type KeyboardEvent as ReactKeyboardEvent, type ReactNode, type PointerEvent as ReactPointerEvent, useCallback, useEffect, useRef, useState } from "react";
import type { LineSearch, LineSearchSpec } from "../../api/files";
import type { LargeFileState } from "../../hooks/useEditorState";
import { useTheme } from "../../ThemeContext";
import { formatSize, getLangExtension } from "./CodeEditor";
import { buildEditorTheme } from "./editorTheme";
import { HEX_ROW } from "./hexView";
import { addChunk, CHUNK_LINES, edgeToLoad, jumpStart, type LinesWindow, lineAtFraction, type ReadLines, readChunk, thumbFor, windowEnd, windowStart, windowText } from "./largeFileWindow";

interface LargeFileViewProps {
  /** The file's path, for its language and the header. */
  relPath: string;
  /** Which file, the line to jump to, and when to act again. */
  state: LargeFileState;
  /** Reads lines of the file. */
  read: ReadLines;
  /** Finds the next line of the file matching, from line from (0-based)
   * on, or back from it. */
  search: SearchLines;
  /** A binary file's lines: its hex rows, or its strings. */
  view?: BinaryView;
  /** Controls for the header, after what it says of the file. */
  toolbar?: ReactNode;
  /** The file turned out binary. */
  onBinary?: () => void;
}

/** How a binary file shows: as hex rows, or its printable strings. */
export type BinaryView = "hex" | "strings";

/** A line a search found, and for hex rows the columns of the match in it,
 * or where to go on from when the search stopped. */
export type FoundLine = LineSearch & { range?: [number, number] };

/** Finds the next line matching spec from line from on, or back from it.
 * Hex rows search from col of that line, where the selection ends going
 * on, or starts going back; lines from the line past the loaded ones. */
export type SearchLines = (spec: LineSearchSpec, from: number, back: boolean, col: number) => Promise<FoundLine>;

/** The search panel's query, as the daemon takes it: a plain query's \n,
 * \r, \t and \\ mean what they do in the panel. */
export function searchSpecOf(q: SearchQuery): LineSearchSpec {
  const query = q.literal || q.regexp ? q.search : q.search.replace(/\\([nrt\\])/g, (_, ch) => (ch === "n" ? "\n" : ch === "r" ? "\r" : ch === "t" ? "\t" : "\\"));
  return { query, regexp: q.regexp, caseSensitive: q.caseSensitive, wholeWord: q.wholeWord };
}

/** The first match of q in the document from from on, or the last one
 * before to going back, between lo and hi. */
function matchIn(q: SearchQuery, state: EditorState, lo: number, hi: number, back: boolean): { from: number; to: number } | null {
  let found: { from: number; to: number } | null = null;
  const cursor = q.getCursor(state, lo, hi);
  for (let r = cursor.next(); !r.done; r = cursor.next()) {
    // An empty match at the cursor finds nothing new.
    if (r.value.from === r.value.to && (back ? r.value.to === hi : r.value.from === lo)) continue;
    found = r.value;
    if (!back) break;
  }
  return found;
}

/** The smallest the whole-file scrollbar's thumb gets, as a fraction of the
 * track. */
const MIN_THUMB = 0.03;

/** Hides the editor's own scrollbar, which spans only the loaded lines; the
 * whole-file one beside it stands in. So does the search panel's "all",
 * which can select only the loaded lines' matches. */
const hideScrollbar = EditorView.theme({
  "&": { height: "100%" },
  ".cm-scroller": { scrollbarWidth: "none" },
  ".cm-scroller::-webkit-scrollbar": { display: "none" },
  ".cm-search button[name=select]": { display: "none" },
});

/** A file too large to load whole, shown read-only a window of lines at a
 * time: the lines near the view, read as it scrolls toward either end, with
 * the file's own line numbers. */
export function LargeFileView({ relPath, state, read, search: searchLines, view: binaryView, toolbar, onBinary }: LargeFileViewProps) {
  const { colors, fontSizes } = useTheme();
  const hostRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);
  const themeRef = useRef(new Compartment());
  const windowRef = useRef<LinesWindow>([]);
  const totalRef = useRef(0);
  // Bumped by each jump, so a read a later one overtook is dropped; busy
  // holds edge loads off while a read is out.
  const genRef = useRef(0);
  const busyRef = useRef(false);
  const readRef = useRef(read);
  readRef.current = read;
  const searchRef = useRef(searchLines);
  searchRef.current = searchLines;
  const onBinaryRef = useRef(onBinary);
  onBinaryRef.current = onBinary;
  // Hex rows search the file from the cursor: the loaded rows' text holds
  // offsets, and a match may run across rows.
  const hex = binaryView === "hex";
  // A whole-file search is out; more presses wait for it.
  const searchingRef = useRef(false);

  const [total, setTotal] = useState(0);
  const [size, setSize] = useState(0);
  const [clipped, setClipped] = useState(false);
  const [binary, setBinary] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The file's lines on screen, 0-based, for the whole-file scrollbar.
  const [onScreen, setOnScreen] = useState({ top: 0, count: 0 });
  const [dragLine, setDragLine] = useState<number | null>(null);
  const [goTo, setGoTo] = useState("");
  // How the last search went, when not plainly.
  const [found, setFound] = useState<string | null>(null);

  /** Lines of the window on screen, 0-based and counted from its start. */
  const visibleLines = useCallback((view: EditorView) => {
    const { clientHeight } = view.scrollDOM;
    // Heights count from the document's top, which sits below the
    // scroller's by its padding.
    const scrolled = view.scrollDOM.getBoundingClientRect().top - view.documentTop;
    const doc = view.state.doc;
    const top = doc.lineAt(view.lineBlockAtHeight(scrolled).from).number - 1;
    const bottom = doc.lineAt(view.lineBlockAtHeight(scrolled + clientHeight).from).number - 1;
    return { top, bottom };
  }, []);

  /** Shows the window w, with line (0-based, in the file) placed at y: the
   * top of the view, or its middle. The cursor goes to that line, or keeps
   * the selection when asked and the window still holds it. */
  const show = useCallback((w: LinesWindow, line: number, y: "start" | "center", keep = false) => {
    const view = viewRef.current!;
    const old = { doc: view.state.doc, start: windowStart(windowRef.current), sel: view.state.selection.main };
    windowRef.current = w;
    setClipped(w.some((c) => c.clipped));
    const text = view.state.toText(windowText(w));
    const pos = text.line(Math.max(1, Math.min(text.lines, line - windowStart(w) + 1))).from;
    // A place in the old text, in the new one: by its line in the file.
    const moved = (at: number) => {
      const l = old.doc.lineAt(at);
      const n = old.start + l.number - windowStart(w);
      if (n < 1 || n > text.lines) return null;
      const to = text.line(n);
      return Math.min(to.from + at - l.from, to.to);
    };
    const anchor = keep ? moved(old.sel.anchor) : null;
    const head = keep ? moved(old.sel.head) : null;
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: text },
      selection: anchor !== null && head !== null ? EditorSelection.range(anchor, head) : EditorSelection.cursor(pos),
    });
    // Its own transaction: a scroll target sent with the new text is held
    // to the old text's length, so a place past that end is missed.
    view.dispatch({
      effects: EditorView.scrollIntoView(pos, { y, yMargin: 0 }),
    });
  }, []);

  /** Reads the lines around line (0-based) and shows them there. */
  const jumpTo = useCallback(
    async (line: number, y: "start" | "center", focus: boolean) => {
      const gen = ++genRef.current;
      busyRef.current = true;
      setError(null);
      const start = y === "center" ? jumpStart(line) : line;
      try {
        const got = await readChunk(readRef.current, start, start + CHUNK_LINES);
        if (gen !== genRef.current || !viewRef.current) return;
        totalRef.current = got.total;
        setTotal(got.total);
        setSize(got.size);
        setBinary(got.binary);
        if (got.binary) {
          onBinaryRef.current?.();
          return;
        }
        // Past the end, which the file may have shrunk under: its last lines.
        if (got.chunk.end <= got.chunk.start && got.total > 0 && start > 0) {
          busyRef.current = false;
          await jumpTo(got.total - 1, "center", focus);
          return;
        }
        show([got.chunk], line, y);
        if (focus) viewRef.current.focus();
      } catch (err) {
        if (gen === genRef.current) setError(err instanceof Error ? err.message : "Failed to read lines");
      } finally {
        if (gen === genRef.current) busyRef.current = false;
      }
    },
    [show],
  );

  /** Loads the next chunk on the side of the window the view nears. */
  const onScroll = useCallback(async () => {
    const view = viewRef.current!;
    const { top, bottom } = visibleLines(view);
    const w = windowRef.current;
    setOnScreen({ top: windowStart(w) + top, count: bottom - top + 1 });
    if (busyRef.current) return;
    const side = edgeToLoad(top, bottom, w, totalRef.current);
    if (!side) return;
    const gen = genRef.current;
    busyRef.current = true;
    const start = side === "after" ? windowEnd(w) : Math.max(0, windowStart(w) - CHUNK_LINES);
    const end = side === "after" ? start + CHUNK_LINES : windowStart(w);
    try {
      const got = await readChunk(readRef.current, start, end);
      if (gen !== genRef.current) return;
      totalRef.current = got.total;
      setTotal(got.total);
      // The line at the top stays there, wherever the window now starts.
      show(addChunk(w, got.chunk, side), windowStart(w) + top, "start", true);
    } catch (err) {
      if (gen === genRef.current) setError(err instanceof Error ? err.message : "Failed to read lines");
    } finally {
      if (gen === genRef.current) busyRef.current = false;
    }
  }, [show, visibleLines]);

  /** Finds the next match, or the one before, in the loaded lines, else in
   * the whole file, and selects it. */
  const findInFile = useCallback(
    async (back: boolean) => {
      const view = viewRef.current!;
      const q = getSearchQuery(view.state);
      if (!q.valid || searchingRef.current) return;
      const select = (range: SelectionRange) =>
        view.dispatch({
          selection: range,
          effects: EditorView.scrollIntoView(range.from, { y: "center" }),
          userEvent: "select.search",
        });
      const sel = view.state.selection.main;
      const doc = view.state.doc;
      const near = hex ? null : back ? matchIn(q, view.state, 0, sel.from, true) : matchIn(q, view.state, sel.to, doc.length, false);
      if (near) {
        setFound(null);
        select(EditorSelection.range(near.from, near.to));
        return;
      }
      const w = windowRef.current;
      const total = totalRef.current;
      if (total === 0) return;
      const at = windowStart(w) + doc.lineAt(sel.head).number - 1;
      const edge = doc.lineAt(back ? sel.from : sel.to);
      const from = hex ? windowStart(w) + edge.number - 1 : back ? (windowStart(w) - 1 + total) % total : windowEnd(w) % total;
      const col = hex ? (back ? sel.from : sel.to) - edge.from : 0;
      searchingRef.current = true;
      setFound("Searching…");
      setError(null);
      try {
        const got = await searchRef.current(searchSpecOf(q), from, back, col);
        if (!viewRef.current) return;
        if (!got.found && !got.stopped) {
          setFound("No matches");
          return;
        }
        const line = got.found ? got.line : Math.min(got.stopped_at ?? 0, got.total_lines - 1);
        const jump = jumpTo(line, "center", false);
        const gen = genRef.current;
        await jump;
        if (gen !== genRef.current || !viewRef.current) return;
        const { doc: now } = view.state;
        const shown = now.line(Math.max(1, Math.min(now.lines, line - windowStart(windowRef.current) + 1)));
        const range = got.range && EditorSelection.range(Math.min(shown.from + got.range[0], shown.to), Math.min(shown.from + got.range[1], shown.to));
        if (!got.found) {
          setFound(`Search stopped at ${hex ? "row" : "line"} ${(line + 1).toLocaleString()}`);
          select(range ?? EditorSelection.cursor(shown.from));
          return;
        }
        // Hex rows search from the cursor, so the daemon knows.
        const wrapped = hex ? !!got.wrapped : back ? line >= at : line <= at;
        setFound(wrapped ? "Search wrapped" : null);
        if (range) {
          select(range);
          return;
        }
        // The daemon's regular expressions may match where the editor's
        // don't: then the line's start.
        const hit = matchIn(q, view.state, shown.from, shown.to, back);
        select(hit ? EditorSelection.range(hit.from, hit.to) : EditorSelection.cursor(shown.from));
      } catch (err) {
        setFound(null);
        setError(err instanceof Error ? err.message : "Search failed");
      } finally {
        searchingRef.current = false;
      }
    },
    [jumpTo, hex],
  );

  const jumpRef = useRef(jumpTo);
  jumpRef.current = jumpTo;
  const findRef = useRef(findInFile);
  findRef.current = findInFile;

  // The editor, once for the file.
  useEffect(() => {
    const toEdge = (last: boolean) => () => {
      void jumpRef.current(last ? Math.max(0, totalRef.current - 1) : 0, "center", true);
      return true;
    };
    const find = (back: boolean) => () => {
      void findRef.current(back);
      return true;
    };
    // Enter in the search field; the panel's own handler would find only
    // in the loaded lines.
    const fromSearchField = (back: boolean) => (view: EditorView) => {
      const el = view.root.activeElement;
      if (!(el instanceof HTMLInputElement) || el.name !== "search") return false;
      return find(back)();
    };
    const lang = binaryView ? null : getLangExtension(relPath);
    const view = new EditorView({
      parent: hostRef.current!,
      state: EditorState.create({
        extensions: [
          // The file's own numbers: the window starts partway through it.
          // Hex rows carry their offsets instead.
          hex
            ? []
            : lineNumbers({
                formatNumber: (n) => String(n + windowStart(windowRef.current)),
              }),
          highlightActiveLine(),
          highlightActiveLineGutter(),
          drawSelection(),
          search({ top: true }),
          themeRef.current.of(buildEditorTheme(colors, fontSizes.editor)),
          hideScrollbar,
          Prec.high(
            keymap.of([
              { key: "Mod-Home", run: toEdge(false) },
              { key: "Mod-End", run: toEdge(true) },
              { mac: "Mod-ArrowUp", run: toEdge(false) },
              { mac: "Mod-ArrowDown", run: toEdge(true) },
              { key: "Enter", run: fromSearchField(false), shift: fromSearchField(true), scope: "search-panel" },
              { key: "F3", run: find(false), shift: find(true), scope: "editor search-panel", preventDefault: true },
              { key: "Mod-g", run: find(false), shift: find(true), scope: "editor search-panel", preventDefault: true },
            ]),
          ),
          keymap.of([...defaultKeymap, ...searchKeymap]),
          EditorState.readOnly.of(true),
          lang ?? [],
        ],
      }),
    });
    viewRef.current = view;
    const scroll = () => void onScroll();
    view.scrollDOM.addEventListener("scroll", scroll);
    // The panel's next and previous buttons, ahead of their own handlers.
    const click = (e: MouseEvent) => {
      const button = (e.target as Element).closest(".cm-search button");
      const name = button?.getAttribute("name");
      if (name !== "next" && name !== "prev") return;
      e.preventDefault();
      e.stopPropagation();
      void findRef.current(name === "prev");
    };
    view.dom.addEventListener("click", click, true);
    return () => {
      // Reads under way are dropped, so none is still busy.
      genRef.current++;
      busyRef.current = false;
      searchingRef.current = false;
      view.dom.removeEventListener("click", click, true);
      view.scrollDOM.removeEventListener("scroll", scroll);
      view.destroy();
      viewRef.current = null;
    };
    // The theme follows below; the file is the tab's, which keys this view.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    viewRef.current!.dispatch({
      effects: themeRef.current.reconfigure(buildEditorTheme(colors, fontSizes.editor)),
    });
  }, [colors, fontSizes.editor]);

  const onScreenRef = useRef(onScreen);
  onScreenRef.current = onScreen;

  // A jump, or the file changing on disk: read it again, at the line asked
  // for or where the view was. A read already under way gets the new lines
  // itself, and starting another would take the view back from where that
  // one goes.
  useEffect(() => {
    if (state.line !== null) void jumpTo(state.line - 1, "center", true);
    else if (!busyRef.current) void jumpTo(onScreenRef.current.top, "start", false);
  }, [state.seq, state.line, jumpTo]);

  // A line number, or in hex rows a hex offset.
  const onGoTo = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Enter" || goTo === "") return;
    const n = hex ? Math.floor(Number.parseInt(goTo, 16) / HEX_ROW) + 1 : Number(goTo);
    if (n < 1) return;
    void jumpTo(Math.min(n, Math.max(1, total)) - 1, "center", true);
  };

  // The whole-file scrollbar: press or drag to a place, let go to go there.
  const lineAt = (e: ReactPointerEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    return lineAtFraction(rect.height > 0 ? (e.clientY - rect.top) / rect.height : 0, total);
  };
  const onTrackDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (total === 0) return;
    // Dragging the thumb selects no text.
    e.preventDefault();
    e.currentTarget.setPointerCapture?.(e.pointerId);
    setDragLine(lineAt(e));
  };
  const onTrackMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragLine !== null) setDragLine(lineAt(e));
  };
  const onTrackUp = () => {
    if (dragLine === null) return;
    void jumpTo(dragLine, "start", true);
    setDragLine(null);
  };
  const thumb = thumbFor(dragLine ?? onScreen.top, onScreen.count, total, MIN_THUMB);

  const name = relPath.split("/").pop();
  return (
    <div
      data-testid="large-file-view"
      style={{
        flex: 1,
        display: "flex",
        flexDirection: "column",
        minHeight: 0,
      }}
    >
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 12,
          padding: "4px 10px",
          borderBottom: `1px solid ${colors.border}`,
          fontSize: 12,
          color: colors.textDim,
        }}
      >
        <span>
          {binary
            ? `${name} · ${formatSize(size)}`
            : binaryView
              ? `${name} · ${formatSize(size)} · ${total.toLocaleString()} ${hex ? "rows" : "strings"} · read-only${clipped ? " · long strings cut short" : ""}`
              : `${name} · ${formatSize(size)} · ${total.toLocaleString()} lines · read-only, too large to edit${clipped ? " · long lines cut short" : ""}`}
        </span>
        {toolbar}
        {!binary && (
          <>
            {found && (
              <span data-testid="large-file-search-status" style={{ color: colors.text }}>
                {found}
              </span>
            )}
            <span style={{ marginLeft: "auto" }}>{hex ? "Go to offset (hex)" : "Go to line"}</span>
            <input
              aria-label={hex ? "Go to offset" : "Go to line"}
              value={goTo}
              inputMode={hex ? "text" : "numeric"}
              onChange={(e) => setGoTo(e.target.value.replace(hex ? /^0x|[^0-9a-f]/gi : /\D/g, ""))}
              onKeyDown={onGoTo}
              style={{
                width: 90,
                fontSize: 12,
                background: "transparent",
                color: colors.text,
                border: `1px solid ${colors.inputBorder}`,
                borderRadius: 4,
                padding: "1px 6px",
              }}
            />
          </>
        )}
      </div>
      {error && <div style={{ padding: "6px 10px", color: colors.error, fontSize: 12 }}>{error}</div>}
      {binary && <div style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>Binary file ({formatSize(size)})</div>}
      {/* The editor stays mounted, hidden, should the file turn to text. */}
      <div
        style={{
          position: "relative",
          flex: 1,
          minHeight: 0,
          display: binary ? "none" : undefined,
        }}
      >
        <div ref={hostRef} style={{ position: "absolute", inset: "0 12px 0 0" }} />
        <div
          data-testid="large-file-track"
          onPointerDown={onTrackDown}
          onPointerMove={onTrackMove}
          onPointerUp={onTrackUp}
          style={{
            position: "absolute",
            top: 0,
            right: 0,
            bottom: 0,
            width: 12,
            cursor: "pointer",
          }}
        >
          <div
            data-testid="large-file-thumb"
            style={{
              position: "absolute",
              left: 2,
              right: 2,
              top: `${thumb.top * 100}%`,
              height: `${thumb.height * 100}%`,
              borderRadius: 4,
              background: dragLine !== null ? colors.scrollThumbHover : colors.scrollThumb,
            }}
          />
          {dragLine !== null && (
            <div
              style={{
                position: "absolute",
                right: 16,
                top: `${thumb.top * 100}%`,
                padding: "2px 6px",
                borderRadius: 4,
                fontSize: 11,
                whiteSpace: "nowrap",
                background: colors.surface,
                color: colors.text,
                border: `1px solid ${colors.border}`,
              }}
            >
              Line {(dragLine + 1).toLocaleString()}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
