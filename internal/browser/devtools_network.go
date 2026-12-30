package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// maxNetworkEntries is how many requests the network log keeps.
const maxNetworkEntries = 1000

// ErrNoNetworkLog reports that the network log was never started.
var ErrNoNetworkLog = errors.New("the network log isn't running: start it, then load the page")

// NetworkEntry is one request with its headers as they went over the wire.
// Each hop of a redirect is an entry of its own.
type NetworkEntry struct {
	ID              int
	Time            time.Time
	Source          string // the kind of target that made it: page, iframe, service_worker, ...
	Method          string
	URL             string
	Type            string
	Status          int
	StatusText      string
	Error           string
	RequestHeaders  map[string]string
	ResponseHeaders map[string]string

	session   string
	requestID string
}

// networkLog records requests from every target, through sessions of its own
// so that a raw Network.disable doesn't stop it.
type networkLog struct {
	running bool
	nextID  int
	entries []*NetworkEntry
	// requests holds each request's hops, by session and request ID.
	requests map[string]*networkHops
	// sources is the target behind each session the log listens on.
	sources map[string]networkSource
}

// networkSource is a target the log listens to.
type networkSource struct{ targetID, kind string }

// listensTo reports whether the log already has a session on a target.
func (n *networkLog) listensTo(targetID string) bool {
	for _, s := range n.sources {
		if s.targetID == targetID {
			return true
		}
	}
	return false
}

// networkHops are one request ID's entries, a redirect reusing its ID. The
// raw headers arrive in events of their own, before or after the plain ones,
// but once per hop and in order, so the nth belongs to the nth hop.
type networkHops struct {
	hops                      []*NetworkEntry
	rawRequests, rawResponses int
}

// autoAttach has Chrome attach new targets by itself, and hold each until
// Runtime.runIfWaitingForDebugger, so its first requests aren't missed.
var autoAttach = map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}

// StartNetworkLog starts recording requests, dropping what an earlier run
// recorded. Pages, frames and workers opened later are covered too.
func (d *DevTools) StartNetworkLog(ctx context.Context) error {
	d.mu.Lock()
	if d.network != nil && d.network.running {
		d.network.entries, d.network.requests = nil, map[string]*networkHops{}
		d.mu.Unlock()
		return nil
	}
	d.network = &networkLog{running: true, requests: map[string]*networkHops{}, sources: map[string]networkSource{}}
	d.mu.Unlock()
	if err := d.call(ctx, "", "Target.setAutoAttach", autoAttach, nil); err != nil {
		d.mu.Lock()
		d.network = nil
		d.mu.Unlock()
		return err
	}
	return nil
}

// StopNetworkLog stops recording; what was recorded can still be read, though
// not the bodies.
func (d *DevTools) StopNetworkLog(ctx context.Context) error {
	d.mu.Lock()
	if d.network == nil || !d.network.running {
		d.mu.Unlock()
		return ErrNoNetworkLog
	}
	d.network.running = false
	d.mu.Unlock()
	// Turning auto-attach off detaches the sessions it opened.
	return d.call(ctx, "", "Target.setAutoAttach",
		map[string]any{"autoAttach": false, "waitForDebuggerOnStart": false, "flatten": true}, nil)
}

// handleNetworkEvent records an event of the network log's sessions, and
// reports whether it was one. d.mu is held.
func (d *DevTools) handleNetworkEvent(msg devToolsMessage) bool {
	n := d.network
	switch msg.Method {
	case "Target.attachedToTarget":
		var p struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				Type     string `json:"type"`
				TargetID string `json:"targetId"`
			} `json:"targetInfo"`
			WaitingForDebugger bool `json:"waitingForDebugger"`
		}
		if json.Unmarshal(msg.Params, &p) != nil || !n.running {
			return false
		}
		// session() attaches too, and Chrome reports that attach the same
		// way. Listening there as well would record each request twice.
		if n.listensTo(p.TargetInfo.TargetID) {
			// Chrome also attaches a service worker once for the browser and
			// once for its page. Each session can hold the worker, and the
			// page's navigation with it, until that session lets it run.
			if p.WaitingForDebugger {
				go d.resume(p.SessionID)
			}
			return false
		}
		n.sources[p.SessionID] = networkSource{p.TargetInfo.TargetID, p.TargetInfo.Type}
		go d.listen(p.SessionID)
		return true
	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		_, ours := n.sources[p.SessionID]
		delete(n.sources, p.SessionID)
		return ours
	}
	source, ours := n.sources[msg.SessionID]
	if ours && n.running {
		n.record(msg, source.kind, d.now())
	}
	return ours
}

// listen turns on the network events of a target Chrome just attached, then
// lets the target run.
func (d *DevTools) listen(session string) {
	for _, c := range []struct {
		method string
		params any
	}{
		{"Network.enable", nil},
		{"Target.setAutoAttach", autoAttach},
	} {
		// The replies aren't waited for: some targets lack a domain, and one
		// that never answered would stay paused.
		if _, err := d.write(session, c.method, c.params, nil); err != nil {
			d.logger.Debug("devtools: listening to a target", "error", err)
			return
		}
	}
	d.resume(session)
}

// resume lets a target that a session holds run.
func (d *DevTools) resume(session string) {
	if _, err := d.write(session, "Runtime.runIfWaitingForDebugger", nil, nil); err != nil {
		d.logger.Debug("devtools: resuming a target", "error", err)
	}
}

