package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	tk "github.com/radutopala/ticket/pkg/ticket"

	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/memory"
	"github.com/radutopala/loop/internal/testutil"
)

type MockChannelEnsurer struct {
	mock.Mock
}

func (m *MockChannelEnsurer) EnsureChannel(ctx context.Context, dirPath, platform string) (string, error) {
	args := m.Called(ctx, dirPath, platform)
	return args.String(0), args.Error(1)
}

func (m *MockChannelEnsurer) EnsureChannelAllPlatforms(ctx context.Context, dirPath string) ([]EnsureResult, error) {
	args := m.Called(ctx, dirPath)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]EnsureResult), args.Error(1)
}

func (m *MockChannelEnsurer) CreateChannel(ctx context.Context, name, authorID, sourceChannelID, platform string) (string, error) {
	args := m.Called(ctx, name, authorID, sourceChannelID, platform)
	return args.String(0), args.Error(1)
}

type MockThreadEnsurer struct {
	mock.Mock
}

func (m *MockThreadEnsurer) CreateThread(ctx context.Context, channelID, name, authorID, message string) (string, error) {
	args := m.Called(ctx, channelID, name, authorID, message)
	return args.String(0), args.Error(1)
}

func (m *MockThreadEnsurer) DeleteThread(ctx context.Context, threadID string) error {
	return m.Called(ctx, threadID).Error(0)
}

// MockChannelLister aliases testutil.MockStore which satisfies the ChannelLister interface.
type MockChannelLister = testutil.MockStore

type MockMessageSender struct {
	mock.Mock
}

func (m *MockMessageSender) PostMessage(ctx context.Context, channelID, content string) error {
	return m.Called(ctx, channelID, content).Error(0)
}

type MockMemoryIndexer struct {
	mock.Mock
}

func (m *MockMemoryIndexer) Search(ctx context.Context, memoryDir, query string, topK int) ([]memory.SearchResult, error) {
	args := m.Called(ctx, memoryDir, query, topK)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]memory.SearchResult), args.Error(1)
}

func (m *MockMemoryIndexer) Index(ctx context.Context, memoryDir string) (int, error) {
	args := m.Called(ctx, memoryDir)
	return args.Int(0), args.Error(1)
}

type MockActiveChatLister struct {
	mock.Mock
}

func (m *MockActiveChatLister) ActiveChatRuns() map[string]int64 {
	args := m.Called()
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(map[string]int64)
}

type MockIncomingMessageHandler struct {
	mock.Mock
}

func (m *MockIncomingMessageHandler) HandleIncomingMessage(ctx context.Context, channelID, authorID, content, mode string) {
	m.Called(ctx, channelID, authorID, content, mode)
}

func (m *MockIncomingMessageHandler) HandleIncomingMessageWithPriority(ctx context.Context, channelID, authorID, content, mode string, priority int) {
	m.Called(ctx, channelID, authorID, content, mode, priority)
}

func (m *MockIncomingMessageHandler) HandleIncomingMessageAdded(ctx context.Context, channelID, authorID, content, mode string) {
	m.Called(ctx, channelID, authorID, content, mode)
}

func (m *MockIncomingMessageHandler) HandleIncomingMessageDelayed(ctx context.Context, channelID, authorID, msgID, content, mode string, notBefore int64) {
	m.Called(ctx, channelID, authorID, msgID, content, mode, notBefore)
}

func (m *MockIncomingMessageHandler) HandleThreadCreated(ctx context.Context, threadID, authorID, message string) {
	m.Called(ctx, threadID, authorID, message)
}

type MockInteractionHandler struct {
	mock.Mock
	called chan struct{}
}

func newMockInteractionHandler() *MockInteractionHandler {
	return &MockInteractionHandler{called: make(chan struct{}, 1)}
}

func (m *MockInteractionHandler) HandleInteraction(ctx context.Context, inter *bot.Interaction) {
	m.Called(ctx, inter)
	select {
	case m.called <- struct{}{}:
	default:
	}
}

type MockTicketStore struct {
	mock.Mock
}

func (m *MockTicketStore) List() ([]*tk.Ticket, error) {
	args := m.Called()
	return args.Get(0).([]*tk.Ticket), args.Error(1)
}

func (m *MockTicketStore) ResolveID(partial string) (string, error) {
	args := m.Called(partial)
	return args.String(0), args.Error(1)
}

func (m *MockTicketStore) Read(id string) (*tk.Ticket, error) {
	args := m.Called(id)
	if t := args.Get(0); t != nil {
		return t.(*tk.Ticket), args.Error(1)
	}
	return nil, args.Error(1)
}

func (m *MockTicketStore) EnsureDir() error {
	return m.Called().Error(0)
}

func (m *MockTicketStore) Write(ticket *tk.Ticket) error {
	return m.Called(ticket).Error(0)
}

func (m *MockTicketStore) Delete(id string) error {
	return m.Called(id).Error(0)
}

func (m *MockTicketStore) AtomicClaim(id string) (*tk.Ticket, error) {
	args := m.Called(id)
	if t := args.Get(0); t != nil {
		return t.(*tk.Ticket), args.Error(1)
	}
	return nil, args.Error(1)
}

type MockRunCanceller struct {
	mock.Mock
}

func (m *MockRunCanceller) CancelActiveRun(channelID string) bool {
	args := m.Called(channelID)
	return args.Bool(0)
}

