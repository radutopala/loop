import { useState } from "react";
import { steerQueuedMessage } from "../../api/loopApi";
import { useTheme } from "../../ThemeContext";
import type { Message } from "../../types";
import { logErr } from "../../utils/log";

interface TaskRunNoticeProps {
  channelId: string;
  /** The scheduled task whose run holds the channel. */
  taskId: number;
  /** The user's messages waiting for the run to end, oldest first. */
  waiting: Message[];
}

/**
 * TaskRunNotice says, above the composer, why messages wait: a scheduled
 * task's run holds the channel until its background tasks finish, which
 * can take hours, and only steering lets a message in before then, at the
 * price of the task and its background tasks. With a message waiting it
 * offers Steer, behind a confirm, as that stops work. Wait hides it.
 */
export function TaskRunNotice({ channelId, taskId, waiting }: TaskRunNoticeProps) {
  const { colors } = useTheme();
  const [hidden, setHidden] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [steering, setSteering] = useState(false);

  if (hidden) return null;

  const first = waiting[0];
  const steer = (msgId: string) => {
    setSteering(true);
    steerQueuedMessage(channelId, msgId)
      .catch(logErr("steering past the task run"))
      .finally(() => {
        setSteering(false);
        setConfirming(false);
      });
  };

  const button = {
    padding: "1px 8px",
    border: `1px solid ${colors.border}`,
    borderRadius: 4,
    background: "transparent",
    color: colors.textMuted,
    fontSize: 11,
    cursor: "pointer",
    flexShrink: 0,
  };
  const queued = waiting.length === 1 ? "Your queued message waits" : `Your ${waiting.length} queued messages wait`;
  const text = first
    ? `Task #${taskId} is running background tasks. ${queued} until they finish; Steer stops the task and its background tasks.`
    : `Task #${taskId} is running background tasks. Messages you send wait until they finish, unless you steer, which stops the task and its background tasks.`;

  return (
    <div data-testid="task-run-notice" style={{ padding: "6px 24px 0" }}>
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 8,
          // As wide as the composer under it.
          width: "100%",
          maxWidth: 768,
          margin: "0 auto",
          boxSizing: "border-box",
          padding: "4px 10px",
          border: `1px solid ${colors.warning}`,
          borderRadius: 6,
          background: colors.surface,
          fontSize: 12,
          color: colors.text,
        }}
      >
        <span style={{ flex: 1, minWidth: 0 }}>{text}</span>
        {first && !confirming && (
          <button data-testid="task-run-notice-steer" onClick={() => setConfirming(true)} title="Stop the task and run your first queued message" style={button}>
            Steer
          </button>
        )}
        {first && confirming && (
          <>
            <span style={{ color: colors.warning, flexShrink: 0 }}>Stop task #{taskId}?</span>
            <button
              data-testid="task-run-notice-confirm"
              onClick={() => steer(first.msg_id)}
              disabled={steering}
              style={{ ...button, color: colors.warning, cursor: steering ? "default" : "pointer" }}
            >
              Stop and steer
            </button>
            <button data-testid="task-run-notice-cancel" onClick={() => setConfirming(false)} style={button}>
              Cancel
            </button>
          </>
        )}
        {!confirming && (
          <button data-testid="task-run-notice-wait" onClick={() => setHidden(true)} title="Hide this; queued messages run when the task ends" style={button}>
            Wait
          </button>
        )}
      </div>
    </div>
  );
}
