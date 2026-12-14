package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/forge"
)

// PRState is what Loop knows of a thread's PR/MR CI. Forge and Number name
// the PR/MR it last saw; AgentSHAs are the commits the thread's agent made,
// recorded before a PR exists too. Attempts counts the fixes sent for the
// current failure streak, LastFailedSHA and LastLogHash the failure the last
// fix was for. EventOverrides turn PR events (config.PREvents) on or off
// for the thread, over the config. ConflictSentSHA is the head a conflict
// prompt was sent on, "" once the conflict is gone; CommentsSentAt is when
// the newest review comment sent was made, CommentsSeenAt the newest the
// last poll saw. UpdateSentSHA is the head Loop last updated with its base,
// or tried to, and UpdatedFromSHA the head an update succeeded on until the
// poll that sees its new head, which counts as the agent's. MergeArmed
// is the merge method the owner armed, MergeVia whether the forge ("forge")
// or Loop ("loop") merges and ArmedSHA the head it was armed on. Attention
// is "", "failed", "fixing" or "conflict"; Reason says why, and Failed are the failed
// checks of the head that failed. Open is whether the last poll saw the PR/MR
// open, and Threads are its unresolved review threads. Branch, PR and
// CheckedAt are the last lookup of the thread's branch PR/MR, as JSON, empty
// when the branch had none; SavePRLookup keeps them, SavePRState leaves them
// be.
type PRState struct {
	ChannelID       string
	Forge           string
	Number          int
	AgentSHAs       []string
	Attempts        int
	LastFailedSHA   string
	LastLogHash     string
	EventOverrides  map[string]bool
	ConflictSentSHA string
	CommentsSentAt  time.Time
	CommentsSeenAt  time.Time
	UpdateSentSHA   string
	UpdatedFromSHA  string
	MergeArmed      string
	MergeVia        string
	ArmedSHA        string
	Attention       string
	Watching        bool
	InfraRetriedSHA string
	Reason          string
	Failed          []forge.FailedCheck
	Open            bool
	Threads         []string
	Title           string
	UpdatedAt       time.Time
	Branch          string
	PR              string
	CheckedAt       time.Time
}

// prStateWriteColumns are the columns SavePRState writes; prStateColumns
// adds the lookup's.
const (
	prStateWriteColumns = `channel_id, forge, number, agent_shas, attempts, last_failed_sha, last_log_hash, event_overrides, conflict_sent_sha, comments_sent_at, comments_seen_at, update_sent_sha, updated_from_sha, merge_armed, merge_via, armed_sha, attention, watching, infra_retried_sha, reason, failed, open, threads, title, updated_at`
	prStateColumns      = prStateWriteColumns + `, branch, pr, checked_at`
)

// SavePRState stores st, replacing the channel's row.
func (s *SQLiteStore) SavePRState(ctx context.Context, st *PRState) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_state (`+prStateWriteColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(channel_id) DO UPDATE SET
		   forge = excluded.forge, number = excluded.number, agent_shas = excluded.agent_shas,
		   attempts = excluded.attempts, last_failed_sha = excluded.last_failed_sha,
		   last_log_hash = excluded.last_log_hash, event_overrides = excluded.event_overrides,
		   conflict_sent_sha = excluded.conflict_sent_sha, comments_sent_at = excluded.comments_sent_at,
		   comments_seen_at = excluded.comments_seen_at,
		   update_sent_sha = excluded.update_sent_sha, updated_from_sha = excluded.updated_from_sha,
		   merge_armed = excluded.merge_armed, merge_via = excluded.merge_via, armed_sha = excluded.armed_sha,
		   attention = excluded.attention, watching = excluded.watching,
		   infra_retried_sha = excluded.infra_retried_sha, reason = excluded.reason,
		   failed = excluded.failed, open = excluded.open, threads = excluded.threads, title = excluded.title, updated_at = excluded.updated_at`,
		st.ChannelID, st.Forge, st.Number, strings.Join(st.AgentSHAs, "\n"), st.Attempts,
		st.LastFailedSHA, st.LastLogHash, overridesJSON(st.EventOverrides), st.ConflictSentSHA,
		nullTime(st.CommentsSentAt), nullTime(st.CommentsSeenAt), st.UpdateSentSHA, st.UpdatedFromSHA, st.MergeArmed, st.MergeVia, st.ArmedSHA,
		st.Attention, st.Watching, st.InfraRetriedSHA, st.Reason, failedJSON(st.Failed), st.Open, strings.Join(st.Threads, "\n"), st.Title, s.nowFunc(),
	)
	return err
}

