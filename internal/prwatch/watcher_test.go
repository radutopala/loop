package prwatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
)

// mockForge is a testify mock, but for its unresolved review threads,
// which are threads and threadsErr, and who can push, which is writers:
// asking of anyone else fails.
type mockForge struct {
	mock.Mock
	threads    []forge.ReviewThread
	threadsErr error
	writers    map[string]bool
	asked      []string
}

func (m *mockForge) Status(ctx context.Context, ref forge.Ref) (*forge.Status, error) {
	args := m.Called(ctx, ref)
	st, _ := args.Get(0).(*forge.Status)
	return st, args.Error(1)
}

func (m *mockForge) FailedChecks(ctx context.Context, ref forge.Ref) ([]forge.FailedCheck, error) {
	args := m.Called(ctx, ref)
	fcs, _ := args.Get(0).([]forge.FailedCheck)
	return fcs, args.Error(1)
}

func (m *mockForge) Log(ctx context.Context, ref forge.Ref, c forge.FailedCheck) (string, error) {
	args := m.Called(ctx, ref, c)
	return args.String(0), args.Error(1)
}

func (m *mockForge) Rerun(ctx context.Context, ref forge.Ref, c forge.FailedCheck) error {
	return m.Called(ctx, ref, c).Error(0)
}

func (m *mockForge) UpdateRequired(ctx context.Context, ref forge.Ref, st *forge.Status) (bool, error) {
	args := m.Called(ctx, ref, st)
	return args.Bool(0), args.Error(1)
}

func (m *mockForge) UpdateBranch(ctx context.Context, ref forge.Ref, head string) error {
	return m.Called(ctx, ref, head).Error(0)
}

func (m *mockForge) UnresolvedThreads(context.Context, forge.Ref) ([]forge.ReviewThread, error) {
	return m.threads, m.threadsErr
}

func (m *mockForge) CanWrite(_ context.Context, _ forge.Ref, author string) (bool, error) {
	m.asked = append(m.asked, author)
	ok, known := m.writers[author]
	if !known {
		return false, errors.New("no such user")
	}
	return ok, nil
}

// threadsOf are review threads with ids, without comments.
func threadsOf(ids ...string) []forge.ReviewThread {
	out := make([]forge.ReviewThread, len(ids))
	for i, id := range ids {
		out[i] = forge.ReviewThread{ID: id}
	}
	return out
}

func (m *mockForge) MergeSettings(ctx context.Context, ref forge.Ref) (forge.MergeSettings, error) {
	args := m.Called(ctx, ref)
	return args.Get(0).(forge.MergeSettings), args.Error(1)
}

func (m *mockForge) EnableAutoMerge(ctx context.Context, ref forge.Ref, method string) error {
	return m.Called(ctx, ref, method).Error(0)
}

func (m *mockForge) DisableAutoMerge(ctx context.Context, ref forge.Ref) error {
	return m.Called(ctx, ref).Error(0)
}

func (m *mockForge) Merge(ctx context.Context, ref forge.Ref, method string) error {
	return m.Called(ctx, ref, method).Error(0)
}

// memStore keeps CI states in memory.
type memStore struct {
	mu                       sync.Mutex
	rows                     map[string]db.PRState
	log                      []db.PRLogEntry
	getErr, saveErr, listErr error
	logErr                   error
	lists                    int
}

// listed is how often the threads were listed.
func (m *memStore) listed() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lists
}

func (m *memStore) AddPRLog(_ context.Context, e *db.PRLogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.logErr != nil {
		return m.logErr
	}
	e.ID = int64(len(m.log) + 1)
	m.log = append(m.log, *e)
	return nil
}

// logged is the PR log, as kind: text (msg_id).
func (m *memStore) logged() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.log {
		out = append(out, e.Kind+": "+e.Text+" ("+e.MsgID+")")
	}
	return out
}

func (m *memStore) GetPRState(_ context.Context, channelID string) (*db.PRState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	st, ok := m.rows[channelID]
	if !ok {
		return nil, nil
	}
	return &st, nil
}

func (m *memStore) SavePRState(_ context.Context, st *db.PRState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.rows[st.ChannelID] = *st
	return nil
}

func (m *memStore) ListPRStates(context.Context) ([]*db.PRState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lists++
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []*db.PRState
	for _, st := range m.rows {
		out = append(out, &st)
	}
	return out, nil
}

func (m *memStore) get(id string) db.PRState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[id]
}

func (m *memStore) put(st db.PRState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[st.ChannelID] = st
}

const ch = "th1"

type WatcherSuite struct {
	suite.Suite
	ctx         context.Context
	store       *memStore
	forge       *mockForge
	w           *Watcher
	now         time.Time
	kind        string
	target      *Target
	resolveErr  error
	head        string
	pullErr     error
	pulls       []string
	prompts     map[string]string
	promptFiles map[string]string
	promptErr   error

	mu         sync.Mutex
	enqueued   []string
	notices    []string
	broadcasts []events.PREventData
}

func TestWatcherSuite(t *testing.T) {
	suite.Run(t, new(WatcherSuite))
}

func (s *WatcherSuite) SetupTest() {
	s.setup(forge.KindPR)
}

// setup builds a Watcher over a fake forge of kind.
func (s *WatcherSuite) setup(kind string) {
	s.ctx = context.Background()
	s.store = &memStore{rows: map[string]db.PRState{}}
	s.forge = &mockForge{}
	s.now = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	s.kind = kind
	s.target = &Target{Kind: kind, Ref: forge.Ref{Dir: "/w", Number: 12}, URL: "https://example.com/pr/12", PR: config.DefaultPRConfig()}
	s.resolveErr = nil
	s.head, s.pullErr, s.pulls = "", nil, nil
	s.prompts, s.promptFiles, s.promptErr = map[string]string{}, map[string]string{}, nil
	s.enqueued, s.notices, s.broadcasts = nil, nil, nil
	s.w = New(Deps{
		Resolve: func(context.Context, string) (*Target, error) { return s.target, s.resolveErr },
		Head:    func(context.Context, string) string { return s.head },
		Pull: func(_ context.Context, _, from, to string) error {
			s.pulls = append(s.pulls, from+".."+to)
			if s.pullErr == nil {
				s.head = to
			}
			return s.pullErr
		},
		ReadPrompt: func(event string, _ config.PREventConfig) (string, string, error) {
			return s.prompts[event], s.promptFiles[event], s.promptErr
		},
		Forges: map[string]forge.Forge{kind: s.forge},
		Store:  s.store,
		Enqueue: func(_ context.Context, _, content string) string {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.enqueued = append(s.enqueued, content)
			return fmt.Sprintf("p%d", len(s.enqueued))
		},
		Notice: func(_ context.Context, _, content string) string {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.notices = append(s.notices, content)
			return fmt.Sprintf("n%d", len(s.notices))
		},
		Broadcast: func(d events.PREventData) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.broadcasts = append(s.broadcasts, d)
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	s.w.now = func() time.Time { return s.now }
}

func (s *WatcherSuite) lastBroadcast() events.PREventData {
	s.mu.Lock()
	defer s.mu.Unlock()
	require.NotEmpty(s.T(), s.broadcasts)
	return s.broadcasts[len(s.broadcasts)-1]
}

func (s *WatcherSuite) settings() {
	s.forge.On("MergeSettings", mock.Anything, mock.Anything).Return(forge.MergeSettings{AutoMerge: true, Methods: []string{"squash", "merge"}}, nil).Maybe()
}

func (s *WatcherSuite) ci(head string, checks forge.CheckSummary) *mock.Call {
	return s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: head, Checks: checks, MergeState: forge.MergeBlocked}, nil)
}

var (
	failing = forge.CheckSummary{Total: 2, Passed: 1, Failed: 1}
	pending = forge.CheckSummary{Total: 2, Passed: 1, Pending: 1}
	green   = forge.CheckSummary{Total: 2, Passed: 2}
	lint    = forge.FailedCheck{ID: "77", RunID: "70", Name: "lint", Group: "ci", URL: "https://example.com/j/77"}
	infra   = forge.FailedCheck{ID: "78", RunID: "78", Name: "e2e", Group: "test", Infra: true}
)

