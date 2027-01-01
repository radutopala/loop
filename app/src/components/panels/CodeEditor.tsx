import "@fontsource/jetbrains-mono/400.css";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { css } from "@codemirror/lang-css";
import { go } from "@codemirror/lang-go";
import { html } from "@codemirror/lang-html";
import { javascript } from "@codemirror/lang-javascript";
import { json } from "@codemirror/lang-json";
import { markdown } from "@codemirror/lang-markdown";
import { python } from "@codemirror/lang-python";
import { rust } from "@codemirror/lang-rust";
import { sql } from "@codemirror/lang-sql";
import { yaml } from "@codemirror/lang-yaml";
import { bracketMatching, foldGutter, foldKeymap, StreamLanguage } from "@codemirror/language";
import { dockerFile } from "@codemirror/legacy-modes/mode/dockerfile";
import { gherkin } from "@codemirror/legacy-modes/mode/gherkin";
import { shell } from "@codemirror/legacy-modes/mode/shell";
import { toml } from "@codemirror/legacy-modes/mode/toml";
import { openSearchPanel, search, searchKeymap } from "@codemirror/search";
import { Annotation, Compartment, EditorSelection, EditorState, type Extension } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers } from "@codemirror/view";
import { forwardRef, lazy, Suspense, useCallback, useEffect, useImperativeHandle, useMemo, useRef } from "react";
import { isPdfPath, isVideoPath } from "../../api/files";
import bloodGrammar from "../../assets/grammars/blood/blood.tmLanguage.json";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { renderMarkdownSafe } from "../../utils/markdownSafe";
import { ContextMenu, type MenuItem } from "../shared/ContextMenu";
import { type CompareSource, compareExtension, minimalChange } from "./editorCompare";
import { emptyGitLineChanges, type GitLineChanges, gitChangeGutterExtension, setGitLineChanges } from "./editorGitGutter";
import { GitChangeOverview } from "./editorGitOverview";
import { indentExtension } from "./editorIndent";
import { langIdFor } from "./editorLanguage";
import { clampTabView, type TabView } from "./editorTabViews";
import { textMateLanguage } from "./editorTextMate";
import { buildEditorTheme } from "./editorTheme";
import {
  selectedRange,
  setWalkthroughCard,
  shownWalkthroughRange,
  type WalkthroughCard,
  type WalkthroughHandlers,
  type WalkthroughRange,
  walkthroughExtension,
  walkthroughTheme,
} from "./editorWalkthrough";
import { buildMarkdownStyles } from "./FilePanel";
import { withBaseHref } from "./htmlPreview";

// pdf.js is large; load the viewer (and pdf.js with it) on the first PDF tab.
const PdfViewer = lazy(() => import("./PdfViewer"));

// Marks a document change made by replaceContent, which isn't a user edit.
const contentReplaced = Annotation.define<boolean>();

// ── Helpers ──

export function getLangExtension(filename: string, content = "") {
  switch (langIdFor(filename, content)) {
    case "javascript":
      return javascript();
    case "typescript":
      return javascript({ typescript: true });
    case "tsx":
      return javascript({ typescript: true, jsx: true });
    case "go":
      return go();
    case "python":
      return python();
    case "json":
      return json();
    case "markdown":
      return markdown();
    case "css":
      return css();
    case "html":
      return html();
    case "yaml":
      return yaml();
    case "rust":
      return rust();
    case "sql":
      return sql();
    case "toml":
      return StreamLanguage.define(toml);
    case "shell":
      return StreamLanguage.define(shell);
    case "dockerfile":
      return StreamLanguage.define(dockerFile);
    case "gherkin":
      return StreamLanguage.define(gherkin);
    case "blood":
      return textMateLanguage(bloodGrammar);
    default:
      return null;
  }
}

export function isMarkdownFile(path: string): boolean {
  const ext = path.split(".").pop()?.toLowerCase();
  return ext === "md" || ext === "mdx";
}

export function isHtmlFile(path: string): boolean {
  const ext = path.split(".").pop()?.toLowerCase();
  return ext === "html" || ext === "htm";
}

/** Preview payload for a file: rendered markdown, raw HTML source, or "" when the file has no preview. */
export function previewSource(path: string, content: string): string {
  if (isMarkdownFile(path)) return renderMarkdownSafe(content);
  if (isHtmlFile(path)) return content;
  return "";
}

