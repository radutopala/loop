package api

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

func (s *ServerSuite) TestForkThread_Plain() {
	s.srv.SetEventsHub(NewEventsHub(s.srv.logger))
	s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
		ChannelID: "t1", ParentID: "ch1", Name: "research", SessionID: "sess-1",
	}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", "research (fork)", "", "").Return("t2", nil)
	s.forker.On("Fork", "/proj", "sess-1", "/proj", "").Return("sess-2", nil)
	s.store.On("UpdateSessionID", mock.Anything, "t2", "sess-2").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)
	// The copy's history import finds no file on disk, harmlessly.
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil).Maybe()
	s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1"}, nil).Maybe()
	s.sys.On("Open", mock.Anything).Return(nil, os.ErrNotExist).Maybe()

	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code)
	var resp forkThreadResponse
	require.NoError(s.T(), json.NewDecoder(rec.Body).Decode(&resp))
	require.Equal(s.T(), "t2", resp.ThreadID)
	require.Empty(s.T(), resp.WorktreePath)
	s.threads.AssertExpectations(s.T())
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "t2", "sess-2")
	// The fork's chat says where it came from: the thread and its session.
	s.store.AssertCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
		return m.ChannelID == "t2" && m.Kind == db.MessageKindFork && m.SessionID == "sess-1" &&
			maps.Equal(m.Tags, map[string]string{"origin_channel": "t1", "origin_channel_name": "research"})
	}))
}

// TestForkThread_MarkFails: the marker is only for show, so a fork whose
// marker can't be written, or whose thread is gone by then, still succeeds.
func (s *ServerSuite) TestForkThread_MarkFails() {
	tests := []struct {
		name   string
		lookup error // the marker's look-up of the fork, after placeFork's
		insert error
	}{
		{name: "insert fails", insert: errors.New("db")},
		{name: "lookup fails", lookup: errors.New("db")},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
				ChannelID: "t1", ParentID: "ch1", Name: "research",
			}, nil)
			s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil)
			thread := &db.Channel{ID: 9, ChannelID: "t2", ParentID: "ch1"}
			s.store.On("GetChannel", mock.Anything, "t2").Return(thread, nil).Once()
			s.store.On("GetChannel", mock.Anything, "t2").Return(thread, tc.lookup)
			s.threads.On("CreateThread", mock.Anything, "ch1", "research (fork)", "", "").Return("t2", nil)
			s.store.On("UpdateSessionID", mock.Anything, "t2", "").Return(nil)
			s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(tc.insert).Maybe()

			rec := s.testRequest("POST", "/api/threads/t1/fork", "")
			require.Equal(s.T(), http.StatusCreated, rec.Code)
			if tc.lookup != nil {
				s.store.AssertNotCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.Anything)
			}
		})
	}
}

// TestForkThread_CopyFails: a transcript Claude Code has pruned can't be
// copied, so the fork starts fresh rather than sharing the source's id.
func (s *ServerSuite) TestForkThread_CopyFails() {
	s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
		ChannelID: "t1", ParentID: "ch1", Name: "research", SessionID: "sess-pruned",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil)
	s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1", SessionID: "sess-channel"}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", "research (fork)", "", "").Return("t2", nil)
	s.forker.On("Fork", "/proj", "sess-pruned", "/proj", "").Return("", errors.New("no transcript"))
	s.store.On("UpdateSessionID", mock.Anything, "t2", "").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)

	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code)
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "t2", "")
}

func (s *ServerSuite) TestForkThread_PlainWithoutSessionSkipsCopy() {
	s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
		ChannelID: "t1", ParentID: "ch1", Name: "research",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil)
	s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1"}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", "research (fork)", "", "").Return("t2", nil)
	s.store.On("UpdateSessionID", mock.Anything, "t2", "").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)

	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code)
	s.forker.AssertNotCalled(s.T(), "Fork", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "t2", "")
}

