package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/randutil"
	"github.com/radutopala/loop/internal/transcript"
)

type createThreadRequest struct {
	ChannelID string `json:"channel_id"`
	Name      string `json:"name"`
	AuthorID  string `json:"author_id"`
	Message   string `json:"message"`
	SessionID string `json:"session_id"`
	// FromChannelID is the channel an owner-token caller, such as an agent on
	// the host, creates the thread from. Any other token's own channel takes
	// its place. The thread's first message carries it as its origin.
	FromChannelID string `json:"from_channel_id,omitempty"`
}

type createThreadResponse struct {
	ThreadID string `json:"thread_id"`
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.threads, "thread creation not configured") {
		return
	}

	var req createThreadRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.ChannelID == "" {
		http.Error(w, "channel_id is required", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}

	// When msgHandler is set, skip storing the message in CreateThread —
	// HandleThreadCreated will store it as a user message instead.
	tags := s.threadOriginTags(r.Context(), req.FromChannelID)
	msg := bot.WithOriginLabel(req.Message, tags)
	if s.msgHandler != nil {
		msg = ""
	}

	threadID, err := s.threads.CreateThread(r.Context(), req.ChannelID, req.Name, req.AuthorID, msg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cleanSessionID := filepath.Base(req.SessionID)
	if cleanSessionID != "" && cleanSessionID != "." && cleanSessionID != ".." && s.store != nil {
		if err := s.store.UpdateSessionID(r.Context(), threadID, cleanSessionID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Import conversation history from the session JSONL file.
		s.importSessionMessages(r.Context(), req.ChannelID, threadID, cleanSessionID)
	} else if err := s.ownInheritedSession(r.Context(), threadID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelCreated(req.ChannelID, threadID)
	}

	s.startThread(r.Context(), threadID, req.AuthorID, req.Message, tags)

	writeHTTPJSON(w, http.StatusCreated, createThreadResponse{ThreadID: threadID}, s.logger)
}

// ownInheritedSession gives new thread threadID its own copy of the parent's
// session it inherited, before its first run, so it never writes into the
// parent's conversation. A failed copy keeps the inherited id: the thread's
// first run then forks it instead.
func (s *Server) ownInheritedSession(ctx context.Context, threadID string) error {
	if s.store == nil {
		return nil
	}
	ch, err := s.store.GetChannel(ctx, threadID)
	if err != nil {
		return err
	}
	if ch == nil || ch.SessionID == "" {
		return nil
	}
	sessionID, err := s.forker.Fork(ch.DirPath, ch.SessionID, ch.DirPath, "")
	if err != nil {
		s.logger.Warn("copying the parent's session; the first run forks it", "thread_id", threadID, "session_id", ch.SessionID, "error", err)
		return nil
	}
	return s.store.UpdateSessionID(ctx, threadID, sessionID)
}

// threadOriginTags returns the origin tags for the first message of a thread
// created from fromChannelID, as originTags works them out. A new thread is
// never the channel it's created from, so any caller's channel counts,
// its parent's too.
func (s *Server) threadOriginTags(ctx context.Context, fromChannelID string) map[string]string {
	return s.originTags(ctx, fromChannelID, "")
}

// startThread hands a new thread's first message, carrying tags, to the
// orchestrator, which runs the thread's agent on it.
func (s *Server) startThread(ctx context.Context, threadID, authorID, message string, tags map[string]string) {
	if s.msgHandler == nil || message == "" {
		return
	}
	go s.msgHandler.HandleThreadCreated(bot.WithMessageTags(context.WithoutCancel(ctx), tags), threadID, authorID, message)
}

func (s *Server) handleDeleteThread(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.threads, "thread deletion not configured") ||
		!requireConfigured(w, s.store, "thread deletion not configured") {
		return
	}

	threadID := r.PathValue("id")
	if err := s.deleteThread(r.Context(), threadID); err != nil {
		if errors.Is(err, ErrChannelLocked) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteThread deletes threadID, and everything under it (its task
// threads, forks, side chats and hidden threads), through s.threads, cleans
// up their containers, stops the runs of the hidden threads and removes
// their MCP configs unless the parent channel's project keeps them, then
// tells the app windows it's gone. They're noted first, while they still
// exist to find.
func (s *Server) deleteThread(ctx context.Context, threadID string) error {
	thread, err := s.store.GetChannel(ctx, threadID)
	if err != nil {
		s.logger.Warn("thread cleanup: looking up thread", "thread_id", threadID, "error", err)
	}
	threads, hidden := s.subtree(ctx, threadID)
	if err := s.threads.DeleteThread(ctx, threadID); err != nil {
		return err
	}
	s.cleanupChannelContainers(ctx, threadID)
	for _, t := range threads {
		s.cleanupChannelContainers(ctx, t.ChannelID)
	}
	s.stopHiddenThreads(ctx, hidden)
	s.sweepLive(ctx)
	if thread != nil {
		s.removeMCPConfigs(s.threadOwner(ctx, thread), append(append([]*db.Channel{thread}, threads...), hidden...))
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelDeleted(threadID)
		for _, t := range threads {
			s.eventsHub.BroadcastChannelDeleted(t.ChannelID)
		}
	}
	return nil
}

// threadOwner returns the parent channel of thread, whose project config
// decides keep_mcp_configs (a worktree thread's DirPath is the worktree, not
// the project). A failed lookup falls back to the thread itself.
func (s *Server) threadOwner(ctx context.Context, thread *db.Channel) *db.Channel {
	parent, err := s.store.GetChannel(ctx, thread.ParentID)
	if err != nil {
		s.logger.Warn("thread cleanup: looking up parent channel", "thread_id", thread.ChannelID, "error", err)
	}
	if parent == nil {
		return thread
	}
	return parent
}

// importSessionMessages parses a Claude Code session JSONL file and inserts
// user prompts and assistant text responses as messages in the thread. The
// transcript is looked up under the parent channel's project dir.
func (s *Server) importSessionMessages(ctx context.Context, parentChannelID, threadID, sessionID string) {
	if _, ok := transcript.CleanSessionID(sessionID); !ok || s.store == nil || s.sys == nil {
		return
	}

	// Look up the parent channel to find the project dir.
	parent, err := s.store.GetChannel(ctx, parentChannelID)
	if err != nil || parent == nil || parent.DirPath == "" {
		return
	}
	s.importSessionMessagesFrom(ctx, parent.DirPath, threadID, sessionID)
}

// importSessionMessagesFrom is importSessionMessages for a transcript under
// projectDir, e.g. a worktree's, whose transcripts live apart from the
// parent channel's.
func (s *Server) importSessionMessagesFrom(ctx context.Context, projectDir, threadID, sessionID string) {
	if _, ok := transcript.CleanSessionID(sessionID); !ok || s.store == nil || s.sys == nil {
		return
	}

	// Look up the thread to get its numeric chat_id.
	thread, err := s.store.GetChannel(ctx, threadID)
	if err != nil || thread == nil {
		return
	}

	entries, lines, err := s.readTranscript(projectDir, sessionID)
	if err != nil {
		return
	}
	baseTime := time.Now().Add(-time.Duration(lines) * time.Second) // sequential timestamps
	for _, entry := range entries {
		var text string
		var isBot bool
		switch entry.Type {
		case "assistant":
			text = extractTextBlocks(entry.Message.Content)
			isBot = true
		case "user":
			// Only import prompts (plain string), not tool_result arrays.
			var ok bool
			if text, ok = entry.Prompt(); !ok {
				continue
			}
		default:
			continue
		}

		if text == "" {
			continue
		}

		createdAt := baseTime.Add(time.Duration(entry.Line) * time.Second)
		if entry.Timestamp != "" {
			if t, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
				createdAt = t
			}
		}

		authorName := "user"
		if isBot {
			authorName = "agent"
		}

		msg := &db.Message{
			ChatID:      thread.ID,
			ChannelID:   threadID,
			MsgID:       "import-" + randutil.HexID(8),
			AuthorName:  authorName,
			Content:     text,
			IsBot:       isBot,
			IsProcessed: true, // all imported messages are historical
			CreatedAt:   createdAt,
			// Where the message sits in the session, to fork at it.
			SessionID:      sessionID,
			TranscriptUUID: entry.UUID,
		}
		if err := s.store.InsertMessage(ctx, msg); err != nil {
			s.logger.Warn("import session message failed", "error", err, "thread_id", threadID)
			return
		}
	}
}

// readTranscript parses session sessionID's transcript, kept under the
// project dir Claude Code uses for projectDir. It returns the entries that
// parse and the transcript's line count; lines that don't parse are skipped.
func (s *Server) readTranscript(projectDir, sessionID string) ([]transcript.Entry, int, error) {
	home, err := s.sys.UserHomeDir()
	if err != nil {
		return nil, 0, err
	}
	path, err := transcript.Path(home, projectDir, sessionID)
	if err != nil {
		return nil, 0, err
	}
	f, err := s.sys.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	entries, lines := transcript.Parse(data)
	return entries, lines, nil
}

type forkThreadResponse struct {
	ThreadID     string `json:"thread_id"`
	WorktreePath string `json:"worktree_path,omitempty"`
	// Prompt is the message a fork at a user message starts before, for
	// the composer to offer again.
	Prompt string `json:"prompt,omitempty"`
}

// forkPoint is where a fork picks up its source's conversation.
type forkPoint struct {
	// SessionID is the session the fork continues; "" starts it fresh.
	SessionID string
	// ResumeAt is the transcript entry the fork keeps the session up to;
	// "" keeps all of it.
	ResumeAt string
	// Prompt is returned to the caller as forkThreadResponse.Prompt.
	Prompt string
	// From is the channel or thread forked, and FromMsgID the id of the
	// message in it forked at (0 for a whole thread), for the fork's chat
	// to show where it came from.
	From      *db.Channel
	FromMsgID int64
}

// handleForkThread creates a sibling of the given thread that continues its
// conversation: the new thread gets its own copy of the source's Claude
// session under a new id (history imported for display) — a "branch this
// conversation" for threads. For WORKTREE threads it additionally creates a new git worktree
// branched from the source worktree's branch, so the fork continues from the
// source's committed code state; base_branch is set to the source's branch so
// the fork's diff shows its own delta.
func (s *Server) handleForkThread(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	if !requireConfigured(w, s.threads, "thread creation not configured") {
		return
	}
	threadID := r.PathValue("id")

	src, err := s.store.GetChannel(r.Context(), threadID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A hidden learn or explain thread is as good as missing: forking it
	// would surface its session as a visible thread.
	if src == nil || src.ParentID == "" || db.IsUnlistedKind(src.Kind) {
		http.Error(w, "thread not found", http.StatusBadRequest)
		return
	}

	at := forkPoint{SessionID: src.SessionID, From: src}
	if src.Worktree {
		s.forkWorktreeThread(w, r, src, at)
		return
	}

	parent, err := s.store.GetChannel(r.Context(), src.ParentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if parent == nil {
		http.Error(w, "parent channel not found", http.StatusInternalServerError)
		return
	}
	newID, err := s.threads.CreateThread(r.Context(), src.ParentID, src.Name+" (fork)", "", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.placeFork(r.Context(), newID, parent); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.giveForkSession(r.Context(), newID, at, parent.DirPath, parent.DirPath); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelCreated(src.ParentID, newID)
	}
	writeHTTPJSON(w, http.StatusCreated, forkThreadResponse{ThreadID: newID}, s.logger)
}

// giveForkSession gives fork threadID its own copy of session at (see
// copyThreadSession), with its history imported for display.
func (s *Server) giveForkSession(ctx context.Context, threadID string, at forkPoint, srcDir, dstDir string) error {
	sessionID := s.copyThreadSession(threadID, at, srcDir, dstDir)
	if err := s.store.UpdateSessionID(ctx, threadID, sessionID); err != nil {
		return err
	}
	s.importSessionMessagesFrom(ctx, dstDir, threadID, sessionID)
	s.markFork(ctx, threadID, at)
	return nil
}

// markFork records in fork threadID's chat, after its imported history,
// where it was forked from. It's only for the chat to show; the fork
// stands without it.
func (s *Server) markFork(ctx context.Context, threadID string, at forkPoint) {
	thread, err := s.store.GetChannel(ctx, threadID)
	if err != nil || thread == nil {
		s.logger.Warn("recording the fork in the chat", "error", err, "channel_id", threadID)
		return
	}
	tags := map[string]string{
		bot.TagOriginChannel:     at.From.ChannelID,
		bot.TagOriginChannelName: at.From.Name,
	}
	if at.FromMsgID > 0 {
		tags[bot.TagOriginMessage] = strconv.FormatInt(at.FromMsgID, 10)
	}
	if err := s.store.InsertAgentEvent(ctx, &db.Message{
		ChatID:    thread.ID,
		ChannelID: threadID,
		Kind:      db.MessageKindFork,
		SessionID: at.SessionID,
		Tags:      tags,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		s.logger.Warn("recording the fork in the chat", "error", err, "channel_id", threadID)
	}
}

// giveParentSession gives new thread ch in dstDir, a worktree, its own
// copy of parent's session (see copyThreadSession) in place of the id it
// inherited, so it continues the parent's conversation without writing into
// it.
func (s *Server) giveParentSession(ctx context.Context, ch *db.Channel, parent *db.Channel, dstDir string) error {
	sessionID := s.copyThreadSession(ch.ChannelID, forkPoint{SessionID: parent.SessionID}, parent.DirPath, dstDir)
	if sessionID == ch.SessionID {
		return nil
	}
	return s.store.UpdateSessionID(ctx, ch.ChannelID, sessionID)
}

// copyThreadSession copies session at from srcDir's project to dstDir's
// under a new id, cut where at says, and returns the new id for new thread
// threadID. It replaces the session the thread inherited from its parent,
// whose transcript may not be in dstDir's project: no session, or one that
// can't be copied, returns "" so the thread starts fresh.
func (s *Server) copyThreadSession(threadID string, at forkPoint, srcDir, dstDir string) string {
	if at.SessionID == "" {
		return ""
	}
	sessionID, err := s.forker.Fork(srcDir, at.SessionID, dstDir, at.ResumeAt)
	if err != nil {
		s.logger.Warn("session transcript unavailable; starting thread fresh",
			"thread_id", threadID, "session_id", at.SessionID, "error", err)
		return ""
	}
	return sessionID
}

// placeFork keeps the fork threadID next to its source, under parent.
// CreateThread files a thread whose parent is itself a thread (a task
// under a worktree thread) under the top-level channel instead, with that
// channel's dir and session: the fork would then run where the source's
// transcript isn't, and start fresh.
func (s *Server) placeFork(ctx context.Context, threadID string, parent *db.Channel) error {
	ch, err := s.store.GetChannel(ctx, threadID)
	if err != nil {
		return err
	}
	if ch == nil {
		return errors.New("failed to get created thread")
	}
	if ch.ParentID == parent.ChannelID {
		return nil
	}
	ch.ParentID, ch.DirPath, ch.SessionID = parent.ChannelID, parent.DirPath, parent.SessionID
	return s.store.UpsertChannel(ctx, ch)
}

// forkWorktreeThread is the worktree-thread arm of handleForkThread and
// handleForkAtMessage: new worktree branched from what the SOURCE worktree
// has checked out (its branch, or its commit when detached), new thread
// continuing the source's conversation from at. The source's transcript
// lives under its own worktree's project dir, not the parent channel's, so
// that's where it's copied and imported from.
func (s *Server) forkWorktreeThread(w http.ResponseWriter, r *http.Request, src *db.Channel, at forkPoint) {
	parent, err := s.store.GetChannel(r.Context(), src.ParentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if parent == nil || parent.DirPath == "" {
		http.Error(w, "parent project channel not found", http.StatusInternalServerError)
		return
	}

	// Fork from whatever the source has checked out, not from
	// worktree/<dir basename>: its branch is often renamed.
	srcBranch, err := s.worktreeCreator.HeadRef(r.Context(), src.DirPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name := "wt-" + randutil.HexID(4)
	result, err := s.worktreeCreator.Create(r.Context(), parent.DirPath, srcBranch, name, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	newID, err := s.threads.CreateThread(r.Context(), src.ParentID, name+" (fork of "+srcBranch+")", "", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ch, err := s.store.GetChannel(r.Context(), newID)
	if err != nil || ch == nil {
		http.Error(w, "failed to get created thread", http.StatusInternalServerError)
		return
	}
	// Next to its source, see placeFork.
	ch.ParentID = parent.ChannelID
	ch.DirPath = result.WorktreePath
	ch.Worktree = true
	ch.BaseBranch = srcBranch
	if err := s.store.UpsertChannel(r.Context(), ch); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.giveForkSession(r.Context(), newID, at, src.DirPath, result.WorktreePath); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelCreated(src.ParentID, newID)
	}
	writeHTTPJSON(w, http.StatusCreated, forkThreadResponse{
		ThreadID:     newID,
		WorktreePath: result.WorktreePath,
		Prompt:       at.Prompt,
	}, s.logger)
}
