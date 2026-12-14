package db

import (
	"context"
	"fmt"
	"time"
)

// prLogKeep is how many entries a channel keeps in its PR log.
const prLogKeep = 200

// PRLogEntry is one thing the PR watcher did on a thread's PR/MR: Kind is
// the PR event it acted on (config.PREvents) or "rerun", "stopped" or
// "merge"; Text says what it did and MsgID names the chat message it
// posted, "" for none. MessageID is that message's row id, 0 when it's
// gone; ListPRLog fills it in.
type PRLogEntry struct {
	ID        int64     `json:"id"`
	ChannelID string    `json:"channel_id"`
	Forge     string    `json:"forge"`
	Number    int       `json:"number"`
	Kind      string    `json:"kind"`
	HeadSHA   string    `json:"head_sha,omitempty"`
	Text      string    `json:"text"`
	MsgID     string    `json:"-"`
	MessageID int64     `json:"message_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AddPRLog adds e to its channel's PR log, setting its id and time, and
// drops the channel's entries beyond the newest prLogKeep.
func (s *SQLiteStore) AddPRLog(ctx context.Context, e *PRLogEntry) error {
	e.CreatedAt = s.nowFunc()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_log (channel_id, forge, number, kind, head_sha, text, msg_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ChannelID, e.Forge, e.Number, e.Kind, e.HeadSHA, e.Text, e.MsgID, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("adding to the PR log: %w", err)
	}
	if e.ID, err = res.LastInsertId(); err != nil {
		return fmt.Errorf("adding to the PR log: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM pr_log WHERE channel_id = ? AND id <= (
		   SELECT id FROM pr_log WHERE channel_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		e.ChannelID, e.ChannelID, prLogKeep); err != nil {
		return fmt.Errorf("trimming the PR log: %w", err)
	}
	return nil
}

// ListPRLog returns the channel's PR log for the PR/MR number, newest
// first, with the row id of each entry's chat message.
func (s *SQLiteStore) ListPRLog(ctx context.Context, channelID string, number int) ([]*PRLogEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT l.id, l.channel_id, l.forge, l.number, l.kind, l.head_sha, l.text, l.msg_id, COALESCE(m.id, 0), l.created_at
		 FROM pr_log l LEFT JOIN messages m ON l.msg_id != '' AND m.msg_id = l.msg_id AND m.channel_id = l.channel_id
		 WHERE l.channel_id = ? AND l.number = ? ORDER BY l.id DESC`,
		channelID, number)
	if err != nil {
		return nil, fmt.Errorf("listing the PR log: %w", err)
	}
	defer rows.Close()
	out := []*PRLogEntry{}
	for rows.Next() {
		var e PRLogEntry
		if err := rows.Scan(&e.ID, &e.ChannelID, &e.Forge, &e.Number, &e.Kind, &e.HeadSHA, &e.Text, &e.MsgID, &e.MessageID, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("listing the PR log: %w", err)
		}
		out = append(out, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing the PR log: %w", err)
	}
	return out, nil
}
