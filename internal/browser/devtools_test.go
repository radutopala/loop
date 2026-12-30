package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/testutil"
)

type DevToolsSuite struct {
	suite.Suite
	ctx     context.Context
	cdp     *testutil.FakeCDP
	d       *DevTools
	answers *sync.Map
}

func TestDevToolsSuite(t *testing.T) {
	suite.Run(t, new(DevToolsSuite))
}

func (s *DevToolsSuite) SetupTest() {
	s.ctx = context.Background()
	answers := &sync.Map{}
	s.answers = answers
	s.answer("Target.attachToTarget", map[string]any{"sessionId": "S1"})
	s.cdp = testutil.NewFakeCDP(func(c testutil.CDPCall) any {
		v, _ := answers.Load(c.Method)
		switch a := v.(type) {
		case nil:
			return map[string]any{}
		case func(testutil.CDPCall) any:
			return a(c)
		default:
			return a
		}
	})
	var err error
	s.d, err = DialDevTools(s.ctx, s.cdp.Endpoint(), slog.New(slog.DiscardHandler))
	require.NoError(s.T(), err)
}

func (s *DevToolsSuite) TearDownTest() {
	s.d.Close()
	s.cdp.Close()
}

// answer sets a method's result, or a func(CDPCall) any that gives it. A
// method without one succeeds with an empty result.
func (s *DevToolsSuite) answer(method string, result any) { s.answers.Store(method, result) }

// sync returns once every event emitted before it has been handled.
func (s *DevToolsSuite) sync() {
	require.NoError(s.T(), s.d.Send(s.ctx, "", "Test.sync", nil, nil))
}

// sent returns the params of the last call to method.
func (s *DevToolsSuite) sent(method string) testutil.CDPCall {
	calls := s.cdp.Calls()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Method == method {
			return calls[i]
		}
	}
	s.T().Fatalf("%s was never sent", method)
	return testutil.CDPCall{}
}

func (s *DevToolsSuite) TestDialErrors() {
	serve := func(body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		s.T().Cleanup(srv.Close)
		return "ws" + strings.TrimPrefix(srv.URL, "http")
	}
	for name, endpoint := range map[string]string{
		"not a URL":       "://",
		"nothing there":   "ws://127.0.0.1:1",
		"not JSON":        serve("nope"),
		"a bad WS URL":    serve(`{"webSocketDebuggerUrl":"://"}`),
		"not a WebSocket": serve(`{"webSocketDebuggerUrl":"ws://x/devtools/browser/x"}`),
	} {
		s.Run(name, func() {
			_, err := DialDevTools(s.ctx, endpoint, slog.Default())
			require.Error(s.T(), err)
		})
	}
}

func (s *DevToolsSuite) TestSend() {
	s.answer("Page.navigate", map[string]any{"frameId": "F"})
	var res struct{ FrameID string }
	require.NoError(s.T(), s.d.Send(s.ctx, "tab-1", "Page.navigate", map[string]any{"url": "u"}, &res))
	require.Equal(s.T(), "F", res.FrameID)
	call := s.sent("Page.navigate")
	require.Equal(s.T(), "S1", call.SessionID)
	require.Equal(s.T(), map[string]any{"url": "u"}, call.Params)

	// The session is kept, until Chrome ends it.
	attached := func() (n int) {
		for _, c := range s.cdp.Calls() {
			if c.Method == "Target.attachToTarget" {
				n++
			}
		}
		return n
	}
	require.NoError(s.T(), s.d.Send(s.ctx, "tab-1", "Page.enable", nil, nil))
	require.Equal(s.T(), 1, attached())
	s.cdp.Emit("", "Target.detachedFromTarget", map[string]any{"sessionId": "S1"})
	s.sync()
	require.NoError(s.T(), s.d.Send(s.ctx, "tab-1", "Page.enable", nil, nil))
	require.Equal(s.T(), 2, attached())
}

