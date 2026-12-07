package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/githubapi"
	"github.com/radutopala/loop/internal/gitlabapi"
	"github.com/radutopala/loop/internal/gitutil"
)

// prResponse mirrors githubapi.PRInfo with `present` so the frontend can
// branch on hit/miss without distinguishing nil/{} JSON.
type prResponse struct {
	Present bool              `json:"present"`
	PR      *githubapi.PRInfo `json:"pr,omitempty"`
}

func (s *Server) handleChannelPR(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	ch, err := s.store.GetChannel(r.Context(), channelID)
	if err != nil {
		http.Error(w, "failed to look up channel", http.StatusInternalServerError)
		return
	}
	if ch == nil {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}

	if s.prLookup.client == nil && s.prLookup.gitlab == nil {
		writeHTTPJSON(w, http.StatusOK, prResponse{Present: false}, s.logger)
		return
	}

	dirPath := ch.DirPath
	if dirPath == "" && s.loopDir != "" {
		dirPath = filepath.Join(s.loopDir, ch.ChannelID, "work")
	}
	if dirPath == "" {
		writeHTTPJSON(w, http.StatusOK, prResponse{Present: false}, s.logger)
		return
	}

	branch := gitBranch(r.Context(), dirPath)
	if branch == "" {
		writeHTTPJSON(w, http.StatusOK, prResponse{Present: false}, s.logger)
		return
	}

	// Served from cache unless the caller demands freshness (?fresh=1 — used
	// by the FE right after an agent run completes).
	resp, err := s.channelPR(r.Context(), channelID, dirPath, branch, r.URL.Query().Get("fresh") == "1")
	if err != nil {
		// A missing gh/glab is the most common environmental failure —
		// return present:false instead of 5xx so the UI degrades silently.
		if !errors.Is(err, githubapi.ErrGhNotInstalled) && !errors.Is(err, gitlabapi.ErrGlabNotInstalled) {
			s.logger.Warn("pr lookup failed", "channel_id", channelID, "branch", branch, "err", err)
		}
		writeHTTPJSON(w, http.StatusOK, prResponse{Present: false}, s.logger)
		return
	}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

// channelPR is the PR of branch, checked out in the channel's dir: the cached
// lookup unless fresh, else a new one, cached and saved as the channel's, the
// PR watcher's lookups included, and a PR found is watched. Lookup errors
// are never cached, so transient network failures don't stick.
func (s *Server) channelPR(ctx context.Context, channelID, dir, branch string, fresh bool) (prResponse, error) {
	if !fresh {
		if resp, ok := s.prLookup.get(dir, branch); ok {
			return resp, nil
		}
	}
	pr, err := s.lookupBranchPR(ctx, dir, s.workspace.resolveParentDirPath(ctx, channelID), branch)
	if err != nil {
		return prResponse{}, err
	}
	resp := prResponse{Present: pr != nil, PR: pr}
	s.prLookup.put(dir, branch, resp)
	s.savePR(ctx, channelID, branch, pr)
	if pr != nil && s.prWatch != nil {
		s.prWatch.Watch(channelID)
	}
	return resp, nil
}

// savedPRs is every channel's PR state, its last PR lookup included, by
// channel id; nil when it can't be read, as the channel list does without.
func (s *Server) savedPRs(ctx context.Context) map[string]*db.PRState {
	sts, err := s.store.ListPRStates(ctx)
	if err != nil {
		s.logger.Warn("reading the saved prs failed", "err", err)
		return nil
	}
	out := make(map[string]*db.PRState, len(sts))
	for _, st := range sts {
		out[st.ChannelID] = st
	}
	return out
}

// savedPR is the PR of a channel's last lookup when that was of branch; nil
// when it had none, was of another branch, or can't be read.
func (s *Server) savedPR(st *db.PRState, branch string) *githubapi.PRInfo {
	if st == nil || st.PR == "" || branch == "" || st.Branch != branch {
		return nil
	}
	var pr githubapi.PRInfo
	if err := json.Unmarshal([]byte(st.PR), &pr); err != nil {
		s.logger.Warn("reading the saved pr failed", "channel_id", st.ChannelID, "err", err)
		return nil
	}
	return &pr
}

// savePR saves a lookup of branch's PR, nil without one, for the channel
// list to carry (see savedPR).
func (s *Server) savePR(ctx context.Context, channelID, branch string, pr *githubapi.PRInfo) {
	data := ""
	if pr != nil {
		b, _ := json.Marshal(pr)
		data = string(b)
	}
	if err := s.store.SavePRLookup(ctx, channelID, branch, data); err != nil {
		s.logger.Warn("saving the pr failed", "channel_id", channelID, "err", err)
	}
}

// lookupBranchPR finds branch's PR, or MR when dirPath's origin is a GitLab
// host. A dir without an origin remote has neither, so nothing is run.
func (s *Server) lookupBranchPR(ctx context.Context, dirPath, parentDirPath, branch string) (*githubapi.PRInfo, error) {
	f := s.prForgeFor(ctx, dirPath, parentDirPath)
	switch {
	case f == nil:
		return nil, nil
	case f.gitlab != nil:
		return f.gitlab.LookupMR(ctx, dirPath, f.glabDir, branch)
	}
	return f.github.LookupPR(ctx, dirPath, f.ghUser, branch)
}

// prForge is the CLI serving a dir's PRs: glab, as glabDir's account, for a
// GitLab origin, else gh as ghUser.
type prForge struct {
	gitlab  GitLabLookup
	glabDir string
	github  GitHubLookup
	ghUser  string
}

// name is the forge's name: gitlab or github.
func (f *prForge) name() string {
	if f.gitlab != nil {
		return "gitlab"
	}
	return "github"
}

// prForgeFor picks dirPath's forge from its origin's host; nil when it has
// no origin, or no client serves it.
func (s *Server) prForgeFor(ctx context.Context, dirPath, parentDirPath string) *prForge {
	host := gitRemoteHost(ctx, dirPath)
	if host == "" {
		return nil
	}
	cfg := s.configs.merged(dirPath, parentDirPath)
	glabDir := s.expandHomePath(glabConfigDirOf(cfg))
	if s.prLookup.gitlab != nil && s.prLookup.gitlab.IsGitLabHost(host, glabDir) {
		return &prForge{gitlab: s.prLookup.gitlab, glabDir: glabDir}
	}
	if s.prLookup.client == nil {
		return nil
	}
	return &prForge{github: s.prLookup.client, ghUser: ghUserOf(cfg)}
}

// openPRs lists dirPath's open PRs, or MRs on GitLab, with the forge's name;
// none and "" without a forge.
func (s *Server) openPRs(ctx context.Context, dirPath, parentDirPath string) ([]githubapi.PRInfo, string, error) {
	f := s.prForgeFor(ctx, dirPath, parentDirPath)
	if f == nil {
		return nil, "", nil
	}
	var prs []githubapi.PRInfo
	var err error
	if f.gitlab != nil {
		prs, err = f.gitlab.ListOpenMRs(ctx, dirPath, f.glabDir)
	} else {
		prs, err = f.github.ListOpenPRs(ctx, dirPath, f.ghUser)
	}
	return prs, f.name(), err
}

// checkoutPR checks PR (or MR) number of dirPath's repo out in worktreePath,
// one of its worktrees, on a branch that tracks the PR's head.
func (s *Server) checkoutPR(ctx context.Context, dirPath, parentDirPath, worktreePath string, number int) error {
	f := s.prForgeFor(ctx, dirPath, parentDirPath)
	switch {
	case f == nil:
		return errors.New("no GitHub or GitLab origin to check the PR out from")
	case f.gitlab != nil:
		return f.gitlab.CheckoutMR(ctx, worktreePath, f.glabDir, number)
	}
	return f.github.CheckoutPR(ctx, worktreePath, f.ghUser, number)
}

// openPRsResponse is a repo's open PRs, and its forge (github or gitlab),
// empty when the repo has none to list PRs from.
type openPRsResponse struct {
	PRs   []githubapi.PRInfo `json:"prs"`
	Forge string             `json:"forge,omitempty"`
}

// handleChannelOpenPRs lists the open PRs (MRs on GitLab) of the channel's
// repo, for picking one to check out in a new worktree.
func (s *Server) handleChannelOpenPRs(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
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
	resp := openPRsResponse{PRs: []githubapi.PRInfo{}}
	if ch.DirPath != "" {
		listed, forge, err := s.openPRs(r.Context(), ch.DirPath, s.workspace.resolveParentDirPath(r.Context(), channelID))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp.PRs = append(resp.PRs, listed...)
		resp.Forge = forge
	}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

// gitRemoteHost returns the host of dir's origin remote, or "".
func gitRemoteHost(ctx context.Context, dir string) string {
	out, err := gitutil.Command(ctx, dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return remoteHost(strings.TrimSpace(string(out)))
}

// remoteHost extracts the host from a git remote URL, either a URL
// (https://user@host:port/path, ssh://git@host/path) or scp-like
// (git@host:path). "" when it has none, e.g. a local path.
func remoteHost(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			rest = rest[:j]
		}
		if j := strings.LastIndexByte(rest, '@'); j >= 0 {
			rest = rest[j+1:]
		}
		if h, _, err := net.SplitHostPort(rest); err == nil {
			return h
		}
		return rest
	}
	j := strings.IndexByte(u, ':')
	if j <= 0 || strings.ContainsRune(u[:j], '/') {
		return ""
	}
	h := u[:j]
	if k := strings.LastIndexByte(h, '@'); k >= 0 {
		h = h[k+1:]
	}
	return h
}
