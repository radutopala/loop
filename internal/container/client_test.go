package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/build"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/pkg/stdcopy"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/testutil"
)

// mockDockerAPI implements the dockerAPI interface for testing.
type mockDockerAPI struct {
	mock.Mock
}

func (m *mockDockerAPI) ContainerCreate(ctx context.Context, config *containertypes.Config, hostConfig *containertypes.HostConfig, networkingConfig *network.NetworkingConfig, platform *ocispec.Platform, containerName string) (containertypes.CreateResponse, error) {
	args := m.Called(ctx, config, hostConfig, networkingConfig, platform, containerName)
	return args.Get(0).(containertypes.CreateResponse), args.Error(1)
}

func (m *mockDockerAPI) ContainerStart(ctx context.Context, container string, options containertypes.StartOptions) error {
	args := m.Called(ctx, container, options)
	return args.Error(0)
}

func (m *mockDockerAPI) ContainerWait(ctx context.Context, container string, condition containertypes.WaitCondition) (<-chan containertypes.WaitResponse, <-chan error) {
	args := m.Called(ctx, container, condition)
	return args.Get(0).(<-chan containertypes.WaitResponse), args.Get(1).(<-chan error)
}

func (m *mockDockerAPI) ContainerRemove(ctx context.Context, container string, options containertypes.RemoveOptions) error {
	args := m.Called(ctx, container, options)
	return args.Error(0)
}

func (m *mockDockerAPI) VolumeList(ctx context.Context, options volume.ListOptions) (volume.ListResponse, error) {
	args := m.Called(ctx, options)
	return args.Get(0).(volume.ListResponse), args.Error(1)
}

func (m *mockDockerAPI) VolumeRemove(ctx context.Context, volumeID string, force bool) error {
	args := m.Called(ctx, volumeID, force)
	return args.Error(0)
}

func (m *mockDockerAPI) ContainerList(ctx context.Context, options containertypes.ListOptions) ([]containertypes.Summary, error) {
	args := m.Called(ctx, options)
	return args.Get(0).([]containertypes.Summary), args.Error(1)
}

func (m *mockDockerAPI) ImageList(ctx context.Context, options image.ListOptions) ([]image.Summary, error) {
	args := m.Called(ctx, options)
	return args.Get(0).([]image.Summary), args.Error(1)
}

func (m *mockDockerAPI) ImageRemove(ctx context.Context, imageID string, options image.RemoveOptions) ([]image.DeleteResponse, error) {
	args := m.Called(ctx, imageID, options)
	return args.Get(0).([]image.DeleteResponse), args.Error(1)
}

func (m *mockDockerAPI) ImageInspectWithRaw(ctx context.Context, imageID string) (image.InspectResponse, []byte, error) {
	args := m.Called(ctx, imageID)
	return args.Get(0).(image.InspectResponse), args.Get(1).([]byte), args.Error(2)
}

func (m *mockDockerAPI) DistributionInspect(ctx context.Context, imageRef, encodedRegistryAuth string) (registry.DistributionInspect, error) {
	args := m.Called(ctx, imageRef, encodedRegistryAuth)
	return args.Get(0).(registry.DistributionInspect), args.Error(1)
}

func (m *mockDockerAPI) ImageTag(ctx context.Context, source, target string) error {
	return m.Called(ctx, source, target).Error(0)
}

func (m *mockDockerAPI) ImagePull(ctx context.Context, refStr string, options image.PullOptions) (io.ReadCloser, error) {
	args := m.Called(ctx, refStr, options)
	var rc io.ReadCloser
	if v := args.Get(0); v != nil {
		rc = v.(io.ReadCloser)
	}
	return rc, args.Error(1)
}

func (m *mockDockerAPI) ContainerLogs(ctx context.Context, container string, options containertypes.LogsOptions) (io.ReadCloser, error) {
	args := m.Called(ctx, container, options)
	var rc io.ReadCloser
	if v := args.Get(0); v != nil {
		rc = v.(io.ReadCloser)
	}
	return rc, args.Error(1)
}

func (m *mockDockerAPI) ContainerAttach(ctx context.Context, container string, options containertypes.AttachOptions) (types.HijackedResponse, error) {
	args := m.Called(ctx, container, options)
	return args.Get(0).(types.HijackedResponse), args.Error(1)
}

func (m *mockDockerAPI) CopyToContainer(ctx context.Context, containerID, dstPath string, content io.Reader, options containertypes.CopyToContainerOptions) error {
	args := m.Called(ctx, containerID, dstPath, content, options)
	return args.Error(0)
}

func (m *mockDockerAPI) CopyFromContainer(ctx context.Context, containerID, srcPath string) (io.ReadCloser, containertypes.PathStat, error) {
	args := m.Called(ctx, containerID, srcPath)
	var rc io.ReadCloser
	if v := args.Get(0); v != nil {
		rc = v.(io.ReadCloser)
	}
	return rc, containertypes.PathStat{}, args.Error(1)
}

func (m *mockDockerAPI) ContainerStatPath(ctx context.Context, containerID, path string) (containertypes.PathStat, error) {
	args := m.Called(ctx, containerID, path)
	return args.Get(0).(containertypes.PathStat), args.Error(1)
}

func (m *mockDockerAPI) ContainerStop(ctx context.Context, containerID string, options containertypes.StopOptions) error {
	args := m.Called(ctx, containerID, options)
	return args.Error(0)
}

func (m *mockDockerAPI) ContainerInspect(ctx context.Context, containerID string) (containertypes.InspectResponse, error) {
	args := m.Called(ctx, containerID)
	return args.Get(0).(containertypes.InspectResponse), args.Error(1)
}

