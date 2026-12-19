package db

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/forge"
)

// TestPRState saves, replaces, gets and lists CI states against a real
// SQLite; a deleted channel's state isn't listed.
func (s *IntegrationSuite) TestPRState() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 10, 19, 9, 0, 0, 0, time.UTC)
	store.nowFunc = func() time.Time { return now }

	none, err := store.GetPRState(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Nil(s.T(), none)

	for _, id := range []string{"ch1", "ch2"} {
		require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: id, Name: id, Active: true}))
	}
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "gone", Open: true}))
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "ch2", Watching: true}))
	require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: "ch1", Forge: "pr", Number: 4}))
	full := &PRState{
		ChannelID: "ch1", Forge: "mr", Number: 7, AgentSHAs: []string{"a", "b"}, Attempts: 2,
		LastFailedSHA: "b", LastLogHash: "h", EventOverrides: map[string]bool{"checks_failed": false, "comments": true},
		ConflictSentSHA: "b", CommentsSentAt: now.Add(-time.Hour), CommentsSeenAt: now.Add(-time.Minute), UpdateSentSHA: "c", UpdatedFromSHA: "d", MergeArmed: "squash", MergeVia: "loop", ArmedSHA: "b",
		Attention: "failed", Watching: true, InfraRetriedSHA: "a", Reason: "not_agent_commit",
		Failed: []forge.FailedCheck{{ID: "9", Name: "lint", Group: "test", URL: "https://example.com/9", RunID: "8"}}, Open: true, Threads: []string{"T1", "T2"}, Title: "Fix the thing", UpdatedAt: now,
	}
	require.NoError(s.T(), store.SavePRState(ctx, full))

	got, err := store.GetPRState(ctx, "ch1")
	require.NoError(s.T(), err)
	require.Equal(s.T(), full, got)

	all, err := store.ListPRStates(ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []*PRState{full, {ChannelID: "ch2", Watching: true, UpdatedAt: now}}, all)
}

func (s *StoreSuite) TestPRStateErrors() {
	ctx := context.Background()
	boom := errors.New("boom")
	cols := []string{"channel_id", "forge", "number", "agent_shas", "attempts", "last_failed_sha", "last_log_hash", "event_overrides", "conflict_sent_sha", "comments_sent_at", "comments_seen_at", "update_sent_sha", "updated_from_sha", "merge_armed", "merge_via", "armed_sha", "attention", "watching", "infra_retried_sha", "reason", "failed", "open", "threads", "title", "updated_at", "branch", "pr", "checked_at"}
	tests := []struct {
		name string
		scan bool
		run  func() error
	}{
		{"save", false, func() error {
			s.mock.ExpectExec(`INSERT INTO pr_state`).WillReturnError(boom)
			return s.store.SavePRState(ctx, &PRState{})
		}},
		{"get", false, func() error {
			s.mock.ExpectQuery(`FROM pr_state WHERE`).WillReturnError(boom)
			_, err := s.store.GetPRState(ctx, "ch")
			return err
		}},
		{"list query", false, func() error {
			s.mock.ExpectQuery(`FROM pr_state\s+WHERE channel_id IN`).WillReturnError(boom)
			_, err := s.store.ListPRStates(ctx)
			return err
		}},
		{"list scan", true, func() error {
			s.mock.ExpectQuery(`FROM pr_state\s+WHERE channel_id IN`).WillReturnRows(sqlmock.NewRows(cols).AddRow("ch", "", 0, "", 0, "", "", "", "", nil, nil, "", "", "", "", "", "", false, "", "", "", false, "", "", "not a time", "", "", nil))
			_, err := s.store.ListPRStates(ctx)
			return err
		}},
		{"list rows", false, func() error {
			s.mock.ExpectQuery(`FROM pr_state\s+WHERE channel_id IN`).WillReturnRows(sqlmock.NewRows(cols).AddRow("ch", "", 0, "", 0, "", "", "", "", nil, nil, "", "", "", "", "", "", false, "", "", "", false, "", "", time.Now(), "", "", nil).RowError(0, boom))
			_, err := s.store.ListPRStates(ctx)
			return err
		}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			err := tc.run()
			if tc.scan {
				require.Error(s.T(), err)
				return
			}
			require.ErrorIs(s.T(), err, boom)
		})
	}
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}

