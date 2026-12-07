import { forwardRef, type ReactNode, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { ChatState } from "../../hooks/useChatState";
import { useTheme } from "../../ThemeContext";
import type { Message, TimelineItem } from "../../types";
import { ApprovalCard } from "./ApprovalCard";
import { AgentActivityIndicator, AskUserQuestionCard, CompletionSummary, ExitPlanCard, MessageBubble, renderTimelineItem, StreamingBubble, TaskChecklist, ToolRunBlock, TriggerQuote } from "./bubbles";
import { locateMatch } from "./chatFind";
import { buildMessageStyles, ChannelContext } from "./chatShared";
import { turnEndMsgIds } from "./explainState";
import { orderTimelineItems } from "./orderTimelineItems";
import { processingMsgIdOf } from "./processingMsg";
import { type HoldingTask, QueuedMessagesPopup } from "./QueuedMessagesPopup";
import { TaskRunNotice } from "./TaskRunNotice";

export interface ChatMessagesProps {
  channelId: string;
  chatState: ChatState;
  /** Where the up/down pair between the user's sent messages goes: the composer's side. None without it. */
  userNavSlot?: HTMLElement | null;
  scrollToMessageId?: number | null;
  /** The find bar's term: the view goes to it inside the message, and it's marked. */
  findTerm?: string;
  onScrollComplete?: (found: boolean) => void;
  onQuote?: (msg: Message) => void;
  // Opens a queued message in the composer for editing; resolves false when
  // the message already started.
  onEditQueued?: (msg: Message) => Promise<boolean>;
  // The queued message currently open in the composer, if any.
  editingMsgId?: string | null;
  // Forks the conversation at a message into a new thread; unset hides +fork.
  onFork?: (msg: Message) => Promise<void>;
  // Shown under the transcript, above the deck: the cards that run into the
  // composer and must stay last.
  aboveQueue?: ReactNode;
  // The deck's upper cards, given how many cards are below them: the
  // task-run notice and the queued tray, which this renders.
  deckTop?: (below: number) => ReactNode;
  // The task run the queued messages wait on, if one holds the channel.
  holdingTask?: HoldingTask | null;
}

export interface ChatMessagesHandle {
  scrollToBottom: () => void;
}

// How long a linked or searched-for message stays outlined once it's in view.
const HIGHLIGHT_IN_VIEW_MS = 5000;

// The find bar's match is painted with the CSS Custom Highlight API, which
// marks a Range without touching the DOM React renders.
const FIND_HIGHLIGHT = "loop-find";

// Going to a sent message puts its top this far below the view's top. A
// message counts as before or after the view's top only past USER_NAV_SLACK,
// so the one just gone to is neither, and the next click moves on from it.
const USER_NAV_OFFSET = 8;
const USER_NAV_SLACK = 16;

interface UserNav {
  count: number;
  prev: boolean;
  next: boolean;
}

const NO_USER_NAV: UserNav = { count: 0, prev: false, next: false };

// userNavTarget returns the sent message to go to from the view's top: the
// nearest one above it, or below it.
function userNavTarget(container: HTMLElement, dir: "prev" | "next"): HTMLElement | null {
  const top = container.getBoundingClientRect().top;
  const nodes = [...container.querySelectorAll<HTMLElement>('[data-msg-uuid][data-is-user="true"]')];
  if (dir === "prev") return nodes.findLast((n) => n.getBoundingClientRect().top < top - USER_NAV_SLACK) ?? null;
  return nodes.find((n) => n.getBoundingClientRect().top > top + USER_NAV_SLACK) ?? null;
}

// matchRange returns the first occurrence of term in el's rendered text.
function matchRange(el: Element, term: string): Range | null {
  const nodes: Text[] = [];
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) nodes.push(n as Text);
  const hit = locateMatch(
    nodes.map((n) => n.data),
    term,
  );
  if (!hit) return null;
  const range = document.createRange();
  range.setStart(nodes[hit.start.node]!, hit.start.offset);
  range.setEnd(nodes[hit.end.node]!, hit.end.offset);
  return range;
}

