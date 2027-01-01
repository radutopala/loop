package orchestrator

import (
	"context"
	"errors"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/types"
)

// --- Streaming tests ---

// TestHandleMessageAgentOverridesReachRunner verifies a channel's per-channel
// model/effort overrides land on the AgentRequest the runner receives.
func (s *OrchestratorSuite) TestHandleMessageAgentOverridesReachRunner() {
	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "hello bot", MessageID: "msg-ovr", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{
		ID: 1, ChannelID: "ch1", Active: true,
		ModelOverride: "claude-opus-4-8", EffortOverride: "high",
	}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		return req.Model == "claude-opus-4-8" && req.Effort == "high"
	})).Return(&agent.AgentResponse{Response: "done", SessionID: "sess-1"}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-1").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	s.orch.HandleMessage(s.ctx, msg)

	s.runner.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingSkipsDuplicate() {
	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello bot",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnTurn == nil {
			return false
		}
		req.OnTurn("Let me check...", agent.TurnRef{})
		req.OnTurn("", agent.TurnRef{}) // empty text should be skipped
		req.OnTurn("Here is the answer.", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "Here is the answer.", // Same as last OnTurn — final skipped
		SessionID: "sess-1",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-1").Return(nil)

	// Both OnTurn calls go to channel with reply-to
	s.bot.On("SendMessage", s.ctx, mock.MatchedBy(func(out *bot.OutgoingMessage) bool {
		return out.ChannelID == "ch1" && out.ReplyToMessageID == "msg1" &&
			(out.Content == "Let me check..." || out.Content == "Here is the answer.")
	})).Return(nil).Twice()

	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	s.orch.HandleMessage(s.ctx, msg)

	// 2 SendMessage (two OnTurn calls), final skipped (duplicate)
	s.bot.AssertNumberOfCalls(s.T(), "SendMessage", 2)
	s.store.AssertExpectations(s.T())
	s.runner.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingSendsFinalWhenDifferent() {
	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnTurn == nil {
			return false
		}
		req.OnTurn("Intermediate turn", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "Final different response",
		SessionID: "sess-2",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-2").Return(nil)

	// OnTurn + final (different) both go to channel with reply-to
	s.bot.On("SendMessage", s.ctx, mock.MatchedBy(func(out *bot.OutgoingMessage) bool {
		return out.ChannelID == "ch1" && out.ReplyToMessageID == "msg1" &&
			(out.Content == "Intermediate turn" || out.Content == "Final different response")
	})).Return(nil).Twice()

	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	s.orch.HandleMessage(s.ctx, msg)

	// 2 SendMessage (1 OnTurn + 1 final)
	s.bot.AssertNumberOfCalls(s.T(), "SendMessage", 2)
	s.store.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingSendErrorIsLogged() {
	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnTurn == nil {
			return false
		}
		req.OnTurn("Streamed turn", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "Streamed turn",
		SessionID: "sess-senderr",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-senderr").Return(nil)

	// Streaming SendMessage fails — should be logged, not fatal
	s.bot.On("SendMessage", s.ctx, mock.MatchedBy(func(out *bot.OutgoingMessage) bool {
		return out.ChannelID == "ch1" && out.Content == "Streamed turn" && out.ReplyToMessageID == "msg1"
	})).Return(errors.New("send failed")).Once()

	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	s.orch.HandleMessage(s.ctx, msg)

	s.bot.AssertNumberOfCalls(s.T(), "SendMessage", 1)
	s.store.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingBroadcastsViaEvents() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnTurn == nil {
			return false
		}
		req.OnTurn("partial response", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "final response",
		SessionID: "sess-1",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-1").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	// Expect event broadcasts: each turn as message.created + final (different) as message.created
	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()

	s.orch.HandleMessage(s.ctx, msg)

	// 3 BroadcastMessageCreated calls: user message, intermediate turn, final response
	eb.AssertNumberOfCalls(s.T(), "BroadcastMessageCreated", 3)
	eb.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingOnToolUseBroadcasts() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.MatchedBy(func(m *db.Message) bool {
		return !m.IsBot || m.ContainerID == "ctr-1"
	})).Return(nil)
	// The run's rows name the container it ran in.
	s.store.On("InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
		return m.ContainerID == "ctr-1"
	})).Return(nil).Once()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil {
			return false
		}
		req.OnContainer("ctr-1")
		req.OnToolUse("toolu_b", "Bash", "go test ./...")
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "done",
		SessionID: "sess-tu",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-tu").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.MatchedBy(func(d events.ToolUseEventData) bool {
		return d.ToolName == "Bash" && d.Input == "go test ./..." && d.ContainerID == "ctr-1"
	})).Once()

	s.orch.HandleMessage(s.ctx, msg)
	s.store.AssertExpectations(s.T())

	eb.AssertCalled(s.T(), "BroadcastToolUse", "ch1", mock.Anything)
	eb.AssertExpectations(s.T())
}

