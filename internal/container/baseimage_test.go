package container

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/testutil"
)

const (
	testBaseDockerfile = "FROM golang\n"
	testBaseDigest     = "sha256:1234"
)

type mockImageVerifier struct {
	mock.Mock
}

func (m *mockImageVerifier) Verify(ctx context.Context, digest string) error {
	return m.Called(ctx, digest).Error(0)
}

type BaseImageSuite struct {
	suite.Suite
	client   *MockDockerClient
	sys      *testutil.MockSystem
	verifier *mockImageVerifier
	base     *BaseImage
	hash     string
	tag      string // the published image, by tag
	ref      string // and by digest
}

func TestBaseImageSuite(t *testing.T) {
	suite.Run(t, new(BaseImageSuite))
}

func (s *BaseImageSuite) SetupTest() {
	s.client = new(MockDockerClient)
	s.sys = new(testutil.MockSystem)
	s.verifier = new(mockImageVerifier)
	s.base = NewBaseImage(s.client, s.sys, s.verifier, "/c", "registry.example.com/base", "v1.2.3", slog.New(slog.NewTextHandler(io.Discard, nil)))
	sum := sha256.Sum256([]byte(testBaseDockerfile))
	s.hash = hex.EncodeToString(sum[:])[:12]
	s.tag = "registry.example.com/base:df-" + s.hash + "-1.2.3"
	s.ref = "registry.example.com/base@" + testBaseDigest
}

func (s *BaseImageSuite) files() {
	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return([]byte("FROM loop-agent-base\n"), nil)
	s.sys.On("ReadFile", filepath.Join("/c", "base.Dockerfile")).Return([]byte(testBaseDockerfile), nil)
}

// labels are the ones the wanted base has.
func (s *BaseImageSuite) labels() map[string]string {
	return map[string]string{baseHashLabel: s.hash, baseVersionLabel: "1.2.3"}
}

func (s *BaseImageSuite) TestPulled() {
	for _, removeErr := range []error{nil, errors.New("in use")} {
		s.SetupTest()
		s.files()
		s.client.On("ImageDigest", mock.Anything, s.tag).Return(testBaseDigest, nil)
		s.verifier.On("Verify", mock.Anything, testBaseDigest).Return(nil)
		s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(nil)
		s.client.On("ImageInspectLabels", mock.Anything, s.ref).Return(s.labels(), nil)
		s.client.On("ImageTag", mock.Anything, s.ref, BaseImageName).Return(nil)
		s.client.On("RemoveImage", mock.Anything, s.ref).Return(removeErr)

		require.NoError(s.T(), s.base.Ensure(context.Background()))
		s.client.AssertExpectations(s.T())
		s.verifier.AssertExpectations(s.T())
	}
}

// An image that can't be pulled, or isn't the signed one for this Dockerfile
// and release, is never used: the base is built instead.
func (s *BaseImageSuite) TestPublishedNotUsed() {
	failed := errors.New("failed")
	tests := []struct {
		name      string
		digestErr error
		verifyErr error
		pullErr   error
		labels    map[string]string
		labelsErr error
		tagErr    error
	}{
		{name: "no digest", digestErr: failed},
		{name: "not signed", verifyErr: failed},
		{name: "pull fails", pullErr: failed},
		{name: "inspect fails", labelsErr: failed},
		{name: "signed for another Dockerfile", labels: map[string]string{baseHashLabel: "old", baseVersionLabel: "1.2.3"}},
		{name: "signed for another release", labels: map[string]string{baseVersionLabel: "1.2.2"}},
		{name: "tagging fails", tagErr: failed},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.files()
			labels := s.labels()
			maps.Copy(labels, tt.labels)
			s.client.On("ImageDigest", mock.Anything, s.tag).Return(testBaseDigest, tt.digestErr)
			if tt.digestErr == nil {
				s.verifier.On("Verify", mock.Anything, testBaseDigest).Return(tt.verifyErr)
			}
			if tt.digestErr == nil && tt.verifyErr == nil {
				s.client.On("ImagePull", mock.Anything, s.ref, basePullStall).Return(tt.pullErr)
				if tt.pullErr == nil {
					s.client.On("ImageInspectLabels", mock.Anything, s.ref).Return(labels, tt.labelsErr)
					s.client.On("RemoveImage", mock.Anything, s.ref).Return(nil)
				}
			}
			if tt.tagErr != nil {
				s.client.On("ImageTag", mock.Anything, s.ref, BaseImageName).Return(tt.tagErr)
			}
			s.client.On("ImageInspectLabels", mock.Anything, BaseImageName).Return(nil, nil)
			s.client.On("ImageBuildBase", mock.Anything, "/c", "1.2.3", s.labels()).Return(nil)

			require.NoError(s.T(), s.base.Ensure(context.Background()))
			s.client.AssertExpectations(s.T())
			s.verifier.AssertExpectations(s.T())
		})
	}
}

