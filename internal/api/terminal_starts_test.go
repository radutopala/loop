package api

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/terminal"
)

const testTerminalID = "0123456789abcdef0123456789abcdef"

// slowExecClient is an exec client whose shell starts only once released.
type slowExecClient struct {
	creating chan struct{}
	release  chan struct{}
	shell    net.Conn // the client's end of the shell's PTY
}

func (c *slowExecClient) ExecCreate(context.Context, string, []string, bool) (string, error) {
	c.creating <- struct{}{}
	<-c.release
	return "exec-1", nil
}

func (c *slowExecClient) ExecAttach(context.Context, string) (io.ReadWriteCloser, error) {
	return c.shell, nil
}

func (c *slowExecClient) ExecResize(context.Context, string, uint, uint) error { return nil }

func (c *slowExecClient) ExecInspectPid(context.Context, string) (int, error) { return 0, nil }

// startSlowShell sends a create for a shell that doesn't start until
// released, from a pane that types a command and goes away meanwhile.
func (s *TerminalHandlerSuite) startSlowShell() (*slowExecClient, net.Conn, *terminal.Manager) {
	pty, shell := net.Pipe()
	s.T().Cleanup(func() { _ = pty.Close() })
	client := &slowExecClient{creating: make(chan struct{}, 2), release: make(chan struct{}), shell: shell}
	mgr := terminal.NewManager(client, slog.New(slog.DiscardHandler))
	s.srv.SetHostTerminalManager(terminal.NewManagerAdapter(mgr))

	conn, ts := s.dialWS()
	s.T().Cleanup(ts.Close)
	sendControl(s.T(), conn, wsControlMessage{Type: "create", Target: "host", TerminalID: testTerminalID})
	<-client.creating
	sendControl(s.T(), conn, wsControlMessage{Type: "input", Data: base64.StdEncoding.EncodeToString([]byte("ls\n"))})
	require.NoError(s.T(), conn.Close())
	return client, pty, mgr
}

func (s *TerminalHandlerSuite) TestAttachWaitsForSessionStillStarting() {
	client, pty, mgr := s.startSlowShell()

	back, ts := s.dialWS()
	defer ts.Close()
	defer back.Close()
	sendControl(s.T(), back, wsControlMessage{Type: "attach", Target: "host", SessionID: testTerminalID})
	close(client.release)

	msg := readStatusMsg(s.T(), back)
	require.Equal(s.T(), wsStatusMessage{Type: "attached", SessionID: testTerminalID}, msg)
	require.Equal(s.T(), []string{testTerminalID}, mgr.ListSessions(), "no second shell")

	// The command typed before leaving runs in the shell the pane is back in.
	require.NoError(s.T(), pty.SetDeadline(time.Now().Add(2*time.Second)))
	typed := make([]byte, 3)
	_, err := io.ReadFull(pty, typed)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "ls\n", string(typed))
	_, err = pty.Write([]byte("README.md"))
	require.NoError(s.T(), err)
	require.Equal(s.T(), "README.md", string(readBinaryMsg(s.T(), back)))
}

func (s *TerminalHandlerSuite) TestCloseWaitsForSessionStillStarting() {
	client, pty, mgr := s.startSlowShell()
	go func() { _, _ = io.Copy(io.Discard, pty) }()

	other, ts := s.dialWS()
	defer ts.Close()
	defer other.Close()
	sendControl(s.T(), other, wsControlMessage{Type: "close", Target: "host", SessionID: testTerminalID})
	close(client.release)

	require.Equal(s.T(), "stopped", readStatusMsg(s.T(), other).Type)
	require.Empty(s.T(), mgr.ListSessions())
}

func (s *TerminalHandlerSuite) TestCreateUnderTerminalID() {
	out := (<-chan []byte)(make(chan []byte))
	tests := []struct {
		name string
		msg  wsControlMessage
		env  []string
	}{
		{"shell", wsControlMessage{ContainerID: "ctr", Cmd: []string{"bash"}}, nil},
		{"pane", wsControlMessage{ContainerID: "ctr", Cmd: []string{"bash"}, LeafID: "leaf-1"}, []string{"LOOP_TERMINAL_LEAF=leaf-1"}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.terminal.On("CreateSessionAs", mock.Anything, testTerminalID, "ctr", []string{"bash"}, tt.env).Return(out, nil)
			conn, ts := s.dialWS()
			defer ts.Close()
			defer conn.Close()
			tt.msg.Type, tt.msg.TerminalID = "create", testTerminalID
			sendControl(s.T(), conn, tt.msg)
			require.Equal(s.T(), wsStatusMessage{Type: "created", SessionID: testTerminalID}, readStatusMsg(s.T(), conn))
		})
	}
}

func (s *TerminalHandlerSuite) TestCreateUnderTerminalIDRefused() {
	tests := []struct {
		name, id, want, code string
		setup                func()
	}{
		{"not plain hex", "x; rm -rf /", "invalid terminal_id", wsErrCodeInvalidInput, func() {}},
		{"already starting", testTerminalID, "terminal_id is already starting", wsErrCodeInvalidInput, func() {
			_, ok := s.srv.termStarts.begin(testTerminalID)
			require.True(s.T(), ok)
		}},
		{"create fails", testTerminalID, "no shell", wsErrCodeSessionFailed, func() {
			s.terminal.On("CreateSessionAs", mock.Anything, testTerminalID, "ctr", mock.Anything, mock.Anything).Return(nil, errors.New("no shell"))
		}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			tt.setup()
			conn, ts := s.dialWS()
			defer ts.Close()
			defer conn.Close()
			sendControl(s.T(), conn, wsControlMessage{Type: "create", ContainerID: "ctr", TerminalID: tt.id})
			require.Equal(s.T(), wsStatusMessage{Type: "error", Message: tt.want, ErrorCode: tt.code}, readStatusMsg(s.T(), conn))
		})
	}
}