// TestHandleMessageStreamingAskUserQuestion verifies that an
// AskUserQuestion tool-use cancels the run, parks the channel on the ask
// flag, broadcasts a clean `completed` status (not `error`), and skips the
// final response delivery so the ask card lands as the only end-of-turn
// artifact. The user's answer arrives later via /api/channels/{id}/ask/resolve
// as a priority-bumped continuation.
func (s *OrchestratorSuite) TestHandleMessageStreamingAskUserQuestion() {
	cfgStream := s.orch.cfg.Load()
	// Non-zero timeout so the context cancellation we observe is provably
	// from runCancel(), not a 0-duration deadline.
	cfgStream.ContainerTimeout = time.Minute
	s.orch.cfg.Store(cfgStream)
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "ask me", MessageID: "msg-ask", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil).Maybe()

	s.store.On("UpdateSessionID", mock.Anything, "ch1", "sess-fork").Return(nil).Once()

	askInput := `{"questions":[{"question":"Pick one","header":"Choice","options":[{"label":"X"}]}]}`
	var capturedCtx context.Context
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil || req.OnToolResult == nil {
			return false
		}
		// A forked thread's run writes to a new session before saying
		// anything; the park must keep it for the answer to resume.
		req.OnSession("sess-fork")
		req.OnToolUse("toolu_q", "AskUserQuestion", askInput)
		// The permission_prompt deny closes the tool_use; the run is
		// cancelled only once this result has landed (so it persists in the
		// session transcript before teardown).
		req.OnToolResult("toolu_q", "denied: wait for the user", true, nil)
		return true
	})).Run(func(args mock.Arguments) {
		capturedCtx = args.Get(0).(context.Context)
	}).Return((*agent.AgentResponse)(nil), context.Canceled)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Return().Once()
	eb.On("BroadcastToolResult", "ch1", mock.Anything).Return().Once()
	s.bot.On("SendAskCard", mock.Anything, "ch1", "msg-ask", mock.MatchedBy(func(d events.AskUserQuestionEventData) bool {
		return len(d.Questions) == 1 && d.Questions[0].Header == "Choice"
	})).Return(nil).Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "running" && d.MsgID == "msg-ask"
	})).Return().Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "completed" && d.Error == "" && d.MsgID == "msg-ask"
	})).Return().Once()

	s.orch.HandleMessage(s.ctx, msg)

	require.NotNil(s.T(), capturedCtx)
	require.ErrorIs(s.T(), capturedCtx.Err(), context.Canceled)
	s.bot.AssertCalled(s.T(), "SendAskCard", mock.Anything, "ch1", "msg-ask", mock.Anything)
	require.True(s.T(), s.orch.IsChannelAsked("ch1"))
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "ch1", "sess-fork")
	eb.AssertExpectations(s.T())
}

