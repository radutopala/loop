package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ErrDevToolsHost refuses a DevTools connection to the user's own Chrome,
// where it would reach every site they are signed in to.
var ErrDevToolsHost = errors.New("the DevTools tools work only with the Docker browser, not with your own Chrome")

// errDevToolsClosed reports a command sent on, or cut off by, a connection
// that has ended.
var errDevToolsClosed = errors.New("the DevTools connection closed")

const (
	// devToolsTimeout bounds one DevTools command.
	devToolsTimeout = 30 * time.Second
	// maxDevToolsEvents is how many events are kept for ReadEvents.
	maxDevToolsEvents = 1000
	// maxDevToolsEventBytes is how much of one event is kept.
	maxDevToolsEventBytes = 64 << 10
)

// DevTools is a raw CDP connection of its own to a channel's Chrome, beside
// the one CDPManager drives tabs with. Domains are enabled per session, so
// nothing sent here changes what the other connection sees, and closing it
// leaves every tab open.
type DevTools struct {
	conn    *websocket.Conn
	logger  *slog.Logger
	timeout time.Duration
	now     func() time.Time

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan devToolsMessage
	// sessions are the sessions commands run on, by target.
	sessions map[string]string
	events   []DevToolsEvent
	network  *networkLog
	trace    *netTrace

	done chan struct{} // closed when the connection ends
}

// DevToolsEvent is a CDP event received on a command's session.
type DevToolsEvent struct {
	Time   time.Time
	Method string
	Params string
}

// devToolsMessage is any message Chrome sends: a reply when ID is set, an
// event otherwise.
type devToolsMessage struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"sessionId"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
		Data    string `json:"data"`
	} `json:"error"`
}

// DialDevTools connects to the browser behind a ws://host:port endpoint.
func DialDevTools(ctx context.Context, endpoint string, logger *slog.Logger) (*DevTools, error) {
	ctx, cancel := context.WithTimeout(ctx, devToolsTimeout)
	defer cancel()
	wsURL, err := browserWSURL(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("finding the browser's DevTools endpoint: %w", err)
	}
	// A dialer of its own rather than the default one, which would go through
	// the daemon's proxy.
	conn, _, err := (&websocket.Dialer{}).DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("connecting to the browser's DevTools: %w", err)
	}
	d := &DevTools{
		conn:     conn,
		logger:   logger,
		timeout:  devToolsTimeout,
		now:      time.Now,
		pending:  map[int64]chan devToolsMessage{},
		sessions: map[string]string{},
		done:     make(chan struct{}),
	}
	go d.readLoop()
	return d, nil
}

// browserWSURL asks Chrome for its browser-level WebSocket URL, keeping the
// host it was reached on.
func browserWSURL(ctx context.Context, endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	host := u.Host
	u.Scheme, u.Path = "http", "/json/version"
	req := (&http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}).WithContext(ctx)
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var version struct {
		URL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&version); err != nil {
		return "", err
	}
	ws, err := url.Parse(version.URL)
	if err != nil {
		return "", err
	}
	ws.Host = host
	return ws.String(), nil
}

// Close ends the connection, leaving the browser and its tabs running.
func (d *DevTools) Close() {
	_ = d.conn.Close()
	<-d.done
}

// Alive reports whether the connection is still up.
func (d *DevTools) Alive() bool {
	select {
	case <-d.done:
		return false
	default:
		return true
	}
}

// readLoop hands replies to their callers and events to whatever records
// them, until the connection ends.
func (d *DevTools) readLoop() {
	defer close(d.done)
	defer d.conn.Close()
	for {
		_, data, err := d.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg devToolsMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			d.logger.Warn("devtools: unreadable message", "error", err)
			continue
		}
		if msg.ID != 0 {
			d.mu.Lock()
			reply := d.pending[msg.ID]
			delete(d.pending, msg.ID)
			d.mu.Unlock()
			if reply != nil {
				reply <- msg
			}
			continue
		}
		d.handleEvent(msg)
	}
}

