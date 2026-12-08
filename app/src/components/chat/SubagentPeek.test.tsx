import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { notifyUiChanged, registerWorkspace } from "../../uiBridge/registry";
import type { WorkspaceController } from "../../uiBridge/types";
import { agentIdOf, SubagentPeekButton } from "./SubagentPeek";

const cleanups: (() => void)[] = [];
afterEach(() => {
  for (const fn of cleanups.splice(0)) fn();
});

describe("agentIdOf", () => {
  it.each([
    { name: "a launched agent", text: "Async agent launched successfully.\nagentId: a51c9fb9bba4576ac (internal ID)", want: "a51c9fb9bba4576ac" },
    { name: "a finished one", text: "Done.\nagentId: ab12 (use SendMessage)", want: "ab12" },
    { name: "none", text: "Async agent launched successfully.", want: undefined },
    { name: "not an id", text: "agentId: A-1", want: undefined },
  ])("reads $name", ({ text, want }) => {
    expect(agentIdOf(text)).toBe(want);
  });
});

describe("SubagentPeekButton", () => {
  const task = { id: "a1", description: "Review" };

  it("shows only where the chat's workspace is", () => {
    render(<SubagentPeekButton channelId="ch-1" task={task} style={{}} testId="peek" />);
    expect(screen.queryByTestId("peek")).toBeNull();
  });

  it("opens the Subagent view on it, and closes it while it shows it", async () => {
    let peeked: string | undefined;
    const ws = { peekSubagent: vi.fn(), closeSide: vi.fn(), peekedSubagent: () => peeked } as unknown as WorkspaceController;
    cleanups.push(registerWorkspace("ch-1", ws));
    render(<SubagentPeekButton channelId="ch-1" task={task} style={{ color: "red" }} testId="peek" />);
    const button = screen.getByTestId("peek");
    expect(button.getAttribute("aria-pressed")).toBe("false");
    expect(button.style.color).toBe("red");
    await userEvent.click(button);
    expect(ws.peekSubagent).toHaveBeenCalledWith(task);

    peeked = "a1";
    act(() => notifyUiChanged());
    expect(button.getAttribute("aria-pressed")).toBe("true");
    expect(button.style.color).not.toBe("red");
    await userEvent.click(button);
    expect(ws.closeSide).toHaveBeenCalled();
    expect(ws.peekSubagent).toHaveBeenCalledTimes(1);
  });
});
