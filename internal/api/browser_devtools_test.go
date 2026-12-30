package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/browser"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/testutil"
)

// devToolsFixture is channel ch-1 with a fake browser behind it.
type devToolsFixture struct {
	cdp     *testutil.FakeCDP
	mgr     *browser.CDPManager
	answers *sync.Map
}

// answer sets the result of a CDP method; an empty one by default.
func (f *devToolsFixture) answer(method string, result any) { f.answers.Store(method, result) }

func (f *devToolsFixture) last() testutil.CDPCall {
	calls := f.cdp.Calls()
	return calls[len(calls)-1]
}

// devToolsConfig gives ch-1 a project with browser.devtools on or off.
func (s *BrowserHandlerSuite) devToolsConfig(on bool) {
	store := new(MockChannelLister)
	store.On("GetChannel", mock.Anything, "ch-1").
		Return(&db.Channel{ChannelID: "ch-1", DirPath: s.T().TempDir()}, nil)
	s.srv = untrustedProjectLoads(NewServer(nil, nil, nil, store, nil, testLogger()))
	s.srv.browser.setProviders(s.browserMgr, s.srv.browser.hostProvider)
	s.srv.configs.load = func() (*config.Config, error) {
		return &config.Config{Browser: config.BrowserConfig{Enabled: true, DevTools: on}}, nil
	}
}

func (s *BrowserHandlerSuite) newDevToolsFixture() *devToolsFixture {
	s.devToolsConfig(true)
	f := &devToolsFixture{answers: &sync.Map{}}
	f.answer("Target.attachToTarget", map[string]any{"sessionId": "S1"})
	f.answer("Runtime.evaluate", map[string]any{"result": map[string]any{"value": "https://example.com"}})
	f.cdp = testutil.NewFakeCDP(func(c testutil.CDPCall) any {
		if v, ok := f.answers.Load(c.Method); ok {
			if fn, ok := v.(func() any); ok {
				return fn()
			}
			return v
		}
		return map[string]any{}
	})
	s.T().Cleanup(f.cdp.Close)

	client := new(mockCDPSession)
	client.On("TargetID").Return("tab-1").Maybe()
	client.On("SwitchTarget", mock.Anything).Return(nil).Maybe()
	client.On("ListTabs", mock.Anything).Return([]browser.TabInfo{{TargetID: "tab-1"}}, nil).Maybe()
	client.On("EnableConsoleCapture", mock.Anything, mock.Anything).Return(nil).Maybe()
	client.On("EnableNetworkCapture", mock.Anything, mock.Anything).Return(nil).Maybe()
	f.mgr = browser.NewCDPManager(f.cdp.Endpoint(), browser.CDPManagerConfig{DiscoverExisting: true, MaxRetries: 1}, slog.Default())
	browser.SetCDPFactoryForTest(f.mgr, func(context.Context, string, *slog.Logger, ...browser.CDPOption) (browser.CDPSession, error) {
		return client, nil
	})
	require.NoError(s.T(), f.mgr.Connect(context.Background()))
	s.srv.browser.cdpManagersMu.Lock()
	s.srv.browser.cdpManagers = map[string]*browser.CDPManager{"ch-1|docker": f.mgr}
	s.srv.browser.cdpManagersMu.Unlock()
	return f
}

func (s *BrowserHandlerSuite) devTool(action string, params map[string]any) browserActionResponse {
	return s.actionResp(browserActionRequest{ChannelID: "ch-1", Action: action, Params: params})
}

func (s *BrowserHandlerSuite) TestDevToolsOff() {
	s.devToolsConfig(false)
	for action := range devToolsActions {
		require.Equal(s.T(), errDevToolsOff, s.devTool(action, nil).Error, action)
	}
	require.Equal(s.T(), errDevToolsOff, s.devTool("navigate", map[string]any{"url": "chrome://net-export"}).Error)
}

func (s *BrowserHandlerSuite) TestDevToolsHandlerFor() {
	for url, special := range map[string]bool{
		"chrome://net-export": true, "chrome://net-internals/#dns": true, "chrome://inspect": true,
		"chrome://settings": false, "https://inspect": false, "://": false,
	} {
		got := devToolsHandlerFor(browserActionRequest{Action: "navigate", Params: map[string]any{"url": url}})
		require.Equal(s.T(), special, got != nil, url)
	}
	require.Nil(s.T(), devToolsHandlerFor(browserActionRequest{Action: "screenshot"}))
}

