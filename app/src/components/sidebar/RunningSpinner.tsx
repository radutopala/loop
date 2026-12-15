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
        border: `1.5px solid ${color}`,
        borderTopColor: "transparent",
        animation: "spin 1s linear infinite",
        flexShrink: 0,
        ...style,
      }}
    />
  );
}