func (s *DevToolsSuite) TestSendErrors() {
	s.answer("Bad.method", errors.New("not found"))
	require.EqualError(s.T(), s.d.Send(s.ctx, "", "Bad.method", nil, nil), "Bad.method: not found")

	var number int
	require.ErrorContains(s.T(), s.d.Send(s.ctx, "", "Page.enable", nil, &number), "reading the result")

	s.answer("Target.attachToTarget", errors.New("no such target"))
	require.ErrorContains(s.T(), s.d.Send(s.ctx, "gone", "Page.enable", nil, nil), "no such target")

	s.answer("Slow.method", func(testutil.CDPCall) any { return nil })
	s.d.timeout = 10 * time.Millisecond
	require.ErrorIs(s.T(), s.d.Send(s.ctx, "", "Slow.method", nil, nil), context.DeadlineExceeded)
	s.d.timeout = devToolsTimeout

	require.True(s.T(), s.d.Alive())
	cdp := s.cdp
	s.answer("Browser.crash", func(testutil.CDPCall) any { cdp.Drop(); return nil })
	require.ErrorIs(s.T(), s.d.Send(s.ctx, "", "Browser.crash", nil, nil), errDevToolsClosed)
	require.False(s.T(), s.d.Alive())
	require.Error(s.T(), s.d.Send(s.ctx, "", "Page.enable", nil, nil))
	s.d.listen("S9") // gives up quietly
	s.d.resume("S9")
}

func (s *DevToolsSuite) TestNavigate() {
	require.NoError(s.T(), s.d.Navigate(s.ctx, "tab-1", "chrome://inspect"))
	s.answer("Page.navigate", map[string]any{"errorText": "net::ERR_ABORTED"})
	require.EqualError(s.T(), s.d.Navigate(s.ctx, "tab-1", "chrome://nope"), "net::ERR_ABORTED")
	s.answer("Page.navigate", errors.New("boom"))
	require.ErrorContains(s.T(), s.d.Navigate(s.ctx, "tab-1", "x"), "boom")
}

func (s *DevToolsSuite) TestReadEvents() {
	s.cdp.EmitRaw(`[]`) // unreadable: skipped
	s.cdp.EmitRaw(`{"id":999,"result":{}}`)
	for i := range maxDevToolsEvents + 1 {
		s.cdp.Emit("S1", "Page.tick", map[string]any{"n": i})
	}
	s.cdp.Emit("S1", "Page.big", map[string]any{"v": strings.Repeat("x", maxDevToolsEventBytes)})
	s.sync()

	all, err := s.d.ReadEvents("", 0, false)
	require.NoError(s.T(), err)
	require.Len(s.T(), all, maxDevToolsEvents)
	require.JSONEq(s.T(), `{"n":2}`, all[0].Params)
	require.True(s.T(), strings.HasSuffix(all[len(all)-1].Params, "... (cut)"))

	last, err := s.d.ReadEvents("page.tick", 2, true)
	require.NoError(s.T(), err)
	require.Len(s.T(), last, 2)
	require.JSONEq(s.T(), `{"n":1000}`, last[1].Params)
	left, err := s.d.ReadEvents("", 0, false)
	require.NoError(s.T(), err)
	require.Empty(s.T(), left)

	_, err = s.d.ReadEvents("(", 0, false)
	require.ErrorContains(s.T(), err, "invalid pattern")
}

// attach has the fake report a target the network log is to listen to, and
// waits until it does.
func (s *DevToolsSuite) attach(session, target, kind string) {
	s.cdp.Emit("", "Target.attachedToTarget", map[string]any{
		"sessionId": session, "targetInfo": map[string]any{"targetId": target, "type": kind}})
	require.Eventually(s.T(), func() bool {
		for _, c := range s.cdp.Calls() {
			if c.SessionID == session && c.Method == "Runtime.runIfWaitingForDebugger" {
				return true
			}
		}
		return false
	}, 5*time.Second, time.Millisecond)
}

