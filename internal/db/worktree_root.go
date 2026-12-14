package db

import "context"

// ChannelGetter is the minimal store surface WorktreeRootDirPath needs. Keeping
// it narrow lets callers pass their own store interfaces (or mocks) without
// depending on the full Store.
type ChannelGetter interface {
	GetChannel(ctx context.Context, channelID string) (*Channel, error)
}

// worktreeChainDepth bounds the ancestor walk so a parent-id cycle can't spin
// forever. Real nesting is one or two levels; eight is slack, not a limit.
const worktreeChainDepth = 8

// WorktreeRootDirPath returns the DirPath of the nearest non-worktree ancestor
// for a channel that is (or lives under) a worktree chain, or "" when the
// channel isn't part of one. It handles worktree channels, threads that share a
// worktree's dir without carrying the worktree flag (e.g. a scheduled task's
// thread, or a side chat of one), and arbitrary nesting (a worktree created
// from another worktree).
//
// Callers use it to anchor the config merge chain at the root checkout: a
// worktree's own .loop/config.json is untracked and usually holds nothing but
// extra_dirs, so resolving against the worktree alone silently drops the root
// project's mounts, container image, gates, model, and MCP servers.
//
// Any lookup error is treated as "no parent" rather than a hard failure — the
// callers all degrade to the global config, which is the pre-existing behavior.
func WorktreeRootDirPath(ctx context.Context, store ChannelGetter, ch *Channel) string {
	root := WorktreeRootChannel(ctx, store, ch)
	if root == nil {
		return ""
	}
	return root.DirPath
}

// WorktreeRootChannel returns the nearest non-worktree ancestor channel for a
// channel that is (or lives under) a worktree chain, or nil when the channel
// isn't part of one. See WorktreeRootDirPath for the walk's rationale; callers
// that need more of the root than its path — its session, say — take it here.
func WorktreeRootChannel(ctx context.Context, store ChannelGetter, ch *Channel) *Channel {
	cur := ch
	for range worktreeChainDepth {
		if cur.ParentID == "" {
			return nil
		}
		p, err := store.GetChannel(ctx, cur.ParentID)
		if err != nil || p == nil {
			return nil
		}
		if !p.Worktree {
			if cur.Worktree {
				return p
			}
			// A thread or side chat outside any worktree.
			if p.DirPath != cur.DirPath {
				return nil
			}
			// A thread or side chat sharing its parent's dir, which may
			// itself be a thread under a worktree (a side chat of a
			// worktree's thread): keep climbing.
		}
		cur = p
	}
	return nil
}