func (m *MockRunCanceller) StopHiddenThread(h *db.Channel) {
	m.Called(h.ChannelID)
}

type ServerSuite struct {
	suite.Suite
	scheduler *testutil.MockScheduler
	channels  *MockChannelEnsurer
	threads   *MockThreadEnsurer
	store     *MockChannelLister
	messages  *MockMessageSender
	sys       *testutil.MockSystem
	forker    *testutil.MockSessionForker
	srv       *Server
	mux       *http.ServeMux
	migrated  *db.SQLiteStore // copied by sqliteStore
}

func TestServerSuite(t *testing.T) {
	suite.Run(t, new(ServerSuite))
}

// SetupSuite migrates one SQLite database for sqliteStore to copy: running
// every migration again for each test that needs a real store is slow.
func (s *ServerSuite) SetupSuite() {
	store, err := db.NewSQLiteStore(filepath.Join(s.T().TempDir(), "loop.db"))
	require.NoError(s.T(), err)
	s.migrated = store
}

func (s *ServerSuite) TearDownSuite() {
	require.NoError(s.T(), s.migrated.Close())
}

// sqliteStore returns a real, migrated SQLite store, closed when the test ends.
func (s *ServerSuite) sqliteStore() *db.SQLiteStore {
	path := filepath.Join(s.T().TempDir(), "loop.db")
	_, err := s.migrated.WriterDB().Exec("VACUUM INTO ?", path)
	require.NoError(s.T(), err)
	store, err := db.NewSQLiteStore(path)
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = store.Close() })
	return store
}

