package db

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stretchr/testify/require"
)

// TestPRLookup saves and replaces a channel's last PR lookup against a real
// SQLite, beside its CI state, which neither save touches of the other, and
// deleting the channel drops it.
func (s *IntegrationSuite) TestPRLookup() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	// A time read off the clock, monotonic reading and local zone included.
	now := time.Now()
	store.nowFunc = func() time.Time { return now }

	list := func() map[string]*PRState {
		sts, err := store.ListPRStates(ctx)
		require.NoError(s.T(), err)
		out := map[string]*PRState{}
		for _, st := range sts {
			out[st.ChannelID] = st
		}
		return out
	}
	for _, id := range []string{"ch-1", "ch-2"} {
		require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: id, Name: id}))
	}
	require.Empty(s.T(), list())

	require.NoError(s.T(), store.SavePRLookup(ctx, "ch-1", "feat/a", `{"number":1}`))
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "ch-1", Forge: "pr", Number: 1, Watching: true}))
	now = now.Add(time.Minute)
	require.NoError(s.T(), store.SavePRLookup(ctx, "ch-1", "feat/b", ""))
	require.NoError(s.T(), store.SavePRLookup(ctx, "ch-2", "main", `{"number":2}`))
	sts := list()
	require.Len(s.T(), sts, 2)
	require.Equal(s.T(), `{"number":2}`, sts["ch-2"].PR)
	got := sts["ch-1"]
	require.Equal(s.T(), "feat/b", got.Branch)
	require.Empty(s.T(), got.PR)
	require.True(s.T(), now.Equal(got.CheckedAt))
	require.Equal(s.T(), 1, got.Number)
	require.True(s.T(), got.Watching)

	// A CI state save keeps the lookup.
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "ch-2", Forge: "pr", Number: 2}))
	require.Equal(s.T(), `{"number":2}`, list()["ch-2"].PR)

	// Deleting a channel drops its PR and its side chats'; deleting a
	// channel's threads drops theirs and their side chats'.
	for _, ch := range []*Channel{
		{ChannelID: "side-1", Name: "side", ParentID: "ch-1", Kind: ChannelKindSide},
		{ChannelID: "ch-3", Name: "three"},
		{ChannelID: "th-3", Name: "thread", ParentID: "ch-3"},
		{ChannelID: "side-3", Name: "side", ParentID: "th-3", Kind: ChannelKindSide},
	} {
		if ch.Kind == ChannelKindSide {
			require.NoError(s.T(), store.InsertSideChat(ctx, ch))
		} else {
			require.NoError(s.T(), store.UpsertChannel(ctx, ch))
		}
	}
	for _, id := range []string{"side-1", "ch-3", "th-3", "side-3"} {
		require.NoError(s.T(), store.SavePRLookup(ctx, id, "main", ""))
	}
	require.NoError(s.T(), store.DeleteChannel(ctx, "ch-1"))
	require.NoError(s.T(), store.DeleteChannelsByParentID(ctx, "ch-3"))
	require.ElementsMatch(s.T(), []string{"ch-2", "ch-3"}, slices.Collect(maps.Keys(list())))
	var n int
	require.NoError(s.T(), store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pr_state`).Scan(&n))
	require.Equal(s.T(), 2, n)
}

// TestPRLookupMigration moves channel_prs' lookups into pr_state, beside a
// thread's CI state or in a row of its own, and drops channel_prs.
func (s *IntegrationSuite) TestPRLookupMigration() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"ch-1", "ch-2"} {
		require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: id, Name: id}))
	}
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "ch-1", Forge: "pr", Number: 1, Watching: true}))

	// Back to before the move: pr_state without the lookup's columns,
	// channel_prs with its rows, and the move's migrations to run again.
	first := slices.IndexFunc(migrations, func(m migration) bool {
		return strings.Contains(m.sql, "ADD COLUMN branch")
	})
	require.Positive(s.T(), first)
	for _, stmt := range []string{
		`ALTER TABLE pr_state DROP COLUMN branch`,
		`ALTER TABLE pr_state DROP COLUMN pr`,
		`ALTER TABLE pr_state DROP COLUMN checked_at`,
		`CREATE TABLE channel_prs (channel_id TEXT PRIMARY KEY, branch TEXT NOT NULL, pr TEXT NOT NULL DEFAULT '', checked_at DATETIME NOT NULL)`,
	} {
		_, err = store.db.ExecContext(ctx, stmt)
		require.NoError(s.T(), err)
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO channel_prs VALUES ('ch-1', 'feat/a', '{"number":1}', ?), ('ch-2', 'main', '', ?)`, at, at)
	require.NoError(s.T(), err)
	last := slices.IndexFunc(migrations, func(m migration) bool { return m.sql == `DROP TABLE channel_prs` })
	_, err = store.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= ? AND version <= ?`, first, last)
	require.NoError(s.T(), err)

	require.NoError(s.T(), RunMigrations(ctx, store.writer))

	sts, err := store.ListPRStates(ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), sts, 2)
	require.Equal(s.T(), []string{"ch-1", "feat/a", `{"number":1}`}, []string{sts[0].ChannelID, sts[0].Branch, sts[0].PR})
	require.Equal(s.T(), 1, sts[0].Number)
	require.True(s.T(), sts[0].Watching)
	require.True(s.T(), at.Equal(sts[0].CheckedAt))
	require.Equal(s.T(), []string{"ch-2", "main", ""}, []string{sts[1].ChannelID, sts[1].Branch, sts[1].PR})
	require.True(s.T(), at.Equal(sts[1].CheckedAt))
	var n int
	require.NoError(s.T(), store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'channel_prs'`).Scan(&n))
	require.Zero(s.T(), n)
}

func (s *StoreSuite) TestSavePRLookupError() {
	boom := errors.New("boom")
	s.mock.ExpectExec(`INSERT INTO pr_state \(channel_id, branch, pr, checked_at, updated_at\)`).WillReturnError(boom)
	require.ErrorIs(s.T(), s.store.SavePRLookup(context.Background(), "ch-1", "main", ""), boom)
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}
