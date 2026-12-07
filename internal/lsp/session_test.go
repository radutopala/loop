package lsp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// fakeProc is a server whose ends the test holds: it reads what the
// session writes from stdin and writes the server's output to stdout.
type fakeProc struct {
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	killErr error

	mu          sync.Mutex
	killed      bool
	closed      bool
	stdinClosed bool
}

func newFakeProc() *fakeProc {
	p := &fakeProc{}
	p.stdinR, p.stdinW = io.Pipe()
	p.stdoutR, p.stdoutW = io.Pipe()
	p.stderrR, p.stderrW = io.Pipe()
	return p
}

func (p *fakeProc) Write(b []byte) (int, error) { return p.stdinW.Write(b) }
func (p *fakeProc) Stdout() io.Reader           { return p.stdoutR }
func (p *fakeProc) Stderr() io.Reader           { return p.stderrR }

func (p *fakeProc) CloseStdin() error {
	p.mu.Lock()
	p.stdinClosed = true
	p.mu.Unlock()
	return p.stdinW.Close()
}

func (p *fakeProc) Kill(context.Context) error {
	p.mu.Lock()
	p.killed = true
	p.mu.Unlock()
	_ = p.stdoutW.Close()
	_ = p.stderrW.Close()
	return p.killErr
}

func (p *fakeProc) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	return nil
}

func (p *fakeProc) state() (killed, closed, stdinClosed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killed, p.closed, p.stdinClosed
}

// exit ends the server's output.
func (p *fakeProc) exit() {
	_ = p.stdoutW.Close()
	_ = p.stderrW.Close()
}

// fakeConn is the editor's WebSocket.
type fakeConn struct {
	in  chan []byte
	out chan []byte
}

func newFakeConn() *fakeConn {
	return &fakeConn{in: make(chan []byte), out: make(chan []byte, 16)}
}

func (c *fakeConn) ReadMessage() (int, []byte, error) {
	msg, ok := <-c.in
	if !ok {
		return 0, nil, errors.New("closed")
	}
	return textMessage, msg, nil
}

func (c *fakeConn) WriteMessage(_ int, data []byte) error {
	c.out <- data
	return nil
}

// syncBuffer is a log sink safe across goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type SessionSuite struct {
	suite.Suite
	proc    *fakeProc
	conn    *fakeConn
	log     *syncBuffer
	changes chan []FileEvent
	session *Session
	// fromEditor reads what reached the server's stdin.
	fromEditor *Reader
}

func TestSessionSuite(t *testing.T) {
	suite.Run(t, new(SessionSuite))
}

