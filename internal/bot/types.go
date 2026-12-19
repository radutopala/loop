package bot

import (
	"context"
	"time"

	"github.com/radutopala/loop/internal/types"
)

// ApprovalPrompt is the bot-facing payload for a gate approval prompt.
// Kind is a short label ("connect", "execve", "docker-http", ...), Target is
// the human-readable action being approved, Message is the matching rule's
// message (may be empty). Details holds optional structured key/value pairs
// (e.g. image, binds, privileged for a docker create) the bot can render
// alongside Target. The bot implementation renders three buttons whose
// identifiers follow "gate:<ID>:<decision>" where decision is one of
// "once" | "session" | "deny".
type ApprovalPrompt struct {
	ID     string
	Kind   string
	Target string
	// Source identifies the originating process inside the agent container so
	// the renderer can target the right UI surface. "chat" for the chat agent,
	// "terminal:<leafId>" for a specific terminal pane.
	Source  string
	Message string
	Details map[string]string
	// ExpiresAt is the gate's deadline for this prompt; after it the request
	// auto-denies and the card should render as expired.
	ExpiresAt time.Time
}

// ApprovalResolver receives a user's decision on an agentgate approval prompt
// and routes it to the Manager holding the pending request. Typically backed
// by agentgate.MultiManagerResolver so a single bot can dispatch clicks to
// any of the running per-container Managers.
type ApprovalResolver interface {
	Resolve(reqID, decision, actorID string) error
}

// IncomingMessage from the chat platform.
type IncomingMessage struct {
	ChannelID    string
	GuildID      string
	AuthorID     string
	AuthorName   string
	Content      string
	MessageID    string
	Platform     types.Platform
	IsBotMention bool
	IsReplyToBot bool
	HasPrefix    bool
	IsDM         bool
	Timestamp    time.Time
	AuthorRoles  []string // role IDs for permission checking (Discord only)
	Mode         string   // "plan" or "" (default = agent)
	// Priority controls queue ordering when this row competes with others on
	// the same channel. Higher wins; ties broken by id ASC (insertion order).
	// Default 0 — the interrupt path bumps to MaxQueuedPriority+1.
	Priority int
	// Tags are key/value facts about the message, stored with it. See tags.go.
	Tags map[string]string
	// NotBefore is a unix-seconds timestamp before which this message must not
	// run. 0 (the common case) means eligible immediately. Set by the delayed
	// queue_message path to schedule a follow-up turn for later.
	NotBefore int64
	// AddToTurn asks for the message to be written into the turn the
	// channel's live session runs, which answers it in that turn. With no
	// turn running, the message is queued as usual.
	AddToTurn bool
	// FromPerson is set when a person typed the message, as opposed to an
	// agent or another channel sending it.
	FromPerson bool
	// CardID is set when the message is a click on an ask or plan card's
	// button. It names the card, so a click on a card that is no longer
	// open is dropped instead of answering a newer one.
	CardID string
}

// OutgoingMessage to the chat platform.
type OutgoingMessage struct {
	ChannelID        string
	Content          string
	ReplyToMessageID string
}

// Interaction represents a slash command interaction.
type Interaction struct {
	ChannelID   string
	GuildID     string
	CommandName string
	Options     map[string]string
	AuthorID    string         // user who invoked the command
	AuthorRoles []string       // role IDs (Discord only)
	Platform    types.Platform // set by the bot that received the interaction
}

// MessageHandler is a callback for incoming messages.
type MessageHandler = func(ctx context.Context, msg *IncomingMessage)

// InteractionHandler is a callback for slash command interactions.
type InteractionHandler = func(ctx context.Context, i *Interaction)

// ChannelDeleteHandler is a callback for channel/thread deletion events.
type ChannelDeleteHandler = func(ctx context.Context, channelID string, isThread bool)

// ChannelJoinHandler is a callback for when the bot joins a channel.
type ChannelJoinHandler = func(ctx context.Context, channelID string, platform types.Platform)
