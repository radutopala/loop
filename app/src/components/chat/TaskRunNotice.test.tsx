import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { steerQueuedMessage } from "../../api/loopApi";
import type { Message } from "../../types";
import { TaskRunNotice } from "./TaskRunNotice";

vi.mock("../../api/loopApi", () => ({
  steerQueuedMessage: vi.fn(),
}));

const steerMock = vi.mocked(steerQueuedMessage);

function queued(msgId: string): Message {
  return {
    id: 1,
    channel_id: "th1",
    msg_id: msgId,
    author_id: "u-1",
    author_name: "user",
    content: `text of ${msgId}`,
    is_bot: false,
    is_processed: false,
    created_at: "2026-01-01T10:00:00Z",
  };
}

describe("TaskRunNotice", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  it.each([
    ["nothing waits", [], "Task #237 is running background tasks. Messages you send wait until they finish, unless you steer"],
    ["one message waits", [queued("m1")], "Task #237 is running background tasks. Your queued message waits until they finish"],
    ["several messages wait", [queued("m1"), queued("m2")], "Your 2 queued messages wait until they finish"],
  ])("says why when %s", (_name, waiting, text) => {
    render(<TaskRunNotice channelId="th1" taskId={237} waiting={waiting} />);
    expect(screen.getByTestId("task-run-notice").textContent).toContain(text);
    expect(screen.queryByTestId("task-run-notice-steer") !== null).toBe(waiting.length > 0);
  });

  it("hides on Wait", () => {
    render(<TaskRunNotice channelId="th1" taskId={237} waiting={[queued("m1")]} />);
    fireEvent.click(screen.getByTestId("task-run-notice-wait"));
    expect(screen.queryByTestId("task-run-notice")).toBeNull();
  });

  it("asks before steering, and Cancel steers nothing", () => {
    render(<TaskRunNotice channelId="th1" taskId={237} waiting={[queued("m1")]} />);
    fireEvent.click(screen.getByTestId("task-run-notice-steer"));
    expect(screen.getByText("Stop task #237?")).toBeTruthy();
    expect(screen.queryByTestId("task-run-notice-wait")).toBeNull();
    fireEvent.click(screen.getByTestId("task-run-notice-cancel"));
    expect(screen.getByTestId("task-run-notice-steer")).toBeTruthy();
    expect(steerMock).not.toHaveBeenCalled();
  });

  it.each([
    ["it goes through", () => steerMock.mockResolvedValue(undefined)],
    ["it fails", () => steerMock.mockRejectedValue(new Error("boom"))],
  ])("steers the oldest waiting message once confirmed, when %s", async (_name, arrange) => {
    arrange();
    render(<TaskRunNotice channelId="th1" taskId={237} waiting={[queued("m1"), queued("m2")]} />);
    fireEvent.click(screen.getByTestId("task-run-notice-steer"));
    const confirm = screen.getByTestId("task-run-notice-confirm") as HTMLButtonElement;
    fireEvent.click(confirm);
    expect(steerMock).toHaveBeenCalledWith("th1", "m1");
    expect(confirm.disabled).toBe(true);
    await act(async () => {});
    expect(screen.getByTestId("task-run-notice-steer")).toBeTruthy();
  });
});
