package api

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/terminal"
)

// idleTerminalManager is a MockTerminalManager that closes idle shells.
type idleTerminalManager struct {
	*listingTerminalManager
}

func (m *idleTerminalManager) IdleSince(id string) (time.Time, bool) {
	args := m.Called(id)
	return args.Get(0).(time.Time), args.Bool(1)
}

func (m *idleTerminalManager) CloseIdle(ctx context.Context, id string, idle time.Duration) (terminal.IdleSession, bool, error) {
	args := m.Called(ctx, id, idle)
	return args.Get(0).(terminal.IdleSession), args.Bool(1), args.Error(2)
}

func (m *idleTerminalManager) RestoreSession(ctx context.Context, id, containerID string, cmd, env []string, left terminal.IdleSession) (<-chan []byte, []byte, <-chan struct{}, error) {
	args := m.Called(ctx, id, containerID, cmd, env, left)
	if err := args.Error(0); err != nil {
		return nil, nil, nil, err
	}
	return make(chan []byte), left.History, make(chan struct{}), nil
}

var (
	testShellCreate = wsControlMessage{Type: "create", ChannelID: "ch-1", Cmd: []string{"/bin/bash"}, TerminalID: testTerminalID, LeafID: "leaf-1", RootIndex: 1}
	testShellLeft   = terminal.IdleSession{History: []byte("old text"), Dir: "/work/sub"}
)

// idleServer has a manager that closes idle shells, a shell container for
// ch-1, and shells that close after half an hour.
func (s *TerminalHandlerSuite) idleServer() (*idleTerminalManager, *mockContainerManager) {
	s.SetupTest()
	mgr := &idleTerminalManager{&listingTerminalManager{MockTerminalManager: s.terminal, sessions: map[string]bool{}}}
	s.srv.SetTerminalManager(mgr)
	s.srv.configs.load = func() (*config.Config, error) { return &config.Config{ShellIdle: 30 * time.Minute}, nil }
	reg := new(mockContainerManager)
	reg.On("FindOrCreateShell", mock.Anything, "ch-1", "", "").Return("ctr", nil).Maybe()
	s.srv.containerRegistry = reg
	return mgr, reg
}

// closedShell has the server's shell closed for being idle.
func (s *TerminalHandlerSuite) closedShell(left terminal.IdleSession) {
	s.srv.dockerShells.put(testTerminalID, dockerShell{create: testShellCreate, left: &left})
}

func (s *TerminalHandlerSuite) dial() *websocket.Conn {
	conn, ts := s.dialWS()
	s.T().Cleanup(func() { _ = conn.Close(); ts.Close() })
	return conn
}

func (s *TerminalHandlerSuite) TestOnlyDockerShellPanesAreTracked() {
	with := func(change func(*wsControlMessage)) wsControlMessage {
		msg := testShellCreate
		msg.RootIndex = 0
		change(&msg)
		return msg
	}
	tests := []struct {
		name string
		msg  wsControlMessage
		want bool
	}{
		{"Docker Shell pane", with(func(*wsControlMessage) {}), true},
		{"a command", with(func(m *wsControlMessage) { m.Cmd = []string{"tail", "-f", "log"} }), false},
		{"no ID of its own", with(func(m *wsControlMessage) { m.TerminalID = "" }), false},
		{"a named container", with(func(m *wsControlMessage) { m.ContainerID = "ctr" }), false},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			mgr, _ := s.idleServer()
			out, done := (<-chan []byte)(make(chan []byte)), (<-chan struct{})(make(chan struct{}))
			mgr.On("CreateSessionAs", mock.Anything, testTerminalID, "ctr", mock.Anything, mock.Anything).Return(out, nil).Maybe()
			mgr.On("CreateSessionWithEnv", mock.Anything, "ctr", mock.Anything, mock.Anything).Return("other", out, nil, done, nil).Maybe()
			conn := s.dial()
			sendControl(s.T(), conn, tt.msg)
			require.Equal(s.T(), wsStatusCreated, readStatusMsg(s.T(), conn).Type)

			mgr.sessions = map[string]bool{testTerminalID: false, "other": false}
			want := map[string]dockerShell{}
			if tt.want {
				want[testTerminalID] = dockerShell{create: tt.msg}
			}
			require.Equal(s.T(), want, s.srv.dockerShells.running(mgr))
		})
	}
}

