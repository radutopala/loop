import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { fetchComposerHistory, resolveAsk, resolvePlan } from "../../api/channels";
import { fetchShortcuts, type PromptShortcut, setGlobalConfigValue } from "../../api/configApi";
import { type FileSearchResult, type RootEntry, searchFiles } from "../../api/files";
import { resolveGateApproval, sendCommand, sendMessage } from "../../api/loopApi";
import { editPrompt } from "../../api/promptEdit";
import { ShortcutsVersionContext } from "../../hooks/shortcutsVersion";
import { useDictation } from "../../hooks/useDictation";
import type { QueuedEditSaveResult } from "../../hooks/useQueuedEdit";
import { useTheme } from "../../ThemeContext";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import type { Message } from "../../types";
import { firstClipboardImage, uploadPastedImage } from "../../utils/clipboardImage";
import { logErr } from "../../utils/log";
import { storageGetJSON, storageSetJSON } from "../../utils/storage";
import { AgentConfigPill } from "./AgentConfigPill";
import { ComposerSwitchPills } from "./ComposerSwitchPills";
import { ContinueIcon } from "./ContinueIcon";
import { draftText } from "./chatDrafts";
import { composerHeight, composerMaxHeight } from "./composerHeight";
import { DictationBanner, DictationCorner, dictationCornerReserve } from "./DictationControls";
import type { PromptEditRequest } from "./dictationController";
import { ExplainToggle } from "./ExplainToggle";
import { HoverTip } from "./HoverTip";
import { LearnToggle } from "./LearnToggle";
import { composerPlaceholder } from "./promptSuggestion";
import { chooseSendRoute, ModifierTap, nextSendMode, normalizeSendMode, oneOffSendHint, oneOffSendMode, type SendMode } from "./sendRouting";

function buildInputStyles(colors: ColorPalette): Record<string, React.CSSProperties> {
  return {
    inputWrapper: {
      display: "flex",
      alignItems: "flex-end",
      gap: 8,
      width: "100%",
      maxWidth: 768,
      backgroundColor: colors.surface,
      border: `1px solid ${colors.border}`,
      borderRadius: 16,
      // A lit top edge, as the deck cards have, so a card resting on the
      // composer meets an edge as it does on the card in front of it.
      boxShadow: `inset 0 1px 0 rgba(255,255,255,${colors.isDark ? 0.09 : 0.6})`,
      padding: "14px 14px 14px 18px",
    },
    textarea: {
      // Sized by its own height (see the auto-grow effect): a flex basis in
      // the column wrapper would override that height.
      flex: "none",
      background: "transparent",
      border: "none",
      padding: "2px 0",
      color: colors.text,
      fontFamily: fonts.sans,
      fontSize: 14,
      lineHeight: 1.4,
      resize: "none" as const,
      outline: "none",
    },
    sendButton: {
      width: 28,
      height: 28,
      display: "flex",
      alignItems: "center",
      justifyContent: "center",
      background: colors.pillActiveBg,
      border: "none",
      borderRadius: 8,
      color: colors.pillActiveText,
      cursor: "pointer",
      flexShrink: 0,
    },
  };
}

function buildModeStyles(colors: ColorPalette): Record<string, React.CSSProperties> {
  return {
    pill: {
      display: "flex",
      height: 28,
      borderRadius: 8,
      border: `1px solid ${colors.border}`,
      overflow: "hidden",
      flexShrink: 0,
    },
    segment: {
      padding: "0 10px",
      fontSize: 11,
      fontFamily: fonts.mono,
      cursor: "pointer",
      border: "none",
      outline: "none",
      transition: "background-color 0.2s",
      lineHeight: "28px",
    },
  };
}

function buildCommandStyles(colors: ColorPalette): Record<string, React.CSSProperties> {
  return {
    dropdown: {
      position: "absolute",
      bottom: "100%",
      left: 0,
      right: 0,
      marginBottom: 4,
      backgroundColor: colors.sidebar,
      border: `1px solid ${colors.border}`,
      borderRadius: 8,
      padding: "6px 0",
      zIndex: 10,
      maxHeight: 280,
      overflow: "hidden",
      boxShadow: `0 4px 12px ${colors.shadow}`,
    },
    scrollArea: {
      maxHeight: 268,
      overflowY: "auto",
      padding: "0 4px",
    },
    item: {
      padding: "8px 12px",
      borderRadius: 6,
      cursor: "pointer",
      display: "flex",
      flexDirection: "column" as const,
      gap: 2,
    },
    name: {
      color: colors.textLight,
      fontWeight: 600,
      fontSize: 13,
      fontFamily: fonts.mono,
    },
    desc: {
      color: colors.textMuted,
      fontSize: 12,
      fontFamily: fonts.sans,
    },
    usage: {
      color: colors.textDim,
      fontSize: 11,
      fontFamily: fonts.mono,
    },
  };
}

function buildMentionStyles(colors: ColorPalette): Record<string, React.CSSProperties> {
  return {
    dropdown: {
      position: "absolute",
      bottom: "100%",
      left: 14,
      marginBottom: 4,
      backgroundColor: colors.sidebar,
      border: `1px solid ${colors.border}`,
      borderRadius: 8,
      padding: 4,
      zIndex: 10,
      minWidth: 140,
      boxShadow: `0 4px 12px ${colors.shadow}`,
    },
    item: {
      padding: "8px 12px",
      borderRadius: 6,
      cursor: "pointer",
      backgroundColor: colors.selectedBg,
    },
    name: {
      color: colors.textLight,
      fontWeight: 600,
      fontSize: 13,
      fontFamily: fonts.sans,
    },
  };
}

interface CommandDef {
  name: string;
  description: string;
  usage?: string;
}

const LOOP_COMMANDS: CommandDef[] = [
  { name: "tasks", description: "List scheduled tasks" },
  { name: "task", description: "Show task details", usage: "<task_id>" },
  { name: "schedule", description: "Schedule a new task", usage: 'type=<cron|once|interval> schedule="<expr>" prompt="<text>"' },
  { name: "cancel", description: "Cancel a task", usage: "<task_id>" },
  { name: "toggle", description: "Enable/disable a task", usage: "<task_id>" },
  { name: "edit", description: "Edit a task", usage: '<task_id> [schedule="..."] [type=...] [prompt="..."]' },
  { name: "status", description: "Check bot status" },
  { name: "stop", description: "Stop active run", usage: "[channel_id]" },
  { name: "readme", description: "Show README" },
  { name: "template-add", description: "Add a template", usage: "<name>" },
  { name: "template-list", description: "List templates" },
  { name: "allow_user", description: "Grant user access", usage: "<user_id> [owner|member]" },
  { name: "deny_user", description: "Revoke user access", usage: "<user_id>" },
  { name: "iamtheowner", description: "Claim channel ownership" },
  { name: "workflows", description: "List available workflows" },
  { name: "workflow-run", description: "Run a workflow", usage: "<name>" },
  { name: "workflow-runs", description: "List recent workflow runs" },
  { name: "workflow-cancel", description: "Cancel a workflow run", usage: "<run_id>" },
  { name: "workflow-retry", description: "Retry a workflow run", usage: "<run_id>" },
  { name: "workflow-delete", description: "Delete a workflow run", usage: "<run_id>" },
];

