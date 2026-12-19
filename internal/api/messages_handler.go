package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/randutil"
)

type sendMessageRequest struct {
	ChannelID string `json:"channel_id"`
	Content   string `json:"content"`
	// FromChannelID is the channel an owner-token caller, such as an agent on
	// the host, sends from. Any other token's own channel takes its place.
	FromChannelID string `json:"from_channel_id,omitempty"`
	Mode          string `json:"mode,omitempty"`
	// Delivery says how the message meets an active run: "queue" (the
	// default) waits behind it, "add" goes into its running turn, "steer"
	// cancels it and runs next. "chosen" takes the composer's send mode
	// (desktop.send_mode), reading "steer" as "add": the send_message MCP tool
	// uses it, so another agent's message never stops the run it lands in.
	Delivery string `json:"delivery,omitempty"`
	// Interrupt is the older name for delivery "steer", still accepted.
	Interrupt bool `json:"interrupt,omitempty"`
	// DelaySeconds defers the message: the drain skips it until this many
	// seconds from now have elapsed. 0 (default) sends immediately. A positive
	// delay takes precedence over the delivery (a deferred message can't also
	// jump the queue). Set only via the delayed queue_message MCP path.
	DelaySeconds int `json:"delay_seconds,omitempty"`
}

// Message deliveries, see sendMessageRequest.Delivery.
const (
	deliveryQueue = "queue"
	deliveryAdd   = "add"
	deliverySteer = "steer"
	// deliveryChosen resolves to the composer's send mode, see chosenDelivery.
	deliveryChosen = "chosen"
)

// delivery resolves the request's delivery, reading interrupt as "steer".
// It returns false for an unknown delivery, or one that contradicts
// interrupt.
func (req *sendMessageRequest) delivery() (string, bool) {
	switch req.Delivery {
	case "":
		if req.Interrupt {
			return deliverySteer, true
		}
		return deliveryQueue, true
	case deliverySteer:
		return deliverySteer, true
	case deliveryQueue, deliveryAdd, deliveryChosen:
		return req.Delivery, !req.Interrupt
	}
	return "", false
}

// chosenDelivery is the delivery the composer's send mode (desktop.send_mode)
// picks for a message from another agent: "add" for add and steer, "queue"
// otherwise, including when the global config can't be loaded.
func (s *Server) chosenDelivery() string {
	if cfg := s.configs.merged("", ""); cfg != nil {
		switch cfg.Desktop.SendMode {
		case deliveryAdd, deliverySteer:
			return deliveryAdd
		}
	}
	return deliveryQueue
}

