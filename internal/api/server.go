package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"filippo.io/age"

	"github.com/radutopala/loop/internal/agentregistry"
	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/dbview"
	"github.com/radutopala/loop/internal/filewatch"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/scheduler"
	"github.com/radutopala/loop/internal/transcript"
	"github.com/radutopala/loop/internal/uibridge"
	"github.com/radutopala/loop/internal/worktree"
)

// ContainerManager provides container registry operations for the API server:
// listing, lifecycle management (find-or-create, remove).
type ContainerManager interface {
	List() []*container.ContainerInfo
	ListByChannel(channelID string) []*container.ContainerInfo
	Get(containerID string) *container.ContainerInfo
	RunningChannelIDs(ctx context.Context) map[string]struct{}
	RemoveContainer(ctx context.Context, containerID string) error
	ScheduleRemove(containerID string, delay time.Duration)
	// Reclaim cancels a container's pending removal.
	Reclaim(containerID string) bool
	FindOrCreateShell(ctx context.Context, channelID, dirPath, parentDirPath string) (string, error)
}

// ActiveChatLister returns the channels with active chat agent runs, each
// mapped to the scheduled task the run is for (0 when it isn't a task's).
type ActiveChatLister interface {
	ActiveChatRuns() map[string]int64
}

// IncomingMessageHandler processes a user message from the API, routing it
// through the orchestrator so Claude can respond.
type IncomingMessageHandler interface {
	HandleIncomingMessage(ctx context.Context, channelID, authorID, content, mode string)
	HandleIncomingMessageWithPriority(ctx context.Context, channelID, authorID, content, mode string, priority int)
	HandleIncomingMessageAdded(ctx context.Context, channelID, authorID, content, mode string)
	HandleIncomingMessageDelayed(ctx context.Context, channelID, authorID, msgID, content, mode string, notBefore int64)
	HandleThreadCreated(ctx context.Context, threadID, authorID, message string)
}

// RunCanceller cancels agent runs. StopHiddenThread cancels a deleted
// hidden (learn or explain) thread's run and then deletes its forked
// session.
type RunCanceller interface {
	CancelActiveRun(channelID string) bool
	StopHiddenThread(h *db.Channel)
}

// SessionSwitcher switches a channel's Claude session, or rewinds it to a
// transcript entry, deferring the change to the end of a run in progress;
// deferred reports whether it did.
type SessionSwitcher interface {
	SwitchSession(ctx context.Context, channelID, sessionID string) (deferred bool, err error)
	RewindSession(ctx context.Context, channelID, sessionID, resumeAt string) (deferred bool, err error)
}

// SessionForker copies session sessionID's transcript from srcDir's project
// to dstDir's under a new id, cut after transcript entry cut when that's set,
// and returns the new id (see transcript.Forker).
type SessionForker interface {
	Fork(srcDir, sessionID, dstDir, cut string) (string, error)
}

// PlanResolver clears and resumes a channel parked on an ExitPlanMode card.
// ClearPlannedChannel removes the pause flag set by the orchestrator when the
// agent emitted ExitPlanMode; ResumeChannel kicks the drain so any queued
// rows can now be claimed.
type PlanResolver interface {
	ClearPlannedChannel(channelID string)
	ResumeChannel(ctx context.Context, channelID string)
}

// AskResolver clears and resumes a channel parked on an AskUserQuestion card.
// ClearAskedChannel removes the pause flag set by the orchestrator when the
// agent emitted AskUserQuestion; ResumeChannel kicks the drain so any queued
// rows can now be claimed. AskedChannelMode returns the composer mode of the
// run that raised the pending ask so the answer continuation resumes in the
// same mode — e.g. an ask raised mid-plan must resume in plan mode, or the
// agent implements without plan approval.
type AskResolver interface {
	ClearAskedChannel(channelID string)
	ResumeChannel(ctx context.Context, channelID string)
	AskedChannelMode(channelID string) string
}

// QueuedEditor backs editing a queued message. Editing holds the queue at
// that row; ResumeChannel lets it move again once the edit is saved or
// abandoned. EditAddedMessage saves an edit of a message added to the
// running turn, which the store can't change in place, and reports false
// when the turn already took it in. AskHeldQuickReply asks the running turn
// for a quick reply to the saved text of a message held behind it, and
// SyncHeldQuickReplies stops the replies to held messages deleted since.
type QueuedEditor interface {
	ResumeChannel(ctx context.Context, channelID string)
	EditAddedMessage(ctx context.Context, channelID, msgID, content string) (bool, error)
	AskHeldQuickReply(channelID, msgID, content string)
	SyncHeldQuickReplies(channelID string)
}

// serverSystem abstracts OS operations needed by Server.
type serverSystem interface {
	// Executable is the loop binary a host shell runs to sync its history.
	Executable() (string, error)
	Stat(name string) (os.FileInfo, error)
	Lstat(name string) (os.FileInfo, error)
	ReadFile(name string) ([]byte, error)
	WriteFile(name string, data []byte, perm os.FileMode) error
	// The *In methods reach name, under root, without leaving root
	// through a symlink; see osutil.ReadFileIn.
	ReadFileIn(root, name string) ([]byte, error)
	WriteFileIn(root, name string, data []byte, perm os.FileMode) error
	MkdirAllIn(root, name string, perm os.FileMode) error
	CreateFileIn(root, name string, src io.Reader, perm os.FileMode) error
	RenameIn(root, oldpath, newpath string) error
	CopyIn(srcRoot, src, dstRoot, dst string) error
	RemoveIn(root, name string) error
	ReadDir(name string) ([]fs.DirEntry, error)
	Remove(name string) error
	RemoveAll(path string) error
	MkdirAll(path string, perm os.FileMode) error
	UserHomeDir() (string, error)
	Open(name string) (*os.File, error)
	EvalSymlinks(path string) (string, error)
	WalkDir(root string, fn fs.WalkDirFunc) error
	// Rename is forwarded to fsmigrate's atomicWriteConfig so the
	// /api/builtins/restore handler can write config.json crash-safely.
	Rename(oldpath, newpath string) error
}

// Server exposes a lightweight HTTP API for task CRUD operations.
// serverDeps is the shared infrastructure every domain sees: storage,
// logging, the events hub, the daemon home dir, the filesystem, and the
// workspace/config resolvers. Server embeds it by value and each domain
// service aliases &Server.serverDeps, giving services an explicit, narrow
// dependency contract instead of a back-pointer to the whole server.
type serverDeps struct {
	store      ChannelLister
	eventsHub  *EventsHub
	loopDir    string
	toolImages ToolImageReader // the images tools returned; nil serves none
	logger     *slog.Logger
	sys        serverSystem
	// workspace resolves dir_path/channel_id to workspace directories;
	// configs answers layered-config questions. Value types so a zero
	// Server (test literals) keeps the pre-extraction default behavior.
	workspace workspaceResolver
	configs   configResolver
}

