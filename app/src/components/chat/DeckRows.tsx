import { type ReactNode, useState } from "react";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { elapsed } from "../../utils/workflowHelpers";
import { DECK_MS } from "./DeckCard";

/** From how many rows a bar folds into one summary line. */
export const FOLD_AT = 3;
/** How many rows an opened bar shows before it scrolls. */
const OPEN_ROWS = 5;
/** A row's height, measured: 25px, and 1px more for the divider above each but the first. */
const ROW_PX = 26;

/**
 * useDeckFold holds whether a bar of count rows is open: it folds from
 * FOLD_AT rows, and one that stops folding starts closed when it folds
 * again. The bar flattens its DeckCard while open, and hands DeckRows the
 * rest.
 */
export function useDeckFold(count: number) {
  const [open, setOpen] = useState(false);
  if (count < FOLD_AT && open) setOpen(false);
  return { open, toggle: () => setOpen((v) => !v) };
}

interface DeckRowsProps {
  /** What the rows are, plural: "monitors". */
  noun: string;
  /** When each row's item started, in row order. */
  startedAt: string[];
  testId: string;
  /** From useDeckFold. */
  fold: { open: boolean; toggle: () => void };
  /** The rows, each with a top border but the first. */
  children: ReactNode;
}

/**
 * DeckRows holds the rows of a deck bar (monitors, background tasks). A
 * few show as they are. From FOLD_AT on they fold into one line saying how
 * many there are and how long the oldest has run, so a busy channel doesn't
 * push the chat off the screen: a click opens them, up to OPEN_ROWS tall,
 * scrolling past that.
 */
export function DeckRows({ noun, startedAt, testId, fold, children }: DeckRowsProps) {
  const { colors } = useTheme();
  if (startedAt.length < FOLD_AT) return children;
  const { open, toggle } = fold;

  const oldest = startedAt.reduce((a, b) => (Date.parse(b) < Date.parse(a) ? b : a));
  return (
    <>
      <button
        data-testid={`${testId}-summary`}
        aria-expanded={open}
        onClick={toggle}
        title={open ? `Hide the ${noun}` : `Show the ${noun}`}
        style={{
          display: "flex",
          alignItems: "center",
          gap: 8,
          width: "100%",
          padding: "4px 18px",
          border: "none",
          background: "transparent",
          color: colors.textMuted,
          fontSize: 12,
          textAlign: "left",
          cursor: "pointer",
        }}
      >
        <span>
          <span style={{ fontWeight: 700, color: colors.text }}>{startedAt.length}</span> {noun}
          <span style={{ color: colors.textDim }}> · longest {elapsed(oldest, null)}</span>
        </span>
        <span style={{ marginLeft: "auto", fontFamily: fonts.mono, display: "inline-block", transition: `transform ${DECK_MS}ms ease-out`, transform: open ? "rotate(90deg)" : undefined }}>›</span>
      </button>
      <div
        data-testid={`${testId}-rows`}
        aria-hidden={!open || undefined}
        inert={!open || undefined}
        style={{
          maxHeight: open ? OPEN_ROWS * ROW_PX : 0,
          overflowY: open ? "auto" : "hidden",
          borderTop: open ? `1px solid ${colors.border}` : undefined,
          transition: `max-height ${DECK_MS}ms ease-out`,
        }}
      >
        {children}
      </div>
    </>
  );
}
