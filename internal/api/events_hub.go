package api

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
)

// Event type constants.
const (
	EventMessageCreated            = "message.created"
	EventMessageStreaming          = "message.streaming"
	EventMessagesProcessed         = "messages.processed"
	EventMessageDeleted            = "message.deleted"
	EventMessageUpdated            = "message.updated"
	EventMessageTaken              = "message.taken"
	EventMessageQuickReply         = "message.quick_reply"
	EventMessagesRequeued          = "messages.requeued"
	EventAgentStatus               = "agent.status"
	EventToolUse                   = "tool.use"
	EventToolResult                = "tool.result"
	EventAgentThinking             = "agent.thinking"
	EventAgentActivity             = "agent.activity"
	EventPromptSuggestion          = "agent.prompt_suggestion"
	EventAskUser                   = "agent.ask_user"
	EventAskResolved               = "agent.ask_resolved"
	EventExitPlan                  = "agent.exit_plan"
	EventPlanResolved              = "agent.plan_resolved"
	EventAgentTasks                = "agent.tasks"
	EventChannelCreated            = "channel.created"
	EventChannelDeleted            = "channel.deleted"
	EventChannelLocked             = "channel.locked"
	EventChannelAgentConfig        = "channel.agent_config"
	EventChannelLearn              = "channel.learn"
	EventLearnStarted              = "learn.started"
	EventChannelExplain            = "channel.explain"
	EventExplainUpdated            = "explain.updated"
	EventLearnProposals            = "learn.proposals"
	EventLearnPass                 = "learn.pass"
	EventLearnProposalUpdated      = "learn.proposal_updated"
	EventChannelUpdated            = "channel.updated"
	EventChannelsReordered         = "channels.reordered"
	EventAgentInstanceRegistered   = "agent_instance.registered"
	EventAgentInstanceUnregistered = "agent_instance.unregistered"
	EventAgentInstanceMetadata     = "agent_instance.metadata"
	EventImageBuildStatus          = "image.build_status"
	EventImageUpdateAvailable      = "image.update_available"
	EventPlaygroundUpdate          = "playground.update"
	EventContainerRegistered       = "container.registered"
	EventContainerRemoved          = "container.removed"
	EventContainerStatusChanged    = "container.status_changed"
	EventTaskCreated               = "task.created"
	EventTaskUpdated               = "task.updated"
	EventTaskDeleted               = "task.deleted"
	EventTaskRunCompleted          = "task.run_completed"
	EventTicketCreated             = "ticket.created"
	EventTicketUpdated             = "ticket.updated"
	EventTicketDeleted             = "ticket.deleted"
	EventWorkflowRunStarted        = "workflow.run_started"
	EventWorkflowRunCompleted      = "workflow.run_completed"
	EventWorkflowRunPaused         = "workflow.run_paused"
	EventWorkflowNodeStarted       = "workflow.node_started"
	EventWorkflowNodeCompleted     = "workflow.node_completed"
	EventGateApprovalRequested     = "gate.approval_requested"
	EventGateApprovalResolved      = "gate.approval_resolved"
	EventQualitySessionStarted     = "quality.session_started"
	EventQualitySessionEnded       = "quality.session_ended"
	EventQualityScanned            = "quality.scanned"
	EventQualityScanProgress       = "quality.scan_progress"
	EventQualityScanCancelled      = "quality.scan_cancelled"
	EventQualityRulesViolated      = "quality.rules_violated"
	EventReviewComment             = "review.comment"
	EventReviewStatus              = "review.status"
	EventReviewDiff                = "review.diff"
	EventReviewCommentRemoved      = "review.comment_removed"
	EventReviewCommentUpdated      = "review.comment_updated"
	EventReviewApproved            = "review.approved"
	EventPluginsChanged            = "plugins.changed"
	EventPluginRunStarted          = "plugin.run_started"
	EventChannelPR                 = "channel.pr"
)

// Event represents a server-sent event to WebSocket clients.
type Event struct {
	Type      string `json:"type"`
	ChannelID string `json:"channel_id"`
	Data      any    `json:"data"`
	Timestamp int64  `json:"timestamp"`
	Global    bool   `json:"-"` // when true, bypass channel filtering
}

