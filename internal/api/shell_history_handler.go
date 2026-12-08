package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/shellhistory"
	"github.com/radutopala/loop/internal/terminal"
)

// handleShellHistorySync stores a shell's command and returns the commands
// the channel's other shells ran since its last sync, so each shell's ↑
// reaches what was just typed in another.
func (s *Server) handleShellHistorySync(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "shell history not configured") {
		return
	}
	var req shellhistory.SyncRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var hist config.ShellHistoryConfig
	if cfg := s.configs.merged("", ""); cfg != nil {
		hist = cfg.ShellHistory
	}
	if !hist.DockerOn() && !hist.HostOn() {
		http.Error(w, "shell history is off", http.StatusNotFound)
		return
	}
	if req.Session == "" {
		http.Error(w, "session is required", http.StatusBadRequest)
		return
	}

	channelID, target, code, msg := s.shellHistoryOwner(r, req)
	if msg != "" {
		http.Error(w, msg, code)
		return
	}
	// A shell opened before its kind was turned off keeps the history it
	// loaded, and stops syncing.
	if !shellHistoryOn(hist, target) {
		http.Error(w, "shell history is off for "+target+" shells", http.StatusNotFound)
		return
	}
	size := hist.Size

	ctx := r.Context()
	last := req.After
	if cmd := strings.TrimRight(req.Add, "\n"); strings.TrimSpace(cmd) != "" {
		id, err := s.store.AddShellHistory(ctx, channelID, target, req.Session, cmd, size)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		last = max(last, id)
	}
	entries, err := s.store.ListShellHistory(ctx, channelID, shellHistoryTargets(hist, target), req.Session, req.After, size)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp := shellhistory.SyncResponse{Last: last, Size: size, Commands: make([]string, 0, len(entries))}
	for _, e := range entries {
		resp.Commands = append(resp.Commands, e.Command)
		resp.Last = max(resp.Last, e.ID)
	}
	writeJSON(w, resp)
}

// shellHistoryOwner returns the main channel and target whose history r
// syncs. An agent token may sync only from a Docker shell container, its
// own channel's Docker history: the chat agent's container can't read what
// the user typed. The owner names the channel and target. msg is why r is
// refused, with code the status to refuse it with.
func (s *Server) shellHistoryOwner(r *http.Request, req shellhistory.SyncRequest) (channelID, target string, code int, msg string) {
	p, _ := apiauth.PrincipalFrom(r.Context())
	switch p.Kind {
	case apiauth.KindOwner:
		if req.ChannelID == "" || !db.ValidShellHistoryTarget(req.Target) {
			return "", "", http.StatusBadRequest, "a channel_id and a target of docker or host are required"
		}
		channelID, target = req.ChannelID, req.Target
	case apiauth.KindAgent:
		var info *container.ContainerInfo
		if s.containerRegistry != nil {
			info = s.containerRegistry.Get(p.ContainerID)
		}
		if info == nil || info.Type != container.ContainerTypeShell {
			return "", "", http.StatusForbidden, "only a shell container keeps shell history"
		}
		channelID, target = p.ChannelID, db.ShellHistoryDocker
	default:
		return "", "", http.StatusForbidden, "only a shell keeps shell history"
	}
	main, err := s.mainChannelID(r.Context(), channelID)
	if err != nil {
		return "", "", http.StatusNotFound, err.Error()
	}
	return main, target, 0, ""
}

// shellHistoryOn reports whether hist has target's shells share their
// history.
func shellHistoryOn(hist config.ShellHistoryConfig, target string) bool {
	if target == db.ShellHistoryHost {
		return hist.HostOn()
	}
	return hist.DockerOn()
}

// shellHistoryTargets returns the targets whose commands a target shell
// lists: its own, and the other kind's too when hist has them share one
// history and that kind's history is on.
func shellHistoryTargets(hist config.ShellHistoryConfig, target string) []string {
	other := db.ShellHistoryHost
	if target == db.ShellHistoryHost {
		other = db.ShellHistoryDocker
	}
	if hist.Shared && shellHistoryOn(hist, other) {
		return []string{db.ShellHistoryDocker, db.ShellHistoryHost}
	}
	return []string{target}
}

// shellHistoryChainDepth bounds mainChannelID's walk so a parent-id cycle
// can't spin forever: real nesting is a thread or two deep.
const shellHistoryChainDepth = 8

// mainChannelID returns the channel channelID is a thread of, at any depth:
// a thread and a worktree thread share their main channel's shell history.
func (s *Server) mainChannelID(ctx context.Context, channelID string) (string, error) {
	for range shellHistoryChainDepth {
		ch, err := s.store.GetChannel(ctx, channelID)
		if err != nil {
			return "", fmt.Errorf("looking up channel: %w", err)
		}
		if ch == nil {
			return "", fmt.Errorf("channel %s not found", channelID)
		}
		if ch.ParentID == "" {
			return ch.ChannelID, nil
		}
		channelID = ch.ParentID
	}
	return channelID, nil
}

// hostHistoryEnv returns the env that makes a host shell share channelID's
// history in the DB: nil while shell history is off, and for a shell
// opened outside a channel, which keeps its own. The
// shell runs this daemon's own loop binary to sync, or the one on its PATH
// when that can't be found; a zsh reads its startup shim from loopDir.
func (s *Server) hostHistoryEnv(channelID string) []string {
	if channelID == "" || s.loopDir == "" {
		return nil
	}
	if cfg := s.configs.merged("", ""); cfg == nil || !cfg.ShellHistory.HostOn() {
		return nil
	}
	env := []string{shellhistory.EnvChannel + "=" + channelID, terminal.EnvHistoryShim + "=" + filepath.Join(s.loopDir, "zsh")}
	if exe, err := s.sys.Executable(); err == nil {
		env = append(env, shellhistory.EnvBin+"="+exe)
	}
	return env
}
