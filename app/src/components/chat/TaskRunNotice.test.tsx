import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { TaskRunNotice } from "./TaskRunNotice";

describe("TaskRunNotice", () => {
  it.each([
    [true, "Task #242 is running background tasks. What you send waits until they finish, unless you steer it."],
    [false, "Task #242 is running. What you send waits until it ends, unless you steer it."],
  ])("says the task holds the channel (background: %s)", (background, text) => {
    render(<TaskRunNotice task={{ id: 242, background }} depth={1} />);
    const card = screen.getByTestId("task-run-notice");
    expect(card.textContent).toBe(text);
    expect(card.style.borderTopStyle).toBe("solid");
    expect(card.style.maxWidth).toBe("696px");
  });

  it("shows nothing without a task", () => {
    render(<TaskRunNotice task={null} depth={0} />);
    expect(screen.queryByTestId("task-run-notice")).toBeNull();
  });
});
