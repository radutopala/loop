//go:build component

package component

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/gorilla/websocket"

	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/types"
)

func registerBackendSteps(ctx *godog.ScenarioContext, tc *TestContext) {
	// HTTP request steps
	ctx.Step(`^I send a GET request to "([^"]*)"$`, tc.sendGET)
	ctx.Step(`^I send a POST request to "([^"]*)" with body:$`, tc.sendPOST)
	ctx.Step(`^I send a PATCH request to "([^"]*)" with body:$`, tc.sendPATCH)
	ctx.Step(`^I send a PUT request to "([^"]*)" with body:$`, tc.sendPUT)
	ctx.Step(`^I send a DELETE request to "([^"]*)" with body:$`, tc.sendDELETEWithBody)
	ctx.Step(`^I send a DELETE request to "([^"]*)"$`, tc.sendDELETE)

	// Response assertion steps
	ctx.Step(`^the response status should be (\d+)$`, tc.assertStatus)
	ctx.Step(`^the response should contain "([^"]*)"$`, tc.assertBodyContains)
	ctx.Step(`^a GET to "([^"]*)" should soon (contain|not contain) "([^"]*)"$`, tc.pollGETBody)
	ctx.Step(`^the response JSON "([^"]*)" should be "([^"]*)"$`, tc.assertJSONField)
	ctx.Step(`^the response JSON "([^"]*)" should not be empty$`, tc.assertJSONFieldNotEmpty)

	// Entity steps
	ctx.Step(`^a channel exists for directory "([^"]*)"$`, tc.ensureChannel)
	ctx.Step(`^the directory "([^"]*)" exists$`, tc.ensureChannelDir)
	ctx.Step(`^I create a task with prompt "([^"]*)" and schedule "([^"]*)"$`, tc.createTask)
	ctx.Step(`^the task list should contain the created task$`, tc.assertTaskInList)

	// Hybrid API setup steps (for frontend scenarios that need pre-seeded data)
	ctx.Step(`^I set up a test channel via API for directory "([^"]*)"$`, tc.setupChannelViaAPI)
	ctx.Step(`^I set up a test channel via API for git repo "([^"]*)"$`, tc.setupChannelViaAPIForGitRepo)
	ctx.Step(`^I add an extra workspace root via API$`, tc.addExtraWorkspaceRootViaAPI)
	ctx.Step(`^I save the project config via API with:$`, tc.saveProjectConfigViaAPI)
	ctx.Step(`^I set up a sample project channel$`, tc.setupSampleProjectChannel)
	ctx.Step(`^I create a thread "([^"]*)" under the current channel via API$`, tc.createThreadViaAPI)
	ctx.Step(`^the latest thread queues "([^"]*)" for itself$`, tc.latestThreadQueuesForItself)
	ctx.Step(`^the latest thread queues "([^"]*)" for the current channel$`, tc.latestThreadQueuesForChannel)
	ctx.Step(`^the latest thread is deleted via API$`, tc.deleteLatestThread)
	ctx.Step(`^I set up a test task via API with prompt "([^"]*)" and schedule "([^"]*)"$`, tc.setupTaskViaAPI)
	ctx.Step(`^I set up a test task via API with type "([^"]*)" prompt "([^"]*)" and schedule "([^"]*)"$`, tc.setupTaskViaAPIWithType)
	ctx.Step(`^I trigger Run Now via API for the current task$`, tc.triggerRunNowViaAPI)
	ctx.Step(`^I set up a worktree "([^"]*)" on branch "([^"]*)" under the current channel via API$`, tc.setupWorktreeViaAPI)
	ctx.Step(`^I create a disk-only git worktree "([^"]*)" on branch "([^"]*)"$`, tc.createDiskOnlyWorktree)
	ctx.Step(`^I create a branch "([^"]*)" via API$`, tc.createBranchViaAPI)
	ctx.Step(`^I create uncommitted files "([^"]*)" in the repo$`, tc.createUncommittedFiles)
	ctx.Step(`^I stage a new file "([^"]*)" in the repo$`, tc.stageNewFile)
	ctx.Step(`^I modify "([^"]*)" without staging$`, tc.modifyWithoutStaging)
	ctx.Step(`^I create a (\d+)-page PDF "([^"]*)" reading "([^"]*)" in the repo$`, tc.createPDF)
	ctx.Step(`^I create a file "([^"]*)" in the repo with:$`, tc.createRepoFile)
	ctx.Step(`^I delete the file "([^"]*)" in the repo$`, tc.deleteRepoFile)
	ctx.Step(`^the memory index has the repo file "([^"]*)"$`, tc.indexRepoMemoryFile)
	ctx.Step(`^I create a file "([^"]*)" in the repo with (\d+) numbered lines$`, tc.createNumberedRepoFile)
	ctx.Step(`^I create (\d+) numbered files in the repo's "([^"]*)" directory$`, tc.createNumberedRepoFiles)
	ctx.Step(`^I create a SQLite database "([^"]*)" in the repo$`, tc.createRepoDatabase)
	ctx.Step(`^the file "([^"]*)" in the repo should contain "([^"]*)"$`, tc.repoFileShouldContain)
	ctx.Step(`^the file "([^"]*)" in the repo should be exactly "([^"]*)"$`, tc.repoFileShouldBe)
	ctx.Step(`^the file "([^"]*)" in the repo should (exist|not exist)$`, tc.repoFileShouldExist)
	ctx.Step(`^I commit all changes in the repo with message "([^"]*)"$`, tc.commitAllInRepo)
	ctx.Step(`^I remove every queued message via API$`, tc.removeQueuedViaAPI)
	ctx.Step(`^the current channel has a learn thread$`, tc.seedLearnThread)
	ctx.Step(`^the learn thread has a bot message:$`, tc.seedLearnThreadMessage)
	ctx.Step(`^the learn pass withdraws the proposal "([^"]*)" because "([^"]*)"$`, tc.withdrawLearnProposal)
	ctx.Step(`^the current channel has a finished turn "([^"]*)" replying "([^"]*)"$`, tc.seedExplainTurn)
	ctx.Step(`^the current channel has "([^"]*)" added to its running turn$`, tc.seedAddedMessage)
	ctx.Step(`^the agent takes in the added message$`, tc.takeAddedMessage)
	ctx.Step(`^Claude Code gives the added message the quick reply "([^"]*)"$`, tc.quickReplyToAddedMessage)
	ctx.Step(`^the current channel has a finished turn "([^"]*)" replying "([^"]*)" in session "([^"]*)"$`, tc.seedTurnInSession)
	ctx.Step(`^the current channel is on session "([^"]*)", whose transcript holds its turns and then "([^"]*)" replying "([^"]*)"$`, tc.writeSessionTranscript)
	ctx.Step(`^the current channel's fork is on a session of its own, cut at the last seeded reply$`, tc.assertForkCutAtReply)
	ctx.Step(`^the current channel is on a new session, cut at the last seeded reply$`, tc.assertRewoundCutAtReply)
	ctx.Step(`^the current channel is still on session "([^"]*)"$`, tc.assertOnSession)
	ctx.Step(`^the current channel's learn passes review turns (\d+) and (\d+), and none is superseded$`, tc.assertLearnPassesPerTurn)
	ctx.Step(`^the turn has an explanation:$`, tc.seedExplanation)
	ctx.Step(`^the current channel becomes its side chat$`, tc.useSideChat)
	ctx.Step(`^the turn has a "([^"]*)" learn pass$`, tc.seedLearnPass)

	// Ticket setup steps
	ctx.Step(`^I create a ticket "([^"]*)" with type "([^"]*)" via API$`, tc.createTicketViaAPI)

	// Shortcut setup steps
	ctx.Step(`^I add a prompt shortcut "([^"]*)" with prompt "([^"]*)" via API$`, tc.addShortcutViaAPI)
	ctx.Step(`^I clear all prompt shortcuts via API$`, tc.clearAllShortcutsViaAPI)
	ctx.Step(`^I add a bash shortcut "([^"]*)" with command "([^"]*)" via API$`, tc.addBashShortcutViaAPI)
	ctx.Step(`^I clear all bash shortcuts via API$`, tc.clearAllBashShortcutsViaAPI)
	ctx.Step(`^no channel is left from another scenario$`, tc.clearLeftoverChannels)

	// Config history steps
	ctx.Step(`^I remember the newest global config revision as "([^"]*)"$`, tc.rememberNewestConfigRevision)
	ctx.Step(`^I save the global config via API with the line "([^"]*)" appended$`, tc.saveGlobalConfigAppending)
	ctx.Step(`^I append the line "([^"]*)" to the global config file outside Loop$`, tc.appendToGlobalConfigFile)
	ctx.Step(`^the global config history should start with sources "([^"]*)"$`, tc.assertConfigHistoryStartsWith)
	ctx.Step(`^I write "([^"]*)" to the global loop file "([^"]*)" outside Loop$`, tc.writeGlobalLoopFile)
	ctx.Step(`^I delete the global loop file "([^"]*)" outside Loop$`, tc.deleteGlobalLoopFile)
	ctx.Step(`^the channel has a saved tool image "([^"]*)"$`, tc.saveToolImage)
	ctx.Step(`^I remember the newest revision of the global loop file "([^"]*)" as "([^"]*)"$`, tc.rememberNewestLoopFileRevision)
	ctx.Step(`^the global loop file "([^"]*)" history should be missing$`, tc.assertLoopFileHistoryMissing)
	ctx.Step(`^the global loop file "([^"]*)" should contain "([^"]*)"$`, tc.assertGlobalLoopFileContains)
	ctx.Step(`^the response diff should contain "([^"]*)"$`, tc.assertResponseDiffContains)
	ctx.Step(`^the response diff should not contain "([^"]*)"$`, tc.assertResponseDiffNotContains)

	// Backup steps
	ctx.Step(`^there is no "([^"]*)" dir in the global loop dir$`, tc.removeGlobalLoopDir)
	ctx.Step(`^I set the global backup config to the "([^"]*)" dir with:$`, tc.setGlobalBackupConfig)
	ctx.Step(`^(\d+) backups? should be written to "([^"]*)" on schedule$`, tc.waitForScheduledBackups)
	ctx.Step(`^(\d+) backups? should be written to "([^"]*)"$`, tc.waitForStartedBackups)
	ctx.Step(`^the response's last backup should be the newest in "([^"]*)"$`, tc.assertBackupStatusLast)
	ctx.Step(`^the newest backup in "([^"]*)" should be (an encrypted|a plain) zip holding "([^"]*)"$`, tc.assertNewestBackupHolds)
	ctx.Step(`^the second of the newest backup in "([^"]*)" has passed$`, tc.waitPastNewestBackup)
	ctx.Step(`^I create a backup key$`, tc.createBackupKey)
	ctx.Step(`^I remove the global backup config$`, tc.removeGlobalBackupConfig)
	ctx.Step(`^I set the global pprof config to:$`, tc.setGlobalPprofConfig)
	ctx.Step(`^I remove the global pprof config$`, tc.removeGlobalPprofConfig)
	ctx.Step(`^the daemon should soon serve pprof on "([^"]*)"$`, tc.waitForPprofServing)
	ctx.Step(`^nothing should soon listen on "([^"]*)"$`, tc.waitForPprofClosed)

	// WebSocket steps
	ctx.Step(`^I connect to the events WebSocket$`, tc.connectEventsWS)
	ctx.Step(`^I connect to the events WebSocket for the channel$`, tc.connectChannelEventsWS)
	ctx.Step(`^the WebSocket connection should be established$`, tc.assertWSConnected)
	ctx.Step(`^I close the WebSocket connection$`, tc.closeWS)
	ctx.Step(`^I wait up to "([^"]*)" for a WebSocket event of type "([^"]*)"$`, tc.waitForWSEventOfType)
	ctx.Step(`^the WebSocket event data "([^"]*)" should be "([^"]*)"$`, tc.assertWSEventDataField)
	ctx.Step(`^the WebSocket event data "([^"]*)" should not be empty$`, tc.assertWSEventDataFieldNotEmpty)

	// Polling steps
	ctx.Step(`^I wait up to "([^"]*)" for the task to stop running via API$`, tc.waitForTaskStopRunning)

	// Workflow task setup
	ctx.Step(`^I set up a workflow task via API with workflow "([^"]*)" and schedule "([^"]*)"$`, tc.setupWorkflowTaskViaAPINoInputs)
	ctx.Step(`^I set up a workflow task via API with workflow "([^"]*)" and schedule "([^"]*)" with inputs:$`, tc.setupWorkflowTaskViaAPIWithInputs)
	ctx.Step(`^I start a workflow run for "([^"]*)" via API$`, tc.startWorkflowRunViaAPI)

	// Worktree task setup
	ctx.Step(`^I set up a worktree task via API with prompt "([^"]*)" and schedule "([^"]*)"$`, tc.setupWorktreeTaskViaAPI)
}

