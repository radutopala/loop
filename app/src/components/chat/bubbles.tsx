import { memo, useCallback, useContext, useEffect, useRef, useState } from "react";
import { formatAskAnswers, resolveAsk, resolvePlan } from "../../api/channels";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import type { AgentActivityData, AskUserQuestion, ExitPlanModeData, Message, TaskItem, TimelineItem } from "../../types";
import { browserOpenQueue } from "../../utils/browserOpen";
import { writeClipboard } from "../../utils/copyToClipboard";
import { messageLink, messageOrigin } from "../../utils/messageLinks";
import { isPRMessage } from "../../utils/prStatus";
import { Chevron } from "../shared/Chevron";
import type { MenuItem } from "../shared/ContextMenu";
import { ContextMenu } from "../shared/ContextMenu";
import { CopyButton } from "../shared/CopyButton";
import { buildActivityStyle, buildMessageStyles, ChannelContext, FILE_PATH_TOOLS, renderInputWithLinks } from "./chatShared";
import { ContainerContext } from "./containerContext";
import { DelayCountdown } from "./DelayCountdown";
import { ExplainButton } from "./ExplainButton";
import { ForkMessageButton } from "./ForkMessageButton";
import { canForkMessage } from "./forkMessage";
import { LearnTurnButton } from "./LearnTurnButton";
import { MessageOrigin } from "./MessageOrigin";
import { MarkdownContent } from "./markdown";
import type { ToolResult } from "./pairToolResults";
import { RebuildImageButton } from "./RebuildImageButton";
import { agentIdOf, SubagentPeekButton } from "./SubagentPeek";
import { ToolImages } from "./ToolImages";
import { formatMessageTimestamp } from "./timestamps";
import { useCurrentDay } from "./useCurrentDay";

/**
 * Where the conversation was rewound: the agent's next run went on from an
 * earlier message, without what came after it. With the session the channel
 * held before, so that conversation can still be found and resumed.
 */
export function RewindMarker({ sessionId }: { sessionId?: string }) {
  const { colors } = useTheme();
  return (
    <div data-testid="rewind-marker" style={{ ...buildActivityStyle(colors), flexWrap: "wrap" }}>
      <span style={{ opacity: 0.5 }}>↺</span>
      <span style={{ color: colors.textMuted }}>Rewound to an earlier message: the agent doesn't remember what came after it</span>
      {sessionId && (
        <span style={{ color: colors.textMuted }}>
          · old session{" "}
          <code data-testid="rewind-old-session" style={{ fontFamily: fonts.mono, userSelect: "text" }}>
            {sessionId}
          </code>
        </span>
      )}
    </div>
  );
}

/**
 * Where a forked thread's own conversation starts: what came before it was
 * copied from the channel or thread it was forked from, linked here, and
 * from the session named here, which the fork no longer writes to.
 */
export function ForkMarker({ sessionId, tags }: { sessionId?: string; tags?: Record<string, string> }) {
  const { colors } = useTheme();
  const origin = messageOrigin(tags);
  return (
    <div data-testid="fork-marker" style={{ ...buildActivityStyle(colors), flexWrap: "wrap" }}>
      <span style={{ opacity: 0.5 }}>⑂</span>
      <span style={{ color: colors.textMuted }}>
        Forked from{" "}
        {origin ? (
          <a data-testid="fork-origin" href={origin.href} style={{ color: colors.active, textDecoration: "none" }}>
            #{origin.name}
          </a>
        ) : (
          "another conversation"
        )}
      </span>
      {sessionId && (
        <span style={{ color: colors.textMuted }}>
          · origin session{" "}
          <code data-testid="fork-origin-session" style={{ fontFamily: fonts.mono, userSelect: "text" }}>
            {sessionId}
          </code>
        </span>
      )}
    </div>
  );
}

export function CompactingMarker() {
  const { colors } = useTheme();
  const activityStyle = buildActivityStyle(colors);
  return (
    <div style={activityStyle}>
      <span style={{ opacity: 0.5 }} dangerouslySetInnerHTML={{ __html: "&#128220;" }} />
      <span style={{ color: colors.textMuted }}>Compacted context</span>
    </div>
  );
}

type ToolRunBlockProps = {
  items: TimelineItem[];
  resultsByToolUseID: Map<string, ToolResult>;
  skippedToolResultIDs: Set<string>;
  isActive: boolean;
};

// sameToolRun lets a tool run skip re-rendering when another run changes. The
// chat rebuilds its items array and the result map and set on every tool
// event, so the run compares its own items by reference and only the results
// of its own tool calls by content.
export function sameToolRun(prev: ToolRunBlockProps, next: ToolRunBlockProps): boolean {
  if (prev.isActive !== next.isActive || prev.items.length !== next.items.length) return false;
  for (let i = 0; i < next.items.length; i++) {
    const it = next.items[i]!;
    if (it !== prev.items[i]) return false;
    if ((it.kind !== "tool_use" && it.kind !== "tool_result") || !it.tool_use_id) continue;
    const id = it.tool_use_id;
    if (prev.skippedToolResultIDs.has(id) !== next.skippedToolResultIDs.has(id)) return false;
    const a = prev.resultsByToolUseID.get(id);
    const b = next.resultsByToolUseID.get(id);
    if (a?.text !== b?.text || a?.is_error !== b?.is_error || a?.truncated !== b?.truncated || a?.images?.join() !== b?.images?.join()) return false;
  }
  return true;
}