type Server struct {
	// serverDeps is the shared infrastructure bundle (see its doc). Embedded
	// by value so a zero Server keeps zero-value behavior; the domain services
	// hold a pointer to this same instance, so post-construction wiring
	// (SetLoopDir, SetEventsHub, test injections) is visible to them live.
	serverDeps

	scheduler               scheduler.Scheduler
	channels                ChannelEnsurer
	protectedDirs           []string       // dirs a channel's dir_path may not equal or contain (see SetProtectedDirs)
	lineIndexes             lineIndexCache // line indexes of large files the editor reads in windows
	threads                 ThreadEnsurer
	suggestions             *promptSuggestions                    // each channel's latest prompt suggestion, fed by the events hub
	removeMCPConfig         func(dirPath, channelID string) error // removes a deleted channel's MCP config files
	configLocks             configLocks                           // serializes edits of each config.json
	notifyLimit             notifyLimit                           // caps each plugin's notifications and cards
	ui                      *uibridge.Bridge                      // the app windows the UI routes drive
	uiStateWaitOverride     time.Duration                         // tests shorten GET /api/ui/state's wait
	treeMaxOverride         int                                   // tests shorten GET /channel/tree's cap
	history                 configHistory                         // records each config.json's revisions; see lockConfig
	backup                  BackupRunner                          // writes database backups; nil disables /api/backup
	monitors                MonitorManager                        // runs channels' watch scripts; nil disables /api/channels/{id}/monitors
	live                    LiveSessions                          // runs channels' live sessions; nil disables /api/channels/{id}/live
	newBackupKey            func() (*age.HybridIdentity, error)   // generates the backups' (post-quantum) key pair
	messages                MessageSender
	memoryIndexer           MemoryIndexer
	dictation               DictationService                  // runs voice dictation; nil disables /api/dictation/*
	pdf                     PDFRenderer                       // prints HTML to PDF; nil disables /api/pdf
	databases               dbview.Engine                     // opens the Database panel's database files
	dbTimeoutOverride       time.Duration                     // tests shorten dbview.QueryTimeout
	newFileWatcher          func() (filewatch.Watcher, error) // starts each /files/watch connection's watcher
	editorCmds              editorCommands                    // runs the editor's formatters and content search
	fileWatchDebounce       time.Duration                     // how long file changes gather before /files/watch reports them
	termManager             TerminalManager
	hostTermManager         TerminalManager
	cmdBuilder              InteractiveCmdBuilder
	termDelays              terminalDelays // how long terminal panes wait before acting on their output
	containerRegistry       ContainerManager
	containerFiles          ContainerFiles
	containerKeepAlive      time.Duration // how long a deleted channel's containers stay before removal
	shellMu                 sync.Mutex    // orders releaseShell and claimShell
	languageServers         LanguageServers
	lspSessions             map[string]int // shell container id → editor language servers running in it, under shellMu
	reviewStarting          sync.Map       // channel id → struct{} while handleReviewStart runs
	termClaims              terminalClaims // when the app last held each terminal session
	dockerShells            dockerShells   // the Docker Shell panes' sessions, which close when idle
	termStarts              terminalStarts // terminal sessions still being created
	activeChatLister        ActiveChatLister
	branchPoller            *BranchPoller
	msgHandler              IncomingMessageHandler
	runCanceller            RunCanceller
	explainer               Explainer
	promptEditor            PromptEditor
	learnTurner             LearnTurner
	planResolver            PlanResolver
	sessionSwitcher         SessionSwitcher
	forker                  SessionForker // copies a session to a new id for forks, side chats and new threads
	queuedEditor            QueuedEditor
	askResolver             AskResolver
	containerStats          ContainerStatsFetcher
	interactionHandler      InteractionHandler
	agentRegistry           *agentregistry.Registry
	imageManager            ImageManager
	plugins                 PluginManager
	pluginRunner            PluginRunner
	badges                  PluginBadgeStore
	switches                PluginSwitchStore
	notifications           NotificationStore
	deliverAsync            func(func()) // runs a plugin event's delivery or a notification's recording; go in production, inline in tests
	server                  *http.Server
	listener                net.Listener
	stopErr                 error // if set, Stop returns this error (for testing)
	workflowEngine          WorkflowEngine
	worktreeCreator         *worktree.Creator
	readFile                func(string) ([]byte, error) // injectable for testing
	ticketStoreOpener       func(dir string) TicketStore // injectable for testing
	approvalResolver        bot.ApprovalResolver         // gate approval dispatcher
	containerApprovalRouter ContainerApprovalRouter      // per-container bearer-token → Manager lookup
	liveNoter               LiveNoter                    // tells live sessions about gate denials
	pendingApprovals        PendingApprovalLister        // snapshot of in-flight approvals for FE rehydration
	pendingAsks             PendingAsksLister            // snapshot of parked AskUserQuestion cards for FE rehydration
	pendingPlans            PendingPlansLister           // snapshot of parked ExitPlanMode cards for FE rehydration
	auditDirResolver        AuditDirResolver             // per-channel host path to the gate audit jsonl dir
	prLookup                prLookup                     // gh PR lookups + per-(dir,branch) response cache
	review                  *reviewService               // PR-review domain: sessions, gh client, worktree, in-flight runs

	quality *qualityService // quality-scan domain: scanner, graph/snapshot/history readers, in-flight scan registry

	playground *playgroundService // playground + public-share domain: playground CRUD/serving, share store, tunnel

	browser *browserService // browser domain: docker/host providers, CDP manager lifecycle, capture state

	auth              *apiauth.Authenticator // owner/agent token checks; nil until WithAuth, and Start then refuses every token
	rotateOwnerToken  func() (string, error) // writes a new owner token and returns it
	caps              *apiauth.Signer        // signs /c/{cap}/ content links
	workflowBashLocal bool                   // workflow bash nodes run on the host (workflow_bash_local)
	projectTrust      ProjectTrust           // owner-approved project configs; nil skips trust bookkeeping
	prWatch           PRWatcher              // PR/MR watcher; nil leaves the PR status endpoints unconfigured
}

// AuditDirResolver maps a channel ID to the host directory that backs the
// in-container /var/log/loop-gate bind — where the agentgate FileAuditor
// writes its rotating jsonl files. Returns "" when the gate is disabled
// (no audit dir yet). Typically satisfied by *container.DockerRunner.
type AuditDirResolver interface {
	AuditDir(channelID string) string
}

// SetProtectedDirs configures directories that a channel's dir_path may not
// equal or be an ancestor of (e.g. the daemon's own state dir), so creating a
// channel can't hand an agent a mount over them.
func (s *Server) SetProtectedDirs(dirs []string) {
	s.protectedDirs = dirs
}

