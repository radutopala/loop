package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/lsp"
)

// LanguageServers runs the editor's language servers in containers.
type LanguageServers interface {
	// Status reports, per language, whether the container's image has its
	// server: lsp.Available or lsp.NotInstalled.
	Status(ctx context.Context, containerID string) (map[string]string, error)
	// Serve runs language's server in the container, in workDir, for conn,
	// until conn closes, ctx ends or the server exits. The server hears of
	// changes on disk under workDir and extraDirs.
	Serve(ctx context.Context, conn lsp.Conn, containerID, workDir string, extraDirs []string, language string) error
}

// SetLanguageServers configures the editor's code intelligence.
func (s *Server) SetLanguageServers(l LanguageServers) {
	s.languageServers = l
}

// Language server states /lsp/status reports, besides lsp.Available and
// lsp.NotInstalled.
const (
	// lspDisabled: the channel's config turns the language off.
	lspDisabled = "disabled"
	// lspUnknown: no shell container runs for the channel yet to look in.
	lspUnknown = "unknown"
)

// Close codes the /lsp WebSocket ends with, besides a normal close.
const (
	lspCloseNotInstalled = 4404
	lspCloseExited       = 4500
	lspCloseFailed       = 4501
)

type lspStatusResponse struct {
	// Languages is, per language with a server, its state.
	Languages map[string]string `json:"languages"`
	// ContainerID is the channel's running shell container, where the
	// servers run; files they point to outside the project are read from it.
	ContainerID string `json:"container_id,omitempty"`
}

// handleLSPStatus serves GET /api/channels/{id}/lsp/status: for each
// language, whether the editor runs its server. Availability comes from the
// channel's running shell container; it doesn't start one.
func (s *Server) handleLSPStatus(w http.ResponseWriter, r *http.Request) {
	if !s.lspConfigured(w) {
		return
	}
	channelID := r.PathValue("id")
	ec := s.editorConfig(r.Context(), channelID)
	var found map[string]string
	id := s.runningShell(channelID)
	if id != "" {
		st, err := s.languageServers.Status(r.Context(), id)
		if err != nil {
			s.logger.Warn("lsp: probing servers", "channel_id", channelID, "error", err)
		}
		found = st
	}
	out := map[string]string{}
	for _, lang := range lsp.Languages() {
		switch st, ok := found[lang]; {
		case !ec.LanguageServerEnabled(lang):
			out[lang] = lspDisabled
		case ok:
			out[lang] = st
		default:
			out[lang] = lspUnknown
		}
	}
	writeHTTPJSON(w, http.StatusOK, lspStatusResponse{Languages: out, ContainerID: id}, s.logger)
}

// runningShell is the channel's running shell container's id, or "".
func (s *Server) runningShell(channelID string) string {
	for _, info := range s.containerRegistry.ListByChannel(channelID) {
		if info.Type == container.ContainerTypeShell && info.Status == container.ContainerStatusRunning {
			return info.ContainerID
		}
	}
	return ""
}

