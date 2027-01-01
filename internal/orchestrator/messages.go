package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/randutil"
	"github.com/radutopala/loop/internal/types"
)

// HandleMessage processes an incoming chat message.
func (o *Orchestrator) HandleMessage(ctx context.Context, msg *bot.IncomingMessage) {
	active, err := o.store.IsChannelActive(ctx, msg.ChannelID)
	if err != nil {
		o.logger.Error("checking channel active", "error", err, "channel_id", msg.ChannelID)
		return
	}
	if !active {
		if !o.resolveThread(ctx, msg.ChannelID) {
			if msg.AuthorID == learnAuthorID || msg.AuthorID == explainAuthorID || msg.AuthorID == pluginAuthorID || msg.AuthorID == promptEditAuthorID {
				// A learn pass's, explanation's, plugin run's or edit's trigger
				// whose hidden thread was deleted meanwhile. It must not
				// bring the thread back as a plain channel, where the run
				// would be unrestricted.
				o.pluginRunDone(ctx, msg, errors.New("the plugin's thread was deleted"))
				o.promptEditDone(msg, "", errors.New("the edit's thread was deleted"))
				o.logger.Debug("dropping the trigger", "reason", "hidden thread gone", "channel_id", msg.ChannelID, "author_id", msg.AuthorID)
				return
			}
			if msg.IsDM || msg.IsBotMention || msg.HasPrefix || msg.IsReplyToBot {
				name := o.resolveChannelName(ctx, msg.ChannelID, msg.IsDM)
				dirPath := filepath.Join(o.currentConfig().LoopDir, msg.ChannelID, "work")
				if err := o.store.UpsertChannel(ctx, &db.Channel{
					ChannelID: msg.ChannelID,
					GuildID:   msg.GuildID,
					Name:      name,
					DirPath:   dirPath,
					Platform:  msg.Platform,
					Active:    true,
				}); err != nil {
					o.logger.Error("auto-creating channel", "error", err)
					return
				}
				o.logger.Info("auto-created channel", "channel_id", msg.ChannelID, "platform", msg.Platform, "name", name)
			} else {
				return
			}
		}
	}

	channel, err := o.store.GetChannel(ctx, msg.ChannelID)
	if err != nil || channel == nil {
		o.logger.Error("getting channel", "error", err, "channel_id", msg.ChannelID)
		return
	}

	msgID := msg.MessageID
	if msgID == "" {
		msgID = generateMessageID()
		msg.MessageID = msgID
	}

	triggered := msg.IsBotMention || msg.IsReplyToBot || msg.HasPrefix || msg.IsDM

	// Apply permission gate before persisting IsTriggered so denied messages
	// land as plain history rows and never enter the drain queue.
	allowed := true
	if triggered && !o.bot.IsBotUser(msg.AuthorID) && msg.Platform != types.PlatformLocal {
		cfgPerms := o.configPermissionsFor(channel.DirPath)
		role := resolveRole(cfgPerms, channel.Permissions, msg.AuthorID, msg.AuthorRoles)
		if role == "" {
			o.logger.Info("message denied by permissions", "channel_id", msg.ChannelID, "author_id", msg.AuthorID)
			allowed = false
		}
	}

	// A card button click resolves only the card it was on, and only for a
	// user who may talk to the agent.
	if msg.CardID != "" {
		if !allowed {
			return
		}
		if o.openCardID(msg.ChannelID) != msg.CardID {
			_ = o.bot.SendMessage(ctx, &bot.OutgoingMessage{ChannelID: msg.ChannelID, Content: cardClosedReply})
			return
		}
	}

	// On chat platforms a reply in a parked channel, typed or clicked,
	// resolves its ask or plan card. A reply that only drops the card is
	// kept as history, and anything queued behind the card runs next.
	if triggered && allowed && isChatPlatform(msg.Platform) && !o.bot.IsBotUser(msg.AuthorID) {
		if handled, run := o.resolveParkFromReply(ctx, msg); handled && !run {
			triggered = false
			defer o.ResumeChannel(ctx, msg.ChannelID)
		}
	}

	// An added message is written into the running turn, which answers it.
	// Until the live session takes it in it waits in the queue under its
	// uuid, never claimed by the drain; it is stored before it is written,
	// so the session's echo always finds it.
	addUUID := ""
	if msg.AddToTurn && triggered && allowed && msg.Mode == "" && o.canAddToTurn(msg.ChannelID) {
		addUUID = uuid.NewString()
	}

	row := &db.Message{
		ChatID:      channel.ID,
		ChannelID:   msg.ChannelID,
		MsgID:       msgID,
		AuthorID:    msg.AuthorID,
		AuthorName:  msg.AuthorName,
		Content:     msg.Content,
		IsTriggered: triggered && allowed && addUUID == "",
		AddUUID:     addUUID,
		Priority:    msg.Priority,
		Mode:        msg.Mode,
		Tags:        msg.Tags,
		NotBefore:   msg.NotBefore,
		CreatedAt:   msg.Timestamp,
	}
	if err := o.store.InsertMessage(ctx, row); err != nil {
		o.logger.Error("inserting message", "error", err, "channel_id", msg.ChannelID)
		return
	}
	// Claude Code gives a quick reply only to what a person typed, and to
	// no slash command.
	quickReply := msg.FromPerson && wantsQuickReply(msg.Content)
	added := addUUID != "" && o.addToRunningTurn(ctx, msg.ChannelID, addUUID, bot.WithOriginLabel(msg.Content, msg.Tags), quickReply)

	if o.events != nil {
		o.events.BroadcastMessageCreated(msg.ChannelID, events.MessageEventData{
			ID:         row.ID,
			MsgID:      msgID,
			AuthorID:   msg.AuthorID,
			AuthorName: msg.AuthorName,
			Content:    msg.Content,
			Priority:   msg.Priority,
			Tags:       msg.Tags,
			NotBefore:  msg.NotBefore,
		})
	}

	o.logger.Info("incoming message",
		"channel_id", msg.ChannelID,
		"platform", msg.Platform,
		"author", msg.AuthorName,
		"content", msg.Content,
		"triggered", triggered,
		"added_to_turn", added,
	)

	if !triggered || !allowed || added {
		return
	}

	// Held behind the running turn, it gets its quick reply from that turn.
	if quickReply {
		o.AskHeldQuickReply(msg.ChannelID, msgID, msg.Content)
	}

	// Spawn the drain asynchronously so HandleMessage returns once the row
	// has been persisted. Callers (HTTP interrupt path, bot adapters) rely
	// on insert-then-return ordering — e.g. the interrupt flow inserts X
	// then cancels the active run, and that ordering only works if the
	// insert here is observably complete before HandleMessage returns.
	// The per-channel mutex inside drainChannel serialises concurrent
	// drains, so multiple spawns are safe.
	o.drainAsync(msg.ChannelID, msg)
}