// SavePRLookup stores a lookup of branch's PR/MR, pr as JSON or "" without
// one, as the channel's.
func (s *SQLiteStore) SavePRLookup(ctx context.Context, channelID, branch, pr string) error {
	now := s.nowFunc()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_state (channel_id, branch, pr, checked_at, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(channel_id) DO UPDATE SET branch = excluded.branch, pr = excluded.pr, checked_at = excluded.checked_at`,
		channelID, branch, pr, now, now)
	return err
}

// GetPRState returns the channel's CI state, nil when it has none.
func (s *SQLiteStore) GetPRState(ctx context.Context, channelID string) (*PRState, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+prStateColumns+` FROM pr_state WHERE channel_id = ?`, channelID)
	st, err := scanPRState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return st, err
}

// ListPRStates returns every channel's CI state, by channel. A deleted
// channel's state is left out: a poll in flight can save it after the
// channel's delete removed it.
func (s *SQLiteStore) ListPRStates(ctx context.Context) ([]*PRState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+prStateColumns+` FROM pr_state
		WHERE channel_id IN (SELECT channel_id FROM channels) ORDER BY channel_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PRState
	for rows.Next() {
		st, err := scanPRState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func scanPRState(r interface{ Scan(...any) error }) (*PRState, error) {
	var st PRState
	var shas, failed, threads, overrides string
	var checked, sent, seen sql.NullTime
	if err := r.Scan(&st.ChannelID, &st.Forge, &st.Number, &shas, &st.Attempts, &st.LastFailedSHA,
		&st.LastLogHash, &overrides, &st.ConflictSentSHA, &sent, &seen, &st.UpdateSentSHA, &st.UpdatedFromSHA, &st.MergeArmed, &st.MergeVia, &st.ArmedSHA, &st.Attention, &st.Watching,
		&st.InfraRetriedSHA, &st.Reason, &failed, &st.Open, &threads, &st.Title, &st.UpdatedAt, &st.Branch, &st.PR, &checked); err != nil {
		return nil, err
	}
	st.CheckedAt, st.CommentsSentAt, st.CommentsSeenAt = checked.Time, sent.Time, seen.Time
	if overrides != "" {
		// A row that doesn't parse reads as no overrides: the config's
		// switches apply.
		_ = json.Unmarshal([]byte(overrides), &st.EventOverrides)
	}
	if failed != "" {
		// A row that doesn't parse reads as no failed checks: the next poll
		// lists them again.
		_ = json.Unmarshal([]byte(failed), &st.Failed)
	}
	if shas != "" {
		st.AgentSHAs = strings.Split(shas, "\n")
	}
	if threads != "" {
		st.Threads = strings.Split(threads, "\n")
	}
	return &st, nil
}

// failedJSON is the failed checks as stored, "" for none.
func failedJSON(fcs []forge.FailedCheck) string {
	if len(fcs) == 0 {
		return ""
	}
	b, _ := json.Marshal(fcs) // a slice of plain structs always marshals
	return string(b)
}

// overridesJSON is the event overrides as stored, "" for none.
func overridesJSON(o map[string]bool) string {
	if len(o) == 0 {
		return ""
	}
	b, _ := json.Marshal(o) // a map of bools always marshals
	return string(b)
}
