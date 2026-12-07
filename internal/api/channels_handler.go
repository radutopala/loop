package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/githubapi"
	"github.com/radutopala/loop/internal/gitutil"
	"github.com/radutopala/loop/internal/review"
)

const channelsNotConfiguredMsg = "channel creation not configured (discord_guild_id not set or Slack not configured)"

type ensureChannelRequest struct {
	DirPath  string `json:"dir_path"`
	Platform string `json:"platform,omitempty"`
}

type ensureChannelResponse struct {
	ChannelID string `json:"channel_id"`
}

type createChannelRequest struct {
	Name      string `json:"name"`
	AuthorID  string `json:"author_id"`
	ChannelID string `json:"channel_id"`
	Platform  string `json:"platform,omitempty"`
}

type createChannelResponse struct {
	ChannelID string `json:"channel_id"`
}

type channelResponse struct {
	ChannelID string `json:"channel_id"`
	Name      string `json:"name"`
	DirPath   string `json:"dir_path"`
	// DisplayPath is DirPath with the daemon user's home shown as ~.
	DisplayPath      string `json:"display_path"`
	ParentID         string `json:"parent_id"`
	SessionID        string `json:"session_id"`
	Active           bool   `json:"active"`
	ContainerRunning bool   `json:"container_running"`
	AgentRunning     bool   `json:"agent_running"`
	// AgentTaskID is the scheduled task whose run holds the channel while
	// AgentRunning, absent for a run that isn't a task's.
	AgentTaskID int64 `json:"agent_task_id,omitempty"`
	// ReviewRunning is set while a review (or a dedup pass, or the
	// verification step) runs on the channel's review session.
	ReviewRunning bool   `json:"review_running"`
	Branch        string `json:"branch,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Subject       string `json:"subject,omitempty"`
	Upstream      string `json:"upstream,omitempty"`
	Ahead         int    `json:"ahead,omitempty"`
	Behind        int    `json:"behind,omitempty"`
	SyncBase      string `json:"sync_base,omitempty"`
	BaseAhead     int    `json:"base_ahead,omitempty"`
	BaseBehind    int    `json:"base_behind,omitempty"`
	Worktree      bool   `json:"worktree"`
	BaseBranch    string `json:"base_branch,omitempty"`
	RootDirPath   string `json:"root_dir_path,omitempty"` // inside a worktree chain: the checkout it was cut from
	Locked        bool   `json:"locked"`
	DiffAdditions int    `json:"diff_additions,omitempty"`
	DiffDeletions int    `json:"diff_deletions,omitempty"`
	ReviewEnabled bool   `json:"review_enabled"`
	// ReviewMaxIterations is review.max_iterations, the Review panel's
	// starting pass count.
	ReviewMaxIterations int    `json:"review_max_iterations"`
	ModelOverride       string `json:"model_override,omitempty"`
	EffortOverride      string `json:"effort_override,omitempty"`
	// TaskID is the scheduled task whose thread this is, for a task's thread.
	TaskID int64 `json:"task_id,omitempty"`
	// Description says what a thread is for; absent when it has none.
	Description string `json:"description,omitempty"`
	// TicketURL links the channel or thread to its ticket; absent when unset.
	TicketURL string `json:"ticket_url,omitempty"`
	// Tags label the channel or thread for the sidebar's tag: search,
	// sorted; absent without any.
	Tags []string `json:"tags,omitempty"`
	// LastActivityAt is when the channel's newest message was written, or
	// its review session last changed when that's later; the sidebar's
	// Recent section sorts by it. Absent for a channel with neither.
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	// TrustPending is set when the channel's project config has fields
	// waiting for the owner's trust: they don't apply until then.
	TrustPending bool `json:"trust_pending,omitempty"`
	// PluginBadges are the labels plugins show on the row.
	PluginBadges []pluginBadge `json:"plugin_badges,omitempty"`
	// PRAttention is "failed" or "fixing" while the thread's PR/MR CI
	// failure needs the owner or is being fixed, "conflict" for a merge
	// conflict; absent otherwise.
	PRAttention string `json:"pr_attention,omitempty"`
	// UnresolvedThreads counts the PR/MR's unresolved review threads.
	UnresolvedThreads int `json:"unresolved_threads,omitempty"`
	// PRKind ("pr" or "mr"), PRNumber and PRTitle are the thread's PR/MR as
	// the PR watcher last saw it, for the sidebar's search; absent when it
	// hasn't seen one.
	PRKind   string `json:"pr_kind,omitempty"`
	PRNumber int    `json:"pr_number,omitempty"`
	PRTitle  string `json:"pr_title,omitempty"`
	// SavedPR is the PR of the channel's last PR lookup, when that was of
	// the branch checked out now, so the app shows it at once while it
	// looks the PR up again; absent otherwise.
	SavedPR *githubapi.PRInfo `json:"saved_pr,omitempty"`
}

// homeDisplayPath shows dir under home as ~: "/Users/me/dev/x" → "~/dev/x".
func homeDisplayPath(home, dir string) string {
	if home == "" {
		return dir
	}
	if dir == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(dir, home+"/"); ok {
		return "~/" + rest
	}
	return dir
}

func (s *Server) handleEnsureChannel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.channels, channelsNotConfiguredMsg) {
		return
	}

	var req ensureChannelRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	dirPath, err := s.validateChannelDirPath(req.DirPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	channelID, err := s.channels.EnsureChannel(r.Context(), dirPath, req.Platform)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, ensureChannelResponse{ChannelID: channelID}, s.logger)
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.channels, channelsNotConfiguredMsg) {
		return
	}

	var req createChannelRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}

	channelID, err := s.channels.CreateChannel(r.Context(), req.Name, req.AuthorID, req.ChannelID, req.Platform)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusCreated, createChannelResponse{ChannelID: channelID}, s.logger)
}

// channelIndex serves GetChannel from channels a request has already loaded,
// so an ancestor walk over them issues no queries.
type channelIndex map[string]*db.Channel

func (idx channelIndex) GetChannel(_ context.Context, channelID string) (*db.Channel, error) {
	return idx[channelID], nil
}

func (s *Server) handleSearchChannels(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channels, err := s.store.ListChannels(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Get running container channel IDs if a registry is configured.
	var runningIDs map[string]struct{}
	if s.containerRegistry != nil {
		runningIDs = s.containerRegistry.RunningChannelIDs(r.Context())
	}

	// Get channels with active chat agent runs.
	var chatRuns map[string]int64
	if s.activeChatLister != nil {
		chatRuns = s.activeChatLister.ActiveChatRuns()
	}

	// Activity is only for the sidebar's Recent section: without it the list
	// still works, so a failure is logged rather than failing the request.
	activity, err := s.store.ChannelActivity(r.Context())
	if err != nil {
		s.logger.Warn("channel activity lookup failed", "error", err)
	}

	reviews := s.reviewSummaries()
	prFlags := s.prFlags(r.Context())
	savedPRs := s.savedPRs(r.Context())
	badges := s.pluginBadgesByChannel(r.Context())

	// Without a home dir the paths show in full.
	home, _ := s.sys.UserHomeDir()

	query := r.URL.Query().Get("query")
	platformFilter := r.URL.Query().Get("platform")

	// Build a channel-id → channel index once so per-row parent lookups
	// for review-enabled resolution stay in-memory instead of issuing
	// O(N) GetChannel queries against the store.
	byID := make(channelIndex, len(channels))
	for _, ch := range channels {
		byID[ch.ChannelID] = ch
	}

	// Git state comes from the branch poller's per-dir snapshot (computed
	// once per tick, deduped across channels sharing a worktree dir) instead
	// of spawning git subprocesses per channel per request. Dirs the poller
	// hasn't covered yet (fresh channel between ticks, or no poller in tests)
	// are computed inline, once per unique dir within this request.
	gitStates := make(map[string]gitState)
	bases := worktreeBases(channels, s.loopDir)
	gitStateFor := func(dir string) gitState {
		if st, ok := gitStates[dir]; ok {
			return st
		}
		st, ok := gitState{}, false
		if s.branchPoller != nil {
			st, ok = s.branchPoller.Snapshot(dir)
		}
		if !ok {
			st = collectGitState(r.Context(), dir, bases[dir], gitState{})
		}
		gitStates[dir] = st
		return st
	}

	// Trust is per project dir, the one Settings → Project trusts: a
	// worktree chain's root checkout, else the channel's own dir.
	trustPending := make(map[string]bool)
	trustPendingFor := func(dir string) bool {
		pending, ok := trustPending[dir]
		if !ok {
			pending = s.projectTrustPending(dir)
			trustPending[dir] = pending
		}
		return pending
	}

	// Channels sharing a dir share its config, so it's loaded once per
	// dir and parent.
	reviewConfigs := make(map[[2]string]reviewSettings)
	reviewFor := func(dir, parentDir string) reviewSettings {
		key := [2]string{dir, parentDir}
		rs, ok := reviewConfigs[key]
		if !ok {
			rs = s.configs.review(dir, parentDir)
			reviewConfigs[key] = rs
		}
		return rs
	}

	resp := make([]channelResponse, 0, len(channels))
	for _, ch := range channels {
		if platformFilter != "" && string(ch.Platform) != platformFilter {
			continue
		}
		// Hidden threads and side chats are unlisted: the chat shows learn
		// and explain threads in its views, side chats in their own panes.
		if db.IsUnlistedKind(ch.Kind) {
			continue
		}
		if query != "" && !containsFold(ch.Name, query) {
			continue
		}
		_, running := runningIDs[ch.ChannelID]
		runTaskID, runningBot := chatRuns[ch.ChannelID]
		dirPath := channelDir(ch, s.loopDir)
		git := gitStateFor(dirPath)
		parentDirPath := ""
		if ch.Worktree && ch.ParentID != "" {
			if parent := byID[ch.ParentID]; parent != nil {
				parentDirPath = parent.DirPath
			}
		}
		reviewCfg := reviewFor(dirPath, parentDirPath)
		rev := reviews[ch.ChannelID]
		var lastActivity *time.Time
		if at, ok := activity[ch.ChannelID]; ok {
			lastActivity = &at
		}
		if at := rev.UpdatedAt; !at.IsZero() && (lastActivity == nil || at.After(*lastActivity)) {
			lastActivity = &at
		}
		rootDirPath := db.WorktreeRootDirPath(r.Context(), byID, ch)
		trustDir := dirPath
		if rootDirPath != "" {
			trustDir = rootDirPath
		}
		resp = append(resp, channelResponse{
			ChannelID:           ch.ChannelID,
			Name:                ch.Name,
			DirPath:             dirPath,
			DisplayPath:         homeDisplayPath(home, dirPath),
			ParentID:            ch.ParentID,
			SessionID:           ch.SessionID,
			Active:              ch.Active,
			ContainerRunning:    running,
			AgentRunning:        runningBot,
			AgentTaskID:         runTaskID,
			ReviewRunning:       rev.Status == review.StatusReviewing || rev.Status == review.StatusVerifying,
			Branch:              git.Branch,
			Commit:              git.Commit,
			Subject:             git.Subject,
			Upstream:            git.Upstream,
			Ahead:               git.Ahead,
			Behind:              git.Behind,
			SyncBase:            git.SyncBase,
			BaseAhead:           git.BaseAhead,
			BaseBehind:          git.BaseBehind,
			Worktree:            ch.Worktree,
			BaseBranch:          ch.BaseBranch,
			RootDirPath:         rootDirPath,
			Locked:              ch.Locked,
			DiffAdditions:       git.DiffAdditions,
			DiffDeletions:       git.DiffDeletions,
			ReviewEnabled:       reviewCfg.enabled,
			ReviewMaxIterations: reviewCfg.maxIterations,
			ModelOverride:       ch.ModelOverride,
			EffortOverride:      ch.EffortOverride,
			TaskID:              ch.TaskID,
			Description:         ch.Description,
			TicketURL:           ch.TicketURL,
			Tags:                ch.Tags,
			LastActivityAt:      lastActivity,
			TrustPending:        trustPendingFor(trustDir),
			PluginBadges:        badges[ch.ChannelID],
			PRAttention:         prFlags[ch.ChannelID].Attention,
			UnresolvedThreads:   prFlags[ch.ChannelID].UnresolvedThreads,
			PRKind:              prFlags[ch.ChannelID].Kind,
			PRNumber:            prFlags[ch.ChannelID].Number,
			PRTitle:             prFlags[ch.ChannelID].Title,
			SavedPR:             s.savedPR(savedPRs[ch.ChannelID], git.Branch),
		})
	}

	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

// gitBranch returns the current git branch for the given directory, or "".
func gitBranch(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	cmd := gitutil.Command(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel deletion not configured") {
		return
	}

	channelID := r.PathValue("id")

	ch, err := s.store.GetChannel(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ch == nil {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}
	if ch.Locked {
		http.Error(w, ErrChannelLocked.Error(), http.StatusConflict)
		return
	}

	// The threads and hidden (learn and explain) threads go with the
	// channel; note them, and the dirs holding their MCP configs, while they
	// still exist. The channel's own hidden threads are among its threads;
	// the threads' hidden threads are a level further down.
	threadIDs, err := s.store.ListChannelIDsByParentID(r.Context(), channelID)
	if err != nil {
		s.logger.Warn("channel cleanup: listing threads", "channel_id", channelID, "error", err)
	}
	threads := s.lookupThreads(r.Context(), threadIDs)
	var hidden []*db.Channel
	var parentIDs []string
	for _, t := range threads {
		if db.IsHiddenKind(t.Kind) {
			hidden = append(hidden, t)
		} else {
			parentIDs = append(parentIDs, t.ChannelID)
		}
	}
	threadHidden := s.hiddenThreads(r.Context(), parentIDs...)

	// Delete child threads first.
	if err := s.store.DeleteChannelsByParentID(r.Context(), channelID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if err := s.store.DeleteChannel(r.Context(), channelID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// The channel's and its threads' containers go with them; the hidden
	// threads' are removed as they're stopped.
	s.cleanupChannelContainers(r.Context(), channelID)
	for _, id := range threadIDs {
		if !slices.ContainsFunc(hidden, func(h *db.Channel) bool { return h.ChannelID == id }) {
			s.cleanupChannelContainers(r.Context(), id)
		}
	}
	s.stopHiddenThreads(r.Context(), append(hidden, threadHidden...))
	s.sweepLive(r.Context())
	s.removeMCPConfigs(ch, append(append([]*db.Channel{ch}, threads...), threadHidden...))

	w.WriteHeader(http.StatusNoContent)
}

// lookupThreads returns the threads with the given ids, which go with
// their channel. A lookup error only loses a thread's MCP config to remove,
// so it's logged, not returned.
func (s *Server) lookupThreads(ctx context.Context, threadIDs []string) []*db.Channel {
	var threads []*db.Channel
	for _, id := range threadIDs {
		t, err := s.store.GetChannel(ctx, id)
		if err != nil {
			s.logger.Warn("channel cleanup: looking up thread", "thread_id", id, "error", err)
			continue
		}
		if t != nil {
			threads = append(threads, t)
		}
	}
	return threads
}

// hiddenThreads returns the hidden (learn and explain) threads of the given
// channels, which go when those are deleted. A lookup error only loses a
// thread to stop, so it's logged, not returned.
func (s *Server) hiddenThreads(ctx context.Context, channelIDs ...string) []*db.Channel {
	var hidden []*db.Channel
	for _, id := range channelIDs {
		hs, err := s.store.ListHiddenThreads(ctx, id)
		if err != nil {
			s.logger.Warn("channel cleanup: looking up hidden threads", "channel_id", id, "error", err)
			continue
		}
		hidden = append(hidden, hs...)
	}
	return hidden
}

// stopHiddenThreads cancels deleted hidden threads' runs, deletes their
// forked sessions and removes their containers. Their queued passes and
// explanations are rows deleted with them.
func (s *Server) stopHiddenThreads(ctx context.Context, hidden []*db.Channel) {
	for _, h := range hidden {
		if s.runCanceller != nil {
			s.runCanceller.StopHiddenThread(h)
		}
		s.removeAgentContainers(ctx, h.ChannelID)
	}
}

// removeMCPConfigs removes deleted channels' MCP config files, unless
// keep_mcp_configs is set for owner's project. A removal error is logged:
// the channels are gone either way.
func (s *Server) removeMCPConfigs(owner *db.Channel, chs []*db.Channel) {
	if cfg := s.configs.merged(owner.DirPath, ""); cfg != nil && cfg.KeepMCPConfigs {
		return
	}
	for _, c := range chs {
		if err := s.removeMCPConfig(c.DirPath, c.ChannelID); err != nil {
			s.logger.Warn("channel cleanup: removing MCP config", "channel_id", c.ChannelID, "error", err)
		}
	}
}

// removeAgentContainers removes a channel's agent and shell containers;
// its Chrome container is left to the BrowserProvider and its plugin ones
// to the plugin runtime.
func (s *Server) removeAgentContainers(ctx context.Context, channelID string) {
	if s.containerRegistry == nil {
		return
	}
	for _, info := range s.containerRegistry.ListByChannel(channelID) {
		if info.Type == container.ContainerTypeChrome || info.Type == container.ContainerTypePlugin {
			continue // handled separately via BrowserProvider and the plugin runtime
		}
		if err := s.containerRegistry.RemoveContainer(ctx, info.ContainerID); err != nil {
			s.logger.Warn("channel cleanup: container remove failed",
				"channel_id", channelID,
				"container_id", info.ContainerID,
				"error", err,
			)
		}
	}
}

// cleanupChannelContainers cleans up after a deleted channel or thread so
// its containers aren't orphaned: its agent and shell containers are marked
// for removal after the keep-alive, leaving their `docker logs` to read
// meanwhile, its Chrome container and profile volume, which can't go while
// the container is there, are removed now, and its plugin containers are
// removed, keeping their data. Its notifications and badges go too, and
// the question or plan it was parked on, which no one can answer now.
func (s *Server) cleanupChannelContainers(ctx context.Context, channelID string) {
	s.dropChannelNotifications(ctx, channelID)
	if s.askResolver != nil {
		s.askResolver.ClearAskedChannel(channelID)
	}
	if s.planResolver != nil {
		s.planResolver.ClearPlannedChannel(channelID)
	}
	s.prunePluginState(ctx)
	if s.plugins != nil {
		removed, err := s.plugins.RemoveChannel(ctx, channelID)
		if err != nil {
			s.logger.Warn("removing the plugin containers of a deleted channel", "channel_id", channelID, "error", err)
		}
		if removed {
			s.PluginsChanged()
		}
	}
	if s.containerRegistry != nil {
		for _, info := range s.containerRegistry.ListByChannel(channelID) {
			// Chrome is the BrowserProvider's and a plugin's the plugin
			// runtime's; a pending removal is already on its way.
			if info.Type != container.ContainerTypeChrome && info.Type != container.ContainerTypePlugin && info.Status != container.ContainerStatusPendingRemoval {
				s.containerRegistry.ScheduleRemove(info.ContainerID, s.containerKeepAlive)
			}
		}
	}
	if s.browser.dockerProvider != nil {
		containerID, _ := s.browser.dockerProvider.StopBrowser(ctx, channelID)
		if containerID != "" && s.containerRegistry != nil {
			if err := s.containerRegistry.RemoveContainer(ctx, containerID); err != nil {
				s.logger.Warn("channel cleanup: chrome container remove failed",
					"channel_id", channelID,
					"container_id", containerID,
					"error", err,
				)
			}
		}
		// The profile volume is a named one, so container removal leaves it
		// behind by design. Nothing else will ever collect it once the channel
		// is gone, so drop it here.
		if err := s.browser.dockerProvider.RemoveProfile(ctx, channelID); err != nil {
			s.logger.Warn("channel cleanup: chrome profile remove failed",
				"channel_id", channelID,
				"error", err,
			)
		}
	}
}

type setLockedRequest struct {
	Locked bool `json:"locked"`
}

// handleSetChannelLocked toggles the locked flag on a channel or thread.
// Locking guards against accidental UI deletes; an unlock is required before
// the corresponding DELETE endpoint will succeed.
func (s *Server) handleSetChannelLocked(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel locking not configured") {
		return
	}

	channelID := r.PathValue("id")

	var req setLockedRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	ch, err := s.store.GetChannel(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ch == nil {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}

	if err := s.store.UpdateChannelLocked(r.Context(), channelID, req.Locked); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// If this is an imported worktree thread, mirror the lock state into git
	// so `git worktree remove` and external tooling see the same truth.
	if ch.Worktree && ch.DirPath != "" && s.worktreeCreator != nil {
		parentDir := s.resolveWorktreeParentDir(r.Context(), ch)
		if parentDir != "" {
			var gitErr error
			if req.Locked {
				gitErr = s.worktreeCreator.Lock(r.Context(), parentDir, ch.DirPath, "locked from Loop UI")
			} else {
				gitErr = s.worktreeCreator.Unlock(r.Context(), parentDir, ch.DirPath)
			}
			if gitErr != nil {
				s.logger.Warn("git worktree lock/unlock", "channel_id", channelID, "locked", req.Locked, "error", gitErr)
			}
		}
	}

	if s.eventsHub != nil {
		s.eventsHub.BroadcastChannelLocked(channelID, req.Locked)
	}

	w.WriteHeader(http.StatusNoContent)
}

// resolveWorktreeParentDir returns the parent project dir_path for an imported
// worktree thread. Falls back to "" if the parent can't be resolved.
func (s *Server) resolveWorktreeParentDir(ctx context.Context, ch *db.Channel) string {
	if ch.ParentID == "" {
		return ""
	}
	parent, err := s.store.GetChannel(ctx, ch.ParentID)
	if err != nil || parent == nil {
		return ""
	}
	return parent.DirPath
}

type ensureAllChannelsRequest struct {
	DirPath string `json:"dir_path"`
}

func (s *Server) handleEnsureAllChannels(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.channels, channelsNotConfiguredMsg) {
		return
	}

	var req ensureAllChannelsRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	dirPath, err := s.validateChannelDirPath(req.DirPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	results, err := s.channels.EnsureChannelAllPlatforms(r.Context(), dirPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, results, s.logger)
}

// validateChannelDirPath checks a dir_path a channel is about to be bound to:
// it must be an absolute path to an existing directory, and must not equal or
// contain any protected directory — compared both lexically and with symlinks
// resolved, so a link can't smuggle one in. Returns the cleaned path.
func (s *Server) validateChannelDirPath(dirPath string) (string, error) {
	if dirPath == "" {
		return "", fmt.Errorf("dir_path is required")
	}
	if !filepath.IsAbs(dirPath) {
		return "", fmt.Errorf("dir_path must be an absolute path")
	}
	cleaned := filepath.Clean(dirPath)
	info, err := s.sys.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("dir_path %q is not an existing directory", cleaned)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("dir_path %q is not a directory", cleaned)
	}
	realDir := s.realOrClean(cleaned)
	for _, p := range s.protectedDirs {
		protected := filepath.Clean(p)
		if pathWithin(protected, cleaned) || pathWithin(s.realOrClean(protected), realDir) {
			return "", fmt.Errorf("%s can't be a project folder: it contains %s, where Loop keeps its API token and runtime state, "+
				"and a project folder is mounted into agent containers. Pick a folder inside it instead", cleaned, protected)
		}
	}
	return cleaned, nil
}

// realOrClean returns p with symlinks resolved, or p itself when it can't be
// resolved (e.g. it doesn't exist).
func (s *Server) realOrClean(p string) string {
	if real, err := s.sys.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func containsFold(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}

// reviewSummaries indexes the live review sessions by channel. They live in
// the daemon's memory, not in the database, so the channel list asks the
// review store, as it asks the orchestrator about agent runs: a running
// review marks its channel running, and a session's latest change counts as
// the channel's activity, since a review writes no messages.
func (s *Server) reviewSummaries() map[string]review.SessionSummary {
	out := make(map[string]review.SessionSummary)
	if s.review.sessions == nil {
		return out
	}
	for _, sum := range s.review.sessions.List() {
		out[sum.ChannelID] = sum
	}
	return out
}
