import { act, fireEvent, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TREE_SCROLL_KEY, useTreeScroll } from "./useTreeScroll";

interface PaneProps {
  channel?: string;
  loaded?: boolean;
  listing?: boolean;
  row?: boolean;
}

let restoring: () => boolean;

function Pane({ channel = "ch", loaded = true, listing = false, row = false }: PaneProps) {
  const ref = useRef<HTMLDivElement>(null);
  restoring = useTreeScroll(ref, channel, { loaded, listing, keepInView: () => (row ? ref.current?.firstElementChild : null) });
  return (
    <div ref={ref} data-testid="pane">
      <span />
    </div>
  );
}

const pane = () => screen.getByTestId("pane");
const scrollTo = (top: number) => {
  pane().scrollTop = top;
  fireEvent.scroll(pane());
};
const saved = () => JSON.parse(localStorage.getItem(TREE_SCROLL_KEY) ?? "null");

describe("useTreeScroll", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("comes back where the channel's tree was left", () => {
    const first = render(<Pane />);
    expect(pane().scrollTop).toBe(0);
    scrollTo(340);
    first.unmount();
    expect(saved()).toEqual({ ch: 340 });

    const other = render(<Pane channel="other" />);
    expect(pane().scrollTop).toBe(0);
    other.unmount();

    render(<Pane />);
    expect(pane().scrollTop).toBe(340);
  });

  it("saves a moment after the last scroll, and forgets a tree back at its top", () => {
    render(<Pane />);
    scrollTo(100);
    scrollTo(200);
    expect(saved()).toBeNull();
    act(() => vi.advanceTimersByTime(200));
    expect(saved()).toEqual({ ch: 200 });
    scrollTo(0);
    act(() => vi.advanceTimersByTime(200));
    expect(saved()).toEqual({});
  });

  it("starts at the top when what was kept is unreadable", () => {
    localStorage.setItem(TREE_SCROLL_KEY, JSON.stringify({ ch: "far" }));
    render(<Pane />);
    expect(pane().scrollTop).toBe(0);
  });

  it("sets the position again until the folders have all loaded", () => {
    localStorage.setItem(TREE_SCROLL_KEY, JSON.stringify({ ch: 340 }));
    const view = vi.spyOn(Element.prototype, "scrollIntoView");
    const { rerender, unmount } = render(<Pane loaded={false} row />);
    expect(restoring()).toBe(true);
    // Too short yet: the browser stops at the end of what's there.
    scrollTo(20);
    rerender(<Pane loaded={false} row />);
    expect(pane().scrollTop).toBe(340);
    expect(view).not.toHaveBeenCalled();

    rerender(<Pane row />);
    expect(restoring()).toBe(false);
    expect(view.mock.contexts).toEqual([pane().firstElementChild]);
    expect(view).toHaveBeenCalledWith({ block: "nearest" });

    // Put back, it's left alone.
    scrollTo(50);
    rerender(<Pane row />);
    expect(pane().scrollTop).toBe(50);
    expect(view).toHaveBeenCalledTimes(1);
    unmount();
    expect(saved()).toEqual({ ch: 50 });
  });

  it.each(["wheel", "pointerDown", "keyDown"] as const)("stops putting it back on a %s in the tree", (type) => {
    localStorage.setItem(TREE_SCROLL_KEY, JSON.stringify({ ch: 340 }));
    const { rerender } = render(<Pane loaded={false} />);
    fireEvent[type](pane());
    expect(restoring()).toBe(false);
    scrollTo(20);
    rerender(<Pane />);
    expect(pane().scrollTop).toBe(20);
  });

  it("goes back to its place when a search closes", () => {
    const { rerender } = render(<Pane />);
    scrollTo(340);
    rerender(<Pane listing />);
    // Scrolling the results, or using them, isn't scrolling the tree.
    scrollTo(10);
    fireEvent.pointerDown(pane());
    rerender(<Pane />);
    expect(pane().scrollTop).toBe(340);
  });
});