// queuedMessageResponse answers a delayed send with the queued message's id,
// which the agent can later pass to delete_queued_message.
type queuedMessageResponse struct {
	MsgID string `json:"msg_id"`
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	var req sendMessageRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.ChannelID == "" {
		http.Error(w, "channel_id is required", http.StatusBadRequest)
		return
	}
	if req.Content == "" {
		http.Error(w, "content is required", http.StatusBadRequest)
		return
	}
	delivery, ok := req.delivery()
	if !ok {
		http.Error(w, `delivery must be "queue", "add", "steer" or "chosen", and agree with interrupt`, http.StatusBadRequest)
		return
	}

	if delivery == deliveryChosen {
		delivery = s.chosenDelivery()
	}

	tags := s.originTags(r.Context(), req.FromChannelID, req.ChannelID)
	ctx := bot.WithMessageTags(r.Context(), tags)
	if p, ok := apiauth.PrincipalFrom(ctx); tags == nil && (!ok || p.Kind == apiauth.KindOwner) {
		ctx = bot.WithFromPerson(ctx)
	}

	// The orchestrator drops a message for a channel it can't find, so the
	// sender has to hear about it here.
	if s.msgHandler != nil && s.store != nil {
		ch, err := s.store.GetChannel(r.Context(), req.ChannelID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if ch == nil {
			http.Error(w, "channel not found", http.StatusNotFound)
			return
		}
	}

	// Route through the orchestrator when available. HandleIncomingMessage*
	// is now non-blocking after the InsertMessage step (the orchestrator
	// drains in its own goroutine), so we can call it on the request thread
	// and rely on the insert being persisted before this function returns.
	if s.msgHandler != nil {
		// Delayed mode: persist a deferred row the drain skips until the delay
		// elapses. Checked before the delivery — a scheduled follow-up can't also
		// jump the active run. Its id is picked here so the agent that queued
		// it can remove it before it runs.
		if req.DelaySeconds > 0 {
			notBefore := time.Now().Add(time.Duration(req.DelaySeconds) * time.Second).Unix()
			msgID := "ask-" + randutil.HexID(16)
			s.msgHandler.HandleIncomingMessageDelayed(context.WithoutCancel(ctx), req.ChannelID, "", msgID, req.Content, req.Mode, notBefore)
			writeHTTPJSON(w, http.StatusOK, queuedMessageResponse{MsgID: msgID}, s.logger)
			return
		}
		if delivery == deliveryAdd {
			s.msgHandler.HandleIncomingMessageAdded(context.WithoutCancel(ctx), req.ChannelID, "", req.Content, req.Mode)
		} else {
			s.enqueueMessage(ctx, req.ChannelID, req.Content, req.Mode, delivery == deliverySteer)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if !requireConfigured(w, s.messages, "message sending not configured") {
		return
	}

	if err := s.messages.PostMessage(r.Context(), req.ChannelID, bot.WithOriginLabel(req.Content, tags)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// originTags returns the tags naming the channel a message to target came
// from, or nil when it was sent from target itself or from no channel, as the
// app sends the user's. fromChannelID is what an owner-token caller says it
// sends from; any other token's own channel takes its place, so an agent
// can't pass a message off as another channel's. The name and prompt are
// extras: without them the channel id still lets the agent reply.
func (s *Server) originTags(ctx context.Context, fromChannelID, target string) map[string]string {
	from := fromChannelID
	if p, ok := apiauth.PrincipalFrom(ctx); ok && p.Kind != apiauth.KindOwner {
		from = p.ChannelID
	}
	if from == "" || from == target {
		return nil
	}
	tags := map[string]string{bot.TagOriginChannel: from}
	if s.store == nil {
		return tags
	}
	if ch, err := s.store.GetChannel(ctx, from); err == nil && ch != nil && ch.Name != "" {
		tags[bot.TagOriginChannelName] = ch.Name
	}
	if id, err := s.store.LatestPromptRowID(ctx, from); err == nil && id > 0 {
		tags[bot.TagOriginMessage] = strconv.FormatInt(id, 10)
	}
	return tags
}

// enqueueMessage queues content for channelID's agent. With interrupt, it
// jumps the queue and cancels the active run.
func (s *Server) enqueueMessage(ctx context.Context, channelID, content, mode string, interrupt bool) {
	// Interrupt mode: ORDER MATTERS. The new (priority-bumped) row must be
	// inserted BEFORE we cancel the active run — otherwise the cancelled
	// run's drain loop can re-claim an older queued row in the window
	// between cancel and insert, processing it ahead of the interrupt.
	// Queued rows are preserved; markTriggerProcessed only marks the
	// cancelled trigger itself.
	if interrupt && s.runCanceller != nil {
		prio := 0
		if s.store != nil {
			if p, err := s.store.MaxQueuedPriority(ctx, channelID); err == nil {
				prio = p + 1
			}
		}
		s.msgHandler.HandleIncomingMessageWithPriority(context.WithoutCancel(ctx), channelID, "", content, mode, prio)
		s.runCanceller.CancelActiveRun(channelID)
		return
	}
	s.msgHandler.HandleIncomingMessage(context.WithoutCancel(ctx), channelID, "", content, mode)
}

// WakeChannel posts content to channelID as a message its agent answers, as
// the monitor manager does when a watch script ends. With interrupt, the
// message cancels the active run instead of waiting behind it.
func (s *Server) WakeChannel(ctx context.Context, channelID, content string, interrupt bool) {
	if s.msgHandler == nil {
		s.logger.Warn("cannot wake channel: message handler not configured", "channel_id", channelID)
		return
	}
	s.enqueueMessage(ctx, channelID, content, "", interrupt)
}

// PublishChannelEvent broadcasts a channel event to the UI.
func (s *Server) PublishChannelEvent(channelID, eventType string, data any) {
	if s.eventsHub == nil {
		return
	}
	s.eventsHub.Broadcast(Event{Type: eventType, ChannelID: channelID, Data: data})
}

func (s *Server) handleDeleteQueuedMessage(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "message deletion not configured") {
		return
	}

	msgID := r.PathValue("id")
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" {
		http.Error(w, "channel_id is required", http.StatusBadRequest)
		return
	}

	deleted, err := s.store.DeleteQueuedMessage(r.Context(), channelID, msgID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !deleted {
		http.Error(w, "not found or not deletable", http.StatusNotFound)
		return
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastMessageDeleted(channelID, events.MessageDeletedData{MsgID: msgID})
	}
	if s.queuedEditor != nil {
		s.queuedEditor.SyncHeldQuickReplies(channelID)
	}
	w.WriteHeader(http.StatusNoContent)
}

type reorderQueuedRequest struct {
	Order []string `json:"order"`
}

// handleReorderQueuedMessages rewrites the channel's queued-message priorities
// to match the given msg_id order (first = highest priority), so a user can
// drag-reorder the pending queue.
func (s *Server) handleReorderQueuedMessages(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "queued message reorder not configured") {
		return
	}

	channelID := r.PathValue("id")
	var req reorderQueuedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := s.store.ReorderQueuedMessages(r.Context(), channelID, req.Order); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSteerQueuedMessage promotes one queued message to the front of the
// channel's queue and stops the active run so the agent picks it up now
// instead of when the current turn finishes. It is the per-row equivalent of
// the composer's interrupt mode: the cancelled run's session is resumed on the
// next turn, so steering redirects the work rather than discarding it. A
// message already added to the running turn but not yet read is steered the
// same way: the process keeps it through the stop and starts a turn for it.
//
// Promote-then-cancel, in that order, for the same reason the interrupt branch
// does it: cancelling first leaves a window where the dying run's drain can
// claim an older row ahead of the steered one.
func (s *Server) handleSteerQueuedMessage(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "queued message steering not configured") {
		return
	}

	channelID := r.PathValue("id")
	msgID := r.PathValue("msg_id")

	steered, err := s.store.SteerQueuedMessage(r.Context(), channelID, msgID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !steered {
		http.Error(w, "not found or already running", http.StatusNotFound)
		return
	}

	if s.runCanceller != nil {
		s.runCanceller.CancelActiveRun(channelID)
	}
	w.WriteHeader(http.StatusNoContent)
}

const defaultMessageLimit = 50

// maxMessageLimit is the upper bound for the limit query parameter.
const maxMessageLimit = 200

type messageResponse struct {
	ID          int64  `json:"id"`
	ChannelID   string `json:"channel_id"`
	MsgID       string `json:"msg_id"`
	AuthorID    string `json:"author_id"`
	AuthorName  string `json:"author_name"`
	Content     string `json:"content"`
	IsBot       bool   `json:"is_bot"`
	IsProcessed bool   `json:"is_processed"`
	// IsRunning is set on the queued row a chat run has claimed; the FE uses
	// it to tell that row from ones still waiting (e.g. behind a task run).
	IsRunning bool `json:"is_running,omitempty"`
	// Adding is set on a queued row written into the running turn of the
	// channel's live session, still waiting for the agent to take it in.
	Adding bool `json:"adding,omitempty"`
	// QuickReply is the short answer Claude Code gave the row while it
	// waited to be taken into the running turn.
	QuickReply string `json:"quick_reply,omitempty"`
	// QuickReplyAt is when the quick reply arrived.
	QuickReplyAt *time.Time `json:"quick_reply_at,omitempty"`
	Priority     int        `json:"priority,omitempty"`
	TriggerMsgID string     `json:"trigger_msg_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	// Tags are the message's key/value facts, such as the channel it was sent from.
	Tags map[string]string `json:"tags,omitempty"`
	// NotBefore is the unix-seconds timestamp a delayed message becomes eligible
	// to run; 0/omitted for immediate messages. The FE renders a live countdown
	// from it while it is still in the future.
	NotBefore int64 `json:"not_before,omitempty"`
	// EditHoldUntil is set while the user edits this queued message: the
	// unix-seconds end of the hold keeping it (and the queue behind it) from
	// starting.
	EditHoldUntil int64 `json:"edit_hold_until,omitempty"`
	// Forkable is set on an agent reply the conversation can be forked at.
	Forkable bool `json:"forkable,omitempty"`
	// ContainerID is the container the agent run that wrote the message ran
	// in: a path in it names a file there.
	ContainerID string `json:"container_id,omitempty"`
}

type messagesListResponse struct {
	Messages   []messageResponse `json:"messages"`
	NextCursor *int64            `json:"next_cursor"`
}

func toMessageResponse(m *db.Message) messageResponse {
	return messageResponse{
		ID:            m.ID,
		ChannelID:     m.ChannelID,
		MsgID:         m.MsgID,
		AuthorID:      m.AuthorID,
		AuthorName:    m.AuthorName,
		Content:       m.Content,
		IsBot:         m.IsBot,
		IsProcessed:   m.IsProcessed,
		Tags:          m.Tags,
		IsRunning:     m.IsRunning,
		Adding:        m.AddUUID != "",
		QuickReply:    m.QuickReply,
		QuickReplyAt:  m.QuickReplyAt,
		Priority:      m.Priority,
		TriggerMsgID:  m.TriggerMsgID,
		CreatedAt:     m.CreatedAt,
		NotBefore:     m.NotBefore,
		EditHoldUntil: m.EditHoldUntil,
		Forkable:      m.Forkable,
		ContainerID:   m.ContainerID,
	}
}

func toSearchMessageResponse(m *db.Message) searchMessageResponse {
	return searchMessageResponse{
		ID:         m.ID,
		ChannelID:  m.ChannelID,
		AuthorName: m.AuthorName,
		Content:    m.Content,
		IsBot:      m.IsBot,
		CreatedAt:  m.CreatedAt,
	}
}

// composerHistoryResponse carries the user-typed message contents backing the
// composer's ArrowUp history, chronological (oldest first).
type composerHistoryResponse struct {
	Messages []string `json:"messages"`
}

// handleComposerHistory returns the channel's recent user-sent chat message
// contents, independent of timeline pagination — the composer's ArrowUp
// history would otherwise only see the first loaded page.
func (s *Server) handleComposerHistory(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "message listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}

	msgs, err := s.store.ListUserMessageContents(r.Context(), channelID, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if msgs == nil {
		msgs = []string{}
	}
	writeHTTPJSON(w, http.StatusOK, composerHistoryResponse{Messages: msgs}, s.logger)
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "message listing not configured") {
		return
	}

	channelID := r.PathValue("id")

	// "around" mode: return messages centered around a specific message ID.
	aroundID, ok := parseQueryInt64(w, r, "around")
	if !ok {
		return
	}
	if aroundID > 0 {
		limit, ok := parseQueryInt(w, r, "limit", defaultMessageLimit, maxMessageLimit)
		if !ok {
			return
		}
		msgs, err := s.store.GetMessagesAround(r.Context(), channelID, aroundID, limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp := messagesListResponse{Messages: make([]messageResponse, 0, len(msgs))}
		for _, m := range msgs {
			resp.Messages = append(resp.Messages, toMessageResponse(m))
		}
		writeHTTPJSON(w, http.StatusOK, resp, s.logger)
		return
	}

	limit, ok2 := parseQueryInt(w, r, "limit", defaultMessageLimit, maxMessageLimit)
	if !ok2 {
		return
	}

	cursor, ok2 := parseQueryInt64(w, r, "cursor")
	if !ok2 {
		return
	}

	msgs, err := s.store.GetMessagesCursor(r.Context(), channelID, cursor, limit+1)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := messagesListResponse{
		Messages: make([]messageResponse, 0, len(msgs)),
	}

	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}

	for _, m := range msgs {
		resp.Messages = append(resp.Messages, toMessageResponse(m))
	}

	if hasMore {
		last := msgs[len(msgs)-1].ID
		resp.NextCursor = &last
	}

	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

type queuedMessagesResponse struct {
	Messages []messageResponse `json:"messages"`
}

// handleListQueuedMessages returns the canonical, backend-ordered list of
// unprocessed user messages for a channel (kind='message', is_bot=0,
// is_processed=0) sorted by priority DESC, id ASC. The FE uses this list to
// render the "processing" / "queued" labels independently of how many pages of
// chat history are currently loaded.
func (s *Server) handleListQueuedMessages(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "queued message listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	msgs, err := s.store.ListQueuedUserMessages(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := queuedMessagesResponse{Messages: make([]messageResponse, 0, len(msgs))}
	for _, m := range msgs {
		resp.Messages = append(resp.Messages, toMessageResponse(m))
	}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

const defaultSearchLimit = 20
const maxSearchLimit = 50

type searchMessageResponse struct {
	ID         int64     `json:"id"`
	ChannelID  string    `json:"channel_id"`
	AuthorName string    `json:"author_name"`
	Content    string    `json:"content"`
	IsBot      bool      `json:"is_bot"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Server) handleSearchMessages(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "message search not configured") {
		return
	}

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Error(w, "q is required", http.StatusBadRequest)
		return
	}

	limit, ok := parseQueryInt(w, r, "limit", defaultSearchLimit, maxSearchLimit)
	if !ok {
		return
	}

	msgs, err := s.store.SearchMessages(r.Context(), q, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	results := make([]searchMessageResponse, 0, len(msgs))
	for _, m := range msgs {
		results = append(results, toSearchMessageResponse(m))
	}

	writeHTTPJSON(w, http.StatusOK, results, s.logger)
}

const defaultChannelSearchLimit = 500
const maxChannelSearchLimit = 1000

// channelSearchResponse lists the ids of a channel's matching messages, newest
// first. Ids are all the chat's find bar needs: it steps through them and
// scrolls each into view, paging older messages in as it goes.
type channelSearchResponse struct {
	IDs []int64 `json:"ids"`
}

func (s *Server) handleSearchChannelMessages(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "message search not configured") {
		return
	}

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Error(w, "q is required", http.StatusBadRequest)
		return
	}

	limit, ok := parseQueryInt(w, r, "limit", defaultChannelSearchLimit, maxChannelSearchLimit)
	if !ok {
		return
	}

	author := db.MessageAuthor(r.URL.Query().Get("from"))
	if !db.ValidAuthor(author) {
		http.Error(w, "from must be user or agent", http.StatusBadRequest)
		return
	}

	ids, err := s.store.SearchChannelMessages(r.Context(), r.PathValue("id"), q, author, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ids == nil {
		ids = []int64{}
	}

	writeHTTPJSON(w, http.StatusOK, channelSearchResponse{IDs: ids}, s.logger)
}