func (s *WatcherSuite) poll() bool {
	keep, _, _ := s.w.poll(s.ctx, ch, s.w.entry(ch))
	return keep
}

// conflicting has the forge report head conflicting with main.
func (s *WatcherSuite) conflicting(head string) *mock.Call {
	return s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: head, BaseRef: "main", Checks: green, MergeState: forge.MergeConflict}, nil)
}

// TestConflict flags a merge conflict for the owner, whoever made the
// commit, on both forges: it sends the agent nothing, alerts no one and
// clears once the conflict is gone.
func (s *WatcherSuite) TestConflict() {
	tests := []struct {
		name string
		kind string
		shas []string
	}{
		{name: "the agent's commit on a PR", kind: forge.KindPR, shas: []string{"h1"}},
		{name: "the agent's commit on an MR", kind: forge.KindMR, shas: []string{"h1"}},
		{name: "someone else's commit", kind: forge.KindPR, shas: []string{"other"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(tc.kind)
			s.settings()
			s.store.put(db.PRState{ChannelID: ch, Forge: tc.kind, Number: 12, AgentSHAs: tc.shas, Reason: events.PRReasonNotAgent, Failed: []forge.FailedCheck{lint}})
			s.conflicting("h1").Twice()
			for range 2 {
				require.False(s.T(), s.poll())
				st := s.store.get(ch)
				require.Equal(s.T(), events.PRAttentionConflict, st.Attention)
				require.Empty(s.T(), st.Reason)
				require.Nil(s.T(), st.Failed)
				require.Zero(s.T(), st.Attempts)
				require.True(s.T(), st.Open)
				require.Empty(s.T(), s.enqueued)
				require.Empty(s.T(), s.notices)
				require.Empty(s.T(), s.lastBroadcast().Alert)
				require.Equal(s.T(), "main", s.lastBroadcast().BaseRef)
				require.Equal(s.T(), events.PRAttentionConflict, s.lastBroadcast().Attention)
			}

			// The conflict is gone: the flag clears.
			s.ci("h1", pending).Once()
			require.True(s.T(), s.poll())
			require.Empty(s.T(), s.store.get(ch).Attention)
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestTitle keeps the PR/MR's title as each poll's lookup sees it.
func (s *WatcherSuite) TestTitle() {
	s.setup(forge.KindPR)
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12})
	s.target.Title = "Fix the thing"
	s.ci("h1", green).Once()
	s.poll()
	require.Equal(s.T(), "Fix the thing", s.store.get(ch).Title)
	require.Equal(s.T(), "Fix the thing", s.lastBroadcast().Title)

	// A renamed PR: the next poll follows.
	s.target.Title = "Fix the other thing"
	s.ci("h1", green).Once()
	s.poll()
	require.Equal(s.T(), "Fix the other thing", s.store.get(ch).Title)
}

// TestUnresolvedThreads counts the unresolved review threads, on both
// forges, without alerting anyone, and forgets them once the PR/MR is merged.
func (s *WatcherSuite) TestUnresolvedThreads() {
	for _, kind := range []string{forge.KindPR, forge.KindMR} {
		s.Run(kind, func() {
			s.setup(kind)
			s.settings()
			s.store.put(db.PRState{ChannelID: ch, Forge: kind, Number: 12})
			s.forge.threads = threadsOf("T1")
			s.ci("h1", green).Once()
			s.poll()
			require.Empty(s.T(), s.lastBroadcast().Alert)
			require.Equal(s.T(), 1, s.lastBroadcast().UnresolvedThreads)
			require.Equal(s.T(), []string{"T1"}, s.store.get(ch).Threads)
			require.Empty(s.T(), s.store.get(ch).Attention, "threads don't flag the thread")

			// A new thread: the count follows, still no alert.
			s.forge.threads = threadsOf("T1", "T2")
			s.ci("h1", green).Once()
			s.poll()
			require.Empty(s.T(), s.lastBroadcast().Alert)
			require.Equal(s.T(), 2, s.lastBroadcast().UnresolvedThreads)

			// One resolved.
			s.forge.threads = threadsOf("T2")
			s.ci("h1", green).Once()
			s.poll()
			require.Equal(s.T(), 1, s.lastBroadcast().UnresolvedThreads)

			// A listing error keeps what was known.
			s.forge.threads, s.forge.threadsErr = nil, errors.New("boom")
			s.ci("h1", green).Once()
			s.poll()
			require.Equal(s.T(), []string{"T2"}, s.store.get(ch).Threads)
			s.forge.threadsErr = nil

			// Merged: forgotten.
			s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1", Merged: true}, nil).Once()
			s.poll()
			require.Nil(s.T(), s.store.get(ch).Threads)
			require.Zero(s.T(), s.lastBroadcast().UnresolvedThreads)
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestUnresolvedThreadsWithFailure leaves a failure's alert to the failure.
func (s *WatcherSuite) TestUnresolvedThreadsWithFailure() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12})
	s.forge.threads = threadsOf("T1")
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	s.poll()
	require.Equal(s.T(), "PR #12: lint failed", s.lastBroadcast().Alert)
	require.Equal(s.T(), 1, s.lastBroadcast().UnresolvedThreads)
}

// TestConflictWaitsForFix leaves a conflict be while a fix for a failure is
// in flight.
func (s *WatcherSuite) TestConflictWaitsForFix() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"}, MergeArmed: "squash", MergeVia: viaLoop, ArmedSHA: "h0"})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("FAIL", nil).Once()
	require.True(s.T(), s.poll())
	s.conflicting("h1").Once()
	require.True(s.T(), s.poll())
	require.Len(s.T(), s.enqueued, 1)
	st := s.store.get(ch)
	require.Equal(s.T(), events.PRReasonFixSent, st.Reason)
	require.Equal(s.T(), "h1", st.ArmedSHA, "the armed head follows the agent's")
	s.forge.AssertExpectations(s.T())
}

// TestIdlePoll polls an open PR/MR slowly once it isn't watched, and stops
// once it's closed or gone.
func (s *WatcherSuite) TestIdlePoll() {
	s.settings()
	s.target.PR.IdlePollSec = 600
	idle := 600 * time.Second
	e := s.w.entry(ch)
	s.w.Kick(ch)
	s.ci("h1", green).Once()
	s.w.Poll(s.ctx, ch)
	require.Equal(s.T(), s.now.Add(time.Duration(s.target.PR.PollSec)*time.Second), e.due, "within the linger")
	require.True(s.T(), s.store.get(ch).Open)

	s.now = s.now.Add(time.Hour)
	s.ci("h1", green).Once()
	s.w.Poll(s.ctx, ch)
	require.Equal(s.T(), s.now.Add(idle), e.due)

	// Errors keep polling an open PR/MR.
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(nil, errors.New("gh")).Once()
	s.w.Poll(s.ctx, ch)
	require.Equal(s.T(), s.now.Add(idle), e.due)
	s.resolveErr = errors.New("gh")
	s.w.Poll(s.ctx, ch)
	require.Equal(s.T(), s.now.Add(time.Duration(config.DefaultPRIdlePollSec)*time.Second), e.due)
	s.resolveErr = nil

	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1", Closed: true}, nil).Once()
	s.w.Poll(s.ctx, ch)
	require.True(s.T(), e.due.IsZero())
	require.False(s.T(), s.store.get(ch).Open)

	// A PR/MR that's gone is no longer open.
	s.store.put(db.PRState{ChannelID: ch, Open: true})
	s.target = nil
	s.w.Poll(s.ctx, ch)
	require.True(s.T(), e.due.IsZero())
	require.False(s.T(), s.store.get(ch).Open)
	s.forge.AssertExpectations(s.T())
}

// TestFixLoop sends a failure on the agent's commit to the agent, follows
// the fix run and clears on green, on both forges.
func (s *WatcherSuite) TestFixLoop() {
	for _, kind := range []string{forge.KindPR, forge.KindMR} {
		s.Run(kind, func() {
			s.setup(kind)
			s.settings()
			s.store.put(db.PRState{ChannelID: ch, Forge: kind, Number: 12, AgentSHAs: []string{"aaaaaaa1"}})
			s.ci("aaaaaaa1", failing).Once()
			s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
			s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("FAIL lint", nil).Once()

			require.True(s.T(), s.poll())
			st := s.store.get(ch)
			require.Equal(s.T(), events.PRAttentionFixing, st.Attention)
			require.Equal(s.T(), events.PRReasonFixSent, st.Reason)
			require.Equal(s.T(), 1, st.Attempts)
			require.Len(s.T(), s.enqueued, 1)
			require.Contains(s.T(), s.enqueued[0], "CI failed on aaaaaaa for "+label(s.target))
			require.Contains(s.T(), s.enqueued[0], "FAIL lint")
			require.Equal(s.T(), []string{"checks_failed: Sent the failed checks on aaaaaaa to the agent. (p1)"}, s.store.logged())
			// The closing paragraph is one line: the chat breaks at each newline.
			require.Contains(s.T(), s.enqueued[0], "unrelated to this branch (flaky test, infra, base branch), don't change code — re-run it with `")
			if kind == forge.KindMR {
				require.Contains(s.T(), s.enqueued[0], "`glab ci retry 77`")
			} else {
				require.Contains(s.T(), s.enqueued[0], "`gh run rerun 70 --failed`")
			}
			require.Equal(s.T(), events.PRAttentionFixing, s.lastBroadcast().Attention)

			// While the fix is in flight, a poll doesn't act.
			s.ci("aaaaaaa1", failing).Once()
			require.True(s.T(), s.poll())
			require.Len(s.T(), s.enqueued, 1)

			// The fix run commits a new head.
			s.head = "aaaaaaa1"
			s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "running"})
			s.head = "bbbbbbb2"
			s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "completed"})
			require.Contains(s.T(), s.store.get(ch).AgentSHAs, "bbbbbbb2")

			s.ci("bbbbbbb2", pending).Once()
			require.True(s.T(), s.poll())
			require.Empty(s.T(), s.store.get(ch).Attention)

			s.ci("bbbbbbb2", green).Once()
			require.False(s.T(), s.poll())
			st = s.store.get(ch)
			require.Zero(s.T(), st.Attempts)
			require.False(s.T(), st.Watching)
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestGuards flags a failure for the owner whenever a guard stops the
// auto-fix.
func (s *WatcherSuite) TestGuards() {
	off := false
	tests := []struct {
		name    string
		state   db.PRState
		cfg     func(*config.PRConfig)
		checks  []forge.FailedCheck
		log     string
		notice  string
		reason  string
		noCheck bool
	}{
		{name: "someone else's commit", state: db.PRState{AgentSHAs: []string{"other"}}, reason: events.PRReasonNotAgent},
		{name: "auto-fix off in config", state: db.PRState{AgentSHAs: []string{"h1"}}, cfg: func(c *config.PRConfig) { c.Events.ChecksFailed.Enabled = false }, reason: events.PRReasonAutoFixOff},
		{name: "auto-fix off for the thread", state: db.PRState{AgentSHAs: []string{"h1"}, EventOverrides: map[string]bool{config.PREventChecksFailed: off}}, reason: events.PRReasonAutoFixOff},
		{name: "attempts used up", state: db.PRState{AgentSHAs: []string{"h1"}, Attempts: 3, LastFailedSHA: "h0"}, notice: "after 3 attempts", reason: events.PRReasonMaxAttempts},
		{name: "same failure again", state: db.PRState{AgentSHAs: []string{"h1"}, Attempts: 1, LastFailedSHA: "h0", LastLogHash: forge.LogHash("ci / lint\nFAIL\n")}, log: "FAIL", notice: "same failure came back", reason: events.PRReasonSameFailure},
		{name: "the fix pushed nothing", state: db.PRState{AgentSHAs: []string{"h1"}, Attempts: 1, LastFailedSHA: "h1"}, notice: "pushed no new commit", reason: events.PRReasonNoNewCommit},
		{name: "infra again after a re-run", state: db.PRState{AgentSHAs: []string{"h1"}, InfraRetriedSHA: "h1"}, checks: []forge.FailedCheck{infra}, notice: "infrastructure reasons after a re-run", reason: events.PRReasonInfraAgain},
	}
	for _, kind := range []string{forge.KindPR, forge.KindMR} {
		for _, tc := range tests {
			s.Run(kind+"/"+tc.name, func() {
				s.setup(kind)
				s.settings()
				if tc.cfg != nil {
					tc.cfg(&s.target.PR)
				}
				st := tc.state
				st.ChannelID, st.Forge, st.Number = ch, kind, 12
				s.store.put(st)
				s.ci("h1", failing).Once()
				checks := tc.checks
				if checks == nil {
					checks = []forge.FailedCheck{lint}
				}
				s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(checks, nil).Once()
				s.forge.On("Log", mock.Anything, mock.Anything, mock.Anything).Return(tc.log, nil).Maybe()

				require.False(s.T(), s.poll())
				got := s.store.get(ch)
				require.Equal(s.T(), events.PRAttentionFailed, got.Attention)
				require.Equal(s.T(), "h1", got.LastFailedSHA)
				require.Equal(s.T(), tc.reason, got.Reason)
				require.Equal(s.T(), checks, got.Failed)
				require.Empty(s.T(), s.enqueued)
				b := s.lastBroadcast()
				require.Equal(s.T(), label(s.target)+": "+checks[0].Name+" failed", b.Alert)
				require.Equal(s.T(), checks, b.Failed)
				require.Equal(s.T(), tc.reason, b.Reason)
				if tc.notice == "" {
					require.Empty(s.T(), s.notices)
					require.Empty(s.T(), s.store.logged())
				} else {
					require.Len(s.T(), s.notices, 1)
					require.Contains(s.T(), s.notices[0], tc.notice)
					require.Equal(s.T(), []string{"stopped: " + s.notices[0] + " (n1)"}, s.store.logged())
				}

				// Flagged once: the next poll leaves it be.
				s.ci("h1", failing).Once()
				require.False(s.T(), s.poll())
				s.forge.AssertExpectations(s.T())

				// A new head that's still running clears the flag.
				s.ci("h2", pending).Once()
				require.True(s.T(), s.poll())
				got = s.store.get(ch)
				require.Empty(s.T(), got.Attention)
				require.Empty(s.T(), got.Reason)
				require.Nil(s.T(), got.Failed)
			})
		}
	}
}

// TestBackfill fills in the reason and the failed checks of a failure
// flagged before Loop kept them, once.
func (s *WatcherSuite) TestBackfill() {
	s.settings()
	s.head = "c0ffee1"
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Attention: events.PRAttentionFailed, LastFailedSHA: "h1"})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(nil, errors.New("gh")).Once()
	require.False(s.T(), s.poll())
	got := s.store.get(ch)
	require.Equal(s.T(), events.PRReasonNotAgent, got.Reason)
	require.Nil(s.T(), got.Failed)

	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	require.False(s.T(), s.poll())
	b := s.lastBroadcast()
	require.Equal(s.T(), []forge.FailedCheck{lint}, b.Failed)
	require.Equal(s.T(), events.PRReasonNotAgent, b.Reason)
	require.Equal(s.T(), "c0ffee1", b.CheckoutSHA)

	// Both kept: no more listing.
	s.ci("h1", failing).Once()
	require.False(s.T(), s.poll())
	s.forge.AssertExpectations(s.T())
}

