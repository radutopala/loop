package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/randutil"
	"github.com/radutopala/loop/internal/scheduler"
	"github.com/radutopala/loop/internal/types"
	"github.com/radutopala/loop/internal/workflow"
	"github.com/radutopala/loop/internal/worktree"
)

// TaskExecutor implements scheduler.TaskExecutor by running an agent and
// delivering the response to the chat platform.
type TaskExecutor struct {
	runner           Runner
	bot              Bot
	store            db.Store
	logger           *slog.Logger
	containerTimeout atomic.Int64 // nanoseconds
	configLoad       func() (*config.Config, error)
	events           events.Broadcaster
	timeAfterFunc    func(time.Duration, func()) *time.Timer
	worktreeCreator  *worktree.Creator
	workflowEngine   workflow.Engine
	pluginActions    PluginActionRunner
	activeRuns       *sync.Map // shared with Orchestrator for stop button support
	activeTaskRuns   *sync.Map // shared with Orchestrator: the task of each run in activeRuns
	channelLocks     *sync.Map // shared with Orchestrator: per-channel drain locks
	tasks            *taskRegistry
	parker           cardParker
	live             liveEnder
	toolImages       ToolImages // keeps the images tools return; nil keeps none
}

// liveEnder ends a channel's live session. The Orchestrator implements it.
type liveEnder interface {
	EndLiveSession(channelID, reason string) error
}

// cardParker parks a channel on an ask or plan card, as a chat run does, so
// the answer (a desktop resolve, a card click or a reply) resumes the run's
// session. The Orchestrator implements it.
type cardParker interface {
	markAskedChannel(ctx context.Context, channelID, mode string, data events.AskUserQuestionEventData)
	markPlannedChannel(ctx context.Context, channelID string, data events.ExitPlanModeEventData)
}

// NewTaskExecutor creates a new TaskExecutor.
func NewTaskExecutor(runner Runner, bot Bot, store db.Store, logger *slog.Logger, containerTimeout time.Duration, configLoad func() (*config.Config, error)) *TaskExecutor {
	e := &TaskExecutor{
		runner:        runner,
		bot:           bot,
		store:         store,
		logger:        logger,
		configLoad:    configLoad,
		timeAfterFunc: time.AfterFunc,
		tasks:         newTaskRegistry(),
	}
	e.containerTimeout.Store(int64(containerTimeout))
	return e
}

// refreshConfig reloads configuration and returns the current container timeout.
// On reload error (or nil configLoad), the last-known-good value is returned.
func (e *TaskExecutor) refreshConfig() time.Duration {
	if e.configLoad != nil {
		if fresh, err := e.configLoad(); err == nil {
			e.containerTimeout.Store(int64(fresh.ContainerTimeout))
		}
	}
	return time.Duration(e.containerTimeout.Load())
}

// SetEventBroadcaster sets the event broadcaster for real-time updates.
func (e *TaskExecutor) SetEventBroadcaster(eb events.Broadcaster) {
	e.events = eb
}

// SetToolImages configures where the images tools return are kept.
func (e *TaskExecutor) SetToolImages(t ToolImages) {
	e.toolImages = t
}

// SetWorktreeCreator sets the worktree creator for tasks with worktree=true.
func (e *TaskExecutor) SetWorktreeCreator(wc *worktree.Creator) {
	e.worktreeCreator = wc
}

// PluginActionRunner asks the plugin pluginID's container in channelID,
// whose dir is dirPath, to run action for the scheduled task taskID.
type PluginActionRunner func(ctx context.Context, pluginID, action, channelID, dirPath string, taskID int64) error

// SetPluginActions sets how the scheduled tasks of plugin actions run.
func (e *TaskExecutor) SetPluginActions(run PluginActionRunner) {
	e.pluginActions = run
}

// SetWorkflowEngine sets the workflow engine for executing scheduled workflow tasks.
func (e *TaskExecutor) SetWorkflowEngine(we workflow.Engine) {
	e.workflowEngine = we
}

// SetActiveRuns sets the shared activeRuns map so task runs can be stopped
// via the stop button. The map is shared with the Orchestrator.
func (e *TaskExecutor) SetActiveRuns(m *sync.Map) {
	e.activeRuns = m
}

// SetActiveTaskRuns sets the Orchestrator's map of which task each run in
// activeRuns is for, so the channel list can say which task holds a thread.
func (e *TaskExecutor) SetActiveTaskRuns(m *sync.Map) {
	e.activeTaskRuns = m
}

// SetChannelLocks sets the Orchestrator's per-channel drain locks. A task run
// holds its thread's lock, so chat messages sent to the thread queue behind
// the run (and the run waits for a chat run already there) instead of two
// agents resuming the same session at once.
func (e *TaskExecutor) SetChannelLocks(m *sync.Map) {
	e.channelLocks = m
}

// SetLiveSessions sets what ends a thread's live session before a task runs
// in it: the task's run carries a system prompt of its own, which a live
// process fixed when it started, so it runs one-shot, and the session must
// not write to the thread's session meanwhile. The next chat message
// resumes it, task turn included.
func (e *TaskExecutor) SetLiveSessions(l liveEnder) {
	e.live = l
}

// endLive ends threadID's live session, if any, once the run holds its lock.
func (e *TaskExecutor) endLive(threadID string) {
	if e.live != nil && threadID != "" {
		_ = e.live.EndLiveSession(threadID, "scheduled run")
	}
}

