// messages.go holds SQLiteStore methods for the messages table.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *SQLiteStore) InsertMessage(ctx context.Context, msg *Message) error {
	// chain_position is assigned atomically as MAX+1 over the channel so the
	// row sorts after every prior chat-or-event row. Single-writer SQLite
	// serialises Exec calls, so this subselect can't race itself.
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (chat_id, channel_id, msg_id, author_id, author_name, content, is_bot, is_processed, is_triggered, priority, mode, trigger_msg_id, not_before, created_at, session_id, transcript_uuid, add_uuid, tags, container_id, chain_position)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE((SELECT MAX(chain_position) FROM messages WHERE channel_id = ?), 0) + 1)`,
		msg.ChatID, msg.ChannelID, msg.MsgID, msg.AuthorID, msg.AuthorName, msg.Content,
		boolToInt(msg.IsBot), boolToInt(msg.IsProcessed), boolToInt(msg.IsTriggered),
		msg.Priority, msg.Mode, msg.TriggerMsgID, msg.NotBefore, msg.CreatedAt, msg.SessionID, msg.TranscriptUUID, msg.AddUUID, encodeTags(msg.Tags), msg.ContainerID, msg.ChannelID,
	)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	msg.ID = id
	if err := s.db.QueryRowContext(ctx, `SELECT chain_position FROM messages WHERE id = ?`, id).Scan(&msg.ChainPosition); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteStore) MarkMessagesProcessed(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE messages SET is_processed = 1 WHERE id IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	return err
}

// ClaimNextPending atomically picks the highest-priority pending row for a channel
// and marks it is_running=1 in a single transaction. Eligibility: is_processed=0,
// is_triggered=1, is_running=0, kind='message', and not delayed into the future
// (not_before = 0 or already reached). Order: priority DESC, id ASC.
// Returns nil with no error when the channel has nothing to process.
//
// A row under an edit hold (edit_hold_until still in the future) is a barrier:
// when it is next in line, nothing is claimed — rows behind it don't jump
// ahead, so the queue order the user sees is the order things run in.
func (s *SQLiteStore) ClaimNextPending(ctx context.Context, channelID string) (*Message, error) {
	var msg *Message
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx,
			`SELECT `+messageColumns+` FROM messages
			 WHERE id = (SELECT id FROM messages
			             WHERE channel_id = ? AND is_processed = 0 AND is_triggered = 1
			               AND is_running = 0 AND kind = 'message'
			               AND (not_before = 0 OR not_before <= strftime('%s','now'))
			             ORDER BY priority DESC, id ASC LIMIT 1)
			   AND edit_hold_until <= strftime('%s','now')`,
			channelID,
		)
		m, err := scanMessageRow(row)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET is_running = 1 WHERE id = ?`, m.ID); err != nil {
			return err
		}
		m.IsRunning = true
		msg = m
		return nil
	})
	return msg, err
}

// ChannelsWithDueDelayedMessages returns the distinct channel ids that have at
// least one delayed message (not_before > 0) whose delay has now elapsed and is
// still eligible to run (pending, triggered, not already running). The drain is
// event-driven, so nothing re-triggers a delayed row on its own once the delay
// passes — the orchestrator's delay poller calls this to find channels that
// need a fresh drain. Rows that never carried a delay (not_before = 0) are
// excluded so the poller only ever wakes channels that actually deferred work.
//
// An edit hold whose lease ran out (the app closed mid-edit) counts as due
// too: the hold blocked the claim, and nothing else would restart the drain.
func (s *SQLiteStore) ChannelsWithDueDelayedMessages(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT channel_id FROM messages
		 WHERE ((not_before > 0 AND not_before <= strftime('%s','now'))
		        OR (edit_hold_until > 0 AND edit_hold_until <= strftime('%s','now')))
		   AND is_processed = 0 AND is_triggered = 1 AND is_running = 0
		   AND kind = 'message'`,
	)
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

// ReleaseRunningMessage clears the is_running flag on a row. When processed=true
// also marks the row is_processed=1 — the normal completion path. processed=false
// leaves the row eligible for re-claim (used when the agent cannot be invoked,
// e.g. row picked up before channel is registered).
func (s *SQLiteStore) ReleaseRunningMessage(ctx context.Context, id int64, processed bool) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE messages SET is_running = 0, is_processed = CASE WHEN ? = 1 THEN 1 ELSE is_processed END WHERE id = ?`,
		boolToInt(processed), id,
	)
	return err
}

