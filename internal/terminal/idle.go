package terminal

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// cwdEnv names, to the default shell, the folder it starts in.
const cwdEnv = "LOOP_SHELL_CWD"

// idleScriptTimeout bounds a script run in a container to look into or close
// an idle session.
const idleScriptTimeout = 10 * time.Second

// restoredBreak ends the history of a closed session before a new shell's
// own output: it turns off the modes a program may have left on (colors, the
// alternate screen, mouse reporting, a hidden cursor) and starts a new line.
const restoredBreak = "\x1b[0m\x1b[?1047l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?25h\r\n"

// idleProbeScript prints the working directory of the shell whose PID is in
// the file named by its %s, between idleProbeStart and idleProbeEnd, when
// nothing but that shell runs. It prints nothing when something else does,
// or when it can't tell:
//   - a process in the shell's session, a job in the background say. The
//     shell's own ancestors, the gate's wrapper, are in it too and don't
//     count;
//   - a child of the shell in a session of its own;
//   - a daemon: an orphan that left the session that started it. The
//     container's own helpers stay in session 1.
//
// It reads /proc, as not every image has ps. A stat line's command name may
// hold anything, so the fields are those after its last ")": state, parent,
// process group, session.
const idleProbeScript = `p=$(cat %s 2>/dev/null); [ -n "$p" ] || exit 0
st() { l=$(cat "/proc/$1/stat" 2>/dev/null) || return 1; set -- ${l##*) }; state=$1; parent=$2; session=$4; }
st "$p" || exit 0
shell_session=$session; above=" $p "
while [ "$parent" -gt 1 ]; do a=$parent; above="$above$a "; st "$a" || exit 0; done
for d in /proc/[0-9]*; do
n=${d#/proc/}
case "$above" in *" $n "*) continue;; esac
st "$n" || continue
[ "$state" != Z ] || continue
[ "$session" != "$shell_session" ] && [ "$parent" != "$p" ] || exit 0
[ "$parent" != 1 ] || [ "$session" = 1 ] || exit 0
done
printf '<loop-idle>%%s</loop-idle>' "$(readlink "/proc/$p/cwd" 2>/dev/null)"`

// What idleProbeScript prints around the working directory.
const (
	idleProbeStart = "<loop-idle>"
	idleProbeEnd   = "</loop-idle>"
)

// IdleSession is what a session CloseIdle closed leaves for the one that
// takes its place.
type IdleSession struct {
	History []byte
	Dir     string // the shell's working directory, "" when unknown
}

// AttachSession attaches a client to a session. CloseIdle either sees the
// client or has the session gone first.
func (m *Manager) AttachSession(id string) (<-chan []byte, []byte, <-chan struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, nil, nil, ErrSessionNotFound
	}
	output, history := s.Attach()
	return output, history, s.done, nil
}

// RestoreSession is CreateSessionAs for a shell that takes the place of one
// CloseIdle closed: it has that one's history, and starts in its folder.
func (m *Manager) RestoreSession(ctx context.Context, sessionID, containerID string, cmd, env []string, left IdleSession) (*Session, error) {
	if _, err := m.GetSession(sessionID); err == nil {
		return nil, ErrSessionExists
	}
	if left.Dir != "" {
		env = append(env[:len(env):len(env)], cwdEnv+"="+left.Dir)
	}
	return m.createSession(ctx, sessionID, containerID, cmd, env, left.History)
}

// idleSince returns when the session was last active. It reports false for
// one that a client is attached to or whose exec ended.
func (s *Session) idleSince() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		return time.Time{}, false
	default:
	}
	return s.lastActive, len(s.clients) == 0
}

// IdleSince returns when a session was last active: its last output, input,
// attach or detach. It reports false for a session that's gone, ended, or
// has a client attached.
func (m *Manager) IdleSince(id string) (time.Time, bool) {
	s, err := m.GetSession(id)
	if err != nil {
		return time.Time{}, false
	}
	return s.idleSince()
}

// CloseIdle closes a container shell that has had no client, input or output
// for idle, if nothing runs in it but the shell itself. It reports whether it
// did, and what the shell leaves. A shell that it can't look into stays.
func (m *Manager) CloseIdle(ctx context.Context, id string, idle time.Duration) (IdleSession, bool, error) {
	s, err := m.GetSession(id)
	if err != nil {
		return IdleSession{}, false, err
	}
	since, ok := s.idleSince()
	if !ok || s.pidFile == "" || time.Since(since) < idle {
		return IdleSession{}, false, nil
	}
	dir, free, err := m.probeIdle(ctx, s)
	if err != nil || !free {
		return IdleSession{}, false, err
	}

	// Something may have happened in it during the probe.
	m.mu.Lock()
	now, ok := s.idleSince()
	if !ok || !now.Equal(since) || m.sessions[id] != s {
		m.mu.Unlock()
		return IdleSession{}, false, nil
	}
	delete(m.sessions, id)
	m.mu.Unlock()

	left := IdleSession{History: s.leftHistory(), Dir: dir}
	// Waits for the kill to finish: it goes by a file named after the session
	// ID, which the shell that takes this one's place writes too.
	if _, err := m.runScript(ctx, s, killSessionScript); err != nil {
		m.logger.Warn("idle shell: kill failed", "session_id", id, "error", err)
	}
	if err := s.end(); err != nil {
		m.logger.Warn("idle shell: closing the exec failed", "session_id", id, "error", err)
	}
	return left, true, nil
}

// leftHistory is the history the session leaves. One that was restored and
// never typed in has only a new prompt to add, so it leaves what it got.
func (s *Session) leftHistory() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.restored) > 0 && !s.typed {
		return s.restored
	}
	return s.buf.Bytes()
}

// probeIdle reports whether nothing but the session's shell runs, and the
// shell's working directory.
func (m *Manager) probeIdle(ctx context.Context, s *Session) (dir string, free bool, err error) {
	out, err := m.runScript(ctx, s, idleProbeScript)
	if err != nil {
		return "", false, fmt.Errorf("idle probe: %w", err)
	}
	// Docker puts a header before the output, which the markers leave out.
	_, rest, started := strings.Cut(out, idleProbeStart)
	dir, _, ended := strings.Cut(rest, idleProbeEnd)
	if !started || !ended {
		return "", false, nil
	}
	return dir, true, nil
}

// runScript runs a script in the session's container, with the session's PID
// file for its %s, and returns its output once it ends.
func (m *Manager) runScript(ctx context.Context, s *Session, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, idleScriptTimeout)
	defer cancel()
	execID, err := m.client.ExecCreate(ctx, s.containerID, []string{"/bin/sh", "-c", fmt.Sprintf(script, s.pidFile)}, false)
	if err != nil {
		return "", fmt.Errorf("creating exec: %w", err)
	}
	conn, err := m.client.ExecAttach(ctx, execID)
	if err != nil {
		return "", fmt.Errorf("attaching exec: %w", err)
	}
	defer conn.Close()
	// A read on the connection doesn't end with ctx.
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	out, err := io.ReadAll(conn)
	if err != nil {
		return "", fmt.Errorf("reading exec: %w", err)
	}
	return string(out), nil
}
