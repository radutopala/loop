package db

import (
	"context"
	"fmt"
)

// Shell history targets: a channel's Docker shells and its host shells keep
// separate histories, as their commands run on different machines.
const (
	ShellHistoryDocker = "docker"
	ShellHistoryHost   = "host"
)

// ShellHistoryEntry is one command a terminal shell ran.
type ShellHistoryEntry struct {
	ID      int64
	Command string
}

// AddShellHistory stores a command session ran in channelID's target shells
// and drops all but the keep newest of them. It returns the command's id.
func (s *SQLiteStore) AddShellHistory(ctx context.Context, channelID, target, session, command string, keep int) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO shell_history (channel_id, target, session, command, created_at) VALUES (?, ?, ?, ?, ?)`,
		channelID, target, session, command, s.nowFunc())
	if err != nil {
		return 0, fmt.Errorf("adding shell history: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("adding shell history: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM shell_history WHERE channel_id = ? AND target = ? AND id <= (
		   SELECT id FROM shell_history WHERE channel_id = ? AND target = ? ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		channelID, target, channelID, target, keep); err != nil {
		return 0, fmt.Errorf("trimming shell history: %w", err)
	}
	return id, nil
}

// ListShellHistory returns, oldest first, the newest limit commands of
// channelID's target shells after id after that another session than session
// ran. An empty session excludes none.
func (s *SQLiteStore) ListShellHistory(ctx context.Context, channelID, target, session string, after int64, limit int) ([]*ShellHistoryEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, command FROM (
		   SELECT id, command FROM shell_history WHERE channel_id = ? AND target = ? AND id > ? AND session != ?
		   ORDER BY id DESC LIMIT ?) ORDER BY id`,
		channelID, target, after, session, limit)
	if err != nil {
		return nil, fmt.Errorf("listing shell history: %w", err)
	}
	defer rows.Close()
	var out []*ShellHistoryEntry
	for rows.Next() {
		var e ShellHistoryEntry
		if err := rows.Scan(&e.ID, &e.Command); err != nil {
			return nil, fmt.Errorf("scanning shell history: %w", err)
		}
		out = append(out, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing shell history: %w", err)
	}
	return out, nil
}

// ValidShellHistoryTarget reports whether target is a shell history target.
func ValidShellHistoryTarget(target string) bool {
	return target == ShellHistoryDocker || target == ShellHistoryHost
}
