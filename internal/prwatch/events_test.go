package prwatch

import (
	"errors"
	"fmt"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
)

// setRunning tells the watcher whether the thread's agent runs.
func (s *WatcherSuite) setRunning(on bool) {
	e := s.w.entry(ch)
	s.w.mu.Lock()
	e.running = on
	s.w.mu.Unlock()
}

// setFix sets the state of the thread's fix.
func (s *WatcherSuite) setFix(state int) {
	e := s.w.entry(ch)
	s.w.mu.Lock()
	e.fix = state
	s.w.mu.Unlock()
}

// TestCustomPrompt sends a failure with the config's own text, and the
// built-in one with a notice when the config's can't be used.
func (s *WatcherSuite) TestCustomPrompt() {
	builtin := "#checks_failed\nCI failed on h123456 for PR #12.\n\nci / lint (https://example.com/j/77):\n```\nboom\n```\n\n" +
		"Fix the cause, commit and push. If the failure is unrelated to this branch (flaky test, infra, base branch), " +
		"don't change code — re-run it with `gh run rerun 70 --failed` and say why.\n"
	tests := []struct {
		name    string
		text    string
		file    string
		readErr error
		want    string
		notice  string
	}{
		{
			name: "its own text",
			text: "Fix {{.Label}} #{{.Number}} {{.Title}} {{.URL}} on {{.Branch}} into {{.Base}} at {{short .HeadSHA}}:{{.Failures}}Re-run: {{.RerunCommand}}",
			want: "#checks_failed\nFix PR #12 #12 Add it https://example.com/pr/12 on feat into main at h123456:\nci / lint (https://example.com/j/77):\n```\nboom\n```\nRe-run: `gh run rerun 70 --failed`",
		},
		{name: "its own file", text: "Fix it.", file: "/proj/.loop/pr-events/fix.md", want: "#checks_failed (/proj/.loop/pr-events/fix.md)\nFix it."},
		{name: "an unreadable file", readErr: errors.New("no such file"), want: builtin, notice: "no such file"},
		{name: "a broken template", text: "{{.Label", want: builtin, notice: "unclosed action"},
		{name: "an unknown field", text: "{{.Nope}}", want: builtin, notice: "can't evaluate field Nope"},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			s.target.Branch, s.target.Title = "feat", "Add it"
			s.target.PR.Events.ChecksFailed.PromptPath = "fix.md"
			s.prompts[config.PREventChecksFailed], s.promptErr = tc.text, tc.readErr
			s.promptFiles[config.PREventChecksFailed] = tc.file
			s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1234567"}})
			s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1234567", BaseRef: "main", Checks: failing, MergeState: forge.MergeBlocked}, nil).Once()
			s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
			s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("boom", nil).Once()
			s.poll()
			require.Equal(s.T(), []string{tc.want}, s.enqueued)
			if tc.notice == "" {
				require.Empty(s.T(), s.notices)
				return
			}
			require.Len(s.T(), s.notices, 1)
			require.Contains(s.T(), s.notices[0], "The checks_failed prompt in the config couldn't be used, so the built-in one was sent: ")
			require.Contains(s.T(), s.notices[0], tc.notice)
		})
	}
}

// TestFailureWaitsForRun sends a failure once the agent's run ends: it may
// push a fix itself.
func (s *WatcherSuite) TestFailureWaitsForRun() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"}})
	s.ci("h1", failing).Twice()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Twice()
	s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("boom", nil).Once()

	s.setRunning(true)
	require.True(s.T(), s.poll())
	require.Empty(s.T(), s.enqueued)
	st := s.store.get(ch)
	require.Empty(s.T(), st.Attention)
	require.Zero(s.T(), st.Attempts)
	require.Equal(s.T(), []forge.FailedCheck{lint}, st.Failed)

	s.setRunning(false)
	require.True(s.T(), s.poll())
	require.Len(s.T(), s.enqueued, 1)
	require.Equal(s.T(), events.PRAttentionFixing, s.store.get(ch).Attention)
	s.forge.AssertExpectations(s.T())
}

