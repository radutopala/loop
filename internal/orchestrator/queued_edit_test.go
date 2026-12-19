package orchestrator

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
				lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: tc.busy, HeldQuickReplies: true}, true).Once()
				s.store.On("ListQueuedUserMessages", mock.Anything, "ch-1").Return([]*db.Message{{MsgID: "m1", Content: "edited"}}, nil).Once()
				lr.On("SendLiveControl", mock.Anything, "ch-1", mock.MatchedBy(func(r json.RawMessage) bool {
					return strings.Contains(string(r), `"set_message_waiting"`)
				})).Return(json.RawMessage(`{}`), nil).Once()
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

// heldRequest decodes a set_message_waiting request.
type heldRequest struct {
	Subtype  string `json:"subtype"`
	Waiting  bool   `json:"waiting"`
	Messages []struct {
		UUID string `json:"uuid"`
		Text string `json:"text"`
	} `json:"messages"`
}

func (s *OrchestratorSuite) TestAskHeldQuickReply() {
	// The list held before the ask: m0 still waits as it was listed, the
	// others no longer do, and m1 is the message asked about with an older
	// text.
	before := []heldReply{
		{msgID: "m0", uuid: "u-0", content: "still"},
		{msgID: "m1", uuid: "u-1", content: "2+1?"},
		{msgID: "m2", uuid: "u-2", content: "listed"},
		{msgID: "m3", uuid: "u-3", content: "answered"},
		{msgID: "m4", uuid: "u-4", content: "added"},
		{msgID: "m5", uuid: "u-5", content: "running"},
		{msgID: "m6", uuid: "u-6", content: "deleted"},
	}
	rows := []*db.Message{
		{MsgID: "m4", Content: "added", AddUUID: "a-4"},
		{MsgID: "m0", Content: "still"},
		{MsgID: "m1", Content: "2+2?"},
		{MsgID: "m2", Content: "edited since"},
		{MsgID: "m3", Content: "answered", QuickReply: "sure"},
		{MsgID: "m5", Content: "running", IsRunning: true},
	}
	held := agent.LiveInfo{Busy: true, HeldQuickReplies: true}
	tests := []struct {
		name       string
		noLive     bool
		content    string
		info       agent.LiveInfo
		live       bool
		listErr    error
		controlErr error
		// sends is whether the list is sent; wantHeld the msg ids it holds
		// after.
		sends    bool
		wantHeld []string
	}{
		{name: "no live runner", noLive: true, wantHeld: []string{"m0", "m1", "m2", "m3", "m4", "m5", "m6"}},
		{name: "slash command", content: "/compact", wantHeld: []string{"m0", "m1", "m2", "m3", "m4", "m5", "m6"}},
		{name: "no live session", info: held},
		{name: "idle session", info: agent.LiveInfo{HeldQuickReplies: true}, live: true},
		{name: "no quick replies to held messages", info: agent.LiveInfo{Busy: true}, live: true},
		{name: "list error", info: held, live: true, listErr: errors.New("db down"), wantHeld: []string{"m0", "m1", "m2", "m3", "m4", "m5", "m6"}},
		{name: "sent", info: held, live: true, sends: true, wantHeld: []string{"m0", "m1"}},
		{name: "control error", info: held, live: true, controlErr: errors.New("unsupported"), sends: true, wantHeld: []string{"m0", "m1"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			content := tc.content
			if content == "" {
				content = "2+2?"
			}
			s.orch.heldList("ch-1").msgs = slices.Clone(before)
			var lr *MockLiveRunner
			if !tc.noLive {
				lr, _ = s.withLive()
				if content == "2+2?" {
					lr.On("LiveInfo", "ch-1").Return(tc.info, tc.live).Once()
				}
			}
			if tc.live && tc.info.Busy && tc.info.HeldQuickReplies {
				s.store.On("ListQueuedUserMessages", mock.Anything, "ch-1").Return(rows, tc.listErr).Once()
			}
			var sent heldRequest
			if tc.sends {
				lr.On("SendLiveControl", mock.Anything, "ch-1", mock.Anything).Run(func(args mock.Arguments) {
					require.NoError(s.T(), json.Unmarshal(args.Get(2).(json.RawMessage), &sent))
				}).Return(json.RawMessage(`{}`), tc.controlErr).Once()
			}

			s.orch.AskHeldQuickReply("ch-1", "m1", content)

			var got []string
			for _, m := range s.orch.heldList("ch-1").msgs {
				got = append(got, m.msgID)
			}
			require.Equal(s.T(), tc.wantHeld, got)
			if tc.sends {
				require.Equal(s.T(), "set_message_waiting", sent.Subtype)
				require.True(s.T(), sent.Waiting)
				require.Len(s.T(), sent.Messages, 2)
				require.Equal(s.T(), "u-0", sent.Messages[0].UUID)
				require.Equal(s.T(), "still", sent.Messages[0].Text)
				newUUID := s.orch.heldList("ch-1").msgs[1].uuid
				require.NotEqual(s.T(), "u-1", newUUID)
				require.Equal(s.T(), newUUID, sent.Messages[1].UUID)
				require.Equal(s.T(), "2+2?", sent.Messages[1].Text)
			}
			if lr != nil {
				lr.AssertExpectations(s.T())
			}
			s.store.AssertExpectations(s.T())
		})
	}
}