func (s *ServerSuite) SetupTest() {
	s.scheduler = new(testutil.MockScheduler)
	s.channels = new(MockChannelEnsurer)
	s.threads = new(MockThreadEnsurer)
	s.store = new(MockChannelLister)
	s.messages = new(MockMessageSender)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s.srv = untrustedProjectLoads(NewServer(s.scheduler, s.channels, s.threads, s.store, s.messages, logger))
	// Hermetic global config: allDirPaths seeds its merge from loadConfig;
	// without this the suite would read the developer's real ~/.loop/config.json.
	s.srv.configs.load = func() (*config.Config, error) { return &config.Config{}, nil }

	s.sys = new(testutil.MockSystem)
	s.sys.On("ReadDir", mock.Anything).Return(nil, nil)
	s.sys.On("ReadFile", mock.Anything).Return(nil, nil)
	s.sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	s.sys.On("Stat", mock.Anything).Return(nil, os.ErrNotExist)
	s.sys.On("Lstat", mock.Anything).Return(nil, os.ErrNotExist)
	s.sys.On("Remove", mock.Anything).Return(nil)
	s.sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	s.sys.On("UserHomeDir").Return("/home/testuser", nil)
	s.srv.worktreeCreator.Sys = s.sys
	s.forker = new(testutil.MockSessionForker)
	s.srv.forker = s.forker

	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /api/channels", s.srv.handleSearchChannels)
	s.mux.HandleFunc("POST /api/channels", s.srv.handleEnsureChannel)
	s.mux.HandleFunc("POST /api/channels/create", s.srv.handleCreateChannel)
	s.mux.HandleFunc("POST /api/channels/ensure-all", s.srv.handleEnsureAllChannels)
	s.mux.HandleFunc("PUT /api/channels/order", s.srv.handleSetChannelOrder)
	s.mux.HandleFunc("POST /api/messages", s.srv.handleSendMessage)
	s.mux.HandleFunc("DELETE /api/messages/{id}", s.srv.handleDeleteQueuedMessage)
	s.mux.HandleFunc("POST /api/threads", s.srv.handleCreateThread)
	s.mux.HandleFunc("POST /api/threads/{id}/fork", s.srv.handleForkThread)
	s.mux.HandleFunc("POST /api/channels/{id}/messages/{msgId}/fork", s.srv.handleForkAtMessage)
	s.mux.HandleFunc("POST /api/channels/{id}/messages/{msgId}/rewind", s.srv.handleRewindAtMessage)
	s.mux.HandleFunc("DELETE /api/threads/{id}", s.srv.handleDeleteThread)
	s.mux.HandleFunc("DELETE /api/channels/{id}", s.srv.handleDeleteChannel)
	s.mux.HandleFunc("PATCH /api/channels/{id}/lock", s.srv.handleSetChannelLocked)
	s.mux.HandleFunc("POST /api/channels/{id}/plan/resolve", s.srv.handlePlanResolve)
	s.mux.HandleFunc("POST /api/channels/{id}/ask/resolve", s.srv.handleAskResolve)
	s.mux.HandleFunc("GET /api/channels/{id}/container-stats", s.srv.handleContainerStats)
	s.mux.HandleFunc("GET /api/asks/pending", s.srv.handleListPendingAsks)
	s.mux.HandleFunc("GET /api/plans/pending", s.srv.handleListPendingPlans)
	s.mux.HandleFunc("POST /api/tasks", s.srv.handleCreateTask)
	s.mux.HandleFunc("GET /api/tasks", s.srv.handleListTasks)
	s.mux.HandleFunc("GET /api/tasks/{id}", s.srv.handleGetTask)
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.srv.handleDeleteTask)
	s.mux.HandleFunc("PATCH /api/tasks/{id}", s.srv.handleUpdateTask)
	s.mux.HandleFunc("GET /api/tasks/{id}/runs", s.srv.handleListTaskRuns)
	s.mux.HandleFunc("POST /api/tasks/{id}/run", s.srv.handleRunTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/move", s.srv.handleMoveTask)
	s.mux.HandleFunc("GET /api/shortcuts", s.srv.handleListShortcuts)
	s.mux.HandleFunc("POST /api/shortcuts", s.srv.handleModifyShortcut)
	s.mux.HandleFunc("GET /api/bash-shortcuts", s.srv.handleListBashShortcuts)
	s.mux.HandleFunc("POST /api/bash-shortcuts", s.srv.handleModifyBashShortcut)
	s.mux.HandleFunc("GET /api/channels/{id}/sessions", s.srv.handleListSessions)
	s.mux.HandleFunc("PUT /api/channels/{id}/session", s.srv.handleSetSession)
	s.mux.HandleFunc("GET /api/channels/{id}/agent-config", s.srv.handleGetAgentConfig)
	s.mux.HandleFunc("PATCH /api/channels/{id}/agent-config", s.srv.handleSetAgentConfig)
	s.mux.HandleFunc("GET /api/channels/{id}/learn", s.srv.handleGetLearn)
	s.mux.HandleFunc("GET /api/channels/{id}/explain", s.srv.handleGetExplain)
	s.mux.HandleFunc("PUT /api/channels/{id}/explain", s.srv.handleSetExplain)
	s.mux.HandleFunc("GET /api/channels/{id}/explanations", s.srv.handleListExplanations)
	s.mux.HandleFunc("POST /api/channels/{id}/explanations", s.srv.handleExplain)
	s.mux.HandleFunc("POST /api/channels/{id}/prompt-edit", s.srv.handlePromptEdit)
	s.mux.HandleFunc("GET /api/channels/{id}/prompt-edit", s.srv.handlePromptEditState)
	s.mux.HandleFunc("GET /api/channels/{id}/walkthroughs", s.srv.handleListWalkthroughs)
	s.mux.HandleFunc("POST /api/channels/{id}/walkthroughs", s.srv.handleCreateWalkthrough)
	s.mux.HandleFunc("GET /api/channels/{id}/walkthroughs/{wid}", s.srv.handleGetWalkthrough)
	s.mux.HandleFunc("DELETE /api/channels/{id}/walkthroughs/{wid}", s.srv.handleDeleteWalkthrough)
	s.mux.HandleFunc("PUT /api/channels/{id}/learn", s.srv.handleSetLearn)
	s.mux.HandleFunc("GET /api/channels/{id}/learn/proposals", s.srv.handleListLearnProposals)
	s.mux.HandleFunc("POST /api/channels/{id}/learn/proposals", s.srv.handleCreateLearnProposals)
	s.mux.HandleFunc("GET /api/channels/{id}/learn/passes", s.srv.handleListLearnPasses)
	s.mux.HandleFunc("POST /api/channels/{id}/learn/passes", s.srv.handleLearnTurn)
	s.mux.HandleFunc("POST /api/learn/proposals/{id}/apply", s.srv.handleApplyLearnProposal)
	s.mux.HandleFunc("POST /api/learn/proposals/{id}/dismiss", s.srv.handleDismissLearnProposal)
	s.mux.HandleFunc("GET /api/learn/proposals/{id}/preview", s.srv.handlePreviewLearnProposal)
	s.mux.HandleFunc("GET /api/channels/{id}/audit", s.srv.handleListAuditFiles)
	s.mux.HandleFunc("DELETE /api/channels/{id}/audit/{date}", s.srv.handleDeleteAuditFile)
	s.mux.HandleFunc("GET /api/channels/{id}/messages", s.srv.handleListMessages)
	s.mux.HandleFunc("GET /api/channels/{id}/composer-history", s.srv.handleComposerHistory)
	s.mux.HandleFunc("GET /api/channels/{id}/queued", s.srv.handleListQueuedMessages)
	s.mux.HandleFunc("POST /api/channels/{id}/queued/reorder", s.srv.handleReorderQueuedMessages)
	s.mux.HandleFunc("POST /api/channels/{id}/queued/{msg_id}/steer", s.srv.handleSteerQueuedMessage)
	s.mux.HandleFunc("PUT /api/channels/{id}/queued/{msg_id}", s.srv.handleUpdateQueuedMessage)
	s.mux.HandleFunc("POST /api/channels/{id}/queued/{msg_id}/hold", s.srv.handleHoldQueuedMessage)
	s.mux.HandleFunc("DELETE /api/channels/{id}/queued/{msg_id}/hold", s.srv.handleReleaseQueuedHold)
	s.mux.HandleFunc("GET /api/channels/{id}/timeline", s.srv.handleTimeline)
	s.mux.HandleFunc("GET /api/messages/search", s.srv.handleSearchMessages)
	s.mux.HandleFunc("GET /api/channels/{id}/messages/search", s.srv.handleSearchChannelMessages)
	s.mux.HandleFunc("POST /api/commands", s.srv.handleCommand)
	s.mux.HandleFunc("POST /api/memory/search", s.srv.handleMemorySearch)
	s.mux.HandleFunc("POST /api/memory/index", s.srv.handleMemoryIndex)
	s.mux.HandleFunc("GET /api/memory/files", s.srv.handleListMemoryFiles)
	s.mux.HandleFunc("GET /api/memory/files/search", s.srv.handleSearchMemoryFiles)
	s.mux.HandleFunc("GET /api/memory/files/grep", s.srv.handleGrepMemoryFiles)
	s.mux.HandleFunc("GET /api/memory/file", s.srv.handleReadMemoryFile)
	s.mux.HandleFunc("PUT /api/memory/file", s.srv.handleWriteMemoryFile)
	s.mux.HandleFunc("GET /api/channels/{id}/roots", s.srv.handleListRoots)
	s.mux.HandleFunc("GET /api/channels/{id}/files", s.srv.handleListFiles)
	s.mux.HandleFunc("GET /api/channels/{id}/files/search", s.srv.handleSearchFiles)
	s.mux.HandleFunc("GET /api/channels/{id}/files/grep", s.srv.handleGrepFiles)
	s.mux.HandleFunc("GET /api/channels/{id}/editor-config", s.srv.handleEditorConfig)
	s.mux.HandleFunc("GET /api/channels/{id}/file", s.srv.handleReadFile)
	s.mux.HandleFunc("GET /api/channels/{id}/file/lines", s.srv.handleReadFileLines)
	s.mux.HandleFunc("GET /api/channels/{id}/file/search", s.srv.handleSearchFileLines)
	s.mux.HandleFunc("GET /api/channels/{id}/file/bytes", s.srv.handleReadFileBytes)
	s.mux.HandleFunc("GET /api/channels/{id}/file/bytesearch", s.srv.handleSearchFileBytes)
	s.mux.HandleFunc("PUT /api/channels/{id}/file", s.srv.handleWriteFile)
	s.mux.HandleFunc("DELETE /api/channels/{id}/file", s.srv.handleDeleteFile)
	s.mux.HandleFunc("POST /api/channels/{id}/file/rename", s.srv.handleRenameFile)
	s.mux.HandleFunc("POST /api/channels/{id}/file/copy", s.srv.handleCopyFile)
	s.mux.HandleFunc("POST /api/channels/{id}/file/upload", s.srv.handleUploadFile)
	s.mux.HandleFunc("GET /api/channels/{id}/files/git-status", s.srv.handleFilesGitStatus)
	s.mux.HandleFunc("GET /api/channels/{id}/raw/{root}/{path...}", s.srv.handleRawFile)
	s.mux.HandleFunc("POST /api/channels/{id}/files/exists", s.srv.handleFilesExists)
	s.mux.HandleFunc("POST /api/channels/{id}/container-files/exists", s.srv.handleContainerFilesExists)
	s.mux.HandleFunc("GET /api/channels/{id}/container-file", s.srv.handleReadContainerFile)
	s.mux.HandleFunc("POST /api/channels/{id}/dir", s.srv.handleCreateDir)
	s.mux.HandleFunc("POST /api/channels/{id}/paste-image", s.srv.handlePasteImage)
	s.mux.HandleFunc("GET /api/readme", s.srv.handleGetReadme)
	s.mux.HandleFunc("GET /api/channels/{id}/branches", s.srv.handleListBranches)
	s.mux.HandleFunc("GET /api/channels/{id}/commits", s.srv.handleListCommits)
	s.mux.HandleFunc("GET /api/channels/{id}/diff", s.srv.handleGitDiff)
	s.mux.HandleFunc("POST /api/channels/{id}/branches/switch", s.srv.handleSwitchBranch)
	s.mux.HandleFunc("POST /api/channels/{id}/branches/create", s.srv.handleCreateBranch)
	s.mux.HandleFunc("DELETE /api/channels/{id}/branches", s.srv.handleDeleteBranch)
	s.mux.HandleFunc("GET /api/tickets", s.srv.handleListTickets)
	s.mux.HandleFunc("GET /api/tickets/{id}", s.srv.handleGetTicket)
	s.mux.HandleFunc("POST /api/tickets", s.srv.handleCreateTicket)
	s.mux.HandleFunc("PATCH /api/tickets/{id}", s.srv.handleUpdateTicket)
	s.mux.HandleFunc("DELETE /api/tickets/{id}", s.srv.handleDeleteTicket)
	s.mux.HandleFunc("POST /api/tickets/{id}/notes", s.srv.handleAddTicketNote)
	s.mux.HandleFunc("POST /api/tickets/{id}/assign", s.srv.handleAssignTicket)
	s.mux.HandleFunc("POST /api/worktrees", s.srv.handleCreateWorktree)
	s.mux.HandleFunc("GET /api/channels/{id}/prs", s.srv.handleChannelOpenPRs)
	s.mux.HandleFunc("POST /api/worktrees/import", s.srv.handleImportWorktree)
	s.mux.HandleFunc("DELETE /api/worktrees", s.srv.handleRemoveWorktree)
	s.mux.HandleFunc("POST /api/worktrees/lock", s.srv.handleSetWorktreeLocked)
	s.mux.HandleFunc("POST /api/channels/{id}/rename", s.srv.handleRenameChannel)
	s.mux.HandleFunc("POST /api/channels/{id}/description", s.srv.handleSetChannelDescription)
	s.mux.HandleFunc("POST /api/channels/{id}/ticket", s.srv.handleSetChannelTicketURL)
	s.mux.HandleFunc("POST /api/channels/{id}/tags", s.srv.handleEditChannelTags)
	s.mux.HandleFunc("GET /api/tags", s.srv.handleListTags)
	s.mux.HandleFunc("POST /api/agents", s.srv.handleRegisterAgent)
	s.mux.HandleFunc("GET /api/agents", s.srv.handleListAgents)
	s.mux.HandleFunc("PATCH /api/agents/{id}", s.srv.handleUpdateAgent)
	s.mux.HandleFunc("DELETE /api/agents/{id}", s.srv.handleDeleteAgent)
	s.mux.HandleFunc("POST /api/agents/{id}/message", s.srv.handleSendAgentMessage)
	s.mux.HandleFunc("GET /api/config/schema", s.srv.handleConfigSchema)
	s.mux.HandleFunc("GET /api/config", s.srv.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.srv.handleSaveConfig)
	s.mux.HandleFunc("GET /api/config/project", s.srv.handleGetProjectConfig)
	s.mux.HandleFunc("PUT /api/config/project", s.srv.handleSaveProjectConfig)
	s.mux.HandleFunc("GET /api/config/history", s.srv.handleGetConfigHistory)
	s.mux.HandleFunc("GET /api/config/project/history", s.srv.handleGetProjectConfigHistory)
	s.mux.HandleFunc("GET /api/config/history/files", s.srv.handleGetConfigHistoryFiles)
	s.mux.HandleFunc("GET /api/config/project/history/files", s.srv.handleGetProjectConfigHistoryFiles)
	s.mux.HandleFunc("GET /api/config/history/{id}", s.srv.handleGetConfigRevision)
	s.mux.HandleFunc("POST /api/config/history/{id}/restore", s.srv.handleRestoreConfigRevision)
	s.mux.HandleFunc("GET /api/backup", s.srv.handleGetBackup)
	s.mux.HandleFunc("POST /api/backup", s.srv.handleStartBackup)
	s.mux.HandleFunc("POST /api/backup/key", s.srv.handleCreateBackupKey)
	s.mux.HandleFunc("PUT /api/playground", s.srv.playground.handlePlaygroundUpdate)
	s.mux.HandleFunc("GET /api/playground", s.srv.playground.handlePlaygroundGet)
	s.mux.HandleFunc("DELETE /api/playground", s.srv.playground.handlePlaygroundDelete)
	s.mux.HandleFunc("GET /api/playground/items", s.srv.playground.handlePlaygroundList)
	s.mux.HandleFunc("PUT /api/playground/file", s.srv.playground.handlePlaygroundFileWrite)
	s.mux.HandleFunc("GET /api/playground/file", s.srv.playground.handlePlaygroundFileRead)
	s.mux.HandleFunc("DELETE /api/playground/file", s.srv.playground.handlePlaygroundFileDelete)
	s.mux.HandleFunc("GET /api/playground/files", s.srv.playground.handlePlaygroundFileList)
	s.mux.HandleFunc("GET /api/playground/state", s.srv.playground.handlePlaygroundStateGet)
	s.mux.HandleFunc("PATCH /api/playground/state", s.srv.playground.handlePlaygroundStatePatch)
	s.mux.HandleFunc("GET /api/playground/serve/{name}", s.srv.playground.handlePlaygroundServe)
	s.mux.HandleFunc("GET /api/playground/serve/{name}/{path...}", s.srv.playground.handlePlaygroundServeFile)
	s.mux.HandleFunc("PUT /api/playground/share", s.srv.playground.handlePlaygroundShare)
	s.mux.HandleFunc("DELETE /api/playground/share", s.srv.playground.handlePlaygroundUnshare)
	s.mux.HandleFunc("GET /api/playground/share", s.srv.playground.handlePlaygroundShareList)
	s.mux.HandleFunc("GET /api/containers", s.srv.handleListContainers)
	s.mux.HandleFunc("POST /api/workflows/runs", s.srv.handleStartWorkflowRun)
	s.mux.HandleFunc("GET /api/workflows/runs", s.srv.handleListWorkflowRuns)
	s.mux.HandleFunc("GET /api/workflows/runs/{id}", s.srv.handleGetWorkflowRun)
	s.mux.HandleFunc("POST /api/workflows/runs/{id}/cancel", s.srv.handleCancelWorkflowRun)
	s.mux.HandleFunc("DELETE /api/workflows/runs/{id}", s.srv.handleDeleteWorkflowRun)
	s.mux.HandleFunc("POST /api/workflows/runs/{id}/retry", s.srv.handleRetryWorkflowRun)
	s.mux.HandleFunc("POST /api/workflows/runs/{id}/resume", s.srv.handleResumeWorkflowRun)
	s.mux.HandleFunc("GET /api/gate/approvals", s.srv.handleListGateApprovals)
	s.mux.HandleFunc("POST /api/gate/approvals/{id}", s.srv.handleResolveGateApproval)
	s.mux.HandleFunc("POST /api/gate/container-approval", s.srv.handleContainerApproval)
	s.mux.HandleFunc("GET /api/workflows", s.srv.handleListWorkflows)
	s.mux.HandleFunc("POST /api/workflows", s.srv.handleModifyWorkflow)
	s.mux.HandleFunc("POST /api/builtins/restore", s.srv.handleRestoreBuiltins)
	s.mux.HandleFunc("POST /api/channels/{id}/quality/scan", s.srv.quality.handleQualityScan)
	s.mux.HandleFunc("DELETE /api/channels/{id}/quality/scan", s.srv.quality.handleQualityScanCancel)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/snapshot", s.srv.quality.handleQualitySnapshot)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/cycles", s.srv.quality.handleQualityCycles)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/metrics", s.srv.quality.handleQualityMetrics)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/diagnostics", s.srv.quality.handleQualityDiagnostics)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/rules", s.srv.quality.handleQualityRules)
	s.mux.HandleFunc("POST /api/channels/{id}/quality/whatif", s.srv.quality.handleQualityWhatif)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/evolution", s.srv.quality.handleQualityEvolution)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/c4", s.srv.quality.handleQualityC4)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/bugfactor", s.srv.quality.handleQualityBugFactor)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/complexity", s.srv.quality.handleQualityComplexity)
	s.mux.HandleFunc("GET /api/channels/{id}/quality/clones", s.srv.quality.handleQualityClones)
	s.mux.HandleFunc("GET /api/health", handleHealth)
	s.mux.HandleFunc("GET /api/ws/terminal", s.srv.handleTerminalWS)
	s.mux.HandleFunc("GET /api/ws", s.srv.handleEventsWS)
}

