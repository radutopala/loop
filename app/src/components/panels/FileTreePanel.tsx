import { useCallback, useEffect, useRef, useState } from "react";
import type { GrepFile } from "../../api/loopApi";
import { parentDirKey } from "../../hooks/editorPaths";
import type { EditorStateApi } from "../../hooks/useEditorState";
import { useTreeScroll } from "../../hooks/useTreeScroll";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { isDatabasePath, openDatabase } from "../../utils/databaseOpen";
import { storageGet, storageRemove, storageSet } from "../../utils/storage";
import { HoverTip } from "../chat/HoverTip";
import { ContextMenu, type MenuItem } from "../shared/ContextMenu";
import { contentHits, useContentSearch } from "./contentSearch";
import { FileTree, makePathKey, nameCutOff, parsePathKey } from "./EditorFileTree";
import { FilePanel } from "./FilePanel";
import { fileSearchLabel, nextSearchIndex, useFileSearch } from "./fileSearch";
import { dropDirKey, planTreeDrop, readDragSource, readDroppedItems, TREE_DRAG_TYPE, type TreeDragSource, treeRowOf, uploadDropped } from "./fileTreeDrop";
import { followActiveFileKey, followTooltip, resolveFollow, storedFollow } from "./followActiveFile";
import { useGitStatus } from "./gitMarks";
import { ContentResults, SearchBar } from "./SearchControls";
import { openTerminalAt } from "./shellDir";

interface FileTreePanelProps {
  channelId: string;
  dirPath: string;
  branch: string;
  editorState: EditorStateApi;
  embedded?: boolean;
  maximized?: boolean;
  sidebarOpen?: boolean;
  onToggleSidebar?: () => void;
  onOpenPalette?: () => void;
  onToggleMaximize?: () => void;
  onClose: () => void;
}

