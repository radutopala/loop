import { useRef, useState } from "react";
import type { ByteSearch, ByteSearchSpec, FileBytes, FileLines, LineSearch, LineSearchSpec, LinesView } from "../../api/files";
import type { LargeFileState } from "../../hooks/useEditorState";
import { useTheme } from "../../ThemeContext";
import { type HexLayout, hexLines, hexSearch } from "./hexView";
import { type BinaryView, LargeFileView } from "./LargeFileView";

interface LargeFileModesProps {
  relPath: string;
  state: LargeFileState;
  /** Reads lines of the file, or with view its strings. */
  readLines: (start: number, count: number, view?: LinesView) => Promise<FileLines>;
  /** Finds the next matching line, or string with view. */
  searchLines: (spec: LineSearchSpec, from: number, back: boolean, view?: LinesView) => Promise<LineSearch>;
  /** Reads bytes of the file. */
  readBytes: (offset: number, count: number) => Promise<FileBytes>;
  /** Finds the next match in the file's bytes. */
  searchBytes: (spec: ByteSearchSpec, from: number, back: boolean) => Promise<ByteSearch>;
  /** Opens the file in the Database panel; offered in the header when set. */
  onOpenDatabase?: () => void;
}

const VIEWS: { view: BinaryView; label: string }[] = [
  { view: "hex", label: "Hex" },
  { view: "strings", label: "Strings" },
];

/** A file read a window at a time: its lines, or once it turns out binary,
 * its hex rows or strings, switched in the header. */
export function LargeFileModes({ relPath, state, readLines, searchLines, readBytes, searchBytes, onOpenDatabase }: LargeFileModesProps) {
  const { colors } = useTheme();
  const [view, setView] = useState<BinaryView | null>(null);
  // Shared by the hex reads and searches, across renders.
  const layout = useRef<HexLayout>({ width: 8, size: 0 }).current;

  const openButton = onOpenDatabase && (
    <button
      type="button"
      data-testid="editor-open-database"
      onClick={onOpenDatabase}
      style={{ fontSize: 12, padding: "1px 8px", border: `1px solid ${colors.inputBorder}`, borderRadius: 4, cursor: "pointer", background: "transparent", color: colors.text }}
    >
      Open in Database
    </button>
  );
  const toolbar = view && (
    <>
      <span role="group" aria-label="Binary view" style={{ display: "inline-flex", border: `1px solid ${colors.inputBorder}`, borderRadius: 4, overflow: "hidden" }}>
        {VIEWS.map(({ view: v, label }) => (
          <button
            key={v}
            type="button"
            aria-pressed={view === v}
            onClick={() => setView(v)}
            style={{
              fontSize: 12,
              padding: "1px 8px",
              border: "none",
              cursor: "pointer",
              background: view === v ? colors.surface : "transparent",
              color: view === v ? colors.text : colors.textDim,
            }}
          >
            {label}
          </button>
        ))}
      </span>
      {openButton}
    </>
  );

  if (view === "hex") {
    return <LargeFileView key="hex" relPath={relPath} state={state} view="hex" toolbar={toolbar} read={hexLines(readBytes, layout)} search={hexSearch(searchBytes, layout)} />;
  }
  if (view === "strings") {
    return (
      <LargeFileView
        key="strings"
        relPath={relPath}
        state={state}
        view="strings"
        toolbar={toolbar}
        read={(start, count) => readLines(start, count, "strings")}
        search={(spec, from, back) => searchLines(spec, from, back, "strings")}
      />
    );
  }
  return (
    <LargeFileView
      key="text"
      relPath={relPath}
      state={state}
      toolbar={openButton}
      read={(start, count) => readLines(start, count)}
      search={(spec, from, back) => searchLines(spec, from, back)}
      onBinary={() => setView("hex")}
    />
  );
}
