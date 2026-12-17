package prwatch

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
)

// ErrNoFailure is returned by Rerun when the PR/MR's checks aren't
// failing.
var ErrNoFailure = errors.New("no failing checks to fix")

// ErrNothingToFix is returned by FixNow when the PR/MR neither conflicts
// with its base nor has failing checks.
var ErrNothingToFix = errors.New("no merge conflict or failing checks to fix")

// ErrNoCheck is returned by Log for a check that isn't among the failed
// ones.
var ErrNoCheck = errors.New("no such failed check")

// AgentStatus follows the thread's agent runs, to tell its commits from
// others' and to know when a fix run ended. It doesn't block.
func (w *Watcher) AgentStatus(channelID string, d events.AgentStatusEventData) {
	go w.agentStatus(context.Background(), channelID, d)
}

func (w *Watcher) agentStatus(ctx context.Context, channelID string, d events.AgentStatusEventData) {
	// A thread's run is told to its parent too, with the thread's id.
	if d.ThreadID != "" && d.ThreadID != channelID {
		return
	}
	switch d.Status {
	case "running":
		head := w.Head(ctx, channelID)
		e := w.entry(channelID)
		w.mu.Lock()
		e.running, e.startHead = true, head
		if e.fix == fixQueued {
			e.fix = fixRunning
		}
		w.mu.Unlock()
	case "completed", "error":
		head := w.Head(ctx, channelID)
		e := w.entry(channelID)
		w.mu.Lock()
		e.running = false
		e.graceUntil = w.now().Add(w.grace)
		moved := head != "" && head != e.startHead
		if e.fix == fixRunning {
			e.fix = fixDone
		}
		w.mu.Unlock()
		if moved {
			w.recordSHA(ctx, channelID, head)
		}
		w.Kick(channelID)
	}
}

// ChannelUpdated follows the thread's checkout: a commit made while its
// agent runs, or just after, is the agent's. It doesn't block.
func (w *Watcher) ChannelUpdated(d events.ChannelUpdatedData) {
	go w.channelUpdated(context.Background(), d)
}

func (w *Watcher) channelUpdated(ctx context.Context, d events.ChannelUpdatedData) {
	if d.Commit == "" {
		return
	}
	e := w.entry(d.ChannelID)
	w.mu.Lock()
	moved := d.Commit != e.commit
	e.commit = d.Commit
	agent := e.running || w.now().Before(e.graceUntil)
	w.mu.Unlock()
	if !moved {
		return
	}
	if agent {
		w.recordSHA(ctx, d.ChannelID, d.Commit)
	}
	w.Kick(d.ChannelID)
}

// recordSHA remembers sha as a commit of the thread's agent.
func (w *Watcher) recordSHA(ctx context.Context, channelID, sha string) {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		w.Logger.Warn("pr: loading PR state", "channel_id", channelID, "error", err)
		return
	}
	if slices.Contains(st.AgentSHAs, sha) {
		return
	}
	st.AgentSHAs = addSHA(st.AgentSHAs, sha)
	w.save(ctx, st)
}

// addSHA returns shas with sha appended, keeping the last maxAgentSHAs.
func addSHA(shas []string, sha string) []string {
	shas = append(shas, sha)
	if n := len(shas); n > maxAgentSHAs {
		shas = shas[n-maxAgentSHAs:]
	}
	return shas
}

// Status returns what the thread's PR/MR CI was last seen as, polling it
// first when it wasn't seen yet. nil when the thread has no PR/MR.
func (w *Watcher) Status(ctx context.Context, channelID string) *events.PREventData {
	e := w.entry(channelID)
	w.mu.Lock()
	last := e.last
	w.mu.Unlock()
	if last == nil {
		e.lock.Lock()
		w.poll(ctx, channelID, e)
		e.lock.Unlock()
		w.mu.Lock()
		last = e.last
		w.mu.Unlock()
	}
	if last == nil || last.Kind == "" {
		return nil
	}
	w.mu.Lock()
	d := *last
	d.NextCheckAt = unixMilli(e.due)
	w.mu.Unlock()
	return &d
}

// Flags returns what each thread's sidebar row knows of its PR/MR, for the
// threads with something to show.
func (w *Watcher) Flags(ctx context.Context) (map[string]events.PRFlags, error) {
	states, err := w.Store.ListPRStates(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]events.PRFlags{}
	for _, st := range states {
		fl := events.PRFlags{Attention: st.Attention, UnresolvedThreads: len(st.Threads)}
		if st.Number > 0 {
			fl.Kind, fl.Number, fl.Title = st.Forge, st.Number, st.Title
		}
		if fl != (events.PRFlags{}) {
			out[st.ChannelID] = fl
		}
	}
	return out, nil
}

// ErrUnknownEvent is returned for a PR event Loop doesn't have.
var ErrUnknownEvent = errors.New("unknown PR event")

// SetEvent turns the PR event on or off for the thread, over the config;
// nil goes back to the config's.
func (w *Watcher) SetEvent(ctx context.Context, channelID, event string, on *bool) error {
	if !slices.Contains(config.PREvents, event) {
		return fmt.Errorf("%w: %q", ErrUnknownEvent, event)
	}
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	if on == nil {
		delete(st.EventOverrides, event)
	} else {
		if st.EventOverrides == nil {
			st.EventOverrides = map[string]bool{}
		}
		st.EventOverrides[event] = *on
	}
	if err := w.Store.SavePRState(ctx, st); err != nil {
		return err
	}
	w.mu.Lock()
	e.last = nil // the next poll broadcasts the change
	w.mu.Unlock()
	w.Kick(channelID)
	return nil
}