// canAddToTurn reports whether a message may go into channelID's running
// live turn. A parked channel waits on its card, so nothing is added there.
func (o *Orchestrator) canAddToTurn(channelID string) bool {
	return o.live != nil && !o.IsChannelPlanned(channelID) && !o.IsChannelAsked(channelID)
}

// addToRunningTurn writes content, stored under addUUID, into the turn
// channelID's live session runs and reports whether it did. When it can't,
// the row is requeued as an ordinary triggered message.
//
// With quickReply the live session asks Claude Code for a quick reply to it
// (see quickReply).
func (o *Orchestrator) addToRunningTurn(ctx context.Context, channelID, addUUID, content string, quickReply bool) bool {
	err := o.live.AddToLiveTurn(channelID, addUUID, content, quickReply)
	if err == nil {
		return true
	}
	o.logger.Debug("queueing the message instead of adding it to the turn", "channel_id", channelID, "reason", err)
	if _, err := o.store.RequeueAddedMessages(ctx, channelID, addUUID); err != nil {
		o.logger.Error("requeueing a message not added to the turn", "error", err, "channel_id", channelID)
	}
	return false
}

// takeAddedMessage marks the message added to channelID's running turn
// under addUUID as taken in, now that the live session echoed it.
func (o *Orchestrator) takeAddedMessage(channelID, addUUID string) {
	msgID, err := o.store.TakeAddedMessage(context.Background(), channelID, addUUID)
	if err != nil {
		o.logger.Error("marking an added message taken in", "error", err, "channel_id", channelID)
		return
	}
	if msgID != "" && o.events != nil {
		o.events.BroadcastMessageTaken(channelID, events.MessageTakenData{MsgID: msgID})
	}
}

// quickReply stores text as the quick reply to the message added to
// channelID's running turn under addUUID, or held behind it (see
// AskHeldQuickReply), and tells the app.
func (o *Orchestrator) quickReply(channelID, addUUID, text string) {
	if o.heldQuickReply(channelID, addUUID, text) {
		return
	}
	at := o.timeNow().UTC()
	msgID, err := o.store.SetQuickReply(context.Background(), channelID, addUUID, text, at)
	if err != nil {
		o.logger.Error("storing a quick reply", "error", err, "channel_id", channelID)
		return
	}
	if msgID != "" && o.events != nil {
		o.events.BroadcastMessageQuickReply(channelID, events.MessageQuickReplyData{MsgID: msgID, Text: text, At: at})
	}
}

// requeueAddedMessages runs the messages added to channelID's live session
// that it never took in as ordinary turns: the session ended or its process
// was replaced.
func (o *Orchestrator) requeueAddedMessages(channelID string) {
	n, err := o.store.RequeueAddedMessages(context.Background(), channelID, "")
	if err != nil {
		o.logger.Error("requeueing added messages", "error", err, "channel_id", channelID)
		return
	}
	if n > 0 {
		o.logger.Info("requeued added messages the live session never took in", "channel_id", channelID, "count", n)
		if o.events != nil {
			o.events.BroadcastMessagesRequeued(channelID)
		}
		o.ResumeChannel(context.Background(), channelID)
	}
}

// ResumeChannel drains pending triggered messages for a channel without a
// matching live IncomingMessage. Used during daemon startup to resume rows
// that were left unprocessed when the previous run exited.
func (o *Orchestrator) ResumeChannel(_ context.Context, channelID string) {
	o.drainAsync(channelID, nil)
}

// drainAsync hands the drain to drainSpawn. Production wraps it in a tracked
// goroutine; tests run it inline. The detached background context is
// intentional in the goroutine case — the drain can outlive the request that
// triggered it (e.g. a long agent run started from a short HTTP call).
func (o *Orchestrator) drainAsync(channelID string, incoming *bot.IncomingMessage) {
	o.drainSpawn(func() {
		o.drainChannel(context.Background(), channelID, incoming)
	})
}

