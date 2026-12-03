package terminal

import (
	"context"
	"fmt"
	"io"

	"github.com/docker/docker/api/types"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/radutopala/loop/internal/randutil"
)

// StdioExec is a process started in a container without a TTY: it is
// written to as its stdin, and its stdout and stderr come apart.
type StdioExec struct {
	stdout io.Reader
	stderr io.Reader
	resp   types.HijackedResponse
	kill   func(context.Context) error
}

// Stdout is the process's standard output. It ends when the process does
// or its connection closes.
func (e *StdioExec) Stdout() io.Reader { return e.stdout }

// Stderr is the process's standard error.
func (e *StdioExec) Stderr() io.Reader { return e.stderr }

// Close closes the process's connection, for a process that has ended.
func (e *StdioExec) Close() error {
	e.resp.Close()
	return nil
}

// Write writes p to the process's stdin.
func (e *StdioExec) Write(p []byte) (int, error) {
	return e.resp.Conn.Write(p)
}

// CloseStdin closes the process's stdin, which a stdio server reads as the
// end of its input.
func (e *StdioExec) CloseStdin() error {
	return e.resp.CloseWrite()
}

// Kill kills the process with every process in its session, then closes
// its connection.
func (e *StdioExec) Kill(ctx context.Context) error {
	err := e.kill(ctx)
	e.resp.Close()
	return err
}

// ExecStdio starts cmd in containerID's workDir, without a TTY, for a
// program that talks over stdio. It goes through the gate the way an
// interactive exec does (see interactiveExecScript): unlike the short
// helper execs, it runs a long-lived program from the image on the
// project's files. The process writes its PID to a file first, so Kill can
// end its whole session.
func (c *DockerExecClient) ExecStdio(ctx context.Context, containerID string, cmd, env []string, workDir string) (*StdioExec, error) {
	pidFile := fmt.Sprintf("%s/.loop-stdio-%s.pid", pidFileDir, randutil.HexID(8))
	created, err := c.api.ContainerExecCreate(ctx, containerID, containertypes.ExecOptions{
		User:         rootExecUser,
		Cmd:          wrapInteractiveExec(c.execUser(), c.PidFileCmd(pidFile, cmd)),
		Env:          env,
		WorkingDir:   workDir,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return nil, fmt.Errorf("creating exec: %w", err)
	}
	resp, err := c.api.ContainerExecAttach(ctx, created.ID, containertypes.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("attaching exec: %w", err)
	}
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(outW, errW, resp.Reader)
		outW.CloseWithError(err)
		errW.CloseWithError(err)
	}()
	return &StdioExec{
		stdout: outR,
		stderr: errR,
		resp:   resp,
		kill: func(ctx context.Context) error {
			return c.killPidFile(ctx, containerID, pidFile)
		},
	}, nil
}

// killPidFile kills the session of the process whose PID is in pidFile,
// in a short exec of its own, and waits for that exec to end.
func (c *DockerExecClient) killPidFile(ctx context.Context, containerID, pidFile string) error {
	id, err := c.ExecCreate(ctx, containerID, []string{"/bin/sh", "-c", fmt.Sprintf(killSessionScript, pidFile)}, false)
	if err != nil {
		return fmt.Errorf("creating kill exec: %w", err)
	}
	resp, err := c.api.ContainerExecAttach(ctx, id, containertypes.ExecAttachOptions{})
	if err != nil {
		return fmt.Errorf("attaching kill exec: %w", err)
	}
	defer resp.Close()
	_, _ = io.Copy(io.Discard, resp.Reader)
	return nil
}
