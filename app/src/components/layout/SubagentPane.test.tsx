import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchSubagent, type SubagentTranscript } from "../../api/live";
import type { Message, TimelineItem } from "../../types";
import { groupItems, SUBAGENT_POLL_MS, SubagentPane } from "./SubagentPane";

vi.mock("../../api/live", () => ({ fetchSubagent: vi.fn() }));

const fetchMock = vi.mocked(fetchSubagent);

const message = (id: number, content: string, isBot: boolean): TimelineItem => ({
  kind: "message",
  position: id,
  id,
  data: {
    id: 0,
    channel_id: "ch-1",
    msg_id: `subagent-${id}`,
    author_id: "",
    author_name: isBot ? "Subagent" : "Prompt",
    content,
    is_bot: isBot,
    is_processed: true,
    created_at: "2026-12-08T10:00:00Z",
  } as Message,
});
const toolUse = (id: number, toolUseId: string, input: string): TimelineItem => ({ kind: "tool_use", position: id, id, tool_use_id: toolUseId, tool_name: "Bash", tool_input: input });
const toolResult = (id: number, toolUseId: string, text: string): TimelineItem => ({ kind: "tool_result", position: id, id, tool_use_id: toolUseId, text });
const thinking = (id: number, text: string): TimelineItem => ({ kind: "thinking", position: id, id, text });

const transcript = (over: Partial<SubagentTranscript> = {}): SubagentTranscript => ({ session_id: "s1", finished: false, items: [], ...over });
const task = { id: "a1", session_id: "s1", description: "Review the diff" };

// Lets the pending fetch settle.
const settle = () => act(async () => {});

describe("groupItems", () => {
  it("keeps messages apart and runs the events between them, without results shown with their call", () => {
    const items = [message(1, "go", false), thinking(2, "plan"), toolUse(3, "t1", "ls"), toolResult(4, "t1", "a.go"), toolResult(5, "", "orphan"), message(6, "done", true), toolUse(7, "t2", "pwd")];
    expect(groupItems(items, new Set(["t1"]))).toEqual([
      { kind: "message", item: items[0] },
      { kind: "agent", items: [items[1], items[2], items[4]] },
      { kind: "message", item: items[5] },
      { kind: "agent", items: [items[6]] },
    ]);
  });
});

