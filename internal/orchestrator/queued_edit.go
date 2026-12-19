package orchestrator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/events"
)

// heldQuickReplyTimeout bounds telling a running turn of the messages held
// behind it. Claude Code answers the request at once; the quick replies
// come later, by themselves.
const heldQuickReplyTimeout = 30 * time.Second

// EditAddedMessage replaces the content of channelID's message msgID while
// it is added to the running turn and not yet taken in. Claude Code can't
// change a message it was given, so the message is taken back from the turn
// and added again with the new content. Reports false when it is too late:
// the turn already took the message in.
//
// When the message can't be added again it is queued as an ordinary
// message, so the caller resumes the channel's drain either way.
func (o *Orchestrator) EditAddedMessage(ctx context.Context, channelID, msgID, content string) (bool, error) {
	m, err := o.store.GetAddedMessage(ctx, channelID, msgID)
	if err != nil || m == nil || o.live == nil {
		return false, err
	}
	request, _ := json.Marshal(map[string]string{"subtype": "cancel_async_message", "message_uuid": m.AddUUID})
	answer, err := o.live.SendLiveControl(ctx, channelID, request)
	if err != nil {
		o.logger.Debug("taking an added message back from the turn", "channel_id", channelID, "reason", err)
		return false, nil
	}
	var cancel struct {
		Cancelled bool `json:"cancelled"`
	}
	if json.Unmarshal(answer, &cancel) != nil || !cancel.Cancelled {
		return false, nil
	}

	newUUID := uuid.NewString()
	replaced, err := o.store.ReplaceAddedMessage(ctx, channelID, m.AddUUID, newUUID, content)
	if err != nil {
		return false, err
	}
	if !replaced {
		// The session ended meanwhile and requeued the message: it's an
		// ordinary queued message now.
		return o.store.UpdateQueuedMessage(ctx, channelID, msgID, content)
	}
	if !o.addToRunningTurn(ctx, channelID, newUUID, bot.WithOriginLabel(content, m.Tags), wantsQuickReply(content)) {
		o.AskHeldQuickReply(channelID, msgID, content)
	}
	return true, nil
}

// wantsQuickReply reports whether Claude Code gives content, a message a
// person typed, a quick reply: it gives none to a slash command.
func wantsQuickReply(content string) bool {
	return !strings.HasPrefix(strings.TrimSpace(content), "/")
}

// heldReply is a message a person queued behind a channel's running live
// turn that waits for its quick reply. Claude Code knows it by uuid, a new
// one for each text the message had, so an edit asks anew.
type heldReply struct {
	msgID, uuid, content string
}

// heldReplies is the list of a channel's held messages that Claude Code is
// told of. mu guards msgs. send keeps the list's sends in order, and isn't
// held by the reply that comes back (heldQuickReply): the session's reader
// hands both that reply and the send's answer over.
type heldReplies struct {
	send sync.Mutex
	mu   sync.Mutex
	msgs []heldReply
}

// heldList returns channelID's list of held messages.
func (o *Orchestrator) heldList(channelID string) *heldReplies {
	l, _ := o.heldReplies.LoadOrStore(channelID, &heldReplies{})
	return l.(*heldReplies)
}

// AskHeldQuickReply asks the turn channelID's live session runs for a quick
// reply to msgID, a message a person typed that waits in the queue behind
// that turn, and stores it while the message still reads content. Claude
// Code answers it as it answers a message added to the turn, without
// stopping the turn. Nothing is asked when no turn runs, as the message
// starts at once, or when the process gives no quick replies to held
// messages.
func (o *Orchestrator) AskHeldQuickReply(channelID, msgID, content string) {
	if o.live == nil || !wantsQuickReply(content) {
		return
	}
	o.drainSpawn(func() {
		o.syncHeldReplies(channelID, heldReply{msgID: msgID, uuid: uuid.NewString(), content: content})
	})
}

// SyncHeldQuickReplies tells the turn channelID's live session runs which
// held messages still wait for a quick reply, after one left the queue:
// Claude Code stops on the reply to a message the list leaves out.
func (o *Orchestrator) SyncHeldQuickReplies(channelID string) {
	if o.live == nil {
		return
	}
	o.drainSpawn(func() { o.syncHeldReplies(channelID) })
}

// syncHeldReplies adds added to channelID's list of held messages, in place
// of the message's earlier text, drops the messages that no longer wait
// unanswered with the text they were listed with, and sends the process
// the list with a set_message_waiting request. A list with no turn to
// answer it is dropped: the turn's end empties the process's list too.
func (o *Orchestrator) syncHeldReplies(channelID string, added ...heldReply) {
	l := o.heldList(channelID)
	l.send.Lock()
	defer l.send.Unlock()

	info, ok := o.live.LiveInfo(channelID)
	if !ok || !info.Busy || !info.HeldQuickReplies {
		l.mu.Lock()
		l.msgs = nil
		l.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), heldQuickReplyTimeout)
	defer cancel()
	rows, err := o.store.ListQueuedUserMessages(ctx, channelID)
	if err != nil {
		o.logger.Error("listing the messages held for a quick reply", "error", err, "channel_id", channelID)
		return
	}
	waiting := map[string]string{}
	for _, m := range rows {
		if m.AddUUID == "" && !m.IsRunning && m.QuickReply == "" {
			waiting[m.MsgID] = m.Content
		}
	}

	type listed struct {
		UUID string `json:"uuid"`
		Text string `json:"text"`
	}
	l.mu.Lock()
	for _, h := range added {
		l.msgs = slices.DeleteFunc(l.msgs, func(m heldReply) bool { return m.msgID == h.msgID })
		l.msgs = append(l.msgs, h)
	}
	l.msgs = slices.DeleteFunc(l.msgs, func(m heldReply) bool {
		content, ok := waiting[m.msgID]
		return !ok || content != m.content
	})
	messages := make([]listed, len(l.msgs))
	for i, m := range l.msgs {
		messages[i] = listed{UUID: m.uuid, Text: m.content}
	}
	l.mu.Unlock()

	request, _ := json.Marshal(map[string]any{
		"subtype":  "set_message_waiting",
		"waiting":  len(messages) > 0,
		"messages": messages,
	})
	if _, err := o.live.SendLiveControl(ctx, channelID, request); err != nil {
		o.logger.Debug("telling the turn of the messages held for a quick reply", "channel_id", channelID, "reason", err)
	}
}

// heldQuickReply stores text as the quick reply to the held message
// channelID's live session knows by uuid, while the message still reads the
// text the reply answers, and tells the app. Reports false when no held
// message has uuid.
func (o *Orchestrator) heldQuickReply(channelID, uuid, text string) bool {
	v, ok := o.heldReplies.Load(channelID)
	if !ok {
		return false
	}
	l := v.(*heldReplies)
	l.mu.Lock()
	i := slices.IndexFunc(l.msgs, func(m heldReply) bool { return m.uuid == uuid })
	if i < 0 {
		l.mu.Unlock()
		return false
	}
	h := l.msgs[i]
	l.msgs = slices.Delete(l.msgs, i, i+1)
	l.mu.Unlock()

	stored, err := o.store.SetHeldQuickReply(context.Background(), channelID, h.msgID, h.content, text)
	if err != nil {
		o.logger.Error("storing a held message's quick reply", "error", err, "channel_id", channelID)
		return true
	}
	if stored && o.events != nil {
		o.events.BroadcastMessageQuickReply(channelID, events.MessageQuickReplyData{MsgID: h.msgID, Text: text})
	}
	return true
}
