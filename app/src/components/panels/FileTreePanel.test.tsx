import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchGitStatus, type GitMark } from "../../api/files";
import { DEFAULT_EDITOR_CONFIG, type FileEntry, type FileSearchResult, type GrepResult, grepFiles, type RootEntry, searchFiles } from "../../api/loopApi";
import type { EditorStateApi } from "../../hooks/useEditorState";
import { TREE_SCROLL_KEY } from "../../hooks/useTreeScroll";
import { ThemeProvider } from "../../ThemeContext";
import { darkColors } from "../../theme";
import { FileTreePanel } from "./FileTreePanel";
import { readDroppedItems, TREE_DRAG_TYPE, uploadDropped } from "./fileTreeDrop";
import { registerShell } from "./shellDir";

vi.mock("../../api/loopApi", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/loopApi")>()),
  searchFiles: vi.fn(),
  grepFiles: vi.fn(),
  fetchReadme: vi.fn(() => new Promise(() => {})),
}));

vi.mock("../../api/files", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/files")>()),
  fetchGitStatus: vi.fn(() => Promise.resolve({})),
}));

vi.mock("./fileTreeDrop", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./fileTreeDrop")>()),
  readDroppedItems: vi.fn(),
  uploadDropped: vi.fn(),
}));

const css = (color: string) => {
  const el = document.createElement("div");
  el.style.color = color;
  return el.style.color;
};

const roots: RootEntry[] = [
  { index: 0, path: "/w/app", display_path: "~/w/app", name: "app" },
  { index: 1, path: "/w/lib", name: "lib" },
];

const tree = new Map<string, FileEntry[]>([
  [
    "0:",
    [
      { name: "src", type: "dir" },
      { name: "main.go", type: "file" },
    ],
  ],
  ["0:src", [{ name: "a.ts", type: "file" }]],
]);

type Api = EditorStateApi & { [K in keyof EditorStateApi]: EditorStateApi[K] };

const makeState = (overrides: Partial<EditorStateApi> = {}): Api =>
  ({
    roots,
    expandedDirs: new Set(["0:"]),
    dirContents: tree,
    selectedDir: "0:",
    selectedPath: null,
    previewTab: null,
    loadDir: vi.fn(() => Promise.resolve()),
    refreshTree: vi.fn(() => Promise.resolve()),
    showTree: vi.fn(),
    toggleDir: vi.fn(),
    collapseAll: vi.fn(),
    revealDir: vi.fn(),
    revealRequest: null,
    treeLoaded: true,
    setSelectedDir: vi.fn(),
    addExtraDir: vi.fn(() => Promise.resolve()),
    handleCreateFile: vi.fn(),
    handleDeleteFilePath: vi.fn(),
    handleCreateDirPath: vi.fn(),
    handleDeleteDirPath: vi.fn(),
    handleRenamePath: vi.fn(() => Promise.resolve()),
    handleCopyPath: vi.fn(() => Promise.resolve("0:src/main copy.go")),
    openFile: vi.fn(),
    openFileAtLine: vi.fn(),
    promoteFile: vi.fn(),
    editorConfig: { ...DEFAULT_EDITOR_CONFIG, follow_active_file: false },
    ...overrides,
  }) as unknown as Api;

const ui = (state: Api, channelId = "ch", dirPath = "/w/app") => (
  <ThemeProvider initialTheme="dark">
    <FileTreePanel channelId={channelId} dirPath={dirPath} branch="main" editorState={state} onClose={() => {}} />
  </ThemeProvider>
);

const mount = (overrides: Partial<EditorStateApi> = {}, channelId = "ch", dirPath = "/w/app") => {
  const state = makeState(overrides);
  const r = render(ui(state, channelId, dirPath));
  return { state, rerender: (next: Api, ch = channelId) => r.rerender(ui(next, ch, dirPath)) };
};

const row = (path: string) => document.querySelector<HTMLElement>(`[data-testid="file-tree-entry"][data-path="${path}"]`)!;
const rootRow = (index: number) => document.querySelector<HTMLElement>(`[data-testid="file-tree-root"][data-root="${index}"]`)!;
const search = () => screen.getByTestId("file-tree-search") as HTMLInputElement;
const menuItem = (label: string) => within(screen.getByTestId("context-menu")).getByRole("menuitem", { name: new RegExp(`^${label}($|[^ ])`) });
const menuLabels = () =>
  within(screen.getByTestId("context-menu"))
    .getAllByRole("menuitem")
    .map((b) => b.dataset.label);

const hit = (over: Partial<FileSearchResult> = {}): FileSearchResult => ({ root_index: 0, rel_path: "src/a.ts", name: "a.ts", ...over });