// TestConflictSent sends a conflict on the agent's head to it, once per
// head: forgotten once the forge reports no conflict, but not while it
// works the merge state out.
func (s *WatcherSuite) TestConflictSent() {
	s.settings()
	s.target.Branch = "feat"
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"},
		EventOverrides: map[string]bool{config.PREventConflict: true}})

	s.conflicting("h1").Once()
	require.True(s.T(), s.poll())
	st := s.store.get(ch)
	require.Equal(s.T(), events.PRAttentionFixing, st.Attention)
	require.Equal(s.T(), events.PRReasonConflictSent, st.Reason)
	require.Equal(s.T(), 1, st.Attempts)
	require.Equal(s.T(), "h1", st.ConflictSentSHA)
	require.Equal(s.T(), []string{"#conflict\nPR #12 conflicts with main.\n\nMerge the latest main into feat, resolve the conflicts, run the tests, commit and push. " +
		"If both sides changed the same behaviour and the right result isn't clear, don't guess: stop and say what needs deciding.\n"}, s.enqueued)
	require.Equal(s.T(), []string{"conflict: Sent the merge conflict with main to the agent. (p1)"}, s.store.logged())
	require.Equal(s.T(), db.PRLogEntry{ID: 1, ChannelID: ch, Forge: forge.KindPR, Number: 12, Kind: config.PREventConflict, HeadSHA: "h1",
		Text: "Sent the merge conflict with main to the agent.", MsgID: "p1"}, s.store.log[0])
	require.Equal(s.T(), int64(1), s.lastBroadcast().LogID, "the PR/MR tab sees the log grow")

	// Waiting for the fix.
	s.conflicting("h1").Once()
	require.True(s.T(), s.poll())
	require.Len(s.T(), s.enqueued, 1)

	// The fix ended with the conflict still there: the owner's.
	s.setFix(fixDone)
	s.conflicting("h1").Once()
	require.False(s.T(), s.poll())
	require.Equal(s.T(), events.PRAttentionConflict, s.store.get(ch).Attention)
	require.Len(s.T(), s.enqueued, 1)

	// Unknown: the forge is still working it out.
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1", Checks: pending, MergeState: forge.MergeUnknown}, nil).Once()
	s.poll()
	require.Equal(s.T(), "h1", s.store.get(ch).ConflictSentSHA)

	// No conflict: forgotten, so a new one is sent.
	s.ci("h1", pending).Once()
	s.poll()
	require.Empty(s.T(), s.store.get(ch).ConflictSentSHA)
	s.conflicting("h1").Once()
	s.poll()
	require.Len(s.T(), s.enqueued, 2)
	require.Equal(s.T(), 2, s.store.get(ch).Attempts)
	s.forge.AssertExpectations(s.T())
}

// TestConflictNotSent leaves a conflict to the owner when it can't go to
// the agent.
func (s *WatcherSuite) TestConflictNotSent() {
	on := map[string]bool{config.PREventConflict: true}
	tests := []struct {
		name    string
		st      db.PRState
		running bool
		reason  string
		logged  []string
	}{
		{name: "someone else's head", st: db.PRState{AgentSHAs: []string{"other"}, EventOverrides: on}, reason: events.PRReasonNotAgent,
			logged: []string{"conflict: Left the merge conflict with main to you: the head commit isn't one this thread's agent made. Fix it sends it to the agent. ()"}},
		{name: "the event off", st: db.PRState{AgentSHAs: []string{"h1"}}},
		{name: "already sent", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on, ConflictSentSHA: "h1"}},
		{name: "out of attempts", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on, Attempts: config.DefaultPRMaxAttempts}, reason: events.PRReasonMaxAttempts,
			logged: []string{fmt.Sprintf("conflict: Left the merge conflict with main to you: Loop stopped sending fixes after %d attempts. Fix it sends it to the agent. ()", config.DefaultPRMaxAttempts)}},
		{name: "the agent running", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on}, running: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			tc.st.ChannelID, tc.st.Forge, tc.st.Number = ch, forge.KindPR, 12
			s.store.put(tc.st)
			s.setRunning(tc.running)
			s.conflicting("h1").Twice()
			// Logged once, not on each poll that finds the conflict.
			for range 2 {
				s.poll()
				require.Empty(s.T(), s.enqueued)
				require.Equal(s.T(), events.PRAttentionConflict, s.store.get(ch).Attention)
				require.Equal(s.T(), tc.reason, s.store.get(ch).Reason)
				require.Equal(s.T(), tc.logged, s.store.logged())
			}
		})
	}
}

