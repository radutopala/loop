import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { fetchSubagent, type SubagentTranscript } from "../../api/live";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import type { TimelineItem } from "../../types";
import { MessageBubble, renderTimelineItem, ToolRunBlock } from "../chat/bubbles";
import { ChannelContext } from "../chat/chatShared";
import { pairToolResults } from "../chat/pairToolResults";

/** How often the pane reads the transcript again while the subagent runs. */
export const SUBAGENT_POLL_MS = 2000;

/** The subagent a Subagent view shows: its agent id (a local_agent
 *  background task's id), and the Claude session that started it, when
 *  known; the daemon finds it otherwise. */
export interface PeekedSubagent {
  id: string;
  session_id?: string;
  description?: string;
}

type Group = { kind: "message"; item: Extract<TimelineItem, { kind: "message" }> } | { kind: "agent"; items: TimelineItem[] };

/** groupItems puts each message on its own, and the events between two
 *  messages (thinking, tool calls) in one run, without the tool results
 *  that show with their call. */
export function groupItems(items: TimelineItem[], skipped: Set<string>): Group[] {
  const out: Group[] = [];
  for (const it of items) {
    if (it.kind === "message") {
      out.push({ kind: "message", item: it });
      continue;
    }
    if (it.kind === "tool_result" && it.tool_use_id && skipped.has(it.tool_use_id)) continue;
    const last = out[out.length - 1];
    if (last?.kind === "agent") last.items.push(it);
    else out.push({ kind: "agent", items: [it] });
  }
  return out;
}

/**
 * What one of the chat's subagents does, as a pane beside the chat in the
 * Subagent view (see LearnSplit): the prompt it was given, its thinking,
 * tool calls and replies, rendered as the chat renders its own. It reads
 * the transcript Claude Code writes for the subagent, again every
 * SUBAGENT_POLL_MS until the subagent finishes, so it costs no run. It is
 * read-only: the subagent answers to the agent that started it.
 */
export function SubagentPane({
  channelId,
  task,
  onRunning,
  onClose,
}: {
  channelId: string;
  task: PeekedSubagent;
  /** Reports whether the subagent still runs, for the seam's logo. */
  onRunning?: (running: boolean) => void;
  onClose: () => void;
}) {
  const { colors } = useTheme();
  const [transcript, setTranscript] = useState<SubagentTranscript | null>(null);
  const [error, setError] = useState<string | null>(null);
  const listRef = useRef<HTMLDivElement>(null);
  // Following the end, as the chat does, until the user scrolls up.
  const followRef = useRef(true);

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    setTranscript(null);
    setError(null);
    followRef.current = true;
    // Reads once more after the first finished one, for a last line the CLI
    // wrote as it marked the subagent done.
    let lastRead = false;
    // The session, once a read has found it.
    let session = task.session_id;
    const read = () => {
      fetchSubagent(channelId, task.id, session)
        .then((t) => {
          if (cancelled) return;
          session = t.session_id;
          setTranscript(t);
          setError(null);
          if (t.finished && lastRead) return;
          lastRead = t.finished;
          timer = setTimeout(read, SUBAGENT_POLL_MS);
        })
        .catch((err: unknown) => {
          if (cancelled) return;
          setError(err instanceof Error ? err.message : String(err));
          timer = setTimeout(read, SUBAGENT_POLL_MS);
        });
    };
    read();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [channelId, task.id, task.session_id]);

  const finished = !!transcript?.finished;
  useEffect(() => onRunning?.(!finished), [onRunning, finished]);
  useEffect(() => () => onRunning?.(false), [onRunning]);

  const items = transcript?.items;
  const { resultsByToolUseID, skippedToolResultIDs } = useMemo(() => pairToolResults(items ?? []), [items]);
  const groups = useMemo(() => groupItems(items ?? [], skippedToolResultIDs), [items, skippedToolResultIDs]);

  useLayoutEffect(() => {
    const el = listRef.current;
    if (el && followRef.current) el.scrollTop = el.scrollHeight;
  }, [groups]);

  const description = transcript?.description || task.description || "Subagent";
  const status = finished ? "finished" : "running…";

  return (
    <ChannelContext.Provider value={channelId}>
      <div data-testid="subagent-pane" style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column", overflow: "hidden", fontFamily: fonts.sans }}>
        {/* Header, like the Explain pane's; docked on a canvas, it drags the pair. */}
        <div
          data-learn-pane-header
          style={{
            display: "flex",
            alignItems: "center",
            gap: 6,
            padding: "2px 8px",
            height: 22,
            boxSizing: "border-box",
            backgroundColor: colors.surface,
            borderBottom: `1px solid ${colors.border}`,
            flexShrink: 0,
          }}
        >
          <span style={{ padding: "1px 4px", borderRadius: 3, fontSize: 10, fontWeight: 500, color: colors.textLight, backgroundColor: colors.panelLabelBg }}>Subagent</span>
          <span data-testid="subagent-description" style={{ color: colors.textDim, fontSize: 10, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis", minWidth: 0 }}>
            {description}
          </span>
          <div style={{ flex: 1 }} />
          {transcript && (
            <span data-testid="subagent-status" style={{ fontFamily: fonts.mono, fontSize: 10, color: finished ? colors.textDim : colors.warning, whiteSpace: "nowrap" }}>
              {status}
            </span>
          )}
          <button
            data-testid="subagent-close"
            aria-label="Close the Subagent view"
            onClick={onClose}
            style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: "0 2px", lineHeight: 1, display: "flex", alignItems: "center", borderRadius: 2 }}
            onMouseEnter={(e) => {
              e.currentTarget.style.backgroundColor = colors.hoverBg;
              e.currentTarget.style.color = colors.textLight;
            }}
            onMouseLeave={(e) => {
              e.currentTarget.style.backgroundColor = "transparent";
              e.currentTarget.style.color = colors.textDim;
            }}
          >
            <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
              <line x1="18" y1="6" x2="6" y2="18" />
              <line x1="6" y1="6" x2="18" y2="18" />
            </svg>
          </button>
        </div>
        <div
          ref={listRef}
          data-testid="subagent-items"
          onScroll={(e) => {
            const el = e.currentTarget;
            followRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
          }}
          style={{ flex: 1, minHeight: 0, overflowY: "auto", padding: "8px 12px" }}
        >
          {error && (
            <div data-testid="subagent-error" style={{ padding: "4px 0", fontSize: 11, color: colors.error }}>
              {error}
            </div>
          )}
          {!transcript && !error && <div style={{ padding: 8, color: colors.textDim, fontSize: 12 }}>Reading the subagent's transcript…</div>}
          {transcript && groups.length === 0 && (
            <div data-testid="subagent-empty" style={{ padding: 8, color: colors.textDim, fontSize: 12 }}>
              Nothing yet.
            </div>
          )}
          {groups.map((g, i) => {
            if (g.kind === "message") return <MessageBubble key={`m-${g.item.data.msg_id}`} message={g.item.data} />;
            const first = g.items[0]!;
            if (g.items.length === 1) return <div key={`g-${first.id}`}>{renderTimelineItem(first, resultsByToolUseID, skippedToolResultIDs)}</div>;
            return (
              <ToolRunBlock key={`g-${first.id}`} items={g.items} resultsByToolUseID={resultsByToolUseID} skippedToolResultIDs={skippedToolResultIDs} isActive={!finished && i === groups.length - 1} />
            );
          })}
        </div>
      </div>
    </ChannelContext.Provider>
  );
}
