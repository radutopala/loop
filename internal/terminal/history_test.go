package terminal

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/shellhistory"
)

type HistorySuite struct {
	suite.Suite
}

func TestHistorySuite(t *testing.T) {
	suite.Run(t, new(HistorySuite))
}

func (s *HistorySuite) TestShellHistoryEnv() {
	const shim = "/loop/zsh"
	tests := []struct {
		name      string
		shell     string
		shim      string
		inherited []string
		wantEnv   []string
		wantFiles bool
	}{
		{
			name:    "bash boots the init at its first prompt",
			shell:   "/bin/bash",
			wantEnv: []string{"PROMPT_COMMAND=" + shellhistory.BashBoot},
		},
		{
			name:      "bash keeps an inherited prompt command after the boot",
			shell:     "/usr/local/bin/bash",
			inherited: []string{"PROMPT_COMMAND=echo hi"},
			wantEnv:   []string{"PROMPT_COMMAND=" + shellhistory.BashBoot + "; echo hi"},
		},
		{
			name:      "zsh reads its startup files through the shim",
			shell:     "/bin/zsh",
			shim:      shim,
			wantEnv:   []string{"ZDOTDIR=" + shim},
			wantFiles: true,
		},
		{
			name:      "zsh keeps an inherited ZDOTDIR as the user's",
			shell:     "zsh",
			shim:      shim,
			inherited: []string{"ZDOTDIR=/home/u/.config/zsh"},
			wantEnv:   []string{"ZDOTDIR=" + shim, envUserZDotDir + "=/home/u/.config/zsh"},
			wantFiles: true,
		},
		{
			name:  "zsh without a shim dir is left alone",
			shell: "/bin/zsh",
		},
		{
			name:  "another shell is left alone",
			shell: "/bin/sh",
			shim:  shim,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			env, files := shellHistoryEnv(tt.shell, tt.shim, tt.inherited)
			require.Equal(s.T(), tt.wantEnv, env)
			if tt.wantFiles {
				require.Equal(s.T(), zshShimFiles, files)
			} else {
				require.Nil(s.T(), files)
			}
		})
	}
}

func (s *HistorySuite) TestZshShimFiles() {
	require.ElementsMatch(s.T(), []string{".zshenv", ".zprofile", ".zshrc"}, keys(zshShimFiles))
	for name, body := range zshShimFiles {
		require.Contains(s.T(), body, `. "${LOOP_USER_ZDOTDIR:-$HOME}/`+name+`"`, name)
	}
	require.Contains(s.T(), zshShimFiles[".zshenv"], "LOOP_USER_ZDOTDIR=$ZDOTDIR; ZDOTDIR=$_loop_zdotdir")
	require.Contains(s.T(), zshShimFiles[".zshrc"], shellhistory.ZshInit+"\n")
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (s *HistorySuite) TestEnvValue() {
	env := []string{"A=1", "AB=2", "C="}
	tests := []struct {
		key  string
		want string
	}{
		{"A", "1"},
		{"AB", "2"},
		{"C", ""},
		{"D", ""},
	}
	for _, tt := range tests {
		require.Equal(s.T(), tt.want, envValue(env, tt.key), tt.key)
	}
}

func (s *HistorySuite) TestMergeEnv() {
	tests := []struct {
		name  string
		base  []string
		extra []string
		want  []string
	}{
		{"nothing to merge", []string{"A=1"}, nil, []string{"A=1"}},
		{"replaces in place", []string{"A=1", "B=2"}, []string{"A=3"}, []string{"A=3", "B=2"}},
		{"adds after", []string{"A=1"}, []string{"AB=2"}, []string{"A=1", "AB=2"}},
		{"onto nothing", nil, []string{"A=1"}, []string{"A=1"}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			base := append([]string(nil), tt.base...)
			require.Equal(s.T(), tt.want, mergeEnv(tt.base, tt.extra))
			require.Equal(s.T(), base, tt.base, "base is left as it was")
		})
	}
}