// testRequest is a helper that sends an HTTP request and returns the recorder.
// RemoteAddr is set to a loopback address so loopback-gated endpoints
// (e.g. /api/builtins/restore via isLoopbackRequest) succeed in tests
// without each test having to override it. Tests that exercise the
// non-loopback rejection path build their own *http.Request and call
// s.mux.ServeHTTP directly.
func (s *ServerSuite) testRequest(method, path, body string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, bytes.NewBufferString(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = "127.0.0.1:0"
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// nilServer creates a server with nil dependencies for testing not-implemented paths.
func nilServer() *Server {
	return untrustedProjectLoads(NewServer(nil, nil, nil, nil, nil, testLogger()))
}

// untrustedProjectLoads makes srv load project configs as written, without
// the owner's real trust store, so tests don't depend on what the machine
// running them has trusted.
func untrustedProjectLoads(srv *Server) *Server {
	loader := config.NewProjectLoader(nil)
	srv.configs.loadProject = loader.LoadProject
	srv.configs.loadWorktree = loader.LoadWorktreeProject
	return srv
}

func (s *ServerSuite) TestNewServer() {
	require.NotNil(s.T(), s.srv)
	require.NotNil(s.T(), s.srv.scheduler)
	require.NotNil(s.T(), s.srv.channels)
	require.NotNil(s.T(), s.srv.store)
	require.NotNil(s.T(), s.srv.messages)
	require.NotNil(s.T(), s.srv.logger)
}

func (s *ServerSuite) TestSetImageManager() {
	srv := nilServer()
	require.Nil(s.T(), srv.imageManager)
	srv.SetImageManager(nil) // just exercises the setter
}

func (s *ServerSuite) TestSetApprovalResolver() {
	srv := nilServer()
	require.Nil(s.T(), srv.approvalResolver)
	r := &fakeGateResolver{}
	srv.SetApprovalResolver(r)
	require.Same(s.T(), r, srv.approvalResolver)
}

func (s *ServerSuite) TestCleanupBrowsersWithProvider() {
	browserMgr := new(mockBrowserProvider)
	browserMgr.On("Cleanup", mock.Anything).Return()
	s.srv.browser.setProviders(browserMgr, s.srv.browser.hostProvider)

	s.srv.CleanupBrowsers(context.Background())
	browserMgr.AssertCalled(s.T(), "Cleanup", mock.Anything)
}

func (s *ServerSuite) TestCleanupBrowsersNilProvider() {
	// Should not panic when no browser provider is set.
	s.srv.CleanupBrowsers(context.Background())
}

func (s *ServerSuite) TestCleanupBrowsersProviderWithoutCleanup() {
	// mockBrowserProvider does implement Cleanup, but a provider that doesn't
	// should gracefully be skipped. Verify no panic with a non-cleaner provider.
	s.srv.CleanupBrowsers(context.Background())
}

func (s *ServerSuite) TestExtractTextBlocksInvalidJSON() {
	result := extractTextBlocks(json.RawMessage(`not json`))
	require.Equal(s.T(), "", result)
}

func (s *ServerSuite) TestExtractTextBlocksMultipleTexts() {
	raw := json.RawMessage(`[{"type":"text","text":"hello"},{"type":"tool_use","text":"skip"},{"type":"text","text":"world"}]`)
	result := extractTextBlocks(raw)
	require.Equal(s.T(), "hello world", result)
}

func (s *ServerSuite) TestHealth() {
	rec := s.testRequest("GET", "/api/health", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.JSONEq(s.T(), `{"status":"ok"}`, rec.Body.String())
}

// --- Invalid JSON body tests (table-driven) ---

func (s *ServerSuite) TestInvalidBodyReturns400() {
	tests := []struct {
		name   string
		method string
		path   string
	}{
		{"CreateTask", "POST", "/api/tasks"},
		{"UpdateTask", "PATCH", "/api/tasks/42"},
		{"EnsureChannel", "POST", "/api/channels"},
		{"CreateChannel", "POST", "/api/channels/create"},
		{"CreateThread", "POST", "/api/threads"},
		{"SendMessage", "POST", "/api/messages"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			rec := s.testRequest(tt.method, tt.path, "not json")
			require.Equal(s.T(), http.StatusBadRequest, rec.Code)
		})
	}
}

func (s *ServerSuite) TestInvalidBodyMemoryEndpoints() {
	indexer := new(MockMemoryIndexer)
	s.srv.SetMemoryIndexer(indexer)

	for _, path := range []string{"/api/memory/search", "/api/memory/index"} {
		s.Run(path, func() {
			rec := s.testRequest("POST", path, "not json")
			require.Equal(s.T(), http.StatusBadRequest, rec.Code)
		})
	}
}

// --- Nil dependency tests (table-driven) ---

func (s *ServerSuite) TestNilDependencyReturns501() {
	srv := nilServer()

	tests := []struct {
		name    string
		method  string
		pattern string
		path    string
		body    string
	}{
		{"EnsureChannel", "POST", "POST /api/channels", "/api/channels", `{"dir_path":"/path"}`},
		{"EnsureAllChannels", "POST", "POST /api/channels/ensure-all", "/api/channels/ensure-all", `{"dir_path":"/path"}`},
		{"CreateChannel", "POST", "POST /api/channels/create", "/api/channels/create", `{"name":"trial"}`},
		{"CreateThread", "POST", "POST /api/threads", "/api/threads", `{"channel_id":"ch-1","name":"my-thread"}`},
		{"DeleteThread", "DELETE", "DELETE /api/threads/{id}", "/api/threads/thread-1", ""},
		{"SearchChannels", "GET", "GET /api/channels", "/api/channels", ""},
		{"SendMessage", "POST", "POST /api/messages", "/api/messages", `{"channel_id":"ch-1","content":"hello"}`},
		{"DeleteQueuedMessage", "DELETE", "DELETE /api/messages/{id}", "/api/messages/msg-1?channel_id=ch-1", ""},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			mux := http.NewServeMux()
			switch tt.name {
			case "EnsureChannel":
				mux.HandleFunc(tt.pattern, srv.handleEnsureChannel)
			case "EnsureAllChannels":
				mux.HandleFunc(tt.pattern, srv.handleEnsureAllChannels)
			case "CreateChannel":
				mux.HandleFunc(tt.pattern, srv.handleCreateChannel)
			case "CreateThread":
				mux.HandleFunc(tt.pattern, srv.handleCreateThread)
			case "DeleteThread":
				mux.HandleFunc(tt.pattern, srv.handleDeleteThread)
			case "SearchChannels":
				mux.HandleFunc(tt.pattern, srv.handleSearchChannels)
			case "SendMessage":
				mux.HandleFunc(tt.pattern, srv.handleSendMessage)
			case "DeleteQueuedMessage":
				mux.HandleFunc(tt.pattern, srv.handleDeleteQueuedMessage)
			}

			var req *http.Request
			if tt.body != "" {
				req = httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(tt.body))
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
		})
	}
}

