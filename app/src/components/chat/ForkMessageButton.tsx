import { useState } from "react";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { Spinner } from "./ExplainButton";
import { HoverTip } from "./HoverTip";

/** What a message action button says, per action. */
const ACTIONS = {
  fork: {
    label: "+fork",
    failed: "Fork failed",
    hint: "Fork here\nOpens a new thread whose conversation ends at this message. This one stays as it is.",
    failedHint: "Forking failed",
    testId: "fork-message-btn",
  },
  rewind: {
    label: "↺ rewind",
    failed: "Rewind failed",
    hint: "Rewind here\nThe agent forgets everything after this message. The chat, files and commits stay as they are, and the old session stays in Sessions.",
    failedHint: "Rewinding failed",
    testId: "rewind-message-btn",
  },
} as const;

export type MessageAction = keyof typeof ACTIONS;

/**
 * A chat bubble's "+fork" or "↺ rewind": forks the conversation at the
 * message into a new thread, or rewinds this one to it. Shown while its
 * bubble is hovered, and while the action runs or after it failed (red, the
 * error on hover; a click tries again). onRun resolving without doing
 * anything, such as a declined confirm, leaves the button as it was.
 */
export function ForkMessageButton({ action = "fork", onRun, visible, style }: { action?: MessageAction; onRun: () => Promise<void>; visible: boolean; style?: React.CSSProperties }) {
  const { colors } = useTheme();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const a = ACTIONS[action];
  const color = error ? colors.error : colors.textDim;
  const onClick = () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    onRun()
      .catch((err: unknown) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };

  return (
    <HoverTip text={error ? `${a.failedHint}\n${error}\nClick to try again.` : a.hint}>
      <button
        type="button"
        data-testid={a.testId}
        data-state={busy ? "pending" : error ? "error" : ""}
        onClick={onClick}
        style={{
          display: "inline-flex",
          alignItems: "center",
          gap: 4,
          padding: "0 8px",
          height: 20,
          marginTop: 6,
          background: "transparent",
          border: `1px solid ${color}`,
          borderRadius: 8,
          color,
          cursor: busy ? "default" : "pointer",
          fontFamily: fonts.mono,
          fontSize: 11,
          lineHeight: 1,
          opacity: visible || busy || error ? 1 : 0,
          transition: "opacity 0.12s ease",
          ...style,
        }}
        onMouseEnter={(e) => {
          if (!error) e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          if (!error) e.currentTarget.style.color = colors.textDim;
        }}
      >
        {busy && <Spinner />}
        {error ? a.failed : a.label}
      </button>
    </HoverTip>
  );
}