// SetEventsHub configures the events hub for the /api/ws endpoint.
func (s *Server) SetEventsHub(hub *EventsHub) {
	s.eventsHub = hub
	hub.Observe(s.suggestions.observe)
	hub.Observe(s.observeAttention)
}

// EventsHub returns the configured events hub, or nil if not set.
func (s *Server) EventsHub() *EventsHub {
	return s.eventsHub
}

// SetRunCanceller configures the run canceller for interrupt-mode sends.
func (s *Server) SetRunCanceller(rc RunCanceller) {
	s.runCanceller = rc
}

// SetSessionSwitcher configures the session switch behind
// PUT /api/channels/{id}/session.
func (s *Server) SetSessionSwitcher(ss SessionSwitcher) {
	s.sessionSwitcher = ss
}

// SetPlanResolver configures the plan-pause resolver used by
// /api/channels/{id}/plan/resolve.
func (s *Server) SetPlanResolver(pr PlanResolver) {
	s.planResolver = pr
}

// SetQueuedEditor configures what saves an edit of a message added to the
// running turn, asks for a held message's quick reply, and kicks the drain
// after a queued-message edit ends (/api/channels/{id}/queued/{msg_id} and
// its /hold).
func (s *Server) SetQueuedEditor(qe QueuedEditor) {
	s.queuedEditor = qe
}

// SetAskResolver configures the ask-pause resolver used by
// /api/channels/{id}/ask/resolve.
func (s *Server) SetAskResolver(ar AskResolver) {
	s.askResolver = ar
}

// SetContainerStatsFetcher configures the docker stats source for
// /api/channels/{id}/container-stats.
func (s *Server) SetContainerStatsFetcher(f ContainerStatsFetcher) {
	s.containerStats = f
}

// SetMemoryIndexer configures the memory indexer for the /api/memory/* endpoints.
func (s *Server) SetMemoryIndexer(idx MemoryIndexer) {
	s.memoryIndexer = idx
}

// SetLoopDir sets the loop directory used for fallback work dir resolution.
func (s *Server) SetLoopDir(dir string) {
	s.loopDir = dir
	s.workspace.loopDir = dir
}

// CleanupBrowsers stops all Docker browser containers during shutdown.
func (s *Server) CleanupBrowsers(ctx context.Context) {
	s.browser.cleanup(ctx)
}

// InvalidatePRCacheForDir drops every cached PR lookup for a directory. Wired
// to the branch poller so a new commit/branch (the push that precedes a PR)
// makes the next lookup fresh.
func (s *Server) InvalidatePRCacheForDir(dir string) {
	s.prLookup.invalidateDir(dir)
}

// SetContainerRegistry configures the container registry for the /api/containers endpoint.
func (s *Server) SetContainerRegistry(reg ContainerManager) {
	s.containerRegistry = reg
	s.browser.containerRegistry = reg
}

// SetActiveChatLister configures the active chat lister for the channel list endpoint.
func (s *Server) SetActiveChatLister(lister ActiveChatLister) {
	s.activeChatLister = lister
}

// SetBranchPoller wires the branch poller whose per-dir git snapshots back
// the channel list endpoint, so listing channels doesn't spawn git
// subprocesses per channel per request.
func (s *Server) SetBranchPoller(p *BranchPoller) {
	s.branchPoller = p
}

// SetIncomingMessageHandler configures the handler for user messages from the API.
func (s *Server) SetIncomingMessageHandler(h IncomingMessageHandler) {
	s.msgHandler = h
}

// SetInteractionHandler configures the handler for slash command interactions.
func (s *Server) SetInteractionHandler(h InteractionHandler) {
	s.interactionHandler = h
}

// SetImageManager configures the image lifecycle manager for the /api/image/* endpoints.
func (s *Server) SetImageManager(im ImageManager) {
	s.imageManager = im
}

// SetPluginManager configures the plugin installer for the /api/plugins
// endpoints; left unset, plugins are disabled.
func (s *Server) SetPluginManager(pm PluginManager) {
	s.plugins = pm
}

// SetApprovalResolver wires the gate approval resolver used by the local
// /api/gate/approvals/{id} endpoint. Typically backed by
// agentgate.MultiManagerResolver so a single resolver multiplexes clicks
// across all per-container Managers.
func (s *Server) SetApprovalResolver(r bot.ApprovalResolver) {
	s.approvalResolver = r
}

// SetContainerApprovalRouter wires the bearer-token → Manager router used by
// the /api/gate/container-approval endpoint. Typically backed by
// agentgate.MultiManagerResolver.
func (s *Server) SetContainerApprovalRouter(r ContainerApprovalRouter) {
	s.containerApprovalRouter = r
}

// SetLiveNoter wires what tells a live session's agent why a request of its
// was denied.
func (s *Server) SetLiveNoter(n LiveNoter) {
	s.liveNoter = n
}

// SetPendingApprovalLister wires the snapshot source used by
// GET /api/gate/approvals. Typically backed by agentgate.MultiManagerResolver.
func (s *Server) SetPendingApprovalLister(l PendingApprovalLister) {
	s.pendingApprovals = l
}

// SetPendingAsksLister wires the snapshot source used by
// GET /api/asks/pending. Typically backed by *orchestrator.Orchestrator.
func (s *Server) SetPendingAsksLister(l PendingAsksLister) {
	s.pendingAsks = l
}

// SetPendingPlansLister wires the snapshot source used by
// GET /api/plans/pending. Typically backed by *orchestrator.Orchestrator.
func (s *Server) SetPendingPlansLister(l PendingPlansLister) {
	s.pendingPlans = l
}

// SetAuditDirResolver wires the per-channel gate-audit-dir resolver used by
// /api/channels/{id}/audit endpoints. Typically backed by *container.DockerRunner.
func (s *Server) SetAuditDirResolver(r AuditDirResolver) {
	s.auditDirResolver = r
}

// Option configures an optional domain at construction time. Options run
// after the domain services are created, so they may reach into them —
// each domain defines its With* options next to its service.
type Option func(*Server)

// WithContainerKeepAlive sets how long a deleted channel's or thread's agent
// and shell containers stay, for `docker logs`, before they're removed.
func WithContainerKeepAlive(d time.Duration) Option {
	return func(s *Server) { s.containerKeepAlive = d }
}

