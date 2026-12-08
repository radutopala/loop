import { useSyncExternalStore } from "react";
import { useTheme } from "../../ThemeContext";
import { getWorkspace, subscribeUiChanged } from "../../uiBridge/registry";
import type { PeekedSubagent } from "../layout/SubagentPane";
import { HoverTip } from "./HoverTip";

/** agentIdOf reads the subagent's id from an Agent call's result, which
 *  names it as "agentId: <id>". */
export function agentIdOf(result: string): string | undefined {
  return /\bagentId: ([a-z0-9]{1,64})\b/.exec(result)?.[1];
}

/** usePeekedSubagent is the id of the subagent the channel's Subagent view
 *  shows, while it's open. */
export function usePeekedSubagent(channelId: string): string | undefined {
  return useSyncExternalStore(subscribeUiChanged, () => getWorkspace(channelId)?.peekedSubagent());
}

/**
 * The Peek button of a subagent: it opens the Subagent view on it beside
 * the chat, or, while the view shows it, closes the view. It shows only
 * where the chat's workspace is.
 */
export function SubagentPeekButton({ channelId, task, style, testId }: { channelId: string; task: PeekedSubagent; style: React.CSSProperties; testId: string }) {
  const { colors } = useTheme();
  const peeked = usePeekedSubagent(channelId) === task.id;
  const workspace = getWorkspace(channelId);
  if (!workspace) return null;
  return (
    <HoverTip text={peeked ? "Close the Subagent view" : "Show what this subagent does, beside the chat"}>
      <button
        data-testid={testId}
        aria-pressed={peeked}
        onClick={() => (peeked ? workspace.closeSide() : workspace.peekSubagent(task))}
        style={{ ...style, ...(peeked ? { color: colors.pillActiveText, backgroundColor: colors.pillActiveBg } : {}) }}
      >
        Peek
      </button>
    </HoverTip>
  );
}