// RunningMessageID returns the msg_id of the user message whose run is in
// progress in the channel, or "" when none is — so a bot row posted mid-run
// from outside the orchestrator can join that run's group in the chat.
func (s *SQLiteStore) RunningMessageID(ctx context.Context, channelID string) (string, error) {
	var msgID string
	err := s.db.QueryRowContext(ctx,
		`SELECT msg_id FROM messages WHERE channel_id = ? AND is_running = 1 AND kind = 'message' ORDER BY id DESC LIMIT 1`,
		channelID,
	).Scan(&msgID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return msgID, err
}

// ResetStaleRunningMessages clears is_running=1 left over from a previous daemon
// process (the agent run cannot survive a restart) and marks those rows
// is_processed=1 so chat history doesn't keep showing them as "processing".
// Returns (channel_id, msg_id) pairs for cleared rows so the caller can
// broadcast per-channel messages.processed events. Safe to call at daemon startup.
func (s *SQLiteStore) ResetStaleRunningMessages(ctx context.Context) ([]StaleRunningMessage, error) {
	var records []StaleRunningMessage
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT channel_id, msg_id FROM messages WHERE is_running = 1`,
		)
		if err != nil {
			return err
		}
		for rows.Next() {
			var rec StaleRunningMessage
			if err := rows.Scan(&rec.ChannelID, &rec.MsgID); err != nil {
				rows.Close()
				return err
			}
			records = append(records, rec)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET is_running = 0, is_processed = 1 WHERE is_running = 1`,
		); err != nil {
			return err
		}
		return nil
	})
	return records, err
}

