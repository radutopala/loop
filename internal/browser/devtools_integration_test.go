//go:build integration

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	containertypes "github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// DevToolsIntegrationSuite runs the DevTools connection against a real
// sidecar.
type DevToolsIntegrationSuite struct {
	suite.Suite
	api       *dockerclient.Client
	provider  *DockerProvider
	channelID string
	client    *CDPClient
}

func TestDevToolsIntegration(t *testing.T) {
	suite.Run(t, new(DevToolsIntegrationSuite))
}

func (s *DevToolsIntegrationSuite) SetupSuite() {
	api, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	require.NoError(s.T(), err)
	s.api = api
	s.provider = NewDockerProvider(api, DockerProviderConfig{Image: "loop-chrome:latest", Screen: "1280,800"}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	s.channelID = fmt.Sprintf("devtools-it-%d", time.Now().UnixNano())
	require.NoError(s.T(), s.provider.EnsureBrowser(context.Background(), s.channelID, ""))
	s.client = dialCDP(s.T(), s.provider.GetCDPEndpoint(s.channelID))
}

func (s *DevToolsIntegrationSuite) TearDownSuite() {
	ctx := context.Background()
	if s.client != nil {
		s.client.Close()
	}
	if containerID, _ := s.provider.StopBrowser(ctx, s.channelID); containerID != "" {
		_ = s.api.ContainerRemove(ctx, containerID, containertypes.RemoveOptions{Force: true})
	}
	_ = s.api.Close()
}

// TestDevTools drives the DevTools connection against a site that sets an
// HttpOnly cookie on its login response and redirects.
func (s *DevToolsIntegrationSuite) TestDevTools() {
	t, ctx := s.T(), context.Background()
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", "sid=secret; HttpOnly; Path=/; Max-Age=3600; SameSite=Lax")
		w.Header().Add("Set-Cookie", "theme=dark; Path=/")
		w.Header().Set("Secure-Session-Registration", `(ES256);path="/register";challenge="c1"`)
		w.Header().Set("Location", "/home")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/home", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>home</title><script>localStorage.setItem("a","1");window.ready=new Promise(done=>{
			const open=indexedDB.open("shop",1);
			open.onupgradeneeded=()=>open.result.createObjectStore("items").put({price:5},"k");
			open.onsuccess=()=>{open.result.close();done("ready")}})</script>`)
	})
	srv, base := startPageServer(t, mux)
	defer srv.Close()

	d, err := DialDevTools(ctx, s.provider.GetCDPEndpoint(s.channelID), slog.Default())
	require.NoError(t, err)
	tab := s.client.TargetID()

	require.NoError(t, d.StartNetworkLog(ctx))
	require.NoError(t, d.StartNetTrace(ctx))
	require.NoError(t, d.Navigate(ctx, tab, base+"/login"))
	got, err := s.client.EvaluateJS(ctx, "window.ready")
	require.NoError(t, err)
	require.Equal(t, "ready", got, "evaluate awaits the promise")
	require.NoError(t, d.Send(ctx, tab, "Runtime.evaluate",
		map[string]any{"expression": "fetch('/home').then(r => r.text())", "awaitPromise": true}, nil))

	// Every hop, once, with the headers as they were on the wire.
	var log []NetworkEntry
	require.Eventually(t, func() bool {
		log, err = d.ReadNetworkLog(base+"/(login|home)", "", 0, false)
		return err == nil && len(log) >= 3 && log[2].Status == 200
	}, 5*time.Second, 50*time.Millisecond)
	require.Len(t, log, 3)
	login, home := log[0], log[1]
	require.Equal(t, base+"/login", login.URL)
	require.Equal(t, http.StatusFound, login.Status)
	require.Equal(t, "page", login.Source)
	require.Contains(t, login.ResponseHeaders["Set-Cookie"], "sid=secret; HttpOnly")
	require.Contains(t, login.ResponseHeaders["Set-Cookie"], "\ntheme=dark")
	require.Contains(t, login.ResponseHeaders["Secure-Session-Registration"], "challenge")
	require.Equal(t, base+"/home", home.URL)
	require.Contains(t, home.RequestHeaders["Cookie"], "sid=secret")
	body, err := d.ResponseBody(ctx, log[2].ID)
	require.NoError(t, err)
	require.Contains(t, string(body), "<title>home</title>")

	trace, events, err := d.StopNetTrace(ctx)
	require.NoError(t, err)
	require.Positive(t, events)
	require.True(t, json.Valid(trace))
	require.Contains(t, string(trace), "/login")
	require.NoError(t, d.StopNetworkLog(ctx))

	cookies, err := d.Cookies(ctx, tab, CookieFilter{URL: base, Name: "sid"})
	require.NoError(t, err)
	require.Len(t, cookies, 1)
	require.Equal(t, "secret", cookies[0].Value)
	require.True(t, cookies[0].HTTPOnly)
	require.InDelta(t, time.Now().Add(time.Hour).Unix(), cookies[0].Expires, 60)
	require.NoError(t, d.SetRawCookies(ctx, []any{map[string]any{"name": "mine", "value": "v", "url": base, "httpOnly": true}}))
	cookies, err = d.Cookies(ctx, tab, CookieFilter{Name: "mine"})
	require.NoError(t, err)
	require.Len(t, cookies, 1)

	origin, err := d.Origin(ctx, tab)
	require.NoError(t, err)
	require.Equal(t, base, origin)
	local := WebStorage{Origin: origin, Local: true}
	require.NoError(t, d.SetStorageItem(ctx, tab, local, "b", "2"))
	require.NoError(t, d.RemoveStorageItem(ctx, tab, local, "a"))
	items, err := d.StorageItems(ctx, tab, local)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"b": "2"}, items)
	require.NoError(t, d.ClearStorage(ctx, tab, local))

	dbs, err := d.IndexedDatabases(ctx, tab, origin)
	require.NoError(t, err)
	require.Len(t, dbs, 1)
	require.Contains(t, string(dbs[0].Stores), "items")
	records, more, err := d.IndexedRecords(ctx, tab, origin, "shop", "items", 0, 10)
	require.NoError(t, err)
	require.False(t, more)
	require.Len(t, records, 1)
	require.JSONEq(t, `"k"`, string(records[0].Key))
	require.JSONEq(t, `{"price":5}`, string(records[0].Value))
	require.NoError(t, d.ClearIndexedStore(ctx, tab, origin, "shop", "items"))

	// An event of a domain enabled by hand, and a page Navigate refuses.
	require.NoError(t, d.Send(ctx, tab, "Page.enable", nil, nil))
	for _, page := range []string{"chrome://net-export", "chrome://net-internals", "chrome://inspect"} {
		require.NoError(t, d.Navigate(ctx, tab, page), page)
	}
	require.Eventually(t, func() bool {
		seen, err := d.ReadEvents("Page.frameNavigated", 0, false)
		return err == nil && len(seen) > 0
	}, 5*time.Second, 50*time.Millisecond)

	d.Close()
	tabs, err := s.client.ListTabs(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, tabs, "closing the connection leaves the tabs open")
}
