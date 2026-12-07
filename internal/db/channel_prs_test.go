package db

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/stretchr/testify/require"
)

// TestChannelPR saves, replaces and reads a channel's last PR lookup against
// a real SQLite, and deleting the channel drops it.
func (s *IntegrationSuite) TestChannelPR() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()

	list := func() map[string]*ChannelPR {
		prs, err := store.ListChannelPRs(ctx)
		require.NoError(s.T(), err)
		return prs
	}
	require.Empty(s.T(), list())

	// A time read off the clock, monotonic reading and local zone included,
	// as the API saves it.
	at := time.Now()
	require.NoError(s.T(), store.SaveChannelPR(ctx, &ChannelPR{ChannelID: "ch-1", Branch: "feat/a", PR: `{"number":1}`, CheckedAt: at}))
	require.NoError(s.T(), store.SaveChannelPR(ctx, &ChannelPR{ChannelID: "ch-1", Branch: "feat/b", CheckedAt: at.Add(time.Minute)}))
	require.NoError(s.T(), store.SaveChannelPR(ctx, &ChannelPR{ChannelID: "ch-2", Branch: "main", PR: `{"number":2}`, CheckedAt: at}))
	prs := list()
	require.Len(s.T(), prs, 2)
	require.Equal(s.T(), `{"number":2}`, prs["ch-2"].PR)
	got := prs["ch-1"]
	require.Equal(s.T(), "ch-1", got.ChannelID)
	require.Equal(s.T(), "feat/b", got.Branch)
	require.Empty(s.T(), got.PR)
	require.True(s.T(), at.Add(time.Minute).Equal(got.CheckedAt))

	// Deleting a channel drops its PR and its side chats'; deleting a
	// channel's threads drops theirs and their side chats'.
	save := func(id string) {
		require.NoError(s.T(), store.SaveChannelPR(ctx, &ChannelPR{ChannelID: id, Branch: "main", CheckedAt: at}))
	}
	for _, ch := range []*Channel{
		{ChannelID: "ch-1", Name: "one"},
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
		save(ch.ChannelID)
	}
	require.NoError(s.T(), store.DeleteChannel(ctx, "ch-1"))
	require.NoError(s.T(), store.DeleteChannelsByParentID(ctx, "ch-3"))
	require.ElementsMatch(s.T(), []string{"ch-2", "ch-3"}, slices.Collect(maps.Keys(list())))
}

func (s *StoreSuite) TestChannelPRErrors() {
	ctx := context.Background()
	boom := errors.New("boom")

	s.mock.ExpectExec(`INSERT INTO channel_prs`).WillReturnError(boom)
	require.ErrorIs(s.T(), s.store.SaveChannelPR(ctx, &ChannelPR{ChannelID: "ch-1"}), boom)

	cols := []string{"channel_id", "branch", "pr", "checked_at"}
	tests := []struct {
		name string
		rows *sqlmock.Rows
		err  error
	}{
		{name: "query", err: boom},
		{name: "scan", rows: sqlmock.NewRows(cols).AddRow("ch-1", "main", "", "not a time")},
		{name: "rows", rows: sqlmock.NewRows(cols).AddRow("ch-1", "main", "", time.Now()).RowError(0, boom)},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			q := s.mock.ExpectQuery(`FROM channel_prs`)
			if tt.err != nil {
				q.WillReturnError(tt.err)
			} else {
				q.WillReturnRows(tt.rows)
			}
			prs, err := s.store.ListChannelPRs(ctx)
			require.ErrorContains(s.T(), err, "listing the PRs of channels")
			require.Nil(s.T(), prs)
		})
	}
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}
