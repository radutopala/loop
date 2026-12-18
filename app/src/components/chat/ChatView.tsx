import { useCallback, useEffect, useRef, useState } from "react";
import { forkAtMessage, rewindAtMessage } from "../../api/channels";
import type { RootEntry } from "../../api/files";
import type { ChatState } from "../../hooks/useChatState";
import type { ChatEventListener } from "../../hooks/useChatStateStore";
import { useQueuedEdit } from "../../hooks/useQueuedEdit";
import { useTheme } from "../../ThemeContext";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import type { Message } from "../../types";
import { LoopInfinityIcon } from "../LoopInfinityIcon";
import { useConfirm } from "../shared/ConfirmDialog";
import { LoopLogo } from "../shared/LoopLogo";
import { BackgroundTasksBar } from "./BackgroundTasksBar";
import { ChatFindBar } from "./ChatFindBar";
import { ChatInput } from "./ChatInput";
import type { ChatMessagesHandle } from "./ChatMessages";
import { ChatMessages } from "./ChatMessages";
import { draftText } from "./chatDrafts";
import { LiveBar, useLiveStatus, useWarmLive } from "./LiveBar";
import { footerLabel, liveIcon, liveIconTitle, shownBackground } from "./liveSession";
import { MonitorsBar } from "./MonitorsBar";
import { usePromptSuggestion } from "./promptSuggestion";
import type { HoldingTask } from "./QueuedMessagesPopup";
import { TaskRunNotice } from "./TaskRunNotice";

function buildStyles(colors: ColorPalette): Record<string, React.CSSProperties> {
  return {
    container: {
      display: "flex",
      flexDirection: "column",
      flex: 1,
      overflow: "hidden",
    },
    welcome: {
      display: "flex",
      flexDirection: "column",
      alignItems: "center",
      justifyContent: "center",
      flex: 1,
      gap: 24,
      padding: 24,
    },
    messagesArea: {
      display: "flex",
      flexDirection: "column",
      flex: 1,
      minHeight: 0,
      position: "relative",
    },
    // Over the empty message list. Fades in after a moment, so a load that
    // finishes quickly shows nothing.
    loadingLayer: {
      position: "absolute",
      inset: 0,
      zIndex: 5,
      display: "flex",
      alignItems: "center",
      justifyContent: "center",
      color: colors.textDim,
      fontSize: 13,
      animation: "loop-chat-loading-in 0.15s ease-out 0.15s both",
    },
    // Top right, clear of the scrollbar.
    findToggle: {
      position: "absolute",
      top: 8,
      right: 16,
      zIndex: 3,
      display: "flex",
      alignItems: "center",
      justifyContent: "center",
      width: 24,
      height: 24,
      padding: 0,
      border: `1px solid ${colors.border}`,
      borderRadius: 4,
      background: colors.bg,
      color: colors.textMuted,
      cursor: "pointer",
    },
    inputBar: {
      display: "flex",
      justifyContent: "center",
      padding: "12px 24px 8px",
    },
    // The composer's own width, so the up/down drawer hangs off its right
    // edge, in the bar's padding.
    composerSide: {
      position: "relative",
      display: "flex",
      width: "100%",
      maxWidth: 768,
    },
    isolationLabel: {
      display: "flex",
      alignItems: "center",
      justifyContent: "center",
      // Wrap the icon + label as a group and center the text so the footer
      // stays centered (not left-aligned) when the chat pane is too narrow
      // for it to fit on one line.
      flexWrap: "wrap",
      textAlign: "center",
      gap: 6,
      padding: "0 12px 12px",
      fontSize: 11,
      color: colors.textDim,
      fontFamily: fonts.mono,
    },
  };
}

