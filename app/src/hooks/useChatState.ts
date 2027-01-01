import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { fetchQueuedMessages } from "../api/channels";
import type {
  AgentActivityData,
  AgentStatusData,
  AgentTasksData,
  AgentThinkingData,
  AskUserQuestionData,
  BackgroundTask,
  ExitPlanModeData,
  GateApprovalRequestedData,
  GateApprovalResolvedData,
  Message,
  MessageCreatedData,
  MessageQuickReplyData,
  MessageStreamingData,
  MessagesProcessedData,
  MessageTakenData,
  MessageUpdatedData,
  TimelineItem,
  ToolResultData,
  ToolUseData,
  WSEvent,
} from "../types";
import { revalidateMissing } from "../utils/fileLinks";
import { latestGuard } from "./latestGuard";
import type { ActiveChatState, ChatEventListener } from "./useChatStateStore";
import { useTimeline } from "./useTimeline";

export interface ChatState {
  items: TimelineItem[];
  liveTail: TimelineItem[];
  /** All messages from the timeline (kind=="message" only) — kept for callers
   * that still iterate by message identity (queued popup, processing label). */
  messages: Message[];
  loading: boolean;
  loadMore: () => void;
  hasMore: boolean;
  streamingContent: string | null;
  isRunning: boolean;
  toolActivity: { tool_name: string; input: string } | null;
  agentActivity: AgentActivityData | null;
  /** The background tasks the run waits on; null when none are running. */
  backgroundTasks: BackgroundTask[] | null;
  /** The scheduled task the running run is of; null for any other run. */
  runTaskId: number | null;
  askUserQuestions: AskUserQuestionData | null;
  exitPlanRequest: ExitPlanModeData | null;
  agentTasks: AgentTasksData | null;
  clearAskUser: () => void;
  clearExitPlan: () => void;
  mode: "agent" | "plan";
  setMode: (mode: "agent" | "plan") => void;
  completionInfo: { duration_ms?: number; num_turns?: number; stop_reason?: string; model?: string } | null;
  triggerContent: string | null;
  /**
   * Pending gate approval requests keyed by source. "chat" is the container
   * entrypoint chat agent; "terminal:<leafId>" is a specific terminal pane.
   * Each UI surface reads its own entry — both can be present at once.
   */
  gateApprovals: Record<string, GateApprovalRequestedData>;
  clearGateApproval: (source: string) => void;
  /** msg_id of the message the agent is currently processing — driven by agent.status backend event. */
  processingMsgId: string | null;
  /**
   * Canonical queue of unprocessed user messages for the current channel,
   * ordered by (priority DESC, id ASC). Sourced from
   * GET /api/channels/{id}/queued so the UI doesn't lose track when older
   * pages of chat history aren't loaded. Includes the message currently being
   * processed — render code uses [[processingMsgId]] to distinguish it.
   */
  queuedMessages: Message[];
  /** Refetches the newest page of the timeline, such as after a rewind adds its marker. */
  refetchHead: () => void;
}

interface UseChatStateOptions {
  /**
   * The task whose run holds the channel, from channel.agent_task_id: seeds
   * runTaskId as initialRunningBot seeds isRunning, for a run whose
   * agent.status "running" this view didn't see.
   */
  initialRunTaskId?: number;
  /** Restored state from the app-level store — used to initialize instead of defaults. */
  initialState?: ActiveChatState;
  /** Called on unmount with the latest state snapshot so the store can persist it. */
  onUnmount?: (state: ActiveChatState) => void;
  /**
   * Register to receive chat events from the app-level store's WebSocket.
   * When provided, useChatState does NOT open its own WebSocket connection —
   * events flow through the single store WS instead.
   */
  subscribeChatEvents?: (listener: ChatEventListener) => () => void;
  /**
   * Tell the app-level store to drop the sidebar's ask-pill for this channel.
   * Wired into clearAskUser so the pill clears in lockstep with the card
   * disappearing (the backend doesn't emit an ask.resolved event).
   */
  clearAskUserPill?: (channelId: string) => void;
  clearPlanPill?: (channelId: string) => void;
}