// NewServer creates a new API server. The channels, threads, store, and messages
// parameters may be nil if those features are not configured.
func NewServer(sched scheduler.Scheduler, channels ChannelEnsurer, threads ThreadEnsurer, store ChannelLister, messages MessageSender, logger *slog.Logger, opts ...Option) *Server {
	sys := osutil.RealSystem{}
	s := &Server{
		serverDeps: serverDeps{
			store:     store,
			logger:    logger,
			sys:       sys,
			workspace: workspaceResolver{store: store},
		},
		scheduler:         sched,
		channels:          channels,
		threads:           threads,
		messages:          messages,
		removeMCPConfig:   bot.RemoveMCPConfig,
		newFileWatcher:    filewatch.New,
		databases:         dbview.NewFiles(),
		forker:            transcript.NewForker(),
		fileWatchDebounce: filewatch.DefaultDebounce,
		newBackupKey:      age.GenerateHybridIdentity,
		deliverAsync:      func(f func()) { go f() },
		termDelays:        defaultTerminalDelays(),
		suggestions:       newPromptSuggestions(),
		worktreeCreator: &worktree.Creator{
			Sys: sys,
			Run: worktree.ExecCommandRunner,
		},
	}
	s.ui = uibridge.New()
	s.review = newReviewService(&s.serverDeps)
	s.review.messages = messages
	s.playground = newPlaygroundService(&s.serverDeps)
	s.quality = newQualityService(&s.serverDeps)
	s.browser = newBrowserService(&s.serverDeps)
	s.browser.carriesOwnerToken = s.carriesOwnerToken
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// buildMux creates the HTTP mux with all API route registrations.
func (s *Server) buildMux() *http.ServeMux {
	mux := http.NewServeMux()
	s.registerChannelRoutes(mux)
	s.registerTaskRoutes(mux)
	s.registerGitRoutes(mux)
	s.registerReviewRoutes(mux)
	s.registerFileRoutes(mux)
	s.registerDatabaseRoutes(mux)
	s.registerPlaygroundRoutes(mux)
	s.registerAgentRoutes(mux)
	s.registerWorkflowRoutes(mux)
	s.registerQualityRoutes(mux)
	s.registerTicketRoutes(mux)
	s.registerMonitorRoutes(mux)
	s.registerLiveRoutes(mux)
	s.registerSystemRoutes(mux)
	return mux
}

// registerChannelRoutes registers the channel, message, thread, plan/ask, rename, and session routes.
func (s *Server) registerChannelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/channels", s.handleSearchChannels)
	mux.HandleFunc("POST /api/channels", s.handleEnsureChannel)
	mux.HandleFunc("POST /api/channels/create", s.handleCreateChannel)
	mux.HandleFunc("POST /api/channels/ensure-all", s.handleEnsureAllChannels)
	mux.HandleFunc("PUT /api/channels/order", s.handleSetChannelOrder)
	mux.HandleFunc("POST /api/messages", s.handleSendMessage)
	mux.HandleFunc("DELETE /api/messages/{id}", s.handleDeleteQueuedMessage)
	mux.HandleFunc("POST /api/threads", s.handleCreateThread)
	mux.HandleFunc("POST /api/threads/{id}/fork", s.handleForkThread)
	mux.HandleFunc("POST /api/channels/{id}/messages/{msgId}/fork", s.handleForkAtMessage)
	mux.HandleFunc("POST /api/channels/{id}/messages/{msgId}/rewind", s.handleRewindAtMessage)
	mux.HandleFunc("DELETE /api/threads/{id}", s.handleDeleteThread)
	mux.HandleFunc("DELETE /api/channels/{id}", s.handleDeleteChannel)
	mux.HandleFunc("PATCH /api/channels/{id}/lock", s.handleSetChannelLocked)
	mux.HandleFunc("POST /api/channels/{id}/plan/resolve", s.handlePlanResolve)
	mux.HandleFunc("POST /api/channels/{id}/ask/resolve", s.handleAskResolve)
	mux.HandleFunc("GET /api/channels/{id}/container-stats", s.handleContainerStats)
	mux.HandleFunc("GET /api/asks/pending", s.handleListPendingAsks)
	mux.HandleFunc("GET /api/plans/pending", s.handleListPendingPlans)
	mux.HandleFunc("GET /api/channels/{id}/sessions", s.handleListSessions)
	mux.HandleFunc("PUT /api/channels/{id}/session", s.handleSetSession)
	mux.HandleFunc("GET /api/channels/{id}/messages", s.handleListMessages)
	mux.HandleFunc("GET /api/channels/{id}/composer-history", s.handleComposerHistory)
	mux.HandleFunc("GET /api/channels/{id}/prompt-suggestion", s.handlePromptSuggestion)
	mux.HandleFunc("GET /api/channels/{id}/queued", s.handleListQueuedMessages)
	mux.HandleFunc("POST /api/channels/{id}/queued/reorder", s.handleReorderQueuedMessages)
	mux.HandleFunc("POST /api/channels/{id}/queued/{msg_id}/steer", s.handleSteerQueuedMessage)
	mux.HandleFunc("PUT /api/channels/{id}/queued/{msg_id}", s.handleUpdateQueuedMessage)
	mux.HandleFunc("POST /api/channels/{id}/queued/{msg_id}/hold", s.handleHoldQueuedMessage)
	mux.HandleFunc("DELETE /api/channels/{id}/queued/{msg_id}/hold", s.handleReleaseQueuedHold)
	mux.HandleFunc("GET /api/messages/search", s.handleSearchMessages)
	mux.HandleFunc("GET /api/channels/{id}/messages/search", s.handleSearchChannelMessages)
	mux.HandleFunc("POST /api/channels/{id}/rename", s.handleRenameChannel)
	mux.HandleFunc("POST /api/channels/{id}/description", s.handleSetChannelDescription)
	mux.HandleFunc("POST /api/channels/{id}/ticket", s.handleSetChannelTicketURL)
	mux.HandleFunc("POST /api/channels/{id}/tags", s.handleEditChannelTags)
	mux.HandleFunc("GET /api/tags", s.handleListTags)
}

// registerTaskRoutes registers the scheduled task, shortcut, and command routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerTaskRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	mux.HandleFunc("PATCH /api/tasks/{id}", s.handleUpdateTask)
	mux.HandleFunc("GET /api/tasks/{id}/runs", s.handleListTaskRuns)
	mux.HandleFunc("POST /api/tasks/{id}/run", s.handleRunTask)
	mux.HandleFunc("POST /api/tasks/{id}/move", s.handleMoveTask)
	mux.HandleFunc("GET /api/shortcuts", s.handleListShortcuts)
	mux.HandleFunc("POST /api/shortcuts", s.handleModifyShortcut)
	mux.HandleFunc("GET /api/bash-shortcuts", s.handleListBashShortcuts)
	mux.HandleFunc("GET /api/components", s.handleListComponents)
	mux.HandleFunc("POST /api/components", s.handleShowComponent)
	mux.HandleFunc("POST /api/bash-shortcuts", s.handleModifyBashShortcut)
	mux.HandleFunc("POST /api/commands", s.handleCommand)
}