func (s *ServerSuite) TestForkThread_Errors() {
	// Not a thread (no parent).
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1"}, nil).Once()
	rec := s.testRequest("POST", "/api/threads/ch1/fork", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)

	// Unknown thread.
	s.store.On("GetChannel", mock.Anything, "nope").Return(nil, nil).Once()
	rec = s.testRequest("POST", "/api/threads/nope/fork", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)

	// Store error.
	s.store.On("GetChannel", mock.Anything, "boom").Return(nil, errors.New("db down")).Once()
	rec = s.testRequest("POST", "/api/threads/boom/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// CreateThread error.
	s.store.On("GetChannel", mock.Anything, "t9").Return(&db.Channel{ChannelID: "t9", ParentID: "ch1", Name: "x"}, nil).Once()
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil).Once()
	s.threads.On("CreateThread", mock.Anything, "ch1", "x (fork)", "", "").Return("", errors.New("nope")).Once()
	rec = s.testRequest("POST", "/api/threads/t9/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

// A task thread under a worktree thread forks next to itself: CreateThread
// files it under the top-level channel, so the fork is moved back under
// the worktree, into its dir, where the source's transcript is.
func (s *ServerSuite) TestForkThread_NestedSource() {
	wt := &db.Channel{ChannelID: "wt", ParentID: "ch1", DirPath: "/proj/.worktrees/wt", SessionID: "sess-wt", Worktree: true}
	s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
		ChannelID: "t1", ParentID: "wt", Name: "task", DirPath: wt.DirPath, SessionID: "sess-1",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "wt").Return(wt, nil)
	s.threads.On("CreateThread", mock.Anything, "wt", "task (fork)", "", "").Return("t2", nil)
	s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1", DirPath: "/proj", SessionID: "sess-root"}, nil)
	s.store.On("UpsertChannel", mock.Anything, mock.MatchedBy(func(c *db.Channel) bool {
		return c.ChannelID == "t2" && c.ParentID == "wt" && c.DirPath == wt.DirPath && c.SessionID == "sess-wt"
	})).Return(nil)
	s.forker.On("Fork", wt.DirPath, "sess-1", wt.DirPath, "").Return("sess-2", nil)
	s.store.On("UpdateSessionID", mock.Anything, "t2", "sess-2").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)
	s.sys.On("Open", mock.Anything).Return(nil, os.ErrNotExist).Maybe()

	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code)
	s.store.AssertExpectations(s.T())
	s.forker.AssertExpectations(s.T())
}

