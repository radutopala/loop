//go:build component

package component

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gorilla/websocket"
)

// TestContext holds per-scenario state for BDD steps.
type TestContext struct {
	// Infrastructure
	BaseURL    string
	AppURL     string
	HTTPClient *http.Client

	// HTTP response state
	LastResponse *http.Response
	LastBody     []byte
	LastStatus   int
	LastJSON     map[string]any
	// seenBackups are the backup files a backup scenario has seen.
	seenBackups []string
	// backupIdentity is the private key of the backup key the scenario
	// created.
	backupIdentity string

	// ContentLinkBase is the base_url of the content link a scenario minted
	// last; later fetches under it replace the last response.
	ContentLinkBase string

	// LinkedMessageID is the message a scenario last opened a link to.
	LinkedMessageID int64

	// Entity tracking for cleanup
	ChannelID         string
	ChannelDir        string // git repo directory for the current channel
	TaskID            string
	CreatedChannelIDs []string
	CreatedThreadIDs  []string
	CreatedTaskIDs    []string
	CreatedDirs       []string
	FakeBinPaths      []string // fake gh/glab installed on the daemon's PATH
	WorktreeThreadID  string
	LearnChannelID    string   // hidden learn thread seeded under ChannelID
	ExplainMsgID      string   // last bot message of a turn seeded in ChannelID
	AddedUUID         string   // uuid of the message seeded as added to ChannelID's running turn
	TurnMsgIDs        []string // last bot message of each turn seeded in ChannelID, in order
	// SeededTurns are the turns seeded in a session in ChannelID, in order,
	// for writeSessionTranscript.
	SeededTurns []seededTurn
	// SourceSessionID is the session writeSessionTranscript put ChannelID
	// on, and CreatedTranscripts the transcripts it and the checks of its
	// copies found, removed after the scenario.
	SourceSessionID          string
	CreatedTranscripts       []string
	ExplainChannelID         string // hidden explain thread seeded under ChannelID
	WorktreePath             string
	CreatedShortcutNames     []string
	CreatedBashShortcutNames []string
	// ConfigRevisions names config history revision ids, for {rev:<name>}.
	ConfigRevisions map[string]int64

	// Frontend (lazily initialized)
	chromeTab *chromeTab

	// WebSocket
	WSConn *websocket.Conn
	// WSMessages gets every message read from WSConn, and is closed when a
	// read fails.
	WSMessages  chan []byte
	LastWSEvent map[string]any
}

// NewTestContext creates a fresh context for a scenario.
func NewTestContext() *TestContext {
	return &TestContext{
		BaseURL:    getEnvOrDefault("LOOP_BASE_URL", "http://localhost:8222"),
		AppURL:     getEnvOrDefault("LOOP_APP_URL", "http://localhost:5173"),
		HTTPClient: newAPIClient(),
	}
}

// doRequest sends an HTTP request and stores the response state.
func (tc *TestContext) doRequest(method, path string, body string) error {
	url := tc.BaseURL + tc.resolvePlaceholders(path)

	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(tc.resolvePlaceholders(body))
	}

	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := tc.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("sending request: %w", err)
	}
	defer resp.Body.Close()

	tc.LastResponse = resp
	tc.LastStatus = resp.StatusCode
	tc.LastBody, err = io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}

	// Try to parse JSON (best effort).
	tc.LastJSON = nil
	_ = json.Unmarshal(tc.LastBody, &tc.LastJSON)

	return nil
}

// resolvePlaceholders replaces {channel_id}, {thread_id} (the last created
// thread) and the like in paths and typed text.
func (tc *TestContext) resolvePlaceholders(path string) string {
	path = strings.ReplaceAll(path, "{channel_id}", tc.ChannelID)
	path = strings.ReplaceAll(path, "{task_id}", tc.TaskID)
	if n := len(tc.CreatedThreadIDs); n > 0 {
		path = strings.ReplaceAll(path, "{thread_id}", tc.CreatedThreadIDs[n-1])
	}
	path = strings.ReplaceAll(path, "{worktree_thread_id}", tc.WorktreeThreadID)
	path = strings.ReplaceAll(path, "{worktree_path}", tc.WorktreePath)
	path = strings.ReplaceAll(path, "{learn_channel_id}", tc.LearnChannelID)
	path = strings.ReplaceAll(path, "{explain_msg_id}", tc.ExplainMsgID)
	for i, id := range tc.TurnMsgIDs {
		path = strings.ReplaceAll(path, fmt.Sprintf("{turn_%d_msg_id}", i+1), id)
	}
	path = strings.ReplaceAll(path, "{explain_channel_id}", tc.ExplainChannelID)
	path = strings.ReplaceAll(path, "{repo_path}", tc.ChannelDir)
	for name, id := range tc.ConfigRevisions {
		path = strings.ReplaceAll(path, "{rev:"+name+"}", strconv.FormatInt(id, 10))
	}
	return path
}

// cleanup deletes entities created during the scenario.
// Deletion order: tasks → threads → channels (reverse dependency order).
func (tc *TestContext) cleanup() {
	// Delete all tracked shortcuts.
	for _, name := range tc.CreatedShortcutNames {
		body := fmt.Sprintf(`{"action":"delete","name":%q}`, name)
		req, _ := http.NewRequest("POST", tc.BaseURL+"/api/shortcuts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	// Delete all tracked bash shortcuts.
	for _, name := range tc.CreatedBashShortcutNames {
		body := fmt.Sprintf(`{"action":"delete","name":%q}`, name)
		req, _ := http.NewRequest("POST", tc.BaseURL+"/api/bash-shortcuts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	// Delete all tracked tasks.
	for _, id := range tc.CreatedTaskIDs {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/tasks/"+id, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}
	if tc.TaskID != "" {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/tasks/"+tc.TaskID, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	// Delete all tracked threads.
	for _, id := range tc.CreatedThreadIDs {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/threads/"+id, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	// Delete all tracked channels.
	for _, id := range tc.CreatedChannelIDs {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/channels/"+id, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}
	if tc.ChannelID != "" {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/channels/"+tc.ChannelID, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	// Delete worktree thread if created.
	if tc.WorktreeThreadID != "" {
		req, _ := http.NewRequest("DELETE", tc.BaseURL+"/api/threads/"+tc.WorktreeThreadID, nil)
		tc.HTTPClient.Do(req) //nolint:errcheck
	}

	for _, p := range tc.FakeBinPaths {
		os.Remove(p) //nolint:errcheck
	}

	for _, p := range tc.CreatedTranscripts {
		os.Remove(p) //nolint:errcheck
	}

	// Remove temp directories.
	for _, dir := range tc.CreatedDirs {
		os.RemoveAll(dir) //nolint:errcheck
	}

	if tc.WSConn != nil {
		tc.WSConn.Close()
	}
	if tc.chromeTab != nil {
		tc.chromeTab.close()
	}
}
