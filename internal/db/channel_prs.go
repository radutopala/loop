package db

import (
	"context"
	"fmt"
	"time"
)

// ChannelPR is the last PR/MR lookup of a channel's branch. PR is the PR as
// JSON, empty when the branch had none.
type ChannelPR struct {
	ChannelID string
	Branch    string
	PR        string
	CheckedAt time.Time
}

// SaveChannelPR stores pr, replacing the channel's last lookup.
func (s *SQLiteStore) SaveChannelPR(ctx context.Context, pr *ChannelPR) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO channel_prs (channel_id, branch, pr, checked_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(channel_id) DO UPDATE SET branch = excluded.branch, pr = excluded.pr, checked_at = excluded.checked_at`,
		pr.ChannelID, pr.Branch, pr.PR, pr.CheckedAt)
	if err != nil {
		return fmt.Errorf("saving the PR of channel: %w", err)
	}
	return nil
}

// ListChannelPRs returns each channel's last PR lookup, by channel id.
func (s *SQLiteStore) ListChannelPRs(ctx context.Context) (map[string]*ChannelPR, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT channel_id, branch, pr, checked_at FROM channel_prs`)
	if err != nil {
		return nil, fmt.Errorf("listing the PRs of channels: %w", err)
	}
	defer rows.Close()
	out := make(map[string]*ChannelPR)
	for rows.Next() {
		pr := &ChannelPR{}
		if err := rows.Scan(&pr.ChannelID, &pr.Branch, &pr.PR, &pr.CheckedAt); err != nil {
			return nil, fmt.Errorf("listing the PRs of channels: %w", err)
		}
		out[pr.ChannelID] = pr
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing the PRs of channels: %w", err)
	}
	return out, nil
}
