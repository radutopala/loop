//go:build darwin || linux

package terminal

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/radutopala/loop/internal/shellhistory"
)

// hostExec holds state for a single host exec process.
type hostExec struct {
	cmd *exec.Cmd
	pty *os.File
}

// hostPlatform holds Unix-specific fields for HostExecClient.
type hostPlatform struct {
	ptyStart              func(cmd *exec.Cmd) (*os.File, error)
	ptySetsize            func(f *os.File, sz *pty.Winsize) error
	processCleanupTimeout time.Duration
	// mkdirAll and writeFile write the zsh startup shim a shell with a
	// history of its own reads.
	mkdirAll  func(path string, perm os.FileMode) error
	writeFile func(name string, data []byte, perm os.FileMode) error
}

// platformDefaults sets the Unix-specific defaults on HostExecClient.
func platformDefaults(c *HostExecClient) {
	c.defaultShell = func() string {
		if s := os.Getenv("SHELL"); s != "" {
			return s
		}
		if _, err := c.lookPath("/bin/zsh"); err == nil {
			return "/bin/zsh"
		}
		return "/bin/sh"
	}
	c.defaultShellArgs = func() []string {
		return []string{"-l"}
	}
	c.ptyStart = pty.Start
	c.ptySetsize = pty.Setsize
	c.processCleanupTimeout = 3 * time.Second
	c.mkdirAll = os.MkdirAll
	c.writeFile = os.WriteFile
}

// ExecCreate creates a new exec process. The dirPath parameter
// is used as the working directory. The process is not started until
// ExecAttach is called.
func (c *HostExecClient) ExecCreate(ctx context.Context, dirPath string, cmd []string, tty bool) (string, error) {
	return c.ExecCreateWithEnv(ctx, dirPath, cmd, nil, tty)
}

// ExecCreateWithEnv is ExecCreate with env set over the inherited
// environment. shellhistory.EnvChannel in env makes the shell share that
// channel's history (see withHistory).
func (c *HostExecClient) ExecCreateWithEnv(_ context.Context, dirPath string, cmd, extra []string, _ bool) (string, error) {
	if len(cmd) == 0 {
		shell := c.defaultShell()
		cmd = append([]string{shell}, c.defaultShellArgs()...)
	}

	// Validate the command resolves to an actual executable on PATH.
	resolvedPath, err := c.lookPath(cmd[0])
	if err != nil {
		return "", fmt.Errorf("command not found: %s", cmd[0])
	}

	command := exec.Command(resolvedPath, cmd[1:]...) // #nosec G204 — host terminal; user runs commands on their own machine
	command.Dir = dirPath
	env := os.Environ()
	if !hasEnvKey(env, "TERM") {
		env = append(env, "TERM=xterm-256color")
	}
	if !hasEnvKey(env, "CLAUDE_CODE_NO_FLICKER") {
		// Default Claude to the no-flicker (alternate-screen) renderer so a
		// `claude` launched in a Host Shell keeps its TUI pinned. Skipped if the
		// user already set it in their own environment.
		env = append(env, "CLAUDE_CODE_NO_FLICKER=1")
	}
	env, err = c.withHistory(cmd[0], env, extra)
	if err != nil {
		return "", err
	}
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	id := generateID(c.randRead)
	c.mu.Lock()
	c.execs[id] = &hostExec{cmd: command}
	c.mu.Unlock()

	return id, nil
}

// ExecAttach starts the exec process with a PTY and returns
// a ReadWriteCloser wrapping the PTY file descriptor. Close sends
// SIGHUP to the process group, waits briefly, then SIGKILL.
func (c *HostExecClient) ExecAttach(_ context.Context, execID string) (io.ReadWriteCloser, error) {
	c.mu.Lock()
	he, ok := c.execs[execID]
	c.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("exec %s not found", execID)
	}

	ptmx, err := c.ptyStart(he.cmd)
	if err != nil {
		return nil, fmt.Errorf("starting pty: %w", err)
	}

	c.mu.Lock()
	he.pty = ptmx
	c.mu.Unlock()

	return &hostPTYConn{
		pty:            ptmx,
		cmd:            he.cmd,
		cleanupTimeout: c.processCleanupTimeout,
	}, nil
}

// ExecInspectPid returns the PID of the exec process.
// On the host, the PID is read directly from the os/exec Cmd.
func (c *HostExecClient) ExecInspectPid(_ context.Context, execID string) (int, error) {
	c.mu.Lock()
	he, ok := c.execs[execID]
	c.mu.Unlock()
	if !ok {
		return 0, fmt.Errorf("exec %s not found", execID)
	}
	if he.cmd.Process == nil {
		return 0, fmt.Errorf("exec %s not started", execID)
	}
	return he.cmd.Process.Pid, nil
}

// ExecResize changes the PTY dimensions of the exec process.
func (c *HostExecClient) ExecResize(_ context.Context, execID string, height, width uint) error {
	c.mu.Lock()
	he, ok := c.execs[execID]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("exec %s not found", execID)
	}
	if he.pty == nil {
		return fmt.Errorf("exec %s not attached", execID)
	}
	return c.ptySetsize(he.pty, &pty.Winsize{
		Rows: uint16(height),
		Cols: uint16(width),
	})
}

// hostPTYConn wraps a PTY file descriptor and its associated command
// as an io.ReadWriteCloser. Close cleans up the process group.
type hostPTYConn struct {
	pty            *os.File
	cmd            *exec.Cmd
	closeOnce      sync.Once
	cleanupTimeout time.Duration
}

func (h *hostPTYConn) Read(p []byte) (int, error) {
	return h.pty.Read(p)
}

func (h *hostPTYConn) Write(p []byte) (int, error) {
	return h.pty.Write(p)
}

func (h *hostPTYConn) Close() error {
	var closeErr error
	h.closeOnce.Do(func() {
		// Send SIGHUP to the process group.
		if h.cmd.Process != nil {
			_ = syscall.Kill(-h.cmd.Process.Pid, syscall.SIGHUP)

			// Wait with timeout, then force kill.
			done := make(chan struct{})
			go func() {
				_ = h.cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(h.cleanupTimeout):
				_ = syscall.Kill(-h.cmd.Process.Pid, syscall.SIGKILL)
				<-done
			}
		}
		closeErr = h.pty.Close()
	})
	return closeErr
}

// withHistory returns env with extra over it. When extra names a shell
// history channel, shell also runs the shell history init; for a zsh, the
// startup shim in extra's EnvHistoryShim dir is written first.
func (c *HostExecClient) withHistory(shell string, env, extra []string) ([]string, error) {
	shim := envValue(extra, EnvHistoryShim)
	var rest []string
	for _, kv := range extra {
		if !strings.HasPrefix(kv, EnvHistoryShim+"=") {
			rest = append(rest, kv)
		}
	}
	env = mergeEnv(env, rest)
	if envValue(rest, shellhistory.EnvChannel) == "" {
		return env, nil
	}
	hist, files := shellHistoryEnv(shell, shim, env)
	if files != nil {
		if err := c.mkdirAll(shim, 0o700); err != nil {
			return nil, fmt.Errorf("creating zsh startup dir: %w", err)
		}
		for name, body := range files {
			if err := c.writeFile(filepath.Join(shim, name), []byte(body), 0o600); err != nil {
				return nil, fmt.Errorf("writing zsh startup file: %w", err)
			}
		}
	}
	return mergeEnv(env, hist), nil
}