func (m *mockDockerAPI) NetworkCreate(ctx context.Context, name string, options network.CreateOptions) (network.CreateResponse, error) {
	args := m.Called(ctx, name, options)
	return args.Get(0).(network.CreateResponse), args.Error(1)
}

func (m *mockDockerAPI) NetworkRemove(ctx context.Context, networkID string) error {
	args := m.Called(ctx, networkID)
	return args.Error(0)
}

func (m *mockDockerAPI) BuildCachePrune(ctx context.Context, opts build.CachePruneOptions) (*build.CachePruneReport, error) {
	args := m.Called(ctx, opts)
	if v := args.Get(0); v != nil {
		return v.(*build.CachePruneReport), args.Error(1)
	}
	return nil, args.Error(1)
}

func (m *mockDockerAPI) VolumesPrune(ctx context.Context, pruneFilters filters.Args) (volume.PruneReport, error) {
	args := m.Called(ctx, pruneFilters)
	return args.Get(0).(volume.PruneReport), args.Error(1)
}

func (m *mockDockerAPI) DiskUsage(ctx context.Context, options types.DiskUsageOptions) (types.DiskUsage, error) {
	args := m.Called(ctx, options)
	return args.Get(0).(types.DiskUsage), args.Error(1)
}

func (m *mockDockerAPI) Events(ctx context.Context, options events.ListOptions) (<-chan events.Message, <-chan error) {
	args := m.Called(ctx, options)
	var msgCh <-chan events.Message
	if v := args.Get(0); v != nil {
		msgCh = v.(<-chan events.Message)
	}
	var errCh <-chan error
	if v := args.Get(1); v != nil {
		errCh = v.(<-chan error)
	}
	return msgCh, errCh
}

func (m *mockDockerAPI) Close() error {
	args := m.Called()
	return args.Error(0)
}

type ClientSuite struct {
	suite.Suite
	api    *mockDockerAPI
	sys    *testutil.MockSystem
	client *Client
}

func TestClientSuite(t *testing.T) {
	suite.Run(t, new(ClientSuite))
}

func (s *ClientSuite) SetupTest() {
	s.api = new(mockDockerAPI)
	s.sys = new(testutil.MockSystem)
	s.sys.On("UserHomeDir").Return("/home/testuser", nil)
	s.sys.On("Stat", mock.Anything).Return(nil, os.ErrNotExist)
	s.client = &Client{
		api:              s.api,
		sys:              s.sys,
		claudeVersionURL: "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases/latest",
	}
	s.client.latestClaudeVersion = s.client.defaultLatestClaudeVersion
	s.client.dockerBuildCmd = s.client.defaultDockerBuildCmd
}

func (s *ClientSuite) TestNewDockerClientFuncDefault() {
	// Exercise the default factory to cover the production code path.
	// client.NewClientWithOpts succeeds without a running Docker daemon.
	c, err := NewClientWith(defaultDockerAPIFactory)
	require.NoError(s.T(), err)
	require.NotNil(s.T(), c)
	_ = c.Close()
}

func (s *ClientSuite) TestNewClient() {
	mockAPI := new(mockDockerAPI)

	c, err := NewClientWith(func() (dockerAPI, error) {
		return mockAPI, nil
	})
	require.NoError(s.T(), err)
	require.NotNil(s.T(), c)
	require.Equal(s.T(), mockAPI, c.api)
}

func (s *ClientSuite) TestNewClientError() {
	c, err := NewClientWith(func() (dockerAPI, error) {
		return nil, errors.New("connection refused")
	})
	require.Nil(s.T(), c)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating docker client")
}

func (s *ClientSuite) TestClose() {
	s.api.On("Close").Return(nil)

	err := s.client.Close()
	require.NoError(s.T(), err)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestCloseError() {
	s.api.On("Close").Return(errors.New("close failed"))

	err := s.client.Close()
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "close failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestOOMEvents() {
	msgCh := make(chan events.Message, 1)
	errCh := make(chan error, 1)
	s.api.On("Events", mock.Anything, mock.MatchedBy(func(opts events.ListOptions) bool {
		return opts.Filters.ExactMatch("type", string(events.ContainerEventType)) &&
			opts.Filters.ExactMatch("event", "oom") &&
			opts.Filters.ExactMatch("label", "app="+ContainerLabel)
	})).Return((<-chan events.Message)(msgCh), (<-chan error)(errCh))

	gotMsgCh, gotErrCh := s.client.OOMEvents(context.Background())
	require.NotNil(s.T(), gotMsgCh)
	require.NotNil(s.T(), gotErrCh)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreate() {
	ctx := context.Background()
	cfg := &ContainerConfig{
		Image:      "my-image:latest",
		Entrypoint: []string{"/entry.sh"},
		MemoryMB:   512,
		CPUs:       1.5,
		Env:        []string{"FOO=bar"},
	}

	expectedConfig := &containertypes.Config{
		Image:        "my-image:latest",
		Entrypoint:   []string{"/entry.sh"},
		AttachStdout: true,
		AttachStderr: true,
		Labels:       map[string]string{"app": "loop-agent"},
		Env:          []string{"FOO=bar"},
	}
	initTrue := true
	expectedHostConfig := &containertypes.HostConfig{
		Resources: containertypes.Resources{
			Memory:    512 * 1024 * 1024,
			CPUQuota:  150000,
			CPUPeriod: 100000,
		},
		Binds:      nil,
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
		Init:       &initTrue,
	}

	s.api.On("ContainerCreate", ctx, expectedConfig, expectedHostConfig, (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "my-container").
		Return(containertypes.CreateResponse{ID: "abc123"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "my-container")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "abc123", id)
	s.api.AssertExpectations(s.T())
}

// TestContainerCreateAlwaysSetsInit pins the unconditional HostConfig.Init=true
// wiring. tini-as-PID-1 reaps orphaned grandchildren that loop-syscallwrap (or
// claude pre-gate) would otherwise leave as zombies.
func (s *ClientSuite) TestContainerCreateAlwaysSetsInit() {
	ctx := context.Background()
	cfg := &ContainerConfig{Image: "img:latest", MemoryMB: 64, CPUs: 0.25}

	var capturedHost *containertypes.HostConfig
	s.api.On("ContainerCreate", ctx,
		mock.AnythingOfType("*container.Config"),
		mock.MatchedBy(func(h *containertypes.HostConfig) bool {
			capturedHost = h
			return true
		}),
		(*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "init-test").
		Return(containertypes.CreateResponse{ID: "id"}, nil)

	_, err := s.client.ContainerCreate(ctx, cfg, "init-test")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), capturedHost)
	require.NotNil(s.T(), capturedHost.Init, "HostConfig.Init must be set")
	require.True(s.T(), *capturedHost.Init, "HostConfig.Init must be true")
}

func (s *ClientSuite) TestContainerCreateStdin() {
	tests := []struct {
		name      string
		openStdin bool
	}{
		{"live session", true},
		{"one-shot", false},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			ctx := context.Background()
			api := new(mockDockerAPI)
			client := &Client{api: api}
			var captured *containertypes.Config
			api.On("ContainerCreate", ctx,
				mock.MatchedBy(func(c *containertypes.Config) bool {
					captured = c
					return true
				}),
				mock.AnythingOfType("*container.HostConfig"),
				(*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "stdin-test").
				Return(containertypes.CreateResponse{ID: "id"}, nil)

			_, err := client.ContainerCreate(ctx, &ContainerConfig{Image: "img:latest", OpenStdin: tc.openStdin}, "stdin-test")
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.openStdin, captured.OpenStdin)
			require.Equal(s.T(), tc.openStdin, captured.AttachStdin)
			require.Equal(s.T(), tc.openStdin, captured.StdinOnce)
		})
	}
}

