package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

func (s *ServerSuite) TestRewindAtMessage() {
	ch := &db.Channel{ID: 3, ChannelID: "ch1", Name: "research", DirPath: "/proj", SessionID: "sess-old"}
	tests := []struct {
		name      string
		msg       *db.Message
		reply     *db.Message // the first forkable reply to a user message
		deferred  bool
		markerErr error
		wantAt    forkPoint
	}{
		{
			name:   "at a reply",
			msg:    &db.Message{ChatID: 7, ChannelID: "ch1", MsgID: "b2", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-2", Forkable: true},
			wantAt: forkPoint{SessionID: "sess-1", ResumeAt: "a-2"},
		},
		{
			name:     "at a reply while a run is in progress",
			msg:      &db.Message{ChatID: 7, ChannelID: "ch1", MsgID: "b2", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-2", Forkable: true},
			deferred: true,
			wantAt:   forkPoint{SessionID: "sess-1", ResumeAt: "a-2"},
		},
		{
			name:   "before a later prompt",
			msg:    &db.Message{ChatID: 7, ChannelID: "ch1", MsgID: "m2", Content: "second prompt", IsProcessed: true},
			reply:  &db.Message{ChannelID: "ch1", MsgID: "b3", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-3", Forkable: true},
			wantAt: forkPoint{SessionID: "sess-1", ResumeAt: "a-2", Prompt: "second prompt"},
		},
		{
			name:   "before the first prompt starts fresh",
			msg:    &db.Message{ChatID: 7, ChannelID: "ch1", MsgID: "m1", Content: "first prompt", IsProcessed: true},
			reply:  &db.Message{ChannelID: "ch1", MsgID: "b1", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-1", Forkable: true},
			wantAt: forkPoint{Prompt: "first prompt"},
		},
		{
			name:      "a marker that can't be stored doesn't undo the rewind",
			msg:       &db.Message{ChatID: 7, ChannelID: "ch1", MsgID: "b2", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-2", Forkable: true},
			markerErr: errors.New("db down"),
			wantAt:    forkPoint{SessionID: "sess-1", ResumeAt: "a-2"},
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.useForkTranscript("/proj")
			switcher := new(MockSessionSwitcher)
			s.srv.SetSessionSwitcher(switcher)
			s.store.On("GetChannel", mock.Anything, "ch1").Return(ch, nil)
			s.store.On("GetChatMessage", mock.Anything, "ch1", tc.msg.MsgID).Return(tc.msg, nil)
			if tc.reply != nil {
				s.store.On("FirstForkableReply", mock.Anything, "ch1", tc.msg.MsgID).Return(tc.reply, nil)
			}
			switcher.On("RewindSession", mock.Anything, "ch1", tc.wantAt.SessionID, tc.wantAt.ResumeAt).Return(tc.deferred, nil)
			s.store.On("InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
				return m.ChatID == 3 && m.ChannelID == "ch1" && m.Kind == db.MessageKindRewind && m.Content == tc.msg.MsgID && m.SessionID == "sess-old" && !m.CreatedAt.IsZero()
			})).Return(tc.markerErr)

			rec := s.testRequest("POST", "/api/channels/ch1/messages/"+tc.msg.MsgID+"/rewind", "")
			require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
			var resp rewindResponse
			require.NoError(s.T(), json.NewDecoder(rec.Body).Decode(&resp))
			require.Equal(s.T(), rewindResponse{Deferred: tc.deferred, Prompt: tc.wantAt.Prompt}, resp)
			switcher.AssertExpectations(s.T())
			s.store.AssertCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.Anything)
		})
	}
}

func (s *ServerSuite) TestRewindAtMessageErrors() {
	ch := &db.Channel{ChannelID: "ch1", DirPath: "/proj"}
	botMsg := &db.Message{ChannelID: "ch1", MsgID: "b2", IsBot: true, SessionID: "sess-1", TranscriptUUID: "a-2", Forkable: true}
	tests := []struct {
		name       string
		noSwitcher bool
		noStore    bool
		ch         *db.Channel
		chErr      error
		msg        *db.Message
		msgErr     error
		rewindErr  error
		want       int
	}{
		{name: "no session switcher", noSwitcher: true, want: http.StatusNotImplemented},
		{name: "no store", noStore: true, want: http.StatusNotImplemented},
		{name: "channel lookup fails", chErr: errors.New("db down"), want: http.StatusInternalServerError},
		{name: "no such channel", want: http.StatusNotFound},
		{name: "hidden thread", ch: &db.Channel{ChannelID: "ch1", ParentID: "p", DirPath: "/proj", Kind: db.ChannelKindExplain}, want: http.StatusNotFound},
		{name: "channel without a dir", ch: &db.Channel{ChannelID: "ch1"}, want: http.StatusBadRequest},
		{name: "message lookup fails", ch: ch, msgErr: errors.New("db down"), want: http.StatusInternalServerError},
		{name: "no such message", ch: ch, want: http.StatusNotFound},
		{name: "reply without a transcript ref", ch: ch, msg: &db.Message{ChannelID: "ch1", MsgID: "b2", IsBot: true}, want: http.StatusConflict},
		{name: "the rewind fails", ch: ch, msg: botMsg, rewindErr: errors.New("db down"), want: http.StatusInternalServerError},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.useForkTranscript("/proj")
			switcher := new(MockSessionSwitcher)
			if !tc.noSwitcher {
				s.srv.SetSessionSwitcher(switcher)
			}
			if tc.noStore {
				s.srv.store = nil
			}
			s.store.On("GetChannel", mock.Anything, "ch1").Return(tc.ch, tc.chErr)
			s.store.On("GetChatMessage", mock.Anything, "ch1", "b2").Return(tc.msg, tc.msgErr)
			switcher.On("RewindSession", mock.Anything, "ch1", mock.Anything, mock.Anything).Return(false, tc.rewindErr)

			rec := s.testRequest("POST", "/api/channels/ch1/messages/b2/rewind", "")
			require.Equal(s.T(), tc.want, rec.Code, rec.Body.String())
			s.store.AssertNotCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.Anything)
		})
	}
}
