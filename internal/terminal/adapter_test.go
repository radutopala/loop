package terminal

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type AdapterSuite struct {
	suite.Suite
	mgr     *Manager
	adapter *ManagerAdapter
	mock    *adapterMockExecClient
}

func TestAdapterSuite(t *testing.T) {
	suite.Run(t, new(AdapterSuite))
}

func (s *AdapterSuite) SetupTest() {
	s.mock = &adapterMockExecClient{}
	s.mgr = NewManager(s.mock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.adapter = NewManagerAdapter(s.mgr)
}

func (s *AdapterSuite) TestCreateSession() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, output, _, done, err := s.adapter.CreateSession(context.Background(), "container-1", []string{"/bin/sh"})
	require.NoError(s.T(), err)
	require.NotEmpty(s.T(), sid)
	require.NotNil(s.T(), output)
	require.NotNil(s.T(), done)

	// Cleanup
	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestCreateSessionError() {
	s.mock.createErr = io.ErrUnexpectedEOF

	_, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.Error(s.T(), err)
}

func (s *AdapterSuite) TestCreateSessionWithEnv() {
	s.mock.execID = "exec-env"
	s.mock.conn = newFakeConn()

	sid, output, _, done, err := s.adapter.CreateSessionWithEnv(
		context.Background(), "container-1", []string{"/bin/sh"},
		[]string{"LOOP_TERMINAL_LEAF=leaf-7"},
	)
	require.NoError(s.T(), err)
	require.NotEmpty(s.T(), sid)
	require.NotNil(s.T(), output)
	require.NotNil(s.T(), done)
	require.Equal(s.T(), []string{"LOOP_TERMINAL_LEAF=leaf-7"}, s.mock.envSeen,
		"adapter must forward env into the underlying ExecCreateWithEnv")

	_, err = s.adapter.StopSession(sid)
	require.NoError(s.T(), err)
}

func (s *AdapterSuite) TestCreateSessionWithEnvError() {
	s.mock.createErr = io.ErrUnexpectedEOF

	_, _, _, _, err := s.adapter.CreateSessionWithEnv(
		context.Background(), "container-1", nil, []string{"K=V"},
	)
	require.Error(s.T(), err)
}

func (s *AdapterSuite) TestCreateSessionAs() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	output, _, done, err := s.adapter.CreateSessionAs(context.Background(), "picked", "container-1", nil, []string{"K=V"})
	require.NoError(s.T(), err)
	require.NotNil(s.T(), output)
	require.NotNil(s.T(), done)
	require.Equal(s.T(), []string{"K=V"}, s.mock.envSeen)
	require.Equal(s.T(), map[string]bool{"picked": true}, s.adapter.Sessions())

	// The ID is taken until the session is stopped.
	_, _, _, err = s.adapter.CreateSessionAs(context.Background(), "picked", "container-1", nil, nil)
	require.ErrorIs(s.T(), err, ErrSessionExists)

	_, err = s.adapter.StopSession("picked")
	require.NoError(s.T(), err)
}

func (s *AdapterSuite) TestAttachSession() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)

	output, _, done, err := s.adapter.AttachSession(sid)
	require.NoError(s.T(), err)
	require.NotNil(s.T(), output)
	require.NotNil(s.T(), done)

	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestAttachSessionNotFound() {
	_, _, _, err := s.adapter.AttachSession("nonexistent")
	require.ErrorIs(s.T(), err, ErrSessionNotFound)
}

func (s *AdapterSuite) TestDetachSession() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, output, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)

	err = s.adapter.DetachSession(sid, output)
	require.NoError(s.T(), err)

	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestSessions() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	require.Empty(s.T(), s.adapter.Sessions())

	sid, output, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]bool{sid: true}, s.adapter.Sessions())

	require.NoError(s.T(), s.adapter.DetachSession(sid, output))
	require.Equal(s.T(), map[string]bool{sid: false}, s.adapter.Sessions())

	_, err = s.adapter.StopSession(sid)
	require.NoError(s.T(), err)
}

