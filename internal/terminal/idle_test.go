package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type IdleSuite struct {
	suite.Suite
}

func TestIdleSuite(t *testing.T) {
	suite.Run(t, new(IdleSuite))
}

// procEntry is a process in a fake /proc.
type procEntry struct {
	pid, parent, session int
	state, comm          string
}

func (s *IdleSuite) TestProbeScript() {
	// The gate's wrapper (20) runs the shell (21), in the shell's session.
	shell := []procEntry{
		{pid: 1, session: 1},
		{pid: 7, parent: 1, session: 1, comm: "helper"},
		{pid: 20, session: 20, comm: "wrapper"},
		{pid: 21, parent: 20, session: 20, comm: "bash"},
		{pid: 30, session: 30, comm: "another shell"},
		{pid: 31, parent: 30, session: 30},
	}
	tests := []struct {
		name  string
		pid   string
		extra []procEntry
		idle  bool
	}{
		{name: "only the shell", pid: "21", idle: true},
		{name: "a job in its session", pid: "21", extra: []procEntry{{pid: 40, parent: 21, session: 20}}},
		{name: "a job left by a subshell", pid: "21", extra: []procEntry{{pid: 40, parent: 1, session: 20}}},
		{name: "a child in its own session", pid: "21", extra: []procEntry{{pid: 40, parent: 21, session: 40}}},
		{name: "a daemon", pid: "21", extra: []procEntry{{pid: 40, parent: 1, session: 40}}},
		{name: "a name with spaces and brackets", pid: "21", extra: []procEntry{{pid: 40, parent: 21, session: 20, comm: "a) S 1 1 (b"}}},
		{name: "a job that ended", pid: "21", extra: []procEntry{{pid: 40, parent: 21, session: 20, state: "Z"}}, idle: true},
		{name: "the shell is gone", pid: "99"},
		{name: "no PID file"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			proc := s.T().TempDir()
			for _, p := range append(shell[:len(shell):len(shell)], tt.extra...) {
				dir := filepath.Join(proc, fmt.Sprint(p.pid))
				require.NoError(s.T(), os.Mkdir(dir, 0o755))
				if p.state == "" {
					p.state = "S"
				}
				stat := fmt.Sprintf("%d (%s) %s %d %d %d 0 -1\n", p.pid, p.comm, p.state, p.parent, p.pid, p.session)
				require.NoError(s.T(), os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600))
				require.NoError(s.T(), os.Symlink("/work/my dir", filepath.Join(dir, "cwd")))
			}
			pidFile := filepath.Join(proc, "shell.pid")
			if tt.pid != "" {
				require.NoError(s.T(), os.WriteFile(pidFile, []byte(tt.pid+"\n"), 0o600))
			}
			script := fmt.Sprintf(strings.ReplaceAll(idleProbeScript, "/proc", proc), pidFile)
			out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput()
			require.NoError(s.T(), err)
			want := ""
			if tt.idle {
				want = idleProbeStart + "/work/my dir" + idleProbeEnd
			}
			require.Equal(s.T(), want, string(out))
		})
	}
}

// idleExecClient runs a shell on a pipe, and answers scripts from run.
type idleExecClient struct {
	mu      sync.Mutex
	scripts []string
	env     []string
	shell   *io.PipeWriter // the shell's output
	// run answers a script: its output, or an error at a step.
	run func(script string) scriptResult
}

type scriptResult struct {
	out                           string
	createErr, attachErr, readErr error
	hangs                         bool
}

func (c *idleExecClient) ExecCreate(ctx context.Context, containerID string, cmd []string, tty bool) (string, error) {
	return c.ExecCreateWithEnv(ctx, containerID, cmd, nil, tty)
}

func (c *idleExecClient) ExecCreateWithEnv(_ context.Context, _ string, cmd, env []string, tty bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tty {
		c.env = env
		return "shell", nil
	}
	c.scripts = append(c.scripts, cmd[2])
	return cmd[2], c.run(cmd[2]).createErr
}

func (c *idleExecClient) ExecAttach(_ context.Context, execID string) (io.ReadWriteCloser, error) {
	if execID == "shell" {
		pr, pw := io.Pipe()
		c.shell = pw
		return &mockConn{r: pr, w: io.Discard, closeFn: pw.Close}, nil
	}
	res := c.run(execID)
	if res.attachErr != nil {
		return nil, res.attachErr
	}
	pr, pw := io.Pipe()
	if !res.hangs {
		go func() {
			_, _ = pw.Write([]byte(res.out))
			_ = pw.CloseWithError(res.readErr)
		}()
	}
	return &mockConn{r: pr, w: io.Discard, closeFn: func() error { return pw.CloseWithError(errors.New("closed")) }}, nil
}

