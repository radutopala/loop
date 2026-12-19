package db

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type IntegrationSuite struct {
	suite.Suite
}

func TestIntegrationSuite(t *testing.T) {
	suite.Run(t, new(IntegrationSuite))
}

func (s *IntegrationSuite) TestNewSQLiteStoreInMemory() {
	store, err := NewSQLiteStore(":memory:")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), store)
	defer store.Close()
}

func (s *IntegrationSuite) TestNewSQLiteStoreInvalidDSN() {
	// A path that doesn't exist and can't be created
	store, err := NewSQLiteStore("/nonexistent/path/to/nowhere/test.db")
	if err != nil {
		// Expected on most systems - the path doesn't exist
		require.Nil(s.T(), store)
		return
	}
	// If it somehow succeeded (unlikely), just close it
	store.Close()
}

// TestIndexesAreUsed verifies the new partial/composite indexes are picked up
// by SQLite's planner for the four hot-path queries they were added for.
func (s *IntegrationSuite) TestIndexesAreUsed() {
	store, err := NewSQLiteStore(":memory:")
	require.NoError(s.T(), err)
	defer store.Close()

	cases := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name:      "GetRecentMessages",
			query:     `SELECT id FROM messages WHERE channel_id = ? AND kind = 'message' ORDER BY created_at DESC LIMIT 10`,
			args:      []any{"ch1"},
			wantIndex: "idx_messages_channel_kind_created",
		},
		{
			name:      "GetMemoryFilesByDirPath",
			query:     `SELECT id FROM memory_files WHERE (dir_path = ? OR dir_path = '') AND dimensions > 0`,
			args:      []any{"/some/dir"},
			wantIndex: "idx_memory_files_dir_path",
		},
		{
			name:      "ListWorkflowRuns child channels",
			query:     `SELECT channel_id FROM channels WHERE parent_id = ?`,
			args:      []any{"parent-1"},
			wantIndex: "idx_channels_parent_id",
		},
		{
			name:      "GetDueTasks",
			query:     `SELECT id FROM scheduled_tasks WHERE enabled = 1 AND running = 0 AND next_run_at <= ?`,
			args:      []any{"2026-01-01"},
			wantIndex: "idx_scheduled_tasks_due",
		},
		{
			name:      "ListWorkflowRuns thread subquery",
			query:     `SELECT thread_id FROM scheduled_tasks WHERE channel_id = ? AND thread_id != ''`,
			args:      []any{"ch1"},
			wantIndex: "idx_scheduled_tasks_channel_thread",
		},
		{
			name:      "LastBotMessage",
			query:     `SELECT id FROM messages WHERE channel_id = ? AND trigger_msg_id = ? AND trigger_msg_id != '' AND is_bot = 1 AND kind = 'message' ORDER BY id DESC LIMIT 1`,
			args:      []any{"ch1", "u1"},
			wantIndex: "idx_messages_trigger_msg_id",
		},
		{
			name:      "FirstForkableReply",
			query:     `SELECT id FROM messages WHERE channel_id = ? AND trigger_msg_id = ? AND trigger_msg_id != '' AND is_bot = 1 AND kind = 'message' AND session_id != '' AND transcript_uuid != '' ORDER BY id ASC LIMIT 1`,
			args:      []any{"ch1", "u1"},
			wantIndex: "idx_messages_trigger_msg_id",
		},
		{
			name:      "ResetStaleRunningMessages select",
			query:     `SELECT channel_id, msg_id FROM messages WHERE is_running = 1`,
			wantIndex: "idx_messages_running",
		},
		{
			name:      "ResetStaleRunningMessages update",
			query:     `UPDATE messages SET is_running = 0, is_processed = 1 WHERE is_running = 1`,
			wantIndex: "idx_messages_running",
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			rows, err := store.writer.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+tc.query, tc.args...)
			require.NoError(s.T(), err)
			defer rows.Close()

			var plan strings.Builder
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				require.NoError(s.T(), rows.Scan(&id, &parent, &notUsed, &detail))
				plan.WriteString(detail)
				plan.WriteString("\n")
			}
			require.NoError(s.T(), rows.Err())
			require.Contains(s.T(), plan.String(), tc.wantIndex,
				"expected query planner to use %s; got plan:\n%s", tc.wantIndex, plan.String())
		})
	}
}