// TestInfraRerun re-runs infra failures once.
func (s *WatcherSuite) TestInfraRerun() {
	s.setup(forge.KindMR)
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindMR, Number: 12, AgentSHAs: []string{"h1"}})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{infra}, nil).Once()
	s.forge.On("Rerun", mock.Anything, s.target.Ref, infra).Return(nil).Once()
	require.True(s.T(), s.poll())
	st := s.store.get(ch)
	require.Equal(s.T(), "h1", st.InfraRetriedSHA)
	require.Empty(s.T(), st.Attention)
	require.Contains(s.T(), s.notices[0], "re-running it once")
	require.Equal(s.T(), []string{"rerun: " + s.notices[0] + " (n1)"}, s.store.logged())

	// A failed re-run flags it.
	s.setup(forge.KindMR)
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindMR, Number: 12, AgentSHAs: []string{"h1"}})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{infra}, nil).Once()
	s.forge.On("Rerun", mock.Anything, s.target.Ref, infra).Return(errors.New("denied")).Once()
	require.False(s.T(), s.poll())
	require.Equal(s.T(), events.PRAttentionFailed, s.store.get(ch).Attention)
}

func (s *WatcherSuite) TestPollEnds() {
	s.settings()
	// Merged: nothing watched, nothing armed.
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Watching: true, Attention: "failed", MergeArmed: "squash", MergeVia: viaForge})
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h", Merged: true}, nil).Once()
	require.False(s.T(), s.poll())
	st := s.store.get(ch)
	require.Equal(s.T(), db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12}, st)
	require.True(s.T(), s.lastBroadcast().Merged)
	require.Nil(s.T(), s.lastBroadcast().MergeMethods, "no merge settings once merged")

	// No PR: cleared once, quietly after. Its number and title go too.
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Title: "Fix the thing", Watching: true})
	s.target = nil
	n := len(s.broadcasts)
	require.False(s.T(), s.poll())
	require.Equal(s.T(), db.PRState{ChannelID: ch}, s.store.get(ch))
	require.Equal(s.T(), events.PREventData{ChannelID: ch}, s.lastBroadcast())
	require.False(s.T(), s.poll())
	require.Len(s.T(), s.broadcasts, n+1)
}