func (s *SessionSuite) SetupTest() {
	s.proc = newFakeProc()
	s.conn = newFakeConn()
	s.log = &syncBuffer{}
	s.changes = make(chan []FileEvent)
	s.session = &Session{
		Conn:            s.conn,
		Proc:            s.proc,
		Logger:          slog.New(slog.NewTextHandler(s.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Changes:         s.changes,
		ShutdownTimeout: 5 * time.Second,
	}
	s.fromEditor = NewReader(s.proc.stdinR)
}

func (s *SessionSuite) run(ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() { done <- s.session.Run(ctx) }()
	return done
}

func (s *SessionSuite) readServerInput() string {
	msg, err := s.fromEditor.Read()
	require.NoError(s.T(), err)
	return string(msg)
}

func (s *SessionSuite) TestBridgesAndShutsDown() {
	done := s.run(context.Background())

	s.conn.in <- []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	require.Equal(s.T(), `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, s.readServerInput())

	require.NoError(s.T(), Write(s.proc.stdoutW, []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)))
	require.Equal(s.T(), `{"jsonrpc":"2.0","id":1,"result":{}}`, string(<-s.conn.out))

	_, err := s.proc.stderrW.Write([]byte("gopls: starting\n"))
	require.NoError(s.T(), err)
	require.Eventually(s.T(), func() bool { return strings.Contains(s.log.String(), "gopls: starting") }, 5*time.Second, time.Millisecond)

	// Changes before initialized are dropped; after, they are sent.
	s.changes <- []FileEvent{{URI: "file:///p/early.go", Type: FileChanged}}
	require.Eventually(s.T(), func() bool { return strings.Contains(s.log.String(), "before initialized, dropped") }, 5*time.Second, time.Millisecond)
	s.conn.in <- []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)
	require.Equal(s.T(), `{"jsonrpc":"2.0","method":"initialized","params":{}}`, s.readServerInput())
	s.changes <- []FileEvent{{URI: "file:///p/a.go", Type: FileChanged}}
	require.Equal(s.T(), `{"jsonrpc":"2.0","method":"workspace/didChangeWatchedFiles","params":{"changes":[{"uri":"file:///p/a.go","type":2}]}}`, s.readServerInput())

	// The editor leaves: shutdown, exit, then the input ends.
	close(s.conn.in)
	require.Equal(s.T(), `{"jsonrpc":"2.0","id":"loop-shutdown","method":"shutdown"}`, s.readServerInput())
	require.Equal(s.T(), `{"jsonrpc":"2.0","method":"exit"}`, s.readServerInput())
	_, err = s.fromEditor.Read()
	require.ErrorIs(s.T(), err, io.EOF)

	// Its reply to shutdown still has to be read for it to finish.
	require.NoError(s.T(), Write(s.proc.stdoutW, []byte(`{"jsonrpc":"2.0","id":"loop-shutdown","result":null}`)))
	<-s.conn.out
	s.proc.exit()
	require.NoError(s.T(), <-done)
	killed, closed, _ := s.proc.state()
	require.False(s.T(), killed)
	require.True(s.T(), closed)
}

func (s *SessionSuite) TestEditorLeavesBeforeInitializing() {
	done := s.run(context.Background())
	close(s.conn.in)
	_, err := s.fromEditor.Read()
	require.ErrorIs(s.T(), err, io.EOF, "no shutdown for a server never initialized")
	s.proc.exit()
	require.NoError(s.T(), <-done)
}

func (s *SessionSuite) TestServerExits() {
	done := s.run(context.Background())
	s.proc.exit()
	require.ErrorIs(s.T(), <-done, ErrExited)
	_, closed, _ := s.proc.state()
	require.True(s.T(), closed)
}

func (s *SessionSuite) TestBadServerOutput() {
	done := s.run(context.Background())
	_, err := s.proc.stdoutW.Write([]byte("garbage\r\n\r\n"))
	require.NoError(s.T(), err)
	require.ErrorIs(s.T(), <-done, ErrExited)
	require.Contains(s.T(), s.log.String(), "reading server output")
}

func (s *SessionSuite) TestKillsAfterTimeout() {
	tests := []struct {
		name    string
		killErr error
	}{
		{name: "killed"},
		{name: "kill fails", killErr: errors.New("no such container")},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.session.ShutdownTimeout = time.Millisecond
			s.proc.killErr = tt.killErr
			stdin := s.proc.stdinR
			go func() { _, _ = io.Copy(io.Discard, stdin) }()
			ctx, cancel := context.WithCancel(context.Background())
			done := s.run(ctx)
			cancel()
			require.NoError(s.T(), <-done)
			killed, _, stdinClosed := s.proc.state()
			require.True(s.T(), killed)
			require.True(s.T(), stdinClosed)
			if tt.killErr != nil {
				require.Contains(s.T(), s.log.String(), "no such container")
			}
		})
	}
}

func (s *SessionSuite) TestWriteFailures() {
	done := s.run(context.Background())
	s.conn.in <- []byte(`{"jsonrpc":"2.0","method":"initialized"}`)
	s.readServerInput()

	// The server's input is gone: file changes and editor messages fail.
	_ = s.proc.stdinR.Close()
	s.changes <- []FileEvent{{URI: "file:///p/a.go", Type: FileChanged}}
	require.Eventually(s.T(), func() bool { return strings.Contains(s.log.String(), "sending file changes") }, 5*time.Second, time.Millisecond)
	s.conn.in <- []byte(`{}`)
	require.Eventually(s.T(), func() bool { return strings.Contains(s.log.String(), "writing to server") }, 5*time.Second, time.Millisecond)
	// The server exits once the session is shutting it down: exiting
	// earlier races the editor's end, and Run would report ErrExited.
	require.Eventually(s.T(), func() bool { _, _, stdinClosed := s.proc.state(); return stdinClosed }, 5*time.Second, time.Millisecond)
	s.proc.exit()
	require.NoError(s.T(), <-done)
}