func (s *BrowserHandlerSuite) TestDevToolsNoConnection() {
	req := browserActionRequest{ChannelID: "ch-1", Action: "cdp_events"}
	require.Contains(s.T(), s.srv.browser.runDevTools(req, (*browserService).devToolsEvents).Error, "isn't running")

	client := new(mockCDPSession)
	client.On("TargetID").Return("tab-1").Maybe()
	s.newSyncTestManager("ch-1", client) // as the user's own Chrome
	require.Equal(s.T(), browser.ErrDevToolsHost.Error(), s.srv.browser.runDevTools(req, (*browserService).devToolsEvents).Error)
}

func (s *BrowserHandlerSuite) TestDevToolsNavigate() {
	f := s.newDevToolsFixture()
	resp := s.devTool("navigate", map[string]any{"url": "chrome://net-export"})
	require.Equal(s.T(), "Navigated to chrome://net-export", resp.Result)
	require.Equal(s.T(), "Page.navigate", f.last().Method)
	f.answer("Page.navigate", errors.New("boom"))
	require.Contains(s.T(), s.devTool("navigate", map[string]any{"url": "chrome://inspect"}).Error, "boom")
}

func (s *BrowserHandlerSuite) TestDevToolsCookies() {
	f := s.newDevToolsFixture()
	f.answer("Storage.getCookies", map[string]any{"cookies": []any{
		map[string]any{"name": "sid", "value": "a&b", "domain": "example.com", "httpOnly": true, "expires": 1767225600},
		map[string]any{"name": "tmp", "domain": "example.com", "expires": -1, "session": true}}})
	resp := s.devTool("get_cookies", map[string]any{"domain": "example.com"})
	require.Empty(s.T(), resp.Error)
	require.Contains(s.T(), resp.Result, `"value": "a&b"`)
	require.Contains(s.T(), resp.Result, `"httpOnly": true`)
	require.Equal(s.T(), 1, strings.Count(resp.Result, "expiresAt"))
	require.Contains(s.T(), resp.Result, `"expiresAt": "2026-01-01T00:00:00Z"`)
	require.Equal(s.T(), "No cookies match", s.devTool("get_cookies", map[string]any{"name": "nope"}).Result)
	f.answer("Storage.getCookies", errors.New("boom"))
	require.Contains(s.T(), s.devTool("get_cookies", nil).Error, "boom")

	require.Equal(s.T(), "cookies is required", s.devTool("set_cookies", nil).Error)
	set := map[string]any{"cookies": []any{map[string]any{"name": "a", "value": "b", "domain": "example.com"}}}
	require.Equal(s.T(), "Set 1 cookie(s)", s.devTool("set_cookies", set).Result)
	require.Equal(s.T(), set, f.last().Params)
	f.answer("Storage.setCookies", errors.New("invalid"))
	require.Contains(s.T(), s.devTool("set_cookies", set).Error, "invalid")
}

func (s *BrowserHandlerSuite) TestDevToolsNetworkLog() {
	f := s.newDevToolsFixture()
	op := func(op string, more ...any) browserActionResponse {
		params := map[string]any{"op": op}
		for i := 0; i < len(more); i += 2 {
			params[more[i].(string)] = more[i+1]
		}
		return s.devTool("network_log", params)
	}
	require.Contains(s.T(), op("nope").Error, "unknown op")
	require.Contains(s.T(), op("read").Error, "isn't running")
	require.Contains(s.T(), op("stop").Error, "isn't running")
	f.answer("Target.setAutoAttach", errors.New("refused"))
	require.Contains(s.T(), op("start").Error, "refused")
	f.answers.Delete("Target.setAutoAttach")
	require.Contains(s.T(), op("start").Result, "Recording")
	require.Equal(s.T(), "No requests match", op("read").Result)

	f.cdp.Emit("", "Target.attachedToTarget", map[string]any{"sessionId": "N1", "targetInfo": map[string]any{"targetId": "tab-1", "type": "page"}})
	f.cdp.Emit("N1", "Network.requestWillBeSent", map[string]any{"requestId": "1", "request": map[string]any{"url": "https://example.com/", "method": "GET"}})
	require.Eventually(s.T(), func() bool { return strings.Contains(op("read").Result, "#1 ") }, 5*time.Second, 5*time.Millisecond)

	f.answer("Network.getResponseBody", map[string]any{"body": "hello"})
	require.Equal(s.T(), "hello", op("body", "id", 1).Result)
	require.Contains(s.T(), op("body", "id", 9).Error, "no request 9")
	require.Contains(s.T(), op("stop").Result, "Stopped")
}

