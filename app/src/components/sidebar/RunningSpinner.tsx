import type { CSSProperties } from "react";

/** RunningSpinner is the ring that turns while a session's agent works. */
export function RunningSpinner({ color, testId, style }: { color: string; testId?: string; style?: CSSProperties }) {
  return (
    <span
      data-testid={testId}
      style={{
        width: 8,
        height: 8,
        boxSizing: "content-box",
        borderRadius: "50%",
        // Longhands only: with the border shorthand, a colour change (a theme
        // switch) rewrites the top colour too and the gap that shows the turn
        // is gone, so a turning ring looks still.
        borderStyle: "solid",
        borderWidth: 1.5,
        borderTopColor: "transparent",
        borderRightColor: color,
        borderBottomColor: color,
        borderLeftColor: color,
        animation: "spin 1s linear infinite",
        flexShrink: 0,
        ...style,
      }}
    />
  );
}