// TestOldScheduledTaskIndexDropped verifies the mis-ordered
// idx_scheduled_tasks_type_next_run is removed by the migration.
func (s *IntegrationSuite) TestOldScheduledTaskIndexDropped() {
	store, err := NewSQLiteStore(":memory:")
	require.NoError(s.T(), err)
	defer store.Close()

	rows, err := store.writer.QueryContext(context.Background(),
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_scheduled_tasks_type_next_run'`)
	require.NoError(s.T(), err)
	defer rows.Close()
	require.False(s.T(), rows.Next(), "old idx_scheduled_tasks_type_next_run should have been dropped")
}

// TestSteerQueuedMessageOrdersAndUndelays runs the steer UPDATE against a real
// SQLite so the two things its SQL claims are checked end to end: the steered
// row outranks everything else queued, and a row that was delayed into the
// future becomes claimable now while staying visible to the delay poller
// (which ignores not_before = 0).
func (s *IntegrationSuite) TestSteerQueuedMessageOrdersAndUndelays() {
	// A file DB, not ":memory:": the store splits reads and writes across two
	// connections, and two in-memory connections are two different databases.
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	queue := func(msgID string, priority int, notBefore int64) {
		require.NoError(s.T(), store.InsertMessage(ctx, &Message{
			ChatID:      chatID,
			ChannelID:   "ch1",
			MsgID:       msgID,
			Content:     msgID,
			IsTriggered: true,
			Priority:    priority,
			NotBefore:   notBefore,
			Kind:        MessageKindMessage,
			CreatedAt:   time.Now(),
		}))
	}
	queue("first", 5, 0)
	queue("second", 0, 0)
	queue("delayed", 0, time.Now().Add(time.Hour).Unix())

	steered, err := store.SteerQueuedMessage(ctx, "ch1", "delayed")
	require.NoError(s.T(), err)
	require.True(s.T(), steered)

	// Due now, and still flagged as a delayed row so the poller wakes the
	// channel even when nothing is draining it.
	due, err := store.ChannelsWithDueDelayedMessages(ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"ch1"}, due)

	claimed, err := store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), claimed)
	require.Equal(s.T(), "delayed", claimed.MsgID)
	require.Greater(s.T(), claimed.Priority, 5)
}

// TestSteerQueuedMessageSkipsClaimedRow guards the one row steering must not
// touch: the message the agent is already running. Re-prioritising it would
// hand the next claim a row that is mid-flight.
func (s *IntegrationSuite) TestSteerQueuedMessageSkipsClaimedRow() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	require.NoError(s.T(), store.InsertMessage(ctx, &Message{
		ChatID:      seedChannel(s.T(), store, "ch1"),
		ChannelID:   "ch1",
		MsgID:       "running",
		Content:     "running",
		IsTriggered: true,
		Kind:        MessageKindMessage,
		CreatedAt:   time.Now(),
	}))
	claimed, err := store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), claimed)

	steered, err := store.SteerQueuedMessage(ctx, "ch1", "running")
	require.NoError(s.T(), err)
	require.False(s.T(), steered)
}

// TestMessageTags checks tags against a real SQLite: they come back from a
// read and survive a claim, and a message without any stores none.
func (s *IntegrationSuite) TestMessageTags() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	tags := map[string]string{"origin_channel": "ch2", "origin_channel_name": `a "quoted" name`}
	for _, m := range []*Message{{MsgID: "tagged", Tags: tags, IsTriggered: true}, {MsgID: "plain", IsTriggered: true}} {
		m.ChatID, m.ChannelID, m.Content, m.Kind, m.CreatedAt = chatID, "ch1", m.MsgID, MessageKindMessage, time.Now()
		require.NoError(s.T(), store.InsertMessage(ctx, m))
	}

	queued, err := store.ListQueuedUserMessages(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Len(s.T(), queued, 2)
	require.Equal(s.T(), tags, queued[0].Tags)
	require.Nil(s.T(), queued[1].Tags)

	claimed, err := store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "tagged", claimed.MsgID)
	require.Equal(s.T(), tags, claimed.Tags)
}

