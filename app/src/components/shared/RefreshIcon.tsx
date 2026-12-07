import type { CSSProperties } from "react";

interface RefreshIconProps {
  color: string;
  testId?: string;
  style?: CSSProperties;
}

/** RefreshIcon is the small spinning arrow that marks a value as being looked up again. */
export function RefreshIcon({ color, testId, style }: RefreshIconProps) {
  return (
    <svg
      data-testid={testId}
      width="10"
      height="10"
      viewBox="0 0 24 24"
      fill="none"
      stroke={color}
      strokeWidth="2.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      style={{ flexShrink: 0, animation: "spin 1s linear infinite", ...style }}
    >
      <path d="M21 12a9 9 0 1 1-3-6.7" />
      <polyline points="21,3 21,9 15,9" />
    </svg>
  );
}