// drainChannel pulls and processes triggered messages for one channel in
// priority order. Within a channel only one drain runs at a time (per-channel
// mutex). Across channels drains run independently — channel B's drain is not
// blocked by channel A's in-flight agent run.
//
// incoming may be nil when called from a path other than a fresh inbound
// message (e.g. startup resume). When non-nil, its bot-side fields are
// merged into the claimed row in processClaimedMessage if msg_ids match.
func (o *Orchestrator) drainChannel(ctx context.Context, channelID string, incoming *bot.IncomingMessage) {
	lock := channelLock(&o.channelLocks, channelID)
	lock.Lock()
	defer lock.Unlock()

	for {
		// Pause the drain while the channel is parked on an ExitPlanMode or
		// AskUserQuestion card. The agent presented a plan or set of
		// questions; any messages queued behind the trigger (or newly typed
		// after) wait for the user to resolve via
		// POST /api/channels/{id}/plan/resolve or /ask/resolve, which clears
		// the corresponding flag.
		if o.IsChannelPlanned(channelID) || o.IsChannelAsked(channelID) {
			return
		}
		// Once Loop is stopping, a row claimed now would be cut short or never
		// started, and the next start would reset it as run. Left queued, the
		// next start resumes it instead.
		if o.stopping() {
			return
		}

		row, err := o.store.ClaimNextPending(ctx, channelID)
		if err != nil {
			o.logger.Error("claiming next pending message", "error", err, "channel_id", channelID)
			return
		}
		if row == nil {
			return
		}

		o.processClaimedMessage(ctx, row, incoming)

		if err := o.store.ReleaseRunningMessage(ctx, row.ID, true); err != nil {
			o.logger.Error("releasing running message", "error", err, "channel_id", channelID, "id", row.ID)
		}
	}
}

// resolveThread checks if channelID is a thread with an active parent channel.
// If so, it upserts the thread as a channel inheriting from the parent and returns true.
func (o *Orchestrator) resolveThread(ctx context.Context, channelID string) bool {
	parentID, err := o.bot.GetChannelParentID(ctx, channelID)
	if err != nil {
		o.logger.Error("getting channel parent", "error", err, "channel_id", channelID)
		return false
	}
	if parentID == "" {
		return false
	}

	parentActive, err := o.store.IsChannelActive(ctx, parentID)
	if err != nil {
		o.logger.Error("checking parent channel active", "error", err, "parent_id", parentID)
		return false
	}
	if !parentActive {
		return false
	}

	parent, err := o.store.GetChannel(ctx, parentID)
	if err != nil || parent == nil {
		o.logger.Error("getting parent channel", "error", err, "parent_id", parentID)
		return false
	}

	if err := o.store.UpsertChannel(ctx, &db.Channel{
		ChannelID:   channelID,
		GuildID:     parent.GuildID,
		DirPath:     parent.DirPath,
		ParentID:    parentID,
		Platform:    parent.Platform,
		SessionID:   o.copySession(parent.DirPath, parent.SessionID),
		Permissions: parent.Permissions,
		Active:      true,
	}); err != nil {
		o.logger.Error("upserting thread channel", "error", err, "channel_id", channelID)
		return false
	}

	o.logger.Info("resolved thread to parent channel",
		"thread_id", channelID,
		"parent_id", parentID,
	)
	return true
}

// processClaimedMessage runs the agent on a row already claimed
// (is_running=1) by drainChannel. The row is the source of truth for
// AuthorID/Content/Mode/MsgID; incoming carries the bot-side fields
// (Platform, IsBotMention …) when the row matches the inbound message.
// For rows claimed from earlier inserts (e.g. priority-bumped interrupts
// or restart resume), incoming may be a synthesized minimal message.
func (o *Orchestrator) processClaimedMessage(ctx context.Context, row *db.Message, incoming *bot.IncomingMessage) {
	msg := &bot.IncomingMessage{
		ChannelID:  row.ChannelID,
		AuthorID:   row.AuthorID,
		AuthorName: row.AuthorName,
		Content:    row.Content,
		MessageID:  row.MsgID,
		Mode:       row.Mode,
		Priority:   row.Priority,
		Tags:       row.Tags,
		Timestamp:  row.CreatedAt,
	}
	if incoming != nil && incoming.MessageID == row.MsgID {
		msg.GuildID = incoming.GuildID
		msg.Platform = incoming.Platform
		msg.IsBotMention = incoming.IsBotMention
		msg.IsReplyToBot = incoming.IsReplyToBot
		msg.HasPrefix = incoming.HasPrefix
		msg.IsDM = incoming.IsDM
		msg.AuthorRoles = incoming.AuthorRoles
	}

	// Before the run reads the session it resumes, so a switch meanwhile is
	// deferred to after the run saves its own.
	o.sessionRunStarted(msg.ChannelID)
	defer o.sessionRunDone(ctx, msg.ChannelID)
	var (
		runErr error
		reply  string
	)
	defer func() {
		o.pluginRunDone(ctx, msg, runErr)
		o.promptEditDone(msg, reply, runErr)
	}()

	// An explanation's or learn pass's run marks it running here and done
	// or failed below.
	expl := o.explainRunStarted(ctx, msg)
	pass := o.learnPassStarted(ctx, msg)
	req, recent, channel, err := o.prepareAgentRequest(ctx, msg, reviewedTurn(expl, pass))
	if err != nil {
		runErr = err
		o.explainRunDone(ctx, expl, "", err)
		o.learnPassDone(ctx, pass, err)
		return
	}
	trigger := o.runTrigger(channel, msg.AuthorID)

	// Send stop button (non-fatal if it fails)
	stopMsgID, stopErr := o.bot.SendStopButton(ctx, msg.ChannelID, msg.ChannelID)
	if stopErr != nil {
		o.logger.Error("sending stop button", "error", stopErr, "channel_id", msg.ChannelID)
	}
	defer func() {
		o.activeRuns.Delete(msg.ChannelID)
		o.activeRunMsgIDs.Delete(msg.ChannelID)
		if stopMsgID != "" {
			if err := o.bot.RemoveStopButton(ctx, msg.ChannelID, stopMsgID); err != nil {
				o.logger.Error("removing stop button", "error", err, "channel_id", msg.ChannelID)
			}
		}
	}()

	o.activeRunMsgIDs.Store(msg.ChannelID, msg.MessageID)

	typingCtx, stopTyping := context.WithCancel(ctx)
	defer stopTyping()
	go o.refreshTyping(typingCtx, msg.ChannelID)

	resp, lastStreamedText, runID, finish, err := o.executeAgentRun(ctx, msg, req, channel, o.runChat)
	if err != nil {
		// Mark the trigger message as processed even on error/stop so the
		// frontend doesn't keep showing it as "processing" when the next
		// queued message starts. Order matters: messages.processed must land
		// at the FE BEFORE agent.status non-running, otherwise the
		// refetchHead the FE kicks off on status non-running can race the
		// is_processed=1 DB write and overwrite the locally-applied flip
		// with stale fetched rows.
		runErr = err
		o.markTriggerProcessed(ctx, msg, recent)
		o.explainRunDone(ctx, expl, "", err)
		o.learnPassDone(ctx, pass, err)
		o.afterHiddenRun(ctx, channel, req, finish.sessionID, false)
		if o.events != nil {
			o.events.BroadcastAgentStatus(msg.ChannelID, events.AgentStatusEventData{
				Status:  finish.status,
				RunID:   runID,
				Error:   finish.errMsg,
				Stopped: finish.stopped,
				Trigger: trigger,
				MsgID:   msg.MessageID,
			})
		}
		return
	}

	reply = resp.Response
	o.deliverResponse(ctx, msg, resp, recent, lastStreamedText, runID, trigger)
	o.explainRunDone(ctx, expl, resp.Response, nil)
	o.learnPassDone(ctx, pass, nil)
	o.afterHiddenRun(ctx, channel, req, resp.SessionID, true)
	o.maybeLearn(ctx, channel, msg, resp)
	o.maybeExplain(ctx, channel, msg)
}