// TestPRStateFailedUnparsable reads a stored failed list or overrides that
// aren't JSON as none.
func (s *StoreSuite) TestPRStateFailedUnparsable() {
	cols := []string{"channel_id", "forge", "number", "agent_shas", "attempts", "last_failed_sha", "last_log_hash", "event_overrides", "conflict_sent_sha", "comments_sent_at", "comments_seen_at", "update_sent_sha", "updated_from_sha", "merge_armed", "merge_via", "armed_sha", "attention", "watching", "infra_retried_sha", "reason", "failed", "open", "threads", "title", "updated_at", "branch", "pr", "checked_at"}
	s.mock.ExpectQuery(`FROM pr_state WHERE`).WillReturnRows(sqlmock.NewRows(cols).AddRow("ch", "", 0, "", 0, "", "", "{", "", nil, nil, "", "", "", "", "", "failed", false, "", "auto_fix_off", "{", false, "", "", time.Now(), "", "", nil))
	st, err := s.store.GetPRState(context.Background(), "ch")
	require.NoError(s.T(), err)
	require.Nil(s.T(), st.Failed)
	require.Nil(s.T(), st.EventOverrides)
	require.Equal(s.T(), "auto_fix_off", st.Reason)
	require.NoError(s.T(), s.mock.ExpectationsWereMet())
}

// TestPREventOverridesMigration moves a thread's auto-fix override into its
// event overrides.
func (s *IntegrationSuite) TestPREventOverridesMigration() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()
	for _, id := range []string{"on", "off", "unset"} {
		require.NoError(s.T(), store.UpsertChannel(ctx, &Channel{ChannelID: id, Name: id}))
		require.NoError(s.T(), store.SavePRState(ctx, &PRState{ChannelID: id, Number: 1}))
	}

	// Back to before the move: pr_state with auto_fix_override, and the
	// move's migrations to run again.
	first := slices.IndexFunc(migrations, func(m migration) bool {
		return strings.Contains(m.sql, "ADD COLUMN event_overrides")
	})
	require.Positive(s.T(), first)
	for _, stmt := range []string{
		`ALTER TABLE messages DROP COLUMN quick_reply_at`,
		`ALTER TABLE messages DROP COLUMN quick_reply`,
		`ALTER TABLE messages DROP COLUMN taken_uuid`,
		`ALTER TABLE pr_state DROP COLUMN event_overrides`,
		`ALTER TABLE pr_state DROP COLUMN conflict_sent_sha`,
		`ALTER TABLE pr_state DROP COLUMN comments_sent_at`,
		`ALTER TABLE pr_state DROP COLUMN comments_seen_at`,
		`ALTER TABLE pr_state DROP COLUMN update_sent_sha`,
		`ALTER TABLE pr_state DROP COLUMN updated_from_sha`,
		`DROP TRIGGER channels_position_last`,
		`ALTER TABLE channels DROP COLUMN position`,
		`ALTER TABLE channels ADD COLUMN fork_pending INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN fork_resume_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pr_state ADD COLUMN auto_fix_override BOOLEAN`,
		`UPDATE pr_state SET auto_fix_override = 1 WHERE channel_id = 'on'`,
		`UPDATE pr_state SET auto_fix_override = 0 WHERE channel_id = 'off'`,
	} {
		_, err = store.db.ExecContext(ctx, stmt)
		require.NoError(s.T(), err)
	}
	_, err = store.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= ?`, first)
	require.NoError(s.T(), err)

	require.NoError(s.T(), RunMigrations(ctx, store.writer))

	sts, err := store.ListPRStates(ctx)
	require.NoError(s.T(), err)
	got := map[string]map[string]bool{}
	for _, st := range sts {
		got[st.ChannelID] = st.EventOverrides
	}
	require.Equal(s.T(), map[string]map[string]bool{
		"off":   {"checks_failed": false},
		"on":    {"checks_failed": true},
		"unset": nil,
	}, got)
}
