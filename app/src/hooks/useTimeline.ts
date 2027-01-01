import { useCallback, useEffect, useRef, useState } from "react";
import { fetchTimeline } from "../api/loopApi";
import type { Message, TimelineCursor, TimelineItem } from "../types";
import { logErr } from "../utils/log";
import { latestTrigger } from "./latestTrigger";
import { TimelineCache } from "./timelineCache";

const PAGE_SIZE = 50;

type MessageItem = Extract<TimelineItem, { kind: "message" }>;

// The newest page each recently opened channel showed.
const lastPages = new TimelineCache(30, PAGE_SIZE);

interface UseTimelineResult {
  items: TimelineItem[];
  liveTail: TimelineItem[];
  loading: boolean;
  loadMore: () => void;
  hasMore: boolean;
  // Live SSE handlers — append to the live tail. triggerMsgId attributes the
  // item to the user message whose run produced it, so groupTimelineItems can
  // route bot replies and agent events under their trigger even when a queued
  // user message was appended in between (otherwise they'd attach to the wrong
  // user row by array position).
  appendLiveMessage: (msg: Message) => void;
  appendLiveThinking: (text: string, triggerMsgId?: string, containerId?: string) => void;
  appendLiveToolUse: (toolUseID: string | undefined, toolName: string, input: string, triggerMsgId?: string, containerId?: string) => void;
  appendLiveToolResult: (toolUseID: string | undefined, output: string, isError: boolean, triggerMsgId?: string, containerId?: string, images?: string[]) => void;
  appendLiveCompacting: (triggerMsgId?: string) => void;
  // Mutators for chat-row events that already affected DB state.
  markProcessed: (msgIds: string[]) => void;
  removeMessage: (msgId: string) => void;
  // Marks a message added to the running turn processed and moves it to the
  // end of the live tail: the agent read it there, after its current step.
  takeMessage: (msgId: string) => void;
  updateMessageContent: (msgId: string, content: string) => void;
  // Shows Claude Code's quick reply to a message added to the running turn.
  setQuickReply: (msgId: string, text: string, at: string) => void;
  // Refetch the head of the timeline + drop the live tail (called on run completion).
  refetchHead: () => void;
}

/**
 * useTimeline mirrors useMessages but returns interleaved chat messages and
 * agent events fetched from /api/channels/{id}/timeline. Live SSE events are
 * accumulated in a separate liveTail buffer; on run completion the caller
 * refetches the head so backfilled items replace the buffered ones.
 *
 * A channel opened again shows the newest page it last showed, kept in
 * cache, until its first page loads.
 */
