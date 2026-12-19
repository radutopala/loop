package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/radutopala/loop/internal/types"
)

// Store defines all database operations.
type Store interface {
	UpsertChannel(ctx context.Context, ch *Channel) error
	GetChannel(ctx context.Context, channelID string) (*Channel, error)
	GetChannelByDirPath(ctx context.Context, dirPath string, platform types.Platform) (*Channel, error)
	GetChannelsByDirPath(ctx context.Context, dirPath string) ([]*Channel, error)
	GetWorktreeChannelsByDirPath(ctx context.Context, dirPath string) ([]*Channel, error)
	IsChannelActive(ctx context.Context, channelID string) (bool, error)
	UpdateSessionID(ctx context.Context, channelID string, sessionID string) error
	SessionInUse(ctx context.Context, sessionID, exceptChannelID string) (bool, error)
	UpdateChannelAgentOverrides(ctx context.Context, channelID, model, effort string) error
	UpdateChannelPermissions(ctx context.Context, channelID string, perms types.Permissions) error
	UpdateChannelLocked(ctx context.Context, channelID string, locked bool) error
	UpdateChannelName(ctx context.Context, channelID, name string) error
	UpdateChannelDescription(ctx context.Context, channelID, description string) error
	UpdateChannelTicketURL(ctx context.Context, channelID, ticketURL string) error
	UpdateChannelTags(ctx context.Context, channelID string, add, remove []string) ([]string, error)
	ListChannelTags(ctx context.Context) ([]TagCount, error)
	DeleteChannel(ctx context.Context, channelID string) error
	ListChannelDescendants(ctx context.Context, channelID string) ([]*Channel, error)
	ListChannelIDsByParentID(ctx context.Context, parentID string) ([]string, error)
	UpsertPausedChannel(ctx context.Context, p *PausedChannel) error
	DeletePausedChannel(ctx context.Context, channelID, kind string) error
	ListPausedChannels(ctx context.Context) ([]*PausedChannel, error)
	InsertMessage(ctx context.Context, msg *Message) error
	MarkMessagesProcessed(ctx context.Context, ids []int64) error
	DeleteQueuedMessage(ctx context.Context, channelID, msgID string) (bool, error)
	SteerQueuedMessage(ctx context.Context, channelID, msgID string) (bool, error)
	HoldQueuedMessage(ctx context.Context, channelID, msgID string, until int64) (bool, error)
	ReleaseQueuedHold(ctx context.Context, channelID, msgID string) (bool, error)
	UpdateQueuedMessage(ctx context.Context, channelID, msgID, content string) (bool, error)
	ClaimNextPending(ctx context.Context, channelID string) (*Message, error)
	ChannelsWithDueDelayedMessages(ctx context.Context) ([]string, error)
	ReleaseRunningMessage(ctx context.Context, id int64, processed bool) error
	RunningMessageID(ctx context.Context, channelID string) (string, error)
	ResetStaleRunningMessages(ctx context.Context) ([]StaleRunningMessage, error)
	MaxQueuedPriority(ctx context.Context, channelID string) (int, error)
	ListPendingChannels(ctx context.Context) ([]string, error)
	TakeAddedMessage(ctx context.Context, channelID, uuid string) (string, error)
	SetQuickReply(ctx context.Context, channelID, uuid, text string, at time.Time) (string, error)
	GetAddedMessage(ctx context.Context, channelID, msgID string) (*Message, error)
	ReplaceAddedMessage(ctx context.Context, channelID, uuid, newUUID, content string) (bool, error)
	SetHeldQuickReply(ctx context.Context, channelID, msgID, content, text string, at time.Time) (bool, error)
	RequeueAddedMessages(ctx context.Context, channelID, uuid string) (int64, error)
	GetRecentMessages(ctx context.Context, channelID string, limit int) ([]*Message, error)
	ListUserMessageContents(ctx context.Context, channelID string, limit int) ([]string, error)
	LatestPromptRowID(ctx context.Context, channelID string) (int64, error)
	ListQueuedUserMessages(ctx context.Context, channelID string) ([]*Message, error)
	ReorderQueuedMessages(ctx context.Context, channelID string, orderedMsgIDs []string) error
	SetChannelOrder(ctx context.Context, parentID string, channelIDs []string) error
	GetMessagesCursor(ctx context.Context, channelID string, cursor int64, limit int) ([]*Message, error)
	SearchMessages(ctx context.Context, query string, limit int) ([]*Message, error)
	SearchChannelMessages(ctx context.Context, channelID, query string, author MessageAuthor, limit int) ([]int64, error)
	GetMessagesAround(ctx context.Context, channelID string, messageID int64, limit int) ([]*Message, error)
	InsertAgentEvent(ctx context.Context, evt *Message) error
	GetTimeline(ctx context.Context, channelID string, cursorPosition, cursorID int64, limit int) ([]*Message, error)
	CreateScheduledTask(ctx context.Context, task *ScheduledTask) (int64, error)
	GetDueTasks(ctx context.Context, now time.Time) ([]*ScheduledTask, error)
	UpdateScheduledTask(ctx context.Context, task *ScheduledTask) error
	AdvanceScheduledTask(ctx context.Context, task *ScheduledTask) error
	DeleteScheduledTask(ctx context.Context, id int64) error
	ListScheduledTasks(ctx context.Context, channelID string) ([]*ScheduledTask, error)
	ListAllScheduledTasks(ctx context.Context) ([]*ScheduledTask, error)
	UpdateScheduledTaskEnabled(ctx context.Context, id int64, enabled bool) error
	UpdateScheduledTaskThreadID(ctx context.Context, id int64, threadID string) error
	LinkTaskThread(ctx context.Context, ch *Channel, taskID int64, threadID string) error
	UpdateScheduledTaskOriginBranch(ctx context.Context, id int64, branch string) error
	MoveScheduledTask(ctx context.Context, m TaskMove) error
	ClaimScheduledTaskRunning(ctx context.Context, id int64) (bool, error)
	ReleaseScheduledTaskRunning(ctx context.Context, id int64) error
	ResetStaleRunningTasks(ctx context.Context) (int64, error)
	GetScheduledTask(ctx context.Context, id int64) (*ScheduledTask, error)
	GetScheduledTaskByTemplateName(ctx context.Context, channelID, templateName string) (*ScheduledTask, error)
	ListChannels(ctx context.Context) ([]*Channel, error)
	ChannelActivity(ctx context.Context) (map[string]time.Time, error)
	InsertTaskRunLog(ctx context.Context, log *TaskRunLog) (int64, error)
	UpdateTaskRunLog(ctx context.Context, log *TaskRunLog) error
	ListTaskRunLogs(ctx context.Context, taskID int64, limit int) ([]*TaskRunLog, error)
	UpsertMemoryFile(ctx context.Context, file *MemoryFile) error
	GetMemoryFilesByDirPath(ctx context.Context, dirPath string) ([]*MemoryFile, error)
	GetMemoryFileHash(ctx context.Context, filePath, dirPath string) (string, error)
	DeleteMemoryFile(ctx context.Context, filePath, dirPath string) error
	ListDistinctMemoryFilePaths(ctx context.Context, dirPath string) ([]MemoryFileInfo, error)
	CreateWorkflowRunWithNodes(ctx context.Context, run *WorkflowRun, nodeIDs []string) error
	GetWorkflowRun(ctx context.Context, id string) (*WorkflowRun, error)
	UpdateWorkflowRun(ctx context.Context, run *WorkflowRun) error
	MarkRunFailedWithStaleNodes(ctx context.Context, runID, errorText, nodeErrorText string, finishedAt time.Time) error
	ListWorkflowRuns(ctx context.Context, channelID string, limit, offset int) ([]*WorkflowRun, error)
	ListWorkflowRunsByStatus(ctx context.Context, statuses []WorkflowRunStatus) ([]*WorkflowRun, error)
	UpsertNodeRun(ctx context.Context, nr *NodeRun) error
	ListNodeRuns(ctx context.Context, runID string) ([]*NodeRun, error)
	UpdateNodeHeartbeat(ctx context.Context, runID, nodeID string, iteration int) error
	DeleteWorkflowRun(ctx context.Context, id string) error
	UpdateChannelLearnOverride(ctx context.Context, channelID, value string) error
	GetHiddenThread(ctx context.Context, parentID, kind string) (*Channel, error)
	ListPluginThreads(ctx context.Context, pluginID string) ([]*Channel, error)
	InsertHiddenThread(ctx context.Context, ch *Channel) error
	InsertSideChat(ctx context.Context, ch *Channel) error
	ListSideChats(ctx context.Context, parentID string) ([]*Channel, error)
	FileLearnProposals(ctx context.Context, channelID string, proposals []*LearnProposal, withdraw []LearnWithdrawal) ([]*LearnProposal, error)
	ListLearnProposals(ctx context.Context, channelID string) ([]*LearnProposal, error)
	GetLearnProposal(ctx context.Context, id int64) (*LearnProposal, error)
	ClaimLearnProposal(ctx context.Context, id int64) (bool, error)
	SetLearnProposalStatus(ctx context.Context, id int64, status, errText string) error
	UpdateChannelExplainOverride(ctx context.Context, channelID, value string) error
	GetChatMessage(ctx context.Context, channelID, msgID string) (*Message, error)
	LastBotMessage(ctx context.Context, channelID, triggerMsgID string) (*Message, error)
	FirstForkableReply(ctx context.Context, channelID, triggerMsgID string) (*Message, error)
	SetPromptTranscriptRef(ctx context.Context, channelID, msgID, sessionID, uuid string) error
	QueueExplanation(ctx context.Context, e *Explanation) (*Explanation, bool, error)
	GetExplanation(ctx context.Context, channelID, messageID string) (*Explanation, error)
	GetExplanationByTrigger(ctx context.Context, explainChannelID, triggerMsgID string) (*Explanation, error)
	UpdateExplanation(ctx context.Context, id int64, status, content, errText string) error
	ListExplanations(ctx context.Context, channelID string) ([]*Explanation, error)
	FailInterruptedExplanations(ctx context.Context) (int64, error)
	CreateWalkthrough(ctx context.Context, w *Walkthrough) (*Walkthrough, error)
	GetWalkthrough(ctx context.Context, id int64) (*Walkthrough, error)
	ListWalkthroughs(ctx context.Context, channelID string) ([]*Walkthrough, error)
	DeleteWalkthrough(ctx context.Context, channelID string, id int64) (bool, error)
	InsertConfigRevision(ctx context.Context, rev *ConfigRevision, keep int) (bool, error)
	ListConfigRevisions(ctx context.Context, path string) ([]*ConfigRevision, error)
	GetConfigRevision(ctx context.Context, id int64) (*ConfigRevision, error)
	ListConfigRevisionFiles(ctx context.Context, prefix string) ([]*ConfigRevisionFile, error)
	InsertLearnPass(ctx context.Context, p *LearnPass) (*LearnPass, error)
	GetLearnPassByTrigger(ctx context.Context, learnChannelID, triggerMsgID string) (*LearnPass, error)
	UpdateLearnPass(ctx context.Context, id int64, status, errText string) error
	ListLearnPasses(ctx context.Context, channelID string) ([]*LearnPass, error)
	LatestLearnPass(ctx context.Context, learnChannelID string) (*LearnPass, error)
	ActiveLearnPass(ctx context.Context, channelID, messageID string) (*LearnPass, error)
	LearnPassRunning(ctx context.Context, learnChannelID string) (bool, error)
	FailInterruptedLearnPasses(ctx context.Context) (int64, error)
	CreateReviewRun(ctx context.Context, run *ReviewRun) (int64, error)
	FinishReviewRun(ctx context.Context, id int64, status, sessionID, model, errText string) error
	LastReviewedHead(ctx context.Context, dirPath string, prNumber int) (string, error)
	ListReviewRuns(ctx context.Context, dirPath string, prNumber int) ([]*ReviewRun, error)
	SaveReviewFinding(ctx context.Context, f *ReviewFinding) error
	DeleteReviewFinding(ctx context.Context, dirPath string, prNumber int, id, reason, supersededBy string) error
	ListReviewFindings(ctx context.Context, dirPath string, prNumber int) ([]*ReviewFinding, error)
	PruneReviewHistory(ctx context.Context, before time.Time) (int64, error)
	ReviewStats(ctx context.Context, f ReviewStatsFilter) (*ReviewStats, error)
	SaveReviewSession(ctx context.Context, rs *ReviewSession) error
	DeleteReviewSession(ctx context.Context, channelID string) error
	ListReviewSessions(ctx context.Context) ([]*ReviewSession, error)
	AddShellHistory(ctx context.Context, channelID, target, session, command string, keep int) (int64, error)
	SavePRLookup(ctx context.Context, channelID, branch, pr string) error
	ListPRStates(ctx context.Context) ([]*PRState, error)
	ListPRLog(ctx context.Context, channelID string, number int) ([]*PRLogEntry, error)
	ListShellHistory(ctx context.Context, channelID string, targets []string, session string, after int64, limit int) ([]*ShellHistoryEntry, error)
	BackupInto(ctx context.Context, path string) error
	Close() error
}