// runTrigger tags a run in ch's agent.status events with what started it,
// so the renderer can hold back the dock bounce and notifications for runs
// the user didn't ask for: "learn" for a learn pass, "explain" for an
// explanation, "plugin" for a plugin's agent run, "prompt-edit" for an
// edit by voice, "bot" when the bot
// itself re-entered HandleMessage (an agent posting via the send_message or
// create_thread MCP tools), "live" for a turn a live session started by
// itself, "learn-reply" for a user's message in a learn
// thread, "" for a user's message anywhere else.
func (o *Orchestrator) runTrigger(ch *db.Channel, authorID string) string {
	switch {
	case authorID == learnAuthorID:
		return "learn"
	case authorID == explainAuthorID:
		return "explain"
	case authorID == pluginAuthorID:
		return "plugin"
	case authorID == promptEditAuthorID:
		return "prompt-edit"
	case authorID == liveAuthorID:
		return "live"
	case o.bot.IsBotUser(authorID):
		return "bot"
	case ch != nil && ch.Kind == db.ChannelKindLearn:
		return "learn-reply"
	}
	return ""
}

// runFinishStatus carries the deferred agent.status broadcast info from
// executeAgentRun back to processClaimedMessage, which fires it AFTER
// markTriggerProcessed so the FE sees messages.processed before the
// refetchHead triggered by the status event.
type runFinishStatus struct {
	status string
	errMsg string
	// sessionID is the session the failed run was in, when known, so a
	// hidden thread's fork that was never stored can be deleted.
	sessionID string
	// stopped is set when the user stopped the run.
	stopped bool
}

// reviewedTurn returns the bot message id of the turn an explain run (e) or
// a learn pass (p) reviews, or "" when msg's run is neither or its pass
// isn't recorded.
func reviewedTurn(e *db.Explanation, p *db.LearnPass) string {
	switch {
	case e != nil:
		return e.MessageID
	case p != nil:
		return p.MessageID
	}
	return ""
}

// prepareAgentRequest fetches recent messages and channel data, then builds an AgentRequest.
// turnID is the bot message id of the turn an explain run or learn pass
// reviews, "" for any other run.
func (o *Orchestrator) prepareAgentRequest(ctx context.Context, msg *bot.IncomingMessage, turnID string) (*agent.AgentRequest, []*db.Message, *db.Channel, error) {
	recent, err := o.store.GetRecentMessages(ctx, msg.ChannelID, recentMessageLimit)
	if err != nil {
		o.logger.Error("getting recent messages", "error", err, "channel_id", msg.ChannelID)
		return nil, nil, nil, err
	}

	channel, err := o.store.GetChannel(ctx, msg.ChannelID)
	if err != nil {
		o.logger.Error("getting channel", "error", err, "channel_id", msg.ChannelID)
		return nil, nil, nil, err
	}
	if channel == nil {
		// Channel was deleted between message enqueue and drain — nothing
		// useful to do; surface as an error so the caller marks the message
		// processed and the drain loop moves on instead of dereferencing nil.
		return nil, nil, nil, fmt.Errorf("channel %s not found", msg.ChannelID)
	}

	req := o.buildAgentRequest(msg.ChannelID, recent, channel)
	req.Prompt = formatMessageContent(msg.AuthorName, bot.WithOriginLabel(msg.Content, msg.Tags))
	req.AuthorID = msg.AuthorID
	req.PlanMode = msg.Mode == "plan"

	// Fork the session on the first thread message so the thread gets its
	// own session while inheriting the parent's context.
	inWorktree := channel.Worktree
	var (
		parent    *db.Channel
		parentErr error
	)
	if channel.ParentID != "" {
		parent, parentErr = o.store.GetChannel(ctx, channel.ParentID)
	}
	if parent != nil {
		// A thread that still shares its parent's session (created before
		// threads got their own copy at creation, or whose copy failed)
		// forks it on its first run so it never writes into the parent's.
		if req.SessionID != "" && channel.SessionID == parent.SessionID {
			req.ForkSession = true
		}
		// Pass the root project checkout so the runner can mount it for
		// worktree containers and apply the full config merge chain
		// (global → root project → worktree). worktreeRootFor walks past
		// nested worktrees (a worktree created from another worktree) and
		// threads and side chats that share a worktree's dir_path without
		// carrying the worktree flag (e.g. a scheduled task's thread, or a
		// side chat of a worktree's thread) — otherwise the
		// root's .loop/config.json (gates, model, MCP servers) is
		// untracked in the worktree checkout and silently ignored.
		if dir := worktreeRootFor(ctx, o.store, channel); dir != "" {
			inWorktree = true
			req.ParentDirPath = dir
		} else if channel.Worktree || parent.Worktree {
			inWorktree = true
			if channel.Worktree && parent.DirPath != "" {
				// Fallback to the immediate parent when the chain can't
				// be fully resolved (lookup error mid-walk).
				req.ParentDirPath = parent.DirPath
			}
		}
	}
	if db.IsHiddenKind(channel.Kind) {
		if err := o.shapeHiddenRun(ctx, req, msg, channel, parent, parentErr, turnID); err != nil {
			return nil, nil, nil, err
		}
	}

	// When running in a worktree (directly or as a thread under one), tell the
	// agent its working directory so it uses the correct absolute paths
	// instead of drifting to the main repo.
	if inWorktree && channel.DirPath != "" {
		dirHint := fmt.Sprintf(
			"IMPORTANT: Your working directory is %s. Always use absolute paths under this directory for all file operations.",
			channel.DirPath,
		)
		req.Prompt = dirHint + "\n\n" + req.Prompt
	}
	req.Live = o.useLive(req, msg, channel)
	// Only the app's composer offers a suggestion; a hidden thread's,
	// read-only or review run isn't one the user answers.
	req.Suggest = channel.Platform == types.PlatformLocal && !db.IsHiddenKind(channel.Kind) && !req.ReadOnly && !req.ReviewMode

	return req, recent, channel, nil
}