func (s *DevToolsSuite) TestNetworkLog() {
	_, err := s.d.ReadNetworkLog("", "", 0, false)
	require.ErrorIs(s.T(), err, ErrNoNetworkLog)
	require.ErrorIs(s.T(), s.d.StopNetworkLog(s.ctx), ErrNoNetworkLog)
	_, err = s.d.ResponseBody(s.ctx, 1)
	require.ErrorContains(s.T(), err, "no request 1")
	s.answer("Target.setAutoAttach", errors.New("refused"))
	require.ErrorContains(s.T(), s.d.StartNetworkLog(s.ctx), "refused")
	s.answers.Delete("Target.setAutoAttach")

	require.NoError(s.T(), s.d.StartNetworkLog(s.ctx))
	s.attach("N1", "tab-1", "page")
	s.attach("N2", "sw-1", "service_worker")
	// A command's own session on a tab the log already has.
	s.cdp.Emit("", "Target.attachedToTarget", map[string]any{
		"sessionId": "S1", "targetInfo": map[string]any{"targetId": "tab-1", "type": "page"}})
	request := func(session, id, url string) {
		s.cdp.Emit(session, "Network.requestWillBeSent", map[string]any{"requestId": id,
			"request": map[string]any{"url": url, "method": "GET", "headers": map[string]string{"X-A": "1"}}})
	}
	request("N1", "r1", "https://a.example/one")
	request("S1", "r1", "https://a.example/one") // an event, not a log entry
	request("N2", "r1", "https://b.example/two")
	s.cdp.Emit("N2", "Network.responseReceivedExtraInfo",
		map[string]any{"requestId": "r1", "statusCode": 200, "headers": map[string]string{"set-cookie": "a=1\nb=2"}})
	s.sync()

	log, err := s.d.ReadNetworkLog("", "", 0, false)
	require.NoError(s.T(), err)
	require.Len(s.T(), log, 2)
	require.Equal(s.T(), "service_worker", log[1].Source)
	for name, tt := range map[string]struct {
		url, header string
		want        []int
	}{
		"by URL":             {"A.EXAMPLE", "", []int{1}},
		"by response header": {"", "^Set-Cookie: a=", []int{2}},
		"by request header":  {"", "^x-a:", []int{1, 2}},
		"no match":           {"", "^nope:", nil},
	} {
		s.Run(name, func() {
			got, err := s.d.ReadNetworkLog(tt.url, tt.header, 0, false)
			require.NoError(s.T(), err)
			var ids []int
			for _, e := range got {
				ids = append(ids, e.ID)
			}
			require.Equal(s.T(), tt.want, ids)
		})
	}
	_, err = s.d.ReadNetworkLog("(", "", 0, false)
	require.Error(s.T(), err)
	_, err = s.d.ReadNetworkLog("", "(", 0, false)
	require.Error(s.T(), err)

	s.answer("Network.getResponseBody", map[string]any{"body": "text"})
	body, err := s.d.ResponseBody(s.ctx, 2)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "text", string(body))
	require.Equal(s.T(), "N2", s.sent("Network.getResponseBody").SessionID)
	s.answer("Network.getResponseBody", map[string]any{"body": "AP8=", "base64Encoded": true})
	body, err = s.d.ResponseBody(s.ctx, 2)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []byte{0, 255}, body)
	s.answer("Network.getResponseBody", errors.New("evicted"))
	_, err = s.d.ResponseBody(s.ctx, 2)
	require.ErrorContains(s.T(), err, "evicted")

	// Reading with clear, and starting again, both empty the log.
	_, err = s.d.ReadNetworkLog("", "", 0, true)
	require.NoError(s.T(), err)
	request("N1", "r2", "https://a.example/three")
	s.sync()
	log, _ = s.d.ReadNetworkLog("", "", 0, false)
	require.Len(s.T(), log, 1)
	require.NoError(s.T(), s.d.StartNetworkLog(s.ctx))
	log, _ = s.d.ReadNetworkLog("", "", 0, false)
	require.Empty(s.T(), log)

	// Stopped, it takes nothing more, and can still be read.
	s.cdp.Emit("", "Target.detachedFromTarget", map[string]any{"sessionId": "N2"})
	require.NoError(s.T(), s.d.StopNetworkLog(s.ctx))
	request("N1", "r3", "https://a.example/four")
	s.cdp.Emit("", "Target.attachedToTarget", map[string]any{
		"sessionId": "N3", "targetInfo": map[string]any{"targetId": "tab-3", "type": "page"}})
	s.sync()
	log, err = s.d.ReadNetworkLog("", "", 0, false)
	require.NoError(s.T(), err)
	require.Empty(s.T(), log)
}