// dbConn abstracts the database methods used by SQLiteStore so that reads and
// writes can be routed to separate connections.
type dbConn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	Close() error
}

// splitDB routes reads to a pooled reader and writes to a single-connection
// writer. SQLite WAL mode supports concurrent readers with one writer.
type splitDB struct {
	writer *sql.DB
	reader *sql.DB
}

func (s *splitDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.writer.ExecContext(ctx, query, args...)
}

func (s *splitDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.reader.QueryContext(ctx, query, args...)
}

func (s *splitDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return s.reader.QueryRowContext(ctx, query, args...)
}

func (s *splitDB) Close() error {
	err1 := s.writer.Close()
	err2 := s.reader.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

// SQLiteStore implements Store using SQLite.
type SQLiteStore struct {
	db      dbConn
	writer  *sql.DB
	reader  *sql.DB
	nowFunc func() time.Time
}

// NewSQLiteStore opens a SQLite database and returns a new SQLiteStore.
func NewSQLiteStore(dsn string) (*SQLiteStore, error) {
	return newSQLiteStoreWith(sql.Open, dsn)
}

func newSQLiteStoreWith(openFunc func(string, string) (*sql.DB, error), dsn string) (*SQLiteStore, error) {
	writer, err := openFunc("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	// Single writer connection: serializes writes and ensures PRAGMAs stick.
	writer.SetMaxOpenConns(1)

	if err := initDB(writer); err != nil {
		writer.Close()
		return nil, err
	}

	reader, err := openFunc("sqlite", readerDSN(dsn))
	if err != nil {
		writer.Close()
		return nil, fmt.Errorf("opening reader database: %w", err)
	}

	db := &splitDB{writer: writer, reader: reader}
	return &SQLiteStore{db: db, writer: writer, reader: reader, nowFunc: func() time.Time { return time.Now().UTC() }}, nil
}

// readerDSN is dsn with the reader pool's per-connection pragmas, which the
// driver runs on each connection it opens: a PRAGMA run once on a pool sets
// only the one connection it ran on. Readers wait out a writer's lock, and
// keep initDB's page cache size.
func readerDSN(dsn string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%s_pragma=busy_timeout(%d)&_pragma=cache_size(%d)", dsn, sep, busyTimeoutMS, cacheSizeKB)
}

// WriterDB returns the underlying writer connection. This is used by
// auxiliary migration runners (e.g. internal/fsmigrate) that track applied
// versions in the same SQLite database. Returns nil for stores constructed
// via NewSQLiteStoreFromDB without a *sql.DB writer.
func (s *SQLiteStore) WriterDB() *sql.DB { return s.writer }

// busyTimeoutMS and cacheSizeKB set the busy_timeout and cache_size pragmas
// of every connection: negative cache_size is in KB, so a 32 MB page cache
// (default ~2 MB) keeps more of the working set hot for read-heavy timeline /
// channel listings.
const (
	busyTimeoutMS = 5000
	cacheSizeKB   = -32768
)

// initDB configures pragmas and runs migrations on an open database connection.
func initDB(sqlDB *sql.DB) error {
	// busy_timeout goes first so every later statement, the WAL switch
	// included, waits out a lock another connection still holds instead of
	// failing with SQLITE_BUSY.
	if _, err := sqlDB.Exec(fmt.Sprintf("PRAGMA busy_timeout=%d", busyTimeoutMS)); err != nil {
		return fmt.Errorf("setting busy timeout: %w", err)
	}

	if _, err := sqlDB.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return fmt.Errorf("enabling WAL mode: %w", err)
	}

	if _, err := sqlDB.Exec("PRAGMA foreign_keys=ON"); err != nil {
		return fmt.Errorf("enabling foreign keys: %w", err)
	}

	// synchronous=NORMAL is the SQLite-recommended setting under WAL: durability
	// still survives process crashes; only OS-level power loss between the WAL
	// flush and disk fsync risks data loss. Cuts write latency materially.
	if _, err := sqlDB.Exec("PRAGMA synchronous=NORMAL"); err != nil {
		return fmt.Errorf("setting synchronous mode: %w", err)
	}

	if _, err := sqlDB.Exec(fmt.Sprintf("PRAGMA cache_size=%d", cacheSizeKB)); err != nil {
		return fmt.Errorf("setting cache size: %w", err)
	}

	if err := RunMigrations(context.Background(), sqlDB); err != nil {
		return fmt.Errorf("running migrations: %w", err)
	}

	return nil
}

// NewSQLiteStoreFromDB creates a SQLiteStore from an existing *sql.DB connection.
func NewSQLiteStoreFromDB(sqlDB *sql.DB) *SQLiteStore {
	return &SQLiteStore{db: sqlDB, writer: sqlDB, reader: sqlDB, nowFunc: func() time.Time { return time.Now().UTC() }}
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// withTx runs fn in a write transaction on the writer connection, committing
// on success and rolling back on error. fn must use the provided tx for all
// statements so they share atomicity with the commit.
func (s *SQLiteStore) withTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning tx: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Column lists for SELECT queries.
const (
	messageColumns = `id, chat_id, channel_id, msg_id, author_id, author_name, content, is_bot, is_processed, is_triggered, is_running, priority, mode, created_at, kind, chain_position, tool_use_id, tool_name, is_error, trigger_msg_id, not_before, edit_hold_until, session_id, transcript_uuid, add_uuid, tags, container_id, quick_reply, quick_reply_at`
	channelColumns = `id, channel_id, guild_id, name, dir_path, parent_id, platform, active, session_id, permissions, worktree, base_branch, locked, model_override, effort_override, task_id, description, ticket_url, learn_override, explain_override, kind, created_at, updated_at, ` + channelTagsColumn + `, position`
	// channelTagsColumn reads a channel's tags as a JSON array; the queries
	// using channelColumns select FROM channels without an alias.
	channelTagsColumn = `(SELECT json_group_array(t.name) FROM channel_tags ct JOIN tags t ON t.id = ct.tag_id WHERE ct.channel_id = channels.id)`
	taskColumns       = `id, channel_id, guild_id, schedule, type, prompt, enabled, next_run_at, created_at, updated_at, template_name, auto_delete_sec, thread_id, worktree, origin_branch, update_before_run, running, workflow_name, workflow_inputs, bash_script, plugin_id, plugin_action`
)

// helpers

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanChannelFrom(scanner rowScanner) (*Channel, error) {
	ch := &Channel{}
	var active, worktree, locked int
	var permJSON, tagsJSON string
	if err := scanner.Scan(&ch.ID, &ch.ChannelID, &ch.GuildID, &ch.Name, &ch.DirPath,
		&ch.ParentID, &ch.Platform, &active, &ch.SessionID, &permJSON, &worktree, &ch.BaseBranch, &locked, &ch.ModelOverride, &ch.EffortOverride, &ch.TaskID, &ch.Description, &ch.TicketURL, &ch.LearnOverride, &ch.ExplainOverride, &ch.Kind, &ch.CreatedAt, &ch.UpdatedAt, &tagsJSON, &ch.Position); err != nil {
		return nil, err
	}
	ch.Active = active == 1
	ch.Worktree = worktree == 1
	ch.Locked = locked == 1
	if permJSON != "" {
		_ = json.Unmarshal([]byte(permJSON), &ch.Permissions)
	}
	ch.Tags = parseTags(tagsJSON)
	return ch, nil
}

func scanChannel(row *sql.Row) (*Channel, error) {
	return scanChannelFrom(row)
}

func scanChannels(rows *sql.Rows) ([]*Channel, error) {
	var channels []*Channel
	for rows.Next() {
		ch, err := scanChannelFrom(rows)
		if err != nil {
			return nil, err
		}
		channels = append(channels, ch)
	}
	return channels, rows.Err()
}

func scanMessages(rows *sql.Rows) ([]*Message, error) {
	var msgs []*Message
	for rows.Next() {
		msg, err := scanMessageRow(rows)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
	}
	return msgs, rows.Err()
}

func scanMessageRow(scanner rowScanner) (*Message, error) {
	msg := &Message{}
	var isBot, isProcessed, isTriggered, isRunning, isError int
	var kind, tags string
	var quickReplyAt sql.NullTime
	if err := scanner.Scan(
		&msg.ID, &msg.ChatID, &msg.ChannelID, &msg.MsgID,
		&msg.AuthorID, &msg.AuthorName, &msg.Content,
		&isBot, &isProcessed, &isTriggered, &isRunning, &msg.Priority, &msg.Mode,
		&msg.CreatedAt,
		&kind, &msg.ChainPosition,
		&msg.ToolUseID, &msg.ToolName, &isError,
		&msg.TriggerMsgID, &msg.NotBefore, &msg.EditHoldUntil,
		&msg.SessionID, &msg.TranscriptUUID, &msg.AddUUID, &tags, &msg.ContainerID, &msg.QuickReply, &quickReplyAt,
	); err != nil {
		return nil, err
	}
	msg.IsBot = isBot == 1
	msg.IsProcessed = isProcessed == 1
	msg.IsTriggered = isTriggered == 1
	msg.IsRunning = isRunning == 1
	msg.IsError = isError == 1
	msg.Kind = MessageKind(kind)
	if quickReplyAt.Valid {
		msg.QuickReplyAt = &quickReplyAt.Time
	}
	msg.Forkable = msg.Kind == MessageKindMessage && msg.SessionID != "" && msg.TranscriptUUID != ""
	if tags != "" {
		// Only InsertMessage writes the column, so it always holds a JSON object.
		_ = json.Unmarshal([]byte(tags), &msg.Tags)
	}
	return msg, nil
}

func scanScheduledTasks(rows *sql.Rows) ([]*ScheduledTask, error) {
	var tasks []*ScheduledTask
	for rows.Next() {
		task := &ScheduledTask{}
		var enabled, worktree, updateBeforeRun, running int
		var taskType string
		if err := rows.Scan(
			&task.ID, &task.ChannelID, &task.GuildID, &task.Schedule,
			&taskType, &task.Prompt, &enabled, &task.NextRunAt,
			&task.CreatedAt, &task.UpdatedAt, &task.TemplateName, &task.AutoDeleteSec, &task.ThreadID, &worktree,
			&task.OriginBranch, &updateBeforeRun, &running,
			&task.WorkflowName, &task.WorkflowInputs, &task.BashScript, &task.PluginID, &task.PluginAction,
		); err != nil {
			return nil, err
		}
		task.Type = TaskType(taskType)
		task.Enabled = enabled == 1
		task.Worktree = worktree == 1
		task.UpdateBeforeRun = updateBeforeRun == 1
		task.Running = running == 1
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}