// record files one Network event.
func (n *networkLog) record(msg devToolsMessage, source string, now time.Time) {
	var p struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		Request   struct {
			URL         string            `json:"url"`
			URLFragment string            `json:"urlFragment"`
			Method      string            `json:"method"`
			Headers     map[string]string `json:"headers"`
		} `json:"request"`
		RedirectResponse     *networkResponse  `json:"redirectResponse"`
		RedirectHasExtraInfo bool              `json:"redirectHasExtraInfo"`
		Response             networkResponse   `json:"response"`
		Headers              map[string]string `json:"headers"`
		StatusCode           int               `json:"statusCode"`
		ErrorText            string            `json:"errorText"`
		BlockedReason        string            `json:"blockedReason"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.RequestID == "" {
		return
	}
	key := msg.SessionID + "|" + p.RequestID
	r := n.requests[key]
	if r == nil {
		r = &networkHops{}
	}
	// hop is the request's ith entry, made on the first event that needs it.
	hop := func(i int) *NetworkEntry {
		n.requests[key] = r
		for len(r.hops) <= i {
			n.nextID++
			e := &NetworkEntry{ID: n.nextID, Time: now, Source: source, session: msg.SessionID, requestID: p.RequestID}
			r.hops = append(r.hops, e)
			n.add(e)
		}
		return r.hops[i]
	}
	// sent is how many of the hops requestWillBeSent has described.
	sent := 0
	for _, e := range r.hops {
		if e.URL != "" {
			sent++
		}
	}

	switch msg.Method {
	case "Network.requestWillBeSent":
		if p.RedirectResponse != nil && sent > 0 {
			hop(sent - 1).respond(*p.RedirectResponse)
			if !p.RedirectHasExtraInfo {
				// This hop came from a cache or an internal redirect: no raw
				// headers will arrive for it, so the next ones aren't its own.
				r.rawRequests, r.rawResponses = max(r.rawRequests, sent), max(r.rawResponses, sent)
			}
		}
		e := hop(sent)
		e.URL, e.Method, e.Type = p.Request.URL+p.Request.URLFragment, p.Request.Method, p.Type
		if e.RequestHeaders == nil {
			e.RequestHeaders = p.Request.Headers
		}
	case "Network.requestWillBeSentExtraInfo":
		hop(r.rawRequests).RequestHeaders = p.Headers
		r.rawRequests++
	case "Network.responseReceivedExtraInfo":
		e := hop(r.rawResponses)
		e.ResponseHeaders, e.Status = p.Headers, p.StatusCode
		r.rawResponses++
	case "Network.responseReceived":
		e := hop(max(sent-1, 0))
		e.Type = p.Type
		if e.URL == "" {
			// The request was already on its way when the log attached.
			e.URL = p.Response.URL
		}
		e.respond(p.Response)
	case "Network.loadingFailed":
		e := hop(max(sent-1, 0))
		e.Error = strings.TrimSpace(p.ErrorText + " " + p.BlockedReason)
	}
}

// networkResponse is the part of a CDP Network.Response the log keeps.
type networkResponse struct {
	URL        string            `json:"url"`
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	Headers    map[string]string `json:"headers"`
}

// respond fills in a response, keeping the raw status and headers if they
// came first.
func (e *NetworkEntry) respond(r networkResponse) {
	e.StatusText = r.StatusText
	if e.ResponseHeaders == nil {
		e.ResponseHeaders, e.Status = r.Headers, r.Status
	}
}

// add appends an entry, dropping the oldest past the cap.
func (n *networkLog) add(e *NetworkEntry) {
	n.entries = append(n.entries, e)
	if len(n.entries) <= maxNetworkEntries {
		return
	}
	old := n.entries[0]
	n.entries = slices.Clone(n.entries[1:])
	delete(n.requests, old.session+"|"+old.requestID)
}

// ReadNetworkLog returns the newest limit requests, oldest first, whose URL
// matches urlPattern and one of whose headers, as "name: value", matches
// headerPattern. clear forgets every request recorded so far.
func (d *DevTools) ReadNetworkLog(urlPattern, headerPattern string, limit int, clear bool) ([]NetworkEntry, error) {
	urlRe, err := compileFilter(urlPattern)
	if err != nil {
		return nil, err
	}
	headerRe, err := compileFilter(headerPattern)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.network == nil {
		return nil, ErrNoNetworkLog
	}
	var out []NetworkEntry
	for _, e := range d.network.entries {
		if !urlRe.MatchString(e.URL) {
			continue
		}
		if headerPattern != "" && !anyHeader(e.RequestHeaders, headerRe) && !anyHeader(e.ResponseHeaders, headerRe) {
			continue
		}
		out = append(out, *e)
	}
	if clear {
		d.network.entries, d.network.requests = nil, map[string]*networkHops{}
	}
	return newest(out, limit), nil
}

func anyHeader(headers map[string]string, re *regexp.Regexp) bool {
	for name, value := range headers {
		if re.MatchString(name + ": " + value) {
			return true
		}
	}
	return false
}

// compileFilter compiles a case-insensitive filter; "" matches everything.
func compileFilter(pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern: %w", err)
	}
	return re, nil
}

// ResponseBody returns the body of a logged request. Chrome keeps bodies only
// for a while, and only until the page that asked is gone.
func (d *DevTools) ResponseBody(ctx context.Context, id int) ([]byte, error) {
	d.mu.Lock()
	var entry *NetworkEntry
	if d.network != nil {
		for _, e := range d.network.entries {
			if e.ID == id {
				entry = e
			}
		}
	}
	d.mu.Unlock()
	if entry == nil {
		return nil, fmt.Errorf("no request %d in the network log", id)
	}
	var res struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	if err := d.call(ctx, entry.session, "Network.getResponseBody", map[string]any{"requestId": entry.requestID}, &res); err != nil {
		return nil, err
	}
	if !res.Base64Encoded {
		return []byte(res.Body), nil
	}
	return base64.StdEncoding.DecodeString(res.Body)
}