// MaxQueuedPriority returns the highest priority among eligible-but-not-running
// rows for a channel. Used by the interrupt branch to insert a higher-priority
// row that will be claimed ahead of everything else queued.
func (s *SQLiteStore) MaxQueuedPriority(ctx context.Context, channelID string) (int, error) {
	var prio sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX(priority) FROM messages
		 WHERE channel_id = ? AND is_processed = 0 AND is_triggered = 1 AND kind = 'message'`,
		channelID,
	).Scan(&prio)
	if err != nil {
		return 0, err
	}
	if !prio.Valid {
		return 0, nil
	}
	return int(prio.Int64), nil
}

// TakeAddedMessage marks the message added to channelID's running turn
// under uuid as processed, now that the live session has taken it in, and
// returns its msg_id. Its chain_position moves past every row so far, so the
// timeline shows it where the agent read it rather than where it was sent,
// and it links to the trigger of the latest row of a turn, the turn that read
// it, so the chat renders it inside that turn instead of after it.
// It returns "" when no waiting added row matches: the row was already
// requeued, or the echo was of some other input.
func (s *SQLiteStore) TakeAddedMessage(ctx context.Context, channelID, uuid string) (string, error) {
	var msgID string
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`UPDATE messages SET is_processed = 1, taken_uuid = add_uuid, add_uuid = '',
			   chain_position = (SELECT MAX(chain_position) FROM messages WHERE channel_id = ?) + 1,
			   trigger_msg_id = COALESCE((SELECT trigger_msg_id FROM messages WHERE channel_id = ? AND trigger_msg_id != ''
			     ORDER BY chain_position DESC, id DESC LIMIT 1), '')
			 WHERE channel_id = ? AND add_uuid = ? AND add_uuid != '' AND is_processed = 0 AND kind = 'message'
			 RETURNING msg_id`,
			channelID, channelID, channelID, uuid,
		).Scan(&msgID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return msgID, err
}

// SetQuickReply stores text, arrived at at, as the quick reply to
// channelID's message written to its live session under uuid, waiting or
// already taken in, and returns the message's msg_id, or "" when no message has that uuid. A later
// reply replaces an earlier one.
func (s *SQLiteStore) SetQuickReply(ctx context.Context, channelID, uuid, text string, at time.Time) (string, error) {
	var msgID string
	err := s.db.QueryRowContext(ctx,
		`UPDATE messages SET quick_reply = ?, quick_reply_at = ?
		 WHERE channel_id = ? AND ? != '' AND (add_uuid = ? OR taken_uuid = ?) AND kind = 'message'
		 RETURNING msg_id`,
		text, at, channelID, uuid, uuid, uuid,
	).Scan(&msgID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return msgID, err
}

// RequeueAddedMessages turns messages added to a running turn but not yet
// taken in into ordinary triggered queue rows: the one written under uuid,
// whose write failed, or, with uuid empty, all of channelID's, for when the
// live session they were written to ended before reading them. An empty
// channelID too requeues them on every channel (daemon startup). Returns
// how many rows changed.
func (s *SQLiteStore) RequeueAddedMessages(ctx context.Context, channelID, uuid string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE messages SET is_triggered = 1, add_uuid = ''
		 WHERE add_uuid != '' AND is_processed = 0 AND kind = 'message'
		   AND (? = '' OR channel_id = ?) AND (? = '' OR add_uuid = ?)`,
		channelID, channelID, uuid, uuid,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListPendingChannels returns the set of channel_ids that have at least one
// eligible (is_triggered=1, is_processed=0, is_running=0) pending message row.
// Used at daemon startup to wake processors for channels with queued work.
func (s *SQLiteStore) ListPendingChannels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT channel_id FROM messages
		 WHERE is_processed = 0 AND is_triggered = 1 AND is_running = 0 AND kind = 'message'`,
	)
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

// DeleteQueuedMessage removes a waiting (not-yet-processed, not running,
// non-bot) user message from the queue. Returns true when a row was deleted,
// false when no matching row exists (already running or processed, wrong
// channel, bot message, or never existed).
func (s *SQLiteStore) DeleteQueuedMessage(ctx context.Context, channelID, msgID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM messages WHERE channel_id = ? AND msg_id = ? AND is_bot = 0 AND is_processed = 0 AND is_running = 0 AND kind = 'message' AND add_uuid = ''`,
		channelID, msgID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// SteerQueuedMessage promotes a waiting user message to the front of the
// channel's queue so the next claim takes it. Returns true when a row was
// promoted, false when no matching row exists (already claimed, processed,
// wrong channel, bot message, or never existed).
//
// A message added to the running turn but not yet taken in can be steered too:
// stopping the run makes the agent read it at once, and if the session ends
// first, the priority puts it at the front when it's requeued.
//
// A delayed row has its not_before pulled back to 1 rather than 0: 1 is
// already in the past, so the claim accepts it, while staying > 0 keeps the
// row visible to the delay poller — which is the only thing that wakes an
// idle channel, and which ignores rows that never carried a delay.
func (s *SQLiteStore) SteerQueuedMessage(ctx context.Context, channelID, msgID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE messages
		 SET priority = COALESCE((SELECT MAX(priority) FROM messages
		                          WHERE channel_id = ? AND is_processed = 0
		                            AND is_triggered = 1 AND kind = 'message'), 0) + 1,
		     not_before = MIN(not_before, 1)
		 WHERE channel_id = ? AND msg_id = ? AND is_bot = 0 AND is_processed = 0
		   AND is_running = 0 AND kind = 'message'`,
		channelID, channelID, msgID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// waitingUserRow matches a waiting user message that no run has started yet,
// whether queued or written into a running turn and not yet taken in.
const waitingUserRow = `channel_id = ? AND msg_id = ? AND is_bot = 0 AND is_processed = 0 AND is_running = 0 AND kind = 'message'`

// queuedUserRow matches a waiting user message that isn't written into a
// running turn — the only rows an edit may change in place.
const queuedUserRow = waitingUserRow + ` AND add_uuid = ''`

// HoldQueuedMessage takes (or renews) an edit hold on a waiting user message
// until the unix-seconds time until. Returns false when the row is no longer
// waiting — a run already claimed it, it finished, or it never existed — so
// the caller knows the edit came too late. The claim and this update both go
// through the single writer, so exactly one of them wins. A message added to
// the running turn can be held too: the hold keeps it from starting only if
// it is requeued, but it lets the edit open.
func (s *SQLiteStore) HoldQueuedMessage(ctx context.Context, channelID, msgID string, until int64) (bool, error) {
	return s.execAffected(ctx, `UPDATE messages SET edit_hold_until = ? WHERE `+waitingUserRow, until, channelID, msgID)
}

// ReleaseQueuedHold drops the edit hold on a waiting user message, leaving
// its content unchanged. Returns false when no waiting row matched.
func (s *SQLiteStore) ReleaseQueuedHold(ctx context.Context, channelID, msgID string) (bool, error) {
	return s.execAffected(ctx, `UPDATE messages SET edit_hold_until = 0 WHERE `+waitingUserRow, channelID, msgID)
}

// UpdateQueuedMessage replaces the content of a waiting user message, drops
// its edit hold and its quick reply, which answered the old text. Returns
// false when the row is no longer waiting, or is added to the running turn,
// in which case nothing was changed.
func (s *SQLiteStore) UpdateQueuedMessage(ctx context.Context, channelID, msgID, content string) (bool, error) {
	return s.execAffected(ctx, `UPDATE messages SET content = ?, edit_hold_until = 0, quick_reply = '', quick_reply_at = NULL WHERE `+queuedUserRow, content, channelID, msgID)
}

// GetAddedMessage returns channelID's message msgID while it is added to
// the running turn and not yet taken in, or nil when it isn't.
func (s *SQLiteStore) GetAddedMessage(ctx context.Context, channelID, msgID string) (*Message, error) {
	return s.queryMessage(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE `+waitingUserRow+` AND add_uuid != ''`,
		channelID, msgID,
	)
}