func (c *idleExecClient) ExecResize(context.Context, string, uint, uint) error { return nil }

func (c *idleExecClient) ExecInspectPid(context.Context, string) (int, error) { return 0, nil }

func (c *idleExecClient) DefaultShellCmd(pidFile string) []string { return []string{pidFile} }

func (c *idleExecClient) PidFileCmd(pidFile string, _ []string) []string { return []string{pidFile} }

func isProbe(script string) bool { return strings.Contains(script, idleProbeStart) }

// idleAnswer answers the probe with an idle shell in /work/sub.
func idleAnswer(script string) scriptResult {
	if isProbe(script) {
		return scriptResult{out: "\x01\x00header" + idleProbeStart + "/work/sub" + idleProbeEnd}
	}
	return scriptResult{}
}

func (s *IdleSuite) TestCloseIdle() {
	boom := errors.New("boom")
	probe := func(res scriptResult) func(string) scriptResult {
		return func(script string) scriptResult {
			if isProbe(script) {
				return res
			}
			return scriptResult{}
		}
	}
	kill := func(res scriptResult) func(string) scriptResult {
		return func(script string) scriptResult {
			if isProbe(script) {
				return idleAnswer(script)
			}
			return res
		}
	}
	tests := []struct {
		name    string
		run     func(mgr *Manager, script string) scriptResult
		before  func(mgr *Manager)
		after   time.Duration
		closed  bool
		wantErr string
	}{
		{name: "idle", after: time.Hour, closed: true},
		{name: "not idle for long enough", after: time.Minute},
		{name: "attached", after: time.Hour, before: func(mgr *Manager) { _, _, _, _ = mgr.AttachSession("sess") }},
		{name: "busy", after: time.Hour, run: func(_ *Manager, script string) scriptResult { return probe(scriptResult{})(script) }},
		{name: "input during the probe", after: time.Hour, run: func(mgr *Manager, script string) scriptResult {
			time.Sleep(time.Second)
			_ = mgr.SendInput("sess", []byte("x"))
			return idleAnswer(script)
		}},
		{name: "probe isn't created", after: time.Hour, wantErr: "idle probe: creating exec: boom",
			run: func(_ *Manager, script string) scriptResult { return probe(scriptResult{createErr: boom})(script) }},
		{name: "probe isn't attached", after: time.Hour, wantErr: "idle probe: attaching exec: boom",
			run: func(_ *Manager, script string) scriptResult { return probe(scriptResult{attachErr: boom})(script) }},
		{name: "probe isn't read", after: time.Hour, wantErr: "idle probe: reading exec: boom",
			run: func(_ *Manager, script string) scriptResult { return probe(scriptResult{readErr: boom})(script) }},
		{name: "probe hangs", after: time.Hour, wantErr: "idle probe: reading exec: closed",
			run: func(_ *Manager, script string) scriptResult { return probe(scriptResult{hangs: true})(script) }},
		{name: "kill fails", after: time.Hour, closed: true,
			run: func(_ *Manager, script string) scriptResult { return kill(scriptResult{createErr: boom})(script) }},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			synctest.Test(s.T(), func(t *testing.T) {
				client := &idleExecClient{}
				mgr := NewManager(client, testLogger)
				client.run = idleAnswer
				if tt.run != nil {
					client.run = func(script string) scriptResult { return tt.run(mgr, script) }
				}
				ctx := context.Background()
				_, err := mgr.CreateSessionAs(ctx, "sess", "ctr", []string{"/bin/bash"}, nil)
				require.NoError(t, err)
				_, _ = client.shell.Write([]byte("$ "))
				if tt.before != nil {
					tt.before(mgr)
				}
				time.Sleep(tt.after)

				left, closed, err := mgr.CloseIdle(ctx, "sess", 30*time.Minute)
				if tt.wantErr != "" {
					require.EqualError(t, err, tt.wantErr)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tt.closed, closed)
				if !tt.closed {
					require.Empty(t, left)
					require.Equal(t, []string{"sess"}, mgr.ListSessions())
					_, _ = mgr.StopSession("sess")
					return
				}
				require.Equal(t, IdleSession{History: []byte("$ "), Dir: "/work/sub"}, left)
				require.Empty(t, mgr.ListSessions())
				require.Equal(t, fmt.Sprintf(killSessionScript, "/tmp/.loop-exec-sess.pid"), client.scripts[len(client.scripts)-1])
			})
		})
	}
}