// --- Start / Stop tests ---

func (s *ServerSuite) TestStartAndStop() {
	err := s.srv.Start("127.0.0.1:0")
	require.NoError(s.T(), err)

	err = s.srv.Stop(context.Background())
	require.NoError(s.T(), err)
}

func (s *ServerSuite) TestStartListenError() {
	// Start on port 0 to get a random port first
	err := s.srv.Start("127.0.0.1:0")
	require.NoError(s.T(), err)
	addr := s.srv.server.Addr
	defer func() { _ = s.srv.Stop(context.Background()) }()

	// Try to start another server — won't get the same port, but
	// we can test with an invalid address
	srv2 := nilServer()
	err = srv2.Start("invalid-addr-no-port")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "listening on")
	_ = addr
}

func (s *ServerSuite) TestStopNilServer() {
	srv := nilServer()
	err := srv.Stop(context.Background())
	require.NoError(s.T(), err)
}

func (s *ServerSuite) TestStopWithInjectedError() {
	srv := nilServer()
	require.NoError(s.T(), srv.Start("127.0.0.1:0"))

	injectedErr := errors.New("injected stop error")
	srv.SetStopError(injectedErr)

	err := srv.Stop(context.Background())
	require.ErrorIs(s.T(), err, injectedErr)
}

func (s *ServerSuite) TestStopWithInjectedErrorNilHTTPServer() {
	srv := nilServer()
	injectedErr := errors.New("injected stop error")
	srv.SetStopError(injectedErr)

	err := srv.Stop(context.Background())
	require.ErrorIs(s.T(), err, injectedErr)
}