// TestLatestPromptRowID checks which rows count as the prompt a channel's
// agent is on: a queued message doesn't, and neither do another channel's rows
// or the bot's.
func (s *IntegrationSuite) TestLatestPromptRowID() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	otherChatID := seedChannel(s.T(), store, "ch2")

	id, err := store.LatestPromptRowID(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Zero(s.T(), id)

	insert := func(m *Message) int64 {
		m.Content, m.Kind, m.CreatedAt = m.MsgID, MessageKindMessage, time.Now()
		if m.ChatID == 0 {
			m.ChatID, m.ChannelID = chatID, "ch1"
		}
		require.NoError(s.T(), store.InsertMessage(ctx, m))
		return m.ID
	}
	first := insert(&Message{MsgID: "first", IsProcessed: true})
	insert(&Message{MsgID: "reply", IsBot: true, IsProcessed: true})
	insert(&Message{MsgID: "queued", IsTriggered: true})
	insert(&Message{MsgID: "elsewhere", ChatID: otherChatID, ChannelID: "ch2", IsProcessed: true})

	id, err = store.LatestPromptRowID(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), first, id)
}

// TestAddedMessageLifecycle checks a message added to a running turn
// against a real SQLite: it is listed first in the queue but never claimed,
// edited in place, reordered or deleted; the echo takes it in once; and a
// requeue turns a still-waiting one into an ordinary claimable row.
func (s *IntegrationSuite) TestAddedMessageLifecycle() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	for _, m := range []*Message{
		{MsgID: "queued", IsTriggered: true, Priority: 5},
		{MsgID: "added-1", AddUUID: "u-1"},
		{MsgID: "added-2", AddUUID: "u-2"},
	} {
		m.ChatID, m.ChannelID, m.Content, m.Kind, m.CreatedAt = chatID, "ch1", m.MsgID, MessageKindMessage, time.Now()
		require.NoError(s.T(), store.InsertMessage(ctx, m))
	}

	queued, err := store.ListQueuedUserMessages(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Len(s.T(), queued, 3)
	require.Equal(s.T(), []string{"added-1", "added-2", "queued"}, []string{queued[0].MsgID, queued[1].MsgID, queued[2].MsgID})

	for _, op := range []func() (bool, error){
		func() (bool, error) { return store.DeleteQueuedMessage(ctx, "ch1", "added-1") },
		func() (bool, error) { return store.UpdateQueuedMessage(ctx, "ch1", "added-1", "in place") },
	} {
		ok, err := op()
		require.NoError(s.T(), err)
		require.False(s.T(), ok)
	}
	require.NoError(s.T(), store.ReorderQueuedMessages(ctx, "ch1", []string{"added-1"}))

	// Steering an added message promotes it but leaves it waiting for the
	// agent to read it: no run claims it, below.
	steered, err := store.SteerQueuedMessage(ctx, "ch1", "added-1")
	require.NoError(s.T(), err)
	require.True(s.T(), steered)

	claimed, err := store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "queued", claimed.MsgID)
	claimed, err = store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Nil(s.T(), claimed)

	require.NoError(s.T(), store.InsertAgentEvent(ctx, &Message{
		ChatID: chatID, ChannelID: "ch1", Kind: MessageKindToolUse, ToolName: "Bash", TriggerMsgID: "queued", CreatedAt: time.Now(),
	}))
	// A quick reply finds the message while it waits.
	msgID, err := store.SetQuickReply(ctx, "ch1", "u-1", "early", time.Now())
	require.NoError(s.T(), err)
	require.Equal(s.T(), "added-1", msgID)
	msgID, err = store.TakeAddedMessage(ctx, "ch1", "u-1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "added-1", msgID)
	// And after it was taken in; the later reply counts. No uuid, or one
	// from another channel, finds nothing.
	for _, tc := range []struct{ channel, uuid, want string }{
		{"ch1", "u-1", "added-1"},
		{"other", "u-1", ""},
		{"ch1", "", ""},
	} {
		msgID, err = store.SetQuickReply(ctx, tc.channel, tc.uuid, "later", time.Now())
		require.NoError(s.T(), err)
		require.Equal(s.T(), tc.want, msgID)
	}
	// Taken in, it sorts after every row so far, where the agent read it,
	// and links to the turn that read it.
	timeline, err := store.GetTimeline(ctx, "ch1", 0, 0, 1)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "added-1", timeline[0].MsgID)
	require.Equal(s.T(), "queued", timeline[0].TriggerMsgID)
	require.Equal(s.T(), "later", timeline[0].QuickReply)
	// The agent has read it, so it's too late to steer it.
	steered, err = store.SteerQueuedMessage(ctx, "ch1", "added-1")
	require.NoError(s.T(), err)
	require.False(s.T(), steered)
	msgID, err = store.TakeAddedMessage(ctx, "ch1", "u-1")
	require.NoError(s.T(), err)
	require.Empty(s.T(), msgID)
	msgID, err = store.TakeAddedMessage(ctx, "ch1", "")
	require.NoError(s.T(), err)
	require.Empty(s.T(), msgID)

	n, err := store.RequeueAddedMessages(ctx, "other", "")
	require.NoError(s.T(), err)
	require.Zero(s.T(), n)
	n, err = store.RequeueAddedMessages(ctx, "ch1", "u-other")
	require.NoError(s.T(), err)
	require.Zero(s.T(), n)
	n, err = store.RequeueAddedMessages(ctx, "", "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(1), n)
	msgID, err = store.TakeAddedMessage(ctx, "ch1", "u-2")
	require.NoError(s.T(), err)
	require.Empty(s.T(), msgID)
	claimed, err = store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "added-2", claimed.MsgID)
	require.Empty(s.T(), claimed.AddUUID)
}

