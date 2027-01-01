package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/lsp"
)

type mockLanguageServers struct {
	mock.Mock
}

func (m *mockLanguageServers) Status(ctx context.Context, containerID string) (map[string]string, error) {
	args := m.Called(ctx, containerID)
	st, _ := args.Get(0).(map[string]string)
	return st, args.Error(1)
}

func (m *mockLanguageServers) Serve(ctx context.Context, conn lsp.Conn, containerID, workDir string, extraDirs []string, language string) error {
	return m.Called(ctx, conn, containerID, workDir, extraDirs, language).Error(0)
}

type LSPHandlerSuite struct {
	suite.Suite
	store   *MockChannelLister
	reg     *mockContainerManager
	term    *MockTerminalManager
	servers *mockLanguageServers
	srv     *Server
	dir     string
	editor  config.EditorConfig
	// extraDirs is the global config's extra_dirs.
	extraDirs []string
	ts        *httptest.Server
}

func TestLSPHandlerSuite(t *testing.T) { suite.Run(t, new(LSPHandlerSuite)) }

func (s *LSPHandlerSuite) SetupTest() {
	s.dir = s.T().TempDir()
	s.store = new(MockChannelLister)
	s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: s.dir}, nil).Maybe()
	s.store.On("GetChannel", mock.Anything, "nope").Return(nil, nil).Maybe()
	s.reg = &mockContainerManager{byChannel: []*container.ContainerInfo{
		{ContainerID: "sh-1", ChannelID: "ch-1", Type: container.ContainerTypeShell, Status: container.ContainerStatusRunning},
	}}
	s.term = new(MockTerminalManager)
	s.servers = new(mockLanguageServers)
	s.editor = config.DefaultEditorConfig()
	s.extraDirs = nil
	s.srv = untrustedProjectLoads(NewServer(nil, nil, nil, s.store, nil, testLogger()))
	s.srv.configs.load = func() (*config.Config, error) { return &config.Config{Editor: s.editor, ExtraDirs: s.extraDirs}, nil }
	s.srv.SetContainerRegistry(s.reg)
	s.srv.termManager = s.term
	s.srv.SetLanguageServers(s.servers)
	mux := http.NewServeMux()
	s.srv.registerFileRoutes(mux)
	s.ts = httptest.NewServer(mux)
}

func (s *LSPHandlerSuite) TearDownTest() { s.ts.Close() }

func (s *LSPHandlerSuite) get(path string) *http.Response {
	resp, err := http.Get(s.ts.URL + path)
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (s *LSPHandlerSuite) dial(language string) *websocket.Conn {
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.ts.URL, "http")+"/api/channels/ch-1/lsp?language="+language, nil)
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return conn
}

func (s *LSPHandlerSuite) lspSessions(containerID string) int {
	s.srv.shellMu.Lock()
	defer s.srv.shellMu.Unlock()
	return s.srv.lspSessions[containerID]
}

func (s *LSPHandlerSuite) TestNotConfigured() {
	s.srv.languageServers = nil
	require.Equal(s.T(), http.StatusNotImplemented, s.get("/api/channels/ch-1/lsp?language=go").StatusCode)
	require.Equal(s.T(), http.StatusNotImplemented, s.get("/api/channels/ch-1/lsp/status").StatusCode)
}

