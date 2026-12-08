// subagent_handler.go shows what a channel's subagent does: the
// transcript Claude Code writes for it, as timeline items the chat renders.
package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/transcript"
)

// subagentTaskID matches the CLI's task id for a subagent, which is its
// agent id and names its transcript: agent-<id>.jsonl.
var subagentTaskID = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

// subagentResponse is a subagent's transcript so far.
type subagentResponse struct {
	// SessionID is the Claude session that started the subagent.
	SessionID   string `json:"session_id"`
	Description string `json:"description,omitempty"`
	// Finished is set once the CLI marks the subagent done.
	Finished bool           `json:"finished"`
	Items    []timelineItem `json:"items"`
}

// subagentMeta is the part of the CLI's agent-<id>.meta.json read here.
type subagentMeta struct {
	Description string `json:"description"`
	Finished    bool   `json:"finished"`
}

// subagentEntry is a line of a subagent's transcript.
type subagentEntry struct {
	Type      string    `json:"type"`
	UUID      string    `json:"uuid"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// subagentBlock is a content block of a transcript message.
type subagentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// handleGetSubagent returns the transcript of the channel's subagent
// {task} (the CLI's task id), started in the Claude session ?session=.
// Without ?session= it looks for the session among the project's.
func (s *Server) handleGetSubagent(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("task")
	if !subagentTaskID.MatchString(taskID) {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	sessionID := r.URL.Query().Get("session")
	if clean, ok := transcript.CleanSessionID(sessionID); sessionID != "" && (!ok || clean != sessionID) {
		http.Error(w, "invalid session", http.StatusBadRequest)
		return
	}
	ch := s.visibleChannelFor(w, r)
	if ch == nil {
		return
	}
	if ch.DirPath == "" {
		http.Error(w, "channel has no project directory", http.StatusBadRequest)
		return
	}
	home, err := s.sys.UserHomeDir()
	if err != nil {
		http.Error(w, "failed to determine home directory", http.StatusInternalServerError)
		return
	}
	project := filepath.Join(home, ".claude", "projects", osutil.EncodeClaudeProjectPath(ch.DirPath))
	if sessionID == "" {
		sessionID = s.subagentSession(project, taskID)
	}
	if sessionID == "" {
		http.Error(w, "subagent transcript not found", http.StatusNotFound)
		return
	}
	dir := filepath.Join(project, sessionID, "subagents")
	// The meta file is read before the transcript: once it says finished,
	// the transcript read after it holds the subagent's last line. Without
	// it the subagent counts as running.
	var meta subagentMeta
	if raw, err := s.sys.ReadFile(filepath.Join(dir, "agent-"+taskID+".meta.json")); err == nil {
		_ = json.Unmarshal(raw, &meta)
	}
	data, err := s.sys.ReadFile(filepath.Join(dir, "agent-"+taskID+".jsonl"))
	if err != nil {
		http.Error(w, "subagent transcript not found", http.StatusNotFound)
		return
	}
	resp := subagentResponse{SessionID: sessionID, Description: meta.Description, Finished: meta.Finished, Items: subagentItems(ch.ChannelID, data)}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

// subagentSession returns the session, among the project's, whose
// subagents include taskID, or "" when none does.
func (s *Server) subagentSession(project, taskID string) string {
	entries, err := s.sys.ReadDir(project)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := s.sys.Stat(filepath.Join(project, e.Name(), "subagents", "agent-"+taskID+".jsonl")); err == nil {
			return e.Name()
		}
	}
	return ""
}

// subagentItems turns a subagent's transcript into timeline items: its
// prompts and replies as messages, and its thinking, tool calls and their
// results as events. Lines that aren't messages, or don't parse (the last,
// while the CLI writes it), are skipped.
func subagentItems(channelID string, data []byte) []timelineItem {
	items := []timelineItem{}
	add := func(it timelineItem) {
		it.ID = int64(len(items) + 1)
		it.Position = it.ID
		items = append(items, it)
	}
	message := func(e subagentEntry, i int, text string, bot bool) {
		author := "Subagent"
		if !bot {
			author = "Prompt"
		}
		add(timelineItem{Kind: "message", Data: &messageResponse{
			ChannelID:   channelID,
			MsgID:       fmt.Sprintf("subagent-%s-%d", e.UUID, i),
			AuthorName:  author,
			Content:     text,
			IsBot:       bot,
			IsProcessed: true,
			CreatedAt:   e.Timestamp,
		}})
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		var e subagentEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || (e.Type != "user" && e.Type != "assistant") {
			continue
		}
		var text string
		if json.Unmarshal(e.Message.Content, &text) == nil {
			if text != "" {
				message(e, 0, text, e.Type == "assistant")
			}
			continue
		}
		var blocks []subagentBlock
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			continue
		}
		for i, b := range blocks {
			switch b.Type {
			case "text":
				if b.Text != "" {
					message(e, i, b.Text, e.Type == "assistant")
				}
			case "thinking":
				if b.Thinking != "" {
					it := timelineItem{Kind: "thinking"}
					it.Text, it.Truncated = capInline(b.Thinking)
					add(it)
				}
			case "tool_use":
				it := timelineItem{Kind: "tool_use", ToolUseID: b.ID, ToolName: b.Name}
				it.ToolInput, it.Truncated = capInline(container.SummarizeToolInput(b.Name, b.Input))
				add(it)
			case "tool_result":
				it := timelineItem{Kind: "tool_result", ToolUseID: b.ToolUseID, IsError: b.IsError}
				it.Text, it.Truncated = capInline(toolResultText(b.Content))
				add(it)
			}
		}
	}
	return items
}

// toolResultText is a tool result's text: the string it is, or its text
// parts joined, with "[image]" for each image.
func toolResultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []subagentBlock
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p.Text)
		case "image":
			out = append(out, "[image]")
		}
	}
	return strings.Join(out, "\n")
}
