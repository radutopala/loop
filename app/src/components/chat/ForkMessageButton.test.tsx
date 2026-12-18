import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ForkMessageButton } from "./ForkMessageButton";

// The hover tip shows after a delay; fake timers would stall userEvent, so
// wait it out.
async function hoverTip(el: HTMLElement): Promise<string> {
  await userEvent.hover(el);
  return (await screen.findByTestId("hover-tip")).textContent!;
}

describe("ForkMessageButton", () => {
  it("is hidden until its bubble is hovered", () => {
    const { rerender } = render(<ForkMessageButton onRun={vi.fn()} visible={false} />);
    const btn = screen.getByTestId("fork-message-btn");
    expect(btn.style.opacity).toBe("0");
    rerender(<ForkMessageButton onRun={vi.fn()} visible style={{ marginTop: 2 }} />);
    expect(btn.style.opacity).toBe("1");
    expect(btn.style.marginTop).toBe("2px");
  });

  it.each([
    ["fork", "fork-message-btn", "+fork", "Fork here"],
    ["rewind", "rewind-message-btn", "↺ rewind", "Rewind here"],
  ] as const)("labels the %s action and says what it does on hover", async (action, testId, label, heading) => {
    render(<ForkMessageButton action={action} onRun={vi.fn()} visible />);
    const btn = screen.getByTestId(testId);
    expect(btn.textContent).toBe(label);
    expect(btn.hasAttribute("title")).toBe(false);
    expect(await hoverTip(btn)).toMatch(new RegExp(`^${heading}`));
  });

  it("runs once while the action runs, showing it pending", async () => {
    let finish!: () => void;
    const onRun = vi.fn(() => new Promise<void>((r) => (finish = r)));
    render(<ForkMessageButton onRun={onRun} visible={false} />);
    const btn = screen.getByTestId("fork-message-btn");
    await userEvent.click(btn);
    expect(btn.getAttribute("data-state")).toBe("pending");
    expect(btn.style.opacity).toBe("1");
    expect(btn.querySelector("animateTransform")).not.toBeNull();
    await userEvent.click(btn);
    expect(onRun).toHaveBeenCalledOnce();
    await act(async () => finish());
    expect(btn.getAttribute("data-state")).toBe("");
    expect(btn.textContent).toBe("+fork");
  });

  it.each([
    ["fork", "an Error", new Error("no session"), "no session", "Fork failed", "Forking failed"],
    ["rewind", "anything else", "gone", "gone", "Rewind failed", "Rewinding failed"],
  ] as const)("shows a %s that failed with %s and tries again on click", async (action, _name, err, msg, label, heading) => {
    const onRun = vi.fn().mockRejectedValueOnce(err).mockResolvedValueOnce(undefined);
    render(<ForkMessageButton action={action} onRun={onRun} visible={false} />);
    const btn = screen.getByTestId(`${action}-message-btn`);
    await userEvent.click(btn);
    expect(btn.getAttribute("data-state")).toBe("error");
    expect(btn.textContent).toBe(label);
    expect(btn.style.opacity).toBe("1");
    expect(await hoverTip(btn)).toBe(`${heading}${msg}\nClick to try again.`);
    await userEvent.click(btn);
    expect(onRun).toHaveBeenCalledTimes(2);
    expect(btn.getAttribute("data-state")).toBe("");
  });

  it("lights up on hover unless it failed", async () => {
    const onRun = vi.fn().mockRejectedValue(new Error("x"));
    render(<ForkMessageButton onRun={onRun} visible />);
    const btn = screen.getByTestId("fork-message-btn");
    const dim = btn.style.color;
    await userEvent.hover(btn);
    const lit = btn.style.color;
    expect(lit).not.toBe(dim);
    await userEvent.unhover(btn);
    expect(btn.style.color).toBe(dim);
    await userEvent.click(btn);
    const failed = btn.style.color;
    await userEvent.hover(btn);
    expect(btn.style.color).toBe(failed);
    await userEvent.unhover(btn);
    expect(btn.style.color).toBe(failed);
  });
});