// SetCardParker sets what parks a task's thread on an ask or plan card.
// Without one the card is still shown, but nothing waits on its answer.
func (e *TaskExecutor) SetCardParker(p cardParker) {
	e.parker = p
}

// threadLocks holds the drain locks one task run has taken, each at most
// once, so they can all be released when the run ends. The run may take a
// lock from the stream callback, when it creates its thread.
type threadLocks struct {
	locks *sync.Map
	mu    sync.Mutex
	held  map[string]*sync.Mutex
}

// hold takes channelID's lock, blocking while a chat run holds it. A nil
// lock map (not wired) or an empty id is a no-op.
func (t *threadLocks) hold(channelID string) {
	if t.locks == nil || channelID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.held[channelID]; ok {
		return
	}
	lock := channelLock(t.locks, channelID)
	lock.Lock()
	t.held[channelID] = lock
}

func (t *threadLocks) releaseAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, lock := range t.held {
		lock.Unlock()
		delete(t.held, id)
	}
}

// ExecuteTask runs an agent for the given scheduled task and sends the result to the chat platform.
func (e *TaskExecutor) ExecuteTask(ctx context.Context, task *db.ScheduledTask) (string, error) {
	containerTimeout := e.refreshConfig()

	channel, err := e.store.GetChannel(ctx, task.ChannelID)
	if err != nil {
		e.logger.Error("getting channel for task", "error", err, "channel_id", task.ChannelID)
	}

	dirPath := ""
	if channel != nil {
		dirPath = channel.DirPath
	}

	// Workflow tasks: start a workflow run instead of an agent prompt.
	if task.WorkflowName != "" {
		return e.executeWorkflowTask(ctx, task, dirPath)
	}

	// Worktree: on first run, create a git worktree; on subsequent runs, reuse
	// the thread's DirPath which already points to the worktree.
	worktreeCreated := false
	// Cleared when a worktree is created but the channel's transcript could
	// not be staged into it — see the Create call below.
	forkParentSession := true
	if task.Worktree && e.worktreeCreator != nil && dirPath != "" {
		// If ThreadID points to a deleted thread (no channel row, or row
		// with empty DirPath), treat this run as a first run and create a
		// fresh worktree — otherwise dirPath would stay at the parent's
		// path and collide with parentDirPath downstream.
		if task.ThreadID != "" {
			threadCh, err := e.store.GetChannel(ctx, task.ThreadID)
			if err != nil || threadCh == nil || threadCh.DirPath == "" {
				e.logger.Warn("thread channel missing for worktree task — creating new worktree",
					"task_id", task.ID, "thread_id", task.ThreadID)
				task.ThreadID = ""
			} else {
				dirPath = threadCh.DirPath
			}
		}
		if task.ThreadID == "" {
			// First run (or thread was deleted) — create worktree using
			// explicit or auto-detected branch.
			branch := task.OriginBranch
			if branch == "" {
				detectedBranch, branchErr := e.getCurrentBranch(ctx, dirPath)
				if branchErr != nil {
					return "", fmt.Errorf("getting current branch for worktree: %w", branchErr)
				}
				branch = detectedBranch
				// Persist the detected branch so subsequent updates know the target.
				if err := e.store.UpdateScheduledTaskOriginBranch(ctx, task.ID, branch); err != nil {
					e.logger.Error("persisting origin branch", "error", err, "task_id", task.ID)
				}
			}
			name := fmt.Sprintf("task-%d-%s", task.ID, randutil.HexID(4))
			sessionForCopy := ""
			if channel != nil {
				sessionForCopy = channel.SessionID
			}
			result, wtErr := e.worktreeCreator.Create(ctx, dirPath, branch, name, sessionForCopy)
			if wtErr != nil {
				return "", fmt.Errorf("creating worktree for task %d: %w", task.ID, wtErr)
			}
			// Only fork the channel's session below if its transcript
			// actually landed in the new worktree's project dir; Claude
			// Code prunes old transcripts out from under a pinned id.
			if sessionForCopy != "" && !result.SessionStaged {
				e.logger.Warn("channel session transcript unavailable; task starts fresh",
					"task_id", task.ID, "session_id", sessionForCopy)
				forkParentSession = false
			}
			dirPath = result.WorktreePath
			worktreeCreated = true
			e.logger.Info("created worktree for task", "task_id", task.ID, "worktree_path", dirPath)
		}
	}

	// Plugin tasks: ask the plugin's container to run the action, in the
	// task's worktree thread when it has one.
	if task.PluginID != "" {
		return e.executePluginTask(ctx, task, dirPath, channel, worktreeCreated)
	}

	// Track the root project dir for worktree config inheritance (gates,
	// model, MCP servers) via worktreeRootFor, which walks to the nearest
	// non-worktree ancestor. Covers:
	// 1. task.Worktree=true on a plain channel → executor creates a worktree;
	//    the channel's own DirPath is the root.
	// 2. task.Worktree=true on a worktree channel (or a thread under one) →
	//    the task creates a NESTED worktree; the chain must anchor at the
	//    root checkout, not the intermediate worktree (whose untracked
	//    .loop/config.json doesn't exist).
	// 3. task on a worktree channel, or on a thread under one → same root
	//    resolution, otherwise the root project's .loop/config.json is
	//    silently ignored for the runs.
	parentDirPath := ""
	if channel != nil {
		parentDirPath = worktreeRootFor(ctx, e.store, channel)
		if parentDirPath == "" && task.Worktree {
			parentDirPath = channel.DirPath
		}
	}

	// Bash tasks: run the script in the channel's agent container instead of
	// an agent prompt. They share the worktree block above (thread-keyed, so a
	// recurring task reuses the worktree through its thread's DirPath) and get
	// the same thread behavior as prompt tasks: a sub-thread on first run
	// (a worktree thread when worktree is checked), reused afterwards.
	if task.BashScript != "" {
		return e.executeBashTask(ctx, task, dirPath, parentDirPath, channel, worktreeCreated)
	}

	// Hold the thread's drain lock for the whole run, taken before its session
	// is read: waiting behind a chat run in the thread must not leave this run
	// resuming the session that chat run has since moved on from.
	locks := &threadLocks{locks: e.channelLocks, held: map[string]*sync.Mutex{}}
	defer locks.releaseAll()
	locks.hold(task.ThreadID)
	e.endLive(task.ThreadID)
	endedLive := task.ThreadID

	// Determine which session to resume:
	// - Recurring task with existing thread → resume the thread's own session
	// - First run (no thread yet) → fork the parent channel's session for initial context
	sessionID := ""
	forkSession := false
	if task.ThreadID != "" {
		if threadCh, err := e.store.GetChannel(ctx, task.ThreadID); err == nil && threadCh != nil {
			sessionID = threadCh.SessionID
		}
	} else if channel != nil && channel.SessionID != "" && forkParentSession {
		sessionID = channel.SessionID
		forkSession = true
	}

	systemPrompt := "IMPORTANT: Your text responses are automatically delivered to this task's thread, so just respond with text directly. Do NOT use send_message to post into this task's thread or its parent channel, and do not call it without a channel_id. You MAY use send_message with the channel_id of a different channel (found via search_channels) to post there. Do NOT use the create_thread or create_channel MCP tools. You MAY use queue_message to enqueue a follow-up prompt for yourself in this task's thread."
	if task.AutoDeleteSec > 0 {
		systemPrompt += "\nIf you have nothing meaningful to report, start your response with [EPHEMERAL]. Otherwise respond normally."
	}

	// Prepend git update instructions to the user prompt when enabled.
	// Note: on the very first run, task.OriginBranch may still be "" even
	// if auto-detection just ran above, because we only update the DB copy.
	// This is intentional — the first run just created the worktree from
	// that exact branch, so a fetch/rebase would be a no-op anyway.
	prompt := task.Prompt
	if task.UpdateBeforeRun && task.OriginBranch != "" {
		prompt = fmt.Sprintf("Before starting work, update your worktree to the latest origin/%s:\n1. git stash (if there are uncommitted changes)\n2. git fetch origin %s\n3. git rebase origin/%s (this keeps your previous commits on top of latest origin)\n4. git stash pop (if you stashed changes in step 1)\nHandle any merge conflicts if they arise.\n\n%s", task.OriginBranch, task.OriginBranch, task.OriginBranch, task.Prompt)
	}
	prompt = taskPromptWithHeader(task.ID, prompt)

	req := &agent.AgentRequest{
		SessionID:   sessionID,
		ForkSession: forkSession,
		Messages: []agent.AgentMessage{
			{Role: "user", Content: prompt},
		},
		SystemPrompt:  systemPrompt,
		ChannelID:     task.ChannelID,
		DirPath:       dirPath,
		ParentDirPath: parentDirPath,
		AgentID:       agent.ChatAgentID,
		AllowMonitor:  true,
	}
	// Per-channel on-demand model/effort overrides apply to scheduled runs too.
	if channel != nil {
		req.Model = channel.ModelOverride
		req.Effort = channel.EffortOverride
	}

	// chatID resolution for storeAgentEvent: parent comes from the already-loaded
	// `channel`; thread chatID is resolved lazily on the first thread event, so
	// the hot agent-event path doesn't issue a GetChannel per call.
	parentChatID := int64(0)
	if channel != nil {
		parentChatID = channel.ID
	}
	var threadChatID int64
	var threadChatIDResolved bool
	resolveTargetChatID := func(targetID string) int64 {
		if targetID == task.ChannelID {
			return parentChatID
		}
		if !threadChatIDResolved {
			threadChatIDResolved = true
			if ch, err := e.store.GetChannel(ctx, targetID); err == nil && ch != nil {
				threadChatID = ch.ID
			}
		}
		return threadChatID
	}

	var threadID string
	var threadName string
	// pendingTaskCreates pairs OnToolUse with OnToolResult for TaskCreate so
	// we can extract the harness-assigned id (only present in the result text)
	// before broadcasting the cumulative task list.
	var pendingTaskCreates sync.Map // map[toolUseID]inputJSON string
	// gateToolUses holds the toolUseIDs of AskUserQuestion / ExitPlanMode
	// calls whose card has been sent; the run is cancelled at the matching
	// tool_result, once the deny is in the session (see the chat run).
	var gateToolUses sync.Map // map[toolUseID]struct{}
	// parked is set once a card is sent: the run ends there and the thread
	// waits on the answer.
	var parked atomic.Bool
	// The session the run is in, as its stream reports it: a run cancelled
	// at a card returns no response to tell.
	var ranSession string
	// Reuse existing thread for recurring tasks (all platforms).
	// Re-fetch from DB in case a concurrent execution persisted it since this task was loaded.
	isLocal := channel != nil && channel.Platform == types.PlatformLocal
	if task.Type != db.TaskTypeOnce {
		if fresh, err := e.store.GetScheduledTask(ctx, task.ID); err == nil && fresh != nil && fresh.ThreadID != "" {
			task.ThreadID = fresh.ThreadID
		}
	}
	// If ThreadID points to a channel that no longer exists (e.g. the user
	// deleted the thread from the UI without clearing the task's thread_id),
	// fall back to first-run behavior so the streaming tracker creates a
	// fresh replacement thread. Without this, output would be sent to a dead
	// channel ID and no new thread would ever be created.
	//
	// A once-task normally creates its own thread, but when it carries an
	// explicit ThreadID (e.g. the session-limit auto-continue, which sets
	// ThreadID to the channel/thread where the limit was hit) it must run IN
	// that channel inline — resuming its session, no child thread — so once
	// tasks are NOT excluded here.
	if task.ThreadID != "" {
		threadCh, chErr := e.store.GetChannel(ctx, task.ThreadID)
		if chErr != nil || threadCh == nil {
			e.logger.Warn("thread channel missing for task — creating new thread",
				"task_id", task.ID, "thread_id", task.ThreadID)
			task.ThreadID = ""
		}
	}
	if task.ThreadID != "" {
		threadID = task.ThreadID
	} else {
		// First run (or its thread was deleted): create the thread before the
		// run, so the run lives in it from the start instead of in the
		// channel. On failure the run falls back to the channel.
		threadID, threadName = e.createTaskThread(ctx, task, task.Prompt, dirPath, channel, worktreeCreated)
	}
	// Normally already held; differs when the thread was just created or a
	// concurrent run persisted one since this task was loaded.
	locks.hold(threadID)
	if threadID != endedLive {
		e.endLive(threadID)
	}
	// hasThread is true when the run has a thread on the local platform:
	// register the agent under the thread so the stop button in the thread
	// view targets the correct container. Discord/Slack are left unchanged —
	// their threads use platform-native delivery and don't have a local stop
	// button.
	hasThread := threadID != "" && isLocal
	if hasThread {
		req.ChannelID = threadID
		// Surface the prompt that kicked off this run as a user message in the
		// thread, before the agent replies (inserted first → lower id → renders
		// ahead of the response). Use the raw task.Prompt, not the
		// UpdateBeforeRun-augmented `prompt`, so the git-rebase preamble stays
		// out of the chat.
		storeUserTaskPrompt(ctx, e.store, e.events, threadID, taskPromptWithHeader(task.ID, task.Prompt))
	}
	// Created before the callbacks: a card's tool_result cancels the run.
	runCtx, runCancel := context.WithTimeout(ctx, containerTimeout)
	defer runCancel()

	// The container the run's agent runs in, stamped on what the run writes.
	var ctr runContainer
	tracker := newStreamTracker(func(text string, ref agent.TurnRef) {
		targetID := threadID
		if targetID == "" {
			targetID = task.ChannelID
		}
		if err := e.bot.SendMessage(ctx, &bot.OutgoingMessage{
			ChannelID: targetID,
			Content:   text,
		}); err != nil {
			e.logger.Error("streaming send failed", "error", err, "channel_id", targetID)
		}
		storeBotTurn(ctx, e.store, e.events, targetID, text, "", ref, ctr.get())
	})
	req.OnTurn = func(text string, ref agent.TurnRef) {
		// Strip [EPHEMERAL] before the tracker records it, so IsDuplicate
		// correctly matches the final (also stripped) response.
		text = strings.TrimSpace(strings.ReplaceAll(text, "[EPHEMERAL]", ""))
		tracker.OnTurn(text, ref)
	}
	req.OnSession = func(sessionID string) { ranSession = sessionID }
	req.OnContainer = ctr.set
	if e.events != nil {
		req.OnToolUse = func(toolUseID, name, input string) {
			targetID := threadID
			if targetID == "" {
				targetID = task.ChannelID
			}
			storeAgentEvent(ctx, e.store, resolveTargetChatID(targetID), targetID, &db.Message{
				ContainerID: ctr.get(),
				Kind:        db.MessageKindToolUse,
				ToolUseID:   toolUseID,
				ToolName:    name,
				Content:     input,
			}, e.logger.Warn)
			e.events.BroadcastToolUse(targetID, events.ToolUseEventData{
				ContainerID: ctr.get(),
				ToolUseID:   toolUseID,
				ToolName:    name,
				Input:       input,
			})
			// Show the card where the run's replies go and park there, like
			// a chat run, so the answer resumes this session on any platform.
			if name == "AskUserQuestion" {
				var data events.AskUserQuestionEventData
				if err := json.Unmarshal([]byte(input), &data); err == nil && len(data.Questions) > 0 {
					data.ToolUseID = toolUseID
					if e.parker != nil {
						e.parker.markAskedChannel(ctx, targetID, "", data)
					}
					if err := e.bot.SendAskCard(ctx, targetID, "", data); err != nil {
						e.logger.Error("sending ask card", "error", err, "channel_id", targetID)
					}
					parked.Store(true)
					gateToolUses.Store(toolUseID, struct{}{})
				}
			}
			if name == "ExitPlanMode" {
				var data events.ExitPlanModeEventData
				if err := json.Unmarshal([]byte(input), &data); err == nil && data.Plan != "" {
					data.ToolUseID = toolUseID
					if e.parker != nil {
						e.parker.markPlannedChannel(ctx, targetID, data)
					}
					if err := e.bot.SendPlanCard(ctx, targetID, "", data); err != nil {
						e.logger.Error("sending plan card", "error", err, "channel_id", targetID)
					}
					parked.Store(true)
					gateToolUses.Store(toolUseID, struct{}{})
				}
			}
			if name == "TaskUpdate" {
				if list, ok := e.tasks.applyUpdate(targetID, input); ok {
					e.events.BroadcastAgentTasks(targetID, events.AgentTasksEventData{Tasks: list})
				}
			}
			if name == "TaskCreate" {
				pendingTaskCreates.Store(toolUseID, input)
			}
		}
		req.OnThinking = func(text string) {
			targetID := threadID
			if targetID == "" {
				targetID = task.ChannelID
			}
			storeAgentEvent(ctx, e.store, resolveTargetChatID(targetID), targetID, &db.Message{
				ContainerID: ctr.get(),
				Kind:        db.MessageKindThinking,
				Content:     text,
			}, e.logger.Warn)
			e.events.BroadcastAgentThinking(targetID, events.AgentThinkingEventData{Text: text, ContainerID: ctr.get()})
		}
		req.OnToolResult = func(toolUseID, output string, isError bool, images []string) {
			targetID := threadID
			if targetID == "" {
				targetID = task.ChannelID
			}
			names := saveToolImages(e.toolImages, targetID, images, e.logger)
			storeAgentEvent(ctx, e.store, resolveTargetChatID(targetID), targetID, &db.Message{
				ContainerID: ctr.get(),
				Kind:        db.MessageKindToolResult,
				ToolUseID:   toolUseID,
				Content:     output,
				IsError:     isError,
				Tags:        imageTags(names),
			}, e.logger.Warn)
			if inputRaw, ok := pendingTaskCreates.LoadAndDelete(toolUseID); ok && !isError {
				if list, ok := e.tasks.applyCreate(targetID, inputRaw.(string), output); ok {
					e.events.BroadcastAgentTasks(targetID, events.AgentTasksEventData{Tasks: list})
				}
			}
			// The gate tool's deny is now in the session: stop the run so
			// the card is the end of the turn.
			if _, ok := gateToolUses.LoadAndDelete(toolUseID); ok {
				runCancel()
			}
			e.events.BroadcastToolResult(targetID, events.ToolResultEventData{
				ContainerID: ctr.get(),
				ToolUseID:   toolUseID,
				Output:      output,
				IsError:     isError,
				Images:      names,
			})
		}
		activityTarget := func() string {
			if threadID == "" {
				return task.ChannelID
			}
			return threadID
		}
		req.OnActivity = func(activity, detail string) {
			targetID := activityTarget()
			if activity == "compacting" {
				storeAgentEvent(ctx, e.store, resolveTargetChatID(targetID), targetID, &db.Message{
					ContainerID: ctr.get(),
					Kind:        db.MessageKindCompacting,
				}, e.logger.Warn)
			}
			e.events.BroadcastAgentActivity(targetID, activityData(activity, detail))
		}
		req.OnBackgroundTasks = func(tasks []agent.BackgroundTask) {
			e.events.BroadcastAgentActivity(activityTarget(), backgroundData(tasks))
		}
		// Only the app's composer offers a suggestion, as for a chat run.
		req.Suggest = isLocal && !db.IsHiddenKind(channel.Kind)
		if req.Suggest {
			req.OnSuggestion = func(text string) {
				e.events.BroadcastPromptSuggestion(activityTarget(), events.PromptSuggestionEventData{Suggestion: text})
			}
		}
	}

	// Generate a unique run ID so the frontend can distinguish concurrent runs
	// on the same channel (e.g. a scheduled task vs. a chat agent).
	runID := randutil.HexID(8)

	// Register cancel func so the stop button can cancel this task run.
	// Key is req.ChannelID (the thread ID for local runs with a thread, the
	// parent channel ID otherwise). Registered before the running
	// broadcast, so a channel list fetched after that event reports
	// agent_running (the desktop app trusts such a fetch to clear Stop).
	if e.activeRuns != nil {
		e.activeRuns.Store(req.ChannelID, runCancel)
		defer e.activeRuns.Delete(req.ChannelID)
	}
	if e.activeTaskRuns != nil {
		e.activeTaskRuns.Store(req.ChannelID, task.ID)
		defer e.activeTaskRuns.Delete(req.ChannelID)
	}

	// Broadcast running status. For local runs with a thread, broadcast to both the
	// thread (for direct subscribers) and the parent (with thread_id set, for
	// subscription bootstrap). The frontend routes the parent event to the
	// thread's store via thread_id so the parent doesn't show running state.
	if e.events != nil {
		status := events.AgentStatusEventData{Status: "running", RunID: runID, ThreadID: threadID, Trigger: "scheduled", TaskID: task.ID}
		if hasThread {
			e.events.BroadcastAgentStatus(threadID, status)
		}
		e.events.BroadcastAgentStatus(task.ChannelID, status)
	}

	resp, err := e.runner.Run(runCtx, req)
	if err != nil && parked.Load() {
		// Stopped at an ask or plan card: the thread waits on the answer,
		// which resumes this session, so keep it like a finished run would.
		return "", e.finishParkedRun(ctx, task, threadID, ranSession, runID)
	}
	// Cancelled through activeRuns (Stop, or steering a queued message past
	// the run), not by the timeout or the daemon shutting down.
	if err != nil && runCtx.Err() == context.Canceled && ctx.Err() == nil {
		return "", e.finishStoppedRun(ctx, task, threadID, ranSession, runID)
	}
	if err != nil {
		if e.events != nil {
			errStatus := events.AgentStatusEventData{Status: "error", RunID: runID, Error: err.Error(), ThreadID: threadID, Trigger: "scheduled", TaskID: task.ID}
			if hasThread {
				// Broadcast to thread directly so the thread view updates immediately.
				e.events.BroadcastAgentStatus(threadID, errStatus)
			}
			e.events.BroadcastAgentStatus(task.ChannelID, errStatus)
		}
		return "", fmt.Errorf("running agent: %w", err)
	}

	if resp.Error != "" {
		if e.events != nil {
			errStatus := events.AgentStatusEventData{Status: "error", RunID: runID, Error: resp.Error, ThreadID: threadID, Trigger: "scheduled", TaskID: task.ID}
			if hasThread {
				e.events.BroadcastAgentStatus(threadID, errStatus)
			}
			e.events.BroadcastAgentStatus(task.ChannelID, errStatus)
		}
		return "", fmt.Errorf("agent error: %s", resp.Error)
	}

	// Update session on the thread (not the parent channel) so subsequent
	// recurring runs resume the thread's own conversation.
	sessionTarget := threadID
	if sessionTarget == "" {
		sessionTarget = task.ChannelID
	}
	if err := e.store.UpdateSessionID(ctx, sessionTarget, resp.SessionID); err != nil {
		e.logger.Error("updating session data after task", "error", err, "channel_id", sessionTarget)
	}

	// Detect and strip [EPHEMERAL] tag (may appear at start or end of response)
	ephemeral := false
	if task.AutoDeleteSec > 0 && strings.Contains(resp.Response, "[EPHEMERAL]") {
		ephemeral = true
		resp.Response = strings.TrimSpace(strings.ReplaceAll(resp.Response, "[EPHEMERAL]", ""))
	}

	// Send final response to thread (if created) or channel
	targetChannelID := task.ChannelID
	if threadID != "" {
		targetChannelID = threadID
	}

	// Skip final send if it duplicates the last streamed turn
	if !tracker.IsDuplicate(resp.Response) {
		if err := e.bot.SendMessage(ctx, &bot.OutgoingMessage{
			ChannelID: targetChannelID,
			Content:   resp.Response,
		}); err != nil {
			e.logger.Error("sending task response", "error", err, "channel_id", task.ChannelID)
		}
		storeBotTurn(ctx, e.store, e.events, targetChannelID, resp.Response, "", agent.TurnRef{}, ctr.get())
	}

	// Broadcast completed status to both thread and parent (with thread_id
	// set) so both views update immediately. targetChannelID is the channel
	// itself only when the task has no thread.
	if e.events != nil {
		done := events.AgentStatusEventData{
			Status:     "completed",
			RunID:      runID,
			DurationMs: resp.DurationMs,
			NumTurns:   resp.NumTurns,
			Model:      resp.Model,
			ThreadID:   threadID,
			Trigger:    "scheduled",
			TaskID:     task.ID,
		}
		if targetChannelID != task.ChannelID {
			e.events.BroadcastAgentStatus(targetChannelID, done)
		}
		e.events.BroadcastAgentStatus(task.ChannelID, done)
	}
	// Match the FE's "clear on status=completed" so the registry doesn't
	// accumulate stale tasks across recurring runs of the same task. Use the
	// agent-facing id (thread for tasks that own one, otherwise the channel)
	// so the entry under which TaskUpdate broadcasts actually clears.
	clearTaskID := threadID
	if clearTaskID == "" {
		clearTaskID = task.ChannelID
	}
	e.tasks.clear(clearTaskID)

	// Schedule auto-deletion of the thread when auto_delete_sec is configured
	if task.AutoDeleteSec > 0 && threadID != "" {
		if ephemeral {
			var newName string
			if isLocal {
				newName = "[ephemeral] " + threadName
			} else {
				newName = strings.Replace(threadName, "⏱ ", "💨 ", 1)
			}
			if err := e.bot.RenameThread(ctx, threadID, newName); err != nil {
				e.logger.Error("renaming ephemeral thread", "error", err, "thread_id", threadID, "task_id", task.ID)
			}
		}
		delay := time.Duration(task.AutoDeleteSec) * time.Second
		e.timeAfterFunc(delay, func() {
			if err := e.bot.DeleteThread(context.Background(), threadID); err != nil {
				e.logger.Error("auto-deleting task thread", "error", err, "thread_id", threadID, "task_id", task.ID)
			}
			if e.events != nil {
				e.events.BroadcastChannelDeleted(threadID)
			}
		})
	}

	return resp.Response, nil
}