describe("SubagentPane", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    fetchMock.mockReset();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders the subagent's transcript and follows it until it finishes", async () => {
    const onRunning = vi.fn();
    fetchMock.mockResolvedValueOnce(transcript({ items: [message(1, "Review the diff for bugs", false)] }));
    const { unmount } = render(<SubagentPane channelId="ch-1" task={task} onRunning={onRunning} onClose={vi.fn()} />);
    expect(screen.getByText("Reading the subagent's transcript…")).toBeTruthy();
    await settle();
    expect(fetchMock).toHaveBeenCalledWith("ch-1", "a1", "s1");
    expect(screen.getByTestId("subagent-description").textContent).toBe("Review the diff");
    expect(screen.getByTestId("subagent-status").textContent).toBe("running…");
    expect(screen.getByText("Review the diff for bugs")).toBeTruthy();
    expect(onRunning).toHaveBeenLastCalledWith(true);

    // Next read: a tool run, finished before its reply was read; the call
    // shows its result.
    const run = [message(1, "Review the diff for bugs", false), thinking(2, "plan"), toolUse(3, "t1", "git diff"), toolResult(4, "t1", "+x"), toolUse(5, "t2", "ls")];
    fetchMock.mockResolvedValueOnce(transcript({ description: "Bug review", finished: true, items: run }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(screen.getByTestId("subagent-description").textContent).toBe("Bug review");
    expect(screen.getByTestId("subagent-status").textContent).toBe("finished");
    expect(onRunning).toHaveBeenLastCalledWith(false);

    // One more read brings the reply written as it finished.
    fetchMock.mockResolvedValueOnce(transcript({ description: "Bug review", finished: true, items: [...run, message(6, "No bugs found", true)] }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(screen.getByText("No bugs found")).toBeTruthy();

    // Then it reads no more.
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS * 3));
    expect(fetchMock).toHaveBeenCalledTimes(3);
    unmount();
    expect(onRunning).toHaveBeenLastCalledWith(false);
  });

  it("keeps the last tool run of a running subagent active", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ items: [thinking(1, "a"), toolUse(2, "t1", "ls"), message(3, "mid", true), thinking(4, "b"), toolUse(5, "t2", "pwd")] }));
    render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    await settle();
    expect(screen.getByText("mid")).toBeTruthy();
    expect(screen.getByTestId("subagent-status").textContent).toBe("running…");
  });

  it("renders a lone event on its own", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ finished: true, items: [thinking(1, "just thinking")] }));
    render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    await settle();
    expect(screen.getByTestId("subagent-items").textContent).toContain("just thinking");
  });

  it("says when there's nothing yet, and names an undescribed subagent", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ finished: true }));
    render(<SubagentPane channelId="ch-1" task={{ id: "a1", session_id: "s1" }} onClose={vi.fn()} />);
    await settle();
    expect(screen.getByTestId("subagent-empty")).toBeTruthy();
    expect(screen.getByTestId("subagent-description").textContent).toBe("Subagent");
  });

  it("reads on in the session the first read found", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ session_id: "found" }));
    render(<SubagentPane channelId="ch-1" task={{ id: "a1" }} onClose={vi.fn()} />);
    await settle();
    expect(fetchMock).toHaveBeenLastCalledWith("ch-1", "a1", undefined);
    fetchMock.mockResolvedValueOnce(transcript({ session_id: "found", finished: true }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(fetchMock).toHaveBeenLastCalledWith("ch-1", "a1", "found");
  });

  it.each([
    { name: "an Error", err: new Error("it hasn't written one yet"), shown: "it hasn't written one yet" },
    { name: "anything else", err: "boom", shown: "boom" },
  ])("shows a failed read ($name) and tries again", async ({ err, shown }) => {
    fetchMock.mockRejectedValueOnce(err);
    render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    await settle();
    expect(screen.getByTestId("subagent-error").textContent).toBe(shown);
    fetchMock.mockResolvedValueOnce(transcript({ finished: true, items: [message(1, "hi", true)] }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(screen.queryByTestId("subagent-error")).toBeNull();
    expect(screen.getByText("hi")).toBeTruthy();
  });

  it("drops a read that lands after it's gone, and stops reading", async () => {
    let resolve!: (t: SubagentTranscript) => void;
    let reject!: (e: unknown) => void;
    fetchMock.mockReturnValueOnce(new Promise((r) => (resolve = r)));
    const first = render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    first.unmount();
    await act(async () => resolve(transcript()));
    fetchMock.mockReturnValueOnce(new Promise((_, r) => (reject = r)));
    const second = render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    second.unmount();
    await act(async () => reject(new Error("late")));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS * 2));
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("follows the end until scrolled up, then stays put", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ items: [message(1, "one", true)] }));
    render(<SubagentPane channelId="ch-1" task={task} onClose={vi.fn()} />);
    await settle();
    const list = screen.getByTestId("subagent-items");
    Object.defineProperty(list, "scrollHeight", { configurable: true, value: 1000 });
    Object.defineProperty(list, "clientHeight", { configurable: true, value: 200 });
    list.scrollTop = 100;
    fireEvent.scroll(list);
    fetchMock.mockResolvedValueOnce(transcript({ items: [message(1, "one", true), message(2, "two", true)] }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(list.scrollTop).toBe(100);

    list.scrollTop = 790;
    fireEvent.scroll(list);
    fetchMock.mockResolvedValueOnce(transcript({ finished: true, items: [message(1, "one", true), message(2, "two", true), message(3, "three", true)] }));
    await act(async () => vi.advanceTimersByTime(SUBAGENT_POLL_MS));
    expect(list.scrollTop).toBe(1000);
  });

  it("closes from its button, which lights up under the mouse", async () => {
    fetchMock.mockResolvedValueOnce(transcript({ finished: true }));
    const onClose = vi.fn();
    render(<SubagentPane channelId="ch-1" task={task} onClose={onClose} />);
    await settle();
    const btn = screen.getByRole("button", { name: "Close the Subagent view" });
    fireEvent.mouseEnter(btn);
    expect(btn.style.backgroundColor).toBe("rgb(54, 54, 54)");
    fireEvent.mouseLeave(btn);
    expect(btn.style.backgroundColor).toBe("transparent");
    fireEvent.click(btn);
    expect(onClose).toHaveBeenCalledOnce();
  });
});
