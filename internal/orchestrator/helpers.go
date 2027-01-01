package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
)

// storeBotMessage generates an ID, persists a bot message in the database,
// and broadcasts a message.created event. Either store or broadcaster may be nil.
// triggerMsgID is the msg_id of the user message that triggered the run that
// produced this bot reply; pass "" for bot rows that aren't run-emitted.
// It returns the message's msg_id.
func storeBotMessage(ctx context.Context, store db.Store, broadcaster events.Broadcaster, channelID, content, triggerMsgID string) string {
	return storeBotTurn(ctx, store, broadcaster, channelID, content, triggerMsgID, agent.TurnRef{}, "")
}

// storeBotTurn is storeBotMessage for a streamed text turn: the row also
// records ref, where the text sits in the session's transcript, and
// containerID, the container the run's agent runs in.
func storeBotTurn(ctx context.Context, store db.Store, broadcaster events.Broadcaster, channelID, content, triggerMsgID string, ref agent.TurnRef, containerID string) string {
	msgID := generateMessageID()
	var rowID int64
	if store != nil {
		ch, err := store.GetChannel(ctx, channelID)
		if err == nil && ch != nil {
			row := &db.Message{
				ChatID:         ch.ID,
				ChannelID:      channelID,
				MsgID:          msgID,
				AuthorName:     "agent",
				Content:        content,
				IsBot:          true,
				IsProcessed:    true,
				TriggerMsgID:   triggerMsgID,
				CreatedAt:      time.Now().UTC(),
				SessionID:      ref.SessionID,
				TranscriptUUID: ref.UUID,
				ContainerID:    containerID,
			}
			_ = store.InsertMessage(ctx, row)
			rowID = row.ID
		}
	}
	if broadcaster != nil {
		broadcaster.BroadcastMessageCreated(channelID, events.MessageEventData{
			ID:           rowID,
			MsgID:        msgID,
			AuthorName:   "agent",
			Content:      content,
			IsBot:        true,
			IsProcessed:  true,
			TriggerMsgID: triggerMsgID,
			Forkable:     ref.SessionID != "" && ref.UUID != "",
			ContainerID:  containerID,
		})
	}
	return msgID
}

// StoreSystemNotice persists and broadcasts a system-generated notice (not
// tied to any triggering user message) in a channel, e.g. an OOM-kill
// notification from container.OOMWatcher. Either store or broadcaster may be
// nil. It returns the notice's msg_id.
func StoreSystemNotice(ctx context.Context, store db.Store, broadcaster events.Broadcaster, channelID, content string) string {
	return storeBotMessage(ctx, store, broadcaster, channelID, content, "")
}

// storeUserTaskPrompt inserts a scheduled task's prompt as a visible user
// message in the target channel/thread and broadcasts it, so the chat shows
// the prompt that kicked off the run the same way send_message/queue_message
// surface a user message. IsBot=false makes the FE render it as a user bubble.
// The row is inert: IsProcessed=true and IsTriggered=false (default) keep it
// out of the ClaimNextPending drain queue (which requires is_processed=0 AND
// is_triggered=1), so it can never be picked up and re-executed. Either store
// or broadcaster may be nil.
// taskPromptWithHeader puts a "task #N" line above a task's prompt, the way a
// prompt shortcut is sent as "#name" above its prompt, so the agent and the
// thread both see which task the run is for.
func taskPromptWithHeader(taskID int64, prompt string) string {
	return fmt.Sprintf("task #%d\n%s", taskID, prompt)
}

// scheduledTaskAuthorID authors a scheduled task's prompt.
const scheduledTaskAuthorID = "scheduled-task"

func storeUserTaskPrompt(ctx context.Context, store db.Store, broadcaster events.Broadcaster, channelID, content string) {
	storeUserPrompt(ctx, store, broadcaster, channelID, scheduledTaskAuthorID, "scheduled task", content)
}