// executeAgentRun runs the agent with timeout, streaming, and stop-button cancellation.
// Returns the agent response and the last streamed text (for dedup), or an error if the
// run failed and the caller should abort. The finish field carries the deferred
// agent.status non-running broadcast (completed/error); the caller fires it AFTER
// markTriggerProcessed so the FE sees messages.processed before refetchHead.
// run runs req: the runner's Run, or the wait for a turn a live session
// started by itself.
func (o *Orchestrator) executeAgentRun(ctx context.Context, msg *bot.IncomingMessage, req *agent.AgentRequest, channel *db.Channel, run func(context.Context, *agent.AgentRequest) (*agent.AgentResponse, error)) (*agent.AgentResponse, string, string, *runFinishStatus, error) {
	chatID := int64(0)
	if channel != nil {
		chatID = channel.ID
	}
	cfg := o.currentConfig()
	runCtx, runCancel := context.WithTimeout(ctx, cfg.ContainerTimeout)
	defer runCancel()

	runID := randutil.HexID(8)

	trigger := o.runTrigger(channel, msg.AuthorID)

	// Register the cancel func so stop button clicks can cancel this run.
	o.activeRuns.Store(msg.ChannelID, runCancel)

	// Set when the agent emits ExitPlanMode mid-turn. The run is cancelled at
	// the matching tool_result (see gateToolUses) so the plan card lands as
	// the end-of-turn artifact instead of the agent continuing past it under
	// --dangerously-skip-permissions; this flag makes the resulting
	// context.Canceled report as a clean `completed`, not an error.
	var selfInitiatedPlan atomic.Bool

	// Set when the agent emits AskUserQuestion mid-turn. Cancelled at the
	// matching tool_result (see gateToolUses) so the ask card is the
	// end-of-turn artifact; the user's answer arrives via the /ask/resolve
	// endpoint (or, on Slack and Discord, as their next reply) as a
	// priority-bumped continuation message.
	var selfInitiatedAsk atomic.Bool

	// pendingTaskCreates pairs an OnToolUse for TaskCreate with the matching
	// OnToolResult so we can extract the harness-assigned id (only present
	// in the result text) and surface the new task to the FE.
	var pendingTaskCreates sync.Map // map[toolUseID]inputJSON string

	// gateToolUses holds the toolUseIDs of AskUserQuestion / ExitPlanMode
	// calls whose card has been surfaced. The run is cancelled when the
	// MATCHING tool_result arrives — not at the tool_use — so the
	// permission_prompt deny result is persisted into the session transcript
	// first. Cancelling at the tool_use left a dangling tool_use in the
	// session, which the model read as an interrupted attempt and retried
	// after resume (re-asking the same question).
	var gateToolUses sync.Map // map[toolUseID]struct{}

	// The session the run is in, as its streamed turns report it; a failed
	// run returns no response to tell.
	var ranSession string
	// The run's first reply that records its transcript entry: it leads
	// back to the prompt, recorded once the run ends.
	var firstReply agent.TurnRef
	// The container the run's agent runs in, stamped on what the run writes.
	var ctr runContainer
	tracker := newStreamTracker(func(text string, ref agent.TurnRef) {
		if ref.SessionID != "" {
			ranSession = ref.SessionID
		}
		if firstReply.UUID == "" && ref.SessionID != "" {
			firstReply = ref
		}
		if err := o.bot.SendMessage(ctx, &bot.OutgoingMessage{
			ChannelID:        msg.ChannelID,
			Content:          text,
			ReplyToMessageID: msg.MessageID,
		}); err != nil {
			o.logger.Error("streaming send failed", "error", err, "channel_id", msg.ChannelID)
		}
		storeBotTurn(ctx, o.store, o.events, msg.ChannelID, text, o.turnTrigger(msg), ref, ctr.get())
	})
	req.OnTurn = tracker.OnTurn
	req.OnSession = func(sessionID string) { ranSession = sessionID }
	req.OnContainer = ctr.set
	if o.events != nil {
		req.OnToolUse = func(toolUseID, name, input string) {
			storeAgentEvent(ctx, o.store, chatID, msg.ChannelID, &db.Message{
				ContainerID:  ctr.get(),
				Kind:         db.MessageKindToolUse,
				ToolUseID:    toolUseID,
				ToolName:     name,
				Content:      input,
				TriggerMsgID: o.turnTrigger(msg),
			}, o.logger.Warn)
			o.events.BroadcastToolUse(msg.ChannelID, events.ToolUseEventData{
				ContainerID: ctr.get(),
				ToolUseID:   toolUseID,
				ToolName:    name,
				Input:       input,
			})
			// A read-only run (learn, explain) has neither AskUserQuestion
			// nor ExitPlanMode. A call to either fails there, so it must not
			// park the channel on a card the agent never showed.
			if !req.ReadOnly && name == "AskUserQuestion" {
				var data events.AskUserQuestionEventData
				if err := json.Unmarshal([]byte(input), &data); err == nil && len(data.Questions) > 0 {
					data.ToolUseID = toolUseID
					// Park before sending the card so the drain loop sees the
					// flag the moment the run wraps up. The cancel happens
					// when this call's tool_result (the permission_prompt
					// deny) lands — see OnToolResult — so the resolution is
					// persisted in the session before teardown and the model
					// doesn't see a dangling, retryable attempt on resume.
					o.markAskedChannel(ctx, msg.ChannelID, msg.Mode, data)
					if err := o.bot.SendAskCard(ctx, msg.ChannelID, msg.MessageID, data); err != nil {
						o.logger.Error("sending ask card", "error", err, "channel_id", msg.ChannelID)
					}
					selfInitiatedAsk.Store(true)
					gateToolUses.Store(toolUseID, struct{}{})
				}
			}
			if !req.ReadOnly && name == "ExitPlanMode" {
				var data events.ExitPlanModeEventData
				if err := json.Unmarshal([]byte(input), &data); err == nil && data.Plan != "" {
					data.ToolUseID = toolUseID
					// Park the channel before sending the card so the drain
					// loop sees the flag the moment the run wraps up
					// (relevant for the user-picked-plan-pill path, where
					// the agent halts naturally and the drain races back
					// to claim any queued sibling messages).
					o.markPlannedChannel(ctx, msg.ChannelID, data)
					if err := o.bot.SendPlanCard(ctx, msg.ChannelID, msg.MessageID, data); err != nil {
						o.logger.Error("sending plan card", "error", err, "channel_id", msg.ChannelID)
					}
					// Cancelled at the matching tool_result (the
					// permission_prompt deny), like AskUserQuestion above, so
					// the plan card is the end-of-turn artifact and the agent
					// cannot execute the plan before the user approves it.
					// The user's approval arrives via /plan/resolve.
					selfInitiatedPlan.Store(true)
					gateToolUses.Store(toolUseID, struct{}{})
				}
			}
			if name == "TaskUpdate" {
				if list, ok := o.tasks.applyUpdate(msg.ChannelID, input); ok {
					o.events.BroadcastAgentTasks(msg.ChannelID, events.AgentTasksEventData{Tasks: list})
				}
			}
			if name == "TaskCreate" {
				pendingTaskCreates.Store(toolUseID, input)
			}
		}
		req.OnThinking = func(text string) {
			storeAgentEvent(ctx, o.store, chatID, msg.ChannelID, &db.Message{
				ContainerID:  ctr.get(),
				Kind:         db.MessageKindThinking,
				Content:      text,
				TriggerMsgID: o.turnTrigger(msg),
			}, o.logger.Warn)
			o.events.BroadcastAgentThinking(msg.ChannelID, events.AgentThinkingEventData{Text: text, ContainerID: ctr.get()})
		}
		req.OnToolResult = func(toolUseID, output string, isError bool, images []string) {
			names := saveToolImages(o.toolImages, msg.ChannelID, images, o.logger)
			storeAgentEvent(ctx, o.store, chatID, msg.ChannelID, &db.Message{
				ContainerID:  ctr.get(),
				Kind:         db.MessageKindToolResult,
				ToolUseID:    toolUseID,
				Content:      output,
				IsError:      isError,
				Tags:         imageTags(names),
				TriggerMsgID: o.turnTrigger(msg),
			}, o.logger.Warn)
			if inputRaw, ok := pendingTaskCreates.LoadAndDelete(toolUseID); ok && !isError {
				if list, ok := o.tasks.applyCreate(msg.ChannelID, inputRaw.(string), output); ok {
					o.events.BroadcastAgentTasks(msg.ChannelID, events.AgentTasksEventData{Tasks: list})
				}
			}
			// The gate tool's deny result is now persisted in the session —
			// stop the run so the ask/plan card is the end-of-turn artifact.
			if _, ok := gateToolUses.LoadAndDelete(toolUseID); ok {
				runCancel()
			}
			o.events.BroadcastToolResult(msg.ChannelID, events.ToolResultEventData{
				ContainerID: ctr.get(),
				ToolUseID:   toolUseID,
				Output:      output,
				IsError:     isError,
				Images:      names,
			})
		}
		req.OnActivity = func(activity, detail string) {
			data := activityData(activity, detail)
			if activity == "compacting" {
				storeAgentEvent(ctx, o.store, chatID, msg.ChannelID, &db.Message{
					ContainerID:  ctr.get(),
					Kind:         db.MessageKindCompacting,
					TriggerMsgID: o.turnTrigger(msg),
				}, o.logger.Warn)
			}
			o.events.BroadcastAgentActivity(msg.ChannelID, data)
		}
		req.OnBackgroundTasks = func(tasks []agent.BackgroundTask) {
			o.events.BroadcastAgentActivity(msg.ChannelID, backgroundData(tasks))
		}
		if req.Suggest {
			req.OnSuggestion = func(text string) {
				o.events.BroadcastPromptSuggestion(msg.ChannelID, events.PromptSuggestionEventData{Suggestion: text})
			}
		}
	}

	if o.events != nil {
		o.events.BroadcastAgentStatus(msg.ChannelID, events.AgentStatusEventData{Status: "running", RunID: runID, TriggerContent: msg.Content, Trigger: trigger, MsgID: o.turnTrigger(msg)})
	}

	resp, err := run(runCtx, req)
	if resp != nil {
		resp.ContainerID = ctr.get()
	}
	o.recordPrompt(ctx, channel, msg.MessageID, firstReply)
	if err != nil {
		if selfInitiatedPlan.Load() {
			o.logger.Info("run stopped for self-initiated plan mode", "channel_id", msg.ChannelID)
			o.keepParkedSession(ctx, msg.ChannelID, ranSession)
			return nil, "", runID, &runFinishStatus{status: "completed", sessionID: ranSession}, err
		}
		if selfInitiatedAsk.Load() {
			o.logger.Info("run stopped for AskUserQuestion", "channel_id", msg.ChannelID)
			o.keepParkedSession(ctx, msg.ChannelID, ranSession)
			return nil, "", runID, &runFinishStatus{status: "completed", sessionID: ranSession}, err
		}
		if runCtx.Err() == context.Canceled {
			o.logger.Info("run stopped by user", "channel_id", msg.ChannelID)
			o.keepParkedSession(ctx, msg.ChannelID, ranSession)
			_ = o.bot.SendMessage(ctx, &bot.OutgoingMessage{
				ChannelID:        msg.ChannelID,
				Content:          "Run stopped.",
				ReplyToMessageID: msg.MessageID,
			})
			return nil, "", runID, &runFinishStatus{status: "error", errMsg: err.Error(), sessionID: ranSession, stopped: true}, err
		}
		o.logger.Error("running agent", "error", err, "channel_id", msg.ChannelID)
		if notice, scheduled := o.maybeScheduleSessionLimitRetry(ctx, msg, err.Error()); scheduled {
			_ = o.bot.SendMessage(ctx, &bot.OutgoingMessage{
				ChannelID:        msg.ChannelID,
				Content:          notice,
				ReplyToMessageID: msg.MessageID,
			})
			storeBotMessage(ctx, o.store, o.events, msg.ChannelID, notice, msg.MessageID)
			return nil, "", runID, &runFinishStatus{status: "completed", sessionID: ranSession}, err
		}
		o.postRunError(ctx, msg, err.Error())
		return nil, "", runID, &runFinishStatus{status: "error", errMsg: err.Error(), sessionID: ranSession}, err
	}

	if resp.Error != "" {
		o.logger.Error("agent returned error", "error", resp.Error, "channel_id", msg.ChannelID)
		o.postRunError(ctx, msg, resp.Error)
		return nil, "", runID, &runFinishStatus{status: "error", errMsg: resp.Error, sessionID: cmp.Or(resp.SessionID, ranSession)}, fmt.Errorf("agent error: %s", resp.Error)
	}

	return resp, tracker.lastText, runID, nil, nil
}

