package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/testutil"
)

// fakeImageVerifier accepts only its own digest.
type fakeImageVerifier string

func (v fakeImageVerifier) Verify(_ context.Context, digest string) error {
	if digest != string(v) {
		return errors.New("not signed")
	}
	return nil
}

func (s *MainSuite) TestVerifyImage() {
	sys := new(testutil.MockSystem)
	sys.On("UserHomeDir").Return("/home/user", nil)
	s.app.sys = sys
	var cacheDir string
	s.app.newImageVerifier = func(dir string) container.ImageVerifier {
		cacheDir = dir
		return fakeImageVerifier("sha256:good")
	}

	for digest, wantErr := range map[string]string{"sha256:good": "", "sha256:bad": "not signed"} {
		cmd := s.app.newVerifyImageCmd()
		cmd.SetArgs([]string{digest})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.Execute()
		if wantErr == "" {
			require.NoError(s.T(), err)
		} else {
			require.ErrorContains(s.T(), err, wantErr)
		}
		require.Equal(s.T(), filepath.Join("/home/user", ".loop", "sigstore"), cacheDir)
	}
}

func (s *MainSuite) TestVerifyImageNoHome() {
	sys := new(testutil.MockSystem)
	sys.On("UserHomeDir").Return("", errors.New("no home"))
	s.app.sys = sys

	cmd := s.app.newVerifyImageCmd()
	cmd.SetArgs([]string{"sha256:good"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	require.ErrorContains(s.T(), cmd.Execute(), "no home")
}