// TestEditAddedMessage checks editing a message added to a running turn
// against a real SQLite: it can be held and found while it waits, and
// replacing it gives it new content and a new uuid, drops its hold and its
// quick reply, and leaves it added; once taken in, it can be neither.
func (s *IntegrationSuite) TestEditAddedMessage() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	for _, m := range []*Message{
		{MsgID: "queued", IsTriggered: true},
		{MsgID: "added", AddUUID: "u-1", Tags: map[string]string{"k": "v"}},
	} {
		m.ChatID, m.ChannelID, m.Content, m.Kind, m.CreatedAt = chatID, "ch1", m.MsgID, MessageKindMessage, time.Now()
		require.NoError(s.T(), store.InsertMessage(ctx, m))
	}

	held, err := store.HoldQueuedMessage(ctx, "ch1", "added", time.Now().Add(time.Minute).Unix())
	require.NoError(s.T(), err)
	require.True(s.T(), held)
	_, err = store.SetQuickReply(ctx, "ch1", "u-1", "old reply", time.Now())
	require.NoError(s.T(), err)

	got, err := store.GetAddedMessage(ctx, "ch1", "added")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "u-1", got.AddUUID)
	require.Equal(s.T(), map[string]string{"k": "v"}, got.Tags)
	for _, msgID := range []string{"queued", "missing"} {
		got, err = store.GetAddedMessage(ctx, "ch1", msgID)
		require.NoError(s.T(), err)
		require.Nil(s.T(), got, msgID)
	}

	ok, err := store.ReplaceAddedMessage(ctx, "ch1", "u-1", "u-2", "edited")
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	ok, err = store.ReplaceAddedMessage(ctx, "ch1", "u-1", "u-3", "stale")
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
	got, err = store.GetAddedMessage(ctx, "ch1", "added")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "edited", got.Content)
	require.Equal(s.T(), "u-2", got.AddUUID)
	require.Zero(s.T(), got.EditHoldUntil)
	require.Empty(s.T(), got.QuickReply)
	require.Nil(s.T(), got.QuickReplyAt)

	_, err = store.TakeAddedMessage(ctx, "ch1", "u-2")
	require.NoError(s.T(), err)
	got, err = store.GetAddedMessage(ctx, "ch1", "added")
	require.NoError(s.T(), err)
	require.Nil(s.T(), got)
	ok, err = store.ReplaceAddedMessage(ctx, "ch1", "u-2", "u-4", "too late")
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
}

