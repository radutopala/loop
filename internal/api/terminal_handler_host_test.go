package api

import (
	"encoding/base64"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/testutil"
)

// --- Host terminal tests ---

func (s *TerminalHandlerSuite) TestSetHostTerminalManager() {
	srv := nilServer()
	require.Nil(s.T(), srv.hostTermManager)
	mgr := new(MockTerminalManager)
	srv.SetHostTerminalManager(mgr)
	require.NotNil(s.T(), srv.hostTermManager)
}

func (s *TerminalHandlerSuite) TestCreateHostSession() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-1", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)
	require.Equal(s.T(), "host-sess-1", msg.SessionID)

	// Agent manager should not have been called.
	s.terminal.AssertNotCalled(s.T(), "CreateSessionWithEnv", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestCreateHostSessionWithDirPath() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	store := new(MockChannelLister)
	store.On("GetChannel", mock.Anything, "ch-proj").
		Return(&db.Channel{ChannelID: "ch-proj", DirPath: "/home/user/projects"}, nil)
	s.srv.store = store

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, "/home/user/projects", []string(nil), mock.Anything).
		Return("host-sess-2", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-proj", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)
	require.Equal(s.T(), "host-sess-2", msg.SessionID)
	store.AssertExpectations(s.T())
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestCreateHostSessionThreadInheritsParentDirPath() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	store := new(MockChannelLister)
	// Thread has no dir_path, parent has one.
	store.On("GetChannel", mock.Anything, "thread-1").
		Return(&db.Channel{ChannelID: "thread-1", ParentID: "ch-parent"}, nil)
	store.On("GetChannel", mock.Anything, "ch-parent").
		Return(&db.Channel{ChannelID: "ch-parent", DirPath: "/home/user/project"}, nil)
	s.srv.store = store

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, "/home/user/project", []string(nil), mock.Anything).
		Return("host-thread-sess", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "thread-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)
	require.Equal(s.T(), "host-thread-sess", msg.SessionID)
	store.AssertExpectations(s.T())
	close(doneCh)
}

// workDirSystem expects dir, and only dir, to be created.
func workDirSystem(t *testing.T, dir string, err error) *testutil.MockSystem {
	sys := new(testutil.MockSystem)
	sys.On("MkdirAll", dir, os.FileMode(0o755)).Return(err).Once()
	t.Cleanup(func() { sys.AssertExpectations(t) })
	return sys
}

func (s *TerminalHandlerSuite) TestCreateHostSessionWorkDir() {
	const loopDir = "/tmp/loop-test"
	tests := []struct {
		name      string
		channel   *db.Channel
		parent    *db.Channel
		wantDir   string
		wantMkdir bool
	}{
		{
			name:      "stored work dir of a channel without a project",
			channel:   &db.Channel{ChannelID: "ch-1", DirPath: loopDir + "/ch-1/work"},
			wantDir:   loopDir + "/ch-1/work",
			wantMkdir: true,
		},
		{
			name:      "no stored dir",
			channel:   &db.Channel{ChannelID: "ch-1"},
			wantDir:   loopDir + "/ch-1/work",
			wantMkdir: true,
		},
		{
			name:      "thread in its parent's work dir",
			channel:   &db.Channel{ChannelID: "ch-1", ParentID: "ch-parent"},
			parent:    &db.Channel{ChannelID: "ch-parent", DirPath: loopDir + "/ch-parent/work"},
			wantDir:   loopDir + "/ch-parent/work",
			wantMkdir: true,
		},
		{
			name:    "project dir is left alone",
			channel: &db.Channel{ChannelID: "ch-1", DirPath: "/home/user/work"},
			wantDir: "/home/user/work",
		},
		{
			name:    "deeper dir named work is left alone",
			channel: &db.Channel{ChannelID: "ch-1", DirPath: loopDir + "/a/b/work"},
			wantDir: loopDir + "/a/b/work",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			hostMgr := new(MockTerminalManager)
			s.srv.SetHostTerminalManager(hostMgr)
			s.srv.loopDir = loopDir
			sys := new(testutil.MockSystem)
			if tt.wantMkdir {
				sys.On("MkdirAll", tt.wantDir, os.FileMode(0o755)).Return(nil).Once()
			}
			s.srv.sys = sys

			store := new(MockChannelLister)
			store.On("GetChannel", mock.Anything, "ch-1").Return(tt.channel, nil)
			if tt.parent != nil {
				store.On("GetChannel", mock.Anything, tt.parent.ChannelID).Return(tt.parent, nil)
			}
			s.srv.store = store

			outCh := make(chan []byte, 1)
			doneCh := make(chan struct{})
			defer close(doneCh)
			hostMgr.On("CreateSessionWithEnv", mock.Anything, tt.wantDir, []string(nil), mock.Anything).
				Return("host-1", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
			hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

			conn, ts := s.dialWS()
			defer ts.Close()
			defer conn.Close()

			sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

			require.Equal(s.T(), "created", readStatusMsg(s.T(), conn).Type)
			sys.AssertExpectations(s.T())
			hostMgr.AssertExpectations(s.T())
		})
	}
}