func (s *ServerSuite) TestForkThread_PlacementErrors() {
	tests := []struct {
		name  string
		setup func()
	}{
		{name: "parent lookup fails", setup: func() {
			s.store.On("GetChannel", mock.Anything, "wt").Return(nil, errors.New("db down"))
		}},
		{name: "parent gone", setup: func() {
			s.store.On("GetChannel", mock.Anything, "wt").Return(nil, nil)
		}},
		{name: "new thread lookup fails", setup: func() {
			s.store.On("GetChannel", mock.Anything, "wt").Return(&db.Channel{ChannelID: "wt", DirPath: "/wt"}, nil)
			s.threads.On("CreateThread", mock.Anything, "wt", "task (fork)", "", "").Return("t2", nil)
			s.store.On("GetChannel", mock.Anything, "t2").Return(nil, errors.New("db down"))
		}},
		{name: "new thread gone", setup: func() {
			s.store.On("GetChannel", mock.Anything, "wt").Return(&db.Channel{ChannelID: "wt", DirPath: "/wt"}, nil)
			s.threads.On("CreateThread", mock.Anything, "wt", "task (fork)", "", "").Return("t2", nil)
			s.store.On("GetChannel", mock.Anything, "t2").Return(nil, nil)
		}},
		{name: "moving it fails", setup: func() {
			s.store.On("GetChannel", mock.Anything, "wt").Return(&db.Channel{ChannelID: "wt", DirPath: "/wt"}, nil)
			s.threads.On("CreateThread", mock.Anything, "wt", "task (fork)", "", "").Return("t2", nil)
			s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1"}, nil)
			s.store.On("UpsertChannel", mock.Anything, mock.Anything).Return(errors.New("db down"))
		}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.store.ExpectedCalls = nil
			s.threads.ExpectedCalls = nil
			s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{ChannelID: "t1", ParentID: "wt", Name: "task", SessionID: "sess-1"}, nil)
			tc.setup()
			rec := s.testRequest("POST", "/api/threads/t1/fork", "")
			require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
			s.forker.AssertNotCalled(s.T(), "Fork", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func (s *ServerSuite) TestForkThread_Worktree() {
	dir := initGitRepo(s.T())
	// Create the SOURCE worktree for real so its branch exists to fork from.
	cmd := exec.Command("git", "worktree", "add", "-b", "worktree/src-wt", dir+"/.worktrees/src-wt")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(s.T(), err, string(out))
	s.srv.sys = s.sys
	s.srv.SetEventsHub(NewEventsHub(s.srv.logger))
	s.sys.On("Open", mock.Anything).Return(nil, os.ErrNotExist).Maybe()

	s.store.On("GetChannel", mock.Anything, "wt1").Return(&db.Channel{
		ChannelID: "wt1", ParentID: "ch1", Name: "src", Worktree: true,
		DirPath: dir + "/.worktrees/src-wt", SessionID: "sess-1",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: dir}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", mock.MatchedBy(func(name string) bool {
		return strings.Contains(name, "fork of worktree/src-wt")
	}), "", "").Return("wt2", nil)
	s.store.On("GetChannel", mock.Anything, "wt2").Return(&db.Channel{ChannelID: "wt2", ParentID: "ch1", Active: true}, nil)
	s.forker.On("Fork", dir+"/.worktrees/src-wt", "sess-1", mock.Anything, "").Return("sess-2", nil)
	s.store.On("UpdateSessionID", mock.Anything, "wt2", "sess-2").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)
	upserted := make(chan *db.Channel, 1)
	s.store.On("UpsertChannel", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		select {
		case upserted <- args.Get(1).(*db.Channel):
		default:
		}
	}).Return(nil)

	rec := s.testRequest("POST", "/api/threads/wt1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code, rec.Body.String())
	var resp forkThreadResponse
	require.NoError(s.T(), json.NewDecoder(rec.Body).Decode(&resp))
	require.Equal(s.T(), "wt2", resp.ThreadID)
	require.Contains(s.T(), resp.WorktreePath, ".worktrees/")

	ch := <-upserted
	require.True(s.T(), ch.Worktree)
	require.Equal(s.T(), "worktree/src-wt", ch.BaseBranch, "fork diffs against the source branch")
	require.Equal(s.T(), resp.WorktreePath, ch.DirPath)
	// The source's transcript sits under its own worktree's project dir, not
	// the parent channel's; the copy goes to the new worktree's.
	s.forker.AssertCalled(s.T(), "Fork", dir+"/.worktrees/src-wt", "sess-1", resp.WorktreePath, "")
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "wt2", "sess-2")
}

