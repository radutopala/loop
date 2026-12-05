import { fonts } from "../../theme";

interface StatusPillProps {
  label: string;
  color: string;
  /** Only a plugin badge has a tooltip: the status pills leave theirs to the row's info popup. */
  title?: string;
  marginLeft?: number | string;
  /** How far under the top of a closed deck the pill sits; 0 or unset is a pill on its own. */
  depth?: number;
  /** Fills a deck's pills, so the top one hides the label of the ones under it. */
  background?: string;
  /** A dashed border: the pill stands for sessions further down a collapsed row. */
  dashed?: boolean;
}

/** How far each pill under the top of a closed deck peeks out, right and up. */
const DECK_STEP_X = 3;
const DECK_STEP_Y = 1;

export function StatusPill({ label, color, title, marginLeft, depth = 0, background, dashed }: StatusPillProps) {
  return (
    <span
      title={title}
      data-pill={label}
      style={{
        flexShrink: 0,
        fontSize: 9,
        fontFamily: fonts.mono,
        lineHeight: 1,
        padding: "2px 4px",
        borderRadius: 3,
        color: depth > 0 ? "transparent" : color,
        border: `1px ${dashed ? "dashed" : "solid"} ${color}`,
        marginLeft,
        background,
        ...(background !== undefined && { gridArea: "1 / 1", transform: `translate(${depth * DECK_STEP_X}px, ${-depth * DECK_STEP_Y}px)` }),
      }}
    >
      {label}
    </span>
  );
}

interface PillDeckProps {
  pills: { key: string; label: string; color: string }[];
  /** Lays the pills out side by side, as while the row is hovered. */
  open: boolean;
  /** The row's background, filled behind every closed pill. */
  background: string;
  marginLeft?: number | string;
  /** Space between open pills, for a row that has no flex gap of its own. */
  spacing?: number;
  dashed?: boolean;
}

/**
 * The pills that need you, stacked as a deck: the first one, the most urgent,
 * on top, with the edges of the rest peeking out behind it. A row with one
 * pill, or an open row, shows them side by side.
 */
export function PillDeck({ pills, open, background, marginLeft, spacing, dashed }: PillDeckProps) {
  if (pills.length === 0) return null;
  if (open || pills.length === 1) {
    return pills.map((p, i) => <StatusPill key={p.key} label={p.label} color={p.color} marginLeft={i === 0 ? marginLeft : spacing} dashed={dashed} />);
  }
  return (
    <span data-pill-deck={pills.length} style={{ display: "inline-grid", flexShrink: 0, marginLeft, paddingRight: (pills.length - 1) * DECK_STEP_X }}>
      {pills
        .map((p, i) => <StatusPill key={p.key} label={p.label} color={p.color} depth={i} background={background} dashed={dashed} />)
        // Later siblings paint on top, so the deck's top pill goes last.
        .reverse()}
    </span>
  );
}

interface RollupPillsProps {
  /** The pills lit below, with how many sessions hold each. */
  pills: { key: string; label: string; color: string; count: number }[];
  /** An agent or review runs below. */
  running: boolean;
  runningColor: string;
  open: boolean;
  background: string;
  marginLeft?: number | string;
}

/**
 * What a collapsed row hides: the pills of the sessions under it, dashed so
 * they don't read as the row's own, and a ring when an agent runs down there.
 */
export function RollupPills({ pills, running, runningColor, open, background, marginLeft }: RollupPillsProps) {
  if (pills.length === 0 && !running) return null;
  return (
    <span data-testid="sidebar-rollup" style={{ display: "inline-flex", alignItems: "center", gap: 4, flexShrink: 0, marginLeft }}>
      <PillDeck pills={pills.map((p) => ({ key: p.key, label: p.count > 1 ? `${p.label}×${p.count}` : p.label, color: p.color }))} open={open} background={background} spacing={4} dashed />
      {running && <span data-testid="sidebar-rollup-running" style={{ width: 6, height: 6, boxSizing: "border-box", borderRadius: "50%", border: `1.5px solid ${runningColor}`, flexShrink: 0 }} />}
    </span>
  );
}
