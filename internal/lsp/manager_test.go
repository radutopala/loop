package lsp

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// startCall is one call to the fake StartFunc.
type startCall struct {
	containerID string
	cmd, env    []string
	workDir     string
}

type ManagerSuite struct {
	suite.Suite
	log     *syncBuffer
	manager *Manager

	mu    sync.Mutex
	calls []startCall
	// probe is what the probe prints, or probeErr its start error.
	probe    string
	probeErr error
	// readErr fails the probe's output.
	readErr error
	// serverErr fails a server's start; server is the one started.
	serverErr error
	server    *fakeProc
}

func TestManagerSuite(t *testing.T) {
	suite.Run(t, new(ManagerSuite))
}

func (s *ManagerSuite) SetupTest() {
	s.log = &syncBuffer{}
	s.calls = nil
	s.probe, s.probeErr, s.readErr, s.serverErr = "gopls\n", nil, nil, nil
	s.server = newFakeProc()
	s.manager = NewManager(s.start, func(string) fs.FS { return fstest.MapFS{} }, slog.New(slog.NewTextHandler(s.log, nil)))
	s.manager.pollInterval = time.Millisecond
	s.manager.shutdownTimeout = time.Millisecond
}

func (s *ManagerSuite) start(_ context.Context, containerID string, cmd, env []string, workDir string) (Process, error) {
	s.mu.Lock()
	s.calls = append(s.calls, startCall{containerID, cmd, env, workDir})
	s.mu.Unlock()
	if cmd[0] == "/bin/sh" {
		if s.probeErr != nil {
			return nil, s.probeErr
		}
		p := newFakeProc()
		go func() { _, _ = p.stdinR.Read(make([]byte, 1)) }()
		go func() {
			if s.readErr != nil {
				_ = p.stdoutW.CloseWithError(s.readErr)
				return
			}
			_, _ = p.stdoutW.Write([]byte(s.probe))
			p.exit()
		}()
		return p, nil
	}
	if s.serverErr != nil {
		return nil, s.serverErr
	}
	return s.server, nil
}

func (s *ManagerSuite) startCalls() []startCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]startCall(nil), s.calls...)
}

func (s *ManagerSuite) TestStatus() {
	got, err := s.manager.Status(context.Background(), "c1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]string{"blood": NotInstalled, "go": Available, "python": NotInstalled, "rust": NotInstalled, "typescript": NotInstalled}, got)

	// The probe runs once per container.
	_, err = s.manager.Status(context.Background(), "c1")
	require.NoError(s.T(), err)
	require.Len(s.T(), s.startCalls(), 1)
	require.Equal(s.T(), startCall{containerID: "c1", cmd: probeCmd()}, s.startCalls()[0])
}

func (s *ManagerSuite) TestStatusErrors() {
	tests := []struct {
		name     string
		probeErr error
		readErr  error
		want     string
	}{
		{name: "start fails", probeErr: errors.New("no such container"), want: "probing servers: no such container"},
		{name: "read fails", readErr: errors.New("conn reset"), want: "probing servers: conn reset"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.probeErr, s.readErr = tt.probeErr, tt.readErr
			_, err := s.manager.Status(context.Background(), "c1")
			require.EqualError(s.T(), err, tt.want)
		})
	}
}

func (s *ManagerSuite) TestServeErrors() {
	tests := []struct {
		name      string
		language  string
		probeErr  error
		serverErr error
		want      string
		is        error
	}{
		{name: "unknown language", language: "cobol", is: ErrUnknownLanguage},
		{name: "probe fails", language: "go", probeErr: errors.New("gone"), want: "probing servers: gone"},
		{name: "not installed", language: "rust", is: ErrNotInstalled},
		{name: "start fails", language: "go", serverErr: errors.New("exec failed"), want: "starting gopls: exec failed"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.probeErr, s.serverErr = tt.probeErr, tt.serverErr
			err := s.manager.Serve(context.Background(), newFakeConn(), "c1", "/p", nil, tt.language)
			if tt.is != nil {
				require.ErrorIs(s.T(), err, tt.is)
				return
			}
			require.EqualError(s.T(), err, tt.want)
		})
	}
}

func (s *ManagerSuite) TestServe() {
	var dirsMu sync.Mutex
	var dirs []string
	s.manager.dirFS = func(dir string) fs.FS {
		dirsMu.Lock()
		dirs = append(dirs, dir)
		dirsMu.Unlock()
		return &walkFS{}
	}
	conn := newFakeConn()
	done := make(chan error, 1)
	go func() { done <- s.manager.Serve(context.Background(), conn, "c1", "/p", []string{"/x"}, "go") }()

	// The editor initializes; the pollers' changes reach the server, from
	// the extra directory as well as the project's.
	conn.in <- []byte(`{"jsonrpc":"2.0","method":"initialized"}`)
	fromEditor := NewReader(s.server.stdinR)
	msg, err := fromEditor.Read()
	require.NoError(s.T(), err)
	require.Equal(s.T(), `{"jsonrpc":"2.0","method":"initialized"}`, string(msg))
	seen := map[string]bool{}
	for !seen["/p"] || !seen["/x"] {
		msg, err = fromEditor.Read()
		require.NoError(s.T(), err)
		require.Contains(s.T(), string(msg), "workspace/didChangeWatchedFiles")
		for _, root := range []string{"/p", "/x"} {
			if strings.Contains(string(msg), "file://"+root+"/") {
				seen[root] = true
			}
		}
	}
	dirsMu.Lock()
	require.ElementsMatch(s.T(), []string{"/p", "/x"}, dirs)
	dirsMu.Unlock()

	go func() {
		for {
			if _, err := fromEditor.Read(); err != nil {
				return
			}
		}
	}()
	close(conn.in)
	require.NoError(s.T(), <-done)
	killed, _, stdinClosed := s.server.state()
	require.True(s.T(), killed, "killed after the short shutdown timeout")
	require.True(s.T(), stdinClosed)
	require.Equal(s.T(), startCall{containerID: "c1", cmd: []string{"gopls"}, env: []string{"GOTOOLCHAIN=local"}, workDir: "/p"}, s.startCalls()[1])
}

func (s *ManagerSuite) TestForward() {
	changes := make(chan []FileEvent, 1)
	ctx, cancel := context.WithCancel(context.Background())
	emit := forward(ctx, changes)
	emit([]FileEvent{{URI: "file:///a", Type: FileCreated}})
	require.Equal(s.T(), []FileEvent{{URI: "file:///a", Type: FileCreated}}, <-changes)

	// Nobody reads: it gives up once ctx ends.
	emit([]FileEvent{{URI: "file:///b"}})
	cancel()
	emit([]FileEvent{{URI: "file:///c"}})
}