func (s *TerminalHandlerSuite) TestCloseIdleShells() {
	longAgo := time.Now().Add(-time.Hour)
	tests := []struct {
		name     string
		gone     bool
		since    time.Time
		attached bool
		config   func() (*config.Config, error) // the default half an hour when nil
		starting bool
		result   []any // CloseIdle's, or nil when it isn't to be asked
		closed   bool
		forgets  bool
	}{
		{name: "idle", since: longAgo, result: []any{testShellLeft, true, nil}, closed: true},
		{name: "busy", since: longAgo, result: []any{terminal.IdleSession{}, false, nil}},
		{name: "can't tell", since: longAgo, result: []any{terminal.IdleSession{}, false, errors.New("boom")}},
		{name: "on screen", since: longAgo, attached: true},
		{name: "used lately", since: time.Now().Add(-time.Minute)},
		{name: "turned off", since: longAgo, config: func() (*config.Config, error) { return &config.Config{}, nil }},
		{name: "no config", since: longAgo, config: func() (*config.Config, error) { return nil, errors.New("bad config") }},
		{name: "starting", since: longAgo, starting: true},
		{name: "session gone", gone: true, forgets: true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			mgr, _ := s.idleServer()
			if tt.config != nil {
				s.srv.configs.load = tt.config
			}
			if !tt.gone {
				mgr.sessions[testTerminalID] = tt.attached
			}
			if tt.starting {
				_, ok := s.srv.termStarts.begin(testTerminalID)
				require.True(s.T(), ok)
			}
			mgr.On("IdleSince", testTerminalID).Return(tt.since, !tt.attached).Maybe()
			if tt.result != nil {
				mgr.On("CloseIdle", mock.Anything, testTerminalID, 30*time.Minute).Return(tt.result...).Once()
			}
			s.srv.dockerShells.put(testTerminalID, dockerShell{create: testShellCreate})

			s.srv.closeIdleShells(context.Background())
			mgr.AssertExpectations(s.T())
			sh, closed := s.srv.dockerShells.takeClosed(testTerminalID)
			require.Equal(s.T(), tt.closed, closed)
			if tt.closed {
				require.Equal(s.T(), dockerShell{create: testShellCreate, left: &testShellLeft}, sh)
				return
			}
			_, tracked := s.srv.dockerShells.shells[testTerminalID]
			require.Equal(s.T(), !tt.forgets, tracked)
		})
	}
}

func (s *TerminalHandlerSuite) TestCloseIdleShellsLeavesClosedOnesAndOtherManagers() {
	mgr, _ := s.idleServer()
	s.closedShell(testShellLeft)
	s.srv.closeIdleShells(context.Background())
	mgr.AssertNotCalled(s.T(), "IdleSince", mock.Anything)
	s.srv.termManager = s.terminal
	s.srv.closeIdleShells(context.Background())
	require.Equal(s.T(), []string{testTerminalID}, s.srv.dockerShells.closedIDs())
}