export function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

type NavHandlers = { back?: () => void; forward?: () => void };

/** GoLand's back and forward keys: Cmd-Alt-Left/Right (Ctrl-Alt elsewhere). */
export function navKeymap(nav: { current: NavHandlers }) {
  const run = (which: keyof NavHandlers) => () => {
    const fn = nav.current[which];
    if (!fn) return false;
    fn();
    return true;
  };
  return [
    { key: "Mod-Alt-ArrowLeft", run: run("back"), preventDefault: true },
    { key: "Mod-Alt-ArrowRight", run: run("forward"), preventDefault: true },
  ];
}

/** The mouse's back and forward buttons. */
export function navMouse(event: MouseEvent, nav: NavHandlers): boolean {
  const fn = event.button === 3 ? nav.back : event.button === 4 ? nav.forward : undefined;
  if (!fn) return false;
  event.preventDefault();
  fn();
  return true;
}

// ── Imperative handle for parent access to the CodeMirror view ──

export interface CodeEditorHandle {
  /** Get the current document text. */
  getContent(): string | null;
  /** Replace the document with new content (not reported as an edit). */
  replaceContent(content: string): void;
  /** Append a trailing newline if missing. */
  appendNewlineIfMissing(): void;
  /** Select all text. */
  selectAll(): void;
  /** Open the search panel. */
  openSearch(): void;
  /** Get the current selection range. */
  getSelection(): { from: number; to: number; text: string } | null;
  /** Replace the current selection. */
  replaceSelection(text: string): void;
  /** Move the cursor to the given 1-based line and scroll it into view; with endLine, select line through endLine. */
  scrollToLine(line: number, endLine?: number): void;
  /** The 1-based line the cursor is on; null with no file shown. */
  cursorLine(): number | null;
}

// ── Props ──

interface CodeEditorProps {
  /** File content to display. null = no file loaded. */
  fileContent: string | null;
  /** Whether the file is binary (not editable). */
  isBinary: boolean;
  /** Binary file size for display. */
  binarySize: number;
  /** Currently selected file path (relative), used for language detection. null = no file. */
  selectedRelPath: string | null;
  /** Full path key of the selected file, used as a dependency for re-initialization. */
  selectedPath: string | null;
  /** Whether file is loading. */
  loading: boolean;
  /** Error message to display, if any. */
  error: string | null;
  /** Markdown / HTML preview mode. */
  previewMode: "editor" | "both" | "preview";
  /** Called when the document changes (for dirty tracking). */
  onDocChanged: () => void;
  /** Called when markdown preview should update. */
  onPreviewUpdate: (html: string) => void;
  /** Editor context menu state. */
  editorMenu: { x: number; y: number } | null;
  /** Close the editor context menu. */
  onEditorMenuClose: () => void;
  /** Open the editor context menu. */
  onEditorContextMenu: (e: React.MouseEvent) => void;
  /** Pre-rendered preview HTML for markdown, or the raw source for HTML files. */
  previewHtml: string;
  /** Base URL relative assets of an HTML preview resolve against. */
  htmlBaseURL?: string | null;
  /** When set, render the file as an image via this URL instead of the text editor. */
  imageURL?: string | null;
  // Called when the <img>/<video> failed to load imageURL (e.g. its content
  // link expired), so the owner can mint a fresh one.
  onMediaError?: () => void;
  /** VCS change markers for the open file (added/modified/deleted lines vs git HEAD). */
  gitChanges?: GitLineChanges | null;
  /** The walkthrough step to show over the file, if it's the step's file. */
  walkthrough?: WalkthroughCard | null;
  /** What the walkthrough card's buttons and keys do. */
  walkthroughHandlers?: WalkthroughHandlers;
  /** Called with the selection (null when empty) as it changes. */
  onSelectionChange?: (selection: WalkthroughRange | null) => void;
  /** Asks the agent about the selected lines; the context menu offers it
   *  when set. */
  onAskAgent?: (selection: WalkthroughRange) => void;
  /** Quotes the selected lines in the chat composer, for the user to ask
   *  about; the context menu offers it when set. */
  onQuoteInChat?: (selection: WalkthroughRange) => void;
  /** Where the tab was left, restored as the file opens. */
  tabViewFor?: (pathKey: string) => TabView | undefined;
  /** Called, settled, as the tab's selection or scroll changes, and as
   *  the file closes. */
  onTabViewChange?: (pathKey: string, view: TabView) => void;
  /** The text to show the document's changes against, inline; null hides the diff. */
  compareWith?: string | null;
  /** What compareWith is, for its buttons' labels: the file on disk (default) or at HEAD. */
  compareSource?: CompareSource;
  /** How wide a tab shows and how many spaces an indent is. */
  tabSize?: number;
  /** Indent with spaces rather than a tab. */
  insertSpaces?: boolean;
  /** The file can't be edited: one in an agent's container. */
  readOnly?: boolean;
  /** Code intelligence for the file, from its language server. */
  lspExtension?: Extension | null;
  /** Go back to where the last jump left from, and forward again. */
  onNavBack?: () => void;
  onNavForward?: () => void;
}

