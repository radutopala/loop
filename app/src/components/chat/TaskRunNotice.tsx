import { useTheme } from "../../ThemeContext";
import { DeckCard } from "./DeckCard";
import type { HoldingTask } from "./QueuedMessagesPopup";

/**
 * TaskRunNotice says, above the composer, that a scheduled task's run holds
 * the channel, so what the user sends waits until it ends: background tasks
 * included, which can take hours. Steering a queued message (from the
 * queued bar) is the way past it.
 *
 * It is a card of the deck: the queued tray, when messages are queued, is
 * below it (depth).
 */
export function TaskRunNotice({ task, depth }: { task: HoldingTask | null; depth: number }) {
  const { colors } = useTheme();
  const text =
    task &&
    (task.background
      ? `Task #${task.id} is running background tasks. What you send waits until they finish, unless you steer it.`
      : `Task #${task.id} is running. What you send waits until it ends, unless you steer it.`);
  return (
    <DeckCard depth={depth} show={task !== null} border={`1px solid ${colors.warning}`} style={{ padding: "6px 18px", color: colors.text }} testId="task-run-notice">
      {text}
    </DeckCard>
  );
}