// storeUserPrompt is storeUserTaskPrompt for any author. It returns the
// message's msg_id.
func storeUserPrompt(ctx context.Context, store db.Store, broadcaster events.Broadcaster, channelID, authorID, authorName, content string) string {
	msgID := generateMessageID()
	var rowID int64
	if store != nil {
		ch, err := store.GetChannel(ctx, channelID)
		if err == nil && ch != nil {
			row := &db.Message{
				ChatID:      ch.ID,
				ChannelID:   channelID,
				MsgID:       msgID,
				AuthorID:    authorID,
				AuthorName:  authorName,
				Content:     content,
				IsBot:       false,
				IsProcessed: true,
				CreatedAt:   time.Now().UTC(),
			}
			_ = store.InsertMessage(ctx, row)
			rowID = row.ID
		}
	}
	if broadcaster != nil {
		broadcaster.BroadcastMessageCreated(channelID, events.MessageEventData{
			ID:         rowID,
			MsgID:      msgID,
			AuthorID:   authorID,
			AuthorName: authorName,
			Content:    content,
			IsBot:      false,
		})
	}
	return msgID
}

// storeAgentEvent inserts an agent-event row (thinking, tool_use, tool_result)
// for a channel. The row is assigned a fresh chain_position atomically so
// reload-time renders place it after every prior row in the channel. The caller
// must supply the numeric chatID (Channel.ID) so this hot path doesn't issue a
// GetChannel per event. Errors are logged but never propagated — SSE broadcast
// happens regardless so the live UI is never blocked on DB writes.
func storeAgentEvent(ctx context.Context, store db.Store, chatID int64, channelID string, evt *db.Message, logFn func(msg string, args ...any)) {
	if store == nil || chatID == 0 {
		return
	}
	evt.ChatID = chatID
	evt.ChannelID = channelID
	if evt.CreatedAt.IsZero() {
		evt.CreatedAt = time.Now().UTC()
	}
	if err := store.InsertAgentEvent(ctx, evt); err != nil && logFn != nil {
		logFn("inserting agent event", "error", err, "kind", evt.Kind, "channel_id", channelID)
	}
}

// ToolImages keeps the images tools return, for the chat to show.
type ToolImages interface {
	// Save keeps a base64-encoded image of the channel and returns its name.
	Save(channelID, data string) (string, error)
	// Sweep deletes the images of channels that no longer exist.
	Sweep(ctx context.Context, exists func(ctx context.Context, channelID string) (bool, error)) error
}

// saveToolImages saves a tool result's images and returns their names. One
// that can't be saved is left out: the result still shows its text.
func saveToolImages(store ToolImages, channelID string, images []string, logger *slog.Logger) []string {
	if store == nil {
		return nil
	}
	var names []string
	for _, img := range images {
		name, err := store.Save(channelID, img)
		if err != nil {
			logger.Warn("saving tool image", "error", err, "channel_id", channelID)
			continue
		}
		names = append(names, name)
	}
	return names
}

// imageTags are the tags of a tool result's row with these images.
func imageTags(names []string) map[string]string {
	if len(names) == 0 {
		return nil
	}
	return map[string]string{db.TagImages: strings.Join(names, ",")}
}

// runContainer is the container a run's agent runs in, as the runner
// reports it (see agent.AgentRequest.OnContainer). The run's stream
// callbacks read it from the runner's goroutines.
type runContainer struct{ id atomic.Pointer[string] }

func (c *runContainer) set(id string) { c.id.Store(&id) }

// get is the container's id, or "" before the runner reported one.
func (c *runContainer) get() string {
	if p := c.id.Load(); p != nil {
		return *p
	}
	return ""
}

// formatMention formats a Discord mention for a user or role.
func formatMention(targetID, targetType string) string {
	if targetType == "role" {
		return fmt.Sprintf("Role <@&%s>", targetID)
	}
	return fmt.Sprintf("<@%s>", targetID)
}
