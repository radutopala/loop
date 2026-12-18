package orchestrator

import (
	"context"

	"github.com/radutopala/loop/internal/db"
)

// SessionForker copies session sessionID's transcript from srcDir's project
// to dstDir's under a new id, cut after transcript entry cut when that's set,
// and returns the new id (see transcript.Forker).
type SessionForker interface {
	Fork(srcDir, sessionID, dstDir, cut string) (string, error)
}

// copySession gives a new thread in dir its own copy of its parent's session
// sessionID. A failed copy keeps the parent's id: the thread's first run then
// forks it (see prepareAgentRequest), so it still never writes into the
// parent's conversation.
func (o *Orchestrator) copySession(dir, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	newID, err := o.forker.Fork(dir, sessionID, dir, "")
	if err != nil {
		o.logger.Warn("copying the parent's session", "error", err, "session_id", sessionID)
		return sessionID
	}
	return newID
}

// finishPendingForks copies the sessions of channels left waiting to fork by
// an older Loop, which forked on the channel's next run. Learn and explain
// threads pick their own cut on each run, so they get the whole session. A
// session that can't be copied is dropped, and the channel starts fresh.
func (o *Orchestrator) finishPendingForks(ctx context.Context) {
	forks, err := o.store.PendingForks(ctx)
	if err != nil {
		o.logger.Error("listing pending forks", "error", err)
		return
	}
	for _, f := range forks {
		cut := f.ResumeAt
		if db.IsHiddenKind(f.Kind) {
			cut = ""
		}
		newID := ""
		if f.From != "" {
			var err error
			if newID, err = o.forker.Fork(f.DirPath, f.From, f.DirPath, cut); err != nil {
				o.logger.Warn("copying a pending fork", "error", err, "channel_id", f.ChannelID, "session_id", f.From)
				newID = ""
			}
		}
		if err := o.store.UpdateSessionID(ctx, f.ChannelID, newID); err != nil {
			o.logger.Error("saving a pending fork", "error", err, "channel_id", f.ChannelID)
		}
	}
}