// revealMessage scrolls el into the middle of the container, or, when term
// is in its text, that occurrence. A message taller than the view is shown
// from its top instead: centring it would show only its middle, with neither
// its header nor its outline's top edge in sight.
function revealMessage(container: HTMLElement, el: Element, term: string | undefined): Range | null {
  const range = term ? matchRange(el, term) : null;
  if (range) {
    const r = range.getBoundingClientRect();
    const c = container.getBoundingClientRect();
    // Rects are in viewport pixels, scrollTop in the container's own; they
    // differ by the chat's zoom.
    const scale = c.height / container.clientHeight || 1;
    container.scrollTop += (r.top - c.top - (c.height - r.height) / 2) / scale;
    return range;
  }
  el.scrollIntoView({
    block: el.getBoundingClientRect().height > container.getBoundingClientRect().height ? "start" : "center",
  });
  return null;
}

export const ChatMessages = forwardRef<ChatMessagesHandle, ChatMessagesProps>(function ChatMessages(
  { channelId, chatState, scrollToMessageId, findTerm, onScrollComplete, onQuote, onEditQueued, editingMsgId, onFork, aboveQueue, deckTop, holdingTask, userNavSlot },
  ref,
) {
  const { colors } = useTheme();
  const styles = buildMessageStyles(colors);
  const {
    items,
    liveTail,
    messages,
    loading,
    loadMore,
    hasMore,
    streamingContent,
    isRunning,
    agentActivity,
    askUserQuestions,
    exitPlanRequest,
    agentTasks,
    completionInfo,
    triggerContent,
    gateApprovals,
    processingMsgId,
    queuedMessages: backendQueue,
  } = chatState;
  // The approval card belongs to chat only when the gate is attributed to the
  // chat agent. Terminal-sourced gates ("terminal:<leafId>") render in the
  // matching terminal pane instead.
  const chatGateApproval = gateApprovals["chat"] ?? null;
  // Pair tool_use with its tool_result by tool_use_id so the renderer can
  // collapse them into a single pill with output. Skip pairing when the
  // tool_use_id is empty (live events without a stable id).
  const allItems: TimelineItem[] = useMemo(() => orderTimelineItems([...items, ...liveTail], new Set(backendQueue.filter((m) => m.adding).map((m) => m.msg_id))), [items, liveTail, backendQueue]);
  const { resultsByToolUseID, skippedToolResultIDs } = useMemo(() => {
    const results = new Map<string, { text: string; is_error: boolean; truncated: boolean }>();
    for (const it of allItems) {
      if (it.kind === "tool_result" && it.tool_use_id) {
        results.set(it.tool_use_id, {
          text: it.text,
          is_error: it.is_error ?? false,
          truncated: it.truncated ?? false,
        });
      }
    }
    const skipped = new Set<string>();
    for (const it of allItems) {
      if (it.kind === "tool_use" && it.tool_use_id && results.has(it.tool_use_id)) {
        skipped.add(it.tool_use_id);
      }
    }
    return { resultsByToolUseID: results, skippedToolResultIDs: skipped };
  }, [allItems]);
  // While compacting is actively in progress the bottom "Compacting context..."
  // indicator is showing — suppress the trailing in-timeline "Compacted context"
  // marker so we don't render the past-tense stamp before the action finishes.
  // Once agentActivity transitions away (to "model" etc.) the marker reappears.
  const isCompacting = isRunning && agentActivity?.activity === "compacting";
  const visibleAllItems = useMemo(() => {
    if (!isCompacting) return allItems;
    for (let i = allItems.length - 1; i >= 0; i--) {
      if (allItems[i]!.kind === "compacting") {
        const suppressedId = allItems[i]!.id;
        return allItems.filter((it) => !(it.kind === "compacting" && it.id === suppressedId));
      }
    }
    return allItems;
  }, [allItems, isCompacting]);
  const bottomRef = useRef<HTMLDivElement>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const autoScrollRef = useRef(true);
  // Scrolled up from the latest message, which shows the jump-to-latest button.
  const [scrolledUp, setScrolledUp] = useState(false);
  const [highlightedMsgId, setHighlightedMsgId] = useState<number | null>(null);

  const scrollToBottom = useCallback(() => {
    autoScrollRef.current = true;
    requestAnimationFrame(() => bottomRef.current?.scrollIntoView({ behavior: "smooth" }));
  }, []);

  useImperativeHandle(ref, () => ({ scrollToBottom }), [scrollToBottom]);

  // Straight to the latest message, however far up the view is: a smooth
  // scroll through a long chat is slow, and its scroll events would turn
  // following the latest message off again on the way.
  const jumpToLatest = useCallback(() => {
    // The button is inside the container, so it's mounted.
    const el = containerRef.current!;
    autoScrollRef.current = true;
    el.scrollTop = el.scrollHeight;
  }, []);

  // An older page goes in above what's being read, and the view should stay
  // on it. The browser only keeps the view in place when it's scrolled away
  // from the very top, and paging starts at the top, so the view would stay
  // there and show the start of the new page instead. So the distance from
  // the bottom is measured while rendering the new items, when the DOM still
  // holds the old ones, and the view is put back at that distance once
  // they're in.
  const firstItemRef = useRef<TimelineItem | undefined>(undefined);
  const fromBottomRef = useRef<number | null>(null);
  if (items[0] !== firstItemRef.current && containerRef.current) {
    fromBottomRef.current = containerRef.current.scrollHeight - containerRef.current.scrollTop;
  }
  useLayoutEffect(() => {
    const prevFirst = firstItemRef.current;
    const fromBottom = fromBottomRef.current;
    firstItemRef.current = items[0];
    fromBottomRef.current = null;
    const el = containerRef.current;
    // Only when the old first item is still there, further down: a page was
    // added above it (not a new channel, or the head refetched after a run).
    if (el && prevFirst && fromBottom !== null && items.indexOf(prevFirst) > 0) {
      el.scrollTop = el.scrollHeight - fromBottom;
    }
  }, [items]);

  // Auto-scroll to bottom on new messages, timeline growth, or streaming updates.
  // A layout effect, so the pin lands before the paint: a plain effect lets a
  // newly opened channel paint once at its top, then jump to its bottom.
  useLayoutEffect(() => {
    if (!autoScrollRef.current) return;
    // Jump straight to the true scroll bottom (no smooth animation). While a reply
    // streams, the content keeps growing, so a smooth scroll — which animates
    // toward the height captured when it started — settles ABOVE the new bottom.
    // That both leaves the latest text below the fold and trips handleScroll's
    // "at bottom?" check, flipping auto-follow off until the user manually scrolls
    // down. An instant pin to scrollHeight always tracks the growing content (and
    // keeps interactive cards' action buttons in view).
    const el = containerRef.current!;
    el.scrollTop = el.scrollHeight;
    // Re-pin not just on message/stream growth but whenever the bottom region
    // changes height: the queue (backendQueue) gaining/losing items, a run
    // starting/finishing (isRunning) which mounts the processing indicator and
    // the sticky "currently running" quote banner, the quote's source/content
    // (processingMsgId/triggerContent), or the completion summary. Without these,
    // those elements appear below the fold and the view stays put.
  }, [
    messages,
    items,
    liveTail,
    streamingContent,
    agentActivity,
    askUserQuestions,
    exitPlanRequest,
    agentTasks,
    chatGateApproval,
    isRunning,
    processingMsgId,
    backendQueue,
    triggerContent,
    completionInfo,
  ]);

  // Scroll to a specific message (from search or a message link) and
  // highlight it. A message older than what's loaded is paged in first.
  useEffect(() => {
    if (!scrollToMessageId || !containerRef.current) return;
    const el = containerRef.current.querySelector(`[data-msg-id="${scrollToMessageId}"]`);
    if (el) {
      autoScrollRef.current = false;
      // Straight there: a smooth scroll starts at the bottom, and its first
      // scroll event would turn following the latest message back on.
      const range = revealMessage(containerRef.current, el, findTerm);
      if (range) CSS.highlights?.set(FIND_HIGHLIGHT, new Highlight(range));
      setHighlightedMsgId(scrollToMessageId);
      onScrollComplete?.(true);
      return;
    }
    // Wait for the first page, and for a page that's on its way.
    if (items.length === 0 || loading) return;
    // Row ids grow with the timeline, so once the oldest loaded item is older
    // than the message, it isn't in this channel's chat.
    if (hasMore && items[0]!.id > scrollToMessageId) loadMore();
    else onScrollComplete?.(false);
  }, [scrollToMessageId, messages, items, loading, hasMore, loadMore]);

  // The marked occurrence goes when the find bar closes or its term changes.
  useEffect(() => () => void CSS.highlights?.delete(FIND_HIGHLIGHT), [findTerm]);

  // The highlight stays until the message has been in view for a few seconds
  // straight, so scrolling away before reading it doesn't lose the mark.
  useEffect(() => {
    const container = containerRef.current;
    const el = highlightedMsgId === null ? null : container?.querySelector(`[data-msg-id="${highlightedMsgId}"]`);
    if (!container || !el) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const observer = new IntersectionObserver(
      (entries) => {
        clearTimeout(timer);
        // A busy page can hand over several changes at once, oldest first;
        // only the newest says where the message is now.
        if (entries.at(-1)?.isIntersecting) timer = setTimeout(() => setHighlightedMsgId(null), HIGHLIGHT_IN_VIEW_MS);
      },
      { root: container },
    );
    observer.observe(el);
    return () => {
      observer.disconnect();
      clearTimeout(timer);
    };
  }, [highlightedMsgId]);

  // jumpToUserMessage brings target to the view's top and marks it.
  const jumpToUserMessage = useCallback((container: HTMLElement, target: HTMLElement) => {
    // A jump, not a smooth scroll: on the way through the replies between two
    // sent messages none of them is in view, which flashed the pinned prompt
    // quote at the top, and nearing the top paged older messages in, which
    // cut the scroll short.
    autoScrollRef.current = false;
    container.scrollTop += target.getBoundingClientRect().top - container.getBoundingClientRect().top - USER_NAV_OFFSET;
    // Marked like a message a search goes to, so it's clear which one it is.
    setHighlightedMsgId(Number(target.dataset.msgId));
  }, []);

  // Up with no sent message above among the loaded ones pages older ones in
  // until there is one, or the chat's start is reached.
  const [prevPending, setPrevPending] = useState(false);
  const goToUserMessage = useCallback(
    (dir: "prev" | "next") => {
      // The buttons only show once the messages have been measured, so
      // the container is mounted.
      const container = containerRef.current!;
      const target = userNavTarget(container, dir);
      if (target) jumpToUserMessage(container, target);
      else if (dir === "prev") setPrevPending(true);
    },
    [jumpToUserMessage],
  );
  useEffect(() => {
    // Runs after the layout effect that keeps the view in place over a page
    // added above, so what's above the view's top is measured from there.
    if (!prevPending || loading) return;
    const container = containerRef.current!;
    const target = userNavTarget(container, "prev");
    if (target) jumpToUserMessage(container, target);
    else if (hasMore) {
      loadMore();
      return;
    }
    setPrevPending(false);
  }, [prevPending, items, loading, hasMore, loadMore, jumpToUserMessage]);

  // Track whether user has scrolled up.
  const handleScroll = useCallback(() => {
    // Only the container's own scroll events call this.
    const el = containerRef.current!;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
    autoScrollRef.current = atBottom;
    setScrolledUp(!atBottom);

    // Load more when nearing the top, so the next page is usually in before
    // the top is reached.
    if (el.scrollTop < el.clientHeight && hasMore && !loading) {
      loadMore();
    }
  }, [hasMore, loading, loadMore]);

  // Canonical queue and processing pointer both come from the backend:
  //   - `processingMsgId` is set by agent.status (running) and cleared on
  //     completion / messages.processed for that id.
  //   - `backendQueue` is the GET /api/channels/{id}/queued response, already
  //     ordered by (priority DESC, id ASC). It includes the in-flight row so
  //     we filter it out for the "waiting behind" list.
  // Fallback: before the run's agent.status arrives, the row it claimed.
  const effectiveProcessingMsgId = processingMsgIdOf(processingMsgId, isRunning, backendQueue);
  const { queuedMessages, queuePositionByMsgId, addingMsgIdSet, queuedMsgIdSet } = useMemo(() => {
    // Messages waiting behind the currently-processing one; deletable from the popup.
    const queued = backendQueue.filter((m) => m.msg_id !== effectiveProcessingMsgId);
    // Queue position labels ("1/3" etc.) keyed by msg_id. Backend order is
    // already (priority DESC, id ASC), so positions are simply 1-indexed. Rows
    // added to the running turn aren't waiting their turn and get no position.
    const waiting = queued.filter((m) => !m.adding);
    const positions = new Map<string, string>();
    waiting.forEach((m, idx) => {
      positions.set(m.msg_id, `${idx + 1}/${waiting.length}`);
    });
    const adding = new Set(queued.filter((m) => m.adding).map((m) => m.msg_id));
    // Set of msg_ids the backend considers queued. Used to drive the per-bubble
    // "queued" label so it stays synced with the popup even when the locally
    // loaded message's is_processed field is stale.
    const queuedIds = new Set(queued.map((m) => m.msg_id));
    return {
      queuedMessages: queued,
      queuePositionByMsgId: positions,
      addingMsgIdSet: adding,
      queuedMsgIdSet: queuedIds,
    };
  }, [backendQueue, effectiveProcessingMsgId]);
  // The bot messages that end a finished turn carry its Explain action.
  const turnEnds = useMemo(
    () =>
      turnEndMsgIds(
        visibleAllItems.flatMap((it) => (it.kind === "message" ? [it.data] : [])),
        isRunning ? effectiveProcessingMsgId : null,
      ),
    [visibleAllItems, isRunning, effectiveProcessingMsgId],
  );
  // Pre-group and filter tool runs so streaming tokens and activity updates
  // reuse the same groups. Tool events rebuild them; ToolRunBlock then skips
  // the runs whose items and results are unchanged (see sameToolRun).
  const renderedGroups = useMemo(
    () =>
      groupTimelineItems(visibleAllItems, queuedMsgIdSet).map((g) =>
        g.kind === "message"
          ? g
          : {
              ...g,
              visible: g.items.filter((it) => !(it.kind === "tool_result" && it.tool_use_id && skippedToolResultIDs.has(it.tool_use_id))),
            },
      ),
    [visibleAllItems, queuedMsgIdSet, skippedToolResultIDs],
  );

  // Track the viewport status (above / visible / below) of every user
  // message in the chat. "visible" means the user can still read the
  // message header — i.e. the bubble's top edge is inside the viewport.
  // A long message that's scrolled so far up that only its trailing lines
  // remain is "above" because the content (which lives at the top) is
  // gone. IntersectionObserver can't reliably fire on this top-edge
  // crossing without changing the intersection ratio, so we recompute
  // states on every scroll/resize via rAF instead.
  const [userMsgStates, setUserMsgStates] = useState<Map<string, "above" | "visible" | "below">>(new Map());
  // The up/down buttons that go between the messages the user sent.
  const [userNav, setUserNav] = useState<UserNav>(NO_USER_NAV);
  useEffect(() => {
    const container = containerRef.current!;
    let rafId = 0;
    const recompute = () => {
      rafId = 0;
      const rect = container.getBoundingClientRect();
      const nodes = container.querySelectorAll<HTMLElement>('[data-msg-uuid][data-is-user="true"]');
      // At the bottom, a message below the top can't be brought up to it.
      const atBottom = container.scrollHeight - container.scrollTop - container.clientHeight < 2;
      const nav: UserNav = {
        count: nodes.length,
        prev: userNavTarget(container, "prev") !== null,
        next: !atBottom && userNavTarget(container, "next") !== null,
      };
      setUserNav((prev) => (prev.count === nav.count && prev.prev === nav.prev && prev.next === nav.next ? prev : nav));
      setUserMsgStates((prev) => {
        const next = new Map<string, "above" | "visible" | "below">();
        nodes.forEach((n) => {
          const id = n.dataset.msgUuid;
          if (!id) return;
          const r = n.getBoundingClientRect();
          if (r.top < rect.top) next.set(id, "above");
          else if (r.top > rect.bottom) next.set(id, "below");
          else next.set(id, "visible");
        });
        if (prev.size === next.size) {
          let same = true;
          for (const [k, v] of next) {
            if (prev.get(k) !== v) {
              same = false;
              break;
            }
          }
          if (same) return prev;
        }
        return next;
      });
    };
    const schedule = () => {
      if (rafId) return;
      rafId = requestAnimationFrame(recompute);
    };
    recompute();
    container.addEventListener("scroll", schedule, { passive: true });
    const ro = new ResizeObserver(schedule);
    ro.observe(container);
    return () => {
      container.removeEventListener("scroll", schedule);
      ro.disconnect();
      if (rafId) cancelAnimationFrame(rafId);
    };
  }, [messages, items, liveTail]);

  // Decide which user message (if any) to quote in the floating banner.
  // - "bottom": the in-flight run's triggering message when it's scrolled
  //   away — pins to the bottom near the live tail so the user keeps
  //   context about what's currently running.
  // - "top": when no run is in flight and no user message is visible at
  //   all (parked deep in a stretch of bot output), surface the most
  //   recent user message above the viewport, pinned to the top so it
  //   reads as the prompt the visible content is replying to.
  const userMessages = useMemo(() => messages.filter((m) => !m.is_bot), [messages]);
  const quoteAnchor: {
    msgId: string;
    content: string;
    time?: string;
    position: "top" | "bottom";
  } | null = (() => {
    if (isRunning && effectiveProcessingMsgId && userMsgStates.get(effectiveProcessingMsgId) !== "visible") {
      // userMessages only spans the locally loaded window; for runs whose
      // trigger row predates the loaded pages, the backend queue (which
      // includes the in-flight row) still has the full Message.
      const m = userMessages.find((u) => u.msg_id === effectiveProcessingMsgId) ?? backendQueue.find((b) => b.msg_id === effectiveProcessingMsgId);
      const content = triggerContent ?? m?.content ?? "";
      if (!content) return null;
      return {
        msgId: effectiveProcessingMsgId,
        content,
        time: m?.created_at,
        position: "bottom",
      };
    }
    const anyVisible = userMessages.some((m) => userMsgStates.get(m.msg_id) === "visible");
    if (!anyVisible) {
      for (let i = userMessages.length - 1; i >= 0; i--) {
        const m = userMessages[i]!;
        if (userMsgStates.get(m.msg_id) === "above" && m.content) {
          return {
            msgId: m.msg_id,
            content: m.content,
            time: m.created_at,
            position: "top",
          };
        }
      }
    }
    return null;
  })();

  return (
    <ChannelContext.Provider value={channelId}>
      <div ref={containerRef} style={styles.messages} onScroll={handleScroll}>
        <style>{`@keyframes loop-msg-blink { 50% { outline-color: transparent; } } ::highlight(${FIND_HIGHLIGHT}) { background-color: ${colors.warning}; color: #000; } .loop-above-queue:not(:empty) { padding-bottom: 8px; }`}</style>
        {quoteAnchor?.position === "top" && (
          <div
            style={{
              position: "sticky",
              top: 0,
              zIndex: 2,
              paddingBottom: 4,
              backgroundColor: "transparent",
            }}
          >
            <div style={{ maxWidth: 768, margin: "0 auto" }}>
              <TriggerQuote
                content={quoteAnchor.content}
                time={quoteAnchor.time}
                onClick={() => {
                  const target = containerRef.current?.querySelector(`[data-msg-uuid="${quoteAnchor.msgId}"]`);
                  target?.scrollIntoView({
                    behavior: "smooth",
                    block: "center",
                  });
                }}
              />
            </div>
          </div>
        )}
        {userNavSlot &&
          (userNav.count >= 2 || (userNav.count === 1 && hasMore)) &&
          createPortal(
            // A soft drawer pulled out of the composer's right edge: it meets
            // the composer's border, and only its outer corners are rounded.
            <div
              data-testid="chat-user-nav"
              style={{
                position: "absolute",
                left: "100%",
                top: "50%",
                transform: "translateY(-50%)",
                marginLeft: -1,
                display: "flex",
                flexDirection: "column",
                borderRadius: "0 10px 10px 0",
                border: `1px solid ${colors.border}`,
                borderLeft: "none",
                // Set apart from the composer it comes out of.
                background: colors.selectedBg,
                overflow: "hidden",
              }}
            >
              {/* Lit on hover only while it has somewhere to go; a hover
                  handler wouldn't see a button that's dimmed under the pointer. */}
              <style>{`.loop-user-nav-button:not(:disabled):hover { background: ${colors.hoverAlpha} !important; color: ${colors.textLight} !important; }`}</style>
              {(["prev", "next"] as const).map((dir) => {
                // Up can also reach the messages not loaded yet.
                const enabled = userNav[dir] || (dir === "prev" && hasMore && !prevPending);
                const label = dir === "prev" ? "Previous message I sent" : "Next message I sent";
                return (
                  <button
                    key={dir}
                    type="button"
                    data-testid={`chat-user-nav-${dir}`}
                    aria-label={label}
                    title={label}
                    disabled={!enabled}
                    onClick={() => goToUserMessage(dir)}
                    className="loop-user-nav-button"
                    style={{
                      display: "flex",
                      alignItems: "center",
                      justifyContent: "center",
                      width: 20,
                      height: 32,
                      padding: 0,
                      border: "none",
                      background: "transparent",
                      color: colors.textMuted,
                      opacity: enabled ? 1 : 0.35,
                      cursor: enabled ? "pointer" : "default",
                      transition: "background 120ms, color 120ms",
                    }}
                  >
                    <svg
                      aria-hidden
                      width="10"
                      height="10"
                      viewBox="0 0 12 12"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.5"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      style={{ display: "block" }}
                    >
                      <path d={dir === "prev" ? "M2.5 7.5L6 4L9.5 7.5" : "M2.5 4.5L6 8L9.5 4.5"} />
                    </svg>
                  </button>
                );
              })}
            </div>,
            userNavSlot,
          )}
        <div style={styles.messageColumn}>
          {hasMore && (
            <button onClick={loadMore} style={styles.loadMore}>
              {loading ? "Loading..." : "Load older messages"}
            </button>
          )}
          {renderedGroups.map((g, idx) => {
            if (g.kind === "message") {
              const msg = g.data.data;
              return (
                <MessageBubble
                  key={`m-${msg.msg_id}`}
                  message={msg}
                  showProcessing={isRunning && !msg.is_bot && msg.msg_id === effectiveProcessingMsgId}
                  showQueued={!msg.is_bot && queuedMsgIdSet.has(msg.msg_id)}
                  queuePosition={queuePositionByMsgId.get(msg.msg_id)}
                  adding={addingMsgIdSet.has(msg.msg_id)}
                  highlighted={msg.id === highlightedMsgId}
                  onQuote={onQuote}
                  turnEnd={turnEnds.has(msg.msg_id)}
                  onFork={onFork}
                />
              );
            }
            if (g.visible.length === 0) return null;
            if (g.visible.length === 1) {
              return <div key={`g-${g.items[0]!.id}`}>{renderTimelineItem(g.visible[0]!, resultsByToolUseID, skippedToolResultIDs)}</div>;
            }
            return (
              <ToolRunBlock
                key={`g-${g.items[0]!.id}`}
                items={g.visible}
                resultsByToolUseID={resultsByToolUseID}
                skippedToolResultIDs={skippedToolResultIDs}
                isActive={idx === renderedGroups.length - 1}
              />
            );
          })}
          {isRunning && agentActivity && <AgentActivityIndicator activity={agentActivity} />}
          {chatGateApproval && (
            <ApprovalCard
              data={chatGateApproval}
              channelId={channelId}
              onResolved={() => {
                chatState.clearGateApproval("chat");
                scrollToBottom();
              }}
            />
          )}
          {/* Ask/plan cards are sticky: rendered whenever the ask/plan is set,
              independent of isRunning. The card only clears on an explicit
              answer or the backend's agent.ask_resolved / agent.plan_resolved
              event — so a sibling run starting while the channel is parked can
              no longer hide the still-pending question. */}
          {askUserQuestions && channelId && (
            <AskUserQuestionCard
              questions={askUserQuestions.questions}
              channelId={channelId}
              mode={chatState.mode}
              onSent={() => {
                chatState.clearAskUser();
                scrollToBottom();
              }}
            />
          )}
          {exitPlanRequest && !askUserQuestions && channelId && (
            <ExitPlanCard
              plan={exitPlanRequest}
              channelId={channelId}
              setMode={chatState.setMode}
              onSent={() => {
                chatState.clearExitPlan();
                scrollToBottom();
              }}
            />
          )}
          {streamingContent && <StreamingBubble content={streamingContent} />}
          {completionInfo && !isRunning && <CompletionSummary info={completionInfo} />}
          <div ref={bottomRef} />
        </div>
        {(quoteAnchor?.position === "bottom" || scrolledUp) && (
          <div
            style={{
              position: "sticky",
              bottom: 0,
              zIndex: 2,
              paddingTop: quoteAnchor?.position === "bottom" ? 4 : 0,
            }}
          >
            {/* Floats above the banner, or above the bottom edge without one. */}
            {scrolledUp && (
              <button
                type="button"
                data-testid="chat-jump-latest"
                onClick={jumpToLatest}
                style={{
                  position: "absolute",
                  left: "50%",
                  transform: "translateX(-50%)",
                  bottom: "calc(100% + 8px)",
                  display: "inline-flex",
                  alignItems: "center",
                  justifyContent: "center",
                  gap: 6,
                  padding: "5px 12px",
                  borderRadius: 16,
                  border: `1px solid ${colors.border}`,
                  background: colors.surface,
                  color: colors.text,
                  boxShadow: `0 2px 6px ${colors.shadow}`,
                  cursor: "pointer",
                  fontSize: 12,
                  whiteSpace: "nowrap",
                }}
              >
                <svg
                  aria-hidden
                  width="12"
                  height="12"
                  viewBox="0 0 12 12"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.5"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  style={{ display: "block" }}
                >
                  <path d="M6 2V10M2.5 6.5L6 10L9.5 6.5" />
                </svg>
                <span style={{ lineHeight: 1 }}>Jump to latest</span>
              </button>
            )}
            {quoteAnchor?.position === "bottom" && (
              <div style={{ maxWidth: 768, margin: "0 auto" }}>
                <TriggerQuote
                  content={quoteAnchor.content}
                  time={quoteAnchor.time}
                  onClick={() => {
                    const target = containerRef.current?.querySelector(`[data-msg-uuid="${quoteAnchor.msgId}"]`);
                    target?.scrollIntoView({
                      behavior: "smooth",
                      block: "center",
                    });
                  }}
                />
              </div>
            )}
          </div>
        )}
      </div>
      {agentTasks && agentTasks.tasks.length > 0 && <TaskChecklist tasks={agentTasks.tasks} />}
      {/* Spaced off the deck only while a bar shows. */}
      <div className="loop-above-queue">{aboveQueue}</div>
      {/* The deck, top down: each card runs into the next, the queued tray into the composer. */}
      {deckTop?.(Number(queuedMessages.length > 0) + Number(!!holdingTask))}
      <TaskRunNotice task={holdingTask ?? null} depth={Number(queuedMessages.length > 0)} />
      <QueuedMessagesPopup messages={queuedMessages} channelId={channelId} holdingTask={holdingTask} isRunning={isRunning} onEdit={onEditQueued} editingMsgId={editingMsgId} />
    </ChannelContext.Provider>
  );
});