// finishParkedRun wraps up a task run stopped at an ask or plan card: it
// saves the run's session where the answer will resume it and reports the
// run completed. The thread is left as is; an auto-delete would remove the
// card before anyone answered it.
func (e *TaskExecutor) finishParkedRun(ctx context.Context, task *db.ScheduledTask, threadID, sessionID, runID string) error {
	targetID := cmp.Or(threadID, task.ChannelID)
	e.logger.Info("task run stopped at a card", "task_id", task.ID, "channel_id", targetID)
	if sessionID != "" {
		if err := e.store.UpdateSessionID(ctx, targetID, sessionID); err != nil {
			e.logger.Error("updating session data after task", "error", err, "channel_id", targetID)
		}
	}
	// A run only parks from its tool callbacks, which are set with events.
	done := events.AgentStatusEventData{Status: "completed", RunID: runID, ThreadID: threadID, Trigger: "scheduled", TaskID: task.ID, Parked: true}
	if targetID != task.ChannelID {
		e.events.BroadcastAgentStatus(targetID, done)
	}
	e.events.BroadcastAgentStatus(task.ChannelID, done)
	e.tasks.clear(targetID)
	return nil
}

// finishStoppedRun ends a task run the user stopped. It keeps the run's
// session, so what is sent next carries on from what the run did, and
// tells the views the run stopped rather than failed.
func (e *TaskExecutor) finishStoppedRun(ctx context.Context, task *db.ScheduledTask, threadID, sessionID, runID string) error {
	targetID := cmp.Or(threadID, task.ChannelID)
	e.logger.Info("task run stopped by the user", "task_id", task.ID, "channel_id", targetID)
	if sessionID != "" {
		if err := e.store.UpdateSessionID(ctx, targetID, sessionID); err != nil {
			e.logger.Error("updating session data after task", "error", err, "channel_id", targetID)
		}
	}
	if e.events != nil {
		stopped := events.AgentStatusEventData{Status: "error", RunID: runID, Error: "Run stopped.", ThreadID: threadID, Trigger: "scheduled", TaskID: task.ID, Stopped: true}
		if targetID != task.ChannelID {
			e.events.BroadcastAgentStatus(targetID, stopped)
		}
		e.events.BroadcastAgentStatus(task.ChannelID, stopped)
	}
	return scheduler.ErrRunStopped
}

