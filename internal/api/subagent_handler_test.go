package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/testutil"
)

func (s *ServerSuite) TestGetSubagent() {
	project := filepath.Join("/home/testuser", ".claude", "projects", osutil.EncodeClaudeProjectPath("/work/proj"))
	dir := filepath.Join(project, "sess-1", "subagents")
	transcriptPath := filepath.Join(dir, "agent-a1b2.jsonl")
	metaPath := filepath.Join(dir, "agent-a1b2.meta.json")
	channel := &db.Channel{ChannelID: "ch-1", DirPath: "/work/proj"}
	noSession := "/api/channels/ch-1/live/tasks/a1b2/transcript"
	sessions := []fs.DirEntry{fakeDirEntry{name: "notes.jsonl"}, fakeDirEntry{name: "sess-0", isDir: true}, fakeDirEntry{name: "sess-1", isDir: true}}
	line := `{"type":"assistant","uuid":"u1","message":{"content":[{"type":"text","text":"hi"}]}}`

	tests := []struct {
		name    string
		url     string
		channel *db.Channel
		homeErr error
		readErr error
		meta    string
		metaErr error
		// Without ?session=: the project's entries, and the session holding
		// the transcript among them ("" for none).
		entries  []fs.DirEntry
		listErr  error
		found    string
		wantCode int
		wantDesc string
		wantDone bool
	}{
		{name: "finished", channel: channel, meta: `{"description":"Review","finished":true}`, wantCode: http.StatusOK, wantDesc: "Review", wantDone: true},
		{name: "running", channel: channel, meta: `{"description":"Review"}`, wantCode: http.StatusOK, wantDesc: "Review"},
		{name: "no meta yet", channel: channel, metaErr: errors.New("missing"), wantCode: http.StatusOK},
		{name: "bad meta", channel: channel, meta: `{`, wantCode: http.StatusOK},
		{name: "bad task id", url: "/api/channels/ch-1/live/tasks/A..B/transcript?session=sess-1", wantCode: http.StatusBadRequest},
		{name: "looks the session up", url: noSession, channel: channel, meta: `{"finished":true}`, entries: sessions, found: "sess-1", wantCode: http.StatusOK, wantDone: true},
		{name: "session not found", url: noSession, channel: channel, entries: sessions, wantCode: http.StatusNotFound},
		{name: "project unreadable", url: noSession, channel: channel, listErr: errors.New("missing"), wantCode: http.StatusNotFound},
		{name: "path session", url: "/api/channels/ch-1/live/tasks/a1b2/transcript?session=x/sess-1", wantCode: http.StatusBadRequest},
		{name: "channel not found", wantCode: http.StatusNotFound},
		{name: "no project dir", channel: &db.Channel{ChannelID: "ch-1"}, wantCode: http.StatusBadRequest},
		{name: "home dir fails", channel: channel, homeErr: errors.New("no home"), wantCode: http.StatusInternalServerError},
		{name: "no transcript", channel: channel, readErr: errors.New("missing"), wantCode: http.StatusNotFound},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.srv.registerLiveRoutes(s.mux)
			sys := new(testutil.MockSystem)
			s.srv.sys = sys
			sys.On("UserHomeDir").Return("/home/testuser", tc.homeErr).Maybe()
			if tc.readErr != nil {
				sys.On("ReadFile", transcriptPath).Return(nil, tc.readErr).Maybe()
			} else {
				sys.On("ReadFile", transcriptPath).Return([]byte(line), nil).Maybe()
			}
			if tc.metaErr != nil {
				sys.On("ReadFile", metaPath).Return(nil, tc.metaErr).Maybe()
			} else {
				sys.On("ReadFile", metaPath).Return([]byte(tc.meta), nil).Maybe()
			}
			sys.On("ReadDir", project).Return(tc.entries, tc.listErr).Maybe()
			for _, e := range tc.entries {
				var err error
				if e.Name() != tc.found {
					err = errors.New("missing")
				}
				sys.On("Stat", filepath.Join(project, e.Name(), "subagents", "agent-a1b2.jsonl")).Return(nil, err).Maybe()
			}
			s.store.On("GetChannel", mock.Anything, "ch-1").Return(tc.channel, nil).Maybe()

			url := tc.url
			if url == "" {
				url = "/api/channels/ch-1/live/tasks/a1b2/transcript?session=sess-1"
			}
			w := httptest.NewRecorder()
			s.mux.ServeHTTP(w, httptest.NewRequest("GET", url, nil))

			require.Equal(s.T(), tc.wantCode, w.Code, w.Body.String())
			if tc.wantCode != http.StatusOK {
				return
			}
			var resp subagentResponse
			require.NoError(s.T(), json.Unmarshal(w.Body.Bytes(), &resp))
			require.Equal(s.T(), "sess-1", resp.SessionID)
			require.Equal(s.T(), tc.wantDesc, resp.Description)
			require.Equal(s.T(), tc.wantDone, resp.Finished)
			require.Len(s.T(), resp.Items, 1)
			require.Equal(s.T(), "hi", resp.Items[0].Data.Content)
		})
	}
}