describe("FileTreePanel", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(searchFiles).mockReset();
    vi.mocked(grepFiles).mockReset();
    vi.mocked(fetchGitStatus).mockReset().mockResolvedValue({});
    vi.mocked(readDroppedItems).mockReset();
    vi.mocked(uploadDropped).mockReset();
  });
  afterEach(() => {
    vi.restoreAllMocks();
    delete (window as { loopAPI?: unknown }).loopAPI;
  });

  describe("the tree", () => {
    it("shows the tree on mount and lists the roots with the first one's entries", () => {
      const { state } = mount();
      expect(state.showTree).toHaveBeenCalled();
      expect(screen.getAllByTestId("file-tree-root").map((r) => r.textContent)).toEqual(["app", "lib"]);
      expect(rootRow(0).getAttribute("aria-expanded")).toBe("true");
      expect(rootRow(1).getAttribute("aria-expanded")).toBe("false");
      expect(screen.getAllByTestId("file-tree-entry").map((r) => r.dataset.path)).toEqual(["0:src", "0:main.go"]);
    });

    it("shows a cut-off root name in full on hover", () => {
      mount();
      const row = rootRow(0);
      const pane = row.closest<HTMLElement>('[style*="overflow: auto"]')!;
      Object.defineProperty(pane, "clientWidth", { configurable: true, value: 20 });
      vi.spyOn(pane, "getBoundingClientRect").mockReturnValue({ left: 0 } as DOMRect);
      vi.spyOn(row, "getBoundingClientRect").mockReturnValue({ left: 0, right: 200 } as DOMRect);
      vi.useFakeTimers();
      try {
        fireEvent.mouseEnter(row.parentElement!);
        act(() => vi.advanceTimersByTime(250));
        expect(screen.getByRole("tooltip").textContent).toBe("app");
      } finally {
        vi.useRealTimers();
      }
    });

    it("shows the channel's directory as the root before the roots load", () => {
      mount({ roots: [] });
      expect(rootRow(0).textContent).toBe("app");
    });

    it("names a fallback root after the whole path when it has no last segment", () => {
      mount({ roots: [] }, "ch", "/");
      expect(rootRow(0).textContent).toBe("/");
    });

    it("shows an expanded root that isn't loaded yet as empty", () => {
      mount({ expandedDirs: new Set(["1:"]) });
      expect(screen.queryAllByTestId("file-tree-entry")).toHaveLength(0);
    });

    it("collapses an expanded root on click", () => {
      const { state } = mount();
      fireEvent.click(rootRow(0));
      expect(state.setSelectedDir).toHaveBeenCalledWith("0:");
      expect(state.toggleDir).toHaveBeenCalledWith("0:");
      expect(state.loadDir).not.toHaveBeenCalled();
    });

    it("expands a collapsed root on click and loads it once", () => {
      const { state, rerender } = mount();
      fireEvent.click(rootRow(1));
      expect(state.toggleDir).toHaveBeenCalledWith("1:");
      expect(state.loadDir).toHaveBeenCalledExactlyOnceWith(".", 1);
      const loaded = makeState({ expandedDirs: new Set(), dirContents: new Map([["1:", []]]) });
      rerender(loaded);
      fireEvent.click(rootRow(1));
      expect(loaded.toggleDir).toHaveBeenCalledWith("1:");
      expect(loaded.loadDir).not.toHaveBeenCalled();
    });

    it("highlights an unselected root on hover only", () => {
      mount({ selectedDir: "0:src" });
      fireEvent.mouseEnter(rootRow(0));
      const hover = document.createElement("div");
      hover.style.backgroundColor = darkColors.hoverBg;
      expect(rootRow(0).style.backgroundColor).toBe(hover.style.backgroundColor);
      fireEvent.mouseLeave(rootRow(0));
      expect(rootRow(0).style.backgroundColor).toBe("transparent");
    });

    it("keeps the selected root's highlight on hover", () => {
      mount();
      const before = rootRow(0).style.backgroundColor;
      fireEvent.mouseEnter(rootRow(0));
      fireEvent.mouseLeave(rootRow(0));
      expect(rootRow(0).style.backgroundColor).toBe(before);
    });

    it("selects and toggles a directory, opens a file on click and keeps it on double-click", () => {
      const { state } = mount();
      fireEvent.click(row("0:src"));
      expect(state.setSelectedDir).toHaveBeenCalledWith("0:src");
      expect(state.toggleDir).toHaveBeenCalledWith("0:src");
      fireEvent.click(row("0:main.go"));
      expect(state.openFile).toHaveBeenCalledWith("0:main.go");
      fireEvent.doubleClick(row("0:main.go"));
      expect(state.promoteFile).toHaveBeenCalledWith("0:main.go");
    });

    it("refreshes the tree", () => {
      const { state } = mount();
      const refresh = screen.getByRole("button", { name: "Refresh files" });
      fireEvent.mouseEnter(refresh);
      expect(refresh.style.color).toBe(css(darkColors.textLight));
      fireEvent.mouseLeave(refresh);
      expect(refresh.style.color).toBe(css(darkColors.textDim));
      fireEvent.click(refresh);
      expect(state.refreshTree).toHaveBeenCalled();
    });
  });

  describe("follow active file", () => {
    it("reveals the active file's directory and scrolls to it when on", () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { state } = mount({ editorConfig: DEFAULT_EDITOR_CONFIG, selectedPath: "0:main.go" });
      expect(state.revealDir).toHaveBeenCalledWith("0:");
      expect(scroll).toHaveBeenCalledWith({ block: "nearest" });
      expect(scroll.mock.contexts[0]).toBe(row("0:main.go"));
      expect(screen.getByTestId("file-tree-auto-reveal").getAttribute("aria-pressed")).toBe("true");
    });

    it("leaves a restored tree as it was until the active tab changes", () => {
      const { state, rerender } = mount({ editorConfig: DEFAULT_EDITOR_CONFIG, selectedPath: "0:main.go", treeRestored: true });
      expect(state.revealDir).not.toHaveBeenCalled();
      rerender(makeState({ ...state, selectedPath: "0:src/a.ts" }));
      expect(state.revealDir).toHaveBeenCalledWith("0:src");
    });

    it("brings a restored tree back with the active file in view, once its folders load", () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      localStorage.setItem(TREE_SCROLL_KEY, JSON.stringify({ ch: 340 }));
      const back = { editorConfig: DEFAULT_EDITOR_CONFIG, selectedPath: "0:main.go", treeRestored: true };
      const { rerender } = mount({ ...back, treeLoaded: false });
      expect(scroll).not.toHaveBeenCalled();
      rerender(makeState(back));
      expect(screen.getByTestId("file-tree-scroll").scrollTop).toBe(340);
      expect(scroll.mock.contexts).toEqual([row("0:main.go")]);
    });

    it("leaves the tree alone when off", () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { state } = mount({ selectedPath: "0:main.go" });
      expect(state.revealDir).not.toHaveBeenCalled();
      expect(scroll).not.toHaveBeenCalled();
    });

    it("waits for the revealed file to show before scrolling to it", () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { rerender } = mount({ editorConfig: DEFAULT_EDITOR_CONFIG, selectedPath: "0:src/a.ts" });
      expect(scroll).not.toHaveBeenCalled();
      rerender(makeState({ editorConfig: DEFAULT_EDITOR_CONFIG, selectedPath: "0:src/a.ts", expandedDirs: new Set(["0:", "0:src"]) }));
      expect(scroll.mock.contexts[0]).toBe(row("0:src/a.ts"));
    });

    it("stores the channel's choice against the config, and forgets it when it matches again", () => {
      mount();
      const toggle = screen.getByTestId("file-tree-auto-reveal");
      expect(toggle.dataset.followSource).toBe("default");
      fireEvent.mouseEnter(toggle);
      expect(toggle.style.color).toBe(css(darkColors.textLight));
      fireEvent.mouseLeave(toggle);
      expect(toggle.style.color).toBe(css(darkColors.textDim));
      fireEvent.click(toggle);
      expect(localStorage.getItem("loop.editor.followActive.ch")).toBe("1");
      expect(toggle.getAttribute("aria-pressed")).toBe("true");
      expect(toggle.dataset.followSource).toBe("channel");
      // On, the hover leaves its active colour alone.
      fireEvent.mouseEnter(toggle);
      fireEvent.mouseLeave(toggle);
      expect(toggle.style.color).toBe(css(darkColors.active));
      fireEvent.click(toggle);
      expect(localStorage.getItem("loop.editor.followActive.ch")).toBeNull();
      expect(toggle.getAttribute("aria-pressed")).toBe("false");
    });

    it("reads another channel's stored choice after the channel changes", () => {
      localStorage.setItem("loop.editor.followActive.other", "1");
      const { rerender } = mount();
      expect(screen.getByTestId("file-tree-auto-reveal").getAttribute("aria-pressed")).toBe("false");
      rerender(makeState(), "other");
      expect(screen.getByTestId("file-tree-auto-reveal").getAttribute("aria-pressed")).toBe("true");
    });
  });

  describe("reveal from a tab", () => {
    it("closes the search and scrolls to the file", async () => {
      vi.mocked(searchFiles).mockResolvedValue([hit()]);
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { rerender } = mount();
      fireEvent.change(search(), { target: { value: "a" } });
      await screen.findByTestId("file-search-result");
      rerender(makeState({ revealRequest: { path: "0:main.go", seq: 1 } }));
      expect(search().value).toBe("");
      await waitFor(() => expect(scroll.mock.contexts).toContain(row("0:main.go")));
    });
  });

  describe("new files and directories", () => {
    it("starts a new file in the selected directory and creates it on Enter", () => {
      const { state } = mount({ selectedDir: "0:src" });
      const add = screen.getByRole("button", { name: "New file" });
      fireEvent.mouseEnter(add);
      expect(add.style.color).toBe(css(darkColors.textLight));
      fireEvent.mouseLeave(add);
      expect(add.style.color).toBe(css(darkColors.textDim));
      fireEvent.click(add);
      const input = screen.getByPlaceholderText("path/to/file.ext") as HTMLInputElement;
      expect(input.value).toBe("src/");
      fireEvent.change(input, { target: { value: "src/b.ts" } });
      fireEvent.keyDown(input, { key: "Enter" });
      expect(state.handleCreateFile).toHaveBeenCalledWith("src/b.ts");
      expect(screen.queryByPlaceholderText("path/to/file.ext")).toBeNull();
    });

    it("starts a new file at a root with an empty name, and drops it on Escape or blur", () => {
      const { state } = mount();
      fireEvent.click(screen.getByRole("button", { name: "New file" }));
      const input = screen.getByPlaceholderText("path/to/file.ext") as HTMLInputElement;
      expect(input.value).toBe("");
      fireEvent.keyDown(input, { key: "a" });
      fireEvent.keyDown(input, { key: "Escape" });
      expect(screen.queryByPlaceholderText("path/to/file.ext")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "New file" }));
      fireEvent.blur(screen.getByPlaceholderText("path/to/file.ext"));
      expect(screen.queryByPlaceholderText("path/to/file.ext")).toBeNull();
      expect(state.handleCreateFile).not.toHaveBeenCalled();
    });

    it("creates a directory from a directory's menu, and drops one on Escape or blur", () => {
      const { state } = mount();
      fireEvent.contextMenu(row("0:src"));
      fireEvent.click(menuItem("New directory here"));
      const input = screen.getByPlaceholderText("path/to/directory") as HTMLInputElement;
      expect(input.value).toBe("src/");
      fireEvent.change(input, { target: { value: "src/x" } });
      fireEvent.keyDown(input, { key: "a" });
      fireEvent.keyDown(input, { key: "Enter" });
      expect(state.handleCreateDirPath).toHaveBeenCalledWith("src/x");
      fireEvent.contextMenu(rootRow(0));
      fireEvent.click(menuItem("New directory here"));
      expect((screen.getByPlaceholderText("path/to/directory") as HTMLInputElement).value).toBe("");
      fireEvent.keyDown(screen.getByPlaceholderText("path/to/directory"), { key: "Escape" });
      expect(screen.queryByPlaceholderText("path/to/directory")).toBeNull();
      fireEvent.contextMenu(row("0:src"));
      fireEvent.click(menuItem("New directory here"));
      fireEvent.blur(screen.getByPlaceholderText("path/to/directory"));
      expect(screen.queryByPlaceholderText("path/to/directory")).toBeNull();
    });

    it("starts a new file from a directory's menu", () => {
      mount();
      fireEvent.contextMenu(row("0:src"));
      fireEvent.click(menuItem("New file here"));
      expect((screen.getByPlaceholderText("path/to/file.ext") as HTMLInputElement).value).toBe("src/");
    });

    it.each([
      ["New file here", "path/to/file.ext"],
      ["New directory here", "path/to/directory"],
    ])("keeps the %s input open and focused after the menu closes", (label, placeholder) => {
      mount();
      // A right-click focuses the row first, so the menu has a trigger to refocus.
      row("0:src").focus();
      fireEvent.contextMenu(row("0:src"));
      fireEvent.click(menuItem(label));
      expect(screen.queryByTestId("context-menu")).toBeNull();
      expect(document.activeElement).toBe(screen.getByPlaceholderText(placeholder));
    });
  });

  describe("add directory", () => {
    it("is offered only in the desktop app", () => {
      mount();
      expect(screen.queryByRole("button", { name: "Add directory" })).toBeNull();
    });

    it("adds the picked directory and does nothing when the dialog is cancelled", async () => {
      const showOpenDirectoryDialog = vi.fn().mockResolvedValueOnce(null).mockResolvedValueOnce("/w/extra");
      window.loopAPI = { showOpenDirectoryDialog } as unknown as typeof window.loopAPI;
      const { state } = mount();
      const add = screen.getByRole("button", { name: "Add directory" });
      fireEvent.mouseEnter(add);
      expect(add.style.color).toBe(css(darkColors.textLight));
      fireEvent.mouseLeave(add);
      expect(add.style.color).toBe(css(darkColors.textDim));
      await act(async () => fireEvent.click(add));
      expect(state.addExtraDir).not.toHaveBeenCalled();
      await act(async () => fireEvent.click(add));
      expect(state.addExtraDir).toHaveBeenCalledWith("/w/extra");
      expect(screen.queryByTestId("file-tree-error")).toBeNull();
    });

    it.each([
      ["its message", new Error("not a directory"), "not a directory"],
      ["a fallback", "nope", "Failed to add directory"],
    ])("shows %s when adding fails", async (_name, err, want) => {
      window.loopAPI = { showOpenDirectoryDialog: vi.fn().mockResolvedValue("/w/x") } as unknown as typeof window.loopAPI;
      mount({ addExtraDir: vi.fn(() => Promise.reject(err)) });
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Add directory" })));
      expect(screen.getByTestId("file-tree-error").textContent).toBe(want);
    });
  });

  describe("name search", () => {
    const typeQuery = async (q: string, results: FileSearchResult[]) => {
      vi.mocked(searchFiles).mockResolvedValue(results);
      fireEvent.change(search(), { target: { value: q } });
      if (results.length) await screen.findAllByTestId("file-search-result");
      else await screen.findByText("Nothing matches");
    };
    const resultRows = () => screen.getAllByTestId("file-search-result");

    it("lists matches in place of the tree, with where they live", async () => {
      mount({ selectedPath: "0:src/a.ts" });
      await typeQuery("a", [hit(), hit({ root_index: 1, rel_path: "pkg", name: "pkg", is_dir: true })]);
      expect(searchFiles).toHaveBeenCalledWith("ch", "a", 50, true);
      expect(screen.queryAllByTestId("file-tree-root")).toHaveLength(0);
      expect(resultRows().map((r) => r.textContent)).toEqual(["a.tsapp/src", "pkg/lib"]);
      expect(resultRows()[0]!.style.background).toBe(css(darkColors.selectedBg).replace("color", "background"));
    });

    it("says when nothing matches", async () => {
      mount();
      await typeQuery("zzz", []);
      expect(screen.getByText("Nothing matches")).toBeTruthy();
    });

    it("moves the selection with the arrows and hover, and opens it on Enter", async () => {
      const { state } = mount();
      await typeQuery("a", [hit(), hit({ rel_path: "b.ts", name: "b.ts" })]);
      expect(resultRows()[0]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(search(), { key: "ArrowDown" });
      expect(resultRows()[1]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(search(), { key: "Enter" });
      expect(state.openFile).toHaveBeenCalledWith("0:b.ts");
      fireEvent.mouseEnter(resultRows()[0]!);
      fireEvent.keyDown(search(), { key: "Enter", metaKey: true });
      expect(state.promoteFile).toHaveBeenCalledWith("0:src/a.ts");
      fireEvent.keyDown(search(), { key: "Enter", ctrlKey: true });
      expect(state.promoteFile).toHaveBeenCalledTimes(2);
    });

    it("opens a match on click and keeps it on double-click", async () => {
      const { state } = mount();
      await typeQuery("a", [hit()]);
      fireEvent.click(resultRows()[0]!);
      expect(state.openFile).toHaveBeenCalledWith("0:src/a.ts");
      fireEvent.doubleClick(resultRows()[0]!);
      expect(state.promoteFile).toHaveBeenCalledWith("0:src/a.ts");
    });

    it("opens a directory in the tree, closing the search onto it", async () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { state } = mount();
      await typeQuery("src", [hit({ rel_path: "src", name: "src", is_dir: true })]);
      fireEvent.click(resultRows()[0]!);
      expect(state.revealDir).toHaveBeenCalledWith("0:src");
      expect(search().value).toBe("");
      await waitFor(() => expect(scroll.mock.contexts).toContain(row("0:src")));
    });

    it("does nothing on Enter or arrows without results", async () => {
      const { state } = mount();
      fireEvent.keyDown(search(), { key: "ArrowDown" });
      fireEvent.keyDown(search(), { key: "Enter" });
      await typeQuery("zzz", []);
      fireEvent.keyDown(search(), { key: "Enter" });
      expect(state.openFile).not.toHaveBeenCalled();
      expect(state.promoteFile).not.toHaveBeenCalled();
    });

    it("clears the query on Escape, and lets Escape through when it's empty", async () => {
      const outer = vi.fn();
      document.addEventListener("keydown", outer);
      try {
        mount();
        await typeQuery("a", [hit()]);
        fireEvent.keyDown(search(), { key: "Escape" });
        expect(search().value).toBe("");
        expect(outer).not.toHaveBeenCalled();
        fireEvent.keyDown(search(), { key: "Escape" });
        expect(outer).toHaveBeenCalledTimes(1);
      } finally {
        document.removeEventListener("keydown", outer);
      }
    });

    it("opens a match's menu", async () => {
      mount();
      await typeQuery("a", [hit({ rel_path: ".", name: ".", is_dir: true }), hit()]);
      fireEvent.contextMenu(resultRows()[0]!);
      // "." is the root itself: no Copy, Rename or Delete.
      expect(menuLabels()).toEqual(["Copy relative path", "Copy absolute path", "Open host terminal here", "Open Docker terminal here", "New file here", "New directory here"]);
      fireEvent.click(menuItem("New file here"));
      expect((screen.getByPlaceholderText("path/to/file.ext") as HTMLInputElement).value).toBe("");
      fireEvent.contextMenu(resultRows()[1]!);
      expect(menuLabels()).toContain("Rename");
    });
  });

  describe("content search", () => {
    const result = (over: Partial<GrepResult> = {}): GrepResult => ({
      files: [
        {
          root_index: 0,
          rel_path: "src/a.ts",
          matches: [
            { line: 3, column: 5, length: 3, text: "    foo bar" },
            { line: 9, column: 1, length: 3, text: "foo" },
          ],
        },
        { root_index: 1, rel_path: "b.go", matches: [{ line: 1, column: 1, length: 3, text: "foo()" }] },
      ],
      truncated: false,
      engine: "ripgrep",
      ...over,
    });
    const contentOn = () => fireEvent.click(screen.getByTestId("file-tree-search-contents"));
    const matches = () => screen.getAllByTestId("content-search-match");

    it("switches the search to file contents with its own options", () => {
      mount();
      expect(search().placeholder).toBe("Search files and directories");
      expect(screen.queryByTestId("file-tree-search-regex")).toBeNull();
      contentOn();
      expect(search().placeholder).toBe("Search in file contents");
      expect(screen.getByTestId("file-tree-search-contents").getAttribute("aria-pressed")).toBe("true");
      const regex = screen.getByTestId("file-tree-search-regex");
      const matchCase = screen.getByTestId("file-tree-search-case");
      fireEvent.click(regex);
      fireEvent.click(matchCase);
      expect(regex.getAttribute("aria-pressed")).toBe("true");
      expect(matchCase.getAttribute("aria-pressed")).toBe("true");
      fireEvent.click(regex);
      fireEvent.click(matchCase);
      expect(regex.getAttribute("aria-pressed")).toBe("false");
      expect(matchCase.getAttribute("aria-pressed")).toBe("false");
    });

    it("asks for a longer query, then shows the search running", async () => {
      vi.mocked(grepFiles).mockReturnValue(new Promise(() => {}));
      mount();
      contentOn();
      fireEvent.change(search(), { target: { value: "f" } });
      expect(screen.getByText("Type at least 2 characters")).toBeTruthy();
      fireEvent.change(search(), { target: { value: "fo" } });
      expect(screen.getByTestId("content-search-status").textContent).toBe("Searching…");
    });

    it("searches with the options and lists the matches by file", async () => {
      vi.mocked(grepFiles).mockResolvedValue(result({ truncated: true }));
      mount({ selectedPath: "0:src/a.ts" });
      contentOn();
      fireEvent.click(screen.getByTestId("file-tree-search-regex"));
      fireEvent.change(search(), { target: { value: "foo" } });
      await screen.findAllByTestId("content-search-match");
      expect(grepFiles).toHaveBeenLastCalledWith("ch", "foo", { regex: true, caseSensitive: false });
      const files = screen.getAllByTestId("content-search-file");
      expect(files.map((f) => f.dataset.path)).toEqual(["0:src/a.ts", "1:b.go"]);
      expect(files[0]!.firstElementChild!.textContent).toBe("a.tsapp/src2");
      expect((files[0]!.firstElementChild as HTMLElement).style.color).toBe(css(darkColors.active));
      expect((files[1]!.firstElementChild as HTMLElement).style.color).toBe(css(darkColors.textLight));
      expect(matches().map((m) => [m.dataset.line, m.querySelector("mark")?.textContent, m.textContent])).toEqual([
        ["3", "foo", "3foo bar"],
        ["9", "foo", "9foo"],
        ["1", "foo", "1foo()"],
      ]);
      expect(screen.getByTestId("content-search-summary").textContent).toBe("3 matches in 2 files; more not shown, refine the search");
    });

    it("opens a match at its line from the keyboard, a click, or keeps its file on double-click", async () => {
      vi.mocked(grepFiles).mockResolvedValue(result());
      const { state } = mount();
      contentOn();
      fireEvent.change(search(), { target: { value: "foo" } });
      await screen.findAllByTestId("content-search-match");
      expect(matches()[0]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(search(), { key: "ArrowUp" });
      expect(matches()[2]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(search(), { key: "Enter" });
      expect(state.openFileAtLine).toHaveBeenLastCalledWith("1:b.go", 1);
      fireEvent.mouseEnter(matches()[1]!);
      expect(matches()[1]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.click(matches()[1]!);
      expect(state.openFileAtLine).toHaveBeenLastCalledWith("0:src/a.ts", 9);
      fireEvent.doubleClick(matches()[1]!);
      expect(state.promoteFile).toHaveBeenCalledWith("0:src/a.ts");
    });

    it("says when nothing matches and opens nothing on Enter", async () => {
      vi.mocked(grepFiles).mockResolvedValue(result({ files: [] }));
      const { state } = mount();
      contentOn();
      fireEvent.change(search(), { target: { value: "zzz" } });
      await waitFor(() => expect(screen.getByTestId("content-search-status").textContent).toBe("Nothing matches"));
      fireEvent.keyDown(search(), { key: "Enter" });
      expect(state.openFileAtLine).not.toHaveBeenCalled();
    });

    it("shows why the search failed", async () => {
      vi.mocked(grepFiles).mockRejectedValue(new Error("bad pattern"));
      mount();
      contentOn();
      fireEvent.change(search(), { target: { value: "((" } });
      expect((await screen.findByTestId("content-search-error")).textContent).toBe("bad pattern");
    });
  });

  describe("the context menu", () => {
    beforeEach(() => {
      Object.defineProperty(navigator, "clipboard", { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
    });

    it("copies a file's relative and absolute paths", () => {
      mount();
      fireEvent.contextMenu(row("0:main.go"));
      expect(menuLabels()).toEqual(["Copy relative path", "Copy absolute path", "Open host terminal here", "Open Docker terminal here", "Copy", "Rename", "Delete"]);
      fireEvent.click(menuItem("Copy relative path"));
      expect(navigator.clipboard.writeText).toHaveBeenLastCalledWith("main.go");
      fireEvent.contextMenu(row("0:main.go"));
      fireEvent.click(menuItem("Copy absolute path"));
      expect(navigator.clipboard.writeText).toHaveBeenLastCalledWith("~/w/app/main.go");
    });

    it("uses the root's path without a display path, and the channel's directory without a root", async () => {
      vi.mocked(searchFiles).mockResolvedValue([hit({ root_index: 1, rel_path: "x.go", name: "x.go" }), hit({ root_index: 7, rel_path: "y.go", name: "y.go" })]);
      mount();
      fireEvent.change(search(), { target: { value: "go" } });
      const results = await screen.findAllByTestId("file-search-result");
      fireEvent.contextMenu(results[0]!);
      fireEvent.click(menuItem("Copy absolute path"));
      expect(navigator.clipboard.writeText).toHaveBeenLastCalledWith("/w/lib/x.go");
      fireEvent.contextMenu(results[1]!);
      fireEvent.click(menuItem("Copy absolute path"));
      expect(navigator.clipboard.writeText).toHaveBeenLastCalledWith("/w/app/y.go");
    });

    it("offers no copy, rename or delete on a root", () => {
      mount();
      fireEvent.contextMenu(rootRow(0));
      expect(menuLabels()).toEqual(["Copy relative path", "Copy absolute path", "Open host terminal here", "Open Docker terminal here", "New file here", "New directory here"]);
    });

    it("opens a database file in the Database panel", async () => {
      vi.mocked(searchFiles).mockResolvedValue([hit({ root_index: 1, rel_path: "data/app.db", name: "app.db" })]);
      const opened = vi.fn();
      window.addEventListener("loop:open-database", opened);
      mount();
      fireEvent.change(search(), { target: { value: "app" } });
      const [result] = await screen.findAllByTestId("file-search-result");
      fireEvent.contextMenu(result!);
      expect(menuLabels()).toContain("Open in Database");
      fireEvent.click(menuItem("Open in Database"));
      window.removeEventListener("loop:open-database", opened);
      expect((opened.mock.calls[0]![0] as CustomEvent).detail).toEqual({ channelId: "ch", target: { root: 1, path: "data/app.db" } });
    });

    it("offers no Database on a directory or another file", () => {
      mount();
      fireEvent.contextMenu(row("0:main.go"));
      expect(menuLabels()).not.toContain("Open in Database");
    });

    it.each([
      ["a file", "0:main.go", "Delete main.go?", "handleDeleteFilePath"],
      ["a directory", "0:src", "Delete src and everything in it?", "handleDeleteDirPath"],
    ] as const)("deletes %s after asking", (_name, path, question, handler) => {
      const { state } = mount();
      fireEvent.contextMenu(row(path));
      fireEvent.click(menuItem("Delete"));
      const confirm = screen.getByTestId("context-menu-confirm");
      expect(confirm.textContent).toContain(question);
      fireEvent.click(within(confirm).getByRole("button", { name: "Yes" }));
      expect(state[handler]).toHaveBeenCalledWith(path);
    });

    it("closes on Escape", () => {
      mount();
      fireEvent.contextMenu(row("0:main.go"));
      fireEvent.keyDown(document, { key: "Escape" });
      expect(screen.queryByTestId("context-menu")).toBeNull();
    });
  });

  describe("rename", () => {
    const startRename = (path: string) => {
      fireEvent.contextMenu(row(path));
      fireEvent.click(menuItem("Rename"));
      return screen.getByTestId("file-tree-rename") as HTMLInputElement;
    };

    it("selects the name without its extension and renames on Enter", async () => {
      const { state } = mount({ expandedDirs: new Set(["0:", "0:src"]) });
      const input = startRename("0:src/a.ts");
      expect(document.activeElement).toBe(input);
      expect([input.value, input.selectionStart, input.selectionEnd]).toEqual(["src/a.ts", 4, 5]);
      fireEvent.change(input, { target: { value: "src/b.ts" } });
      fireEvent.keyDown(input, { key: "a" });
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      expect(state.handleRenamePath).toHaveBeenCalledWith("0:src/a.ts", "src/b.ts");
      expect(screen.queryByTestId("file-tree-rename")).toBeNull();
    });

    it("selects the whole name when it has no extension", () => {
      mount();
      const input = startRename("0:src");
      expect([input.selectionStart, input.selectionEnd]).toEqual([0, 3]);
    });

    it.each([
      ["its message", new Error("exists"), "exists"],
      ["a fallback", 1, "Failed to rename"],
    ])("keeps the input and shows %s when renaming fails, until Escape", async (_name, err, want) => {
      mount({ handleRenamePath: vi.fn(() => Promise.reject(err)) });
      const input = startRename("0:main.go");
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      expect(screen.getByTestId("file-tree-error").textContent).toBe(want);
      expect(screen.getByTestId("file-tree-rename")).toBeTruthy();
      fireEvent.keyDown(input, { key: "Escape" });
      expect(screen.queryByTestId("file-tree-rename")).toBeNull();
      expect(screen.queryByTestId("file-tree-error")).toBeNull();
    });
  });

  describe("copy and paste", () => {
    it("pastes a copied file beside a file and into a directory, from the menu", async () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      const { state } = mount({ handleCopyPath: vi.fn(() => Promise.resolve("0:main.go")) });
      fireEvent.contextMenu(row("0:main.go"));
      expect(menuLabels()).not.toContain("Paste");
      fireEvent.click(menuItem("Copy"));
      fireEvent.contextMenu(row("0:main.go"));
      expect(menuItem("Paste").textContent).toBe("Pastemain.go");
      await act(async () => fireEvent.click(menuItem("Paste")));
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:main.go", false, "0:");
      expect(scroll.mock.contexts).toContain(row("0:main.go"));
      fireEvent.contextMenu(row("0:src"));
      await act(async () => fireEvent.click(menuItem("Paste")));
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:main.go", false, "0:src");
      fireEvent.contextMenu(rootRow(0));
      expect(menuLabels()).toContain("Paste");
    });

    it.each([
      ["its message", new Error("disk full"), "disk full"],
      ["a fallback", null, "Failed to paste"],
    ])("shows %s when pasting fails", async (_name, err, want) => {
      mount({ handleCopyPath: vi.fn(() => Promise.reject(err)) });
      fireEvent.contextMenu(row("0:src"));
      fireEvent.click(menuItem("Copy"));
      fireEvent.contextMenu(row("0:main.go"));
      await act(async () => fireEvent.click(menuItem("Paste")));
      expect(screen.getByTestId("file-tree-error").textContent).toBe(want);
    });

    it("copies the focused row with Cmd/Ctrl+C and pastes it with Cmd/Ctrl+V", async () => {
      const { state } = mount();
      fireEvent.keyDown(row("0:src"), { key: "v", metaKey: true });
      expect(state.handleCopyPath).not.toHaveBeenCalled();
      fireEvent.keyDown(row("0:src"), { key: "C", ctrlKey: true });
      await act(async () => fireEvent.keyDown(row("0:main.go"), { key: "v", metaKey: true }));
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:src", true, "0:");
      await act(async () => fireEvent.keyDown(rootRow(1), { key: "v", ctrlKey: true }));
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:src", true, "1:");
    });

    it("leaves other keys, a root, selected text and the space between rows alone", () => {
      const { state } = mount();
      fireEvent.keyDown(row("0:main.go"), { key: "c" });
      fireEvent.keyDown(row("0:main.go"), { key: "c", metaKey: true, shiftKey: true });
      fireEvent.keyDown(row("0:main.go"), { key: "c", metaKey: true, altKey: true });
      fireEvent.keyDown(row("0:main.go"), { key: "x", metaKey: true });
      fireEvent.keyDown(rootRow(0), { key: "c", metaKey: true });
      fireEvent.keyDown(row("0:main.go").parentElement!.parentElement!, { key: "c", metaKey: true });
      vi.spyOn(window, "getSelection").mockReturnValue({ toString: () => "main" } as Selection);
      fireEvent.keyDown(row("0:main.go"), { key: "c", metaKey: true });
      fireEvent.keyDown(row("0:src"), { key: "v", metaKey: true });
      expect(state.handleCopyPath).not.toHaveBeenCalled();
      fireEvent.contextMenu(row("0:src"));
      expect(menuLabels()).not.toContain("Paste");
    });

    it("copies when the selection is empty", async () => {
      const { state } = mount();
      vi.spyOn(window, "getSelection").mockReturnValue(null);
      fireEvent.keyDown(row("0:main.go"), { key: "c", metaKey: true });
      await act(async () => fireEvent.keyDown(row("0:src"), { key: "v", metaKey: true }));
      expect(state.handleCopyPath).toHaveBeenCalledWith("0:main.go", false, "0:src");
    });
  });

  describe("the header", () => {
    it("collapses every open folder", () => {
      const { state } = mount();
      const button = screen.getByTestId("file-tree-collapse-all");
      fireEvent.click(button);
      expect(state.collapseAll).toHaveBeenCalled();
      fireEvent.mouseEnter(button);
      expect(button.style.color).toBe(css(darkColors.textLight));
      fireEvent.mouseLeave(button);
      expect(button.style.color).toBe(css(darkColors.textDim));
    });
  });

  describe("git marks", () => {
    it("marks changed files and the folders above them", async () => {
      vi.mocked(fetchGitStatus).mockImplementation((_ch, root) => Promise.resolve<Record<string, GitMark>>(root === 0 ? { "main.go": "M", "src/a.ts": "U" } : {}));
      mount({ expandedDirs: new Set(["0:", "0:src"]) });
      await waitFor(() => expect(row("0:main.go").dataset.git).toBe("M"));
      expect(row("0:src").dataset.git).toBe("changed");
      expect(row("0:src/a.ts").dataset.git).toBe("U");
      expect(within(row("0:main.go")).getByTestId("file-tree-git-mark").textContent).toBe("M");
      expect(row("0:main.go").style.color).toBe(css(darkColors.warning));
      expect(within(row("0:src")).getByTestId("file-tree-git-dot")).toBeTruthy();
      expect(vi.mocked(fetchGitStatus).mock.calls.map((c) => c.slice(0, 2))).toEqual([
        ["ch", 0],
        ["ch", 1],
      ]);
    });

    it("shows ignored rows in the dim text colour, not faded, without a letter", async () => {
      vi.mocked(fetchGitStatus).mockResolvedValue({ "src/": "I" });
      mount();
      await waitFor(() => expect(row("0:src").dataset.git).toBe("I"));
      expect(row("0:src").style.opacity).toBe("");
      expect(within(row("0:src")).queryByTestId("file-tree-git-mark")).toBeNull();
    });
  });

  describe("the menu's host actions", () => {
    beforeEach(() => {
      Object.defineProperty(navigator, "clipboard", { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
    });

    it("opens a host or Docker shell at a folder, at a file's folder and at a root", () => {
      const host: string[] = [];
      const docker: string[] = [];
      const undo = [registerShell("host", "ch", "h", { send: (d) => host.push(d), focus: () => {} }), registerShell("docker", "ch", "d", { send: (d) => docker.push(d), focus: () => {} })];
      try {
        mount();
        fireEvent.contextMenu(row("0:src"));
        fireEvent.click(menuItem("Open host terminal here"));
        fireEvent.contextMenu(row("0:main.go"));
        fireEvent.click(menuItem("Open Docker terminal here"));
        fireEvent.contextMenu(rootRow(1));
        fireEvent.click(menuItem("Open host terminal here"));
      } finally {
        for (const u of undo) u();
      }
      expect(host).toEqual(["cd '/w/app/src'\r", "cd '/w/lib'\r"]);
      expect(docker).toEqual(["cd '/w/app'\r"]);
    });

    it("reveals a row in Finder when the app can", () => {
      const showItemInFolder = vi.fn(() => Promise.resolve());
      (window as { loopAPI?: unknown }).loopAPI = { showItemInFolder };
      mount();
      fireEvent.contextMenu(row("0:main.go"));
      fireEvent.click(menuItem("Reveal in Finder"));
      fireEvent.contextMenu(rootRow(0));
      fireEvent.click(menuItem("Reveal in Finder"));
      expect(showItemInFolder.mock.calls).toEqual([["/w/app/main.go"], ["/w/app"]]);
    });

    it("offers no Finder outside the app", () => {
      mount();
      fireEvent.contextMenu(row("0:main.go"));
      expect(menuLabels()).not.toContain("Reveal in Finder");
    });
  });

  describe("drag and drop", () => {
    // jsdom has no DataTransfer: a plain one, carrying what's set.
    const transfer = (data: Record<string, string> = {}, types?: string[]) => {
      const store: Record<string, string> = { ...data };
      return {
        get types() {
          return types ?? Object.keys(store);
        },
        dropEffect: "none",
        effectAllowed: "all",
        items: [],
        setData: (t: string, v: string) => {
          store[t] = v;
        },
        getData: (t: string) => store[t] ?? "",
      };
    };
    // jsdom has no DragEvent either: a mouse event keeps Alt and the
    // element left for.
    const fire = (el: Element, type: string, dt?: object, init: MouseEventInit = {}) => {
      const ev = new MouseEvent(type, { bubbles: true, cancelable: true, ...init });
      Object.defineProperty(ev, "dataTransfer", { value: dt });
      fireEvent(el, ev);
    };
    const drag = (from: HTMLElement) => {
      const dt = transfer();
      fire(from, "dragstart", dt);
      return dt;
    };
    const dragOver = (to: HTMLElement, dt: object, init: MouseEventInit = {}) => fire(to, "dragover", dt, init);
    const dropOn = async (to: HTMLElement, dt: object, init: MouseEventInit = {}) => {
      dragOver(to, dt, init);
      await act(async () => fire(to, "drop", dt, init));
    };

    it("moves a row into a folder of its root and shows it there", async () => {
      const { state } = mount();
      const dt = drag(row("0:main.go"));
      dragOver(row("0:src"), dt);
      expect(dt.dropEffect).toBe("move");
      expect(row("0:src").style.outline).toContain("1px solid");
      await dropOn(row("0:src"), dt);
      expect(state.handleRenamePath).toHaveBeenCalledWith("0:main.go", "src/main.go");
      expect(state.revealDir).toHaveBeenCalledWith("0:src");
      expect(row("0:src").style.outline).toBe("");
    });

    it("copies with Alt held, or into another root", async () => {
      const { state } = mount();
      let dt = drag(row("0:main.go"));
      dragOver(row("0:src"), dt, { altKey: true });
      expect(dt.dropEffect).toBe("copy");
      await dropOn(row("0:src"), dt, { altKey: true });
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:main.go", false, "0:src");
      dt = drag(row("0:src"));
      dragOver(rootRow(1), dt);
      expect(dt.dropEffect).toBe("copy");
      expect(rootRow(1).style.outline).toContain("1px solid");
      await dropOn(rootRow(1), dt);
      expect(state.handleCopyPath).toHaveBeenLastCalledWith("0:src", true, "1:");
      expect(state.handleRenamePath).not.toHaveBeenCalled();
    });

    it("drops over a file into the file's folder, which may be where it is", async () => {
      const { state } = mount({ expandedDirs: new Set(["0:", "0:src"]) });
      await dropOn(row("0:src/a.ts"), drag(row("0:main.go")));
      expect(state.handleRenamePath).toHaveBeenCalledWith("0:main.go", "src/main.go");
      await dropOn(row("0:main.go"), drag(row("0:src/a.ts")));
      expect(state.handleRenamePath).toHaveBeenLastCalledWith("0:src/a.ts", "a.ts");
      await dropOn(row("0:src/a.ts"), drag(row("0:src/a.ts")));
      expect(state.handleRenamePath).toHaveBeenCalledTimes(2);
    });

    it("won't move a folder into itself", async () => {
      const dirContents = new Map([...tree, ["0:src", [{ name: "lib", type: "dir" as const }]]]);
      const { state } = mount({ dirContents, expandedDirs: new Set(["0:", "0:src"]) });
      await dropOn(row("0:src"), drag(row("0:src")));
      expect(screen.queryByTestId("file-tree-error")).toBeNull();
      await dropOn(row("0:src/lib"), drag(row("0:src")));
      expect(screen.getByTestId("file-tree-error").textContent).toBe("Can't move a folder into itself");
      expect(state.handleRenamePath).not.toHaveBeenCalled();
    });

    it.each([
      ["its message", new Error("already exists"), "already exists"],
      ["a fallback", null, "Failed to move"],
    ])("shows %s when a move fails", async (_name, err, want) => {
      mount({ handleRenamePath: vi.fn(() => Promise.reject(err)) });
      await dropOn(row("0:src"), drag(row("0:main.go")));
      expect(screen.getByTestId("file-tree-error").textContent).toBe(want);
    });

    it("uploads files from the desktop into the folder and shows them", async () => {
      vi.mocked(readDroppedItems).mockResolvedValue({ files: [], dirs: ["pics"] });
      vi.mocked(uploadDropped).mockResolvedValue("0:src/pics");
      const { state } = mount();
      const dt = transfer({}, ["Files"]);
      dragOver(row("0:src"), dt);
      expect(dt.dropEffect).toBe("copy");
      await dropOn(row("0:src"), dt);
      expect(uploadDropped).toHaveBeenCalledWith("ch", "0:src", { files: [], dirs: ["pics"] });
      expect(state.loadDir).toHaveBeenCalledWith("src", 0);
      expect(state.revealDir).toHaveBeenCalledWith("0:src");
    });

    it("reloads a root a drop of nothing landed on", async () => {
      vi.mocked(readDroppedItems).mockResolvedValue({ files: [], dirs: [] });
      vi.mocked(uploadDropped).mockResolvedValue(null);
      const { state } = mount();
      await dropOn(rootRow(1), transfer({}, ["Files"]));
      expect(state.loadDir).toHaveBeenCalledWith(".", 1);
    });

    it.each([
      ["its message", new Error("file too large"), "file too large"],
      ["a fallback", null, "Failed to upload"],
    ])("shows %s when an upload fails", async (_name, err, want) => {
      vi.mocked(readDroppedItems).mockResolvedValue({ files: [], dirs: [] });
      vi.mocked(uploadDropped).mockRejectedValue(err);
      mount();
      await dropOn(row("0:src"), transfer({}, ["Files"]));
      expect(screen.getByTestId("file-tree-error").textContent).toBe(want);
    });

    it("ignores other drags, drops outside the rows and an unreadable row drag", async () => {
      const { state } = mount();
      const text = transfer({ "text/plain": "x" });
      dragOver(row("0:src"), text);
      expect(text.dropEffect).toBe("none");
      fire(row("0:src"), "drop", text);
      const pane = screen.getByTestId("file-tree-scroll");
      fire(pane, "dragover", transfer({}, ["Files"]));
      fire(pane, "drop", transfer({}, ["Files"]));
      await dropOn(row("0:src"), transfer({ [TREE_DRAG_TYPE]: "{" }));
      expect(readDroppedItems).not.toHaveBeenCalled();
      expect(state.handleRenamePath).not.toHaveBeenCalled();
      expect(state.handleCopyPath).not.toHaveBeenCalled();
    });

    it("clears the highlight when the drag leaves the tree or ends", () => {
      mount();
      const dt = drag(row("0:main.go"));
      dragOver(row("0:src"), dt);
      fire(row("0:src"), "dragleave", undefined, { relatedTarget: row("0:main.go") });
      expect(row("0:src").style.outline).toContain("1px solid");
      fire(row("0:src"), "dragleave", undefined, { relatedTarget: document.body });
      expect(row("0:src").style.outline).toBe("");
      dragOver(row("0:src"), dt);
      fire(row("0:main.go"), "dragend");
      expect(row("0:src").style.outline).toBe("");
    });
  });
});