// TestHeldQuickReply checks a held message's quick reply against a real
// SQLite: it lands only while the message still has the content it
// answers, and an edit drops it.
func (s *IntegrationSuite) TestHeldQuickReply() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	require.NoError(s.T(), store.InsertMessage(ctx, &Message{
		ChatID: chatID, ChannelID: "ch1", MsgID: "m1", Content: "2+2?",
		IsTriggered: true, Kind: MessageKindMessage, CreatedAt: time.Now(),
	}))

	ok, err := store.SetHeldQuickReply(ctx, "ch1", "m1", "3+3?", "6", time.Now())
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
	at := time.Date(2026, 12, 19, 20, 40, 5, 0, time.UTC)
	ok, err = store.SetHeldQuickReply(ctx, "ch1", "m1", "2+2?", "4", at)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	queued, err := store.ListQueuedUserMessages(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "4", queued[0].QuickReply)
	require.NotNil(s.T(), queued[0].QuickReplyAt)
	require.True(s.T(), at.Equal(*queued[0].QuickReplyAt))

	ok, err = store.UpdateQueuedMessage(ctx, "ch1", "m1", "3+3?")
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	queued, err = store.ListQueuedUserMessages(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Empty(s.T(), queued[0].QuickReply)
}

// TestEditHoldBlocksClaim checks the edit-hold contract against a real
// SQLite: a held row stops the claim without letting rows behind it jump
// ahead, an expired lease wakes the poller, and a row that already started
// can't be held or edited.
func (s *IntegrationSuite) TestEditHoldBlocksClaim() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	for _, id := range []string{"first", "second"} {
		require.NoError(s.T(), store.InsertMessage(ctx, &Message{
			ChatID: chatID, ChannelID: "ch1", MsgID: id, Content: id,
			IsTriggered: true, Kind: MessageKindMessage, CreatedAt: time.Now(),
		}))
	}
	future := time.Now().Add(time.Hour).Unix()

	held, err := store.HoldQueuedMessage(ctx, "ch1", "first", future)
	require.NoError(s.T(), err)
	require.True(s.T(), held)

	// "first" is next in line and held: nothing is claimed, not even "second".
	claimed, err := store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Nil(s.T(), claimed)

	queued, err := store.ListQueuedUserMessages(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), future, queued[0].EditHoldUntil)

	// Saving the edit replaces the content and lifts the hold.
	saved, err := store.UpdateQueuedMessage(ctx, "ch1", "first", "first, edited")
	require.NoError(s.T(), err)
	require.True(s.T(), saved)
	claimed, err = store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "first, edited", claimed.Content)
	require.Zero(s.T(), claimed.EditHoldUntil)

	// The claimed row is past editing.
	for name, write := range map[string]func() (bool, error){
		"hold":    func() (bool, error) { return store.HoldQueuedMessage(ctx, "ch1", "first", future) },
		"release": func() (bool, error) { return store.ReleaseQueuedHold(ctx, "ch1", "first") },
		"update":  func() (bool, error) { return store.UpdateQueuedMessage(ctx, "ch1", "first", "too late") },
	} {
		ok, err := write()
		require.NoError(s.T(), err, name)
		require.False(s.T(), ok, name)
	}

	// A lease that ran out no longer blocks, and the poller reports it.
	held, err = store.HoldQueuedMessage(ctx, "ch1", "second", time.Now().Add(-time.Second).Unix())
	require.NoError(s.T(), err)
	require.True(s.T(), held)
	due, err := store.ChannelsWithDueDelayedMessages(ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"ch1"}, due)
	claimed, err = store.ClaimNextPending(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "second", claimed.MsgID)
}

// seedChannel creates the channel row a message's chat_id foreign key points
// at, returning the row id to use as ChatID.
func seedChannel(t *testing.T, store *SQLiteStore, channelID string) int64 {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, store.UpsertChannel(ctx, &Channel{ChannelID: channelID, Name: channelID, DirPath: "/tmp/" + channelID}))
	ch, err := store.GetChannel(ctx, channelID)
	require.NoError(t, err)
	return ch.ID
}