/**
 * Manages chat state (messages, streaming, running status) and event stream.
 * Intended to be hoisted above layout switches so the WebSocket connection
 * and state persist when the user switches tabs.
 *
 * When `subscribeChatEvents` is provided (the normal case when used with the
 * app-level store), events arrive via the store's single WebSocket. Otherwise,
 * no events are received (the hook relies on initialState for restoration).
 */
export function useChatState(channelId: string | null, initialRunningBot?: boolean, options?: UseChatStateOptions): ChatState {
  const { initialState, onUnmount, subscribeChatEvents, clearAskUserPill, clearPlanPill, initialRunTaskId } = options ?? {};

  const {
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
  } = useTimeline(channelId);
  const [streamingContent, setStreamingContent] = useState<string | null>(initialState?.streamingContent ?? null);
  const [isRunning, setIsRunning] = useState(initialState?.isRunning ?? initialRunningBot ?? false);
  const [runId, setRunId] = useState<string | null>(initialState?.runId ?? null);
  const [runTaskId, setRunTaskId] = useState<number | null>(initialState?.runTaskId ?? initialRunTaskId ?? null);
  const [toolActivity, setToolActivity] = useState<{ tool_name: string; input: string } | null>(initialState?.toolActivity ?? null);
  const [agentActivity, setAgentActivity] = useState<AgentActivityData | null>(initialState?.agentActivity ?? null);
  const [backgroundTasks, setBackgroundTasks] = useState<BackgroundTask[] | null>(initialState?.backgroundTasks ?? null);
  const [askUserQuestions, setAskUserQuestions] = useState<AskUserQuestionData | null>(initialState?.askUserQuestions ?? null);
  const [exitPlanRequest, setExitPlanRequest] = useState<ExitPlanModeData | null>(initialState?.exitPlanRequest ?? null);
  const [agentTasks, setAgentTasks] = useState<AgentTasksData | null>(initialState?.agentTasks ?? null);
  const [mode, setMode] = useState<"agent" | "plan">(initialState?.mode ?? "agent");
  const [completionInfo, setCompletionInfo] = useState<{ duration_ms?: number; num_turns?: number; stop_reason?: string; model?: string } | null>(initialState?.completionInfo ?? null);
  const [triggerContent, setTriggerContent] = useState<string | null>(initialState?.triggerContent ?? null);
  const [gateApprovals, setGateApprovals] = useState<Record<string, GateApprovalRequestedData>>(initialState?.gateApprovals ?? {});
  const [processingMsgId, setProcessingMsgId] = useState<string | null>(initialState?.processingMsgId ?? null);
  const [queuedMessages, setQueuedMessages] = useState<Message[]>([]);

  // Track the last channelId we fetched for, so an in-flight refresh that
  // resolves after a channel switch doesn't write stale rows into the new
  // channel's state.
  const queueChannelRef = useRef<string | null>(channelId);
  const [startQueueFetch] = useState(latestGuard);
  const refreshQueue = useCallback(() => {
    if (!channelId) {
      setQueuedMessages([]);
      return;
    }
    const target = channelId;
    const isLatest = startQueueFetch();
    fetchQueuedMessages(target)
      .then((msgs) => {
        if (queueChannelRef.current === target && isLatest()) {
          setQueuedMessages(msgs);
        }
      })
      .catch((err) => {
        console.warn("[chat] fetchQueuedMessages failed:", err);
      });
  }, [channelId, startQueueFetch]);

  // Fetch the queue whenever the selected channel changes.
  useEffect(() => {
    queueChannelRef.current = channelId;
    refreshQueue();
  }, [channelId, refreshQueue]);

  // Refs tracking latest values for the onUnmount snapshot.
  const streamingRef = useRef(streamingContent);
  streamingRef.current = streamingContent;
  const isRunningRef = useRef(isRunning);
  isRunningRef.current = isRunning;
  const runIdRef = useRef(runId);
  runIdRef.current = runId;
  const runTaskIdRef = useRef(runTaskId);
  runTaskIdRef.current = runTaskId;

  // `initialRunningBot` (channel.agent_running) seeds isRunning at mount via
  // useState, but it can flip to true AFTER mount — the channels list polls on an
  // interval and refetches on channel.created, so a run that started while this
  // view wasn't subscribed (e.g. a worktree thread whose run was triggered on
  // creation, opened a moment later) surfaces only on a later refresh. Reflect
  // that true-transition so the Stop button self-heals. Never force false here:
  // the live agent.status "done" event clears isRunning, and a lagging channels
  // poll must not hide an active run.
  useEffect(() => {
    if (initialRunningBot && !isRunningRef.current) {
      isRunningRef.current = true;
      setIsRunning(true);
    }
  }, [initialRunningBot]);
  // Likewise for the task that run is for. Only fills in an unknown task: a
  // live agent.status says better.
  useEffect(() => {
    if (initialRunTaskId && isRunningRef.current && runTaskIdRef.current == null) {
      runTaskIdRef.current = initialRunTaskId;
      setRunTaskId(initialRunTaskId);
    }
  }, [initialRunTaskId]);
  const toolRef = useRef(toolActivity);
  toolRef.current = toolActivity;
  const agentRef = useRef(agentActivity);
  agentRef.current = agentActivity;
  const backgroundTasksRef = useRef(backgroundTasks);
  backgroundTasksRef.current = backgroundTasks;
  const askRef = useRef(askUserQuestions);
  askRef.current = askUserQuestions;
  const exitRef = useRef(exitPlanRequest);
  exitRef.current = exitPlanRequest;
  const agentTasksRef = useRef(agentTasks);
  agentTasksRef.current = agentTasks;
  const modeRef = useRef(mode);
  modeRef.current = mode;
  const completionRef = useRef(completionInfo);
  completionRef.current = completionInfo;
  const triggerRef = useRef(triggerContent);
  triggerRef.current = triggerContent;
  const gateApprovalsRef = useRef(gateApprovals);
  gateApprovalsRef.current = gateApprovals;
  const processingMsgIdRef = useRef(processingMsgId);
  processingMsgIdRef.current = processingMsgId;

  const onUnmountRef = useRef(onUnmount);
  onUnmountRef.current = onUnmount;

  // Call onUnmount on cleanup with the latest state snapshot.
  useEffect(() => {
    return () => {
      const snapshot = {
        streamingContent: streamingRef.current,
        isRunning: isRunningRef.current,
        runId: runIdRef.current,
        runTaskId: runTaskIdRef.current,
        toolActivity: toolRef.current,
        agentActivity: agentRef.current,
        backgroundTasks: backgroundTasksRef.current,
        askUserQuestions: askRef.current,
        exitPlanRequest: exitRef.current,
        agentTasks: agentTasksRef.current,
        mode: modeRef.current,
        completionInfo: completionRef.current,
        triggerContent: triggerRef.current,
        gateApprovals: gateApprovalsRef.current,
        processingMsgId: processingMsgIdRef.current,
      };
      onUnmountRef.current?.(snapshot);
    };
  }, [channelId]);

  const handleEvent = useCallback(
    (event: WSEvent) => {
      if (event.type === "message.streaming") {
        const data = event.data as MessageStreamingData;
        setStreamingContent(data.content);
        return;
      }
      if (event.type === "message.created") {
        const data = event.data as MessageCreatedData;
        if (data.is_bot) {
          setStreamingContent(null);
        }
        appendLiveMessage({
          id: data.id ?? 0,
          channel_id: event.channel_id,
          msg_id: data.msg_id,
          author_id: data.author_id,
          author_name: data.author_name,
          content: data.content,
          is_bot: data.is_bot,
          is_processed: data.is_processed,
          priority: data.priority,
          tags: data.tags,
          trigger_msg_id: data.trigger_msg_id,
          forkable: data.forkable,
          not_before: data.not_before,
          container_id: data.container_id,
          created_at: new Date(event.timestamp).toISOString(),
        });
        // A new user message may have just been queued (incl. priority-bumped
        // interrupts) — refresh the canonical queue from the backend.
        if (!data.is_bot) refreshQueue();
        return;
      }
      if (event.type === "messages.processed") {
        const data = event.data as MessagesProcessedData;
        markProcessed(data.msg_ids);
        // Second, content-coupled end-of-turn signal alongside agent.status
        // "done", which can be missed (observed live: reply rendered, its
        // container stopped, stop button stuck forever — worktree threads
        // route status events through thread-id remapping with more ways
        // to lose the clear). messages.processed is broadcast exactly once
        // per user turn after delivery — never for mid-turn streamed bot
        // bubbles — so clearing here cannot hide a live run. A queued next
        // turn re-lights via its own agent.status "running".
        isRunningRef.current = false;
        setIsRunning(false);
        setRunId(null);
        setRunTaskId(null);
        setBackgroundTasks(null);
        if (processingMsgIdRef.current && data.msg_ids.includes(processingMsgIdRef.current)) {
          setProcessingMsgId(null);
        }
        // Drop the processed rows now: until the refresh lands, the run's
        // own row, no longer filtered out as processing, would show queued.
        setQueuedMessages((q) => q.filter((m) => !data.msg_ids.includes(m.msg_id)));
        refreshQueue();
        return;
      }
      if (event.type === "message.taken") {
        // The agent took in a message added to its running turn. Unlike
        // messages.processed this isn't the end of a turn: the run goes on.
        const data = event.data as MessageTakenData;
        takeMessage(data.msg_id);
        refreshQueue();
        return;
      }
      if (event.type === "message.quick_reply") {
        const data = event.data as MessageQuickReplyData;
        setQuickReply(data.msg_id, data.text, data.at);
        return;
      }
      if (event.type === "messages.requeued") {
        refreshQueue();
        return;
      }
      if (event.type === "message.deleted") {
        const data = event.data as { msg_id: string };
        removeMessage(data.msg_id);
        refreshQueue();
        return;
      }
      if (event.type === "message.updated") {
        const data = event.data as MessageUpdatedData;
        updateMessageContent(data.msg_id, data.content);
        refreshQueue();
        return;
      }
      if (event.type === "tool.use") {
        const data = event.data as ToolUseData;
        setToolActivity({ tool_name: data.tool_name, input: data.input });
        appendLiveToolUse(data.tool_use_id, data.tool_name, data.input, processingMsgIdRef.current ?? undefined, data.container_id);
        if (data.tool_name === "EnterPlanMode") setMode("plan");
        if (data.tool_name === "ExitPlanMode") setMode("agent");
        return;
      }
      if (event.type === "agent.thinking") {
        const data = event.data as AgentThinkingData;
        appendLiveThinking(data.text, processingMsgIdRef.current ?? undefined, data.container_id);
        return;
      }
      if (event.type === "tool.result") {
        const data = event.data as ToolResultData;
        appendLiveToolResult(data.tool_use_id, data.output, data.is_error ?? false, processingMsgIdRef.current ?? undefined, data.container_id, data.images);
        // The tool may have made files its own call, or earlier ones, name.
        revalidateMissing(event.channel_id);
        return;
      }
      if (event.type === "agent.activity") {
        const data = event.data as AgentActivityData;
        if (data.activity === "compacting") {
          // Persist as a timeline item so it survives subsequent activity
          // events overwriting the rolling indicator slot, and so the run
          // summary can count it.
          appendLiveCompacting(processingMsgIdRef.current ?? undefined);
        }
        // Background tasks get their own slot, which other activity doesn't
        // replace: they stay in view until they finish or the run ends.
        if (data.activity === "background_tasks") setBackgroundTasks(data.tasks?.length ? data.tasks : null);
        else setAgentActivity(data);
        return;
      }
      if (event.type === "agent.ask_user") {
        const data = event.data as AskUserQuestionData;
        setAskUserQuestions(data);
        // The agent has parked waiting for an answer — its run is over. Clear
        // isRunning directly rather than relying on a separate agent.status
        // "completed" event (which can be missed on a WS reconnect, leaving a
        // phantom stop button and hiding the card behind the !isRunning guard).
        isRunningRef.current = false;
        setIsRunning(false);
        setRunId(null);
        setRunTaskId(null);
        return;
      }
      if (event.type === "agent.exit_plan") {
        const data = event.data as ExitPlanModeData;
        setExitPlanRequest(data);
        // Parked on a plan card — same as ask_user: the run has stopped, so
        // clear isRunning so the approval card renders and the input isn't
        // stuck interrupting a non-existent run.
        isRunningRef.current = false;
        setIsRunning(false);
        setRunId(null);
        setRunTaskId(null);
        return;
      }
      if (event.type === "agent.ask_resolved") {
        // The backend cleared the ask park (answered, cancelled, or resolved
        // from another surface). This is the only signal that drops the card,
        // so the composer can never hide a question that still blocks the run.
        setAskUserQuestions(null);
        return;
      }
      if (event.type === "agent.plan_resolved") {
        setExitPlanRequest(null);
        return;
      }
      if (event.type === "agent.tasks") {
        const data = event.data as AgentTasksData;
        setAgentTasks(data);
        return;
      }
      if (event.type === "gate.approval_requested") {
        const data = event.data as GateApprovalRequestedData;
        // Trust the backend's attribution. Older proxies / non-Linux hosts may
        // omit source; treat that as the chat agent so something renders.
        const source = data.source && data.source !== "" ? data.source : "chat";
        setGateApprovals((prev) => ({ ...prev, [source]: data }));
        return;
      }
      if (event.type === "gate.approval_resolved") {
        const data = event.data as GateApprovalResolvedData;
        setGateApprovals((prev) => {
          const next: Record<string, GateApprovalRequestedData> = {};
          let removed = false;
          for (const [k, v] of Object.entries(prev)) {
            if (v.req_id === data.req_id) {
              removed = true;
              continue;
            }
            next[k] = v;
          }
          return removed ? next : prev;
        });
        return;
      }
      if (event.type === "agent.status") {
        const data = event.data as AgentStatusData;
        if (data.status === "running") {
          // Sync the ref alongside the setter so a follow-up event in the same
          // tick (e.g. gate.approval_requested) can read the latest isRunning
          // before React commits the new state.
          isRunningRef.current = true;
          setIsRunning(true);
          setRunId(data.run_id ?? null);
          setRunTaskId(data.task_id ?? null);
          setCompletionInfo(null);
          // NOTE: askUserQuestions / exitPlanRequest are intentionally NOT
          // cleared here — mirroring the store's applyEvent. A run starting is
          // not proof the ask/plan was resolved: the backend emits
          // agent.ask_resolved / agent.plan_resolved the moment it clears the
          // park, and that is the only signal that drops the card. Clearing on
          // "running" wrongly hid a still-pending card when a sibling/scheduled
          // run started while the channel was parked, and — after a restart —
          // wiped the freshly rehydrated card so a plan-parked channel could
          // never be approved.
          // Treat an empty string the same as missing — a continuation/queue-
          // drain agent.status running can ship trigger_content="" which, left
          // as-is, masks the per-message fallback in the trigger-quote banner
          // and renders an empty card.
          setTriggerContent(data.trigger_content ? data.trigger_content : null);
          // Sync the ref alongside the setter so a follow-up agent event in the
          // same tick (tool.use / agent.thinking / tool.result) reads the new
          // trigger and live items get attributed to the correct user message.
          processingMsgIdRef.current = data.msg_id ?? null;
          setProcessingMsgId(data.msg_id ?? null);
          refreshQueue();
        } else {
          // Only clear isRunning if the finishing run_id matches the one we're
          // tracking, or if either side has no run_id (backwards compat).
          const matchesRun = !runIdRef.current || !data.run_id || runIdRef.current === data.run_id;
          if (matchesRun) {
            isRunningRef.current = false;
            setIsRunning(false);
            setRunId(null);
            setRunTaskId(null);
            setToolActivity(null);
            setAgentActivity(null);
            setBackgroundTasks(null);
            setTriggerContent(null);
            // Clear agent tasks when the agent turn ends.
            setAgentTasks(null);
            // Drop any stale CHAT-sourced gate approval — the backend's
            // pending entry for the chat run is gone, so a click would 404.
            // Terminal-pane gates have independent lifecycles and stay.
            setGateApprovals((prev) => {
              if (!prev["chat"]) return prev;
              const { ["chat"]: _removed, ...rest } = prev;
              return rest;
            });
            processingMsgIdRef.current = null;
            setProcessingMsgId(null);
            // Refetch the head — JSONL ingest now has chain_position values for
            // the run's rows, so the persisted timeline supersedes the live tail.
            refetchHead();
          }
          // Don't clear askUserQuestions/exitPlanRequest on stop — they persist
          // until the user submits answers or approves the plan.
          if (data.status === "completed" && (data.duration_ms || data.stop_reason)) {
            setCompletionInfo({
              duration_ms: data.duration_ms,
              num_turns: data.num_turns,
              stop_reason: data.stop_reason,
              model: data.model,
            });
          }
        }
        return;
      }
    },
    [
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
      refreshQueue,
    ],
  );

  // Subscribe to chat events from the app-level store (single WS).
  const handleEventRef = useRef(handleEvent);
  handleEventRef.current = handleEvent;

  useEffect(() => {
    if (!subscribeChatEvents) return;
    const listener: ChatEventListener = (event) => handleEventRef.current(event);
    return subscribeChatEvents(listener);
  }, [subscribeChatEvents]);

  // Derive the flat Message[] view used by the queued-popup and processing-label
  // logic. Includes both the persisted timeline messages and any live-tail ones.
  // Memoized so streaming tokens don't hand ChatMessages a new array and re-run
  // its scroll and visibility effects.
  const messages = useMemo(() => {
    const out: Message[] = [];
    for (const it of items) if (it.kind === "message") out.push(it.data);
    for (const it of liveTail) if (it.kind === "message") out.push(it.data);
    return out;
  }, [items, liveTail]);

  return {
    items,
    liveTail,
    messages,
    loading,
    loadMore,
    hasMore,
    streamingContent,
    isRunning,
    toolActivity,
    agentActivity,
    backgroundTasks,
    runTaskId,
    askUserQuestions,
    exitPlanRequest,
    agentTasks,
    clearAskUser: useCallback(() => {
      setAskUserQuestions(null);
      if (channelId) clearAskUserPill?.(channelId);
    }, [channelId, clearAskUserPill]),
    clearExitPlan: useCallback(() => {
      setExitPlanRequest(null);
      if (channelId) clearPlanPill?.(channelId);
    }, [channelId, clearPlanPill]),
    mode,
    setMode,
    completionInfo,
    triggerContent,
    gateApprovals,
    clearGateApproval: useCallback((source: string) => {
      setGateApprovals((prev) => {
        if (!prev[source]) return prev;
        const next = { ...prev };
        delete next[source];
        return next;
      });
    }, []),
    processingMsgId,
    queuedMessages,
    refetchHead,
  };
}
