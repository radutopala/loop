package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
	"github.com/radutopala/loop/internal/githubapi"
	"github.com/radutopala/loop/internal/gitlabapi"
	"github.com/radutopala/loop/internal/gitutil"
	"github.com/radutopala/loop/internal/prwatch"
)

const prNotConfiguredMsg = "PR watching not configured"

// PRWatcher watches each thread's PR/MR CI, sends failures on the agent's
// own commits back to it and merges what the owner armed. Satisfied by
// *prwatch.Watcher.
type PRWatcher interface {
	Watch(channelID string)
	Status(ctx context.Context, channelID string) *events.PREventData
	Flags(ctx context.Context) (map[string]events.PRFlags, error)
	SetEvent(ctx context.Context, channelID, event string, on *bool) error
	FixNow(ctx context.Context, channelID string) error
	Rerun(ctx context.Context, channelID string) error
	Log(ctx context.Context, channelID, checkID string) (string, error)
	Arm(ctx context.Context, channelID, method string) error
	CancelMerge(ctx context.Context, channelID string) error
	MergeNow(ctx context.Context, channelID, method string) error
	AgentStatus(channelID string, d events.AgentStatusEventData)
	ChannelUpdated(d events.ChannelUpdatedData)
}

// SetPRWatcher wires the PR watcher behind the channel PR status endpoints.
func (s *Server) SetPRWatcher(w PRWatcher) {
	s.prWatch = w
}

// ObservePR hands the PR watcher the events it follows: agent runs and
// checkout changes. Registered with EventsHub.Observe; it doesn't block.
func (s *Server) ObservePR(evt Event) {
	if s.prWatch == nil {
		return
	}
	switch d := evt.Data.(type) {
	case events.AgentStatusEventData:
		s.prWatch.AgentStatus(evt.ChannelID, d)
	case events.ChannelUpdatedData:
		s.prWatch.ChannelUpdated(d)
	}
}

// PRTarget resolves the channel's PR/MR for the PR watcher, with the
// channel's ci config: nil when its branch has none.
func (s *Server) PRTarget(ctx context.Context, channelID string) (*prwatch.Target, error) {
	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil || ch == nil {
		return nil, err
	}
	dir := channelDir(ch, s.loopDir)
	branch := gitBranch(ctx, dir)
	if branch == "" {
		return nil, nil
	}
	parent := s.workspace.resolveParentDirPath(ctx, channelID)
	resp, err := s.channelPR(ctx, channelID, dir, branch, false)
	if errors.Is(err, githubapi.ErrGhNotInstalled) || errors.Is(err, gitlabapi.ErrGlabNotInstalled) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resp.PR == nil {
		return nil, nil
	}
	cfg := s.configs.merged(dir, parent)
	t := &prwatch.Target{
		Kind:   forge.KindPR,
		Ref:    forge.Ref{Dir: dir, Account: ghUserOf(cfg), Number: resp.PR.Number, URL: resp.PR.URL},
		URL:    resp.PR.URL,
		Title:  resp.PR.Title,
		Branch: branch,
		PR:     config.DefaultPRConfig(),
	}
	if resp.PR.Kind == forge.KindMR {
		t.Kind = forge.KindMR
		t.Ref.Account = s.expandHomePath(glabConfigDirOf(cfg))
	}
	if cfg != nil {
		t.PR = cfg.PR
	}
	return t, nil
}

// PRConfig returns the PR config of the channel's workspace, as its config
// layers set it: false when the channel or the global config can't be read.
func (s *Server) PRConfig(ctx context.Context, channelID string) (config.PRConfig, bool) {
	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil || ch == nil {
		return config.PRConfig{}, false
	}
	cfg := s.configs.merged(channelDir(ch, s.loopDir), s.workspace.resolveParentDirPath(ctx, channelID))
	if cfg == nil {
		return config.PRConfig{}, false
	}
	return cfg.PR, true
}

// PREventPrompt returns the PR event's own text: its prompt, or the file
// its prompt_path names under pr-events/, the project's .loop/pr-events/
// first when the project set it; and that file's path.
func (s *Server) PREventPrompt(event string, c config.PREventConfig) (text, file string, err error) {
	rf := s.readFile
	if rf == nil {
		rf = os.ReadFile
	}
	return c.ResolvePrompt(event, s.loopDir, rf)
}