// TestPollClearsStaleThreads clears the review threads a checkout kept after
// leaving its PR's branch, so they stop counting.
func (s *WatcherSuite) TestPollClearsStaleThreads() {
	s.store.put(db.PRState{ChannelID: ch, Threads: []string{"T1"}})
	s.target = nil
	require.False(s.T(), s.poll())
	require.Equal(s.T(), db.PRState{ChannelID: ch}, s.store.get(ch))
	require.Equal(s.T(), []events.PREventData{{ChannelID: ch}}, s.broadcasts)
	require.False(s.T(), s.poll())
	require.Len(s.T(), s.broadcasts, 1, "quiet once cleared")
}

func (s *WatcherSuite) TestPollErrors() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Watching: true})

	s.resolveErr = errors.New("gh down")
	require.True(s.T(), s.poll(), "keeps watching through a lookup error")
	s.resolveErr = nil

	s.target.Kind = "other"
	require.True(s.T(), s.poll(), "no forge for the kind")
	s.target.Kind = forge.KindPR

	s.forge.On("Status", mock.Anything, s.target.Ref).Return(nil, errors.New("boom")).Once()
	require.True(s.T(), s.poll())

	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"}})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(nil, errors.New("boom")).Once()
	require.True(s.T(), s.poll())

	s.store.getErr = errors.New("db")
	require.False(s.T(), s.poll())
	s.store.getErr = nil

	s.store.saveErr = errors.New("db")
	s.ci("h1", green).Once()
	require.False(s.T(), s.poll())
	s.forge.AssertExpectations(s.T())
}

// TestNewPRStartsOver resets the counters for another PR, keeping the
// agent's commits and the thread's override.
func (s *WatcherSuite) TestNewPRStartsOver() {
	s.settings()
	on := true
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 3, AgentSHAs: []string{"h1"}, Attempts: 3, Attention: "failed", EventOverrides: map[string]bool{config.PREventConflict: on}, MergeArmed: "merge"})
	s.ci("h1", pending).Once()
	s.poll()
	require.Equal(s.T(), db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1"}, EventOverrides: map[string]bool{config.PREventConflict: on}, Watching: true, Open: true}, s.store.get(ch))
}

func (s *WatcherSuite) TestLoopMerge() {
	s.forge.On("MergeSettings", mock.Anything, mock.Anything).Return(forge.MergeSettings{}, errors.New("no settings")).Maybe()
	armed := db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, AgentSHAs: []string{"h1", "h2"}, MergeArmed: "merge", MergeVia: viaLoop, ArmedSHA: "h1"}

	// The agent's new head moves the armed head along.
	s.store.put(armed)
	s.ci("h2", pending).Once()
	s.poll()
	require.Equal(s.T(), "h2", s.store.get(ch).ArmedSHA)

	// Green and clean: merged once.
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h2", Checks: green, MergeState: forge.MergeClean}, nil).Once()
	s.forge.On("Merge", mock.Anything, s.target.Ref, "merge").Return(nil).Once()
	require.True(s.T(), s.poll(), "watched until it reads merged")
	require.Empty(s.T(), s.store.get(ch).MergeArmed)

	// A failed merge disarms with a notice.
	s.store.put(armed)
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h1", Checks: green, MergeState: forge.MergeClean}, nil).Once()
	s.forge.On("Merge", mock.Anything, s.target.Ref, "merge").Return(errors.New("blocked")).Once()
	require.False(s.T(), s.poll())
	require.Contains(s.T(), s.notices[0], "Merge when ready failed: blocked")

	// Green but not clean: still armed.
	s.store.put(armed)
	s.ci("h1", green).Once()
	require.True(s.T(), s.poll())
	require.Equal(s.T(), "merge", s.store.get(ch).MergeArmed)

	// Someone else's head disarms, failing too.
	s.store.put(armed)
	s.ci("h9", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	require.False(s.T(), s.poll())
	require.Empty(s.T(), s.store.get(ch).MergeArmed)
	require.Contains(s.T(), s.notices[1], "Merge when ready was cancelled: h9")
	require.Equal(s.T(), []string{
		"merge: Merged PR #12 (merge) once the checks passed. ()",
		"merge: Merge when ready failed: blocked (n1)",
		"merge: " + s.notices[1] + " (n2)",
	}, s.store.logged())
	s.forge.AssertExpectations(s.T())
}

func (s *WatcherSuite) TestAgentStatus() {
	// A thread's run told to its parent is ignored.
	s.w.agentStatus(s.ctx, "parent", events.AgentStatusEventData{Status: "running", ThreadID: ch})
	s.w.mu.Lock()
	_, ok := s.w.entries["parent"]
	s.w.mu.Unlock()
	require.False(s.T(), ok)

	// A run that didn't move the head records nothing.
	s.head = "h1"
	s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "running"})
	s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "pending"})
	s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "error", ThreadID: ch})
	require.Empty(s.T(), s.store.get(ch).AgentSHAs)
	e := s.w.entry(ch)
	require.Equal(s.T(), s.now, e.due, "kicked")

	// The async entry point.
	s.head = ""
	s.w.AgentStatus(ch, events.AgentStatusEventData{Status: "running"})
	require.Eventually(s.T(), func() bool {
		s.w.mu.Lock()
		defer s.w.mu.Unlock()
		return e.running
	}, time.Second, time.Millisecond)
}

func (s *WatcherSuite) TestChannelUpdated() {
	// No commit: a rename or the like.
	s.w.channelUpdated(s.ctx, events.ChannelUpdatedData{ChannelID: ch})
	require.True(s.T(), s.w.entry(ch).due.IsZero())

	// Someone else's commit: watched, not recorded.
	s.w.channelUpdated(s.ctx, events.ChannelUpdatedData{ChannelID: ch, Commit: "h1"})
	require.Empty(s.T(), s.store.get(ch).AgentSHAs)
	require.Equal(s.T(), s.now, s.w.entry(ch).due)

	// A commit while the agent runs is its own; told twice, recorded once.
	s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "running"})
	s.w.channelUpdated(s.ctx, events.ChannelUpdatedData{ChannelID: ch, Commit: "h2"})
	s.w.channelUpdated(s.ctx, events.ChannelUpdatedData{ChannelID: ch, Commit: "h2"})
	require.Equal(s.T(), []string{"h2"}, s.store.get(ch).AgentSHAs)

	// Just after the run, within the grace period, too.
	s.w.agentStatus(s.ctx, ch, events.AgentStatusEventData{Status: "completed"})
	s.now = s.now.Add(10 * time.Second)
	s.w.ChannelUpdated(events.ChannelUpdatedData{ChannelID: ch, Commit: "h3"})
	e := s.w.entry(ch)
	require.Eventually(s.T(), func() bool {
		s.w.mu.Lock()
		defer s.w.mu.Unlock()
		return e.until.Equal(s.now.Add(defaultLinger))
	}, time.Second, time.Millisecond)
	require.Len(s.T(), s.store.get(ch).AgentSHAs, 2)
}