func (s *TerminalHandlerSuite) TestCreateHostSessionWorkDirError() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)
	s.srv.loopDir = "/tmp/loop-test"
	s.srv.sys = workDirSystem(s.T(), "/tmp/loop-test/ch-1/work", errors.New("disk full"))

	store := new(MockChannelLister)
	store.On("GetChannel", mock.Anything, "ch-1").
		Return(&db.Channel{ChannelID: "ch-1", DirPath: "/tmp/loop-test/ch-1/work"}, nil)
	s.srv.store = store

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Equal(s.T(), "creating work dir: disk full", msg.Message)
	require.Equal(s.T(), wsErrCodeSessionFailed, msg.ErrorCode)
	hostMgr.AssertNotCalled(s.T(), "CreateSessionWithEnv", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *TerminalHandlerSuite) TestCreateHostSessionError() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("", nil, nil, nil, errors.New("shell failed"))

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "shell failed")
}

func (s *TerminalHandlerSuite) TestCreateHostSessionNotConfigured() {
	// No host manager configured.
	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "host terminal not configured")
}

func (s *TerminalHandlerSuite) TestCreateHostSessionNoAutoCmd() {
	// Host sessions should NOT send interactive Claude command.
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	builder := new(MockInteractiveCmdBuilder)
	s.srv.SetInteractiveCmdBuilder(builder)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-3", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)

	time.Sleep(50 * time.Millisecond)
	builder.AssertNotCalled(s.T(), "BuildInteractiveCmd", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	hostMgr.AssertNotCalled(s.T(), "SendInput", mock.Anything, mock.Anything)
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestCreateHostSessionWithResize() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-4", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("Resize", mock.Anything, "host-sess-4", uint(40), uint(120)).Return(nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host", Rows: 40, Cols: 120})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)

	time.Sleep(50 * time.Millisecond)
	hostMgr.AssertCalled(s.T(), "Resize", mock.Anything, "host-sess-4", uint(40), uint(120))
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestHostSessionInputUsesHostManager() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-5", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("SendInput", "host-sess-5", []byte("ls\n")).Return(nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})
	readStatusMsg(s.T(), conn)

	encoded := base64.StdEncoding.EncodeToString([]byte("ls\n"))
	sendControl(s.T(), conn, wsControlMessage{Type: "input", Data: encoded})

	time.Sleep(50 * time.Millisecond)
	hostMgr.AssertCalled(s.T(), "SendInput", "host-sess-5", []byte("ls\n"))
	s.terminal.AssertNotCalled(s.T(), "SendInput", mock.Anything, mock.Anything)
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestHostSessionResizeUsesHostManager() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-6", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("Resize", mock.Anything, "host-sess-6", uint(30), uint(100)).Return(nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})
	readStatusMsg(s.T(), conn)

	sendControl(s.T(), conn, wsControlMessage{Type: "resize", Rows: 30, Cols: 100})

	time.Sleep(50 * time.Millisecond)
	hostMgr.AssertCalled(s.T(), "Resize", mock.Anything, "host-sess-6", uint(30), uint(100))
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestHostSessionStopSkipsContainerRemove() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-7", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("StopSession", "host-sess-7").Return("", nil)

	reg := new(mockContainerManager)
	s.srv.containerRegistry = reg

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})
	readStatusMsg(s.T(), conn)

	sendControl(s.T(), conn, wsControlMessage{Type: "stop"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "stopped", msg.Type)

	time.Sleep(50 * time.Millisecond)
	reg.AssertNotCalled(s.T(), "RemoveContainer", mock.Anything, mock.Anything)
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestAttachWithoutTargetSkipsHostManager() {
	// A client that doesn't name a target attaches to agent sessions only;
	// a host session ID alone never reaches a host shell.
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)
	s.terminal.On("AttachSession", "host-sess-8").
		Return(nil, nil, nil, errors.New("session not found"))

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "host-sess-8"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "session not found")
	hostMgr.AssertNotCalled(s.T(), "AttachSession", mock.Anything)
}