type TimelineGroup = { kind: "message"; data: Extract<TimelineItem, { kind: "message" }> } | { kind: "agent"; items: TimelineItem[] };

// groupTimelineItems renders user messages together with the bot replies and
// agent events their run produced (matched by trigger_msg_id). This survives
// out-of-order processing: when a priority-bumped message runs ahead of older
// queued ones, its events still group under it instead of attaching to a
// neighbouring user row by array position. Orphans (events whose trigger isn't
// in the current window, or pre-feature rows without trigger_msg_id) fall
// through to positional grouping so reload of an older page still renders.
//
// Queued user messages act as routing boundaries: when a still-running prior
// trigger keeps emitting events after the user has queued a new message, those
// later events stop routing back under the prior trigger and fall through to
// positional grouping. Without this, the prior trigger's growing event list
// would keep pushing the queued message visually further down even though its
// chain_position is fixed.
// orderTimelineItems lives in ./orderTimelineItems so it can be unit-tested
// without pulling in this component's React/DOM dependency tree.

function groupTimelineItems(items: TimelineItem[], queuedMsgIdSet: Set<string>): TimelineGroup[] {
  const presentUserMsgIds = new Set<string>();
  const userIdxByMsgId = new Map<string, number>();
  const queuedIndices: number[] = [];
  for (let i = 0; i < items.length; i++) {
    const it = items[i]!;
    if (it.kind === "message" && !it.data.is_bot) {
      presentUserMsgIds.add(it.data.msg_id);
      userIdxByMsgId.set(it.data.msg_id, i);
      if (queuedMsgIdSet.has(it.data.msg_id)) queuedIndices.push(i);
    }
  }
  const byTrigger = new Map<string, TimelineItem[]>();
  const isRouted = new Set<TimelineItem>();
  for (let i = 0; i < items.length; i++) {
    const it = items[i]!;
    const trig = it.trigger_msg_id;
    if (!trig || !presentUserMsgIds.has(trig)) continue;
    const triggerIdx = userIdxByMsgId.get(trig)!;
    let blocked = false;
    for (const qi of queuedIndices) {
      if (qi <= triggerIdx) continue;
      if (qi < i) {
        blocked = true;
      }
      break;
    }
    if (blocked) continue;
    const arr = byTrigger.get(trig) ?? [];
    arr.push(it);
    byTrigger.set(trig, arr);
    isRouted.add(it);
  }

  const out: TimelineGroup[] = [];
  let bucket: TimelineItem[] = [];
  const flushBucket = () => {
    if (bucket.length) {
      out.push({ kind: "agent", items: bucket });
      bucket = [];
    }
  };
  const emitTriggered = (userMsgId: string) => {
    const triggered = byTrigger.get(userMsgId);
    if (!triggered) return;
    let agentBucket: TimelineItem[] = [];
    const flushAgent = () => {
      if (agentBucket.length) {
        out.push({ kind: "agent", items: agentBucket });
        agentBucket = [];
      }
    };
    for (const t of triggered) {
      if (t.kind === "message") {
        flushAgent();
        out.push({ kind: "message", data: t });
      } else {
        agentBucket.push(t);
      }
    }
    flushAgent();
  };
  for (const it of items) {
    if (isRouted.has(it)) continue;
    if (it.kind === "message") {
      flushBucket();
      out.push({ kind: "message", data: it });
      if (!it.data.is_bot) emitTriggered(it.data.msg_id);
    } else {
      bucket.push(it);
    }
  }
  flushBucket();
  return out;
}
