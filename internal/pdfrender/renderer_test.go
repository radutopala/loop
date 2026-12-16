package pdfrender

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type mockDocker struct{ mock.Mock }

func (m *mockDocker) ContainerCreate(ctx context.Context, config *containertypes.Config, hostConfig *containertypes.HostConfig, networkingConfig *network.NetworkingConfig, platform *ocispec.Platform, name string) (containertypes.CreateResponse, error) {
	args := m.Called(ctx, config, hostConfig, networkingConfig, platform, name)
	return args.Get(0).(containertypes.CreateResponse), args.Error(1)
}

func (m *mockDocker) ContainerStart(ctx context.Context, id string, options containertypes.StartOptions) error {
	return m.Called(ctx, id, options).Error(0)
}

func (m *mockDocker) ContainerRemove(ctx context.Context, id string, options containertypes.RemoveOptions) error {
	return m.Called(ctx, id, options).Error(0)
}

func (m *mockDocker) ContainerInspect(ctx context.Context, id string) (containertypes.InspectResponse, error) {
	args := m.Called(ctx, id)
	return args.Get(0).(containertypes.InspectResponse), args.Error(1)
}

type mockGate struct{ mock.Mock }

func (m *mockGate) WaitBuilds(ctx context.Context, images []string, onWait func(string)) error {
	args := m.Called(ctx, images, onWait)
	if args.Bool(1) {
		onWait(images[0])
	}
	return args.Error(0)
}

func inspect(running bool, hostPort string, bridgeIP string) containertypes.InspectResponse {
	resp := containertypes.InspectResponse{
		ContainerJSONBase: &containertypes.ContainerJSONBase{State: &containertypes.State{Running: running}},
		NetworkSettings: &containertypes.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{},
		},
	}
	if hostPort != "" {
		resp.NetworkSettings.Ports = nat.PortMap{cdpPort: {{HostIP: "127.0.0.1", HostPort: hostPort}}}
	}
	if bridgeIP != "" {
		resp.NetworkSettings.Networks["bridge"] = &network.EndpointSettings{IPAddress: bridgeIP}
	}
	return resp
}

var forceRemove = containertypes.RemoveOptions{Force: true}

type RendererSuite struct {
	suite.Suite
	docker  *mockDocker
	gate    *mockGate
	r       *Renderer
	browser *fakeBrowser
	clock   time.Time
	ready   []bool
	logs    *bytes.Buffer
}

func TestRendererSuite(t *testing.T) {
	suite.Run(t, new(RendererSuite))
}

func (s *RendererSuite) SetupTest() {
	s.docker = new(mockDocker)
	s.gate = new(mockGate)
	s.logs = &bytes.Buffer{}
	s.r = New(s.docker, "loop-chrome:latest", s.gate, slog.New(slog.NewTextHandler(s.logs, nil)))
	s.r.inContainer = false
	s.browser = newFakeBrowser()
	ps := &PrintSuite{}
	ps.SetT(s.T())
	ps.SetupTest()
	ps.browser = s.browser
	s.r.chrome = ps.chrome
	s.clock = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	s.r.now = func() time.Time { return s.clock }
	s.ready = nil
	s.r.ready = func(context.Context, string) bool {
		if len(s.ready) == 0 {
			return true
		}
		ok := s.ready[0]
		s.ready = s.ready[1:]
		return ok
	}
	s.r.pollDelay = time.Millisecond
}

func (s *RendererSuite) TearDownTest() {
	s.docker.AssertExpectations(s.T())
	s.gate.AssertExpectations(s.T())
}

// expectStart expects the sidecar to be created as c1 and come up.
func (s *RendererSuite) expectStart() {
	s.docker.On("ContainerRemove", mock.Anything, containerName, forceRemove).Return(errors.New("no such container")).Once()
	s.gate.On("WaitBuilds", mock.Anything, []string{"loop-chrome:latest"}, mock.Anything).Return(nil, false).Once()
	s.docker.On("ContainerCreate", mock.Anything, mock.MatchedBy(func(c *containertypes.Config) bool {
		_, exposed := c.ExposedPorts[cdpPort]
		return c.Image == "loop-chrome:latest" && exposed && c.Labels[containerName] == "1" &&
			strings.Contains(strings.Join(c.Cmd, " "), "--proxy-server=http://127.0.0.1:9")
	}), mock.MatchedBy(func(h *containertypes.HostConfig) bool {
		b := h.PortBindings[cdpPort]
		return len(b) == 1 && b[0].HostIP == "127.0.0.1" && h.Resources.Memory == memoryLimit
	}), (*network.NetworkingConfig)(nil), (*ocispec.Platform)(nil), containerName).
		Return(containertypes.CreateResponse{ID: "c1"}, nil).Once()
	s.docker.On("ContainerStart", mock.Anything, "c1", containertypes.StartOptions{}).Return(nil).Once()
	s.docker.On("ContainerInspect", mock.Anything, "c1").Return(inspect(true, "50001", ""), nil).Once()
}

