// Package terminal — adapter.go provides ManagerAdapter which bridges
// terminal.Manager to the api.TerminalManager interface.
package terminal

import (
	"context"
	"time"
)

// ManagerAdapter wraps a terminal.Manager to satisfy the
// api.TerminalManager interface expected by the WebSocket handler.
type ManagerAdapter struct {
	mgr *Manager
}

// NewManagerAdapter creates a new adapter around the given Manager.
func NewManagerAdapter(mgr *Manager) *ManagerAdapter {
	return &ManagerAdapter{mgr: mgr}
}

// CreateSession creates a PTY session and immediately attaches a client
// channel, returning the decomposed session fields.
func (a *ManagerAdapter) CreateSession(ctx context.Context, containerID string, cmd []string) (string, <-chan []byte, []byte, <-chan struct{}, error) {
	s, err := a.mgr.CreateSession(ctx, containerID, cmd)
	if err != nil {
		return "", nil, nil, nil, err
	}
	output, history := s.Attach()
	return s.ID(), output, history, s.Done(), nil
}

// CreateSessionWithEnv is CreateSession with extra env vars forwarded to the
// underlying Docker exec. Used by the terminal WS handler to stamp
// LOOP_TERMINAL_LEAF on terminal-pane execs.
func (a *ManagerAdapter) CreateSessionWithEnv(ctx context.Context, containerID string, cmd, env []string) (string, <-chan []byte, []byte, <-chan struct{}, error) {
	s, err := a.mgr.CreateSessionWithEnv(ctx, containerID, cmd, env)
	if err != nil {
		return "", nil, nil, nil, err
	}
	output, history := s.Attach()
	return s.ID(), output, history, s.Done(), nil
}

// CreateSessionAs is CreateSessionWithEnv with an ID the caller picked.
func (a *ManagerAdapter) CreateSessionAs(ctx context.Context, sessionID, containerID string, cmd, env []string) (<-chan []byte, []byte, <-chan struct{}, error) {
	s, err := a.mgr.CreateSessionAs(ctx, sessionID, containerID, cmd, env)
	if err != nil {
		return nil, nil, nil, err
	}
	output, history := s.Attach()
	return output, history, s.Done(), nil
}

// AttachSession re-attaches to an existing session.
func (a *ManagerAdapter) AttachSession(sessionID string) (<-chan []byte, []byte, <-chan struct{}, error) {
	return a.mgr.AttachSession(sessionID)
}

// RestoreSession starts a session in place of one CloseIdle closed.
func (a *ManagerAdapter) RestoreSession(ctx context.Context, sessionID, containerID string, cmd, env []string, left IdleSession) (<-chan []byte, []byte, <-chan struct{}, error) {
	s, err := a.mgr.RestoreSession(ctx, sessionID, containerID, cmd, env, left)
	if err != nil {
		return nil, nil, nil, err
	}
	output, history := s.Attach()
	return output, history, s.Done(), nil
}

// IdleSince returns when a session no client is attached to was last active.
func (a *ManagerAdapter) IdleSince(sessionID string) (time.Time, bool) {
	return a.mgr.IdleSince(sessionID)
}

// CloseIdle closes an idle shell session nothing runs in.
func (a *ManagerAdapter) CloseIdle(ctx context.Context, sessionID string, idle time.Duration) (IdleSession, bool, error) {
	return a.mgr.CloseIdle(ctx, sessionID, idle)
}

// DetachSession detaches a client channel from a session.
func (a *ManagerAdapter) DetachSession(sessionID string, output <-chan []byte) error {
	s, err := a.mgr.GetSession(sessionID)
	if err != nil {
		return err
	}
	return s.Detach(output)
}

// SendInput writes raw bytes to the session's PTY stdin.
func (a *ManagerAdapter) SendInput(sessionID string, data []byte) error {
	return a.mgr.SendInput(sessionID, data)
}

// Resize changes the PTY dimensions of a session.
func (a *ManagerAdapter) Resize(ctx context.Context, sessionID string, rows, cols uint) error {
	return a.mgr.Resize(ctx, sessionID, rows, cols)
}

// StopSession closes the exec connection and removes the session.
// Returns the container ID the session was running in.
func (a *ManagerAdapter) StopSession(sessionID string) (string, error) {
	return a.mgr.StopSession(sessionID)
}

// KillProcessGroup kills the exec process group for a session via PID file.
func (a *ManagerAdapter) KillProcessGroup(ctx context.Context, sessionID string) error {
	return a.mgr.KillProcessGroup(ctx, sessionID)
}

// LiveSessions returns how many sessions in a container still run their exec.
func (a *ManagerAdapter) LiveSessions(containerID string) int {
	return a.mgr.LiveSessions(containerID)
}

// SetOnExit sets a func called with a session's ID and container once the
// session's exec ends.
func (a *ManagerAdapter) SetOnExit(fn func(sessionID, containerID string)) {
	a.mgr.SetOnExit(fn)
}

// Sessions returns every session's ID, mapped to whether a client is
// attached to it.
func (a *ManagerAdapter) Sessions() map[string]bool {
	return a.mgr.Sessions()
}
