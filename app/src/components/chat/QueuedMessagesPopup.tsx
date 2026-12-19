import { useRef, useState } from "react";
import { deleteQueuedMessage, reorderQueuedMessages, steerQueuedMessage } from "../../api/loopApi";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import type { Message } from "../../types";
import { logErr } from "../../utils/log";
import { Chevron } from "../shared/Chevron";
import { DeckCard } from "./DeckCard";
import { DelayCountdown } from "./DelayCountdown";

/** HoldingTask is a scheduled task's run holding the channel: it's
 *  one-shot, so it holds it until it ends, background tasks included, and
 *  steering past it stops the task and its background tasks. */
export interface HoldingTask {
  id: number;
  /** Whether the run waits on background tasks, not on its own turn. */
  background: boolean;
}

interface QueuedMessagesPopupProps {
  messages: Message[];
  channelId: string;
  // The task run the queue waits on, if one holds the channel: the header
  // says so, and Steer asks first, as it stops the task.
  holdingTask?: HoldingTask | null;
  // Steering only means something while a turn is in flight — with the channel
  // idle the queue is already draining, so the row would just be reordering
  // itself. The button is hidden rather than disabled to keep the row quiet.
  isRunning?: boolean;
  // Opens a row in the composer for editing; resolves false when the agent
  // already started that message. Omitted = no edit button.
  onEdit?: (msg: Message) => Promise<boolean>;
  // The row currently open in the composer.
  editingMsgId?: string | null;
}

// How long a row says "already started" after an edit came too late.
const STARTED_FLASH_MS = 2500;

function steerTitle(isSteered: boolean, isAdding: boolean, addingCount: number): string {
  if (isSteered) return isAdding ? "Steered: the agent reads it now" : "Steered: it goes next";
  if (isAdding && addingCount > 1) return "Stop the agent and have it read all added messages now";
  return isAdding ? "Stop the agent and have it read this now" : "Stop the agent and send this next";
}