// TestNetworkLogResumesEverySession: Chrome attaches a service worker twice,
// and a session left waiting would freeze the worker and its page.
func (s *DevToolsSuite) TestNetworkLogResumesEverySession() {
	require.NoError(s.T(), s.d.StartNetworkLog(s.ctx))
	s.attach("N1", "sw-1", "service_worker")
	twice := func(session string, waiting bool) {
		s.cdp.Emit("", "Target.attachedToTarget", map[string]any{"sessionId": session, "waitingForDebugger": waiting,
			"targetInfo": map[string]any{"targetId": "sw-1", "type": "service_worker"}})
	}
	methods := func(session string) []string {
		var out []string
		for _, c := range s.cdp.Calls() {
			if c.SessionID == session {
				out = append(out, c.Method)
			}
		}
		return out
	}
	twice("N2", false)
	twice("N3", true)
	require.Eventually(s.T(), func() bool { return len(methods("N3")) > 0 }, 5*time.Second, time.Millisecond)
	require.Equal(s.T(), []string{"Runtime.runIfWaitingForDebugger"}, methods("N3"), "resumed, not listened to")
	require.Empty(s.T(), methods("N2"), "it wasn't waiting")
}

func (s *DevToolsSuite) TestNetworkRecord() {
	type ev struct{ method, params string }
	const (
		sent    = "Network.requestWillBeSent"
		sentRaw = "Network.requestWillBeSentExtraInfo"
		got     = "Network.responseReceived"
		gotRaw  = "Network.responseReceivedExtraInfo"
		failed  = "Network.loadingFailed"
	)
	tests := []struct {
		name   string
		events []ev
		want   []NetworkEntry
	}{
		{"raw headers win whichever comes first", []ev{
			{sentRaw, `{"requestId":"1","headers":{"Cookie":"a=1"}}`},
			{sent, `{"requestId":"1","type":"Document","request":{"url":"https://x/","urlFragment":"#f","method":"GET","headers":{"plain":"1"}}}`},
			{gotRaw, `{"requestId":"1","statusCode":200,"headers":{"Set-Cookie":"b=2"}}`},
			{got, `{"requestId":"1","type":"Document","response":{"url":"https://x/","status":200,"statusText":"OK","headers":{"plain":"1"}}}`},
		}, []NetworkEntry{{Method: "GET", URL: "https://x/#f", Type: "Document", Status: 200, StatusText: "OK",
			RequestHeaders: map[string]string{"Cookie": "a=1"}, ResponseHeaders: map[string]string{"Set-Cookie": "b=2"}}}},
		{"a redirect is two entries", []ev{
			{sent, `{"requestId":"1","request":{"url":"https://x/a","method":"GET"}}`},
			{sentRaw, `{"requestId":"1","headers":{"h":"a"}}`},
			{gotRaw, `{"requestId":"1","statusCode":302,"headers":{"Set-Cookie":"b=2"}}`},
			{sent, `{"requestId":"1","redirectHasExtraInfo":true,"redirectResponse":{"status":302,"statusText":"Found"},"request":{"url":"https://x/b","method":"GET"}}`},
			{sentRaw, `{"requestId":"1","headers":{"h":"b"}}`},
			{failed, `{"requestId":"1","errorText":"net::ERR_FAILED","blockedReason":"csp"}`},
		}, []NetworkEntry{
			{Method: "GET", URL: "https://x/a", Status: 302, StatusText: "Found",
				RequestHeaders: map[string]string{"h": "a"}, ResponseHeaders: map[string]string{"Set-Cookie": "b=2"}},
			{Method: "GET", URL: "https://x/b", Error: "net::ERR_FAILED csp", RequestHeaders: map[string]string{"h": "b"}},
		}},
		{"an internal redirect has no raw headers", []ev{
			{sent, `{"requestId":"1","request":{"url":"http://x/","method":"GET","headers":{"h":"plain"}}}`},
			{sent, `{"requestId":"1","redirectResponse":{"status":307,"statusText":"Internal Redirect","headers":{"Location":"https://x/"}},"request":{"url":"https://x/","method":"GET"}}`},
			{sentRaw, `{"requestId":"1","headers":{"h":"raw"}}`},
		}, []NetworkEntry{
			{Method: "GET", URL: "http://x/", Status: 307, StatusText: "Internal Redirect",
				RequestHeaders: map[string]string{"h": "plain"}, ResponseHeaders: map[string]string{"Location": "https://x/"}},
			{Method: "GET", URL: "https://x/", RequestHeaders: map[string]string{"h": "raw"}},
		}},
		{"a request already on its way", []ev{
			{got, `{"requestId":"1","type":"Fetch","response":{"url":"https://x/","status":204,"headers":{"a":"b"}}}`},
		}, []NetworkEntry{{URL: "https://x/", Type: "Fetch", Status: 204, ResponseHeaders: map[string]string{"a": "b"}}}},
		{"events that aren't a request's", []ev{
			{"Network.dataReceived", `{"requestId":"1"}`}, {"Network.webTransportCreated", `{}`}, {sent, `[]`},
		}, nil},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			n := &networkLog{requests: map[string]*networkHops{}}
			now := time.Now()
			for _, e := range tt.events {
				n.record(devToolsMessage{SessionID: "N1", Method: e.method, Params: json.RawMessage(e.params)}, "page", now)
			}
			var got []NetworkEntry
			for _, e := range n.entries {
				got = append(got, *e)
			}
			for i := range tt.want {
				w := &tt.want[i]
				w.ID, w.Time, w.Source, w.session, w.requestID = i+1, now, "page", "N1", "1"
			}
			require.Equal(s.T(), tt.want, got)
		})
	}
}