// registerGitRoutes registers the git, diff, and PR routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerGitRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/channels/{id}/diff", s.handleGitDiff)
	mux.HandleFunc("GET /api/channels/{id}/pr", s.handleChannelPR)
	mux.HandleFunc("GET /api/channels/{id}/prs", s.handleChannelOpenPRs)
	mux.HandleFunc("POST /api/channels/{id}/pr/merge", s.handlePRMerge)
	mux.HandleFunc("DELETE /api/channels/{id}/pr/merge", s.handlePRMergeCancel)
	mux.HandleFunc("GET /api/channels/{id}/pr/status", s.handleChannelPRStatus)
	mux.HandleFunc("POST /api/channels/{id}/pr/fix", s.handleChannelPRFix)
	mux.HandleFunc("POST /api/channels/{id}/pr/rerun", s.handleChannelPRRerun)
	mux.HandleFunc("GET /api/channels/{id}/pr/log", s.handleChannelPRLog)
	mux.HandleFunc("GET /api/channels/{id}/pr/history", s.handleChannelPRHistory)
	mux.HandleFunc("PUT /api/channels/{id}/pr/events/{event}", s.handleChannelPREvent)
	mux.HandleFunc("GET /api/channels/{id}/branches", s.handleListBranches)
	mux.HandleFunc("GET /api/channels/{id}/commits", s.handleListCommits)
	mux.HandleFunc("POST /api/channels/{id}/branches/switch", s.handleSwitchBranch)
	mux.HandleFunc("POST /api/channels/{id}/branches/create", s.handleCreateBranch)
	mux.HandleFunc("DELETE /api/channels/{id}/branches", s.handleDeleteBranch)
	mux.HandleFunc("POST /api/worktrees", s.handleCreateWorktree)
	mux.HandleFunc("POST /api/worktrees/import", s.handleImportWorktree)
	mux.HandleFunc("DELETE /api/worktrees", s.handleRemoveWorktree)
	mux.HandleFunc("POST /api/worktrees/lock", s.handleSetWorktreeLocked)
}

// registerReviewRoutes registers the PR-review session routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerReviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/review/sessions", s.review.handleReviewSessions)
	mux.HandleFunc("POST /api/channels/{id}/review/load", s.review.handleReviewLoad)
	mux.HandleFunc("POST /api/channels/{id}/review/sync", s.review.handleReviewSync)
	mux.HandleFunc("GET /api/channels/{id}/review/prs", s.review.handleReviewListPRs)
	mux.HandleFunc("GET /api/channels/{id}/review", s.review.handleReviewGet)
	mux.HandleFunc("DELETE /api/channels/{id}/review", s.review.handleReviewDelete)
	mux.HandleFunc("POST /api/channels/{id}/review/run", s.review.handleReviewRun)
	mux.HandleFunc("POST /api/channels/{id}/review/start", s.handleReviewStart)
	mux.HandleFunc("POST /api/channels/{id}/review/dedup", s.review.handleReviewDedup)
	mux.HandleFunc("POST /api/channels/{id}/review/verify", s.review.handleReviewVerify)
	mux.HandleFunc("POST /api/channels/{id}/review/stop", s.review.handleReviewStop)
	mux.HandleFunc("PUT /api/channels/{id}/review/fork", s.review.handleReviewSetFork)
	mux.HandleFunc("PUT /api/channels/{id}/review/agent", s.review.handleReviewSetAgent)
	mux.HandleFunc("PUT /api/channels/{id}/review/scope", s.review.handleReviewSetScope)
	mux.HandleFunc("GET /api/channels/{id}/review/stats", s.review.handleReviewStats)
	mux.HandleFunc("POST /api/channels/{id}/review/comments/{cid}/push", s.review.handleReviewPushComment)
	mux.HandleFunc("DELETE /api/channels/{id}/review/comments/{cid}", s.review.handleReviewDeleteComment)
	mux.HandleFunc("PATCH /api/channels/{id}/review/comments/{cid}", s.review.handleReviewUpdateComment)
	mux.HandleFunc("POST /api/channels/{id}/review/push-all", s.review.handleReviewPushAll)
	mux.HandleFunc("POST /api/channels/{id}/review/comments", s.review.handleReviewIngestComments)
	mux.HandleFunc("POST /api/channels/{id}/review/comments/{cid}/assess", s.review.handleReviewAssessThread)
	mux.HandleFunc("POST /api/channels/{id}/review/approve", s.review.handleReviewApprove)
}

// registerFileRoutes registers the file tree, paste-image, readme, and memory routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerFileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/memory/search", s.handleMemorySearch)
	mux.HandleFunc("POST /api/memory/index", s.handleMemoryIndex)
	mux.HandleFunc("GET /api/memory/files", s.handleListMemoryFiles)
	mux.HandleFunc("GET /api/memory/files/search", s.handleSearchMemoryFiles)
	mux.HandleFunc("GET /api/memory/files/grep", s.handleGrepMemoryFiles)
	mux.HandleFunc("GET /api/memory/file", s.handleReadMemoryFile)
	mux.HandleFunc("PUT /api/memory/file", s.handleWriteMemoryFile)
	mux.HandleFunc("GET /api/readme", s.handleGetReadme)
	mux.HandleFunc("GET /api/channels/{id}/roots", s.handleListRoots)
	mux.HandleFunc("GET /api/channels/{id}/files", s.handleListFiles)
	mux.HandleFunc("GET /api/channels/{id}/files/search", s.handleSearchFiles)
	mux.HandleFunc("GET /api/channels/{id}/files/grep", s.handleGrepFiles)
	mux.HandleFunc("GET /api/channels/{id}/editor-config", s.handleEditorConfig)
	mux.HandleFunc("GET /api/channels/{id}/files/watch", s.handleFileWatch)
	mux.HandleFunc("GET /api/channels/{id}/lsp", s.handleLSP)
	mux.HandleFunc("GET /api/channels/{id}/lsp/status", s.handleLSPStatus)
	mux.HandleFunc("GET /api/channels/{id}/file", s.handleReadFile)
	mux.HandleFunc("GET /api/channels/{id}/file/lines", s.handleReadFileLines)
	mux.HandleFunc("GET /api/channels/{id}/file/search", s.handleSearchFileLines)
	mux.HandleFunc("GET /api/channels/{id}/file/bytes", s.handleReadFileBytes)
	mux.HandleFunc("GET /api/channels/{id}/file/bytesearch", s.handleSearchFileBytes)
	mux.HandleFunc("PUT /api/channels/{id}/file", s.handleWriteFile)
	mux.HandleFunc("DELETE /api/channels/{id}/file", s.handleDeleteFile)
	mux.HandleFunc("POST /api/channels/{id}/file/rename", s.handleRenameFile)
	mux.HandleFunc("POST /api/channels/{id}/file/copy", s.handleCopyFile)
	mux.HandleFunc("POST /api/channels/{id}/file/upload", s.handleUploadFile)
	mux.HandleFunc("GET /api/channels/{id}/files/git-status", s.handleFilesGitStatus)
	mux.HandleFunc("GET /api/channels/{id}/raw/{root}/{path...}", s.handleRawFile)
	mux.HandleFunc("POST /api/channels/{id}/files/exists", s.handleFilesExists)
	mux.HandleFunc("POST /api/channels/{id}/container-files/exists", s.handleContainerFilesExists)
	mux.HandleFunc("GET /api/channels/{id}/container-file", s.handleReadContainerFile)
	mux.HandleFunc("POST /api/channels/{id}/dir", s.handleCreateDir)
	mux.HandleFunc("POST /api/channels/{id}/paste-image", s.handlePasteImage)
}