export const ToolRunBlock = memo(function ToolRunBlock({ items, resultsByToolUseID, skippedToolResultIDs, isActive }: ToolRunBlockProps) {
  const { colors } = useTheme();
  const [expanded, setExpanded] = useState(isActive);
  const wasActiveRef = useRef(isActive);
  // When the run is no longer the trailing one (a message arrived after it),
  // auto-collapse. When it becomes trailing again (rare), auto-expand. The
  // user can still toggle manually after the transition.
  useEffect(() => {
    if (wasActiveRef.current && !isActive) setExpanded(false);
    if (!wasActiveRef.current && isActive) setExpanded(true);
    wasActiveRef.current = isActive;
  }, [isActive]);

  const toolNames: string[] = [];
  let thinkingCount = 0;
  let errorCount = 0;
  let compactingCount = 0;
  for (const it of items) {
    if (it.kind === "thinking") thinkingCount++;
    if (it.kind === "tool_use") {
      if (!toolNames.includes(it.tool_name)) toolNames.push(it.tool_name);
    }
    if (it.kind === "tool_result" && it.is_error) errorCount++;
    if (it.kind === "compacting") compactingCount++;
  }
  const summaryParts: string[] = [];
  if (toolNames.length > 0) {
    const shown = toolNames.slice(0, 4).join(", ");
    summaryParts.push(toolNames.length > 4 ? `${shown}, +${toolNames.length - 4}` : shown);
  }
  if (thinkingCount > 0) summaryParts.push(`${thinkingCount} thought${thinkingCount === 1 ? "" : "s"}`);
  if (compactingCount > 0) summaryParts.push(compactingCount === 1 ? "compacted" : `${compactingCount} compactions`);
  const summary = summaryParts.join(" · ");

  return (
    <div style={{ marginBottom: 8 }}>
      <div
        onClick={() => setExpanded((v) => !v)}
        style={{
          display: "flex",
          alignItems: "center",
          gap: 8,
          padding: "4px 8px",
          marginBottom: 4,
          borderRadius: 6,
          border: `1px solid ${colors.border}`,
          backgroundColor: colors.surface,
          cursor: "pointer",
          fontFamily: fonts.mono,
          fontSize: 12,
          color: colors.textMuted,
          userSelect: "none",
        }}
      >
        <Chevron deg={expanded ? 90 : 0} />
        <span style={{ fontWeight: 600 }}>
          {items.length} step{items.length === 1 ? "" : "s"}
        </span>
        {summary && <span style={{ color: colors.textDim }}>· {summary}</span>}
        {errorCount > 0 && (
          <span style={{ marginLeft: "auto", color: colors.warning, fontSize: 11 }}>
            {errorCount} error{errorCount === 1 ? "" : "s"}
          </span>
        )}
      </div>
      {expanded && (
        <div style={{ paddingLeft: 12, borderLeft: `1px solid ${colors.border}`, marginLeft: 4 }}>{items.map((it) => renderTimelineItem(it, resultsByToolUseID, skippedToolResultIDs))}</div>
      )}
    </div>
  );
}, sameToolRun);