// --- HTTP request steps ---

func (tc *TestContext) sendGET(path string) error {
	return tc.doRequest(http.MethodGet, path, "")
}

func (tc *TestContext) sendPOST(path string, body *godog.DocString) error {
	return tc.doRequest(http.MethodPost, path, body.Content)
}

func (tc *TestContext) sendPATCH(path string, body *godog.DocString) error {
	return tc.doRequest(http.MethodPatch, path, body.Content)
}

func (tc *TestContext) sendPUT(path string, body *godog.DocString) error {
	return tc.doRequest(http.MethodPut, path, body.Content)
}

func (tc *TestContext) sendDELETEWithBody(path string, body *godog.DocString) error {
	return tc.doRequest(http.MethodDelete, path, body.Content)
}

func (tc *TestContext) sendDELETE(path string) error {
	return tc.doRequest(http.MethodDelete, path, "")
}

// --- Response assertion steps ---

func (tc *TestContext) assertStatus(expected int) error {
	if tc.LastStatus != expected {
		return fmt.Errorf("expected status %d, got %d (body: %s)", expected, tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) assertBodyContains(expected string) error {
	if !strings.Contains(string(tc.LastBody), expected) {
		return fmt.Errorf("response body does not contain %q: %s", expected, string(tc.LastBody))
	}
	return nil
}

// assertResponseDiffContains checks the diff field of a config revision
// response, so text the revision's content also holds doesn't count.
func (tc *TestContext) assertResponseDiffContains(expected string) error {
	diff, _ := tc.LastJSON["diff"].(string)
	if !strings.Contains(diff, expected) {
		return fmt.Errorf("response diff does not contain %q: %s", expected, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) assertResponseDiffNotContains(unexpected string) error {
	diff, _ := tc.LastJSON["diff"].(string)
	if strings.Contains(diff, unexpected) {
		return fmt.Errorf("response diff contains %q: %s", unexpected, string(tc.LastBody))
	}
	return nil
}

// pollGETBody repeats a GET until its body does (or doesn't) contain text,
// for state a UI action writes asynchronously.
func (tc *TestContext) pollGETBody(path, mode, text string) error {
	want := mode == "contain"
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := tc.doRequest(http.MethodGet, path, ""); err != nil {
			return err
		}
		if strings.Contains(string(tc.LastBody), text) == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("GET %s should %s %q: %s", path, mode, text, string(tc.LastBody))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (tc *TestContext) assertJSONField(field, expected string) error {
	if tc.LastJSON == nil {
		return fmt.Errorf("response is not JSON: %s", string(tc.LastBody))
	}
	val, ok := tc.LastJSON[field]
	if !ok {
		val, ok = jsonAt(tc.LastJSON, field)
	}
	if !ok {
		return fmt.Errorf("JSON field %q not found in response: %s", field, string(tc.LastBody))
	}
	actual := fmt.Sprintf("%v", val)
	if expected = tc.resolvePlaceholders(expected); actual != expected {
		return fmt.Errorf("JSON field %q: expected %q, got %q", field, expected, actual)
	}
	return nil
}

func (tc *TestContext) assertJSONFieldNotEmpty(field string) error {
	if tc.LastJSON == nil {
		return fmt.Errorf("response is not JSON: %s", string(tc.LastBody))
	}
	val, ok := tc.LastJSON[field]
	if !ok {
		return fmt.Errorf("JSON field %q not found in response: %s", field, string(tc.LastBody))
	}
	if val == nil || fmt.Sprintf("%v", val) == "" {
		return fmt.Errorf("JSON field %q is empty", field)
	}
	return nil
}

// --- Entity steps ---

// ensureChannelDir creates dirPath when it's missing, since the daemon only
// binds a channel to an existing directory. A dir created here is removed
// with the scenario's other temp dirs; one that already existed is left.
func (tc *TestContext) ensureChannelDir(dirPath string) error {
	if _, err := os.Stat(dirPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		return fmt.Errorf("creating channel dir: %w", err)
	}
	tc.CreatedDirs = append(tc.CreatedDirs, dirPath)
	return nil
}

func (tc *TestContext) ensureChannel(dirPath string) error {
	if err := tc.ensureChannelDir(dirPath); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"dir_path": %q, "platform": "local"}`, dirPath)
	if err := tc.doRequest(http.MethodPost, "/api/channels", body); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to create channel: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["channel_id"].(string); ok {
			tc.ChannelID = id
		}
	}
	return nil
}

func (tc *TestContext) createTask(prompt, schedule string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'a channel exists for directory' step first")
	}
	payload := map[string]any{
		"channel_id": tc.ChannelID,
		"prompt":     prompt,
		"schedule":   schedule,
		"type":       "interval",
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/tasks", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create task: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["id"]; ok {
			tc.TaskID = fmt.Sprintf("%v", id)
		}
	}
	return nil
}

func (tc *TestContext) assertTaskInList() error {
	if tc.TaskID == "" {
		return fmt.Errorf("no task_id set; use 'I create a task' step first")
	}
	if err := tc.doRequest(http.MethodGet, "/api/tasks", ""); err != nil {
		return err
	}
	if !strings.Contains(string(tc.LastBody), tc.TaskID) {
		return fmt.Errorf("task %s not found in task list: %s", tc.TaskID, string(tc.LastBody))
	}
	return nil
}

// --- Hybrid API setup steps ---

func (tc *TestContext) setupChannelViaAPI(dirPath string) error {
	if err := tc.ensureChannelDir(dirPath); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"dir_path": %q, "platform": "local"}`, dirPath)
	if err := tc.doRequest(http.MethodPost, "/api/channels", body); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to create channel: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["channel_id"].(string); ok {
			tc.ChannelID = id
			tc.CreatedChannelIDs = append(tc.CreatedChannelIDs, id)
		}
	}
	return nil
}

func (tc *TestContext) createThreadViaAPI(name string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]string{
		"channel_id": tc.ChannelID,
		"name":       name,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/threads", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create thread: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["thread_id"].(string); ok {
			tc.CreatedThreadIDs = append(tc.CreatedThreadIDs, id)
		}
	}
	return nil
}

// latestThreadQueuesForItself leaves a message showing in the latest thread.
// The long delay keeps it there, waiting, without an agent run.
func (tc *TestContext) latestThreadQueuesForItself(content string) error {
	thread := tc.CreatedThreadIDs[len(tc.CreatedThreadIDs)-1]
	return tc.postDelayedMessage(thread, thread, content)
}