// TestAskUserQuestionBroadcastOrder is a regression test for a FE-side race:
// when agent.status non-running lands BEFORE messages.processed, the FE's
// refetchHead (triggered by status) can fetch /timeline before the
// is_processed=1 DB write is committed and overwrite the optimistic local
// flip with stale rows — leaving the trigger labeled "queued" forever.
// The fix is to broadcast messages.processed FIRST in processClaimedMessage's
// error path, then the deferred agent.status from executeAgentRun.
func (s *OrchestratorSuite) TestAskUserQuestionBroadcastOrder() {
	cfgStream := s.orch.cfg.Load()
	cfgStream.ContainerTimeout = time.Minute
	s.orch.cfg.Store(cfgStream)
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "ask me", MessageID: "msg-ask-order", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	// Recent must contain the trigger row so markTriggerProcessed does NOT
	// early-return (the empty-recent shortcut would skip the very broadcast
	// whose ordering we want to test).
	trigger := &db.Message{ID: 42, ChannelID: "ch1", MsgID: "msg-ask-order", IsTriggered: true}
	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{trigger}, nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{42}).Return(nil)

	askInput := `{"questions":[{"question":"Pick","header":"Choice","options":[{"label":"X"}]}]}`
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil || req.OnToolResult == nil {
			return false
		}
		req.OnToolUse("toolu_q", "AskUserQuestion", askInput)
		req.OnToolResult("toolu_q", "denied: wait for the user", true, nil)
		return true
	})).Return((*agent.AgentResponse)(nil), context.Canceled)

	// Record call order across the two broadcasts we care about.
	var order []string
	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Return().Once()
	eb.On("BroadcastToolResult", "ch1", mock.Anything).Return().Once()
	s.bot.On("SendAskCard", mock.Anything, "ch1", "msg-ask-order", mock.Anything).Return(nil).Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "running"
	})).Run(func(_ mock.Arguments) { order = append(order, "running") }).Return().Once()
	eb.On("BroadcastMessagesProcessed", "ch1", mock.MatchedBy(func(d events.MessagesProcessedData) bool {
		return len(d.MsgIDs) == 1 && d.MsgIDs[0] == "msg-ask-order"
	})).Run(func(_ mock.Arguments) { order = append(order, "processed") }).Return().Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "completed"
	})).Run(func(_ mock.Arguments) { order = append(order, "completed") }).Return().Once()

	s.orch.HandleMessage(s.ctx, msg)

	require.Equal(s.T(), []string{"running", "processed", "completed"}, order,
		"messages.processed must fire BEFORE agent.status non-running so FE refetchHead sees the committed is_processed=1")
	eb.AssertExpectations(s.T())
}

// TestHandleMessageStreamingReadOnlyNoCards checks a read-only run (learn,
// explain) neither parks nor sends a card when the agent calls
// AskUserQuestion or ExitPlanMode: it has neither tool, so the call fails.
func (s *OrchestratorSuite) TestHandleMessageStreamingReadOnlyNoCards() {
	tests := []struct {
		name  string
		tool  string
		input string
	}{
		{name: "ask", tool: "AskUserQuestion", input: `{"questions":[{"question":"Pick one","header":"Choice","options":[{"label":"X"}]}]}`},
		{name: "plan", tool: "ExitPlanMode", input: `{"plan":"# Plan"}`},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			eb := new(MockEventBroadcaster)
			s.orch.SetEventBroadcaster(eb)

			msg := &bot.IncomingMessage{
				ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
				Content: "ask me", MessageID: "msg-ro", IsBotMention: true, Timestamp: time.Now().UTC(),
			}
			s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
			s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
			s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
			s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
			s.store.On("UpdateSessionID", mock.Anything, "ch1", mock.Anything).Return(nil).Maybe()
			s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
			s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)
			s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil).Maybe()
			s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
				req.ReadOnly = true
				req.OnToolUse("toolu_1", tc.tool, tc.input)
				req.OnToolResult("toolu_1", "No such tool available", true, nil)
				return true
			})).Return(&agent.AgentResponse{Response: "done"}, nil)
			s.bot.On("SendMessage", mock.Anything, mock.Anything).Return(nil).Maybe()
			eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return().Maybe()
			eb.On("BroadcastToolUse", "ch1", mock.Anything).Return().Once()
			eb.On("BroadcastToolResult", "ch1", mock.Anything).Return().Once()
			eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()

			s.orch.HandleMessage(s.ctx, msg)

			s.bot.AssertNotCalled(s.T(), "SendAskCard", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			s.bot.AssertNotCalled(s.T(), "SendPlanCard", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			s.store.AssertNotCalled(s.T(), "UpsertPausedChannel", mock.Anything, mock.Anything)
			require.False(s.T(), s.orch.IsChannelAsked("ch1"))
			require.False(s.T(), s.orch.IsChannelPlanned("ch1"))
		})
	}
}

