package main

import (
	"context"
	"log/slog"

	"github.com/radutopala/loop/internal/api"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/forge"
	"github.com/radutopala/loop/internal/orchestrator"
	"github.com/radutopala/loop/internal/prwatch"
	"github.com/radutopala/loop/internal/randutil"
)

// startPRWatcher watches the threads' PR/MR CI: failures on an agent's own
// commits go back to it, and armed merges happen once checks pass. A store
// without CI state leaves it off.
func startPRWatcher(ctx context.Context, srv *api.Server, store db.Store, hub *api.EventsHub, msgs api.IncomingMessageHandler, forges map[string]forge.Forge, logger *slog.Logger) {
	cs, ok := store.(prwatch.Store)
	if !ok {
		return
	}
	w := prwatch.New(prDeps(srv, store, cs, hub, msgs, forges, logger))
	srv.SetPRWatcher(w)
	hub.Observe(srv.ObservePR)
	go w.Run(ctx)
}

// prDeps are the PR watcher's dependencies: the server resolves threads'
// PR/MRs and checkouts, fixes go to the agent as messages from
// prwatch.AuthorID and notices are system messages in the thread.
func prDeps(srv *api.Server, store db.Store, cs prwatch.Store, hub *api.EventsHub, msgs api.IncomingMessageHandler, forges map[string]forge.Forge, logger *slog.Logger) prwatch.Deps {
	return prwatch.Deps{
		Resolve: srv.PRTarget,
		Head:    srv.ChannelHead,
		Pull:    srv.PullCheckout,
		Forges:  forges,
		Store:   cs,
		Enqueue: func(ctx context.Context, channelID, content string) string {
			// The message is given its id, so the PR log can link to it:
			// sent with no delay, it's queued as any other.
			msgID := "pr-" + randutil.HexID(16)
			msgs.HandleIncomingMessageDelayed(ctx, channelID, prwatch.AuthorID, msgID, content, "", 0)
			return msgID
		},
		Notice: func(ctx context.Context, channelID, content string) string {
			return orchestrator.StoreSystemNotice(ctx, store, hub, channelID, content)
		},
		ReadPrompt: srv.PREventPrompt,
		PRConfig:   srv.PRConfig,
		Broadcast:  hub.BroadcastChannelPR,
		Logger:     logger,
	}
}
