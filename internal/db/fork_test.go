package db

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stretchr/testify/require"
)

// TestForkAtMessage covers what a fork at a message reads: which rows can be
// forked at and the first such reply to a prompt.
func (s *IntegrationSuite) TestForkAtMessage() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	chatID := seedChannel(s.T(), store, "c1")

	base := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
	insert := func(m *Message) {
		m.ChatID, m.ChannelID, m.Kind = chatID, "c1", MessageKindMessage
		require.NoError(s.T(), store.InsertMessage(ctx, m))
	}
	insert(&Message{MsgID: "u1", Content: "fix the tests", CreatedAt: base})
	insert(&Message{MsgID: "b0", IsBot: true, Content: "subagent", TriggerMsgID: "u1", CreatedAt: base.Add(time.Second)})
	insert(&Message{MsgID: "b1", IsBot: true, Content: "looking", TriggerMsgID: "u1", SessionID: "sess-1", TranscriptUUID: "uuid-1", CreatedAt: base.Add(2 * time.Second)})
	insert(&Message{MsgID: "b2", IsBot: true, Content: "fixed", TriggerMsgID: "u1", SessionID: "sess-1", TranscriptUUID: "uuid-2", CreatedAt: base.Add(3 * time.Second)})

	forkable := func(want map[string]bool) {
		for msgID, want := range want {
			m, err := store.GetChatMessage(ctx, "c1", msgID)
			require.NoError(s.T(), err)
			require.Equal(s.T(), want, m.Forkable, msgID)
		}
	}
	forkable(map[string]bool{"u1": false, "b0": false, "b1": true, "b2": true})

	// A prompt's entry is recorded on its own row only.
	require.NoError(s.T(), store.SetPromptTranscriptRef(ctx, "c1", "u1", "sess-1", "uuid-0"))
	require.NoError(s.T(), store.SetPromptTranscriptRef(ctx, "c1", "b0", "sess-1", "uuid-x"))
	forkable(map[string]bool{"u1": true, "b0": false})
	u1, err := store.GetChatMessage(ctx, "c1", "u1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"sess-1", "uuid-0"}, []string{u1.SessionID, u1.TranscriptUUID})

	first, err := store.FirstForkableReply(ctx, "c1", "u1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "b1", first.MsgID)
	none, err := store.FirstForkableReply(ctx, "c1", "u2")
	require.NoError(s.T(), err)
	require.Nil(s.T(), none)

}

// TestDropForkPendingMigration covers a channel an older Loop left waiting
// to fork on its next run: the migration clears the session it borrowed,
// so it starts fresh instead of writing into its source's, and drops the
// columns that tracked the wait.
func (s *IntegrationSuite) TestDropForkPendingMigration() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	for _, ch := range []*Channel{
		{ChannelID: "pending", Name: "pending", SessionID: "src-1"},
		{ChannelID: "plain", Name: "plain", SessionID: "own-1"},
	} {
		require.NoError(s.T(), store.UpsertChannel(ctx, ch))
	}

	first := slices.IndexFunc(migrations, func(m migration) bool {
		return strings.Contains(m.sql, "WHERE fork_pending = 1")
	})
	require.Positive(s.T(), first)
	for _, stmt := range []string{
		`ALTER TABLE messages DROP COLUMN quick_reply_at`,
		`ALTER TABLE messages DROP COLUMN quick_reply`,
		`ALTER TABLE messages DROP COLUMN taken_uuid`,
		`ALTER TABLE channels ADD COLUMN fork_pending INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN fork_resume_at TEXT NOT NULL DEFAULT ''`,
		`UPDATE channels SET fork_pending = 1, fork_resume_at = 'uuid-1' WHERE channel_id = 'pending'`,
	} {
		_, err = store.db.ExecContext(ctx, stmt)
		require.NoError(s.T(), err)
	}
	_, err = store.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= ?`, first)
	require.NoError(s.T(), err)
	require.NoError(s.T(), RunMigrations(ctx, store.writer))

	for id, want := range map[string]string{"pending": "", "plain": "own-1"} {
		ch, err := store.GetChannel(ctx, id)
		require.NoError(s.T(), err)
		require.Equal(s.T(), want, ch.SessionID, id)
	}
	var n int
	require.NoError(s.T(), store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('channels') WHERE name IN ('fork_pending', 'fork_resume_at')`).Scan(&n))
	require.Zero(s.T(), n)
}