func (s *OrchestratorSuite) TestHandleMessageStreamingExitPlanMode() {
	cfgStream := s.orch.cfg.Load()
	// Non-zero timeout so a context cancellation we observe is provably from
	// runCancel(), not from a 0-duration deadline.
	cfgStream.ContainerTimeout = time.Minute
	s.orch.cfg.Store(cfgStream)
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	// User picked the plan pill (Mode="plan") → req.PlanMode=true. The
	// permission_prompt tool denies ExitPlanMode (so the native tool can't
	// self-resolve as "approved"); the orchestrator cancels the run when the
	// deny tool_result lands — after it is persisted in the session — so the
	// plan card is the end-of-turn artifact and the run ends as a clean
	// `completed`, not `error`.
	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "plan it", MessageID: "msg-plan", Mode: "plan", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	exitInput := `{"plan":"# Plan\nStep 1","planFilePath":"/tmp/p.md"}`
	var capturedCtx context.Context
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil || req.OnToolResult == nil || !req.PlanMode {
			return false
		}
		req.OnToolUse("toolu_p", "ExitPlanMode", exitInput)
		req.OnToolResult("toolu_p", "denied: plan under review", true, nil)
		return true
	})).Run(func(args mock.Arguments) {
		capturedCtx = args.Get(0).(context.Context)
	}).Return((*agent.AgentResponse)(nil), context.Canceled)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Once()
	eb.On("BroadcastToolResult", "ch1", mock.Anything).Return().Once()
	s.bot.On("SendPlanCard", mock.Anything, "ch1", "msg-plan", mock.MatchedBy(func(d events.ExitPlanModeEventData) bool {
		return d.Plan == "# Plan\nStep 1"
	})).Return(nil).Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "running" && d.MsgID == "msg-plan"
	})).Return().Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "completed" && d.Error == "" && d.MsgID == "msg-plan"
	})).Return().Once()

	s.orch.HandleMessage(s.ctx, msg)

	require.NotNil(s.T(), capturedCtx)
	require.ErrorIs(s.T(), capturedCtx.Err(), context.Canceled)
	s.bot.AssertCalled(s.T(), "SendPlanCard", mock.Anything, "ch1", "msg-plan", mock.Anything)
	// ExitPlanMode parks the channel so the drain holds queued rows
	// until the user clicks approve / reject / deny.
	require.True(s.T(), s.orch.IsChannelPlanned("ch1"))
	// No error broadcast — the cancellation is a clean end-of-turn.
	eb.AssertNotCalled(s.T(), "BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "error"
	}))
	eb.AssertExpectations(s.T())
}