// TestComments sends the new review comments of people who can push, once
// a poll finds none newer, with their threads.
func (s *WatcherSuite) TestComments() {
	s.settings()
	t0 := s.now
	s.forge.writers = map[string]bool{"rev": true, "x": false, "owner": true}
	rev1 := forge.ReviewComment{ID: "1", Author: "rev", AuthorID: "rev", Body: "Rename this.", URL: "https://example.com/c/1", CreatedAt: t0}
	spam := forge.ReviewComment{ID: "2", Author: "x", AuthorID: "x", Body: "spam", CreatedAt: t0.Add(time.Minute)}
	ghost := forge.ReviewComment{ID: "9", Author: "gone", AuthorID: "gone", Body: "hm", CreatedAt: t0.Add(time.Minute)}
	s.forge.threads = []forge.ReviewThread{
		{ID: "T1", Path: "a.go", Line: 3, Comments: []forge.ReviewComment{rev1, spam}},
		{ID: "T2", Comments: []forge.ReviewComment{ghost}},
	}
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"},
		EventOverrides: map[string]bool{config.PREventComments: true}})
	s.ci("h1", green).Times(5)

	// Seen, held for a poll that finds none newer.
	require.True(s.T(), s.poll())
	require.Empty(s.T(), s.enqueued)
	require.True(s.T(), s.store.get(ch).CommentsSeenAt.Equal(t0))

	require.False(s.T(), s.poll())
	mark := "\nEnd each reply you post on PR #12 with <!-- loop-agent -->, so it isn't sent back to you.\n"
	require.Equal(s.T(), []string{"#comments\nNew review comments on PR #12:\n\na.go:3 (https://example.com/c/1):\n> **rev:** Rename this.\n\n" +
		"Address each: where it's right, change the code, commit and push. Reply on its thread with what you did, or why you didn't.\n" + mark}, s.enqueued)
	require.Equal(s.T(), []string{"comments: Sent 1 review thread to the agent. (p1)"}, s.store.logged())
	require.True(s.T(), s.store.get(ch).CommentsSentAt.Equal(t0))

	// Nothing new.
	s.setFix(fixDone)
	s.poll()
	require.Len(s.T(), s.enqueued, 1)

	// The agent's reply doesn't count; a new comment does, with its thread.
	reply := forge.ReviewComment{ID: "3", Author: "owner", AuthorID: "owner", Body: "Done.\n" + ReplyMark, CreatedAt: t0.Add(2 * time.Minute)}
	rev2 := forge.ReviewComment{ID: "4", Author: "rev", AuthorID: "rev", Body: "Thanks.\nAlso this.", URL: "https://example.com/c/4", CreatedAt: t0.Add(3 * time.Minute)}
	s.forge.threads[0].Comments = append(s.forge.threads[0].Comments, reply, rev2)
	s.forge.asked = nil
	s.poll()
	require.Len(s.T(), s.enqueued, 1)
	s.poll()
	require.Len(s.T(), s.enqueued, 2)
	require.Contains(s.T(), s.enqueued[1], "a.go:3 (https://example.com/c/4):\n> **rev:** Rename this.\n> **rev:** Thanks.\n> Also this.\n")
	require.NotContains(s.T(), s.enqueued[1], "Done.")
	require.True(s.T(), s.store.get(ch).CommentsSentAt.Equal(rev2.CreatedAt))
	// Each author asked once a poll; the agent's replies skipped unasked.
	require.Equal(s.T(), []string{"rev", "x", "gone", "rev", "x", "gone"}, s.forge.asked)
	s.forge.AssertExpectations(s.T())
}

