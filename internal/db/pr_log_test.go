package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// TestPRLog adds and lists PR log entries against a real SQLite: each
// PR/MR of a channel lists its own, newest first, with the row id of the
// chat message still there; a channel keeps its newest prLogKeep, and its
// delete takes them along.
func (s *IntegrationSuite) TestPRLog() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.nowFunc = func() time.Time { return now }

	for _, id := range []string{"ch1", "ch2"} {
		require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: id, Name: id, Active: true}))
	}
	ch1, err := store.GetChannel(ctx, "ch1")
	require.NoError(s.T(), err)
	msg := &Message{ChatID: ch1.ID, ChannelID: "ch1", MsgID: "pr-1", Content: "#conflict", CreatedAt: now}
	require.NoError(s.T(), store.InsertMessage(ctx, msg))

	add := func(e PRLogEntry) *PRLogEntry {
		require.NoError(s.T(), store.AddPRLog(ctx, &e))
		return &e
	}
	sent := add(PRLogEntry{ChannelID: "ch1", Forge: "pr", Number: 7, Kind: "conflict", HeadSHA: "h1", Text: "Sent the merge conflict", MsgID: "pr-1"})
	require.Positive(s.T(), sent.ID)
	require.Equal(s.T(), now, sent.CreatedAt)
	merged := add(PRLogEntry{ChannelID: "ch1", Forge: "pr", Number: 7, Kind: "merge", Text: "Merged"})
	gone := add(PRLogEntry{ChannelID: "ch1", Forge: "pr", Number: 7, Kind: "behind", Text: "Updated", MsgID: "deleted"})
	add(PRLogEntry{ChannelID: "ch1", Forge: "pr", Number: 8, Kind: "merge", Text: "another PR"})
	add(PRLogEntry{ChannelID: "ch2", Forge: "pr", Number: 7, Kind: "merge", Text: "another channel"})

	got, err := store.ListPRLog(ctx, "ch1", 7)
	require.NoError(s.T(), err)
	sent.MessageID = msg.ID
	require.Equal(s.T(), []*PRLogEntry{gone, merged, sent}, got)

	none, err := store.ListPRLog(ctx, "ch1", 9)
	require.NoError(s.T(), err)
	require.Empty(s.T(), none)
	require.NotNil(s.T(), none, "an empty list, not null")

	for i := range prLogKeep {
		add(PRLogEntry{ChannelID: "ch2", Forge: "pr", Number: 7, Kind: "merge", Text: fmt.Sprint(i)})
	}
	kept, err := store.ListPRLog(ctx, "ch2", 7)
	require.NoError(s.T(), err)
	require.Len(s.T(), kept, prLogKeep)
	require.Equal(s.T(), fmt.Sprint(prLogKeep-1), kept[0].Text)
	require.Equal(s.T(), "0", kept[prLogKeep-1].Text, "the oldest went")

	require.NoError(s.T(), store.DeleteChannel(ctx, "ch1"))
	left, err := store.ListPRLog(ctx, "ch1", 7)
	require.NoError(s.T(), err)
	require.Empty(s.T(), left)
}

func (s *StoreSuite) TestPRLogErrors() {
	ctx := context.Background()
	boom := errors.New("boom")
	cols := []string{"id", "channel_id", "forge", "number", "kind", "head_sha", "text", "msg_id", "message_id", "created_at"}
	row := func(created driver.Value) *sqlmock.Rows {
		return sqlmock.NewRows(cols).AddRow(1, "ch", "pr", 7, "merge", "", "", "", 0, created)
	}
	tests := []struct {
		name string
		run  func() error
	}{
		{"insert", func() error {
			s.mock.ExpectExec(`INSERT INTO pr_log`).WillReturnError(boom)
			return s.store.AddPRLog(ctx, &PRLogEntry{})
		}},
		{"insert id", func() error {
			s.mock.ExpectExec(`INSERT INTO pr_log`).WillReturnResult(sqlmock.NewErrorResult(boom))
			return s.store.AddPRLog(ctx, &PRLogEntry{})
		}},
		{"trim", func() error {
			s.mock.ExpectExec(`INSERT INTO pr_log`).WillReturnResult(sqlmock.NewResult(1, 1))
			s.mock.ExpectExec(`DELETE FROM pr_log`).WillReturnError(boom)
			return s.store.AddPRLog(ctx, &PRLogEntry{})
		}},
		{"list query", func() error {
			s.mock.ExpectQuery(`FROM pr_log`).WillReturnError(boom)
			_, err := s.store.ListPRLog(ctx, "ch", 7)
			return err
		}},
		{"list scan", func() error {
			s.mock.ExpectQuery(`FROM pr_log`).WillReturnRows(row("not a time"))
			_, err := s.store.ListPRLog(ctx, "ch", 7)
			return err
		}},
		{"list rows", func() error {
			s.mock.ExpectQuery(`FROM pr_log`).WillReturnRows(row(time.Now()).RowError(0, boom))
			_, err := s.store.ListPRLog(ctx, "ch", 7)
			return err
		}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Error(s.T(), tc.run())
		})
	}
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}