func (s *IdleSuite) TestCloseIdleClosesTheExecAndLogsAFailure() {
	synctest.Test(s.T(), func(t *testing.T) {
		client := &idleExecClient{run: idleAnswer}
		mgr := NewManager(client, testLogger)
		sess, err := mgr.CreateSessionAs(context.Background(), "sess", "ctr", nil, nil)
		require.NoError(t, err)
		conn := sess.conn.(*mockConn)
		closeShell := conn.closeFn
		conn.closeFn = func() error { _ = closeShell(); return errors.New("close failed") }
		time.Sleep(time.Hour)
		_, closed, err := mgr.CloseIdle(context.Background(), "sess", time.Minute)
		require.NoError(t, err)
		require.True(t, closed)
		<-sess.Done()
	})
}

func (s *IdleSuite) TestCloseIdleUnknownSession() {
	_, closed, err := NewManager(&idleExecClient{}, testLogger).CloseIdle(context.Background(), "nope", 0)
	require.ErrorIs(s.T(), err, ErrSessionNotFound)
	require.False(s.T(), closed)
}

func (s *IdleSuite) TestIdleSince() {
	synctest.Test(s.T(), func(t *testing.T) {
		client := &idleExecClient{}
		mgr := NewManager(client, testLogger)
		_, ok := mgr.IdleSince("sess")
		require.False(t, ok, "no such session")

		_, err := mgr.CreateSessionAs(context.Background(), "sess", "ctr", nil, nil)
		require.NoError(t, err)
		// Output, input and detaching all count.
		for _, act := range []func(){
			func() { _, _ = client.shell.Write([]byte("out")); synctest.Wait() },
			func() { require.NoError(t, mgr.SendInput("sess", []byte("in"))) },
		} {
			time.Sleep(time.Minute)
			act()
			since, ok := mgr.IdleSince("sess")
			require.True(t, ok)
			require.Equal(t, time.Now(), since)
		}

		out, _, _, err := mgr.AttachSession("sess")
		require.NoError(t, err)
		_, ok = mgr.IdleSince("sess")
		require.False(t, ok, "attached")

		time.Sleep(time.Minute)
		sess, err := mgr.GetSession("sess")
		require.NoError(t, err)
		require.NoError(t, sess.Detach(out))
		since, ok := mgr.IdleSince("sess")
		require.True(t, ok)
		require.Equal(t, time.Now(), since)

		_ = client.shell.Close()
		<-sess.Done()
		_, ok = mgr.IdleSince("sess")
		require.False(t, ok, "ended")
	})
}

func (s *IdleSuite) TestRestoreSession() {
	tests := []struct {
		name    string
		dir     string
		typed   bool
		wantEnv []string
		want    string // what it leaves in turn
	}{
		{name: "used", dir: "/work/sub", typed: true, wantEnv: []string{"A=1", "LOOP_SHELL_CWD=/work/sub"}, want: "old" + restoredBreak + "$ "},
		{name: "only looked at", dir: "/work/sub", wantEnv: []string{"A=1", "LOOP_SHELL_CWD=/work/sub"}, want: "old"},
		{name: "no folder", wantEnv: []string{"A=1"}, want: "old"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			synctest.Test(s.T(), func(t *testing.T) {
				client := &idleExecClient{run: idleAnswer}
				adapter := NewManagerAdapter(NewManager(client, testLogger))
				ctx := context.Background()
				restore := func() (<-chan []byte, []byte, error) {
					out, history, _, err := adapter.RestoreSession(ctx, "sess", "ctr", []string{"/bin/bash"}, []string{"A=1"}, IdleSession{History: []byte("old"), Dir: tt.dir})
					return out, history, err
				}
				out, history, err := restore()
				require.NoError(t, err)
				require.Equal(t, "old"+restoredBreak, string(history))
				require.Equal(t, tt.wantEnv, client.env)
				_, _, err = restore()
				require.ErrorIs(t, err, ErrSessionExists)

				_, _ = client.shell.Write([]byte("$ "))
				require.Equal(t, "$ ", string(<-out))
				if tt.typed {
					require.NoError(t, adapter.SendInput("sess", []byte("x")))
				}
				require.NoError(t, adapter.DetachSession("sess", out))
				time.Sleep(time.Hour)
				since, ok := adapter.IdleSince("sess")
				require.True(t, ok)
				require.Equal(t, time.Hour, time.Since(since))
				left, closed, err := adapter.CloseIdle(ctx, "sess", time.Minute)
				require.NoError(t, err)
				require.True(t, closed)
				require.Equal(t, tt.want, string(left.History))
			})
		})
	}
}
