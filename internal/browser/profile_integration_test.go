//go:build integration

package browser

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	containertypes "github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// ProfileIntegrationSuite proves the thing unit tests cannot: that a login
// really does outlive the sidecar. A cookie is set, the container is destroyed,
// a fresh one is built on the same named volume, and the cookie is still there
// — then RemoveProfile wipes it.
type ProfileIntegrationSuite struct {
	suite.Suite
	api       *dockerclient.Client
	provider  *DockerProvider
	testURL   string
	channelID string
}

func TestProfileIntegration(t *testing.T) {
	suite.Run(t, new(ProfileIntegrationSuite))
}

func (s *ProfileIntegrationSuite) SetupSuite() {
	api, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	require.NoError(s.T(), err)
	s.api = api

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	s.provider = NewDockerProvider(api, DockerProviderConfig{Image: "loop-chrome:latest", Screen: "1280,800", PersistProfile: true}, logger)
	s.channelID = fmt.Sprintf("profile-it-%d", time.Now().UnixNano())

	// document.cookie needs a real http origin — about:blank and data: URLs are
	// opaque. Chrome's own DevTools HTTP endpoint is one, and it is reachable
	// from inside the sidecar without any host networking.
	s.testURL = fmt.Sprintf("http://127.0.0.1:%d/json/version", CDPPort)
}

func (s *ProfileIntegrationSuite) TearDownSuite() {
	if s.provider != nil {
		// The container must go before the volume: a stopped container still
		// holds a reference, and force does not override that.
		s.tearDownSidecar()
		_ = s.provider.RemoveProfile(context.Background(), s.channelID)
	}
	if s.api != nil {
		_ = s.api.Close()
	}
}

// tearDownSidecar stops and removes the container so the volume is detached —
// Docker refuses to remove a volume that is still in use.
func (s *ProfileIntegrationSuite) tearDownSidecar() {
	ctx := context.Background()

	// Mirror CDPManager.Close and let Chrome shut itself down first. Stopping
	// the container skips its profile flush, so a cookie set seconds earlier
	// would never reach the volume and this suite would be testing the flush
	// timer rather than the volume.
	if _, ok := s.provider.GetContainerID(s.channelID); ok {
		client := dialCDP(s.T(), s.provider.GetCDPEndpoint(s.channelID))
		require.NoError(s.T(), client.CloseBrowser(ctx))
		client.Close()
	}

	containerID, _ := s.provider.StopBrowser(ctx, s.channelID)
	if containerID != "" {
		_ = s.api.ContainerRemove(ctx, containerID, containertypes.RemoveOptions{Force: true})
	}
}

// cookieRoundTrip brings up a sidecar, runs js against the test page and
// returns its result as a string, then tears the sidecar back down.
func (s *ProfileIntegrationSuite) cookieRoundTrip(js string) string {
	ctx := context.Background()
	require.NoError(s.T(), s.provider.EnsureBrowser(ctx, s.channelID, ""))

	client := dialCDP(s.T(), s.provider.GetCDPEndpoint(s.channelID))
	defer client.Close()

	require.NoError(s.T(), client.Navigate(ctx, s.testURL))
	time.Sleep(500 * time.Millisecond)

	out, err := client.EvaluateJS(ctx, js)
	require.NoError(s.T(), err)
	return out
}

func (s *ProfileIntegrationSuite) TestProfileSurvivesContainerRemoval() {
	// 1. Set a cookie, then destroy the container it lives in.
	s.cookieRoundTrip(`document.cookie = "loopprofile=kept; max-age=3600; path=/"; document.cookie`)
	s.tearDownSidecar()

	// 2. A brand new container on the same named volume still has it.
	require.Contains(s.T(), s.cookieRoundTrip(`document.cookie`), "loopprofile=kept")
	s.tearDownSidecar()

	// 3. Resetting the profile wipes it.
	require.NoError(s.T(), s.provider.RemoveProfile(context.Background(), s.channelID))
	require.NotContains(s.T(), s.cookieRoundTrip(`document.cookie`), "loopprofile=kept")
}

// TestImportedCookieSurvivesContainerRemoval pairs the cookie import with the
// persistent profile, which is the whole reason the import is a one-shot
// action rather than something the agent redoes every session. Cookies go in
// over CDP, the container is destroyed, and a fresh one still has them.
func (s *ProfileIntegrationSuite) TestImportedCookieSurvivesContainerRemoval() {
	ctx := context.Background()
	require.NoError(s.T(), s.provider.EnsureBrowser(ctx, s.channelID, ""))

	client := dialCDP(s.T(), s.provider.GetCDPEndpoint(s.channelID))
	require.NoError(s.T(), client.SetCookies(ctx, []Cookie{{
		Domain:  "127.0.0.1",
		Name:    "loopimported",
		Value:   "from-host-browser",
		Path:    "/",
		Expires: time.Now().Add(time.Hour).Unix(),
	}}))
	client.Close()

	// Storage.setCookies is browser-wide, so no navigation was needed to put
	// it there — but the page has to be loaded to read it back.
	require.Contains(s.T(), s.cookieRoundTrip(`document.cookie`), "loopimported=from-host-browser")
	s.tearDownSidecar()

	require.Contains(s.T(), s.cookieRoundTrip(`document.cookie`), "loopimported=from-host-browser")
	s.tearDownSidecar()
}

// TestCloseBrowserAfterFirstTabClosed covers a client whose own tab is gone:
// Chrome must still be asked to quit, and still write the profile out.
func (s *ProfileIntegrationSuite) TestCloseBrowserAfterFirstTabClosed() {
	ctx := context.Background()
	require.NoError(s.T(), s.provider.EnsureBrowser(ctx, s.channelID, ""))

	client := dialCDP(s.T(), s.provider.GetCDPEndpoint(s.channelID))
	require.NoError(s.T(), client.SetCookies(ctx, []Cookie{{
		Domain:  "127.0.0.1",
		Name:    "looptabclosed",
		Value:   "kept",
		Path:    "/",
		Expires: time.Now().Add(time.Hour).Unix(),
	}}))
	_, err := client.NewTab(ctx, "about:blank")
	require.NoError(s.T(), err)
	require.NoError(s.T(), client.CloseTab(ctx, client.TargetID()))
	time.Sleep(500 * time.Millisecond)

	done := make(chan error, 1)
	go func() { done <- client.CloseBrowser(ctx) }()
	select {
	case err := <-done:
		require.NoError(s.T(), err)
	case <-time.After(15 * time.Second):
		require.Fail(s.T(), "CloseBrowser did not return")
	}
	client.Close()

	containerID, _ := s.provider.StopBrowser(ctx, s.channelID)
	require.NotEmpty(s.T(), containerID)
	require.NoError(s.T(), s.api.ContainerRemove(ctx, containerID, containertypes.RemoveOptions{Force: true}))

	require.Contains(s.T(), s.cookieRoundTrip(`document.cookie`), "looptabclosed=kept")
	s.tearDownSidecar()
}
