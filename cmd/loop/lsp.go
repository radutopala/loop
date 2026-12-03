package main

import (
	"context"

	"github.com/radutopala/loop/internal/lsp"
	"github.com/radutopala/loop/internal/terminal"
)

// stdioExecer runs a command in a container over its stdio, as the docker
// exec client does.
type stdioExecer interface {
	ExecStdio(ctx context.Context, containerID string, cmd, env []string, workDir string) (*terminal.StdioExec, error)
}

// lspStart starts the editor's language servers through e.
func lspStart(e stdioExecer) lsp.StartFunc {
	return func(ctx context.Context, containerID string, cmd, env []string, workDir string) (lsp.Process, error) {
		p, err := e.ExecStdio(ctx, containerID, cmd, env, workDir)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
}