func TestSubagentItems(t *testing.T) {
	ts := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	lines := []string{
		`{"type":"fork-context-ref","uuid":"f"}`,
		`not json`,
		`{"type":"user","uuid":"u0","timestamp":"2026-12-08T10:00:00Z","message":{"content":"Do the review"}}`,
		`{"type":"user","uuid":"u1","message":{"content":""}}`,
		`{"type":"user","uuid":"u2","message":{"content":42}}`,
		`{"type":"assistant","uuid":"a1","message":{"content":[{"type":"thinking","thinking":"plan"},{"type":"thinking","thinking":""},{"type":"text","text":""}]}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-08T10:00:00Z","message":{"content":[{"type":"text","text":"Looking"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","uuid":"u3","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a.go"},{"type":"text","text":"note"},{"type":"image"}]}}`,
		`{"type":"user","uuid":"u4","message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":[{"type":"text","text":"x"},{"type":"image"},{"type":"tool_reference"}]}]}}`,
		`{"type":"user","uuid":"u5","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":{"bad":1}}]}}`,
		`{"type":"attachment","uuid":"at"}`,
	}
	data := []byte(lines[0])
	for _, l := range lines[1:] {
		data = append(append(data, '\n'), l...)
	}

	items := subagentItems("ch-1", data)

	msg := func(id string, text string, bot bool, at time.Time) *messageResponse {
		author := "Prompt"
		if bot {
			author = "Subagent"
		}
		return &messageResponse{ChannelID: "ch-1", MsgID: id, AuthorName: author, Content: text, IsBot: bot, IsProcessed: true, CreatedAt: at}
	}
	want := []timelineItem{
		{Kind: "message", Data: msg("subagent-u0-0", "Do the review", false, ts)},
		{Kind: "thinking", Text: "plan"},
		{Kind: "message", Data: msg("subagent-a2-0", "Looking", true, ts)},
		{Kind: "tool_use", ToolUseID: "t1", ToolName: "Bash", ToolInput: "ls"},
		{Kind: "tool_result", ToolUseID: "t1", Text: "a.go"},
		{Kind: "message", Data: msg("subagent-u3-1", "note", false, time.Time{})},
		{Kind: "tool_result", ToolUseID: "t2", IsError: true, Text: "x\n[image]"},
		{Kind: "tool_result", ToolUseID: "t3"},
	}
	for i := range want {
		want[i].ID = int64(i + 1)
		want[i].Position = int64(i + 1)
	}
	require.Equal(t, want, items)
}

func TestSubagentItemsEmpty(t *testing.T) {
	require.Equal(t, []timelineItem{}, subagentItems("ch-1", nil))
}