// TestChannelActivityNewestMessage checks against a real SQLite that each
// channel reports its newest message's time and a channel with none is
// absent.
func (s *IntegrationSuite) TestChannelActivityNewestMessage() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	seedChannel(s.T(), store, "ch2")
	base := time.Date(2026, 9, 25, 10, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{base, base.Add(2 * time.Hour)} {
		require.NoError(s.T(), store.InsertMessage(ctx, &Message{ChatID: chatID, ChannelID: "ch1", MsgID: "m" + strconv.Itoa(i), Content: "hi", Kind: MessageKindMessage, CreatedAt: at}))
	}

	activity, err := store.ChannelActivity(ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), activity, 1)
	require.True(s.T(), activity["ch1"].Equal(base.Add(2*time.Hour)), activity["ch1"])
}

// TestSearchChannelMessagesMatchesLiterally runs the find-bar query against a
// real SQLite: LIKE is case-insensitive, the wildcards in a query match only
// themselves, other channels and non-message rows are left out, and the
// newest match comes first.
func (s *IntegrationSuite) TestSearchChannelMessagesMatchesLiterally() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()

	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "ch1")
	otherChatID := seedChannel(s.T(), store, "ch2")
	ids := map[string]int64{}
	insert := func(chat int64, channel, msgID, content string) {
		// The agent wrote b; the user the rest.
		m := &Message{ChatID: chat, ChannelID: channel, MsgID: msgID, Content: content, IsBot: msgID == "b", Kind: MessageKindMessage, CreatedAt: time.Now()}
		require.NoError(s.T(), store.InsertMessage(ctx, m))
		ids[msgID] = m.ID
	}
	insert(chatID, "ch1", "a", "Deploy at 50% off")
	insert(chatID, "ch1", "b", "deploy at 50x off")
	insert(chatID, "ch1", "c", "snake_case deploy")
	insert(otherChatID, "ch2", "d", "deploy elsewhere")
	// Prompts Loop wrote, which aren't the user's; a live session's turn is.
	for _, author := range append([]string{"loop-live"}, LoopPromptAuthors...) {
		m := &Message{ChatID: chatID, ChannelID: "ch1", MsgID: author, AuthorID: author, Content: "deploy from " + author, Kind: MessageKindMessage, CreatedAt: time.Now()}
		require.NoError(s.T(), store.InsertMessage(ctx, m))
		ids[author] = m.ID
	}
	require.NoError(s.T(), store.InsertAgentEvent(ctx, &Message{ChatID: chatID, ChannelID: "ch1", Content: "deploy tool call", Kind: MessageKindToolUse, CreatedAt: time.Now()}))

	tests := []struct {
		query  string
		author MessageAuthor
		want   []int64
	}{
		{query: "DEPLOY AT", want: []int64{ids["b"], ids["a"]}},
		{query: "50%", want: []int64{ids["a"]}},
		{query: "e_c", want: []int64{ids["c"]}},
		{query: "nothing", want: nil},
		{query: "deploy", author: AuthorUser, want: []int64{ids["loop-live"], ids["c"], ids["a"]}},
		{query: "deploy", author: AuthorAgent, want: []int64{ids["b"]}},
	}
	for _, tc := range tests {
		got, err := store.SearchChannelMessages(ctx, "ch1", tc.query, tc.author, 10)
		require.NoError(s.T(), err)
		require.Equal(s.T(), tc.want, got, tc.query)
	}
}

// A ticket URL survives the upserts that re-sync a channel (they never set
// it), is returned by every read, and clears when set empty.
func (s *IntegrationSuite) TestChannelTicketURLRoundTrip() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	const url = "https://github.com/org/repo/issues/42"

	ch := &Channel{ChannelID: "c1", Name: "channel", DirPath: "/tmp/c1", Active: true}
	require.NoError(s.T(), store.UpsertChannel(ctx, ch))
	require.NoError(s.T(), store.UpdateChannelTicketURL(ctx, "c1", url))
	ch.Name = "renamed"
	require.NoError(s.T(), store.UpsertChannel(ctx, ch))

	got, err := store.GetChannel(ctx, "c1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), url, got.TicketURL)
	all, err := store.ListChannels(ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), all, 1)
	require.Equal(s.T(), url, all[0].TicketURL)

	require.NoError(s.T(), store.UpdateChannelTicketURL(ctx, "c1", ""))
	got, err = store.GetChannel(ctx, "c1")
	require.NoError(s.T(), err)
	require.Empty(s.T(), got.TicketURL)
}

