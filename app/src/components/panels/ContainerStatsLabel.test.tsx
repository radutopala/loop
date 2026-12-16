import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ContainerStatsLabel } from "./ContainerStatsLabel";

describe("ContainerStatsLabel", () => {
  afterEach(() => vi.useRealTimers());

  it("renders nothing without an entry", () => {
    const { container } = render(<ContainerStatsLabel />);
    expect(container.innerHTML).toBe("");
  });

  it("shows rounded CPU and memory, with the full figures in a hover tip", () => {
    vi.useFakeTimers();
    render(<ContainerStatsLabel entry={{ container_id: "abcdef0123456789", type: "agent", cpu_percent: 12.46, mem_usage: 300 * 1024 * 1024, mem_limit: 2 * 1024 * 1024 * 1024 }} />);
    const label = screen.getByTestId("container-stats");
    expect(label.textContent).toBe("12% · 300M");
    expect(label.getAttribute("title")).toBeNull();
    fireEvent.mouseEnter(label.parentElement!);
    act(() => vi.advanceTimersByTime(1000));
    const tip = screen.getByTestId("hover-tip");
    expect(tip.firstElementChild!.textContent).toBe("Container abcdef012345");
    expect(tip.textContent).toBe("Container abcdef012345CPU 12.5%, memory 300M of 2.0G");
  });
});