func (s *WatcherSuite) TestRecordSHA() {
	var shas []string
	for i := range maxAgentSHAs {
		shas = append(shas, fmt.Sprint(i))
	}
	s.store.put(db.PRState{ChannelID: ch, AgentSHAs: shas})
	s.w.recordSHA(s.ctx, ch, "new")
	got := s.store.get(ch).AgentSHAs
	require.Len(s.T(), got, maxAgentSHAs)
	require.Equal(s.T(), "1", got[0])
	require.Equal(s.T(), "new", got[maxAgentSHAs-1])
	s.w.recordSHA(s.ctx, ch, "new")
	require.Equal(s.T(), got, s.store.get(ch).AgentSHAs, "recorded once")

	s.store.getErr = errors.New("db")
	s.w.recordSHA(s.ctx, ch, "newer")
	s.store.getErr = nil
	require.NotContains(s.T(), s.store.get(ch).AgentSHAs, "newer")
}

func (s *WatcherSuite) TestStatus() {
	s.settings()
	s.ci("h1", pending).Once()
	got := s.w.Status(s.ctx, ch)
	require.Equal(s.T(), "h1", got.HeadSHA)
	require.Equal(s.T(), []string{"squash", "merge"}, got.MergeMethods)
	require.Equal(s.T(), "squash", got.MergeMethod)
	require.Equal(s.T(), map[string]events.PREventSwitch{
		config.PREventChecksFailed: {Enabled: true, Default: true},
		config.PREventConflict:     {},
		config.PREventComments:     {},
		config.PREventBehind:       {},
	}, got.Events)
	require.Equal(s.T(), 3, got.MaxAttempts)
	got.HeadSHA = "changed"
	require.Equal(s.T(), "h1", s.w.Status(s.ctx, ch).HeadSHA, "served from memory, a copy")

	s.target = nil
	require.Nil(s.T(), s.w.Status(s.ctx, "nopr"))
}

func (s *WatcherSuite) TestFlags() {
	s.store.put(db.PRState{ChannelID: "a", Attention: "failed"})
	s.store.put(db.PRState{ChannelID: "b"})
	s.store.put(db.PRState{ChannelID: "c", Attention: "conflict"})
	s.store.put(db.PRState{ChannelID: "d", Attention: "fixing", Threads: []string{"T1", "T2"}})
	s.store.put(db.PRState{ChannelID: "e", Threads: []string{"T1"}})
	s.store.put(db.PRState{ChannelID: "f", Forge: "mr", Number: 7, Title: "Fix the thing"})
	s.store.put(db.PRState{ChannelID: "g", Forge: "pr", Title: "no number, nothing to show"})
	got, err := s.w.Flags(s.ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]events.PRFlags{
		"a": {Attention: events.PRAttentionFailed},
		"c": {Attention: events.PRAttentionConflict},
		"d": {Attention: events.PRAttentionFixing, UnresolvedThreads: 2},
		"e": {UnresolvedThreads: 1},
		"f": {Kind: "mr", Number: 7, Title: "Fix the thing"},
	}, got)

	s.store.listErr = errors.New("db")
	_, err = s.w.Flags(s.ctx)
	require.Error(s.T(), err)
}

func (s *WatcherSuite) TestSetEvent() {
	on, off := true, false
	require.NoError(s.T(), s.w.SetEvent(s.ctx, ch, config.PREventChecksFailed, &off))
	require.NoError(s.T(), s.w.SetEvent(s.ctx, ch, config.PREventConflict, &on))
	require.Equal(s.T(), map[string]bool{config.PREventChecksFailed: false, config.PREventConflict: true}, s.store.get(ch).EventOverrides)
	require.Equal(s.T(), s.now, s.w.entry(ch).due)

	require.NoError(s.T(), s.w.SetEvent(s.ctx, ch, config.PREventChecksFailed, nil))
	require.Equal(s.T(), map[string]bool{config.PREventConflict: true}, s.store.get(ch).EventOverrides)

	require.ErrorIs(s.T(), s.w.SetEvent(s.ctx, ch, "merged", &on), ErrUnknownEvent)
	s.store.saveErr = errors.New("db")
	require.Error(s.T(), s.w.SetEvent(s.ctx, ch, config.PREventConflict, nil))
	s.store.saveErr, s.store.getErr = nil, errors.New("db")
	require.Error(s.T(), s.w.SetEvent(s.ctx, ch, config.PREventConflict, nil))
}

func (s *WatcherSuite) TestFixNow() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Attention: "failed", LastFailedSHA: "h1"})
	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("", errors.New("expired")).Once()
	require.NoError(s.T(), s.w.FixNow(s.ctx, ch))
	require.Contains(s.T(), s.enqueued[0], "(no log available)")
	require.Equal(s.T(), events.PRAttentionFixing, s.store.get(ch).Attention)
	require.Equal(s.T(), events.PRReasonFixAsked, s.store.get(ch).Reason)
	require.Equal(s.T(), events.PRAttentionFixing, s.lastBroadcast().Attention)
	require.Equal(s.T(), []string{"checks_failed: Sent the failed checks on h1 to the agent, as asked. (p1)"}, s.store.logged())

	s.ci("h1", green).Once()
	require.ErrorIs(s.T(), s.w.FixNow(s.ctx, ch), ErrNothingToFix)

	// A merge conflict goes to the agent, whoever made the head and with
	// the conflict event off, ahead of the failure.
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Attention: events.PRAttentionConflict, Reason: events.PRReasonNotAgent, Failed: []forge.FailedCheck{lint}})
	s.conflicting("h1").Once()
	require.NoError(s.T(), s.w.FixNow(s.ctx, ch))
	require.Len(s.T(), s.enqueued, 2)
	require.Contains(s.T(), s.enqueued[1], "#conflict")
	st := s.store.get(ch)
	require.Equal(s.T(), events.PRAttentionFixing, st.Attention)
	require.Equal(s.T(), events.PRReasonConflictAsked, st.Reason)
	require.Equal(s.T(), "h1", st.ConflictSentSHA)
	require.Nil(s.T(), st.Failed)
	require.Equal(s.T(), 1, st.Attempts)
	require.Equal(s.T(), "conflict: Sent the merge conflict with main to the agent, as asked. (p2)", s.store.logged()[1])

	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(nil, errors.New("boom")).Once()
	require.Error(s.T(), s.w.FixNow(s.ctx, ch))

	s.ci("h1", failing).Once()
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{{Name: "x"}}, nil).Once()
	s.forge.On("Log", mock.Anything, s.target.Ref, forge.FailedCheck{Name: "x"}).Return("", nil).Once()
	s.store.saveErr = errors.New("db")
	require.Error(s.T(), s.w.FixNow(s.ctx, ch))
	s.store.saveErr = nil

	s.forge.On("Status", mock.Anything, s.target.Ref).Return(nil, errors.New("boom")).Once()
	require.Error(s.T(), s.w.FixNow(s.ctx, ch))

	s.target = nil
	require.ErrorIs(s.T(), s.w.FixNow(s.ctx, ch), ErrNoPR)
	s.store.getErr = errors.New("db")
	require.Error(s.T(), s.w.FixNow(s.ctx, ch))
	s.forge.AssertExpectations(s.T())
}

// TestRerun re-runs each failed GitHub run once, and each failed GitLab job.
func (s *WatcherSuite) TestRerun() {
	other := forge.FailedCheck{ID: "79", RunID: "70", Name: "vet"}
	for _, kind := range []string{forge.KindPR, forge.KindMR} {
		s.Run(kind, func() {
			s.setup(kind)
			s.store.put(db.PRState{ChannelID: ch, Forge: kind, Number: 12})
			s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint, other, infra}, nil).Once()
			s.forge.On("Rerun", mock.Anything, s.target.Ref, lint).Return(nil).Once()
			if kind == forge.KindMR {
				s.forge.On("Rerun", mock.Anything, s.target.Ref, other).Return(nil).Once()
			}
			s.forge.On("Rerun", mock.Anything, s.target.Ref, infra).Return(nil).Once()
			require.NoError(s.T(), s.w.Rerun(s.ctx, ch))
			s.forge.AssertExpectations(s.T())
		})
	}
}

