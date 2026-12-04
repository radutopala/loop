package container

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ContainerPathSuite struct {
	suite.Suite
}

func TestContainerPathSuite(t *testing.T) {
	suite.Run(t, new(ContainerPathSuite))
}

func (s *ContainerPathSuite) TestContainerPath() {
	home := "/home/u/.local/bin:/home/u/bin:/home/u/go/bin"
	tests := []struct {
		name     string
		imageEnv []string
		want     string
	}{
		{"no image env", nil, home + ":" + systemPath},
		{"image sets no PATH", []string{"GOTOOLCHAIN=auto"}, home + ":" + systemPath},
		{"empty image PATH", []string{"PATH="}, home + ":" + systemPath},
		{
			"image PATH follows the user's directories",
			[]string{"RUSTUP_HOME=/usr/local/rustup", "PATH=/usr/local/cargo/bin:/usr/local/bin:/usr/bin"},
			home + ":/usr/local/cargo/bin:/usr/local/bin:/usr/bin",
		},
		{
			"the Go image's bin directory goes last",
			[]string{"PATH=/go/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/go/bin"},
			home + ":/usr/local/go/bin:/usr/local/bin:/usr/bin:/go/bin",
		},
		{
			"repeated and empty entries dropped",
			[]string{"PATH=/home/u/bin::/usr/bin:/usr/bin"},
			home + ":/usr/bin",
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, containerPath("/home/u", tc.imageEnv))
		})
	}
}
