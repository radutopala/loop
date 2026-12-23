package container

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/testutil"
)

const testBaseDockerfile = "FROM golang\n"

type BaseImageSuite struct {
	suite.Suite
	client *MockDockerClient
	sys    *testutil.MockSystem
	base   *BaseImage
	hash   string
	ref    string
}

func TestBaseImageSuite(t *testing.T) {
	suite.Run(t, new(BaseImageSuite))
}

func (s *BaseImageSuite) SetupTest() {
	s.client = new(MockDockerClient)
	s.sys = new(testutil.MockSystem)
	s.base = NewBaseImage(s.client, s.sys, "/c", "registry.example.com/base", slog.New(slog.NewTextHandler(io.Discard, nil)))
	sum := sha256.Sum256([]byte(testBaseDockerfile))
	s.hash = hex.EncodeToString(sum[:])[:12]
	s.ref = "registry.example.com/base:df-" + s.hash
}

func (s *BaseImageSuite) files() {
	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return([]byte("FROM loop-agent-base\n"), nil)
	s.sys.On("ReadFile", filepath.Join("/c", "base.Dockerfile")).Return([]byte(testBaseDockerfile), nil)
}

func (s *BaseImageSuite) TestPulled() {
	for _, removeErr := range []error{nil, errors.New("in use")} {
		s.SetupTest()
		s.files()
		s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(nil)
		s.client.On("ImageTag", mock.Anything, s.ref, BaseImageName).Return(nil)
		s.client.On("RemoveImage", mock.Anything, s.ref).Return(removeErr)

		require.NoError(s.T(), s.base.Ensure(context.Background()))
		s.client.AssertExpectations(s.T())
	}
}

func (s *BaseImageSuite) TestPullFails() {
	buildErr := errors.New("no space")
	tests := []struct {
		name      string
		tagErr    error
		labels    map[string]string
		labelsErr error
		builds    bool
		buildErr  error
	}{
		{name: "no local image", builds: true},
		{name: "inspect fails", labelsErr: errors.New("docker"), builds: true},
		{name: "another version's local image", labels: map[string]string{baseHashLabel: "old"}, builds: true},
		{name: "matching local image", labels: map[string]string{baseHashLabel: "match"}},
		{name: "tagging fails", tagErr: errors.New("tag"), builds: true},
		{name: "build fails", builds: true, buildErr: buildErr},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.files()
			if tt.tagErr != nil {
				s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(nil)
				s.client.On("ImageTag", mock.Anything, s.ref, BaseImageName).Return(tt.tagErr)
			} else {
				s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(errors.New("403 Forbidden"))
			}
			if tt.labels[baseHashLabel] == "match" {
				tt.labels[baseHashLabel] = s.hash
			}
			s.client.On("ImageInspectLabels", mock.Anything, BaseImageName).Return(tt.labels, tt.labelsErr)
			if tt.builds {
				s.client.On("ImageBuildFileLabels", mock.Anything, "/c", "base.Dockerfile", BaseImageName, map[string]string{baseHashLabel: s.hash}).Return(tt.buildErr)
			}

			require.ErrorIs(s.T(), s.base.Ensure(context.Background()), tt.buildErr)
			s.client.AssertExpectations(s.T())
		})
	}
}

// A daemon that's stopping doesn't start a build.
func (s *BaseImageSuite) TestCanceled() {
	s.files()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(context.Canceled)

	require.ErrorIs(s.T(), s.base.Ensure(ctx), context.Canceled)
	s.client.AssertExpectations(s.T())
}

func (s *BaseImageSuite) TestAgentNotFromBase() {
	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return([]byte("FROM debian\n"), nil)

	require.NoError(s.T(), s.base.Ensure(context.Background()))
	s.client.AssertExpectations(s.T())
}

func (s *BaseImageSuite) TestReadErrors() {
	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return(nil, os.ErrNotExist).Once()
	require.ErrorContains(s.T(), s.base.Ensure(context.Background()), "reading the agent Dockerfile")

	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return([]byte("FROM loop-agent-base:latest\n"), nil)
	s.sys.On("ReadFile", filepath.Join("/c", "base.Dockerfile")).Return(nil, os.ErrNotExist)
	require.ErrorContains(s.T(), s.base.Ensure(context.Background()), "reading the base Dockerfile")
}
