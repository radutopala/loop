package api

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/radutopala/loop/internal/terminal"
)

// idleCloser is a terminal manager that can close a shell left idle and
// start another in its place. terminal.ManagerAdapter implements it.
type idleCloser interface {
	sessionLister
	IdleSince(sessionID string) (time.Time, bool)
	CloseIdle(ctx context.Context, sessionID string, idle time.Duration) (terminal.IdleSession, bool, error)
	RestoreSession(ctx context.Context, sessionID, containerID string, cmd, env []string, left terminal.IdleSession) (output <-chan []byte, history []byte, done <-chan struct{}, err error)
}

// dockerShellCmd is the command the Docker Shell pane starts.
var dockerShellCmd = []string{"/bin/bash"}

// dockerShell is a Docker Shell pane's session.
type dockerShell struct {
	create                 wsControlMessage // what started it
	dirPath, parentDirPath string           // the channel's, for its config
	// left is what the shell left when it was closed for being idle, or nil
	// while it runs.
	left *terminal.IdleSession
}

// dockerShells tracks the Docker Shell panes' sessions by their ID. One
// closed for being idle stays, for its pane to get it back, until the pane
// is closed or no app window claims it any more. What it showed is kept in
// memory only.
type dockerShells struct {
	mu     sync.Mutex
	shells map[string]dockerShell
}

func (d *dockerShells) put(id string, sh dockerShell) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.shells == nil {
		d.shells = make(map[string]dockerShell)
	}
	d.shells[id] = sh
}

// takeClosed removes and returns a shell that was closed for being idle.
func (d *dockerShells) takeClosed(id string) (dockerShell, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sh := d.shells[id]
	if sh.left == nil {
		return dockerShell{}, false
	}
	delete(d.shells, id)
	return sh, true
}

// closedIDs returns the shells that were closed for being idle.
func (d *dockerShells) closedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var ids []string
	for id, sh := range d.shells {
		if sh.left != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// running returns the shells that weren't closed, and forgets those the
// manager has no session for any more.
func (d *dockerShells) running(mgr sessionLister) map[string]dockerShell {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Listed under the lock: a shell is put once its session is there.
	sessions := mgr.Sessions()
	out := make(map[string]dockerShell)
	for id, sh := range d.shells {
		if sh.left != nil {
			continue
		}
		if _, ok := sessions[id]; !ok {
			delete(d.shells, id)
			continue
		}
		out[id] = sh
	}
	return out
}

// closeIdleShells closes the Docker Shell panes' shells that aren't on
// screen, have nothing running in them, and had no input or output for the
// channel's shell_idle_sec. Each pane gets its shell back, with what it
// showed and its folder, when it's next on screen (see restoreShell).
func (s *Server) closeIdleShells(ctx context.Context) {
	mgr, ok := s.termManager.(idleCloser)
	if !ok {
		return
	}
	for id, sh := range s.dockerShells.running(mgr) {
		since, ok := mgr.IdleSince(id)
		if !ok {
			continue
		}
		cfg := s.configs.merged(sh.dirPath, sh.parentDirPath)
		if cfg == nil || cfg.ShellIdle <= 0 || time.Since(since) < cfg.ShellIdle {
			continue
		}
		s.closeIdleShell(ctx, mgr, id, sh, cfg.ShellIdle)
	}
}

func (s *Server) closeIdleShell(ctx context.Context, mgr idleCloser, id string, sh dockerShell, idle time.Duration) {
	// A pane that comes back meanwhile waits for what the shell leaves.
	finished, ok := s.termStarts.begin(id)
	if !ok {
		return
	}
	defer finished()
	left, closed, err := mgr.CloseIdle(ctx, id, idle)
	if err != nil {
		s.logger.Warn("idle shell: not closed", "session_id", id, "error", err)
		return
	}
	if !closed {
		return
	}
	sh.left = &left
	s.dockerShells.put(id, sh)
	s.logger.Info("idle shell: closed", "session_id", id, "channel_id", sh.create.ChannelID, "idle", idle)
}

// trackShell records a session that is a Docker Shell pane's shell, in the
// channel's shared shell container, which alone closes when idle.
func (t *terminalWSConn) trackShell(msg wsControlMessage, dirPath, parentDirPath string) {
	if msg.TerminalID == "" || !slices.Equal(msg.Cmd, dockerShellCmd) {
		return
	}
	t.dockerShells.put(msg.TerminalID, dockerShell{create: msg, dirPath: dirPath, parentDirPath: parentDirPath})
}

// takeClosedShell returns the shell with that ID if it was closed for being
// idle, once it isn't being closed or started any more.
func (t *terminalWSConn) takeClosedShell(id string) (dockerShell, bool) {
	t.starts.wait(id)
	return t.dockerShells.takeClosed(id)
}

// restoreShell starts a shell in place of one that was closed for being
// idle, under its ID. It reports whether there was one to restore.
func (t *terminalWSConn) restoreShell(ctx context.Context, id string) bool {
	started, ok := t.starts.begin(id)
	for !ok {
		t.starts.wait(id)
		started, ok = t.starts.begin(id)
	}
	defer started()
	sh, ok := t.dockerShells.takeClosed(id)
	if !ok {
		return false
	}
	t.create(ctx, sh.create, sh.left)
	return true
}

// attachSession attaches to a session, and restores one that was closed for
// being idle. restored reports that there was one, and that the client was
// told how starting it went.
func (t *terminalWSConn) attachSession(ctx context.Context, mgr TerminalManager, target, id string) (output <-chan []byte, history []byte, done <-chan struct{}, restored bool, err error) {
	output, history, done, err = mgr.AttachSession(id)
	if target != targetAgent || !errors.Is(err, terminal.ErrSessionNotFound) {
		return output, history, done, false, err
	}
	if t.restoreShell(ctx, id) {
		return nil, nil, nil, true, nil
	}
	// Another window may have just restored it.
	output, history, done, err = mgr.AttachSession(id)
	return output, history, done, false, err
}