func (s *TerminalHandlerSuite) TestAttachRestoresAnIdleShell() {
	tests := []struct {
		name string
		left terminal.IdleSession
		cd   bool // into the pane's root folder, as for a new shell
	}{
		{name: "in its folder", left: testShellLeft},
		{name: "in the root, its folder unknown", left: terminal.IdleSession{History: []byte("old text")}, cd: true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			mgr, reg := s.idleServer()
			s.closedShell(tt.left)
			primary, extra := s.T().TempDir(), s.T().TempDir()
			s.writeProjectExtraDirs(primary, extra)
			store := new(MockChannelLister)
			store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: primary}, nil)
			s.srv.store = store
			reg.On("FindOrCreateShell", mock.Anything, "ch-1", primary, "").Return("ctr", nil)
			mgr.On("AttachSession", testTerminalID).Return(nil, nil, nil, terminal.ErrSessionNotFound).Once()
			mgr.On("RestoreSession", mock.Anything, testTerminalID, "ctr", []string{"/bin/bash"}, []string{"LOOP_TERMINAL_LEAF=leaf-1"}, tt.left).Return(nil).Once()
			typed := make(chan string, 2)
			mgr.On("SendInput", testTerminalID, mock.Anything).Run(func(args mock.Arguments) { typed <- string(args.Get(1).([]byte)) }).Return(nil)

			conn := s.dial()
			sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: testTerminalID})
			require.Equal(s.T(), wsStatusMessage{Type: wsStatusAttached, SessionID: testTerminalID}, readStatusMsg(s.T(), conn))
			require.Equal(s.T(), "old text", string(readBinaryMsg(s.T(), conn)))

			// It's a shell like any other again.
			sendControl(s.T(), conn, wsControlMessage{Type: "input", Data: base64.StdEncoding.EncodeToString([]byte("ls\n"))})
			if tt.cd {
				require.Equal(s.T(), "cd "+shellSingleQuote(extra)+"\n", <-typed)
			}
			require.Equal(s.T(), "ls\n", <-typed)
			mgr.sessions[testTerminalID] = true
			require.Contains(s.T(), s.srv.dockerShells.running(mgr), testTerminalID)
			mgr.AssertExpectations(s.T())
		})
	}
}

func (s *TerminalHandlerSuite) TestAttachRestoreFails() {
	mgr, _ := s.idleServer()
	s.closedShell(testShellLeft)
	mgr.On("AttachSession", testTerminalID).Return(nil, nil, nil, terminal.ErrSessionNotFound).Once()
	mgr.On("RestoreSession", mock.Anything, testTerminalID, "ctr", mock.Anything, mock.Anything, testShellLeft).Return(errors.New("docker down"))
	conn := s.dial()
	sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: testTerminalID})
	msg := readStatusMsg(s.T(), conn)
	require.Equal(s.T(), wsErrCodeSessionFailed, msg.ErrorCode)
	require.Contains(s.T(), msg.Message, "docker down")
}

// Another window restores the shell first: this one attaches to it.
func (s *TerminalHandlerSuite) TestAttachWaitsForAnotherWindowsRestore() {
	mgr, _ := s.idleServer()
	started := make(chan func(), 1)
	mgr.On("AttachSession", testTerminalID).Run(func(mock.Arguments) {
		finish, ok := s.srv.termStarts.begin(testTerminalID)
		require.True(s.T(), ok)
		started <- finish
	}).Return(nil, nil, nil, terminal.ErrSessionNotFound).Once()
	mgr.On("AttachSession", testTerminalID).Return((<-chan []byte)(make(chan []byte)), []byte("text"), (<-chan struct{})(make(chan struct{})), nil).Once()
	conn := s.dial()
	sendControl(s.T(), conn, wsControlMessage{Type: "attach", SessionID: testTerminalID})
	finish := <-started
	time.Sleep(20 * time.Millisecond) // it's waiting by now
	finish()
	require.Equal(s.T(), wsStatusAttached, readStatusMsg(s.T(), conn).Type)
	mgr.AssertExpectations(s.T())
}

func (s *TerminalHandlerSuite) TestEndingAnIdleClosedShell() {
	for _, how := range []string{"close", "stop"} {
		s.Run(how, func() {
			mgr, reg := s.idleServer()
			s.closedShell(testShellLeft)
			conn := s.dial()
			sendControl(s.T(), conn, wsControlMessage{Type: how, SessionID: testTerminalID})
			require.Equal(s.T(), wsStatusStopped, readStatusMsg(s.T(), conn).Type)
			require.Empty(s.T(), s.srv.dockerShells.closedIDs())
			mgr.AssertNotCalled(s.T(), "StopSession", mock.Anything)
			reg.AssertNotCalled(s.T(), "RemoveContainer", mock.Anything, mock.Anything)
		})
	}
}