func (s *DevToolsSuite) TestNetworkLogDropsTheOldest() {
	n := &networkLog{requests: map[string]*networkHops{}}
	for i := range maxNetworkEntries + 1 {
		n.record(devToolsMessage{Method: "Network.requestWillBeSent",
			Params: json.RawMessage(fmt.Sprintf(`{"requestId":"%d","request":{"url":"u"}}`, i))}, "page", time.Now())
	}
	require.Len(s.T(), n.entries, maxNetworkEntries)
	require.Equal(s.T(), 2, n.entries[0].ID)
	require.Len(s.T(), n.requests, maxNetworkEntries)
}

func (s *DevToolsSuite) TestNetTrace() {
	_, _, err := s.d.StopNetTrace(s.ctx)
	require.ErrorIs(s.T(), err, ErrNoNetTrace)
	s.answer("Tracing.start", errors.New("busy"))
	require.ErrorContains(s.T(), s.d.StartNetTrace(s.ctx), "busy")
	s.answers.Delete("Tracing.start")

	require.NoError(s.T(), s.d.StartNetTrace(s.ctx))
	require.ErrorContains(s.T(), s.d.StartNetTrace(s.ctx), "already being recorded")
	s.cdp.Emit("", "Page.other", nil)
	cdp := s.cdp
	s.answer("Tracing.end", func(testutil.CDPCall) any {
		cdp.Emit("", "Tracing.dataCollected", map[string]any{"value": []any{
			map[string]any{"cat": "netlog", "name": "URL_REQUEST"}, map[string]any{"cat": "__metadata"}}})
		cdp.Emit("", "Tracing.tracingComplete", nil)
		cdp.Emit("", "Tracing.tracingComplete", nil)
		return map[string]any{}
	})
	data, events, err := s.d.StopNetTrace(s.ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 1, events)
	require.JSONEq(s.T(), `{"traceEvents":[{"cat":"netlog","name":"URL_REQUEST"}]}`, string(data))

	require.NoError(s.T(), s.d.StartNetTrace(s.ctx))
	s.answer("Tracing.end", errors.New("nope"))
	_, _, err = s.d.StopNetTrace(s.ctx)
	require.ErrorContains(s.T(), err, "nope")

	// Chrome never says it is done.
	require.NoError(s.T(), s.d.StartNetTrace(s.ctx))
	s.answers.Delete("Tracing.end")
	s.d.timeout = 200 * time.Millisecond
	_, _, err = s.d.StopNetTrace(s.ctx)
	require.ErrorIs(s.T(), err, context.DeadlineExceeded)
	s.d.timeout = devToolsTimeout
	s.d.Close()
	require.ErrorIs(s.T(), s.d.awaitTrace(s.ctx, &netTrace{}), errDevToolsClosed)
}

