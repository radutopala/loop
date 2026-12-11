import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { classifyDiffLines, numberColumns } from "../../utils/diffLines";

interface UnifiedDiffProps {
  diff: string;
  testId?: string;
  /** Wraps long lines, indented past their +/- marker, instead of scrolling. */
  wrap?: boolean;
  /** Shows each line's number in the old and the new file, if it has any there. */
  lineNumbers?: boolean;
  style?: React.CSSProperties;
}

/** A unified diff, its added, removed and hunk lines coloured. */
export function UnifiedDiff({ diff, testId, wrap, lineNumbers, style }: UnifiedDiffProps) {
  const { colors } = useTheme();
  const lines = classifyDiffLines(diff);
  const columns = lineNumbers ? numberColumns(lines) : [];
  return (
    <pre
      data-testid={testId}
      style={{
        fontSize: 12,
        fontFamily: fonts.mono,
        margin: "0 0 10px",
        padding: "6px 0",
        borderRadius: 6,
        backgroundColor: colors.codeBlockBg,
        color: colors.textDim,
        maxHeight: 320,
        overflow: "auto",
        ...style,
      }}
    >
      {lines.map((line, i) => (
        <div
          key={i}
          style={{
            display: "flex",
            padding: "0 10px",
            whiteSpace: wrap ? "pre-wrap" : "pre",
            // A long path or URL breaks too.
            overflowWrap: wrap ? "anywhere" : undefined,
            color: line.kind === "add" ? colors.diffAddText : line.kind === "del" ? colors.diffDelText : line.kind === "context" ? colors.text : colors.textDim,
            backgroundColor: line.kind === "add" ? colors.diffAddBg : line.kind === "del" ? colors.diffDelBg : line.kind === "hunk" ? colors.diffHunkBg : undefined,
          }}
        >
          {columns.map(({ key, digits }) => (
            <span key={key} style={{ flexShrink: 0, width: `${digits}ch`, marginRight: "1ch", textAlign: "right", color: colors.textDim, userSelect: "none" }}>
              {line[key]}
            </span>
          ))}
          <span style={wrap ? { flex: 1, minWidth: 0, paddingLeft: "1ch", textIndent: "-1ch" } : undefined}>{line.text || " "}</span>
        </div>
      ))}
    </pre>
  );
}
