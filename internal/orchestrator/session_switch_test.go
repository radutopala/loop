package orchestrator

import (
	"context"
	"errors"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/types"
)

func (s *OrchestratorSuite) TestSwitchSession() {
	tests := []struct {
		name         string
		running      bool
		inUse        bool
		inUseErr     error
		gone         bool
		chErr        error
		forkErr      error
		saveErr      error
		wantDeferred bool
		wantErr      string
		wantSaved    string // the session id saved, "" for none
	}{
		{name: "idle switches now", wantSaved: "sess-2"},
		{name: "shared session is copied", inUse: true, wantSaved: "sess-copy"},
		{name: "in-use check fails", inUseErr: errors.New("db"), wantErr: "db"},
		{name: "update fails", saveErr: errors.New("db"), wantErr: "db", wantSaved: "sess-2"},
		{name: "channel unreadable", inUse: true, chErr: errors.New("db"), wantErr: "db"},
		{name: "channel gone", inUse: true, gone: true, wantErr: "channel ch1 not found"},
		{name: "copy fails", inUse: true, forkErr: errors.New("no transcript"), wantErr: "no transcript"},
		{name: "running defers", running: true, wantDeferred: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			ch := &db.Channel{ChannelID: "ch1", DirPath: "/work"}
			if tc.gone {
				ch = nil
			}
			s.store.On("SessionInUse", s.ctx, "sess-2", "ch1").Return(tc.inUse, tc.inUseErr).Maybe()
			s.store.On("GetChannel", s.ctx, "ch1").Return(ch, tc.chErr).Maybe()
			s.forker.On("Fork", "/work", "sess-2", "/work", "").Return("sess-copy", tc.forkErr).Maybe()
			s.store.On("UpdateSessionID", s.ctx, "ch1", mock.Anything).Return(tc.saveErr).Maybe()
			if tc.running {
				s.orch.sessionRunStarted("ch1")
			}

			deferred, err := s.orch.SwitchSession(s.ctx, "ch1", "sess-2")

			require.Equal(s.T(), tc.wantDeferred, deferred)
			if tc.wantErr != "" {
				require.ErrorContains(s.T(), err, tc.wantErr)
			} else {
				require.NoError(s.T(), err)
			}
			if tc.wantSaved != "" {
				s.store.AssertCalled(s.T(), "UpdateSessionID", s.ctx, "ch1", tc.wantSaved)
			} else {
				s.store.AssertNotCalled(s.T(), "UpdateSessionID", mock.Anything, mock.Anything, mock.Anything)
			}
		})
	}
}

func (s *OrchestratorSuite) TestRewindSession() {
	tests := []struct {
		name         string
		sessionID    string
		running      bool
		forkErr      error
		saveErr      error
		wantDeferred bool
		wantErr      string
		wantSaved    *string // the session id saved, nil for none
	}{
		{name: "cut copies the session there", sessionID: "sess-1", wantSaved: new("sess-cut")},
		{name: "copying the cut fails", sessionID: "sess-1", forkErr: errors.New("no transcript"), wantErr: "no transcript"},
		{name: "saving the cut fails", sessionID: "sess-1", saveErr: errors.New("db"), wantErr: "db", wantSaved: new("sess-cut")},
		{name: "before the first prompt starts fresh", wantSaved: new("")},
		{name: "clearing the session fails", saveErr: errors.New("db"), wantErr: "db", wantSaved: new("")},
		{name: "running defers", sessionID: "sess-1", running: true, wantDeferred: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			resumeAt := ""
			if tc.sessionID != "" {
				resumeAt = "a-2"
			}
			s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/work"}, nil).Maybe()
			s.forker.On("Fork", "/work", "sess-1", "/work", "a-2").Return("sess-cut", tc.forkErr).Maybe()
			s.store.On("UpdateSessionID", s.ctx, "ch1", mock.Anything).Return(tc.saveErr).Maybe()
			if tc.running {
				s.orch.sessionRunStarted("ch1")
			}

			deferred, err := s.orch.RewindSession(s.ctx, "ch1", tc.sessionID, resumeAt)

			require.Equal(s.T(), tc.wantDeferred, deferred)
			if tc.wantErr != "" {
				require.ErrorContains(s.T(), err, tc.wantErr)
			} else {
				require.NoError(s.T(), err)
			}
			// A cut never asks whether the session is shared: it always forks.
			s.store.AssertNotCalled(s.T(), "SessionInUse", mock.Anything, mock.Anything, mock.Anything)
			if tc.wantSaved != nil {
				s.store.AssertCalled(s.T(), "UpdateSessionID", s.ctx, "ch1", *tc.wantSaved)
			} else {
				s.store.AssertNotCalled(s.T(), "UpdateSessionID", mock.Anything, mock.Anything, mock.Anything)
			}
		})
	}
}

