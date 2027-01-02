//go:build darwin || linux

package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/stretchr/testify/require"
)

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