export function QueuedMessagesPopup({ messages, channelId, holdingTask, isRunning, onEdit, editingMsgId }: QueuedMessagesPopupProps) {
  const { colors } = useTheme();
  const [expanded, setExpanded] = useState(false);
  const [expandedRowIds, setExpandedRowIds] = useState<Set<string>>(new Set());
  const [deletingIds, setDeletingIds] = useState<Set<string>>(new Set());
  // Rows steered (or being steered): their Steer button stays marked and
  // disabled, as pressing it again would only stop the agent again.
  const [steeredIds, setSteeredIds] = useState<Set<string>>(new Set());
  // The row whose Steer waits on a confirm, as it would stop the task run.
  const [confirmingId, setConfirmingId] = useState<string | null>(null);
  const [copiedIds, setCopiedIds] = useState<Set<string>>(new Set());
  const [startedIds, setStartedIds] = useState<Set<string>>(new Set());
  const [order, setOrder] = useState<string[] | null>(null);
  // The row the cursor is over while dragging, plus which edge the dragged item
  // would land on — drives the drop-line indicator and the insert position.
  const [dropTarget, setDropTarget] = useState<{ id: string; pos: "before" | "after" } | null>(null);
  const draggedIdRef = useRef<string | null>(null);

  // The tray stays mounted so it can slide out, so an emptied queue resets
  // what its next one opens with.
  const [wasEmpty, setWasEmpty] = useState(messages.length === 0);
  if ((messages.length === 0) !== wasEmpty) {
    setWasEmpty(messages.length === 0);
    if (messages.length === 0) {
      setExpanded(false);
      setOrder(null);
    }
  }

  const toggleRow = (msgId: string) => {
    setExpandedRowIds((prev) => {
      const next = new Set(prev);
      if (next.has(msgId)) next.delete(msgId);
      else next.add(msgId);
      return next;
    });
  };

  const handleCopy = async (msgId: string, content: string) => {
    try {
      await navigator.clipboard.writeText(content);
    } catch {
      return;
    }
    setCopiedIds((prev) => new Set(prev).add(msgId));
    setTimeout(() => {
      setCopiedIds((prev) => {
        const next = new Set(prev);
        next.delete(msgId);
        return next;
      });
    }, 1200);
  };

  // Steering stops the run and hands the agent this row next. The local order
  // is updated too: the backend has already re-prioritised it, and without this
  // the row would keep its old position until the queue refetches. The row
  // stays marked steered until the agent takes it out of the queue.
  //
  // Stopping the run makes the agent read every message added to the turn, so
  // steering one marks them all: steering another before it's read would stop
  // the turn that's answering them.
  const handleSteer = async (msg: Message) => {
    const msgId = msg.msg_id;
    const marked = msg.adding ? displayed.filter((m) => m.adding).map((m) => m.msg_id) : [msgId];
    setSteeredIds((prev) => new Set([...prev, ...marked]));
    try {
      await steerQueuedMessage(channelId, msgId);
      setOrder([msgId, ...displayed.map((m) => m.msg_id).filter((id) => id !== msgId)]);
    } catch {
      // Leave the rows where they are, and steerable again: the queue is
      // unchanged if the call failed.
      setSteeredIds((prev) => {
        const next = new Set(prev);
        for (const id of marked) next.delete(id);
        return next;
      });
    }
  };

  // Only reachable from the edit button, which shows only with onEdit.
  const handleEdit = async (msg: Message) => {
    let opened = false;
    try {
      opened = await onEdit!(msg);
    } catch (err) {
      logErr("editing queued message")(err);
      return;
    }
    if (opened) return;
    setStartedIds((prev) => new Set(prev).add(msg.msg_id));
    setTimeout(() => {
      setStartedIds((prev) => {
        const next = new Set(prev);
        next.delete(msg.msg_id);
        return next;
      });
    }, STARTED_FLASH_MS);
  };

  const handleDelete = async (msgId: string) => {
    setDeletingIds((prev) => new Set(prev).add(msgId));
    try {
      await deleteQueuedMessage(channelId, msgId);
      // The WS `message.deleted` event will remove the message from state.
    } catch {
      setDeletingIds((prev) => {
        const next = new Set(prev);
        next.delete(msgId);
        return next;
      });
    }
  };

  // Apply the user's drag order locally: known ids first (in chosen order),
  // then any newly-arrived messages appended; removed ones drop out. Rows
  // being added to the running turn stay on top: they're no longer the
  // queue's to order.
  const displayed = (() => {
    if (!order) return messages;
    const byId = new Map(messages.map((m) => [m.msg_id, m]));
    const result: Message[] = messages.filter((m) => m.adding);
    for (const m of result) byId.delete(m.msg_id);
    for (const id of order) {
      const m = byId.get(id);
      if (m) {
        result.push(m);
        byId.delete(id);
      }
    }
    for (const m of messages) if (byId.has(m.msg_id)) result.push(m);
    return result;
  })();

  // dropPosition returns "before" or "after" depending on whether the cursor is
  // in the top or bottom half of the row being hovered.
  const dropPosition = (e: React.DragEvent): "before" | "after" => {
    const rect = e.currentTarget.getBoundingClientRect();
    return e.clientY < rect.top + rect.height / 2 ? "before" : "after";
  };

  const handleDrop = (targetId: string, pos: "before" | "after") => {
    const dragged = draggedIdRef.current;
    draggedIdRef.current = null;
    setDropTarget(null);
    if (!dragged) return;
    const original = displayed.map((m) => m.msg_id);
    const ids = original.slice();
    const from = ids.indexOf(dragged);
    if (from < 0) return;
    ids.splice(from, 1);
    let to = ids.indexOf(targetId);
    if (to < 0) return; // target was the dragged row itself
    if (pos === "after") to += 1;
    ids.splice(to, 0, dragged);
    if (ids.length === original.length && ids.every((id, i) => id === original[i])) return; // no-op
    setOrder(ids);
    const adding = new Set(messages.filter((m) => m.adding).map((m) => m.msg_id));
    reorderQueuedMessages(
      channelId,
      ids.filter((id) => !adding.has(id)),
    ).catch(logErr("reordering queued messages"));
  };

  return (
    // The deck's bottom card: it runs into the composer. Dashed, and a shade
    // brighter than the composer's solid border, so the queue stays legible
    // as its own thing.
    <DeckCard depth={0} show={messages.length > 0} border={`1px dashed ${colors.inputBorder}`} style={{ fontFamily: fonts.mono }} testId="queued-tray">
      <button
        data-testid="queued-toggle"
        onClick={() => setExpanded((v) => !v)}
        style={{
          width: "100%",
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          padding: "8px 18px",
          background: "none",
          border: "none",
          color: colors.textMuted,
          cursor: "pointer",
          fontFamily: fonts.mono,
          fontSize: 12,
        }}
      >
        <span>
          <QueueCount messages={messages} />
          {holdingTask && (
            <span data-testid="queued-holding-task" style={{ color: colors.warning }}>
              {` · waits for task #${holdingTask.id}${holdingTask.background ? "'s background tasks" : ""}`}
            </span>
          )}
        </span>
        <Chevron deg={expanded ? -90 : 90} style={{ opacity: 0.7 }} />
      </button>
      {expanded && (
        <div style={{ borderTop: `1px solid ${colors.border}` }}>
          {displayed.map((msg) => {
            const isRowExpanded = expandedRowIds.has(msg.msg_id);
            const isDeleting = deletingIds.has(msg.msg_id);
            const isEditing = editingMsgId === msg.msg_id;
            const isSteered = steeredIds.has(msg.msg_id);
            // Written into the running turn, waiting for the agent to
            // take it in: it can't be removed or moved, but steering it
            // makes the agent read it now, and saving an edit takes it back
            // from the turn and adds the new text.
            const isAdding = !!msg.adding;
            return (
              <div
                key={msg.msg_id}
                onDragOver={(e) => {
                  if (isAdding) return;
                  e.preventDefault();
                  e.dataTransfer.dropEffect = "move";
                  const pos = dropPosition(e);
                  setDropTarget((prev) => (prev && prev.id === msg.msg_id && prev.pos === pos ? prev : { id: msg.msg_id, pos }));
                }}
                onDrop={(e) => {
                  if (!isAdding) handleDrop(msg.msg_id, dropPosition(e));
                }}
                data-testid="queued-row"
                data-adding={isAdding ? "true" : undefined}
                data-editing={isEditing ? "true" : undefined}
                style={{
                  display: "flex",
                  alignItems: "flex-start",
                  gap: 8,
                  padding: "6px 18px",
                  opacity: isDeleting ? 0.5 : 1,
                  backgroundColor: isEditing ? colors.selectedBg : undefined,
                  boxShadow: dropTarget && dropTarget.id === msg.msg_id ? (dropTarget.pos === "before" ? `inset 0 2px 0 0 ${colors.active}` : `inset 0 -2px 0 0 ${colors.active}`) : undefined,
                }}
              >
                <span
                  draggable={!isAdding}
                  onDragStart={(e) => {
                    draggedIdRef.current = msg.msg_id;
                    e.dataTransfer.effectAllowed = "move";
                  }}
                  onDragEnd={() => {
                    draggedIdRef.current = null;
                    setDropTarget(null);
                  }}
                  title={isAdding ? undefined : "Drag to reorder"}
                  style={{
                    flexShrink: 0,
                    cursor: isAdding ? "default" : "grab",
                    color: colors.textDim,
                    userSelect: "none",
                    display: "flex",
                    alignItems: "center",
                    paddingTop: 2,
                    visibility: isAdding ? "hidden" : undefined,
                  }}
                >
                  <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor">
                    <circle cx="9" cy="6" r="1.5" />
                    <circle cx="15" cy="6" r="1.5" />
                    <circle cx="9" cy="12" r="1.5" />
                    <circle cx="15" cy="12" r="1.5" />
                    <circle cx="9" cy="18" r="1.5" />
                    <circle cx="15" cy="18" r="1.5" />
                  </svg>
                </span>
                <button
                  onClick={() => toggleRow(msg.msg_id)}
                  style={{
                    flex: 1,
                    textAlign: "left",
                    background: "none",
                    border: "none",
                    padding: 0,
                    color: colors.text,
                    cursor: "pointer",
                    fontFamily: fonts.mono,
                    fontSize: 12,
                    lineHeight: 1.5,
                    whiteSpace: isRowExpanded ? "pre-wrap" : "nowrap",
                    overflow: isRowExpanded ? "visible" : "hidden",
                    textOverflow: isRowExpanded ? "clip" : "ellipsis",
                    minWidth: 0,
                    wordBreak: isRowExpanded ? "break-word" : "normal",
                  }}
                  title={isRowExpanded ? "Click to collapse" : "Click to expand"}
                >
                  {msg.content}
                </button>
                {msg.not_before ? <DelayCountdown notBefore={msg.not_before} /> : null}
                {isEditing ? (
                  <span
                    data-testid="queued-editing"
                    title="Open in the composer — it won't start until you save or cancel"
                    style={{ flexShrink: 0, color: colors.active, fontSize: 11, lineHeight: "20px" }}
                  >
                    editing
                  </span>
                ) : null}
                {startedIds.has(msg.msg_id) ? (
                  <span data-testid="queued-edit-too-late" style={{ flexShrink: 0, color: colors.textMuted, fontSize: 11, lineHeight: "20px" }}>
                    already started
                  </span>
                ) : null}
                {isAdding ? (
                  <span
                    data-testid="queued-adding"
                    title="Added to the running turn: the agent reads it after its current step"
                    style={{ flexShrink: 0, color: colors.active, fontSize: 11, lineHeight: "20px" }}
                  >
                    adding…
                  </span>
                ) : null}
                {holdingTask && confirmingId === msg.msg_id ? (
                  <span style={{ flexShrink: 0, display: "flex", alignItems: "center", gap: 6, fontSize: 11, lineHeight: "20px" }}>
                    <span style={{ color: colors.warning }}>
                      Stop task #{holdingTask.id}
                      {holdingTask.background ? " and its background tasks" : ""}?
                    </span>
                    <button
                      data-testid="queued-steer-confirm"
                      onClick={() => {
                        setConfirmingId(null);
                        handleSteer(msg);
                      }}
                      style={{ background: "none", border: "none", padding: "0 4px", color: colors.warning, cursor: "pointer", fontFamily: fonts.mono, fontSize: 11 }}
                    >
                      Stop and steer
                    </button>
                    <button
                      data-testid="queued-steer-cancel"
                      onClick={() => setConfirmingId(null)}
                      style={{ background: "none", border: "none", padding: "0 4px", color: colors.textDim, cursor: "pointer", fontFamily: fonts.mono, fontSize: 11 }}
                    >
                      Cancel
                    </button>
                  </span>
                ) : isRunning && !isEditing ? (
                  <button
                    data-testid="queued-steer"
                    data-steered={isSteered ? "true" : undefined}
                    onClick={() => (holdingTask ? setConfirmingId(msg.msg_id) : handleSteer(msg))}
                    disabled={isSteered || isDeleting}
                    title={steerTitle(isSteered, isAdding, displayed.filter((m) => m.adding).length)}
                    style={{
                      flexShrink: 0,
                      display: "flex",
                      alignItems: "center",
                      gap: 3,
                      height: 20,
                      padding: "0 4px",
                      background: "none",
                      border: "none",
                      color: isSteered ? colors.active : colors.textDim,
                      cursor: isSteered ? "default" : "pointer",
                      fontFamily: fonts.mono,
                      fontSize: 11,
                      borderRadius: 4,
                    }}
                    // React skips onMouseEnter on a disabled button, so these
                    // hovers run only while the button is enabled.
                    onMouseEnter={(e) => {
                      e.currentTarget.style.color = colors.textLight;
                    }}
                    onMouseLeave={(e) => {
                      if (!isSteered) e.currentTarget.style.color = colors.textDim;
                    }}
                  >
                    <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                      <polyline points="15 10 20 15 15 20" />
                      <path d="M4 4v7a4 4 0 0 0 4 4h12" />
                    </svg>
                    {isSteered ? "Steered" : "Steer"}
                  </button>
                ) : null}
                {onEdit && !isEditing ? (
                  <button
                    data-testid="queued-edit"
                    onClick={() => handleEdit(msg)}
                    disabled={isDeleting}
                    title="Edit — it won't start while you edit"
                    style={{
                      flexShrink: 0,
                      width: 20,
                      height: 20,
                      padding: 0,
                      display: "flex",
                      alignItems: "center",
                      justifyContent: "center",
                      background: "none",
                      border: "none",
                      color: colors.textDim,
                      cursor: isDeleting ? "default" : "pointer",
                      borderRadius: 4,
                    }}
                    onMouseEnter={(e) => {
                      e.currentTarget.style.color = colors.textLight;
                    }}
                    onMouseLeave={(e) => {
                      e.currentTarget.style.color = colors.textDim;
                    }}
                  >
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                      <path d="M12 20h9" />
                      <path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z" />
                    </svg>
                  </button>
                ) : null}
                <button
                  onClick={() => handleCopy(msg.msg_id, msg.content)}
                  title={copiedIds.has(msg.msg_id) ? "Copied" : "Copy to clipboard"}
                  style={{
                    flexShrink: 0,
                    width: 20,
                    height: 20,
                    padding: 0,
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "center",
                    background: "none",
                    border: "none",
                    color: copiedIds.has(msg.msg_id) ? colors.active : colors.textDim,
                    cursor: "pointer",
                    borderRadius: 4,
                  }}
                  onMouseEnter={(e) => {
                    if (!copiedIds.has(msg.msg_id)) e.currentTarget.style.color = colors.textLight;
                  }}
                  onMouseLeave={(e) => {
                    if (!copiedIds.has(msg.msg_id)) e.currentTarget.style.color = colors.textDim;
                  }}
                >
                  {copiedIds.has(msg.msg_id) ? (
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  ) : (
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                      <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                    </svg>
                  )}
                </button>
                {isAdding ? null : (
                  <button
                    onClick={() => handleDelete(msg.msg_id)}
                    disabled={isDeleting || isEditing}
                    title={isEditing ? "Finish or cancel the edit first" : "Remove from queue"}
                    style={{
                      flexShrink: 0,
                      width: 20,
                      height: 20,
                      padding: 0,
                      background: "none",
                      border: "none",
                      color: colors.textDim,
                      cursor: isDeleting || isEditing ? "default" : "pointer",
                      fontSize: 14,
                      lineHeight: 1,
                      borderRadius: 4,
                    }}
                    onMouseEnter={(e) => {
                      e.currentTarget.style.color = colors.dangerText;
                    }}
                    onMouseLeave={(e) => {
                      e.currentTarget.style.color = colors.textDim;
                    }}
                  >
                    {"\u00D7"}
                  </button>
                )}
              </div>
            );
          })}
        </div>
      )}
    </DeckCard>
  );
}

// QueueCount counts the rows the composer is holding. A row added to the
// running turn is not waiting for a turn of its own, so it counts as adding:
// "2 adding · 1 queued".
function QueueCount({ messages }: { messages: Message[] }) {
  const { colors } = useTheme();
  const adding = messages.filter((m) => m.adding).length;
  const parts = [
    { n: adding, label: "adding" },
    { n: messages.length - adding, label: "queued" },
  ].filter((p) => p.n > 0);
  return (
    <>
      {parts.map((p, i) => (
        <span key={p.label}>
          {i > 0 && " · "}
          <span style={{ fontWeight: 700, color: colors.textLight }}>{p.n}</span> {p.label}
        </span>
      ))}
    </>
  );
}
