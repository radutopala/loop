package mcpbrowser

import (
	"context"
	"net/http"

	"github.com/stretchr/testify/require"
)

func (s *ServerSuite) TestDevTools() {
	tests := []struct {
		tool string
		args map[string]any
	}{
		{"get_cookies", map[string]any{"url": "https://example.com", "name": "sid"}},
		{"set_cookies", map[string]any{"cookies": []any{map[string]any{"name": "a", "value": "", "domain": "example.com", "httpOnly": true}}}},
		{"network_log", map[string]any{"op": "read", "header_pattern": "^set-cookie:", "limit": float64(5)}},
		{"net_export", map[string]any{"op": "start"}},
		{"cdp_send", map[string]any{"method": "Network.enable", "params": map[string]any{"maxTotalBufferSize": float64(1)}, "target": "browser"}},
		{"cdp_events", map[string]any{"pattern": "Page", "clear": true}},
		{"storage", map[string]any{"area": "local", "op": "set", "key": "k", "value": "v"}},
	}
	for _, tt := range tests {
		s.Run(tt.tool, func() {
			resp := actionResponse{Result: "done"}
			srv, _ := setupTest(s.T(), func(w http.ResponseWriter, r *http.Request) {
				_, action, params := decodeActionRequest(s.T(), r)
				require.Equal(s.T(), tt.tool, action)
				require.Equal(s.T(), tt.args, params)
				writeJSON(w, resp)
			})
			srv.EnableDevTools()
			session := connectClient(s.T(), srv)
			res := callTool(s.T(), session, tt.tool, tt.args)
			require.False(s.T(), res.IsError)
			require.Equal(s.T(), "done", getText(s.T(), res))

			resp = actionResponse{Error: "off"}
			res = callTool(s.T(), session, tt.tool, tt.args)
			require.True(s.T(), res.IsError)
			require.Contains(s.T(), getText(s.T(), res), tt.tool+" failed: off")
		})
	}
}

func (s *ServerSuite) TestDevToolsAreOptIn() {
	session := connectClient(s.T(), New("http://x", "ch-1", nil))
	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(s.T(), err)
	for _, tool := range tools.Tools {
		require.NotContains(s.T(), []string{"get_cookies", "set_cookies", "network_log", "net_export", "cdp_send", "cdp_events", "storage"}, tool.Name)
	}
}
