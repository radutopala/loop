package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// migration is a single schema migration step: either a SQL statement or a Go function.
type migration struct {
	sql string
	fn  func(ctx context.Context, db *sql.DB) error
}

func sqlMigration(s string) migration { return migration{sql: s} }
func funcMigration(fn func(ctx context.Context, db *sql.DB) error) migration {
	return migration{fn: fn}
}

// migrations holds all schema migrations in order.
// Migration 0 bootstraps the schema_migrations table; versions start at 1.
var migrations = []migration{
	sqlMigration(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS chats (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL UNIQUE,
		guild_id TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		channel_id TEXT NOT NULL,
		discord_msg_id TEXT NOT NULL UNIQUE,
		author_id TEXT NOT NULL,
		author_name TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		is_bot INTEGER NOT NULL DEFAULT 0,
		is_processed INTEGER NOT NULL DEFAULT 0,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (chat_id) REFERENCES chats(id)
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_channel_id ON messages(channel_id)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_is_processed ON messages(is_processed)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS scheduled_tasks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		guild_id TEXT NOT NULL DEFAULT '',
		schedule TEXT NOT NULL,
		type TEXT NOT NULL CHECK(type IN ('cron', 'interval', 'once')),
		prompt TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		next_run_at TIMESTAMP,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS task_run_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id INTEGER NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		response_text TEXT NOT NULL DEFAULT '',
		error_text TEXT NOT NULL DEFAULT '',
		started_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		finished_at TIMESTAMP,
		FOREIGN KEY (task_id) REFERENCES scheduled_tasks(id)
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS sessions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL UNIQUE,
		session_id TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS registered_channels (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL UNIQUE,
		guild_id TEXT NOT NULL DEFAULT '',
		active INTEGER NOT NULL DEFAULT 1,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS channels (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL UNIQUE,
		guild_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		active INTEGER NOT NULL DEFAULT 1,
		session_id TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`),
	// Recreate messages table with FK pointing to channels instead of chats.
	sqlMigration(`PRAGMA foreign_keys=OFF`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS messages_new (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		channel_id TEXT NOT NULL,
		discord_msg_id TEXT NOT NULL UNIQUE,
		author_id TEXT NOT NULL DEFAULT '',
		author_name TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		is_bot INTEGER NOT NULL DEFAULT 0,
		is_processed INTEGER NOT NULL DEFAULT 0,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (chat_id) REFERENCES channels(id)
	)`),
	sqlMigration(`INSERT OR IGNORE INTO messages_new SELECT * FROM messages`),
	sqlMigration(`DROP TABLE IF EXISTS messages`),
	sqlMigration(`ALTER TABLE messages_new RENAME TO messages`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_channel_id ON messages(channel_id)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_is_processed ON messages(is_processed)`),
	sqlMigration(`PRAGMA foreign_keys=ON`),
	sqlMigration(`DROP TABLE IF EXISTS chats`),
	sqlMigration(`DROP TABLE IF EXISTS sessions`),
	sqlMigration(`DROP TABLE IF EXISTS registered_channels`),
	sqlMigration(`ALTER TABLE channels ADD COLUMN dir_path TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_dir_path ON channels(dir_path) WHERE dir_path != ''`),
	funcMigration(migrateTimestampsToUTC),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN template_name TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE channels ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`DROP INDEX IF EXISTS idx_channels_dir_path`),
	sqlMigration(`CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_dir_path ON channels(dir_path) WHERE dir_path != '' AND parent_id = ''`),
	sqlMigration(`ALTER TABLE channels ADD COLUMN platform TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`DROP INDEX IF EXISTS idx_channels_dir_path`),
	sqlMigration(`CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_dir_path ON channels(dir_path, platform) WHERE dir_path != '' AND parent_id = ''`),
	sqlMigration(`ALTER TABLE messages RENAME COLUMN discord_msg_id TO msg_id`),
	// Memory file storage with chunking and dir_path scoping.
	sqlMigration(`CREATE TABLE IF NOT EXISTS memory_files (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		file_path TEXT NOT NULL,
		chunk_index INTEGER NOT NULL DEFAULT 0,
		content TEXT NOT NULL,
		content_hash TEXT NOT NULL DEFAULT '',
		embedding BLOB,
		dimensions INTEGER NOT NULL DEFAULT 0,
		dir_path TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(file_path, chunk_index, dir_path)
	)`),
	// Per-channel RBAC permissions stored as JSON.
	sqlMigration(`ALTER TABLE channels ADD COLUMN permissions TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN auto_delete_sec INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`UPDATE messages SET author_name = 'agent' WHERE author_name = 'assistant' AND is_bot = 1`),
	sqlMigration(`ALTER TABLE channels ADD COLUMN worktree INTEGER NOT NULL DEFAULT 0`),
	funcMigration(makeBackfillDirPath(os.UserHomeDir)),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN thread_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`UPDATE channels SET name = REPLACE(name, '🧵 ', '') WHERE name LIKE '🧵 %' AND platform = 'local'`),
	sqlMigration(`UPDATE channels SET name = REPLACE(name, '🧵 ', '⏱ ') WHERE name LIKE '🧵 %'`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN worktree INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_type_next_run ON scheduled_tasks(type, next_run_at)`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN origin_branch TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN update_before_run INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN running INTEGER NOT NULL DEFAULT 0`),
	// Workflow runs table.
	sqlMigration(`CREATE TABLE IF NOT EXISTS workflow_runs (
		id             TEXT PRIMARY KEY,
		workflow_name  TEXT NOT NULL,
		channel_id     TEXT NOT NULL DEFAULT '',
		dir_path       TEXT NOT NULL DEFAULT '',
		worktree_path  TEXT NOT NULL DEFAULT '',
		status         TEXT NOT NULL DEFAULT 'running',
		inputs         TEXT NOT NULL DEFAULT '{}',
		paused_node_id TEXT NOT NULL DEFAULT '',
		error_text     TEXT NOT NULL DEFAULT '',
		started_at     TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		finished_at    TIMESTAMP
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_workflow_runs_channel_id ON workflow_runs(channel_id)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_workflow_runs_status ON workflow_runs(status)`),
	// Workflow node runs table.
	sqlMigration(`CREATE TABLE IF NOT EXISTS workflow_node_runs (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id      TEXT NOT NULL,
		node_id     TEXT NOT NULL,
		status      TEXT NOT NULL DEFAULT 'pending',
		output      TEXT NOT NULL DEFAULT '',
		error_text  TEXT NOT NULL DEFAULT '',
		attempt     INTEGER NOT NULL DEFAULT 1,
		started_at  TIMESTAMP,
		finished_at TIMESTAMP,
		FOREIGN KEY (run_id) REFERENCES workflow_runs(id),
		UNIQUE(run_id, node_id)
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_workflow_node_runs_run_id ON workflow_node_runs(run_id)`),
	// Heartbeat tracking for running workflow nodes.
	sqlMigration(`ALTER TABLE workflow_node_runs ADD COLUMN last_heartbeat_at TIMESTAMP`),
	// Version-pin the workflow definition at run start time.
	sqlMigration(`ALTER TABLE workflow_runs ADD COLUMN workflow_def TEXT NOT NULL DEFAULT ''`),
	// Scheduled workflow runs: a task can start a workflow instead of an agent prompt.
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN workflow_name TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN workflow_inputs TEXT NOT NULL DEFAULT '{}'`),
	// Timeline support: agent events (thinking, tool_use, tool_result) live in the
	// messages table next to chat rows, distinguished by `kind`. Content is stored
	// inline; tool_name labels tool_use rows; is_error flags failed tool_result rows.
	sqlMigration(`ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT 'message'`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN chain_position INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN tool_use_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN tool_name TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN is_error INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_chain ON messages(channel_id, chain_position)`),
	// Index covers GetRecentMessages: filtered by channel_id + kind, ordered by created_at DESC.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_channel_kind_created ON messages(channel_id, kind, created_at DESC)`),
	// Index for memory.Indexer.Search → GetMemoryFilesByDirPath.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_memory_files_dir_path ON memory_files(dir_path)`),
	// Indexes for ListWorkflowRuns correlated subqueries.
	// idx_channels_parent_id is unconditional: callers pass parent_id as a bound
	// parameter so the planner can't prove "!= ''" at plan time, and a partial
	// index would be skipped.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_channels_parent_id ON channels(parent_id)`),
	// idx_scheduled_tasks_channel_thread can stay partial: the only call site
	// adds AND thread_id != '' so the planner picks the partial index.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_channel_thread ON scheduled_tasks(channel_id) WHERE thread_id != ''`),
	// Replace mis-ordered idx_scheduled_tasks_type_next_run: GetDueTasks filters by enabled+running, not type.
	sqlMigration(`DROP INDEX IF EXISTS idx_scheduled_tasks_type_next_run`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_due ON scheduled_tasks(next_run_at) WHERE enabled = 1 AND running = 0`),
	// Quality snapshots — one row per (channel_id, branch_name); UPSERT
	// on rescan. JSON breakdown stores []metrics.Result in encoded form
	// for the panel to forward verbatim.
	sqlMigration(`CREATE TABLE IF NOT EXISTS quality_snapshots (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		branch_name TEXT NOT NULL DEFAULT '',
		scanned_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		signal_value INTEGER NOT NULL,
		geo_mean REAL NOT NULL,
		metric_breakdown_json TEXT NOT NULL DEFAULT '{}',
		UNIQUE(channel_id, branch_name)
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_quality_snapshots_channel ON quality_snapshots(channel_id)`),
	// Per-file deficit attribution for the panel treemap. JSON array of
	// metrics.FileTile so the panel can render a "which file is dragging"
	// view instead of just the 5 aggregated metric tiles.
	sqlMigration(`ALTER TABLE quality_snapshots ADD COLUMN tile_data_json TEXT NOT NULL DEFAULT '[]'`),
	// Cached "previous signal" so the panel can render a Δ-since-last-scan
	// headline without keeping a separate history table. UPSERTs copy the
	// existing signal_value into this column before overwriting it. -1
	// means "no previous scan yet" — the panel renders the absolute value
	// instead of a delta.
	sqlMigration(`ALTER TABLE quality_snapshots ADD COLUMN previous_signal_value INTEGER NOT NULL DEFAULT -1`),
	// locked: when 1, the channel/thread cannot be deleted. UI hides the
	// delete affordance and the DELETE handlers + MCP delete_thread tool
	// reject the request. Operators flip the flag from a context-menu
	// "Lock"/"Unlock" toggle.
	sqlMigration(`ALTER TABLE channels ADD COLUMN locked INTEGER NOT NULL DEFAULT 0`),
	// DB-pull message processor columns. is_triggered marks rows the agent
	// should run on (bot mentions, DMs, replies, prefixes — values previously
	// only held in memory on bot.IncomingMessage). is_running is the per-row
	// claim flag set atomically by ClaimNextPending; daemon startup resets
	// stale rows. priority drives ordering (DESC, then id ASC) so an
	// interrupt-prompt can be inserted in front of the queue without deleting
	// other queued rows. mode persists the agent mode ("plan" or "") so the
	// processor can rebuild the request from the row.
	sqlMigration(`ALTER TABLE messages ADD COLUMN is_triggered INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN is_running INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN priority INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN mode TEXT NOT NULL DEFAULT ''`),
	// Covers ClaimNextPending: filtered by channel + queue eligibility, ordered by priority DESC, id ASC.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_pending ON messages(channel_id, is_processed, is_triggered, is_running, priority DESC, id ASC)`),
	// trigger_msg_id links every agent-emitted row (bot replies, thinking,
	// tool_use, tool_result, compacting) back to the user message that
	// triggered the run. Without this, reload-time grouping is purely
	// positional and misattributes bot replies that landed after a newer
	// queued user message. User-authored rows leave it as the zero value;
	// legacy pre-migration rows do too and fall back to positional grouping
	// in the FE.
	sqlMigration(`ALTER TABLE messages ADD COLUMN trigger_msg_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_trigger_msg_id ON messages(channel_id, trigger_msg_id) WHERE trigger_msg_id != ''`),
	// Per-iteration node runs for review/review-fix loops. Without an
	// iteration column the inline UNIQUE(run_id, node_id) constraint causes
	// every loop iteration to overwrite the prior row, so the Workflows
	// panel loses the per-iteration history. SQLite cannot drop an inline
	// UNIQUE constraint, so we recreate the table with an `iteration`
	// column and a (run_id, node_id, iteration) UNIQUE index. Existing rows
	// migrate with iteration=0 (which is also the default for non-loop and
	// pre-migration nodes).
	//
	// The SQLite recipe at https://sqlite.org/lang_altertable.html#otheralter
	// wraps a table rebuild in `PRAGMA foreign_keys=OFF; BEGIN; …; COMMIT;
	// PRAGMA foreign_keys=ON;` so child FK constraints aren't enforced
	// against the transient `_new` table mid-rewrite. We can't follow that
	// recipe via sqlMigration entries because runSQLMigration wraps every
	// sqlMigration in its own BeginTx and `PRAGMA foreign_keys` is silently
	// ignored when issued inside an open transaction — the surrounding
	// PRAGMA entries (kept below as `SELECT 1` no-op placeholders so the
	// migration version numbering stays stable for installs that already
	// ran the earlier broken shape) never actually toggled FK enforcement.
	// The rebuild is safe today only because no other table has an incoming
	// FK to workflow_node_runs (verified by grep for `REFERENCES
	// workflow_node_runs`): the rebuild's INSERT…SELECT/DROP/RENAME run
	// fine with FK enforcement on. If a future table adds such an FK, this
	// rebuild must be lifted into a `funcMigration` that issues the PRAGMA
	// via sqlDB.ExecContext (outside any tx) before the rewrite.
	sqlMigration(`SELECT 1`), // placeholder for the dropped `PRAGMA foreign_keys=OFF`; see header comment.
	sqlMigration(`CREATE TABLE workflow_node_runs_new (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id      TEXT NOT NULL,
		node_id     TEXT NOT NULL,
		iteration   INTEGER NOT NULL DEFAULT 0,
		status      TEXT NOT NULL DEFAULT 'pending',
		output      TEXT NOT NULL DEFAULT '',
		error_text  TEXT NOT NULL DEFAULT '',
		attempt     INTEGER NOT NULL DEFAULT 1,
		started_at  TIMESTAMP,
		finished_at TIMESTAMP,
		last_heartbeat_at TIMESTAMP,
		FOREIGN KEY (run_id) REFERENCES workflow_runs(id)
	)`),
	sqlMigration(`INSERT INTO workflow_node_runs_new (id, run_id, node_id, status, output, error_text, attempt, started_at, finished_at, last_heartbeat_at)
		SELECT id, run_id, node_id, status, output, error_text, attempt, started_at, finished_at, last_heartbeat_at FROM workflow_node_runs`),
	sqlMigration(`DROP TABLE workflow_node_runs`),
	sqlMigration(`ALTER TABLE workflow_node_runs_new RENAME TO workflow_node_runs`),
	sqlMigration(`CREATE UNIQUE INDEX IF NOT EXISTS workflow_node_runs_run_node_iter_unique ON workflow_node_runs(run_id, node_id, iteration)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_workflow_node_runs_run_id ON workflow_node_runs(run_id)`),
	sqlMigration(`SELECT 1`), // placeholder for the dropped `PRAGMA foreign_keys=ON`; see header comment.
	// Add 'manual' to the scheduled_tasks.type CHECK constraint. SQLite can't
	// alter a CHECK in place, so rebuild the table. task_run_logs has an
	// incoming FK to scheduled_tasks(id), so this must run as a funcMigration
	// that toggles PRAGMA foreign_keys outside a transaction (sqlMigration
	// wraps each statement in a tx, where the PRAGMA is a silent no-op).
	funcMigration(migrateScheduledTasksAddManualType),
	// base_branch records the branch a worktree thread was created from, so the
	// UI can flag a worktree still sitting at its base commit.
	sqlMigration(`ALTER TABLE channels ADD COLUMN base_branch TEXT NOT NULL DEFAULT ''`),
	// paused_channels persists ask/plan card parking across daemon restarts.
	// Without it a restart forgets the parked state: the card can't rehydrate,
	// and the startup pending-message resume re-claims the trigger and re-runs
	// it past the unanswered card. kind is 'ask' or 'plan'; mode preserves the
	// triggering run's composer mode (e.g. plan) for the resume; data is the
	// broadcast event payload JSON used to rehydrate the card.
	sqlMigration(`CREATE TABLE IF NOT EXISTS paused_channels (
		channel_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		mode TEXT NOT NULL DEFAULT '',
		data TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (channel_id, kind)
	)`),
	// Per-channel agent overrides: replace the config's claude_model /
	// claude_effort for this channel's runs when non-empty (set from the chat UI).
	sqlMigration(`ALTER TABLE channels ADD COLUMN model_override TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE channels ADD COLUMN effort_override TEXT NOT NULL DEFAULT ''`),
	// Bash scheduled tasks: when set, the task runs this script in the
	// channel's agent container instead of an agent prompt or workflow.
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN bash_script TEXT NOT NULL DEFAULT ''`),
	// Per-node input (rendered bash script / prompt) and, for prompt nodes, the
	// Claude session id — so the Workflows panel can show each node's full
	// input+output and the run can hand off resumable prompt sessions.
	sqlMigration(`ALTER TABLE workflow_node_runs ADD COLUMN input TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE workflow_node_runs ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`),
	// fork_pending marks a thread created by the fork endpoint: its session
	// id is borrowed from the SOURCE thread, so the first message must run
	// with --fork-session. Cleared whenever the row's session id is updated
	// after a run. Appended last so it never renumbers existing migrations.
	sqlMigration(`ALTER TABLE channels ADD COLUMN fork_pending INTEGER NOT NULL DEFAULT 0`),
	// not_before delays a queued message: the claim/drain skips the row until the
	// wall clock reaches this unix-seconds timestamp. 0 (the default) means no
	// delay — the row is eligible immediately, so every existing row keeps its
	// current behaviour. Set only via the delayed queue_message path. Appended
	// last so it never renumbers existing migrations.
	sqlMigration(`ALTER TABLE messages ADD COLUMN not_before INTEGER NOT NULL DEFAULT 0`),
	// task_id links a task's thread to its scheduled task, so the sidebar can
	// tell task threads apart without going by their name. The backfill reads
	// it from the name the executor has always given them.
	sqlMigration(`ALTER TABLE channels ADD COLUMN task_id INTEGER NOT NULL DEFAULT 0`),
	funcMigration(backfillChannelTaskIDs),
	// description says what a thread is for; the sidebar shows it on hover.
	sqlMigration(`ALTER TABLE channels ADD COLUMN description TEXT NOT NULL DEFAULT ''`),
	// ticket_url links a channel or thread to its ticket (Jira, GitHub, …).
	sqlMigration(`ALTER TABLE channels ADD COLUMN ticket_url TEXT NOT NULL DEFAULT ''`),
	// edit_hold_until is a unix-seconds lease the desktop app takes while the
	// user edits a queued message; the claim won't start a held row.
	sqlMigration(`ALTER TABLE messages ADD COLUMN edit_hold_until INTEGER NOT NULL DEFAULT 0`),
	// learn_override turns a channel's end-of-run learn pass on or off ("on",
	// "off"); empty inherits the config.
	sqlMigration(`ALTER TABLE channels ADD COLUMN learn_override TEXT NOT NULL DEFAULT ''`),
	// kind marks special channels; 'learn' is the hidden thread a channel's
	// learn passes run in. Empty for every existing row.
	sqlMigration(`ALTER TABLE channels ADD COLUMN kind TEXT NOT NULL DEFAULT ''`),
	// learn_proposals holds what a learn pass suggests for a channel; nothing
	// is applied until the user accepts it.
	sqlMigration(`CREATE TABLE IF NOT EXISTS learn_proposals (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id       TEXT NOT NULL,
		learn_channel_id TEXT NOT NULL,
		kind             TEXT NOT NULL,
		title            TEXT NOT NULL DEFAULT '',
		rationale        TEXT NOT NULL DEFAULT '',
		payload          TEXT NOT NULL DEFAULT '',
		status           TEXT NOT NULL DEFAULT 'pending',
		error            TEXT NOT NULL DEFAULT '',
		created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_learn_proposals_channel ON learn_proposals(channel_id, id)`),
	// withdrawn_reason says why a later learn pass withdrew a proposal.
	sqlMigration(`ALTER TABLE learn_proposals ADD COLUMN withdrawn_reason TEXT NOT NULL DEFAULT ''`),
	// explain_override turns explaining each finished turn on or off ("on",
	// "off"); empty inherits the config.
	sqlMigration(`ALTER TABLE channels ADD COLUMN explain_override TEXT NOT NULL DEFAULT ''`),
	// explanations holds one write-up per explained turn, keyed by the
	// turn's last bot message. trigger_msg_id is the message that started
	// its run in the channel's explain thread.
	sqlMigration(`CREATE TABLE IF NOT EXISTS explanations (
		id                 INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id         TEXT NOT NULL,
		message_id         TEXT NOT NULL,
		explain_channel_id TEXT NOT NULL DEFAULT '',
		trigger_msg_id     TEXT NOT NULL DEFAULT '',
		status             TEXT NOT NULL DEFAULT 'queued',
		content            TEXT NOT NULL DEFAULT '',
		error              TEXT NOT NULL DEFAULT '',
		created_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE UNIQUE INDEX IF NOT EXISTS idx_explanations_message ON explanations(channel_id, message_id)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_explanations_trigger ON explanations(explain_channel_id, trigger_msg_id)`),
	// learn_passes holds one row per learn pass, keyed to the turn it
	// reviews by the turn's last bot message. trigger_msg_id is the message
	// that started its run in the channel's learn thread.
	sqlMigration(`CREATE TABLE IF NOT EXISTS learn_passes (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id       TEXT NOT NULL,
		message_id       TEXT NOT NULL,
		learn_channel_id TEXT NOT NULL DEFAULT '',
		trigger_msg_id   TEXT NOT NULL DEFAULT '',
		status           TEXT NOT NULL DEFAULT 'queued',
		error            TEXT NOT NULL DEFAULT '',
		created_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_learn_passes_channel ON learn_passes(channel_id, id)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_learn_passes_trigger ON learn_passes(learn_channel_id, trigger_msg_id)`),
	// message_id is the turn (its last bot message) whose learn pass filed
	// a proposal; empty when it isn't known.
	sqlMigration(`ALTER TABLE learn_proposals ADD COLUMN message_id TEXT NOT NULL DEFAULT ''`),
	// session_id and transcript_uuid locate a chat message in Claude
	// Code's transcript: the session it was written to and its entry's
	// uuid. A turn's last bot message holds where the turn ended, which a
	// learn pass or an explanation forks the session at; a user message
	// holds its prompt's entry once its run ends, for a fork at it. Empty
	// on other rows and on messages stored before these were recorded.
	sqlMigration(`ALTER TABLE messages ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN transcript_uuid TEXT NOT NULL DEFAULT ''`),
	// api_tokens holds the hashes of the API tokens issued to agent
	// containers, so a daemon restart doesn't lock out running containers.
	sqlMigration(`CREATE TABLE IF NOT EXISTS api_tokens (
		token_hash   TEXT PRIMARY KEY,
		container_id TEXT NOT NULL,
		channel_id   TEXT NOT NULL,
		dir_path     TEXT NOT NULL DEFAULT '',
		created_at   DATETIME NOT NULL
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_api_tokens_container ON api_tokens(container_id)`),
	// fork_resume_at is the transcript uuid a fork_pending thread's first
	// run cuts its fork at (--resume-session-at), set when a thread is
	// forked at a message; empty forks the whole session. It clears with
	// fork_pending.
	sqlMigration(`ALTER TABLE channels ADD COLUMN fork_resume_at TEXT NOT NULL DEFAULT ''`),
	// config_revisions is the history of the config files Loop reads,
	// ~/.loop/config.json and each project's .loop/config.json: a row per
	// content a file had, stored when it changed (see ConfigRevision).
	sqlMigration(`CREATE TABLE IF NOT EXISTS config_revisions (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		path       TEXT NOT NULL,
		content    TEXT NOT NULL,
		hash       TEXT NOT NULL,
		source     TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_config_revisions_path ON config_revisions(path, id)`),
	// An api token's kind is who it was issued to: an agent container, or a
	// plugin's container, whose plugin plugin_id names.
	sqlMigration(`ALTER TABLE api_tokens ADD COLUMN kind TEXT NOT NULL DEFAULT 'agent'`),
	sqlMigration(`ALTER TABLE api_tokens ADD COLUMN plugin_id TEXT NOT NULL DEFAULT ''`),
	// plugin_state holds each installed plugin: the image digest it's pinned
	// to and the capabilities the owner approved (see PluginState).
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_state (
		plugin_id       TEXT PRIMARY KEY,
		image           TEXT NOT NULL,
		digest          TEXT NOT NULL DEFAULT '',
		version         TEXT NOT NULL,
		api             TEXT NOT NULL,
		approved_caps   TEXT NOT NULL DEFAULT '[]',
		dev             INTEGER NOT NULL DEFAULT 0,
		status          TEXT NOT NULL,
		verified_key_id TEXT NOT NULL DEFAULT '',
		installed_at    DATETIME NOT NULL,
		updated_at      DATETIME NOT NULL
	)`),
	// plugin_containers holds a plugin's container in each channel it runs
	// in (see PluginContainer).
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_containers (
		plugin_id    TEXT NOT NULL,
		channel_id   TEXT NOT NULL,
		container_id TEXT NOT NULL DEFAULT '',
		host_port    INTEGER NOT NULL DEFAULT 0,
		status       TEXT NOT NULL,
		last_error   TEXT NOT NULL DEFAULT '',
		updated_at   DATETIME NOT NULL,
		PRIMARY KEY (plugin_id, channel_id)
	)`),
	// A plugin's scheduled task runs action plugin_action of plugin
	// plugin_id; plugin_paused marks one Loop turned off because the
	// channel's project stopped enabling the plugin.
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN plugin_id TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN plugin_action TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE scheduled_tasks ADD COLUMN plugin_paused INTEGER NOT NULL DEFAULT 0`),
	// plugin_schedules holds each scheduled task Loop created for a plugin
	// action in a channel, so one the owner deletes isn't created again.
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_schedules (
		plugin_id  TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		action     TEXT NOT NULL,
		PRIMARY KEY (plugin_id, channel_id, action)
	)`),
	// plugin_runs holds each plugin agent run from when it's queued until it
	// ends (see PluginRun).
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_runs (
		run_id     TEXT PRIMARY KEY,
		plugin_id  TEXT NOT NULL,
		agent      TEXT NOT NULL,
		read_only  INTEGER NOT NULL DEFAULT 0,
		prompt     TEXT NOT NULL,
		model      TEXT NOT NULL DEFAULT '',
		effort     TEXT NOT NULL DEFAULT '',
		tools      TEXT NOT NULL DEFAULT '[]',
		thread_id  TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		created_at DATETIME NOT NULL
	)`),
	// done marks a plugin run that ended well as Loop stopped: its plugin is
	// told once Loop is back.
	sqlMigration(`ALTER TABLE plugin_runs ADD COLUMN done INTEGER NOT NULL DEFAULT 0`),
	// plugin_badges holds the label a plugin shows on a channel's sidebar
	// row (see PluginBadge).
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_badges (
		plugin_id  TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		text       TEXT NOT NULL,
		title      TEXT NOT NULL DEFAULT '',
		updated_at DATETIME NOT NULL,
		PRIMARY KEY (plugin_id, channel_id)
	)`),
	// notifications holds what Loop and the plugins tell the owner, shown
	// in each channel's notification drawer (see Notification).
	sqlMigration(`CREATE TABLE IF NOT EXISTS notifications (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		plugin_id  TEXT NOT NULL DEFAULT '',
		kind       TEXT NOT NULL,
		channel_id TEXT NOT NULL DEFAULT '',
		title      TEXT NOT NULL DEFAULT '',
		body       TEXT NOT NULL DEFAULT '',
		card       TEXT NOT NULL DEFAULT '',
		data       TEXT NOT NULL DEFAULT 'null',
		read       INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_notifications_plugin ON notifications(plugin_id, id)`),
	// The drawer lists a channel's notifications.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_notifications_channel ON notifications(channel_id, id)`),
	// data is a plugin tool node's structured result, a JSON object, which
	// later nodes read as {{.NodeData.<node id>}}.
	sqlMigration(`ALTER TABLE workflow_node_runs ADD COLUMN data TEXT NOT NULL DEFAULT ''`),
	// applied is the schedule a project config last asked of the task, so
	// the owner's edits stand until the config changes; empty on a task
	// Loop created before configs asked for them.
	sqlMigration(`ALTER TABLE plugin_schedules ADD COLUMN applied TEXT NOT NULL DEFAULT ''`),
	// plugin_composer_switches holds the state of the switches plugins put
	// in a chat's composer (see PluginSwitch).
	sqlMigration(`CREATE TABLE IF NOT EXISTS plugin_composer_switches (
		plugin_id  TEXT NOT NULL,
		channel_id TEXT NOT NULL,
		switch_id  TEXT NOT NULL,
		is_on      INTEGER NOT NULL DEFAULT 0,
		status     TEXT NOT NULL DEFAULT '',
		title      TEXT NOT NULL DEFAULT '',
		updated_at DATETIME NOT NULL,
		PRIMARY KEY (plugin_id, channel_id, switch_id)
	)`),
	// review_runs and review_findings keep the review history of a PR, keyed
	// by the repo's main dir (see ReviewRun, ReviewFinding).
	sqlMigration(`CREATE TABLE IF NOT EXISTS review_runs (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		dir_path    TEXT NOT NULL,
		pr_number   INTEGER NOT NULL,
		base_ref    TEXT NOT NULL DEFAULT '',
		channel_id  TEXT NOT NULL DEFAULT '',
		head_sha    TEXT NOT NULL DEFAULT '',
		scope       TEXT NOT NULL DEFAULT '',
		from_sha    TEXT NOT NULL DEFAULT '',
		model       TEXT NOT NULL DEFAULT '',
		effort      TEXT NOT NULL DEFAULT '',
		fork_mode   TEXT NOT NULL DEFAULT '',
		session_id  TEXT NOT NULL DEFAULT '',
		status      TEXT NOT NULL DEFAULT '',
		error       TEXT NOT NULL DEFAULT '',
		started_at  DATETIME NOT NULL,
		finished_at DATETIME
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_review_runs_pr ON review_runs(dir_path, pr_number, started_at)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS review_findings (
		dir_path       TEXT NOT NULL,
		pr_number      INTEGER NOT NULL,
		id             TEXT NOT NULL,
		run_id         INTEGER,
		path           TEXT NOT NULL DEFAULT '',
		line           INTEGER NOT NULL DEFAULT 0,
		side           TEXT NOT NULL DEFAULT '',
		category       TEXT NOT NULL DEFAULT '',
		body           TEXT NOT NULL DEFAULT '',
		verdict        TEXT NOT NULL DEFAULT '',
		verdict_reason TEXT NOT NULL DEFAULT '',
		github_id      INTEGER NOT NULL DEFAULT 0,
		url            TEXT NOT NULL DEFAULT '',
		pushed_at      DATETIME,
		outcome        TEXT NOT NULL DEFAULT '',
		deleted_reason TEXT NOT NULL DEFAULT '',
		superseded_by  TEXT NOT NULL DEFAULT '',
		created_at     DATETIME NOT NULL,
		updated_at     DATETIME NOT NULL,
		PRIMARY KEY (dir_path, pr_number, id)
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_review_findings_run ON review_findings(run_id)`),
	// review_sessions keeps which PR each channel's review session is on, and
	// the user's choices for its runs, across daemon restarts (see
	// ReviewSession).
	sqlMigration(`CREATE TABLE IF NOT EXISTS review_sessions (
		channel_id        TEXT PRIMARY KEY,
		pr_number         INTEGER NOT NULL,
		fork_mode         TEXT NOT NULL DEFAULT '',
		fork_session_id   TEXT NOT NULL DEFAULT '',
		model             TEXT NOT NULL DEFAULT '',
		effort            TEXT NOT NULL DEFAULT '',
		scope             TEXT NOT NULL DEFAULT '',
		updated_at        DATETIME NOT NULL
	)`),
	// transcripts lists, one per line, the Claude transcripts of the agent
	// passes that reported or changed a finding (see ReviewFinding).
	sqlMigration(`ALTER TABLE review_findings ADD COLUMN transcripts TEXT NOT NULL DEFAULT ''`),
	// impact is how much a real finding weighs on the PR: blocking or
	// nice_to_have, empty with any other verdict.
	sqlMigration(`ALTER TABLE review_findings ADD COLUMN impact TEXT NOT NULL DEFAULT ''`),
	// A review session's reviewed and approved commits, and its GitHub
	// thread assessments as JSON (see ReviewSession).
	sqlMigration(`ALTER TABLE review_sessions ADD COLUMN reviewed_sha TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE review_sessions ADD COLUMN approved_sha TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE review_sessions ADD COLUMN threads TEXT NOT NULL DEFAULT ''`),
	// review_id groups the runs of one review: a review loop records one
	// run per iteration (see ReviewRun).
	sqlMigration(`ALTER TABLE review_runs ADD COLUMN review_id TEXT NOT NULL DEFAULT ''`),
	// ci_state is what Loop knows of a thread's PR/MR CI (see PRState): the
	// commits its agent pushed, the fix attempts so far and the merge the
	// owner armed.
	sqlMigration(`CREATE TABLE IF NOT EXISTS ci_state (
		channel_id        TEXT PRIMARY KEY,
		forge             TEXT NOT NULL DEFAULT '',
		number            INTEGER NOT NULL DEFAULT 0,
		agent_shas        TEXT NOT NULL DEFAULT '',
		attempts          INTEGER NOT NULL DEFAULT 0,
		last_failed_sha   TEXT NOT NULL DEFAULT '',
		last_log_hash     TEXT NOT NULL DEFAULT '',
		auto_fix_override INTEGER,
		merge_armed       TEXT NOT NULL DEFAULT '',
		merge_via         TEXT NOT NULL DEFAULT '',
		armed_sha         TEXT NOT NULL DEFAULT '',
		attention         TEXT NOT NULL DEFAULT '',
		watching          INTEGER NOT NULL DEFAULT 0,
		infra_retried_sha TEXT NOT NULL DEFAULT '',
		updated_at        DATETIME NOT NULL
	)`),
	// Why the watcher last acted as it did on a failure, and the failed
	// checks it saw, as JSON (see PRState).
	sqlMigration(`ALTER TABLE ci_state ADD COLUMN reason TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE ci_state ADD COLUMN failed TEXT NOT NULL DEFAULT ''`),
	// open marks a PR/MR the last poll saw open, polled slowly while idle.
	sqlMigration(`ALTER TABLE ci_state ADD COLUMN open INTEGER NOT NULL DEFAULT 0`),
	// threads are the PR/MR's unresolved review threads, one id a line.
	sqlMigration(`ALTER TABLE ci_state ADD COLUMN threads TEXT NOT NULL DEFAULT ''`),
	// ci_state is pr_state now that it tracks the PR/MR beyond its CI, and the
	// messages that send a failure to the agent come from
	// loop-pr.
	sqlMigration(`ALTER TABLE ci_state RENAME TO pr_state`),
	sqlMigration(`UPDATE messages SET author_id = 'loop-pr' WHERE author_id = 'loop-ci'`),
	// walkthroughs holds the guided tours over files an agent shows in the
	// app's editor, one row each, kept until their channel is deleted.
	// steps is a JSON array of WalkthroughStep.
	sqlMigration(`CREATE TABLE IF NOT EXISTS walkthroughs (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		title      TEXT NOT NULL,
		steps      TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_walkthroughs_channel ON walkthroughs(channel_id, id)`),
	// add_uuid marks a user message added to a running turn and waiting to be
	// taken in: the uuid it was written to the live session under. Cleared
	// when the session echoes it back (the row turns processed) or when the
	// row is requeued because the session ended first.
	sqlMigration(`ALTER TABLE messages ADD COLUMN add_uuid TEXT NOT NULL DEFAULT ''`),
	// tags holds a message's key/value facts as a JSON object, or '' without any.
	sqlMigration(`ALTER TABLE messages ADD COLUMN tags TEXT NOT NULL DEFAULT ''`),
	// title is the PR/MR's title as its last lookup saw it.
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN title TEXT NOT NULL DEFAULT ''`),
	// tags is the tag vocabulary; channel_tags puts tags on channels and
	// threads. A tag no channel carries any more is pruned.
	sqlMigration(`CREATE TABLE IF NOT EXISTS tags (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`),
	sqlMigration(`CREATE TABLE IF NOT EXISTS channel_tags (
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
		PRIMARY KEY (channel_id, tag_id)
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_channel_tags_tag ON channel_tags(tag_id)`),
	// container_id is the container the agent run that wrote the row ran
	// in: a path a tool used there names a file in that container.
	sqlMigration(`ALTER TABLE messages ADD COLUMN container_id TEXT NOT NULL DEFAULT ''`),
	// shell_history is the commands run in a channel's terminal shells,
	// its threads' and worktree threads' among them, shared live between
	// them; target is docker or host.
	sqlMigration(`CREATE TABLE IF NOT EXISTS shell_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		target TEXT NOT NULL,
		session TEXT NOT NULL,
		command TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_shell_history_channel ON shell_history(channel_id, target, id)`),
	// channel_prs keeps the last PR/MR lookup of each channel's branch, so
	// the app shows it at once while it looks the PR up again (see ChannelPR).
	sqlMigration(`CREATE TABLE IF NOT EXISTS channel_prs (
		channel_id TEXT PRIMARY KEY,
		branch     TEXT NOT NULL,
		pr         TEXT NOT NULL DEFAULT '',
		checked_at DATETIME NOT NULL
	)`),
	// pr_state keeps the last PR/MR lookup too, which channel_prs kept, so a
	// thread's PR is in one row whoever looked it up: the app or the watcher.
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN branch TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN pr TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN checked_at DATETIME`),
	sqlMigration(`INSERT INTO pr_state (channel_id, branch, pr, checked_at, updated_at)
		SELECT channel_id, branch, pr, checked_at, checked_at FROM channel_prs WHERE true
		ON CONFLICT(channel_id) DO UPDATE SET branch = excluded.branch, pr = excluded.pr, checked_at = excluded.checked_at`),
	sqlMigration(`DROP TABLE channel_prs`),
	// Failed checks are one of the PR events that send the agent a prompt:
	// a thread's on/off for each is in event_overrides, as JSON, and its
	// auto-fix override moves there. conflict_sent_sha is the head a
	// conflict prompt went out on, comments_sent_at the newest review
	// comment sent and comments_seen_at the newest the last poll saw.
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN event_overrides TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`UPDATE pr_state SET event_overrides = json_object('checks_failed', json(CASE WHEN auto_fix_override THEN 'true' ELSE 'false' END))
		WHERE auto_fix_override IS NOT NULL`),
	sqlMigration(`ALTER TABLE pr_state DROP COLUMN auto_fix_override`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN conflict_sent_sha TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN comments_sent_at DATETIME`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN comments_seen_at DATETIME`),
	// update_sent_sha is the head Loop last brought its base into, or
	// tried to, and updated_from_sha the head an update succeeded on until
	// its new head shows up.
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN update_sent_sha TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE pr_state ADD COLUMN updated_from_sha TEXT NOT NULL DEFAULT ''`),
	// pr_log is what the PR watcher did on a thread's PR/MR: the prompts it
	// sent the agent and the notices it posted, msg_id naming the chat
	// message. A channel's entries go with it.
	sqlMigration(`CREATE TABLE IF NOT EXISTS pr_log (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		forge      TEXT NOT NULL DEFAULT '',
		number     INTEGER NOT NULL DEFAULT 0,
		kind       TEXT NOT NULL,
		head_sha   TEXT NOT NULL DEFAULT '',
		text       TEXT NOT NULL DEFAULT '',
		msg_id     TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	)`),
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_pr_log_channel ON pr_log(channel_id, number, id)`),
	sqlMigration(`CREATE TRIGGER IF NOT EXISTS pr_log_channel_deleted AFTER DELETE ON channels
		BEGIN DELETE FROM pr_log WHERE channel_id = OLD.channel_id; END`),
	// position orders a channel among its siblings (same parent_id) in the
	// sidebar. The existing rows start in the order the sidebar showed them,
	// by name, and a new channel or thread goes after its siblings.
	sqlMigration(`ALTER TABLE channels ADD COLUMN position INTEGER NOT NULL DEFAULT 0`),
	sqlMigration(`UPDATE channels SET position = (SELECT COUNT(*) FROM channels c
		WHERE c.parent_id = channels.parent_id AND (c.name < channels.name OR (c.name = channels.name AND c.id < channels.id)))`),
	sqlMigration(`CREATE TRIGGER IF NOT EXISTS channels_position_last AFTER INSERT ON channels
		BEGIN UPDATE channels SET position = (SELECT COALESCE(MAX(position), -1) + 1 FROM channels
			WHERE parent_id = NEW.parent_id AND id != NEW.id) WHERE id = NEW.id; END`),
	// The startup reset of rows a stopped daemon left running looks them up
	// by is_running. Without an index it scanned the whole table while
	// holding the writer, which blocked every write behind it.
	sqlMigration(`CREATE INDEX IF NOT EXISTS idx_messages_running ON messages(is_running) WHERE is_running = 1`),
	// Forks now copy the transcript when they're made, so nothing waits to
	// fork on its next run. A thread an older Loop left waiting still holds
	// the session it borrowed from its source, which resuming would write
	// into, so it starts fresh instead.
	sqlMigration(`UPDATE channels SET session_id = '' WHERE fork_pending = 1`),
	sqlMigration(`ALTER TABLE channels DROP COLUMN fork_pending`),
	sqlMigration(`ALTER TABLE channels DROP COLUMN fork_resume_at`),
	// A message added to a running turn keeps the uuid it was written under
	// once taken in, and holds the short answer Claude Code gives it while it
	// waits (quick_reply).
	sqlMigration(`ALTER TABLE messages ADD COLUMN taken_uuid TEXT NOT NULL DEFAULT ''`),
	sqlMigration(`ALTER TABLE messages ADD COLUMN quick_reply TEXT NOT NULL DEFAULT ''`),
	// When the quick reply arrived, NULL while there is none.
	sqlMigration(`ALTER TABLE messages ADD COLUMN quick_reply_at TIMESTAMP`),
}

// migrateScheduledTasksAddManualType rebuilds scheduled_tasks to widen the
// type CHECK constraint to include 'manual'. Columns are copied by explicit
// name so the copy is independent of column order.
func migrateScheduledTasksAddManualType(ctx context.Context, sqlDB *sql.DB) error {
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return fmt.Errorf("disabling foreign keys: %w", err)
	}
	defer func() { _, _ = sqlDB.ExecContext(ctx, `PRAGMA foreign_keys=ON`) }()

	stmts := []string{
		`CREATE TABLE scheduled_tasks_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			channel_id TEXT NOT NULL,
			guild_id TEXT NOT NULL DEFAULT '',
			schedule TEXT NOT NULL,
			type TEXT NOT NULL CHECK(type IN ('cron', 'interval', 'once', 'manual')),
			prompt TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			next_run_at TIMESTAMP,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			template_name TEXT NOT NULL DEFAULT '',
			auto_delete_sec INTEGER NOT NULL DEFAULT 0,
			thread_id TEXT NOT NULL DEFAULT '',
			worktree INTEGER NOT NULL DEFAULT 0,
			origin_branch TEXT NOT NULL DEFAULT '',
			update_before_run INTEGER NOT NULL DEFAULT 0,
			running INTEGER NOT NULL DEFAULT 0,
			workflow_name TEXT NOT NULL DEFAULT '',
			workflow_inputs TEXT NOT NULL DEFAULT '{}'
		)`,
		`INSERT INTO scheduled_tasks_new (id, channel_id, guild_id, schedule, type, prompt, enabled, next_run_at, created_at, updated_at, template_name, auto_delete_sec, thread_id, worktree, origin_branch, update_before_run, running, workflow_name, workflow_inputs)
			SELECT id, channel_id, guild_id, schedule, type, prompt, enabled, next_run_at, created_at, updated_at, template_name, auto_delete_sec, thread_id, worktree, origin_branch, update_before_run, running, workflow_name, workflow_inputs FROM scheduled_tasks`,
		`DROP TABLE scheduled_tasks`,
		`ALTER TABLE scheduled_tasks_new RENAME TO scheduled_tasks`,
		`CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_channel_thread ON scheduled_tasks(channel_id) WHERE thread_id != ''`,
		`CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_due ON scheduled_tasks(next_run_at) WHERE enabled = 1 AND running = 0`,
	}
	for _, stmt := range stmts {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rebuilding scheduled_tasks: %w", err)
		}
	}
	return nil
}

// RunMigrations executes all pending schema migrations.
func RunMigrations(ctx context.Context, sqlDB *sql.DB) error {
	// Ensure schema_migrations table exists (migration 0)
	if _, err := sqlDB.ExecContext(ctx, migrations[0].sql); err != nil {
		return fmt.Errorf("creating schema_migrations table: %w", err)
	}

	for i := 1; i < len(migrations); i++ {
		version := i
		var count int
		err := sqlDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = ?", version).Scan(&count)
		if err != nil {
			return fmt.Errorf("checking migration version %d: %w", version, err)
		}
		if count > 0 {
			continue
		}

		m := migrations[i]
		if m.fn != nil {
			// Func migrations run outside a transaction (they may issue
			// multiple statements across queries that would deadlock the
			// writer connection if held by an outer tx). They must be
			// idempotent so a crash between the func and the marker INSERT
			// is safe to replay.
			if err := m.fn(ctx, sqlDB); err != nil {
				return fmt.Errorf("executing migration %d: %w", version, err)
			}
			if _, err := sqlDB.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", version); err != nil {
				return fmt.Errorf("recording migration %d: %w", version, err)
			}
			continue
		}
		if err := runSQLMigration(ctx, sqlDB, version, m.sql); err != nil {
			return err
		}
	}

	return nil
}

// runSQLMigration executes a single SQL migration and records the version
// atomically in one transaction. A crash between the DDL and the marker
// INSERT today leaves schema_migrations out of sync with the actual schema;
// the transaction ensures both apply or neither does.
func runSQLMigration(ctx context.Context, sqlDB *sql.DB, version int, query string) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning tx for migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, query); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("executing migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", version); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("recording migration %d: %w", version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing migration %d: %w", version, err)
	}
	return nil
}

// migrateTimestampsToUTC rewrites all scheduled_tasks and task_run_logs timestamps to UTC.
func migrateTimestampsToUTC(ctx context.Context, sqlDB *sql.DB) error {
	// Migrate scheduled_tasks
	rows, err := sqlDB.QueryContext(ctx, `SELECT id, next_run_at, created_at, updated_at FROM scheduled_tasks`)
	if err != nil {
		return fmt.Errorf("querying scheduled_tasks: %w", err)
	}
	defer rows.Close()

	type taskRow struct {
		id        int64
		nextRunAt time.Time
		createdAt time.Time
		updatedAt time.Time
	}
	var taskRows []taskRow
	for rows.Next() {
		var r taskRow
		if err := rows.Scan(&r.id, &r.nextRunAt, &r.createdAt, &r.updatedAt); err != nil {
			return fmt.Errorf("scanning scheduled_task: %w", err)
		}
		taskRows = append(taskRows, r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterating scheduled_tasks: %w", err)
	}

	for _, r := range taskRows {
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE scheduled_tasks SET next_run_at = ?, created_at = ?, updated_at = ? WHERE id = ?`,
			r.nextRunAt.UTC(), r.createdAt.UTC(), r.updatedAt.UTC(), r.id,
		); err != nil {
			return fmt.Errorf("updating scheduled_task %d: %w", r.id, err)
		}
	}

	// Migrate task_run_logs
	logRows, err := sqlDB.QueryContext(ctx, `SELECT id, started_at, finished_at FROM task_run_logs`)
	if err != nil {
		return fmt.Errorf("querying task_run_logs: %w", err)
	}
	defer logRows.Close()

	type logRow struct {
		id         int64
		startedAt  time.Time
		finishedAt time.Time
	}
	var logRowList []logRow
	for logRows.Next() {
		var r logRow
		if err := logRows.Scan(&r.id, &r.startedAt, &r.finishedAt); err != nil {
			return fmt.Errorf("scanning task_run_log: %w", err)
		}
		logRowList = append(logRowList, r)
	}
	if err := logRows.Err(); err != nil {
		return fmt.Errorf("iterating task_run_logs: %w", err)
	}

	for _, r := range logRowList {
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE task_run_logs SET started_at = ?, finished_at = ? WHERE id = ?`,
			r.startedAt.UTC(), r.finishedAt.UTC(), r.id,
		); err != nil {
			return fmt.Errorf("updating task_run_log %d: %w", r.id, err)
		}
	}

	return nil
}

// makeBackfillDirPath returns a migration function that sets dir_path on
// channels/threads created before dir_path was set at creation time.
// Top-level channels get ~/.loop/{channelID}/work; threads inherit parent's dir_path.
func makeBackfillDirPath(userHomeDir func() (string, error)) func(context.Context, *sql.DB) error {
	return func(ctx context.Context, sqlDB *sql.DB) error {
		home, err := userHomeDir()
		if err != nil {
			return fmt.Errorf("getting home dir: %w", err)
		}
		loopDir := filepath.Join(home, ".loop")

		// Backfill top-level channels.
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE channels SET dir_path = ? || '/' || channel_id || '/work' WHERE dir_path = '' AND parent_id = ''`,
			loopDir,
		); err != nil {
			return fmt.Errorf("backfilling channel dir_path: %w", err)
		}

		// Backfill threads from their parent's dir_path.
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE channels SET dir_path = (SELECT p.dir_path FROM channels p WHERE p.channel_id = channels.parent_id) WHERE dir_path = '' AND parent_id != ''`,
		); err != nil {
			return fmt.Errorf("backfilling thread dir_path: %w", err)
		}

		return nil
	}
}

// taskThreadName matches the name the executor gives a task's thread,
// "task #N (`schedule`) <prompt>", with the markers it may carry: ⏱ on chat
// platforms (🧵 before it, 💨 once ephemeral) and "[ephemeral] " on local.
var taskThreadName = regexp.MustCompile(`^(\[ephemeral\] )?(🧵 |⏱ |💨 )?task #(\d+) \(`)

// backfillChannelTaskIDs sets task_id on the task threads created before it
// was stored, from their names.
func backfillChannelTaskIDs(ctx context.Context, sqlDB *sql.DB) error {
	rows, err := sqlDB.QueryContext(ctx, `SELECT channel_id, name FROM channels WHERE parent_id != '' AND task_id = 0 AND name LIKE '%task #%'`)
	if err != nil {
		return fmt.Errorf("listing threads: %w", err)
	}
	ids := map[string]int64{}
	for rows.Next() {
		var channelID, name string
		if err := rows.Scan(&channelID, &name); err != nil {
			rows.Close()
			return fmt.Errorf("scanning thread: %w", err)
		}
		m := taskThreadName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if id, err := strconv.ParseInt(m[3], 10, 64); err == nil { // \d+ only fails to parse on overflow
			ids[channelID] = id
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("listing threads: %w", err)
	}
	for channelID, taskID := range ids {
		if _, err := sqlDB.ExecContext(ctx, `UPDATE channels SET task_id = ? WHERE channel_id = ?`, taskID, channelID); err != nil {
			return fmt.Errorf("setting task_id on %s: %w", channelID, err)
		}
	}
	return nil
}