func (s *RendererSuite) TestRenderStartsThenReuses() {
	s.expectStart()
	var out bytes.Buffer
	s.Require().NoError(s.r.Render(context.Background(), "notes", "<p>x</p>", &out))
	s.Require().Equal("%PDF-1.4", out.String())
	s.Require().Equal(s.clock, s.r.lastUsed)
	s.Require().Zero(s.r.active)
	s.Require().Contains(s.browser.params["Page.setDocumentContent"].(*page.SetDocumentContentParams).HTML, "<title>notes</title>")

	// Second export: the running sidecar is reused.
	s.browser.replies = newFakeBrowser().replies
	s.docker.On("ContainerInspect", mock.Anything, "c1").Return(inspect(true, "50001", ""), nil).Once()
	s.Require().NoError(s.r.Render(context.Background(), "notes", "", &bytes.Buffer{}))
}

func (s *RendererSuite) TestRenderRestartsDeadSidecar() {
	s.r.containerID, s.r.addr = "old", "127.0.0.1:1"
	s.docker.On("ContainerInspect", mock.Anything, "old").Return(containertypes.InspectResponse{}, errors.New("gone")).Once()
	s.expectStart()
	s.Require().NoError(s.r.Render(context.Background(), "t", "", &bytes.Buffer{}))
	s.Require().Equal("c1", s.r.containerID)
	s.Require().Equal("127.0.0.1:50001", s.r.addr)
}

func (s *RendererSuite) TestRunningNeedsState() {
	s.docker.On("ContainerInspect", mock.Anything, "a").Return(containertypes.InspectResponse{}, nil).Once()
	s.docker.On("ContainerInspect", mock.Anything, "b").Return(containertypes.InspectResponse{ContainerJSONBase: &containertypes.ContainerJSONBase{}}, nil).Once()
	s.docker.On("ContainerInspect", mock.Anything, "c").Return(inspect(false, "", ""), nil).Once()
	s.Require().False(s.r.running(context.Background(), "a"))
	s.Require().False(s.r.running(context.Background(), "b"))
	s.Require().False(s.r.running(context.Background(), "c"))
}

func (s *RendererSuite) TestStartFailures() {
	cases := []struct {
		name  string
		setup func()
		want  string
		log   string
	}{
		{
			name: "image build",
			setup: func() {
				s.gate.On("WaitBuilds", mock.Anything, mock.Anything, mock.Anything).Return(errors.New("build failed"), true).Once()
			},
			want: "waiting for the image build: build failed",
			log:  "waiting for the image build before starting the PDF renderer",
		},
		{
			name: "create",
			setup: func() {
				s.gate.On("WaitBuilds", mock.Anything, mock.Anything, mock.Anything).Return(nil, false).Once()
				s.docker.On("ContainerCreate", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, containerName).
					Return(containertypes.CreateResponse{}, errors.New("no image")).Once()
			},
			want: "creating the PDF renderer: no image",
		},
		{
			name: "start",
			setup: func() {
				s.expectCreated()
				s.docker.On("ContainerStart", mock.Anything, "c1", mock.Anything).Return(errors.New("port taken")).Once()
				s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Once()
			},
			want: "starting the PDF renderer: port taken",
		},
		{
			name: "inspect",
			setup: func() {
				s.expectCreated()
				s.docker.On("ContainerStart", mock.Anything, "c1", mock.Anything).Return(nil).Once()
				s.docker.On("ContainerInspect", mock.Anything, "c1").Return(containertypes.InspectResponse{}, errors.New("gone")).Once()
				s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(errors.New("also gone")).Once()
			},
			want: "inspecting the PDF renderer: gone",
			log:  "also gone",
		},
		{
			name: "no network settings",
			setup: func() {
				s.expectCreated()
				s.docker.On("ContainerStart", mock.Anything, "c1", mock.Anything).Return(nil).Once()
				s.docker.On("ContainerInspect", mock.Anything, "c1").Return(containertypes.InspectResponse{}, nil).Once()
				s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Once()
			},
			want: "the PDF renderer has no network settings",
		},
		{
			name: "port not published",
			setup: func() {
				s.expectCreated()
				s.docker.On("ContainerStart", mock.Anything, "c1", mock.Anything).Return(nil).Once()
				s.docker.On("ContainerInspect", mock.Anything, "c1").Return(inspect(true, "", ""), nil).Once()
				s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Once()
			},
			want: "the PDF renderer's CDP port isn't published",
		},
		{
			name: "chrome never ready",
			setup: func() {
				s.expectCreated()
				s.docker.On("ContainerStart", mock.Anything, "c1", mock.Anything).Return(nil).Once()
				s.docker.On("ContainerInspect", mock.Anything, "c1").Return(inspect(true, "50001", ""), nil).Once()
				s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Once()
				s.r.ready = func(context.Context, string) bool { return false }
				s.r.startupWait = 5 * time.Millisecond
			},
			want: "the PDF renderer's Chrome didn't come up: context deadline exceeded",
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.docker.On("ContainerRemove", mock.Anything, containerName, forceRemove).Return(nil).Once()
			tc.setup()
			err := s.r.Render(context.Background(), "t", "", &bytes.Buffer{})
			s.Require().EqualError(err, tc.want)
			s.Require().Empty(s.r.containerID)
			s.Require().Zero(s.r.active)
			s.docker.AssertExpectations(s.T())
			s.gate.AssertExpectations(s.T())
			s.Require().Contains(s.logs.String(), tc.log)
		})
	}
}