export const CodeEditor = forwardRef<CodeEditorHandle, CodeEditorProps>(function CodeEditor(
  {
    fileContent,
    isBinary,
    binarySize,
    selectedRelPath,
    selectedPath,
    loading,
    error,
    previewMode,
    onDocChanged,
    onPreviewUpdate,
    editorMenu,
    onEditorMenuClose,
    onEditorContextMenu,
    previewHtml,
    htmlBaseURL,
    imageURL,
    onMediaError,
    gitChanges,
    walkthrough,
    walkthroughHandlers,
    onSelectionChange,
    onAskAgent,
    onQuoteInChat,
    tabViewFor,
    onTabViewChange,
    compareWith,
    compareSource = "disk",
    tabSize = 4,
    insertSpaces = true,
    readOnly = false,
    lspExtension = null,
    onNavBack,
    onNavForward,
  },
  ref,
) {
  const { colors, fontSizes } = useTheme();
  const editorRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);
  const previewRef = useRef<HTMLDivElement>(null);
  const themeCompartment = useRef(new Compartment());
  const compareCompartment = useRef(new Compartment());
  const indentCompartment = useRef(new Compartment());
  const lspCompartment = useRef(new Compartment());
  const lspExtensionRef = useRef(lspExtension);
  lspExtensionRef.current = lspExtension;
  const navRef = useRef({ back: onNavBack, forward: onNavForward });
  navRef.current = { back: onNavBack, forward: onNavForward };
  const indentRef = useRef({ tabSize, insertSpaces });
  indentRef.current = { tabSize, insertSpaces };
  // Read when the view is built: a file's view is rebuilt when another opens.
  const readOnlyRef = useRef(readOnly);
  readOnlyRef.current = readOnly;
  const compareWithRef = useRef(compareWith);
  compareWithRef.current = compareWith;
  const compareSourceRef = useRef(compareSource);
  compareSourceRef.current = compareSource;
  const scrollSyncSource = useRef<"editor" | "preview" | null>(null);
  const previewTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  // Keep stable refs so the CodeMirror update listener can use latest callbacks.
  const onDocChangedRef = useRef(onDocChanged);
  onDocChangedRef.current = onDocChanged;
  const onPreviewUpdateRef = useRef(onPreviewUpdate);
  onPreviewUpdateRef.current = onPreviewUpdate;
  const selectedRelPathRef = useRef(selectedRelPath);
  selectedRelPathRef.current = selectedRelPath;
  const gitChangesRef = useRef(gitChanges);
  gitChangesRef.current = gitChanges;
  const onSelectionChangeRef = useRef(onSelectionChange);
  onSelectionChangeRef.current = onSelectionChange;
  const tabViewForRef = useRef(tabViewFor);
  tabViewForRef.current = tabViewFor;
  const onTabViewChangeRef = useRef(onTabViewChange);
  onTabViewChangeRef.current = onTabViewChange;
  const walkthroughHandlersRef = useRef(walkthroughHandlers);
  walkthroughHandlersRef.current = walkthroughHandlers;
  // The card's handlers for the life of the component: they call the latest
  // ones given.
  const cardHandlers = useRef<WalkthroughHandlers>({
    prev: () => walkthroughHandlersRef.current?.prev(),
    next: () => walkthroughHandlersRef.current?.next(),
    close: () => walkthroughHandlersRef.current?.close(),
    ask: (range) => walkthroughHandlersRef.current?.ask(range),
    togglePlay: () => walkthroughHandlersRef.current?.togglePlay(),
    pause: () => walkthroughHandlersRef.current?.pause(),
  });

  const isMd = selectedRelPath ? isMarkdownFile(selectedRelPath) : false;
  const isHtml = selectedRelPath ? isHtmlFile(selectedRelPath) : false;
  const previewOnly = (isMd || isHtml) && previewMode === "preview";
  const htmlDoc = useMemo(() => (isHtml ? withBaseHref(previewHtml, htmlBaseURL ?? "") : ""), [isHtml, previewHtml, htmlBaseURL]);

  // Whole-document line count backing the right-side VCS overview ruler.
  const totalLines = useMemo(() => (fileContent ? fileContent.split("\n").length : 0), [fileContent]);

  // Scroll the live editor to a 1-based line (used by the overview ruler).
  const jumpToLine = useCallback((line: number) => {
    const view = viewRef.current;
    if (!view) return;
    const target = Math.max(1, Math.min(line, view.state.doc.lines));
    const info = view.state.doc.line(target);
    view.dispatch({
      selection: EditorSelection.cursor(info.from),
      effects: EditorView.scrollIntoView(info.from, { y: "center" }),
    });
    view.focus();
  }, []);

  // Expose imperative methods to the parent.
  useImperativeHandle(ref, () => ({
    getContent() {
      return viewRef.current?.state.doc.toString() ?? null;
    },
    replaceContent(content: string) {
      const view = viewRef.current;
      if (!view) return;
      // Only the span that differs, so the cursor and scroll stay put.
      const change = minimalChange(view.state.doc.toString(), content);
      if (change) view.dispatch({ changes: change, annotations: contentReplaced.of(true) });
    },
    appendNewlineIfMissing() {
      const view = viewRef.current;
      if (!view) return;
      const doc = view.state.doc.toString();
      if (doc.length > 0 && !doc.endsWith("\n")) {
        view.dispatch({ changes: { from: view.state.doc.length, insert: "\n" } });
      }
    },
    selectAll() {
      const view = viewRef.current;
      if (view) view.dispatch({ selection: { anchor: 0, head: view.state.doc.length } });
    },
    openSearch() {
      const view = viewRef.current;
      if (view) openSearchPanel(view);
    },
    getSelection() {
      const view = viewRef.current;
      if (!view) return null;
      const { from, to } = view.state.selection.main;
      return { from, to, text: view.state.sliceDoc(from, to) };
    },
    replaceSelection(text: string) {
      const view = viewRef.current;
      if (!view) return;
      const { from, to } = view.state.selection.main;
      view.dispatch({ changes: { from, to, insert: text } });
    },
    scrollToLine(line: number, endLine?: number) {
      const view = viewRef.current;
      if (!view) return;
      const total = view.state.doc.lines;
      const target = Math.max(1, Math.min(line, total));
      const lineInfo = view.state.doc.line(target);
      // A range selects its whole lines, its first one at the anchor.
      const selection = endLine && endLine > target ? EditorSelection.range(lineInfo.from, view.state.doc.line(Math.min(endLine, total)).to) : EditorSelection.cursor(lineInfo.from);
      view.dispatch({
        selection,
        effects: EditorView.scrollIntoView(selection, { y: "center" }),
      });
      view.focus();
    },
    cursorLine() {
      const view = viewRef.current;
      return view ? view.state.doc.lineAt(view.state.selection.main.head).number : null;
    },
  }));

  // Mount/update CodeMirror editor.
  useEffect(() => {
    // The previous run's cleanup has already destroyed its view.
    if (!editorRef.current || fileContent === null || isBinary) return;

    // Where this tab was left. It's tracked as it changes, not read back on
    // close: by then the view may be off the page and report no scroll.
    const tabPath = selectedPath;
    const saved = tabPath ? tabViewForRef.current?.(tabPath) : undefined;
    let tabView: TabView = saved ? clampTabView(saved, fileContent.length) : { anchor: 0, head: 0, top: 0 };
    let restoring = !!saved;
    let reportTimer: ReturnType<typeof setTimeout> | null = null;
    const reportTabView = () => {
      reportTimer = null;
      if (tabPath) onTabViewChangeRef.current?.(tabPath, tabView);
    };
    const tabViewChanged = (next: Partial<TabView>) => {
      tabView = { ...tabView, ...next };
      if (reportTimer) clearTimeout(reportTimer);
      reportTimer = setTimeout(reportTabView, 250);
    };

    const extensions = [
      lineNumbers(),
      highlightActiveLine(),
      highlightActiveLineGutter(),
      drawSelection(),
      EditorView.lineWrapping,
      bracketMatching(),
      foldGutter(),
      // VCS change stripe — rightmost gutter so it hugs the code.
      gitChangeGutterExtension,
      history(),
      search({ top: true }),
      themeCompartment.current.of([buildEditorTheme(colors, fontSizes.editor), walkthroughTheme(colors)]),
      walkthroughExtension(cardHandlers.current),
      compareCompartment.current.of(compareExtension(compareWithRef.current, compareSourceRef.current)),
      indentCompartment.current.of(indentExtension(indentRef.current.tabSize, indentRef.current.insertSpaces)),
      keymap.of([...defaultKeymap, ...historyKeymap, ...foldKeymap, ...searchKeymap, indentWithTab]),
      keymap.of(navKeymap(navRef)),
      EditorView.domEventHandlers({ mousedown: (event) => navMouse(event, navRef.current) }),
      lspCompartment.current.of(lspExtensionRef.current ?? []),
      EditorView.updateListener.of((update) => {
        if (update.selectionSet || update.docChanged) {
          onSelectionChangeRef.current?.(selectedRange(update.state));
          const { anchor, head } = update.state.selection.main;
          if (anchor !== tabView.anchor || head !== tabView.head) tabViewChanged({ anchor, head });
        }
        if (update.docChanged) {
          if (!update.transactions.some((tr) => tr.annotation(contentReplaced))) onDocChangedRef.current();
          const curRel = selectedRelPathRef.current;
          if (curRel && (isMarkdownFile(curRel) || isHtmlFile(curRel))) {
            if (previewTimerRef.current) clearTimeout(previewTimerRef.current);
            previewTimerRef.current = setTimeout(() => {
              previewTimerRef.current = null;
              onPreviewUpdateRef.current(previewSource(curRel, update.state.doc.toString()));
            }, 300);
          }
        }
      }),
    ];

    const lang = selectedRelPath ? getLangExtension(selectedRelPath, fileContent) : null;
    if (lang) extensions.push(lang);
    if (readOnlyRef.current) extensions.push(EditorState.readOnly.of(true));

    const state = EditorState.create({
      doc: fileContent,
      extensions,
      selection: saved ? EditorSelection.single(tabView.anchor, tabView.head) : undefined,
    });

    const view = new EditorView({
      state,
      parent: editorRef.current,
    });

    viewRef.current = view;

    // Seed the VCS change gutter for the freshly-mounted view.
    view.dispatch({ effects: setGitLineChanges.of(gitChangesRef.current ?? emptyGitLineChanges()) });

    // Set initial markdown / HTML preview.
    onPreviewUpdateRef.current(selectedRelPath ? previewSource(selectedRelPath, fileContent) : "");

    // Sync editor scroll -> preview.
    const scroller = editorRef.current;
    // Scroll back to the line that was at the top; the view measures the
    // lines it draws before it scrolls, so its own scroll lands on it.
    if (saved && tabView.top > 0) view.dispatch({ effects: EditorView.scrollIntoView(tabView.top, { y: "start", yMargin: 0 }) });
    // Scrolls until that one has landed are the restore's, not the user's.
    let restoreFrame = requestAnimationFrame(() => {
      restoreFrame = requestAnimationFrame(() => {
        restoring = false;
      });
    });
    const onEditorScroll = () => {
      if (!restoring) {
        // 1px down: a line ending right at the edge isn't in view.
        const top = view.lineBlockAtHeight(scroller.getBoundingClientRect().top - view.documentTop + 1).from;
        if (top !== tabView.top) tabViewChanged({ top });
      }
      if (scrollSyncSource.current === "preview") return;
      scrollSyncSource.current = "editor";
      const el = previewRef.current;
      if (el) {
        const pct = scroller.scrollTop / Math.max(1, scroller.scrollHeight - scroller.clientHeight);
        el.scrollTop = pct * (el.scrollHeight - el.clientHeight);
      }
      requestAnimationFrame(() => {
        scrollSyncSource.current = null;
      });
    };
    scroller.addEventListener("scroll", onEditorScroll);

    return () => {
      scroller.removeEventListener("scroll", onEditorScroll);
      cancelAnimationFrame(restoreFrame);
      if (reportTimer) {
        clearTimeout(reportTimer);
        reportTimer = null;
        reportTabView();
      }
      view.destroy();
      viewRef.current = null;
      onSelectionChangeRef.current?.(null);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fileContent, isBinary, selectedPath]);

  // Reconfigure CodeMirror theme when the palette changes.
  useEffect(() => {
    if (viewRef.current) {
      viewRef.current.dispatch({
        effects: themeCompartment.current.reconfigure([buildEditorTheme(colors, fontSizes.editor), walkthroughTheme(colors)]),
      });
    }
  }, [colors, fontSizes.editor]);

  // Show or hide the inline diff.
  useEffect(() => {
    viewRef.current?.dispatch({ effects: compareCompartment.current.reconfigure(compareExtension(compareWith, compareSource)) });
  }, [compareWith, compareSource]);

  // Follow the indent settings as the config changes.
  useEffect(() => {
    viewRef.current?.dispatch({ effects: indentCompartment.current.reconfigure(indentExtension(tabSize, insertSpaces)) });
  }, [tabSize, insertSpaces]);

  // Attach or drop code intelligence as its server or the config changes.
  useEffect(() => {
    viewRef.current?.dispatch({ effects: lspCompartment.current.reconfigure(lspExtension ?? []) });
  }, [lspExtension]);

  // Push VCS change markers into the live view without rebuilding it.
  useEffect(() => {
    if (viewRef.current) {
      viewRef.current.dispatch({ effects: setGitLineChanges.of(gitChanges ?? emptyGitLineChanges()) });
    }
  }, [gitChanges]);

  // Show the walkthrough's step over the file, once the file is in the view,
  // and bring it into view: the card above the step's lines.
  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    view.dispatch({ effects: setWalkthroughCard.of(walkthrough ?? null) });
    if (!walkthrough) return;
    // A card outside the viewport isn't drawn yet, so a step far down the
    // file is scrolled to first, then again with room for its card.
    let id = 0;
    const reveal = (again: boolean) => {
      // The cleanup cancels the latest frame, so a frame only runs on this
      // view, which shows the step.
      id = requestAnimationFrame(() => {
        const shown = shownWalkthroughRange(view.state)!;
        const card = view.dom.querySelector<HTMLElement>(".cm-walkthrough-card");
        view.dispatch({ effects: EditorView.scrollIntoView(view.state.doc.line(shown.start_line).from, { y: "start", yMargin: (card?.offsetHeight ?? 0) + 16 }) });
        if (!card && again) reveal(false);
      });
    };
    reveal(true);
    return () => cancelAnimationFrame(id);
  }, [walkthrough, fileContent, isBinary, selectedPath]);

  const getEditorMenuItems = (): MenuItem[] => {
    const view = viewRef.current;
    const items: MenuItem[] = [];
    const hasSelection = view ? view.state.selection.main.from !== view.state.selection.main.to : false;
    if (view && hasSelection) {
      items.push({
        label: "Copy",
        onClick: () => {
          const sel = view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to);
          navigator.clipboard.writeText(sel);
        },
      });
      items.push({
        label: "Cut",
        onClick: () => {
          const sel = view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to);
          navigator.clipboard.writeText(sel);
          view.dispatch({ changes: { from: view.state.selection.main.from, to: view.state.selection.main.to, insert: "" } });
        },
      });
    }
    const selected = view && (onAskAgent || onQuoteInChat) ? selectedRange(view.state) : null;
    if (view && selected) {
      // Both quote the whole selection, cutting it short themselves.
      const { from, to } = view.state.selection.main;
      const range = () => ({ ...selected, text: view.state.sliceDoc(from, to) });
      if (onAskAgent) items.push({ label: "Ask the agent about this", separator: true, onClick: () => onAskAgent(range()) });
      if (onQuoteInChat) items.push({ label: "Quote in chat", separator: !onAskAgent, onClick: () => onQuoteInChat(range()) });
    }
    items.push({
      label: "Select All",
      separator: hasSelection,
      onClick: () => {
        if (view) view.dispatch({ selection: { anchor: 0, head: view.state.doc.length } });
      },
    });
    items.push({
      label: "Find...",
      separator: true,
      onClick: () => {
        if (view) openSearchPanel(view);
      },
    });
    return items;
  };

  return (
    <>
      {loading && <div style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>Loading...</div>}
      {error && <div style={{ padding: 16, color: colors.error, fontSize: 13 }}>{error}</div>}
      {isBinary && !imageURL && <div style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>Binary file ({formatSize(binarySize)})</div>}
      {imageURL && isPdfPath(selectedRelPath || "") && (
        <Suspense fallback={<div style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>Loading PDF...</div>}>
          <PdfViewer url={imageURL} />
        </Suspense>
      )}
      {imageURL && !isPdfPath(selectedRelPath || "") && (
        <div
          style={{
            flex: 1,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            overflow: "auto",
            padding: 16,
            backgroundColor: colors.sidebar,
          }}
        >
          {isVideoPath(selectedRelPath || "") ? (
            <video src={imageURL} controls onError={onMediaError} style={{ maxWidth: "100%", maxHeight: "100%" }} />
          ) : (
            <img src={imageURL} alt="" onError={onMediaError} style={{ maxWidth: "100%", maxHeight: "100%", objectFit: "contain" }} />
          )}
        </div>
      )}
      {!selectedPath && !loading && <div style={{ padding: 16, color: colors.textDim, fontSize: 13 }}>Select a file</div>}
      <div style={{ flex: 1, display: fileContent !== null && !isBinary ? "flex" : "none", overflow: "hidden" }} onContextMenu={onEditorContextMenu}>
        <div
          ref={editorRef}
          style={{
            flex: 1,
            overflow: "auto",
            display: previewOnly ? "none" : undefined,
          }}
        />
        {!previewOnly && <GitChangeOverview changes={gitChanges ?? emptyGitLineChanges()} totalLines={totalLines} onJumpToLine={jumpToLine} />}
        {isMd && previewMode !== "editor" && previewHtml && (
          <>
            <div style={{ width: 1, backgroundColor: colors.border, flexShrink: 0 }} />
            <div
              ref={previewRef}
              className="readme-content"
              dangerouslySetInnerHTML={{ __html: previewHtml }}
              onScroll={() => {
                if (scrollSyncSource.current === "editor") return;
                scrollSyncSource.current = "preview";
                // Both are mounted while the preview scrolls.
                const el = previewRef.current!;
                const ed = editorRef.current!;
                const pct = el.scrollTop / Math.max(1, el.scrollHeight - el.clientHeight);
                ed.scrollTop = pct * (ed.scrollHeight - ed.clientHeight);
                requestAnimationFrame(() => {
                  scrollSyncSource.current = null;
                });
              }}
              style={{
                flex: 1,
                overflow: "auto",
                padding: "12px 16px",
                fontSize: 13,
                fontFamily: fonts.sans,
                color: colors.text,
                lineHeight: 1.7,
                backgroundColor: colors.sidebar,
              }}
            />
            <style>{buildMarkdownStyles(colors)}</style>
          </>
        )}
        {isHtml && previewMode !== "editor" && (
          <>
            {!previewOnly && <div style={{ width: 1, backgroundColor: colors.border, flexShrink: 0 }} />}
            {/* Sandboxed without allow-same-origin: page scripts run but cannot reach the app.
                Keyed by the document so each change mounts a fresh frame: Chromium can drop a
                srcdoc update that lands while the previous srcdoc is still loading, leaving the
                frame blank. The frame mounts before its file has loaded (first open) or with the
                last tab's preview (tab switch), so the file's own document is always an update. */}
            <iframe key={htmlDoc} title="HTML preview" data-testid="html-preview" sandbox="allow-scripts" srcDoc={htmlDoc} style={{ flex: 1, border: "none", backgroundColor: "#fff" }} />
          </>
        )}
      </div>
      {editorMenu && <ContextMenu x={editorMenu.x} y={editorMenu.y} items={getEditorMenuItems()} onClose={onEditorMenuClose} />}
    </>
  );
});