func (s *WatcherSuite) TestRerunErrors() {
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12})
	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
	s.forge.On("Rerun", mock.Anything, s.target.Ref, lint).Return(errors.New("gh")).Once()
	require.EqualError(s.T(), s.w.Rerun(s.ctx, ch), "gh")

	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(nil, nil).Once()
	require.ErrorIs(s.T(), s.w.Rerun(s.ctx, ch), ErrNoFailure)

	s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return(nil, errors.New("boom")).Once()
	require.EqualError(s.T(), s.w.Rerun(s.ctx, ch), "boom")

	s.target = nil
	require.ErrorIs(s.T(), s.w.Rerun(s.ctx, ch), ErrNoPR)
	s.store.getErr = errors.New("db")
	require.Error(s.T(), s.w.Rerun(s.ctx, ch))
	s.forge.AssertExpectations(s.T())
}

// TestLog reads the log of one of the failed checks CI last reported.
func (s *WatcherSuite) TestLog() {
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Failed: []forge.FailedCheck{infra, lint}})
	s.forge.On("Log", mock.Anything, s.target.Ref, lint).Return("FAIL lint", nil).Once()
	got, err := s.w.Log(s.ctx, ch, "77")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "FAIL lint", got)

	_, err = s.w.Log(s.ctx, ch, "1")
	require.ErrorIs(s.T(), err, ErrNoCheck)

	s.target = nil
	_, err = s.w.Log(s.ctx, ch, "77")
	require.ErrorIs(s.T(), err, ErrNoPR)
	s.store.getErr = errors.New("db")
	_, err = s.w.Log(s.ctx, ch, "77")
	require.Error(s.T(), err)
	s.forge.AssertExpectations(s.T())
}

func (s *WatcherSuite) TestArm() {
	tests := []struct {
		name     string
		settings forge.MergeSettings
		method   string
		cfg      string
		enable   error
		ci       *forge.Status
		wantVia  string
		want     string
		wantErr  string
	}{
		{name: "forge auto-merge", settings: forge.MergeSettings{AutoMerge: true, Methods: []string{"squash", "merge"}}, ci: &forge.Status{HeadSHA: "h1"}, wantVia: viaForge, want: "squash"},
		{name: "configured method, Loop merges", settings: forge.MergeSettings{Methods: []string{"squash", "merge"}}, cfg: "merge", ci: &forge.Status{HeadSHA: "h1"}, wantVia: viaLoop, want: "merge"},
		{name: "method not allowed", settings: forge.MergeSettings{Methods: []string{"squash"}}, method: "rebase", wantErr: "doesn't allow rebase"},
		{name: "closed", settings: forge.MergeSettings{Methods: []string{"merge"}}, ci: &forge.Status{Closed: true}, wantErr: "no longer open"},
		{name: "enable fails", settings: forge.MergeSettings{AutoMerge: true, Methods: []string{"merge"}}, ci: &forge.Status{HeadSHA: "h1"}, enable: errors.New("not allowed"), wantErr: "not allowed"},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.target.PR.MergeMethod = tc.cfg
			s.forge.On("MergeSettings", mock.Anything, s.target.Ref).Return(tc.settings, nil)
			if tc.ci != nil {
				s.forge.On("Status", mock.Anything, s.target.Ref).Return(tc.ci, nil)
			}
			s.forge.On("EnableAutoMerge", mock.Anything, s.target.Ref, mock.Anything).Return(tc.enable)
			err := s.w.Arm(s.ctx, ch, tc.method)
			if tc.wantErr != "" {
				require.ErrorContains(s.T(), err, tc.wantErr)
				return
			}
			require.NoError(s.T(), err)
			st := s.store.get(ch)
			require.Equal(s.T(), tc.want, st.MergeArmed)
			require.Equal(s.T(), tc.wantVia, st.MergeVia)
			require.Equal(s.T(), "h1", st.ArmedSHA)
			require.True(s.T(), st.Watching)
		})
	}
}

func (s *WatcherSuite) TestArmErrors() {
	s.store.getErr = errors.New("db")
	require.Error(s.T(), s.w.Arm(s.ctx, ch, ""))
	s.store.getErr = nil

	s.resolveErr = errors.New("gh")
	require.Error(s.T(), s.w.Arm(s.ctx, ch, ""))
	s.resolveErr = nil

	s.forge.On("MergeSettings", mock.Anything, s.target.Ref).Return(forge.MergeSettings{}, errors.New("settings")).Once()
	require.ErrorContains(s.T(), s.w.Arm(s.ctx, ch, ""), "settings")

	s.forge.On("MergeSettings", mock.Anything, s.target.Ref).Return(forge.MergeSettings{Methods: []string{"merge"}}, nil)
	s.forge.On("Status", mock.Anything, s.target.Ref).Return(nil, errors.New("ci")).Once()
	require.ErrorContains(s.T(), s.w.Arm(s.ctx, ch, ""), "ci")

	s.forge.On("Status", mock.Anything, s.target.Ref).Return(&forge.Status{HeadSHA: "h"}, nil).Once()
	s.store.saveErr = errors.New("db")
	require.ErrorContains(s.T(), s.w.Arm(s.ctx, ch, ""), "db")
}

func (s *WatcherSuite) TestCancelMerge() {
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, MergeArmed: "squash", MergeVia: viaForge})
	s.forge.On("DisableAutoMerge", mock.Anything, s.target.Ref).Return(errors.New("gh")).Once()
	require.ErrorContains(s.T(), s.w.CancelMerge(s.ctx, ch), "gh")
	s.forge.On("DisableAutoMerge", mock.Anything, s.target.Ref).Return(nil).Once()
	require.NoError(s.T(), s.w.CancelMerge(s.ctx, ch))
	require.Empty(s.T(), s.store.get(ch).MergeArmed)

	// Loop's own merge needs no forge call.
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, MergeArmed: "squash", MergeVia: viaLoop})
	require.NoError(s.T(), s.w.CancelMerge(s.ctx, ch))

	s.store.saveErr = errors.New("db")
	require.Error(s.T(), s.w.CancelMerge(s.ctx, ch))
	s.target = nil
	require.ErrorIs(s.T(), s.w.CancelMerge(s.ctx, ch), ErrNoPR)
	s.store.getErr = errors.New("db")
	require.Error(s.T(), s.w.CancelMerge(s.ctx, ch))
	s.forge.AssertExpectations(s.T())
}

func (s *WatcherSuite) TestMergeNow() {
	s.forge.On("MergeSettings", mock.Anything, s.target.Ref).Return(forge.MergeSettings{Methods: []string{"merge", "rebase"}}, nil)
	s.forge.On("Merge", mock.Anything, s.target.Ref, "rebase").Return(nil).Once()
	require.NoError(s.T(), s.w.MergeNow(s.ctx, ch, "rebase"))
	s.forge.On("Merge", mock.Anything, s.target.Ref, "merge").Return(errors.New("blocked")).Once()
	require.ErrorContains(s.T(), s.w.MergeNow(s.ctx, ch, ""), "blocked")
	require.ErrorContains(s.T(), s.w.MergeNow(s.ctx, ch, "squash"), "doesn't allow squash")
	s.target = nil
	require.ErrorIs(s.T(), s.w.MergeNow(s.ctx, ch, ""), ErrNoPR)
	s.store.getErr = errors.New("db")
	require.Error(s.T(), s.w.MergeNow(s.ctx, ch, ""))
	s.forge.AssertExpectations(s.T())
}

// TestPublishOnChange broadcasts a poll only when it tells something new.
func (s *WatcherSuite) TestPublishOnChange() {
	s.settings()
	s.ci("h1", pending).Twice()
	s.poll()
	s.poll()
	require.Len(s.T(), s.broadcasts, 1)
}