func (s *ServerSuite) TestForkThread_NotConfigured() {
	s.srv.store = nil
	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)

	s.srv.store = s.store
	s.srv.threads = nil
	rec = s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestForkThread_UpdateSessionError() {
	s.srv.SetEventsHub(NewEventsHub(s.srv.logger))
	s.store.On("GetChannel", mock.Anything, "t1").Return(&db.Channel{
		ChannelID: "t1", ParentID: "ch1", Name: "n", SessionID: "sess-1",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/proj"}, nil)
	s.store.On("GetChannel", mock.Anything, "t2").Return(&db.Channel{ChannelID: "t2", ParentID: "ch1"}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", "n (fork)", "", "").Return("t2", nil)
	s.forker.On("Fork", "/proj", "sess-1", "/proj", "").Return("sess-2", nil)
	s.store.On("UpdateSessionID", mock.Anything, "t2", "sess-2").Return(errors.New("db")).Once()
	rec := s.testRequest("POST", "/api/threads/t1/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

func (s *ServerSuite) TestForkThread_WorktreeErrors() {
	s.srv.SetEventsHub(NewEventsHub(s.srv.logger))
	// Parent lookup error.
	s.store.On("GetChannel", mock.Anything, "wtE").Return(&db.Channel{
		ChannelID: "wtE", ParentID: "pE", Worktree: true, DirPath: "/x/.worktrees/a",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "pE").Return(nil, errors.New("db")).Once()
	rec := s.testRequest("POST", "/api/threads/wtE/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// Parent without dir_path.
	s.store.On("GetChannel", mock.Anything, "pE").Return(&db.Channel{ChannelID: "pE"}, nil).Once()
	rec = s.testRequest("POST", "/api/threads/wtE/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// The source's HEAD can't be resolved (its dir is gone).
	s.store.On("GetChannel", mock.Anything, "pE").Return(&db.Channel{ChannelID: "pE", DirPath: s.T().TempDir()}, nil)
	rec = s.testRequest("POST", "/api/threads/wtE/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "resolving HEAD of /x/.worktrees/a failed")
}

func (s *ServerSuite) TestForkThread_WorktreeCreateError() {
	dir := initGitRepo(s.T())
	cmd := exec.Command("git", "worktree", "add", "-b", "worktree/cerr", dir+"/.worktrees/cerr")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(s.T(), err, string(out))

	s.store.On("GetChannel", mock.Anything, "wtC").Return(&db.Channel{
		ChannelID: "wtC", ParentID: "pC", Worktree: true, DirPath: dir + "/.worktrees/cerr",
	}, nil)
	// The parent's dir isn't a git repo, so `git worktree add` fails.
	s.store.On("GetChannel", mock.Anything, "pC").Return(&db.Channel{ChannelID: "pC", DirPath: s.T().TempDir()}, nil)
	rec := s.testRequest("POST", "/api/threads/wtC/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "git worktree add failed")
}

// TestForkThread_WorktreeCheckedOutRef: the source worktree's branch isn't
// worktree/<dir name> once an agent renames it, and a worktree can sit on a
// detached HEAD. The fork branches from what the source has checked out.
func (s *ServerSuite) TestForkThread_WorktreeCheckedOutRef() {
	tests := []struct {
		name  string
		setup [][]string // git commands run in the source worktree
		want  func(dir string) string
	}{
		{
			name:  "renamed branch",
			setup: [][]string{{"branch", "-m", "feat/renamed"}},
			want:  func(string) string { return "feat/renamed" },
		},
		{
			name:  "detached HEAD",
			setup: [][]string{{"checkout", "--detach"}},
			want: func(dir string) string {
				out, err := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
				require.NoError(s.T(), err)
				return strings.TrimSpace(string(out))
			},
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			dir := initGitRepo(s.T())
			src := dir + "/.worktrees/wt-src"
			cmd := exec.Command("git", "worktree", "add", "-b", "worktree/wt-src", src)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			require.NoError(s.T(), err, string(out))
			for _, args := range tc.setup {
				out, err := exec.Command("git", append([]string{"-C", src}, args...)...).CombinedOutput()
				require.NoError(s.T(), err, string(out))
			}
			want := tc.want(src)

			s.store.On("GetChannel", mock.Anything, "wt1").Return(&db.Channel{
				ChannelID: "wt1", ParentID: "ch1", Name: "src", Worktree: true, DirPath: src,
			}, nil)
			s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: dir}, nil)
			s.threads.On("CreateThread", mock.Anything, "ch1", mock.MatchedBy(func(name string) bool {
				return strings.HasSuffix(name, "(fork of "+want+")")
			}), "", "").Return("wt2", nil)
			s.store.On("GetChannel", mock.Anything, "wt2").Return(&db.Channel{ChannelID: "wt2", ParentID: "ch1"}, nil)
			upserted := make(chan *db.Channel, 1)
			s.store.On("UpsertChannel", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				upserted <- args.Get(1).(*db.Channel)
			}).Return(nil)
			s.store.On("UpdateSessionID", mock.Anything, "wt2", "").Return(nil)
			s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)

			rec := s.testRequest("POST", "/api/threads/wt1/fork", "")
			require.Equal(s.T(), http.StatusCreated, rec.Code, rec.Body.String())
			ch := <-upserted
			require.Equal(s.T(), want, ch.BaseBranch)
			head, err := exec.Command("git", "-C", ch.DirPath, "rev-parse", "HEAD").Output()
			require.NoError(s.T(), err)
			srcHead, err := exec.Command("git", "-C", src, "rev-parse", "HEAD").Output()
			require.NoError(s.T(), err)
			require.Equal(s.T(), string(srcHead), string(head), "the fork starts at the source's commit")
		})
	}
}

func (s *ServerSuite) TestForkThread_WorktreeThreadRowErrors() {
	dir := initGitRepo(s.T())
	cmd := exec.Command("git", "worktree", "add", "-b", "worktree/errsrc", dir+"/.worktrees/errsrc")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(s.T(), err, string(out))

	src := &db.Channel{ChannelID: "wtR", ParentID: "chR", Name: "s", Worktree: true, DirPath: dir + "/.worktrees/errsrc"}
	s.store.On("GetChannel", mock.Anything, "wtR").Return(src, nil)
	s.store.On("GetChannel", mock.Anything, "chR").Return(&db.Channel{ChannelID: "chR", DirPath: dir}, nil)

	// CreateThread error.
	s.threads.On("CreateThread", mock.Anything, "chR", mock.Anything, "", "").Return("", errors.New("nope")).Once()
	rec := s.testRequest("POST", "/api/threads/wtR/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// New thread row lookup fails.
	s.threads.On("CreateThread", mock.Anything, "chR", mock.Anything, "", "").Return("wtR2", nil)
	s.store.On("GetChannel", mock.Anything, "wtR2").Return(nil, nil).Once()
	rec = s.testRequest("POST", "/api/threads/wtR/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// Upsert fails.
	s.store.On("GetChannel", mock.Anything, "wtR2").Return(&db.Channel{ChannelID: "wtR2", ParentID: "chR"}, nil)
	s.store.On("UpsertChannel", mock.Anything, mock.Anything).Return(errors.New("db")).Once()
	rec = s.testRequest("POST", "/api/threads/wtR/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)

	// Recording the fork's session fails.
	s.store.On("UpsertChannel", mock.Anything, mock.Anything).Return(nil)
	s.store.On("UpdateSessionID", mock.Anything, "wtR2", "").Return(errors.New("db")).Once()
	rec = s.testRequest("POST", "/api/threads/wtR/fork", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

// TestForkThread_WorktreeSessionNotCopied: Claude Code prunes transcripts
// after 30 days while the channel keeps pinning the id, so the copy into the
// new worktree's project dir can fail. The fork must then start clean —
// pinning the id anyway makes every turn die on `--resume`.
func (s *ServerSuite) TestForkThread_WorktreeSessionNotCopied() {
	dir := initGitRepo(s.T())
	cmd := exec.Command("git", "worktree", "add", "-b", "worktree/stale-wt", dir+"/.worktrees/stale-wt")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(s.T(), err, string(out))

	// The transcript is gone from ~/.claude/projects, so the copy fails.
	s.forker.On("Fork", mock.Anything, "sess-pruned", mock.Anything, "").Return("", os.ErrNotExist)

	s.store.On("GetChannel", mock.Anything, "wt1").Return(&db.Channel{
		ChannelID: "wt1", ParentID: "ch1", Name: "src", Worktree: true,
		DirPath: dir + "/.worktrees/stale-wt", SessionID: "sess-pruned",
	}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: dir}, nil)
	s.threads.On("CreateThread", mock.Anything, "ch1", mock.Anything, "", "").Return("wt2", nil)
	// The new thread row carries the session it inherited from the channel.
	s.store.On("GetChannel", mock.Anything, "wt2").Return(&db.Channel{ChannelID: "wt2", ParentID: "ch1", Active: true, SessionID: "sess-channel"}, nil)
	s.store.On("UpsertChannel", mock.Anything, mock.Anything).Return(nil)
	s.store.On("UpdateSessionID", mock.Anything, "wt2", "").Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil)

	rec := s.testRequest("POST", "/api/threads/wt1/fork", "")
	require.Equal(s.T(), http.StatusCreated, rec.Code, rec.Body.String())

	// Upserting an empty id keeps the stored one, so it's cleared explicitly.
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "wt2", "")
}
