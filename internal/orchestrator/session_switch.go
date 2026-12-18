package orchestrator

import (
	"context"
	"fmt"
	"sync"
)

// sessionSwitches defers a channel's session switch asked for mid-run to the
// run's end: the run saves its own session id when it ends, which would
// overwrite a switch made meanwhile. running and pending share one lock, so
// a switch is either applied now or picked up by the run's end, never lost
// between the two.
type sessionSwitches struct {
	mu      sync.Mutex
	running map[string]bool
	pending map[string]sessionTarget // channel id → where to switch to
}

// sessionTarget is where a session switch points a channel: a session, cut
// at transcript entry resumeAt when that's set.
type sessionTarget struct {
	sessionID string
	resumeAt  string
}

// SwitchSession makes sessionID the channel's session, so its next run
// resumes that conversation. While a chat run is in progress the switch is
// deferred to its end, and deferred reports true. A session another channel
// or thread also has is copied to a new id first, so the channel never
// writes into the other's conversation.
func (o *Orchestrator) SwitchSession(ctx context.Context, channelID, sessionID string) (bool, error) {
	return o.switchSession(ctx, channelID, sessionTarget{sessionID: sessionID})
}

// RewindSession rewinds the channel's conversation to transcript entry
// resumeAt of sessionID: it gets a copy of that session cut there, so the
// agent remembers nothing after it. An empty sessionID rewinds to before the
// first prompt, and the next run starts a fresh session. Like SwitchSession
// it waits for a run in progress to end, and deferred reports whether it
// does.
func (o *Orchestrator) RewindSession(ctx context.Context, channelID, sessionID, resumeAt string) (bool, error) {
	return o.switchSession(ctx, channelID, sessionTarget{sessionID: sessionID, resumeAt: resumeAt})
}

func (o *Orchestrator) switchSession(ctx context.Context, channelID string, to sessionTarget) (bool, error) {
	o.sessions.mu.Lock()
	defer o.sessions.mu.Unlock()
	if o.sessions.running[channelID] {
		if o.sessions.pending == nil {
			o.sessions.pending = map[string]sessionTarget{}
		}
		o.sessions.pending[channelID] = to
		return true, nil
	}
	return false, o.applySessionSwitch(ctx, channelID, to)
}

// sessionRunStarted marks a chat run in progress in the channel, before it
// reads the channel's session to resume.
func (o *Orchestrator) sessionRunStarted(channelID string) {
	o.sessions.mu.Lock()
	defer o.sessions.mu.Unlock()
	if o.sessions.running == nil {
		o.sessions.running = map[string]bool{}
	}
	o.sessions.running[channelID] = true
}

// sessionRunDone ends the channel's run, after it saved its session id, and
// applies a switch deferred during it.
func (o *Orchestrator) sessionRunDone(ctx context.Context, channelID string) {
	o.sessions.mu.Lock()
	defer o.sessions.mu.Unlock()
	delete(o.sessions.running, channelID)
	to, ok := o.sessions.pending[channelID]
	if !ok {
		return
	}
	delete(o.sessions.pending, channelID)
	if err := o.applySessionSwitch(ctx, channelID, to); err != nil {
		o.logger.Error("switching session after run", "error", err, "channel_id", channelID, "session_id", to.sessionID)
	}
}

// applySessionSwitch points the channel at to. A cut always forks: the
// channel gets a copy of the session cut there, under a new id, so the
// session's own transcript keeps what comes after the cut. A session another
// channel or thread holds is copied whole the same way. No session at all
// starts fresh.
func (o *Orchestrator) applySessionSwitch(ctx context.Context, channelID string, to sessionTarget) error {
	sessionID := to.sessionID
	if sessionID == "" {
		return o.store.UpdateSessionID(ctx, channelID, "")
	}
	fork := to.resumeAt != ""
	if !fork {
		inUse, err := o.store.SessionInUse(ctx, sessionID, channelID)
		if err != nil {
			return err
		}
		fork = inUse
	}
	if fork {
		ch, err := o.store.GetChannel(ctx, channelID)
		if err != nil {
			return err
		}
		if ch == nil {
			return fmt.Errorf("channel %s not found", channelID)
		}
		if sessionID, err = o.forker.Fork(ch.DirPath, sessionID, ch.DirPath, to.resumeAt); err != nil {
			return err
		}
	}
	return o.store.UpdateSessionID(ctx, channelID, sessionID)
}