// latestThreadQueuesForChannel sends the current channel a message from the
// latest thread, as send_message would.
func (tc *TestContext) latestThreadQueuesForChannel(content string) error {
	return tc.postDelayedMessage(tc.ChannelID, tc.CreatedThreadIDs[len(tc.CreatedThreadIDs)-1], content)
}

func (tc *TestContext) deleteLatestThread() error {
	thread := tc.CreatedThreadIDs[len(tc.CreatedThreadIDs)-1]
	if err := tc.doRequest(http.MethodDelete, "/api/threads/"+url.PathEscape(thread), ""); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusNoContent {
		return fmt.Errorf("failed to delete the thread: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) postDelayedMessage(channelID, fromChannelID, content string) error {
	b, _ := json.Marshal(map[string]any{
		"channel_id":      channelID,
		"from_channel_id": fromChannelID,
		"content":         content,
		"delay_seconds":   3600,
	})
	if err := tc.doRequest(http.MethodPost, "/api/messages", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to queue a message: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) setupTaskViaAPI(prompt, schedule string) error {
	return tc.setupTaskViaAPIWithType("interval", prompt, schedule)
}

func (tc *TestContext) setupTaskViaAPIWithType(taskType, prompt, schedule string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]any{
		"channel_id": tc.ChannelID,
		"prompt":     prompt,
		"schedule":   schedule,
		"type":       taskType,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/tasks", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create task: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["id"]; ok {
			tc.TaskID = fmt.Sprintf("%v", id)
			tc.CreatedTaskIDs = append(tc.CreatedTaskIDs, tc.TaskID)
		}
	}
	return nil
}

func (tc *TestContext) setupChannelViaAPIForGitRepo(name string) error {
	dir, err := os.MkdirTemp("", "bdd-git-"+name+"-")
	if err != nil {
		return fmt.Errorf("creating temp dir: %w", err)
	}
	tc.CreatedDirs = append(tc.CreatedDirs, dir)

	// Initialize a git repo with an initial commit.
	cmds := [][]string{
		{"git", "init", "-b", "main", dir},
		{"git", "-C", dir, "config", "user.email", "bdd@test.local"},
		{"git", "-C", dir, "config", "user.name", "BDD Test"},
	}
	for _, args := range cmds {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("running %v: %s: %w", args, out, err)
		}
	}

	// Create a file and commit.
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# BDD Test Repo\n"), 0o644); err != nil {
		return fmt.Errorf("writing README: %w", err)
	}
	cmds = [][]string{
		{"git", "-C", dir, "add", "."},
		{"git", "-C", dir, "commit", "-m", "initial commit"},
	}
	for _, args := range cmds {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("running %v: %s: %w", args, out, err)
		}
	}

	tc.ChannelDir = dir
	return tc.setupChannelViaAPI(dir)
}

// addExtraWorkspaceRootViaAPI gives the current channel a second workspace root
// by saving a project config with an extra_dirs entry through the API. The extra
// dir uses a stable "bdd-extra-root-" prefix so scenarios can assert it appears
// as an option in the root selector. fetchRoots reads the config live, so no
// channel re-creation is needed.
func (tc *TestContext) addExtraWorkspaceRootViaAPI() error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	extra, err := os.MkdirTemp("", "bdd-extra-root-")
	if err != nil {
		return fmt.Errorf("creating extra root dir: %w", err)
	}
	tc.CreatedDirs = append(tc.CreatedDirs, extra)

	// Save it as the owner does: extra_dirs only apply once trusted, and a
	// config written straight to disk is what an agent could have planted.
	cfg, err := json.Marshal(map[string][]string{"extra_dirs": {extra}})
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"content": string(cfg)})
	if err != nil {
		return err
	}
	if err := tc.doRequest(http.MethodPut, "/api/config/project?channel_id="+tc.ChannelID, string(body)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("saving project config: status %d, body: %s", tc.LastStatus, tc.LastBody)
	}
	return nil
}

// saveProjectConfigViaAPI saves the current channel's project config as the
// owner does, then trusts it, so its trusted fields apply.
func (tc *TestContext) saveProjectConfigViaAPI(cfg *godog.DocString) error {
	body, err := json.Marshal(map[string]string{"content": cfg.Content})
	if err != nil {
		return err
	}
	if err := tc.doRequest(http.MethodPut, "/api/config/project?channel_id="+tc.ChannelID, string(body)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("saving project config: status %d, body: %s", tc.LastStatus, tc.LastBody)
	}
	return tc.trustProjectConfig(tc.ChannelID)
}

// trustProjectConfig trusts the project config of channelID as it is now,
// through the owner's review endpoints.
func (tc *TestContext) trustProjectConfig(channelID string) error {
	if err := tc.doRequest(http.MethodGet, "/api/config/project/trust?channel_id="+channelID, ""); err != nil {
		return err
	}
	hash, _ := tc.LastJSON["hash"].(string)
	if tc.LastStatus != http.StatusOK || hash == "" {
		return fmt.Errorf("reading project trust: status %d, body: %s", tc.LastStatus, tc.LastBody)
	}
	body, err := json.Marshal(map[string]string{"hash": hash})
	if err != nil {
		return err
	}
	if err := tc.doRequest(http.MethodPost, "/api/config/project/trust?channel_id="+channelID, string(body)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusNoContent {
		return fmt.Errorf("trusting project config: status %d, body: %s", tc.LastStatus, tc.LastBody)
	}
	return nil
}

// gitRun runs a git command in dir, returning a descriptive error on failure.
func gitRun(dir string, args ...string) error {
	full := append([]string{"-C", dir}, args...)
	if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %s: %w", args, out, err)
	}
	return nil
}

// setupSampleProjectChannel materializes a small, realistic sample project (an
// "Acme Notes" TypeScript service) with a loop project config, gives it git
// history plus a couple of uncommitted edits, and opens a channel on it. Used
// by @docs capture scenarios so the Files/Git panels show real content instead
// of an empty repo. The dir base ("acme-notes") becomes the channel name.
// sampleProject is built once per run and reused across all @docs scenarios
// (one channel in the DB) — far cheaper than regenerating the git repo every
// scenario, and it keeps the sidebar to a single acme-notes channel.
var sampleProject struct {
	once      sync.Once
	channelID string
	dir       string
	err       error
}

func (tc *TestContext) setupSampleProjectChannel() error {
	sampleProject.once.Do(func() { sampleProject.err = tc.buildSampleProjectOnce() })
	if sampleProject.err != nil {
		return sampleProject.err
	}
	// Deliberately do NOT set tc.ChannelID: per-scenario cleanup() deletes
	// tc.ChannelID, which would remove the shared sample channel after the
	// first scenario. Docs scenarios drive the channel via the UI (sidebar),
	// not the API, so they don't need it.
	tc.ChannelDir = sampleProject.dir
	return nil
}

