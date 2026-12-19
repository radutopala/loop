package orchestrator

import (
	"encoding/json"
	"errors"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/types"
)

func (s *OrchestratorSuite) TestEditAddedMessage() {
	cancelReq := json.RawMessage(`{"message_uuid":"u-1","subtype":"cancel_async_message"}`)
	added := &db.Message{MsgID: "m1", AddUUID: "u-1", Tags: map[string]string{bot.TagOriginChannel: "ch-2"}}
	const labelled = "[from channel_id: ch-2; if it needs an answer, send it with send_message to this channel_id] edited"
	tests := []struct {
		name       string
		noLive     bool
		content    string
		row        *db.Message
		getErr     error
		answer     string
		controlErr error
		replaced   bool
		replaceErr error
		updated    bool
		addErr     error
		busy       bool
		want       bool
		wantErr    bool
	}{
		{name: "not added", row: nil},
		{name: "lookup error", getErr: errors.New("db down"), wantErr: true},
		{name: "no live runner", row: added, noLive: true},
		{name: "control error", row: added, controlErr: errors.New("no session")},
		{name: "undecodable answer", row: added, answer: `[]`},
		{name: "already taken in", row: added, answer: `{"cancelled":false}`},
		{name: "replace error", row: added, answer: `{"cancelled":true}`, replaceErr: errors.New("db down"), wantErr: true},
		{name: "requeued meanwhile is updated in place", row: added, answer: `{"cancelled":true}`, updated: true, want: true},
		{name: "requeued meanwhile and started", row: added, answer: `{"cancelled":true}`},
		{name: "added again", row: added, answer: `{"cancelled":true}`, replaced: true, want: true},
		{name: "a slash command is added without a quick reply", content: "/compact", row: &db.Message{MsgID: "m1", AddUUID: "u-1"}, answer: `{"cancelled":true}`, replaced: true, want: true},
		{name: "not added again is held and asked", row: added, answer: `{"cancelled":true}`, replaced: true, addErr: errors.New("turn ended"), busy: true, want: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			content := tc.content
			if content == "" {
				content = "edited"
			}
			var lr *MockLiveRunner
			if !tc.noLive {
				lr, _ = s.withLive()
			}
			s.store.On("GetAddedMessage", s.ctx, "ch-1", "m1").Return(tc.row, tc.getErr).Once()
			if tc.answer != "" || tc.controlErr != nil {
				lr.On("SendLiveControl", s.ctx, "ch-1", cancelReq).Return(json.RawMessage(tc.answer), tc.controlErr).Once()
			}
			var newUUID string
			if tc.answer == `{"cancelled":true}` {
				s.store.On("ReplaceAddedMessage", s.ctx, "ch-1", "u-1", mock.Anything, content).Run(func(args mock.Arguments) {
					newUUID = args.String(3)
				}).Return(tc.replaced, tc.replaceErr).Once()
				if !tc.replaced && tc.replaceErr == nil {
					s.store.On("UpdateQueuedMessage", s.ctx, "ch-1", "m1", content).Return(tc.updated, nil).Once()
				}
			}
			if tc.replaced {
				prompt := content
				if tc.row.Tags != nil {
					prompt = labelled
				}
				lr.On("AddToLiveTurn", "ch-1", mock.Anything, prompt, content == "edited").Return(tc.addErr).Once()
			}
			if tc.addErr != nil {
				s.store.On("RequeueAddedMessages", s.ctx, "ch-1", mock.Anything).Return(int64(1), nil).Once()
				lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: tc.busy}, true).Once()
				lr.On("SendLiveControl", mock.Anything, "ch-1", json.RawMessage(`{"question":"edited","subtype":"side_question"}`)).Return(json.RawMessage(`{"response":"ok"}`), nil).Once()
				s.store.On("SetHeldQuickReply", mock.Anything, "ch-1", "m1", "edited", "ok").Return(false, nil).Once()
			}

			got, err := s.orch.EditAddedMessage(s.ctx, "ch-1", "m1", content)
			if tc.wantErr {
				require.Error(s.T(), err)
			} else {
				require.NoError(s.T(), err)
			}
			require.Equal(s.T(), tc.want, got)
			if tc.replaced {
				require.NotEmpty(s.T(), newUUID)
				require.NotEqual(s.T(), "u-1", newUUID)
				lr.AssertCalled(s.T(), "AddToLiveTurn", "ch-1", newUUID, mock.Anything, mock.Anything)
			}
			if lr != nil {
				lr.AssertExpectations(s.T())
			}
			s.store.AssertExpectations(s.T())
		})
	}
}