// ChannelHead returns the commit the channel's checkout is on, or "".
func (s *Server) ChannelHead(ctx context.Context, channelID string) string {
	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil || ch == nil {
		return ""
	}
	dir := channelDir(ch, s.loopDir)
	if dir == "" {
		return ""
	}
	out, err := gitutil.Command(ctx, dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// PullCheckout moves the channel's checkout from commit from to commit to,
// fetched from its branch's remote: a head the forge made, such as Loop's
// update of the branch with its base. Uncommitted changes are kept, and
// it fails rather than lose one; it fails too when the checkout is no
// longer at from.
func (s *Server) PullCheckout(ctx context.Context, channelID, from, to string) error {
	ch, err := s.store.GetChannel(ctx, channelID)
	if err != nil {
		return err
	}
	if ch == nil {
		return errors.New("no such channel")
	}
	dir := channelDir(ch, s.loopDir)
	branch := gitBranch(ctx, dir)
	if branch == "" || branch == "HEAD" {
		return errors.New("the checkout is on no branch")
	}
	if head := s.ChannelHead(ctx, channelID); head != from {
		return fmt.Errorf("the checkout moved to %s", head)
	}
	remote := "origin"
	if out, err := gitutil.Command(ctx, dir, "config", "branch."+branch+".remote").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		remote = strings.TrimSpace(string(out))
	}
	steps := [][]string{
		{"fetch", "--quiet", remote, "refs/heads/" + branch},
		{"rev-parse", "--verify", "--quiet", to + "^{commit}"},
		{"reset", "--keep", to},
	}
	for _, args := range steps {
		if out, err := gitutil.Command(ctx, dir, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// prStatusResponse is GET /api/channels/{id}/pr/status: the status of the channel's
// PR/MR, absent when its branch has none.
type prStatusResponse struct {
	Present bool                `json:"present"`
	PR      *events.PREventData `json:"pr,omitempty"`
}

// prLogResponse is GET /api/channels/{id}/pr/log: the tail of a failed
// check's log.
type prLogResponse struct {
	Log string `json:"log"`
}

type prEventRequest struct {
	// Enabled overrides the config's pr.events.<event>.enabled for the
	// thread; null goes back to the config's.
	Enabled *bool `json:"enabled"`
}

type prMergeRequest struct {
	// WhenReady arms "merge when ready" rather than merging now.
	WhenReady bool `json:"when_ready"`
	// Method is squash, merge or rebase; empty picks ci.merge_method, else
	// the first the repo allows.
	Method string `json:"method,omitempty"`
}

// handleChannelPRStatus serves GET /api/channels/{id}/pr/status.
func (s *Server) handleChannelPRStatus(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	d := s.prWatch.Status(r.Context(), r.PathValue("id"))
	writeHTTPJSON(w, http.StatusOK, prStatusResponse{Present: d != nil, PR: d}, s.logger)
}

// handleChannelPRFix serves POST /api/channels/{id}/pr/fix: the current
// failure goes to the thread's agent now.
func (s *Server) handleChannelPRFix(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	s.prResult(w, s.prWatch.FixNow(r.Context(), r.PathValue("id")))
}

// handleChannelPRRerun serves POST /api/channels/{id}/pr/rerun: the
// PR/MR's failed checks run again.
func (s *Server) handleChannelPRRerun(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	s.prResult(w, s.prWatch.Rerun(r.Context(), r.PathValue("id")))
}

// handleChannelPRLog serves GET /api/channels/{id}/pr/log?check=<id>.
func (s *Server) handleChannelPRLog(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	log, err := s.prWatch.Log(r.Context(), r.PathValue("id"), r.URL.Query().Get("check"))
	if err != nil {
		s.prResult(w, err)
		return
	}
	writeHTTPJSON(w, http.StatusOK, prLogResponse{Log: log}, s.logger)
}

// handleChannelPRHistory serves GET /api/channels/{id}/pr/history?number=<n>:
// what Loop did on the thread's PR/MR, newest first, each with the row id
// of the chat message it posted while that message is still there.
func (s *Server) handleChannelPRHistory(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.URL.Query().Get("number"))
	if err != nil {
		http.Error(w, "number must be the PR/MR number", http.StatusBadRequest)
		return
	}
	entries, err := s.store.ListPRLog(r.Context(), r.PathValue("id"), number)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeHTTPJSON(w, http.StatusOK, entries, s.logger)
}

// handleChannelPREvent serves PUT /api/channels/{id}/pr/events/{event}.
func (s *Server) handleChannelPREvent(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	var req prEventRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.prResult(w, s.prWatch.SetEvent(r.Context(), r.PathValue("id"), r.PathValue("event"), req.Enabled))
}

// handlePRMerge serves POST /api/channels/{id}/pr/merge: merges the PR/MR
// now, or arms "merge when ready".
func (s *Server) handlePRMerge(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	var req prMergeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.WhenReady {
		s.prResult(w, s.prWatch.Arm(r.Context(), r.PathValue("id"), req.Method))
		return
	}
	s.prResult(w, s.prWatch.MergeNow(r.Context(), r.PathValue("id"), req.Method))
}

// handlePRMergeCancel serves DELETE /api/channels/{id}/pr/merge: disarms
// "merge when ready".
func (s *Server) handlePRMergeCancel(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.prWatch, prNotConfiguredMsg) {
		return
	}
	s.prResult(w, s.prWatch.CancelMerge(r.Context(), r.PathValue("id")))
}

// prResult answers a CI action: 204 when done, 404 without a PR/MR or the
// failed check, 409 without a conflict or failure to fix, else 502 with
// the forge's error.
func (s *Server) prResult(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, prwatch.ErrNoPR), errors.Is(err, prwatch.ErrNoCheck), errors.Is(err, prwatch.ErrUnknownEvent):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, prwatch.ErrNoFailure), errors.Is(err, prwatch.ErrNothingToFix):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// prFlags returns what each thread's pills show of its PR/MR for the channel
// list; nil without a watcher or when it can't be read.
func (s *Server) prFlags(ctx context.Context) map[string]events.PRFlags {
	if s.prWatch == nil {
		return nil
	}
	fl, err := s.prWatch.Flags(ctx)
	if err != nil {
		s.logger.Warn("ci flags lookup failed", "error", err)
	}
	return fl
}