// buildSampleProjectOnce materializes the sample project and opens a channel on
// it, recording both in the package-level sampleProject for reuse. The channel
// and dir are intentionally NOT tracked for per-scenario cleanup so they
// survive the whole run (the harness wipes the temp dir at the end).
func (tc *TestContext) buildSampleProjectOnce() error {
	// LOOP_DOCS_WORKDIR_BASE (set by docs-capture) is a shared, writable base so
	// a sibling agent container can bind-mount the workdir by the same path.
	parent, err := os.MkdirTemp(os.Getenv("LOOP_DOCS_WORKDIR_BASE"), "bdd-sample-")
	if err != nil {
		return fmt.Errorf("creating temp dir: %w", err)
	}
	dir := filepath.Join(parent, "acme-notes")

	// Committed baseline: a tiny notes service + loop project config.
	committed := map[string]string{
		"README.md": "# Acme Notes API\n\nA small notes service used in the Loop documentation screenshots.\n\n## Endpoints\n\n- `GET  /notes` — list notes\n- `POST /notes` — create a note\n\n## Develop\n\n```\nnpm install\nnpm run dev\n```\n",
		"package.json": `{
  "name": "acme-notes",
  "version": "0.1.0",
  "private": true,
  "scripts": {
    "dev": "tsx watch src/index.ts",
    "build": "tsc -p ."
  },
  "dependencies": { "express": "^4.19.2" },
  "devDependencies": { "tsx": "^4.7.0", "typescript": "^5.4.0" }
}
`,
		".gitignore": "node_modules/\ndist/\n",
		// CLAUDE.md gives the Memory panel something to index/show in the docs
		// walkthrough (the indexer only picks up *.md under memory.paths).
		"CLAUDE.md": "# Acme Notes — agent guide\n\nThis is a small Express notes service used in the Loop documentation.\n\n## Conventions\n\n- Routes live in `src/index.ts`; storage helpers in `src/notes.ts`.\n- Keep handlers thin — validation in the route, persistence in `notes.ts`.\n- Notes are kept in memory; there is no database yet.\n\n## Common tasks\n\n- Add an endpoint: register it in `src/index.ts` and add a helper in `src/notes.ts`.\n- Run locally with `npm run dev` (tsx watch).\n",
		// memory.paths indexes this project's *.md (CLAUDE.md, README.md) so the
		// Memory panel is populated during docs capture.
		".loop/config.json": "{\n  \"claude_model\": \"claude-sonnet-4-6\",\n  \"memory\": { \"paths\": [\".\"] }\n}\n",
		"src/index.ts": `import express from "express";
import { listNotes, createNote } from "./notes";

const app = express();
app.use(express.json());

app.get("/notes", (_req, res) => {
  res.json(listNotes());
});

app.post("/notes", (req, res) => {
  const note = createNote(req.body.title ?? "untitled");
  res.status(201).json(note);
});

const port = Number(process.env.PORT ?? 3000);
app.listen(port, () => console.log(` + "`acme-notes listening on :${port}`" + `));
`,
		"src/notes.ts": `export interface Note {
  id: number;
  title: string;
  createdAt: string;
}

const notes: Note[] = [];

export function listNotes(): Note[] {
  return notes;
}

export function createNote(title: string): Note {
  const note: Note = { id: notes.length + 1, title, createdAt: new Date().toISOString() };
  notes.push(note);
  return note;
}
`,
	}
	for rel, content := range committed {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", rel, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
	}

	if err := gitRun(dir, "init", "-b", "main"); err != nil {
		return err
	}
	for _, kv := range [][2]string{{"user.email", "dev@acme.test"}, {"user.name", "Acme Dev"}} {
		if err := gitRun(dir, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	// Two commits give the Commits view some history.
	if err := gitRun(dir, "add", "."); err != nil {
		return err
	}
	if err := gitRun(dir, "commit", "-m", "Initial commit: notes service"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Acme Notes API\n\nA small notes service used in the Loop documentation screenshots.\n\n## Endpoints\n\n- `GET  /notes` — list notes\n- `POST /notes` — create a note\n- `DELETE /notes/:id` — delete a note\n\n## Develop\n\n```\nnpm install\nnpm run dev\n```\n"), 0o644); err != nil {
		return err
	}
	if err := gitRun(dir, "commit", "-am", "Document delete endpoint"); err != nil {
		return err
	}

	// Uncommitted edits so the Git panel shows real changes: one modified
	// tracked file and one untracked file.
	notesEdit := `export interface Note {
  id: number;
  title: string;
  createdAt: string;
}

const notes: Note[] = [];

export function listNotes(): Note[] {
  return notes;
}

export function createNote(title: string): Note {
  const note: Note = { id: notes.length + 1, title, createdAt: new Date().toISOString() };
  notes.push(note);
  return note;
}

export function deleteNote(id: number): boolean {
  const idx = notes.findIndex((n) => n.id === id);
  if (idx === -1) return false;
  notes.splice(idx, 1);
  return true;
}
`
	if err := os.WriteFile(filepath.Join(dir, "src", "notes.ts"), []byte(notesEdit), 0o644); err != nil {
		return err
	}
	searchFile := `import type { Note } from "./notes";
import { listNotes } from "./notes";

export function searchNotes(query: string): Note[] {
  const q = query.toLowerCase();
  return listNotes().filter((n) => n.title.toLowerCase().includes(q));
}
`
	if err := os.WriteFile(filepath.Join(dir, "src", "search.ts"), []byte(searchFile), 0o644); err != nil {
		return err
	}

	// Docs-capture runs the agent as a non-root uid (loop runs as root in the
	// sandbox; claude refuses root). Make the workspace world-writable so the
	// agent's MCP server / tools can write under the workdir.
	if os.Getenv("LOOP_DOCS_CAPTURE") != "" {
		_ = exec.Command("chmod", "-R", "0777", parent).Run()
	}

	// Open a channel on the sample dir without tracking it for per-scenario
	// cleanup, so it persists for the whole run and is reused by every scenario.
	body := fmt.Sprintf(`{"dir_path": %q, "platform": "local"}`, dir)
	if err := tc.doRequest(http.MethodPost, "/api/channels", body); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to create sample channel: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	id, _ := tc.LastJSON["channel_id"].(string)
	sampleProject.channelID = id
	sampleProject.dir = dir

	// The sample's project config was written to disk, so its memory paths
	// wait for the owner's trust like any file an agent could have written.
	// Trust it as the owner would after reviewing it.
	if err := tc.trustProjectConfig(id); err != nil {
		return err
	}

	// Seed Kanban tickets and a scheduled task so those panels show real content
	// in the docs walkthrough (best-effort; the channel works without them).
	for _, t := range []struct{ title, kind string }{
		{"Add note search endpoint", "feature"},
		{"Fix pagination off-by-one", "bug"},
	} {
		tb, _ := json.Marshal(map[string]any{"dir": dir, "title": t.title, "type": t.kind})
		_ = tc.doRequest(http.MethodPost, "/api/tickets", string(tb))
	}
	taskBody, _ := json.Marshal(map[string]any{
		"channel_id": id, "prompt": "Summarise the open notes each morning",
		"schedule": "0 9 * * *", "type": "cron",
	})
	_ = tc.doRequest(http.MethodPost, "/api/tasks", string(taskBody))

	// Seed a prompt shortcut (chat # picker) and a bash shortcut (Docker Shell
	// $ picker) so those affordances have content in the docs walkthrough.
	psBody, _ := json.Marshal(map[string]any{
		"action": "add", "name": "review-diff", "description": "Review the current diff",
		"prompt": "Review the uncommitted changes and summarise risks in 3 bullets.",
	})
	_ = tc.doRequest(http.MethodPost, "/api/shortcuts", string(psBody))
	bsBody, _ := json.Marshal(map[string]any{
		"action": "add", "name": "run-tests", "description": "Run the test suite",
		"command": "npm test",
	})
	_ = tc.doRequest(http.MethodPost, "/api/bash-shortcuts", string(bsBody))

	// Preseed a project-scoped playground via the server's own API (files on disk;
	// no DB/Ollama) so the Playground panel reliably shows a live sandbox. The
	// journey also asks the agent to create one in chat, but the panel's item list
	// only refreshes on a playground.update WS event that can be missed mid-run.
	pgHTML := `<style>html,body{margin:0;height:100%}body{display:flex;align-items:center;justify-content:center;background:#0b0d12;font-family:system-ui,-apple-system,sans-serif}.card{padding:46px 64px;border-radius:16px;background:#12151c;color:#e8eaed;font-size:30px;font-weight:600;letter-spacing:.3px;box-shadow:0 0 0 1px rgba(255,255,255,.06);animation:glow 3s ease-in-out infinite}@keyframes glow{0%,100%{box-shadow:0 0 24px rgba(124,92,255,.25)}50%{box-shadow:0 0 60px rgba(124,92,255,.65)}}</style>
<div class="card">Hello from Loop</div>`
	pgBody, _ := json.Marshal(map[string]any{
		"html":        pgHTML,
		"title":       "Hello from Loop",
		"description": "A centered card with a gentle pulsing glow.",
	})
	_ = tc.doRequest(http.MethodPut, fmt.Sprintf("/api/playground?name=hello-loop&scope=project&channel_id=%s", id), string(pgBody))
	return nil
}

func (tc *TestContext) triggerRunNowViaAPI() error {
	if tc.TaskID == "" {
		return fmt.Errorf("no task_id set; use a task setup step first")
	}
	return tc.doRequest(http.MethodPost, "/api/tasks/"+tc.TaskID+"/run", "")
}

func (tc *TestContext) setupWorktreeViaAPI(name, branch string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]any{
		"channel_id": tc.ChannelID,
		"branch":     branch,
		"name":       name,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/worktrees", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create worktree: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["thread_id"].(string); ok {
			tc.WorktreeThreadID = id
			tc.CreatedThreadIDs = append(tc.CreatedThreadIDs, id)
		}
		if wp, ok := tc.LastJSON["worktree_path"].(string); ok {
			tc.WorktreePath = wp
		}
	}
	return nil
}

