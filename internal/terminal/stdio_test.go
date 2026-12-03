package terminal

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type StdioSuite struct {
	suite.Suite
	api    *mockDockerExecAPI
	client *DockerExecClient
}

func TestStdioSuite(t *testing.T) {
	suite.Run(t, new(StdioSuite))
}

func (s *StdioSuite) SetupTest() {
	s.api = new(mockDockerExecAPI)
	s.client = &DockerExecClient{api: s.api, execUser: func() string { return "501:20" }}
}

// closeWriteConn is a net.Conn whose CloseWrite is recorded.
type closeWriteConn struct {
	net.Conn
	closedWrite bool
}

func (c *closeWriteConn) CloseWrite() error {
	c.closedWrite = true
	return nil
}

func (s *StdioSuite) TestExecStdioSplitsOutputAndWritesStdin() {
	var opts containertypes.ExecOptions
	s.api.On("ContainerExecCreate", mock.Anything, "ctr", mock.Anything).
		Run(func(args mock.Arguments) { opts = args.Get(2).(containertypes.ExecOptions) }).
		Return(containertypes.ExecCreateResponse{ID: "exec-1"}, nil)
	server, clientEnd := net.Pipe()
	defer server.Close()
	conn := &closeWriteConn{Conn: clientEnd}
	s.api.On("ContainerExecAttach", mock.Anything, "exec-1", containertypes.ExecAttachOptions{}).
		Return(types.NewHijackedResponse(conn, ""), nil)

	e, err := s.client.ExecStdio(context.Background(), "ctr", []string{"gopls"}, []string{"GOTOOLCHAIN=local"}, "/work")
	require.NoError(s.T(), err)

	require.Equal(s.T(), rootExecUser, opts.User)
	require.Equal(s.T(), []string{"GOTOOLCHAIN=local"}, opts.Env)
	require.Equal(s.T(), "/work", opts.WorkingDir)
	require.False(s.T(), opts.Tty)
	require.True(s.T(), opts.AttachStdin)
	require.Equal(s.T(), "501:20", opts.Cmd[4])
	require.Equal(s.T(), "gopls", opts.Cmd[len(opts.Cmd)-1])
	pidFile := opts.Cmd[len(opts.Cmd)-2]
	require.True(s.T(), strings.HasPrefix(pidFile, "/tmp/.loop-stdio-"), pidFile)

	go func() {
		_, _ = stdcopy.NewStdWriter(server, stdcopy.Stdout).Write([]byte("out"))
		_, _ = stdcopy.NewStdWriter(server, stdcopy.Stderr).Write([]byte("err"))
		_ = server.Close()
	}()
	errDone := make(chan string)
	go func() {
		b, _ := io.ReadAll(e.Stderr())
		errDone <- string(b)
	}()
	out, err := io.ReadAll(e.Stdout())
	require.NoError(s.T(), err)
	require.Equal(s.T(), "out", string(out))
	require.Equal(s.T(), "err", <-errDone)

	require.NoError(s.T(), e.CloseStdin())
	require.True(s.T(), conn.closedWrite)
	require.NoError(s.T(), e.Close())
	_, err = clientEnd.Write([]byte("x"))
	require.Error(s.T(), err, "the connection is closed")
}

func (s *StdioSuite) TestExecStdioWrite() {
	s.api.On("ContainerExecCreate", mock.Anything, "ctr", mock.Anything).
		Return(containertypes.ExecCreateResponse{ID: "exec-1"}, nil)
	server, clientEnd := net.Pipe()
	defer server.Close()
	s.api.On("ContainerExecAttach", mock.Anything, "exec-1", containertypes.ExecAttachOptions{}).
		Return(types.NewHijackedResponse(clientEnd, ""), nil)

	e, err := s.client.ExecStdio(context.Background(), "ctr", []string{"gopls"}, nil, "/work")
	require.NoError(s.T(), err)
	got := make(chan string)
	go func() {
		buf := make([]byte, 2)
		n, _ := server.Read(buf)
		got <- string(buf[:n])
	}()
	n, err := e.Write([]byte("hi"))
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, n)
	require.Equal(s.T(), "hi", <-got)
}

func (s *StdioSuite) TestExecStdioErrors() {
	tests := []struct {
		name      string
		createErr error
		attachErr error
		want      string
	}{
		{name: "create", createErr: errors.New("boom"), want: "creating exec: boom"},
		{name: "attach", attachErr: errors.New("boom"), want: "attaching exec: boom"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.api.On("ContainerExecCreate", mock.Anything, "ctr", mock.Anything).
				Return(containertypes.ExecCreateResponse{ID: "exec-1"}, tt.createErr)
			s.api.On("ContainerExecAttach", mock.Anything, "exec-1", mock.Anything).
				Return(types.HijackedResponse{}, tt.attachErr).Maybe()
			_, err := s.client.ExecStdio(context.Background(), "ctr", []string{"gopls"}, nil, "/work")
			require.EqualError(s.T(), err, tt.want)
		})
	}
}

func (s *StdioSuite) TestKill() {
	tests := []struct {
		name      string
		createErr error
		attachErr error
		want      string
	}{
		{name: "kills the session"},
		{name: "create fails", createErr: errors.New("boom"), want: "creating kill exec: boom"},
		{name: "attach fails", attachErr: errors.New("boom"), want: "attaching kill exec: boom"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			main, mainEnd := net.Pipe()
			defer main.Close()
			s.api.On("ContainerExecCreate", mock.Anything, "ctr", mock.MatchedBy(func(o containertypes.ExecOptions) bool {
				return o.User == rootExecUser
			})).Return(containertypes.ExecCreateResponse{ID: "exec-1"}, nil).Once()
			s.api.On("ContainerExecAttach", mock.Anything, "exec-1", mock.Anything).
				Return(types.NewHijackedResponse(mainEnd, ""), nil).Once()
			e, err := s.client.ExecStdio(context.Background(), "ctr", []string{"gopls"}, nil, "/work")
			require.NoError(s.T(), err)

			var killCmd []string
			s.api.On("ContainerExecCreate", mock.Anything, "ctr", mock.MatchedBy(func(o containertypes.ExecOptions) bool {
				return o.User == "501:20"
			})).Run(func(args mock.Arguments) {
				killCmd = args.Get(2).(containertypes.ExecOptions).Cmd
			}).Return(containertypes.ExecCreateResponse{ID: "kill-1"}, tt.createErr).Once()
			killSrv, killEnd := net.Pipe()
			_ = killSrv.Close()
			s.api.On("ContainerExecAttach", mock.Anything, "kill-1", containertypes.ExecAttachOptions{}).
				Return(types.NewHijackedResponse(killEnd, ""), tt.attachErr).Maybe()

			err = e.Kill(context.Background())
			if tt.want != "" {
				require.EqualError(s.T(), err, tt.want)
			} else {
				require.NoError(s.T(), err)
				require.Equal(s.T(), "/bin/sh", killCmd[0])
				require.Contains(s.T(), killCmd[2], "/tmp/.loop-stdio-")
			}
			_, err = mainEnd.Write([]byte("x"))
			require.Error(s.T(), err, "the main connection is closed")
		})
	}
}