// handleEvent records one event. It runs on the read loop, so it must not
// wait for a reply.
func (d *DevTools) handleEvent(msg devToolsMessage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.trace != nil && d.trace.handle(msg) {
		return
	}
	if d.network != nil && d.handleNetworkEvent(msg) {
		return
	}
	if msg.Method == "Target.detachedFromTarget" {
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		for target, session := range d.sessions {
			if session == p.SessionID {
				delete(d.sessions, target)
			}
		}
	}
	params := string(msg.Params)
	if len(params) > maxDevToolsEventBytes {
		params = params[:maxDevToolsEventBytes] + "... (cut)"
	}
	d.events = append(d.events, DevToolsEvent{Time: d.now(), Method: msg.Method, Params: params})
	if over := len(d.events) - maxDevToolsEvents; over > 0 {
		d.events = append([]DevToolsEvent(nil), d.events[over:]...)
	}
}

// write sends a command, whose reply goes to reply when it isn't nil.
func (d *DevTools) write(sessionID, method string, params any, reply chan devToolsMessage) (int64, error) {
	if params == nil {
		params = struct{}{}
	}
	d.mu.Lock()
	d.nextID++
	id := d.nextID
	if reply != nil {
		d.pending[id] = reply
	}
	d.mu.Unlock()

	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_ = d.conn.SetWriteDeadline(time.Now().Add(d.timeout))
	err := d.conn.WriteJSON(struct {
		ID        int64  `json:"id"`
		SessionID string `json:"sessionId,omitempty"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
	}{id, sessionID, method, params})
	return id, err
}

// call runs one command on a session ("" for the browser itself) and decodes
// its result into res when res isn't nil.
func (d *DevTools) call(ctx context.Context, sessionID, method string, params, res any) error {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	reply := make(chan devToolsMessage, 1)
	id, err := d.write(sessionID, method, params, reply)
	defer func() {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
	}()
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case msg := <-reply:
		if msg.Error != nil {
			return fmt.Errorf("%s: %s", method, strings.TrimSpace(msg.Error.Message+" "+msg.Error.Data))
		}
		if res == nil {
			return nil
		}
		if err := json.Unmarshal(msg.Result, res); err != nil {
			return fmt.Errorf("%s: reading the result: %w", method, err)
		}
		return nil
	case <-d.done:
		return fmt.Errorf("%s: %w", method, errDevToolsClosed)
	case <-ctx.Done():
		return fmt.Errorf("%s: no answer: %w", method, ctx.Err())
	}
}

// session returns the session commands to targetID run on, attaching the
// first time. "" is the browser itself.
func (d *DevTools) session(ctx context.Context, targetID string) (string, error) {
	if targetID == "" {
		return "", nil
	}
	d.mu.Lock()
	id := d.sessions[targetID]
	d.mu.Unlock()
	if id != "" {
		return id, nil
	}
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := d.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &res); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.sessions[targetID] = res.SessionID
	d.mu.Unlock()
	return res.SessionID, nil
}

// Send runs one CDP command on a target, or on the browser when targetID is
// "", and decodes its result into res when res isn't nil.
func (d *DevTools) Send(ctx context.Context, targetID, method string, params, res any) error {
	session, err := d.session(ctx, targetID)
	if err != nil {
		return err
	}
	return d.call(ctx, session, method, params, res)
}

// Navigate opens rawURL in a tab without the http(s)-only check of
// CDPClient.Navigate; the caller decides which URLs may pass.
func (d *DevTools) Navigate(ctx context.Context, targetID, rawURL string) error {
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if err := d.Send(ctx, targetID, "Page.navigate", map[string]any{"url": rawURL}, &res); err != nil {
		return err
	}
	if res.ErrorText != "" {
		return errors.New(res.ErrorText)
	}
	return nil
}

// ReadEvents returns the newest limit events whose method or params match
// pattern, oldest first. clear forgets every event kept so far.
func (d *DevTools) ReadEvents(pattern string, limit int, clear bool) ([]DevToolsEvent, error) {
	re, err := compileFilter(pattern)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []DevToolsEvent
	for _, e := range d.events {
		if re.MatchString(e.Method) || re.MatchString(e.Params) {
			out = append(out, e)
		}
	}
	if clear {
		d.events = nil
	}
	return newest(out, limit), nil
}

// newest is the last limit items; every item when limit isn't positive.
func newest[T any](items []T, limit int) []T {
	if limit > 0 && len(items) > limit {
		return items[len(items)-limit:]
	}
	return items
}