// getCurrentBranch returns the current branch name in the given directory.
func (e *TaskExecutor) getCurrentBranch(ctx context.Context, dirPath string) (string, error) {
	out, err := e.worktreeCreator.Run(ctx, dirPath, "git", "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse in %s: %s", dirPath, strings.TrimSpace(string(out)))
	}
	branch := strings.TrimSpace(string(out))
	if branch == "" || branch == "HEAD" {
		// Detached HEAD — fall back to the commit hash.
		out, err = e.worktreeCreator.Run(ctx, dirPath, "git", "rev-parse", "HEAD")
		if err != nil {
			return "", fmt.Errorf("git rev-parse HEAD in %s: %s", dirPath, strings.TrimSpace(string(out)))
		}
		branch = strings.TrimSpace(string(out))
	}
	return branch, nil
}

// createTaskThread creates the task's sub-thread before its first run, named
// after label (the prompt or bash script): channel upsert (with the worktree
// flag and dirPath so a worktree thread renders as one), task linking for
// recurring tasks, permission invites, and sidebar broadcast. The thread
// starts without a session; the run forks the channel's and stores the
// result on the thread. Returns "" on failure — the caller falls back to the
// channel.
func (e *TaskExecutor) createTaskThread(ctx context.Context, task *db.ScheduledTask, label, dirPath string, channel *db.Channel, worktreeCreated bool) (string, string) {
	isLocal := channel != nil && channel.Platform == types.PlatformLocal
	taskPrefix := ""
	if !isLocal {
		taskPrefix = "⏱ "
	}
	// Manual tasks have no schedule; label them "manual" so the thread name
	// reads "task #N (`manual`)" instead of empty backticks.
	scheduleLabel := task.Schedule
	if task.Type == db.TaskTypeManual {
		scheduleLabel = "manual"
	}
	prefix := fmt.Sprintf("%stask #%d (`%s`) ", taskPrefix, task.ID, scheduleLabel)
	threadName := types.TruncateString(prefix+label, 100)

	threadID, err := e.bot.CreateSimpleThread(ctx, task.ChannelID, threadName, "")
	if err != nil {
		e.logger.Error("creating task thread", "error", err, "task_id", task.ID, "channel_id", task.ChannelID)
		return "", ""
	}

	if channel != nil {
		threadChannel := &db.Channel{
			ChannelID:   threadID,
			GuildID:     channel.GuildID,
			Name:        threadName,
			DirPath:     dirPath,
			ParentID:    task.ChannelID,
			Platform:    channel.Platform,
			Permissions: channel.Permissions,
			Active:      true,
			Worktree:    worktreeCreated,
			TaskID:      task.ID,
		}
		if task.Type != db.TaskTypeOnce {
			_ = e.store.LinkTaskThread(ctx, threadChannel, task.ID, threadID)
		} else {
			_ = e.store.UpsertChannel(ctx, threadChannel)
		}
		e.invitePermissionUsers(ctx, threadID, channel.Permissions)
	} else if task.Type != db.TaskTypeOnce {
		_ = e.store.UpdateScheduledTaskThreadID(ctx, task.ID, threadID)
	}
	if task.Type != db.TaskTypeOnce {
		task.ThreadID = threadID
	}
	if e.events != nil {
		e.events.BroadcastChannelCreated(task.ChannelID, threadID)
	}
	return threadID, threadName
}