func (s *ServerSuite) TestStartServeError() {
	// Exercise the goroutine error path by closing the listener underneath the server.
	err := s.srv.Start("127.0.0.1:0")
	require.NoError(s.T(), err)

	// Close the listener directly — this causes Serve to return a non-ErrServerClosed error.
	require.NoError(s.T(), s.srv.listener.Close())

	// Give the goroutine time to log the error.
	time.Sleep(50 * time.Millisecond)
}

func (s *ServerSuite) TestBuildMux() {
	mux := s.srv.buildMux()
	require.NotNil(s.T(), mux)
}

func (s *ServerSuite) TestSetScreenshotDir() {
	s.srv.browser.setScreenshotDir("/tmp/screenshots")
	require.Equal(s.T(), "/tmp/screenshots", s.srv.browser.screenshotDir)
}

// --- GetReadme tests ---

func (s *ServerSuite) TestGetReadme() {
	rec := s.testRequest("GET", "/api/readme", "")

	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Equal(s.T(), "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Contains(s.T(), rec.Body.String(), `src="data:image/svg+xml;base64,`)
}

// --- containsFold tests ---

func (s *ServerSuite) TestContainsFold() {
	require.True(s.T(), containsFold("General", "gen"))
	require.True(s.T(), containsFold("GENERAL", "general"))
	require.True(s.T(), containsFold("general", "GENERAL"))
	require.False(s.T(), containsFold("general", "random"))
	require.True(s.T(), containsFold("abc", ""))
}

// --- writeHTTPJSON tests ---

func (s *ServerSuite) TestWriteJSONSuccess() {
	w := httptest.NewRecorder()
	writeHTTPJSON(w, http.StatusCreated, map[string]string{"id": "123"}, s.srv.logger)
	require.Equal(s.T(), http.StatusCreated, w.Code)
	require.Equal(s.T(), "application/json", w.Header().Get("Content-Type"))
	require.JSONEq(s.T(), `{"id":"123"}`, w.Body.String())
}

func (s *ServerSuite) TestWriteJSONEncodeError() {
	w := httptest.NewRecorder()
	// Channels are not JSON-encodable, so this triggers the error branch.
	writeHTTPJSON(w, http.StatusOK, make(chan int), s.srv.logger)
	require.Equal(s.T(), http.StatusOK, w.Code)
}

func (s *ServerSuite) TestCorsMiddleware() {
	handler := corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Regular GET request
	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusOK, w.Code)
	require.Equal(s.T(), "*", w.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(s.T(), w.Header().Get("Access-Control-Allow-Methods"), "GET")
	require.Equal(s.T(), "600", w.Header().Get("Access-Control-Max-Age"))
}

func (s *ServerSuite) TestCorsMiddlewareOptions() {
	handler := corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// OPTIONS preflight
	req := httptest.NewRequest("OPTIONS", "/test", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusNoContent, w.Code)
	require.Equal(s.T(), "*", w.Header().Get("Access-Control-Allow-Origin"))
}

// --- Command handler tests ---

func (s *ServerSuite) TestCommandNotConfigured() {
	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1","command":"tasks"}`)
	require.Equal(s.T(), http.StatusServiceUnavailable, rec.Code)
}

