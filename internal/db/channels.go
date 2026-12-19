// channels.go holds SQLiteStore methods for the channels table.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/radutopala/loop/internal/types"
)

func (s *SQLiteStore) UpsertChannel(ctx context.Context, ch *Channel) error {
	var permStr string
	if !ch.Permissions.IsEmpty() {
		data, _ := json.Marshal(ch.Permissions) // Permissions is always serializable
		permStr = string(data)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO channels (channel_id, guild_id, name, dir_path, parent_id, platform, session_id, permissions, active, worktree, base_branch, locked, task_id, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(channel_id) DO UPDATE SET
		   guild_id = excluded.guild_id,
		   name = excluded.name,
		   dir_path = CASE WHEN excluded.dir_path != '' THEN excluded.dir_path ELSE channels.dir_path END,
		   parent_id = excluded.parent_id,
		   platform = CASE WHEN excluded.platform != '' THEN excluded.platform ELSE channels.platform END,
		   session_id = CASE WHEN excluded.session_id != '' THEN excluded.session_id ELSE channels.session_id END,
		   permissions = CASE WHEN excluded.permissions != '' THEN excluded.permissions ELSE channels.permissions END,
		   active = excluded.active,
		   worktree = excluded.worktree,
		   base_branch = CASE WHEN excluded.base_branch != '' THEN excluded.base_branch ELSE channels.base_branch END,
		   task_id = CASE WHEN excluded.task_id != 0 THEN excluded.task_id ELSE channels.task_id END,
		   updated_at = excluded.updated_at`,
		ch.ChannelID, ch.GuildID, ch.Name, ch.DirPath, ch.ParentID, ch.Platform, ch.SessionID, permStr, boolToInt(ch.Active), boolToInt(ch.Worktree), ch.BaseBranch, boolToInt(ch.Locked), ch.TaskID, s.nowFunc(),
	)
	return err
}

func (s *SQLiteStore) GetChannel(ctx context.Context, channelID string) (*Channel, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE channel_id = ?`,
		channelID,
	)
	ch, err := scanChannel(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return ch, err
}

func (s *SQLiteStore) GetChannelByDirPath(ctx context.Context, dirPath string, platform types.Platform) (*Channel, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+channelColumns+`
		 FROM channels WHERE dir_path = ? AND platform = ? AND parent_id = ''`,
		dirPath, platform,
	)
	ch, err := scanChannel(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return ch, err
}

func (s *SQLiteStore) GetChannelsByDirPath(ctx context.Context, dirPath string) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelColumns+`
		 FROM channels WHERE dir_path = ? AND parent_id = ''`,
		dirPath,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanChannels(rows)
}

// GetWorktreeChannelsByDirPath returns the worktree channels working in
// dirPath. Unlike GetChannelsByDirPath, it finds channels with a parent, as
// worktree channels have.
func (s *SQLiteStore) GetWorktreeChannelsByDirPath(ctx context.Context, dirPath string) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelColumns+`
		 FROM channels WHERE dir_path = ? AND worktree = 1 ORDER BY name ASC`,
		dirPath,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanChannels(rows)
}

func (s *SQLiteStore) IsChannelActive(ctx context.Context, channelID string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM channels WHERE channel_id = ? AND active = 1`,
		channelID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// SessionInUse reports whether a channel other than exceptChannelID has
// sessionID as its session.
func (s *SQLiteStore) SessionInUse(ctx context.Context, sessionID, exceptChannelID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM channels WHERE session_id = ? AND channel_id != ?`,
		sessionID, exceptChannelID,
	).Scan(&n)
	return n > 0, err
}

// UpdateSessionID sets the channel's session.
func (s *SQLiteStore) UpdateSessionID(ctx context.Context, channelID string, sessionID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET session_id = ?, updated_at = ? WHERE channel_id = ?`,
		sessionID, s.nowFunc(), channelID,
	)
	return err
}

// UpdateChannelAgentOverrides sets the per-channel model/effort overrides.
// Empty strings clear the override (inherit from config). Applies to a single
// channel/thread row — threads do not inherit a parent's override.
func (s *SQLiteStore) UpdateChannelAgentOverrides(ctx context.Context, channelID, model, effort string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET model_override = ?, effort_override = ?, updated_at = ? WHERE channel_id = ?`,
		model, effort, s.nowFunc(), channelID,
	)
	return err
}

func (s *SQLiteStore) UpdateChannelPermissions(ctx context.Context, channelID string, perms types.Permissions) error {
	data, _ := json.Marshal(perms) // Permissions is always serializable
	permStr := string(data)
	now := s.nowFunc()
	// Update the channel and propagate to all child threads
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET permissions = ?, updated_at = ? WHERE channel_id = ? OR parent_id = ?`,
		permStr, now, channelID, channelID,
	)
	return err
}

// UpdateChannelLocked flips the locked flag on a single channel/thread row.
// The flag is intentionally not propagated to children: a parent channel's
// lock state is independent from its threads'.
func (s *SQLiteStore) UpdateChannelLocked(ctx context.Context, channelID string, locked bool) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET locked = ?, updated_at = ? WHERE channel_id = ?`,
		boolToInt(locked), s.nowFunc(), channelID,
	)
	return err
}