// executeWorkflowTask starts a workflow run for a scheduled task that has
// workflow_name set. Returns the run ID as the response string.
func (e *TaskExecutor) executeWorkflowTask(ctx context.Context, task *db.ScheduledTask, dirPath string) (string, error) {
	if e.workflowEngine == nil {
		return "", fmt.Errorf("workflow engine not configured")
	}

	var inputs map[string]string
	if task.WorkflowInputs != "" && task.WorkflowInputs != "{}" {
		if err := json.Unmarshal([]byte(task.WorkflowInputs), &inputs); err != nil {
			return "", fmt.Errorf("parsing workflow inputs: %w", err)
		}
	}

	runID, err := e.workflowEngine.StartRun(ctx, workflow.StartRunOptions{
		WorkflowName: task.WorkflowName,
		ChannelID:    task.ChannelID,
		DirPath:      dirPath,
		Inputs:       inputs,
	})
	if err != nil {
		return "", fmt.Errorf("starting workflow %q: %w", task.WorkflowName, err)
	}

	return fmt.Sprintf("workflow run started: %s", runID), nil
}

// executePluginTask asks the plugin's container to run task's action. A
// worktree task runs it in its worktree thread, made on the first run and
// on later ones first updated to its origin branch when the task asks for
// that; auto_delete_sec then deletes the thread that long after the action
// started.
func (e *TaskExecutor) executePluginTask(ctx context.Context, task *db.ScheduledTask, dirPath string, channel *db.Channel, worktreeCreated bool) (string, error) {
	if e.pluginActions == nil {
		return "", fmt.Errorf("plugins are disabled")
	}
	channelID, threadID := task.ChannelID, ""
	if task.Worktree && dirPath != "" && (worktreeCreated || task.ThreadID != "") {
		threadID = task.ThreadID
		if threadID == "" {
			label := fmt.Sprintf("%s plugin's %s action", task.PluginID, task.PluginAction)
			if threadID, _ = e.createTaskThread(ctx, task, label, dirPath, channel, worktreeCreated); threadID == "" {
				return "", fmt.Errorf("creating the worktree thread of task %d", task.ID)
			}
		} else if task.UpdateBeforeRun && task.OriginBranch != "" {
			if err := e.updateWorktree(ctx, dirPath, task.OriginBranch); err != nil {
				return "", err
			}
		}
		channelID = threadID
	}
	if err := e.pluginActions(ctx, task.PluginID, task.PluginAction, channelID, dirPath, task.ID); err != nil {
		return "", fmt.Errorf("running the %s plugin's %s action: %w", task.PluginID, task.PluginAction, err)
	}
	if task.AutoDeleteSec > 0 && threadID != "" {
		e.timeAfterFunc(time.Duration(task.AutoDeleteSec)*time.Second, func() {
			if err := e.bot.DeleteThread(context.Background(), threadID); err != nil {
				e.logger.Error("auto-deleting task thread", "error", err, "thread_id", threadID, "task_id", task.ID)
			}
			if e.events != nil {
				e.events.BroadcastChannelDeleted(threadID)
			}
		})
	}
	return fmt.Sprintf("%s plugin's %s action started", task.PluginID, task.PluginAction), nil
}