func (s *ServerSuite) TestCommandInvalidJSON() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	rec := s.testRequest("POST", "/api/commands", `{invalid}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestCommandMissingChannelID() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	rec := s.testRequest("POST", "/api/commands", `{"command":"tasks"}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestCommandMissingCommand() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1"}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestCommandUnknownCommand() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1","command":"nonexistent"}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestCommandTasksSuccess() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	handler.On("HandleInteraction", mock.Anything, mock.MatchedBy(func(inter *bot.Interaction) bool {
		return inter.ChannelID == "ch-1" &&
			inter.CommandName == "tasks" &&
			inter.AuthorID == "local-user"
	})).Return()

	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1","command":"tasks"}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	select {
	case <-handler.called:
	case <-time.After(time.Second):
		s.T().Fatal("HandleInteraction was not called within 1s")
	}
	handler.AssertExpectations(s.T())
}

func (s *ServerSuite) TestCommandWithAuthorID() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	handler.On("HandleInteraction", mock.Anything, mock.MatchedBy(func(inter *bot.Interaction) bool {
		return inter.AuthorID == "user-42" && inter.CommandName == "status"
	})).Return()

	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1","author_id":"user-42","command":"status"}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	select {
	case <-handler.called:
	case <-time.After(time.Second):
		s.T().Fatal("HandleInteraction was not called within 1s")
	}
	handler.AssertExpectations(s.T())
}