export function useTimeline(channelId: string | null, cache: TimelineCache = lastPages): UseTimelineResult {
  const [items, setItems] = useState<TimelineItem[]>([]);
  const [liveTail, setLiveTail] = useState<TimelineItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const cursorRef = useRef<TimelineCursor | null>(null);
  const loadingRef = useRef(false);
  const itemsRef = useRef<TimelineItem[]>([]);
  itemsRef.current = items;
  // The channel items belong to; channelId changes a render before items do.
  const itemsChannelRef = useRef<string | null>(null);
  // Per-hook-instance counter producing strictly-decreasing synthetic ids for
  // live-tail items. Negative so they never collide with backend row ids.
  const liveCounterRef = useRef(0);
  const nextLiveId = useCallback((): number => {
    liveCounterRef.current -= 1;
    return liveCounterRef.current;
  }, []);

  // Reset and fetch first page when the channel changes. The cached page
  // shows meanwhile; older pages load once the first one is in.
  useEffect(() => {
    itemsChannelRef.current = channelId;
    setItems((channelId && cache.get(channelId)) || []);
    setLiveTail([]);
    setHasMore(false);
    cursorRef.current = null;
    loadingRef.current = false;

    if (!channelId) return;

    let cancelled = false;
    setLoading(true);
    loadingRef.current = true;

    fetchTimeline(channelId, { limit: PAGE_SIZE })
      .then((resp) => {
        if (cancelled) return;
        // /timeline returns DESC by chain_position; flip to ASC for top→bottom render.
        setItems([...resp.items].reverse());
        setHasMore(resp.next_cursor !== null);
        cursorRef.current = resp.next_cursor;
      })
      .catch(() => {
        /* falls back to empty list; live SSE may still populate */
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
          loadingRef.current = false;
        }
      });

    return () => {
      cancelled = true;
    };
  }, [channelId, cache]);

  useEffect(() => {
    if (itemsChannelRef.current) cache.set(itemsChannelRef.current, items);
  }, [items, cache]);

  const loadMore = useCallback(() => {
    if (!channelId || loadingRef.current || !hasMore || !cursorRef.current) return;
    setLoading(true);
    loadingRef.current = true;
    fetchTimeline(channelId, {
      limit: PAGE_SIZE,
      cursorPosition: cursorRef.current.position,
      cursorId: cursorRef.current.id,
    })
      .then((resp) => {
        // A head refetch can land while this page is in flight, so skip rows
        // the list already has (by row id) rather than show them twice.
        const older = [...resp.items].reverse();
        setItems((prev) => {
          const have = new Set(prev.map((it) => it.id));
          return [...older.filter((it) => !have.has(it.id)), ...prev];
        });
        setHasMore(resp.next_cursor !== null);
        cursorRef.current = resp.next_cursor;
      })
      .catch(logErr("loading older timeline items"))
      .finally(() => {
        setLoading(false);
        loadingRef.current = false;
      });
  }, [channelId, hasMore]);

  const appendLiveMessage = useCallback(
    (msg: Message) => {
      setLiveTail((prev) => {
        // Dedup by msg_id — message.created can fire twice across reconnect/resume.
        if (prev.some((it) => it.kind === "message" && it.data.msg_id === msg.msg_id)) return prev;
        return [...prev, { kind: "message", position: 0, id: nextLiveId(), data: msg, trigger_msg_id: msg.trigger_msg_id, container_id: msg.container_id }];
      });
    },
    [nextLiveId],
  );

  const appendLiveThinking = useCallback(
    (text: string, triggerMsgId?: string, containerId?: string) => {
      setLiveTail((prev) => [...prev, { kind: "thinking", position: 0, id: nextLiveId(), text, truncated: false, trigger_msg_id: triggerMsgId, container_id: containerId }]);
    },
    [nextLiveId],
  );

  const appendLiveToolUse = useCallback(
    (toolUseID: string | undefined, toolName: string, input: string, triggerMsgId?: string, containerId?: string) => {
      setLiveTail((prev) => [
        ...prev,
        {
          kind: "tool_use",
          position: 0,
          id: nextLiveId(),
          tool_use_id: toolUseID ?? "",
          tool_name: toolName,
          tool_input: input,
          trigger_msg_id: triggerMsgId,
          container_id: containerId,
        },
      ]);
    },
    [nextLiveId],
  );

  const appendLiveToolResult = useCallback(
    (toolUseID: string | undefined, output: string, isError: boolean, triggerMsgId?: string, containerId?: string, images?: string[]) => {
      setLiveTail((prev) => [
        ...prev,
        {
          kind: "tool_result",
          position: 0,
          id: nextLiveId(),
          tool_use_id: toolUseID ?? "",
          text: output,
          is_error: isError,
          images,
          trigger_msg_id: triggerMsgId,
          container_id: containerId,
        },
      ]);
    },
    [nextLiveId],
  );

  const appendLiveCompacting = useCallback(
    (triggerMsgId?: string) => {
      setLiveTail((prev) => {
        // Coalesce repeated compacting events: if the last item is already a
        // compacting marker, skip — the runner can emit the status multiple times
        // during a single /compact pass.
        const last = prev[prev.length - 1];
        if (last && last.kind === "compacting") return prev;
        return [...prev, { kind: "compacting", position: 0, id: nextLiveId(), trigger_msg_id: triggerMsgId }];
      });
    },
    [nextLiveId],
  );

  const markProcessed = useCallback((msgIds: string[]) => {
    if (msgIds.length === 0) return;
    const idSet = new Set(msgIds);
    const apply = (list: TimelineItem[]): TimelineItem[] => {
      let changed = false;
      const next = list.map((it) => {
        if (it.kind !== "message") return it;
        if (!idSet.has(it.data.msg_id) || it.data.is_processed) return it;
        changed = true;
        return { ...it, data: { ...it.data, is_processed: true } };
      });
      return changed ? next : list;
    };
    setItems(apply);
    setLiveTail(apply);
  }, []);

  const removeMessage = useCallback((msgId: string) => {
    const filter = (list: TimelineItem[]): TimelineItem[] => {
      const next = list.filter((it) => !(it.kind === "message" && it.data.msg_id === msgId));
      return next.length === list.length ? list : next;
    };
    setItems(filter);
    setLiveTail(filter);
  }, []);

  const takeMessage = useCallback(
    (msgId: string) => {
      const isIt = (it: TimelineItem): it is MessageItem => it.kind === "message" && it.data.msg_id === msgId;
      const found = itemsRef.current.find(isIt);
      setItems((prev) => (prev.some(isIt) ? prev.filter((it) => !isIt(it)) : prev));
      setLiveTail((prev) => {
        const item = prev.find(isIt) ?? found;
        if (!item) return prev;
        // It joins the turn that read it, the turn of the latest linked row,
        // as the backend links it, so it renders inside that turn.
        const rest = prev.filter((it) => !isIt(it));
        const trigger = latestTrigger([...itemsRef.current.filter((it) => !isIt(it)), ...rest]) ?? item.trigger_msg_id;
        const moved: TimelineItem = { ...item, position: 0, id: nextLiveId(), trigger_msg_id: trigger, data: { ...item.data, is_processed: true, trigger_msg_id: trigger } };
        return [...rest, moved];
      });
    },
    [nextLiveId],
  );

  // patchMessage sets fields on the message msgId, wherever it is.
  const patchMessage = useCallback((msgId: string, patch: Partial<Message>) => {
    const apply = (list: TimelineItem[]): TimelineItem[] => {
      let changed = false;
      const next = list.map((it) => {
        if (it.kind !== "message" || it.data.msg_id !== msgId) return it;
        if (Object.entries(patch).every(([k, v]) => it.data[k as keyof Message] === v)) return it;
        changed = true;
        return { ...it, data: { ...it.data, ...patch } };
      });
      return changed ? next : list;
    };
    setItems(apply);
    setLiveTail(apply);
  }, []);

  // An edit drops the quick reply, which answered the old text.
  const updateMessageContent = useCallback((msgId: string, content: string) => patchMessage(msgId, { content, quick_reply: undefined, quick_reply_at: undefined }), [patchMessage]);

  // setQuickReply shows Claude Code's quick reply, arrived at at, under the
  // message msgId.
  const setQuickReply = useCallback((msgId: string, text: string, at: string) => patchMessage(msgId, { quick_reply: text, quick_reply_at: at }), [patchMessage]);

  const refetchHead = useCallback(() => {
    if (!channelId) return;
    // A long run can backfill hundreds of event rows past the first PAGE_SIZE.
    // Walk backwards until the oldest fresh page reaches the previous head,
    // capped so we never wedge the UI on a 1000-event run.
    const GAP_PAGE_BUDGET = 5;

    let bridgeCp = -1;
    let bridgeId = -1;
    for (const it of itemsRef.current) {
      if (it.position > bridgeCp || (it.position === bridgeCp && it.id > bridgeId)) {
        bridgeCp = it.position;
        bridgeId = it.id;
      }
    }

    const run = async () => {
      const collected: TimelineItem[] = [];
      let cursor: TimelineCursor | null = null;
      let nextCursor: TimelineCursor | null = null;
      for (let page = 0; page < GAP_PAGE_BUDGET; page += 1) {
        const resp = await fetchTimeline(channelId, {
          limit: PAGE_SIZE,
          ...(cursor ? { cursorPosition: cursor.position, cursorId: cursor.id } : {}),
        });
        nextCursor = resp.next_cursor;
        if (resp.items.length === 0) break;
        // /timeline returns DESC by chain_position.
        collected.push(...resp.items);
        const oldest = resp.items[resp.items.length - 1]!;
        const reached = oldest.position < bridgeCp || (oldest.position === bridgeCp && oldest.id <= bridgeId);
        if (reached || resp.next_cursor === null) break;
        cursor = resp.next_cursor;
      }

      // Preserve liveTail message entries that the fresh fetch didn't bridge —
      // typically queued (unprocessed) user messages sent during/after the run.
      // Drop non-message kinds (thinking/tool_use/tool_result/compacting) since
      // they get backfilled into items by the same fetch.
      const bridgedMsgIds = new Set<string>();
      for (const it of collected) {
        if (it.kind === "message") bridgedMsgIds.add(it.data.msg_id);
      }
      const pruneLive = (prev: TimelineItem[]): TimelineItem[] => prev.filter((it) => it.kind === "message" && !bridgedMsgIds.has(it.data.msg_id));

      if (collected.length === 0) {
        setLiveTail(pruneLive);
        return;
      }

      const fresh = collected.slice().reverse();
      const oldestFreshPos = fresh[0]!.position;
      const oldestFreshId = fresh[0]!.id;
      const olderThanFresh = (it: TimelineItem) => it.position < oldestFreshPos || (it.position === oldestFreshPos && it.id < oldestFreshId);
      setItems((prev) => [...prev.filter(olderThanFresh), ...fresh]);
      // The fresh pages' cursor points just below them. When older pages
      // are already loaded under them, the cursor for paging further back
      // is still the one those pages left; moving it would load them again.
      if (!itemsRef.current.some(olderThanFresh)) {
        setHasMore(nextCursor !== null);
        cursorRef.current = nextCursor;
      }
      setLiveTail(pruneLive);
    };

    run().catch(logErr("loading timeline"));
  }, [channelId]);

  return {
    items,
    liveTail,
    loading,
    loadMore,
    hasMore,
    appendLiveMessage,
    appendLiveThinking,
    appendLiveToolUse,
    appendLiveToolResult,
    appendLiveCompacting,
    markProcessed,
    removeMessage,
    takeMessage,
    updateMessageContent,
    setQuickReply,
    refetchHead,
  };
}