// updateWorktree rebases the worktree at dirPath onto the latest
// origin/branch, keeping its uncommitted changes; a rebase that stops on a
// conflict is undone.
func (e *TaskExecutor) updateWorktree(ctx context.Context, dirPath, branch string) error {
	if out, err := e.worktreeCreator.Run(ctx, dirPath, "git", "fetch", "origin", branch); err != nil {
		return fmt.Errorf("fetching origin/%s: %s", branch, strings.TrimSpace(string(out)))
	}
	if out, err := e.worktreeCreator.Run(ctx, dirPath, "git", "rebase", "--autostash", "origin/"+branch); err != nil {
		_, _ = e.worktreeCreator.Run(ctx, dirPath, "git", "rebase", "--abort")
		return fmt.Errorf("rebasing onto origin/%s: %s", branch, strings.TrimSpace(string(out)))
	}
	return nil
}

// invitePermissionUsers invites all RBAC owner and member users to a thread.
func (e *TaskExecutor) invitePermissionUsers(ctx context.Context, threadID string, perms types.Permissions) {
	invitePermissionUsersTo(ctx, e.bot, e.logger, threadID, perms)
}

// invitePermissionUsersTo invites all RBAC owner and member users to threadID.
// Shared by the scheduled-task executor and the workflow reporter so both seed
// a freshly created thread with the same membership.
func invitePermissionUsersTo(ctx context.Context, b Bot, logger *slog.Logger, threadID string, perms types.Permissions) {
	for _, userID := range perms.Owners.Users {
		if err := b.InviteUserToChannel(ctx, threadID, userID); err != nil {
			logger.Error("inviting owner to thread", "error", err, "thread_id", threadID, "user_id", userID)
		}
	}
	for _, userID := range perms.Members.Users {
		if err := b.InviteUserToChannel(ctx, threadID, userID); err != nil {
			logger.Error("inviting member to thread", "error", err, "thread_id", threadID, "user_id", userID)
		}
	}
}