// keepParkedSession saves the session of a run stopped by the user or at an
// ask or plan card, which never reaches deliverResponse. The next run must
// resume the session that ran: a forked thread's run writes to a new
// session, and without this the next run forks the source again, losing
// what the stopped run did and restarting a live session to fork it.
func (o *Orchestrator) keepParkedSession(ctx context.Context, channelID, sessionID string) {
	if sessionID == "" {
		return
	}
	if err := o.store.UpdateSessionID(ctx, channelID, sessionID); err != nil {
		o.logger.Error("updating session data", "error", err, "channel_id", channelID)
	}
}

// postRunError tells the chat why a run failed. It is stored as well as sent:
// the desktop app's bot sends nothing, and the agent.status error event only
// feeds notifications, so a sent-only message left a failed run silent there.
func (o *Orchestrator) postRunError(ctx context.Context, msg *bot.IncomingMessage, errMsg string) {
	notice := runErrorNotice(errMsg)
	_ = o.bot.SendMessage(ctx, &bot.OutgoingMessage{
		ChannelID:        msg.ChannelID,
		Content:          notice,
		ReplyToMessageID: msg.MessageID,
	})
	storeBotMessage(ctx, o.store, o.events, msg.ChannelID, notice, msg.MessageID)
}

// runErrorNotice is the chat message for a failed run: the disk-full advice
// when Docker ran out of space, otherwise the error itself, fenced so the
// output tail it can carry keeps its lines.
func runErrorNotice(errMsg string) string {
	if agent.IsDiskFull(errMsg) {
		return "⚠️ " + agent.DiskFullNotice
	}
	return "⚠️ The run failed:\n```\n" + strings.ReplaceAll(errMsg, "```", "'''") + "\n```"
}