// TestHandleMessageStreamingExitPlanModeSelfInitiated covers scenario 2:
// the user did NOT pick the plan pill (Mode unset), so req.PlanMode=false.
// The agent volunteers EnterPlanMode → ExitPlanMode mid-turn under
// --dangerously-skip-permissions. The orchestrator must cancel the run on
// ExitPlanMode so subsequent tools don't execute past the implicit gate,
// broadcast a clean `completed` status (not `error`), and skip the
// "Run stopped." chat message that the manual stop-button path emits.
func (s *OrchestratorSuite) TestHandleMessageStreamingExitPlanModeSelfInitiated() {
	cfgStream := s.orch.cfg.Load()
	// Non-zero timeout so a context cancellation we observe in the captured
	// context is provably from runCancel(), not from a 0-duration deadline.
	cfgStream.ContainerTimeout = time.Minute
	s.orch.cfg.Store(cfgStream)
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "do stuff", MessageID: "msg-self-plan", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)
	// A failed save is only logged; the plan card still stands.
	s.store.On("UpdateSessionID", mock.Anything, "ch1", "sess-plan").Return(errors.New("db locked")).Once()

	exitInput := `{"plan":"# Plan\nStep 1","planFilePath":"/tmp/p.md"}`
	// Capture the run context so we can assert it was cancelled.
	var capturedCtx context.Context
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil || req.OnToolResult == nil || req.PlanMode {
			return false
		}
		req.OnSession("sess-plan")
		req.OnToolUse("toolu_p", "ExitPlanMode", exitInput)
		req.OnToolResult("toolu_p", "denied: plan under review", true, nil)
		return true
	})).Run(func(args mock.Arguments) {
		capturedCtx = args.Get(0).(context.Context)
	}).Return((*agent.AgentResponse)(nil), context.Canceled)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Return().Once()
	eb.On("BroadcastToolResult", "ch1", mock.Anything).Return().Once()
	s.bot.On("SendPlanCard", mock.Anything, "ch1", "msg-self-plan", mock.MatchedBy(func(d events.ExitPlanModeEventData) bool {
		return d.Plan == "# Plan\nStep 1"
	})).Return(nil).Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "running" && d.MsgID == "msg-self-plan"
	})).Return().Once()
	eb.On("BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "completed" && d.Error == "" && d.MsgID == "msg-self-plan"
	})).Return().Once()

	s.orch.HandleMessage(s.ctx, msg)

	require.NotNil(s.T(), capturedCtx)
	require.ErrorIs(s.T(), capturedCtx.Err(), context.Canceled)
	s.bot.AssertCalled(s.T(), "SendPlanCard", mock.Anything, "ch1", "msg-self-plan", mock.Anything)
	// Same pause flag as scenario 1 — the drain must hold queued messages
	// regardless of whether the agent halted naturally or was cancelled.
	require.True(s.T(), s.orch.IsChannelPlanned("ch1"))
	s.store.AssertCalled(s.T(), "UpdateSessionID", mock.Anything, "ch1", "sess-plan")
	// No "Run stopped." message — the plan card itself is the UI artifact.
	s.bot.AssertNotCalled(s.T(), "SendMessage", mock.Anything, mock.MatchedBy(func(out *bot.OutgoingMessage) bool {
		return out != nil && out.Content == "Run stopped."
	}))
	// No error broadcast — we treat the cancellation as a clean end-of-turn.
	eb.AssertNotCalled(s.T(), "BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "error"
	}))
	eb.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingTaskCreate() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "do tasks", MessageID: "msg-task", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	taskInput := `{"subject":"Fix bug","activeForm":"Fixing bug","description":""}`
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil || req.OnToolResult == nil {
			return false
		}
		req.OnToolUse("toolu_t", "TaskCreate", taskInput)
		req.OnToolResult("toolu_t", "Task #1 created successfully: Fix bug", false, nil)
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{Response: "done", SessionID: "sess-task"}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-task").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Once()
	eb.On("BroadcastToolResult", "ch1", mock.Anything).Once()
	eb.On("BroadcastAgentTasks", "ch1", mock.MatchedBy(func(d events.AgentTasksEventData) bool {
		return len(d.Tasks) == 1 && d.Tasks[0].Subject == "Fix bug" && d.Tasks[0].ID == "1"
	})).Once()

	s.orch.HandleMessage(s.ctx, msg)

	eb.AssertCalled(s.T(), "BroadcastAgentTasks", "ch1", mock.Anything)
	eb.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingTaskUpdate() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	// Seed the registry so applyUpdate finds the task.
	_, _ = s.orch.tasks.applyCreate("ch1",
		`{"subject":"Fix bug","activeForm":"Fixing bug"}`,
		"Task #1 created successfully: Fix bug",
	)

	msg := &bot.IncomingMessage{
		ChannelID: "ch1", GuildID: "g1", AuthorID: "user1", AuthorName: "Alice",
		Content: "do tasks", MessageID: "msg-upd", IsBotMention: true, Timestamp: time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	updateInput := `{"taskId":"1","status":"in_progress"}`
	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnToolUse == nil {
			return false
		}
		req.OnToolUse("toolu_u", "TaskUpdate", updateInput)
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{Response: "done", SessionID: "sess-upd"}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-upd").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastToolUse", "ch1", mock.Anything).Once()
	eb.On("BroadcastAgentTasks", "ch1", mock.MatchedBy(func(d events.AgentTasksEventData) bool {
		return len(d.Tasks) == 1 && d.Tasks[0].Status == "in_progress"
	})).Once()

	s.orch.HandleMessage(s.ctx, msg)

	eb.AssertCalled(s.T(), "BroadcastAgentTasks", "ch1", mock.Anything)
	eb.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingOnActivityBroadcasts() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnActivity == nil {
			return false
		}
		req.OnActivity("model", "claude-opus-4-6")
		req.OnActivity("subagent_started", "Deep analysis")
		req.OnBackgroundTasks([]agent.BackgroundTask{{ID: "b1", Description: "watch CI"}})
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:   "done",
		SessionID:  "sess-act",
		DurationMs: 5000,
		NumTurns:   2,
		StopReason: "end_turn",
		Model:      "claude-opus-4-6",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-act").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentActivity", "ch1", mock.MatchedBy(func(d events.AgentActivityEventData) bool {
		return d.Activity == "model" && d.Model == "claude-opus-4-6"
	})).Once()
	eb.On("BroadcastAgentActivity", "ch1", mock.MatchedBy(func(d events.AgentActivityEventData) bool {
		return d.Activity == "subagent_started" && d.Description == "Deep analysis"
	})).Once()
	eb.On("BroadcastAgentActivity", "ch1", mock.MatchedBy(func(d events.AgentActivityEventData) bool {
		return d.Activity == "background_tasks" && d.Description == "1 background task: watch CI" &&
			len(d.Tasks) == 1 && d.Tasks[0].ID == "b1"
	})).Once()

	s.orch.HandleMessage(s.ctx, msg)

	eb.AssertNumberOfCalls(s.T(), "BroadcastAgentActivity", 3)
	// Verify completed status includes result metadata
	eb.AssertCalled(s.T(), "BroadcastAgentStatus", "ch1", mock.MatchedBy(func(d events.AgentStatusEventData) bool {
		return d.Status == "completed" && d.DurationMs == 5000 && d.NumTurns == 2 && d.StopReason == "end_turn" && d.Model == "claude-opus-4-6"
	}))
	eb.AssertExpectations(s.T())
}