// TestCommentsFromListedAuthors sends the comments of the comments event's
// authors without asking the forge, matching their names in any case, and
// asks for the rest.
func (s *WatcherSuite) TestCommentsFromListedAuthors() {
	s.settings()
	t0 := s.now
	s.target.PR.Events.Comments.Authors = []string{"Copilot-Pull-Request-Reviewer[bot]", "alice"}
	s.forge.writers = map[string]bool{"copilot-pull-request-reviewer": false}
	bot := forge.ReviewComment{ID: "1", Author: "copilot-pull-request-reviewer[bot]", AuthorID: "copilot-pull-request-reviewer[bot]", Body: "Check the nil.", CreatedAt: t0}
	// A user with the bot's login but not its suffix isn't listed.
	user := forge.ReviewComment{ID: "2", Author: "copilot-pull-request-reviewer", AuthorID: "copilot-pull-request-reviewer", Body: "Merge it.", CreatedAt: t0}
	// GitLab: listed by username, asked by id.
	alice := forge.ReviewComment{ID: "3", Author: "alice", AuthorID: "42", Body: "Typo.", CreatedAt: t0}
	// A deleted account's empty name matches nothing.
	ghost := forge.ReviewComment{ID: "4", Body: "hm", CreatedAt: t0}
	s.forge.threads = []forge.ReviewThread{
		{ID: "T1", Path: "a.go", Line: 3, Comments: []forge.ReviewComment{bot, user}},
		{ID: "T2", Path: "b.go", Comments: []forge.ReviewComment{alice, ghost}},
	}
	s.target.PR.Events.Comments.Authors = append(s.target.PR.Events.Comments.Authors, "")
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"},
		EventOverrides: map[string]bool{config.PREventComments: true}})
	s.ci("h1", green).Times(2)

	s.poll()
	s.poll()
	require.Len(s.T(), s.enqueued, 1)
	require.Contains(s.T(), s.enqueued[0], "a.go:3:\n> **copilot-pull-request-reviewer[bot]:** Check the nil.\n")
	require.Contains(s.T(), s.enqueued[0], "b.go:\n> **alice:** Typo.\n")
	require.NotContains(s.T(), s.enqueued[0], "Merge it.")
	require.NotContains(s.T(), s.enqueued[0], "hm")
	require.Equal(s.T(), []string{"copilot-pull-request-reviewer", "", "copilot-pull-request-reviewer", ""}, s.forge.asked)
	s.forge.AssertExpectations(s.T())
}

// TestCommentsHeld holds new comments until they can go to the agent.
func (s *WatcherSuite) TestCommentsHeld() {
	on := map[string]bool{config.PREventComments: true}
	tests := []struct {
		name    string
		st      db.PRState
		running bool
		seen    bool
	}{
		{name: "someone else's head", st: db.PRState{AgentSHAs: []string{"other"}, EventOverrides: on}, seen: true},
		{name: "the agent running", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on}, running: true, seen: true},
		{name: "the event off", st: db.PRState{AgentSHAs: []string{"h1"}}},
		{name: "nothing new", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on, CommentsSentAt: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			s.forge.writers = map[string]bool{"rev": true}
			s.forge.threads = []forge.ReviewThread{{ID: "T1", Comments: []forge.ReviewComment{{AuthorID: "rev", Body: "x", CreatedAt: s.now}}}}
			tc.st.ChannelID, tc.st.Forge, tc.st.Number = ch, forge.KindPR, 12
			s.store.put(tc.st)
			s.setRunning(tc.running)
			s.ci("h1", green).Twice()
			s.poll()
			s.poll()
			require.Empty(s.T(), s.enqueued)
			require.Equal(s.T(), tc.seen, s.store.get(ch).CommentsSeenAt.Equal(s.now))
		})
	}
}

func (s *WatcherSuite) TestFormatThreads() {
	tests := []struct {
		name   string
		thread forge.ReviewThread
		want   string
	}{
		{
			name:   "a file and line",
			thread: forge.ReviewThread{Path: "a.go", Line: 3, Comments: []forge.ReviewComment{{Author: "rev", Body: " ok \n", URL: "u"}}},
			want:   "\na.go:3 (u):\n> **rev:** ok\n",
		},
		{
			name:   "a file",
			thread: forge.ReviewThread{Path: "a.go", Comments: []forge.ReviewComment{{Author: "rev", Body: "ok"}}},
			want:   "\na.go:\n> **rev:** ok\n",
		},
		{
			name:   "the whole change, by a deleted account",
			thread: forge.ReviewThread{Comments: []forge.ReviewComment{{Body: "ok"}}},
			want:   "\nOn the whole change:\n> **someone:** ok\n",
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, formatThreads([]forge.ReviewThread{tc.thread}))
		})
	}
}

// behindPR has the forge report head behind main, blocked from merging.
func (s *WatcherSuite) behindPR(head string) *mock.Call {
	return s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: head, BaseRef: "main", Checks: green, MergeState: forge.MergeBlocked}, nil)
}