func (s *LSPHandlerSuite) TestRefused() {
	tests := []struct {
		name  string
		path  string
		setup func()
		want  int
	}{
		{name: "unknown language", path: "/api/channels/ch-1/lsp?language=cobol", want: http.StatusBadRequest},
		{name: "language off", path: "/api/channels/ch-1/lsp?language=rust", want: http.StatusForbidden,
			setup: func() { s.editor.LanguageServers = map[string]bool{"rust": false} }},
		{name: "code intelligence off", path: "/api/channels/ch-1/lsp?language=go", want: http.StatusForbidden,
			setup: func() { s.editor.CodeIntelligence = false }},
		{name: "unknown channel", path: "/api/channels/nope/lsp?language=go", want: http.StatusNotFound},
		{name: "no shell container", path: "/api/channels/ch-1/lsp?language=go", want: http.StatusServiceUnavailable,
			setup: func() {
				s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("", errors.New("docker down"))
			}},
		{name: "not a websocket", path: "/api/channels/ch-1/lsp?language=go", want: http.StatusBadRequest,
			setup: func() {
				s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("sh-1", nil)
				s.term.On("LiveSessions", "sh-1").Return(0)
				s.reg.On("ScheduleRemove", "sh-1", mock.Anything)
			}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.setup != nil {
				tt.setup()
			}
			require.Equal(s.T(), tt.want, s.get(tt.path).StatusCode)
			s.servers.AssertNotCalled(s.T(), "Serve", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func (s *LSPHandlerSuite) TestServeCloses() {
	tests := []struct {
		name   string
		err    error
		code   int
		reason string
	}{
		{name: "editor left", code: websocket.CloseNormalClosure},
		{name: "not installed", err: lsp.ErrNotInstalled, code: lspCloseNotInstalled, reason: "not_installed"},
		{name: "server exited", err: lsp.ErrExited, code: lspCloseExited, reason: "exited"},
		{name: "failed", err: errors.New("exec failed"), code: lspCloseFailed, reason: "failed"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("sh-1", nil)
			s.term.On("LiveSessions", "sh-1").Return(0)
			released := make(chan struct{})
			s.reg.On("ScheduleRemove", "sh-1", mock.Anything).Run(func(mock.Arguments) { close(released) })
			s.servers.On("Serve", mock.Anything, mock.Anything, "sh-1", s.dir, []string{}, "go").Return(tt.err).Run(func(args mock.Arguments) {
				require.Equal(s.T(), 1, s.lspSessions("sh-1"), "the shell is held while the server runs")
				conn := args.Get(1).(lsp.Conn)
				_, msg, err := conn.ReadMessage()
				require.NoError(s.T(), err)
				require.NoError(s.T(), conn.WriteMessage(websocket.TextMessage, append([]byte("echo "), msg...)))
			})

			conn := s.dial("go")
			require.NoError(s.T(), conn.WriteMessage(websocket.TextMessage, []byte(`{"id":1}`)))
			_, msg, err := conn.ReadMessage()
			require.NoError(s.T(), err)
			require.Equal(s.T(), `echo {"id":1}`, string(msg))
			_, _, err = conn.ReadMessage()
			var ce *websocket.CloseError
			require.ErrorAs(s.T(), err, &ce)
			require.Equal(s.T(), tt.code, ce.Code)
			require.Equal(s.T(), tt.reason, ce.Text)

			<-released
			require.Zero(s.T(), s.lspSessions("sh-1"))
		})
	}
}

// A server that ends before reading what the editor sent (initialize, as a
// cold container is probed) waits for the editor's close reply, reading what
// it sent: closing with its messages unread resets the connection, and the
// browser loses the close frame.
func (s *LSPHandlerSuite) TestCloseWaitsForTheEditor() {
	s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("sh-1", nil)
	s.term.On("LiveSessions", "sh-1").Return(0)
	s.reg.On("ScheduleRemove", "sh-1", mock.Anything)
	sent := make(chan struct{})
	s.servers.On("Serve", mock.Anything, mock.Anything, "sh-1", s.dir, []string{}, "rust").Return(lsp.ErrNotInstalled).Run(func(mock.Arguments) {
		<-sent
	})

	conn := s.dial("rust")
	conn.SetCloseHandler(func(int, string) error { return nil }) // no reply yet
	for range 3 {
		require.NoError(s.T(), conn.WriteMessage(websocket.TextMessage, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)))
	}
	close(sent)
	_, _, err := conn.ReadMessage()
	var ce *websocket.CloseError
	require.ErrorAs(s.T(), err, &ce)
	require.Equal(s.T(), lspCloseNotInstalled, ce.Code)

	raw := conn.UnderlyingConn()
	require.NoError(s.T(), raw.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	_, err = raw.Read(make([]byte, 1))
	var ne net.Error
	require.ErrorAs(s.T(), err, &ne, "the daemon keeps the socket open for the reply")
	require.True(s.T(), ne.Timeout())

	require.NoError(s.T(), conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
	require.NoError(s.T(), raw.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = raw.Read(make([]byte, 1))
	require.ErrorIs(s.T(), err, io.EOF, "the daemon closes once the editor replied")
}

// The server hears of changes in the channel's extra directories too.
func (s *LSPHandlerSuite) TestServesExtraDirs() {
	s.extraDirs = []string{"/x", "/y"}
	s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("sh-1", nil)
	s.term.On("LiveSessions", "sh-1").Return(0)
	released := make(chan struct{})
	s.reg.On("ScheduleRemove", "sh-1", mock.Anything).Run(func(mock.Arguments) { close(released) })
	s.servers.On("Serve", mock.Anything, mock.Anything, "sh-1", s.dir, []string{"/x", "/y"}, "go").Return(nil)

	s.dial("go")
	<-released
	s.servers.AssertExpectations(s.T())
}

// The server sees the editor leave as a read error.
func (s *LSPHandlerSuite) TestEditorLeaves() {
	s.reg.On("FindOrCreateShell", mock.Anything, "ch-1", s.dir, "").Return("sh-1", nil)
	s.term.On("LiveSessions", "sh-1").Return(0)
	released := make(chan struct{})
	s.reg.On("ScheduleRemove", "sh-1", mock.Anything).Run(func(mock.Arguments) { close(released) })
	s.servers.On("Serve", mock.Anything, mock.Anything, "sh-1", s.dir, []string{}, "go").Return(nil).Run(func(args mock.Arguments) {
		conn := args.Get(1).(lsp.Conn)
		_, _, err := conn.ReadMessage()
		var ce *websocket.CloseError
		require.ErrorAs(s.T(), err, &ce)
		require.Equal(s.T(), websocket.CloseGoingAway, ce.Code)
		_, _, err = conn.ReadMessage()
		require.ErrorIs(s.T(), err, net.ErrClosed)
	})

	conn := s.dial("go")
	require.NoError(s.T(), conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second)))
	<-released
}

func (s *LSPHandlerSuite) TestHoldTakesBackAMarkedShell() {
	s.reg.byChannel[0].Status = container.ContainerStatusPendingRemoval
	s.reg.On("Reclaim", "sh-1").Return(true)
	s.srv.holdShell("sh-1")
	s.reg.AssertCalled(s.T(), "Reclaim", "sh-1")

	// A second server keeps the container when the first ends.
	s.reg.byChannel[0].Status = container.ContainerStatusRunning
	s.srv.holdShell("sh-1")
	s.srv.unholdShell("sh-1")
	require.Equal(s.T(), 1, s.lspSessions("sh-1"))
	s.reg.AssertNotCalled(s.T(), "ScheduleRemove", mock.Anything, mock.Anything)
}

func (s *LSPHandlerSuite) status() lspStatusResponse {
	resp := s.get("/api/channels/ch-1/lsp/status")
	require.Equal(s.T(), http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(s.T(), err)
	var got lspStatusResponse
	require.NoError(s.T(), json.Unmarshal(body, &got))
	return got
}

func (s *LSPHandlerSuite) TestStatus() {
	tests := []struct {
		name      string
		setup     func()
		want      map[string]string
		container string
	}{
		{name: "no shell container", setup: func() {
			s.reg.byChannel = []*container.ContainerInfo{
				{ContainerID: "ag-1", ChannelID: "ch-1", Type: container.ContainerTypeAgent, Status: container.ContainerStatusRunning},
				{ContainerID: "sh-1", ChannelID: "ch-1", Type: container.ContainerTypeShell, Status: container.ContainerStatusPendingRemoval},
			}
			s.editor.LanguageServers = map[string]bool{"rust": false}
		}, want: map[string]string{"blood": lspUnknown, "go": lspUnknown, "python": lspUnknown, "rust": lspDisabled, "typescript": lspUnknown}},
		{name: "running shell", setup: func() {
			s.servers.On("Status", mock.Anything, "sh-1").Return(map[string]string{"blood": lsp.NotInstalled, "go": lsp.Available, "python": lsp.NotInstalled, "rust": lsp.Available, "typescript": lsp.Available}, nil)
			s.editor.LanguageServers = map[string]bool{"rust": false}
		}, want: map[string]string{"blood": lsp.NotInstalled, "go": lsp.Available, "python": lsp.NotInstalled, "rust": lspDisabled, "typescript": lsp.Available}, container: "sh-1"},
		{name: "probe fails", setup: func() {
			s.servers.On("Status", mock.Anything, "sh-1").Return(nil, errors.New("exec failed"))
		}, want: map[string]string{"blood": lspUnknown, "go": lspUnknown, "python": lspUnknown, "rust": lspUnknown, "typescript": lspUnknown}, container: "sh-1"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			tt.setup()
			got := s.status()
			require.Equal(s.T(), tt.want, got.Languages)
			require.Equal(s.T(), tt.container, got.ContainerID)
		})
	}
}
