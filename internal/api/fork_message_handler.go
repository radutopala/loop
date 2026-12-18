package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/transcript"
)

// errNotForkable is why a message can't be forked at; it's the 409 body.
var errNotForkable = errors.New("this message can't be forked at: its place in the session's transcript isn't known")

// handleForkAtMessage creates a thread that continues a channel's or
// thread's conversation from one of its messages, like handleForkThread but
// cut there: the new thread's first run resumes the session as it was at
// that point. At an agent reply the fork keeps the reply. At a user message
// it starts just before it, and the message comes back as the response's
// prompt for the composer to offer again. A top-level channel's fork is a
// thread of its own; a thread's is a sibling.
func (s *Server) handleForkAtMessage(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	if !requireConfigured(w, s.threads, "thread creation not configured") {
		return
	}
	ctx := r.Context()
	channelID, msgID := r.PathValue("id"), r.PathValue("msgId")

	src, err := s.store.GetChannel(ctx, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A hidden learn or explain thread is as good as missing, as in
	// handleForkThread.
	if src == nil || db.IsHiddenKind(src.Kind) {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}
	msg, err := s.store.GetChatMessage(ctx, channelID, msgID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if msg == nil {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	// A side chat's fork is placed as one of the channel or thread it is a
	// side chat of.
	if src.Kind == db.ChannelKindSide {
		base, err := s.store.GetChannel(ctx, src.ParentID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if base == nil {
			http.Error(w, "channel not found", http.StatusNotFound)
			return
		}
		src = base
	}

	if src.Worktree && src.ParentID != "" {
		at, err := s.forkPointAt(ctx, src.DirPath, msg)
		if !writeForkPointError(w, err) {
			s.forkWorktreeThread(w, r, src, forkedFrom(at, src, msg))
		}
		return
	}

	// The fork's parent is the source's parent, or the source itself when
	// it's a top-level channel. Its transcripts are under the parent's
	// project dir.
	parentID := src.ParentID
	if parentID == "" {
		parentID = src.ChannelID
	}
	parent, err := s.store.GetChannel(ctx, parentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if parent == nil || parent.DirPath == "" {
		http.Error(w, "parent project channel not found", http.StatusInternalServerError)
		return
	}
	at, err := s.forkPointAt(ctx, parent.DirPath, msg)
	if writeForkPointError(w, err) {
		return
	}
	at = forkedFrom(at, src, msg)

	newID, err := s.threads.CreateThread(ctx, parentID, src.Name+" (fork)", "", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.placeFork(ctx, newID, parent); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.giveForkSession(ctx, newID, at, parent.DirPath, parent.DirPath); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelCreated(parentID, newID)
	}
	writeHTTPJSON(w, http.StatusCreated, forkThreadResponse{ThreadID: newID, Prompt: at.Prompt}, s.logger)
}

// writeForkPointError writes forkPointAt's error, if any, and reports
// whether it did.
func writeForkPointError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNotForkable):
		http.Error(w, errNotForkable.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
	return true
}

// forkPointAt returns where a fork at msg picks up, reading transcripts
// under projectDir. An agent reply resumes at its own transcript entry. A
// user message resumes at the entry before its prompt, and starts fresh
// when the prompt opens the session. Its prompt's entry is recorded on it
// once its run ends; a message without one is located from the first reply
// to it that has one, walking that reply's transcript back to the prompt.
func (s *Server) forkPointAt(ctx context.Context, projectDir string, msg *db.Message) (forkPoint, error) {
	if msg.IsBot {
		if !msg.Forkable {
			return forkPoint{}, errNotForkable
		}
		return forkPoint{SessionID: msg.SessionID, ResumeAt: msg.TranscriptUUID}, nil
	}
	from := msg
	if !msg.Forkable {
		reply, err := s.store.FirstForkableReply(ctx, msg.ChannelID, msg.MsgID)
		if err != nil {
			return forkPoint{}, err
		}
		if reply == nil {
			return forkPoint{}, errNotForkable
		}
		from = reply
	}
	entries, _, err := s.readTranscript(projectDir, from.SessionID)
	if err != nil {
		return forkPoint{}, errNotForkable
	}
	prompt, ok := transcript.PromptOf(entries, from.TranscriptUUID)
	if !ok {
		return forkPoint{}, errNotForkable
	}
	at := forkPoint{ResumeAt: prompt.ParentUUID, Prompt: msg.Content}
	if prompt.ParentUUID != "" {
		at.SessionID = from.SessionID
	}
	return at, nil
}

// forkedFrom returns at, forked at msg in src, for the fork's chat to link
// back to. A side chat's message is linked as its base channel only: the
// side chat has no place in the sidebar to go to.
func forkedFrom(at forkPoint, src *db.Channel, msg *db.Message) forkPoint {
	at.From = src
	if msg.ChannelID == src.ChannelID {
		at.FromMsgID = msg.ID
	}
	return at
}

type rewindResponse struct {
	// Deferred reports that a run is in progress and the rewind waits for
	// its end.
	Deferred bool `json:"deferred"`
	// Prompt is a rewound-to user message's text, for the composer to offer
	// again.
	Prompt string `json:"prompt,omitempty"`
}

// handleRewindAtMessage rewinds a channel's or thread's conversation to one
// of its messages, in place: its next run resumes the session as it was at
// that point, cut as handleForkAtMessage cuts a fork, so the agent no longer
// remembers what came after. The session is forked rather than cut in place,
// so its transcript keeps everything and stays resumable from the Sessions
// panel. The chat keeps its messages; a rewind row marks where it happened.
// Rewinding to a user message starts just before it and returns its text,
// as a fork does.
func (s *Server) handleRewindAtMessage(w http.ResponseWriter, r *http.Request) {
	if s.sessionSwitcher == nil {
		http.Error(w, "session switching not configured", http.StatusNotImplemented)
		return
	}
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	ctx := r.Context()
	channelID, msgID := r.PathValue("id"), r.PathValue("msgId")

	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ch == nil || db.IsHiddenKind(ch.Kind) {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}
	if ch.DirPath == "" {
		http.Error(w, "channel has no project directory", http.StatusBadRequest)
		return
	}
	msg, err := s.store.GetChatMessage(ctx, channelID, msgID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if msg == nil {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	at, err := s.forkPointAt(ctx, ch.DirPath, msg)
	if writeForkPointError(w, err) {
		return
	}
	deferred, err := s.sessionSwitcher.RewindSession(ctx, channelID, at.SessionID, at.ResumeAt)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The marker is only for the chat to show; the rewind stands without it.
	if err := s.store.InsertAgentEvent(ctx, &db.Message{
		ChatID:    ch.ID,
		ChannelID: channelID,
		Kind:      db.MessageKindRewind,
		Content:   msg.MsgID,
		// The session the channel held before, to find the conversation as
		// it was. A run in progress may still move it on before it ends.
		SessionID: ch.SessionID,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		s.logger.Warn("recording the rewind in the chat", "error", err, "channel_id", channelID)
	}
	writeHTTPJSON(w, http.StatusOK, rewindResponse{Deferred: deferred, Prompt: at.Prompt}, s.logger)
}
