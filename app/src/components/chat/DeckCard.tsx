import { type CSSProperties, type ReactNode, useEffect, useRef, useState } from "react";
import { useTheme } from "../../ThemeContext";

/** How long a card takes to slide in or out, and to step to a new width. */
export const DECK_MS = 220;

const keyframes = `
@keyframes loop-deck-in { from { grid-template-rows: 0fr; margin-bottom: 0; opacity: 0; } }
@keyframes loop-deck-out { to { grid-template-rows: 0fr; margin-bottom: 0; opacity: 0; } }
@keyframes loop-deck-card-in { from { transform: translateY(100%); } }
@keyframes loop-deck-card-out { to { transform: translateY(100%); } }
@media (prefers-reduced-motion: reduce) { .loop-deck, .loop-deck * { animation: none !important; transition: none !important; } }
`;

interface DeckCardProps {
  /** How many deck cards sit between this one and the composer: 0 rests on it. */
  depth: number;
  /** Whether the card shows: it slides in when this turns true, and out when it turns false. */
  show: boolean;
  /** The card's border, e.g. `1px solid #333`. */
  border: string;
  /** Styles for the card itself, on top of the deck's. */
  style?: CSSProperties;
  /** Stands the card up and lights it, as when its rows are open to be used. */
  flat?: boolean;
  testId?: string;
  children: ReactNode;
}

/**
 * DeckCard is a card of the deck above the composer: the queued tray, the
 * task-run notice, background tasks and monitors. Each runs into the one
 * below it, rounded on top only and one step (24px a side) narrower, so the
 * deck reads as one stack on the composer. Depth says how many cards are
 * below: the gutter grows 24px a side per card, which holds the inset in a
 * narrow column, where the max widths alone would all clamp to the same
 * width.
 *
 * The deck reads in depth: each card further back is greyer and a little dimmer,
 * and sits in the shadow of what is in front of it, the front card in the
 * composer's; each has a lit top edge. A
 * flat card (one whose rows are open) lights up, keeping its width and
 * shade.
 *
 * A card slides up from behind the one below as it shows and back down as
 * it goes, while the deck makes room or closes up. While it goes it keeps
 * what it last showed, as its owner has nothing left to show by then. One
 * already showing when the card mounts (a channel opening) shows at once.
 */
export function DeckCard({ depth, show, border, style, flat = false, testId, children }: DeckCardProps) {
  const { colors } = useTheme();
  const [prevShow, setPrevShow] = useState(show);
  const [phase, setPhase] = useState<"in" | "out" | null>(null);
  if (show !== prevShow) {
    setPrevShow(show);
    setPhase(show ? "in" : "out");
  }
  const shown = useRef(children);
  if (show) shown.current = children;
  // Each slide ends on a timer of its length rather than on animationend,
  // which an element that stops rendering mid-slide never gets.
  useEffect(() => {
    if (!phase) return;
    const timer = setTimeout(() => setPhase(null), DECK_MS);
    return () => clearTimeout(timer);
  }, [phase]);

  if (!show && phase !== "out") return null;

  const leaving = phase === "out";
  const animation = (name: string) => (phase ? `${name}-${phase} ${DECK_MS}ms ease-out both` : undefined);
  // A step greyer each step back: a neutral grey, so the cards fade into
  // the chat without going dark. Even the front card is a step off the
  // composer, so it reads as a card on it. The step is a background color,
  // which eases as the card moves to a new depth (a gradient would jump),
  // under a fixed fade of a step more grey down the card.
  const step = colors.isDark ? 12 : 6;
  const shade = `color-mix(in srgb, ${colors.surface}, grey ${(depth + 1) * step}%)`;
  const dim = depth > 0 && !flat;
  const ease = `${DECK_MS}ms ease-out`;

  return (
    <div
      className="loop-deck"
      data-testid={testId && `${testId}-deck`}
      data-leaving={leaving || undefined}
      aria-hidden={leaving || undefined}
      style={{
        display: "grid",
        gridTemplateRows: "1fr",
        padding: `0 ${36 + 24 * depth}px`,
        // On the composer, cancel the input bar's 12px top padding so the
        // card meets it with no seam.
        marginBottom: depth === 0 ? -12 : 0,
        transition: `padding ${ease}, margin-bottom ${ease}`,
        animation: animation("loop-deck"),
        pointerEvents: leaving ? "none" : undefined,
      }}
    >
      <style>{keyframes}</style>
      <div
        style={{
          minHeight: 0,
          overflow: "hidden",
          display: "flex",
          justifyContent: "center",
          opacity: dim ? Math.max(0.75, 1 - 0.08 * depth) : undefined,
          transition: `opacity ${ease}`,
        }}
      >
        <div
          data-testid={testId}
          style={{
            width: "100%",
            maxWidth: 744 - 48 * depth,
            boxSizing: "border-box",
            borderRadius: "12px 12px 0 0",
            overflow: "hidden",
            border,
            borderBottom: "none",
            backgroundColor: shade,
            backgroundImage: `linear-gradient(transparent, rgba(128,128,128,${step / 100}))`,
            // A lit top edge, and the shadow of what is in front: the next card,
            // or the composer for the front card.
            boxShadow: `inset 0 1px 0 rgba(255,255,255,${colors.isDark ? 0.09 - 0.02 * Math.min(depth, 3) : 0.6}), inset 0 -10px 12px -6px rgba(0,0,0,${colors.isDark ? 0.3 : 0.15})`,
            fontSize: 12,
            transition: `max-width ${ease}, background-color ${ease}`,
            animation: animation("loop-deck-card"),
            ...style,
          }}
        >
          {leaving ? shown.current : children}
        </div>
      </div>
    </div>
  );
}