export type { SendMode } from "./sendRouting";

const SEND_MODE_KEY = "loop-send-mode";
const CONTINUE_PROMPT = "continue";
const CONTINUE_TIP = 'Continue\nSends "continue" so the agent carries on where it stopped. Anything typed here stays in the composer.';

export interface ChatInputProps {
  channelId: string;
  /** Don't take focus on mount. */
  noAutoFocus?: boolean;
  messages: Message[];
  roots?: RootEntry[];
  isRunning?: boolean;
  mode: "agent" | "plan";
  setMode: (m: "agent" | "plan") => void;
  // Drops the chat-sourced gate approval card after a send denied it (or a
  // stop made it moot). Ask/plan cards are NOT dismissed here: they clear on
  // the backend's agent.ask_resolved / agent.plan_resolved events, so a send
  // that never touched the park cannot hide a still-blocking card.
  onDismissGate?: () => void;
  onSent?: () => void;
  // Called as the user types a message, so the channel's live session can
  // start before it is sent.
  onTyping?: () => void;
  quotedMessage?: Message | null;
  onClearQuote?: () => void;
  // When a gate approval popup is showing, sending a message auto-denies the
  // gate, stops the resumed run, and queues the user's text — same flow
  // as ApprovalCard's "Deny with prompt".
  pendingGateReqId?: string | null;
  // When an ExitPlanMode card is parked on this channel, sending a free-text
  // message auto-denies the plan with the user's text as the deny prompt —
  // same flow as ExitPlanCard's "Request changes". Without this, the FE
  // dismisses the card locally but the backend stays parked forever and the
  // drain loop never picks up the user's queued messages.
  hasPendingExitPlan?: boolean;
  // When an AskUserQuestion card is parked on this channel, sending a free-text
  // message routes through `resolveAsk(answer)` so the backend clears the
  // park flag and inserts the user's text as a priority-bumped continuation.
  // Without this, the channel stays parked and queued messages never drain.
  hasPendingAskUser?: boolean;
  // A queued message open for editing. While set, the composer holds its text
  // and Enter saves it back into the queue instead of sending a new message.
  editingQueued?: Message | null;
  onSaveEdit?: (content: string) => Promise<QueuedEditSaveResult>;
  onCancelEdit?: () => void;
  // Shown above the composer when an edit ended because the message started.
  editNotice?: string | null;
  onDismissEditNotice?: () => void;
  // The project config's host-reaching fields wait for the owner's trust;
  // shown above the composer until trusted, since they don't apply till then.
  trustPending?: boolean;
  onReviewTrust?: () => void;
  // The next prompt the agent predicts, shown in the empty composer; Tab
  // takes it.
  suggestion?: string | null;
  // Text to put in the composer, replacing what's there, such as the prompt
  // a rewind to a user message gives back. A new object puts it there again.
  prefill?: { text: string } | null;
}

function buildQuotePrefix(msg: Message): string {
  return (
    msg.content
      .split("\n")
      .map((l) => `> ${l}`)
      .join("\n") + "\n\n"
  );
}

