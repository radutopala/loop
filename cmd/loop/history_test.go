package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/shellhistory"
)

func (s *MainSuite) TestHistoryInitCmd() {
	tests := []struct {
		shell   string
		want    string
		wantErr string
	}{
		{shell: "bash", want: "__loop_hprompt"},
		{shell: "zsh", want: "__loop_hinit"},
		{shell: "fish", wantErr: `unsupported shell "fish": want bash or zsh`},
	}
	for _, tt := range tests {
		s.Run(tt.shell, func() {
			var out bytes.Buffer
			cmd := s.app.newHistoryInitCmd()
			cmd.SetOut(&out)
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs([]string{tt.shell})
			err := cmd.Execute()
			if tt.wantErr != "" {
				require.EqualError(s.T(), err, tt.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Contains(s.T(), out.String(), tt.want)
		})
	}
}

func (s *MainSuite) TestHistorySyncCmd() {
	tests := []struct {
		name    string
		channel string
		apiURL  bool
		want    shellhistory.SyncRequest
	}{
		{
			name:    "a host shell names its channel",
			channel: "ch-1",
			want:    shellhistory.SyncRequest{ChannelID: "ch-1", Target: "host", Session: "s1", After: 4, Add: "ls"},
		},
		{
			name:   "a Docker shell's token names its own, through LOOP_API_URL",
			apiURL: true,
			want:   shellhistory.SyncRequest{Target: "docker", Session: "s1", After: 4, Add: "ls"},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			var got shellhistory.SyncRequest
			h := func(w http.ResponseWriter, r *http.Request) {
				require.Equal(s.T(), shellhistory.SyncPath, r.URL.Path)
				require.NoError(s.T(), json.NewDecoder(r.Body).Decode(&got))
				_, _ = w.Write([]byte(`{"last":9,"size":50,"commands":["pwd"]}`))
			}
			s.T().Setenv(shellhistory.EnvChannel, tt.channel)
			s.T().Setenv("LOOP_API_URL", "")
			if tt.apiURL {
				s.useAPI(func(http.ResponseWriter, *http.Request) { s.T().Error("the config's API was called") })
				srv := httptest.NewServer(http.HandlerFunc(h))
				s.T().Cleanup(srv.Close)
				s.T().Setenv("LOOP_API_URL", srv.URL)
			} else {
				s.useAPI(h)
			}
			s.app.apiClient = http.DefaultClient

			var out bytes.Buffer
			cmd := s.app.newHistorySyncCmd()
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"--session", "s1", "--after", "4", "--add", "ls"})
			require.NoError(s.T(), cmd.ExecuteContext(context.Background()))
			require.Equal(s.T(), tt.want, got)
			require.Equal(s.T(), "9\x0050\x00pwd\x00", out.String())
		})
	}
}

func (s *MainSuite) TestHistorySyncCmdError() {
	s.T().Setenv(shellhistory.EnvChannel, "ch-1")
	s.T().Setenv("LOOP_API_URL", "")
	s.useAPI(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "shell history is off", http.StatusNotFound)
	})
	s.app.apiClient = http.DefaultClient
	cmd := s.app.newHistorySyncCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--session", "s1"})
	require.EqualError(s.T(), cmd.Execute(), "syncing shell history: 404 Not Found: shell history is off")
}
