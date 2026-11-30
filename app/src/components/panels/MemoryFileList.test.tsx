import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryFileList, type MemoryFileListProps, type TreeNode } from "./MemoryFileList";

const { grepMemoryFiles } = vi.hoisted(() => ({ grepMemoryFiles: vi.fn() }));
vi.mock("../../api/loopApi", () => ({ grepMemoryFiles, grepFiles: vi.fn() }));

const tree: TreeNode[] = [
  {
    name: "project",
    key: "project",
    isDir: true,
    children: [
      { name: "notes.md", key: "project/notes.md", fullPath: "/mem/project/notes.md", isDir: false, children: [] },
      { name: "sub", key: "project/sub", isDir: true, children: [{ name: "deep.md", key: "project/sub/deep.md", fullPath: "/mem/project/sub/deep.md", isDir: false, children: [] }] },
      { name: "orphan.md", key: "project/orphan.md", isDir: false, children: [] },
    ],
  },
];

function renderList(overrides: Partial<MemoryFileListProps> = {}) {
  const props: MemoryFileListProps = {
    channelId: "ch",
    files: [],
    tree,
    treeWidth: 200,
    treeMinWidth: 100,
    treeMaxWidth: 400,
    treeResizing: false,
    expandedDirs: new Set(["project"]),
    selectedPath: null,
    onLoadFiles: vi.fn(),
    onTreeResize: vi.fn(),
    onDirToggle: vi.fn(),
    onFileClick: vi.fn(),
    onFileDoubleClick: vi.fn(),
    onOpenAtLine: vi.fn(),
    ...overrides,
  };
  const utils = render(<MemoryFileList {...props} />);
  return { props, ...utils };
}

function resizeHandle(container: HTMLElement): HTMLDivElement {
  return container.lastElementChild as HTMLDivElement;
}

describe("MemoryFileList", () => {
  it("renders expanded directories and hides collapsed ones", () => {
    renderList();
    expect(screen.getByTitle("project").style.fontWeight).toBe("700");
    expect(screen.getByTitle("sub").style.fontWeight).toBe("400");
    expect(screen.getByTitle("/mem/project/notes.md")).toBeTruthy();
    expect(screen.queryByText("deep.md")).toBeNull();
    const chevron = screen.getByTitle("project").querySelector("svg") as SVGElement;
    expect(chevron.style.transform).toBe("rotate(90deg)");
  });

  it("shows nested files of an expanded subdirectory, indented", () => {
    renderList({ expandedDirs: new Set(["project", "project/sub"]) });
    expect(screen.getByTitle("/mem/project/sub/deep.md").style.padding).toBe("3px 8px 3px 40px");
  });

  it("toggles a directory and refreshes the list", () => {
    const { props } = renderList({ expandedDirs: new Set() });
    expect(screen.queryByText("notes.md")).toBeNull();
    fireEvent.click(screen.getByTitle("project"));
    expect(props.onDirToggle).toHaveBeenCalledWith("project");
    fireEvent.click(screen.getByTitle("Refresh files"));
    expect(props.onLoadFiles).toHaveBeenCalled();
  });

  it("reports clicks and double clicks on a file", () => {
    const { props } = renderList();
    const file = screen.getByTitle("/mem/project/notes.md");
    fireEvent.click(file);
    fireEvent.doubleClick(file);
    expect(props.onFileClick).toHaveBeenCalledWith("/mem/project/notes.md");
    expect(props.onFileDoubleClick).toHaveBeenCalledWith("/mem/project/notes.md");
  });

  it("ignores clicks on a file without a path", () => {
    const { props } = renderList();
    const orphan = screen.getByText("orphan.md");
    fireEvent.click(orphan);
    fireEvent.doubleClick(orphan);
    expect(props.onFileClick).not.toHaveBeenCalled();
    expect(props.onFileDoubleClick).not.toHaveBeenCalled();
  });

  it("highlights hover on unselected rows only", () => {
    renderList({ selectedPath: "/mem/project/notes.md" });
    const selected = screen.getByTitle("/mem/project/notes.md");
    const selectedBg = selected.style.background;
    expect(selectedBg).not.toBe("none");
    fireEvent.mouseEnter(selected);
    fireEvent.mouseLeave(selected);
    expect(selected.style.backgroundColor).not.toBe("transparent");

    const other = screen.getByText("orphan.md");
    expect(other.style.background).toBe("none");
    fireEvent.mouseEnter(other);
    expect(other.style.backgroundColor).not.toBe("transparent");
    expect(other.style.backgroundColor).not.toBe("");
    fireEvent.mouseLeave(other);
    expect(other.style.backgroundColor).toBe("transparent");

    const dir = screen.getByTitle("project");
    fireEvent.mouseEnter(dir);
    expect(dir.style.backgroundColor).not.toBe("transparent");
    fireEvent.mouseLeave(dir);
    expect(dir.style.backgroundColor).toBe("transparent");

    const refresh = screen.getByTitle("Refresh files");
    const dim = refresh.style.color;
    fireEvent.mouseEnter(refresh);
    expect(refresh.style.color).not.toBe(dim);
    fireEvent.mouseLeave(refresh);
    expect(refresh.style.color).toBe(dim);
  });

  it("starts a resize from the handle and keeps it lit while resizing", () => {
    const { props, container, rerender } = renderList();
    const handle = resizeHandle(container);
    expect(handle.style.backgroundColor).toBe("transparent");
    fireEvent.mouseDown(handle);
    expect(props.onTreeResize).toHaveBeenCalled();
    fireEvent.mouseEnter(handle);
    const lit = handle.style.backgroundColor;
    expect(lit).not.toBe("transparent");
    fireEvent.mouseLeave(handle);
    expect(handle.style.backgroundColor).toBe("transparent");

    rerender(<MemoryFileList {...props} treeResizing />);
    expect(handle.style.backgroundColor).toBe(lit);
    fireEvent.mouseEnter(handle);
    fireEvent.mouseLeave(handle);
    expect(handle.style.backgroundColor).toBe(lit);
  });
});