export const MessageBubble = memo(function MessageBubble({
  message,
  showProcessing,
  showQueued,
  queuePosition,
  adding,
  highlighted,
  onQuote,
  turnEnd,
  onFork,
  onRewind,
}: {
  message: Message;
  showProcessing?: boolean;
  showQueued?: boolean;
  queuePosition?: string;
  /** The queued message was added to the running turn, not yet taken in. */
  adding?: boolean;
  highlighted?: boolean;
  onQuote?: (msg: Message) => void;
  /** The bot message ends its turn: it carries the turn's Explain action. */
  turnEnd?: boolean;
  /** Forks the conversation at the message into a new thread; unset where
   * the chat offers no forking (the hidden Learn view's thread). */
  onFork?: (msg: Message) => Promise<void>;
  /** Rewinds this conversation to the message; unset where the chat offers
   * no forking. */
  onRewind?: (msg: Message) => Promise<void>;
}) {
  const { colors } = useTheme();
  const styles = buildMessageStyles(colors);
  const isUser = !message.is_bot;
  // Compared against the current day, which re-renders the bubble at midnight.
  const currentDay = useCurrentDay();
  const time = formatMessageTimestamp(message.created_at, new Date(currentDay));
  const origin = messageOrigin(message.tags);
  const [ctxMenu, setCtxMenu] = useState<{ x: number; y: number; items: MenuItem[] } | null>(null);
  const [hovered, setHovered] = useState(false);
  const channelId = useContext(ChannelContext);
  const canFork = canForkMessage(message, { queued: showQueued, processing: showProcessing });
  const actionStyle = isUser ? { marginTop: 0 } : undefined;
  const forkButton =
    canFork && (onFork || onRewind) ? (
      <>
        {onRewind && <ForkMessageButton action="rewind" onRun={() => onRewind(message)} visible={hovered} style={actionStyle} />}
        {onFork && <ForkMessageButton onRun={() => onFork(message)} visible={hovered} style={actionStyle} />}
      </>
    ) : null;

  const handleContextMenu = useCallback(
    (e: React.MouseEvent) => {
      if (!onQuote) return;
      e.preventDefault();
      // Offer "Quote selection" only when there's a non-empty text selection
      // that lives inside this bubble — otherwise it would quote text the user
      // highlighted in a different message.
      const bubble = e.currentTarget;
      const sel = window.getSelection();
      const selectedText = sel?.toString().trim() ?? "";
      const inThisBubble = !!sel && sel.rangeCount > 0 && bubble.contains(sel.anchorNode);
      const items: MenuItem[] = [];
      const linkHref = (e.target as Element).closest("a[data-copy-href]")?.getAttribute("data-copy-href");
      if (linkHref) {
        items.push({ label: "Copy link", onClick: () => void writeClipboard(linkHref).catch(() => {}) });
        // A web link can open in the channel's Docker browser pane, or in the
        // host's own browser, where a click on it opens it too.
        if (/^https?:/i.test(linkHref)) {
          if (channelId) items.push({ label: "Open in Docker browser", onClick: () => browserOpenQueue.request(window, channelId, "docker", linkHref) });
          items.push({ label: "Open in Host browser", onClick: () => window.open(linkHref, "_blank", "noopener,noreferrer") });
        }
      }
      // A line under the link's items sets the message's items apart.
      const separator = items.length > 0;
      if (selectedText && inThisBubble) {
        items.push({ label: "Copy selection", separator, onClick: () => void writeClipboard(sel.toString()).catch(() => {}) });
        items.push({ label: "Quote selection", onClick: () => onQuote({ ...message, content: selectedText }) });
      }
      items.push({ label: "Quote reply", separator: separator && items.length === 1, onClick: () => onQuote(message) });
      if (message.id > 0) {
        items.push({ label: "Copy link to message", onClick: () => void writeClipboard(messageLink(message.channel_id, message.id)).catch(() => {}) });
      }
      setCtxMenu({ x: e.clientX, y: e.clientY, items });
    },
    [onQuote, message, channelId],
  );

  return (
    <div
      data-msg-id={message.id}
      data-msg-uuid={message.msg_id}
      data-is-user={isUser ? "true" : undefined}
      data-highlighted={highlighted ? "true" : undefined}
      onContextMenu={handleContextMenu}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      style={{
        display: "flex",
        flexDirection: "column",
        alignItems: isUser ? "flex-end" : "flex-start",
        marginBottom: 16,
        borderRadius: 8,
        // An outline, not a fill or padding, so marking the message doesn't
        // move it. Blinks twice to catch the eye, then stays until cleared.
        outline: highlighted ? `2px solid ${colors.active}` : "none",
        outlineOffset: 4,
        animation: highlighted ? "loop-msg-blink 0.5s ease-in-out 2" : undefined,
      }}
    >
      {ctxMenu && <ContextMenu x={ctxMenu.x} y={ctxMenu.y} items={ctxMenu.items} onClose={() => setCtxMenu(null)} />}
      <div
        style={{
          ...styles.bubble,
          position: "relative",
          backgroundColor: isUser ? colors.userBubble : "transparent",
          borderRadius: isUser ? "18px 18px 4px 18px" : "18px 18px 18px 4px",
          // Cap user bubbles so the right-aligned colored pill doesn't
          // stretch the full column, but let assistant bubbles fill it so
          // the message-column right edge matches the chat input below.
          maxWidth: isUser ? "85%" : "100%",
          width: isUser ? undefined : "100%",
          padding: isUser ? "10px 16px" : "4px 0",
        }}
      >
        {!isUser && <CopyButton text={message.content} visible={hovered} style={{ position: "absolute", top: 2, right: 0 }} />}
        {!isUser && (
          <div style={styles.header}>
            <BotIcon />
            <span style={styles.time}>{time}</span>
            <MessageDbId id={message.id} channelId={message.channel_id} />
          </div>
        )}
        <div style={styles.content}>
          <ContainerContext.Provider value={message.container_id ?? ""}>
            <MarkdownContent content={message.content} />
          </ContainerContext.Provider>
        </div>
        {!isUser && <RebuildImageButton content={message.content} />}
        {/* The turn's Explain and Learn actions, below its reply, and
            +fork on any reply the conversation can fork at. They carry the
            row's top margin, so it takes no room without them. */}
        {(turnEnd || forkButton) && !isUser && (
          <div style={{ display: "flex", gap: 6 }}>
            {turnEnd && <ExplainButton messageId={message.msg_id} />}
            {turnEnd && <LearnTurnButton messageId={message.msg_id} />}
            {forkButton}
          </div>
        )}
        {isUser && (
          <div style={{ display: "flex", justifyContent: "flex-end", alignItems: "center", gap: 6, marginTop: 4 }}>
            {message.not_before ? <DelayCountdown notBefore={message.not_before} /> : null}
            {origin && (
              <>
                <MessageOrigin name={origin.name} href={origin.href} />
                {/* Keeps the pill left and the badges right. */}
                <span style={{ flex: 1 }} />
              </>
            )}
            {isPRMessage(message) && (
              <span
                data-testid="pr-message-badge"
                title="Sent by Loop's PR watcher: a failure on the agent's commit"
                style={{ fontSize: 10, color: colors.error, border: `1px solid ${colors.error}`, borderRadius: 4, padding: "1px 6px", fontWeight: 500, letterSpacing: 0.3 }}
              >
                PR
              </span>
            )}
            {showQueued && (
              <span
                style={{
                  fontSize: 10,
                  color: colors.textDim,
                  background: colors.surface,
                  border: "1px solid rgba(255,255,255,0.2)",
                  borderRadius: 4,
                  padding: "2px 8px",
                  fontWeight: 500,
                  letterSpacing: 0.3,
                }}
              >
                {adding ? "adding…" : queuePosition ? `queued ${queuePosition}` : "queued"}
              </span>
            )}
            {showProcessing && (
              <span
                style={{
                  fontSize: 10,
                  color: colors.textMuted,
                  background: colors.surface,
                  border: "1px solid rgba(255,255,255,0.2)",
                  borderRadius: 4,
                  padding: "2px 8px",
                  fontWeight: 500,
                  letterSpacing: 0.3,
                }}
              >
                processing
              </span>
            )}
            {forkButton}
            <MessageDbId id={message.id} channelId={message.channel_id} />
            <span style={styles.time}>{time}</span>
          </div>
        )}
      </div>
      {/* Claude Code's short answer while the message waited for the
          running turn to take it in. The turn reads the message with it.
          It reads as the agent's, but stays with the message it answers:
          it has no place in the session, and an edit of the message drops it. */}
      {isUser && message.quick_reply && (
        <div data-testid="quick-reply" style={{ alignSelf: "flex-start", width: "100%", marginTop: 8, padding: "4px 0" }}>
          <div style={styles.header}>
            <BotIcon />
            <span
              data-testid="quick-reply-tag"
              style={{
                fontSize: 10,
                color: colors.active,
                border: `1px solid ${colors.active}`,
                borderRadius: 4,
                padding: "1px 6px",
                fontWeight: 500,
                letterSpacing: 0.3,
              }}
            >
              Quick reply
            </span>
            {message.quick_reply_at && (
              <span data-testid="quick-reply-time" style={styles.time}>
                {formatMessageTimestamp(message.quick_reply_at, new Date(currentDay))}
              </span>
            )}
          </div>
          <div data-testid="quick-reply-content" style={styles.content}>
            <MarkdownContent content={message.quick_reply} />
          </div>
        </div>
      )}
    </div>
  );
});