// TestRun restores the watched threads, polls them and stops with ctx.
func (s *WatcherSuite) TestRun() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Watching: true, Attention: events.PRAttentionFixing, LastFailedSHA: "h1"})
	s.store.put(db.PRState{ChannelID: "idle"})
	s.store.put(db.PRState{ChannelID: "open", Open: true})
	s.ci("h1", failing)
	s.w.Resolve = func(_ context.Context, id string) (*Target, error) {
		if id == "open" {
			return nil, nil
		}
		return s.target, nil
	}
	s.w.PRConfig = func(context.Context, string) (config.PRConfig, bool) { return config.DefaultPRConfig(), true }
	s.w.tick = time.Millisecond
	s.w.configEvery = time.Millisecond
	s.w.now = time.Now
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	go func() {
		s.w.Run(ctx)
		close(done)
	}()
	// Both threads are polled and the config looked at: the restore lists the
	// threads once, each look at the config once more.
	require.Eventually(s.T(), func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.broadcasts) > 0 && !s.store.get("open").Open && s.store.listed() > 1
	}, 10*time.Second, time.Millisecond)
	cancel()
	<-done
	require.Equal(s.T(), events.PRAttentionFixing, s.store.get(ch).Attention, "the restored fix is still in flight")
	require.Empty(s.T(), s.enqueued)
	s.w.mu.Lock()
	_, ok := s.w.entries["idle"]
	s.w.mu.Unlock()
	require.False(s.T(), ok, "an idle thread isn't polled")

	// A failed listing starts with nothing.
	s.store.listErr = errors.New("db")
	ctx, cancel = context.WithCancel(s.ctx)
	cancel()
	s.w.Run(ctx)
}

// TestRunBusy stops while waiting for a free poll slot.
func (s *WatcherSuite) TestRunBusy() {
	s.w.parallel = 1
	s.w.tick = time.Millisecond
	// Once the first poll is released, a slot can be free as the run looks at
	// ctx, and select picks either. Over this many threads it picks ctx.
	const threads = 50
	started, block := make(chan struct{}, threads), make(chan struct{})
	s.target = nil
	s.w.Resolve = func(context.Context, string) (*Target, error) {
		started <- struct{}{}
		<-block
		return nil, nil
	}
	for i := range threads {
		s.w.Kick(fmt.Sprintf("t%d", i))
	}
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	go func() {
		s.w.Run(ctx)
		close(done)
	}()
	// One poll has the only slot, so the run waits to start the next.
	<-started
	cancel()
	close(block)
	<-done
}

// TestCheckTimes tells when the PR/MR was polled and is polled next,
// after each poll, without counting them as a change of its status.
func (s *WatcherSuite) TestCheckTimes() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Open: true})
	s.ci("h1", green).Twice()
	s.w.Poll(s.ctx, ch)
	idle := s.now.Add(time.Duration(config.DefaultPRIdlePollSec) * time.Second)
	require.Len(s.T(), s.broadcasts, 2, "the status, then its poll times")
	require.Zero(s.T(), s.broadcasts[0].NextCheckAt)
	require.Equal(s.T(), s.now.UnixMilli(), s.lastBroadcast().CheckedAt)
	require.Equal(s.T(), idle.UnixMilli(), s.lastBroadcast().NextCheckAt)
	require.Equal(s.T(), idle.UnixMilli(), s.w.Status(s.ctx, ch).NextCheckAt)

	// The same status again: its poll times only.
	s.now = s.now.Add(time.Minute)
	s.w.Poll(s.ctx, ch)
	require.Len(s.T(), s.broadcasts, 3)
	require.Equal(s.T(), s.now.UnixMilli(), s.lastBroadcast().CheckedAt)

	// A kick shows as due now.
	s.w.Kick(ch)
	require.Equal(s.T(), s.now.UnixMilli(), s.w.Status(s.ctx, ch).NextCheckAt)

	// The PR/MR gone: told without poll times.
	s.target = nil
	s.w.Poll(s.ctx, ch)
	require.Len(s.T(), s.broadcasts, 4)
	require.Equal(s.T(), events.PREventData{ChannelID: ch}, s.lastBroadcast())
}

func (s *WatcherSuite) TestConfigChanged() {
	due := func(id string) time.Time {
		s.w.mu.Lock()
		defer s.w.mu.Unlock()
		if e, ok := s.w.entries[id]; ok {
			return e.due
		}
		return time.Time{}
	}

	// Without a way to read the config, nothing is looked at.
	s.store.listErr = errors.New("not reached")
	s.w.configChanged(s.ctx)
	s.store.listErr = nil

	cfgs := map[string]config.PRConfig{"open": config.DefaultPRConfig(), "closed": config.DefaultPRConfig()}
	s.w.PRConfig = func(_ context.Context, id string) (config.PRConfig, bool) {
		cfg, ok := cfgs[id]
		return cfg, ok
	}
	s.store.listErr = errors.New("db")
	s.w.configChanged(s.ctx)
	require.Empty(s.T(), s.w.configs)
	s.store.listErr = nil

	s.store.put(db.PRState{ChannelID: "open", Open: true})
	s.store.put(db.PRState{ChannelID: "closed"})
	s.store.put(db.PRState{ChannelID: "unreadable", Open: true})

	// The first look records the open PR/MRs' config only.
	s.w.configChanged(s.ctx)
	require.Equal(s.T(), map[string]config.PRConfig{"open": config.DefaultPRConfig()}, s.w.configs)
	require.True(s.T(), due("open").IsZero())

	// The same config again polls nothing.
	s.w.configChanged(s.ctx)
	require.True(s.T(), due("open").IsZero())

	// An event turned on in the config has the thread polled now.
	on := config.DefaultPRConfig()
	on.Events.Comments.Enabled = !on.Events.Comments.Enabled
	cfgs["open"] = on
	s.w.configChanged(s.ctx)
	require.Equal(s.T(), s.now, due("open"))
	require.Equal(s.T(), on, s.w.configs["open"])

	// A PR/MR no longer open is forgotten.
	s.store.put(db.PRState{ChannelID: "open"})
	s.w.configChanged(s.ctx)
	require.Empty(s.T(), s.w.configs)
}

func (s *WatcherSuite) TestScheduling() {
	// Watch schedules an unscheduled thread only.
	s.w.Watch(ch)
	e := s.w.entry(ch)
	require.Equal(s.T(), s.now, e.due)
	require.Equal(s.T(), s.now.Add(defaultLinger), e.until)
	s.now = s.now.Add(time.Second)
	s.w.Watch(ch)
	require.Equal(s.T(), s.now.Add(-time.Second), e.due)

	require.Equal(s.T(), []string{ch}, s.w.dueNow())
	require.Empty(s.T(), s.w.dueNow(), "already polling")

	// Within the linger window a thread with no PR stays scheduled.
	s.target = nil
	s.w.Poll(s.ctx, ch)
	require.Equal(s.T(), s.now.Add(time.Duration(config.DefaultPRPollSec)*time.Second), e.due)
	s.now = s.now.Add(time.Hour)
	require.Equal(s.T(), []string{ch}, s.w.dueNow())
	s.w.Poll(s.ctx, ch)
	require.True(s.T(), e.due.IsZero())
	require.Empty(s.T(), s.w.dueNow())
}

func (s *WatcherSuite) TestAgentCommit() {
	require.True(s.T(), agentCommit([]string{"abc1234"}, "abc1234def"))
	require.False(s.T(), agentCommit([]string{"", "abd"}, "abc1234def"))
	require.False(s.T(), agentCommit([]string{""}, ""))
}

func (s *WatcherSuite) TestPrompt() {
	var fcs []forge.FailedCheck
	for i := range maxLogs + 2 {
		fcs = append(fcs, forge.FailedCheck{Name: fmt.Sprintf("c%d", i)})
	}
	s.forge.On("Log", mock.Anything, mock.Anything, mock.Anything).Return("log", nil)
	got, hash := s.w.prompt(s.ctx, s.forge, s.target, &db.PRState{ChannelID: ch}, &forge.Status{HeadSHA: "abc"}, fcs)
	require.Equal(s.T(), 2, strings.Count(got, "(log not included)"))
	require.Contains(s.T(), got, "c0:\n```\nlog\n```")
	require.Contains(s.T(), got, "`gh run rerun <run-id> --failed`")
	require.Len(s.T(), hash, 16)

	require.Equal(s.T(), "`glab ci retry <job-id>`", rerunHint(forge.KindMR, nil))
	require.Equal(s.T(), "`gh run rerun 1 --failed`, `gh run rerun 2 --failed`",
		rerunHint(forge.KindPR, []forge.FailedCheck{{RunID: "1"}, {RunID: "1"}, {RunID: "2"}}))
	require.Equal(s.T(), "PR #12: c0, c1, c2 and 4 more failed", alertText(s.target, fcs))
	require.Equal(s.T(), "PR #12: CI failed", alertText(s.target, nil))
	require.Equal(s.T(), "abc", short("abc"))
}