// registerPlaygroundRoutes registers the playground and public-share routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerPlaygroundRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/playground", s.playground.handlePlaygroundUpdate)
	mux.HandleFunc("GET /api/playground", s.playground.handlePlaygroundGet)
	mux.HandleFunc("DELETE /api/playground", s.playground.handlePlaygroundDelete)
	mux.HandleFunc("GET /api/playground/items", s.playground.handlePlaygroundList)
	mux.HandleFunc("PUT /api/playground/file", s.playground.handlePlaygroundFileWrite)
	mux.HandleFunc("GET /api/playground/file", s.playground.handlePlaygroundFileRead)
	mux.HandleFunc("DELETE /api/playground/file", s.playground.handlePlaygroundFileDelete)
	mux.HandleFunc("GET /api/playground/files", s.playground.handlePlaygroundFileList)
	mux.HandleFunc("GET /api/playground/state", s.playground.handlePlaygroundStateGet)
	mux.HandleFunc("PATCH /api/playground/state", s.playground.handlePlaygroundStatePatch)
	mux.HandleFunc("GET /api/playground/serve/{name}", s.playground.handlePlaygroundServe)
	mux.HandleFunc("GET /api/playground/serve/{name}/{path...}", s.playground.handlePlaygroundServeFile)
	mux.HandleFunc("GET /api/playground/serve-project/{channel_id}/{name}", s.playground.handlePlaygroundServeProject)
	mux.HandleFunc("GET /api/playground/serve-project/{channel_id}/{name}/{path...}", s.playground.handlePlaygroundServeProjectFile)
	mux.HandleFunc("PUT /api/playground/share", s.playground.handlePlaygroundShare)
	mux.HandleFunc("DELETE /api/playground/share", s.playground.handlePlaygroundUnshare)
	mux.HandleFunc("GET /api/playground/share", s.playground.handlePlaygroundShareList)
}

// registerAgentRoutes registers the agent, agent-config, image, and container routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/channels/{id}/agent-config", s.handleGetAgentConfig)
	mux.HandleFunc("PATCH /api/channels/{id}/agent-config", s.handleSetAgentConfig)
	mux.HandleFunc("GET /api/channels/{id}/learn", s.handleGetLearn)
	mux.HandleFunc("PUT /api/channels/{id}/learn", s.handleSetLearn)
	mux.HandleFunc("GET /api/channels/{id}/explain", s.handleGetExplain)
	mux.HandleFunc("PUT /api/channels/{id}/explain", s.handleSetExplain)
	mux.HandleFunc("GET /api/channels/{id}/explanations", s.handleListExplanations)
	mux.HandleFunc("POST /api/channels/{id}/explanations", s.handleExplain)
	mux.HandleFunc("POST /api/channels/{id}/prompt-edit", s.handlePromptEdit)
	mux.HandleFunc("GET /api/channels/{id}/prompt-edit", s.handlePromptEditState)
	mux.HandleFunc("GET /api/channels/{id}/walkthroughs", s.handleListWalkthroughs)
	mux.HandleFunc("POST /api/channels/{id}/walkthroughs", s.handleCreateWalkthrough)
	mux.HandleFunc("GET /api/channels/{id}/walkthroughs/{wid}", s.handleGetWalkthrough)
	mux.HandleFunc("DELETE /api/channels/{id}/walkthroughs/{wid}", s.handleDeleteWalkthrough)
	mux.HandleFunc("GET /api/channels/{id}/learn/proposals", s.handleListLearnProposals)
	mux.HandleFunc("POST /api/channels/{id}/learn/proposals", s.handleCreateLearnProposals)
	mux.HandleFunc("GET /api/channels/{id}/learn/passes", s.handleListLearnPasses)
	mux.HandleFunc("POST /api/channels/{id}/learn/passes", s.handleLearnTurn)
	mux.HandleFunc("POST /api/learn/proposals/{id}/apply", s.handleApplyLearnProposal)
	mux.HandleFunc("POST /api/learn/proposals/{id}/dismiss", s.handleDismissLearnProposal)
	mux.HandleFunc("GET /api/learn/proposals/{id}/preview", s.handlePreviewLearnProposal)
	mux.HandleFunc("POST /api/agents", s.handleRegisterAgent)
	mux.HandleFunc("GET /api/agents", s.handleListAgents)
	mux.HandleFunc("PATCH /api/agents/{id}", s.handleUpdateAgent)
	mux.HandleFunc("DELETE /api/agents/{id}", s.handleDeleteAgent)
	mux.HandleFunc("POST /api/agents/{id}/message", s.handleSendAgentMessage)
	mux.HandleFunc("GET /api/image/status", s.handleImageStatus)
	mux.HandleFunc("POST /api/image/rebuild", s.handleImageRebuild)
	mux.HandleFunc("GET /api/image/build-log", s.handleImageBuildLog)
	mux.HandleFunc("GET /api/image/reclaimable", s.handleImageReclaimable)
	mux.HandleFunc("POST /api/image/reclaim", s.handleImageReclaim)
	mux.HandleFunc("DELETE /api/image", s.handleImageRemove)
	mux.HandleFunc("GET /api/containers", s.handleListContainers)
}

// registerWorkflowRoutes registers the workflow definition and run routes.
func (s *Server) registerWorkflowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/workflows/runs", s.handleStartWorkflowRun)
	mux.HandleFunc("GET /api/workflows/runs", s.handleListWorkflowRuns)
	mux.HandleFunc("GET /api/workflows/runs/{id}", s.handleGetWorkflowRun)
	mux.HandleFunc("POST /api/workflows/runs/{id}/cancel", s.handleCancelWorkflowRun)
	mux.HandleFunc("DELETE /api/workflows/runs/{id}", s.handleDeleteWorkflowRun)
	mux.HandleFunc("POST /api/workflows/runs/{id}/retry", s.handleRetryWorkflowRun)
	mux.HandleFunc("POST /api/workflows/runs/{id}/resume", s.handleResumeWorkflowRun)
	mux.HandleFunc("GET /api/workflows", s.handleListWorkflows)
	mux.HandleFunc("POST /api/workflows", s.handleModifyWorkflow)
}