// ReplaceAddedMessage gives the message added to channelID's running turn
// under uuid new content and the uuid newUUID it is written again under,
// and drops its edit hold and its quick reply. Returns false when no waiting
// added message has uuid.
func (s *SQLiteStore) ReplaceAddedMessage(ctx context.Context, channelID, uuid, newUUID, content string) (bool, error) {
	return s.execAffected(ctx,
		`UPDATE messages SET content = ?, add_uuid = ?, edit_hold_until = 0, quick_reply = '', quick_reply_at = NULL
		 WHERE channel_id = ? AND add_uuid = ? AND add_uuid != '' AND is_processed = 0 AND kind = 'message'`,
		content, newUUID, channelID, uuid,
	)
}

// SetHeldQuickReply stores text, arrived at at, as the quick reply to
// channelID's user message msgID, a message the queue holds, if its content is still
// content, the text the reply answers. Returns whether it stored it.
func (s *SQLiteStore) SetHeldQuickReply(ctx context.Context, channelID, msgID, content, text string, at time.Time) (bool, error) {
	return s.execAffected(ctx,
		`UPDATE messages SET quick_reply = ?, quick_reply_at = ?
		 WHERE channel_id = ? AND msg_id = ? AND content = ? AND is_bot = 0 AND kind = 'message'`,
		text, at, channelID, msgID, content,
	)
}