// TestSyncHeldQuickReplies checks that the list sent after a held message
// is deleted leaves it out, and says no message is held once none is.
func (s *OrchestratorSuite) TestSyncHeldQuickReplies() {
	s.Run("no live runner", func() {
		s.SetupTest()
		s.orch.SyncHeldQuickReplies("ch-1")
		_, ok := s.orch.heldReplies.Load("ch-1")
		require.False(s.T(), ok)
	})
	s.Run("the last held message deleted", func() {
		s.SetupTest()
		lr, _ := s.withLive()
		s.orch.heldList("ch-1").msgs = []heldReply{{msgID: "m1", uuid: "u-1", content: "2+2?"}}
		lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: true, HeldQuickReplies: true}, true).Once()
		s.store.On("ListQueuedUserMessages", mock.Anything, "ch-1").Return([]*db.Message{}, nil).Once()
		lr.On("SendLiveControl", mock.Anything, "ch-1", json.RawMessage(`{"messages":[],"subtype":"set_message_waiting","waiting":false}`)).Return(json.RawMessage(`{}`), nil).Once()

		s.orch.SyncHeldQuickReplies("ch-1")

		require.Empty(s.T(), s.orch.heldList("ch-1").msgs)
		lr.AssertExpectations(s.T())
		s.store.AssertExpectations(s.T())
	})
}

// TestHeldQuickReply checks that a quick reply by the uuid of a held message
// is stored with that message, while its text is the one it answers.
func (s *OrchestratorSuite) TestHeldQuickReply() {
	tests := []struct {
		name     string
		noList   bool
		uuid     string
		stored   bool
		storeErr error
		noEvents bool
		want     bool
		// broadcast is whether the app is told.
		broadcast bool
	}{
		{name: "no held messages", noList: true, uuid: "u-1"},
		{name: "not a held message", uuid: "u-9"},
		{name: "store error", uuid: "u-1", storeErr: errors.New("db down"), want: true},
		{name: "edited meanwhile", uuid: "u-1", want: true},
		{name: "stored without events", uuid: "u-1", stored: true, noEvents: true, want: true},
		{name: "stored and broadcast", uuid: "u-1", stored: true, want: true, broadcast: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			if !tc.noList {
				s.orch.heldList("ch-1").msgs = []heldReply{
					{msgID: "m0", uuid: "u-0", content: "other"},
					{msgID: "m1", uuid: "u-1", content: "2+2?"},
				}
			}
			if tc.want {
				s.store.On("SetHeldQuickReply", mock.Anything, "ch-1", "m1", "2+2?", "4").Return(tc.stored, tc.storeErr).Once()
			} else {
				// Not a held message: stored as the reply to an added one.
				s.store.On("SetQuickReply", mock.Anything, "ch-1", tc.uuid, "4").Return("", nil).Once()
			}
			eb := new(MockEventBroadcaster)
			if !tc.noEvents {
				s.orch.SetEventBroadcaster(eb)
			}
			if tc.broadcast {
				eb.On("BroadcastMessageQuickReply", "ch-1", events.MessageQuickReplyData{MsgID: "m1", Text: "4"}).Once()
			}

			s.orch.quickReply("ch-1", tc.uuid, "4")

			if tc.want {
				require.Equal(s.T(), []heldReply{{msgID: "m0", uuid: "u-0", content: "other"}}, s.orch.heldList("ch-1").msgs)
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
	lr.On("LiveInfo", "ch-1").Return(agent.LiveInfo{Busy: true, HeldQuickReplies: true}, true).Once()
	s.store.On("ListQueuedUserMessages", mock.Anything, "ch-1").Return([]*db.Message{{MsgID: "m1", Content: "2+2?"}}, nil).Once()
	lr.On("SendLiveControl", mock.Anything, "ch-1", mock.MatchedBy(func(r json.RawMessage) bool {
		return strings.Contains(string(r), `"messages":[{"uuid":`) && strings.Contains(string(r), `"text":"2+2?"}]`)
	})).Return(json.RawMessage(`{}`), nil).Once()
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