func (s *ClientSuite) TestContainerCreateEmptyName() {
	ctx := context.Background()
	cfg := &ContainerConfig{
		Image:    "img:latest",
		MemoryMB: 256,
		CPUs:     0.5,
	}

	s.api.On("ContainerCreate", ctx, mock.AnythingOfType("*container.Config"), mock.AnythingOfType("*container.HostConfig"), (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "").
		Return(containertypes.CreateResponse{ID: "xyz789"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "xyz789", id)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreateWithLabels() {
	ctx := context.Background()
	cfg := &ContainerConfig{
		Image:  "img:latest",
		Labels: map[string]string{"loop-channel": "ch-1"},
	}

	s.api.On("ContainerCreate", ctx, mock.MatchedBy(func(c *containertypes.Config) bool {
		return c.Labels["app"] == "loop-agent" && c.Labels["loop-channel"] == "ch-1"
	}), mock.Anything, (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "test").
		Return(containertypes.CreateResponse{ID: "labeled-123"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "test")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "labeled-123", id)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreateWithVolumes() {
	ctx := context.Background()
	cfg := &ContainerConfig{Image: "img:latest", Volumes: []string{"/run/a", "/run/b"}}

	s.api.On("ContainerCreate", ctx, mock.MatchedBy(func(c *containertypes.Config) bool {
		return len(c.Volumes) == 2 && c.Volumes["/run/a"] == struct{}{} && c.Volumes["/run/b"] == struct{}{}
	}), mock.Anything, (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "test").
		Return(containertypes.CreateResponse{ID: "vol-123"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "test")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "vol-123", id)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreateWithMasks() {
	ctx := context.Background()
	cfg := &ContainerConfig{Image: "img:latest", Masks: []string{"/h/.loop/run", "/h/cfg/loop"}}

	s.api.On("ContainerCreate", ctx, mock.Anything, mock.MatchedBy(func(hc *containertypes.HostConfig) bool {
		return len(hc.Tmpfs) == 2 && hc.Tmpfs["/h/.loop/run"] == "ro" && hc.Tmpfs["/h/cfg/loop"] == "ro"
	}), (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "test").
		Return(containertypes.CreateResponse{ID: "mask-123"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "test")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "mask-123", id)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreateWithNetwork() {
	ctx := context.Background()
	cfg := &ContainerConfig{
		Image:       "my-image:latest",
		MemoryMB:    512,
		CPUs:        1.0,
		NetworkName: "loop-net",
		Hostname:    "agent-1",
		Env:         []string{"FOO=bar"},
	}

	s.api.On("ContainerCreate", ctx,
		mock.MatchedBy(func(c *containertypes.Config) bool {
			return c.Image == "my-image:latest" && c.Hostname == "agent-1"
		}),
		mock.AnythingOfType("*container.HostConfig"),
		mock.MatchedBy(func(nc *network.NetworkingConfig) bool {
			if nc == nil {
				return false
			}
			ep, ok := nc.EndpointsConfig["loop-net"]
			return ok && len(ep.Aliases) == 1 && ep.Aliases[0] == "agent-1"
		}),
		(*ocispec.Platform)(nil),
		"net-container",
	).Return(containertypes.CreateResponse{ID: "net-123"}, nil)

	id, err := s.client.ContainerCreate(ctx, cfg, "net-container")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "net-123", id)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerCreateError() {
	ctx := context.Background()
	cfg := &ContainerConfig{Image: "img:latest"}

	s.api.On("ContainerCreate", ctx, mock.Anything, mock.Anything, (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), "").
		Return(containertypes.CreateResponse{}, errors.New("create failed"))

	id, err := s.client.ContainerCreate(ctx, cfg, "")
	require.Error(s.T(), err)
	require.Empty(s.T(), id)
	require.Contains(s.T(), err.Error(), "create failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerLogs() {
	ctx := context.Background()

	// Build stdcopy-formatted stream data.
	var streamBuf bytes.Buffer
	w := stdcopy.NewStdWriter(&streamBuf, stdcopy.Stdout)
	_, err := w.Write([]byte("output"))
	require.NoError(s.T(), err)

	s.api.On("ContainerLogs", ctx, "cid-1", containertypes.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
	}).Return(io.NopCloser(&streamBuf), nil)

	r, err := s.client.ContainerLogs(ctx, "cid-1")
	require.NoError(s.T(), err)

	data, readErr := io.ReadAll(r)
	require.NoError(s.T(), readErr)
	require.Equal(s.T(), "output", string(data))

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerLogsError() {
	ctx := context.Background()

	s.api.On("ContainerLogs", ctx, "cid-1", containertypes.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
	}).Return(nil, errors.New("logs failed"))

	r, err := s.client.ContainerLogs(ctx, "cid-1")
	require.Error(s.T(), err)
	require.Nil(s.T(), r)
	require.Contains(s.T(), err.Error(), "logs failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerLogsFollow() {
	ctx := context.Background()

	// Build stdcopy-formatted stream data.
	var streamBuf bytes.Buffer
	w := stdcopy.NewStdWriter(&streamBuf, stdcopy.Stdout)
	_, err := w.Write([]byte("streaming output"))
	require.NoError(s.T(), err)

	s.api.On("ContainerLogs", ctx, "cid-1", containertypes.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
	}).Return(io.NopCloser(&streamBuf), nil)

	r, err := s.client.ContainerLogsFollow(ctx, "cid-1")
	require.NoError(s.T(), err)

	data, readErr := io.ReadAll(r)
	require.NoError(s.T(), readErr)
	require.Equal(s.T(), "streaming output", string(data))
	require.NoError(s.T(), r.Close())

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerLogsFollowError() {
	ctx := context.Background()

	s.api.On("ContainerLogs", ctx, "cid-1", containertypes.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
	}).Return(nil, errors.New("follow failed"))

	r, err := s.client.ContainerLogsFollow(ctx, "cid-1")
	require.Error(s.T(), err)
	require.Nil(s.T(), r)
	require.Contains(s.T(), err.Error(), "follow failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerStart() {
	ctx := context.Background()

	s.api.On("ContainerStart", ctx, "cid-1", containertypes.StartOptions{}).Return(nil)

	err := s.client.ContainerStart(ctx, "cid-1")
	require.NoError(s.T(), err)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerStartError() {
	ctx := context.Background()

	s.api.On("ContainerStart", ctx, "cid-1", containertypes.StartOptions{}).Return(errors.New("start failed"))

	err := s.client.ContainerStart(ctx, "cid-1")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "start failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerWaitSuccess() {
	ctx := context.Background()

	dockerWaitCh := make(chan containertypes.WaitResponse, 1)
	dockerErrCh := make(chan error, 1)
	dockerWaitCh <- containertypes.WaitResponse{StatusCode: 0}

	s.api.On("ContainerWait", ctx, "cid-1", containertypes.WaitConditionNotRunning).
		Return((<-chan containertypes.WaitResponse)(dockerWaitCh), (<-chan error)(dockerErrCh))

	waitCh, errCh := s.client.ContainerWait(ctx, "cid-1")

	wr := <-waitCh
	require.Equal(s.T(), int64(0), wr.StatusCode)
	require.NoError(s.T(), wr.Error)

	// errCh should be closed without error
	err, ok := <-errCh
	require.False(s.T(), ok)
	require.Nil(s.T(), err)

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerWaitWithExitError() {
	ctx := context.Background()

	dockerWaitCh := make(chan containertypes.WaitResponse, 1)
	dockerErrCh := make(chan error, 1)
	dockerWaitCh <- containertypes.WaitResponse{
		StatusCode: 1,
		Error:      &containertypes.WaitExitError{Message: "exit code 1"},
	}

	s.api.On("ContainerWait", ctx, "cid-1", containertypes.WaitConditionNotRunning).
		Return((<-chan containertypes.WaitResponse)(dockerWaitCh), (<-chan error)(dockerErrCh))

	waitCh, errCh := s.client.ContainerWait(ctx, "cid-1")

	wr := <-waitCh
	require.Equal(s.T(), int64(1), wr.StatusCode)
	require.Error(s.T(), wr.Error)
	require.Contains(s.T(), wr.Error.Error(), "exit code 1")

	// errCh should be closed without error
	err, ok := <-errCh
	require.False(s.T(), ok)
	require.Nil(s.T(), err)

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerWaitError() {
	ctx := context.Background()

	dockerWaitCh := make(chan containertypes.WaitResponse, 1)
	dockerErrCh := make(chan error, 1)
	dockerErrCh <- errors.New("wait failed")

	s.api.On("ContainerWait", ctx, "cid-1", containertypes.WaitConditionNotRunning).
		Return((<-chan containertypes.WaitResponse)(dockerWaitCh), (<-chan error)(dockerErrCh))

	waitCh, errCh := s.client.ContainerWait(ctx, "cid-1")

	err := <-errCh
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "wait failed")

	// waitCh should be closed without a response
	wr, ok := <-waitCh
	require.False(s.T(), ok)
	require.Zero(s.T(), wr)

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerWaitDockerWaitChClosed() {
	ctx := context.Background()

	dockerWaitCh := make(chan containertypes.WaitResponse)
	dockerErrCh := make(chan error)
	close(dockerWaitCh)

	s.api.On("ContainerWait", ctx, "cid-1", containertypes.WaitConditionNotRunning).
		Return((<-chan containertypes.WaitResponse)(dockerWaitCh), (<-chan error)(dockerErrCh))

	waitCh, errCh := s.client.ContainerWait(ctx, "cid-1")

	// Both channels should be closed
	_, ok := <-waitCh
	require.False(s.T(), ok)
	_, ok = <-errCh
	require.False(s.T(), ok)

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerWaitDockerErrChClosed() {
	ctx := context.Background()

	dockerWaitCh := make(chan containertypes.WaitResponse)
	dockerErrCh := make(chan error)
	close(dockerErrCh)

	s.api.On("ContainerWait", ctx, "cid-1", containertypes.WaitConditionNotRunning).
		Return((<-chan containertypes.WaitResponse)(dockerWaitCh), (<-chan error)(dockerErrCh))

	waitCh, errCh := s.client.ContainerWait(ctx, "cid-1")

	// Both channels should be closed
	_, ok := <-waitCh
	require.False(s.T(), ok)
	_, ok = <-errCh
	require.False(s.T(), ok)

	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerStop() {
	ctx := context.Background()
	timeout := 10

	s.api.On("ContainerStop", ctx, "cid-1", containertypes.StopOptions{Timeout: &timeout}).Return(nil)

	err := s.client.ContainerStop(ctx, "cid-1")
	require.NoError(s.T(), err)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerStopError() {
	ctx := context.Background()
	timeout := 10

	s.api.On("ContainerStop", ctx, "cid-1", containertypes.StopOptions{Timeout: &timeout}).Return(errors.New("stop failed"))

	err := s.client.ContainerStop(ctx, "cid-1")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "stop failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestContainerRemove() {
	ctx := context.Background()
	unused := volume.ListOptions{Filters: filters.NewArgs(
		filters.Arg("label", "app=loop-bind"),
		filters.Arg("dangling", "true"),
	)}
	cases := []struct {
		name    string
		listErr error
		volumes []string
	}{
		{name: "prunes unused bind volumes", volumes: []string{"loop-bind-a", "loop-bind-b"}},
		{name: "none to prune"},
		{name: "list fails", listErr: errors.New("list failed")},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.api.On("ContainerRemove", ctx, "cid-1", containertypes.RemoveOptions{Force: true, RemoveVolumes: true}).Return(nil)
			var vols []*volume.Volume
			for _, n := range tc.volumes {
				vols = append(vols, &volume.Volume{Name: n})
				// A volume a container started using meanwhile is refused;
				// removal carries on.
				s.api.On("VolumeRemove", ctx, n, false).Return(errors.New("volume is in use"))
			}
			s.api.On("VolumeList", ctx, unused).Return(volume.ListResponse{Volumes: vols}, tc.listErr)

			require.NoError(s.T(), s.client.ContainerRemove(ctx, "cid-1"))
			s.api.AssertExpectations(s.T())
		})
	}
}

func (s *ClientSuite) TestContainerRemoveError() {
	ctx := context.Background()

	s.api.On("ContainerRemove", ctx, "cid-1", containertypes.RemoveOptions{Force: true, RemoveVolumes: true}).Return(errors.New("remove failed"))

	err := s.client.ContainerRemove(ctx, "cid-1")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "remove failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestNewClientDefault() {
	c, err := NewClient()
	require.NoError(s.T(), err)
	require.NotNil(s.T(), c)
}

func (s *ClientSuite) TestDockerStateToStatus() {
	require.Equal(s.T(), ContainerStatusRunning, dockerStateToStatus("running"))
	require.Equal(s.T(), ContainerStatusStopped, dockerStateToStatus("exited"))
	require.Equal(s.T(), ContainerStatusStopped, dockerStateToStatus("dead"))
	require.Equal(s.T(), ContainerStatusStopped, dockerStateToStatus("created"))
	require.Equal(s.T(), ContainerStatusStopped, dockerStateToStatus("paused"))
	require.Equal(s.T(), ContainerStatusStopped, dockerStateToStatus(""))
}

func (s *ClientSuite) TestPruneBuildCache() {
	ctx := context.Background()
	s.api.On("BuildCachePrune", ctx, mock.MatchedBy(func(opts build.CachePruneOptions) bool {
		v := opts.Filters.Get("unused-for")
		return len(v) == 1 && v[0] == "720h0m0s" && !opts.All
	})).Return(&build.CachePruneReport{SpaceReclaimed: 4096}, nil)

	reclaimed, err := s.client.PruneBuildCache(ctx, 720*time.Hour, false)
	require.NoError(s.T(), err)
	require.Equal(s.T(), uint64(4096), reclaimed)
	s.api.AssertExpectations(s.T())
}

// Without All, BuildKit leaves every record it considers shared in place —
// which on a long-lived install is nearly all of it, and nearly all of the
// disk the caller was trying to get back.
func (s *ClientSuite) TestPruneBuildCacheAllPrunesReusableEntries() {
	ctx := context.Background()
	s.api.On("BuildCachePrune", ctx, mock.MatchedBy(func(opts build.CachePruneOptions) bool {
		return opts.All
	})).Return(&build.CachePruneReport{SpaceReclaimed: 113 << 30}, nil)

	reclaimed, err := s.client.PruneBuildCache(ctx, 0, true)
	require.NoError(s.T(), err)
	require.Equal(s.T(), uint64(113<<30), reclaimed)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestPruneBuildCacheNilReport() {
	ctx := context.Background()
	s.api.On("BuildCachePrune", ctx, mock.Anything).Return((*build.CachePruneReport)(nil), nil)

	reclaimed, err := s.client.PruneBuildCache(ctx, 720*time.Hour, false)
	require.NoError(s.T(), err)
	require.Equal(s.T(), uint64(0), reclaimed)
}

func (s *ClientSuite) TestPruneBuildCacheError() {
	ctx := context.Background()
	s.api.On("BuildCachePrune", ctx, mock.Anything).Return((*build.CachePruneReport)(nil), errors.New("daemon down"))

	_, err := s.client.PruneBuildCache(ctx, 720*time.Hour, false)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "pruning build cache")
	require.Contains(s.T(), err.Error(), "daemon down")
}

func (s *ClientSuite) TestImageBuild() {
	s.client.dockerBuildCmd = func(_ context.Context, contextDir, tag string) ([]byte, error) {
		require.Equal(s.T(), "/tmp/ctx", contextDir)
		require.Equal(s.T(), "test:latest", tag)
		return []byte("Successfully built abc123"), nil
	}

	err := s.client.ImageBuild(context.Background(), "/tmp/ctx", "test:latest")
	require.NoError(s.T(), err)
}

func (s *ClientSuite) TestImageBuildError() {
	s.client.dockerBuildCmd = func(_ context.Context, _, _ string) ([]byte, error) {
		return []byte("error: build failed"), errors.New("exit status 1")
	}

	err := s.client.ImageBuild(context.Background(), "/tmp/ctx", "test:latest")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "building image")
	require.Contains(s.T(), err.Error(), "error: build failed")
}

func (s *ClientSuite) TestImageBuildFile() {
	s.client.dockerBuildFileCmd = func(_ context.Context, contextDir, dockerfile, tag string) ([]byte, error) {
		require.Equal(s.T(), "/tmp/ctx", contextDir)
		require.Equal(s.T(), "chrome.Dockerfile", dockerfile)
		require.Equal(s.T(), "loop-chrome:latest", tag)
		return []byte("Successfully built"), nil
	}

	err := s.client.ImageBuildFile(context.Background(), "/tmp/ctx", "chrome.Dockerfile", "loop-chrome:latest")
	require.NoError(s.T(), err)
}

func (s *ClientSuite) TestImageBuildFileError() {
	s.client.dockerBuildFileCmd = func(_ context.Context, _, _, _ string) ([]byte, error) {
		return []byte("error: build failed"), errors.New("exit status 1")
	}

	err := s.client.ImageBuildFile(context.Background(), "/tmp/ctx", "chrome.Dockerfile", "loop-chrome:latest")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "building image")
}

func (s *ClientSuite) TestDefaultDockerBuildFileCmd() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildFileCmd(ctx, "/nonexistent", "chrome.Dockerfile", "test:latest")
}

func (s *ClientSuite) TestDefaultDockerBuildCmd() {
	// Ensure gitconfigSecretPath returns a path so the --secret branch is covered.
	s.sys.Override("Stat", mock.Anything).Return(nil, nil)
	// Exercise the default function with a cancelled context so it fails fast.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildCmd(ctx, "/nonexistent", "test:latest")
}

func (s *ClientSuite) TestDefaultDockerBuildCmdWithLoopVersion() {
	s.client.SetLoopVersion("v2026.3.23")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildCmd(ctx, "/nonexistent", "test:latest")
}

func (s *ClientSuite) TestSetLoopVersionDev() {
	s.client.SetLoopVersion("dev")
	require.Equal(s.T(), "dev", s.client.loopVersion)
}

func (s *ClientSuite) TestLatestClaudeVersion() {
	s.client.latestClaudeVersion = func() string { return "1.2.3" }
	require.Equal(s.T(), "1.2.3", s.client.LatestClaudeVersion())
}

func (s *ClientSuite) TestGitconfigSecretPath() {
	s.sys.Override("Stat", "/home/testuser/.gitconfig").Return(nil, nil)

	require.Equal(s.T(), "/home/testuser/.gitconfig", s.client.gitconfigSecretPath())
}

func (s *ClientSuite) TestGitconfigSecretPathNotExists() {
	// Default Stat returns os.ErrNotExist, no override needed.
	require.Empty(s.T(), s.client.gitconfigSecretPath())
}

func (s *ClientSuite) TestGitconfigSecretPathHomeDirError() {
	s.sys.Override("UserHomeDir").Return("", errors.New("no home"))

	require.Empty(s.T(), s.client.gitconfigSecretPath())
}

func (s *ClientSuite) TestCopyToContainer() {
	ctx := context.Background()
	content := bytes.NewReader([]byte("data"))

	s.api.On("CopyToContainer", ctx, "cid-1", "/home/user", content, containertypes.CopyToContainerOptions{}).Return(nil)

	err := s.client.CopyToContainer(ctx, "cid-1", "/home/user", content)
	require.NoError(s.T(), err)
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestCopyToContainerError() {
	ctx := context.Background()
	content := bytes.NewReader([]byte("data"))

	s.api.On("CopyToContainer", ctx, "cid-1", "/home/user", content, containertypes.CopyToContainerOptions{}).Return(errors.New("copy failed"))

	err := s.client.CopyToContainer(ctx, "cid-1", "/home/user", content)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "copy failed")
	s.api.AssertExpectations(s.T())
}

func (s *ClientSuite) TestImageBuildFileLabels() {
	s.client.dockerBuildFileLabelsCmd = func(_ context.Context, contextDir, dockerfile, tag string, labels map[string]string) ([]byte, error) {
		require.Equal(s.T(), "/proj/.loop/container", contextDir)
		require.Equal(s.T(), "Dockerfile", dockerfile)
		require.Equal(s.T(), "proj-agent:latest", tag)
		require.Equal(s.T(), map[string]string{"loop.parent_id": "sha256:p"}, labels)
		return []byte("Successfully built"), nil
	}
	err := s.client.ImageBuildFileLabels(context.Background(), "/proj/.loop/container", "Dockerfile", "proj-agent:latest", map[string]string{"loop.parent_id": "sha256:p"})
	require.NoError(s.T(), err)
}

func (s *ClientSuite) TestImageBuildFileLabelsError() {
	s.client.dockerBuildFileLabelsCmd = func(_ context.Context, _, _, _ string, _ map[string]string) ([]byte, error) {
		return []byte("error: build failed"), errors.New("exit status 1")
	}
	err := s.client.ImageBuildFileLabels(context.Background(), "/x", "Dockerfile", "t:latest", nil)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "build failed")
}

func (s *ClientSuite) TestDefaultDockerBuildFileLabelsCmd() {
	// Cancelled context so the docker invocation exits immediately; the
	// point is exercising the arg assembly (sorted --label flags included).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildFileLabelsCmd(ctx, "/nonexistent", "Dockerfile", "test:latest",
		map[string]string{"b": "2", "a": "1"})
}

func (s *ClientSuite) TestImageBuildFileFresh() {
	s.client.dockerBuildFileFreshCmd = func(_ context.Context, contextDir, dockerfile, tag string, labels map[string]string) ([]byte, error) {
		require.Equal(s.T(), "/proj/.loop/container", contextDir)
		require.Equal(s.T(), "chrome.Dockerfile", dockerfile)
		require.Equal(s.T(), "loop-chrome:latest", tag)
		require.Equal(s.T(), map[string]string{"loop.version": "2.0.0"}, labels)
		return []byte("Successfully built"), nil
	}
	err := s.client.ImageBuildFileFresh(context.Background(), "/proj/.loop/container", "chrome.Dockerfile", "loop-chrome:latest",
		map[string]string{"loop.version": "2.0.0"})
	require.NoError(s.T(), err)
}

func (s *ClientSuite) TestImageBuildFileFreshError() {
	s.client.dockerBuildFileFreshCmd = func(_ context.Context, _, _, _ string, _ map[string]string) ([]byte, error) {
		return []byte("error: build failed"), errors.New("exit status 1")
	}
	err := s.client.ImageBuildFileFresh(context.Background(), "/x", "chrome.Dockerfile", "t:latest", nil)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "build failed")
}

func (s *ClientSuite) TestIsReleaseVersion() {
	tests := []struct {
		version string
		want    bool
	}{
		{"2.0.0", true},
		{"v2026.9.5", true},
		{"", false},
		{"dev", false},
		{"2.0.0-dirty", false},
		{"2.0.0-g1234567", false},
	}
	for _, tt := range tests {
		s.Run(tt.version, func() {
			require.Equal(s.T(), tt.want, IsReleaseVersion(tt.version))
		})
	}
}

func (s *ClientSuite) TestImageBuildBase() {
	labels := map[string]string{"a": "1"}
	for _, buildErr := range []error{nil, errors.New("exit status 1")} {
		s.client.dockerBuildBaseCmd = func(_ context.Context, contextDir, version string, got map[string]string) ([]byte, error) {
			require.Equal(s.T(), "/ctx", contextDir)
			require.Equal(s.T(), "1.2.3", version)
			require.Equal(s.T(), labels, got)
			return []byte("output"), buildErr
		}
		err := s.client.ImageBuildBase(context.Background(), "/ctx", "1.2.3", labels)
		if buildErr == nil {
			require.NoError(s.T(), err)
		} else {
			require.EqualError(s.T(), err, "building image: output: exit status 1")
		}
	}
}

func (s *ClientSuite) TestBuildBaseArgs() {
	tests := []struct {
		name    string
		version string
		want    []string
	}{
		{"a release", "1.2.3", []string{"--build-arg", "LOOP_VERSION=1.2.3"}},
		{"the latest release", "", []string{"--no-cache-filter", "agent-base"}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			args := buildBaseArgs("/ctx", tt.version, map[string]string{"b": "2", "a": "1"}, []string{"--build-arg", "HTTP_PROXY=http://proxy:3128"})
			want := append([]string{"build", "--build-arg", "HTTP_PROXY=http://proxy:3128"}, tt.want...)
			want = append(want, "-f", "/ctx/base.Dockerfile", "--label", "a=1", "--label", "b=2", "-t", BaseImageName, "/ctx")
			require.Equal(s.T(), want, args)
		})
	}
}

func (s *ClientSuite) TestDefaultDockerBuildBaseCmd() {
	// Cancelled context so the docker invocation exits immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildBaseCmd(ctx, "/nonexistent", "1.2.3", nil)
}

// --pull --no-cache is the whole point of the fresh build: without both, a
// rebuild re-tags the same cached Chromium layer and picks up no security fix.
func (s *ClientSuite) TestBuildFileFreshArgs() {
	args := buildFileFreshArgs("/ctx", "chrome.Dockerfile", "loop-chrome:latest",
		map[string]string{"loop.version": "2.0.0", "loop.built_at": "2026-09-09T00:00:00Z"},
		[]string{"--build-arg", "HTTP_PROXY=http://proxy:3128"})
	require.Equal(s.T(), []string{
		"build", "--build-arg", "HTTP_PROXY=http://proxy:3128",
		"--pull", "--no-cache",
		"-f", "/ctx/chrome.Dockerfile",
		"--label", "loop.built_at=2026-09-09T00:00:00Z",
		"--label", "loop.version=2.0.0",
		"-t", "loop-chrome:latest", "/ctx",
	}, args)
}

func (s *ClientSuite) TestDefaultDockerBuildFileFreshCmd() {
	// Cancelled context so the docker invocation exits immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.client.defaultDockerBuildFileFreshCmd(ctx, "/nonexistent", "chrome.Dockerfile", "test:latest", nil)
}

func (m *mockDockerAPI) ContainerStats(ctx context.Context, containerID string, stream bool) (containertypes.StatsResponseReader, error) {
	args := m.Called(ctx, containerID, stream)
	return args.Get(0).(containertypes.StatsResponseReader), args.Error(1)
}

func statsBody(js string) containertypes.StatsResponseReader {
	return containertypes.StatsResponseReader{Body: io.NopCloser(strings.NewReader(js))}
}

func (s *ClientSuite) TestContainerStats() {
	// cgroup v2 shape: online_cpus set, inactive_file subtracted.
	js := `{
		"cpu_stats":{"cpu_usage":{"total_usage":400},"system_cpu_usage":2000,"online_cpus":2},
		"precpu_stats":{"cpu_usage":{"total_usage":200},"system_cpu_usage":1000},
		"memory_stats":{"usage":1000,"limit":4096,"stats":{"inactive_file":200}}
	}`
	s.api.On("ContainerStats", mock.Anything, "ctr-1", false).Return(statsBody(js), nil).Once()

	st, err := s.client.ContainerStats(context.Background(), "ctr-1")
	require.NoError(s.T(), err)
	require.InDelta(s.T(), 40.0, st.CPUPercent, 0.01) // 200/1000 * 2 cpus * 100
	require.Equal(s.T(), uint64(800), st.MemUsage)    // 1000 - 200 inactive_file
	require.Equal(s.T(), uint64(4096), st.MemLimit)
}

func (s *ClientSuite) TestContainerStatsCgroupV1AndFallbacks() {
	// No online_cpus → percpu length; total_inactive_file subtracted.
	js := `{
		"cpu_stats":{"cpu_usage":{"total_usage":300,"percpu_usage":[1,2,3,4]},"system_cpu_usage":2000},
		"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000},
		"memory_stats":{"usage":1000,"limit":2048,"stats":{"total_inactive_file":100}}
	}`
	s.api.On("ContainerStats", mock.Anything, "ctr-1", false).Return(statsBody(js), nil).Once()
	st, err := s.client.ContainerStats(context.Background(), "ctr-1")
	require.NoError(s.T(), err)
	require.InDelta(s.T(), 80.0, st.CPUPercent, 0.01) // 200/1000 * 4 * 100
	require.Equal(s.T(), uint64(900), st.MemUsage)

	// Zero deltas and no reclaimable-cache key: cpu 0, mem untouched.
	js2 := `{"memory_stats":{"usage":500,"limit":1024,"stats":{"inactive_file":9999}}}`
	s.api.On("ContainerStats", mock.Anything, "ctr-2", false).Return(statsBody(js2), nil).Once()
	st2, err := s.client.ContainerStats(context.Background(), "ctr-2")
	require.NoError(s.T(), err)
	require.Zero(s.T(), st2.CPUPercent)
	require.Equal(s.T(), uint64(500), st2.MemUsage, "inactive_file larger than usage is ignored")
}

func (s *ClientSuite) TestContainerStatsErrors() {
	s.api.On("ContainerStats", mock.Anything, "ctr-1", false).Return(containertypes.StatsResponseReader{}, fmt.Errorf("boom")).Once()
	_, err := s.client.ContainerStats(context.Background(), "ctr-1")
	require.Error(s.T(), err)

	s.api.On("ContainerStats", mock.Anything, "ctr-1", false).Return(statsBody("not json"), nil).Once()
	_, err = s.client.ContainerStats(context.Background(), "ctr-1")
	require.ErrorContains(s.T(), err, "decoding container stats")
}

func (s *ClientSuite) TestProxyBuildArgs() {
	tests := []struct {
		name   string
		reload func() (*config.Config, error)
		env    map[string]string
		want   []string
	}{
		{
			name: "no reloader",
		},
		{
			name:   "reload error",
			reload: func() (*config.Config, error) { return nil, errors.New("bad config") },
		},
		{
			name:   "no proxy anywhere",
			reload: func() (*config.Config, error) { return &config.Config{}, nil },
		},
		{
			name: "config proxy rewritten for the build container",
			reload: func() (*config.Config, error) {
				return &config.Config{Proxies: config.ProxiesConfig{HTTPProxy: "http://127.0.0.1:3128", HTTPSProxy: "http://127.0.0.1:3129"}}, nil
			},
			want: []string{
				"HTTP_PROXY=http://host.docker.internal:3128",
				"http_proxy=http://host.docker.internal:3128",
				"HTTPS_PROXY=http://host.docker.internal:3129",
				"https_proxy=http://host.docker.internal:3129",
			},
		},
		{
			name:   "daemon environment fallback",
			reload: func() (*config.Config, error) { return &config.Config{}, nil },
			env:    map[string]string{"https_proxy": "http://corp:8080"},
			want: []string{
				"HTTPS_PROXY=http://corp:8080",
				"https_proxy=http://corp:8080",
			},
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			sys := new(testutil.MockSystem)
			// Specific keys first: testify returns the first matching expectation.
			for k, v := range tc.env {
				sys.On("Getenv", k).Return(v)
			}
			sys.On("Getenv", mock.Anything).Return("")
			s.client.sys = sys
			s.client.SetConfigReloader(tc.reload)

			args := s.client.proxyBuildArgs()

			if tc.want == nil {
				require.Empty(s.T(), args)
				return
			}
			require.Zero(s.T(), len(args)%2)
			var values []string
			for i := 0; i < len(args); i += 2 {
				require.Equal(s.T(), "--build-arg", args[i])
				values = append(values, args[i+1])
			}
			for _, w := range tc.want {
				require.Contains(s.T(), values, w)
			}
			// The bypass list rides along so build steps reach local hosts directly.
			require.Contains(s.T(), strings.Join(values, " "), "NO_PROXY=")
		})
	}
}
