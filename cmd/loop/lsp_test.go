package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/terminal"
)

// fakeStdioExecer records the exec and returns exec or err.
type fakeStdioExecer struct {
	exec *terminal.StdioExec
	err  error
	got  []any
}

func (f *fakeStdioExecer) ExecStdio(_ context.Context, containerID string, cmd, env []string, workDir string) (*terminal.StdioExec, error) {
	f.got = []any{containerID, cmd, env, workDir}
	return f.exec, f.err
}

type LSPStartSuite struct {
	suite.Suite
}

func TestLSPStartSuite(t *testing.T) {
	suite.Run(t, new(LSPStartSuite))
}

func (s *LSPStartSuite) TestStart() {
	tests := []struct {
		name string
		f    *fakeStdioExecer
	}{
		{name: "started", f: &fakeStdioExecer{exec: &terminal.StdioExec{}}},
		{name: "fails", f: &fakeStdioExecer{err: errors.New("no such container")}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			p, err := lspStart(tt.f)(context.Background(), "c1", []string{"gopls"}, []string{"GOTOOLCHAIN=local"}, "/p")
			require.Equal(s.T(), []any{"c1", []string{"gopls"}, []string{"GOTOOLCHAIN=local"}, "/p"}, tt.f.got)
			if tt.f.err != nil {
				require.ErrorIs(s.T(), err, tt.f.err)
				require.Nil(s.T(), p, "no typed nil behind the interface")
				return
			}
			require.NoError(s.T(), err)
			require.Same(s.T(), tt.f.exec, p)
		})
	}
}
