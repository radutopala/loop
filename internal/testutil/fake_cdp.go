package testutil

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

// CDPCall is a command a FakeCDP received.
type CDPCall struct {
	ID        int64          `json:"id"`
	SessionID string         `json:"sessionId"`
	Method    string         `json:"method"`
	Params    map[string]any `json:"params"`
}

// FakeCDP is a browser's DevTools endpoint that answers from a table.
type FakeCDP struct {
	*httptest.Server
	// Answer gives a command's result, an error to refuse it with, or nil to
	// leave it unanswered. It may Emit events, which arrive first.
	Answer func(CDPCall) any

	mu    sync.Mutex
	conn  *websocket.Conn
	calls []CDPCall
}

// NewFakeCDP starts a fake that answers every command with answer. Close it
// when done.
func NewFakeCDP(answer func(CDPCall) any) *FakeCDP {
	f := &FakeCDP{Answer: answer}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, _ *http.Request) {
		// Chrome names itself by the address it listens on, not the one it
		// was reached at.
		_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": "ws://localhost/devtools/browser/x"})
	})
	mux.HandleFunc("/devtools/browser/x", f.serve)
	f.Server = httptest.NewServer(mux)
	return f
}

// Endpoint is the ws://host:port a client is given.
func (f *FakeCDP) Endpoint() string { return "ws" + strings.TrimPrefix(f.URL, "http") }

func (f *FakeCDP) serve(w http.ResponseWriter, r *http.Request) {
	// The client has its connection as soon as Upgrade answers, so an Emit
	// right after has to wait until conn is set.
	f.mu.Lock()
	conn, _ := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	f.conn = conn
	f.mu.Unlock()
	defer conn.Close()
	var call CDPCall
	for conn.ReadJSON(&call) == nil {
		f.mu.Lock()
		f.calls = append(f.calls, call)
		f.mu.Unlock()
		reply := map[string]any{"id": call.ID, "sessionId": call.SessionID}
		switch res := f.Answer(call).(type) {
		case nil:
			reply = nil
		case error:
			reply["error"] = map[string]any{"code": -32000, "message": res.Error()}
		default:
			reply["result"] = res
		}
		if reply != nil {
			f.send(reply)
		}
		call = CDPCall{}
	}
}

func (f *FakeCDP) send(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.conn.WriteJSON(v)
}

// Emit sends an event on a session.
func (f *FakeCDP) Emit(session, method string, params any) {
	f.send(map[string]any{"sessionId": session, "method": method, "params": params})
}

// EmitRaw sends a message as it is.
func (f *FakeCDP) EmitRaw(msg string) { f.send(json.RawMessage(msg)) }

// Drop ends the connection from the browser's side.
func (f *FakeCDP) Drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.conn.Close()
}

// Calls returns the commands received so far.
func (f *FakeCDP) Calls() []CDPCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CDPCall(nil), f.calls...)
}