// TestOneAlertPerFailure alerts a failure on a PR/MR that threads share,
// through a shared checkout, in one of them: the thread whose agent pushed
// the head, or else the first to see it. Only that thread's pill lights.
func (s *WatcherSuite) TestOneAlertPerFailure() {
	const sibling = "th2"
	tests := []struct {
		name string
		// other is the sibling's stored state, when it has one.
		other   *db.PRState
		listErr error
		// order is the threads in the order they poll.
		order []string
		// alerts is the thread that alerts, "" for none.
		alerts string
	}{
		{name: "the first to see it", order: []string{ch, sibling}, alerts: ch},
		{name: "the first to see it, polled the other way", order: []string{sibling, ch}, alerts: sibling},
		{name: "the thread whose agent pushed it", other: &db.PRState{ChannelID: sibling, Open: true, AgentSHAs: []string{"h1"}}, order: []string{ch, sibling}, alerts: sibling},
		{name: "the agent's thread after another claimed it", other: &db.PRState{ChannelID: sibling, AgentSHAs: []string{"h1"}}, order: []string{ch, sibling}, alerts: ch + "," + sibling},
		{name: "a closed thread's agent commit doesn't count", other: &db.PRState{ChannelID: sibling, AgentSHAs: []string{"h1"}}, order: []string{ch}, alerts: ch},
		{name: "a state list error alerts rather than drop it", listErr: errors.New("boom"), order: []string{ch, sibling}, alerts: ch + "," + sibling},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			s.target.PR.Events.ChecksFailed.Enabled = false
			s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12})
			if tc.other != nil {
				o := *tc.other
				o.Forge, o.Number = forge.KindPR, 12
				s.store.put(o)
			}
			s.store.listErr = tc.listErr
			var alerted []string
			for _, id := range tc.order {
				s.ci("h1", failing).Once()
				s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
				s.w.poll(s.ctx, id, s.w.entry(id))
				got := s.store.get(id)
				if s.lastBroadcast().Alert != "" {
					require.Equal(s.T(), "PR #12: lint failed", s.lastBroadcast().Alert)
					require.Equal(s.T(), events.PRAttentionFailed, got.Attention)
					alerted = append(alerted, id)
				} else {
					require.Empty(s.T(), got.Attention)
					require.Equal(s.T(), events.PRReasonElsewhere, got.Reason)
					require.Equal(s.T(), []forge.FailedCheck{lint}, got.Failed)
				}
			}
			require.Equal(s.T(), tc.alerts, strings.Join(alerted, ","))
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestNewHeadAlertsAgain alerts a failure on a new head once more, in the
// thread that sees it first.
func (s *WatcherSuite) TestNewHeadAlertsAgain() {
	const sibling = "th2"
	s.settings()
	s.target.PR.Events.ChecksFailed.Enabled = false
	alert := func(id, head string) string {
		s.ci(head, failing).Once()
		s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
		s.w.poll(s.ctx, id, s.w.entry(id))
		return s.lastBroadcast().Alert
	}
	require.NotEmpty(s.T(), alert(ch, "h1"))
	require.Empty(s.T(), alert(sibling, "h1"))
	require.NotEmpty(s.T(), alert(sibling, "h2"))
	require.Empty(s.T(), alert(ch, "h2"))
}

// TestAlertedElsewhere keeps a thread whose failure another thread shows
// dark on later polls of that head, without listing the failed checks
// again, while that thread still shows it; once it doesn't, the thread
// shows it itself. A new head's checks clear why it was dark.
func (s *WatcherSuite) TestAlertedElsewhere() {
	const sibling = "th2"
	holder := db.PRState{ChannelID: sibling, Forge: forge.KindPR, Number: 12, Open: true, LastFailedSHA: "h1", Attention: events.PRAttentionFailed}
	tests := []struct {
		name    string
		other   *db.PRState
		listErr error
		// shows is whether the thread lights its pill and alerts.
		shows bool
	}{
		{name: "the other thread still shows it", other: &holder},
		{name: "the other thread is fixing it", other: &db.PRState{ChannelID: sibling, Forge: forge.KindPR, Number: 12, Open: true, LastFailedSHA: "h1", Attention: events.PRAttentionFixing}},
		{name: "the state can't be listed", listErr: errors.New("boom")},
		{name: "the other thread is gone", shows: true},
		{name: "the other thread's pill cleared", other: &db.PRState{ChannelID: sibling, Forge: forge.KindPR, Number: 12, Open: true, LastFailedSHA: "h1"}, shows: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.setup(forge.KindPR)
			s.settings()
			s.target.PR.Events.ChecksFailed.Enabled = false
			s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, Open: true, LastFailedSHA: "h1", Reason: events.PRReasonElsewhere, Failed: []forge.FailedCheck{lint}})
			if tc.other != nil {
				s.store.put(*tc.other)
			}
			s.ci("h1", failing).Once()
			if tc.shows {
				s.forge.On("FailedChecks", mock.Anything, s.target.Ref).Return([]forge.FailedCheck{lint}, nil).Once()
			}
			s.store.listErr = tc.listErr
			s.w.poll(s.ctx, ch, s.w.entry(ch))
			got := s.store.get(ch)
			if tc.shows {
				require.Equal(s.T(), events.PRAttentionFailed, got.Attention)
				require.Equal(s.T(), "PR #12: lint failed", s.lastBroadcast().Alert)
			} else {
				require.Empty(s.T(), got.Attention)
				require.Equal(s.T(), events.PRReasonElsewhere, got.Reason)
				require.Empty(s.T(), s.lastBroadcast().Alert)
			}
			s.forge.AssertExpectations(s.T())
		})
	}
}

// TestAlertedElsewhereNewHead clears why a thread was dark once a new
// head's checks run.
func (s *WatcherSuite) TestAlertedElsewhereNewHead() {
	s.settings()
	s.store.put(db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12, LastFailedSHA: "h1", Reason: events.PRReasonElsewhere, Failed: []forge.FailedCheck{lint}})
	s.ci("h2", pending).Once()
	s.w.poll(s.ctx, ch, s.w.entry(ch))
	got := s.store.get(ch)
	require.Empty(s.T(), got.Reason)
	require.Nil(s.T(), got.Failed)
}

// A PR watch's prompt is Loop's, so a search for the user's own messages
// leaves it out.
func (s *WatcherSuite) TestAuthorIsALoopPrompt() {
	require.Contains(s.T(), db.LoopPromptAuthors, AuthorID)
}

// TestRecordFails leaves the log, and the id the PR/MR tab sees, as they
// were when an entry can't be added.
func (s *WatcherSuite) TestRecordFails() {
	st := &db.PRState{ChannelID: ch, Forge: forge.KindPR, Number: 12}
	s.w.record(s.ctx, st, LogMerge, "h1", "merged", "")
	s.store.logErr = errors.New("disk full")
	s.w.notice(s.ctx, st, LogRerun, "h1", "re-running")
	require.Equal(s.T(), []string{"re-running"}, s.notices, "the notice is posted all the same")
	require.Equal(s.T(), []string{"merge: merged ()"}, s.store.logged())
	s.w.publish(s.w.entry(ch), events.PREventData{ChannelID: ch})
	require.Equal(s.T(), int64(1), s.lastBroadcast().LogID)
}

func TestPlural(t *testing.T) {
	require.Equal(t, "1 review thread", plural(1, "review thread"))
	require.Equal(t, "3 review threads", plural(3, "review thread"))
}