func (s *OrchestratorSuite) TestAskHeldQuickReply() {
	ask := json.RawMessage(`{"question":"2+2?","subtype":"side_question"}`)
	tests := []struct {
		name       string
		noLive     bool
		content    string
		live       bool
		busy       bool
		asks       bool
		answer     string
		controlErr error
		stores     bool
		stored     bool
		storeErr   error
		noEvents   bool
		broadcast  bool
	}{
		{name: "no live runner", noLive: true},
		{name: "slash command", content: "/compact"},
		{name: "no live session", live: false},
		{name: "idle session", live: true},
		{name: "control error", live: true, busy: true, asks: true, controlErr: errors.New("unsupported")},
		{name: "undecodable answer", live: true, busy: true, asks: true, answer: `[]`},
		{name: "synthetic answer", live: true, busy: true, asks: true, answer: `{"response":"can't","synthetic":true}`},
		{name: "no answer", live: true, busy: true, asks: true, answer: `{"response":null}`},
		{name: "store error", live: true, busy: true, asks: true, answer: `{"response":"4"}`, stores: true, storeErr: errors.New("db down")},
		{name: "edited meanwhile", live: true, busy: true, asks: true, answer: `{"response":"4"}`, stores: true},
		{name: "stored without events", live: true, busy: true, asks: true, answer: `{"response":"4"}`, stores: true, stored: true, noEvents: true},
		{name: "stored and broadcast", live: true, busy: true, asks: true, answer: `{"response":"4"}`, stores: true, stored: true, broadcast: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			content := tc.content
			if content == "" {
				content = "2+2?"
			}
			var lr *MockLiveRunner
			if !tc.noLive {
				lr, _ = s.withLive()
				if content == "2+2?" {
					lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: tc.busy}, tc.live).Once()
				}
			}
			if tc.asks {
				lr.On("SendLiveControl", mock.Anything, "ch-1", ask).Return(json.RawMessage(tc.answer), tc.controlErr).Once()
			}
			if tc.stores {
				s.store.On("SetHeldQuickReply", mock.Anything, "ch-1", "m1", "2+2?", "4").Return(tc.stored, tc.storeErr).Once()
			}
			eb := new(MockEventBroadcaster)
			if !tc.noEvents {
				s.orch.SetEventBroadcaster(eb)
			}
			if tc.broadcast {
				eb.On("BroadcastMessageQuickReply", "ch-1", events.MessageQuickReplyData{MsgID: "m1", Text: "4"}).Once()
			}

			s.orch.AskHeldQuickReply("ch-1", "m1", content)

			if lr != nil {
				lr.AssertExpectations(s.T())
			}
			eb.AssertExpectations(s.T())
			s.store.AssertExpectations(s.T())
		})
	}
}

// TestHandleMessageAsksHeldQuickReply checks that a person's message held
// behind the running turn asks that turn for its quick reply, and is still
// queued.
func (s *OrchestratorSuite) TestHandleMessageAsksHeldQuickReply() {
	lr, _ := s.withLive()
	lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: true}, true).Once()
	lr.On("SendLiveControl", mock.Anything, "ch-1", json.RawMessage(`{"question":"2+2?","subtype":"side_question"}`)).Return(json.RawMessage(`{"response":"4"}`), nil).Once()
	s.store.On("SetHeldQuickReply", mock.Anything, "ch-1", "m1", "2+2?", "4").Return(false, nil).Once()
	s.store.On("IsChannelActive", s.ctx, "ch-1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch-1").Return(&db.Channel{ID: 1, ChannelID: "ch-1", Active: true, Platform: types.PlatformLocal}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil).Once()
	spawned := 0
	s.orch.drainSpawn = func(fn func()) {
		spawned++
		if spawned == 1 {
			fn()
		}
	}

	s.orch.HandleMessage(s.ctx, &bot.IncomingMessage{
		ChannelID: "ch-1", AuthorID: "user1", Content: "2+2?", MessageID: "m1",
		Platform: types.PlatformLocal, IsDM: true, FromPerson: true,
	})

	require.Equal(s.T(), 2, spawned)
	lr.AssertExpectations(s.T())
	s.store.AssertExpectations(s.T())
}