func (tc *TestContext) createBranchViaAPI(name string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]any{"name": name}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, fmt.Sprintf("/api/channels/%s/branches/create", tc.ChannelID), string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to create branch: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) createUncommittedFiles(namesCsv string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	for _, name := range strings.Split(namesCsv, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		fpath := filepath.Join(tc.ChannelDir, name)
		if err := os.MkdirAll(filepath.Dir(fpath), 0o755); err != nil {
			return fmt.Errorf("creating dirs for %s: %w", name, err)
		}
		if err := os.WriteFile(fpath, []byte("// "+name+"\n"), 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	return nil
}

// stageNewFile writes a fresh file into the channel's repo and `git add`s
// it so the diff handler reports it as status=staged rather than untracked.
func (tc *TestContext) stageNewFile(name string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	fpath := filepath.Join(tc.ChannelDir, name)
	if err := os.MkdirAll(filepath.Dir(fpath), 0o755); err != nil {
		return fmt.Errorf("creating dirs for %s: %w", name, err)
	}
	if err := os.WriteFile(fpath, []byte("// "+name+"\n"), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	out, err := exec.Command("git", "-C", tc.ChannelDir, "add", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git add %s: %s: %w", name, out, err)
	}
	return nil
}

// modifyWithoutStaging overwrites a tracked file but does not stage,
// producing a status=unstaged entry.
func (tc *TestContext) modifyWithoutStaging(name string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	fpath := filepath.Join(tc.ChannelDir, name)
	if err := os.WriteFile(fpath, []byte("// unstaged "+name+"\n"), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	return nil
}

// createRepoFile writes a file with the given content into the channel's repo,
// creating parent directories as needed.
func (tc *TestContext) createRepoFile(name string, body *godog.DocString) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	fpath := filepath.Join(tc.ChannelDir, name)
	if err := os.MkdirAll(filepath.Dir(fpath), 0o755); err != nil {
		return fmt.Errorf("creating dirs for %s: %w", name, err)
	}
	return os.WriteFile(fpath, []byte(body.Content), 0o644)
}

// createNumberedRepoFiles writes count files, file-01.txt on, into one of the
// repo's directories: enough of them to scroll the file tree.
func (tc *TestContext) createNumberedRepoFiles(count int, dir string) error {
	for i := range count {
		if err := tc.createRepoFile(fmt.Sprintf("%s/file-%02d.txt", dir, i+1), &godog.DocString{Content: "text\n"}); err != nil {
			return err
		}
	}
	return nil
}

// indexRepoMemoryFile records a repo file in the channel's memory index, as
// the indexer leaves it. The indexer needs an embedder, so the row goes
// straight into the daemon's database; the Memory panel lists the file and
// reads it from disk.
func (tc *TestContext) indexRepoMemoryFile(name string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	fpath := filepath.Join(tc.ChannelDir, name)
	data, err := os.ReadFile(fpath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	return db.NewSQLiteStoreFromDB(sqlDB).UpsertMemoryFile(context.Background(), &db.MemoryFile{
		FilePath: fpath,
		Content:  string(data),
		DirPath:  tc.ChannelDir,
	})
}

// createNumberedRepoFile writes a file of lines "line 1" … "line n".
func (tc *TestContext) createNumberedRepoFile(name string, n int) error {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return tc.createRepoFile(name, &godog.DocString{Content: b.String()})
}

// createRepoDatabase writes a SQLite database into the channel's repo: an
// authors table of three rows and an events table of 600, more than a page.
func (tc *TestContext) createRepoDatabase(name string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	sqlDB, err := sql.Open("sqlite", "file:"+filepath.Join(tc.ChannelDir, name))
	if err != nil {
		return fmt.Errorf("creating %s: %w", name, err)
	}
	defer sqlDB.Close()
	stmts := []string{
		"CREATE TABLE authors (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"INSERT INTO authors (name) VALUES ('Ann'), ('Bob'), ('Cy')",
		"CREATE TABLE events (n INTEGER PRIMARY KEY, label TEXT)",
		"WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM seq WHERE n < 600) INSERT INTO events SELECT n, 'event ' || n FROM seq",
	}
	for _, stmt := range stmts {
		if _, err := sqlDB.Exec(stmt); err != nil {
			return fmt.Errorf("filling %s: %w", name, err)
		}
	}
	return nil
}

// deleteRepoFile removes a file from the channel's repo, outside Loop.
func (tc *TestContext) deleteRepoFile(name string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	return os.Remove(filepath.Join(tc.ChannelDir, name))
}

// repoFileShouldContain polls a repo file until it holds want: saves from
// the browser land on disk asynchronously.
func (tc *TestContext) repoFileShouldContain(name, want string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	fpath := filepath.Join(tc.ChannelDir, name)
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		data, err := os.ReadFile(fpath)
		got = string(data)
		if err == nil && strings.Contains(got, want) {
			return nil
		}
	}
	return fmt.Errorf("%s does not contain %q; got %q", name, want, got)
}

// repoFileShouldBe polls a repo file until it holds exactly want, where
// \n stands for a newline.
func (tc *TestContext) repoFileShouldBe(name, want string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	want = strings.ReplaceAll(want, `\n`, "\n")
	fpath := filepath.Join(tc.ChannelDir, name)
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		data, err := os.ReadFile(fpath)
		got = string(data)
		if err == nil && got == want {
			return nil
		}
	}
	return fmt.Errorf("%s is %q, want %q", name, got, want)
}

// repoFileShouldExist polls until a repo path exists, or is gone.
func (tc *TestContext) repoFileShouldExist(name, state string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	want := state == "exist"
	fpath := filepath.Join(tc.ChannelDir, name)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		_, err := os.Stat(fpath)
		if (err == nil) == want {
			return nil
		}
	}
	return fmt.Errorf("%s: want %s", name, state)
}

// commitAllInRepo stages everything in the channel's repo and commits it.
// The message may carry "\n" escapes so a scenario can give it a body.
func (tc *TestContext) commitAllInRepo(msg string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	for _, args := range [][]string{
		{"-C", tc.ChannelDir, "add", "-A"},
		{"-C", tc.ChannelDir, "commit", "-m", strings.ReplaceAll(msg, `\n`, "\n")},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %s: %w", args, out, err)
		}
	}
	return nil
}