export function FileTreePanel({ channelId, dirPath, branch, editorState, embedded, ...panelProps }: FileTreePanelProps) {
  const { colors } = useTheme();
  const {
    roots,
    expandedDirs,
    dirContents,
    selectedDir,
    selectedPath,
    previewTab,
    loadDir,
    refreshTree,
    showTree,
    toggleDir,
    collapseAll,
    treeRestored,
    treeLoaded,
    revealDir,
    revealRequest,
    setSelectedDir,
    addExtraDir,
    handleCreateFile,
    handleDeleteFilePath,
    handleCreateDirPath,
    handleDeleteDirPath,
    handleRenamePath,
    handleCopyPath,
    openFile,
    openFileAtLine,
    promoteFile,
    editorConfig,
  } = editorState;

  const [newFileName, setNewFileName] = useState<string | null>(null);
  const [newDirName, setNewDirName] = useState<string | null>(null);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number; path: string; isDir: boolean } | null>(null);
  const [treeError, setTreeError] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<{ pathKey: string; value: string } | null>(null);
  // What Copy picked, for Paste to copy; it stays after a paste, so it can
  // be pasted again.
  const [copied, setCopied] = useState<{ pathKey: string; isDir: boolean } | null>(null);
  const [query, setQuery] = useState("");
  const [activeResult, setActiveResult] = useState(0);
  // Content mode searches inside the files; the name search is off then.
  const [contentMode, setContentMode] = useState(false);
  const [regex, setRegex] = useState(false);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const results = useFileSearch(channelId, contentMode ? "" : query);
  const contentActive = contentMode && query.trim() !== "";
  const content = useContentSearch(channelId, query, { regex, caseSensitive }, contentMode);
  const hits = content.state === "done" ? contentHits(content.result.files) : [];
  // The tree hides while search results show in its place.
  const listing = !!results || contentActive;
  const renameInputRef = useRef<HTMLInputElement>(null);
  const treeRef = useRef<HTMLDivElement>(null);
  const [revealed, setRevealed] = useState<string | null>(null);
  // The tree row being dragged, and the dir a drop would land in.
  const dragSourceRef = useRef<TreeDragSource | null>(null);
  const [dropTarget, setDropTarget] = useState<string | null>(null);

  const treeRow = (pathKey: string) => treeRef.current?.querySelector(`[data-testid="file-tree-entry"][data-path="${CSS.escape(pathKey)}"]`);

  // With follow on, the tree follows the active tab. The config sets it;
  // the toggle overrides it for this channel, kept in localStorage.
  const followKey = followActiveFileKey(channelId);
  const [followStored, setFollowStored] = useState(() => ({ key: followKey, value: storageGet(followKey) }));
  const follow = resolveFollow(editorConfig, followStored.key === followKey ? followStored.value : storageGet(followKey));

  // The tree comes back scrolled as it was left, with the active tab's file
  // in view when follow is on and its folders are open.
  const restoringScroll = useTreeScroll(treeRef, channelId, {
    loaded: treeLoaded,
    listing,
    keepInView: () => (follow.on && selectedPath ? treeRow(selectedPath) : null),
  });

  // Scroll a directory opened from the search into view once the tree shows it.
  useEffect(() => {
    if (!revealed || listing || restoringScroll()) return;
    const el = treeRow(revealed);
    if (el) {
      el.scrollIntoView({ block: "nearest" });
      setRevealed(null);
    }
  });

  // A file revealed from its tab: the search closes and the tree scrolls to it.
  const revealSeq = revealRequest?.seq;
  const revealPath = revealRequest?.path;
  useEffect(() => {
    if (!revealPath) return;
    setQuery("");
    setRevealed(revealPath);
  }, [revealSeq, revealPath]);

  const revealDirRef = useRef(revealDir);
  revealDirRef.current = revealDir;
  // Back on a channel, the tree shows the folders as they were left, not
  // opened onto the active tab again; the next tab switch follows.
  const keepRestoredRef = useRef(treeRestored);
  useEffect(() => {
    const keep = keepRestoredRef.current;
    keepRestoredRef.current = false;
    if (keep || !follow.on || !selectedPath) return;
    revealDirRef.current(parentDirKey(selectedPath));
    setRevealed(selectedPath);
  }, [follow.on, selectedPath]);
  const toggleFollow = () => {
    const value = storedFollow(editorConfig, !follow.on);
    if (value === null) storageRemove(followKey);
    else storageSet(followKey, value);
    setFollowStored({ key: followKey, value });
  };

  // A new result set starts at its first result. It resets while rendering,
  // not in an effect: an effect lands after the results show, and would undo
  // a key pressed in between.
  const [shown, setShown] = useState({ results, content });
  if (shown.results !== results || shown.content !== content) {
    setShown({ results, content });
    setActiveResult(0);
  }

  // Select the name without its extension, as IDEs do, so typing replaces it.
  const renamingKey = renaming?.pathKey;
  useEffect(() => {
    const el = renameInputRef.current;
    if (!renamingKey || !el) return;
    el.focus();
    const v = el.value;
    const start = v.lastIndexOf("/") + 1;
    const dot = v.lastIndexOf(".");
    el.setSelectionRange(start, dot > start ? dot : v.length);
  }, [renamingKey]);

  useEffect(() => {
    showTree();
  }, [showTree]);

  const handleContextMenu = useCallback((e: React.MouseEvent, path: string, isDir: boolean) => {
    e.preventDefault();
    setContextMenu({ x: e.clientX, y: e.clientY, path, isDir });
  }, []);

  const submitNewFile = (name: string) => {
    setNewFileName(null);
    handleCreateFile(name);
  };
  const submitNewDir = (name: string) => {
    setNewDirName(null);
    handleCreateDirPath(name);
  };
  const submitRename = ({ pathKey, value }: { pathKey: string; value: string }) => {
    setTreeError(null);
    handleRenamePath(pathKey, value)
      .then(() => setRenaming(null))
      .catch((err) => setTreeError(err instanceof Error ? err.message : "Failed to rename"));
  };
  // Pastes what was copied into a directory, or beside a file.
  const pasteInto = (source: { pathKey: string; isDir: boolean }, pathKey: string, isDir: boolean) => {
    setTreeError(null);
    handleCopyPath(source.pathKey, source.isDir, isDir ? pathKey : parentDirKey(pathKey))
      .then((key) => setRevealed(key))
      .catch((err) => setTreeError(err instanceof Error ? err.message : "Failed to paste"));
  };
  // Cmd/Ctrl+C and Cmd/Ctrl+V on the focused tree row; text selected in
  // the tree copies as text.
  const onTreeKeyDown = (e: React.KeyboardEvent) => {
    if (!(e.metaKey || e.ctrlKey) || e.shiftKey || e.altKey) return;
    const key = e.key.toLowerCase();
    if (key !== "c" && key !== "v") return;
    const row = (e.target as HTMLElement).closest<HTMLElement>('[data-testid="file-tree-entry"], [data-testid="file-tree-root"]');
    if (!row) return;
    const isRoot = row.dataset.testid === "file-tree-root";
    // Every tree row carries its path key in data-path.
    const pathKey = isRoot ? makePathKey(Number(row.dataset.root), "") : (row.dataset.path as string);
    const isDir = isRoot || row.dataset.dir !== undefined;
    if (key === "c") {
      if (isRoot || window.getSelection()?.toString()) return;
      e.preventDefault();
      setCopied({ pathKey, isDir });
    } else if (copied) {
      e.preventDefault();
      pasteInto(copied, pathKey, isDir);
    }
  };
  const openResult = (index: number, promote: boolean) => {
    const r = results?.[index];
    if (!r) return;
    const pathKey = makePathKey(r.root_index, r.rel_path);
    if (r.is_dir) {
      // A directory opens in the tree: the search closes onto it.
      revealDir(pathKey);
      setQuery("");
      setRevealed(pathKey);
    } else if (promote) promoteFile(pathKey);
    else openFile(pathKey);
  };
  // A match opens its file at its line; a double-click keeps the tab, as
  // in the tree.
  const openHit = (index: number) => {
    const hit = hits[index];
    if (hit) openFileAtLine(makePathKey(hit.file.root_index, hit.file.rel_path), hit.line);
  };
  const searchCount = contentMode ? hits.length : (results?.length ?? 0);
  const hitLabel = (file: GrepFile) => {
    // split always returns at least one part.
    const name = file.rel_path.split("/").pop() as string;
    return { key: makePathKey(file.root_index, file.rel_path), name, where: fileSearchLabel({ ...file, name }, roots).where };
  };

  // Drops onto the tree: a row moves within its root, or copies to another
  // root or with Alt held; files and folders from the desktop upload. A
  // drop over a file lands in the file's directory.
  const dragKind = (dt: DataTransfer) => (dt.types.includes(TREE_DRAG_TYPE) ? "tree" : dt.types.includes("Files") ? "files" : null);
  const onTreeDragStart = (e: React.DragEvent) => {
    dragSourceRef.current = readDragSource(e.dataTransfer);
  };
  const onTreeDragOver = (e: React.DragEvent) => {
    const kind = dragKind(e.dataTransfer);
    const row = treeRowOf(e.target);
    if (!kind || !row) return;
    e.preventDefault();
    const dest = dropDirKey(row);
    const source = dragSourceRef.current;
    const copy = kind === "files" || e.altKey || (!!source && parsePathKey(source.pathKey).rootIndex !== parsePathKey(dest).rootIndex);
    e.dataTransfer.dropEffect = copy ? "copy" : "move";
    setDropTarget(dest);
  };
  const onTreeDragLeave = (e: React.DragEvent) => {
    if (!treeRef.current?.contains(e.relatedTarget as Node | null)) setDropTarget(null);
  };
  const onTreeDragEnd = () => {
    dragSourceRef.current = null;
    setDropTarget(null);
  };
  const onTreeDrop = (e: React.DragEvent) => {
    const row = treeRowOf(e.target);
    const kind = dragKind(e.dataTransfer);
    setDropTarget(null);
    if (!row || !kind) return;
    e.preventDefault();
    const dest = dropDirKey(row);
    setTreeError(null);
    const fail = (fallback: string) => (err: unknown) => setTreeError(err instanceof Error ? err.message : fallback);
    if (kind === "files") {
      readDroppedItems(e.dataTransfer)
        .then((items) => uploadDropped(channelId, dest, items))
        .then((key) => {
          const { rootIndex, relativePath } = parsePathKey(dest);
          loadDir(relativePath || ".", rootIndex);
          revealDir(dest);
          if (key) setRevealed(key);
        })
        .catch(fail("Failed to upload"));
      return;
    }
    const source = readDragSource(e.dataTransfer);
    dragSourceRef.current = null;
    if (!source) return;
    const plan = planTreeDrop(source, dest, e.altKey);
    if (plan.kind === "error") setTreeError(plan.message);
    else if (plan.kind === "copy") pasteInto(source, dest, true);
    else if (plan.kind === "move") {
      handleRenamePath(source.pathKey, plan.to)
        .then(() => {
          revealDir(dest);
          setRevealed(makePathKey(parsePathKey(dest).rootIndex, plan.to));
        })
        .catch(fail("Failed to move"));
    }
  };

  const gitIndexes = useGitStatus(channelId, roots, dirContents);

  const getContextMenuItems = (contextMenu: { x: number; y: number; path: string; isDir: boolean }): MenuItem[] => {
    const { rootIndex: ctxRoot, relativePath: ctxRelPath } = parsePathKey(contextMenu.path);
    const ctxRootEntry = roots.find((r) => r.index === ctxRoot);
    const absBase = ctxRootEntry?.display_path ?? ctxRootEntry?.path ?? dirPath;
    const items: MenuItem[] = [];
    items.push({ label: "Copy relative path", onClick: () => navigator.clipboard.writeText(ctxRelPath) });
    items.push({ label: "Copy absolute path", onClick: () => navigator.clipboard.writeText(absBase + "/" + ctxRelPath) });
    // The host path, for the shell and Finder; the root itself when it's the root.
    const hostBase = ctxRootEntry?.path ?? dirPath;
    const hostPath = (rel: string) => (rel && rel !== "." ? `${hostBase}/${rel}` : hostBase);
    const dirRel = contextMenu.isDir ? ctxRelPath : parsePathKey(parentDirKey(contextMenu.path)).relativePath;
    // The workspace sits at its host paths in the container too.
    items.push({ label: "Open host terminal here", separator: true, onClick: () => openTerminalAt("host", channelId, hostPath(dirRel), "file-tree") });
    items.push({ label: "Open Docker terminal here", onClick: () => openTerminalAt("docker", channelId, hostPath(dirRel), "file-tree") });
    const showItemInFolder = window.loopAPI?.showItemInFolder;
    if (showItemInFolder) items.push({ label: "Reveal in Finder", onClick: () => void showItemInFolder(hostPath(ctxRelPath)) });
    if (!contextMenu.isDir && isDatabasePath(ctxRelPath)) {
      items.push({ label: "Open in Database", separator: true, onClick: () => openDatabase(channelId, { root: ctxRoot, path: ctxRelPath }, "file-tree") });
    }
    if (contextMenu.isDir) {
      const prefix = ctxRelPath && ctxRelPath !== "." ? ctxRelPath + "/" : "";
      items.push({ label: "New file here", separator: true, onClick: () => setNewFileName(prefix) });
      items.push({ label: "New directory here", onClick: () => setNewDirName(prefix) });
    }
    const { path, isDir } = contextMenu;
    const isRoot = !ctxRelPath || ctxRelPath === ".";
    // A root can't be copied, renamed or deleted from here.
    if (!isRoot) items.push({ label: "Copy", separator: true, onClick: () => setCopied({ pathKey: path, isDir }) });
    if (copied) {
      const name = parsePathKey(copied.pathKey).relativePath.split("/").pop();
      items.push({ label: "Paste", hint: name, separator: isRoot, onClick: () => pasteInto(copied, path, isDir) });
    }
    if (!isRoot) {
      items.push({
        label: "Rename",
        separator: true,
        onClick: () => {
          setTreeError(null);
          setRenaming({ pathKey: path, value: ctxRelPath });
        },
      });
      const name = ctxRelPath.split("/").pop();
      items.push({
        label: "Delete",
        danger: true,
        confirm: isDir ? `Delete ${name} and everything in it?` : `Delete ${name}?`,
        onClick: () => (isDir ? handleDeleteDirPath(path) : handleDeleteFilePath(path)),
      });
    }
    return items;
  };

  const fallbackRoot = roots.length === 0 ? [{ index: 0, path: dirPath, name: dirPath.split("/").pop() || dirPath }] : roots;

  return (
    <FilePanel title="Files" dirPath={dirPath} branch={branch} noPadding embedded={embedded} dataTestId="file-tree-panel" {...panelProps}>
      <div style={{ display: "flex", flexDirection: "column", height: "100%", overflow: "hidden" }}>
        <div style={{ display: "flex", alignItems: "center", padding: "4px 8px 2px", flexShrink: 0 }}>
          <span style={{ flex: 1, fontSize: 10, fontWeight: 700, color: colors.textDim, textTransform: "uppercase", letterSpacing: 1 }}>Workspace</span>
          <HoverTip text={followTooltip(editorConfig, follow)}>
            <button
              onClick={toggleFollow}
              aria-label="Follow active file"
              aria-pressed={follow.on}
              data-follow-source={follow.source}
              data-testid="file-tree-auto-reveal"
              style={{
                background: "none",
                border: "none",
                color: follow.on ? colors.active : colors.textDim,
                cursor: "pointer",
                padding: 0,
                lineHeight: 1,
                display: "flex",
                alignItems: "center",
                marginRight: 4,
              }}
              onMouseEnter={(e) => {
                if (!follow.on) e.currentTarget.style.color = colors.textLight;
              }}
              onMouseLeave={(e) => {
                if (!follow.on) e.currentTarget.style.color = colors.textDim;
              }}
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <circle cx="12" cy="12" r="7" />
                <circle cx="12" cy="12" r="2" />
                <line x1="12" y1="1" x2="12" y2="4" />
                <line x1="12" y1="20" x2="12" y2="23" />
                <line x1="1" y1="12" x2="4" y2="12" />
                <line x1="20" y1="12" x2="23" y2="12" />
              </svg>
            </button>
          </HoverTip>
          <HoverTip text={"Collapse all\nFold every open folder"}>
            <button
              onClick={collapseAll}
              aria-label="Collapse all"
              data-testid="file-tree-collapse-all"
              style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: 0, lineHeight: 1, display: "flex", alignItems: "center", marginRight: 4 }}
              onMouseEnter={(e) => {
                e.currentTarget.style.color = colors.textLight;
              }}
              onMouseLeave={(e) => {
                e.currentTarget.style.color = colors.textDim;
              }}
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <polyline points="7 20 12 15 17 20" />
                <polyline points="7 4 12 9 17 4" />
              </svg>
            </button>
          </HoverTip>
          <HoverTip text={"Refresh files\nList the workspace again from disk"}>
            <button
              onClick={refreshTree}
              aria-label="Refresh files"
              style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: 0, lineHeight: 1, display: "flex", alignItems: "center" }}
              onMouseEnter={(e) => {
                e.currentTarget.style.color = colors.textLight;
              }}
              onMouseLeave={(e) => {
                e.currentTarget.style.color = colors.textDim;
              }}
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <polyline points="23 4 23 10 17 10" />
                <path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
              </svg>
            </button>
          </HoverTip>
          <HoverTip text={"New file\nIn the selected directory; a path with / creates its folders too"}>
            <button
              onClick={() => {
                const { relativePath: selRel } = parsePathKey(selectedDir);
                setNewFileName(selRel ? selRel + "/" : "");
              }}
              aria-label="New file"
              style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: 0, lineHeight: 1, display: "flex", alignItems: "center", marginLeft: 4 }}
              onMouseEnter={(e) => {
                e.currentTarget.style.color = colors.textLight;
              }}
              onMouseLeave={(e) => {
                e.currentTarget.style.color = colors.textDim;
              }}
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                <line x1="12" y1="5" x2="12" y2="19" />
                <line x1="5" y1="12" x2="19" y2="12" />
              </svg>
            </button>
          </HoverTip>
          {window.loopAPI?.showOpenDirectoryDialog && (
            <HoverTip text={"Add directory\nShow another folder in this channel's workspace"}>
              <button
                onClick={async () => {
                  const dir = await window.loopAPI?.showOpenDirectoryDialog?.();
                  if (!dir) return;
                  try {
                    setTreeError(null);
                    await addExtraDir(dir);
                  } catch (err) {
                    setTreeError(err instanceof Error ? err.message : "Failed to add directory");
                  }
                }}
                aria-label="Add directory"
                style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: 0, lineHeight: 1, display: "flex", alignItems: "center", marginLeft: 4 }}
                onMouseEnter={(e) => {
                  e.currentTarget.style.color = colors.textLight;
                }}
                onMouseLeave={(e) => {
                  e.currentTarget.style.color = colors.textDim;
                }}
              >
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
                  <line x1="12" y1="11" x2="12" y2="17" />
                  <line x1="9" y1="14" x2="15" y2="14" />
                </svg>
              </button>
            </HoverTip>
          )}
        </div>
        <SearchBar
          testId="file-tree-search"
          query={query}
          onQuery={setQuery}
          placeholders={{ names: "Search files and directories", contents: "Search in file contents" }}
          contentsTips={{
            on: "Matching lines in every root, grouped by file; a click opens the file at the line",
            off: "The search matches file and directory names; turn on to search inside the files",
          }}
          contentMode={contentMode}
          onContentMode={() => setContentMode((v) => !v)}
          regex={regex}
          onRegex={() => setRegex((v) => !v)}
          caseSensitive={caseSensitive}
          onCaseSensitive={() => setCaseSensitive((v) => !v)}
          onKeyDown={(e) => {
            const next = nextSearchIndex(e.key, activeResult, searchCount);
            if (next !== null) {
              e.preventDefault();
              setActiveResult(next);
            } else if (e.key === "Enter") {
              if (contentMode) openHit(activeResult);
              else openResult(activeResult, e.metaKey || e.ctrlKey);
            } else if (e.key === "Escape" && query) {
              e.stopPropagation();
              setQuery("");
            }
          }}
        />
        {treeError && (
          <div data-testid="file-tree-error" style={{ padding: "2px 8px", color: colors.error, fontSize: 11 }}>
            {treeError}
          </div>
        )}
        {renaming && (
          <div style={{ padding: "2px 8px" }}>
            <input
              ref={renameInputRef}
              data-testid="file-tree-rename"
              value={renaming.value}
              onChange={(e) => setRenaming({ ...renaming, value: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === "Enter") submitRename(renaming);
                if (e.key === "Escape") {
                  setRenaming(null);
                  setTreeError(null);
                }
              }}
              style={{ ...INPUT_STYLE, background: colors.bg, border: `1px solid ${colors.active}`, color: colors.textLight }}
            />
          </div>
        )}
        {newFileName !== null && (
          <div style={{ padding: "2px 8px" }}>
            <input
              autoFocus
              placeholder="path/to/file.ext"
              value={newFileName}
              onChange={(e) => setNewFileName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") submitNewFile(newFileName);
                if (e.key === "Escape") setNewFileName(null);
              }}
              onBlur={() => setNewFileName(null)}
              style={{
                width: "100%",
                boxSizing: "border-box",
                background: colors.bg,
                border: `1px solid ${colors.active}`,
                color: colors.textLight,
                fontSize: 11,
                fontFamily: fonts.mono,
                padding: "2px 4px",
                borderRadius: 3,
                outline: "none",
              }}
            />
          </div>
        )}
        {newDirName !== null && (
          <div style={{ padding: "2px 8px" }}>
            <input
              autoFocus
              placeholder="path/to/directory"
              value={newDirName}
              onChange={(e) => setNewDirName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") submitNewDir(newDirName);
                if (e.key === "Escape") setNewDirName(null);
              }}
              onBlur={() => setNewDirName(null)}
              style={{
                width: "100%",
                boxSizing: "border-box",
                background: colors.bg,
                border: `1px solid ${colors.warning}`,
                color: colors.textLight,
                fontSize: 11,
                fontFamily: fonts.mono,
                padding: "2px 4px",
                borderRadius: 3,
                outline: "none",
              }}
            />
          </div>
        )}
        <div
          ref={treeRef}
          data-testid="file-tree-scroll"
          onKeyDown={onTreeKeyDown}
          onDragStart={onTreeDragStart}
          onDragOver={onTreeDragOver}
          onDragLeave={onTreeDragLeave}
          onDragEnd={onTreeDragEnd}
          onDrop={onTreeDrop}
          style={{ flex: 1, overflow: "auto", padding: "2px 0" }}
        >
          {contentActive && (
            <ContentResults content={content} activeHit={activeResult} selectedPath={selectedPath} label={hitLabel} onHover={setActiveResult} onOpen={openHit} onPromote={promoteFile} />
          )}
          {results && results.length === 0 && <div style={{ padding: "4px 8px", color: colors.textDim, fontSize: 11 }}>Nothing matches</div>}
          {results?.map((r, i) => {
            const pathKey = makePathKey(r.root_index, r.rel_path);
            const { name, where } = fileSearchLabel(r, roots);
            const active = i === activeResult;
            return (
              <button
                key={pathKey}
                data-testid="file-search-result"
                data-path={pathKey}
                aria-selected={active}
                onClick={() => openResult(i, false)}
                onDoubleClick={() => openResult(i, true)}
                onMouseEnter={() => setActiveResult(i)}
                onContextMenu={(e) => handleContextMenu(e, pathKey, !!r.is_dir)}
                style={{
                  display: "flex",
                  alignItems: "baseline",
                  gap: 6,
                  width: "100%",
                  padding: "3px 8px",
                  border: "none",
                  background: pathKey === selectedPath ? colors.selectedBg : active ? colors.hoverBg : "none",
                  color: colors.textLight,
                  cursor: "pointer",
                  fontSize: 12,
                  fontFamily: fonts.mono,
                  textAlign: "left",
                  whiteSpace: "nowrap",
                }}
              >
                <span style={{ flexShrink: 0 }}>{r.is_dir ? `${name}/` : name}</span>
                <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", color: colors.textDim, fontSize: 11 }}>{where}</span>
              </button>
            );
          })}
          {!listing &&
            fallbackRoot.map((root) => {
              const rootKey = makePathKey(root.index, "");
              const isRootExpanded = expandedDirs.has(rootKey);
              const isRootSelected = selectedDir === rootKey;
              const isRootDropTarget = dropTarget === rootKey;
              return (
                <div key={root.index}>
                  <HoverTip text={root.name} when={nameCutOff}>
                    <button
                      data-testid="file-tree-root"
                      data-root={root.index}
                      aria-expanded={isRootExpanded}
                      onClick={() => {
                        setSelectedDir(rootKey);
                        if (isRootExpanded) {
                          toggleDir(rootKey);
                        } else {
                          toggleDir(rootKey);
                          if (!dirContents.has(rootKey)) loadDir(".", root.index);
                        }
                      }}
                      onContextMenu={(e) => handleContextMenu(e, rootKey, true)}
                      style={{
                        display: "flex",
                        alignItems: "center",
                        gap: 4,
                        width: "max-content",
                        minWidth: "100%",
                        flexShrink: 0,
                        padding: "3px 8px",
                        border: "none",
                        background: isRootDropTarget ? colors.hoverBg : isRootSelected ? colors.dirSelectedBg : "none",
                        outline: isRootDropTarget ? `1px solid ${colors.active}` : undefined,
                        outlineOffset: -1,
                        color: colors.textLight,
                        cursor: "pointer",
                        fontSize: 12,
                        fontFamily: fonts.mono,
                        fontWeight: 700,
                        textAlign: "left",
                        whiteSpace: "nowrap",
                      }}
                      onMouseEnter={(e) => {
                        if (!isRootSelected) e.currentTarget.style.backgroundColor = colors.hoverBg;
                      }}
                      onMouseLeave={(e) => {
                        if (!isRootSelected) e.currentTarget.style.backgroundColor = "transparent";
                      }}
                    >
                      <svg
                        width="10"
                        height="10"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        style={{ flexShrink: 0, opacity: 0.5, transform: isRootExpanded ? "rotate(90deg)" : "rotate(0deg)", transition: "transform 0.15s" }}
                      >
                        <polyline points="9 18 15 12 9 6" />
                      </svg>
                      <svg
                        width="12"
                        height="12"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        style={{ flexShrink: 0, opacity: 0.6 }}
                      >
                        <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
                      </svg>
                      {root.name}
                    </button>
                  </HoverTip>
                  {isRootExpanded && (
                    <FileTree
                      entries={dirContents.get(rootKey) || []}
                      dirContents={dirContents}
                      expandedDirs={expandedDirs}
                      selectedPath={selectedPath}
                      previewTab={previewTab}
                      selectedDir={selectedDir}
                      depth={1}
                      parentPath={rootKey}
                      rootIndex={root.index}
                      onDirClick={(pathKey) => {
                        setSelectedDir(pathKey);
                        toggleDir(pathKey);
                      }}
                      onFileClick={(path) => openFile(path)}
                      onFileDoubleClick={(path) => promoteFile(path)}
                      onContextMenu={handleContextMenu}
                      gitIndex={gitIndexes.get(root.index)}
                      dropTarget={dropTarget}
                    />
                  )}
                </div>
              );
            })}
        </div>
      </div>
      {contextMenu && <ContextMenu x={contextMenu.x} y={contextMenu.y} items={getContextMenuItems(contextMenu)} onClose={() => setContextMenu(null)} />}
    </FilePanel>
  );
}

const INPUT_STYLE: React.CSSProperties = {
  width: "100%",
  boxSizing: "border-box",
  fontSize: 11,
  fontFamily: fonts.mono,
  padding: "2px 4px",
  borderRadius: 3,
  outline: "none",
};
