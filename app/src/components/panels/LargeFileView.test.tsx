import { openSearchPanel, SearchQuery, setSearchQuery } from "@codemirror/search";
import { EditorView } from "@codemirror/view";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { type ComponentProps, StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { FileLines, LineSearch } from "../../api/files";
import type { LargeFileState } from "../../hooks/useEditorState";
import { ThemeProvider } from "../../ThemeContext";
import { LargeFileView, type SearchLines, searchSpecOf } from "./LargeFileView";
import { CHUNK_LINES, JUMP_CONTEXT } from "./largeFileWindow";

const TOTAL = 10_000;

const text = (start: number, end: number) => Array.from({ length: end - start }, (_, i) => `line ${start + i + 1}\n`).join("");

/** Reads lines of a file of total lines, each "line N". */
const fileOf = (total = TOTAL, extra: Partial<FileLines> = {}) =>
  vi.fn(async (start: number, count: number): Promise<FileLines> => {
    const end = Math.min(total, start + count);
    const from = Math.min(start, total);
    return { size: 2 * 1024 * 1024 * 1024, total_lines: total, start: from, end, text: text(from, end), ...extra };
  });

/** A read that waits until let go. */
const held = () => {
  const waiting: Array<() => void> = [];
  const read = fileOf();
  const hold = vi.fn((start: number, count: number) => new Promise<FileLines>((resolve) => waiting.push(() => void read(start, count).then(resolve))));
  return { hold, release: () => waiting.shift()!() };
};

const state = (line: number | null, seq = 1): LargeFileState => ({ pathKey: "0:big.log", line, seq });

type ExtraProps = Partial<Pick<ComponentProps<typeof LargeFileView>, "view" | "toolbar" | "onBinary">>;

const renderView = (read: ReturnType<typeof fileOf> | ReturnType<typeof held>["hold"], s = state(null), search: SearchLines = vi.fn(), extra: ExtraProps = {}) => {
  const ui = (st: LargeFileState) => (
    <ThemeProvider initialTheme="dark">
      <LargeFileView relPath="logs/big.log" state={st} read={read} search={search} {...extra} />
    </ThemeProvider>
  );
  const r = render(ui(s));
  const view = () => EditorView.findFromDOM(r.container.querySelector(".cm-editor") as HTMLElement)!;
  return { ...r, view, update: (st: LargeFileState) => r.rerender(ui(st)) };
};

const flush = () => act(async () => {});

/** The file's line (1-based) the cursor is on, by the gutter's numbering. */
const cursorFileLine = (view: EditorView) => {
  const line = view.state.doc.lineAt(view.state.selection.main.head);
  return line.text;
};

/** jsdom lays nothing out, so lines here are a uniform LINE px tall. */
const LINE = 14;

/** Scrolls the editor so lines [top, bottom] of its doc (1-based) sit on
 * screen: a pixel into the top one. */
const scrollTo = (view: EditorView, topLine: number, bottomLine: number) => {
  vi.spyOn(view, "lineBlockAtHeight").mockImplementation((h) => {
    const doc = view.state.doc;
    return view.lineBlockAt(doc.line(Math.max(1, Math.min(doc.lines, Math.floor(h / LINE) + 1))).from);
  });
  const scrolled = (topLine - 1) * LINE + 1;
  Object.defineProperty(view.scrollDOM, "clientHeight", { configurable: true, value: (bottomLine - topLine) * LINE });
  // The content, padding and all, moves up by what's scrolled.
  // A whole rect: one without a bottom makes CodeMirror's visible range NaN,
  // and it then draws every line of the window, which is slow in jsdom.
  const top = -(scrolled + view.documentPadding.top);
  const height = view.state.doc.lines * LINE;
  vi.spyOn(view.contentDOM, "getBoundingClientRect").mockReturnValue(new DOMRect(0, top, 800, height));
  fireEvent.scroll(view.scrollDOM);
};

describe("LargeFileView", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows the file's first lines and what it is", async () => {
    const read = fileOf();
    const { view } = renderView(read);
    await flush();
    expect(read).toHaveBeenCalledWith(0, CHUNK_LINES);
    expect(view().state.doc.lines).toBe(CHUNK_LINES);
    expect(view().state.doc.line(1).text).toBe("line 1");
    expect(view().state.readOnly).toBe(true);
    expect(screen.getByTestId("large-file-view").textContent).toContain("big.log · 2.0 GB · 10,000 lines · read-only, too large to edit");
    expect(screen.getByTestId("large-file-view").textContent).not.toContain("cut short");
  });

  it("numbers lines as the file does", async () => {
    const { view, container } = renderView(fileOf(), state(5000));
    await flush();
    expect(view().state.doc.line(1).text).toBe(`line ${5000 - JUMP_CONTEXT}`);
    const numbers = [...container.querySelectorAll(".cm-lineNumbers .cm-gutterElement")].map((e) => e.textContent).filter((t) => t && /^\d+$/.test(t));
    expect(numbers).toContain("5000");
    expect(cursorFileLine(view())).toBe("line 5000");
  });

  it("says when long lines were cut short", async () => {
    renderView(fileOf(TOTAL, { clipped: true }));
    await flush();
    expect(screen.getByTestId("large-file-view").textContent).toContain("long lines cut short");
  });

  it("reads the next lines near the window's end, and the lines before near its start", async () => {
    const read = fileOf();
    const { view } = renderView(read, state(5000));
    await flush();
    const first = 5000 - JUMP_CONTEXT;
    const scrolls = vi.spyOn(EditorView, "scrollIntoView");
    /** The file's line the view last scrolled to the top. */
    const topLine = () => view().state.doc.lineAt(scrolls.mock.lastCall![0] as number).text;
    // What's selected stays so as the window moves under it.
    const at = view().state.doc.lineAt(view().state.selection.main.head).from;
    act(() => view().dispatch({ selection: { anchor: at + 2, head: at + 4 } }));
    const kept = () => {
      const { from, to } = view().state.selection.main;
      expect(view().state.sliceDoc(from, to)).toBe("ne");
      expect(cursorFileLine(view())).toBe("line 5000");
    };

    scrollTo(view(), CHUNK_LINES - 60, CHUNK_LINES - 10);
    await flush();
    expect(read).toHaveBeenLastCalledWith(first - 1 + CHUNK_LINES, CHUNK_LINES);
    expect(view().state.doc.lines).toBe(2 * CHUNK_LINES);
    expect(topLine()).toBe(`line ${first + CHUNK_LINES - 61}`);
    kept();

    scrollTo(view(), 5, 50);
    await flush();
    expect(read).toHaveBeenLastCalledWith(first - 1 - CHUNK_LINES, CHUNK_LINES);
    expect(view().state.doc.line(1).text).toBe(`line ${first - CHUNK_LINES}`);
    expect(topLine()).toBe(`line ${first + 4}`);
    kept();

    // Twice more back, the selection's lines drop from the window: the
    // cursor goes to the top line.
    for (const _ of [1, 2]) {
      scrollTo(view(), 5, 50);
      await flush();
    }
    expect(view().state.doc.line(1).text).toBe("line 1");
    expect(view().state.doc.lines).toBe(first - 1);
    expect(cursorFileLine(view())).toBe(topLine());
  });

  it("keeps the top line on screen when the lines before it are longer than the window was", async () => {
    // The file's end makes a short window, then a chunk lands before it.
    const { view, container } = renderView(fileOf(), state(TOTAL - 10));
    await flush();
    expect(view().state.doc.lines).toBe(JUMP_CONTEXT + 11);
    scrollTo(view(), 1, 30);
    await flush();
    expect(view().state.doc.lines).toBe(JUMP_CONTEXT + 11 + CHUNK_LINES);
    const numbers = [...container.querySelectorAll(".cm-lineNumbers .cm-gutterElement")].map((e) => e.textContent);
    expect(numbers).toContain(String(TOTAL - 10 - JUMP_CONTEXT));
  });

  it("reads nothing more mid-window or while a read is out", async () => {
    const { hold, release } = held();
    const { view } = renderView(hold, state(5000));
    release();
    await flush();
    scrollTo(view(), 1000, 1050);
    await flush();
    expect(hold).toHaveBeenCalledTimes(1);
    scrollTo(view(), CHUNK_LINES - 60, CHUNK_LINES - 10);
    scrollTo(view(), CHUNK_LINES - 50, CHUNK_LINES - 5);
    expect(hold).toHaveBeenCalledTimes(2);
    release();
    await flush();
  });

  it("drops a read a jump overtook", async () => {
    const { hold, release } = held();
    const { view, update } = renderView(hold, state(5000));
    update(state(100, 2));
    release();
    await flush();
    expect(view().state.doc.length).toBe(0);
    release();
    await flush();
    expect(cursorFileLine(view())).toBe("line 100");
  });

  it("reads the file when mounted twice, as StrictMode does", async () => {
    const read = fileOf();
    const { container } = render(
      <StrictMode>
        <ThemeProvider initialTheme="dark">
          <LargeFileView relPath="logs/big.log" state={state(null)} read={read} search={vi.fn()} />
        </ThemeProvider>
      </StrictMode>,
    );
    await flush();
    const view = EditorView.findFromDOM(container.querySelector(".cm-editor") as HTMLElement)!;
    expect(view.state.doc.line(1).text).toBe("line 1");
  });

  it("lets a jump under way finish when the file changes on disk", async () => {
    const { hold, release } = held();
    const { view, update } = renderView(hold, state(5000));
    update(state(null, 2));
    expect(hold).toHaveBeenCalledTimes(1);
    release();
    await flush();
    expect(cursorFileLine(view())).toBe("line 5000");
  });

  it("drops an edge read a jump overtook", async () => {
    const { hold, release } = held();
    const { view, update } = renderView(hold, state(5000));
    release();
    await flush();
    scrollTo(view(), CHUNK_LINES - 60, CHUNK_LINES - 10);
    update(state(100, 2));
    release();
    await flush();
    release();
    await flush();
    expect(cursorFileLine(view())).toBe("line 100");
    expect(view().state.doc.lines).toBe(CHUNK_LINES);
  });

  it("drops reads once closed", async () => {
    const { hold, release } = held();
    const { unmount } = renderView(hold);
    unmount();
    release();
    await flush();
    expect(hold).toHaveBeenCalledTimes(1);
  });

  it("shows the file's last lines for a line past its end", async () => {
    const read = fileOf(300);
    const { view } = renderView(read, state(9000));
    await flush();
    expect(cursorFileLine(view())).toBe("line 300");
  });

  it("shows nothing for an empty file", async () => {
    const read = fileOf(0);
    const { view } = renderView(read, state(50));
    await flush();
    expect(read).toHaveBeenCalledTimes(1);
    expect(view().state.doc.length).toBe(0);
  });

  it("says a binary file is binary, and shows its lines once it turns to text", async () => {
    const read = fileOf(1, { size: 30 * 1024 * 1024, text: "", end: 0, binary: true });
    const { view, update } = renderView(read);
    await flush();
    const panel = screen.getByTestId("large-file-view");
    expect(panel.textContent).toContain("big.log · 30.0 MB");
    expect(panel.textContent).toContain("Binary file (30.0 MB)");
    expect(panel.textContent).not.toContain("lines");
    expect(screen.queryByLabelText("Go to line")).toBeNull();
    expect(screen.getByTestId("large-file-track").parentElement!.style.display).toBe("none");

    read.mockImplementation(fileOf());
    update(state(null, 2));
    await flush();
    expect(panel.textContent).not.toContain("Binary file");
    expect(screen.getByTestId("large-file-track").parentElement!.style.display).toBe("");
    expect(view().state.doc.line(1).text).toBe("line 1");
  });

  it("tells whoever shows it that the file is binary", async () => {
    const onBinary = vi.fn();
    renderView(fileOf(1, { text: "", end: 0, binary: true }), state(null), vi.fn(), { onBinary });
    await flush();
    expect(onBinary).toHaveBeenCalledTimes(1);
  });

  it("shows hex rows by their offsets, with the header's controls, and goes to a hex offset", async () => {
    const { view, container } = renderView(fileOf(), state(null), vi.fn(), { view: "hex", toolbar: <button type="button">Strings</button> });
    await flush();
    const panel = screen.getByTestId("large-file-view");
    expect(panel.textContent).toContain("big.log · 2.0 GB · 10,000 rows · read-only");
    expect(panel.textContent).not.toContain("too large to edit");
    expect(screen.getByRole("button", { name: "Strings" })).toBeTruthy();
    expect(container.querySelector(".cm-lineNumbers")).toBeNull();
    expect(screen.queryByLabelText("Go to line")).toBeNull();
    const input = screen.getByLabelText("Go to offset") as HTMLInputElement;
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.change(input, { target: { value: "0x1F4a0z" } });
    expect(input.value).toBe("1F4a0");
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();
    // 0x1f4a0 is byte 128,160, in row 8,010 (0-based).
    expect(cursorFileLine(view())).toBe("line 8011");
  });

  it("counts a binary file's strings, and says when long ones were cut short", async () => {
    const { container } = renderView(fileOf(TOTAL, { clipped: true }), state(null), vi.fn(), { view: "strings" });
    await flush();
    expect(screen.getByTestId("large-file-view").textContent).toContain("10,000 strings · read-only · long strings cut short");
    expect(screen.getByLabelText("Go to line")).toBeTruthy();
    expect(container.querySelector(".cm-lineNumbers")).not.toBeNull();
  });

  it("reads again where the view was when the file changes", async () => {
    const read = fileOf();
    const { view, update } = renderView(read, state(5000));
    await flush();
    scrollTo(view(), 1000, 1050);
    await flush();
    update(state(null, 2));
    await flush();
    // Doc line 1000 is the file's line 4800 + 999.
    expect(read).toHaveBeenLastCalledWith(5000 - JUMP_CONTEXT - 1 + 999, CHUNK_LINES);
    expect(view().state.doc.line(1).text).toBe(`line ${5000 - JUMP_CONTEXT + 999}`);
  });

  it.each([
    { name: "an Error", err: new Error("Failed to read lines: boom"), want: "Failed to read lines: boom" },
    { name: "anything else", err: "nope", want: "Failed to read lines" },
  ])("shows a failed read: $name", async ({ err, want }) => {
    renderView(vi.fn().mockRejectedValue(err));
    await flush();
    expect(screen.getByText(want)).toBeTruthy();
  });

  it.each([
    { name: "an Error", err: new Error("edge boom"), want: "edge boom" },
    { name: "anything else", err: 7, want: "Failed to read lines" },
  ])("shows a failed edge read: $name", async ({ err, want }) => {
    const read = fileOf();
    const { view } = renderView(read);
    await flush();
    read.mockRejectedValueOnce(err);
    scrollTo(view(), CHUNK_LINES - 60, CHUNK_LINES - 10);
    await flush();
    expect(screen.getByText(want)).toBeTruthy();
  });

  it("keeps a failed read a jump overtook to itself", async () => {
    let fail: (e: Error) => void = () => {};
    const read = vi.fn(() => new Promise<FileLines>((_, reject) => (fail = reject)));
    const { update } = renderView(read);
    const first = fail;
    update(state(10, 2));
    first(new Error("stale"));
    await flush();
    expect(screen.queryByText("stale")).toBeNull();
  });

  it("keeps a failed edge read a jump overtook to itself", async () => {
    const read = fileOf();
    const { view, update } = renderView(read);
    await flush();
    let fail: (e: Error) => void = () => {};
    read.mockImplementationOnce(() => new Promise<FileLines>((_, reject) => (fail = reject)));
    scrollTo(view(), CHUNK_LINES - 60, CHUNK_LINES - 10);
    update(state(10, 2));
    await flush();
    fail(new Error("stale edge"));
    await flush();
    expect(screen.queryByText("stale edge")).toBeNull();
  });

  it("goes to a line typed in", async () => {
    const read = fileOf();
    const { view } = renderView(read);
    await flush();
    const input = screen.getByLabelText("Go to line") as HTMLInputElement;
    fireEvent.change(input, { target: { value: "7a00" } });
    expect(input.value).toBe("700");
    fireEvent.keyDown(input, { key: "a" });
    expect(read).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();
    expect(cursorFileLine(view())).toBe("line 700");
    fireEvent.change(input, { target: { value: "99999" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await flush();
    expect(cursorFileLine(view())).toBe(`line ${TOTAL}`);
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(read).toHaveBeenCalledTimes(3);
    fireEvent.change(input, { target: { value: "0" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(read).toHaveBeenCalledTimes(3);
  });

  it("goes to the file's start and end from the keyboard", async () => {
    const read = fileOf();
    const { view } = renderView(read, state(5000));
    await flush();
    fireEvent.keyDown(view().contentDOM, { key: "End", ctrlKey: true });
    await flush();
    expect(cursorFileLine(view())).toBe(`line ${TOTAL}`);
    fireEvent.keyDown(view().contentDOM, { key: "Home", ctrlKey: true });
    await flush();
    expect(cursorFileLine(view())).toBe("line 1");
  });

  it("goes where the whole-file scrollbar is let go", async () => {
    const read = fileOf();
    const { view } = renderView(read);
    await flush();
    const track = screen.getByTestId("large-file-track");
    vi.spyOn(track, "getBoundingClientRect").mockReturnValue({ top: 100, height: 400 } as DOMRect);
    fireEvent.pointerMove(track, { clientY: 300 });
    fireEvent.pointerUp(track);
    expect(read).toHaveBeenCalledTimes(1);
    // Prevented, so dragging selects no text.
    expect(fireEvent.pointerDown(track, { clientY: 200, pointerId: 1 })).toBe(false);
    expect(screen.getByText("Line 2,501")).toBeTruthy();
    fireEvent.pointerMove(track, { clientY: 300, pointerId: 1 });
    expect(screen.getByText("Line 5,001")).toBeTruthy();
    expect(screen.getByTestId("large-file-thumb").style.top).toBe("48.5%");
    fireEvent.pointerUp(track, { pointerId: 1 });
    await flush();
    expect(read).toHaveBeenLastCalledWith(5000, CHUNK_LINES);
    expect(view().state.doc.line(1).text).toBe("line 5001");
    expect(screen.queryByText("Line 5,001")).toBeNull();
  });

  it("maps a track with no height to the file's start", async () => {
    const read = fileOf();
    renderView(read);
    await flush();
    const track = screen.getByTestId("large-file-track");
    fireEvent.pointerDown(track, { clientY: 200 });
    expect(screen.getByText("Line 1")).toBeTruthy();
  });

  it("ignores the scrollbar before the file is read", () => {
    const { hold } = held();
    renderView(hold);
    fireEvent.pointerDown(screen.getByTestId("large-file-track"), { clientY: 200 });
    expect(screen.queryByText(/^Line /)).toBeNull();
  });

  describe("search", () => {
    /** Opens the search panel on query, with options. */
    const query = (view: EditorView, search: string, opts: Partial<ConstructorParameters<typeof SearchQuery>[0]> = {}) => {
      act(() => {
        openSearchPanel(view);
        view.dispatch({ effects: setSearchQuery.of(new SearchQuery({ search, ...opts })) });
      });
    };
    const key = (view: EditorView, k: string, opts: { shiftKey?: boolean } = {}) => {
      const codes: Record<string, number> = { F3: 114, Enter: 13 };
      fireEvent.keyDown(view.contentDOM, { key: k, keyCode: codes[k], ...opts });
    };
    const field = (container: HTMLElement) => container.querySelector<HTMLInputElement>(".cm-search input[name=search]")!;
    const button = (container: HTMLElement, name: string) => container.querySelector<HTMLButtonElement>(`.cm-search button[name=${name}]`)!;
    const selected = (view: EditorView) => view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to);
    const status = () => screen.queryByTestId("large-file-search-status")?.textContent ?? null;
    const answer = (got: Partial<LineSearch>) => vi.fn<SearchLines>(async () => ({ found: false, line: 0, total_lines: TOTAL, ...got }));

    it("finds in the loaded lines first, by keys and the panel's buttons", async () => {
      const search = answer({});
      const { view, container } = renderView(fileOf(), state(null), search);
      await flush();
      query(view(), "LINE 3");
      key(view(), "F3");
      expect(selected(view())).toBe("line 3");
      expect(cursorFileLine(view())).toBe("line 3");
      fireEvent.click(button(container, "next"));
      expect(cursorFileLine(view())).toBe("line 30");
      fireEvent.click(button(container, "prev"));
      expect(cursorFileLine(view())).toBe("line 3");
      // The panel's other buttons are its own.
      fireEvent.click(button(container, "close"));
      expect(container.querySelector(".cm-search")).toBeNull();
      expect(search).not.toHaveBeenCalled();
      expect(status()).toBeNull();
    });

    it("hides the panel's all, which would select only the loaded lines' matches", async () => {
      const { view, container } = renderView(fileOf());
      await flush();
      query(view(), "line");
      expect(getComputedStyle(button(container, "select")).display).toBe("none");
    });

    it("asks the daemon past the loaded lines, and selects what it found", async () => {
      const search = answer({ found: true, line: 8999 });
      const { view, container } = renderView(fileOf(), state(null), search);
      await flush();
      query(view(), "Line 9000", { caseSensitive: false, wholeWord: true });
      field(container).focus();
      fireEvent.keyDown(field(container), { key: "Enter", keyCode: 13 });
      expect(status()).toBe("Searching…");
      await flush();
      expect(search).toHaveBeenCalledWith({ query: "Line 9000", regexp: false, caseSensitive: false, wholeWord: true }, CHUNK_LINES, false, 0);
      expect(selected(view())).toBe("line 9000");
      expect(cursorFileLine(view())).toBe("line 9000");
      expect(status()).toBeNull();
      // The field keeps the focus, to search again.
      expect(document.activeElement).toBe(field(container));
    });

    it("searches back from the loaded lines' start, and says when it went round", async () => {
      const search = answer({ found: true, line: 9989, wrapped: true });
      const { view, container } = renderView(fileOf(), state(5000), search);
      await flush();
      query(view(), "zzz");
      field(container).focus();
      fireEvent.keyDown(field(container), { key: "Enter", keyCode: 13, shiftKey: true });
      await flush();
      expect(search).toHaveBeenCalledWith(expect.objectContaining({ query: "zzz" }), 5000 - 1 - JUMP_CONTEXT - 1, true, 0);
      // The editor finds no "zzz" on the line: its start.
      expect(cursorFileLine(view())).toBe("line 9990");
      expect(selected(view())).toBe("");
      expect(status()).toBe("Search wrapped");
    });

    it("says it went round going forward, too, and from the window's end past the file's", async () => {
      const search = answer({ found: true, line: 3 });
      const { view } = renderView(fileOf(), state(TOTAL - 10), search);
      await flush();
      query(view(), "line 4", { regexp: true });
      key(view(), "F3");
      await flush();
      expect(search).toHaveBeenCalledWith(expect.objectContaining({ query: "line 4", regexp: true }), 0, false, 0);
      expect(selected(view())).toBe("line 4");
      expect(status()).toBe("Search wrapped");
    });

    it("says when nothing matches, and clears that on a find", async () => {
      const search = answer({});
      const { view, container } = renderView(fileOf(), state(null), search);
      await flush();
      query(view(), "nowhere");
      fireEvent.click(button(container, "prev"));
      await flush();
      expect(search).toHaveBeenCalledWith(expect.anything(), TOTAL - 1, true, 0);
      expect(status()).toBe("No matches");
      query(view(), "line 5");
      key(view(), "F3");
      expect(status()).toBeNull();
    });

    it("goes to where a search ran out of time, to go on from there", async () => {
      const { view } = renderView(fileOf(), state(null), answer({ stopped: true, stopped_at: 7000 }));
      await flush();
      query(view(), "nowhere");
      key(view(), "F3");
      await flush();
      expect(status()).toBe("Search stopped at line 7,001");
      expect(cursorFileLine(view())).toBe("line 7001");
    });

    it("takes a search stopped at the start as line 1", async () => {
      const { view } = renderView(fileOf(), state(5000), answer({ stopped: true }));
      await flush();
      query(view(), "nowhere");
      key(view(), "F3", { shiftKey: true });
      await flush();
      expect(status()).toBe("Search stopped at line 1");
      expect(cursorFileLine(view())).toBe("line 1");
    });

    it("shows a failed search", async () => {
      const { view } = renderView(fileOf(), state(null), vi.fn<SearchLines>().mockRejectedValueOnce(new Error("Search failed: invalid query")).mockRejectedValueOnce("odd"));
      await flush();
      query(view(), "nowhere");
      key(view(), "F3");
      await flush();
      expect(screen.getByText("Search failed: invalid query")).toBeTruthy();
      expect(status()).toBeNull();
      key(view(), "F3");
      await flush();
      expect(screen.getByText("Search failed")).toBeTruthy();
    });

    it("searches once at a time, and not for nothing or with nothing read", async () => {
      let done: (got: LineSearch) => void = () => {};
      const search = vi.fn<SearchLines>(() => new Promise((resolve) => (done = resolve)));
      const { view, container } = renderView(fileOf(), state(null), search);
      await flush();
      query(view(), "");
      key(view(), "F3");
      query(view(), "nowhere");
      key(view(), "F3");
      key(view(), "F3");
      expect(search).toHaveBeenCalledTimes(1);
      // Enter elsewhere in the panel is the panel's.
      const caseBox = container.querySelector<HTMLInputElement>(".cm-search input[name=case]")!;
      caseBox.focus();
      fireEvent.keyDown(caseBox, { key: "Enter", keyCode: 13 });
      await act(async () => done({ found: false, line: 0, total_lines: TOTAL }));
      expect(search).toHaveBeenCalledTimes(1);

      const empty = renderView(fileOf(0), state(null), search);
      await flush();
      query(empty.view(), "nowhere");
      key(empty.view(), "F3");
      expect(search).toHaveBeenCalledTimes(1);
    });

    it("skips empty matches at the cursor", async () => {
      const { view } = renderView(fileOf());
      await flush();
      query(view(), "^", { regexp: true });
      key(view(), "F3");
      expect(view().state.selection.main.head).toBe(view().state.doc.line(2).from);
      key(view(), "F3", { shiftKey: true });
      expect(view().state.selection.main.head).toBe(0);
    });

    it("drops what it found once a jump overtook it, or the view closed", async () => {
      const { hold, release } = held();
      const search = answer({ found: true, line: 8999 });
      const { view, update, unmount } = renderView(hold, state(null), search);
      release();
      await flush();
      query(view(), "line 9000");
      key(view(), "F3");
      await flush();
      update(state(100, 2));
      release();
      release();
      await flush();
      expect(cursorFileLine(view())).toBe("line 100");

      key(view(), "F3");
      unmount();
      await flush();
      expect(search).toHaveBeenCalledTimes(2);
    });
  });

  describe("search in hex rows", () => {
    const query = (view: EditorView, search: string) => {
      act(() => {
        openSearchPanel(view);
        view.dispatch({ effects: setSearchQuery.of(new SearchQuery({ search })) });
      });
    };
    const press = (view: EditorView, shiftKey = false) => fireEvent.keyDown(view.contentDOM, { key: "F3", keyCode: 114, shiftKey });
    const status = () => screen.queryByTestId("large-file-search-status")?.textContent ?? null;
    const selected = (view: EditorView) => view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to);

    it("asks the daemon from the selection, never the loaded rows, and selects the match's bytes", async () => {
      const search = vi.fn<SearchLines>(async () => ({ found: true, line: 8999, wrapped: true, total_lines: TOTAL, range: [5, 99] }));
      const { view } = renderView(fileOf(), state(null), search, { view: "hex" });
      await flush();
      // "line" is in the loaded rows, but they hold offsets too.
      query(view(), "line");
      act(() => view().dispatch({ selection: { anchor: view().state.doc.line(3).from + 2, head: view().state.doc.line(3).from + 4 } }));
      press(view());
      await flush();
      expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: "line" }), 2, false, 4);
      // The range ends at the row's end.
      expect(selected(view())).toBe("9000");
      expect(status()).toBe("Search wrapped");

      search.mockResolvedValueOnce({ found: true, line: 8990, total_lines: TOTAL, range: [0, 4] });
      press(view(), true);
      await flush();
      expect(search).toHaveBeenLastCalledWith(expect.anything(), 8999, true, 5);
      expect(selected(view())).toBe("line");
      expect(status()).toBeNull();
    });

    it("says where it stopped, and puts the cursor there to go on", async () => {
      const search = vi.fn<SearchLines>(async () => ({ found: false, stopped: true, stopped_at: 50, line: 50, total_lines: TOTAL, range: [2, 2] }));
      const { view } = renderView(fileOf(), state(null), search, { view: "hex" });
      await flush();
      query(view(), "zz");
      press(view());
      await flush();
      expect(status()).toBe("Search stopped at row 51");
      const { head } = view().state.selection.main;
      const line = view().state.doc.lineAt(head);
      expect(line.text).toBe("line 51");
      expect(head - line.from).toBe(2);
      expect(selected(view())).toBe("");
    });
  });

  it("sends the daemon the panel's query as it means it", () => {
    const spec = (search: string, opts: Partial<ConstructorParameters<typeof SearchQuery>[0]> = {}) => searchSpecOf(new SearchQuery({ search, ...opts })).query;
    expect(spec("a\\tb\\nc\\rd\\\\e\\x")).toBe("a\tb\nc\rd\\e\\x");
    expect(spec("a\\tb", { literal: true })).toBe("a\\tb");
    expect(spec("a\\tb", { regexp: true })).toBe("a\\tb");
  });
});
