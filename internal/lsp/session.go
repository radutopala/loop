package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"
)

// Process is a running server: its stdin is written to, its stdout carries
// framed messages and its stderr its log.
type Process interface {
	io.Writer
	Stdout() io.Reader
	Stderr() io.Reader
	// CloseStdin ends the server's input.
	CloseStdin() error
	// Kill ends the server and whatever it started.
	Kill(ctx context.Context) error
	// Close releases a server that has ended.
	Close() error
}

// Conn is the editor's end: a WebSocket carrying one JSON-RPC message per
// text frame.
type Conn interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
}

// textMessage is a WebSocket text frame's type.
const textMessage = 1

// ErrExited is returned when the server ends while the editor is connected.
var ErrExited = errors.New("lsp: server exited")

// DefaultShutdownTimeout is how long a server gets to exit after the
// editor leaves before it is killed.
const DefaultShutdownTimeout = 3 * time.Second

// Session bridges one editor connection and one server.
type Session struct {
	Conn   Conn
	Proc   Process
	Logger *slog.Logger
	// Changes carries file changes on disk to pass on to the server. Nil
	// passes none.
	Changes <-chan []FileEvent
	// ShutdownTimeout bounds the server's exit once the editor leaves.
	ShutdownTimeout time.Duration

	writeMu     sync.Mutex
	initialized bool
}

// Run bridges until the editor leaves, ctx ends or the server exits. Once
// the editor is gone it asks the server to shut down, and kills it if it
// hasn't exited in time. A server that exits by itself returns ErrExited.
func (s *Session) Run(ctx context.Context) error {
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		r := NewReader(s.Proc.Stdout())
		for {
			msg, err := r.Read()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					s.Logger.Debug("lsp: reading server output", "error", err)
				}
				return
			}
			// The editor may be gone already, mid shutdown: the rest of the
			// output still has to be read for the server to finish.
			_ = s.Conn.WriteMessage(textMessage, msg)
		}
	}()
	go func() {
		sc := bufio.NewScanner(s.Proc.Stderr())
		sc.Buffer(make([]byte, 64*1024), MaxMessageSize)
		for sc.Scan() {
			s.Logger.Debug("lsp: server log", "line", sc.Text())
		}
		_, _ = io.Copy(io.Discard, s.Proc.Stderr())
	}()
	editorDone := make(chan struct{})
	go func() {
		defer close(editorDone)
		for {
			_, msg, err := s.Conn.ReadMessage()
			if err != nil {
				return
			}
			if err := s.toServer(msg); err != nil {
				s.Logger.Debug("lsp: writing to server", "error", err)
				return
			}
		}
	}()

	for {
		select {
		case <-serverDone:
			_ = s.Proc.Close()
			return ErrExited
		case <-editorDone:
			s.shutdown(serverDone)
			return nil
		case <-ctx.Done():
			s.shutdown(serverDone)
			return nil
		case events := <-s.Changes:
			s.notifyChanges(events)
		}
	}
}

// toServer passes one editor message on, noting when the editor has
// finished initializing: file changes are only sent after that.
func (s *Session) toServer(msg []byte) error {
	var head struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(msg, &head)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := Write(s.Proc, msg); err != nil {
		return err
	}
	if head.Method == "initialized" {
		s.initialized = true
	}
	return nil
}

// notifyChanges sends workspace/didChangeWatchedFiles, once the server is
// initialized.
func (s *Session) notifyChanges(events []FileEvent) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if !s.initialized {
		s.Logger.Debug("lsp: file changes before initialized, dropped", "count", len(events))
		return
	}
	msg, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "workspace/didChangeWatchedFiles",
		"params":  map[string]any{"changes": events},
	})
	if err := Write(s.Proc, msg); err != nil {
		s.Logger.Debug("lsp: sending file changes", "error", err)
	}
}

// shutdown asks the server to exit, the way LSP has a client do it, closes
// its input, and kills it if it is still running after ShutdownTimeout.
func (s *Session) shutdown(serverDone <-chan struct{}) {
	s.writeMu.Lock()
	if s.initialized {
		_ = Write(s.Proc, []byte(`{"jsonrpc":"2.0","id":"loop-shutdown","method":"shutdown"}`))
		_ = Write(s.Proc, []byte(`{"jsonrpc":"2.0","method":"exit"}`))
	}
	_ = s.Proc.CloseStdin()
	s.writeMu.Unlock()
	t := time.NewTimer(s.ShutdownTimeout)
	defer t.Stop()
	select {
	case <-serverDone:
		_ = s.Proc.Close()
	case <-t.C:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Proc.Kill(ctx); err != nil {
			s.Logger.Debug("lsp: killing server", "error", err)
		}
	}
}