// UpdateChannelName sets the name of a channel.
func (s *SQLiteStore) UpdateChannelName(ctx context.Context, channelID, name string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET name = ?, updated_at = ? WHERE channel_id = ?`,
		name, s.nowFunc(), channelID,
	)
	return err
}

// UpdateChannelTicketURL sets a channel's ticket URL; empty clears it.
func (s *SQLiteStore) UpdateChannelTicketURL(ctx context.Context, channelID, ticketURL string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET ticket_url = ?, updated_at = ? WHERE channel_id = ?`,
		ticketURL, s.nowFunc(), channelID,
	)
	return err
}

// UpdateChannelDescription sets a channel's description; empty clears it.
func (s *SQLiteStore) UpdateChannelDescription(ctx context.Context, channelID, description string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channels SET description = ?, updated_at = ? WHERE channel_id = ?`,
		description, s.nowFunc(), channelID,
	)
	return err
}

// subtreeIDs selects the channel_id taking ? and the ids of every channel
// under it, at any depth: its threads, their task threads and forks, and
// the hidden threads and side chats under any of them.
const subtreeIDs = `WITH RECURSIVE tree(id) AS (SELECT ? UNION SELECT c.channel_id FROM channels c JOIN tree ON c.parent_id = tree.id) SELECT id FROM tree`

// subtreeTables are the tables whose rows go with a deleted channel, with
// the error each delete is wrapped in.
var subtreeTables = []struct{ table, what string }{
	{"messages", "messages"},
	{"quality_snapshots", "quality snapshots"},
	{"shell_history", "shell history"},
	{"pr_state", "PRs"},
	{"learn_proposals", "learn proposals"},
	{"explanations", "explanations"},
	{"learn_passes", "learn passes"},
	{"walkthroughs", "walkthroughs"},
}

// DeleteChannel deletes a channel or thread with everything under it, at
// any depth (see subtreeIDs), and their messages, quality snapshots, shell
// history, PRs, learn proposals and passes, explanations and walkthroughs,
// so no thread is left behind with its parent gone.
func (s *SQLiteStore) DeleteChannel(ctx context.Context, channelID string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for _, t := range subtreeTables {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.table+` WHERE channel_id IN (`+subtreeIDs+`)`, channelID); err != nil {
				return fmt.Errorf("deleting %s: %w", t.what, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE channel_id IN (`+subtreeIDs+`)`, channelID); err != nil {
			return fmt.Errorf("deleting channels: %w", err)
		}
		return nil
	})
}

// ListChannelDescendants returns every channel under channelID, at any
// depth and of every kind, which DeleteChannel deletes with it.
func (s *SQLiteStore) ListChannelDescendants(ctx context.Context, channelID string) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE channel_id IN (`+subtreeIDs+`) AND channel_id != ? ORDER BY id`,
		channelID, channelID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanChannels(rows)
}

// hiddenKind is the SQL condition that a channels row is a hidden thread,
// the query form of IsHiddenKind. A plugin's kind needs an id after the
// prefix, hence the `_`.
const hiddenKind = `(kind IN ('` + ChannelKindLearn + `', '` + ChannelKindExplain + `', '` + ChannelKindPromptEdit + `') OR kind LIKE '` + ChannelKindPluginPrefix + `_%')`

// unlistedKind is the SQL condition that a channels row is a hidden thread
// or a side chat, as IsUnlistedKind.
const unlistedKind = `(kind = '` + ChannelKindSide + `' OR ` + hiddenKind + `)`

func (s *SQLiteStore) ListChannelIDsByParentID(ctx context.Context, parentID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT channel_id FROM channels WHERE parent_id = ?`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ChannelActivity returns when each channel's newest message was written,
// keyed by channel id. Channels without messages are absent. Each lookup
// is the max id on idx_messages_channel_id, so it stays cheap however long
// the history is.
func (s *SQLiteStore) ChannelActivity(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.channel_id, m.created_at FROM channels c
		 JOIN messages m ON m.id = (SELECT MAX(id) FROM messages WHERE channel_id = c.channel_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activity := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		activity[id] = at
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return activity, nil
}

// SetChannelOrder puts the children of parentID ("" for the top-level
// channels) in the given order: the first id gets position 0. An id that
// isn't a child of parentID is not matched, so a reorder can't move a
// channel under another parent. Runs in one write transaction.
func (s *SQLiteStore) SetChannelOrder(ctx context.Context, parentID string, channelIDs []string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for i, channelID := range channelIDs {
			if _, err := tx.ExecContext(ctx,
				`UPDATE channels SET position = ? WHERE channel_id = ? AND parent_id = ?`,
				i, channelID, parentID,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLiteStore) ListChannels(ctx context.Context) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelColumns+`
		 FROM channels ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanChannels(rows)
}
