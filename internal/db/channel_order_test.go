package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func (s *StoreSuite) TestSetChannelOrder() {
	s.mock.ExpectBegin()
	// The first id gets position 0, only among parent's children.
	s.mock.ExpectExec(`UPDATE channels SET position = \? WHERE channel_id = \? AND parent_id = \?`).
		WithArgs(0, "b", "p").WillReturnResult(sqlmock.NewResult(0, 1))
	s.mock.ExpectExec(`UPDATE channels SET position = \? WHERE channel_id = \? AND parent_id = \?`).
		WithArgs(1, "a", "p").WillReturnResult(sqlmock.NewResult(0, 1))
	s.mock.ExpectCommit()

	require.NoError(s.T(), s.store.SetChannelOrder(context.Background(), "p", []string{"b", "a"}))
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}

func (s *StoreSuite) TestSetChannelOrderExecError() {
	s.mock.ExpectBegin()
	s.mock.ExpectExec(`UPDATE channels SET position`).WithArgs(0, "a", "").WillReturnError(sql.ErrConnDone)
	s.mock.ExpectRollback()

	require.ErrorIs(s.T(), s.store.SetChannelOrder(context.Background(), "", []string{"a"}), sql.ErrConnDone)
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}

// positions maps each channel id to its position.
func positions(s *IntegrationSuite, store *SQLiteStore) map[string]int64 {
	chs, err := store.ListChannels(context.Background())
	require.NoError(s.T(), err)
	got := map[string]int64{}
	for _, ch := range chs {
		got[ch.ChannelID] = ch.Position
	}
	return got
}

// TestChannelPositions seeds the existing channels by name among their
// siblings, puts a new one after its siblings and saves a reorder.
func (s *IntegrationSuite) TestChannelPositions() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()

	for _, ch := range []*Channel{
		{ChannelID: "c-zeta", Name: "zeta"},
		{ChannelID: "c-alpha", Name: "alpha"},
		{ChannelID: "t-b", Name: "b", ParentID: "c-alpha"},
		{ChannelID: "t-a", Name: "a", ParentID: "c-alpha"},
		{ChannelID: "t-a2", Name: "a", ParentID: "c-alpha"},
	} {
		require.NoError(s.T(), store.UpsertChannel(ctx, ch))
	}
	// A new channel goes after its siblings.
	require.Equal(s.T(), map[string]int64{"c-zeta": 0, "c-alpha": 1, "t-b": 0, "t-a": 1, "t-a2": 2}, positions(s, store))

	// Back to before the column: the migration seeds it by name, ties by id.
	first := slices.IndexFunc(migrations, func(m migration) bool {
		return strings.Contains(m.sql, "ADD COLUMN position")
	})
	require.Positive(s.T(), first)
	for _, stmt := range []string{
		`ALTER TABLE messages DROP COLUMN quick_reply_at`,
		`ALTER TABLE messages DROP COLUMN quick_reply`,
		`ALTER TABLE messages DROP COLUMN taken_uuid`,
		`DROP TRIGGER channels_position_last`,
		`ALTER TABLE channels DROP COLUMN position`,
		`ALTER TABLE channels ADD COLUMN fork_pending INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN fork_resume_at TEXT NOT NULL DEFAULT ''`,
	} {
		_, err = store.db.ExecContext(ctx, stmt)
		require.NoError(s.T(), err)
	}
	_, err = store.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= ?`, first)
	require.NoError(s.T(), err)
	require.NoError(s.T(), RunMigrations(ctx, store.writer))
	require.Equal(s.T(), map[string]int64{"c-alpha": 0, "c-zeta": 1, "t-a": 0, "t-a2": 1, "t-b": 2}, positions(s, store))

	// A reorder skips an id under another parent.
	require.NoError(s.T(), store.SetChannelOrder(ctx, "c-alpha", []string{"t-b", "c-zeta", "t-a2", "t-a"}))
	require.Equal(s.T(), map[string]int64{"c-alpha": 0, "c-zeta": 1, "t-b": 0, "t-a2": 2, "t-a": 3}, positions(s, store))

	// The trigger is back: a new thread goes last.
	require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: "t-new", Name: "0", ParentID: "c-alpha"}))
	require.Equal(s.T(), int64(4), positions(s, store)["t-new"])
}