// registerQualityRoutes registers the quality engine routes.
//
//nolint:dupl // route registrars are intentionally parallel lists
func (s *Server) registerQualityRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/channels/{id}/quality/scan", s.quality.handleQualityScan)
	mux.HandleFunc("DELETE /api/channels/{id}/quality/scan", s.quality.handleQualityScanCancel)
	mux.HandleFunc("GET /api/channels/{id}/quality/snapshot", s.quality.handleQualitySnapshot)
	mux.HandleFunc("GET /api/channels/{id}/quality/cycles", s.quality.handleQualityCycles)
	mux.HandleFunc("GET /api/channels/{id}/quality/metrics", s.quality.handleQualityMetrics)
	mux.HandleFunc("GET /api/channels/{id}/quality/diagnostics", s.quality.handleQualityDiagnostics)
	mux.HandleFunc("GET /api/channels/{id}/quality/rules", s.quality.handleQualityRules)
	mux.HandleFunc("POST /api/channels/{id}/quality/whatif", s.quality.handleQualityWhatif)
	mux.HandleFunc("GET /api/channels/{id}/quality/evolution", s.quality.handleQualityEvolution)
	mux.HandleFunc("GET /api/channels/{id}/quality/c4", s.quality.handleQualityC4)
	mux.HandleFunc("GET /api/channels/{id}/quality/bugfactor", s.quality.handleQualityBugFactor)
	mux.HandleFunc("GET /api/channels/{id}/quality/complexity", s.quality.handleQualityComplexity)
	mux.HandleFunc("GET /api/channels/{id}/quality/clones", s.quality.handleQualityClones)
}

// registerTicketRoutes registers the tk ticket routes.
func (s *Server) registerTicketRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tickets", s.handleListTickets)
	mux.HandleFunc("GET /api/tickets/{id}", s.handleGetTicket)
	mux.HandleFunc("POST /api/tickets", s.handleCreateTicket)
	mux.HandleFunc("PATCH /api/tickets/{id}", s.handleUpdateTicket)
	mux.HandleFunc("DELETE /api/tickets/{id}", s.handleDeleteTicket)
	mux.HandleFunc("POST /api/tickets/{id}/notes", s.handleAddTicketNote)
	mux.HandleFunc("POST /api/tickets/{id}/assign", s.handleAssignTicket)
}

