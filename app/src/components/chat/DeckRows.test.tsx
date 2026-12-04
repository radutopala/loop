import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DeckRows, useDeckFold } from "./DeckRows";

const NOW = Date.parse("2026-12-04T12:00:00Z");
const ago = (s: number) => new Date(NOW - s * 1000).toISOString();

// A bar as MonitorsBar is one: the fold's open state flattens its card.
function Bar({ startedAt }: { startedAt: string[] }) {
  const fold = useDeckFold(startedAt.length);
  return (
    <div data-testid="flat" data-flat={fold.open}>
      <DeckRows noun="monitors" startedAt={startedAt} testId="m" fold={fold}>
        {startedAt.map((s) => (
          <div key={s} data-testid="row">
            {s}
          </div>
        ))}
      </DeckRows>
    </div>
  );
}

const rows = (startedAt: string[]) => <Bar startedAt={startedAt} />;

describe("DeckRows", () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: NOW });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("shows a few rows as they are", () => {
    render(rows([ago(5), ago(10)]));
    expect(screen.getAllByTestId("row")).toHaveLength(2);
    expect(screen.queryByTestId("m-summary")).toBeNull();
  });

  it("folds many into a line saying how many and the longest run, and opens on a click", () => {
    render(rows([ago(5), ago(125), ago(30)]));
    const summary = screen.getByTestId("m-summary");
    expect(summary.textContent).toBe("3 monitors · longest 2m 5s›");
    expect(summary.getAttribute("aria-expanded")).toBe("false");
    expect(summary.title).toBe("Show the monitors");
    const list = screen.getByTestId("m-rows");
    expect(list.getAttribute("aria-hidden")).toBe("true");
    expect(list.style.maxHeight).toBe("0px");

    fireEvent.click(summary);
    expect(summary.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("flat").dataset.flat).toBe("true");
    expect(summary.title).toBe("Hide the monitors");
    expect(list.getAttribute("aria-hidden")).toBeNull();
    expect(list.style.maxHeight).toBe("130px");
    expect(list.style.overflowY).toBe("auto");
    expect(screen.getAllByTestId("row")).toHaveLength(3);

    fireEvent.click(summary);
    expect(list.style.maxHeight).toBe("0px");
  });

  it("starts closed when it folds again", () => {
    const { rerender } = render(rows([ago(1), ago(2), ago(3)]));
    fireEvent.click(screen.getByTestId("m-summary"));
    rerender(rows([ago(1), ago(2)]));
    expect(screen.queryByTestId("m-summary")).toBeNull();
    expect(screen.getByTestId("flat").dataset.flat).toBe("false");
    rerender(rows([ago(1), ago(2), ago(3)]));
    expect(screen.getByTestId("m-summary").getAttribute("aria-expanded")).toBe("false");
  });
});
