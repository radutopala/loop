package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/shellhistory"
)

func (s *ServerSuite) shellHistorySync(p *apiauth.Principal, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/shell-history/sync", bytes.NewBufferString(body))
	if p != nil {
		req = req.WithContext(apiauth.WithPrincipal(req.Context(), *p))
	}
	rec := httptest.NewRecorder()
	s.srv.handleShellHistorySync(rec, req)
	return rec
}

func (s *ServerSuite) TestShellHistorySync() {
	owner := &apiauth.Principal{Kind: apiauth.KindOwner}
	shell := &apiauth.Principal{Kind: apiauth.KindAgent, ContainerID: "shell-1", ChannelID: "wt-1", DirPath: "/proj/.wt/a"}
	chat := &apiauth.Principal{Kind: apiauth.KindAgent, ContainerID: "agent-1", ChannelID: "wt-1"}
	boom := errors.New("boom")

	main := &db.Channel{ChannelID: "ch-1", DirPath: "/proj"}
	wt := &db.Channel{ChannelID: "wt-1", DirPath: "/proj/.wt/a", ParentID: "ch-1", Worktree: true}
	thread := &db.Channel{ChannelID: "th-1", ParentID: "wt-1"}

	tests := []struct {
		name      string
		principal *apiauth.Principal
		size      int
		off       string
		shared    bool
		noReg     bool
		body      string
		setup     func(st *MockChannelLister)
		wantCode  int
		wantBody  string
		want      *shellhistory.SyncResponse
	}{
		{
			name: "owner adds a host command and gets the others' since after", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"host","session":"s1","after":4,"add":"make test\n"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("AddShellHistory", mock.Anything, "ch-1", "host", "s1", "make test", 50).Return(int64(9), nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"host"}, "s1", int64(4), 50).
					Return([]*db.ShellHistoryEntry{{ID: 5, Command: "ls"}, {ID: 7, Command: "pwd"}}, nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Last: 9, Size: 50, Commands: []string{"ls", "pwd"}},
		},
		{
			name: "a thread of a worktree thread shares the main channel's", principal: owner, size: 50,
			body: `{"channel_id":"th-1","target":"host","session":"s1","add":"  "}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "th-1").Return(thread, nil)
				st.On("GetChannel", mock.Anything, "wt-1").Return(wt, nil)
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"host"}, "s1", int64(0), 50).
					Return([]*db.ShellHistoryEntry{{ID: 3, Command: "ls"}}, nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Last: 3, Size: 50, Commands: []string{"ls"}},
		},
		{
			name: "nothing new keeps after", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"host","session":"s1","after":12}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"host"}, "s1", int64(12), 50).Return([]*db.ShellHistoryEntry(nil), nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Last: 12, Size: 50, Commands: []string{}},
		},
		{
			name: "a parent cycle stops at the walk's depth", principal: owner, size: 50,
			body: `{"channel_id":"c1","target":"host","session":"s1"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "c1").Return(&db.Channel{ChannelID: "c1", ParentID: "c2"}, nil)
				st.On("GetChannel", mock.Anything, "c2").Return(&db.Channel{ChannelID: "c2", ParentID: "c1"}, nil)
				st.On("ListShellHistory", mock.Anything, "c1", []string{"host"}, "s1", int64(0), 50).Return([]*db.ShellHistoryEntry(nil), nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Size: 50, Commands: []string{}},
		},
		{
			name: "a shell container syncs its main channel's docker history", principal: shell, size: 50,
			body: `{"channel_id":"elsewhere","target":"host","session":"s2","add":"ls"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "wt-1").Return(wt, nil)
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("AddShellHistory", mock.Anything, "ch-1", "docker", "s2", "ls", 50).Return(int64(2), nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"docker"}, "s2", int64(0), 50).Return([]*db.ShellHistoryEntry(nil), nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Last: 2, Size: 50, Commands: []string{}},
		},
		{
			name: "shared, a host shell lists the docker shells' commands too", principal: owner, size: 50, shared: true,
			body: `{"channel_id":"ch-1","target":"host","session":"s1","add":"make test"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("AddShellHistory", mock.Anything, "ch-1", "host", "s1", "make test", 50).Return(int64(9), nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"docker", "host"}, "s1", int64(0), 50).
					Return([]*db.ShellHistoryEntry{{ID: 4, Command: "go test ./..."}}, nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Last: 9, Size: 50, Commands: []string{"go test ./..."}},
		},
		{
			name: "shared, a docker shell lists the host shells' commands too", principal: shell, size: 50, shared: true,
			body: `{"session":"s2"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "wt-1").Return(wt, nil)
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"docker", "host"}, "s2", int64(0), 50).
					Return([]*db.ShellHistoryEntry(nil), nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Size: 50, Commands: []string{}},
		},
		{
			name: "shared, but with host shells off a docker shell lists its own", principal: shell, size: 50, shared: true, off: "host",
			body: `{"session":"s2"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "wt-1").Return(wt, nil)
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"docker"}, "s2", int64(0), 50).
					Return([]*db.ShellHistoryEntry(nil), nil)
			},
			wantCode: http.StatusOK, want: &shellhistory.SyncResponse{Size: 50, Commands: []string{}},
		},
		{
			name: "a channel that can't be read", principal: shell, size: 50,
			body: `{"session":"s2"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "wt-1").Return(nil, boom)
			},
			wantCode: http.StatusNotFound, wantBody: "looking up channel: boom",
		},
		{
			name: "an unknown channel", principal: owner, size: 50,
			body: `{"channel_id":"gone","target":"host","session":"s1"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "gone").Return(nil, nil)
			},
			wantCode: http.StatusNotFound, wantBody: "channel gone not found",
		},
		{
			name: "the chat agent's container is refused", principal: chat, size: 50,
			body: `{"session":"s2"}`, wantCode: http.StatusForbidden, wantBody: "only a shell container",
		},
		{
			name: "an agent without a registry is refused", principal: shell, size: 50, noReg: true,
			body: `{"session":"s2"}`, wantCode: http.StatusForbidden, wantBody: "only a shell container",
		},
		{
			name: "a plugin is refused", principal: &apiauth.Principal{Kind: apiauth.KindPlugin}, size: 50,
			body: `{"session":"s2"}`, wantCode: http.StatusForbidden, wantBody: "only a shell keeps",
		},
		{
			name: "no size turns both kinds off", principal: owner, size: 0,
			body: `{"session":"s1"}`, wantCode: http.StatusNotFound, wantBody: "shell history is off",
		},
		{
			name: "host shells' history off", principal: owner, size: 50, off: "host",
			body: `{"channel_id":"ch-1","target":"host","session":"s1","add":"ls"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
			},
			wantCode: http.StatusNotFound, wantBody: "shell history is off for host shells",
		},
		{
			name: "docker shells' history off", principal: shell, size: 50, off: "docker",
			body: `{"session":"s2","add":"ls"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "wt-1").Return(wt, nil)
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
			},
			wantCode: http.StatusNotFound, wantBody: "shell history is off for docker shells",
		},
		{
			name: "bad body", principal: owner, size: 50,
			body: `{`, wantCode: http.StatusBadRequest, wantBody: "invalid request body",
		},
		{
			name: "no session", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"host"}`, wantCode: http.StatusBadRequest, wantBody: "session is required",
		},
		{
			name: "owner without a channel", principal: owner, size: 50,
			body: `{"target":"host","session":"s1"}`, wantCode: http.StatusBadRequest, wantBody: "a channel_id and a target",
		},
		{
			name: "owner with an unknown target", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"vm","session":"s1"}`, wantCode: http.StatusBadRequest, wantBody: "a channel_id and a target",
		},
		{
			name: "add fails", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"host","session":"s1","add":"ls"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("AddShellHistory", mock.Anything, "ch-1", "host", "s1", "ls", 50).Return(int64(0), boom)
			},
			wantCode: http.StatusInternalServerError, wantBody: "boom",
		},
		{
			name: "list fails", principal: owner, size: 50,
			body: `{"channel_id":"ch-1","target":"host","session":"s1"}`,
			setup: func(st *MockChannelLister) {
				st.On("GetChannel", mock.Anything, "ch-1").Return(main, nil)
				st.On("ListShellHistory", mock.Anything, "ch-1", []string{"host"}, "s1", int64(0), 50).Return([]*db.ShellHistoryEntry(nil), boom)
			},
			wantCode: http.StatusInternalServerError, wantBody: "boom",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			st := new(MockChannelLister)
			if tt.setup != nil {
				tt.setup(st)
			}
			s.srv.store = st
			s.srv.playground.deps.store = st
			size := tt.size
			hist := config.ShellHistoryConfig{Docker: tt.off != "docker", Host: tt.off != "host", Shared: tt.shared, Size: size}
			s.srv.configs.load = func() (*config.Config, error) { return &config.Config{ShellHistory: hist}, nil }
			s.srv.containerRegistry = nil
			if !tt.noReg {
				reg := container.NewRegistry(nil)
				reg.Register(&container.ContainerInfo{ContainerID: "shell-1", ChannelID: "wt-1", Type: container.ContainerTypeShell})
				reg.Register(&container.ContainerInfo{ContainerID: "agent-1", ChannelID: "wt-1", Type: container.ContainerTypeAgent})
				s.srv.containerRegistry = reg
			}

			rec := s.shellHistorySync(tt.principal, tt.body)
			require.Equal(s.T(), tt.wantCode, rec.Code, rec.Body.String())
			if tt.want != nil {
				var got shellhistory.SyncResponse
				require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(s.T(), *tt.want, got)
			} else {
				require.Contains(s.T(), rec.Body.String(), tt.wantBody)
			}
			st.AssertExpectations(s.T())
		})
	}
}

func (s *ServerSuite) TestShellHistorySyncNotConfigured() {
	s.srv.store = nil
	rec := s.shellHistorySync(&apiauth.Principal{Kind: apiauth.KindOwner}, `{}`)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestShellHistorySyncGlobalConfigError() {
	s.srv.configs.load = func() (*config.Config, error) { return nil, errors.New("bad config") }
	rec := s.shellHistorySync(&apiauth.Principal{Kind: apiauth.KindOwner}, `{"session":"s"}`)
	require.Equal(s.T(), http.StatusNotFound, rec.Code)
}