// registerSystemRoutes registers the config, gate, audit, timeline, builtins, browser, terminal, and events routes.
func (s *Server) registerSystemRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/channels/{id}/audit", s.handleListAuditFiles)
	mux.HandleFunc("DELETE /api/channels/{id}/audit/{date}", s.handleDeleteAuditFile)
	mux.HandleFunc("GET /api/channels/{id}/timeline", s.handleTimeline)
	mux.HandleFunc("GET /api/channels/{id}/tool-images/{name}", s.handleToolImage)
	mux.HandleFunc("POST /api/browser/action", s.browser.handleBrowserAction)
	mux.HandleFunc("POST /api/browser/mode", s.browser.handleBrowserMode)
	mux.HandleFunc("POST /api/browser/profile/reset", s.browser.handleBrowserProfileReset)
	mux.HandleFunc("GET /api/browser/cookies/sources", s.browser.handleBrowserCookieSources)
	mux.HandleFunc("POST /api/browser/cookies/import", s.browser.handleBrowserCookieImport)
	mux.HandleFunc("POST /api/shell-history/sync", s.handleShellHistorySync)
	mux.HandleFunc("GET /api/dictation/status", s.handleDictationStatus)
	mux.HandleFunc("POST /api/dictation/model", s.handleDictationModel)
	mux.HandleFunc("GET /api/dictation/stream", s.handleDictationStream)
	mux.HandleFunc("POST /api/pdf", s.handleExportPDF)
	mux.HandleFunc("GET /api/config/schema", s.handleConfigSchema)
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("PUT /api/config", s.handleSaveConfig)
	mux.HandleFunc("GET /api/config/project", s.handleGetProjectConfig)
	mux.HandleFunc("PUT /api/config/project", s.handleSaveProjectConfig)
	mux.HandleFunc("GET /api/config/project/trust", s.handleGetProjectTrust)
	mux.HandleFunc("POST /api/config/project/trust", s.handleTrustProjectConfig)
	mux.HandleFunc("GET /api/config/history", s.handleGetConfigHistory)
	mux.HandleFunc("GET /api/config/project/history", s.handleGetProjectConfigHistory)
	mux.HandleFunc("GET /api/config/history/files", s.handleGetConfigHistoryFiles)
	mux.HandleFunc("GET /api/config/project/history/files", s.handleGetProjectConfigHistoryFiles)
	mux.HandleFunc("GET /api/config/history/{id}", s.handleGetConfigRevision)
	mux.HandleFunc("POST /api/config/history/{id}/restore", s.handleRestoreConfigRevision)
	mux.HandleFunc("GET /api/backup", s.handleGetBackup)
	mux.HandleFunc("POST /api/backup", s.handleStartBackup)
	mux.HandleFunc("POST /api/backup/key", s.handleCreateBackupKey)
	mux.HandleFunc("GET /api/attention", s.handleListAttention)
	mux.HandleFunc("GET /api/gate/approvals", s.handleListGateApprovals)
	mux.HandleFunc("POST /api/gate/approvals/{id}", s.handleResolveGateApproval)
	mux.HandleFunc("POST /api/gate/container-approval", s.handleContainerApproval)
	mux.HandleFunc("POST /api/builtins/restore", s.handleRestoreBuiltins)
	mux.HandleFunc("GET /api/plugins", s.handleListPlugins)
	mux.HandleFunc("POST /api/plugins/inspect", s.handleInspectPlugin)
	mux.HandleFunc("POST /api/plugins", s.handleInstallPlugin)
	mux.HandleFunc("DELETE /api/plugins/{id}", s.handleRemovePlugin)
	mux.HandleFunc("POST /api/plugins/{plugin}/channels/{channel}/stop", s.handleStopPluginContainer)
	mux.HandleFunc("GET /api/plugins/{plugin}/channels/{channel}/audit", s.handlePluginAudit)
	mux.HandleFunc("GET /api/plugins/{plugin}/agent", s.handleGetPluginAgent)
	mux.HandleFunc("POST /api/plugins/{plugin}/actions/{action}", s.handleRunPluginAction)
	mux.HandleFunc("POST /api/plugins/{plugin}/tools/{tool}", s.handleCallPluginTool)
	mux.HandleFunc("POST /api/plugins/{plugin}/notifications", s.handlePluginPageNotify)
	mux.HandleFunc("/api/plugins/{plugin}/x/{path...}", s.handlePluginX)
	mux.HandleFunc("POST /api/plugin/v1/runs", s.handleStartPluginRun)
	mux.HandleFunc("GET /api/plugin/v1/runs/{run_id}", s.handleGetPluginRun)
	mux.HandleFunc("DELETE /api/plugin/v1/runs/{run_id}", s.handleCancelPluginRun)
	mux.HandleFunc("GET /api/plugin/v1/channel", s.handlePluginChannel)
	mux.HandleFunc("GET /api/plugin/v1/channel/files", s.handlePluginFile)
	mux.HandleFunc("GET /api/plugin/v1/channel/tree", s.handlePluginTree)
	mux.HandleFunc("GET /api/plugin/v1/channel/git/recent", s.handlePluginGitRecent)
	mux.HandleFunc("GET /api/plugin/v1/channel/git/head", s.handlePluginGitHead)
	mux.HandleFunc("GET /api/plugin/v1/channel/quality/hotspots", s.handlePluginHotspots)
	mux.HandleFunc("POST /api/plugin/v1/events", s.handlePluginEvent)
	mux.HandleFunc("POST /api/plugin/v1/notify", s.handlePluginNotify)
	mux.HandleFunc("PUT /api/plugin/v1/memory/{name}", s.handlePutPluginMemory)
	mux.HandleFunc("DELETE /api/plugin/v1/memory/{name}", s.handleDeletePluginMemory)
	mux.HandleFunc("POST /api/plugin/v1/ui/commands", s.handlePluginUICommand)
	mux.HandleFunc("POST /api/plugin/v1/ui/open_file", s.handlePluginOpenFile)
	mux.HandleFunc("PUT /api/plugin/v1/badge", s.handlePutPluginBadge)
	mux.HandleFunc("DELETE /api/plugin/v1/badge", s.handleDeletePluginBadge)
	mux.HandleFunc("PUT /api/plugin/v1/composer/switches/{id}", s.handlePutPluginSwitch)
	mux.HandleFunc("DELETE /api/plugin/v1/composer/switches/{id}", s.handleDeletePluginSwitch)
	mux.HandleFunc("POST /api/plugin/v1/channel/live/control", s.handlePluginLiveControl)
	mux.HandleFunc("PUT /api/plugin/v1/channel/live/hold", s.handlePutPluginLiveHold)
	mux.HandleFunc("DELETE /api/plugin/v1/channel/live/hold", s.handleDeletePluginLiveHold)
	mux.HandleFunc("GET /api/channels/{id}/composer-switches", s.handleListComposerSwitches)
	mux.HandleFunc("PUT /api/channels/{id}/composer-switches/{plugin}/{switch}", s.handleTurnComposerSwitch)
	mux.HandleFunc("POST /api/plugin/v1/cards", s.handlePostPluginCard)
	mux.HandleFunc("GET /api/notifications", s.handleListNotifications)
	mux.HandleFunc("GET /api/notifications/unread", s.handleUnreadNotifications)
	mux.HandleFunc("POST /api/notifications/read", s.handleReadNotifications)
	mux.HandleFunc("DELETE /api/notifications/{id}", s.handleDeleteNotification)
	mux.HandleFunc("DELETE /api/notifications", s.handleClearNotifications)
	mux.HandleFunc("GET /api/health", handleHealth)
	mux.HandleFunc("POST /api/auth/rotate", s.handleRotateToken)
	mux.HandleFunc("POST /api/content-caps", s.handleCreateContentCap)
	mux.HandleFunc("GET /c/{cap}/{path...}", s.handleContentCap)
	mux.HandleFunc("GET /api/ws/terminal", s.handleTerminalWS)
	mux.HandleFunc("POST /api/terminal/claims", s.handleClaimTerminals)
	mux.HandleFunc("GET /api/ws/browser", s.browser.handleBrowserWS)
	mux.HandleFunc("GET /api/ws", s.handleEventsWS)
	mux.HandleFunc("GET /api/ws/ui", s.handleUIWS)
	mux.HandleFunc("GET /api/ui/state", s.handleGetUIState)
	mux.HandleFunc("POST /api/ui/commands", s.handleRunUICommand)
}

// Start starts the HTTP server on the given address.
func (s *Server) Start(addr string) error {
	mux := s.buildMux()

	if s.auth == nil {
		s.auth = newAuthenticator("", nil)
	}
	s.server = &http.Server{
		Addr:    addr,
		Handler: corsMiddleware(s.auth.Wrap(s.agentGuard(mux))),
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}
	s.listener = ln

	go func() {
		if err := s.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("api server error", "error", err)
		}
	}()

	s.logger.Info("api server started", "addr", addr)
	return nil
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"status":"ok"}`)) //nolint:errcheck
}

// corsMiddleware adds CORS headers to all responses, allowing the
// Electron desktop app (or any local client) to call the API.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetStopError sets a fixed error that Stop will return instead of calling Shutdown.
// This is intended for testing shutdown error handling in callers.
func (s *Server) SetStopError(err error) {
	s.stopErr = err
}

// Stop gracefully shuts down the HTTP server.
func (s *Server) Stop(ctx context.Context) error {
	// Cancel every in-flight review run before draining the HTTP server.
	// Otherwise their agent containers (typically 5–20 min runs) outlive
	// the daemon process and keep consuming the Docker socket + LLM quota
	// with nothing left to consume their output.
	s.review.cancelAllReviewRuns()
	// Tear down the public playground-share tunnel + ephemeral listener so the
	// cloudflared subprocess doesn't outlive the daemon.
	s.playground.stopShareInfra()
	if s.stopErr != nil {
		// Still perform the real shutdown, but return the injected error.
		if s.server != nil {
			_ = s.server.Shutdown(ctx)
		}
		return s.stopErr
	}
	if s.server == nil {
		return nil
	}
	return s.server.Shutdown(ctx)
}

// EmitQualityProgress is the engine's ProgressFunc hook — wired by the daemon
// at startup. Throttles to one event per channel per progressThrottle window
// so the bus doesn't drown in per-file pings. Always emits the terminal
// (done==total) tick so the panel can clear the spinner cleanly.
func (s *Server) EmitQualityProgress(channelID string, done, total int) {
	s.quality.emitProgress(channelID, done, total)
}

// RunBrowserIdleMonitor periodically checks for idle browser sessions and
// stops them. Runs until ctx is canceled; wired by the daemon as a
// long-lived goroutine.
func (s *Server) RunBrowserIdleMonitor(ctx context.Context, timeout time.Duration) {
	s.browser.runIdleMonitor(ctx, timeout, time.Minute)
}
