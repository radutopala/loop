package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
)

// asJSON is v as a decoded event's data holds it.
func asJSON(t *testing.T, v any) any {
	data, err := json.Marshal(v)
	require.NoError(t, err)
	var out any
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

type EventsHubSuite struct {
	suite.Suite
}

// holdUntilClientDisconnects blocks the test's WebSocket handler until the
// client closes the connection. Using select {} here leaks the handler
// goroutine — httptest.Server.Close does not force-close hijacked conns,
// so handlers that don't observe the client disconnect outlive the test.
// Under -race + parallel ./... that accumulation pushes the binary past
// its timeout; reading from the conn lets the goroutine exit cleanly.
func holdUntilClientDisconnects(conn *websocket.Conn) {
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func TestEventsHubSuite(t *testing.T) {
	suite.Run(t, new(EventsHubSuite))
}

func (s *EventsHubSuite) TestNewEventsHub() {
	hub := NewEventsHub(testLogger())
	require.NotNil(s.T(), hub)
	require.NotNil(s.T(), hub.subscribers)
}

func (s *EventsHubSuite) TestRegisterUnregister() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		ec := hub.Register(conn, []string{"ch-1"})
		defer hub.Unregister(ec)

		hub.mu.RLock()
		require.Len(s.T(), hub.subscribers, 1)
		hub.mu.RUnlock()
		// Keep connection open briefly
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(200 * time.Millisecond)

	hub.mu.RLock()
	require.Empty(s.T(), hub.subscribers)
	hub.mu.RUnlock()
}

func (s *EventsHubSuite) TestBroadcastToAll() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Subscribe to all channels (empty filter)
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessageCreated("ch-1", events.MessageEventData{
		MsgID:      "msg-1",
		AuthorName: "alice",
		Content:    "hello",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "message.created", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	require.Greater(s.T(), evt.Timestamp, int64(0))
}

func (s *EventsHubSuite) TestBroadcastFilteredByChannel() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, []string{"ch-2"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	// Send to ch-1 — subscriber is on ch-2, should not receive
	hub.BroadcastMessageCreated("ch-1", events.MessageEventData{Content: "nope"})

	// Send to ch-2 — subscriber should receive
	hub.BroadcastAgentStatus("ch-2", events.AgentStatusEventData{Status: "running"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.status", evt.Type)
	require.Equal(s.T(), "ch-2", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentStatus() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentStatus("ch-1", events.AgentStatusEventData{Status: "error", Error: "boom"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.status", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentStatusBypassesFilter() {
	tests := []struct {
		name string
		data events.AgentStatusEventData
	}{
		// A run another agent started with send_message carries no thread.
		{"channel run", events.AgentStatusEventData{Status: "running", Trigger: "bot"}},
		{"task thread run", events.AgentStatusEventData{Status: "completed", ThreadID: "task-thread-1"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			hub := NewEventsHub(testLogger())

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := wsUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				// Subscribe to ch-other only — NOT the run's channel
				hub.Register(conn, []string{"ch-other"})
				holdUntilClientDisconnects(conn)
			}))
			defer srv.Close()

			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			require.NoError(s.T(), err)
			defer conn.Close()

			time.Sleep(50 * time.Millisecond)

			hub.BroadcastAgentStatus("ch-run", tc.data)

			_, msg, err := conn.ReadMessage()
			require.NoError(s.T(), err)

			var evt Event
			require.NoError(s.T(), json.Unmarshal(msg, &evt))
			require.Equal(s.T(), "agent.status", evt.Type)
			require.Equal(s.T(), "ch-run", evt.ChannelID)
		})
	}
}

func (s *EventsHubSuite) TestBroadcastToolUse() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastToolUse("ch-1", events.ToolUseEventData{ToolName: "Bash", Input: "go test"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "tool.use", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentThinking() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentThinking("ch-1", events.AgentThinkingEventData{Text: "deep thoughts"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventAgentThinking, evt.Type)
	require.Equal(s.T(), "agent.thinking", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastToolResult() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastToolResult("ch-1", events.ToolResultEventData{
		ToolUseID: "toolu_1",
		Output:    "file contents",
		IsError:   false,
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventToolResult, evt.Type)
	require.Equal(s.T(), "tool.result", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentActivity() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentActivity("ch-1", events.AgentActivityEventData{Activity: "model", Model: "claude-opus-4-6"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.activity", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastMessageStreaming() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessageStreaming("ch-1", events.MessageStreamingData{Content: "partial..."})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "message.streaming", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastChannelCreated() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastChannelCreated("parent-1", "thread-1")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channel.created", evt.Type)
	require.Equal(s.T(), "parent-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastChannelDeleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastChannelDeleted("ch-1")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channel.deleted", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastChannelUpdated() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Subscribe to a different channel — Global:true should still deliver.
		hub.Register(conn, []string{"ch-other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastChannelUpdated(events.ChannelUpdatedData{
		ChannelID:     "ch-1",
		Branch:        "feat/x",
		Commit:        "abc1234",
		DiffAdditions: 3,
		DiffDeletions: 1,
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channel.updated", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	data, ok := evt.Data.(map[string]any)
	require.True(s.T(), ok)
	require.Equal(s.T(), "feat/x", data["branch"])
	require.Equal(s.T(), "abc1234", data["commit"])
}

// channels.reordered is Global, carrying the parent and its new order.
func (s *EventsHubSuite) TestBroadcastChannelsReordered() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, []string{"ch-other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastChannelsReordered("p", []string{"b", "a"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channels.reordered", evt.Type)
	require.Equal(s.T(), map[string]any{"parent_id": "p", "order": []any{"b", "a"}}, evt.Data)
}

// review.status must be Global so a client subscribed to channel A
// still gets the pill update when a background review on channel B
// finishes — otherwise the FE filter at the hub drops the event.
func (s *EventsHubSuite) TestBroadcastReviewStatusIsGlobal() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Subscribe only to ch-other; review.status on ch-1 must still arrive.
		hub.Register(conn, []string{"ch-other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastReviewStatus("ch-1", events.ReviewStatusEventData{Status: "ready"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "review.status", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	data, ok := evt.Data.(map[string]any)
	require.True(s.T(), ok)
	require.Equal(s.T(), "ready", data["status"])
}

func (s *EventsHubSuite) TestBroadcastChannelLocked() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastChannelLocked("ch-1", true)

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channel.locked", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	data, ok := evt.Data.(map[string]any)
	require.True(s.T(), ok)
	require.Equal(s.T(), true, data["locked"])
}

func (s *EventsHubSuite) TestBroadcastPromptSuggestion() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastPromptSuggestion("ch-1", events.PromptSuggestionEventData{Suggestion: "now add tests"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.prompt_suggestion", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	require.Equal(s.T(), map[string]any{"suggestion": "now add tests"}, evt.Data)
}

func (s *EventsHubSuite) TestBroadcastChannelAgentConfig() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, []string{"other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	// Global, so a client subscribed to other channels still gets it.
	hub.BroadcastChannelAgentConfig("ch-1", "claude-opus-5-5", "high")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "channel.agent_config", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	require.Equal(s.T(), map[string]any{"model_override": "claude-opus-5-5", "effort_override": "high"}, evt.Data)
}

// TestBroadcastLearnEvents covers the learn events, which are global: a
// client subscribed to other channels still gets them (nobody is subscribed
// to a hidden learn thread yet).
func (s *EventsHubSuite) TestBroadcastLearnEvents() {
	filed := &db.LearnProposal{ID: 2, ChannelID: "ch-1", Kind: db.LearnKindRename, Status: db.LearnPending}
	withdrawn := &db.LearnProposal{ID: 1, ChannelID: "ch-1", Kind: db.LearnKindRename, Status: db.LearnWithdrawn, WithdrawnReason: "stale"}
	tests := []struct {
		name      string
		broadcast func(*EventsHub)
		wantType  string
		wantData  map[string]any
	}{
		{
			name:      "channel learn",
			broadcast: func(hub *EventsHub) { hub.BroadcastChannelLearn("ch-1", "on") },
			wantType:  "channel.learn",
			wantData:  map[string]any{"learn": "on"},
		},
		{
			name:      "learn started",
			broadcast: func(hub *EventsHub) { hub.BroadcastLearnStarted("ch-1", "learn-1") },
			wantType:  "learn.started",
			wantData:  map[string]any{"learn_channel_id": "learn-1"},
		},
		{
			name:      "learn proposals",
			broadcast: func(hub *EventsHub) { hub.BroadcastLearnProposals("ch-1", []*db.LearnProposal{filed}, nil) },
			wantType:  "learn.proposals",
			wantData:  map[string]any{"proposals": []any{asJSON(s.T(), filed)}},
		},
		{
			name: "learn proposals with withdrawals",
			broadcast: func(hub *EventsHub) {
				hub.BroadcastLearnProposals("ch-1", []*db.LearnProposal{}, []*db.LearnProposal{withdrawn})
			},
			wantType: "learn.proposals",
			wantData: map[string]any{"proposals": []any{}, "withdrawn": []any{asJSON(s.T(), withdrawn)}},
		},
		{
			name:      "channel explain",
			broadcast: func(hub *EventsHub) { hub.BroadcastChannelExplain("ch-1", "off") },
			wantType:  "channel.explain",
			wantData:  map[string]any{"explain": "off"},
		},
		{
			name: "explain updated",
			broadcast: func(hub *EventsHub) {
				hub.BroadcastExplainUpdated(&db.Explanation{ID: 2, ChannelID: "ch-1", MessageID: "ask-1", ExplainChannelID: "explain-1", Status: db.ExplainDone, Content: "ok"})
			},
			wantType: "explain.updated",
			wantData: map[string]any{
				"id": float64(2), "channel_id": "ch-1", "message_id": "ask-1", "explain_channel_id": "explain-1",
				"status": "done", "content": "ok", "created_at": "0001-01-01T00:00:00Z", "updated_at": "0001-01-01T00:00:00Z",
			},
		},
		{
			name: "learn pass",
			broadcast: func(hub *EventsHub) {
				hub.BroadcastLearnPass(&db.LearnPass{ID: 3, ChannelID: "ch-1", MessageID: "ask-1", LearnChannelID: "learn-1", TriggerMsgID: "x1", Status: db.LearnPassDone})
			},
			wantType: "learn.pass",
			wantData: map[string]any{
				"id": float64(3), "channel_id": "ch-1", "message_id": "ask-1", "learn_channel_id": "learn-1",
				"status": "done", "created_at": "0001-01-01T00:00:00Z", "updated_at": "0001-01-01T00:00:00Z",
			},
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			hub := NewEventsHub(testLogger())

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := wsUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				hub.Register(conn, []string{"other"})
				holdUntilClientDisconnects(conn)
			}))
			defer srv.Close()

			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			require.NoError(s.T(), err)
			defer conn.Close()

			time.Sleep(50 * time.Millisecond)

			tc.broadcast(hub)

			_, msg, err := conn.ReadMessage()
			require.NoError(s.T(), err)

			var evt Event
			require.NoError(s.T(), json.Unmarshal(msg, &evt))
			require.Equal(s.T(), tc.wantType, evt.Type)
			require.Equal(s.T(), "ch-1", evt.ChannelID)
			require.Equal(s.T(), tc.wantData, evt.Data)
		})
	}
}

func (s *EventsHubSuite) TestBroadcastRemovesClosedConnections() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)

	time.Sleep(50 * time.Millisecond)

	hub.mu.RLock()
	require.Len(s.T(), hub.subscribers, 1)
	hub.mu.RUnlock()

	// Close the client side — broadcast attempts should eventually detect the write error.
	conn.Close()
	time.Sleep(50 * time.Millisecond)

	// May take more than one broadcast for the write error to surface.
	for range 5 {
		hub.BroadcastMessageCreated("ch-1", events.MessageEventData{Content: "test"})
		time.Sleep(50 * time.Millisecond)
	}

	hub.mu.RLock()
	require.Empty(s.T(), hub.subscribers)
	hub.mu.RUnlock()
}

func (s *EventsHubSuite) TestBroadcastNoSubscribers() {
	hub := NewEventsHub(testLogger())

	// Broadcast with zero subscribers — must not panic or leak.
	hub.BroadcastMessageCreated("ch-1", events.MessageEventData{Content: "hello"})
	hub.BroadcastAgentStatus("ch-1", events.AgentStatusEventData{Status: "running"})

	hub.mu.RLock()
	require.Empty(s.T(), hub.subscribers)
	hub.mu.RUnlock()
}

func (s *EventsHubSuite) TestBroadcastAskUser() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAskUser("ch-1", events.AskUserQuestionEventData{
		Questions: []events.AskUserQuestion{
			{Question: "What next?", Header: "Task", Options: []events.AskUserOption{{Label: "A"}, {Label: "B"}}},
		},
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.ask_user", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastExitPlan() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastExitPlan("ch-1", events.ExitPlanModeEventData{Plan: "# My Plan", PlanFilePath: "/tmp/plan.md"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.exit_plan", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAskResolved() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAskResolved("ch-1")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.ask_resolved", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastPlanResolved() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastPlanResolved("ch-1")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.plan_resolved", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentTasks() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentTasks("ch-1", events.AgentTasksEventData{
		Tasks: []events.TaskItem{
			{ID: "1", Subject: "Task 1", ActiveForm: "Working on task 1", Status: "in_progress"},
		},
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "agent.tasks", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastMessagesProcessed() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessagesProcessed("ch-1", events.MessagesProcessedData{
		MsgIDs: []string{"msg-1", "msg-2"},
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "messages.processed", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastMessageDeleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessageDeleted("ch-1", events.MessageDeletedData{MsgID: "msg-q"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "message.deleted", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastMessageTaken() {
	tests := []struct {
		name      string
		broadcast func(hub *EventsHub)
		wantType  string
		wantData  map[string]any
	}{
		{
			name:      "taken",
			broadcast: func(hub *EventsHub) { hub.BroadcastMessageTaken("ch-1", events.MessageTakenData{MsgID: "msg-a"}) },
			wantType:  "message.taken",
			wantData:  map[string]any{"msg_id": "msg-a"},
		},
		{
			name: "quick reply",
			broadcast: func(hub *EventsHub) {
				hub.BroadcastMessageQuickReply("ch-1", events.MessageQuickReplyData{MsgID: "msg-a", Text: "on it", At: time.Date(2026, 12, 19, 20, 40, 5, 0, time.UTC)})
			},
			wantType: "message.quick_reply",
			wantData: map[string]any{"msg_id": "msg-a", "text": "on it", "at": "2026-12-19T20:40:05Z"},
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			hub := NewEventsHub(testLogger())

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := wsUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				hub.Register(conn, nil)
			}))
			defer srv.Close()

			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			require.NoError(s.T(), err)
			defer conn.Close()

			time.Sleep(50 * time.Millisecond)

			tc.broadcast(hub)

			_, msg, err := conn.ReadMessage()
			require.NoError(s.T(), err)

			var evt Event
			require.NoError(s.T(), json.Unmarshal(msg, &evt))
			require.Equal(s.T(), tc.wantType, evt.Type)
			require.Equal(s.T(), "ch-1", evt.ChannelID)
			require.Equal(s.T(), tc.wantData, evt.Data)
		})
	}
}

func (s *EventsHubSuite) TestBroadcastMessagesRequeued() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessagesRequeued("ch-1")

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "messages.requeued", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastMessageUpdated() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)

	hub.BroadcastMessageUpdated("ch-1", events.MessageUpdatedData{MsgID: "msg-q", Content: "edited"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)

	var evt struct {
		Type      string                    `json:"type"`
		ChannelID string                    `json:"channel_id"`
		Data      events.MessageUpdatedData `json:"data"`
	}
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), "message.updated", evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
	require.Equal(s.T(), events.MessageUpdatedData{MsgID: "msg-q", Content: "edited"}, evt.Data)
}

func (s *EventsHubSuite) TestBroadcastMarshalError() {
	hub := NewEventsHub(testLogger())

	// Use a Data value that cannot be marshaled to trigger the marshal error path.
	hub.Broadcast(Event{
		Type:      "test",
		ChannelID: "ch-1",
		Data:      func() {}, // functions cannot be marshaled to JSON
	})
}

func (s *EventsHubSuite) TestBroadcastAgentInstanceRegistered() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentInstanceRegistered("ch-1", events.AgentInstanceEventData{AgentID: "a-0", ChannelID: "ch-1", Name: "Alpha"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventAgentInstanceRegistered, evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastAgentInstanceUnregistered() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentInstanceUnregistered("ch-1", events.AgentInstanceEventData{AgentID: "a-0", ChannelID: "ch-1"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventAgentInstanceUnregistered, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastAgentInstanceMetadata() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastAgentInstanceMetadata("ch-1", events.AgentInstanceEventData{AgentID: "a-0", Status: "running", WorkSummary: "indexing"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventAgentInstanceMetadata, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastImageBuildStatus() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastImageBuildStatus(events.ImageBuildStatusData{State: "building", Phase: "removing"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventImageBuildStatus, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastImageUpdateAvailable() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastImageUpdateAvailable(events.ImageUpdateAvailableData{CurrentVersion: "1.0.0", LatestVersion: "2.0.0", Component: "claude_code"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventImageUpdateAvailable, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastContainerRegistered() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastContainerRegistered(container.ContainerEventData{ContainerID: "c1", ChannelID: "ch-1", Type: "agent", Status: "running"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventContainerRegistered, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastContainerRemoved() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastContainerRemoved(container.ContainerEventData{ContainerID: "c1", ChannelID: "ch-1", Type: "agent", Status: "running"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventContainerRemoved, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastContainerStatusChanged() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastContainerStatusChanged(container.ContainerEventData{ContainerID: "c1", ChannelID: "ch-1", Type: "agent", Status: "pending-removal"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventContainerStatusChanged, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastTaskCreated() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastTaskCreated(events.TaskEventData{TaskID: 1, ChannelID: "ch-1"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventTaskCreated, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastTaskUpdated() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastTaskUpdated(events.TaskEventData{TaskID: 2, ChannelID: "ch-2"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventTaskUpdated, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastTaskDeleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastTaskDeleted(events.TaskEventData{TaskID: 3, ChannelID: "ch-3"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventTaskDeleted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastTaskRunCompleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastTaskRunCompleted(events.TaskRunEventData{TaskID: 1, RunID: 10, Status: "success", ChannelID: "ch-1"})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventTaskRunCompleted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastWorkflowRunStarted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastWorkflowRunStarted(events.WorkflowRunEventData{
		RunID:        "run-1",
		WorkflowName: "my-workflow",
		ChannelID:    "ch-1",
		Status:       "running",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventWorkflowRunStarted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastWorkflowRunCompleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastWorkflowRunCompleted(events.WorkflowRunEventData{
		RunID:        "run-2",
		WorkflowName: "my-workflow",
		ChannelID:    "ch-2",
		Status:       "completed",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventWorkflowRunCompleted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastWorkflowRunPaused() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastWorkflowRunPaused(events.WorkflowRunEventData{
		RunID:        "run-3",
		WorkflowName: "approval-workflow",
		ChannelID:    "ch-3",
		Status:       "paused",
		PausedNodeID: "approve-step",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventWorkflowRunPaused, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastWorkflowNodeStarted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastWorkflowNodeStarted(events.WorkflowNodeEventData{
		RunID:  "run-1",
		NodeID: "node-a",
		Status: "running",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventWorkflowNodeStarted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastWorkflowNodeCompleted() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Register(conn, nil)
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastWorkflowNodeCompleted(events.WorkflowNodeEventData{
		RunID:  "run-1",
		NodeID: "node-a",
		Status: "completed",
		Output: "node output",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventWorkflowNodeCompleted, evt.Type)
}

func (s *EventsHubSuite) TestBroadcastGateApprovalRequested() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Subscribe to a different channel — Global:true should still deliver
		// so the electron-main dock-bouncer fires for approvals on any channel.
		hub.Register(conn, []string{"ch-other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastGateApprovalRequested("ch-1", events.GateApprovalEventData{
		ReqID:   "req-1",
		Kind:    "execve",
		Target:  "git push",
		Message: "git write-side operation",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventGateApprovalRequested, evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestBroadcastGateApprovalResolved() {
	hub := NewEventsHub(testLogger())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Subscribe to a different channel — the shutdown-time resolve fires
		// after the originating channel has left the client's subscription
		// set, so Global:true is required to clear the bouncer.
		hub.Register(conn, []string{"ch-other"})
		holdUntilClientDisconnects(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(s.T(), err)
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	hub.BroadcastGateApprovalResolved("ch-1", events.GateApprovalResolvedData{
		ReqID:    "req-1",
		Decision: "once",
		Actor:    "user-7",
	})

	_, msg, err := conn.ReadMessage()
	require.NoError(s.T(), err)
	var evt Event
	require.NoError(s.T(), json.Unmarshal(msg, &evt))
	require.Equal(s.T(), EventGateApprovalResolved, evt.Type)
	require.Equal(s.T(), "ch-1", evt.ChannelID)
}

func (s *EventsHubSuite) TestObserve() {
	hub := NewEventsHub(testLogger())
	var seen []Event
	hub.Observe(func(e Event) { seen = append(seen, e) })
	hub.Observe(func(e Event) { seen = append(seen, e) })
	hub.Broadcast(Event{Type: EventAgentStatus, ChannelID: "ch-1"})
	require.Len(s.T(), seen, 2)
	require.Equal(s.T(), EventAgentStatus, seen[0].Type)
	require.NotZero(s.T(), seen[0].Timestamp)
}

func (s *EventsHubSuite) TestBroadcastChannelPR() {
	hub := NewEventsHub(testLogger())
	var seen []Event
	hub.Observe(func(e Event) { seen = append(seen, e) })
	data := events.PREventData{ChannelID: "th-1", Kind: "pr", Number: 12}
	hub.BroadcastChannelPR(data)
	require.Len(s.T(), seen, 1)
	require.Equal(s.T(), EventChannelPR, seen[0].Type)
	require.Equal(s.T(), "th-1", seen[0].ChannelID)
	require.Equal(s.T(), data, seen[0].Data)
	require.True(s.T(), seen[0].Global)
}