// EventsHub manages WebSocket event subscribers and broadcasts events.
//
// Thread-safety: The hub's subscriber set is protected by mu (RWMutex).
// Broadcast takes a snapshot of subscribers under RLock, then releases the lock
// before writing to each connection. Each connection has its own writeMu to
// serialize writes. This means a concurrent Unregister may remove a subscriber
// that Broadcast is about to write to — this is safe because writeMu still
// guards the connection, and a failed write triggers Unregister (idempotent
// delete from the map).
type EventsHub struct {
	mu          sync.RWMutex
	subscribers map[*eventConn]struct{}
	logger      *slog.Logger
	// captureHook is a test-only seam: when non-nil, every Broadcast invokes
	// it after marshalling so tests can observe events without registering
	// a real websocket. Production code never sets it.
	captureHook func(Event)
	// observers see every event Broadcast sends, after its timestamp is
	// set. They run on the broadcasting goroutine, so they must not block.
	observers []func(Event)
}

type eventConn struct {
	conn     *websocket.Conn
	channels map[string]struct{} // subscribed channel IDs; empty = all
	writeMu  sync.Mutex          // serializes writes to conn; held during Broadcast per-connection send
}

// NewEventsHub creates a new EventsHub.
func NewEventsHub(logger *slog.Logger) *EventsHub {
	return &EventsHub{
		subscribers: make(map[*eventConn]struct{}),
		logger:      logger,
	}
}

// Register adds a WebSocket connection as a subscriber.
func (h *EventsHub) Register(conn *websocket.Conn, channels []string) *eventConn {
	ec := &eventConn{
		conn:     conn,
		channels: make(map[string]struct{}, len(channels)),
	}
	for _, ch := range channels {
		ec.channels[ch] = struct{}{}
	}

	h.mu.Lock()
	h.subscribers[ec] = struct{}{}
	h.mu.Unlock()
	return ec
}

// Observe makes fn see every event Broadcast sends from now on.
func (h *EventsHub) Observe(fn func(Event)) {
	h.mu.Lock()
	h.observers = append(h.observers, fn)
	h.mu.Unlock()
}

// Unregister removes a subscriber.
func (h *EventsHub) Unregister(ec *eventConn) {
	h.mu.Lock()
	delete(h.subscribers, ec)
	h.mu.Unlock()
}

// Broadcast sends an event to all subscribers whose channel filter matches.
func (h *EventsHub) Broadcast(evt Event) {
	evt.Timestamp = time.Now().UnixMilli()
	data, err := json.Marshal(evt)
	if err != nil {
		h.logger.Error("events hub: marshal failed", "error", err, "type", evt.Type)
		return
	}
	if h.captureHook != nil {
		h.captureHook(evt)
	}

	h.mu.RLock()
	subs := make([]*eventConn, 0, len(h.subscribers))
	for ec := range h.subscribers {
		subs = append(subs, ec)
	}
	observers := h.observers
	h.mu.RUnlock()
	for _, fn := range observers {
		fn(evt)
	}

	for _, ec := range subs {
		ec.writeMu.Lock()
		if len(ec.channels) > 0 && !evt.Global {
			if _, ok := ec.channels[evt.ChannelID]; !ok {
				ec.writeMu.Unlock()
				continue
			}
		}
		err := ec.conn.WriteMessage(websocket.TextMessage, data)
		ec.writeMu.Unlock()
		if err != nil {
			h.logger.Error("events hub: write failed, unregistering client", "error", err)
			h.Unregister(ec)
		}
	}
}