// Without the published image, a local one that matches is kept.
func (s *BaseImageSuite) TestLocal() {
	tests := []struct {
		name      string
		labels    map[string]string
		labelsErr error
		builds    bool
		buildErr  error
	}{
		{name: "none", builds: true},
		{name: "inspect fails", labelsErr: errors.New("docker"), builds: true},
		{name: "another Dockerfile's", labels: map[string]string{baseHashLabel: "old", baseVersionLabel: "1.2.3"}, builds: true},
		{name: "another release's", labels: map[string]string{baseHashLabel: "match", baseVersionLabel: "1.2.2"}, builds: true},
		{name: "matching", labels: map[string]string{baseHashLabel: "match", baseVersionLabel: "1.2.3"}},
		{name: "build fails", builds: true, buildErr: errors.New("no space")},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.files()
			if tt.labels[baseHashLabel] == "match" {
				tt.labels[baseHashLabel] = s.hash
			}
			s.client.On("ImageDigest", mock.Anything, s.tag).Return("", errors.New("403 Forbidden"))
			s.client.On("ImageInspectLabels", mock.Anything, BaseImageName).Return(tt.labels, tt.labelsErr)
			if tt.builds {
				s.client.On("ImageBuildBase", mock.Anything, "/c", "1.2.3", s.labels()).Return(tt.buildErr)
			}

			require.ErrorIs(s.T(), s.base.Ensure(context.Background()), tt.buildErr)
			s.client.AssertExpectations(s.T())
		})
	}
}

// A development build has no release of its own, so it gets the latest loop,
// and a local image that may hold an older one isn't kept.
func (s *BaseImageSuite) TestDevelopmentVersion() {
	s.base = NewBaseImage(s.client, s.sys, s.verifier, "/c", "registry.example.com/base", "dev", slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.files()
	s.client.On("ImageDigest", mock.Anything, "registry.example.com/base:df-"+s.hash).Return("", errors.New("403 Forbidden"))
	s.client.On("ImageBuildBase", mock.Anything, "/c", "", map[string]string{baseHashLabel: s.hash, baseVersionLabel: ""}).Return(nil)

	require.NoError(s.T(), s.base.Ensure(context.Background()))
	s.client.AssertExpectations(s.T())
}

// The browser's base has no version, and a local one isn't kept when the pull
// fails: its Chromium may be an old one.
func (s *BaseImageSuite) TestChrome() {
	for _, pullErr := range []error{nil, errors.New("403 Forbidden")} {
		s.SetupTest()
		s.base = NewChromeBaseImage(s.client, s.sys, s.verifier, "/c", "registry.example.com/chrome", slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.sys.On("ReadFile", filepath.Join("/c", "chrome.Dockerfile")).Return([]byte("FROM loop-chrome-base:latest\n"), nil)
		s.sys.On("ReadFile", filepath.Join("/c", "chrome-base.Dockerfile")).Return([]byte(testBaseDockerfile), nil)
		ref := "registry.example.com/chrome@" + testBaseDigest
		s.client.On("ImageDigest", mock.Anything, "registry.example.com/chrome:df-"+s.hash).Return(testBaseDigest, pullErr)
		if pullErr == nil {
			s.verifier.On("Verify", mock.Anything, testBaseDigest).Return(nil)
			s.client.On("ImagePull", mock.Anything, ref, basePullStall).Return(nil)
			s.client.On("ImageInspectLabels", mock.Anything, ref).Return(map[string]string{baseHashLabel: s.hash}, nil)
			s.client.On("ImageTag", mock.Anything, ref, ChromeBaseImageName).Return(nil)
			s.client.On("RemoveImage", mock.Anything, ref).Return(nil)
		} else {
			s.client.On("ImageBuildFileFresh", mock.Anything, "/c", "chrome-base.Dockerfile", ChromeBaseImageName, map[string]string{baseHashLabel: s.hash}).Return(nil)
		}

		require.NoError(s.T(), s.base.Ensure(context.Background()))
		s.client.AssertExpectations(s.T())
	}
}

// A daemon that's stopping doesn't start a build.
func (s *BaseImageSuite) TestCanceled() {
	s.files()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.client.On("ImageDigest", mock.Anything, s.tag).Return("", context.Canceled)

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
	require.ErrorContains(s.T(), s.base.Ensure(context.Background()), "reading Dockerfile")

	s.sys.On("ReadFile", filepath.Join("/c", "Dockerfile")).Return([]byte("FROM loop-agent-base:latest\n"), nil)
	s.sys.On("ReadFile", filepath.Join("/c", "base.Dockerfile")).Return(nil, os.ErrNotExist)
	require.ErrorContains(s.T(), s.base.Ensure(context.Background()), "reading base.Dockerfile")
}