// A description survives the upserts that re-sync a channel (they never set
// it), is returned by every read, and clears when set empty.
func (s *IntegrationSuite) TestChannelDescriptionRoundTrip() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()

	ch := &Channel{ChannelID: "t1", Name: "thread", DirPath: "/tmp/t1", ParentID: "c1", Active: true}
	require.NoError(s.T(), store.UpsertChannel(ctx, ch))
	require.NoError(s.T(), store.UpdateChannelDescription(ctx, "t1", "fixes the login flow"))
	ch.Name = "renamed"
	require.NoError(s.T(), store.UpsertChannel(ctx, ch))

	got, err := store.GetChannel(ctx, "t1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "fixes the login flow", got.Description)
	all, err := store.ListChannels(ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), all, 1)
	require.Equal(s.T(), "fixes the login flow", all[0].Description)

	require.NoError(s.T(), store.UpdateChannelDescription(ctx, "t1", ""))
	got, err = store.GetChannel(ctx, "t1")
	require.NoError(s.T(), err)
	require.Empty(s.T(), got.Description)
}

// TestDeleteChannelTakesSubtree: deleting a thread takes everything under
// it, at any depth (its task threads, their forks and their hidden
// threads), with their messages and shell history, and leaves its parent
// and siblings alone.
func (s *IntegrationSuite) TestDeleteChannelTakesSubtree() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "c1")
	for _, c := range []*Channel{
		{ChannelID: "wt", ParentID: "c1"},
		{ChannelID: "sib", ParentID: "c1"},
		{ChannelID: "task", ParentID: "wt"},
		{ChannelID: "fork", ParentID: "task"},
	} {
		c.Name = c.ChannelID
		require.NoError(s.T(), store.UpsertChannel(ctx, c))
	}
	require.NoError(s.T(), store.InsertHiddenThread(ctx, &Channel{ChannelID: "learn", ParentID: "fork", Kind: ChannelKindLearn}))
	for _, id := range []string{"wt", "fork", "learn", "sib"} {
		require.NoError(s.T(), store.InsertMessage(ctx, &Message{ChatID: chatID, ChannelID: id, MsgID: "m" + id, Content: "hi", Kind: MessageKindMessage, CreatedAt: time.Now()}))
	}
	_, err = store.AddShellHistory(ctx, "fork", "host", "s", "ls", 10)
	require.NoError(s.T(), err)

	under, err := store.ListChannelDescendants(ctx, "wt")
	require.NoError(s.T(), err)
	ids := make([]string, 0, len(under))
	for _, c := range under {
		ids = append(ids, c.ChannelID)
	}
	require.Equal(s.T(), []string{"task", "fork", "learn"}, ids)

	require.NoError(s.T(), store.DeleteChannel(ctx, "wt"))
	for _, id := range []string{"wt", "task", "fork", "learn"} {
		ch, err := store.GetChannel(ctx, id)
		require.NoError(s.T(), err)
		require.Nil(s.T(), ch, id)
		msgs, err := store.GetRecentMessages(ctx, id, 10)
		require.NoError(s.T(), err)
		require.Empty(s.T(), msgs, id)
	}
	var n int
	require.NoError(s.T(), store.db.QueryRowContext(ctx, `SELECT count(*) FROM shell_history WHERE channel_id = 'fork'`).Scan(&n))
	require.Zero(s.T(), n, "the fork's shell history goes with it")
	for _, id := range []string{"c1", "sib"} {
		ch, err := store.GetChannel(ctx, id)
		require.NoError(s.T(), err)
		require.NotNil(s.T(), ch, id)
	}
	msgs, err := store.GetRecentMessages(ctx, "sib", 10)
	require.NoError(s.T(), err)
	require.Len(s.T(), msgs, 1, "a sibling keeps its messages")
}