// BroadcastMessageCreated sends a message.created event.
func (h *EventsHub) BroadcastMessageCreated(channelID string, data events.MessageEventData) {
	h.Broadcast(Event{
		Type:      EventMessageCreated,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessagesProcessed sends a messages.processed event with the processed message IDs.
func (h *EventsHub) BroadcastMessagesProcessed(channelID string, data events.MessagesProcessedData) {
	h.Broadcast(Event{
		Type:      EventMessagesProcessed,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessageTaken sends a message.taken event for a message added to
// the running turn that the agent has now taken in.
func (h *EventsHub) BroadcastMessageTaken(channelID string, data events.MessageTakenData) {
	h.Broadcast(Event{
		Type:      EventMessageTaken,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessageQuickReply sends a message.quick_reply event with Claude
// Code's quick reply to a message added to the running turn.
func (h *EventsHub) BroadcastMessageQuickReply(channelID string, data events.MessageQuickReplyData) {
	h.Broadcast(Event{
		Type:      EventMessageQuickReply,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessagesRequeued sends a messages.requeued event: messages added
// to a live turn that was gone before taking them in are queued as ordinary
// messages now.
func (h *EventsHub) BroadcastMessagesRequeued(channelID string) {
	h.Broadcast(Event{
		Type:      EventMessagesRequeued,
		ChannelID: channelID,
	})
}

// BroadcastMessageDeleted sends a message.deleted event for a queued message that was removed.
func (h *EventsHub) BroadcastMessageDeleted(channelID string, data events.MessageDeletedData) {
	h.Broadcast(Event{
		Type:      EventMessageDeleted,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessageUpdated sends a message.updated event for a queued message whose content was edited.
func (h *EventsHub) BroadcastMessageUpdated(channelID string, data events.MessageUpdatedData) {
	h.Broadcast(Event{
		Type:      EventMessageUpdated,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastMessageStreaming sends a message.streaming event with partial bot response.
func (h *EventsHub) BroadcastMessageStreaming(channelID string, data events.MessageStreamingData) {
	h.Broadcast(Event{
		Type:      EventMessageStreaming,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastReviewComment sends a review.comment event for a single
// parsed comment. The FE attaches each comment to its (path, line) row
// in the inline diff overlay.
func (h *EventsHub) BroadcastReviewComment(channelID string, data events.ReviewCommentEventData) {
	h.Broadcast(Event{
		Type:      EventReviewComment,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastReviewStatus sends a review.status event for a session
// status transition. Global so the sidebar's `rev` pill lights up for
// every open client when a background review completes, not only the
// one happening to be subscribed to that channel.
func (h *EventsHub) BroadcastReviewStatus(channelID string, data events.ReviewStatusEventData) {
	h.Broadcast(Event{
		Type:      EventReviewStatus,
		ChannelID: channelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastReviewDiff sends a review.diff event carrying a freshly
// widened raw diff. Triggered when an agent comment arrives on a line
// outside the current hunks and the backend has to re-run `git diff`
// with a larger `-U` to keep every comment inside a hunk.
func (h *EventsHub) BroadcastReviewDiff(channelID string, data events.ReviewDiffEventData) {
	h.Broadcast(Event{
		Type:      EventReviewDiff,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastReviewCommentRemoved sends a review.comment_removed event when a
// comment leaves the session: deleted from the panel, or dropped as a
// duplicate by the dedup pass. The FE drops the comment with that id.
func (h *EventsHub) BroadcastReviewCommentRemoved(channelID, commentID string) {
	h.Broadcast(Event{
		Type:      EventReviewCommentRemoved,
		ChannelID: channelID,
		Data:      map[string]string{"id": commentID},
	})
}

// BroadcastReviewCommentUpdated sends a review.comment_updated event when a
// comment's body changes in place, as when the dedup pass appends what its
// dropped duplicates added. The FE swaps in the new body.
func (h *EventsHub) BroadcastReviewCommentUpdated(channelID string, data events.ReviewCommentEventData) {
	h.Broadcast(Event{
		Type:      EventReviewCommentUpdated,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastReviewApproved sends a review.approved event once the PR under
// review was approved on GitHub at commit.
func (h *EventsHub) BroadcastReviewApproved(channelID string, pr int, commit string) {
	h.Broadcast(Event{
		Type:      EventReviewApproved,
		ChannelID: channelID,
		Data:      map[string]any{"channel_id": channelID, "pr": pr, "commit": commit},
	})
}

// BroadcastChannelCreated sends a channel.created event to all subscribers.
func (h *EventsHub) BroadcastChannelCreated(parentChannelID, channelID string) {
	h.Broadcast(Event{
		Type:      EventChannelCreated,
		ChannelID: parentChannelID,
		Data:      map[string]string{"channel_id": channelID},
		Global:    true,
	})
}

// BroadcastChannelDeleted sends a channel.deleted event to all subscribers.
func (h *EventsHub) BroadcastChannelDeleted(channelID string) {
	h.Broadcast(Event{
		Type:      EventChannelDeleted,
		ChannelID: channelID,
		Global:    true,
	})
}

// BroadcastChannelUpdated sends a channel.updated event when a channel's
// branch, commit, or diff stats change. Global so the sidebar can refresh
// any visible channel row without subscribing to every channel individually.
func (h *EventsHub) BroadcastChannelUpdated(data events.ChannelUpdatedData) {
	h.Broadcast(Event{
		Type:      EventChannelUpdated,
		ChannelID: data.ChannelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastChannelsReordered sends a channels.reordered event with the new
// order of parentID's children ("" for the top-level channels), so every
// sidebar shows a drag made in another.
func (h *EventsHub) BroadcastChannelsReordered(parentID string, channelIDs []string) {
	h.Broadcast(Event{
		Type:      EventChannelsReordered,
		ChannelID: parentID,
		Data:      map[string]any{"parent_id": parentID, "order": channelIDs},
		Global:    true,
	})
}

// BroadcastChannelLocked sends a channel.locked event so subscribers can
// refresh the lock state in their sidebar without polling.
func (h *EventsHub) BroadcastChannelLocked(channelID string, locked bool) {
	h.Broadcast(Event{
		Type:      EventChannelLocked,
		ChannelID: channelID,
		Data:      map[string]bool{"locked": locked},
		Global:    true,
	})
}

// BroadcastChannelAgentConfig sends a channel.agent_config event when a
// channel's model/effort overrides change, so the sidebar can show them
// without polling.
func (h *EventsHub) BroadcastChannelAgentConfig(channelID, model, effort string) {
	h.Broadcast(Event{
		Type:      EventChannelAgentConfig,
		ChannelID: channelID,
		Data:      map[string]string{"model_override": model, "effort_override": effort},
		Global:    true,
	})
}

// BroadcastChannelLearn sends a channel.learn event when a channel's learn
// switch changes, so every window's composer shows it.
func (h *EventsHub) BroadcastChannelLearn(channelID, learn string) {
	h.Broadcast(Event{
		Type:      EventChannelLearn,
		ChannelID: channelID,
		Data:      map[string]string{"learn": learn},
		Global:    true,
	})
}

// BroadcastLearnStarted sends a learn.started event when a learn pass starts
// for channelID. It's global: the learn thread is hidden, so its viewers only
// subscribe to it once they're told its id.
func (h *EventsHub) BroadcastLearnStarted(channelID, learnChannelID string) {
	h.Broadcast(Event{
		Type:      EventLearnStarted,
		ChannelID: channelID,
		Data:      map[string]string{"learn_channel_id": learnChannelID},
		Global:    true,
	})
}

// BroadcastChannelExplain sends a channel.explain event when a channel's
// explain switch changes, so every window's composer shows it.
func (h *EventsHub) BroadcastChannelExplain(channelID, explain string) {
	h.Broadcast(Event{
		Type:      EventChannelExplain,
		ChannelID: channelID,
		Data:      map[string]string{"explain": explain},
		Global:    true,
	})
}

// BroadcastExplainUpdated sends an explain.updated event when an
// explanation is queued, starts running, is done or fails, so the chat's
// Explain pane and buttons follow it. It's global: the explain thread doing
// the work is hidden.
func (h *EventsHub) BroadcastExplainUpdated(e *db.Explanation) {
	h.Broadcast(Event{
		Type:      EventExplainUpdated,
		ChannelID: e.ChannelID,
		Data:      e,
		Global:    true,
	})
}

// BroadcastLearnPass sends a learn.pass event when a learn pass is queued,
// starts running, is done or fails, so the chat shows it at
// the end of the turn it reviews. It's global: the learn thread doing the
// work is hidden.
func (h *EventsHub) BroadcastLearnPass(p *db.LearnPass) {
	h.Broadcast(Event{
		Type:      EventLearnPass,
		ChannelID: p.ChannelID,
		Data:      p,
		Global:    true,
	})
}

// BroadcastLearnProposals sends a learn.proposals event when a learn pass
// files proposals for channelID or withdraws earlier ones, so its Learn view
// updates both at once. withdrawn is left out when empty.
func (h *EventsHub) BroadcastLearnProposals(channelID string, proposals, withdrawn []*db.LearnProposal) {
	data := map[string]any{"proposals": proposals}
	if len(withdrawn) > 0 {
		data["withdrawn"] = withdrawn
	}
	h.Broadcast(Event{
		Type:      EventLearnProposals,
		ChannelID: channelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastLearnProposalUpdated sends a learn.proposal_updated event when a
// proposal is applied, fails or is dismissed. A learn pass's withdrawals
// come with its learn.proposals instead.
func (h *EventsHub) BroadcastLearnProposalUpdated(p *db.LearnProposal) {
	h.Broadcast(Event{
		Type:      EventLearnProposalUpdated,
		ChannelID: p.ChannelID,
		Data:      p,
		Global:    true,
	})
}

// BroadcastAgentInstanceRegistered sends an agent_instance.registered event.
func (h *EventsHub) BroadcastAgentInstanceRegistered(channelID string, data events.AgentInstanceEventData) {
	h.Broadcast(Event{
		Type:      EventAgentInstanceRegistered,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAgentInstanceUnregistered sends an agent_instance.unregistered event.
func (h *EventsHub) BroadcastAgentInstanceUnregistered(channelID string, data events.AgentInstanceEventData) {
	h.Broadcast(Event{
		Type:      EventAgentInstanceUnregistered,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAgentInstanceMetadata sends an agent_instance.metadata event.
func (h *EventsHub) BroadcastAgentInstanceMetadata(channelID string, data events.AgentInstanceEventData) {
	h.Broadcast(Event{
		Type:      EventAgentInstanceMetadata,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAgentStatus sends an agent.status event. It's global: a client
// subscribes to the channel it shows plus the ones it knows are running, so
// a run started anywhere else (another agent's send_message, a chat
// platform, a scheduled task) would otherwise stay invisible to its sidebar
// until the next channel-list refresh. Hearing "running" is what makes the
// client subscribe to the run's channel for the rest of its events.
func (h *EventsHub) BroadcastAgentStatus(channelID string, data events.AgentStatusEventData) {
	h.Broadcast(Event{
		Type:      EventAgentStatus,
		ChannelID: channelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastToolUse sends a tool.use event.
func (h *EventsHub) BroadcastToolUse(channelID string, data events.ToolUseEventData) {
	h.Broadcast(Event{
		Type:      EventToolUse,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAgentActivity sends an agent.activity event (model, subagent progress, etc.).
func (h *EventsHub) BroadcastAgentActivity(channelID string, data events.AgentActivityEventData) {
	h.Broadcast(Event{
		Type:      EventAgentActivity,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastPromptSuggestion sends an agent.prompt_suggestion event with the
// next prompt the agent predicts after a turn.
func (h *EventsHub) BroadcastPromptSuggestion(channelID string, data events.PromptSuggestionEventData) {
	h.Broadcast(Event{
		Type:      EventPromptSuggestion,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAgentThinking sends an agent.thinking event with the assistant's
// extended-thinking content for the live UI.
func (h *EventsHub) BroadcastAgentThinking(channelID string, data events.AgentThinkingEventData) {
	h.Broadcast(Event{
		Type:      EventAgentThinking,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastToolResult sends a tool.result event with the (already-truncated)
// output of a single tool_result block.
func (h *EventsHub) BroadcastToolResult(channelID string, data events.ToolResultEventData) {
	h.Broadcast(Event{
		Type:      EventToolResult,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAskUser sends an agent.ask_user event with structured questions.
func (h *EventsHub) BroadcastAskUser(channelID string, data events.AskUserQuestionEventData) {
	h.Broadcast(Event{
		Type:      EventAskUser,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastAskResolved sends an agent.ask_resolved event when a channel's
// pending AskUserQuestion park is cleared (answer/cancel), so the FE can drop
// the ask card without inferring resolution from the next run's status.
func (h *EventsHub) BroadcastAskResolved(channelID string) {
	h.Broadcast(Event{
		Type:      EventAskResolved,
		ChannelID: channelID,
	})
}

// BroadcastExitPlan sends an agent.exit_plan event when Claude wants to exit plan mode.
func (h *EventsHub) BroadcastExitPlan(channelID string, data events.ExitPlanModeEventData) {
	h.Broadcast(Event{
		Type:      EventExitPlan,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastPlanResolved sends an agent.plan_resolved event when a channel's
// pending ExitPlanMode park is cleared (approve/deny), mirroring
// BroadcastAskResolved so the FE can drop the plan card deterministically.
func (h *EventsHub) BroadcastPlanResolved(channelID string) {
	h.Broadcast(Event{
		Type:      EventPlanResolved,
		ChannelID: channelID,
	})
}

// BroadcastAgentTasks sends an agent.tasks event with the cumulative task list
// reconstructed from Claude's TaskCreate/TaskUpdate stream calls.
func (h *EventsHub) BroadcastAgentTasks(channelID string, data events.AgentTasksEventData) {
	h.Broadcast(Event{
		Type:      EventAgentTasks,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastImageBuildStatus sends a global image.build_status event.
func (h *EventsHub) BroadcastImageBuildStatus(data events.ImageBuildStatusData) {
	h.Broadcast(Event{
		Type:   EventImageBuildStatus,
		Data:   data,
		Global: true,
	})
}

// BroadcastImageUpdateAvailable sends a global image.update_available event.
func (h *EventsHub) BroadcastImageUpdateAvailable(data events.ImageUpdateAvailableData) {
	h.Broadcast(Event{
		Type:   EventImageUpdateAvailable,
		Data:   data,
		Global: true,
	})
}

// BroadcastContainerRegistered sends a global container.registered event.
func (h *EventsHub) BroadcastContainerRegistered(data container.ContainerEventData) {
	h.Broadcast(Event{
		Type:   EventContainerRegistered,
		Data:   data,
		Global: true,
	})
}

// BroadcastContainerRemoved sends a global container.removed event.
func (h *EventsHub) BroadcastContainerRemoved(data container.ContainerEventData) {
	h.Broadcast(Event{
		Type:   EventContainerRemoved,
		Data:   data,
		Global: true,
	})
}

// BroadcastContainerStatusChanged sends a global container.status_changed event.
func (h *EventsHub) BroadcastContainerStatusChanged(data container.ContainerEventData) {
	h.Broadcast(Event{
		Type:   EventContainerStatusChanged,
		Data:   data,
		Global: true,
	})
}

// BroadcastTaskCreated sends a global task.created event.
func (h *EventsHub) BroadcastTaskCreated(data events.TaskEventData) {
	h.Broadcast(Event{
		Type:   EventTaskCreated,
		Data:   data,
		Global: true,
	})
}

// BroadcastTaskUpdated sends a global task.updated event.
func (h *EventsHub) BroadcastTaskUpdated(data events.TaskEventData) {
	h.Broadcast(Event{
		Type:   EventTaskUpdated,
		Data:   data,
		Global: true,
	})
}

// BroadcastTaskDeleted sends a global task.deleted event.
func (h *EventsHub) BroadcastTaskDeleted(data events.TaskEventData) {
	h.Broadcast(Event{
		Type:   EventTaskDeleted,
		Data:   data,
		Global: true,
	})
}

// BroadcastTaskRunCompleted sends a global task.run_completed event.
func (h *EventsHub) BroadcastTaskRunCompleted(data events.TaskRunEventData) {
	h.Broadcast(Event{
		Type:   EventTaskRunCompleted,
		Data:   data,
		Global: true,
	})
}

// BroadcastTicketEvent sends a global ticket event (created or updated).
func (h *EventsHub) BroadcastTicketEvent(eventType, ticketID string) {
	h.Broadcast(Event{
		Type:   eventType,
		Data:   map[string]string{"ticket_id": ticketID},
		Global: true,
	})
}

// BroadcastWorkflowRunStarted sends a global workflow.run_started event.
func (h *EventsHub) BroadcastWorkflowRunStarted(data events.WorkflowRunEventData) {
	h.Broadcast(Event{
		Type:   EventWorkflowRunStarted,
		Data:   data,
		Global: true,
	})
}

// BroadcastWorkflowRunPaused sends a global workflow.run_paused event.
func (h *EventsHub) BroadcastWorkflowRunPaused(data events.WorkflowRunEventData) {
	h.Broadcast(Event{
		Type:   EventWorkflowRunPaused,
		Data:   data,
		Global: true,
	})
}

// BroadcastWorkflowRunCompleted sends a global workflow.run_completed event.
func (h *EventsHub) BroadcastWorkflowRunCompleted(data events.WorkflowRunEventData) {
	h.Broadcast(Event{
		Type:   EventWorkflowRunCompleted,
		Data:   data,
		Global: true,
	})
}

// BroadcastWorkflowNodeStarted sends a global workflow.node_started event.
func (h *EventsHub) BroadcastWorkflowNodeStarted(data events.WorkflowNodeEventData) {
	h.Broadcast(Event{
		Type:   EventWorkflowNodeStarted,
		Data:   data,
		Global: true,
	})
}

// BroadcastWorkflowNodeCompleted sends a global workflow.node_completed event.
func (h *EventsHub) BroadcastWorkflowNodeCompleted(data events.WorkflowNodeEventData) {
	h.Broadcast(Event{
		Type:   EventWorkflowNodeCompleted,
		Data:   data,
		Global: true,
	})
}

// BroadcastGateApprovalRequested sends a gate.approval_requested event to
// every subscriber regardless of their channel filter. Global because the
// electron-main dock-bouncer needs to learn about approvals on any channel
// — without this, an approval requested on a channel the client isn't
// subscribed to never triggers the dock bounce.
func (h *EventsHub) BroadcastGateApprovalRequested(channelID string, data events.GateApprovalEventData) {
	h.Broadcast(Event{
		Type:      EventGateApprovalRequested,
		ChannelID: channelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastGateApprovalResolved sends a gate.approval_resolved event to every
// subscriber. Global because the shutdown-time resolve (from
// MultiManagerResolver.Remove → Manager.Shutdown, see 6640278) typically
// fires AFTER agent.status=completed has already removed the channel from
// the renderer's isRunningMap and its WS subscription set. Channel-scoped
// delivery would drop the event for the very clients that need to clear
// their dock-bouncer entry for that req_id.
func (h *EventsHub) BroadcastGateApprovalResolved(channelID string, data events.GateApprovalResolvedData) {
	h.Broadcast(Event{
		Type:      EventGateApprovalResolved,
		ChannelID: channelID,
		Data:      data,
		Global:    true,
	})
}

// BroadcastQualityEvent sends a generic quality.* event scoped to channelID.
// One broadcaster covers all six quality event types — payload shape varies
// per type and is the handler's responsibility, so a single entry point
// keeps the hub surface small.
func (h *EventsHub) BroadcastQualityEvent(eventType, channelID string, data any) {
	h.Broadcast(Event{
		Type:      eventType,
		ChannelID: channelID,
		Data:      data,
	})
}

// BroadcastChannelPR sends a channel.pr event when a thread's PR/MR CI
// changes. Global so the sidebar can show any thread's CI pill.
func (h *EventsHub) BroadcastChannelPR(data events.PREventData) {
	h.Broadcast(Event{
		Type:      EventChannelPR,
		ChannelID: data.ChannelID,
		Data:      data,
		Global:    true,
	})
}
