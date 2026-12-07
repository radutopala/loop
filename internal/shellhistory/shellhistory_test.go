package shellhistory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ShellHistorySuite struct {
	suite.Suite
}

func TestShellHistorySuite(t *testing.T) {
	suite.Run(t, new(ShellHistorySuite))
}

func (s *ShellHistorySuite) TestScript() {
	tests := []struct {
		shell   string
		want    []string
		wantErr string
	}{
		{shell: "bash", want: []string{"__loop_hboot=" + shellQuote(BashBoot) + "\n", "__loop_hprompt"}},
		{shell: "zsh", want: []string{"add-zsh-hook precmd __loop_hinit"}},
		{shell: "fish", wantErr: `unsupported shell "fish": want bash or zsh`},
	}
	for _, tt := range tests {
		s.Run(tt.shell, func() {
			got, err := Script(tt.shell)
			if tt.wantErr != "" {
				require.EqualError(s.T(), err, tt.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.NotContains(s.T(), got, "@BOOT@")
			for _, w := range tt.want {
				require.Contains(s.T(), got, w)
			}
		})
	}
}

func (s *ShellHistorySuite) TestShellQuote() {
	require.Equal(s.T(), `'a b'`, shellQuote("a b"))
	require.Equal(s.T(), `'it'\''s'`, shellQuote("it's"))
}

func (s *ShellHistorySuite) TestSync() {
	req := SyncRequest{ChannelID: "ch-1", Target: "host", Session: "s1", After: 3, Add: "ls"}
	tests := []struct {
		name    string
		handler http.HandlerFunc
		url     string
		want    *SyncResponse
		wantErr string
	}{
		{
			name: "returns the response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(s.T(), http.MethodPost, r.Method)
				require.Equal(s.T(), SyncPath, r.URL.Path)
				require.Equal(s.T(), "application/json", r.Header.Get("Content-Type"))
				var got SyncRequest
				require.NoError(s.T(), json.NewDecoder(r.Body).Decode(&got))
				require.Equal(s.T(), req, got)
				_, _ = w.Write([]byte(`{"last":9,"size":50,"commands":["pwd"]}`))
			},
			want: &SyncResponse{Last: 9, Size: 50, Commands: []string{"pwd"}},
		},
		{
			name: "a refusal",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "shell history is off", http.StatusNotFound)
			},
			wantErr: "syncing shell history: 404 Not Found: shell history is off",
		},
		{
			name: "a bad body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{`))
			},
			wantErr: "syncing shell history: unexpected EOF",
		},
		{
			name:    "a bad URL",
			url:     "://bad",
			wantErr: `parse "://bad/api/shell-history/sync": missing protocol scheme`,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			url := tt.url
			if tt.handler != nil {
				srv := httptest.NewServer(tt.handler)
				defer srv.Close()
				url = srv.URL
			}
			got, err := Sync(context.Background(), http.DefaultClient, url, req)
			if tt.wantErr != "" {
				require.EqualError(s.T(), err, tt.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tt.want, got)
		})
	}
}

func (s *ShellHistorySuite) TestSyncUnreachable() {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := Sync(context.Background(), http.DefaultClient, url, SyncRequest{Session: "s"})
	require.Error(s.T(), err)
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func (s *ShellHistorySuite) TestWriteRecords() {
	var b strings.Builder
	require.NoError(s.T(), WriteRecords(&b, &SyncResponse{Last: 12, Size: 50, Commands: []string{"ls", "echo a\necho b"}}))
	require.Equal(s.T(), "12\x0050\x00ls\x00echo a\necho b\x00", b.String())

	require.EqualError(s.T(), WriteRecords(failWriter{}, &SyncResponse{}), "closed")
}
