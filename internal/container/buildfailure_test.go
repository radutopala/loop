package container

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/agent"
)

type BuildFailureSuite struct {
	suite.Suite
}

func TestBuildFailureSuite(t *testing.T) {
	suite.Run(t, new(BuildFailureSuite))
}

// failedStep is a build's output whose step printed lines and failed.
func failedStep(lines ...string) string {
	var b strings.Builder
	b.WriteString("#5 [2/2] RUN apt-get update\n")
	for _, l := range lines {
		b.WriteString("#5 1.234 " + l + "\n")
	}
	b.WriteString("#5 ERROR: process did not complete\n------\n > [2/2] RUN apt-get update:\n")
	for _, l := range lines {
		b.WriteString("1.234 " + l + "\n")
	}
	b.WriteString("------\nDockerfile:2\n--------------------\n   2 | >>> RUN apt-get update\n--------------------\nERROR: failed to solve: exit code: 100\n")
	return b.String()
}

func (s *BuildFailureSuite) TestReason() {
	exit := errors.New("exit status 1")
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "not a docker build", err: errUntrustedBuild, want: errUntrustedBuild.Error()},
		{
			name: "the step's error lines, once each",
			err: newImageBuildError([]byte(failedStep("Ign:1 http://deb.example.org stable", "Err:1 http://deb.example.org stable",
				"", "  405  Method Not Allowed", "E: The repository is not signed.", "E: The repository is not signed.")), exit),
			want: "Err:1 http://deb.example.org stable\nE: The repository is not signed.",
		},
		{name: "every line of a step with no error line", err: newImageBuildError([]byte(failedStep("one", "two")), exit), want: "one\ntwo"},
		{
			name: "the last lines only",
			err:  newImageBuildError([]byte(failedStep("E: 1", "E: 2", "E: 3", "E: 4", "E: 5", "E: 6")), exit),
			want: "E: 2\nE: 3\nE: 4\nE: 5\nE: 6",
		},
		{
			name: "a long line",
			err:  newImageBuildError([]byte(failedStep("E: "+strings.Repeat("é", 400))), exit),
			want: "E: " + strings.Repeat("é", 297) + "…",
		},
		{
			name: "no step ran", want: "failed to solve: nope: not found",
			err: newImageBuildError([]byte("#1 DONE\n------\n other\n------\nERROR: failed to solve: nope: not found\n"), exit),
		},
		{name: "output cut before the step's end", err: newImageBuildError([]byte("------\n > [1/1] RUN x:\nlast"), exit), want: "last"},
		{name: "no output", err: newImageBuildError(nil, exit), want: "exit status 1"},
		{name: "wrapped", err: fmt.Errorf("building: %w", newImageBuildError([]byte("ERROR: bad"), exit)), want: "bad"},
		{name: "disk full", err: newImageBuildError([]byte(failedStep("write: no space left on device")), exit), want: agent.DiskFullNotice},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, buildFailureReason(tc.err))
		})
	}
}

func (s *BuildFailureSuite) TestLog() {
	exit := errors.New("exit status 1")
	require.Equal(s.T(), "nope", buildLog(errors.New("nope")))
	require.Equal(s.T(), "out\nexit status 1", buildLog(newImageBuildError([]byte("out\n"), exit)))

	// A long log keeps its end, cut between characters.
	log := buildLog(newImageBuildError([]byte(strings.Repeat("é", maxBuildLogLen)), exit))
	require.True(s.T(), strings.HasPrefix(log, "…é"))
	require.True(s.T(), strings.HasSuffix(log, "é\nexit status 1"))
	require.LessOrEqual(s.T(), len(log), maxBuildLogLen+len("…"))
}

func (s *BuildFailureSuite) TestError() {
	exit := errors.New("exit status 1")
	err := newImageBuildError([]byte(" out \n"), exit)
	require.EqualError(s.T(), err, "building image: out: exit status 1")
	require.ErrorIs(s.T(), err, exit)
}