func (s *ServerSuite) TestCommandScheduleWithOptions() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	handler.On("HandleInteraction", mock.Anything, mock.MatchedBy(func(inter *bot.Interaction) bool {
		return inter.CommandName == "schedule" &&
			inter.Options["type"] == "cron" &&
			inter.Options["schedule"] == "0 9 * * *" &&
			inter.Options["prompt"] == "check status"
	})).Return()

	rec := s.testRequest("POST", "/api/commands",
		`{"channel_id":"ch-1","command":"schedule type=cron schedule=\"0 9 * * *\" prompt=\"check status\""}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	select {
	case <-handler.called:
	case <-time.After(time.Second):
		s.T().Fatal("HandleInteraction was not called within 1s")
	}
	handler.AssertExpectations(s.T())
}

func (s *ServerSuite) TestCommandCancelWithTaskID() {
	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	handler.On("HandleInteraction", mock.Anything, mock.MatchedBy(func(inter *bot.Interaction) bool {
		return inter.CommandName == "cancel" && inter.Options["task_id"] == "5"
	})).Return()

	rec := s.testRequest("POST", "/api/commands", `{"channel_id":"ch-1","command":"cancel 5"}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	select {
	case <-handler.called:
	case <-time.After(time.Second):
		s.T().Fatal("HandleInteraction was not called within 1s")
	}
	handler.AssertExpectations(s.T())
}

func (s *ServerSuite) TestSetInteractionHandler() {
	require.Nil(s.T(), s.srv.interactionHandler)

	handler := newMockInteractionHandler()
	s.srv.SetInteractionHandler(handler)

	require.NotNil(s.T(), s.srv.interactionHandler)
	require.Equal(s.T(), handler, s.srv.interactionHandler)
}