describe("MemoryFileList search", () => {
  const files = [
    { file_path: "/mem/project/notes.md", dir_path: "/mem" },
    { file_path: "/mem/project/sub/deep.md", dir_path: "/mem" },
    { file_path: "/home/CLAUDE.md", dir_path: "/home" },
  ];
  const search = () => screen.getByTestId("memory-search") as HTMLInputElement;
  const results = () => screen.queryAllByTestId("memory-search-result");

  beforeEach(() => {
    grepMemoryFiles.mockReset();
  });

  it("lists the files whose path matches in place of the tree", () => {
    renderList({ files, selectedPath: "/mem/project/sub/deep.md" });
    fireEvent.change(search(), { target: { value: "project" } });
    expect(results().map((r) => r.dataset.path)).toEqual(["/mem/project/notes.md", "/mem/project/sub/deep.md"]);
    expect(results().map((r) => r.textContent)).toEqual(["notes.mdmem/project", "deep.mdproject/sub"]);
    expect(screen.queryByTitle("project")).toBeNull();
    expect(results()[0]!.getAttribute("aria-selected")).toBe("true");
    expect(results()[1]!.style.background).not.toBe("none");

    fireEvent.change(search(), { target: { value: "nope" } });
    expect(screen.getByText("Nothing matches")).toBeTruthy();

    fireEvent.change(search(), { target: { value: "" } });
    expect(screen.getByTitle("project")).toBeTruthy();
  });

  it("opens a result on click, keeps it on double-click", () => {
    const { props } = renderList({ files });
    fireEvent.change(search(), { target: { value: "claude" } });
    fireEvent.mouseEnter(results()[0]!);
    fireEvent.click(results()[0]!);
    fireEvent.doubleClick(results()[0]!);
    expect(props.onFileClick).toHaveBeenCalledWith("/home/CLAUDE.md");
    expect(props.onFileDoubleClick).toHaveBeenCalledWith("/home/CLAUDE.md");
  });

  it("moves through the results with the keyboard and clears on Escape", () => {
    const { props } = renderList({ files });
    fireEvent.change(search(), { target: { value: "md" } });
    fireEvent.keyDown(search(), { key: "ArrowDown" });
    expect(results()[1]!.getAttribute("aria-selected")).toBe("true");
    fireEvent.keyDown(search(), { key: "Enter" });
    expect(props.onFileClick).toHaveBeenCalledWith("/mem/project/notes.md");
    fireEvent.keyDown(search(), { key: "Enter", metaKey: true });
    expect(props.onFileDoubleClick).toHaveBeenCalledWith("/mem/project/notes.md");
    fireEvent.keyDown(search(), { key: "a" });
    fireEvent.keyDown(search(), { key: "Escape" });
    expect(search().value).toBe("");
    fireEvent.keyDown(search(), { key: "Escape" });
    fireEvent.keyDown(search(), { key: "Enter" });
    expect(props.onFileClick).toHaveBeenCalledTimes(1);
  });

  it("searches the files' contents and opens a match at its line", async () => {
    grepMemoryFiles.mockResolvedValue({
      files: [
        {
          root_index: 0,
          rel_path: "/mem/project/notes.md",
          matches: [
            { line: 3, column: 5, length: 6, text: "use needle here" },
            { line: 9, column: 1, length: 6, text: "needle" },
          ],
        },
      ],
      truncated: false,
      engine: "builtin",
    });
    const { props } = renderList({ files, selectedPath: "/mem/project/notes.md" });
    fireEvent.click(screen.getByTestId("memory-search-contents"));
    expect(search().placeholder).toBe("Search in memory files");
    fireEvent.click(screen.getByTestId("memory-search-regex"));
    fireEvent.click(screen.getByTestId("memory-search-case"));
    fireEvent.change(search(), { target: { value: "needle" } });

    await waitFor(() => expect(screen.getAllByTestId("content-search-match")).toHaveLength(2));
    expect(grepMemoryFiles).toHaveBeenCalledWith("ch", "needle", { regex: true, caseSensitive: true });
    expect(screen.getByTestId("content-search-file").textContent).toContain("notes.mdmem/project2");
    expect(screen.getByTestId("content-search-summary").textContent).toBe("2 matches in 1 file");

    fireEvent.keyDown(search(), { key: "ArrowDown" });
    fireEvent.keyDown(search(), { key: "Enter" });
    expect(props.onOpenAtLine).toHaveBeenCalledWith("/mem/project/notes.md", 9);
    fireEvent.click(screen.getAllByTestId("content-search-match")[0]!);
    expect(props.onOpenAtLine).toHaveBeenCalledWith("/mem/project/notes.md", 3);
    fireEvent.doubleClick(screen.getAllByTestId("content-search-match")[0]!);
    expect(props.onFileDoubleClick).toHaveBeenCalledWith("/mem/project/notes.md");

    fireEvent.click(screen.getByTestId("memory-search-contents"));
    expect(screen.queryByTestId("content-search-match")).toBeNull();
    expect(screen.getByText("Nothing matches")).toBeTruthy();
  });

  it("opens nothing on Enter without a match", () => {
    const { props } = renderList({ files });
    fireEvent.click(screen.getByTestId("memory-search-contents"));
    fireEvent.change(search(), { target: { value: "n" } });
    expect(screen.getByText("Type at least 2 characters")).toBeTruthy();
    fireEvent.keyDown(search(), { key: "Enter" });
    expect(props.onOpenAtLine).not.toHaveBeenCalled();
  });
});
