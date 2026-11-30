import { useState } from "react";
import { grepMemoryFiles, type MemoryFileInfo } from "../../api/loopApi";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { contentHits, useContentSearch } from "./contentSearch";
import { nextSearchIndex } from "./fileSearch";
import { matchMemoryFiles, memoryFileLabel } from "./memorySearch";
import { ContentResults, SearchBar } from "./SearchControls";

// ── Tree data structure ──

export interface TreeNode {
  name: string;
  fullPath?: string;
  children: TreeNode[];
  isDir: boolean;
  key: string;
}

// ── File icon (matches EditorPanel style for .md) ──

export function MemoryFileIcon() {
  const color = "#519aba"; // .md color from EditorPanel
  return (
    <svg width="12" height="12" viewBox="0 0 24 24" style={{ flexShrink: 0 }}>
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" fill="none" stroke={color} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" opacity="0.7" />
      <polyline points="14 2 14 8 20 8" fill="none" stroke={color} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" opacity="0.7" />
      <text x="12" y="18" textAnchor="middle" fill={color} fontSize="7" fontWeight="bold" fontFamily={fonts.mono}>
        M
      </text>
    </svg>
  );
}

// ── Recursive tree node ──

function MemoryTreeNode({
  node,
  depth,
  expandedDirs,
  selectedPath,
  onDirToggle,
  onFileClick,
  onFileDoubleClick,
}: {
  node: TreeNode;
  depth: number;
  expandedDirs: Set<string>;
  selectedPath: string | null;
  onDirToggle: (key: string) => void;
  onFileClick: (path: string) => void;
  onFileDoubleClick: (path: string) => void;
}) {
  const { colors } = useTheme();
  const isExpanded = expandedDirs.has(node.key);

  if (node.isDir) {
    return (
      <div>
        <button
          onClick={() => onDirToggle(node.key)}
          title={node.name}
          style={{
            display: "flex",
            alignItems: "center",
            gap: 4,
            width: "max-content",
            minWidth: "100%",
            padding: `3px 8px 3px ${8 + depth * 16}px`,
            border: "none",
            background: "none",
            color: colors.textLight,
            cursor: "pointer",
            fontSize: 12,
            fontFamily: fonts.mono,
            fontWeight: depth === 0 ? 700 : 400,
            textAlign: "left",
            whiteSpace: "nowrap",
          }}
          onMouseEnter={(e) => {
            e.currentTarget.style.backgroundColor = colors.hoverBg;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.backgroundColor = "transparent";
          }}
        >
          <svg
            width="10"
            height="10"
            viewBox="0 0 10 10"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.5"
            style={{ flexShrink: 0, opacity: 0.6, transform: isExpanded ? "rotate(90deg)" : "none", transition: "transform 0.1s" }}
          >
            <polyline points="3,1 7,5 3,9" />
          </svg>
          <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ flexShrink: 0, opacity: 0.6 }}>
            <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
          </svg>
          {node.name}
        </button>
        {isExpanded &&
          node.children.map((child) => (
            <MemoryTreeNode
              key={child.key}
              node={child}
              depth={depth + 1}
              expandedDirs={expandedDirs}
              selectedPath={selectedPath}
              onDirToggle={onDirToggle}
              onFileClick={onFileClick}
              onFileDoubleClick={onFileDoubleClick}
            />
          ))}
      </div>
    );
  }

  const isSelected = node.fullPath === selectedPath;
  return (
    <button
      onClick={() => {
        if (node.fullPath) onFileClick(node.fullPath);
      }}
      onDoubleClick={() => {
        if (node.fullPath) onFileDoubleClick(node.fullPath);
      }}
      title={node.fullPath}
      style={{
        display: "flex",
        alignItems: "center",
        gap: 4,
        width: "max-content",
        minWidth: "100%",
        padding: `3px 8px 3px ${8 + depth * 16}px`,
        border: "none",
        background: isSelected ? colors.selectedBg : "none",
        color: isSelected ? colors.textLight : colors.text,
        cursor: "pointer",
        fontSize: 12,
        fontFamily: fonts.mono,
        textAlign: "left",
        whiteSpace: "nowrap",
      }}
      onMouseEnter={(e) => {
        if (!isSelected) e.currentTarget.style.backgroundColor = colors.hoverBg;
      }}
      onMouseLeave={(e) => {
        if (!isSelected) e.currentTarget.style.backgroundColor = "transparent";
      }}
    >
      <span style={{ width: 10, flexShrink: 0 }} />
      <MemoryFileIcon />
      {node.name}
    </button>
  );
}

// ── File list sidebar ──

export interface MemoryFileListProps {
  channelId: string;
  /** The files the tree shows, for the name search. */
  files: MemoryFileInfo[];
  tree: TreeNode[];
  treeWidth: number;
  treeMinWidth: number;
  treeMaxWidth: number;
  treeResizing: boolean;
  expandedDirs: Set<string>;
  selectedPath: string | null;
  onLoadFiles: () => void;
  onTreeResize: (e: React.MouseEvent) => void;
  onDirToggle: (key: string) => void;
  onFileClick: (path: string) => void;
  onFileDoubleClick: (path: string) => void;
  /** Opens a content search match: its file, at its 1-based line. */
  onOpenAtLine: (path: string, line: number) => void;
}

/** A content search result file's label: its key is its path. */
const hitLabel = (file: { rel_path: string }) => ({ key: file.rel_path, ...memoryFileLabel(file.rel_path) });