func (s *TerminalHandlerSuite) TestAttachWithoutTargetNilAgentManager() {
	s.srv.termManager = nil
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "host-sess-9"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "no terminal manager for target agent")
	hostMgr.AssertNotCalled(s.T(), "AttachSession", mock.Anything)
}

func (s *TerminalHandlerSuite) TestAttachUnknownTarget() {
	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "sess", Target: "both"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "unknown target both")
	s.terminal.AssertNotCalled(s.T(), "AttachSession", mock.Anything)
}

func (s *TerminalHandlerSuite) TestCreateHostSessionRejectsCmd() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host", Cmd: []string{"/bin/sh", "-c", "true"}})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "error", msg.Type)
	require.Contains(s.T(), msg.Message, "host sessions don't take a cmd")
	hostMgr.AssertNotCalled(s.T(), "CreateSessionWithEnv", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *TerminalHandlerSuite) TestAttachHonorsTarget() {
	hostMgr := new(MockTerminalManager)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.srv.SetHostTerminalManager(hostMgr)

	s.Run("host target skips the agent manager", func() {
		outCh := make(chan []byte, 1)
		doneCh := make(chan struct{})
		defer close(doneCh)
		hostMgr.On("AttachSession", "host-sess").
			Return((<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil).Once()

		conn, ts := s.dialWS()
		defer ts.Close()
		defer conn.Close()
		sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "host-sess", Target: "host"})

		require.Equal(s.T(), "attached", readStatusMsg(s.T(), conn).Type)
		s.terminal.AssertNotCalled(s.T(), "AttachSession", "host-sess")
	})

	s.Run("agent target doesn't fall back to the host manager", func() {
		s.terminal.On("AttachSession", "agent-sess").
			Return((<-chan []byte)(nil), []byte(nil), (<-chan struct{})(nil), errors.New("session not found")).Once()

		conn, ts := s.dialWS()
		defer ts.Close()
		defer conn.Close()
		sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "agent-sess", Target: "agent"})

		msg := readStatusMsg(s.T(), conn)
		require.Equal(s.T(), "error", msg.Type)
		require.Contains(s.T(), msg.Message, "session not found")
		hostMgr.AssertNotCalled(s.T(), "AttachSession", "agent-sess")
	})

	s.Run("no manager for the target", func() {
		s.srv.termManager = nil
		conn, ts := s.dialWS()
		defer ts.Close()
		defer conn.Close()
		sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: "x", Target: "agent"})

		msg := readStatusMsg(s.T(), conn)
		require.Equal(s.T(), "error", msg.Type)
		require.Contains(s.T(), msg.Message, "no terminal manager for target agent")
	})
}

func (s *TerminalHandlerSuite) TestCreateHostSessionInitialResizeError() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-re", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("Resize", mock.Anything, "host-sess-re", uint(30), uint(100)).Return(errors.New("resize failed"))
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host", Rows: 30, Cols: 100})

	// Session is still created successfully despite initial resize error.
	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "created", msg.Type)
	close(doneCh)
}

func (s *TerminalHandlerSuite) TestStopSessionByExplicitIDHost() {
	hostMgr := new(MockTerminalManager)
	s.srv.SetHostTerminalManager(hostMgr)

	outCh := make(chan []byte, 1)
	doneCh := make(chan struct{})
	hostMgr.On("CreateSessionWithEnv", mock.Anything, mock.AnythingOfType("string"), []string(nil), mock.Anything).
		Return("host-sess-10", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
	hostMgr.On("StopSession", "host-sess-10").Return("", nil)
	hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

	conn, ts := s.dialWS()
	defer ts.Close()
	defer conn.Close()

	sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: "ch-1", Target: "host"})
	readStatusMsg(s.T(), conn)

	sendControl(s.T(), conn, wsControlMessage{Type: "stop"})

	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), "stopped", msg.Type)
	close(doneCh)
}