// TestBehind updates the agent's head with its base, once per head, and
// counts the head the update makes as the agent's: its checks and merge
// when ready carry on.
func (s *WatcherSuite) TestBehind() {
	for _, kind := range []string{forge.KindPR, forge.KindMR} {
		s.Run(kind, func() {
			s.setup(kind)
			s.settings()
			s.head = "h1"
			s.store.put(db.PRState{ChannelID: ch, Forge: kind, Number: 12, AgentSHAs: []string{"h1"},
				EventOverrides: map[string]bool{config.PREventBehind: true}, MergeArmed: "squash", MergeVia: viaLoop, ArmedSHA: "h1"})
			s.behindPR("h1").Twice()
			s.forge.On("UpdateRequired", mock.Anything, s.target.Ref, mock.Anything).Return(true, nil).Once()
			s.forge.On("UpdateBranch", mock.Anything, s.target.Ref, "h1").Return(nil).Once()
			require.True(s.T(), s.poll())
			st := s.store.get(ch)
			require.Equal(s.T(), "h1", st.UpdateSentSHA)
			require.Equal(s.T(), "h1", st.UpdatedFromSHA)
			require.Equal(s.T(), []string{"Loop updated " + label(s.target) + " with the latest main."}, s.notices)
			require.Equal(s.T(), []string{"behind: Loop updated " + label(s.target) + " with the latest main. (n1)"}, s.store.logged())
			require.Empty(s.T(), s.enqueued, "the agent gets no prompt")

			// The forge still shows the old head: no second update.
			s.poll()
			require.Len(s.T(), s.notices, 1)

			// The update's head: the agent's, still armed.
			s.ci("h2", pending).Once()
			s.forge.On("UpdateRequired", mock.Anything, s.target.Ref, mock.Anything).Return(false, nil).Once()
			require.True(s.T(), s.poll())
			st = s.store.get(ch)
			require.Equal(s.T(), []string{"h1", "h2"}, st.AgentSHAs)
			require.Empty(s.T(), st.UpdatedFromSHA)
			require.Equal(s.T(), "squash", st.MergeArmed)
			require.Equal(s.T(), "h2", st.ArmedSHA)
			require.Len(s.T(), s.notices, 1)
			// The update is pulled into the checkout, which is at the head.
			require.Equal(s.T(), []string{"h1..h2"}, s.pulls)
			require.Equal(s.T(), "behind: Loop pulled the update into the checkout. ()", s.store.logged()[1])
			b := s.lastBroadcast()
			require.Equal(s.T(), "h2", b.CheckoutSHA)
			require.False(s.T(), b.CheckoutUpdated)
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestPullUpdate waits for the agent to be idle, pulls a head once and
// tells the thread of a pull that failed.
func (s *WatcherSuite) TestPullUpdate() {
	s.settings()
	s.head = "h1"
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1", "h2"}, UpdateSentSHA: "h1"})

	// The agent runs: not yet, and the tab says the checkout is behind.
	s.setRunning(true)
	s.ci("h2", pending).Once()
	s.poll()
	require.Empty(s.T(), s.pulls)
	require.True(s.T(), s.lastBroadcast().CheckoutUpdated)

	s.setRunning(false)
	s.pullErr = errors.New("git reset: local changes")
	s.ci("h2", pending).Twice()
	s.poll()
	s.poll()
	require.Equal(s.T(), []string{"h1..h2"}, s.pulls, "tried once per head")
	require.Equal(s.T(), []string{"Pulling the update into the checkout failed: git reset: local changes"}, s.notices)
	require.Equal(s.T(), []string{"behind: Pulling the update into the checkout failed: git reset: local changes (n1)"}, s.store.logged())
	require.True(s.T(), s.lastBroadcast().CheckoutUpdated)

	// A checkout elsewhere than the commit updated is left be.
	s.head = "local"
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1", "h3"}, UpdateSentSHA: "h1"})
	s.ci("h3", pending).Once()
	s.poll()
	require.Len(s.T(), s.pulls, 1)
	s.forge.AssertExpectations(s.T())
}

// TestCheckoutUpdated tells a checkout behind Loop's update from one at
// another commit.
func (s *WatcherSuite) TestCheckoutUpdated() {
	st := &db.PRState{UpdateSentSHA: "h1", AgentSHAs: []string{"h1", "h2"}}
	tests := []struct {
		name     string
		checkout string
		head     string
		want     bool
	}{
		{name: "behind Loop's update", checkout: "h1", head: "h2", want: true},
		{name: "checkout unknown", checkout: "", head: "h2"},
		{name: "at the head", checkout: "h1", head: "h1"},
		{name: "on another commit", checkout: "local", head: "h2"},
		{name: "head pushed from elsewhere", checkout: "h1", head: "other"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			require.Equal(s.T(), tt.want, checkoutUpdated(st, tt.checkout, tt.head))
		})
	}
}

// TestBehindAdoptsOnce leaves a head the agent already made as it is.
func (s *WatcherSuite) TestBehindAdoptsOnce() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1", "h2"}, UpdateSentSHA: "h1", UpdatedFromSHA: "h1"})
	s.ci("h2", pending).Once()
	s.poll()
	st := s.store.get(ch)
	require.Equal(s.T(), []string{"h1", "h2"}, st.AgentSHAs)
	require.Empty(s.T(), st.UpdatedFromSHA)
}

// TestBehindFails tells the owner an update that failed, tries the head no
// more and doesn't count the next head as the agent's; a check that failed
// is tried again on the next poll.
func (s *WatcherSuite) TestBehindFails() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"},
		EventOverrides: map[string]bool{config.PREventBehind: true}})
	s.behindPR("h1").Times(3)
	s.forge.On("UpdateRequired", mock.Anything, s.target.Ref, mock.Anything).Return(false, errors.New("gh down")).Once()
	s.poll()
	require.Empty(s.T(), s.store.get(ch).UpdateSentSHA)
	require.Empty(s.T(), s.notices)

	s.forge.On("UpdateRequired", mock.Anything, s.target.Ref, mock.Anything).Return(true, nil).Once()
	s.forge.On("UpdateBranch", mock.Anything, s.target.Ref, "h1").Return(errors.New("protected")).Once()
	s.poll()
	st := s.store.get(ch)
	require.Equal(s.T(), "h1", st.UpdateSentSHA)
	require.Empty(s.T(), st.UpdatedFromSHA)
	require.Equal(s.T(), []string{"Updating PR #12 with main failed: protected"}, s.notices)
	require.Equal(s.T(), []string{"behind: Updating PR #12 with main failed: protected (n1)"}, s.store.logged())

	s.poll()
	require.Len(s.T(), s.notices, 1, "not tried again on the same head")
	s.forge.AssertExpectations(s.T())
}