// execAffected runs a write and reports whether it touched any row.
func (s *SQLiteStore) execAffected(ctx context.Context, query string, args ...any) (bool, error) {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// encodeTags returns tags as the tags column stores them.
func encodeTags(tags map[string]string) string {
	if len(tags) == 0 {
		return ""
	}
	b, _ := json.Marshal(tags) // a map of strings always encodes
	return string(b)
}

// LatestPromptRowID returns the row id of the last user message the channel's
// agent has started on, or 0 when there is none. Messages still queued don't
// count.
func (s *SQLiteStore) LatestPromptRowID(ctx context.Context, channelID string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(id), 0) FROM messages
		 WHERE channel_id = ? AND kind = 'message' AND is_bot = 0 AND (is_running = 1 OR is_processed = 1)`,
		channelID,
	).Scan(&id)
	return id, err
}

// ListUserMessageContents returns the contents of the channel's most recent
// user-sent chat messages in chronological order, capped at limit. It backs
// the composer's ArrowUp history, so it deliberately excludes bot rows, agent
// event rows, and system-injected user rows (ask/plan continuations carry an
// empty author_id) — only text the user actually typed comes back.
func (s *SQLiteStore) ListUserMessageContents(ctx context.Context, channelID string, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT content FROM messages
		 WHERE channel_id = ? AND is_bot = 0 AND kind = 'message' AND author_id != '' AND content != ''
		 ORDER BY id DESC LIMIT ?`,
		channelID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Reverse DESC → chronological so the composer walks backwards naturally.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (s *SQLiteStore) GetRecentMessages(ctx context.Context, channelID string, limit int) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' ORDER BY created_at DESC LIMIT ?`,
		channelID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// ListQueuedUserMessages returns every user message on the channel that is
// still unprocessed: first the ones added to the running turn and waiting to
// be taken in, then the queue in the same (priority DESC, id ASC) order the
// processor uses to pick the next row. This is the canonical queue: the FE
// should render it directly rather than filtering its paginated subset, which
// can include stale unprocessed orphans from crashes that the in-memory
// processor will never run.
func (s *SQLiteStore) ListQueuedUserMessages(ctx context.Context, channelID string) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' AND is_bot = 0 AND is_processed = 0 ORDER BY add_uuid != '' DESC, priority DESC, id ASC`,
		channelID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// ReorderQueuedMessages rewrites priorities so the channel's queued user
// messages sort in the given msg_id order under the (priority DESC, id ASC)
// rule — the first id gets the highest priority. Ids that aren't currently
// queued user messages are simply not matched. Runs in one write transaction.
func (s *SQLiteStore) ReorderQueuedMessages(ctx context.Context, channelID string, orderedMsgIDs []string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		n := len(orderedMsgIDs)
		for i, msgID := range orderedMsgIDs {
			if _, err := tx.ExecContext(ctx,
				`UPDATE messages SET priority = ? WHERE channel_id = ? AND msg_id = ? AND kind = 'message' AND is_bot = 0 AND is_processed = 0 AND add_uuid = ''`,
				n-i, channelID, msgID,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SQLiteStore) GetMessagesCursor(ctx context.Context, channelID string, cursor int64, limit int) ([]*Message, error) {
	var rows *sql.Rows
	var err error
	if cursor > 0 {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' AND id < ? ORDER BY id DESC LIMIT ?`,
			channelID, cursor, limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' ORDER BY id DESC LIMIT ?`,
			channelID, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// SearchMessages returns the messages whose content contains query, newest
// first, across every channel but the hidden threads and side chats.
func (s *SQLiteStore) SearchMessages(ctx context.Context, query string, limit int) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE kind = 'message' AND content LIKE ?
		 AND channel_id NOT IN (SELECT channel_id FROM channels WHERE `+unlistedKind+`)
		 ORDER BY created_at DESC LIMIT ?`,
		"%"+query+"%", limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// MessageAuthor narrows a search to the messages the user sent or the ones
// the agent did; AuthorAny keeps both. The user's leave out the prompts Loop
// writes itself (LoopPromptAuthors).
type MessageAuthor string

const (
	AuthorAny   MessageAuthor = ""
	AuthorUser  MessageAuthor = "user"
	AuthorAgent MessageAuthor = "agent"
)

// LoopPromptAuthors are the author ids of the prompts Loop writes into a
// chat itself: they show as user messages (is_bot = 0), but the user didn't
// type them. A live session's turns (loop-live) aren't here: the user typed
// those into the session.
var LoopPromptAuthors = []string{"scheduled-task", "loop-learn", "loop-explain", "loop-pr", "loop-plugin", "loop-prompt-edit"}

// authorClause returns the condition author adds to a search, and its args.
func authorClause(author MessageAuthor) (string, []any) {
	switch author {
	case AuthorUser:
		args := make([]any, len(LoopPromptAuthors))
		for i, a := range LoopPromptAuthors {
			args[i] = a
		}
		return ` AND is_bot = 0 AND author_id NOT IN (?` + strings.Repeat(`, ?`, len(args)-1) + `)`, args
	case AuthorAgent:
		return ` AND is_bot = 1`, nil
	}
	return "", nil
}

// ValidAuthor reports whether a is one of the MessageAuthor values.
func ValidAuthor(a MessageAuthor) bool {
	return a == AuthorAny || a == AuthorUser || a == AuthorAgent
}

// SearchChannelMessages returns the ids of the channel's messages from
// author whose content contains query, newest first. The query is matched
// literally: LIKE wildcards in it are escaped.
func (s *SQLiteStore) SearchChannelMessages(ctx context.Context, channelID, query string, author MessageAuthor, limit int) ([]int64, error) {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	clause, authorArgs := authorClause(author)
	args := append([]any{channelID, "%" + escaped + "%"}, authorArgs...)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE channel_id = ? AND kind = 'message' AND content LIKE ? ESCAPE '\'`+clause+` ORDER BY id DESC LIMIT ?`,
		append(args, limit)...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *SQLiteStore) GetMessagesAround(ctx context.Context, channelID string, messageID int64, limit int) ([]*Message, error) {
	half := limit / 2
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageColumns+` FROM (
		   SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' AND id < ? ORDER BY id DESC LIMIT ?
		 ) UNION ALL
		 SELECT `+messageColumns+` FROM (
		   SELECT `+messageColumns+` FROM messages WHERE channel_id = ? AND kind = 'message' AND id >= ? ORDER BY id ASC LIMIT ?
		 ) ORDER BY id ASC`,
		channelID, messageID, half,
		channelID, messageID, limit-half,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// InsertAgentEvent inserts a new agent-event row (kind != "message") into the
// messages table. Caller must populate Kind plus the kind-specific payload
// fields (Content for thinking/tool_result, ToolName/Content for tool_use,
// IsError for tool_result, Content/SessionID for rewind, etc.). chain_position is assigned atomically as
// MAX+1 over the channel so the row sorts after every prior chat-or-event row
// in the same channel. MsgID defaults to a synthetic id; AuthorName defaults
// to "agent". The single-writer SQLite connection serialises Exec calls so
// the MAX+1 subselect cannot race itself.
func (s *SQLiteStore) InsertAgentEvent(ctx context.Context, evt *Message) error {
	if evt.MsgID == "" {
		evt.MsgID = fmt.Sprintf("evt-%d-%s", s.nowFunc().UnixNano(), evt.ToolUseID)
	}
	if evt.AuthorName == "" {
		evt.AuthorName = "agent"
	}
	evt.IsBot = true
	evt.IsProcessed = true
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (chat_id, channel_id, msg_id, author_id, author_name, content, is_bot, is_processed, trigger_msg_id, created_at,
		                       kind, chain_position, tool_use_id, tool_name, is_error, container_id, session_id, tags)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		         COALESCE((SELECT MAX(chain_position) FROM messages WHERE channel_id = ?), 0) + 1,
		         ?, ?, ?, ?, ?, ?)`,
		evt.ChatID, evt.ChannelID, evt.MsgID, evt.AuthorID, evt.AuthorName, evt.Content,
		boolToInt(evt.IsBot), boolToInt(evt.IsProcessed), evt.TriggerMsgID, evt.CreatedAt,
		string(evt.Kind),
		evt.ChannelID,
		evt.ToolUseID, evt.ToolName, boolToInt(evt.IsError), evt.ContainerID, evt.SessionID, encodeTags(evt.Tags),
	)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	evt.ID = id
	if err := s.db.QueryRowContext(ctx, `SELECT chain_position FROM messages WHERE id = ?`, id).Scan(&evt.ChainPosition); err != nil {
		return err
	}
	return nil
}

// GetTimeline returns a page of timeline rows for a channel — both real messages
// and agent events — ordered by (chain_position DESC, id DESC). Legacy rows
// (chain_position=0) sort by id, matching today's chat-list behaviour.
//
// Cursor semantics: pass cursorPosition=0 + cursorID=0 for the first page; for
// subsequent pages, pass the (chain_position, id) of the last item from the
// previous page so the next page picks up strictly older rows.
func (s *SQLiteStore) GetTimeline(ctx context.Context, channelID string, cursorPosition, cursorID int64, limit int) ([]*Message, error) {
	var rows *sql.Rows
	var err error
	if cursorPosition > 0 || cursorID > 0 {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageColumns+` FROM messages
			 WHERE channel_id = ?
			   AND (chain_position < ? OR (chain_position = ? AND id < ?))
			 ORDER BY chain_position DESC, id DESC LIMIT ?`,
			channelID, cursorPosition, cursorPosition, cursorID, limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageColumns+` FROM messages
			 WHERE channel_id = ?
			 ORDER BY chain_position DESC, id DESC LIMIT ?`,
			channelID, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// FirstForkableReply returns the first bot message of the turn
// triggerMsgID started in a channel that records where it sits in the
// transcript, or nil when it has none. The trigger_msg_id != ” term lets
// SQLite use the partial idx_messages_trigger_msg_id.
func (s *SQLiteStore) FirstForkableReply(ctx context.Context, channelID, triggerMsgID string) (*Message, error) {
	return s.queryMessage(ctx,
		`SELECT `+messageColumns+` FROM messages
		 WHERE channel_id = ? AND trigger_msg_id = ? AND trigger_msg_id != '' AND is_bot = 1 AND kind = 'message'
		   AND session_id != '' AND transcript_uuid != '' ORDER BY id ASC LIMIT 1`,
		channelID, triggerMsgID,
	)
}

// SetPromptTranscriptRef records where user message msgID's prompt sits in
// the transcript of session sessionID.
func (s *SQLiteStore) SetPromptTranscriptRef(ctx context.Context, channelID, msgID, sessionID, uuid string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE messages SET session_id = ?, transcript_uuid = ? WHERE channel_id = ? AND msg_id = ? AND is_bot = 0`,
		sessionID, uuid, channelID, msgID,
	)
	return err
}