func (s *RendererSuite) expectCreated() {
	s.gate.On("WaitBuilds", mock.Anything, mock.Anything, mock.Anything).Return(nil, false).Once()
	s.docker.On("ContainerCreate", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, containerName).
		Return(containertypes.CreateResponse{ID: "c1"}, nil).Once()
}

func (s *RendererSuite) TestWaitsForChrome() {
	s.ready = []bool{false, false, true}
	s.expectStart()
	s.Require().NoError(s.r.Render(context.Background(), "t", "", &bytes.Buffer{}))
	s.Require().Empty(s.ready)
}

func (s *RendererSuite) TestAddressInContainer() {
	s.r.inContainer = true
	cases := []struct {
		name string
		info containertypes.InspectResponse
		want string
	}{
		{name: "bridge address", info: inspect(true, "50001", "172.17.0.5"), want: "172.17.0.5:9222"},
		{name: "no bridge address", info: inspect(true, "50001", ""), want: "127.0.0.1:50001"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.docker.On("ContainerInspect", mock.Anything, "c1").Return(tc.info, nil).Once()
			addr, err := s.r.address(context.Background(), "c1")
			s.Require().NoError(err)
			s.Require().Equal(tc.want, addr)
		})
	}
}

func (s *RendererSuite) TestStopIdle() {
	s.r.containerID, s.r.lastUsed = "c1", s.clock

	// Not idle long enough.
	s.clock = s.clock.Add(IdleTimeout - time.Second)
	s.r.stopIdle(context.Background(), IdleTimeout)
	// An export in progress.
	s.clock = s.clock.Add(time.Hour)
	s.r.active = 1
	s.r.stopIdle(context.Background(), IdleTimeout)
	s.Require().Equal("c1", s.r.containerID)

	s.r.active = 0
	s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Once()
	s.r.stopIdle(context.Background(), IdleTimeout)
	s.Require().Empty(s.r.containerID)

	// Nothing running.
	s.r.stopIdle(context.Background(), IdleTimeout)
}

func (s *RendererSuite) TestRunIdleMonitor() {
	s.r.containerID = "c1"
	ctx, cancel := context.WithCancel(context.Background())
	s.docker.On("ContainerRemove", mock.Anything, "c1", forceRemove).Return(nil).Run(func(mock.Arguments) { cancel() }).Once()
	done := make(chan struct{})
	go func() {
		s.r.RunIdleMonitor(ctx, time.Millisecond, 0)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		s.Fail("idle monitor didn't stop")
	}
}

func (s *RendererSuite) TestStop() {
	s.r.Stop(context.Background())

	s.r.containerID = "c1"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.docker.On("ContainerRemove", mock.MatchedBy(func(ctx context.Context) bool { return ctx.Err() == nil }), "c1", forceRemove).Return(nil).Once()
	s.r.Stop(ctx)
	s.Require().Empty(s.r.containerID)
}

func (s *RendererSuite) TestRemoveOtherKeepsCurrent() {
	s.r.containerID = "c1"
	s.docker.On("ContainerRemove", mock.Anything, "c2", forceRemove).Return(nil).Once()
	s.r.remove(context.Background(), "c2")
	s.Require().Equal("c1", s.r.containerID)
}

func (s *RendererSuite) TestConcurrentRenders() {
	s.expectStart()
	s.docker.On("ContainerInspect", mock.Anything, "c1").Return(inspect(true, "50001", ""), nil)
	s.r.chrome.allocate = func(ctx context.Context, _ string, _ ...chromedp.RemoteAllocatorOption) (context.Context, context.CancelFunc) {
		return ctx, func() {}
	}
	s.r.chrome.run = func(context.Context, ...chromedp.Action) error { return nil }
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { s.NoError(s.r.Render(context.Background(), "t", "", io.Discard)) })
	}
	wg.Wait()
	s.Require().Zero(s.r.active)
}

func TestNewDefaults(t *testing.T) {
	r := New(nil, "img", nil, slog.Default())
	require.Equal(t, "img", r.image)
	require.Equal(t, 30*time.Second, r.startupWait)
	require.NotNil(t, r.ready)
	require.NotNil(t, r.now)
}

func TestCDPReady(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ok.Close()
	missing := httptest.NewServer(http.NotFoundHandler())
	missing.Close()
	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()

	cases := []struct {
		name string
		addr string
		want bool
	}{
		{name: "answers", addr: strings.TrimPrefix(ok.URL, "http://"), want: true},
		{name: "not chrome", addr: strings.TrimPrefix(notFound.URL, "http://"), want: false},
		{name: "refused", addr: strings.TrimPrefix(missing.URL, "http://"), want: false},
		{name: "bad address", addr: "%zz", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, cdpReady(context.Background(), tc.addr))
		})
	}
}
