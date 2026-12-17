package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/api"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/prwatch"
	"github.com/radutopala/loop/internal/testutil"
)

type mockMessageHandler struct {
	mock.Mock
	api.IncomingMessageHandler
}

func (m *mockMessageHandler) HandleIncomingMessageDelayed(ctx context.Context, channelID, authorID, msgID, content, mode string, notBefore int64) {
	m.Called(ctx, channelID, authorID, msgID, content, mode, notBefore)
}

type PRWatcherSuite struct {
	suite.Suite
	logger *slog.Logger
	store  *db.SQLiteStore
	srv    *api.Server
	hub    *api.EventsHub
}

func TestPRWatcherSuite(t *testing.T) {
	suite.Run(t, new(PRWatcherSuite))
}

func (s *PRWatcherSuite) SetupTest() {
	s.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	store, err := db.NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = store.Close() })
	s.store = store
	s.srv = api.NewServer(nil, nil, nil, store, nil, s.logger)
	s.hub = api.NewEventsHub(s.logger)
}

func (s *PRWatcherSuite) TestStartPRWatcher() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startPRWatcher(ctx, s.srv, s.store, s.hub, &mockMessageHandler{}, nil, s.logger)
}

func (s *PRWatcherSuite) TestStartPRWatcherWithoutPRState() {
	// A store without CI state starts nothing: no call reaches it.
	startPRWatcher(context.Background(), s.srv, new(testutil.MockStore), s.hub, nil, nil, s.logger)
}

func (s *PRWatcherSuite) TestPRDeps() {
	msgs := new(mockMessageHandler)
	msgs.On("HandleIncomingMessageDelayed", mock.Anything, "th-1", prwatch.AuthorID, mock.Anything, "fix it", "", int64(0)).Once()
	d := prDeps(s.srv, s.store, s.store, s.hub, msgs, nil, s.logger)
	msgID := d.Enqueue(context.Background(), "th-1", "fix it")
	msgs.AssertExpectations(s.T())
	require.Regexp(s.T(), `^pr-[0-9a-f]{32}$`, msgID)
	require.Equal(s.T(), msgID, msgs.Calls[0].Arguments.String(3))

	require.NotNil(s.T(), d.PRConfig)
	text, _, err := d.ReadPrompt("conflict", config.PREventConfig{Prompt: "merge it"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), "merge it", text)

	var seen []api.Event
	s.hub.Observe(func(e api.Event) { seen = append(seen, e) })
	noticeID := d.Notice(context.Background(), "th-1", "stopped")
	require.NotEmpty(s.T(), noticeID)
	require.Len(s.T(), seen, 1)
	require.Equal(s.T(), api.EventMessageCreated, seen[0].Type)
	require.Equal(s.T(), "th-1", seen[0].ChannelID)
}
