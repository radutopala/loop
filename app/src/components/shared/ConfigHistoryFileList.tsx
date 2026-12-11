import { useEffect, useRef, useState } from "react";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import { storageGet, storageSet } from "../../utils/storage";
import { HoverTip } from "../chat/HoverTip";
import { FileIcon } from "../panels/EditorFileTree";
import { nextSearchIndex } from "../panels/fileSearch";
import { pathMatches } from "../panels/memorySearch";
import { SearchInput } from "../panels/SearchControls";

const WIDTH_KEY = "loop-config-history-files-width";
const DEFAULT_WIDTH = 320;
const MIN_WIDTH = 180;
const MAX_WIDTH = 600;
// The most of the panel the list takes, which leaves the diff room.
const MAX_SHARE = 0.5;

const clampWidth = (width: number, max = MAX_WIDTH) => Math.max(MIN_WIDTH, Math.min(max, width));

const loadWidth = () => clampWidth(Number(storageGet(WIDTH_KEY)) || DEFAULT_WIDTH);

const splitPath = (file: string) => {
  const slash = file.lastIndexOf("/");
  return { dir: file.slice(0, Math.max(0, slash)), name: file.slice(slash + 1) };
};

/** The files by directory, each in the order given; the .loop dir's own
 * files, which have no directory, come first. */
function byDir(files: string[]): { dir: string; files: string[] }[] {
  const groups = new Map<string, string[]>([["", []]]);
  for (const file of files) {
    const { dir } = splitPath(file);
    groups.set(dir, [...(groups.get(dir) ?? []), file]);
  }
  return [...groups].map(([dir, files]) => ({ dir, files }));
}

/** The files of a .loop dir with recorded revisions, under their
 * directories, with a search by path above them. Dragging its left edge
 * resizes it, and the width is kept for next time. */