// deliverResponse sends the final response, records the bot message, and marks messages as processed.
func (o *Orchestrator) deliverResponse(ctx context.Context, msg *bot.IncomingMessage, resp *agent.AgentResponse, recent []*db.Message, lastStreamedText, runID, trigger string) {
	if err := o.store.UpdateSessionID(ctx, msg.ChannelID, resp.SessionID); err != nil {
		o.logger.Error("updating session data", "error", err, "channel_id", msg.ChannelID)
	}

	o.logger.Info("outgoing message",
		"channel_id", msg.ChannelID,
		"platform", msg.Platform,
		"content", resp.Response,
	)

	// Skip final send/store/broadcast if it duplicates the last streamed turn
	// (already stored and broadcast during streaming).
	// An empty response (a live turn that ended answering nothing) has
	// nothing to send.
	isDuplicate := lastStreamedText != "" && resp.Response == lastStreamedText
	if !isDuplicate && resp.Response != "" {
		if err := o.bot.SendMessage(ctx, &bot.OutgoingMessage{
			ChannelID:        msg.ChannelID,
			Content:          resp.Response,
			ReplyToMessageID: msg.MessageID,
		}); err != nil {
			o.logger.Error("sending response", "error", err, "channel_id", msg.ChannelID)
		}
		storeBotTurn(ctx, o.store, o.events, msg.ChannelID, resp.Response, o.turnTrigger(msg), agent.TurnRef{}, resp.ContainerID)
	}

	// Mark the trigger and any older non-queued history as processed. Skip
	// rows that are still queued (IsTriggered && !IsProcessed) other than the
	// trigger itself — a priority-bumped interrupt can run ahead of an older
	// queued row, and clearing those would drop them from the drain queue.
	toMark := recent
	for i, m := range recent {
		if m.MsgID == msg.MessageID {
			toMark = recent[i:]
			break
		}
	}
	ids := make([]int64, 0, len(toMark))
	msgIDs := make([]string, 0, len(toMark))
	for _, m := range toMark {
		if m.MsgID != msg.MessageID && m.IsTriggered && !m.IsProcessed {
			continue
		}
		ids = append(ids, m.ID)
		if m.MsgID != "" {
			msgIDs = append(msgIDs, m.MsgID)
		}
	}
	if err := o.store.MarkMessagesProcessed(ctx, ids); err != nil {
		o.logger.Error("marking messages processed", "error", err, "channel_id", msg.ChannelID)
	}
	// Broadcast messages.processed BEFORE agent completed status so the frontend
	// clears labels before isRunning goes false (avoids a brief "queued" flash).
	if o.events != nil && len(msgIDs) > 0 {
		o.events.BroadcastMessagesProcessed(msg.ChannelID, events.MessagesProcessedData{
			MsgIDs: msgIDs,
		})
	}
	if o.events != nil {
		o.events.BroadcastAgentStatus(msg.ChannelID, events.AgentStatusEventData{
			Status:     "completed",
			RunID:      runID,
			DurationMs: resp.DurationMs,
			NumTurns:   resp.NumTurns,
			StopReason: resp.StopReason,
			Model:      resp.Model,
			Trigger:    trigger,
			MsgID:      msg.MessageID,
		})
	}
	// Match the FE's "clear on status=completed" so the next turn starts
	// from an empty list; without this the registry would grow unbounded
	// per channel across runs.
	o.tasks.clear(msg.ChannelID)
}