// TestHandleMessageStreamingOnCompactingPersistsRow asserts that a "compacting"
// activity event writes a kind=compacting row via InsertAgentEvent so the
// marker survives run completion / page reload, in addition to the normal
// BroadcastAgentActivity for live subscribers.
func (s *OrchestratorSuite) TestHandleMessageStreamingOnCompactingPersistsRow() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)

	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 7, ChannelID: "ch1", Active: true}, nil)
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	// The compacting row must be inserted with chat_id=7 (the channel's chat id)
	// and Kind=compacting. No tool/text fields are set.
	s.store.On("InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
		return m.ChatID == 7 && m.ChannelID == "ch1" && m.Kind == db.MessageKindCompacting
	})).Return(nil).Once()

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnActivity == nil {
			return false
		}
		req.OnActivity("compacting", "")
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:  "done",
		SessionID: "sess-cmp",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-cmp").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentActivity", "ch1", mock.MatchedBy(func(d events.AgentActivityEventData) bool {
		return d.Activity == "compacting"
	})).Once()

	s.orch.HandleMessage(s.ctx, msg)

	s.store.AssertCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
		return m.Kind == db.MessageKindCompacting
	}))
	eb.AssertExpectations(s.T())
}

func (s *OrchestratorSuite) TestHandleMessageStreamingOnThinkingAndToolResultBroadcasts() {
	eb := new(MockEventBroadcaster)
	s.orch.SetEventBroadcaster(eb)
	images := new(mockToolImages)
	images.On("Save", "ch1", "c2hvdA==").Return("shot.png", nil).Once()
	s.orch.SetToolImages(images)

	msg := &bot.IncomingMessage{
		ChannelID:    "ch1",
		GuildID:      "g1",
		AuthorID:     "user1",
		AuthorName:   "Alice",
		Content:      "hello",
		MessageID:    "msg1",
		IsBotMention: true,
		Timestamp:    time.Now().UTC(),
	}

	s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
	s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil)
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true}, nil).Maybe()
	s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("InsertAgentEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.store.On("UpsertPausedChannel", mock.Anything, mock.Anything).Return(nil).Maybe()
	s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
	s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

	s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
		if req.OnThinking == nil || req.OnToolResult == nil {
			return false
		}
		req.OnThinking("planning a step")
		req.OnToolResult("toolu_q", "ok-output", false, []string{"c2hvdA=="})
		req.OnToolResult("toolu_e", "boom", true, nil)
		req.OnTurn("done", agent.TurnRef{})
		return true
	})).Return(&agent.AgentResponse{
		Response:   "done",
		SessionID:  "sess-tk",
		DurationMs: 1000,
		NumTurns:   1,
		StopReason: "end_turn",
		Model:      "claude-opus-4-6",
	}, nil)

	s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-tk").Return(nil)
	s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
	s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

	eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
	eb.On("BroadcastAgentThinking", "ch1", events.AgentThinkingEventData{Text: "planning a step"}).Once()
	eb.On("BroadcastToolResult", "ch1", events.ToolResultEventData{ToolUseID: "toolu_q", Output: "ok-output", Images: []string{"shot.png"}}).Once()
	eb.On("BroadcastToolResult", "ch1", events.ToolResultEventData{ToolUseID: "toolu_e", Output: "boom", IsError: true}).Once()

	s.orch.HandleMessage(s.ctx, msg)

	images.AssertExpectations(s.T())
	s.store.AssertCalled(s.T(), "InsertAgentEvent", mock.Anything, mock.MatchedBy(func(m *db.Message) bool {
		return m.ToolUseID == "toolu_q" && m.Tags[db.TagImages] == "shot.png"
	}))
	eb.AssertNumberOfCalls(s.T(), "BroadcastAgentThinking", 1)
	eb.AssertNumberOfCalls(s.T(), "BroadcastToolResult", 2)
	eb.AssertExpectations(s.T())
}