// removeQueuedViaAPI deletes each message waiting in the channel's queue, the
// way another window's "Remove from queue" would.
func (tc *TestContext) removeQueuedViaAPI() error {
	if err := tc.doRequest(http.MethodGet, "/api/channels/{channel_id}/queued", ""); err != nil {
		return err
	}
	var queued struct {
		Messages []struct {
			MsgID string `json:"msg_id"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(tc.LastBody, &queued); err != nil {
		return fmt.Errorf("decoding queue: %w", err)
	}
	if len(queued.Messages) == 0 {
		return fmt.Errorf("queue is empty")
	}
	for _, m := range queued.Messages {
		if err := tc.doRequest(http.MethodDelete, "/api/messages/"+url.PathEscape(m.MsgID)+"?channel_id={channel_id}", ""); err != nil {
			return err
		}
		if tc.LastStatus != http.StatusNoContent {
			return fmt.Errorf("deleting %s: status %d: %s", m.MsgID, tc.LastStatus, tc.LastBody)
		}
	}
	return nil
}

// createPDF writes a minimal PDF with `pages` pages into the channel's repo,
// each showing "<text> <n>" in Helvetica, for the editor's PDF viewer.
func (tc *TestContext) createPDF(pages int, name, text string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	return os.WriteFile(filepath.Join(tc.ChannelDir, name), minimalPDF(pages, text), 0o644)
}

// minimalPDF builds a valid PDF by hand: catalog, page tree, one shared font,
// then a page + content stream per page, and a byte-exact xref table.
func minimalPDF(pages int, text string) []byte {
	// Object numbers: 1 catalog, 2 page tree, 3 font, then page/content pairs.
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // page tree, filled in once the kids are known
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	kids := make([]string, 0, pages)
	for i := 1; i <= pages; i++ {
		pageObj := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObj))
		content := fmt.Sprintf("BT /F1 24 Tf 72 720 Td (%s %d) Tj ET", text, i)
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", pageObj+1),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		)
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(b.String())
}

// createDiskOnlyWorktree creates a raw git worktree on disk without importing
// it through the Loop API, so it appears as a non-imported entry in the panel.
func (tc *TestContext) createDiskOnlyWorktree(name, branch string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	wtPath := filepath.Join(tc.ChannelDir, ".worktrees", name)
	out, err := exec.Command("git", "-C", tc.ChannelDir, "worktree", "add", wtPath, "-b", name, branch).CombinedOutput()
	if err != nil {
		return fmt.Errorf("creating git worktree: %s: %w", out, err)
	}
	return nil
}

func (tc *TestContext) addShortcutViaAPI(name, prompt string) error {
	payload := map[string]string{
		"action":      "add",
		"name":        name,
		"description": name,
		"prompt":      prompt,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/shortcuts", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusNoContent {
		return fmt.Errorf("failed to add shortcut: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	tc.CreatedShortcutNames = append(tc.CreatedShortcutNames, name)
	return nil
}

// clearAllShortcutsViaAPI deletes every prompt shortcut currently configured
// on the daemon. Used by scenarios that need to assert the empty-list state
// without being affected by built-in seeds (e.g. the "builtin code review"
// shortcut seeded by fsmigrate on first launch).
func (tc *TestContext) clearAllShortcutsViaAPI() error {
	if err := tc.doRequest(http.MethodGet, "/api/shortcuts", ""); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to list shortcuts: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	var shortcuts []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(tc.LastBody, &shortcuts); err != nil {
		return fmt.Errorf("decoding shortcuts list: %w", err)
	}
	for _, sc := range shortcuts {
		body := fmt.Sprintf(`{"action":"delete","name":%q}`, sc.Name)
		if err := tc.doRequest(http.MethodPost, "/api/shortcuts", body); err != nil {
			return err
		}
		if tc.LastStatus != http.StatusNoContent {
			return fmt.Errorf("failed to delete shortcut %q: status %d, body: %s", sc.Name, tc.LastStatus, string(tc.LastBody))
		}
	}
	return nil
}

func (tc *TestContext) addBashShortcutViaAPI(name, command string) error {
	payload := map[string]string{
		"action":      "add",
		"name":        name,
		"description": name,
		"command":     command,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/bash-shortcuts", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusNoContent {
		return fmt.Errorf("failed to add bash shortcut: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	tc.CreatedBashShortcutNames = append(tc.CreatedBashShortcutNames, name)
	return nil
}

// clearAllBashShortcutsViaAPI deletes every bash shortcut currently
// configured on the daemon. Mirror of clearAllShortcutsViaAPI for the
// /api/bash-shortcuts endpoint.
func (tc *TestContext) clearAllBashShortcutsViaAPI() error {
	if err := tc.doRequest(http.MethodGet, "/api/bash-shortcuts", ""); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("failed to list bash shortcuts: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	var shortcuts []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(tc.LastBody, &shortcuts); err != nil {
		return fmt.Errorf("decoding bash shortcuts list: %w", err)
	}
	for _, sc := range shortcuts {
		body := fmt.Sprintf(`{"action":"delete","name":%q}`, sc.Name)
		if err := tc.doRequest(http.MethodPost, "/api/bash-shortcuts", body); err != nil {
			return err
		}
		if tc.LastStatus != http.StatusNoContent {
			return fmt.Errorf("failed to delete bash shortcut %q: status %d, body: %s", sc.Name, tc.LastStatus, string(tc.LastBody))
		}
	}
	return nil
}

// clearLeftoverChannels deletes every channel and thread but the shared
// sample project's: those an earlier scenario left behind, such as one created
// through the UI or a task thread its run created after cleanup. Recent lists
// sessions from the whole daemon, so a leftover with activity shows in it.
func (tc *TestContext) clearLeftoverChannels() error {
	type channel struct {
		ID       string `json:"channel_id"`
		ParentID string `json:"parent_id"`
	}
	list := func() ([]channel, error) {
		if err := tc.doRequest(http.MethodGet, "/api/channels", ""); err != nil {
			return nil, err
		}
		if tc.LastStatus != http.StatusOK {
			return nil, fmt.Errorf("failed to list channels: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
		}
		var channels []channel
		if err := json.Unmarshal(tc.LastBody, &channels); err != nil {
			return nil, fmt.Errorf("decoding channel list: %w", err)
		}
		return channels, nil
	}
	keep := func(id, parentID string) bool {
		return sampleProject.channelID != "" && (id == sampleProject.channelID || parentID == sampleProject.channelID)
	}
	channels, err := list()
	if err != nil {
		return err
	}
	// Threads first: a thread whose parent is gone isn't deleted with it.
	for _, threads := range []bool{true, false} {
		for _, ch := range channels {
			if keep(ch.ID, ch.ParentID) || (ch.ParentID != "") != threads {
				continue
			}
			path := "/api/channels/" + ch.ID
			if threads {
				path = "/api/threads/" + ch.ID
			}
			if err := tc.doRequest(http.MethodDelete, path, ""); err != nil {
				return err
			}
		}
	}
	if channels, err = list(); err != nil {
		return err
	}
	for _, ch := range channels {
		if !keep(ch.ID, ch.ParentID) {
			return fmt.Errorf("channel %s is still listed after deleting it", ch.ID)
		}
	}
	return nil
}

// --- Ticket steps ---

func (tc *TestContext) createTicketViaAPI(title, ticketType string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	payload := map[string]any{
		"dir":   tc.ChannelDir,
		"title": title,
		"type":  ticketType,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/tickets", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create ticket: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

// --- WebSocket steps ---

func (tc *TestContext) connectEventsWS() error {
	return tc.dialEventsWS("bdd-test")
}

// connectChannelEventsWS subscribes to the events of the scenario's channel.
func (tc *TestContext) connectChannelEventsWS() error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'a channel exists for directory' step first")
	}
	return tc.dialEventsWS(tc.ChannelID)
}

func (tc *TestContext) dialEventsWS(channels string) error {
	wsURL := strings.Replace(tc.BaseURL, "http://", "ws://", 1) + "/api/ws?channels=" + url.QueryEscape(channels)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, apiauth.AuthHeader(apiToken()))
	if err != nil {
		return fmt.Errorf("connecting to WebSocket: %w", err)
	}
	tc.WSConn = conn
	tc.WSMessages = make(chan []byte, 256)

	// The server finishes the upgrade before it adds the connection to its
	// hub, so an event sent right after Dial can miss it. Its read loop, which
	// answers pings, starts only once the connection is added, so a pong
	// means the next event will arrive.
	ponged := make(chan struct{})
	var once sync.Once
	conn.SetPongHandler(func(string) error {
		once.Do(func() { close(ponged) })
		return nil
	})
	go func() {
		defer close(tc.WSMessages)
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			tc.WSMessages <- msg
		}
	}()
	if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
		return fmt.Errorf("pinging WebSocket: %w", err)
	}
	select {
	case <-ponged:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("WebSocket was not subscribed within 5s")
	}
}

func (tc *TestContext) assertWSConnected() error {
	if tc.WSConn == nil {
		return fmt.Errorf("WebSocket connection is not established")
	}
	return nil
}

func (tc *TestContext) closeWS() error {
	if tc.WSConn != nil {
		err := tc.WSConn.Close()
		tc.WSConn = nil
		return err
	}
	return nil
}

func (tc *TestContext) waitForWSEventOfType(timeout, eventType string) error {
	if tc.WSConn == nil {
		return fmt.Errorf("WebSocket not connected")
	}
	dur, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	expired := time.After(dur)
	for {
		var msg []byte
		select {
		case m, ok := <-tc.WSMessages:
			if !ok {
				return fmt.Errorf("waiting for WS event %q: connection closed", eventType)
			}
			msg = m
		case <-expired:
			return fmt.Errorf("waiting for WS event %q: none within %s", eventType, dur)
		}
		var evt map[string]any
		if json.Unmarshal(msg, &evt) == nil {
			if t, _ := evt["type"].(string); t == eventType {
				tc.LastWSEvent = evt
				return nil
			}
		}
	}
}

func (tc *TestContext) assertWSEventDataField(field, expected string) error {
	if tc.LastWSEvent == nil {
		return fmt.Errorf("no WebSocket event captured")
	}
	data, _ := tc.LastWSEvent["data"].(map[string]any)
	if data == nil {
		return fmt.Errorf("WebSocket event has no data field")
	}
	actual := fmt.Sprintf("%v", data[field])
	if actual != expected {
		return fmt.Errorf("WS event data %q: expected %q, got %q", field, expected, actual)
	}
	return nil
}

func (tc *TestContext) assertWSEventDataFieldNotEmpty(field string) error {
	if tc.LastWSEvent == nil {
		return fmt.Errorf("no WebSocket event captured")
	}
	data, _ := tc.LastWSEvent["data"].(map[string]any)
	if data == nil {
		return fmt.Errorf("WebSocket event has no data field")
	}
	val, ok := data[field]
	if !ok || val == nil || fmt.Sprintf("%v", val) == "" || fmt.Sprintf("%v", val) == "0" {
		return fmt.Errorf("WS event data %q is empty or missing", field)
	}
	return nil
}

// --- Polling steps ---

func (tc *TestContext) waitForTaskStopRunning(timeout string) error {
	if tc.TaskID == "" {
		return fmt.Errorf("no task_id set")
	}
	dur, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	deadline := time.Now().Add(dur)

	// Poll until the task is no longer running. The task may complete before we
	// ever observe running=true (fast failures), so we also accept run log
	// entries as evidence the task ran and finished.
	sawRunning := false
	for time.Now().Before(deadline) {
		if err := tc.doRequest(http.MethodGet, "/api/tasks/"+tc.TaskID, ""); err != nil {
			return err
		}
		running, ok := tc.LastJSON["running"].(bool)
		if ok && running {
			sawRunning = true
		}
		if ok && !running {
			if sawRunning {
				return nil
			}
			// Task may have completed before we first polled.
			if tc.taskHasRunLogs() {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("task %s still running after %s", tc.TaskID, timeout)
}

// taskHasRunLogs checks if the current task has any run log entries, indicating
// that the task ran and completed (possibly before polling could observe running=true).
func (tc *TestContext) taskHasRunLogs() bool {
	if err := tc.doRequest(http.MethodGet, "/api/tasks/"+tc.TaskID+"/runs", ""); err != nil {
		return false
	}
	var runs []any
	if err := json.Unmarshal(tc.LastBody, &runs); err != nil {
		return false
	}
	return len(runs) > 0
}

// --- Worktree task setup ---

func (tc *TestContext) setupWorkflowTaskViaAPINoInputs(workflowName, schedule string) error {
	return tc.createWorkflowTask(workflowName, "{}", schedule)
}

// startWorkflowRunViaAPI immediately starts a workflow run for the sample
// project (by dir_path, since the docs sample channel leaves ChannelID unset),
// so the Workflows panel/tab shows a real run instead of an empty state.
func (tc *TestContext) startWorkflowRunViaAPI(workflowName string) error {
	payload := map[string]any{
		"workflow_name": workflowName,
		"dir_path":      tc.ChannelDir,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/workflows/runs", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to start workflow run: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

func (tc *TestContext) setupWorkflowTaskViaAPIWithInputs(workflowName, schedule string, body *godog.DocString) error {
	return tc.createWorkflowTask(workflowName, strings.TrimSpace(body.Content), schedule)
}

func (tc *TestContext) createWorkflowTask(workflowName, inputs, schedule string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]any{
		"channel_id":      tc.ChannelID,
		"schedule":        schedule,
		"type":            "interval",
		"prompt":          "",
		"workflow_name":   workflowName,
		"workflow_inputs": inputs,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/tasks", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create workflow task: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["id"]; ok {
			tc.TaskID = fmt.Sprintf("%v", id)
			tc.CreatedTaskIDs = append(tc.CreatedTaskIDs, tc.TaskID)
		}
	}
	return nil
}

func (tc *TestContext) setupWorktreeTaskViaAPI(prompt, schedule string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload := map[string]any{
		"channel_id": tc.ChannelID,
		"prompt":     prompt,
		"schedule":   schedule,
		"type":       "interval",
		"worktree":   true,
	}
	b, _ := json.Marshal(payload)
	if err := tc.doRequest(http.MethodPost, "/api/tasks", string(b)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK && tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("failed to create worktree task: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	if tc.LastJSON != nil {
		if id, ok := tc.LastJSON["id"]; ok {
			tc.TaskID = fmt.Sprintf("%v", id)
			tc.CreatedTaskIDs = append(tc.CreatedTaskIDs, tc.TaskID)
		}
	}
	return nil
}

// seedLearnThread gives the current channel its hidden learn thread, as the
// daemon does before a channel's first learn pass. Nothing in the API creates
// one (only a finished run with learn on does), so the row is written straight
// into the daemon's database (LOOP_DB_PATH). With it in place, proposals can
// be filed through the real POST /api/channels/{learn_channel_id}/learn/proposals.
// Deleting the channel at cleanup removes the thread and its proposals.
func (tc *TestContext) seedLearnThread() error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	id := "learn-bdd-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := db.NewSQLiteStoreFromDB(sqlDB).InsertHiddenThread(context.Background(), &db.Channel{
		ChannelID: id,
		Name:      "learn: " + tc.ChannelID,
		DirPath:   tc.ChannelDir,
		ParentID:  tc.ChannelID,
		Platform:  types.PlatformLocal,
		Kind:      db.ChannelKindLearn,
	}); err != nil {
		return fmt.Errorf("inserting learn thread: %w", err)
	}
	tc.LearnChannelID = id
	return nil
}

// seedLearnThreadMessage writes a processed bot message into the seeded
// learn thread, as a pass's reply would leave there. It goes straight into
// the daemon's database: posting one through the API would start a run.
func (tc *TestContext) seedLearnThreadMessage(doc *godog.DocString) error {
	if tc.LearnChannelID == "" {
		return fmt.Errorf("no learn thread; use 'the current channel has a learn thread' first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	if err := db.NewSQLiteStoreFromDB(sqlDB).InsertMessage(context.Background(), &db.Message{
		ChannelID:   tc.LearnChannelID,
		MsgID:       "learn-bdd-msg-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		AuthorID:    "bot",
		AuthorName:  "bot",
		Content:     doc.Content,
		IsBot:       true,
		IsProcessed: true,
		CreatedAt:   time.Now().UTC(),
	}); err != nil {
		return fmt.Errorf("inserting learn thread message: %w", err)
	}
	return nil
}

// withdrawLearnProposal withdraws the current channel's proposal with the
// given title through the real POST /api/channels/{learn_channel_id}/learn/proposals,
// as a learn pass does. The id is looked up by title, since the step that
// filed it doesn't keep it.
func (tc *TestContext) withdrawLearnProposal(title, reason string) error {
	if tc.LearnChannelID == "" {
		return fmt.Errorf("no learn thread; use 'the current channel has a learn thread' first")
	}
	if err := tc.doRequest("GET", "/api/channels/{channel_id}/learn/proposals", ""); err != nil {
		return err
	}
	var list struct {
		Proposals []db.LearnProposal `json:"proposals"`
	}
	if err := json.Unmarshal(tc.LastBody, &list); err != nil {
		return fmt.Errorf("decoding proposals: %w (body: %s)", err, tc.LastBody)
	}
	var id int64
	for _, p := range list.Proposals {
		if p.Title == title {
			id = p.ID
		}
	}
	if id == 0 {
		return fmt.Errorf("no proposal titled %q", title)
	}
	body, _ := json.Marshal(map[string]any{"withdraw": []map[string]any{{"id": id, "reason": reason}}})
	if err := tc.doRequest("POST", "/api/channels/{learn_channel_id}/learn/proposals", string(body)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusCreated {
		return fmt.Errorf("withdrawing proposal %d: status %d: %s", id, tc.LastStatus, tc.LastBody)
	}
	return nil
}

// useSideChat makes the current channel's only side chat (a chat-side
// pane's) the current channel, for the steps after it to seed and inject
// into.
func (tc *TestContext) useSideChat() error {
	if err := tc.doRequest("GET", "/api/channels/{channel_id}/side-chats", ""); err != nil {
		return err
	}
	var sides []db.Channel
	if err := json.Unmarshal(tc.LastBody, &sides); err != nil {
		return fmt.Errorf("decoding side chats: %w: %s", err, tc.LastBody)
	}
	if len(sides) != 1 {
		return fmt.Errorf("want one side chat, got %d: %s", len(sides), tc.LastBody)
	}
	tc.ChannelID = sides[0].ChannelID
	return nil
}

// seedExplainTurn writes a finished turn into the current channel: the
// user's prompt and the bot's reply to it, both processed, as a run leaves
// them. The reply's msg_id is {explain_msg_id}. They go straight into the
// daemon's database: posting a prompt through the API would start a run.
// seedAddedMessage stores content as a message written into the running
// turn of the current channel's live session, waiting for the agent to take
// it in: queued, but not triggered.
func (tc *TestContext) seedAddedMessage(content string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	tc.AddedUUID = "bdd-add-" + suffix
	return db.NewSQLiteStoreFromDB(sqlDB).InsertMessage(context.Background(), &db.Message{
		ChannelID:  tc.ChannelID,
		MsgID:      "bdd-added-" + suffix,
		AuthorID:   "user",
		AuthorName: "tester",
		Content:    content,
		AddUUID:    tc.AddedUUID,
		CreatedAt:  time.Now().UTC(),
	})
}

// takeAddedMessage does what the live session's echo of the seeded added
// message does: marks it taken in and tells the chat.
func (tc *TestContext) takeAddedMessage() error {
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	msgID, err := db.NewSQLiteStoreFromDB(sqlDB).TakeAddedMessage(context.Background(), tc.ChannelID, tc.AddedUUID)
	if err != nil {
		return err
	}
	if msgID == "" {
		return fmt.Errorf("no message added under %s", tc.AddedUUID)
	}
	return tc.injectEventWithData("message.taken", "the channel", &godog.DocString{Content: `{"msg_id":"` + msgID + `"}`})
}

// quickReplyToAddedMessage does what the live session's quick_reply line
// for the seeded added message does: stores text as its quick reply and
// tells the chat.
func (tc *TestContext) quickReplyToAddedMessage(text string) error {
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	at := time.Now().UTC()
	msgID, err := db.NewSQLiteStoreFromDB(sqlDB).SetQuickReply(context.Background(), tc.ChannelID, tc.AddedUUID, text, at)
	if err != nil {
		return err
	}
	if msgID == "" {
		return fmt.Errorf("no message added under %s", tc.AddedUUID)
	}
	data, err := json.Marshal(events.MessageQuickReplyData{MsgID: msgID, Text: text, At: at})
	if err != nil {
		return err
	}
	return tc.injectEventWithData("message.quick_reply", "the channel", &godog.DocString{Content: string(data)})
}

func (tc *TestContext) seedExplainTurn(prompt, reply string) error {
	return tc.seedTurn(prompt, reply, "")
}

// seedTurnInSession seeds a finished turn as seedExplainTurn does, but with
// the reply's place in agent session sessionID recorded, as a run leaves it:
// a learn pass or explanation over it forks that session cut at the reply.
// The turn's msg_id is also {turn_N_msg_id}, N counting the scenario's
// turns from 1.
func (tc *TestContext) seedTurnInSession(prompt, reply, sessionID string) error {
	return tc.seedTurn(prompt, reply, sessionID)
}

func (tc *TestContext) seedTurn(prompt, reply, sessionID string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	store := db.NewSQLiteStoreFromDB(sqlDB)
	// A run's messages belong to the channel's chat.
	ch, err := store.GetChannel(context.Background(), tc.ChannelID)
	if err != nil || ch == nil {
		return fmt.Errorf("looking up channel %s: %v", tc.ChannelID, err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	now := time.Now().UTC()
	user := &db.Message{
		ChatID:      ch.ID,
		ChannelID:   tc.ChannelID,
		MsgID:       "explain-bdd-prompt-" + suffix,
		AuthorID:    "user",
		AuthorName:  "tester",
		Content:     prompt,
		IsProcessed: true,
		CreatedAt:   now,
	}
	if err := store.InsertMessage(context.Background(), user); err != nil {
		return fmt.Errorf("inserting the turn's prompt: %w", err)
	}
	bot := &db.Message{
		ChatID:       ch.ID,
		ChannelID:    tc.ChannelID,
		MsgID:        "explain-bdd-reply-" + suffix,
		AuthorID:     "bot",
		AuthorName:   "bot",
		Content:      reply,
		IsBot:        true,
		IsProcessed:  true,
		TriggerMsgID: user.MsgID,
		CreatedAt:    now.Add(time.Second),
	}
	if sessionID != "" {
		bot.SessionID = sessionID
		bot.TranscriptUUID = "bdd-uuid-" + suffix
	}
	if sessionID != "" {
		tc.SeededTurns = append(tc.SeededTurns, seededTurn{prompt: prompt, reply: reply, uuid: bot.TranscriptUUID})
	}
	if err := store.InsertMessage(context.Background(), bot); err != nil {
		return fmt.Errorf("inserting the turn's reply: %w", err)
	}
	tc.ExplainMsgID = bot.MsgID
	tc.TurnMsgIDs = append(tc.TurnMsgIDs, bot.MsgID)
	return nil
}

// assertLearnPassesPerTurn lists the current channel's learn passes and
// checks the seeded turns a and b (counted from 1) each have exactly one,
// and that no pass was superseded: passes queue in the learn thread and
// each runs in turn, whatever state the run then ends in.
func (tc *TestContext) assertLearnPassesPerTurn(a, b int) error {
	if err := tc.doRequest("GET", "/api/channels/{channel_id}/learn/passes", ""); err != nil {
		return err
	}
	var res struct {
		Passes []db.LearnPass `json:"passes"`
	}
	if err := json.Unmarshal(tc.LastBody, &res); err != nil {
		return fmt.Errorf("decoding learn passes: %w: %s", err, tc.LastBody)
	}
	perTurn := map[string]int{}
	for _, p := range res.Passes {
		if p.Status == db.LearnPassSuperseded {
			return fmt.Errorf("learn pass %d over %s was superseded: %s", p.ID, p.MessageID, tc.LastBody)
		}
		perTurn[p.MessageID]++
	}
	for _, n := range []int{a, b} {
		if n < 1 || n > len(tc.TurnMsgIDs) {
			return fmt.Errorf("no turn %d; the scenario seeded %d", n, len(tc.TurnMsgIDs))
		}
		if got := perTurn[tc.TurnMsgIDs[n-1]]; got != 1 {
			return fmt.Errorf("turn %d has %d learn passes, want 1: %s", n, got, tc.LastBody)
		}
	}
	return nil
}

// seedExplanation stores a done explanation of the seeded turn, with the doc
// string as its content, in the channel's hidden explain thread
// ({explain_channel_id}), as a finished explain run leaves it. Nothing in
// the API writes one without running an agent, so it goes straight into the
// daemon's database. Deleting the channel at cleanup removes both.
func (tc *TestContext) seedExplanation(doc *godog.DocString) error {
	if tc.ExplainMsgID == "" {
		return fmt.Errorf("no turn; use 'the current channel has a finished turn' first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	store := db.NewSQLiteStoreFromDB(sqlDB)
	ctx := context.Background()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	if tc.ExplainChannelID == "" {
		id := "explain-bdd-" + suffix
		if err := store.InsertHiddenThread(ctx, &db.Channel{
			ChannelID: id,
			Name:      "explain: " + tc.ChannelID,
			DirPath:   tc.ChannelDir,
			ParentID:  tc.ChannelID,
			Platform:  types.PlatformLocal,
			Kind:      db.ChannelKindExplain,
		}); err != nil {
			return fmt.Errorf("inserting explain thread: %w", err)
		}
		tc.ExplainChannelID = id
	}
	e, _, err := store.QueueExplanation(ctx, &db.Explanation{
		ChannelID:        tc.ChannelID,
		MessageID:        tc.ExplainMsgID,
		ExplainChannelID: tc.ExplainChannelID,
		TriggerMsgID:     "explain-bdd-trigger-" + suffix,
	})
	if err != nil {
		return fmt.Errorf("queueing explanation: %w", err)
	}
	if err := store.UpdateExplanation(ctx, e.ID, db.ExplainDone, doc.Content, ""); err != nil {
		return fmt.Errorf("finishing explanation: %w", err)
	}
	return nil
}

// seedLearnPass records a learn pass over the seeded turn in the channel's
// learn thread, with the given status, as maybeLearn and the pass's run
// leave it. Proposals the learn thread files meanwhile (running or done)
// belong to it. Nothing in the API writes one without running an agent, so
// it goes straight into the daemon's database.
func (tc *TestContext) seedLearnPass(status string) error {
	if tc.ExplainMsgID == "" || tc.LearnChannelID == "" {
		return fmt.Errorf("no turn or learn thread; use 'the current channel has a finished turn' and 'the current channel has a learn thread' first")
	}
	sqlDB, err := openDaemonDB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	store := db.NewSQLiteStoreFromDB(sqlDB)
	ctx := context.Background()
	p, err := store.InsertLearnPass(ctx, &db.LearnPass{
		ChannelID:      tc.ChannelID,
		MessageID:      tc.ExplainMsgID,
		LearnChannelID: tc.LearnChannelID,
		TriggerMsgID:   "learn-bdd-trigger-" + strconv.FormatInt(time.Now().UnixNano(), 36),
	})
	if err != nil {
		return fmt.Errorf("inserting learn pass: %w", err)
	}
	if status == p.Status {
		return nil
	}
	if err := store.UpdateLearnPass(ctx, p.ID, status, ""); err != nil {
		return fmt.Errorf("setting learn pass status: %w", err)
	}
	return nil
}

// openDaemonDB opens the daemon's database (LOOP_DB_PATH) for rows no API
// writes.
func openDaemonDB() (*sql.DB, error) {
	dbPath := os.Getenv("LOOP_DB_PATH")
	if dbPath == "" {
		return nil, fmt.Errorf("LOOP_DB_PATH is not set; scripts/test-component.sh exports the daemon's database path")
	}
	sqlDB, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("opening daemon database: %w", err)
	}
	return sqlDB, nil
}

// --- Config history steps ---

type configRevisionSummary struct {
	ID     int64  `json:"id"`
	Source string `json:"source"`
}

type configHistory struct {
	Revisions []configRevisionSummary `json:"revisions"`
	Missing   bool                    `json:"missing"`
}

// globalConfigHistory lists the global config's revisions, newest first.
func (tc *TestContext) globalConfigHistory() ([]configRevisionSummary, error) {
	h, err := tc.globalLoopFileHistory("")
	if err != nil {
		return nil, err
	}
	return h.Revisions, nil
}

// globalLoopFileHistory returns the history of a file of the global .loop
// dir, the config when file is empty.
func (tc *TestContext) globalLoopFileHistory(file string) (*configHistory, error) {
	path := "/api/config/history"
	if file != "" {
		path += "?" + url.Values{"file": {file}}.Encode()
	}
	if err := tc.doRequest(http.MethodGet, path, ""); err != nil {
		return nil, err
	}
	if tc.LastStatus != http.StatusOK {
		return nil, fmt.Errorf("listing config history: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	var resp configHistory
	if err := json.Unmarshal(tc.LastBody, &resp); err != nil {
		return nil, fmt.Errorf("decoding config history: %w", err)
	}
	return &resp, nil
}

// rememberNewestConfigRevision names the global config's newest revision,
// waiting for the daemon's startup scan to record one.
func (tc *TestContext) rememberNewestConfigRevision(name string) error {
	return tc.rememberNewestRevision("", name, 10*time.Second)
}

// rememberNewestLoopFileRevision names the newest revision of a file of
// the global .loop dir. An edit outside Loop is recorded by the daemon's
// scan, which runs every minute: each second in these tests, but the
// wait still covers a daemon started without LOOP_SCAN_INTERVAL.
func (tc *TestContext) rememberNewestLoopFileRevision(file, name string) error {
	return tc.rememberNewestRevision(file, name, 75*time.Second)
}

// rememberNewestRevision names the newest revision of a file of the global
// .loop dir, waiting up to timeout for one to be recorded.
func (tc *TestContext) rememberNewestRevision(file, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		h, err := tc.globalLoopFileHistory(file)
		if err != nil {
			return err
		}
		if len(h.Revisions) > 0 {
			if tc.ConfigRevisions == nil {
				tc.ConfigRevisions = map[string]int64{}
			}
			tc.ConfigRevisions[name] = h.Revisions[0].ID
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%q has no revisions", cmp.Or(file, "config.json"))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// globalLoopFile returns the path of a file of the global .loop dir, the
// global config's dir.
func (tc *TestContext) globalLoopFile(file string) (string, error) {
	path, _, err := tc.globalConfigFile()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), filepath.FromSlash(file)), nil
}

// writeGlobalLoopFile writes a file of the global .loop dir directly, as an
// editor outside Loop would.
func (tc *TestContext) writeGlobalLoopFile(content, file string) error {
	path, err := tc.globalLoopFile(file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content+"\n"), 0o644)
}

// saveToolImage puts an image where the daemon keeps those the channel's tools
// returned.
func (tc *TestContext) saveToolImage(name string) error {
	path, err := tc.globalLoopFile(filepath.Join("tool-images", "c-"+tc.ChannelID, name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 640, 400))); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

func (tc *TestContext) deleteGlobalLoopFile(file string) error {
	path, err := tc.globalLoopFile(file)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

func (tc *TestContext) assertLoopFileHistoryMissing(file string) error {
	h, err := tc.globalLoopFileHistory(file)
	if err != nil {
		return err
	}
	if !h.Missing {
		return fmt.Errorf("%q history: want missing", file)
	}
	return nil
}

func (tc *TestContext) assertGlobalLoopFileContains(file, want string) error {
	path, err := tc.globalLoopFile(file)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), want) {
		return fmt.Errorf("%q: want %q in %q", file, want, string(data))
	}
	return nil
}

// globalConfigFile returns the global config's path and raw content.
func (tc *TestContext) globalConfigFile() (string, string, error) {
	if err := tc.doRequest(http.MethodGet, "/api/config", ""); err != nil {
		return "", "", err
	}
	if tc.LastStatus != http.StatusOK {
		return "", "", fmt.Errorf("getting global config: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	path, _ := tc.LastJSON["path"].(string)
	raw, _ := tc.LastJSON["raw"].(string)
	if path == "" {
		return "", "", fmt.Errorf("global config response has no path: %s", string(tc.LastBody))
	}
	return path, raw, nil
}

// withLine returns content with line appended on a line of its own.
func withLine(content, line string) string {
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + line + "\n"
}

// saveGlobalConfigAppending saves the global config through the API, as
// Settings does, with line appended.
func (tc *TestContext) saveGlobalConfigAppending(line string) error {
	_, raw, err := tc.globalConfigFile()
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"content": withLine(raw, line)})
	if err != nil {
		return err
	}
	if err := tc.doRequest(http.MethodPut, "/api/config", string(body)); err != nil {
		return err
	}
	if tc.LastStatus != http.StatusOK {
		return fmt.Errorf("saving global config: status %d, body: %s", tc.LastStatus, string(tc.LastBody))
	}
	return nil
}

// appendToGlobalConfigFile writes the global config file directly, as an
// editor outside Loop would.
func (tc *TestContext) appendToGlobalConfigFile(line string) error {
	path, raw, err := tc.globalConfigFile()
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(withLine(raw, line)), 0644)
}

// assertConfigHistoryStartsWith checks the sources of the global config's
// newest revisions, given newest first and comma separated.
func (tc *TestContext) assertConfigHistoryStartsWith(sources string) error {
	var want []string
	for _, s := range strings.Split(tc.resolvePlaceholders(sources), ",") {
		want = append(want, strings.TrimSpace(s))
	}
	revs, err := tc.globalConfigHistory()
	if err != nil {
		return err
	}
	var got []string
	for _, r := range revs {
		got = append(got, r.Source)
	}
	if len(got) < len(want) || strings.Join(got[:len(want)], ", ") != strings.Join(want, ", ") {
		return fmt.Errorf("global config history sources: want %v first, got %v", want, got)
	}
	return nil
}
