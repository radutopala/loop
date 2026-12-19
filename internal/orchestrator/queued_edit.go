package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/events"
)

// heldQuickReplyTimeout bounds the wait for a held message's quick reply.
// Claude Code answers a side question while its turn runs, but only between
// the turn's steps.
const heldQuickReplyTimeout = 2 * time.Minute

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

// AskHeldQuickReply asks the turn channelID's live session runs for a quick
// reply to msgID, a message a person typed that waits in the queue behind
// that turn, and stores it while the message still reads content. Claude
// Code answers it as a side question, from the turn's context, without
// stopping the turn. Nothing is asked when no turn runs: the message starts
// at once.
func (o *Orchestrator) AskHeldQuickReply(channelID, msgID, content string) {
	if o.live == nil || !wantsQuickReply(content) {
		return
	}
	if info, ok := o.live.LiveInfo(channelID); !ok || !info.Busy {
		return
	}
	o.drainSpawn(func() {
		ctx, cancel := context.WithTimeout(context.Background(), heldQuickReplyTimeout)
		defer cancel()
		request, _ := json.Marshal(map[string]string{"subtype": "side_question", "question": content})
		answer, err := o.live.SendLiveControl(ctx, channelID, request)
		if err != nil {
			o.logger.Debug("asking for a held message's quick reply", "channel_id", channelID, "reason", err)
			return
		}
		var reply struct {
			Response  string `json:"response"`
			Synthetic bool   `json:"synthetic"`
		}
		// A synthetic response is Claude Code's notice that it couldn't
		// answer, not an answer.
		if json.Unmarshal(answer, &reply) != nil || reply.Synthetic || strings.TrimSpace(reply.Response) == "" {
			return
		}
		stored, err := o.store.SetHeldQuickReply(ctx, channelID, msgID, content, reply.Response)
		if err != nil {
			o.logger.Error("storing a held message's quick reply", "error", err, "channel_id", channelID)
			return
		}
		if stored && o.events != nil {
			o.events.BroadcastMessageQuickReply(channelID, events.MessageQuickReplyData{MsgID: msgID, Text: reply.Response})
		}
	})
}