func (s *AdapterSuite) TestDetachSessionNotFound() {
	err := s.adapter.DetachSession("nonexistent", nil)
	require.ErrorIs(s.T(), err, ErrSessionNotFound)
}

func (s *AdapterSuite) TestSendInput() {
	s.mock.execID = "exec-1"
	conn := newFakeConn()
	s.mock.conn = conn

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)

	err = s.adapter.SendInput(sid, []byte("hello"))
	require.NoError(s.T(), err)

	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestResize() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)

	err = s.adapter.Resize(context.Background(), sid, 24, 80)
	require.NoError(s.T(), err)

	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestStopSessionNotFound() {
	_, err := s.adapter.StopSession("nonexistent")
	require.ErrorIs(s.T(), err, ErrSessionNotFound)
}

func (s *AdapterSuite) TestKillProcessGroupDelegates() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)

	// KillProcessGroup should delegate to the underlying Manager.
	// The session has a pidFile, but ExecCreate for the kill cmd will be called
	// via the mock which returns "exec-1" + the fakeConn. The kill exec attach
	// closes immediately — no error expected.
	err = s.adapter.KillProcessGroup(context.Background(), sid)
	require.NoError(s.T(), err)

	_, err2 := s.adapter.StopSession(sid)
	require.NoError(s.T(), err2)
}

func (s *AdapterSuite) TestLiveSessionsDelegates() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 1, s.adapter.LiveSessions("container-1"))

	_, err = s.adapter.StopSession(sid)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 0, s.adapter.LiveSessions("container-1"))
}

func (s *AdapterSuite) TestSetOnExitDelegates() {
	s.mock.execID = "exec-1"
	s.mock.conn = newFakeConn()
	exited := make(chan string, 1)
	s.adapter.SetOnExit(func(sessionID, containerID string) { exited <- sessionID + " " + containerID })

	sid, _, _, _, err := s.adapter.CreateSession(context.Background(), "container-1", nil)
	require.NoError(s.T(), err)
	_, err = s.adapter.StopSession(sid)
	require.NoError(s.T(), err)
	select {
	case got := <-exited:
		require.Equal(s.T(), sid+" container-1", got)
	case <-time.After(5 * time.Second):
		s.T().Fatal("timed out waiting for the exit hook")
	}
}

func (s *AdapterSuite) TestKillProcessGroupNotFound() {
	err := s.adapter.KillProcessGroup(context.Background(), "nonexistent")
	require.ErrorIs(s.T(), err, ErrSessionNotFound)
}

// adapterMockExecClient for adapter tests.
type adapterMockExecClient struct {
	execID    string
	conn      io.ReadWriteCloser
	createErr error
	envSeen   []string // last env passed via ExecCreateWithEnv
}

func (m *adapterMockExecClient) ExecCreate(_ context.Context, _ string, _ []string, _ bool) (string, error) {
	if m.createErr != nil {
		return "", m.createErr
	}
	return m.execID, nil
}

// ExecCreateWithEnv implements EnvExecClient. Captures env so the adapter
// test can assert the env-pane LOOP_TERMINAL_LEAF was forwarded end-to-end.
func (m *adapterMockExecClient) ExecCreateWithEnv(_ context.Context, _ string, _, env []string, _ bool) (string, error) {
	if m.createErr != nil {
		return "", m.createErr
	}
	m.envSeen = env
	return m.execID, nil
}

func (m *adapterMockExecClient) ExecAttach(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return m.conn, nil
}

func (m *adapterMockExecClient) ExecResize(_ context.Context, _ string, _, _ uint) error {
	return nil
}

func (m *adapterMockExecClient) ExecInspectPid(_ context.Context, _ string) (int, error) {
	return 0, nil
}

// fakeConn is a simple ReadWriteCloser that blocks on read.
type fakeConn struct {
	closed chan struct{}
}

func newFakeConn() *fakeConn {
	return &fakeConn{closed: make(chan struct{})}
}

func (f *fakeConn) Read(p []byte) (int, error) {
	<-f.closed
	return 0, io.EOF
}

func (f *fakeConn) Write(p []byte) (int, error) {
	return len(p), nil
}

func (f *fakeConn) Close() error {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}