// Only an app chat asks the agent for a predicted next prompt, and the
// prediction is broadcast to the channel's composer.
func (s *OrchestratorSuite) TestHandleMessageStreamingPromptSuggestion() {
	tests := []struct {
		name     string
		platform types.Platform
		want     bool
	}{
		{name: "app chat", platform: types.PlatformLocal, want: true},
		{name: "discord channel", platform: types.PlatformDiscord},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			eb := new(MockEventBroadcaster)
			s.orch.SetEventBroadcaster(eb)

			msg := &bot.IncomingMessage{
				ChannelID:    "ch1",
				AuthorID:     "user1",
				AuthorName:   "Alice",
				Content:      "hello",
				MessageID:    "msg1",
				IsBotMention: true,
				Timestamp:    time.Now().UTC(),
			}

			s.store.On("IsChannelActive", s.ctx, "ch1").Return(true, nil)
			s.store.On("GetChannel", s.ctx, "ch1").Return(&db.Channel{ID: 1, ChannelID: "ch1", Active: true, Platform: tt.platform}, nil)
			s.store.On("InsertMessage", s.ctx, mock.Anything).Return(nil)
			s.bot.On("SendTyping", mock.Anything, "ch1").Return(nil).Maybe()
			s.store.On("GetRecentMessages", s.ctx, "ch1", 50).Return([]*db.Message{}, nil)

			s.runner.On("Run", mock.Anything, mock.MatchedBy(func(req *agent.AgentRequest) bool {
				if (req.OnSuggestion != nil) != tt.want {
					return false
				}
				req.OnTurn("done", agent.TurnRef{})
				if req.OnSuggestion != nil {
					req.OnSuggestion("run the tests")
				}
				return true
			})).Return(&agent.AgentResponse{Response: "done", SessionID: "sess-sug"}, nil)

			s.store.On("UpdateSessionID", s.ctx, "ch1", "sess-sug").Return(nil)
			s.bot.On("SendMessage", s.ctx, mock.Anything).Return(nil)
			s.store.On("MarkMessagesProcessed", s.ctx, []int64{}).Return(nil)

			eb.On("BroadcastMessageCreated", "ch1", mock.Anything).Return()
			eb.On("BroadcastAgentStatus", "ch1", mock.Anything).Return()
			if tt.want {
				eb.On("BroadcastPromptSuggestion", "ch1", events.PromptSuggestionEventData{Suggestion: "run the tests"}).Once()
			}

			s.orch.HandleMessage(s.ctx, msg)

			s.runner.AssertExpectations(s.T())
			eb.AssertExpectations(s.T())
			if !tt.want {
				eb.AssertNotCalled(s.T(), "BroadcastPromptSuggestion", mock.Anything, mock.Anything)
			}
		})
	}
}
