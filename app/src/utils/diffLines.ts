export type DiffLineKind = "add" | "del" | "hunk" | "meta" | "context";

export interface DiffLine {
  kind: DiffLineKind;
  text: string;
  /** The line's number in the old and new file; null where it isn't in that one. */
  oldNum: number | null;
  newNum: number | null;
}

/** Classifies each line of a unified diff for colouring, and numbers those
 * of its hunks. */
export function classifyDiffLines(diff: string): DiffLine[] {
  const lines = diff.split("\n");
  if (lines.length > 0 && lines[lines.length - 1] === "") lines.pop();
  let oldNum = 0;
  let newNum = 0;
  // How many lines the current hunk has left, by its header.
  let oldLeft = 0;
  let newLeft = 0;
  return lines.map((text) => {
    const inHunk = oldLeft > 0 || newLeft > 0;
    const line = (kind: DiffLineKind): DiffLine => ({ kind, text, oldNum: null, newNum: null });
    // In a hunk, these are an added "++" or a removed "--" line.
    if (!inHunk && (text.startsWith("+++") || text.startsWith("---"))) return line("meta");
    if (text.startsWith("@@")) {
      const m = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(text);
      if (m) {
        oldNum = Number(m[1]);
        oldLeft = Number(m[2] ?? 1);
        newNum = Number(m[3]);
        newLeft = Number(m[4] ?? 1);
      }
      return line("hunk");
    }
    const kind = text.startsWith("+") ? "add" : text.startsWith("-") ? "del" : "context";
    // "\ No newline at end of file" is about the line above it.
    if (!inHunk || text.startsWith("\\")) return line(kind);
    const numbered = line(kind);
    if (kind !== "add") {
      numbered.oldNum = oldNum++;
      oldLeft--;
    }
    if (kind !== "del") {
      numbered.newNum = newNum++;
      newLeft--;
    }
    return numbered;
  });
}

export type LineNumbers = Pick<DiffLine, "oldNum" | "newNum">;

export interface NumberColumn {
  key: "oldNum" | "newNum";
  digits: number;
}

/** The line number columns a diff needs, each with the digits of its longest
 * number. One with no numbers, such as the old file's when the diff adds the
 * whole file, is left out. */
export function numberColumns(lines: LineNumbers[]): NumberColumn[] {
  return (["oldNum", "newNum"] as const).flatMap((key) => {
    const max = lines.reduce((m, l) => Math.max(m, l[key] ?? 0), 0);
    return max > 0 ? [{ key, digits: String(max).length }] : [];
  });
}
