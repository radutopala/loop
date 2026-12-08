package db

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func commands(entries []*ShellHistoryEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Command)
	}
	return out
}

// TestShellHistory adds, trims and lists a channel's shell commands against
// a real SQLite: each channel and target keeps its own, a list of both
// targets has both, and a session doesn't get its own commands back.
func (s *IntegrationSuite) TestShellHistory() {
	store, err := NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	defer store.Close()
	ctx := context.Background()

	add := func(channelID, target, session, cmd string, keep int) int64 {
		id, err := store.AddShellHistory(ctx, channelID, target, session, cmd, keep)
		require.NoError(s.T(), err)
		return id
	}
	list := func(channelID, target, session string, after int64, limit int) []string {
		got, err := store.ListShellHistory(ctx, channelID, []string{target}, session, after, limit)
		require.NoError(s.T(), err)
		return commands(got)
	}

	require.Empty(s.T(), list("ch-1", ShellHistoryDocker, "", 0, 10))

	first := add("ch-1", ShellHistoryDocker, "a", "ls", 3)
	add("ch-1", ShellHistoryDocker, "b", "make test", 3)
	add("ch-1", ShellHistoryHost, "a", "brew update", 3)
	add("ch-2", ShellHistoryDocker, "a", "pwd", 3)
	last := add("ch-1", ShellHistoryDocker, "a", "git status", 3)
	require.Greater(s.T(), last, first)

	require.Equal(s.T(), []string{"ls", "make test", "git status"}, list("ch-1", ShellHistoryDocker, "", 0, 10))
	require.Equal(s.T(), []string{"make test", "git status"}, list("ch-1", ShellHistoryDocker, "", 0, 2), "the newest limit")
	require.Equal(s.T(), []string{"make test"}, list("ch-1", ShellHistoryDocker, "a", first, 10), "another session's after first")
	require.Equal(s.T(), []string{"brew update"}, list("ch-1", ShellHistoryHost, "", 0, 10))
	both, err := store.ListShellHistory(ctx, "ch-1", []string{ShellHistoryDocker, ShellHistoryHost}, "b", first, 10)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"brew update", "git status"}, commands(both), "both targets, in the order they ran")

	add("ch-1", ShellHistoryDocker, "b", "go vet", 3)
	require.Equal(s.T(), []string{"make test", "git status", "go vet"}, list("ch-1", ShellHistoryDocker, "", 0, 10), "trimmed to keep")
	require.Equal(s.T(), []string{"pwd"}, list("ch-2", ShellHistoryDocker, "", 0, 10), "another channel isn't trimmed")
}

func (s *StoreSuite) TestShellHistoryErrors() {
	ctx := context.Background()
	boom := errors.New("boom")
	tests := []struct {
		name string
		scan bool
		run  func() error
	}{
		{"add insert", false, func() error {
			s.mock.ExpectExec(`INSERT INTO shell_history`).WillReturnError(boom)
			_, err := s.store.AddShellHistory(ctx, "ch-1", "docker", "a", "ls", 10)
			return err
		}},
		{"add insert id", false, func() error {
			s.mock.ExpectExec(`INSERT INTO shell_history`).WillReturnResult(sqlmock.NewErrorResult(boom))
			_, err := s.store.AddShellHistory(ctx, "ch-1", "docker", "a", "ls", 10)
			return err
		}},
		{"add trim", false, func() error {
			s.mock.ExpectExec(`INSERT INTO shell_history`).WillReturnResult(sqlmock.NewResult(1, 1))
			s.mock.ExpectExec(`DELETE FROM shell_history`).WithArgs("ch-1", "docker", "ch-1", "docker", 10).WillReturnError(boom)
			_, err := s.store.AddShellHistory(ctx, "ch-1", "docker", "a", "ls", 10)
			return err
		}},
		{"list query", false, func() error {
			s.mock.ExpectQuery(`FROM shell_history`).WillReturnError(boom)
			_, err := s.store.ListShellHistory(ctx, "ch-1", []string{"docker"}, "a", 0, 10)
			return err
		}},
		{"list scan", true, func() error {
			s.mock.ExpectQuery(`FROM shell_history`).WillReturnRows(sqlmock.NewRows([]string{"id", "command"}).AddRow("x", "ls"))
			_, err := s.store.ListShellHistory(ctx, "ch-1", []string{"docker"}, "a", 0, 10)
			return err
		}},
		{"list rows", false, func() error {
			s.mock.ExpectQuery(`FROM shell_history`).WithArgs("ch-1", "docker", int64(4), "a", 10).
				WillReturnRows(sqlmock.NewRows([]string{"id", "command"}).AddRow(5, "ls").RowError(0, boom))
			_, err := s.store.ListShellHistory(ctx, "ch-1", []string{"docker"}, "a", 4, 10)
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

func (s *StoreSuite) TestValidShellHistoryTarget() {
	for target, want := range map[string]bool{"docker": true, "host": true, "": false, "vm": false} {
		require.Equal(s.T(), want, ValidShellHistoryTarget(target), target)
	}
}