// BotIcon marks what the agent says: its replies, and its quick replies.
function BotIcon() {
  const { colors } = useTheme();
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" style={{ flexShrink: 0 }}>
      <rect x="4" y="6" width="16" height="14" rx="3" stroke={colors.textLight} strokeWidth="1.5" />
      <circle cx="9" cy="12" r="2" fill={colors.textLight} />
      <circle cx="15" cy="12" r="2" fill={colors.textLight} />
      <line x1="12" y1="2" x2="12" y2="6" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
      <circle cx="12" cy="2" r="1.5" fill={colors.textLight} />
      <line x1="1" y1="11" x2="4" y2="11" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
      <line x1="20" y1="11" x2="23" y2="11" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
      <line x1="9" y1="17" x2="15" y2="17" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

// MessageDbId shows the message's row id in the database next to its time;
// clicking it copies a link to the message. A live message the backend didn't
// store has none, so it shows nothing.
function MessageDbId({ id, channelId }: { id: number; channelId: string }) {
  const { colors } = useTheme();
  const styles = buildMessageStyles(colors);
  const [copied, setCopied] = useState(false);
  const copy = useCallback(() => {
    writeClipboard(messageLink(channelId, id))
      .then(() => {
        setCopied(true);
        setTimeout(() => setCopied(false), 1200);
      })
      .catch(() => {
        /* clipboard blocked — no-op */
      });
  }, [channelId, id]);
  if (!(id > 0)) return null;
  return (
    <button
      type="button"
      data-testid="message-db-id"
      onClick={copy}
      title={copied ? "Link copied" : "Message id in the database — click to copy a link to this message"}
      style={{ font: "inherit", background: "none", border: "none", padding: 0, cursor: "pointer", ...styles.time, ...(copied ? { color: colors.active } : {}) }}
    >
      #{id}
    </button>
  );
}

export function StreamingBubble({ content }: { content: string }) {
  const { colors } = useTheme();
  const styles = buildMessageStyles(colors);
  return (
    <div
      style={{
        display: "flex",
        flexDirection: "column",
        alignItems: "flex-start",
        marginBottom: 16,
      }}
    >
      <div
        style={{
          borderRadius: "18px 18px 18px 4px",
          width: "100%",
          padding: "4px 0",
        }}
      >
        <div style={styles.header}>
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" style={{ flexShrink: 0 }}>
            <rect x="4" y="6" width="16" height="14" rx="3" stroke={colors.textLight} strokeWidth="1.5" />
            <circle cx="9" cy="12" r="2" fill={colors.textLight} />
            <circle cx="15" cy="12" r="2" fill={colors.textLight} />
            <line x1="12" y1="2" x2="12" y2="6" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
            <circle cx="12" cy="2" r="1.5" fill={colors.textLight} />
            <line x1="1" y1="11" x2="4" y2="11" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
            <line x1="20" y1="11" x2="23" y2="11" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
            <line x1="9" y1="17" x2="15" y2="17" stroke={colors.textLight} strokeWidth="1.5" strokeLinecap="round" />
          </svg>
          <span style={{ ...styles.time, fontStyle: "italic" }}>streaming...</span>
        </div>
        <div style={styles.content}>
          <MarkdownContent content={content} />
        </div>
      </div>
    </div>
  );
}

export function TriggerQuote({ content, time, onClick }: { content: string; time?: string; onClick?: () => void }) {
  const { colors } = useTheme();
  const text = content.length > 120 ? content.slice(0, 120) + "…" : content;
  const timeStr = time ? new Date(time).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : null;
  return (
    <div
      data-testid="trigger-quote"
      onClick={onClick}
      title={onClick ? "Jump to message" : undefined}
      style={{
        display: "flex",
        alignItems: "center",
        gap: 8,
        padding: "6px 12px",
        borderRadius: 6,
        backgroundColor: colors.surface,
        border: `1px solid ${colors.border}`,
        boxShadow: "0 1px 3px rgba(0,0,0,0.08)",
        cursor: onClick ? "pointer" : "default",
      }}
    >
      <svg width="12" height="12" viewBox="0 0 16 16" fill="none" style={{ flexShrink: 0, opacity: 0.5 }}>
        <path d="M14 10l-3 3-3-3" stroke={colors.textDim} strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        <path d="M11 13V6a3 3 0 0 0-3-3H2" stroke={colors.textDim} strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      {/* A long unbroken token, such as a URL, wraps instead of widening the
          quote past the chat column. */}
      <span style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere", fontSize: 12, color: colors.textDim, fontFamily: fonts.mono, lineHeight: 1.4 }}>{text}</span>
      {timeStr && <span style={{ fontSize: 11, color: colors.textDim, opacity: 0.7, flexShrink: 0 }}>{timeStr}</span>}
    </div>
  );
}

export function AgentActivityIndicator({ activity }: { activity: AgentActivityData }) {
  const { colors } = useTheme();
  const activityStyle = buildActivityStyle(colors);
  let icon = "&#9881;";
  let label = "";
  if (activity.activity === "model") {
    icon = "&#129302;"; // robot
    label = activity.model ?? "";
  } else if (activity.activity === "subagent_started") {
    icon = "&#128268;"; // link
    label = `Agent: ${activity.description ?? ""}`;
  } else if (activity.activity === "subagent_progress") {
    icon = "&#128269;"; // magnifying glass
    label = activity.description ?? "";
  } else if (activity.activity === "compacting") {
    icon = "&#128220;"; // scroll
    label = "Compacting context...";
  } else if (activity.activity === "thinking") {
    icon = "&#129504;"; // brain
    const toks = activity.description ?? "";
    label = toks && toks !== "0" ? `Thinking… (${toks} tokens)` : "Thinking…";
  } else if (activity.activity === "rate_limited") {
    icon = "&#9203;"; // hourglass
    label = activity.description ?? "Rate limited — retrying…";
  } else if (activity.activity === "image_build") {
    icon = "&#9203;"; // hourglass
    label = activity.description ?? "Waiting for the agent image build…";
  } else if (activity.activity === "tool_progress") {
    icon = "&#9201;"; // stopwatch
    label = activity.description ?? "";
  } else if (activity.activity === "task_notification") {
    icon = "&#128276;"; // bell
    label = activity.description ? `Background task: ${activity.description}` : "";
  } else if (activity.activity === "api_retry") {
    icon = "&#9203;"; // hourglass
    label = activity.description ? `API retry: ${activity.description}` : "";
  } else if (activity.activity === "background_tasks") {
    // The turn ended but Claude waits on background tasks before the next
    // one; an empty description means none are left.
    icon = "&#9203;"; // hourglass
    label = activity.description ? `Waiting on ${activity.description}` : "";
  }
  // Kinds without a label, such as image_ready (an image build wait is
  // over), clear the indicator.
  if (!label) return null;
  if (label.length > 100) label = label.slice(0, 100) + "...";
  return (
    <div style={activityStyle}>
      <span style={{ opacity: 0.5 }} dangerouslySetInnerHTML={{ __html: icon }} />
      <span style={{ color: colors.textMuted }}>{label}</span>
    </div>
  );
}

export function CompletionSummary({ info }: { info: { duration_ms?: number; num_turns?: number; stop_reason?: string; model?: string } }) {
  const { colors } = useTheme();
  const activityStyle = buildActivityStyle(colors);
  const parts: string[] = [];
  if (info.model) parts.push(info.model);
  if (info.duration_ms) {
    const sec = (info.duration_ms / 1000).toFixed(1);
    parts.push(`${sec}s`);
  }
  if (info.num_turns) parts.push(`${info.num_turns} turn${info.num_turns === 1 ? "" : "s"}`);
  if (info.stop_reason) parts.push(info.stop_reason);
  if (parts.length === 0) return null;
  return (
    <div style={activityStyle}>
      <span style={{ opacity: 0.5 }}>&#9201;</span>
      <span style={{ color: colors.textDim }}>{parts.join(" · ")}</span>
    </div>
  );
}

/** The line Claude Code adds to an image result, naming the image's file. */
const IMAGE_SOURCE_LINE = /^\[Image: source: .*\]$/gm;

export function ToolActivityIndicator({ toolName, input, result }: { toolName: string; input?: string; result?: ToolResult }) {
  const { colors } = useTheme();
  const channelId = useContext(ChannelContext);
  const activityStyle = buildActivityStyle(colors);
  const [expanded, setExpanded] = useState(false);
  const [inputExpanded, setInputExpanded] = useState(false);
  const [hovered, setHovered] = useState(false);
  const safeInput = input ?? "";
  const isPathTool = FILE_PATH_TOOLS.has(toolName);
  // Long tool inputs (e.g. multi-line Bash commands) are collapsed to a one-line
  // preview; clicking the header reveals the full command so nothing the agent
  // ran is hidden.
  const canExpandInput = !isPathTool && safeInput.length > 80;
  const truncated = canExpandInput ? safeInput.slice(0, 80) + "..." : safeInput;
  const images = result?.images ?? [];
  const [goneImages, setGoneImages] = useState(0);
  const text = result?.text ?? "";
  // The images stand in for the line naming their file, unless one is gone.
  const fullText = images.length > 0 && goneImages === 0 ? text.replace(IMAGE_SOURCE_LINE, "").trim() : text;
  const previewText = fullText.length > 120 ? fullText.slice(0, 120) + "..." : fullText;
  const hasResult = fullText !== "";
  const canExpand = fullText.length > 120;
  const resultColor = result?.is_error ? colors.warning : colors.textDim;
  // An Agent call's result names the subagent, which Peek shows.
  const agentId = toolName === "Agent" ? agentIdOf(fullText) : undefined;
  return (
    <div onMouseEnter={() => setHovered(true)} onMouseLeave={() => setHovered(false)} style={{ ...activityStyle, flexDirection: "column", alignItems: "flex-start", gap: 2 }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8, maxWidth: "100%" }}>
        <span style={{ opacity: 0.5 }}>&#9881;</span>
        <span style={{ color: colors.textMuted, fontWeight: 500 }}>{toolName}</span>
        {!inputExpanded && truncated && (
          // Click the (truncated) command to reveal the whole thing — same
          // affordance as the tool result below, no separate chevron.
          <span
            onClick={canExpandInput ? () => setInputExpanded(true) : undefined}
            title={canExpandInput ? "Show full command" : undefined}
            style={{ opacity: 0.85, cursor: canExpandInput ? "pointer" : "default", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}
          >
            {renderInputWithLinks(truncated, toolName, channelId)}
          </span>
        )}
        {safeInput && <CopyButton text={safeInput} visible={hovered} />}
        {agentId && (
          <SubagentPeekButton
            channelId={channelId}
            task={{ id: agentId, ...(safeInput ? { description: safeInput } : {}) }}
            style={{ padding: "0 6px", border: `1px solid ${colors.border}`, borderRadius: 4, background: "transparent", color: colors.textMuted, fontSize: 10, cursor: "pointer", flexShrink: 0 }}
            testId="tool-subagent-peek"
          />
        )}
      </div>
      {inputExpanded && (
        <div
          onClick={() => setInputExpanded(false)}
          title="Collapse command"
          style={{ marginLeft: 22, opacity: 0.85, whiteSpace: "pre-wrap", wordBreak: "break-word", fontFamily: fonts.mono, cursor: "pointer" }}
        >
          {renderInputWithLinks(safeInput, toolName, channelId)}
        </div>
      )}
      {hasResult && (
        <div style={{ display: "flex", alignItems: "flex-start", gap: 6, marginLeft: 22, maxWidth: "100%" }}>
          <div
            onClick={canExpand ? () => setExpanded((v) => !v) : undefined}
            style={{
              flex: 1,
              minWidth: 0,
              opacity: 0.6,
              color: resultColor,
              cursor: canExpand ? "pointer" : "default",
              whiteSpace: expanded ? "pre-wrap" : "normal",
              wordBreak: "break-word",
              fontFamily: fonts.mono,
            }}
          >
            {expanded ? fullText : previewText}
            {result?.truncated && <span style={{ opacity: 0.5 }}> (truncated)</span>}
          </div>
          <CopyButton text={fullText} visible={hovered} style={{ marginTop: 1 }} />
        </div>
      )}
      {images.length > 0 && <ToolImages channelId={channelId} names={images} onGone={() => setGoneImages((n) => n + 1)} />}
    </div>
  );
}

export function ThinkingBubble({ text, truncated }: { text?: string; truncated: boolean }) {
  const { colors } = useTheme();
  const [expanded, setExpanded] = useState(false);
  const safeText = text ?? "";
  const preview = safeText.length > 200 ? safeText.slice(0, 200) + "..." : safeText;
  return (
    <div
      onClick={() => setExpanded((v) => !v)}
      style={{
        marginBottom: 12,
        padding: "8px 12px",
        borderRadius: 8,
        borderLeft: `2px solid ${colors.border}`,
        backgroundColor: colors.surface,
        fontFamily: fonts.mono,
        fontSize: 12,
        color: colors.textDim,
        cursor: "pointer",
        whiteSpace: "pre-wrap",
        lineHeight: 1.5,
        opacity: 0.85,
      }}
    >
      <div style={{ fontSize: 10, fontWeight: 700, color: colors.textMuted, textTransform: "uppercase", letterSpacing: 1, marginBottom: 4 }}>Thinking</div>
      <div>{expanded ? safeText : preview}</div>
      {truncated && <div style={{ fontSize: 10, opacity: 0.5, marginTop: 4 }}>truncated</div>}
    </div>
  );
}

export function TaskChecklist({ tasks }: { tasks: TaskItem[] }) {
  const { colors } = useTheme();
  const completed = tasks.filter((t) => t.status === "completed").length;
  return (
    <div style={{ display: "flex", justifyContent: "center", padding: "4px 24px 0" }}>
      <div
        style={{
          width: "100%",
          maxWidth: 768,
          padding: "8px 14px",
          borderRadius: 8,
          border: `1px solid ${colors.border}`,
          backgroundColor: colors.surface,
          fontSize: 12,
          fontFamily: fonts.mono,
        }}
      >
        <div style={{ fontSize: 10, fontWeight: 700, color: colors.active, textTransform: "uppercase" as const, letterSpacing: 1, marginBottom: 4 }}>
          Tasks {completed}/{tasks.length}
        </div>
        {tasks.map((task) => (
          <div
            key={task.id}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 6,
              padding: "2px 0",
              color: task.status === "pending" ? colors.textDim : task.status === "in_progress" ? colors.active : colors.text,
            }}
          >
            <span style={{ fontSize: 14, lineHeight: 1 }}>{task.status === "completed" ? "☑" : "☐"}</span>
            <span
              style={{
                textDecoration: task.status === "completed" ? "line-through" : "none",
                opacity: task.status === "pending" ? 0.6 : 1,
              }}
            >
              {task.status === "in_progress" && task.activeForm ? task.activeForm : task.subject}
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}

// ── AskUserQuestion Card ──

const OTHER = "__other__";

export function AskUserQuestionCard({ questions, channelId, mode, onSent }: { questions: AskUserQuestion[]; channelId: string; mode: "agent" | "plan"; onSent?: () => void }) {
  const { colors } = useTheme();
  // Selected option labels per question. Single-select keeps at most one entry;
  // multiSelect questions accumulate several (checkbox semantics). OTHER is a
  // pseudo-label whose free text lives in otherTexts.
  const [selections, setSelections] = useState<Map<number, Set<string>>>(new Map());
  const [otherTexts, setOtherTexts] = useState<Map<number, string>>(new Map());
  // Option whose preview/description is currently surfaced (hover/focus), per question.
  const [focused, setFocused] = useState<Map<number, string>>(new Map());
  const [sending, setSending] = useState(false);

  const selectedFor = (qi: number): Set<string> => selections.get(qi) ?? new Set();

  const toggleOption = (qi: number, label: string, multi: boolean) => {
    setSelections((prev) => {
      const next = new Map(prev);
      const cur = new Set(prev.get(qi) ?? []);
      if (multi) {
        if (cur.has(label)) cur.delete(label);
        else cur.add(label);
      } else {
        // Single-select: replace, or clear if re-clicking the same chip.
        if (cur.has(label) && cur.size === 1) cur.clear();
        else {
          cur.clear();
          cur.add(label);
        }
      }
      next.set(qi, cur);
      return next;
    });
  };

  const setOtherText = (idx: number, value: string) => {
    setOtherTexts((prev) => {
      const next = new Map(prev);
      next.set(idx, value);
      return next;
    });
  };

  const setFocusedOpt = (qi: number, label: string) => {
    setFocused((prev) => {
      const next = new Map(prev);
      next.set(qi, label);
      return next;
    });
  };

  // Close the details popover once the pointer leaves the options (or
  // reaches "Other") or focus moves off an option.
  const clearFocusedOpt = (qi: number) => {
    setFocused((prev) => {
      if (!prev.has(qi)) return prev;
      const next = new Map(prev);
      next.delete(qi);
      return next;
    });
  };

  const handleSend = async () => {
    setSending(true);
    const answers: { question: string; labels: string[] }[] = [];
    for (let i = 0; i < questions.length; i++) {
      const q = questions[i]!;
      const sel = selectedFor(i);
      const labels = [...sel].filter((l) => l !== OTHER);
      if (sel.has(OTHER)) labels.push(otherTexts.get(i)?.trim() || "(no answer)");
      answers.push({ question: q.question, labels });
    }
    const content = formatAskAnswers(answers);
    try {
      await resolveAsk(channelId, "answer", content, mode);
      onSent?.();
    } catch {
      /* ignore */
    }
    setSending(false);
  };

  // Skip resolves the park without an answer: the agent's asking run is
  // already over, so nothing is sent and the channel simply unblocks, letting
  // anything queued behind the card run next.
  const handleSkip = async () => {
    setSending(true);
    try {
      await resolveAsk(channelId, "skip");
      onSent?.();
    } catch {
      /* ignore */
    }
    setSending(false);
  };

  const allAnswered = questions.every((_, i) => selectedFor(i).size > 0);

  // The description+preview of the option under the pointer or keyboard focus
  // (the tool schema's "rendered when this option is focused") floats above
  // the options instead of taking space in the card. The chat is
  // bottom-anchored, so a panel in the flow moved the card under the pointer
  // as it opened, closed or resized: it flickered, or the card jumped.
  return (
    <div
      data-testid="ask-user-card"
      style={{
        margin: "8px 16px",
        padding: "12px 16px",
        borderRadius: 8,
        border: `1px solid ${colors.active}`,
        backgroundColor: colors.surface,
      }}
    >
      <div style={{ fontSize: 11, fontWeight: 700, color: colors.active, textTransform: "uppercase", letterSpacing: 1, marginBottom: 8 }}>Claude has questions</div>
      {questions.map((q, qi) => {
        const multi = !!q.multiSelect;
        const sel = selectedFor(qi);
        const focusOpt = q.options?.find((o) => o.label === focused.get(qi));
        return (
          <div key={qi} style={{ marginBottom: qi < questions.length - 1 ? 12 : 0 }}>
            <div style={{ display: "flex", alignItems: "center", gap: 6, marginBottom: 4 }}>
              {q.header && (
                <div
                  style={{
                    fontSize: 10,
                    fontWeight: 700,
                    color: colors.active,
                    textTransform: "uppercase",
                    letterSpacing: 1,
                    padding: "1px 6px",
                    border: `1px solid ${colors.active}`,
                    borderRadius: 4,
                  }}
                >
                  {q.header}
                </div>
              )}
              {multi && (
                <div style={{ fontSize: 10, color: colors.textDim, fontFamily: fonts.mono }} title="Select one or more">
                  multi-select
                </div>
              )}
            </div>
            <div style={{ fontSize: 13, color: colors.text, marginBottom: 6 }}>{q.question}</div>
            {/* The popover is inside this block, so the pointer can move from
              an option onto it (to scroll a long preview) without closing it. */}
            <div style={{ position: "relative" }} onMouseLeave={() => clearFocusedOpt(qi)}>
              <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                {q.options?.map((opt) => {
                  const isSelected = sel.has(opt.label);
                  return (
                    <button
                      key={opt.label}
                      onClick={() => toggleOption(qi, opt.label, multi)}
                      onMouseEnter={() => setFocusedOpt(qi, opt.label)}
                      onFocus={() => setFocusedOpt(qi, opt.label)}
                      onBlur={() => clearFocusedOpt(qi)}
                      style={{
                        display: "inline-flex",
                        alignItems: "center",
                        gap: 6,
                        padding: "4px 10px",
                        fontSize: 12,
                        fontFamily: fonts.mono,
                        border: `1px solid ${isSelected ? colors.active : colors.border}`,
                        borderRadius: multi ? 6 : 12,
                        backgroundColor: isSelected ? colors.active : "transparent",
                        color: isSelected ? "#fff" : colors.text,
                        cursor: "pointer",
                      }}
                    >
                      <span aria-hidden style={{ opacity: 0.9 }}>
                        {multi ? (isSelected ? "☑" : "☐") : isSelected ? "◉" : "○"}
                      </span>
                      {opt.label}
                    </button>
                  );
                })}
                <button
                  onClick={() => toggleOption(qi, OTHER, multi)}
                  onMouseEnter={() => clearFocusedOpt(qi)}
                  style={{
                    padding: "4px 10px",
                    fontSize: 12,
                    fontFamily: fonts.mono,
                    border: `1px solid ${sel.has(OTHER) ? colors.active : colors.border}`,
                    borderRadius: multi ? 6 : 12,
                    backgroundColor: sel.has(OTHER) ? colors.active : "transparent",
                    color: sel.has(OTHER) ? "#fff" : colors.textDim,
                    cursor: "pointer",
                  }}
                >
                  Other...
                </button>
              </div>
              {/* Description + preview of the focused option (Claude may attach a
              mockup or code snippet to compare options). */}
              {focusOpt && (focusOpt.description || focusOpt.preview) && (
                <div style={{ position: "absolute", left: 0, right: 0, bottom: "100%", paddingBottom: 6, zIndex: 20 }}>
                  <div
                    data-testid="ask-option-details"
                    style={{ padding: 8, backgroundColor: colors.bg, border: `1px solid ${colors.textDim}`, borderRadius: 6, boxShadow: "0 4px 16px rgba(0,0,0,0.35)" }}
                  >
                    <div style={{ fontSize: 11, fontWeight: 600, color: colors.textLight, marginBottom: focusOpt.description ? 4 : 0 }}>{focusOpt.label}</div>
                    {focusOpt.description && <div style={{ fontSize: 12, color: colors.textDim }}>{focusOpt.description}</div>}
                    {focusOpt.preview && (
                      <pre
                        style={{
                          marginTop: focusOpt.description ? 6 : 4,
                          marginBottom: 0,
                          padding: 8,
                          maxHeight: 220,
                          overflow: "auto",
                          fontSize: 11,
                          fontFamily: fonts.mono,
                          backgroundColor: colors.codeBlockBg,
                          borderRadius: 4,
                          color: colors.text,
                          whiteSpace: "pre-wrap",
                          wordBreak: "break-word",
                        }}
                      >
                        {focusOpt.preview}
                      </pre>
                    )}
                  </div>
                </div>
              )}
            </div>
            {sel.has(OTHER) && (
              <textarea
                autoFocus
                placeholder="Type your answer (⌘/Ctrl+Enter to send)…"
                value={otherTexts.get(qi) || ""}
                onChange={(e) => setOtherText(qi, e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault();
                    if (allAnswered && !sending) void handleSend();
                  }
                }}
                rows={3}
                disabled={sending}
                style={{
                  marginTop: 6,
                  width: "100%",
                  boxSizing: "border-box",
                  padding: 8,
                  fontSize: 12,
                  fontFamily: fonts.mono,
                  backgroundColor: colors.codeBlockBg,
                  border: `1px solid ${colors.border}`,
                  borderRadius: 6,
                  color: colors.text,
                  outline: "none",
                  resize: "vertical",
                }}
              />
            )}
          </div>
        );
      })}
      <div style={{ marginTop: 10, display: "flex", gap: 8 }}>
        <button
          onClick={handleSend}
          disabled={!allAnswered || sending}
          style={{
            padding: "5px 16px",
            fontSize: 12,
            fontFamily: fonts.mono,
            border: `1px solid ${colors.active}`,
            borderRadius: 12,
            backgroundColor: allAnswered ? colors.active : "transparent",
            color: allAnswered ? "#fff" : colors.textDim,
            cursor: allAnswered ? "pointer" : "default",
            opacity: sending ? 0.5 : 1,
          }}
        >
          {sending ? "Sending..." : "Send Answers"}
        </button>
        <button
          onClick={handleSkip}
          disabled={sending}
          title="Unblock the channel without answering — anything queued runs next"
          style={{
            padding: "5px 16px",
            fontSize: 12,
            fontFamily: fonts.mono,
            border: `1px solid ${colors.border}`,
            borderRadius: 12,
            backgroundColor: "transparent",
            color: colors.text,
            cursor: "pointer",
            opacity: sending ? 0.5 : 1,
          }}
        >
          Skip
        </button>
      </div>
    </div>
  );
}

// ── ExitPlanMode Card ──

export function ExitPlanCard({ plan, channelId, setMode, onSent }: { plan: ExitPlanModeData; channelId: string; setMode: (m: "agent" | "plan") => void; onSent?: () => void }) {
  const { colors } = useTheme();
  const [sending, setSending] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [changesOpen, setChangesOpen] = useState(false);
  const [changesText, setChangesText] = useState("");

  const handleApprove = async () => {
    setSending(true);
    try {
      await resolvePlan(channelId, "approve");
      // Flip pill only after the POST succeeds — otherwise a failed approve
      // leaves the pill on "agent" while the card still shows an unresolved plan.
      setMode("agent");
      onSent?.();
    } catch {
      /* ignore */
    }
    setSending(false);
  };

  const handleReject = async () => {
    setSending(true);
    try {
      // ExitPlanMode auto-flipped the pill to "agent"; revert so any
      // already-queued messages stay in plan mode when the drain resumes.
      setMode("plan");
      await resolvePlan(channelId, "reject");
      onSent?.();
    } catch {
      /* ignore */
    }
    setSending(false);
  };

  const handleRequestChanges = async () => {
    const prompt = changesText.trim();
    setSending(true);
    try {
      setMode("plan");
      await resolvePlan(channelId, "deny", prompt, "plan");
      onSent?.();
    } catch {
      /* ignore */
    }
    setSending(false);
  };

  const lines = plan.plan.split("\n");
  const preview = lines.slice(0, 5).join("\n");
  const hasMore = lines.length > 5;

  return (
    <div
      style={{
        margin: "8px 16px",
        padding: "12px 16px",
        borderRadius: 8,
        border: `1px solid ${colors.warning}`,
        backgroundColor: colors.surface,
      }}
    >
      <div style={{ fontSize: 11, fontWeight: 700, color: colors.warning, textTransform: "uppercase", letterSpacing: 1, marginBottom: 8 }}>Plan ready for review</div>
      <div
        style={{
          fontSize: 12,
          fontFamily: fonts.mono,
          color: colors.text,
          whiteSpace: "pre-wrap",
          lineHeight: 1.5,
          maxHeight: expanded ? undefined : 120,
          overflow: expanded ? undefined : "hidden",
        }}
      >
        {expanded ? plan.plan : preview}
      </div>
      {hasMore && (
        <button
          onClick={() => setExpanded((v) => !v)}
          style={{
            background: "none",
            border: "none",
            color: colors.active,
            cursor: "pointer",
            fontSize: 11,
            padding: "4px 0",
            fontFamily: fonts.mono,
          }}
        >
          {expanded ? "Show less" : `Show all (${lines.length} lines)`}
        </button>
      )}
      <div style={{ display: "flex", gap: 8, marginTop: 10, flexWrap: "wrap" }}>
        <button
          onClick={handleApprove}
          disabled={sending}
          style={{
            padding: "5px 16px",
            fontSize: 12,
            fontFamily: fonts.mono,
            border: `1px solid ${colors.active}`,
            borderRadius: 12,
            backgroundColor: colors.active,
            color: "#fff",
            cursor: "pointer",
            opacity: sending ? 0.5 : 1,
          }}
        >
          Approve & Execute
        </button>
        <button
          onClick={() => setChangesOpen((v) => !v)}
          disabled={sending}
          style={{
            padding: "5px 16px",
            fontSize: 12,
            fontFamily: fonts.mono,
            border: `1px solid ${colors.border}`,
            borderRadius: 12,
            backgroundColor: "transparent",
            color: colors.text,
            cursor: "pointer",
            opacity: sending ? 0.5 : 1,
          }}
        >
          Request Changes
        </button>
        <button
          onClick={handleReject}
          disabled={sending}
          style={{
            padding: "5px 16px",
            fontSize: 12,
            fontFamily: fonts.mono,
            border: `1px solid ${colors.border}`,
            borderRadius: 12,
            backgroundColor: "transparent",
            color: colors.text,
            cursor: "pointer",
            opacity: sending ? 0.5 : 1,
          }}
        >
          Discard
        </button>
      </div>
      {changesOpen && (
        <div style={{ marginTop: 10, display: "flex", flexDirection: "column", gap: 8 }}>
          <textarea
            value={changesText}
            onChange={(e) => setChangesText(e.target.value)}
            placeholder="Describe the changes you want before approving..."
            rows={3}
            style={{
              width: "100%",
              padding: "6px 8px",
              fontSize: 12,
              fontFamily: fonts.mono,
              color: colors.text,
              backgroundColor: colors.surface,
              border: `1px solid ${colors.border}`,
              borderRadius: 6,
              resize: "vertical",
              boxSizing: "border-box",
            }}
          />
          <div style={{ display: "flex", gap: 8 }}>
            <button
              onClick={handleRequestChanges}
              disabled={sending || !changesText.trim()}
              style={{
                padding: "5px 16px",
                fontSize: 12,
                fontFamily: fonts.mono,
                border: `1px solid ${colors.active}`,
                borderRadius: 12,
                backgroundColor: colors.active,
                color: "#fff",
                cursor: "pointer",
                opacity: sending || !changesText.trim() ? 0.5 : 1,
              }}
            >
              Send changes
            </button>
            <button
              onClick={() => {
                setChangesOpen(false);
                setChangesText("");
              }}
              disabled={sending}
              style={{
                padding: "5px 16px",
                fontSize: 12,
                fontFamily: fonts.mono,
                border: `1px solid ${colors.border}`,
                borderRadius: 12,
                backgroundColor: "transparent",
                color: colors.text,
                cursor: "pointer",
                opacity: sending ? 0.5 : 1,
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

export function renderTimelineItem(it: TimelineItem, resultsByToolUseID: Map<string, ToolResult>, skippedToolResultIDs: Set<string>): React.ReactNode {
  const node = renderTimelineEvent(it, resultsByToolUseID, skippedToolResultIDs);
  if (!node || !it.container_id) return node;
  // The paths an event shows are looked up in the container it ran in.
  return (
    <ContainerContext.Provider key={`ctr-${it.kind}-${it.id}`} value={it.container_id}>
      {node}
    </ContainerContext.Provider>
  );
}

function renderTimelineEvent(it: TimelineItem, resultsByToolUseID: Map<string, ToolResult>, skippedToolResultIDs: Set<string>): React.ReactNode {
  if (it.kind === "thinking") {
    return <ThinkingBubble key={`t-${it.id}`} text={it.text} truncated={it.truncated ?? false} />;
  }
  if (it.kind === "tool_use") {
    if (it.tool_use_id && skippedToolResultIDs.has(it.tool_use_id)) {
      const result = resultsByToolUseID.get(it.tool_use_id)!;
      return <ToolActivityIndicator key={`tu-${it.id}`} toolName={it.tool_name} input={it.tool_input} result={result} />;
    }
    return <ToolActivityIndicator key={`tu-${it.id}`} toolName={it.tool_name} input={it.tool_input} />;
  }
  if (it.kind === "tool_result") {
    if (it.tool_use_id && skippedToolResultIDs.has(it.tool_use_id)) return null;
    return <ToolActivityIndicator key={`tr-${it.id}`} toolName="result" input="" result={{ text: it.text, is_error: it.is_error ?? false, truncated: it.truncated ?? false, images: it.images }} />;
  }
  if (it.kind === "compacting") {
    return <CompactingMarker key={`c-${it.id}`} />;
  }
  if (it.kind === "rewind") {
    return <RewindMarker key={`rw-${it.id}`} sessionId={it.session_id} />;
  }
  if (it.kind === "fork") {
    return <ForkMarker key={`fk-${it.id}`} sessionId={it.session_id} tags={it.tags} />;
  }
  return null;
}