export function ChatInput({
  channelId,
  noAutoFocus,
  messages,
  roots,
  isRunning,
  mode,
  setMode,
  onDismissGate,
  onSent,
  onTyping,
  quotedMessage,
  onClearQuote,
  pendingGateReqId,
  hasPendingExitPlan,
  hasPendingAskUser,
  editingQueued,
  onSaveEdit,
  onCancelEdit,
  trustPending,
  onReviewTrust,
  editNotice,
  onDismissEditNotice,
  suggestion,
  prefill,
}: ChatInputProps) {
  const { colors, sendMode: savedSendMode, setSendMode: saveSendMode } = useTheme();
  const { styles, modeStyles, commandStyles, mentionStyles } = useMemo(
    () => ({
      styles: buildInputStyles(colors),
      modeStyles: buildModeStyles(colors),
      commandStyles: buildCommandStyles(colors),
      mentionStyles: buildMentionStyles(colors),
    }),
    [colors],
  );
  const [text, setText] = useState(() => draftText.get(channelId) ?? "");
  // A restored draft isn't typing; only a change to the text is.
  const typedFrom = useRef(text);
  useEffect(() => {
    if (text === typedFrom.current) return;
    typedFrom.current = text;
    if (text.trim() !== "") onTyping?.();
  }, [text, onTyping]);
  const [sending, setSending] = useState(false);
  const [showMention, setShowMention] = useState(false);
  const [mentionIdx, setMentionIdx] = useState(-1);
  const [showCommands, setShowCommands] = useState(false);
  const [filteredCommands, setFilteredCommands] = useState<CommandDef[]>([]);
  const [cmdSelectedIdx, setCmdSelectedIdx] = useState(0);
  const [shortcuts, setShortcuts] = useState<PromptShortcut[]>([]);
  const [showShortcuts, setShowShortcuts] = useState(false);
  const [filteredShortcuts, setFilteredShortcuts] = useState<PromptShortcut[]>([]);
  const [shortcutSelectedIdx, setShortcutSelectedIdx] = useState(0);
  // Set while the # the button typed is all the composer holds, so closing
  // the picker without picking takes it back out.
  const buttonHashRef = useRef(false);
  // The send mode lives in the global config (desktop.send_mode), where an
  // agent's send_message reads it too, and follows it when Settings changes
  // it. A mode only this browser stored is the fallback until one is picked.
  const [localSendMode, setLocalSendMode] = useState<SendMode>(() => normalizeSendMode(storageGetJSON<string>(SEND_MODE_KEY)));
  const sendMode = savedSendMode === undefined ? localSendMode : normalizeSendMode(savedSendMode);
  const [showSendMenu, setShowSendMenu] = useState(false);
  // Optimistic stop: flip to true on stop press, so the UI updates instantly
  // without waiting for the backend round-trip. Reset when isRunning prop changes.
  const [stoppedOptimistic, setStoppedOptimistic] = useState(false);
  const prevIsRunning = useRef(isRunning);
  if (prevIsRunning.current !== isRunning) {
    prevIsRunning.current = isRunning;
    if (stoppedOptimistic) setStoppedOptimistic(false);
  }
  const effectiveIsRunning = isRunning && !stoppedOptimistic;
  const inputRef = useRef<HTMLTextAreaElement>(null);
  // Dictated text lands in the composer like typed text, draft included.
  const setDictatedText = useCallback(
    (val: string) => {
      setText(val);
      if (val) draftText.set(channelId, val);
      else draftText.delete(channelId);
    },
    [channelId],
  );
  // A dictation ending with a send phrase sends once its text is rendered,
  // so handleSend reads it.
  const [dictationSend, setDictationSend] = useState(0);
  const requestDictationSend = useCallback(() => setDictationSend((n) => n + 1), []);
  // An edit hold rewrites the draft on the composer's selected model/effort.
  const editDraft = useCallback((req: PromptEditRequest, signal: AbortSignal) => editPrompt(channelId, req, signal), [channelId]);
  const dictation = useDictation(inputRef, setDictatedText, requestDictationSend, editDraft);
  const cmdDropdownRef = useRef<HTMLDivElement>(null);
  const shortcutDropdownRef = useRef<HTMLDivElement>(null);

  // File picker (`@<partial>`).
  const [showFilePicker, setShowFilePicker] = useState(false);
  const [filePickerResults, setFilePickerResults] = useState<FileSearchResult[]>([]);
  const [filePickerIdx, setFilePickerIdx] = useState(0);
  const [fileAtIdx, setFileAtIdx] = useState(-1);
  const fileSearchTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const fileSearchSeqRef = useRef(0);
  const filePickerDropdownRef = useRef<HTMLDivElement>(null);

  // ── Message history (ArrowUp / ArrowDown) ──
  // Stores user-sent message contents for this channel; -1 = composing new text.
  const historyRef = useRef<string[]>([]);
  const historyIdxRef = useRef(-1);
  const draftRef = useRef("");
  const historyChannelRef = useRef<string | null>(null);

  // Keep history scoped to the active channel and clear stale entries on
  // switch. The list comes from a dedicated endpoint independent of timeline
  // pagination — sourcing it from the loaded `messages` page capped ArrowUp
  // recall at whatever the first page happened to contain. Until the fetch
  // resolves (or if it fails), fall back to the loaded page so history keeps
  // working offline.
  useEffect(() => {
    const channelChanged = historyChannelRef.current !== channelId;
    historyChannelRef.current = channelId;

    if (channelChanged) {
      historyIdxRef.current = -1;
      draftRef.current = draftText.get(channelId) ?? "";
      historyRef.current = messages.filter((m) => !m.is_bot).map((m) => m.content);
      // No cancellation flag on purpose: StrictMode / remounts run the
      // cleanup right after the first effect pass, and the second pass sees
      // historyChannelRef already set so it would never re-fetch — a
      // cancelled-flag guard left history permanently on the page fallback.
      // The channel-match check below is the correct staleness guard: a late
      // response for a channel we've switched away from is discarded.
      fetchComposerHistory(channelId)
        .then((hist) => {
          if (historyChannelRef.current === channelId && hist.length > 0) {
            historyRef.current = hist;
          }
        })
        .catch(() => {
          /* keep the page-derived fallback */
        });
    }
  }, [channelId]); // eslint-disable-line react-hooks/exhaustive-deps

  // The Review panel's "Discuss" button quotes a finding into this composer
  // without sending it, so the user can add their question first. It arrives
  // as a window event rather than a prop because the two panels are siblings
  // in the layout with no shared owner — the same reason "loop:open-panel"
  // exists.
  //
  // Appends rather than replaces: the user may already be mid-sentence, and
  // silently dropping their text would be worse than an awkward join.
  useEffect(() => {
    const onCompose = (e: Event) => {
      const detail = (e as CustomEvent<{ channelId?: string; text?: string }>).detail;
      if (!detail?.text || detail.channelId !== channelId) return;
      setText((prev) => {
        const next = prev.trim() ? `${prev.replace(/\n+$/, "")}\n\n${detail.text}` : detail.text;
        draftText.set(channelId, next as string);
        return next as string;
      });
      // After React has committed the new value, put the caret at the end —
      // on the blank line the quote leaves behind — and focus the composer so
      // the user can just start typing.
      requestAnimationFrame(() => {
        const el = inputRef.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      });
    };
    window.addEventListener("loop:chat-compose", onCompose);
    return () => window.removeEventListener("loop:chat-compose", onCompose);
  }, [channelId]);

  // Grow the textarea with its text (new message or a queued one being
  // edited), from three lines up to composerMaxHeight; past that it scrolls.
  // Measured before paint so the box never flashes at the wrong size.
  useLayoutEffect(() => {
    // The textarea always renders, so the ref is set by the layout pass.
    const el = inputRef.current!;
    el.style.height = "auto";
    const cs = getComputedStyle(el);
    const lineHeight = parseFloat(cs.lineHeight) || parseFloat(cs.fontSize) * 1.4;
    const padding = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
    const { height, scrolls } = composerHeight(el.scrollHeight, lineHeight, padding, 3, composerMaxHeight(window.innerHeight));
    el.style.height = `${height}px`;
    el.style.overflowY = scrolls ? "auto" : "hidden";
  }, [text]);

  // Auto-focus textarea on mount; move cursor to end if restoring a draft.
  useEffect(() => {
    const el = inputRef.current;
    if (el && !noAutoFocus) {
      el.focus();
      el.setSelectionRange(el.value.length, el.value.length);
    }
  }, []);

  // Scroll selected command item into view.
  useEffect(() => {
    const container = cmdDropdownRef.current;
    if (!container || !showCommands) return;
    const item = container.children[cmdSelectedIdx] as HTMLElement | undefined;
    item?.scrollIntoView({ block: "nearest" });
  }, [cmdSelectedIdx, showCommands]);

  // Fetch prompt shortcuts when the channel changes, or its shortcuts do.
  const shortcutsVersion = useContext(ShortcutsVersionContext);
  useEffect(() => {
    fetchShortcuts(channelId)
      .then(setShortcuts)
      .catch(() => setShortcuts([]));
  }, [channelId, shortcutsVersion]);

  // Scroll selected shortcut item into view.
  useEffect(() => {
    const container = shortcutDropdownRef.current;
    if (!container || !showShortcuts) return;
    const item = container.children[shortcutSelectedIdx] as HTMLElement | undefined;
    item?.scrollIntoView({ block: "nearest" });
  }, [shortcutSelectedIdx, showShortcuts]);

  // Scroll selected file picker item into view.
  useEffect(() => {
    const container = filePickerDropdownRef.current;
    if (!container || !showFilePicker) return;
    const item = container.children[filePickerIdx] as HTMLElement | undefined;
    item?.scrollIntoView({ block: "nearest" });
  }, [filePickerIdx, showFilePicker]);

  // Cancel any pending file-search debounce on unmount.
  useEffect(() => {
    return () => {
      if (fileSearchTimerRef.current) clearTimeout(fileSearchTimerRef.current);
    };
  }, []);

  // Entering edit mode parks whatever the user was typing and loads the queued
  // message; saving or cancelling puts the parked text back. The effect keys on
  // the message id alone so a queue refresh mid-edit doesn't reload it over
  // the user's changes.
  const parkedTextRef = useRef("");
  const editingMsgId = editingQueued?.msg_id;
  useEffect(() => {
    if (!editingMsgId || !editingQueued) return;
    parkedTextRef.current = text;
    setText(editingQueued.content);
    requestAnimationFrame(() => {
      const el = inputRef.current;
      if (!el) return;
      el.focus();
      el.setSelectionRange(el.value.length, el.value.length);
    });
  }, [editingMsgId]); // eslint-disable-line react-hooks/exhaustive-deps

  const restoreParkedText = useCallback(() => {
    const val = parkedTextRef.current;
    parkedTextRef.current = "";
    setText(val);
    if (val) draftText.set(channelId, val);
    else draftText.delete(channelId);
  }, [channelId]);

  const cancelEdit = useCallback(() => {
    restoreParkedText();
    onCancelEdit?.();
  }, [restoreParkedText, onCancelEdit]);

  // Focus textarea when a quote is set.
  useEffect(() => {
    if (quotedMessage) inputRef.current?.focus();
  }, [quotedMessage]);

  useEffect(() => {
    if (!prefill) return;
    setText(prefill.text);
    draftText.set(channelId, prefill.text);
    inputRef.current?.focus();
    // channelId is read, not watched: a prefill is for the channel it came in on.
  }, [prefill]); // eslint-disable-line react-hooks/exhaustive-deps

  const changeSendMode = useCallback(
    (m: SendMode) => {
      setLocalSendMode(m);
      saveSendMode(m);
      storageSetJSON(SEND_MODE_KEY, m);
      setGlobalConfigValue(["desktop", "send_mode"], m).catch(logErr("saving the send mode"));
      setShowSendMenu(false);
    },
    [saveSendMode],
  );

  // A lone ⌘ tap (Ctrl elsewhere) in the composer cycles Queue → Add → Steer.
  const modifierTap = useRef(new ModifierTap(navigator.platform.includes("Mac") ? "Meta" : "Control"));
  const handleKeyUp = useCallback(
    (e: React.KeyboardEvent) => {
      if (modifierTap.current.up(e)) changeSendMode(nextSendMode(sendMode));
    },
    [changeSendMode, sendMode],
  );
  const cancelModifierTap = useCallback(() => modifierTap.current.cancel(), []);

  const isLoopCommand = useCallback((t: string) => t.trimStart().startsWith("/loop"), []);

  const handlePaste = useCallback(
    async (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
      // Find the first image item; if none, let the default text-paste happen.
      const file = firstClipboardImage(e.clipboardData);
      if (!file) return;
      e.preventDefault();

      try {
        const path = await uploadPastedImage(channelId, file);
        // Unmounted during the upload: there's no composer to put it in.
        const ta = inputRef.current;
        if (!ta) return;
        const start = ta.selectionStart;
        const end = ta.selectionEnd;
        const next = text.slice(0, start) + path + text.slice(end);
        setText(next);
        draftText.set(channelId, next);
        // Restore the caret just after the inserted path.
        requestAnimationFrame(() => {
          if (!inputRef.current) return;
          const pos = start + path.length;
          inputRef.current.selectionStart = pos;
          inputRef.current.selectionEnd = pos;
          inputRef.current.focus();
        });
      } catch (err) {
        console.error("[paste-image] upload failed", err);
      }
    },
    [channelId, text],
  );

  const handleStop = useCallback(async () => {
    setStoppedOptimistic(true);
    onDismissGate?.();
    await sendCommand(channelId, "stop");
  }, [channelId, onDismissGate]);

  // Single delivery path for every composer send (typed text and prompt
  // shortcuts alike). Routing lives in `chooseSendRoute` so a parked channel
  // cannot be bypassed by a caller that forgot to check for a pending card.
  const deliver = useCallback(
    async (content: string, overrideMode?: SendMode) => {
      const route = chooseSendRoute({
        hasPendingAskUser,
        hasPendingExitPlan,
        pendingGateReqId,
        isRunning: effectiveIsRunning,
        sendMode: overrideMode ?? sendMode,
      });
      switch (route.kind) {
        case "ask":
          // The backend clears the park flag and inserts the text as a
          // priority-bumped continuation, so no sendMessage call here.
          await resolveAsk(channelId, "answer", content, mode);
          return;
        case "plan":
          // Same as the ask park, via the plan resolver's deny-with-prompt.
          await resolvePlan(channelId, "deny", content, mode);
          return;
        case "gate":
          // Auto-deny the pending approval and force a steer — same shape as
          // ApprovalCard's "Deny with prompt".
          await resolveGateApproval(route.reqId, "deny");
          await sendMessage(channelId, content, mode, "steer");
          onDismissGate?.();
          return;
        case "message":
          await sendMessage(channelId, content, mode, route.delivery);
      }
    },
    [channelId, mode, sendMode, effectiveIsRunning, hasPendingAskUser, hasPendingExitPlan, pendingGateReqId, onDismissGate],
  );

  const handleSend = useCallback(
    async (overrideMode?: SendMode) => {
      const trimmed = text.trim();
      if (!trimmed || sending) return;
      setSending(true);
      try {
        if (editingQueued && onSaveEdit) {
          // Saved: the edit is in the queue, so bring back what was parked.
          // Too late (the message started): keep the edited text so it can
          // be sent as a new message.
          if ((await onSaveEdit(trimmed)) === "saved") restoreParkedText();
          else parkedTextRef.current = "";
          return;
        }
        onDismissEditNotice?.();
        if (isLoopCommand(trimmed)) {
          const cmdText = trimmed.replace(/^\/loop\s*/, "");
          if (cmdText) {
            await sendCommand(channelId, cmdText);
          }
        } else {
          const content = quotedMessage ? buildQuotePrefix(quotedMessage) + trimmed : trimmed;
          await deliver(content, overrideMode);
        }
        // Push to history.
        historyRef.current.push(trimmed);
        historyIdxRef.current = -1;
        draftRef.current = "";

        setText("");
        draftText.delete(channelId);
        onClearQuote?.();
        onSent?.();
      } finally {
        setSending(false);
        // Re-focus after React re-enables the textarea on the next render.
        requestAnimationFrame(() => inputRef.current?.focus());
      }
    },
    [channelId, text, sending, isLoopCommand, quotedMessage, onClearQuote, onSent, deliver, editingQueued, onSaveEdit, restoreParkedText, onDismissEditNotice],
  );

  const handleSendRef = useRef(handleSend);
  handleSendRef.current = handleSend;
  useEffect(() => {
    if (dictationSend) void handleSendRef.current();
  }, [dictationSend]);

  const updateCommandDropdown = useCallback((val: string) => {
    const trimmed = val.trimStart();
    if (!trimmed.startsWith("/")) {
      setShowCommands(false);
      return;
    }
    // Match "/loop" prefix (partial or full).
    const loopPrefix = "/loop";
    if (trimmed.length <= loopPrefix.length) {
      if (loopPrefix.startsWith(trimmed)) {
        setFilteredCommands(LOOP_COMMANDS);
        setCmdSelectedIdx(0);
        setShowCommands(true);
      } else {
        setShowCommands(false);
      }
      return;
    }
    if (!trimmed.startsWith("/loop ")) {
      setShowCommands(false);
      return;
    }
    // Filter subcommands by partial match.
    const afterLoop = trimmed.slice(6);
    if (afterLoop.includes(" ")) {
      // Already has a subcommand + args — hide picker.
      setShowCommands(false);
      return;
    }
    const matches = LOOP_COMMANDS.filter((c) => c.name.startsWith(afterLoop.toLowerCase()));
    setFilteredCommands(matches);
    setCmdSelectedIdx(0);
    setShowCommands(matches.length > 0);
  }, []);

  const updateShortcutDropdown = useCallback(
    (val: string) => {
      const trimmed = val.trimStart();
      if (!trimmed.startsWith("#") || shortcuts.length === 0) {
        setShowShortcuts(false);
        return;
      }
      const query = trimmed.slice(1).toLowerCase();
      const matches = query ? shortcuts.filter((s) => s.name.toLowerCase().startsWith(query)) : shortcuts;
      setFilteredShortcuts(matches);
      setShortcutSelectedIdx(0);
      setShowShortcuts(matches.length > 0);
    },
    [shortcuts],
  );

  // The # button types the # itself when the composer is empty, so typing
  // after it filters the picker the same as typing # by hand.
  const openShortcutPicker = useCallback(() => {
    if (text.trim() === "") {
      setText("#");
      draftText.set(channelId, "#");
      buttonHashRef.current = true;
    }
    // A draft that already starts with # keeps filtering by what follows it.
    if (text.trimStart().startsWith("#")) updateShortcutDropdown(text);
    else {
      setFilteredShortcuts(shortcuts);
      setShortcutSelectedIdx(0);
      setShowShortcuts(true);
    }
    inputRef.current?.focus();
  }, [text, channelId, shortcuts, updateShortcutDropdown]);

  const closeShortcutPicker = useCallback(() => {
    setShowShortcuts(false);
    if (!buttonHashRef.current) return;
    buttonHashRef.current = false;
    setText("");
    draftText.delete(channelId);
  }, [channelId]);

  const acceptShortcut = useCallback(
    async (shortcut: PromptShortcut) => {
      setShowShortcuts(false);
      buttonHashRef.current = false;
      setText("");
      draftText.delete(channelId);
      setSending(true);
      // Prepend the shortcut's #name, and the file its prompt came from, so the
      // sent message records which shortcut produced it — the chat bubble and
      // history show the name, not just the expanded prompt body.
      const file = shortcut.prompt_file ? ` (${shortcut.prompt_file})` : "";
      const composed = `#${shortcut.name}${file}\n${shortcut.prompt}`;
      try {
        await deliver(composed);
        historyRef.current.push(composed);
        historyIdxRef.current = -1;
        draftRef.current = "";
        onSent?.();
      } finally {
        setSending(false);
        requestAnimationFrame(() => inputRef.current?.focus());
      }
    },
    [channelId, onSent, deliver],
  );

  // One click to tell a stopped agent to carry on; whatever is typed in the
  // composer stays there.
  const sendContinue = useCallback(async () => {
    setSending(true);
    try {
      await deliver(CONTINUE_PROMPT);
      onSent?.();
    } finally {
      setSending(false);
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  }, [onSent, deliver]);
  // Only when the agent has stopped with something to carry on from, and no
  // parked card would take the word as its answer.
  const showContinue = !effectiveIsRunning && messages.length > 0 && !editingQueued && !pendingGateReqId && !hasPendingAskUser && !hasPendingExitPlan;

  const handleChange = useCallback(
    (e: React.ChangeEvent<HTMLTextAreaElement>) => {
      const val = e.target.value;
      buttonHashRef.current = false;
      setText(val);
      if (val) draftText.set(channelId, val);
      else draftText.delete(channelId);

      // Check for command autocomplete.
      updateCommandDropdown(val);

      // Check for shortcut autocomplete.
      updateShortcutDropdown(val);

      // Check for @mention / @file autocomplete.
      const pos = e.target.selectionStart;
      const before = val.slice(0, pos);
      const atIdx = before.lastIndexOf("@");
      if (atIdx !== -1 && (atIdx === 0 || before[atIdx - 1] === " " || before[atIdx - 1] === "\n")) {
        const partial = before.slice(atIdx + 1);
        if (!partial.includes(" ") && !partial.includes("\n")) {
          const matchesLoopBot = "LoopBot".toLowerCase().startsWith(partial.toLowerCase());
          if (!roots || roots.length === 0) {
            if (matchesLoopBot) {
              setShowMention(true);
              setMentionIdx(atIdx);
              setShowFilePicker(false);
              return;
            }
          } else {
            setFileAtIdx(atIdx);
            if (fileSearchTimerRef.current) clearTimeout(fileSearchTimerRef.current);
            const seq = ++fileSearchSeqRef.current;
            fileSearchTimerRef.current = setTimeout(async () => {
              const fileResults = await searchFiles(channelId, partial, 30);
              if (seq !== fileSearchSeqRef.current) return;
              const merged: FileSearchResult[] = [];
              if (matchesLoopBot) {
                merged.push({ root_index: -1, rel_path: "LoopBot", name: "@LoopBot mention" });
              }
              merged.push(...fileResults);
              setFilePickerResults(merged);
              setFilePickerIdx(0);
              setShowFilePicker(merged.length > 0);
            }, 120);
            setShowMention(false);
            return;
          }
        }
      }
      setShowMention(false);
      setShowFilePicker(false);
    },
    [updateCommandDropdown, updateShortcutDropdown, channelId, roots],
  );

  const acceptCommand = useCallback((cmd: CommandDef) => {
    const newText = `/loop ${cmd.name} `;
    setText(newText);
    draftText.set(channelId, newText);
    setShowCommands(false);
    requestAnimationFrame(() => {
      const el = inputRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(newText.length, newText.length);
      }
    });
  }, []);

  const acceptMention = useCallback(() => {
    // Only the textarea's keys and the picker under it accept, so it's mounted.
    const pos = inputRef.current!.selectionStart;
    const newText = text.slice(0, mentionIdx) + "@LoopBot " + text.slice(pos);
    setText(newText);
    draftText.set(channelId, newText);
    setShowMention(false);
    requestAnimationFrame(() => {
      const el = inputRef.current;
      if (el) {
        const cursorPos = mentionIdx + "@LoopBot ".length;
        el.focus();
        el.setSelectionRange(cursorPos, cursorPos);
      }
    });
  }, [mentionIdx, text]);

  // Replace `@<partial>` with `@<absolute-path>`. Workspaces can have multiple
  // roots, so a relative path is ambiguous; the agent container mounts each
  // root at its host path, so absolute paths resolve correctly inside it.
  const acceptFile = useCallback(
    (r: FileSearchResult) => {
      const root = roots?.find((x) => x.index === r.root_index);
      const absPath = root ? `${root.path.replace(/\/$/, "")}/${r.rel_path}` : r.rel_path;
      const token = r.root_index === -1 ? `@LoopBot ` : `@${absPath} `;
      // Only the textarea's keys and the picker under it accept, so it's mounted.
      const pos = inputRef.current!.selectionStart;
      const newText = text.slice(0, fileAtIdx) + token + text.slice(pos);
      setText(newText);
      draftText.set(channelId, newText);
      setShowFilePicker(false);
      requestAnimationFrame(() => {
        const el = inputRef.current;
        if (el) {
          const cursorPos = fileAtIdx + token.length;
          el.focus();
          el.setSelectionRange(cursorPos, cursorPos);
        }
      });
    },
    [fileAtIdx, text, channelId, roots],
  );

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      modifierTap.current.down(e);
      // Command picker navigation.
      if (showCommands && filteredCommands.length > 0) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setCmdSelectedIdx((i) => Math.min(i + 1, filteredCommands.length - 1));
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          setCmdSelectedIdx((i) => Math.max(i - 1, 0));
          return;
        }
        if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
          e.preventDefault();
          // The pick resets to 0 with each new list and the arrows keep it in range.
          acceptCommand(filteredCommands[cmdSelectedIdx]!);
          return;
        }
        if (e.key === "Escape") {
          e.preventDefault();
          setShowCommands(false);
          return;
        }
      }
      // Shortcut picker navigation.
      if (showShortcuts && filteredShortcuts.length > 0) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setShortcutSelectedIdx((i) => Math.min(i + 1, filteredShortcuts.length - 1));
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          setShortcutSelectedIdx((i) => Math.max(i - 1, 0));
          return;
        }
        if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
          e.preventDefault();
          acceptShortcut(filteredShortcuts[shortcutSelectedIdx]!);
          return;
        }
        if (e.key === "Escape") {
          e.preventDefault();
          closeShortcutPicker();
          return;
        }
      }
      // File picker (`@<partial>`) navigation.
      if (showFilePicker && filePickerResults.length > 0) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setFilePickerIdx((i) => Math.min(i + 1, filePickerResults.length - 1));
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          setFilePickerIdx((i) => Math.max(i - 1, 0));
          return;
        }
        if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
          e.preventDefault();
          acceptFile(filePickerResults[filePickerIdx]!);
          return;
        }
        if (e.key === "Escape") {
          e.preventDefault();
          setShowFilePicker(false);
          return;
        }
      }
      // Mention picker.
      if (showMention && (e.key === "Tab" || e.key === "Enter")) {
        e.preventDefault();
        acceptMention();
        return;
      }
      if (e.key === "Escape" && showMention) {
        e.preventDefault();
        setShowMention(false);
        return;
      }
      if (e.key === "Tab" && !e.shiftKey && suggestion && !text) {
        e.preventDefault();
        setText(suggestion);
        draftText.set(channelId, suggestion);
        return;
      }
      if (e.key === "Escape" && editingQueued) {
        e.preventDefault();
        cancelEdit();
        return;
      }
      // Message history navigation.
      if (e.key === "ArrowUp" && !showCommands && !showShortcuts && !showMention && !showFilePicker) {
        // The keys come from the textarea, so the ref is set.
        const el = inputRef.current!;
        if (el.selectionStart === 0 && el.selectionEnd === 0) {
          const hist = historyRef.current;
          if (hist.length === 0) return;
          e.preventDefault();
          if (historyIdxRef.current === -1) {
            // Save current draft before entering history.
            draftRef.current = text;
            historyIdxRef.current = hist.length - 1;
          } else if (historyIdxRef.current > 0) {
            historyIdxRef.current--;
          }
          const val = hist[historyIdxRef.current]!;
          setText(val);
          draftText.set(channelId, val);
          requestAnimationFrame(() => el.setSelectionRange(0, 0));
          return;
        }
      }
      if (e.key === "ArrowDown" && !showCommands && !showShortcuts && !showMention && !showFilePicker) {
        const el = inputRef.current!;
        if (el.selectionStart === el.value.length && el.selectionEnd === el.value.length && historyIdxRef.current !== -1) {
          e.preventDefault();
          const hist = historyRef.current;
          if (historyIdxRef.current < hist.length - 1) {
            historyIdxRef.current++;
            const val = hist[historyIdxRef.current]!;
            setText(val);
            draftText.set(channelId, val);
          } else {
            // Back to draft.
            historyIdxRef.current = -1;
            const val = draftRef.current;
            setText(val);
            if (val) draftText.set(channelId, val);
            else draftText.delete(channelId);
          }
          requestAnimationFrame(() => el.setSelectionRange(el.value.length, el.value.length));
          return;
        }
      }
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        handleSend(oneOffSendMode(sendMode, e));
      }
    },
    [
      handleSend,
      sendMode,
      text,
      channelId,
      showMention,
      acceptMention,
      showCommands,
      filteredCommands,
      cmdSelectedIdx,
      acceptCommand,
      showShortcuts,
      filteredShortcuts,
      shortcutSelectedIdx,
      acceptShortcut,
      closeShortcutPicker,
      showFilePicker,
      filePickerResults,
      filePickerIdx,
      acceptFile,
      editingQueued,
      cancelEdit,
      suggestion,
    ],
  );

  // Room on the right for the dictation buttons in the composer's corner.
  const cornerReserve = dictationCornerReserve(dictation);
  const bannerStyle: React.CSSProperties = {
    display: "flex",
    alignItems: "center",
    gap: 8,
    width: "100%",
    boxSizing: "border-box",
    padding: `4px ${cornerReserve}px 8px 0`,
    borderBottom: `1px solid ${colors.border}`,
    marginBottom: 8,
    fontSize: 12,
    color: colors.textMuted,
    fontFamily: fonts.sans,
  };
  const bannerButtonStyle: React.CSSProperties = {
    background: "none",
    border: "none",
    color: colors.textDim,
    cursor: "pointer",
    padding: "0 2px",
    fontSize: 12,
    flexShrink: 0,
    fontFamily: fonts.sans,
  };

  return (
    <div style={{ position: "relative", ...styles.inputWrapper, flexDirection: "column" }}>
      <DictationCorner d={dictation} />
      {editingQueued && (
        <div data-testid="queued-edit-banner" style={bannerStyle}>
          <span style={{ flex: 1, color: colors.active }}>Editing a queued message — it won't start until you save or cancel</span>
          <button data-testid="queued-edit-save" onClick={() => handleSend()} disabled={!text.trim() || sending} style={{ ...bannerButtonStyle, color: colors.textLight }} title="Save (Enter)">
            Save
          </button>
          <button data-testid="queued-edit-cancel" onClick={cancelEdit} style={bannerButtonStyle} title="Cancel (Esc)">
            Cancel
          </button>
        </div>
      )}
      {trustPending && (
        <div data-testid="project-trust-banner" style={bannerStyle}>
          <span style={{ flex: 1, color: colors.warning }}>
            Project config changed: its new mounts, gates, envs, workflows, image and the other fields that reach your machine don't apply until you trust them
          </span>
          {onReviewTrust && (
            <button data-testid="project-trust-review" onClick={onReviewTrust} style={{ ...bannerButtonStyle, color: colors.textLight }} title="Review in Settings → Project">
              Review
            </button>
          )}
        </div>
      )}
      {!editingQueued && editNotice && (
        <div data-testid="queued-edit-notice" style={bannerStyle}>
          <span style={{ flex: 1 }}>{editNotice}</span>
          <button onClick={onDismissEditNotice} style={{ ...bannerButtonStyle, fontSize: 14, lineHeight: 1 }} title="Dismiss">
            &times;
          </button>
        </div>
      )}
      {quotedMessage && !editingQueued && (
        <div
          style={{
            display: "flex",
            alignItems: "center",
            gap: 8,
            width: "100%",
            padding: "4px 0 8px",
            borderBottom: `1px solid ${colors.border}`,
            marginBottom: 8,
            fontSize: 12,
            color: colors.textMuted,
            fontFamily: fonts.sans,
          }}
        >
          <div style={{ borderLeft: `3px solid ${colors.border}`, paddingLeft: 8, flex: 1, overflow: "hidden", whiteSpace: "nowrap", textOverflow: "ellipsis" }}>
            {quotedMessage.content.length > 120 ? quotedMessage.content.slice(0, 120) + "\u2026" : quotedMessage.content}
          </div>
          <button
            onClick={onClearQuote}
            style={{ background: "none", border: "none", color: colors.textDim, cursor: "pointer", padding: "0 2px", fontSize: 14, lineHeight: 1, flexShrink: 0 }}
            title="Remove quote"
          >
            &times;
          </button>
        </div>
      )}
      {showCommands && filteredCommands.length > 0 && (
        <div style={commandStyles.dropdown}>
          <div ref={cmdDropdownRef} style={commandStyles.scrollArea}>
            {filteredCommands.map((cmd, i) => (
              <div
                key={cmd.name}
                style={{
                  ...commandStyles.item,
                  backgroundColor: i === cmdSelectedIdx ? colors.selectedBg : "transparent",
                }}
                onMouseDown={(e) => {
                  e.preventDefault();
                  acceptCommand(cmd);
                }}
                onMouseEnter={() => setCmdSelectedIdx(i)}
              >
                <div style={commandStyles.name}>/{cmd.name}</div>
                <div style={commandStyles.desc}>{cmd.description}</div>
                {cmd.usage && <div style={commandStyles.usage}>{cmd.usage}</div>}
              </div>
            ))}
          </div>
        </div>
      )}
      {showShortcuts && filteredShortcuts.length > 0 && (
        <div style={commandStyles.dropdown}>
          <div ref={shortcutDropdownRef} style={commandStyles.scrollArea}>
            {filteredShortcuts.map((sc, i) => (
              <div
                key={sc.name}
                style={{
                  ...commandStyles.item,
                  backgroundColor: i === shortcutSelectedIdx ? colors.selectedBg : "transparent",
                }}
                onMouseDown={(e) => {
                  e.preventDefault();
                  acceptShortcut(sc);
                }}
                onMouseEnter={() => setShortcutSelectedIdx(i)}
              >
                <div style={commandStyles.name}>#{sc.name}</div>
                <div style={commandStyles.desc}>{sc.description}</div>
              </div>
            ))}
          </div>
        </div>
      )}
      {showFilePicker && filePickerResults.length > 0 && (
        <div style={commandStyles.dropdown}>
          <div ref={filePickerDropdownRef} style={commandStyles.scrollArea}>
            {filePickerResults.map((r, i) => {
              const rootName = roots?.find((x) => x.index === r.root_index)?.name ?? "";
              const display = r.root_index === -1 ? `@LoopBot` : r.root_index === 0 || !rootName ? `@${r.rel_path}` : `@${rootName}/${r.rel_path}`;
              return (
                <div
                  key={`${r.root_index}:${r.rel_path}`}
                  style={{
                    ...commandStyles.item,
                    backgroundColor: i === filePickerIdx ? colors.selectedBg : "transparent",
                  }}
                  onMouseDown={(e) => {
                    e.preventDefault();
                    acceptFile(r);
                  }}
                  onMouseEnter={() => setFilePickerIdx(i)}
                >
                  <div style={commandStyles.name}>{display}</div>
                  <div style={commandStyles.desc}>{r.name}</div>
                </div>
              );
            })}
          </div>
        </div>
      )}
      {showMention && (
        <div
          style={mentionStyles.dropdown}
          onMouseDown={(e) => {
            e.preventDefault();
            acceptMention();
          }}
        >
          <div style={mentionStyles.item}>
            <span style={mentionStyles.name}>@LoopBot</span>
          </div>
        </div>
      )}
      <DictationBanner d={dictation} />
      <textarea
        ref={inputRef}
        style={{ ...styles.textarea, width: "100%", boxSizing: "border-box", paddingRight: cornerReserve }}
        value={text}
        onChange={handleChange}
        // While dictating the text is the dictation's: keys don't edit or send it.
        onKeyDown={dictation.busy ? undefined : handleKeyDown}
        onKeyUp={handleKeyUp}
        readOnly={dictation.busy}
        onMouseDown={cancelModifierTap}
        onBlur={cancelModifierTap}
        onPaste={handlePaste}
        placeholder={composerPlaceholder(
          suggestion,
          `Ask Loop anything, / for commands, @ for files${shortcuts.length > 0 ? ", # for shortcuts" : ""} — ${oneOffSendHint(sendMode, navigator.platform.includes("Mac"))}`,
        )}
        rows={3}
        disabled={sending}
      />
      {/*
        Wrapping is what keeps this row inside the composer in a narrow chat
        column: the pills and the send group are all flexShrink: 0, so without
        it they overflow the rounded border instead of reflowing. The spacer
        has a 0 basis, so while everything fits on one line it simply absorbs
        the slack and nothing moves; once it doesn't, the trailing controls
        drop to a second line and justifyContent keeps them right-aligned.
      */}
      <div style={{ display: "flex", alignItems: "center", gap: 8, rowGap: 8, flexWrap: "wrap", justifyContent: "flex-end", width: "100%" }}>
        {shortcuts.length > 0 && (
          <button
            style={{
              width: 28,
              height: 28,
              display: "flex",
              alignItems: "center",
              justifyContent: "center",
              background: "transparent",
              border: `1px solid ${colors.border}`,
              borderRadius: 8,
              color: colors.textDim,
              cursor: "pointer",
              flexShrink: 0,
              fontFamily: fonts.mono,
              fontSize: 14,
              fontWeight: 600,
            }}
            title="Prompt shortcuts"
            onClick={showShortcuts ? closeShortcutPicker : openShortcutPicker}
          >
            #
          </button>
        )}
        {showContinue && (
          <HoverTip text={CONTINUE_TIP}>
            <button
              data-testid="composer-continue"
              aria-label="Continue"
              style={{
                width: 28,
                height: 28,
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                padding: 0,
                background: "transparent",
                border: `1px solid ${colors.border}`,
                borderRadius: 8,
                color: colors.textDim,
                cursor: sending ? "default" : "pointer",
                opacity: sending ? 0.4 : 1,
                flexShrink: 0,
              }}
              onClick={sendContinue}
              disabled={sending}
            >
              <ContinueIcon size={14} />
            </button>
          </HoverTip>
        )}
        <div style={{ flex: 1 }} />
        <LearnToggle />
        <ExplainToggle />
        <ComposerSwitchPills />
        <AgentConfigPill channelId={channelId} />
        <div style={modeStyles.pill}>
          <button
            style={{
              ...modeStyles.segment,
              backgroundColor: mode === "agent" ? colors.pillActiveBg : "transparent",
              color: mode === "agent" ? colors.pillActiveText : colors.textDim,
            }}
            onClick={() => setMode("agent")}
          >
            Agent
          </button>
          <button
            style={{
              ...modeStyles.segment,
              backgroundColor: mode === "plan" ? colors.pillActiveBg : "transparent",
              color: mode === "plan" ? colors.pillActiveText : colors.textDim,
            }}
            onClick={() => setMode("plan")}
          >
            Plan
          </button>
        </div>
        <div style={{ position: "relative", display: "flex", alignItems: "center", flexShrink: 0 }}>
          {effectiveIsRunning ? (
            <button
              style={{ ...styles.sendButton, background: "transparent", border: `1px solid ${colors.textDim}`, color: colors.textDim, borderRadius: "8px 0 0 8px" }}
              onClick={handleStop}
              title="Stop"
            >
              <svg width="10" height="10" viewBox="0 0 10 10" fill="none">
                <rect width="10" height="10" rx="2" fill="currentColor" />
              </svg>
            </button>
          ) : (
            <button
              style={{
                ...styles.sendButton,
                borderRadius: "8px 0 0 8px",
                opacity: text.trim() && !sending ? 1 : 0.4,
              }}
              onClick={() => handleSend()}
              disabled={!text.trim() || sending}
              title={`Send (${sendMode}) — ${oneOffSendHint(sendMode, navigator.platform.includes("Mac"))}`}
            >
              <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
                <path d="M8 14V2M8 2L3 7M8 2L13 7" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>
          )}
          <button
            style={{
              height: 28,
              display: "flex",
              alignItems: "center",
              justifyContent: "center",
              gap: 2,
              background: effectiveIsRunning ? "transparent" : colors.pillActiveBg,
              border: effectiveIsRunning ? `1px solid ${colors.textDim}` : "none",
              borderLeft: effectiveIsRunning ? "none" : `1px solid ${colors.pillActiveText}33`,
              borderRadius: "0 8px 8px 0",
              color: effectiveIsRunning ? colors.textDim : colors.pillActiveText,
              cursor: "pointer",
              flexShrink: 0,
              padding: "0 6px 0 4px",
              fontFamily: fonts.mono,
              fontSize: 9,
              fontWeight: 600,
              letterSpacing: 0.3,
            }}
            onClick={() => setShowSendMenu((prev) => !prev)}
            data-testid="send-mode-chip"
            title={`Send mode — ${oneOffSendHint(sendMode, navigator.platform.includes("Mac"))}, for one send`}
          >
            {sendMode.toUpperCase()}
            <svg width="8" height="8" viewBox="0 0 8 8" fill="none">
              <path d="M1.5 3L4 5.5L6.5 3" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </button>
          {showSendMenu && (
            <>
              <div style={{ position: "fixed", inset: 0, zIndex: 999 }} onMouseDown={() => setShowSendMenu(false)} />
              <div
                style={{
                  position: "absolute",
                  bottom: "calc(100% + 4px)",
                  right: 0,
                  backgroundColor: colors.surface,
                  border: `1px solid ${colors.border}`,
                  borderRadius: 6,
                  padding: 4,
                  minWidth: 140,
                  zIndex: 1000,
                  boxShadow: `0 4px 12px ${colors.shadow}`,
                  fontFamily: fonts.sans,
                }}
              >
                {(
                  [
                    ["queue", "Queue", "Messages wait for the agent to finish"],
                    ["add", "Add", "The agent takes it in after its current step"],
                    ["steer", "Steer", "Stop the agent, then send"],
                  ] as const
                ).map(([key, label, desc]) => (
                  <button
                    key={key}
                    data-testid={`send-mode-${key}`}
                    onClick={() => changeSendMode(key)}
                    style={{
                      display: "flex",
                      flexDirection: "column",
                      gap: 1,
                      width: "100%",
                      padding: "5px 8px",
                      border: "none",
                      background: sendMode === key ? colors.selectedBg : "transparent",
                      color: colors.textLight,
                      fontSize: 11,
                      textAlign: "left",
                      cursor: "pointer",
                      borderRadius: 4,
                      fontFamily: fonts.sans,
                    }}
                    onMouseEnter={(e) => {
                      if (sendMode !== key) e.currentTarget.style.backgroundColor = "rgba(255,255,255,0.08)";
                    }}
                    onMouseLeave={(e) => {
                      e.currentTarget.style.backgroundColor = sendMode === key ? colors.selectedBg : "transparent";
                    }}
                  >
                    <span style={{ fontWeight: 600 }}>
                      {label}
                      {sendMode === key ? " \u2713" : ""}
                    </span>
                    <span style={{ fontSize: 10, color: colors.textDim }}>{desc}</span>
                  </button>
                ))}
                <div style={{ padding: "4px 8px 2px", fontSize: 10, color: colors.textDim, borderTop: `1px solid ${colors.border}`, marginTop: 2 }}>
                  {oneOffSendHint(sendMode, navigator.platform.includes("Mac"))}, for one send
                </div>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