func (s *DevToolsSuite) TestCookies() {
	cookies := map[string]any{"cookies": []any{
		map[string]any{"name": "sid", "value": "v", "domain": ".example.com", "httpOnly": true, "expires": 5},
		map[string]any{"name": "sid", "domain": "app.example.com"},
		map[string]any{"name": "sid", "domain": "notexample.com"},
		map[string]any{"name": "other", "domain": "example.com"},
	}}
	s.answer("Storage.getCookies", cookies)
	s.answer("Network.getCookies", cookies)
	got, err := s.d.Cookies(s.ctx, "tab-1", CookieFilter{Domain: ".Example.com", Name: "sid"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), []CookieInfo{
		{Name: "sid", Value: "v", Domain: ".example.com", HTTPOnly: true, Expires: 5}, {Name: "sid", Domain: "app.example.com"}}, got)

	got, err = s.d.Cookies(s.ctx, "tab-1", CookieFilter{URL: "https://example.com"})
	require.NoError(s.T(), err)
	require.Len(s.T(), got, 4)
	require.Equal(s.T(), map[string]any{"urls": []any{"https://example.com"}}, s.sent("Network.getCookies").Params)

	s.answer("Storage.getCookies", errors.New("boom"))
	_, err = s.d.Cookies(s.ctx, "", CookieFilter{})
	require.Error(s.T(), err)

	require.NoError(s.T(), s.d.SetRawCookies(s.ctx, []any{map[string]any{"name": "a"}}))
	require.Equal(s.T(), map[string]any{"cookies": []any{map[string]any{"name": "a"}}}, s.sent("Storage.setCookies").Params)
}

func (s *DevToolsSuite) TestOrigin() {
	value := func(v string) any { return map[string]any{"result": map[string]any{"value": v}} }
	s.answer("Runtime.evaluate", value("https://example.com"))
	origin, err := s.d.Origin(s.ctx, "tab-1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "https://example.com", origin)
	s.answer("Runtime.evaluate", value("null"))
	_, err = s.d.Origin(s.ctx, "tab-1")
	require.ErrorContains(s.T(), err, "no origin")
	s.answer("Runtime.evaluate", errors.New("boom"))
	_, err = s.d.Origin(s.ctx, "tab-1")
	require.ErrorContains(s.T(), err, "boom")
}

func (s *DevToolsSuite) TestWebStorage() {
	w := WebStorage{Origin: "https://example.com", Local: true}
	id := map[string]any{"securityOrigin": "https://example.com", "isLocalStorage": true}
	s.answer("DOMStorage.getDOMStorageItems", map[string]any{"entries": [][]string{{"k", "v"}}})
	items, err := s.d.StorageItems(s.ctx, "tab-1", w)
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]string{"k": "v"}, items)
	s.answer("DOMStorage.getDOMStorageItems", errors.New("Frame not found"))
	_, err = s.d.StorageItems(s.ctx, "tab-1", w)
	require.Error(s.T(), err)

	require.NoError(s.T(), s.d.SetStorageItem(s.ctx, "tab-1", w, "k", "v"))
	require.Equal(s.T(), map[string]any{"storageId": id, "key": "k", "value": "v"}, s.sent("DOMStorage.setDOMStorageItem").Params)
	require.NoError(s.T(), s.d.RemoveStorageItem(s.ctx, "tab-1", w, "k"))
	require.Equal(s.T(), map[string]any{"storageId": id, "key": "k"}, s.sent("DOMStorage.removeDOMStorageItem").Params)
	require.NoError(s.T(), s.d.ClearStorage(s.ctx, "tab-1", w))
	require.Equal(s.T(), map[string]any{"storageId": id}, s.sent("DOMStorage.clear").Params)
}

