import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "../../ThemeContext";
import { DECK_MS, DeckCard } from "./DeckCard";

const card = (show: boolean, text: string, depth = 0) => (
  <DeckCard depth={depth} show={show} border="1px solid red" style={{ color: "blue" }} testId="c">
    {text}
  </DeckCard>
);

const slide = () => act(() => vi.advanceTimersByTime(DECK_MS));

describe("DeckCard", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it.each([
    // On the composer: a step inside it, cancelling the input bar's padding.
    [0, "0px 36px", "-12px", "744px"],
    // Each card further up steps in 24px a side more.
    [1, "0px 60px", "0px", "696px"],
    [3, "0px 108px", "0px", "600px"],
  ])("steps in by its depth (%i)", (depth, padding, marginBottom, maxWidth) => {
    render(card(true, "x", depth));
    const deck = screen.getByTestId("c-deck");
    expect(deck.style.padding).toBe(padding);
    expect(deck.style.marginBottom).toBe(marginBottom);
    const c = screen.getByTestId("c");
    expect(c.style.maxWidth).toBe(maxWidth);
    expect(c.style.borderTopStyle).toBe("solid");
    expect(c.style.borderBottomStyle).toBe("none");
    expect(c.style.color).toBe("blue");
  });

  it("stands on the composer, undimmed and in its shadow", () => {
    render(card(true, "x"));
    const face = screen.getByTestId("c").parentElement as HTMLElement;
    expect(face.style.opacity).toBe("");
    expect(screen.getByTestId("c").style.boxShadow).toContain("-10px");
  });

  it.each([
    [1, "0.92"],
    // Never dimmer than a still readable floor.
    [3, "0.76"],
  ])("is dimmer and shadowed further up (%i)", (depth, opacity) => {
    render(card(true, "x", depth));
    const face = screen.getByTestId("c").parentElement as HTMLElement;
    expect(face.style.opacity).toBe(opacity);
    expect(screen.getByTestId("c").style.boxShadow).toContain("-10px");
  });

  it("lights up while flat, as when its rows are open", () => {
    render(
      <DeckCard depth={2} show flat border="none" testId="c">
        x
      </DeckCard>,
    );
    const face = screen.getByTestId("c").parentElement as HTMLElement;
    expect(face.style.opacity).toBe("");
    expect(screen.getByTestId("c").style.maxWidth).toBe("648px");
  });

  it("eases to its new shade when the card below it goes, as a gradient can't", () => {
    const { rerender } = render(card(true, "x", 1));
    const el = screen.getByTestId("c");
    const back = el.style.backgroundColor;
    rerender(card(true, "x", 0));
    expect(el.style.backgroundColor).not.toBe(back);
    expect(el.style.backgroundImage).toContain("linear-gradient(transparent");
    expect(el.style.transition).toContain("background-color");
  });

  it("shades lighter on a light theme", () => {
    render(<ThemeProvider initialTheme="light">{card(true, "x", 1)}</ThemeProvider>);
    expect(screen.getByTestId("c").style.boxShadow).toContain("0.15");
  });

  it("shows at once when it mounts showing, as when a channel opens", () => {
    render(card(true, "x"));
    expect(screen.getByTestId("c-deck").style.animation).toBe("");
    expect(screen.getByTestId("c").style.animation).toBe("");
  });

  it("slides in when it shows, then rests", () => {
    const { rerender } = render(card(false, "x"));
    expect(screen.queryByTestId("c")).toBeNull();
    rerender(card(true, "x"));
    const deck = screen.getByTestId("c-deck");
    expect(deck.style.animation).toContain("loop-deck-in");
    expect(screen.getByTestId("c").style.animation).toContain("loop-deck-card-in");
    slide();
    expect(deck.style.animation).toBe("");
  });

  it("slides out with what it last showed, then goes", () => {
    const { rerender } = render(card(true, "last"));
    rerender(card(false, ""));
    const deck = screen.getByTestId("c-deck");
    expect(deck.style.animation).toContain("loop-deck-out");
    expect(deck.dataset.leaving).toBe("true");
    expect(deck.getAttribute("aria-hidden")).toBe("true");
    expect(deck.style.pointerEvents).toBe("none");
    expect(screen.getByTestId("c").textContent).toBe("last");
    slide();
    expect(screen.queryByTestId("c-deck")).toBeNull();
  });

  it("comes back when shown again while sliding out", () => {
    const { rerender } = render(card(true, "a"));
    rerender(card(false, ""));
    rerender(card(true, "b"));
    const deck = screen.getByTestId("c-deck");
    expect(deck.style.animation).toContain("loop-deck-in");
    expect(deck.dataset.leaving).toBeUndefined();
    expect(screen.getByTestId("c").textContent).toBe("b");
    slide();
    expect(screen.getByTestId("c").textContent).toBe("b");
  });

  it("has no test ids without one", () => {
    const { container } = render(
      <DeckCard depth={0} show border="none">
        x
      </DeckCard>,
    );
    expect(container.querySelector("[data-testid]")).toBeNull();
    expect(container.querySelector(".loop-deck > div > div")?.textContent).toBe("x");
  });
});