export function ConfigHistoryFileList({ files, selected, colors, onSelect }: { files: string[]; selected: string; colors: ColorPalette; onSelect: (file: string) => void }) {
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [hovered, setHovered] = useState<string | null>(null);
  const [width, setWidth] = useState(loadWidth);
  const [resizing, setResizing] = useState(false);
  const [onHandle, setOnHandle] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const activeRow = useRef<HTMLButtonElement>(null);
  const searching = query.trim() !== "";
  const groups = byDir(files.filter((f) => pathMatches(f, query)));
  // The matches as listed, which the arrow keys go through.
  const matches = groups.flatMap((g) => g.files);
  const activeFile = searching ? matches[active] : undefined;

  // The arrow keys keep the highlighted match in view. A search shows every
  // match, so its row is mounted.
  useEffect(() => {
    if (activeFile) activeRow.current!.scrollIntoView({ block: "nearest" });
  }, [activeFile]);

  const startResize = (e: React.MouseEvent) => {
    // Keeps the drag from selecting text.
    e.preventDefault();
    setResizing(true);
    const startX = e.clientX;
    // As shown, which a narrow window makes less than the width kept.
    const startWidth = box.current!.getBoundingClientRect().width;
    const max = Math.min(MAX_WIDTH, box.current!.parentElement!.getBoundingClientRect().width * MAX_SHARE);
    const onMove = (ev: MouseEvent) => {
      const next = clampWidth(startWidth - (ev.clientX - startX), max);
      setWidth(next);
      storageSet(WIDTH_KEY, String(next));
    };
    const onUp = () => {
      setResizing(false);
      document.removeEventListener("mousemove", onMove);
      document.removeEventListener("mouseup", onUp);
    };
    document.addEventListener("mousemove", onMove);
    document.addEventListener("mouseup", onUp);
  };

  const toggle = (dir: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(dir)) next.add(dir);
      return next;
    });

  return (
    <div ref={box} data-testid="config-history-files" style={{ position: "relative", width, maxWidth: `${MAX_SHARE * 100}%`, flexShrink: 0, display: "flex", minHeight: 0 }}>
      {/* Fills the gap between the diff and the list. */}
      <div
        data-testid="config-history-files-resize"
        onMouseDown={startResize}
        onMouseEnter={() => setOnHandle(true)}
        onMouseLeave={() => setOnHandle(false)}
        style={{ position: "absolute", top: 0, bottom: 0, left: -12, width: 12, display: "flex", justifyContent: "center", cursor: "col-resize" }}
      >
        <div style={{ width: 4, borderRadius: 2, backgroundColor: resizing || onHandle ? colors.textDim : "transparent" }} />
      </div>
      <div style={{ flex: 1, minWidth: 0, display: "flex", flexDirection: "column", minHeight: 0, border: `1px solid ${colors.border}`, borderRadius: 6, overflow: "hidden" }}>
        <div style={{ display: "flex", padding: 6, flexShrink: 0, borderBottom: `1px solid ${colors.border}` }}>
          <SearchInput
            testId="config-history-file-search"
            value={query}
            placeholder="Search files"
            onChange={(q) => {
              setQuery(q);
              setActive(0);
            }}
            onKeyDown={(e) => {
              const next = searching ? nextSearchIndex(e.key, active, matches.length) : null;
              if (next !== null) {
                e.preventDefault();
                setActive(next);
              } else if (e.key === "Enter" && activeFile) {
                onSelect(activeFile);
              } else if (e.key === "Escape" && query) {
                // Clears the search instead of closing the settings.
                e.stopPropagation();
                setQuery("");
              }
            }}
          />
        </div>
        <div style={{ flex: 1, minHeight: 0, overflow: "auto", padding: "4px 0" }}>
          {matches.length === 0 && <div style={{ padding: "4px 8px", color: colors.textDim, fontSize: 11 }}>Nothing matches</div>}
          {groups.map(({ dir, files }) => {
            // A search shows its matches in collapsed directories too.
            const open = searching || !collapsed.has(dir);
            return (
              <div key={dir}>
                {dir && (
                  <button
                    type="button"
                    data-testid="config-history-dir"
                    aria-expanded={open}
                    disabled={searching}
                    onClick={() => toggle(dir)}
                    style={{
                      display: "flex",
                      alignItems: "center",
                      gap: 4,
                      width: "100%",
                      padding: "3px 8px",
                      border: "none",
                      background: "none",
                      color: colors.textMuted,
                      cursor: searching ? "default" : "pointer",
                      fontSize: 12,
                      fontFamily: fonts.mono,
                      textAlign: "left",
                    }}
                  >
                    <svg
                      width="10"
                      height="10"
                      viewBox="0 0 10 10"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.5"
                      style={{ flexShrink: 0, opacity: 0.6, transform: open ? "rotate(90deg)" : "none", transition: "transform 0.1s" }}
                    >
                      <polyline points="3,1 7,5 3,9" />
                    </svg>
                    <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{dir}</span>
                    <span style={{ flexShrink: 0, color: colors.textDim, fontSize: 10 }}>{files.length}</span>
                  </button>
                )}
                {open &&
                  files.map((file) => (
                    <HoverTip key={file} text={file}>
                      <button
                        ref={file === activeFile ? activeRow : undefined}
                        type="button"
                        data-testid="config-history-file"
                        data-file={file}
                        aria-current={file === selected}
                        onClick={() => onSelect(file)}
                        onMouseEnter={() => setHovered(file)}
                        onMouseLeave={() => setHovered(null)}
                        style={{
                          display: "flex",
                          alignItems: "center",
                          gap: 4,
                          flex: 1,
                          minWidth: 0,
                          padding: `3px 8px 3px ${dir ? 22 : 8}px`,
                          border: "none",
                          background: file === selected ? colors.selectedBg : file === activeFile || file === hovered ? colors.hoverBg : "none",
                          color: file === selected ? colors.textLight : colors.text,
                          cursor: "pointer",
                          fontSize: 12,
                          fontFamily: fonts.mono,
                          textAlign: "left",
                        }}
                      >
                        <FileIcon name={splitPath(file).name} />
                        <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{splitPath(file).name}</span>
                      </button>
                    </HoverTip>
                  ))}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
