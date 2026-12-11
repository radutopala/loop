import { useTheme } from "../../ThemeContext";
import type { LineNumbers, NumberColumn } from "../../utils/diffLines";

interface LineNumberCellsProps {
  columns: NumberColumn[];
  /** The row's numbers. Without one, dots stand for the lines a gap hides. */
  line?: LineNumbers;
  background?: string;
}

/** A diff row's line numbers, each cell as wide as its column's longest one. */
export function LineNumberCells({ columns, line, background }: LineNumberCellsProps) {
  const { colors } = useTheme();
  return columns.map(({ key, digits }) => (
    <span
      key={key}
      data-line-number={key}
      style={{
        boxSizing: "border-box",
        width: `calc(${digits}ch + 12px)`,
        padding: "0 6px",
        flexShrink: 0,
        textAlign: "right",
        color: colors.textDim,
        backgroundColor: background,
        userSelect: "none",
        fontSize: 11,
      }}
    >
      {line ? line[key] : "·".repeat(Math.min(3, digits))}
    </span>
  ));
}