func (s *BrowserHandlerSuite) TestFormatNetworkLog() {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := formatNetworkLog([]browser.NetworkEntry{
		{ID: 1, Time: at, Source: "page", Method: "GET", URL: "https://x/", Type: "Document", Status: 200, StatusText: "OK",
			RequestHeaders: map[string]string{"b": "2", "a": "1"}, ResponseHeaders: map[string]string{"set-cookie": "x=1\ny=2"}},
		{ID: 2, Time: at, Source: "worker", Error: "net::ERR_FAILED"},
		{ID: 3, Time: at, Source: "page", Method: "GET", URL: "https://y/"},
	})
	require.Equal(s.T(), `#1 [03:04:05.000] GET https://x/ (Document from page)
  > a: 1
  > b: 2
  < 200 OK
  < set-cookie: x=1
  < set-cookie: y=2
#2 [03:04:05.000] ? (started before the log) (Other from worker) failed: net::ERR_FAILED
#3 [03:04:05.000] GET https://y/ (Other from page) no response yet
`, got)
}

func (s *BrowserHandlerSuite) TestFormatBody() {
	require.Equal(s.T(), "(empty body)", formatBody(nil))
	require.Equal(s.T(), "(binary body, 2 bytes)", formatBody([]byte{0xff, 0}))
	// The cut falls inside a two-byte letter, which is dropped.
	long := "x" + strings.Repeat("é", maxResponseBody)
	require.Equal(s.T(), long[:maxResponseBody-1]+"\n... (cut, 200001 bytes in all)", formatBody([]byte(long)))
}

func (s *BrowserHandlerSuite) TestDevToolsNetExport() {
	f := s.newDevToolsFixture()
	op := func(op string) browserActionResponse {
		return s.devTool("net_export", map[string]any{"op": op})
	}
	require.Contains(s.T(), op("nope").Error, "unknown op")
	require.Contains(s.T(), op("stop").Error, "no NetLog")
	f.answer("Tracing.end", func() any {
		f.cdp.Emit("", "Tracing.dataCollected", map[string]any{"value": []any{map[string]any{"cat": "netlog"}}})
		f.cdp.Emit("", "Tracing.tracingComplete", nil)
		return map[string]any{}
	})
	require.Contains(s.T(), op("start").Result, "Recording")
	require.Contains(s.T(), op("start").Error, "already")

	s.srv.browser.loopDir = ""
	require.Contains(s.T(), op("stop").Error, "no downloads dir")

	s.srv.browser.loopDir = s.T().TempDir()
	require.Empty(s.T(), op("start").Error)
	require.Contains(s.T(), op("stop").Error, "opening the downloads dir")

	dir := container.DownloadsDir(s.srv.browser.loopDir, "ch-1")
	require.NoError(s.T(), os.MkdirAll(dir, 0o755))
	require.Empty(s.T(), op("start").Error)
	resp := op("stop")
	require.Empty(s.T(), resp.Error)
	_, path, ok := strings.Cut(resp.Result, "Saved 1 NetLog events to ")
	require.True(s.T(), ok, resp.Result)
	require.Equal(s.T(), dir, filepath.Dir(path))
	data, err := os.ReadFile(path)
	require.NoError(s.T(), err)
	require.JSONEq(s.T(), `{"traceEvents":[{"cat":"netlog"}]}`, string(data))

	_, err = s.srv.browser.saveToDownloads("ch-1", "missing/x.json", nil)
	require.Error(s.T(), err)
}

func (s *BrowserHandlerSuite) TestDevToolsSend() {
	f := s.newDevToolsFixture()
	f.answer("Test.echo", map[string]any{"a": "<b>"})
	for target, session := range map[string]string{"": "S1", "browser": "", "tab-9": "S1"} {
		resp := s.devTool("cdp_send", map[string]any{"method": "Test.echo", "target": target, "params": map[string]any{"x": 1}})
		require.JSONEq(s.T(), `{"a":"<b>"}`, resp.Result)
		require.Equal(s.T(), session, f.last().SessionID)
		require.Equal(s.T(), map[string]any{"x": float64(1)}, f.last().Params)
	}
	require.Equal(s.T(), "method is required", s.devTool("cdp_send", nil).Error)
	f.answer("Test.echo", errors.New("boom"))
	require.Contains(s.T(), s.devTool("cdp_send", map[string]any{"method": "Test.echo"}).Error, "boom")

	s.srv.browser.carriesOwnerToken = func(u string) bool { return strings.Contains(u, "token=") }
	require.Equal(s.T(), errOwnerLink, s.devTool("cdp_send", map[string]any{
		"method": "Page.navigate", "params": map[string]any{"url": "http://x/#token=1"}}).Error)
}