// TestBehindNotUpdated leaves the branch be when it isn't Loop's to update,
// or doesn't need it: the forge isn't asked.
func (s *WatcherSuite) TestBehindNotUpdated() {
	on := map[string]bool{config.PREventBehind: true}
	tests := []struct {
		name    string
		st      db.PRState
		merge   string
		running bool
		fix     int
		checks  forge.CheckSummary
	}{
		{name: "the event off", st: db.PRState{AgentSHAs: []string{"h1"}}, merge: forge.MergeBlocked},
		{name: "someone else's head", st: db.PRState{AgentSHAs: []string{"other"}, EventOverrides: on}, merge: forge.MergeBlocked},
		{name: "already updated", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on, UpdateSentSHA: "h1"}, merge: forge.MergeBlocked},
		{name: "a conflict", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on}, merge: forge.MergeConflict},
		{name: "mergeable", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on}, merge: forge.MergeClean},
		{name: "a fix in flight", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on, Attention: events.PRAttentionFixing}, merge: forge.MergeBlocked, fix: fixRunning, checks: pending},
		{name: "the agent running", st: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: on}, merge: forge.MergeBlocked, running: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			tc.st.ChannelID, tc.st.Forge, tc.st.Number = ch, forge.KindPR, 12
			s.store.put(tc.st)
			s.setRunning(tc.running)
			s.setFix(tc.fix)
			if tc.checks == (forge.CheckSummary{}) {
				tc.checks = green
			}
			s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1", BaseRef: "main", Checks: tc.checks, MergeState: tc.merge}, nil).Once()
			s.poll()
			s.forge.AssertNotCalled(s.T(), "UpdateRequired", mock.Anything, mock.Anything, mock.Anything)
			require.Empty(s.T(), s.notices)
		})
	}
}
