package prwatch

import (
	"context"
	"fmt"

	"github.com/radutopala/loop/internal/db"
)

// Kinds of PR log entries besides the PR events (config.PREvents).
const (
	// LogRerun is a re-run of checks that failed for infrastructure reasons.
	LogRerun = "rerun"
	// LogStopped is a failure no longer sent to the agent.
	LogStopped = "stopped"
	// LogMerge is a merge Loop made, or "merge when ready" failing or
	// being cancelled.
	LogMerge = "merge"
)

// record adds what the watcher did on st's PR/MR, on head sha, to the
// thread's PR log: text, and msgID naming the chat message it posted, ""
// for none. The next publish carries the entry's id.
func (w *Watcher) record(ctx context.Context, st *db.PRState, kind, sha, text, msgID string) {
	le := &db.PRLogEntry{ChannelID: st.ChannelID, Forge: st.Forge, Number: st.Number, Kind: kind, HeadSHA: sha, Text: text, MsgID: msgID}
	if err := w.Store.AddPRLog(ctx, le); err != nil {
		w.Logger.Warn("pr: adding to the PR log", "channel_id", st.ChannelID, "error", err)
		return
	}
	e := w.entry(st.ChannelID)
	w.mu.Lock()
	e.logID = le.ID
	w.mu.Unlock()
}

// notice posts text in the thread and logs it as kind, on head sha.
func (w *Watcher) notice(ctx context.Context, st *db.PRState, kind, sha, text string) {
	w.record(ctx, st, kind, sha, text, w.Notice(ctx, st.ChannelID, text))
}

// plural is n and noun, with an s unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