// FixNow sends the PR/MR's merge conflict, else its current failure, to
// the thread's agent, whoever made the commit and whatever the guards say:
// the owner asked.
func (w *Watcher) FixNow(ctx context.Context, channelID string) error {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return err
	}
	ci, err := f.Status(ctx, t.Ref)
	if err != nil {
		return err
	}
	switch {
	case ci.MergeState == forge.MergeConflict:
		st.ConflictSentSHA = ci.HeadSHA
		st.Failed = nil
		w.sendPrompt(ctx, e, st, config.PREventConflict, ci.HeadSHA, w.promptText(ctx, t, st.ChannelID, config.PREventConflict, promptData(t, ci)), events.PRReasonConflictAsked,
			fmt.Sprintf("Sent the merge conflict with %s to the agent, as asked.", ci.BaseRef))
	case ci.Checks.Failed == 0:
		return ErrNothingToFix
	default:
		fcs, err := f.FailedChecks(ctx, t.Ref)
		if err != nil {
			return err
		}
		st.Failed = fcs
		prompt, hash := w.prompt(ctx, f, t, st, ci, fcs)
		w.sendFix(ctx, e, st, ci.HeadSHA, hash, prompt, events.PRReasonFixAsked)
	}
	if err := w.Store.SavePRState(ctx, st); err != nil {
		return err
	}
	w.publish(e, w.eventData(ctx, t, f, st, ci))
	w.Kick(channelID)
	return nil
}

// Rerun re-runs the PR/MR's failed checks now, each run once.
func (w *Watcher) Rerun(ctx context.Context, channelID string) error {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return err
	}
	fcs, err := f.FailedChecks(ctx, t.Ref)
	if err != nil {
		return err
	}
	if len(fcs) == 0 {
		return ErrNoFailure
	}
	done := map[string]bool{}
	for _, fc := range fcs {
		// A GitHub run re-runs all its failed jobs at once.
		run := fc.RunID + "/" + fc.ID
		if t.Kind == forge.KindPR && fc.RunID != "" {
			run = fc.RunID
		}
		if done[run] {
			continue
		}
		done[run] = true
		if err := f.Rerun(ctx, t.Ref, fc); err != nil {
			return err
		}
	}
	w.Kick(channelID)
	return nil
}

// Log returns the tail of the log of the failed check id, one of those the
// thread's CI last reported.
func (w *Watcher) Log(ctx context.Context, channelID, id string) (string, error) {
	st, err := w.load(ctx, channelID)
	if err != nil {
		return "", err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(st.Failed, func(fc forge.FailedCheck) bool { return fc.ID == id })
	if i < 0 {
		return "", ErrNoCheck
	}
	return f.Log(ctx, t.Ref, st.Failed[i])
}

// Arm has the PR/MR merged with method once its checks pass, through the
// forge's auto-merge when the repo allows it, else by Loop. An empty
// method is the config's merge_method, else the first the repo allows.
func (w *Watcher) Arm(ctx context.Context, channelID, method string) error {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return err
	}
	method, settings, err := pickMethod(ctx, f, t, method)
	if err != nil {
		return err
	}
	ci, err := f.Status(ctx, t.Ref)
	if err != nil {
		return err
	}
	if ci.Merged || ci.Closed {
		return fmt.Errorf("%s is no longer open", label(t))
	}
	via := viaLoop
	if settings.AutoMerge {
		if err := f.EnableAutoMerge(ctx, t.Ref, method); err != nil {
			return err
		}
		via = viaForge
	}
	st.MergeArmed, st.MergeVia, st.ArmedSHA = method, via, ci.HeadSHA
	st.Watching = true
	if err := w.Store.SavePRState(ctx, st); err != nil {
		return err
	}
	w.Kick(channelID)
	return nil
}

// CancelMerge disarms "merge when ready".
func (w *Watcher) CancelMerge(ctx context.Context, channelID string) error {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return err
	}
	if st.MergeVia == viaForge {
		if err := f.DisableAutoMerge(ctx, t.Ref); err != nil {
			return err
		}
	}
	st.MergeArmed, st.MergeVia, st.ArmedSHA = "", "", ""
	if err := w.Store.SavePRState(ctx, st); err != nil {
		return err
	}
	w.Kick(channelID)
	return nil
}

// MergeNow merges the PR/MR now with method, or the one Arm would pick.
func (w *Watcher) MergeNow(ctx context.Context, channelID, method string) error {
	e := w.entry(channelID)
	e.lock.Lock()
	defer e.lock.Unlock()
	st, err := w.load(ctx, channelID)
	if err != nil {
		return err
	}
	t, f, err := w.target(ctx, st)
	if err != nil {
		return err
	}
	method, _, err = pickMethod(ctx, f, t, method)
	if err != nil {
		return err
	}
	if err := f.Merge(ctx, t.Ref, method); err != nil {
		return err
	}
	w.Kick(channelID)
	return nil
}

// pickMethod is the merge method to use: method, else the config's
// merge_method, else the first the repo allows. It returns the repo's merge
// settings too.
func pickMethod(ctx context.Context, f forge.Forge, t *Target, method string) (string, forge.MergeSettings, error) {
	settings, err := f.MergeSettings(ctx, t.Ref)
	if err != nil {
		return "", settings, err
	}
	if method == "" {
		method = t.PR.MergeMethod
	}
	method, err = forge.PickMethod(method, settings)
	return method, settings, err
}