// TestRewindSessionDeferred: a rewind asked for mid-run lands once the run
// ends, cut where it was asked.
func (s *OrchestratorSuite) TestRewindSessionDeferred() {
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/work"}, nil).Once()
	s.forker.On("Fork", "/work", "sess-1", "/work", "a-2").Return("sess-cut", nil).Once()
	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-cut").Return(nil).Once()
	s.orch.sessionRunStarted("ch1")
	deferred, err := s.orch.RewindSession(s.ctx, "ch1", "sess-1", "a-2")
	require.NoError(s.T(), err)
	require.True(s.T(), deferred)
	s.forker.AssertNotCalled(s.T(), "Fork", mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	s.orch.sessionRunDone(s.ctx, "ch1")
	s.store.AssertExpectations(s.T())
	s.forker.AssertExpectations(s.T())
}

// TestSessionRunDone covers a switch deferred during a run: applied once the
// run ends, only in its own channel, and a failure is only logged.
func (s *OrchestratorSuite) TestSessionRunDone() {
	tests := []struct {
		name    string
		saveErr error
	}{
		{name: "applies the deferred switch"},
		{name: "failure is logged", saveErr: errors.New("db")},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.store.On("SessionInUse", s.ctx, "sess-2", "ch1").Return(false, nil).Once()
			s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-2").Return(tc.saveErr).Once()
			s.orch.sessionRunStarted("ch1")
			s.orch.sessionRunStarted("ch2")
			deferred, err := s.orch.SwitchSession(s.ctx, "ch1", "sess-2")
			require.NoError(s.T(), err)
			require.True(s.T(), deferred)

			s.orch.sessionRunDone(s.ctx, "ch2")
			s.store.AssertNotCalled(s.T(), "UpdateSessionID", mock.Anything, mock.Anything, mock.Anything)

			s.orch.sessionRunDone(s.ctx, "ch1")
			s.orch.sessionRunDone(s.ctx, "ch1")
			s.store.AssertNumberOfCalls(s.T(), "UpdateSessionID", 1)
		})
	}
}

// TestSwitchSessionDuringRun switches a channel's session while its run is
// in progress: the switch lands after the run saves its own session, so the
// channel's next run resumes the chosen one.
func (s *OrchestratorSuite) TestSwitchSessionDuringRun() {
	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		AuthorID:     "local-user",
		AuthorName:   "local-user",
		Content:      "hello bot",
		MessageID:    "msg-local",
		Platform:     types.PlatformLocal,
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	var saved []string
	var deferred bool
	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)
	s.runner.On("Run", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
		var err error
		deferred, err = s.orch.SwitchSession(context.Background(), "ch1", "sess-picked")
		s.Require().NoError(err)
	}).Return(&agent.AgentResponse{Response: "Hello!", SessionID: "s1"}, nil)
	s.store.On("SessionInUse", s.ctx, "sess-picked", "ch1").Return(false, nil)
	s.store.On("UpdateSessionID", s.ctx, "ch1", mock.Anything).Run(func(args mock.Arguments) {
		saved = append(saved, args.String(2))
	}).Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	s.orch.HandleMessage(s.ctx, msg)
	s.orch.drainWG.Wait()

	require.True(s.T(), deferred)
	require.Equal(s.T(), []string{"s1", "sess-picked"}, saved)
}

// TestCopySession: a new thread gets its own copy of its parent's session;
// a failed copy keeps the parent's id, and no session stays none.
func (s *OrchestratorSuite) TestCopySession() {
	tests := []struct {
		name      string
		sessionID string
		forkErr   error
		want      string
	}{
		{name: "copied", sessionID: "sess-p", want: "sess-copy"},
		{name: "copy fails keeps the parent's", sessionID: "sess-p", forkErr: errors.New("no transcript"), want: "sess-p"},
		{name: "no session", want: ""},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.forker.On("Fork", "/work", "sess-p", "/work", "").Return("sess-copy", tc.forkErr).Maybe()
			require.Equal(s.T(), tc.want, s.orch.copySession("/work", tc.sessionID))
		})
	}
}

// TestFinishPendingForks copies the sessions an older Loop left waiting to
// fork: cut where they asked, whole for hidden threads, and dropped when
// they can't be copied or have no source.
func (s *OrchestratorSuite) TestFinishPendingForks() {
	s.store.On("PendingForks", s.ctx).Return([]db.PendingFork{
		{ChannelID: "t1", DirPath: "/work", From: "sess-1", ResumeAt: "a-2"},
		{ChannelID: "l1", DirPath: "/work", Kind: db.ChannelKindLearn, From: "sess-1", ResumeAt: "a-2"},
		{ChannelID: "t2", DirPath: "/work", From: "sess-gone"},
		{ChannelID: "t3", DirPath: "/work"},
	}, nil).Once()
	s.forker.On("Fork", "/work", "sess-1", "/work", "a-2").Return("sess-cut", nil).Once()
	s.forker.On("Fork", "/work", "sess-1", "/work", "").Return("sess-whole", nil).Once()
	s.forker.On("Fork", "/work", "sess-gone", "/work", "").Return("", errors.New("no transcript")).Once()
	s.store.On("UpdateSessionID", s.ctx, "t1", "sess-cut").Return(nil).Once()
	s.store.On("UpdateSessionID", s.ctx, "l1", "sess-whole").Return(nil).Once()
	s.store.On("UpdateSessionID", s.ctx, "t2", "").Return(errors.New("db")).Once()
	s.store.On("UpdateSessionID", s.ctx, "t3", "").Return(nil).Once()

	s.orch.finishPendingForks(s.ctx)

	s.store.AssertExpectations(s.T())
	s.forker.AssertExpectations(s.T())
}

// TestFinishPendingForksListError: a failed listing is only logged.
func (s *OrchestratorSuite) TestFinishPendingForksListError() {
	s.store.On("PendingForks", s.ctx).Return([]db.PendingFork(nil), errors.New("db")).Once()
	s.orch.finishPendingForks(s.ctx)
	s.store.AssertNotCalled(s.T(), "UpdateSessionID", mock.Anything, mock.Anything, mock.Anything)
}