interface ChatViewProps {
  channelId: string | null;
  chatState: ChatState;
  roots?: RootEntry[];
  scrollToMessageId?: number | null;
  onScrollComplete?: (found: boolean) => void;
  /** Don't take focus on mount: the Learn view's learn thread, beside a chat
   * that has it. */
  noAutoFocus?: boolean;
  /** The project config waits for trust: the composer says so, with a way to review it. */
  trustPending?: boolean;
  onReviewTrust?: () => void;
  /** Opens the Settings section that reclaims Docker space, offered when a live session ended on a full disk. */
  onFreeDockerSpace?: () => void;
  /** Opens a thread; chat bubbles offer +fork only when it's set. */
  onSelectThread?: (threadId: string) => void;
  /** Nobody writes in this chat: the note shows in place of the composer. */
  readOnlyNote?: string;
  /** The channel's WS events; with it, the monitors its agent runs show above the composer. */
  subscribeChatEvents?: (listener: ChatEventListener) => () => void;
  /** Bumped on each WS (re)connect. */
  wsOpens?: number;
}

export function ChatView({
  channelId,
  chatState,
  roots,
  scrollToMessageId,
  onScrollComplete,
  noAutoFocus,
  trustPending,
  onReviewTrust,
  onFreeDockerSpace,
  onSelectThread,
  readOnlyNote,
  subscribeChatEvents,
  wsOpens,
}: ChatViewProps) {
  const { colors, fontSizes } = useTheme();
  const styles = buildStyles(colors);
  const { items, liveTail, messages, loading, isRunning } = chatState;
  // Only the chat-sourced gate card is dismissed locally. Ask/plan cards stay
  // up until the backend says the park is resolved (agent.ask_resolved /
  // agent.plan_resolved) — hiding them early leaves the channel blocked with
  // nothing left to answer.
  const dismissGate = useCallback(() => {
    chatState.clearGateApproval("chat");
  }, [chatState]);
  const messagesRef = useRef<ChatMessagesHandle>(null);
  // The composer's side, where the messages put their up/down drawer.
  const [userNavSlot, setUserNavSlot] = useState<HTMLDivElement | null>(null);
  const [quotedMessage, setQuotedMessage] = useState<Message | null>(null);
  const clearQuote = useCallback(() => setQuotedMessage(null), []);
  const queuedEdit = useQueuedEdit(channelId, chatState.queuedMessages);
  const live = useLiveStatus(channelId, subscribeChatEvents, wsOpens);
  const warmLive = useWarmLive(subscribeChatEvents ? channelId : null, live);
  const suggestion = usePromptSuggestion(channelId, subscribeChatEvents, wsOpens);
  const background = readOnlyNote === undefined ? shownBackground(live, chatState.backgroundTasks, isRunning) : null;
  // A scheduled task's run is one-shot: it holds the channel until it ends,
  // background tasks included, so what the user sends waits. The queue and
  // a note say so. A live session's background tasks don't
  // hold the channel.
  const holdingTask: HoldingTask | null = isRunning && chatState.runTaskId != null && !background?.stoppable ? { id: chatState.runTaskId, background: background !== null } : null;

  // +fork on a bubble: the new thread opens, and for a user message its
  // composer holds that message's text to edit and send. The draft is
  // written first, so the thread's composer finds it when it mounts.
  const forkAt = useCallback(
    // Only handed to the messages with a channel open and onSelectThread set.
    async (msg: Message) => {
      const res = await forkAtMessage(channelId!, msg.msg_id);
      if (res.prompt) draftText.set(res.thread_id, res.prompt);
      onSelectThread!(res.thread_id);
    },
    [channelId, onSelectThread],
  );

  // ↺ rewind on a bubble: after a confirm, the channel's next run goes on
  // from the message, and for a user message the composer gets its text to
  // edit and send. The chat keeps its messages; the marker the rewind adds
  // comes in with the timeline's head.
  const [prefill, setPrefill] = useState<{ text: string } | null>(null);
  const { refetchHead } = chatState;
  const [confirm, confirmDialog] = useConfirm();
  const rewindAt = useCallback(
    // Only handed to the messages with a channel open.
    async (msg: Message) => {
      const target = msg.is_bot ? "this reply" : "just before this message";
      const ok = await confirm({
        title: `Rewind the conversation to ${target}?`,
        message: "The agent forgets everything after it. The chat, files and commits stay as they are, and the old session stays in Sessions.",
        confirmLabel: "Rewind",
      });
      if (!ok) return;
      const res = await rewindAtMessage(channelId!, msg.msg_id);
      if (res.prompt) setPrefill({ text: res.prompt });
      refetchHead();
    },
    [channelId, refetchHead, confirm],
  );

  const scrollToBottom = useCallback(() => {
    messagesRef.current?.scrollToBottom();
  }, []);

  // Find in chat. A match is shown through the same scroll-to-message path a
  // message link takes; findTarget is cleared once it's in view, so new
  // messages arriving afterwards don't pull the view back to it.
  const [findOpen, setFindOpen] = useState(false);
  const [findFocusKey, setFindFocusKey] = useState(0);
  const [findTarget, setFindTarget] = useState<number | null>(null);
  const [findTerm, setFindTerm] = useState("");
  const jumpToMatch = useCallback((messageId: number, term: string) => {
    setFindTarget(messageId);
    setFindTerm(term);
  }, []);
  const openFind = useCallback(() => {
    setFindOpen(true);
    setFindFocusKey((k) => k + 1);
  }, []);
  const closeFind = useCallback(() => {
    setFindOpen(false);
    setFindTarget(null);
    setFindTerm("");
  }, []);
  const handleScrollComplete = useCallback(
    (found: boolean) => {
      if (findTarget !== null) setFindTarget(null);
      else onScrollComplete?.(found);
    },
    [findTarget, onScrollComplete],
  );
  const handleKeyDown = (e: React.KeyboardEvent) => {
    if ((e.metaKey || e.ctrlKey) && e.key === "f") {
      e.preventDefault();
      openFind();
    }
  };

  useEffect(() => {
    closeFind();
  }, [channelId, closeFind]);

  const noItems = items.length === 0 && liveTail.length === 0;
  const isEmpty = noItems && !loading;
  const icon = liveIcon(live, isRunning && !isEmpty);

  if (!channelId) {
    return (
      <div style={styles.welcome}>
        <WelcomeScreen />
      </div>
    );
  }

  // Above the composer: the live bar, then the deck, whose cards run into
  // each other and the bottom one into the composer. Top down: monitors,
  // background tasks, the task-run notice and the queued tray. With messages
  // they render in ChatMessages, which knows what is queued; deckTop is
  // given how many cards are below it.
  const liveBar = readOnlyNote === undefined && <LiveBar status={live} onReclaimSettings={onFreeDockerSpace} />;
  const deckTop = (below: number) => (
    <>
      {subscribeChatEvents && <MonitorsBar channelId={channelId} subscribeChatEvents={subscribeChatEvents} wsOpens={wsOpens} depth={below + Number(!!background)} />}
      <BackgroundTasksBar channelId={channelId} tasks={background?.tasks ?? []} stoppable={!!background?.stoppable} depth={below} />
    </>
  );

  // One tree for both states, with the composer at the same position in each:
  // a channel's first message flips it out of the empty state, often before
  // the send request returns (the message event arrives first). A composer
  // per state would remount there, and the new one would restore the draft
  // the old one had not cleared yet — leaving the sent text in the box.
  return (
    <div style={{ ...styles.container, zoom: fontSizes.chat / 13 }} onKeyDown={isEmpty ? undefined : handleKeyDown}>
      {confirmDialog}
      {isEmpty ? (
        <div style={styles.welcome}>
          <WelcomeScreen />
        </div>
      ) : (
        <>
          {findOpen && <ChatFindBar channelId={channelId} focusKey={findFocusKey} onJump={jumpToMatch} onClose={closeFind} />}
          <div style={styles.messagesArea}>
            <ChatMessages
              ref={messagesRef}
              channelId={channelId}
              chatState={chatState}
              scrollToMessageId={findTarget ?? scrollToMessageId}
              findTerm={findOpen ? findTerm : undefined}
              onScrollComplete={handleScrollComplete}
              onQuote={setQuotedMessage}
              onEditQueued={queuedEdit.start}
              editingMsgId={queuedEdit.editing?.msg_id ?? null}
              onFork={onSelectThread ? forkAt : undefined}
              onRewind={onSelectThread ? rewindAt : undefined}
              aboveQueue={liveBar}
              deckTop={deckTop}
              holdingTask={holdingTask}
              userNavSlot={userNavSlot}
            />
            {noItems && loading && (
              <div role="status" data-testid="chat-loading" style={styles.loadingLayer}>
                <style>{"@keyframes loop-chat-loading-in { from { opacity: 0; } to { opacity: 1; } }"}</style>
                Loading...
              </div>
            )}
            {!findOpen && (
              <button
                onClick={openFind}
                title={`Find in chat (${navigator.platform.includes("Mac") ? "\u2318F" : "Ctrl+F"})`}
                data-testid="chat-find-toggle"
                style={styles.findToggle}
                onMouseEnter={(e) => {
                  e.currentTarget.style.color = colors.textLight;
                  e.currentTarget.style.borderColor = colors.textDim;
                }}
                onMouseLeave={(e) => {
                  e.currentTarget.style.color = colors.textMuted;
                  e.currentTarget.style.borderColor = colors.border;
                }}
              >
                <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <circle cx="11" cy="11" r="7" />
                  <path d="M20 20L16 16" />
                </svg>
              </button>
            )}
          </div>
        </>
      )}
      {isEmpty && liveBar}
      {isEmpty && deckTop(Number(!!holdingTask))}
      {isEmpty && <TaskRunNotice task={holdingTask} depth={0} />}
      {readOnlyNote !== undefined ? (
        <div data-testid="chat-read-only" style={{ ...styles.isolationLabel, padding: "8px 12px" }}>
          {readOnlyNote}
        </div>
      ) : (
        <div style={styles.inputBar}>
          <div ref={setUserNavSlot} data-testid="chat-composer-side" style={styles.composerSide}>
            <ChatInput
              channelId={channelId}
              noAutoFocus={noAutoFocus}
              messages={messages}
              roots={roots}
              isRunning={isEmpty ? undefined : isRunning}
              // Removing the only message mid-edit lands in the empty state; the
              // edit is gone but the notice still explains where it went.
              editingQueued={isEmpty ? undefined : queuedEdit.editing}
              onSaveEdit={isEmpty ? undefined : queuedEdit.save}
              onCancelEdit={isEmpty ? undefined : queuedEdit.cancel}
              editNotice={queuedEdit.notice}
              onDismissEditNotice={queuedEdit.dismissNotice}
              mode={chatState.mode}
              setMode={chatState.setMode}
              onDismissGate={dismissGate}
              onSent={scrollToBottom}
              onTyping={warmLive}
              quotedMessage={quotedMessage}
              onClearQuote={clearQuote}
              pendingGateReqId={chatState.gateApprovals["chat"]?.req_id ?? null}
              hasPendingExitPlan={!!chatState.exitPlanRequest}
              hasPendingAskUser={!!chatState.askUserQuestions}
              trustPending={trustPending}
              onReviewTrust={onReviewTrust}
              suggestion={suggestion}
              prefill={prefill}
            />
          </div>
        </div>
      )}
      <div style={styles.isolationLabel}>
        <span data-testid="live-icon" data-state={icon} title={liveIconTitle(icon)} style={{ display: "inline-flex" }}>
          <LoopInfinityIcon color={icon === "idle" ? colors.active : colors.textDim} animated={icon === "working"} isDark={colors.isDark} />
        </span>
        {footerLabel(subscribeChatEvents ? live?.enabled : false, holdingTask?.id ?? null)}
      </div>
    </div>
  );
}

function WelcomeScreen() {
  return (
    <div
      style={{
        display: "flex",
        flexDirection: "column" as const,
        alignItems: "center",
        gap: 16,
      }}
    >
      <LoopLogo />
    </div>
  );
}