export function MemoryFileList({
  channelId,
  files,
  tree,
  treeWidth,
  treeMinWidth,
  treeMaxWidth,
  treeResizing,
  expandedDirs,
  selectedPath,
  onLoadFiles,
  onTreeResize,
  onDirToggle,
  onFileClick,
  onFileDoubleClick,
  onOpenAtLine,
}: MemoryFileListProps) {
  const { colors } = useTheme();
  const [query, setQuery] = useState("");
  const [activeResult, setActiveResult] = useState(0);
  // Content mode searches inside the files; the name search is off then.
  const [contentMode, setContentMode] = useState(false);
  const [regex, setRegex] = useState(false);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const results = contentMode ? null : matchMemoryFiles(files, query);
  const content = useContentSearch(channelId, query, { regex, caseSensitive }, contentMode, grepMemoryFiles);
  const contentActive = contentMode && query.trim() !== "";
  const hits = content.state === "done" ? contentHits(content.result.files) : [];
  const searchCount = contentMode ? hits.length : (results?.length ?? 0);

  // A new query or result set starts at its first result. It resets while
  // rendering, not in an effect: an effect lands after the results show, and
  // would undo a key pressed in between.
  const resultKey = results?.map((f) => f.file_path).join("\n");
  const [shown, setShown] = useState({ resultKey, content });
  if (shown.resultKey !== resultKey || shown.content !== content) {
    setShown({ resultKey, content });
    setActiveResult(0);
  }

  const openResult = (index: number, promote: boolean) => {
    const f = results?.[index];
    if (!f) return;
    if (promote) onFileDoubleClick(f.file_path);
    else onFileClick(f.file_path);
  };
  const openHit = (index: number) => {
    const hit = hits[index];
    if (hit) onOpenAtLine(hit.file.rel_path, hit.line);
  };

  return (
    <>
      {/* File tree -- matches EditorPanel style */}
      <div
        style={{
          width: treeWidth,
          minWidth: treeMinWidth,
          maxWidth: treeMaxWidth,
          overflow: "auto",
          flexShrink: 0,
          display: "flex",
          flexDirection: "column",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", padding: "4px 8px 2px", flexShrink: 0 }}>
          <span style={{ flex: 1, fontSize: 10, fontWeight: 700, color: colors.textDim, textTransform: "uppercase", letterSpacing: 1 }}>Files</span>
          <button
            onClick={onLoadFiles}
            title="Refresh files"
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
        </div>
        <SearchBar
          testId="memory-search"
          query={query}
          onQuery={setQuery}
          placeholders={{ names: "Search memory files", contents: "Search in memory files" }}
          contentsTips={{
            on: "Matching lines in every memory file, grouped by file; a click opens the file at the line",
            off: "The search matches file paths; turn on to search inside the files",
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
        <div style={{ flex: 1, overflow: "auto", padding: "2px 0" }}>
          {contentActive && (
            <ContentResults content={content} activeHit={activeResult} selectedPath={selectedPath} label={hitLabel} onHover={setActiveResult} onOpen={openHit} onPromote={onFileDoubleClick} />
          )}
          {results && results.length === 0 && <div style={{ padding: "4px 8px", color: colors.textDim, fontSize: 11 }}>Nothing matches</div>}
          {results?.map((f, i) => {
            const { name, where } = memoryFileLabel(f.file_path);
            const active = i === activeResult;
            return (
              <button
                key={f.file_path}
                type="button"
                data-testid="memory-search-result"
                data-path={f.file_path}
                aria-selected={active}
                title={f.file_path}
                onClick={() => openResult(i, false)}
                onDoubleClick={() => openResult(i, true)}
                onMouseEnter={() => setActiveResult(i)}
                style={{
                  display: "flex",
                  alignItems: "baseline",
                  gap: 6,
                  width: "100%",
                  padding: "3px 8px",
                  border: "none",
                  background: f.file_path === selectedPath ? colors.selectedBg : active ? colors.hoverBg : "none",
                  color: colors.textLight,
                  cursor: "pointer",
                  fontSize: 12,
                  fontFamily: fonts.mono,
                  textAlign: "left",
                  whiteSpace: "nowrap",
                }}
              >
                <span style={{ flexShrink: 0 }}>{name}</span>
                <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", color: colors.textDim, fontSize: 11 }}>{where}</span>
              </button>
            );
          })}
          {/* The tree hides while search results show in its place. */}
          {!results &&
            !contentActive &&
            tree.map((root) => (
              <MemoryTreeNode
                key={root.key}
                node={root}
                depth={0}
                expandedDirs={expandedDirs}
                selectedPath={selectedPath}
                onDirToggle={onDirToggle}
                onFileClick={onFileClick}
                onFileDoubleClick={onFileDoubleClick}
              />
            ))}
        </div>
      </div>
      {/* Tree resize handle */}
      <div
        onMouseDown={onTreeResize}
        style={{
          width: 4,
          cursor: "col-resize",
          backgroundColor: treeResizing ? colors.textDim : "transparent",
          flexShrink: 0,
          borderRight: `1px solid ${colors.border}`,
        }}
        onMouseEnter={(e) => {
          (e.currentTarget as HTMLDivElement).style.backgroundColor = colors.textDim;
        }}
        onMouseLeave={(e) => {
          if (!treeResizing) (e.currentTarget as HTMLDivElement).style.backgroundColor = "transparent";
        }}
      />
    </>
  );
}