func (s *DevToolsSuite) TestIndexedDB() {
	s.answer("IndexedDB.requestDatabaseNames", map[string]any{"databaseNames": []string{"shop"}})
	s.answer("IndexedDB.requestDatabase", map[string]any{"databaseWithObjectStores": map[string]any{"name": "shop", "version": 2, "objectStores": []any{}}})
	dbs, err := s.d.IndexedDatabases(s.ctx, "tab-1", "https://example.com")
	require.NoError(s.T(), err)
	require.Equal(s.T(), []IndexedDatabase{{Name: "shop", Version: 2, Stores: json.RawMessage("[]")}}, dbs)
	s.answer("IndexedDB.requestDatabase", errors.New("boom"))
	_, err = s.d.IndexedDatabases(s.ctx, "tab-1", "o")
	require.ErrorContains(s.T(), err, `reading database "shop"`)
	s.answer("IndexedDB.requestDatabaseNames", errors.New("boom"))
	_, err = s.d.IndexedDatabases(s.ctx, "tab-1", "o")
	require.Error(s.T(), err)

	s.answer("IndexedDB.requestData", map[string]any{"hasMore": true, "objectStoreDataEntries": []any{
		map[string]any{"primaryKey": map[string]any{"value": 1}, "value": map[string]any{"objectId": "obj"}},
		map[string]any{"primaryKey": map[string]any{"value": 2}, "value": map[string]any{"objectId": "gone", "description": "Blob"}},
	}})
	s.answer("Runtime.callFunctionOn", func(c testutil.CDPCall) any {
		if c.Params["objectId"] == "gone" {
			return errors.New("can't clone")
		}
		return map[string]any{"result": map[string]any{"value": map[string]any{"a": 1}}}
	})
	records, more, err := s.d.IndexedRecords(s.ctx, "tab-1", "o", "shop", "items", 1, 2)
	require.NoError(s.T(), err)
	require.True(s.T(), more)
	require.Equal(s.T(), []IndexedRecord{
		{Key: json.RawMessage("1"), Value: json.RawMessage(`{"a":1}`)},
		{Key: json.RawMessage("2"), Value: json.RawMessage(`"Blob"`)},
	}, records)
	s.answer("IndexedDB.requestData", errors.New("boom"))
	_, _, err = s.d.IndexedRecords(s.ctx, "tab-1", "o", "shop", "items", 0, 2)
	require.Error(s.T(), err)

	require.NoError(s.T(), s.d.ClearIndexedStore(s.ctx, "tab-1", "o", "shop", "items"))
	require.Equal(s.T(), "items", s.sent("IndexedDB.clearObjectStore").Params["objectStoreName"])
}

func (s *DevToolsSuite) TestManagerDevTools() {
	host := NewCDPManager(s.cdp.Endpoint(), CDPManagerConfig{}, slog.Default())
	_, err := host.DevTools(s.ctx)
	require.ErrorIs(s.T(), err, ErrDevToolsHost)
	gone := NewCDPManager("ws://127.0.0.1:1", CDPManagerConfig{DiscoverExisting: true}, slog.Default())
	_, err = gone.DevTools(s.ctx)
	require.Error(s.T(), err)

	m := NewCDPManager(s.cdp.Endpoint(), CDPManagerConfig{DiscoverExisting: true}, slog.Default())
	first, err := m.DevTools(s.ctx)
	require.NoError(s.T(), err)
	again, err := m.DevTools(s.ctx)
	require.NoError(s.T(), err)
	require.Same(s.T(), first, again)
	first.Close()
	second, err := m.DevTools(s.ctx)
	require.NoError(s.T(), err)
	require.NotSame(s.T(), first, second)
	m.Close()
	require.False(s.T(), second.Alive())
}

func (s *DevToolsSuite) TestEvaluateAwaitsPromises() {
	require.True(s.T(), awaitPromise(cdpruntime.Evaluate("p")).AwaitPromise)
}