// markTriggerProcessed marks the trigger message (and any earlier unprocessed
// messages) as processed after a failed/stopped run so the frontend doesn't
// keep showing it as "processing" when the next queued message starts.
func (o *Orchestrator) markTriggerProcessed(ctx context.Context, msg *bot.IncomingMessage, recent []*db.Message) {
	if len(recent) == 0 {
		return
	}
	toMark := recent
	for i, m := range recent {
		if m.MsgID == msg.MessageID {
			toMark = recent[i:]
			break
		}
	}
	ids := make([]int64, 0, len(toMark))
	msgIDs := make([]string, 0, len(toMark))
	for _, m := range toMark {
		if m.MsgID != msg.MessageID && m.IsTriggered && !m.IsProcessed {
			continue
		}
		ids = append(ids, m.ID)
		if m.MsgID != "" {
			msgIDs = append(msgIDs, m.MsgID)
		}
	}
	if err := o.store.MarkMessagesProcessed(ctx, ids); err != nil {
		o.logger.Error("marking trigger messages processed after error", "error", err, "channel_id", msg.ChannelID)
	}
	if o.events != nil && len(msgIDs) > 0 {
		o.events.BroadcastMessagesProcessed(msg.ChannelID, events.MessagesProcessedData{
			MsgIDs: msgIDs,
		})
	}
}

func (o *Orchestrator) refreshTyping(ctx context.Context, channelID string) {
	if err := o.bot.SendTyping(ctx, channelID); err != nil {
		o.logger.Error("sending typing indicator", "error", err, "channel_id", channelID)
	}

	ticker := time.NewTicker(o.typingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := o.bot.SendTyping(ctx, channelID); err != nil {
				o.logger.Error("refreshing typing indicator", "error", err, "channel_id", channelID)
			}
		}
	}
}

func (o *Orchestrator) buildAgentRequest(channelID string, recent []*db.Message, channel *db.Channel) *agent.AgentRequest {
	var messages []agent.AgentMessage
	// Reverse so oldest first
	for i := len(recent) - 1; i >= 0; i-- {
		m := recent[i]
		role := "user"
		if m.IsBot {
			role = "assistant"
		}
		messages = append(messages, agent.AgentMessage{
			Role:    role,
			Content: formatMessageContent(m.AuthorName, bot.WithOriginLabel(m.Content, m.Tags)),
		})
	}

	sessionID := ""
	dirPath := ""
	model := ""
	effort := ""
	if channel != nil {
		sessionID = channel.SessionID
		dirPath = channel.DirPath
		model = channel.ModelOverride
		effort = channel.EffortOverride
	}

	return &agent.AgentRequest{
		SessionID: sessionID,
		Messages:  messages,
		ChannelID: channelID,
		DirPath:   dirPath,
		AgentID:   agent.ChatAgentID,
		Model:     model,
		Effort:    effort,
	}
}

// formatMessageContent formats a message for the agent prompt.
// Slash-command messages are passed through without the author prefix.
func formatMessageContent(authorName, content string) string {
	if strings.HasPrefix(content, "/") {
		return content
	}
	return fmt.Sprintf("%s: %s", authorName, content)
}