func (s *BrowserHandlerSuite) TestDevToolsEvents() {
	f := s.newDevToolsFixture()
	require.Contains(s.T(), s.devTool("cdp_events", nil).Result, "No events")
	require.Contains(s.T(), s.devTool("cdp_events", map[string]any{"pattern": "("}).Error, "invalid pattern")
	f.cdp.Emit("S1", "Page.loaded", map[string]any{"n": 1})
	require.Eventually(s.T(), func() bool {
		return strings.HasSuffix(s.devTool("cdp_events", nil).Result, "] Page.loaded {\"n\":1}\n")
	}, 5*time.Second, 5*time.Millisecond)
}

func (s *BrowserHandlerSuite) TestDevToolsStorage() {
	boom := errors.New("Frame not found for the given storage id")
	db := map[string]any{"database": "shop", "store": "items"}
	tests := []struct {
		area, op string
		params   map[string]any
		answers  map[string]any
		want     string // JSON when it starts with { or [
		err      string
	}{
		{area: "nope", op: "get", err: `unknown area "nope"`},
		{area: "local", op: "nope", err: `unknown op "nope"`},
		{area: "local", op: "get", want: `{"k":"v"}`},
		{area: "session", op: "get", params: map[string]any{"key": "k"}, want: "v"},
		{area: "local", op: "get", params: map[string]any{"key": "x"}, err: `no key "x"`},
		{area: "local", op: "get", answers: map[string]any{"DOMStorage.getDOMStorageItems": boom}, err: "is https://example.com open in the active tab?"},
		{area: "local", op: "set", err: "key is required"},
		{area: "local", op: "set", params: map[string]any{"key": "k", "value": "v"}, want: "Set k"},
		{area: "local", op: "remove", params: map[string]any{"key": "k"}, want: "Removed k"},
		{area: "local", op: "clear", want: "Cleared"},
		{area: "local", op: "get", answers: map[string]any{"Runtime.evaluate": errors.New("crashed")}, err: "crashed"},
		{area: "local", op: "get", params: map[string]any{"origin": "https://other.example"}, want: `{"k":"v"}`},
		{area: "indexeddb", op: "get", want: "No databases"},
		{area: "indexeddb", op: "get", answers: map[string]any{
			"IndexedDB.requestDatabaseNames": map[string]any{"databaseNames": []string{"shop"}},
			"IndexedDB.requestDatabase":      map[string]any{"databaseWithObjectStores": map[string]any{"name": "shop", "version": 1, "objectStores": []any{}}},
		}, want: `[{"name":"shop","version":1,"objectStores":[]}]`},
		{area: "indexeddb", op: "get", answers: map[string]any{"IndexedDB.requestDatabaseNames": boom}, err: "open in the active tab?"},
		{area: "indexeddb", op: "set", err: "write records with evaluate"},
		{area: "indexeddb", op: "get", params: map[string]any{"database": "shop"}, err: "database and store are required"},
		{area: "indexeddb", op: "clear", params: db, want: "Cleared"},
		{area: "indexeddb", op: "get", params: db, answers: map[string]any{"IndexedDB.requestData": map[string]any{
			"objectStoreDataEntries": []any{map[string]any{"primaryKey": map[string]any{"value": 1}, "value": map[string]any{"value": "x"}}}}},
			want: `{"has_more":false,"records":[{"key":1,"value":"x"}]}`},
		{area: "indexeddb", op: "get", params: db, answers: map[string]any{"IndexedDB.requestData": errors.New("no store")}, err: "no store"},
	}
	for _, tt := range tests {
		s.Run(tt.area+" "+tt.op, func() {
			s.SetupTest()
			f := s.newDevToolsFixture()
			f.answer("DOMStorage.getDOMStorageItems", map[string]any{"entries": [][]string{{"k", "v"}}})
			for method, a := range tt.answers {
				f.answer(method, a)
			}
			params := map[string]any{"area": tt.area, "op": tt.op}
			for k, v := range tt.params {
				params[k] = v
			}
			resp := s.devTool("storage", params)
			if tt.err != "" {
				require.Contains(s.T(), resp.Error, tt.err)
				return
			}
			require.Empty(s.T(), resp.Error)
			if json.Valid([]byte(tt.want)) {
				require.JSONEq(s.T(), tt.want, resp.Result)
				return
			}
			require.Equal(s.T(), tt.want, resp.Result)
		})
	}
}
