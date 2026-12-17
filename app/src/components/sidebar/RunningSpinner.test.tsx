import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { RunningSpinner } from "./RunningSpinner";

describe("RunningSpinner", () => {
  it("keeps the gap that shows the turn when its colour changes", () => {
    const { rerender } = render(<RunningSpinner color="rgb(1, 2, 3)" testId="spin" />);
    rerender(<RunningSpinner color="rgb(4, 5, 6)" testId="spin" />);
    const ring = screen.getByTestId("spin");
    expect(ring.style.borderTopColor).toBe("transparent");
    expect(ring.style.borderRightColor).toBe("rgb(4, 5, 6)");
    expect(ring.style.borderBottomColor).toBe("rgb(4, 5, 6)");
    expect(ring.style.borderLeftColor).toBe("rgb(4, 5, 6)");
    expect(ring.style.animation).toContain("spin");
  });
});