// handleLSP serves GET /api/channels/{id}/lsp?language=, a WebSocket
// carrying one JSON-RPC message a text frame to and from the language's
// server, run in the channel's shell container in the channel's directory.
// It refuses a language the channel's config turns off. A server missing
// from the image closes the socket with code 4404.
func (s *Server) handleLSP(w http.ResponseWriter, r *http.Request) {
	if !s.lspConfigured(w) {
		return
	}
	ctx := r.Context()
	channelID := r.PathValue("id")
	language := r.URL.Query().Get("language")
	if _, ok := lsp.Lookup(language); !ok {
		http.Error(w, "unknown language", http.StatusBadRequest)
		return
	}
	if !s.editorConfig(ctx, channelID).LanguageServerEnabled(language) {
		http.Error(w, "code intelligence is off for "+language, http.StatusForbidden)
		return
	}
	dirPath, parentDirPath, err := s.resolveWorkflowConfigPaths(ctx, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	containerID, err := s.containerRegistry.FindOrCreateShell(ctx, channelID, dirPath, parentDirPath)
	if err != nil {
		http.Error(w, "starting shell container: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	s.holdShell(containerID)
	defer s.unholdShell(containerID)

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(lsp.MaxMessageSize)
	editor := pumpConn(conn)

	// The editor's other workspace folders: the server learns of their
	// files changing on disk too, such as a module created after it started.
	roots, _ := s.allDirPaths(ctx, channelID)
	extraDirs := roots[min(1, len(roots)):]
	err = s.languageServers.Serve(ctx, editor, containerID, dirPath, extraDirs, language)
	code, reason := websocket.CloseNormalClosure, ""
	switch {
	case err == nil:
	case errors.Is(err, lsp.ErrNotInstalled):
		code, reason = lspCloseNotInstalled, "not_installed"
	case errors.Is(err, lsp.ErrExited):
		code, reason = lspCloseExited, "exited"
	default:
		s.logger.Warn("lsp: serving", "channel_id", channelID, "language", language, "error", err)
		code, reason = lspCloseFailed, "failed"
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	// Wait for the editor's close reply, reading what it sent meanwhile:
	// closing with its messages unread resets the connection, and the
	// browser loses the close frame (1006, not why).
	_ = conn.SetReadDeadline(time.Now().Add(lspCloseWait))
	editor.drain()
}

// lspCloseWait is how long handleLSP waits for the editor's close reply.
const lspCloseWait = time.Second

// pumpedConn reads a WebSocket on one goroutine, so handleLSP can drain it
// once the server stops while a session may still be reading it.
type pumpedConn struct {
	*websocket.Conn
	// msgs carries the editor's messages, then the read error that ended
	// the pump.
	msgs chan pumpedMessage
}

type pumpedMessage struct {
	typ  int
	data []byte
	err  error
}

func pumpConn(conn *websocket.Conn) *pumpedConn {
	p := &pumpedConn{Conn: conn, msgs: make(chan pumpedMessage)}
	go func() {
		defer close(p.msgs)
		for {
			typ, data, err := conn.ReadMessage()
			p.msgs <- pumpedMessage{typ: typ, data: data, err: err}
			if err != nil {
				return
			}
		}
	}()
	return p
}

// ReadMessage returns the next message the editor sent; once the pump
// stopped and its error was read, net.ErrClosed.
func (p *pumpedConn) ReadMessage() (int, []byte, error) {
	m, ok := <-p.msgs
	if !ok {
		return 0, nil, net.ErrClosed
	}
	return m.typ, m.data, m.err
}

// drain discards messages until the pump stops: the editor closed, or the
// read deadline passed.
func (p *pumpedConn) drain() {
	for range p.msgs {
	}
}

// lspConfigured checks code intelligence is set up, writing the error when
// not.
func (s *Server) lspConfigured(w http.ResponseWriter) bool {
	if s.languageServers == nil || s.containerRegistry == nil || s.store == nil {
		http.Error(w, "code intelligence not configured", http.StatusNotImplemented)
		return false
	}
	return true
}

// holdShell keeps a shell container from removal while a language server
// runs in it, taking it back when a closed terminal pane had marked it.
func (s *Server) holdShell(containerID string) {
	s.shellMu.Lock()
	if s.lspSessions == nil {
		s.lspSessions = map[string]int{}
	}
	s.lspSessions[containerID]++
	s.shellMu.Unlock()
	s.claimShell(containerID)
}

// unholdShell lets the shell container go once no terminal pane or
// language server uses it.
func (s *Server) unholdShell(containerID string) {
	s.shellMu.Lock()
	if s.lspSessions[containerID]--; s.lspSessions[containerID] <= 0 {
		delete(s.lspSessions, containerID)
	}
	s.shellMu.Unlock()
	s.releaseShell(containerID)
}
