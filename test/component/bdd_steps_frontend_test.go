//go:build component

package component

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/cucumber/godog"
	"github.com/radutopala/loop/internal/browser"
)

// chromeManager is a package-level singleton that manages a single Chrome
// process shared across all frontend scenarios in a test run.
var chromeManager struct {
	mu            sync.Mutex
	allocCtx      context.Context
	allocCancel   context.CancelFunc
	browserCtx    context.Context    // the one browser connection every scenario's tab is created from
	browserCancel context.CancelFunc // cancel for browserCtx
	started       bool
	remote        bool // true when using remote allocator (host browser mode)
	// output keeps the tail of what the launched Chromium processes print, so
	// a tab that loses its browser can show why. chromedp drops it otherwise.
	output *chromeOutput
}

// chromeOutputMax is how much of Chromium's output chromeOutput keeps.
const chromeOutputMax = 32 << 10

// chromeOutput keeps the last chromeOutputMax bytes written to it, each line
// stamped with the time it arrived.
type chromeOutput struct {
	mu      sync.Mutex
	buf     []byte
	partial bool // the last write ended mid-line
}

func (o *chromeOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, line := range bytes.SplitAfter(p, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		// The container has no D-Bus, and Chromium says so on every launch;
		// those lines would push the useful ones out of the tail.
		if !o.partial && bytes.Contains(line, []byte("ERROR:dbus/")) && line[len(line)-1] == '\n' {
			continue
		}
		if !o.partial {
			o.buf = append(o.buf, time.Now().UTC().Format("15:04:05.000 ")...)
		}
		o.buf = append(o.buf, line...)
		o.partial = line[len(line)-1] != '\n'
	}
	if over := len(o.buf) - chromeOutputMax; over > 0 {
		o.buf = append(o.buf[:0], o.buf[over:]...)
	}
	return len(p), nil
}

func (o *chromeOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.buf)
}

// ensureChrome starts a headless Chromium process or connects to a host
// browser via CDP, depending on the CHROME_CDP_URL environment variable.
func ensureChrome() error {
	chromeManager.mu.Lock()
	defer chromeManager.mu.Unlock()

	if chromeManager.started {
		if chromeManager.remote || chromeManager.browserCtx.Err() == nil {
			return nil
		}
		// The shared headless browser is gone: it crashed, which fails the
		// scenario it was in. Start another for the scenarios after it.
		fmt.Fprintln(os.Stderr, "[chrome] headless Chromium exited; starting a new one")
		chromeManager.browserCancel()
		chromeManager.allocCancel()
		chromeManager.started = false
	}

	// Host browser mode: connect to an existing Chrome via CDP WebSocket.
	// We dial once and reuse that connection for all scenario tabs, avoiding
	// repeated permission prompts (same approach as the host browser provider).
	if cdpURL := os.Getenv("CHROME_CDP_URL"); cdpURL != "" {
		wsURL := cdpURL
		if cdpURL == "auto" {
			discovered, err := browser.DiscoverWSEndpoint()
			if err != nil {
				return fmt.Errorf("auto-discovering Chrome CDP endpoint: %w", err)
			}
			wsURL = discovered
		}
		chromeManager.allocCtx, chromeManager.allocCancel = chromedp.NewRemoteAllocator(
			context.Background(), wsURL)
		// Establish the single WS connection; subsequent tabs reuse it.
		chromeManager.browserCtx, chromeManager.browserCancel = chromedp.NewContext(chromeManager.allocCtx)
		if err := chromedp.Run(chromeManager.browserCtx); err != nil {
			chromeManager.browserCancel()
			chromeManager.allocCancel()
			return fmt.Errorf("connecting to host Chrome at %s: %w", wsURL, err)
		}
		chromeManager.remote = true
		chromeManager.started = true
		return nil
	}

	// Default: launch headless Chromium.
	chromeBin := "chromium"
	if _, err := exec.LookPath(chromeBin); err != nil {
		chromeBin = "chromium-browser"
		if _, err := exec.LookPath(chromeBin); err != nil {
			chromeBin = "google-chrome"
			if _, err := exec.LookPath(chromeBin); err != nil {
				return fmt.Errorf("no chromium/chrome binary found in PATH")
			}
		}
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromeBin),
		chromedp.NoSandbox,
		chromedp.DisableGPU,
		chromedp.Flag("headless", "new"),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-software-rasterizer", true),
		chromedp.Flag("disable-background-networking", true),
		chromedp.WindowSize(1280, 800),
	)
	if os.Getenv("LOOP_DOCS_CAPTURE") != "" {
		// Render at 2x device pixels so the recorded MP4 matches the screenshots'
		// resolution. CDP screencast captures the backing store but ignores
		// per-page emulation deviceScaleFactor, so the flag is what bumps it.
		// The single-take journey captures no screenshots, so `make docs-journey`
		// drops this to 1x (LOOP_REC_SCALE=1) with a wider viewport — more of the
		// app fits on screen (less zoom) and the frames are lighter.
		scale := os.Getenv("LOOP_REC_SCALE")
		if scale == "" {
			scale = "2"
		}
		opts = append(opts, chromedp.Flag("force-device-scale-factor", scale))
	}

	chromeManager.output = &chromeOutput{}
	opts = append(opts, chromedp.CombinedOutput(chromeManager.output))

	chromeManager.allocCtx, chromeManager.allocCancel = chromedp.NewExecAllocator(
		context.Background(), opts...)
	// Launch one browser for the run rather than one per scenario: each
	// scenario's tab gets a browser context of its own in it (see
	// ensureChromeTab), as isolated as a new browser and much cheaper.
	chromeManager.browserCtx, chromeManager.browserCancel = chromedp.NewContext(chromeManager.allocCtx)
	if err := chromedp.Run(chromeManager.browserCtx); err != nil {
		chromeManager.browserCancel()
		chromeManager.allocCancel()
		return fmt.Errorf("starting headless Chromium: %w", err)
	}
	chromeManager.started = true
	return nil
}

// stopChrome shuts down Chrome. Called from TestMain.
func stopChrome() {
	chromeManager.mu.Lock()
	defer chromeManager.mu.Unlock()

	if chromeManager.browserCancel != nil {
		chromeManager.browserCancel()
		chromeManager.browserCancel = nil
	}
	if chromeManager.allocCancel != nil {
		chromeManager.allocCancel()
		chromeManager.allocCancel = nil
	}
	chromeManager.started = false
	chromeManager.remote = false
}

// chromeTab wraps a per-scenario chromedp context (browser tab).
type chromeTab struct {
	ctx    context.Context
	cancel context.CancelFunc
	rec    *screencastRecorder // non-nil while a docs-capture recording is active
	// budget is the scenario's timeout, the parent of ctx.
	budget   context.Context
	opened   time.Time
	reported bool
}

// lost reports whether chromedp dropped the tab because its browser
// connection closed: chromedp cancels the tab on its own then, while the
// scenario's budget still runs. A timeout ends both with DeadlineExceeded,
// and close cancels the budget too.
func (t *chromeTab) lost() bool {
	return errors.Is(t.ctx.Err(), context.Canceled) && t.budget.Err() == nil
}

// reportLost prints, once per tab, what is known about a lost browser:
// how long it ran, the machine's free memory, the Chromium processes still
// around and the tail of Chromium's output.
func (t *chromeTab) reportLost(scenario, step string) {
	if t.reported || !t.lost() {
		return
	}
	t.reported = true
	var b strings.Builder
	fmt.Fprintf(&b, "\n=== browser connection lost in %q at %q, %s after the tab opened\n", scenario, step, time.Since(t.opened).Round(time.Millisecond))
	if mem, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(mem), "\n") {
			if strings.HasPrefix(line, "MemTotal:") || strings.HasPrefix(line, "MemAvailable:") {
				fmt.Fprintf(&b, "%s\n", line)
			}
		}
	}
	if out, err := exec.Command("ps", "-eo", "pid,ppid,stat,rss,etimes,args").Output(); err == nil {
		b.WriteString("Chromium processes:\n")
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "chrom") {
				fmt.Fprintf(&b, "  %.200s\n", line)
			}
		}
	}
	if chromeManager.output != nil {
		fmt.Fprintf(&b, "Chromium output (last %d KiB, UTC):\n%s", chromeOutputMax>>10, chromeManager.output.String())
	}
	b.WriteString("=== end of browser report\n")
	fmt.Fprint(os.Stderr, b.String())
}

func (t *chromeTab) close() {
	if t.cancel != nil {
		t.cancel()
	}
}

func registerFrontendSteps(ctx *godog.ScenarioContext, tc *TestContext) {
	// Navigation
	ctx.Step(`^I open the app in a browser$`, tc.openAppInBrowser)
	ctx.Step(`^I navigate to "([^"]*)"$`, tc.navigateTo)

	// DOM interaction — CSS selectors
	ctx.Step(`^I click on "([^"]*)"$`, tc.clickOn)
	ctx.Step(`^I double-click on "([^"]*)"$`, tc.doubleClickOn)
	ctx.Step(`^I right-click on "([^"]*)"$`, tc.rightClickOn)
	ctx.Step(`^I record clipboard writes$`, tc.recordClipboardWrites)
	ctx.Step(`^the clipboard should hold "([^"]*)"$`, tc.assertClipboardHolds)
	ctx.Step(`^the clipboard should contain "([^"]*)"$`, tc.assertClipboardContains)
	ctx.Step(`^I type "([^"]*)" into "([^"]*)"$`, tc.typeInto)
	ctx.Step(`^I type "([^"]*)" into the agent terminal$`, tc.typeIntoAgentTerminal)
	ctx.Step(`^I submit the agent terminal$`, tc.submitAgentTerminal)
	ctx.Step(`^I run "([^"]*)" in the Docker Shell pane$`, tc.runInDockerShell)
	ctx.Step(`^I paste an image into "([^"]*)"$`, tc.pasteImageIntoSelector)
	ctx.Step(`^I paste an image into the agent terminal$`, tc.pasteImageIntoAgentTerminal)
	ctx.Step(`^I clear and type "([^"]*)" into "([^"]*)"$`, tc.clearAndTypeInto)
	ctx.Step(`^I wait for "([^"]*)" to be visible$`, tc.waitForVisible)
	ctx.Step(`^I select "([^"]*)" from "([^"]*)"$`, tc.selectFrom)
	ctx.Step(`^I open the file "([^"]*)" in the editor tree$`, tc.openFileInEditorTree)
	ctx.Step(`^I append "([^"]*)" to the code editor$`, tc.appendToCodeEditor)
	ctx.Step(`^I type "([^"]*)" into the database console$`, tc.typeIntoDatabaseConsole)
	ctx.Step(`^I save the editor$`, tc.saveEditor)
	ctx.Step(`^I click the code editor line "([^"]*)"$`, tc.clickCodeEditorLine)
	ctx.Step(`^I scroll the code editor until "([^"]*)" is the top line$`, tc.scrollCodeEditorTo)
	ctx.Step(`^the code editor's top line should be "([^"]*)"$`, tc.assertCodeEditorTopLine)
	ctx.Step(`^the code editor cursor should be on the line "([^"]*)"$`, tc.assertCodeEditorCursorLine)
	ctx.Step(`^the editor tabs overflow their strip$`, tc.assertEditorTabsOverflow)
	ctx.Step(`^the editor tab "([^"]*)" should be in the strip's view$`, tc.assertEditorTabInView)
	ctx.Step(`^I scroll the editor tab strip to its start$`, tc.scrollEditorTabsToStart)
	ctx.Step(`^I scroll "([^"]*)" into view$`, tc.scrollIntoView)
	ctx.Step(`^I scroll the file tree to put "([^"]*)" in its middle$`, tc.scrollTreeToMiddle)
	ctx.Step(`^the file tree should show "([^"]*)" in its middle$`, tc.assertTreeRowInMiddle)
	ctx.Step(`^I record messages posted by frames$`, tc.recordFrameMessages)
	ctx.Step(`^I delay requests matching "([^"]*)" by "([^"]*)"$`, tc.delayRequests)
	ctx.Step(`^I record requests matching "([^"]*)"$`, tc.recordRequests)
	ctx.Step(`^no recorded request should be sent$`, tc.noRecordedRequests)
	ctx.Step(`^I mark the element "([^"]*)"$`, tc.markElement)
	ctx.Step(`^the element "([^"]*)" should not be marked$`, tc.assertElementNotMarked)
	ctx.Step(`^I wait for a frame message "([^"]*)"$`, tc.waitForFrameMessage)
	ctx.Step(`^I wait for "([^"]*)" to be at least (\d+)px tall$`, tc.waitForElementHeight)
	ctx.Step(`^I wait for "([^"]*)" to be at most (\d+)px tall$`, tc.waitForElementMaxHeight)
	ctx.Step(`^I note the height of "([^"]*)"$`, tc.noteElementHeight)
	ctx.Step(`^"([^"]*)" is still the height I noted$`, tc.assertElementHeightKept)
	ctx.Step(`^I click the last "([^"]*)"$`, tc.clickLast)
	ctx.Step(`^the element "([^"]*)" should fit inside the window$`, tc.assertElementInsideWindow)
	ctx.Step(`^I resize the window to (\d+)x(\d+)$`, tc.resizeWindow)
	ctx.Step(`^the element "([^"]*)" should be below "([^"]*)"$`, tc.assertElementBelow)
	ctx.Step(`^I click "([^"]*)" in the git panel$`, tc.clickInGitPanel)

	// DOM interaction — text-based (scoped to a data-testid region)
	ctx.Step(`^I click on the button with text "([^"]*)"$`, tc.clickButtonWithText)
	ctx.Step(`^I open the global tasks panel$`, tc.openGlobalTasksPanel)
	ctx.Step(`^I click on "([^"]*)" in the sidebar$`, tc.clickInSidebar)
	ctx.Step(`^I click on "([^"]*)" in the tasks panel$`, tc.clickInTasksPanel)
	ctx.Step(`^I click on "([^"]*)" in the global tasks panel$`, tc.clickInGlobalTasksPanel)
	ctx.Step(`^I click on "([^"]*)" in the context menu$`, tc.clickInContextMenu)
	ctx.Step(`^I click on "([^"]*)" in the branch picker$`, tc.clickInBranchPicker)
	ctx.Step(`^I click button "([^"]*)" in the tasks panel$`, tc.clickButtonInTasksPanel)
	ctx.Step(`^I click button "([^"]*)" in the global tasks panel$`, tc.clickButtonInGlobalTasksPanel)
	ctx.Step(`^I click branch "([^"]*)" in the sidebar worktree picker$`, tc.clickBranchInSidebarWorktreePicker)
	ctx.Step(`^I click on "([^"]*)" in the worktrees panel$`, tc.clickInWorktreesPanel)
	ctx.Step(`^I click button "([^"]*)" in the worktrees panel$`, tc.clickButtonInWorktreesPanel)
	ctx.Step(`^I click on "([^"]*)" in the branches panel$`, tc.clickInBranchesPanel)
	ctx.Step(`^I click button "([^"]*)" in the branches panel$`, tc.clickButtonInBranchesPanel)
	ctx.Step(`^I click on "([^"]*)" in the kanban panel$`, tc.clickInKanbanPanel)
	ctx.Step(`^I click button "([^"]*)" in the kanban panel$`, tc.clickButtonInKanbanPanel)
	ctx.Step(`^I click button "([^"]*)" in the git panel$`, tc.clickButtonInGitPanel)
	ctx.Step(`^I open the settings panel and select "([^"]*)"$`, tc.openSettingsPanelSection)
	ctx.Step(`^I open the workflows panel$`, tc.openWorkflowsPanel)
	ctx.Step(`^I click on "([^"]*)" in the workflows panel$`, tc.clickInWorkflowsPanel)
	ctx.Step(`^I click button "([^"]*)" in the workflows panel$`, tc.clickButtonInWorkflowsPanel)
	ctx.Step(`^I click on "([^"]*)" in the workflows split panel$`, tc.clickInWorkflowsSplitPanel)
	ctx.Step(`^I click button "([^"]*)" in the workflows split panel$`, tc.clickButtonInWorkflowsSplitPanel)
	ctx.Step(`^I click on "([^"]*)" in the settings panel$`, tc.clickInSettingsPanel)
	ctx.Step(`^I click config history revision "([^"]*)"$`, tc.clickConfigRevision)
	ctx.Step(`^I click button "([^"]*)" in the settings panel$`, tc.clickButtonInSettingsPanel)
	ctx.Step(`^I trigger Run Now for the visible task$`, tc.triggerRunNowForVisibleTask)
	ctx.Step(`^I capture the visible task ID$`, tc.captureVisibleTaskID)
	ctx.Step(`^I click on the element with text "([^"]*)"$`, tc.clickElementWithText)
	ctx.Step(`^I click on the button with title "([^"]*)"$`, tc.clickButtonWithTitle)
	ctx.Step(`^I click the worktree button for "([^"]*)" in the sidebar$`, tc.clickWorktreeButtonForChannel)
	ctx.Step(`^I hover over the element with text "([^"]*)"$`, tc.hoverElementWithText)
	ctx.Step(`^I hover over "([^"]*)" in the sidebar$`, tc.hoverInSidebar)
	ctx.Step(`^I rest the pointer on "([^"]*)" in the sidebar$`, tc.restPointerInSidebar)
	ctx.Step(`^I rest the pointer on the element "([^"]*)"$`, tc.restPointerOnElement)
	ctx.Step(`^I move the pointer off the sidebar$`, tc.movePointerOffSidebar)
	ctx.Step(`^I drag across the text of "([^"]*)"$`, tc.dragAcrossText)
	ctx.Step(`^the selected text should contain "([^"]*)"$`, tc.assertSelectedText)
	ctx.Step(`^the channel's repo has origin "([^"]*)"$`, tc.setChannelOrigin)
	ctx.Step(`^gh reports PR #(\d+) "([^"]*)" for any branch$`, tc.fakeGhPR)
	ctx.Step(`^glab reports MR !(\d+) "([^"]*)" for any branch$`, tc.fakeGlabMR)
	ctx.Step(`^gh lists open PR #(\d+) "([^"]*)" on branch "([^"]*)"$`, tc.fakeGhOpenPR)
	ctx.Step(`^the row info should show the (channel|worktree)'s path and branch "([^"]*)"$`, tc.assertRowInfo)
	ctx.Step(`^the row info "(title|ticket|tags|branch-detail|pr|pr-detail|commit|commit-detail|sync|model|status|description)" should read "([^"]*)"$`, tc.assertRowInfoLine)
	ctx.Step(`^the row info should not show "(ticket|tags|pr|commit|sync|model|status|description)"$`, tc.assertRowInfoLineAbsent)
	ctx.Step(`^I commit "([^"]*)" in the worktree$`, tc.commitInWorktree)
	ctx.Step(`^I right-click on the element with text "([^"]*)"$`, tc.rightClickElementWithText)
	ctx.Step(`^I right-click on "([^"]*)" in the sidebar$`, tc.rightClickInSidebar)

	// Keyboard
	ctx.Step(`^I press Enter$`, tc.pressEnter)
	ctx.Step(`^I press Escape$`, tc.pressEscape)
	ctx.Step(`^the focus is in "([^"]*)"$`, tc.assertFocusIn)
	ctx.Step(`^I press Shift\+Enter$`, tc.pressShiftEnter)
	ctx.Step(`^I press Ctrl\+([A-Z])$`, tc.pressCtrlKey)
	ctx.Step(`^the composer's send mode is unset$`, tc.clearSendMode)
	ctx.Step(`^I tap the send mode cycle key$`, tc.tapSendModeCycleKey)
	ctx.Step(`^I clear the "([^"]*)" field$`, tc.clearField)

	// Wait
	ctx.Step(`^I wait "([^"]*)"$`, tc.waitDuration)

	// Assertions
	ctx.Step(`^the page should contain text "([^"]*)"$`, tc.assertPageContainsText)
	ctx.Step(`^the page should not contain text "([^"]*)"$`, tc.assertPageNotContainsText)
	ctx.Step(`^the element "([^"]*)" should be visible$`, tc.assertElementVisible)
	ctx.Step(`^the element "([^"]*)" should not exist$`, tc.assertElementNotExist)
	ctx.Step(`^the element "([^"]*)" should contain text "([^"]*)"$`, tc.assertElementContainsText)
	ctx.Step(`^the element "([^"]*)" should not contain text "([^"]*)"$`, tc.assertElementNotContainsText)
	ctx.Step(`^the field "([^"]*)" should hold "([^"]*)"$`, tc.assertFieldHolds)
	ctx.Step(`^I wait for text "([^"]*)" to appear$`, tc.waitForTextToAppear)
	ctx.Step(`^I wait for text "([^"]*)" to disappear$`, tc.waitForTextToDisappear)

	// Extended wait
	ctx.Step(`^I wait up to "([^"]*)" for text "([^"]*)" to appear$`, tc.waitForTextToAppearWithTimeout)
	ctx.Step(`^I wait up to "([^"]*)" for text "([^"]*)" to disappear$`, tc.waitForTextToDisappearWithTimeout)
	ctx.Step(`^I wait up to "([^"]*)" for "([^"]*)" to disappear$`, tc.waitForSelectorToDisappear)
	ctx.Step(`^I wait up to "([^"]*)" for "([^"]*)" to disappear, best effort$`, tc.waitForSelectorToDisappearBestEffort)
	ctx.Step(`^I wait up to "([^"]*)" for "([^"]*)" to be visible$`, tc.waitForSelectorVisibleWithTimeout)
	ctx.Step(`^I wait up to "([^"]*)" for "([^"]*)" to be visible, best effort$`, tc.waitForSelectorVisibleBestEffort)
	ctx.Step(`^I select the created playground$`, tc.selectCreatedPlayground)

	// Label interaction
	ctx.Step(`^I click on the label with text "([^"]*)"$`, tc.clickLabelWithText)

	// Panel interaction
	ctx.Step(`^I add a "([^"]*)" panel$`, tc.addPanel)
	ctx.Step(`^I open the add-panel menu in the git panel$`, tc.openAddPanelMenuInGitPanel)
	ctx.Step(`^I open the add-panel menu$`, tc.openAddPanelMenuFirst)
	ctx.Step(`^I add the "([^"]*)" panel below in the menu$`, tc.addPanelBelowFromMenu)
	ctx.Step(`^I click the task create button$`, tc.clickTaskCreateButton)

	// Layout tab drag/drop + chat scroll (synthesized via JS — chromedp's
	// real mouse can't deliver an HTML5 DataTransfer payload).
	ctx.Step(`^I drag layout tab "([^"]*)" onto layout tab "([^"]*)"$`, tc.dragLayoutTab)
	ctx.Step(`^I drag editor tab "([^"]*)" onto the (left|right) side of editor tab "([^"]*)"$`, tc.dragEditorTab)
	ctx.Step(`^I drag editor tab "([^"]*)" past the last editor tab$`, tc.dragEditorTabToEnd)
	ctx.Step(`^the editor tabs should soon be in the order "([^"]*)"$`, tc.assertEditorTabOrder)
	ctx.Step(`^the layout tabs should be in order "([^"]*)"$`, tc.assertLayoutTabOrder)
	ctx.Step(`^I scroll the chat messages to bottom$`, tc.scrollChatMessagesToBottom)
	ctx.Step(`^I open the Learn view and nothing behind it scrolls$`, tc.openLearnViewSteady)
	ctx.Step(`^the Learn view shows the chat and the Learn pane side by side$`, tc.waitLearnViewSettled)
	ctx.Step(`^I scroll the chat (halfway|to the bottom) and note where it is$`, tc.scrollChatAndNote)
	ctx.Step(`^I click on "([^"]*)" watching the chat's scroll$`, tc.clickWatchingChatScroll)
	ctx.Step(`^the chat is still scrolled where I noted$`, tc.assertChatScrollKept)
	ctx.Step(`^I drag the divider after the chat pane by (-?\d+)px$`, tc.dragChatPaneDivider)
	ctx.Step(`^I tag the chat's composer$`, tc.tagChatComposer)
	ctx.Step(`^the Learn dock sits right of the chat's tile, the same size$`, tc.waitLearnDockBesideChat)
	ctx.Step(`^I note where the chat's tile is$`, tc.noteChatTile)
	ctx.Step(`^the sidebar's tab bar covers a thread's tree line scrolled under it$`, tc.assertTabBarCoversTreeLine)
	ctx.Step(`^the element "([^"]*)" covers the element "([^"]*)"$`, tc.assertElementCovers)
	ctx.Step(`^I drag the Learn dock's header by (-?\d+)px, (-?\d+)px$`, tc.dragLearnDockHeader)
	ctx.Step(`^the chat's tile moved by (-?\d+)px, (-?\d+)px$`, tc.assertChatTileMoved)
	ctx.Step(`^the composer in "([^"]*)" is the one I tagged$`, tc.assertTaggedComposer)
	ctx.Step(`^I scroll the chat messages to top$`, tc.scrollChatMessagesToTop)
	ctx.Step(`^the chat is scrolled to its bottom$`, tc.assertChatAtBottom)
	ctx.Step(`^I serve a chat history of (\d+) messages from the timeline$`, tc.serveChatHistory)
	ctx.Step(`^I scroll the chat to the top and note the first message$`, tc.scrollChatToTopNotingFirst)
	ctx.Step(`^an older page loads above the noted message without moving it$`, tc.assertOlderPageKeepsNoted)
	ctx.Step(`^I inject an agent\.status completed event$`, tc.injectAgentStatusCompleted)
	ctx.Step(`^no chat message should appear twice$`, tc.assertNoDuplicateChatMessages)
	ctx.Step(`^the chat fetches its latest messages again$`, tc.waitForTimelineHeadRefetch)
	ctx.Step(`^I inject (\d+) bot messages with content "([^"]*)"$`, tc.injectBotMessages)
	ctx.Step(`^I inject a user message with content "([^"]*)"$`, tc.injectUserMessage)
	ctx.Step(`^I inject a bot message with:$`, tc.injectBotMessage)
	ctx.Step(`^the chat shows the stored id of each message$`, tc.assertChatShowsStoredMessageIDs)
	ctx.Step(`^I follow a link to message (\d+) posted in the chat$`, tc.followMessageLinkInChat)
	ctx.Step(`^I open the app at a link to the latest message$`, tc.openAppAtLatestMessageLink)
	ctx.Step(`^the linked message should be highlighted in view$`, tc.assertLinkedMessageHighlighted)
	ctx.Step(`^message (\d+) should be highlighted in view$`, tc.assertMessageHighlighted)
	ctx.Step(`^the linked message should blink twice$`, tc.assertLinkedMessageBlinks)
	ctx.Step(`^I scroll the linked message out of view for "([^"]*)"$`, tc.scrollLinkedMessageAway)
	ctx.Step(`^I scroll the linked message back into view$`, tc.scrollLinkedMessageBack)
	ctx.Step(`^the linked message should stay highlighted for "([^"]*)" and clear by "([^"]*)"$`, tc.assertLinkedHighlightClears)

	// Event injection (chromedp dispatches a CustomEvent that the chat store
	// listens for; routes through the same handler as a real WS message).
	ctx.Step(`^I inject an exit_plan event with plan "([^"]*)"$`, tc.injectExitPlanEvent)
	ctx.Step(`^I inject an ask_user event with question "([^"]*)" and options "([^"]*)"$`, tc.injectAskUserEvent)
	ctx.Step(`^I inject an agent\.status running event$`, tc.injectAgentStatusRunning)
	ctx.Step(`^I inject a "([^"]*)" event for (the channel|the learn thread) with data:$`, tc.injectEventWithData)
	ctx.Step(`^I inject an agent\.status running event for the worktree thread$`, tc.injectAgentStatusRunningForWorktree)
	ctx.Step(`^I inject an agent\.status running event for the last created thread$`, tc.injectAgentStatusRunningForLastThread)
	ctx.Step(`^I inject a gate\.approval_requested event with req_id "([^"]*)", source "([^"]*)", and target "([^"]*)"$`, tc.injectGateApprovalRequested)
	ctx.Step(`^I inject a gate\.approval_requested event for the last created thread with req_id "([^"]*)" and target "([^"]*)"$`, tc.injectGateApprovalRequestedForLastThread)
	ctx.Step(`^I inject a gate\.approval_resolved event with req_id "([^"]*)"$`, tc.injectGateApprovalResolved)
	ctx.Step(`^I inject a gate\.approval_requested event with req_id "([^"]*)", target "([^"]*)", expiring in "(\d+)ms"$`, tc.injectGateApprovalRequestedExpiring)

	// Documentation capture (no-op unless LOOP_DOCS_CAPTURE is set; see docs-capture make target)
	ctx.Step(`^I capture screenshot "([^"]*)"$`, tc.captureDocScreenshot)
	ctx.Step(`^I start recording$`, tc.startRecording)
	ctx.Step(`^I stop recording "([^"]*)"$`, tc.stopRecording)
	ctx.Step(`^I show caption "([^"]*)"$`, tc.showCaption)
	ctx.Step(`^I show the Loop title card$`, tc.showLoopTitleCard)
	ctx.Step(`^I show the Loop title card and hold$`, tc.showLoopTitleCardHold)
	ctx.Step(`^I show the Loop intro card$`, tc.showLoopIntroCard)
	ctx.Step(`^I fade out the Loop title card$`, tc.fadeOutLoopTitleCard)
	ctx.Step(`^I hide caption$`, tc.hideCaption)
	ctx.Step(`^I show the mouse cursor$`, tc.injectMouseCursor)

	// Debugging
	ctx.Step(`^I take a screenshot$`, tc.takeScreenshot)
	ctx.Step(`^I dump page text$`, tc.dumpPageText)
	ctx.Step(`^I dump visible refs$`, tc.dumpVisibleRefs)
	ctx.Step(`^I dump pane leaves$`, tc.dumpPaneLeaves)
}

// ensureChromeTab initializes a browser tab for the scenario if needed.
func (tc *TestContext) ensureChromeTab() error {
	if tc.chromeTab != nil {
		return nil
	}
	if err := ensureChrome(); err != nil {
		return err
	}
	// Create tabs from the browser connection: in remote mode that reuses the
	// single WS connection (no new dial / permission prompt per tab). Headless
	// tabs each get a new browser context, so no scenario sees another's
	// storage, cookies or cache.
	parentCtx := chromeManager.browserCtx
	var tabOpts []chromedp.ContextOption
	dispose := func() {}
	if !chromeManager.remote {
		id, bctx, err := newIsolatedTab(parentCtx)
		if err != nil {
			return err
		}
		tabOpts = append(tabOpts, chromedp.WithTargetID(id))
		dispose = func() { disposeBrowserContext(parentCtx, bctx) }
	}
	// Docs-capture scenarios may drive a live agent (container cold-start +
	// Claude latency), so give them a somewhat larger per-scenario budget —
	// but short enough that a hung agent fails fast rather than after ~10m.
	scenarioTimeout := 120 * time.Second
	if os.Getenv("LOOP_DOCS_CAPTURE") != "" {
		// A docs-capture SECTION drives a live agent (container cold-start + Claude
		// latency), so give it a larger per-scenario budget — but short enough that
		// a hung agent fails fast rather than after ~10m.
		scenarioTimeout = 1080 * time.Second
		// The single-take @journey concatenates EVERY section into one scenario, so
		// its budget must cover the SUM of all the live-agent waits (chat, gate,
		// memory cold-start, browser, playground, worktree, …) — far more than one
		// section. `make docs-journey` raises it via LOOP_SCENARIO_TIMEOUT_SEC.
		if s := envInt("LOOP_SCENARIO_TIMEOUT_SEC", 0); s > 0 {
			scenarioTimeout = time.Duration(s) * time.Second
		}
	}
	timeoutCtx, timeoutCancel := context.WithTimeout(parentCtx, scenarioTimeout)
	ctx, cancel := chromedp.NewContext(timeoutCtx, tabOpts...)
	tc.chromeTab = &chromeTab{ctx: ctx, cancel: func() { cancel(); timeoutCancel(); dispose() }, budget: timeoutCtx, opened: time.Now()}
	// Surface browser console warnings/errors and uncaught exceptions to the
	// test log. Many UI actions swallow failures (e.g. a fetch .catch that only
	// console.warns), so without this a silently-broken step just times out with
	// no clue why.
	chromedp.ListenTarget(ctx, func(ev any) {
		switch e := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			if e.Type == "error" || e.Type == "warning" {
				parts := make([]string, 0, len(e.Args))
				for _, a := range e.Args {
					if v := strings.Trim(string(a.Value), `"`); v != "" && v != "null" {
						parts = append(parts, v)
					} else if a.Description != "" {
						parts = append(parts, a.Description)
					}
				}
				fmt.Fprintf(os.Stderr, "[browser console.%s] %s\n", e.Type, strings.Join(parts, " "))
			}
		case *runtime.EventExceptionThrown:
			if e.ExceptionDetails != nil {
				fmt.Fprintf(os.Stderr, "[browser exception] %s\n", e.ExceptionDetails.Text)
			}
		}
	})
	return nil
}

// newIsolatedTab opens a tab in a new browser context of the browser behind
// browserCtx. chromedp's WithNewBrowserContext can't be used: headless
// Chromium refuses a tab in a new context ("no browser is open") unless the
// tab opens a window of its own.
func newIsolatedTab(browserCtx context.Context) (target.ID, cdp.BrowserContextID, error) {
	var id target.ID
	var bctx cdp.BrowserContextID
	err := chromedp.Run(browserCtx, chromedp.ActionFunc(func(ctx context.Context) error {
		ctx = cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Browser)
		var err error
		if bctx, err = target.CreateBrowserContext().Do(ctx); err != nil {
			return fmt.Errorf("creating a browser context: %w", err)
		}
		if id, err = target.CreateTarget("about:blank").WithBrowserContextID(bctx).WithNewWindow(true).Do(ctx); err != nil {
			return fmt.Errorf("opening a tab in its browser context: %w", err)
		}
		return nil
	}))
	return id, bctx, err
}

// disposeBrowserContext closes a scenario's browser context with its tab, so
// the shared browser doesn't collect one per scenario.
func disposeBrowserContext(browserCtx context.Context, bctx cdp.BrowserContextID) {
	if browserCtx.Err() != nil {
		return // the browser is gone, and its contexts with it
	}
	ctx, cancel := context.WithTimeout(browserCtx, 10*time.Second)
	defer cancel()
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return target.DisposeBrowserContext(bctx).Do(cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Browser))
	}))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[chrome] disposing a scenario's browser context: %v\n", err)
	}
}

// --- Navigation steps ---

func (tc *TestContext) openAppInBrowser() error {
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	// The UI in a plain browser tab takes the owner token from the URL
	// fragment, as a `loop app:url` link hands it over.
	// Leave the page first: once the UI has dropped the fragment, the tab sits
	// on the bare app URL, and navigating from there to a URL that differs
	// only in its fragment wouldn't load the app again.
	tokenURL := tc.AppURL + "#loop_token=" + apiToken()
	actions := []chromedp.Action{chromedp.Navigate("about:blank"), chromedp.Navigate(tokenURL)}
	// Viewport size + device scale factor. Docs-capture renders larger and at
	// 2x DPI so screenshots/GIFs are crisp and panels aren't cramped; normal
	// runs use the launch size (1280x800 @ 1x).
	vw, vh, scale := int64(1280), int64(800), 1.0
	if os.Getenv("LOOP_DOCS_CAPTURE") != "" {
		vw, vh, scale = 1600, 1000, 2.0
		// `make docs-journey` overrides these (1x DPI, wider viewport) so the
		// recording shows more of the app instead of a zoomed-in 2x crop.
		if v := envInt("LOOP_REC_VW", 0); v > 0 {
			vw = int64(v)
		}
		if v := envInt("LOOP_REC_VH", 0); v > 0 {
			vh = int64(v)
		}
		if v := envInt("LOOP_REC_SCALE", 0); v > 0 {
			scale = float64(v)
		}
	}
	if chromeManager.remote || os.Getenv("LOOP_DOCS_CAPTURE") != "" {
		// Pin a consistent viewport. In host-browser mode also clear stored
		// state so each scenario starts fresh (headless uses isolated contexts).
		actions = append(actions,
			chromedp.ActionFunc(func(ctx context.Context) error {
				return emulation.SetDeviceMetricsOverride(vw, vh, scale, false).Do(ctx)
			}),
		)
		if chromeManager.remote {
			// Clearing storage drops the token the UI moved out of the
			// fragment, and the UI has since dropped the fragment from the URL,
			// so a reload would come back signed out. Load the token link
			// again instead, via about:blank as above.
			actions = append(actions,
				chromedp.Evaluate(`localStorage.clear(); sessionStorage.clear()`, nil),
				chromedp.Navigate("about:blank"),
				chromedp.Navigate(tokenURL),
			)
		}
	}
	return chromedp.Run(tc.chromeTab.ctx, actions...)
}

func (tc *TestContext) navigateTo(path string) error {
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	url := tc.BaseURL + path
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Navigate(url))
}

// --- DOM interaction steps ---

// leadCursorActions returns chromedp actions that, in docs-capture only, glide the
// fake cursor (see injectMouseCursor) to the centre of the element matched by
// findJS — a JS expression returning an Element or null — then wait out the glide.
// Splicing these in BEFORE a click makes the visible cursor arrive at the target
// before the click fires; without it the click's effect lands first and the
// cursor only catches up afterwards. No-op (nil) outside docs-capture.
func leadCursorActions(findJS string) []chromedp.Action {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	moveJS := fmt.Sprintf(`(() => {
		const el = (%s);
		if (!el || !window.__loopCursor) return false;
		const r = el.getBoundingClientRect();
		if (r.width === 0 && r.height === 0) return false;
		window.__loopCursor.move(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
		return true;
	})()`, findJS)
	// 500ms > the 0.45s cursor CSS glide, so the pointer has settled on arrival.
	return []chromedp.Action{chromedp.Evaluate(moveJS, nil), chromedp.Sleep(500 * time.Millisecond)}
}

// waitSettled waits until the element sel matches has kept its box for a few
// samples in a row. chromedp.Click clicks where the element was when it
// measured it, so a click on one that's still moving, such as a card centred
// in a pane that's still being laid out, lands beside it.
func waitSettled(sel string) chromedp.Action {
	js := fmt.Sprintf(`(() => {
		const key = %q;
		const seen = (window.__bddSettled ??= {});
		const el = document.querySelector(key);
		if (!el) {
			delete seen[key];
			return false;
		}
		const r = el.getBoundingClientRect();
		const box = [r.left, r.top, r.width, r.height].join(",");
		const prev = seen[key];
		const same = prev && prev.box === box ? prev.same + 1 : 0;
		seen[key] = { box, same };
		if (same < 3) return false;
		delete seen[key];
		return true;
	})()`, sel)
	return chromedp.Poll(js, nil, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(20*time.Millisecond))
}

func (tc *TestContext) clickOn(selector string) error {
	actions := []chromedp.Action{chromedp.WaitVisible(selector, chromedp.ByQuery), waitSettled(selector)}
	actions = append(actions, leadCursorActions(fmt.Sprintf(`document.querySelector(%q)`, selector))...)
	actions = append(actions, chromedp.Click(selector, chromedp.ByQuery))
	return chromedp.Run(tc.chromeTab.ctx, actions...)
}

func (tc *TestContext) doubleClickOn(selector string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
		chromedp.DoubleClick(selector, chromedp.ByQuery),
	)
}

func (tc *TestContext) rightClickOn(selector string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
		chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q).dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, button: 2}))`, selector), nil),
	)
}

// recordClipboardWrites swaps navigator.clipboard.writeText for a recorder:
// headless Chrome has no clipboard permission, so the real call rejects.
func (tc *TestContext) recordClipboardWrites() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`(() => {
		window.__bddClipboard = null;
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText: (t) => { window.__bddClipboard = t; return Promise.resolve(); } },
		});
	})()`, nil))
}

// assertClipboardHolds checks the last recorded clipboard write. The expected
// text may use the scenario placeholders ({repo_path}, ...).
func (tc *TestContext) assertClipboardHolds(want string) error {
	want = tc.resolvePlaceholders(want)
	var got *string
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`window.__bddClipboard === %q`, want), nil,
			chromedp.WithPollingTimeout(5*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
	if err == nil {
		return nil
	}
	if evalErr := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`window.__bddClipboard ?? null`, &got)); evalErr != nil {
		return evalErr
	}
	if got == nil {
		return fmt.Errorf("clipboard holds nothing, want %q", want)
	}
	return fmt.Errorf("clipboard holds %q, want %q", *got, want)
}

// assertClipboardContains checks the last recorded clipboard write holds
// want, for copies of more than one line.
func (tc *TestContext) assertClipboardContains(want string) error {
	var got *string
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`(window.__bddClipboard ?? "").includes(%q)`, want), nil,
			chromedp.WithPollingTimeout(5*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
	if err == nil {
		return nil
	}
	if evalErr := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`window.__bddClipboard ?? null`, &got)); evalErr != nil {
		return evalErr
	}
	if got == nil {
		return fmt.Errorf("clipboard holds nothing, want it to contain %q", want)
	}
	return fmt.Errorf("clipboard holds %q, want it to contain %q", *got, want)
}

// assertFieldHolds checks an input or textarea's value, polling briefly so a
// just-rendered value counts.
func (tc *TestContext) assertFieldHolds(selector, want string) error {
	js := fmt.Sprintf(`document.querySelector(%q)?.value ?? null`, selector)
	var got *string
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
			return err
		}
		if got != nil && *got == want {
			return nil
		}
		if time.Now().After(deadline) {
			if got == nil {
				return fmt.Errorf("no field matches %q", selector)
			}
			return fmt.Errorf("field %q holds %q, want %q", selector, *got, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (tc *TestContext) typeInto(text, selector string) error {
	text = tc.resolvePlaceholders(text)
	// Use Poll to actively check for the element, avoiding races where
	// chromedp's event-driven WaitVisible misses a briefly-visible element.
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return false;
		const r = el.getBoundingClientRect();
		return r.width > 0 && r.height > 0;
	})()`, selector)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second)),
		chromedp.SendKeys(selector, text, chromedp.ByQuery),
	)
}

// typeIntoAgentTerminal types text into the Docker Agent pane's interactive
// Claude TUI. xterm.js routes input through an offscreen .xterm-helper-textarea
// (zero-size, so the visibility-gated typeInto can't reach it). We focus it via
// the DOM (a real click), then type with ordinary key events — exactly as a
// user would. Scoped to the docker-agent pane so it never lands in a shell or
// editor xterm sharing the layout.
func (tc *TestContext) typeIntoAgentTerminal(text string) error {
	if err := tc.clickAgentTerminalToFocus(); err != nil {
		return fmt.Errorf("type into agent terminal: %w", err)
	}
	return tc.typeChars(text)
}

// runInDockerShell types a command into the Docker Shell pane and presses
// Enter. It doesn't wait for the shell to be up.
func (tc *TestContext) runInDockerShell(command string) error {
	if err := tc.clickTerminalToFocus("docker-shell-pane"); err != nil {
		return fmt.Errorf("run in Docker shell: %w", err)
	}
	return tc.typeChars(command + "\r")
}

// typeChars types text into the focused element, a character at a time.
func (tc *TestContext) typeChars(text string) error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		for _, r := range text {
			// CDP "char" events deliver one character through the keypress/input
			// path only (no keydown), so xterm forwards each exactly once.
			// chromedp.KeyEvent double-fires keydown+input and doubles every char.
			if err := input.DispatchKeyEvent(input.KeyChar).WithText(string(r)).Do(ctx); err != nil {
				return err
			}
		}
		return nil
	}))
}

// submitAgentTerminal clicks the terminal to (re)focus xterm and sends one Enter
// so the typed message is submitted to the resumed Claude TUI. A dedicated step
// (not the global press-Enter) so it always targets the docker-agent pane, via a
// single trusted rawKeyDown/keyUp that xterm turns into one \r.
func (tc *TestContext) submitAgentTerminal() error {
	if err := tc.clickAgentTerminalToFocus(); err != nil {
		return fmt.Errorf("submit agent terminal: %w", err)
	}
	return chromedp.Run(tc.chromeTab.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		if err := input.DispatchKeyEvent(input.KeyRawDown).
			WithKey("Enter").WithCode("Enter").WithWindowsVirtualKeyCode(13).Do(ctx); err != nil {
			return err
		}
		return input.DispatchKeyEvent(input.KeyUp).
			WithKey("Enter").WithCode("Enter").WithWindowsVirtualKeyCode(13).Do(ctx)
	}))
}

// clickAgentTerminalToFocus issues a real trusted mouse click at the centre of
// the Docker Agent pane's xterm so the terminal grabs keyboard focus (a DOM
// .focus() on the offscreen helper textarea doesn't reliably stick once Claude's
// TUI boots and xterm re-fits). Subsequent KeyEvents then reach the terminal.
// pasteImageIntoSelector simulates pasting an image by dispatching a synthetic
// ClipboardEvent (carrying a small PNG File) onto the target element — exercises
// the same onPaste path a real image paste would, in both the chat input and
// the terminal. The terminal's listener is on the pane container in the capture
// phase, so dispatching on a descendant (.xterm) still reaches it.
func (tc *TestContext) pasteImageIntoSelector(selector string) error {
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return false;
		// Generate a REAL 640x400 PNG (not a 1x1 placeholder): docs-capture now
		// sends the pasted image to the agent, which reads it back through the
		// vision API — and the API rejects degenerate/tiny images ("could not be
		// processed and was removed"). A proper-sized rendered image is accepted.
		const c = document.createElement("canvas");
		c.width = 640; c.height = 400;
		const x = c.getContext("2d");
		const g = x.createLinearGradient(0, 0, 640, 400);
		g.addColorStop(0, "#0b1020"); g.addColorStop(1, "#1b2740");
		x.fillStyle = g; x.fillRect(0, 0, 640, 400);
		x.strokeStyle = "#3b82f6"; x.lineWidth = 4; x.strokeRect(40, 40, 560, 320);
		x.fillStyle = "#e8eaed"; x.textAlign = "center";
		x.font = "bold 64px sans-serif"; x.fillText("Loop", 320, 200);
		x.font = "24px sans-serif"; x.fillStyle = "#9fb3d1";
		x.fillText("pasted screenshot", 320, 250);
		const b64 = c.toDataURL("image/png").split(",")[1];
		const bin = atob(b64);
		const bytes = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
		const file = new File([bytes], "pasted.png", { type: "image/png" });
		const dt = new DataTransfer();
		dt.items.add(file);
		el.dispatchEvent(new ClipboardEvent("paste", { clipboardData: dt, bubbles: true, cancelable: true }));
		return true;
	})()`, selector)
	var ok bool
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(js, &ok, chromedp.WithPollingTimeout(15*time.Second)),
	)
}

func (tc *TestContext) pasteImageIntoAgentTerminal() error {
	return tc.pasteImageIntoSelector(`[data-testid="docker-agent-pane"] .xterm`)
}

func (tc *TestContext) clickAgentTerminalToFocus() error {
	return tc.clickTerminalToFocus("docker-agent-pane")
}

// clickTerminalToFocus clicks the terminal in the pane with that test ID.
func (tc *TestContext) clickTerminalToFocus(paneTestID string) error {
	scope := fmt.Sprintf("[data-testid='%s'] ", paneTestID)
	var box struct {
		X  float64 `json:"x"`
		Y  float64 `json:"y"`
		OK bool    `json:"ok"`
	}
	rectJS := fmt.Sprintf(`(() => {
		const scope = %q;
		const el = document.querySelector(scope + '.xterm-screen') || document.querySelector(scope + '.xterm');
		if (!el) return null;
		const r = el.getBoundingClientRect();
		return { x: r.left + r.width / 2, y: r.top + r.height / 2, ok: true };
	})()`, scope)
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`!!document.querySelector(%q)`, scope+".xterm-helper-textarea"), nil, chromedp.WithPollingTimeout(20*time.Second)),
		chromedp.Evaluate(rectJS, &box),
	); err != nil {
		return err
	}
	if !box.OK {
		return fmt.Errorf("%s terminal not found", paneTestID)
	}
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.MouseClickXY(box.X, box.Y),
		chromedp.Sleep(300*time.Millisecond),
	)
}

func (tc *TestContext) waitForVisible(selector string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
	)
}

// --- Assertion steps ---

func (tc *TestContext) assertPageContainsText(expected string) error {
	var body string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Text("body", &body, chromedp.ByQuery),
	); err != nil {
		return err
	}
	if !strings.Contains(body, expected) {
		return fmt.Errorf("page body does not contain %q (got: %.500s)", expected, body)
	}
	return nil
}

func (tc *TestContext) assertElementVisible(selector string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
	)
}

// assertElementContainsText waits for the element to hold the text. The
// element is found and read in one page evaluation, so a re-render that
// replaces it between the two can't fail the read with "No node with given id
// found", as chromedp.Text's query-then-read can.
func (tc *TestContext) assertElementContainsText(selector, expected string) error {
	expected = tc.resolvePlaceholders(expected)
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`(document.querySelector(%q)?.innerText ?? "").includes(%q)`, selector, expected),
			nil, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
	if err == nil {
		return nil
	}
	text, readErr := tc.elementText(selector)
	if readErr != nil {
		return fmt.Errorf("element %q text does not contain %q: %w", selector, expected, readErr)
	}
	return fmt.Errorf("element %q text does not contain %q (got: %q)", selector, expected, text)
}

// assertElementNotContainsText waits for the element, then checks its text
// once, read the same way as assertElementContainsText.
func (tc *TestContext) assertElementNotContainsText(selector, unexpected string) error {
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`document.querySelector(%q) !== null`, selector),
			nil, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	); err != nil {
		return fmt.Errorf("waiting for element %q: %w", selector, err)
	}
	text, err := tc.elementText(selector)
	if err != nil {
		return err
	}
	if strings.Contains(text, unexpected) {
		return fmt.Errorf("element %q text contains %q (got: %q)", selector, unexpected, text)
	}
	return nil
}

// elementText returns the innerText of the first element matching selector,
// found and read in one page evaluation.
func (tc *TestContext) elementText(selector string) (string, error) {
	var text *string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q)?.innerText ?? null`, selector), &text),
	); err != nil {
		return "", err
	}
	if text == nil {
		return "", fmt.Errorf("no element matches %q", selector)
	}
	return *text, nil
}

// --- Text-based interaction steps ---

func (tc *TestContext) clickElementWithText(text string) error {
	xpath := fmt.Sprintf(`(//*[normalize-space()='%s'])[1]`, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(xpath),
		chromedp.Click(xpath),
	)
}

func (tc *TestContext) clickButtonWithText(text string) error {
	pollJS := fmt.Sprintf(
		`!!(Array.from(document.querySelectorAll('button')).find(b => b.innerText.trim() === %q) || Array.from(document.querySelectorAll('button')).find(b => b.innerText.includes(%q)))`,
		text, text)
	// Assign a temporary ID to the matched button, then click via CSS selector.
	clickJS := fmt.Sprintf(`(() => {
		const btns = Array.from(document.querySelectorAll('button'));
		const btn = btns.find(b => b.innerText.trim() === %q) || btns.find(b => b.innerText.includes(%q));
		if (!btn) return false;
		btn.setAttribute('data-bdd-click', 'target');
		return true;
	})()`, text, text)
	var found bool
	actions := []chromedp.Action{
		chromedp.Poll(pollJS, nil, chromedp.WithPollingTimeout(10*time.Second)),
		chromedp.Evaluate(clickJS, &found),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if !found {
				return fmt.Errorf("button with text %q not found", text)
			}
			return nil
		}),
	}
	actions = append(actions, leadCursorActions(`document.querySelector('button[data-bdd-click="target"]')`)...)
	actions = append(actions,
		chromedp.Click(`button[data-bdd-click="target"]`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('[data-bdd-click]')?.removeAttribute('data-bdd-click')`, nil),
	)
	return chromedp.Run(tc.chromeTab.ctx, actions...)
}

// clickInRegion clicks the first visible element containing text within a
// data-testid region. Uses JS polling + .click() for reliability — CDP
// coordinate-based clicks can miss elements inside overflow or zoom
// containers.
func (tc *TestContext) clickInRegion(text, testID string) error {
	js := fmt.Sprintf(`(() => {
		const root = document.querySelector('[data-testid=%q]');
		if (!root) return false;
		const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
		while (walker.nextNode()) {
			if (walker.currentNode.textContent.includes(%q)) {
				const el = walker.currentNode.parentElement;
				if (el && el.offsetWidth > 0 && el.offsetHeight > 0) return true;
			}
		}
		return false;
	})()`, testID, text)
	clickJS := fmt.Sprintf(`(() => {
		const root = document.querySelector('[data-testid=%q]');
		if (!root) return false;
		const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
		while (walker.nextNode()) {
			if (walker.currentNode.textContent.includes(%q)) {
				const el = walker.currentNode.parentElement;
				if (el && el.offsetWidth > 0 && el.offsetHeight > 0) {
					// Carry the element's center coords so the docs-capture fake
					// cursor (window mousemove/mousedown listener) glides to and
					// pulses at the click point; harmless when no cursor is present.
					const r = el.getBoundingClientRect();
					const cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
					window.dispatchEvent(new MouseEvent('mousemove', {bubbles: true, clientX: cx, clientY: cy}));
					el.dispatchEvent(new MouseEvent('mousedown', {bubbles: true, cancelable: true, clientX: cx, clientY: cy}));
					el.dispatchEvent(new MouseEvent('mouseup', {bubbles: true, cancelable: true, clientX: cx, clientY: cy}));
					el.click();
					return true;
				}
			}
		}
		return false;
	})()`, testID, text)
	findJS := fmt.Sprintf(`(() => {
		const root = document.querySelector('[data-testid=%q]');
		if (!root) return null;
		const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
		while (walker.nextNode()) {
			if (walker.currentNode.textContent.includes(%q)) {
				const el = walker.currentNode.parentElement;
				if (el && el.offsetWidth > 0 && el.offsetHeight > 0) return el;
			}
		}
		return null;
	})()`, testID, text)
	var clicked bool
	actions := []chromedp.Action{chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second))}
	actions = append(actions, leadCursorActions(findJS)...)
	actions = append(actions,
		chromedp.Evaluate(clickJS, &clicked),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if !clicked {
				return fmt.Errorf("no visible element with text %q found in [data-testid=%q]", text, testID)
			}
			return nil
		}),
	)
	return chromedp.Run(tc.chromeTab.ctx, actions...)
}

// clickTaskRow clicks the task row containing text in a tasks panel. It targets
// the data-testid="task-row-*" ancestor (the div with onClick) instead of the
// inner text span, which may be truncated or overlap with siblings that have
// stopPropagation.
func (tc *TestContext) clickTaskRow(text, testID string) error {
	textXPath := fmt.Sprintf(`(//*[@data-testid='%s']//*[contains(text(), '%s')])[1]`, testID, text)
	rowXPath := fmt.Sprintf(
		`(//*[@data-testid='%s']//*[contains(text(), '%s')])[1]/ancestor::*[starts-with(@data-testid, 'task-row-')]`,
		testID, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(textXPath),
		chromedp.Click(rowXPath),
	)
}

func (tc *TestContext) openGlobalTasksPanel() error {
	// Poll-click: keep clicking the sidebar Tasks button until the global
	// panel opens.  In CI the React hydration can lag behind the DOM being
	// visible, so a single click may fire before the handler is attached.
	sel := `[data-testid="sidebar-tasks-btn"]`
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(sel, chromedp.ByQuery),
		chromedp.Poll(`(() => {
			if (document.body.innerText.includes("TASKS (")) return true;
			const btn = document.querySelector('[data-testid="sidebar-tasks-btn"]');
			if (btn) btn.click();
			return false;
		})()`, nil, chromedp.WithPollingTimeout(15*time.Second)),
	)
}

// clickInGitPanel clicks a tab/element by visible text within the Git panel
// (data-testid="git-panel") — e.g. "Uncommitted Diff", "Commits", "Branches Diff".
func (tc *TestContext) clickInGitPanel(text string) error {
	return tc.clickInRegion(text, "git-panel")
}

func (tc *TestContext) clickInSidebar(text string) error {
	return tc.clickInRegion(text, "sidebar")
}

// openSettingsPanelSection opens Settings from the sidebar, waits for the
// named NavButton (loaded=true has resolved and the schema-driven sections
// rendered), then clicks it. One poll does both: it clicks the sidebar button
// whenever the panel is missing, so a panel that closes again (a single click
// racing React hydration, or a channel selection on load) is reopened. On a
// timeout it reports what the page showed.
//
// The poll uses WithPollingInterval (setTimeout-based) instead of the default
// "raf" mode — headless Chrome throttles requestAnimationFrame on pages that
// aren't actively painted (Vite dev server in CI), so the rAF poller can fire
// only a handful of times in 15s and the click retry never hits.
func (tc *TestContext) openSettingsPanelSection(section string) error {
	navTestID := "settings-nav-" + strings.ReplaceAll(strings.ToLower(section), " ", "-")
	// The button toggles the panel, so a click that lands before the panel
	// from the previous click has rendered closes it again. Click, and click
	// again only if the panel is still missing a few seconds later.
	readyJS := fmt.Sprintf(`(() => {
		if (!document.querySelector('[data-testid="settings-panel"]')) {
			const now = Date.now();
			if (now - (window.__bddSettingsClickAt || 0) < 3000) return false;
			const btn = document.querySelector('[data-testid="sidebar-settings-btn"]');
			if (btn) { window.__bddSettingsClickAt = now; btn.click(); }
			return false;
		}
		const el = document.querySelector('[data-testid=%q]');
		if (!el) return false;
		const r = el.getBoundingClientRect();
		return r.width > 0 && r.height > 0;
	})()`, navTestID)
	clickNavJS := fmt.Sprintf(`(() => {
		const el = document.querySelector('[data-testid=%q]');
		if (!el) return false;
		el.click();
		return true;
	})()`, navTestID)
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(`[data-testid="sidebar-settings-btn"]`, chromedp.ByQuery),
		chromedp.Poll(readyJS, nil, chromedp.WithPollingTimeout(15*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
		chromedp.Evaluate(clickNavJS, nil),
	)
	if err == nil {
		return nil
	}
	var state string
	_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`(() => {
		const panel = !!document.querySelector('[data-testid="settings-panel"]');
		const navs = [...document.querySelectorAll('[data-testid^="settings-nav-"]')].map(e => e.dataset.testid);
		return "panel=" + panel + " navs=[" + navs.join(", ") + "]";
	})()`, &state))
	return fmt.Errorf("opening settings section %q: %w (%s)", section, err, state)
}

func (tc *TestContext) clickInTasksPanel(text string) error {
	return tc.clickTaskRow(text, "tasks-panel")
}

func (tc *TestContext) clickInGlobalTasksPanel(text string) error {
	return tc.clickTaskRow(text, "global-tasks-panel")
}

func (tc *TestContext) clickInContextMenu(text string) error {
	return tc.clickInRegion(text, "context-menu")
}

func (tc *TestContext) clickInBranchPicker(text string) error {
	return tc.clickInRegion(text, "branch-picker")
}

// clickButtonInRegion clicks a button whose text matches within a data-testid region.
func (tc *TestContext) clickButtonInRegion(text, testID string) error {
	pollJS := fmt.Sprintf(`(() => {
		const region = document.querySelector('[data-testid="%s"]');
		if (!region) return false;
		const btn = Array.from(region.querySelectorAll('button')).find(b => b.innerText.includes(%q));
		return !!btn;
	})()`, testID, text)
	clickJS := fmt.Sprintf(`(() => {
		const region = document.querySelector('[data-testid="%s"]');
		if (!region) return false;
		const btn = Array.from(region.querySelectorAll('button')).find(b => b.innerText.includes(%q));
		if (!btn) return false;
		btn.click();
		return true;
	})()`, testID, text)
	findJS := fmt.Sprintf(`(() => {
		const region = document.querySelector('[data-testid="%s"]');
		if (!region) return null;
		return Array.from(region.querySelectorAll('button')).find(b => b.innerText.includes(%q)) || null;
	})()`, testID, text)
	var clicked bool
	actions := []chromedp.Action{chromedp.Poll(pollJS, nil, chromedp.WithPollingTimeout(10*time.Second))}
	actions = append(actions, leadCursorActions(findJS)...)
	actions = append(actions, chromedp.Evaluate(clickJS, &clicked))
	return chromedp.Run(tc.chromeTab.ctx, actions...)
}

func (tc *TestContext) clickButtonInTasksPanel(text string) error {
	return tc.clickButtonInRegion(text, "tasks-panel")
}

func (tc *TestContext) clickButtonInGlobalTasksPanel(text string) error {
	return tc.clickButtonInRegion(text, "global-tasks-panel")
}

func (tc *TestContext) clickBranchInSidebarWorktreePicker(branch string) error {
	return tc.clickButtonInRegion(branch, "sidebar-worktree-picker")
}

func (tc *TestContext) clickInWorktreesPanel(text string) error {
	return tc.clickInRegion(text, "worktrees-panel")
}

func (tc *TestContext) clickButtonInWorktreesPanel(text string) error {
	return tc.clickButtonInRegion(text, "worktrees-panel")
}

func (tc *TestContext) clickInBranchesPanel(text string) error {
	return tc.clickInRegion(text, "branches-panel")
}

func (tc *TestContext) clickButtonInBranchesPanel(text string) error {
	return tc.clickButtonInRegion(text, "branches-panel")
}

func (tc *TestContext) clickInKanbanPanel(text string) error {
	return tc.clickInRegion(text, "kanban-panel")
}

func (tc *TestContext) clickButtonInKanbanPanel(text string) error {
	return tc.clickButtonInRegion(text, "kanban-panel")
}

func (tc *TestContext) openWorkflowsPanel() error {
	sel := `[data-testid="sidebar-workflows-btn"]`
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(sel, chromedp.ByQuery),
		chromedp.Poll(`(() => {
			if (document.querySelector('[data-testid="workflows-panel"]')) return true;
			const btn = document.querySelector('[data-testid="sidebar-workflows-btn"]');
			if (btn) btn.click();
			return false;
		})()`, nil, chromedp.WithPollingTimeout(15*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
}

func (tc *TestContext) clickInWorkflowsPanel(text string) error {
	return tc.clickInRegion(text, "workflows-panel")
}

func (tc *TestContext) clickButtonInWorkflowsPanel(text string) error {
	return tc.clickButtonInRegion(text, "workflows-panel")
}

func (tc *TestContext) clickInWorkflowsSplitPanel(text string) error {
	return tc.clickInRegion(text, "workflows-split-panel")
}

func (tc *TestContext) clickButtonInWorkflowsSplitPanel(text string) error {
	return tc.clickButtonInRegion(text, "workflows-split-panel")
}

// clickConfigRevision clicks the config history row of the revision
// remembered as name.
func (tc *TestContext) clickConfigRevision(name string) error {
	id, ok := tc.ConfigRevisions[name]
	if !ok {
		return fmt.Errorf("no config revision remembered as %q", name)
	}
	// Until its revision loads, the panel still shows the one selected
	// before, so wait for the diff caption to name it: a step right after,
	// such as Restore, would act on the old one. A click landing while the
	// list re-renders is lost, so click again until it does.
	js := fmt.Sprintf(`(() => {
		const t = document.querySelector('[data-testid="config-history-diff-caption"]')?.innerText ?? "";
		if (t.endsWith("to #%d") || t.startsWith("#%d,")) return true;
		[...document.querySelectorAll('[data-testid="config-history-item"]')].find((el) => el.innerText.includes("#%d ·"))?.click();
		return false;
	})()`, id, id, id)
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second), chromedp.WithPollingInterval(500*time.Millisecond)),
	); err != nil {
		var caption string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`document.querySelector('[data-testid="config-history-diff-caption"]')?.innerText ?? "<none>"`, &caption))
		return fmt.Errorf("revision #%d not shown (caption %q): %w", id, caption, err)
	}
	return nil
}

func (tc *TestContext) clickInSettingsPanel(text string) error {
	return tc.clickInRegion(text, "settings-panel")
}

func (tc *TestContext) clickButtonInSettingsPanel(text string) error {
	return tc.clickButtonInRegion(text, "settings-panel")
}

func (tc *TestContext) clickButtonInGitPanel(text string) error {
	// Prefer exact match to avoid "Branches" matching "Branches Diff".
	exactXPath := fmt.Sprintf(`(//*[@data-testid='git-panel']//button[normalize-space()='%s'])[1]`, text)
	containsXPath := fmt.Sprintf(`(//*[@data-testid='git-panel']//button[contains(., '%s')])[1]`, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.ActionFunc(func(ctx context.Context) error {
			// Try exact match first.
			if err := chromedp.WaitVisible(exactXPath).Do(ctx); err == nil {
				return chromedp.Click(exactXPath).Do(ctx)
			}
			// Fallback to contains match.
			if err := chromedp.WaitVisible(containsXPath).Do(ctx); err != nil {
				return err
			}
			return chromedp.Click(containsXPath).Do(ctx)
		}),
	)
}

// triggerRunNowForVisibleTask extracts the task ID from the detail view
// and calls the run API directly from the browser context.
func (tc *TestContext) triggerRunNowForVisibleTask() error {
	js := fmt.Sprintf(`(async () => {
		const panel = document.querySelector('[data-testid="tasks-panel"]') || document.querySelector('[data-testid="global-tasks-panel"]');
		if (!panel) return 'no panel found';
		const match = panel.innerText.match(/Task #(\d+)/);
		if (!match) return 'no Task #N in panel';
		const taskId = match[1];
		const resp = await fetch(%q + '/api/tasks/' + taskId + '/run', { method: 'POST', headers: { Authorization: 'Bearer ' + %q } });
		return 'taskId=' + taskId + ' status=' + resp.status;
	})()`, tc.BaseURL, apiToken())
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Evaluate(js, &result, func(ep *runtime.EvaluateParams) *runtime.EvaluateParams {
			return ep.WithAwaitPromise(true)
		}),
	); err != nil {
		return err
	}
	if !strings.Contains(result, "status=202") {
		return fmt.Errorf("Run Now API call unexpected: %s", result)
	}
	return nil
}

// captureVisibleTaskID extracts the task ID from the "Task #N" text in the
// tasks panel detail view and stores it in tc.TaskID for subsequent API steps.
func (tc *TestContext) captureVisibleTaskID() error {
	js := `(() => {
		const panel = document.querySelector('[data-testid="tasks-panel"]') || document.querySelector('[data-testid="global-tasks-panel"]');
		if (!panel) return '';
		const match = panel.innerText.match(/Task #(\d+)/);
		return match ? match[1] : '';
	})()`
	var idStr string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &idStr)); err != nil {
		return err
	}
	if idStr == "" {
		return fmt.Errorf("no Task #N found in panel detail view")
	}
	tc.TaskID = idStr
	return nil
}

func (tc *TestContext) clickButtonWithTitle(title string) error {
	sel := fmt.Sprintf(`button[title="%s"]`, title)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(sel, chromedp.ByQuery),
		waitSettled(sel),
		chromedp.Click(sel, chromedp.ByQuery),
	)
}

// clickWorktreeButtonForChannel clicks the "+wt" (new worktree from a branch or PR)
// button that belongs to a specific sidebar channel row. Every channel with a
// dir_path renders its own +wt button, so a plain button[data-testid=...] selector
// would hit whichever row comes first (e.g. the default DM); this scopes the
// click to the row whose name matches, so the worktree branches off the right
// project.
func (tc *TestContext) clickWorktreeButtonForChannel(name string) error {
	js := fmt.Sprintf(`(() => {
		const sidebar = document.querySelector('[data-testid="sidebar"]');
		if (!sidebar) return false;
		// Match the leaf element that shows the channel name. The displayed name
		// carries a random suffix (acme-notes-ab12), so match by substring — and
		// only leaves, so we don't latch onto a container that holds several rows
		// (whose first +wt button would be the wrong channel's).
		const nameEl = Array.from(sidebar.querySelectorAll('*')).find(
			(e) => e.childElementCount === 0 && e.textContent.includes(%q));
		if (!nameEl) return false;
		// Walk up to this row and click its own +wt button.
		let row = nameEl;
		for (let i = 0; i < 8 && row; i++) {
			const btn = row.querySelector('button[data-testid="sidebar-worktree-button"]');
			if (btn) { btn.click(); return true; }
			row = row.parentElement;
		}
		return false;
	})()`, name)
	var clicked bool
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(js, &clicked, chromedp.WithPollingTimeout(10*time.Second)),
	)
}

func (tc *TestContext) hoverElementWithText(text string) error {
	xpath := fmt.Sprintf(`(//*[contains(text(), '%s')])[1]`, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(xpath),
		chromedp.MouseClickXY(0, 0, chromedp.ButtonNone), // reset position
		chromedp.Evaluate(fmt.Sprintf(`
			(function() {
				const el = document.evaluate("%s", document, null,
					XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue;
				if (el) el.dispatchEvent(new MouseEvent('mouseover', {bubbles: true}));
			})()
		`, xpath), nil),
	)
}

func (tc *TestContext) hoverInSidebar(text string) error {
	xpath := fmt.Sprintf(`(//*[@data-testid='sidebar']//*[contains(text(), '%s')])[1]`, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(xpath),
		chromedp.Evaluate(fmt.Sprintf(`
			(function() {
				const el = document.evaluate("%s", document, null,
					XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue;
				if (el) el.dispatchEvent(new MouseEvent('mouseover', {bubbles: true}));
			})()
		`, xpath), nil),
	)
}

// restPointerInSidebar moves the real mouse to the middle of a sidebar row's
// text, so the page sees the pointer enter it (and leave the last one).
func (tc *TestContext) restPointerInSidebar(text string) error {
	xpath := fmt.Sprintf(`(//*[@data-testid='sidebar']//*[contains(text(), '%s')])[1]`, text)
	find := fmt.Sprintf(`document.evaluate(%q, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue`, xpath)
	return tc.restPointer(find, fmt.Sprintf("sidebar row %q", text))
}

// restPointerOnElement moves the real mouse to the middle of the element the
// CSS selector matches, so the page sees the pointer enter it.
func (tc *TestContext) restPointerOnElement(selector string) error {
	return tc.restPointer(fmt.Sprintf(`document.querySelector(%q)`, selector), fmt.Sprintf("element %q", selector))
}

// restPointer moves the real mouse to the middle of the element the find
// expression returns, once it has stopped moving, and checks the pointer is
// still on it a little later. Something that renders next to the element
// after it shows (a footer button whose list loads late) can push it out from
// under the pointer, which the page sees as the pointer leaving; then it moves
// the pointer again.
func (tc *TestContext) restPointer(find, what string) error {
	// The middle of the element, once it's been in the same place for three
	// polls in a row.
	locate := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return null;
		const r = el.getBoundingClientRect();
		if (r.width === 0) return null;
		const at = [r.left + r.width / 2, r.top + r.height / 2];
		const key = at.join(",");
		const seen = window.__bddRestAt;
		window.__bddRestAt = { key, n: seen && seen.key === key ? seen.n + 1 : 1 };
		return window.__bddRestAt.n >= 3 ? at : null;
	})()`, find)
	hovered := fmt.Sprintf(`(() => { const el = %s; return !!el && el.matches(":hover"); })()`, find)
	for range 3 {
		var at []float64
		if err := chromedp.Run(tc.chromeTab.ctx,
			chromedp.Evaluate(`window.__bddRestAt = null`, nil),
			chromedp.Poll(locate, &at, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
		); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		// Long enough for a hover tip's show delay to run out. The pointer
		// leaves first: one already resting there, as after a click, would
		// enter nothing.
		var still bool
		if err := chromedp.Run(tc.chromeTab.ctx,
			chromedp.MouseEvent(input.MouseMoved, 0, 0),
			chromedp.MouseEvent(input.MouseMoved, at[0], at[1]),
			chromedp.Sleep(400*time.Millisecond),
			chromedp.Evaluate(hovered, &still),
		); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if still {
			return nil
		}
	}
	return fmt.Errorf("%s: the pointer kept ending up off it", what)
}

// dragAcrossText selects text the way a person does: the real mouse presses
// at the start of the first line of text in the element the CSS selector
// matches and drags to its end.
func (tc *TestContext) dragAcrossText(selector string) error {
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return null;
		const w = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, { acceptNode: (n) => (n.textContent.trim() ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP) });
		const node = w.nextNode();
		if (!node) return null;
		const range = document.createRange();
		range.selectNodeContents(node);
		const r = range.getClientRects()[0];
		return r && r.width > 0 ? [r.left + 1, r.right - 1, r.top + r.height / 2] : null;
	})()`, selector)
	var at []float64
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, &at, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		return fmt.Errorf("text in %q: %w", selector, err)
	}
	x0, x1, y := at[0], at[1], at[2]
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.MouseEvent(input.MouseMoved, x0, y),
		chromedp.MouseEvent(input.MousePressed, x0, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, (x0+x1)/2, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, x1, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseReleased, x1, y, chromedp.ButtonLeft),
	)
}

// assertSelectedText checks the page's text selection holds want.
func (tc *TestContext) assertSelectedText(want string) error {
	var got string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`window.getSelection().toString()`, &got)); err != nil {
		return err
	}
	if !strings.Contains(got, want) {
		return fmt.Errorf("selected text %q does not contain %q", got, want)
	}
	return nil
}

func (tc *TestContext) movePointerOffSidebar() error {
	js := `(() => { const r = document.querySelector("[data-testid='sidebar']").getBoundingClientRect(); return [r.right + 200, r.top + 200]; })()`
	var at []float64
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &at)); err != nil {
		return err
	}
	return chromedp.Run(tc.chromeTab.ctx, chromedp.MouseEvent(input.MouseMoved, at[0], at[1]))
}

// setChannelOrigin points the channel's repo at url, which picks the CLI
// the daemon looks its PR up with.
func (tc *TestContext) setChannelOrigin(url string) error {
	if tc.ChannelDir == "" {
		return fmt.Errorf("no channel dir set; use 'I set up a test channel via API for git repo' step first")
	}
	if out, err := exec.Command("git", "-C", tc.ChannelDir, "remote", "add", "origin", url).CombinedOutput(); err != nil {
		return fmt.Errorf("adding origin: %s: %w", out, err)
	}
	return nil
}

// fakeGhPR puts a gh on the daemon's PATH (it runs in this container) that
// reports PR number, titled title, open on whatever branch is asked about.
// cleanup removes it. A real gh on PATH is left alone: the step fails.
func (tc *TestContext) fakeGhPR(number int, title string) error {
	view, _ := json.Marshal(map[string]any{
		"number": number, "url": fmt.Sprintf("https://github.com/o/r/pull/%d", number),
		"baseRefName": "main", "headRefName": "feat", "state": "OPEN", "title": title, "isDraft": false,
	})
	return tc.fakeCLI("gh", "pr view", string(view))
}

// fakeGlabMR is fakeGhPR for glab: it reports MR iid, opened on whatever
// branch is asked about.
func (tc *TestContext) fakeGlabMR(iid int, title string) error {
	list, _ := json.Marshal([]map[string]any{{
		"iid": iid, "web_url": fmt.Sprintf("https://gitlab.example.com/g/r/-/merge_requests/%d", iid),
		"target_branch": "main", "source_branch": "feat", "state": "opened", "title": title, "draft": false,
	}})
	return tc.fakeCLI("glab", "mr list", string(list))
}

// fakeGhOpenPR puts a gh on the daemon's PATH that lists one open PR,
// number titled title on branch, and checks it out on that branch.
func (tc *TestContext) fakeGhOpenPR(number int, title, branch string) error {
	list, _ := json.Marshal([]map[string]any{{
		"number": number, "url": fmt.Sprintf("https://github.com/o/r/pull/%d", number),
		"baseRefName": "main", "headRefName": branch, "state": "OPEN", "title": title, "isDraft": false,
	}})
	return tc.fakeCLICases("gh", [][2]string{
		{"pr list", fmt.Sprintf("echo '%s'", list)},
		{"pr checkout", fmt.Sprintf("git checkout -q -b '%s'", branch)},
	})
}

// fakeCLI installs a fake bin in /usr/local/bin that prints out for the
// subcommand sub (its first two args) and fails for anything else.
func (tc *TestContext) fakeCLI(bin, sub, out string) error {
	return tc.fakeCLICases(bin, [][2]string{{sub, fmt.Sprintf("echo '%s'", out)}})
}

// fakeCLICases installs a fake bin in /usr/local/bin that runs the shell
// command of the case whose subcommand (its first two args) it is called
// with, and fails for anything else.
func (tc *TestContext) fakeCLICases(bin string, cases [][2]string) error {
	if found, err := exec.LookPath(bin); err == nil {
		return fmt.Errorf("a %s is already on PATH at %s", bin, found)
	}
	path := "/usr/local/bin/" + bin
	script := "#!/bin/sh\ncase \"$1 $2\" in\n"
	for _, c := range cases {
		script += fmt.Sprintf("%q) %s ;;\n", c[0], c[1])
	}
	script += fmt.Sprintf("*) echo \"fake %s: unsupported: $*\" >&2; exit 1 ;;\nesac\n", bin)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return err
	}
	tc.FakeBinPaths = append(tc.FakeBinPaths, path)
	return nil
}

// assertRowInfo checks the one row-info popup shows the channel's (or
// worktree's) directory and the given branch line. It shows as the pointer
// arrives, so it gets only a moment's grace.
func (tc *TestContext) assertRowInfo(kind, branch string) error {
	path := tc.ChannelDir
	if kind == "worktree" {
		path = tc.WorktreePath
	}
	want := path + "|" + branch
	js := `(() => {
		const popups = document.querySelectorAll("[data-testid='sidebar-row-info']");
		if (popups.length !== 1) return popups.length + " popups";
		const text = (id) => popups[0].querySelector("[data-testid='" + id + "']")?.textContent ?? "";
		return text("sidebar-row-info-path") + "|" + text("sidebar-row-info-branch");
	})()`
	var got string
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
			return err
		}
		if got == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("row info shows %q right after hovering, want %q", got, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// assertRowInfoLine checks the row-info popup's line reads want, with
// {head} standing for the channel's short HEAD commit.
func (tc *TestContext) assertRowInfoLine(key, want string) error {
	if strings.Contains(want, "{head}") {
		out, err := exec.Command("git", "-C", tc.ChannelDir, "rev-parse", "--short=7", "HEAD").CombinedOutput()
		if err != nil {
			return fmt.Errorf("git rev-parse: %v: %s", err, out)
		}
		want = strings.ReplaceAll(want, "{head}", strings.TrimSpace(string(out)))
	}
	return tc.pollRowInfoLine(key, func(got string) bool { return got == want }, "want %q", want)
}

// assertRowInfoLineAbsent checks the row-info popup has no such line.
func (tc *TestContext) assertRowInfoLineAbsent(key string) error {
	return tc.pollRowInfoLine(key, func(got string) bool { return got == "<none>" }, "want no %s line", key)
}

// pollRowInfoLine waits for the one row-info popup's key line to satisfy
// ok; "<none>" stands for a missing line. The wait covers a branch poller
// tick (5s), for lines that change after a commit.
func (tc *TestContext) pollRowInfoLine(key string, ok func(string) bool, wantFormat string, wantArgs ...any) error {
	js := fmt.Sprintf(`(() => {
		const popups = document.querySelectorAll("[data-testid='sidebar-row-info']");
		if (popups.length !== 1) return popups.length + " popups";
		return popups[0].querySelector("[data-testid='sidebar-row-info-%s']")?.textContent ?? "<none>";
	})()`, key)
	var got string
	deadline := time.Now().Add(8 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
			return err
		}
		if ok(got) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("row info %s line is %q, "+wantFormat, append([]any{key, got}, wantArgs...)...)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// commitInWorktree makes an empty commit in the worktree set up by the
// "I set up a worktree" step.
func (tc *TestContext) commitInWorktree(message string) error {
	if tc.WorktreePath == "" {
		return fmt.Errorf("no worktree set up")
	}
	out, err := exec.Command("git", "-C", tc.WorktreePath, "commit", "--allow-empty", "-m", message).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git commit: %v: %s", err, out)
	}
	return nil
}

func (tc *TestContext) rightClickElementWithText(text string) error {
	xpath := fmt.Sprintf(`(//*[contains(text(), '%s')])[1]`, text)
	return tc.rightClickXPath(xpath)
}

func (tc *TestContext) rightClickInSidebar(text string) error {
	xpath := fmt.Sprintf(`(//*[@data-testid='sidebar']//*[contains(text(), '%s')])[1]`, text)
	return tc.rightClickXPath(xpath)
}

func (tc *TestContext) rightClickXPath(xpath string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(xpath),
		chromedp.Evaluate(fmt.Sprintf(`
			(function() {
				const el = document.evaluate("%s", document, null,
					XPathResult.FIRST_ORDERED_NODE_TYPE, null).singleNodeValue;
				if (el) el.dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, button: 2}));
			})()
		`, xpath), nil),
	)
}

// --- Extended DOM interaction steps ---

func (tc *TestContext) clearAndTypeInto(text, selector string) error {
	text = tc.resolvePlaceholders(text)
	// Clear the field using React-compatible native setter + input event.
	clearJS := fmt.Sprintf(`
		(function() {
			const el = document.querySelector(%q);
			if (!el) return false;
			const tag = el.tagName.toLowerCase();
			const proto = tag === 'textarea'
				? window.HTMLTextAreaElement.prototype
				: window.HTMLInputElement.prototype;
			const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
			setter.call(el, '');
			el.dispatchEvent(new Event('input', { bubbles: true }));
			return true;
		})()
	`, selector)
	var ok bool
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
		chromedp.Click(selector, chromedp.ByQuery),
		chromedp.Evaluate(clearJS, &ok),
		chromedp.SendKeys(selector, text, chromedp.ByQuery),
	)
}

func (tc *TestContext) selectFrom(value, selector string) error {
	value = tc.resolvePlaceholders(value)
	// Set value and dispatch change event for React compatibility.
	js := fmt.Sprintf(`
		(function() {
			const el = document.querySelector(%q);
			if (!el) return false;
			const nativeInputValueSetter = Object.getOwnPropertyDescriptor(
				window.HTMLSelectElement.prototype, 'value').set;
			nativeInputValueSetter.call(el, %q);
			el.dispatchEvent(new Event('change', { bubbles: true }));
			return true;
		})()
	`, selector, value)
	var ok bool
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(selector, chromedp.ByQuery),
		chromedp.Evaluate(js, &ok),
	); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("select element %q not found", selector)
	}
	return nil
}

// --- Keyboard steps ---

func (tc *TestContext) pressEnter() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.KeyEvent("\r"))
}

func (tc *TestContext) pressShiftEnter() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.KeyEvent("\r", chromedp.KeyModifiers(input.ModifierShift)))
}

// tapSendModeCycleKey presses and releases the composer's lone cycle
// modifier: Meta on macOS, Control elsewhere (the headless browser's case).
func (tc *TestContext) tapSendModeCycleKey() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var isMac bool
		if err := chromedp.Evaluate(`navigator.platform.includes("Mac")`, &isMac).Do(ctx); err != nil {
			return err
		}
		key, code, vk, mod := "Control", "ControlLeft", int64(17), input.ModifierCtrl
		if isMac {
			key, code, vk, mod = "Meta", "MetaLeft", 91, input.ModifierMeta
		}
		if err := input.DispatchKeyEvent(input.KeyRawDown).WithKey(key).WithCode(code).WithWindowsVirtualKeyCode(vk).WithModifiers(mod).Do(ctx); err != nil {
			return err
		}
		return input.DispatchKeyEvent(input.KeyUp).WithKey(key).WithCode(code).WithWindowsVirtualKeyCode(vk).Do(ctx)
	}))
}

// pressCtrlKey presses Ctrl and a letter on the focused element: the
// shortcut modifier off macOS, the headless browser's case.
func (tc *TestContext) pressCtrlKey(letter string) error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.KeyEvent(strings.ToLower(letter), chromedp.KeyModifiers(input.ModifierCtrl)))
}

func (tc *TestContext) pressEscape() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.KeyEvent("\x1b"))
}

// assertFocusIn checks the focused element matches selector.
func (tc *TestContext) assertFocusIn(selector string) error {
	var focused string
	js := fmt.Sprintf(`(() => {
		const el = document.activeElement;
		if (el && el.matches(%q)) return '';
		return el ? el.outerHTML.slice(0, 120) : 'nothing';
	})()`, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &focused)); err != nil {
		return err
	}
	if focused != "" {
		return fmt.Errorf("focus isn't in %s but in %s", selector, focused)
	}
	return nil
}

// clearField selects a field's text and deletes it with a key press, so the
// page sees the edit the way it would a user's.
func (tc *TestContext) clearField(selector string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Focus(selector, chromedp.ByQuery),
		chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q).select()`, selector), nil),
		chromedp.KeyEvent("\b"),
	)
}

// --- Editor steps ---

// openFileInEditorTree clicks a file by name in the Editor layout's file-tree
// panel (data-testid="file-tree-panel"), loading it into the CodeMirror editor.
func (tc *TestContext) openFileInEditorTree(name string) error {
	return tc.clickInRegion(name, "file-tree-panel")
}

// typeIntoDatabaseConsole replaces the Database panel console's text with
// text, typed as keys, and waits for it to show.
func (tc *TestContext) typeIntoDatabaseConsole(text string) error {
	const content = `document.querySelector("[data-testid='db-console-editor'] .cm-content")`
	var ok bool
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`!!%s`, content), nil, chromedp.WithPollingTimeout(15*time.Second)),
		chromedp.Evaluate(fmt.Sprintf(`(() => { %s.focus(); return true; })()`, content), &ok),
		chromedp.KeyEvent("a", chromedp.KeyModifiers(input.ModifierCtrl)),
		chromedp.KeyEvent(kb.Backspace),
		chromedp.KeyEvent(text),
	); err != nil {
		return err
	}
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`%s.textContent === %q`, content, text), nil, chromedp.WithPollingTimeout(5*time.Second), chromedp.WithPollingInterval(50*time.Millisecond)),
	); err != nil {
		var got string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(content+".textContent", &got))
		return fmt.Errorf("the database console holds %q, not %q: %w", got, text, err)
	}
	return nil
}

// appendToCodeEditor focuses the CodeMirror editor, moves the caret to the end
// of the document, and types text there, then waits for it to show. CM6
// renders a contenteditable (not a textarea) and takes real key events
// through its beforeinput/keydown path.
func (tc *TestContext) appendToCodeEditor(text string) error {
	// The cursor goes to the end with Ctrl+End, a key CodeMirror handles in
	// order with the typing. A DOM selection set from script reaches its
	// state asynchronously, so keys sent right after can land where the
	// cursor was, at the start.
	var ok bool
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(`!!document.querySelector('.cm-content')`, nil, chromedp.WithPollingTimeout(15*time.Second)),
		chromedp.Evaluate(`(() => { document.querySelector('.cm-content').focus(); return true; })()`, &ok),
		chromedp.KeyEvent(kb.End, chromedp.KeyModifiers(input.ModifierCtrl)),
		chromedp.KeyEvent(text),
	); err != nil {
		return err
	}
	// The caller acts on the edit next (often writing the file on disk), so
	// it has to be in the document first.
	lastLineJS := `(() => { const lines = document.querySelectorAll('.cm-content .cm-line'); return lines.length ? lines[lines.length - 1].textContent : ""; })()`
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`%s.endsWith(%q)`, lastLineJS, text), nil, chromedp.WithPollingTimeout(5*time.Second), chromedp.WithPollingInterval(50*time.Millisecond)),
	); err != nil {
		var last string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(lastLineJS, &last))
		return fmt.Errorf("the editor's last line %q doesn't end with %q: %w", last, text, err)
	}
	return nil
}

// codeEditorScrollerJS finds the element the code editor scrolls in: the
// one holding CodeMirror's view.
const codeEditorScrollerJS = `document.querySelector('.cm-editor')?.parentElement`

// tabViewSettle outlasts the editor's wait before it records where a tab is.
const tabViewSettle = 500 * time.Millisecond

// clickCodeEditorLine clicks a visible line of the code editor by its text,
// putting the cursor there.
func (tc *TestContext) clickCodeEditorLine(text string) error {
	js := fmt.Sprintf(`(() => {
		const line = [...document.querySelectorAll('.cm-line')].find((l) => l.textContent === %q);
		if (!line) return null;
		const r = line.getBoundingClientRect();
		return { x: r.left + Math.min(20, r.width / 2), y: r.top + r.height / 2, ok: true };
	})()`, text)
	var box struct {
		X, Y float64
		OK   bool
	}
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`[...document.querySelectorAll('.cm-line')].some((l) => l.textContent === %q)`, text), nil, chromedp.WithPollingTimeout(10*time.Second)),
		chromedp.Evaluate(js, &box),
	); err != nil {
		return err
	}
	if !box.OK {
		return fmt.Errorf("code editor line %q not found", text)
	}
	return chromedp.Run(tc.chromeTab.ctx, chromedp.MouseClickXY(box.X, box.Y), chromedp.Sleep(tabViewSettle))
}

// codeEditorTopLineJS returns the text of the first line in view.
const codeEditorTopLineJS = `(() => {
	const s = ` + codeEditorScrollerJS + `;
	if (!s) return "";
	const top = s.getBoundingClientRect().top;
	const line = [...document.querySelectorAll('.cm-line')].find((l) => l.getBoundingClientRect().bottom > top + 1);
	return line?.textContent ?? "";
})()`

// scrollCodeEditorTo scrolls the code editor down until the line reading
// text is the first in view, then waits for the tab to record it. Lines are
// drawn as they come into view, so it scrolls a screen at a time until the
// line is drawn, then lines it up.
func (tc *TestContext) scrollCodeEditorTo(text string) error {
	js := fmt.Sprintf(`(() => {
		const s = %s;
		if (!s) return false;
		const line = [...document.querySelectorAll('.cm-line')].find((l) => l.textContent === %q);
		if (!line) { s.scrollTop += s.clientHeight; return false; }
		const delta = line.getBoundingClientRect().top - s.getBoundingClientRect().top;
		s.scrollTop += delta;
		return Math.abs(delta) < 1;
	})()`, codeEditorScrollerJS, text)
	for range 100 {
		var done bool
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &done), chromedp.Sleep(50*time.Millisecond)); err != nil {
			return err
		}
		if done {
			return chromedp.Run(tc.chromeTab.ctx, chromedp.Sleep(tabViewSettle))
		}
	}
	return fmt.Errorf("couldn't scroll the code editor to %q", text)
}

// assertCodeEditorTopLine polls until the first line in view reads text.
func (tc *TestContext) assertCodeEditorTopLine(text string) error {
	poll := fmt.Sprintf(`%s === %q`, codeEditorTopLineJS, text)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(poll, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		var got string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(codeEditorTopLineJS, &got))
		return fmt.Errorf("top line %q, want %q: %w", got, text, err)
	}
	return nil
}

// assertEditorTabsOverflow checks the tabs don't all fit, so whether the
// active one is in view means something.
func (tc *TestContext) assertEditorTabsOverflow() error {
	var ok bool
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`(() => { const s = document.querySelector('[data-testid="editor-tabs"]'); return !!s && s.scrollWidth > s.clientWidth + 20; })()`, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the editor tabs fit their strip")
	}
	return nil
}

// assertEditorTabInView polls until the tab for path lies fully inside the
// tab strip's visible part.
func (tc *TestContext) assertEditorTabInView(path string) error {
	poll := fmt.Sprintf(`(() => {
		const s = document.querySelector('[data-testid="editor-tabs"]');
		const t = s?.querySelector('[data-testid="editor-tab"][data-path=%q]');
		if (!s || !t) return false;
		const sr = s.getBoundingClientRect(), tr = t.getBoundingClientRect();
		return tr.left >= sr.left - 1 && tr.right <= sr.left + s.clientWidth + 1;
	})()`, path)
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(poll, nil, chromedp.WithPollingTimeout(10*time.Second)))
}

// scrollEditorTabsToStart scrolls the tab strip back to its first tab.
func (tc *TestContext) scrollEditorTabsToStart() error {
	var ok bool
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`(() => { const s = document.querySelector('[data-testid="editor-tabs"]'); if (s) s.scrollLeft = 0; return true; })()`, &ok))
}

// scrollIntoView scrolls the element matching selector into view and waits
// two frames, so the scroll events have fired before the next step: a popover
// that closes when its container scrolls would otherwise close as soon as a
// click (which scrolls its target into view first) opens it.
func (tc *TestContext) scrollIntoView(selector string) error {
	var ok bool
	js := fmt.Sprintf(`new Promise((resolve) => {
		const el = document.querySelector(%q);
		if (!el) return resolve(false);
		el.scrollIntoView({ block: "nearest", inline: "nearest" });
		requestAnimationFrame(() => requestAnimationFrame(() => resolve(true)));
	})`, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no element matches %s", selector)
	}
	return nil
}

// treeRowOffMiddleJS returns how far the file tree's row for a path key is
// from the middle of the tree's visible part, in pixels, or null without it.
func treeRowOffMiddleJS(pathKey string) string {
	return fmt.Sprintf(`(() => {
		const pane = document.querySelector('[data-testid="file-tree-scroll"]');
		const row = pane?.querySelector('[data-testid="file-tree-entry"][data-path=%q]');
		if (!row) return null;
		const p = pane.getBoundingClientRect(), r = row.getBoundingClientRect();
		return Math.round(r.top + r.height / 2 - p.top - p.height / 2);
	})()`, pathKey)
}

// scrollTreeToMiddle scrolls the file tree until the row is in its middle: a
// place that only scrolling the row into view wouldn't bring it back to.
func (tc *TestContext) scrollTreeToMiddle(pathKey string) error {
	js := fmt.Sprintf(`(() => {
		const off = %s;
		if (off === null) return false;
		document.querySelector('[data-testid="file-tree-scroll"]').scrollTop += off;
		return true;
	})()`, treeRowOffMiddleJS(pathKey))
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		return fmt.Errorf("no row %s in the file tree: %w", pathKey, err)
	}
	return tc.assertTreeRowInMiddle(pathKey)
}

// assertTreeRowInMiddle polls until the row is in the file tree's middle.
func (tc *TestContext) assertTreeRowInMiddle(pathKey string) error {
	off := treeRowOffMiddleJS(pathKey)
	poll := fmt.Sprintf(`(() => { const off = %s; return off !== null && Math.abs(off) <= 2; })()`, off)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(poll, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		var got string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(fmt.Sprintf(`String(%s)`, off), &got))
		return fmt.Errorf("%s is %s px off the file tree's middle: %w", pathKey, got, err)
	}
	return nil
}

// assertCodeEditorCursorLine polls until the line holding the cursor reads text.
func (tc *TestContext) assertCodeEditorCursorLine(text string) error {
	poll := fmt.Sprintf(`document.querySelector('.cm-activeLine')?.textContent === %q`, text)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(poll, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		var got string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`document.querySelector('.cm-activeLine')?.textContent ?? ''`, &got))
		return fmt.Errorf("cursor on %q, want %q: %w", got, text, err)
	}
	return nil
}

// saveEditor triggers the editor's Cmd/Ctrl+S save handler (registered on
// window) so the edited buffer is flushed to disk before the agent commits it.
func (tc *TestContext) saveEditor() error {
	js := `(() => {
		window.dispatchEvent(new KeyboardEvent('keydown', {key:'s', code:'KeyS', ctrlKey:true, metaKey:true, bubbles:true, cancelable:true}));
		return true;
	})()`
	var ok bool
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok))
}

// --- Wait steps ---

func (tc *TestContext) waitDuration(duration string) error {
	d, err := time.ParseDuration(duration)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", duration, err)
	}
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Sleep(d))
}

// --- Extended assertion steps ---

func (tc *TestContext) assertPageNotContainsText(unexpected string) error {
	var body string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Text("body", &body, chromedp.ByQuery),
	); err != nil {
		return err
	}
	if strings.Contains(body, unexpected) {
		return fmt.Errorf("page body unexpectedly contains %q", unexpected)
	}
	return nil
}

func (tc *TestContext) assertElementNotExist(selector string) error {
	var exists bool
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q) !== null`, selector), &exists),
	); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("element %q unexpectedly exists", selector)
	}
	return nil
}

func (tc *TestContext) addPanel(panelName string) error {
	// Click "Add panel", wait for the dropdown, then click the panel option.
	// The dropdown is portaled to document.body as [data-testid="add-panel-menu"];
	// each button has text like "Chat ↓", "Tasks →", etc.
	//
	// This is deliberately three plain evaluations rather than one that returns
	// a setTimeout-backed Promise: awaiting a pending Promise across the CDP
	// boundary lets V8 collect it before it settles, which showed up as a flaky
	// `addPanel: Promise was collected (-32000)`. Polling for the dropdown is
	// also faster than a fixed sleep and matches the rest of this suite.
	openJS := `(() => {
		const addBtn = document.querySelector('button[title="Add panel"]');
		if (!addBtn) return false;
		addBtn.click();
		return true;
	})()`
	// Singleton panels (Tasks, Git, Memory, ...) render the option disabled when
	// one is already open. Treat that as a no-op so the step stays idempotent
	// when navigating back to a channel whose saved layout already has the
	// panel, and re-click the toggle to close the dropdown so it does not block
	// later clicks.
	clickJS := fmt.Sprintf(`(() => {
		const dropdown = document.querySelector('[data-testid="add-panel-menu"]');
		if (!dropdown) return "no dropdown found";
		const btn = Array.from(dropdown.querySelectorAll('button')).find(
			b => b.textContent.includes('%s')
		);
		if (!btn) return "panel option not found in dropdown";
		if (btn.disabled) {
			const addBtn = document.querySelector('button[title="Add panel"]');
			if (addBtn) addBtn.click();
			return "ok";
		}
		btn.click();
		return "ok";
	})()`, panelName)

	var opened bool
	var result string
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Evaluate(openJS, &opened),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if !opened {
				return errors.New("no Add panel button found")
			}
			return nil
		}),
		chromedp.Poll(`!!document.querySelector('[data-testid="add-panel-menu"]')`, nil,
			chromedp.WithPollingTimeout(10*time.Second)),
		chromedp.Evaluate(clickJS, &result),
	)
	if err != nil {
		return fmt.Errorf("addPanel %q: %w", panelName, err)
	}
	if result != "ok" {
		return fmt.Errorf("addPanel %q: %s", panelName, result)
	}
	return nil
}

// openAddPanelMenuInGitPanel clicks the Git leaf's own "Add panel" button (each
// leaf header has one) so the panel selector opens anchored to the Git panel —
// choosing a "↓" option there splits the new panel in BELOW Git. The first
// document-wide Add-panel button would target the wrong leaf, so we scope to the
// leaf wrapping [data-testid="git-panel"]. A synthetic mouse event at the button
// drives the docs-capture cursor.
func (tc *TestContext) openAddPanelMenuInGitPanel() error {
	js := `(function(){
		var git = document.querySelector('[data-testid="git-panel"]');
		if (!git) return 'no git panel';
		var addBtn = null, el = git;
		for (var i = 0; i < 6 && el; i++) {
			el = el.parentElement;
			if (el) { var b = el.querySelector('button[title="Add panel"]'); if (b) { addBtn = b; break; } }
		}
		if (!addBtn) return 'no add-panel button near git panel';
		var r = addBtn.getBoundingClientRect();
		var cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
		window.dispatchEvent(new MouseEvent('mousemove', {bubbles: true, clientX: cx, clientY: cy}));
		window.dispatchEvent(new MouseEvent('mousedown', {bubbles: true, clientX: cx, clientY: cy}));
		addBtn.click();
		return 'ok';
	})()`
	findJS := `(function(){var git=document.querySelector('[data-testid="git-panel"]');if(!git)return null;var el=git;for(var i=0;i<6&&el;i++){el=el.parentElement;if(el){var b=el.querySelector('button[title="Add panel"]');if(b)return b;}}return null;})()`
	var res string
	actions := leadCursorActions(findJS)
	actions = append(actions, chromedp.Evaluate(js, &res))
	if err := chromedp.Run(tc.chromeTab.ctx, actions...); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("open add-panel menu in git panel: %s", res)
	}
	return nil
}

// openAddPanelMenuFirst clicks the first pane's "Add panel" button (cursor-
// driven so the docs cursor moves to it) and leaves the selector open. Use on a
// single-pane layout (e.g. the Terminal tab with just a shell) where there's one
// such button; the open menu is then recorded before a "<name> ↓" pick.
func (tc *TestContext) openAddPanelMenuFirst() error {
	js := `(function(){
		var b = document.querySelector('button[title="Add panel"]');
		if (!b) return 'no add-panel button';
		var r = b.getBoundingClientRect();
		var cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
		window.dispatchEvent(new MouseEvent('mousemove', {bubbles: true, clientX: cx, clientY: cy}));
		window.dispatchEvent(new MouseEvent('mousedown', {bubbles: true, clientX: cx, clientY: cy}));
		b.click();
		return 'ok';
	})()`
	var res string
	actions := leadCursorActions(`document.querySelector('button[title="Add panel"]')`)
	actions = append(actions, chromedp.Evaluate(js, &res))
	if err := chromedp.Run(tc.chromeTab.ctx, actions...); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("open add-panel menu: %s", res)
	}
	return nil
}

// addPanelBelowFromMenu clicks the "<name> ↓" option in the open add-panel menu,
// which splits the new panel in below the leaf the menu was opened from.
func (tc *TestContext) addPanelBelowFromMenu(name string) error {
	js := fmt.Sprintf(`(function(){
		var menu = document.querySelector('[data-testid="add-panel-menu"]');
		if (!menu) return 'no add-panel menu';
		var btn = Array.from(menu.querySelectorAll('button')).find(function(b){
			return b.textContent.includes(%q) && b.textContent.includes('↓');
		});
		if (!btn) return 'option not found';
		var r = btn.getBoundingClientRect();
		var cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
		window.dispatchEvent(new MouseEvent('mousemove', {bubbles: true, clientX: cx, clientY: cy}));
		window.dispatchEvent(new MouseEvent('mousedown', {bubbles: true, clientX: cx, clientY: cy}));
		btn.click();
		return 'ok';
	})()`, name)
	findJS := fmt.Sprintf(`(function(){var menu=document.querySelector('[data-testid="add-panel-menu"]');if(!menu)return null;return Array.from(menu.querySelectorAll('button')).find(function(b){return b.textContent.includes(%q)&&b.textContent.includes('↓');})||null;})()`, name)
	var res string
	actions := leadCursorActions(findJS)
	actions = append(actions, chromedp.Evaluate(js, &res))
	if err := chromedp.Run(tc.chromeTab.ctx, actions...); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("add %q panel below from menu: %s", name, res)
	}
	return nil
}

func (tc *TestContext) clickTaskCreateButton() error {
	// The task create "+" button is a small button inside the tasks panel list header,
	// next to the "{n} task(s)" count text. We find it by locating the span with
	// "task" text and clicking the sibling button.
	js := `
		(function() {
			const spans = document.querySelectorAll('span');
			for (const s of spans) {
				if (s.textContent.match(/\d+ tasks?$/)) {
					const btn = s.parentElement.querySelector('button');
					if (btn && btn.textContent.trim() === '+') {
						btn.click();
						return true;
					}
				}
			}
			return false;
		})()
	`
	var found bool
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &found)); err != nil {
		return fmt.Errorf("clicking task create button: %w", err)
	}
	if !found {
		return fmt.Errorf("task create '+' button not found near task count")
	}
	return nil
}

// WithPollingInterval(100ms) switches Poll to setTimeout-based polling — the
// default "raf" mode is throttled to ~1Hz in headless Chrome on pages that
// aren't actively painted (Vite dev server in CI), causing 10s waits to fire
// only a handful of times and miss text that briefly flashed.
func (tc *TestContext) waitForTextToAppearWithTimeout(timeout, text string) error {
	d, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`document.body.innerText.includes(%q)`, text),
			nil, chromedp.WithPollingTimeout(d), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
}

func (tc *TestContext) waitForTextToDisappearWithTimeout(timeout, text string) error {
	d, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`!document.body.innerText.includes(%q)`, text),
			nil, chromedp.WithPollingTimeout(d), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
}

// waitForSelectorToDisappear polls until the CSS selector matches no element.
// Used to wait for the agent's run to finish (the chat's Stop button unmounts).
func (tc *TestContext) waitForSelectorToDisappear(timeout, selector string) error {
	d, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`document.querySelector(%q) === null`, selector),
			nil, chromedp.WithPollingTimeout(d), chromedp.WithPollingInterval(200*time.Millisecond)),
	)
}

// waitForSelectorToDisappearBestEffort waits like waitForSelectorToDisappear but
// never fails the scenario — used by the single-take journey for agent-completion
// waits (e.g. the chat "Stop" button), where one slower-than-usual reply must not
// abort the whole continuous recording; the tour just moves on.
func (tc *TestContext) waitForSelectorToDisappearBestEffort(timeout, selector string) error {
	_ = tc.waitForSelectorToDisappear(timeout, selector)
	return nil
}

// waitForSelectorVisibleWithTimeout polls until the selector exists and has a
// non-zero box, bounded by timeout (a hung agent fails fast rather than at the
// scenario deadline).
func (tc *TestContext) waitForSelectorVisibleWithTimeout(timeout, selector string) error {
	d, err := time.ParseDuration(timeout)
	if err != nil {
		return fmt.Errorf("invalid timeout %q: %w", timeout, err)
	}
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); if (!el) return false; const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; })()`, selector)
	err = chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(js, nil, chromedp.WithPollingTimeout(d), chromedp.WithPollingInterval(200*time.Millisecond)),
	)
	if err != nil {
		return fmt.Errorf("%w; page state: %s", err, tc.pageStateSummary())
	}
	return nil
}

// pageStateSummary says what the page shows, for a failed wait's error: which
// panes it holds and the end of its text, where a pane's error lands.
func (tc *TestContext) pageStateSummary() string {
	ctx, cancel := context.WithTimeout(tc.chromeTab.ctx, 5*time.Second)
	defer cancel()
	var summary string
	err := chromedp.Run(ctx, chromedp.Evaluate(`JSON.stringify({
		hash: location.hash,
		panes: [...document.querySelectorAll('[data-testid$="-pane"]')].map((e) => e.dataset.testid),
		text: document.body.innerText.slice(-600),
	})`, &summary))
	if err != nil {
		return "unavailable: " + err.Error()
	}
	return summary
}

// waitForSelectorVisibleBestEffort waits like waitForSelectorVisibleWithTimeout
// but never fails the scenario — used for content that depends on a live agent
// (e.g. an agent-created playground) so a rare miss doesn't break the journey.
func (tc *TestContext) waitForSelectorVisibleBestEffort(timeout, selector string) error {
	_ = tc.waitForSelectorVisibleWithTimeout(timeout, selector)
	return nil
}

// selectCreatedPlayground ensures the Playground panel shows a playground: if its
// iframe isn't already rendering, it picks the first real option from the panel's
// <select> (the agent-created playground). Best-effort — no-op if nothing to pick
// (the iframe wait that follows is the real, lenient gate). This avoids relying
// on the playground.update WS event's auto-select, which can be missed.
func (tc *TestContext) selectCreatedPlayground() error {
	js := `(() => {
		const panel = document.querySelector('[data-testid="playground-panel"]');
		if (!panel) return 'no-panel';
		if (panel.querySelector('iframe')) return 'ok';
		const sel = panel.querySelector('select');
		if (!sel) return 'no-select';
		const opt = Array.from(sel.options).find(o => o.value && !o.disabled);
		if (!opt) return 'no-option';
		const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value').set;
		setter.call(sel, opt.value);
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		return 'ok';
	})()`
	var res string
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res))
}

func (tc *TestContext) clickLabelWithText(text string) error {
	xpath := fmt.Sprintf(`//label[contains(text(), '%s')]`, text)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(xpath),
		chromedp.Click(xpath),
	)
}

func (tc *TestContext) waitForTextToAppear(text string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`document.body.innerText.includes(%q)`, text),
			nil, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
}

func (tc *TestContext) waitForTextToDisappear(text string) error {
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll(fmt.Sprintf(`!document.body.innerText.includes(%q)`, text),
			nil, chromedp.WithPollingTimeout(10*time.Second), chromedp.WithPollingInterval(100*time.Millisecond)),
	)
}

// --- Debug steps ---

func (tc *TestContext) takeScreenshot() error {
	var buf []byte
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.FullScreenshot(&buf, 90),
	); err != nil {
		return err
	}
	dir := "screenshots"
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, fmt.Sprintf("screenshot-%d.png", time.Now().UnixMilli()))
	return os.WriteFile(path, buf, 0o644)
}

// captureDocScreenshot writes a deterministically-named viewport PNG for the
// docs site. It is a no-op unless LOOP_DOCS_CAPTURE is set, so @docs scenarios
// that accidentally run in a normal suite never write assets. The destination
// defaults to the docs static images tree (relative to the test package dir)
// and is overridable via LOOP_DOCS_OUT. name may contain "/" to nest assets.
func (tc *TestContext) captureDocScreenshot(name string) error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	// Hide the fake cursor (if injected) so it never appears in still PNGs.
	hideCursor := `(function(){var c=document.getElementById('loop-docs-cursor');if(c)c.style.display='none';return 'ok';})()`
	showCursor := `(function(){var c=document.getElementById('loop-docs-cursor');if(c)c.style.display='';return 'ok';})()`
	var res string
	_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(hideCursor, &res))
	var buf []byte
	err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.CaptureScreenshot(&buf),
	)
	_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(showCursor, &res))
	if err != nil {
		return err
	}
	outDir := os.Getenv("LOOP_DOCS_OUT")
	if outDir == "" {
		outDir = filepath.Join("..", "..", "docs", "static", "images", "features")
	}
	// Strip any leading slash and ".." segments so name can't escape outDir.
	safe := strings.TrimPrefix(filepath.Clean("/"+name), "/")
	path := filepath.Join(outDir, safe+".png")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buf, 0o644)
}

// showCaption injects a full-screen title-card overlay so the recorded video has
// an on-screen explanation between panels. No-op outside LOOP_DOCS_CAPTURE.
// Captions must be hidden before a screenshot so they don't obscure the panel.
func (tc *TestContext) showCaption(text string) error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	js := fmt.Sprintf(`(function(){
		var id='loop-docs-caption';
		var el=document.getElementById(id);
		if(!el){el=document.createElement('div');el.id=id;document.body.appendChild(el);}
		el.style.cssText='position:fixed;inset:0;z-index:2147483647;display:flex;'+
			'align-items:center;justify-content:center;text-align:center;padding:0 10%%;'+
			'background:rgba(8,10,14,0.92);color:#e8eaed;'+
			'font:600 44px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;'+
			'-webkit-font-smoothing:antialiased';
		el.textContent=%q;
		return 'ok';
	})()`, text)
	var res string
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res))
}

// showLoopTitleCard shows a branded "∞ Loop" intro/outro card that fades in,
// holds, and fades out (the journey waits ~3.4s for the animation to be
// recorded, then hides it). No-op outside LOOP_DOCS_CAPTURE.
// injectMouseCursor adds a fake pointer that follows mouse events, so the
// screencast can "show the mouse." CDP's screencast records the page, not the OS
// cursor, so we render our own: a window-level (capture-phase) mousemove listener
// glides the pointer (CSS transition) and mousedown draws a click ripple. Real
// CDP clicks (chromedp.Click) emit native mouse events the listener catches;
// clickInRegion's JS-dispatched clicks carry clientX/clientY for the same reason.
func (tc *TestContext) injectMouseCursor() error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	js := `(function(){
		if (document.getElementById('loop-docs-cursor')) return 'exists';
		var c = document.createElement('div');
		c.id = 'loop-docs-cursor';
		c.style.cssText = 'position:fixed;left:0;top:0;z-index:2147483646;pointer-events:none;'+
			'transition:transform 0.45s cubic-bezier(.22,.61,.36,1);will-change:transform;'+
			'filter:drop-shadow(0 1px 2px rgba(0,0,0,.55));';
		c.innerHTML = '<svg width="22" height="22" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg">'+
			'<path d="M5 2.5 L5 19 L9.2 14.8 L12 21 L14.4 20 L11.6 13.8 L17.5 13.8 Z" '+
			'fill="#ffffff" stroke="#111111" stroke-width="1.2" stroke-linejoin="round"/></svg>';
		document.body.appendChild(c);
		var x = window.innerWidth/2, y = window.innerHeight*0.6;
		function move(nx, ny){ x=nx; y=ny; c.style.transform='translate('+nx+'px,'+ny+'px)'; }
		move(x, y);
		function pulse(px, py){
			var r = document.createElement('div');
			r.style.cssText='position:fixed;left:'+px+'px;top:'+py+'px;width:10px;height:10px;'+
				'margin:-5px 0 0 -5px;border-radius:50%;border:2px solid rgba(90,170,255,.9);'+
				'background:rgba(90,170,255,.22);z-index:2147483645;pointer-events:none;'+
				'transition:width .45s ease-out,height .45s ease-out,margin .45s ease-out,opacity .45s ease-out;';
			document.body.appendChild(r);
			requestAnimationFrame(function(){
				r.style.width='44px'; r.style.height='44px'; r.style.margin='-22px 0 0 -22px'; r.style.opacity='0';
			});
			setTimeout(function(){ r.remove(); }, 480);
		}
		window.addEventListener('mousemove', function(e){ move(e.clientX, e.clientY); }, true);
		window.addEventListener('mousedown', function(e){ move(e.clientX, e.clientY); pulse(e.clientX, e.clientY); }, true);
		window.__loopCursor = { move: move, pulse: pulse };
		return 'ok';
	})()`
	var res string
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res))
}

func (tc *TestContext) showLoopTitleCard() error     { return tc.loopTitleCard(false) }
func (tc *TestContext) showLoopTitleCardHold() error { return tc.loopTitleCard(true) }

// loopCardInjectJS builds the JS that injects (or updates) the full-screen
// branded "∞ Loop" card at the given opacity. The logo is the inlined codebase
// logo (app/src/assets/logo-horizontal.svg): the infinity mark next to the
// "Loop" wordmark, recoloured light for the dark card. The SVG has no '%' so the
// single %s opacity placeholder is safe.
func loopCardInjectJS(opacity string) string {
	return fmt.Sprintf(`(function(){
		var id='loop-docs-caption';
		var el=document.getElementById(id);
		if(!el){el=document.createElement('div');el.id=id;document.body.appendChild(el);}
		el.style.cssText='position:fixed;inset:0;z-index:2147483647;display:flex;'+
			'align-items:center;justify-content:center;background:#06080c;opacity:%s';
		el.innerHTML='<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 567 148" width="500">'+
			'<g transform="translate(94.9, 74.0) scale(0.4154)"><path d="M0 0c-43-57.3-86-86-128.7-86a86 86 0 1 0 0 172c42.7 0 85.7-28.7 128.7-86Zm0 0c43 57.3 86 86 128.7 86a86 86 0 0 0 0-172c-42.7 0-85.7 28.7-128.7 86Z" fill="none" stroke="#e8eaed" stroke-width="18" stroke-linecap="round" stroke-linejoin="round"/></g>'+
			'<g transform="translate(213.8, 116.3)"><path d="M20.00 0.00Q15.31 0.00 12.62 -2.77Q9.92 -5.55 9.92 -10.47L9.92 -103.59Q9.92 -108.59 12.62 -111.33Q15.31 -114.06 20.00 -114.06Q24.69 -114.06 27.38 -111.33Q30.08 -108.59 30.08 -103.59L30.08 -17.03L73.28 -17.03Q77.42 -17.03 79.96 -14.73Q82.50 -12.42 82.50 -8.52Q82.50 -4.61 79.96 -2.30Q77.42 0.00 73.28 0.00ZM128.81 1.64Q116.70 1.64 107.67 -3.52Q98.65 -8.67 93.69 -18.36Q88.73 -28.05 88.73 -41.41Q88.73 -54.84 93.73 -64.45Q98.73 -74.06 107.75 -79.30Q116.77 -84.53 128.81 -84.53Q140.91 -84.53 149.90 -79.34Q158.88 -74.14 163.88 -64.49Q168.88 -54.84 168.88 -41.41Q168.88 -27.97 163.92 -18.32Q158.96 -8.67 149.98 -3.52Q140.99 1.64 128.81 1.64ZM128.81 -13.75Q134.98 -13.75 139.55 -16.99Q144.12 -20.23 146.62 -26.45Q149.12 -32.66 149.12 -41.41Q149.12 -50.23 146.62 -56.41Q144.12 -62.58 139.55 -65.82Q134.98 -69.06 128.81 -69.06Q122.63 -69.06 118.06 -65.82Q113.49 -62.58 110.99 -56.41Q108.49 -50.23 108.49 -41.41Q108.49 -32.66 110.99 -26.45Q113.49 -20.23 118.06 -16.99Q122.63 -13.75 128.81 -13.75ZM218.00 1.64Q205.89 1.64 196.87 -3.52Q187.84 -8.67 182.88 -18.36Q177.92 -28.05 177.92 -41.41Q177.92 -54.84 182.92 -64.45Q187.92 -74.06 196.95 -79.30Q205.97 -84.53 218.00 -84.53Q230.11 -84.53 239.09 -79.34Q248.08 -74.14 253.08 -64.49Q258.08 -54.84 258.08 -41.41Q258.08 -27.97 253.12 -18.32Q248.16 -8.67 239.17 -3.52Q230.19 1.64 218.00 1.64ZM218.00 -13.75Q224.17 -13.75 228.74 -16.99Q233.31 -20.23 235.81 -26.45Q238.31 -32.66 238.31 -41.41Q238.31 -50.23 235.81 -56.41Q233.31 -62.58 228.74 -65.82Q224.17 -69.06 218.00 -69.06Q211.83 -69.06 207.26 -65.82Q202.69 -62.58 200.19 -56.41Q197.69 -50.23 197.69 -41.41Q197.69 -32.66 200.19 -26.45Q202.69 -20.23 207.26 -16.99Q211.83 -13.75 218.00 -13.75ZM280.24 29.45Q276.02 29.45 273.29 26.80Q270.55 24.14 270.55 19.22L270.55 -74.45Q270.55 -79.22 273.17 -81.84Q275.79 -84.45 280.01 -84.45Q284.23 -84.45 286.88 -81.84Q289.54 -79.22 289.54 -74.45L289.54 -68.52L289.93 -68.52Q292.27 -73.36 296.10 -76.88Q299.93 -80.39 304.97 -82.30Q310.01 -84.22 316.02 -84.22Q326.49 -84.22 334.23 -79.02Q341.96 -73.83 346.18 -64.26Q350.40 -54.69 350.40 -41.41Q350.40 -28.20 346.22 -18.59Q342.04 -8.98 334.38 -3.83Q326.73 1.33 316.34 1.33Q310.40 1.33 305.32 -0.51Q300.24 -2.34 296.45 -5.74Q292.66 -9.14 290.40 -13.75L290.01 -13.75L290.01 19.22Q290.01 24.14 287.27 26.80Q284.54 29.45 280.24 29.45ZM310.09 -14.61Q316.41 -14.61 320.98 -17.89Q325.55 -21.17 328.02 -27.19Q330.48 -33.20 330.48 -41.41Q330.48 -49.61 328.02 -55.59Q325.55 -61.56 320.98 -64.88Q316.41 -68.20 310.09 -68.20Q304.07 -68.20 299.50 -64.88Q294.93 -61.56 292.43 -55.51Q289.93 -49.45 289.85 -41.41Q289.93 -33.28 292.43 -27.27Q294.93 -21.25 299.50 -17.93Q304.07 -14.61 310.09 -14.61Z" fill="#e8eaed"/></g></svg>';
		return 'ok';
	})()`, opacity)
}

// showLoopIntroCard injects the branded card at full opacity. Called BEFORE the
// recording starts so the screencast's very first frame is the "∞ Loop" card
// (otherwise the app UI shows until the card fades in).
func (tc *TestContext) showLoopIntroCard() error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	var res string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(loopCardInjectJS("1"), &res)); err != nil {
		return err
	}
	// Let the card actually composite before the caller starts the screencast,
	// otherwise the recorder's first frame catches the app underneath.
	time.Sleep(600 * time.Millisecond)
	return nil
}

// fadeOutLoopTitleCard fades the already-shown card from full to transparent
// (JS-stepped so headless Chrome actually repaints/records it). The caller then
// removes it with `I hide caption`.
func (tc *TestContext) fadeOutLoopTitleCard() error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	ctx := tc.chromeTab.ctx
	var res string
	const total = 0.8
	start := time.Now()
	for {
		elapsed := time.Since(start).Seconds()
		if elapsed >= total {
			break
		}
		op := (total - elapsed) / total
		step := fmt.Sprintf(`(function(){var e=document.getElementById('loop-docs-caption');if(e)e.style.opacity=%q;return 'ok';})()`, fmt.Sprintf("%.3f", op))
		_ = chromedp.Run(ctx, chromedp.Evaluate(step, &res))
		time.Sleep(33 * time.Millisecond) // ~30fps opacity steps for a smooth, well-recorded fade
	}
	return nil
}

// loopTitleCard injects the branded "∞ Loop" card and drives its opacity from
// JS (headless Chrome throttles CSS animations on a static page). holdAtEnd=false
// fades in, holds, then fades out (intro); holdAtEnd=true fades in and stays at
// full opacity so the recording can end on the card (outro). A tiny opacity
// jitter during the hold forces the repaints the screencast records.
func (tc *TestContext) loopTitleCard(holdAtEnd bool) error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	ctx := tc.chromeTab.ctx
	var res string
	if err := chromedp.Run(ctx, chromedp.Evaluate(loopCardInjectJS("0"), &res)); err != nil {
		return err
	}
	// Drive the fade in/hold/out from JS rather than a CSS animation: headless
	// Chrome throttles CSS animations on otherwise-static pages, leaving the card
	// stuck invisible. Stepping opacity from JS both animates it and forces the
	// repaints the screencast records.
	const total = 4.5
	start := time.Now()
	for i := 0; ; i++ {
		elapsed := time.Since(start).Seconds()
		if elapsed >= total {
			break
		}
		op := 1.0
		switch {
		case elapsed < 0.6:
			op = elapsed / 0.6 // fade in
		case !holdAtEnd && elapsed > total-0.8:
			op = (total - elapsed) / 0.8 // fade out (intro)
		case holdAtEnd:
			op = 1.0 - 0.004*float64(i%2) // hold at full opacity, jitter to keep recording
		}
		step := fmt.Sprintf(`(function(){var e=document.getElementById('loop-docs-caption');if(e)e.style.opacity=%q;return 'ok';})()`, fmt.Sprintf("%.3f", op))
		_ = chromedp.Run(ctx, chromedp.Evaluate(step, &res))
		time.Sleep(33 * time.Millisecond) // ~30fps opacity steps for a smooth, well-recorded fade
	}
	return nil
}

// hideCaption removes the title-card overlay injected by showCaption.
func (tc *TestContext) hideCaption() error {
	if os.Getenv("LOOP_DOCS_CAPTURE") == "" {
		return nil
	}
	js := `(function(){var el=document.getElementById('loop-docs-caption');if(el)el.remove();return 'ok';})()`
	var res string
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res))
}

// dumpPaneLeaves prints the pane-header-slot element ids that are currently
// mounted, plus any element whose data-testid contains "approval-card". Used
// to debug "the Docker Agent pane didn't mount" vs "the gate event went to
// the wrong source key" failures.
func (tc *TestContext) dumpPaneLeaves() error {
	js := `(() => {
		const slots = Array.from(document.querySelectorAll('[id^="pane-header-slot-"]')).map(el => el.id);
		const cards = Array.from(document.querySelectorAll('[data-testid^="approval-card"]')).map(el => el.getAttribute('data-testid'));
		return 'slots=' + JSON.stringify(slots) + ' cards=' + JSON.stringify(cards);
	})()`
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	fmt.Printf("[DUMP PANE LEAVES] %s\n", result)
	return nil
}

func (tc *TestContext) dumpVisibleRefs() error {
	js := `(() => {
		const els = document.querySelectorAll('button, a[href], input, select, textarea, [role="button"], [role="link"], [role="tab"]');
		const results = [];
		for (let i = 0; i < els.length; i++) {
			const el = els[i];
			const rect = el.getBoundingClientRect();
			if (rect.width <= 0 || rect.height <= 0) continue;
			const tag = el.tagName.toLowerCase();
			const text = (el.innerText || '').trim().substring(0, 60);
			const testid = el.dataset?.testid || '';
			const parentTestid = el.closest('[data-testid]')?.dataset?.testid || '';
			results.push(tag + ' | text=' + JSON.stringify(text) + ' | disabled=' + el.disabled + ' | testid=' + testid + ' | parent=' + parentTestid);
		}
		return results.join('\n');
	})()`
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	fmt.Printf("[DUMP VISIBLE REFS]\n%s\n", result)
	return nil
}

func (tc *TestContext) dumpPageText() error {
	var body string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Text("body", &body, chromedp.ByQuery),
	); err != nil {
		return err
	}
	fmt.Printf("[DUMP PAGE TEXT] %.2000s\n", body)
	return nil
}

// dragLayoutTab synthesizes an HTML5 drag+drop between two layout tabs.
// Real chromedp mouse events can't carry a DataTransfer payload, and React's
// drop handler reads dataTransfer.getData(TAB_DRAG_MIME) to decide what to
// reorder. We bypass that by dispatching a synthetic drop event whose
// dataTransfer is a plain object exposing the same shape (getData / types).
func (tc *TestContext) dragLayoutTab(fromName, toName string) error {
	js := fmt.Sprintf(`
		(function() {
			const MIME = 'application/x-loop-layout-tab';
			const src = document.querySelector('[data-testid="layout-tab-%s"]');
			const dst = document.querySelector('[data-testid="layout-tab-%s"]');
			if (!src || !dst) return 'tab not found';
			const dt = {
				_data: {[MIME]: %q},
				types: [MIME],
				effectAllowed: 'move',
				dropEffect: 'move',
				getData(m) { return this._data[m] || ''; },
				setData(m, v) { this._data[m] = v; },
			};
			function fire(target, type) {
				const e = new Event(type, {bubbles: true, cancelable: true});
				Object.defineProperty(e, 'dataTransfer', {value: dt});
				target.dispatchEvent(e);
			}
			fire(src, 'dragstart');
			fire(dst, 'dragenter');
			fire(dst, 'dragover');
			fire(dst, 'drop');
			fire(src, 'dragend');
			return 'ok';
		})()
	`, fromName, toName, fromName)
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return fmt.Errorf("dragLayoutTab %q→%q: %w", fromName, toName, err)
	}
	if result != "ok" {
		return fmt.Errorf("dragLayoutTab %q→%q: %s", fromName, toName, result)
	}
	return nil
}

// dragEditorTab drags the editor tab for one file onto a side of another's,
// with the pointer over that half of the target so the drop lands there.
func (tc *TestContext) dragEditorTab(from, side, to string) error {
	return tc.fireEditorTabDrag(from, fmt.Sprintf(`document.querySelector('[data-testid="editor-tab"][data-path=%q]')`, to), side == "right")
}

// dragEditorTabToEnd drops an editor tab on the strip past its last tab.
func (tc *TestContext) dragEditorTabToEnd(from string) error {
	return tc.fireEditorTabDrag(from, `document.querySelector('[data-testid="editor-tabs"]')`, true)
}

// fireEditorTabDrag dispatches the HTML5 drag events for moving the editor
// tab at from onto dstJS, at the horizontal position a quarter of the way in
// from dst's left edge, or from its right edge when right is set.
func (tc *TestContext) fireEditorTabDrag(from, dstJS string, right bool) error {
	js := fmt.Sprintf(`
		(function() {
			const MIME = 'application/x-loop-editor-tab';
			const src = document.querySelector('[data-testid="editor-tab"][data-path=%q]');
			const dst = %s;
			if (!src || !dst) return 'tab not found';
			const r = dst.getBoundingClientRect();
			const x = %t ? r.right - r.width / 4 : r.left + r.width / 4;
			const y = r.top + r.height / 2;
			const dt = {
				_data: {},
				get types() { return Object.keys(this._data); },
				effectAllowed: 'move',
				dropEffect: 'move',
				getData(m) { return this._data[m] || ''; },
				setData(m, v) { this._data[m] = v; },
			};
			function fire(target, type) {
				const e = new MouseEvent(type, {bubbles: true, cancelable: true, clientX: x, clientY: y});
				Object.defineProperty(e, 'dataTransfer', {value: dt});
				target.dispatchEvent(e);
			}
			fire(src, 'dragstart');
			fire(dst, 'dragenter');
			fire(dst, 'dragover');
			fire(dst, 'drop');
			fire(src, 'dragend');
			return 'ok';
		})()
	`, from, dstJS, right)
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return fmt.Errorf("drag editor tab %q: %w", from, err)
	}
	if result != "ok" {
		return fmt.Errorf("drag editor tab %q: %s", from, result)
	}
	return nil
}

// assertEditorTabOrder waits for the editor tab strip's left-to-right order
// to match the comma-separated list of file paths.
func (tc *TestContext) assertEditorTabOrder(expected string) error {
	want := strings.Join(strings.Split(strings.ReplaceAll(expected, " ", ""), ","), ",")
	js := fmt.Sprintf(`[...document.querySelectorAll('[data-testid="editor-tab"]')].map((t) => t.dataset.path).join(',') === %q`, want)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, nil, chromedp.WithPollingTimeout(5*time.Second), chromedp.WithPollingInterval(100*time.Millisecond))); err != nil {
		var got string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`[...document.querySelectorAll('[data-testid="editor-tab"]')].map((t) => t.dataset.path).join(',')`, &got))
		return fmt.Errorf("editor tab order: want %q, got %q: %w", want, got, err)
	}
	return nil
}

// assertLayoutTabOrder verifies the layout tab strip's left-to-right order
// matches the comma-separated list of tab names.
func (tc *TestContext) assertLayoutTabOrder(expected string) error {
	js := `(() => Array.from(document.querySelectorAll('[data-testid^="layout-tab-"]'))
		.map(el => el.getAttribute('data-testid').replace('layout-tab-', ''))
		.join(','))()`
	var actual string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &actual)); err != nil {
		return err
	}
	want := strings.Join(strings.Split(strings.ReplaceAll(expected, " ", ""), ","), ",")
	got := strings.ReplaceAll(actual, " ", "")
	if got != want {
		return fmt.Errorf("layout tab order: want %q, got %q", want, got)
	}
	return nil
}

// scrollChatMessagesToBottom finds the chat messages scroll container and
// snaps it to the bottom synchronously. Used to drive the trigger-quote
// banner: the banner appears when no user message bubble is visible in the
// container and at least one is above it.
func (tc *TestContext) scrollChatMessagesToBottom() error {
	js := `(() => {
		// The messages container is the only element with overflowY:auto
		// inside the chat view. Its first child is the sticky banner slot;
		// next is the messageColumn carrying [data-msg-uuid] bubbles.
		const bubble = document.querySelector('[data-msg-uuid]');
		if (!bubble) return 'no message bubble';
		let el = bubble.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		if (!el) return 'no scroll container';
		el.scrollTop = el.scrollHeight;
		el.dispatchEvent(new Event('scroll'));
		return 'ok';
	})()`
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("scrollChatMessagesToBottom: %s", result)
	}
	return nil
}

// dragChatPaneDivider drags the split divider on the chat pane's right by
// dx pixels, resizing the chat pane.
func (tc *TestContext) dragChatPaneDivider(dx int) error {
	var at []float64
	js := `(() => {
		const slot = document.querySelector("[data-learn-chat-leaf]");
		if (!slot) return [];
		let box = slot;
		while (box && !(box.nextElementSibling && getComputedStyle(box.nextElementSibling).cursor === 'col-resize')) box = box.parentElement;
		if (!box) return [];
		const r = box.nextElementSibling.getBoundingClientRect();
		return [r.left + r.width / 2, r.top + r.height / 2];
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &at)); err != nil {
		return err
	}
	if len(at) != 2 {
		return fmt.Errorf("no divider on the chat pane's right")
	}
	x, y := at[0], at[1]
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.MouseEvent(input.MouseMoved, x, y),
		chromedp.MouseEvent(input.MousePressed, x, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, x+float64(dx)/2, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, x+float64(dx), y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseReleased, x+float64(dx), y, chromedp.ButtonLeft),
	)
}

// scrollChatAndNote scrolls the chat's messages halfway (away from both
// ends: the chat pins itself to the bottom, and pages in more at the top) or
// to the bottom, and notes the scroller and the message at its top for
// assertChatScrollKept.
func (tc *TestContext) scrollChatAndNote(where string) error {
	js := fmt.Sprintf(`(() => {
		const t = document.querySelector("[data-learn-chat-leaf] textarea");
		if (!t) return 'no chat composer';
		const bubble = t.closest("[data-learn-chat-leaf]").querySelector('[data-msg-uuid]');
		if (!bubble) return 'no message bubble';
		let el = bubble.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		if (!el) return 'no scroll container';
		if (el.scrollHeight - el.clientHeight < 3 * el.clientHeight) return 'too few messages to scroll';
		const max = el.scrollHeight - el.clientHeight;
		el.scrollTop = %q === 'halfway' ? Math.round(max / 2) : max;
		el.dispatchEvent(new Event('scroll'));
		// The message across the view's top edge: away from the bottom, the
		// same one should be there however the messages wrap.
		const edge = el.getBoundingClientRect().top;
		const msg = Array.from(el.querySelectorAll('[data-msg-uuid]')).find((m) => m.getBoundingClientRect().bottom > edge);
		window.__chatScroll = { el, msg, bottom: %q !== 'halfway' };
		return 'ok';
	})()`, where, where)
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("scrollChatAndNote: %s", result)
	}
	return nil
}

// clickWatchingChatScroll clicks selector and, for every frame until the
// click's effects (and any animation) are over, checks the scroller
// scrollChatAndNote noted is where it was: a frame showing it elsewhere is a
// visible jump, even if something scrolls it back after.
func (tc *TestContext) clickWatchingChatScroll(selector string) error {
	arm := `(() => {
		const s = window.__chatScroll;
		if (!s) return 'nothing noted';
		s.jumps = [];
		// At the bottom it stays at the bottom, however the messages wrap;
		// elsewhere, the same message stays across the view's top edge.
		s.kept = () => {
			if (s.bottom) return s.el.scrollHeight - s.el.scrollTop - s.el.clientHeight <= 1;
			const edge = s.el.getBoundingClientRect().top, r = s.msg.getBoundingClientRect();
			return r.top <= edge + 1 && r.bottom > edge;
		};
		const t0 = performance.now();
		const tick = () => {
			if (!s.kept()) s.jumps.push(Math.round(performance.now() - t0) + 'ms: ' + s.el.scrollTop + ' of ' + (s.el.scrollHeight - s.el.clientHeight));
			if (performance.now() - t0 < 800) requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
		return 'ok';
	})()`
	var armed string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(arm, &armed)); err != nil {
		return err
	}
	if armed != "ok" {
		return fmt.Errorf("clickWatchingChatScroll: %s", armed)
	}
	if err := tc.clickOn(selector); err != nil {
		return err
	}
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Sleep(900*time.Millisecond))
}

// assertChatScrollKept checks the scroller scrollChatAndNote noted is still
// in the page, scrolled where it was, and that clickWatchingChatScroll saw
// no frame with it anywhere else.
func (tc *TestContext) assertChatScrollKept() error {
	var result string
	js := `(() => {
		const s = window.__chatScroll;
		if (!s) return 'nothing noted';
		if (!s.el.isConnected) return 'the scroller left the page';
		if (s.jumps && s.jumps.length) return 'frames showed it scrolled elsewhere: ' + s.jumps.slice(0, 5).join(', ');
		return s.kept() ? 'ok' : 'scrolled to ' + s.el.scrollTop + ' of ' + (s.el.scrollHeight - s.el.clientHeight) + (s.bottom ? ', not the bottom' : ', away from the message noted at the top');
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("the chat didn't keep its scroll: %s", result)
	}
	return nil
}

// chatTileJS finds the box of the canvas tile holding the chat, as a JS
// expression: the first child of its [data-canvas-tile] wrapper, which has
// no size of its own.
const chatTileJS = `document.querySelector("[data-learn-chat-leaf]")?.closest("[data-canvas-tile]")?.firstElementChild`

// waitLearnDockBesideChat waits until the Learn dock on a canvas sits just
// right of the chat's tile, top-aligned and the same size, with the logo on
// the seam between them.
func (tc *TestContext) waitLearnDockBesideChat() error {
	js := `(() => {
		const tile = ` + chatTileJS + `;
		const dock = document.querySelector("[data-testid='canvas-learn-dock']");
		const logo = document.querySelector("[data-testid='canvas-learn-dock-logo']");
		if (!tile || !dock || !logo) return 'missing: ' + [!tile && 'chat tile', !dock && 'dock', !logo && 'logo'].filter(Boolean).join(', ');
		if (getComputedStyle(dock).opacity !== '1') return 'still fading in';
		const t = tile.getBoundingClientRect(), d = dock.getBoundingClientRect(), l = logo.getBoundingClientRect();
		const near = (a, b) => Math.abs(a - b) <= 1;
		const gap = d.left - t.right;
		if (!(gap > 0 && gap < 40)) return 'gap between tile and dock is ' + gap;
		if (!near(d.top, t.top) || !near(d.width, t.width) || !near(d.height, t.height)) return 'tile ' + JSON.stringify(t) + ' vs dock ' + JSON.stringify(d);
		const lx = l.left + l.width / 2, ly = l.top + l.height / 2;
		if (!near(lx, (t.right + d.left) / 2) || !near(ly, t.top + t.height / 2)) return 'logo off the seam at ' + lx + ',' + ly;
		return 'ok';
	})()`
	var result string
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
			return err
		}
		if result == "ok" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Learn dock isn't beside the chat's tile: %s", result)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// noteChatTile notes where the chat's tile is on screen, for
// assertChatTileMoved.
func (tc *TestContext) noteChatTile() error {
	var ok bool
	js := `(() => { const t = ` + chatTileJS + `; if (!t) return false; const r = t.getBoundingClientRect(); window.__chatTileAt = [r.left, r.top]; return true; })()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no chat tile on the canvas")
	}
	return nil
}

// assertTabBarCoversTreeLine scrolls the sidebar until a thread row's tree
// connector passes under the sticky Recent/Tree bar, then checks the bar is
// what's on top at a point on the connector's vertical line. The sidebar
// gets bottom padding first so a short tree still scrolls.
func (tc *TestContext) assertTabBarCoversTreeLine() error {
	var got string
	js := `(() => {
		const tabs = document.querySelector("[data-testid='sidebar-tabs']");
		const row = document.querySelector("[data-testid='sidebar-thread-row']");
		if (!tabs || !row) return "no tabs or thread row";
		let bar = tabs;
		while (bar && getComputedStyle(bar).position !== "sticky") bar = bar.parentElement;
		const line = row.parentElement.querySelector("svg");
		if (!bar || !line) return "no sticky bar or tree line";
		let scroller = bar.parentElement;
		while (scroller && getComputedStyle(scroller).overflowY !== "auto") scroller = scroller.parentElement;
		if (!scroller) return "no scroller";
		scroller.style.paddingBottom = "2000px";
		const b = bar.getBoundingClientRect();
		const mid = b.top + b.height / 2;
		// Put the connector's top just above the bar's middle, so the point
		// checked is on the vertical line every thread row draws.
		scroller.scrollTop += line.getBoundingClientRect().top - (mid - 2);
		const l = line.getBoundingClientRect();
		if (l.top > mid || l.bottom < mid) return "tree line didn't scroll under the bar";
		const el = document.elementFromPoint(l.left + 1, mid);
		if (!el) return "nothing at the point";
		return bar.contains(el) ? "" : "on top: " + (el.tagName + " " + (el.getAttribute("data-testid") || "")).trim();
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
		return err
	}
	if got != "" {
		return fmt.Errorf("the tab bar doesn't cover the tree line: %s", got)
	}
	return nil
}

// assertElementCovers checks that top is drawn over the middle of below: the
// element hit there is top or inside it.
func (tc *TestContext) assertElementCovers(top, below string) error {
	var got string
	js := fmt.Sprintf(`(() => {
		const top = document.querySelector(%q);
		const below = document.querySelector(%q);
		if (!top || !below) return "missing: " + (top ? %q : %q);
		const r = below.getBoundingClientRect();
		const el = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
		if (!el) return "nothing at the point";
		return top.contains(el) ? "" : "on top: " + (el.tagName + " " + (el.getAttribute("data-testid") || "")).trim();
	})()`, top, below, below, top)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
		return err
	}
	if got != "" {
		return fmt.Errorf("%s doesn't cover %s: %s", top, below, got)
	}
	return nil
}

// dragLearnDockHeader drags the Learn dock by its header, from a point on
// the header clear of its buttons, by dx, dy screen pixels.
func (tc *TestContext) dragLearnDockHeader(dx, dy int) error {
	var at []float64
	js := `(() => {
		const h = document.querySelector("[data-testid='canvas-learn-dock'] [data-learn-pane-header]");
		if (!h) return [];
		const r = h.getBoundingClientRect();
		const y = r.top + r.height / 2;
		for (let x = r.left + 4; x < r.right; x += 4) {
			const el = document.elementFromPoint(x, y);
			if (el && h.contains(el) && !el.closest('button')) return [x, y];
		}
		return [];
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &at)); err != nil {
		return err
	}
	if len(at) != 2 {
		return fmt.Errorf("no spot on the Learn dock's header to drag")
	}
	x, y := at[0], at[1]
	fx, fy := float64(dx), float64(dy)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.MouseEvent(input.MouseMoved, x, y),
		chromedp.MouseEvent(input.MousePressed, x, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, x+fx/2, y+fy/2, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseMoved, x+fx, y+fy, chromedp.ButtonLeft),
		chromedp.MouseEvent(input.MouseReleased, x+fx, y+fy, chromedp.ButtonLeft),
	)
}

// assertChatTileMoved checks the chat's tile moved by dx, dy screen pixels
// from where noteChatTile noted it. It waits for the move: the drag's
// listeners are DOM ones, so React renders each move in a later task, and a
// read right after the mouse is released can come before the last of them.
func (tc *TestContext) assertChatTileMoved(dx, dy int) error {
	var result string
	js := fmt.Sprintf(`(() => {
		const t = `+chatTileJS+`, at = window.__chatTileAt;
		if (!t || !at) return 'nothing noted';
		const r = t.getBoundingClientRect(), mx = r.left - at[0], my = r.top - at[1];
		return Math.abs(mx - %d) <= 1 && Math.abs(my - %d) <= 1 ? 'ok' : 'moved by ' + mx + ', ' + my;
	})()`, dx, dy)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
			return err
		}
		if result == "ok" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the chat's tile didn't move by %d, %d: %s", dx, dy, result)
		}
	}
}

// tagChatComposer marks the chat's composer element, so a later step can
// tell it's still the same element (the chat wasn't mounted again).
func (tc *TestContext) tagChatComposer() error {
	var ok bool
	js := `(() => { const t = document.querySelector("[data-learn-chat-leaf] textarea"); if (!t) return false; t.__learnTag = true; return true; })()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no chat composer to tag")
	}
	return nil
}

// assertTaggedComposer checks the composer inside selector is the element
// tagChatComposer marked.
func (tc *TestContext) assertTaggedComposer(selector string) error {
	var state string
	js := fmt.Sprintf(`(() => { const t = document.querySelector(%q + " textarea"); return !t ? "missing" : t.__learnTag ? "tagged" : "new"; })()`, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &state)); err != nil {
		return err
	}
	if state != "tagged" {
		return fmt.Errorf("composer in %s is %s, not the tagged one (the chat was mounted again)", selector, state)
	}
	return nil
}

// waitLearnViewSettled waits until the Learn view is laid out: the chat
// fills its left half and the Learn pane its right half, each full height,
// with nothing covering them.
func (tc *TestContext) waitLearnViewSettled() error {
	js := `(() => {
		const view = document.querySelector("[data-testid='learn-split']");
		const chat = document.querySelector("[data-testid='learn-split-chat']");
		const learn = document.querySelector("[data-testid='learn-pane']");
		if (!view || !chat || !learn) return false;
		const v = view.getBoundingClientRect(), c = chat.getBoundingClientRect(), l = learn.parentElement.getBoundingClientRect();
		const near = (a, b) => Math.abs(a - b) <= 1;
		if (!near(c.left, v.left) || !near(l.right, v.right) || !near(c.top, v.top) || !near(l.top, v.top)) return false;
		if (!near(c.bottom, v.bottom) || !near(l.bottom, v.bottom) || !near(c.width, l.width) || c.right > l.left) return false;
		const inside = (el, r) => el.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2));
		return inside(chat, c) && inside(learn.parentElement, l);
	})()`
	ctx, cancel := context.WithTimeout(tc.chromeTab.ctx, 5*time.Second)
	defer cancel()
	return chromedp.Run(ctx, chromedp.Poll(js, nil, chromedp.WithPollingInterval(50*time.Millisecond)))
}

// openLearnViewSteady clicks the Learn badge and watches the layout while the
// Learn view opens: nothing holding its panes (the document, the layout) may
// scroll as their composers mount and focus, or the whole layout jumps.
func (tc *TestContext) openLearnViewSteady() error {
	arm := `(() => {
		const log = [];
		window.__learnShift = log;
		const onScroll = (e) => {
			const t = e.target === document ? document.scrollingElement : e.target;
			const view = document.querySelector("[data-testid='learn-split']");
			if (e.target !== document && !(view && t.contains(view))) return;
			if (t.scrollLeft || t.scrollTop) log.push('scrolled by ' + t.scrollLeft + ',' + t.scrollTop + 'px: ' + (e.target === document ? 'document' : t.outerHTML.slice(0, 120)));
		};
		document.addEventListener('scroll', onScroll, true);
		setTimeout(() => document.removeEventListener('scroll', onScroll, true), 800);
		return 'ok';
	})()`
	var armed string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(arm, &armed)); err != nil {
		return err
	}
	if armed != "ok" {
		return fmt.Errorf("openLearnViewSteady: %s", armed)
	}
	if err := tc.clickOn("[data-testid='learn-badge']"); err != nil {
		return err
	}
	var shifts []string
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Sleep(900*time.Millisecond),
		chromedp.Evaluate(`window.__learnShift`, &shifts),
	); err != nil {
		return err
	}
	if len(shifts) > 0 {
		return fmt.Errorf("the layout scrolled while the Learn view opened: %s", strings.Join(shifts, "; "))
	}
	return nil
}

func (tc *TestContext) scrollChatMessagesToTop() error {
	js := `(() => {
		const bubble = document.querySelector('[data-msg-uuid]');
		if (!bubble) return 'no message bubble';
		let el = bubble.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		if (!el) return 'no scroll container';
		el.scrollTop = 0;
		el.dispatchEvent(new Event('scroll'));
		return 'ok';
	})()`
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("scrollChatMessagesToTop: %s", result)
	}
	return nil
}

// injectUserMessage seeds a single user message.created event into the chat
// store with a stable msg_id so subsequent bot messages stack after it.
func (tc *TestContext) injectUserMessage(content string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "message.created",
		"channel_id": tc.ChannelID,
		"timestamp":  1,
		"data": map[string]any{
			"msg_id":       "bdd-user-1",
			"author_id":    "user",
			"author_name":  "tester",
			"content":      content,
			"is_bot":       false,
			"is_processed": true,
			"priority":     0,
		},
	})
	if err != nil {
		return err
	}
	return tc.dispatchTestEvents(payload)
}

// injectBotMessages dispatches N synthetic bot message.created events so the
// chat container grows tall enough to push the prior user message above the
// viewport when scrolled to bottom.
func (tc *TestContext) injectBotMessages(countStr, content string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	n, err := strconv.Atoi(countStr)
	if err != nil {
		return fmt.Errorf("invalid count %q: %w", countStr, err)
	}
	payloads := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		p, err := json.Marshal(map[string]any{
			"type":       "message.created",
			"channel_id": tc.ChannelID,
			"timestamp":  2 + i,
			"data": map[string]any{
				"msg_id":       fmt.Sprintf("bdd-bot-%d", i),
				"author_id":    "bot",
				"author_name":  "bot",
				"content":      content,
				"is_bot":       true,
				"is_processed": true,
				"priority":     0,
			},
		})
		if err != nil {
			return err
		}
		payloads = append(payloads, p)
	}
	return tc.dispatchTestEvents(payloads...)
}

// injectBotMessage dispatches one synthetic bot message.created event whose
// content is the step's DocString, for messages that span several lines.
// assertChatShowsStoredMessageIDs checks that the chat shows each message's
// row id, and that the ids are the ones the timeline API returns for the
// channel, in the same order.
func (tc *TestContext) assertChatShowsStoredMessageIDs() error {
	ids, err := tc.timelineMessageIDs()
	if err != nil {
		return err
	}
	var want []string
	for _, id := range ids {
		want = append(want, "#"+strconv.FormatInt(id, 10))
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	expected := strings.Join(want, ",")
	js := `Array.from(document.querySelectorAll('[data-testid="message-db-id"]')).map((el) => el.textContent).join(",")`
	var got string
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
			return err
		}
		if got == expected || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got != expected {
		return fmt.Errorf("chat shows message ids %q, the timeline has %q", got, expected)
	}
	return nil
}

// timelineMessageIDs returns the row ids of the channel's messages from the
// timeline API, oldest first.
func (tc *TestContext) timelineMessageIDs() ([]int64, error) {
	if err := tc.doRequest(http.MethodGet, "/api/channels/{channel_id}/timeline", ""); err != nil {
		return nil, err
	}
	var timeline struct {
		Items []struct {
			Kind string `json:"kind"`
			ID   int64  `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(tc.LastBody, &timeline); err != nil {
		return nil, fmt.Errorf("decoding timeline: %w", err)
	}
	var ids []int64
	// The timeline is newest first.
	for i := len(timeline.Items) - 1; i >= 0; i-- {
		if it := timeline.Items[i]; it.Kind == "message" {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("the timeline has no messages")
	}
	return ids, nil
}

// followMessageLinkInChat posts a bot message holding a loop:// link to a
// message in the scenario's channel, and clicks the link.
func (tc *TestContext) followMessageLinkInChat(idStr string) error {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid message id %q: %w", idStr, err)
	}
	tc.LinkedMessageID = id
	if err := tc.injectBotMessage(&godog.DocString{Content: fmt.Sprintf("jump to loop://channel/%s/%d", tc.ChannelID, id)}); err != nil {
		return err
	}
	sel := fmt.Sprintf(`a[href="#%s/%d"]`, tc.ChannelID, id)
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.WaitVisible(sel, chromedp.ByQuery),
		chromedp.Click(sel, chromedp.ByQuery),
	)
}

// openAppAtLatestMessageLink loads the app afresh at the link to the
// channel's latest message, as a deep link or a pasted URL would.
func (tc *TestContext) openAppAtLatestMessageLink() error {
	ids, err := tc.timelineMessageIDs()
	if err != nil {
		return err
	}
	tc.LinkedMessageID = ids[len(ids)-1]
	// Sign the tab in first: the message link's fragment can't also carry
	// the token, and the token the UI keeps in sessionStorage outlives the
	// navigation below.
	if err := tc.openAppInBrowser(); err != nil {
		return err
	}
	return chromedp.Run(tc.chromeTab.ctx,
		chromedp.Navigate("about:blank"),
		chromedp.Navigate(fmt.Sprintf("%s#%s/%d", tc.AppURL, tc.ChannelID, tc.LinkedMessageID)),
	)
}

// assertLinkedMessageHighlighted waits for the linked message to be
// highlighted and inside the chat's visible area.
func (tc *TestContext) assertLinkedMessageHighlighted() error {
	js := fmt.Sprintf(`(() => {
		const msg = document.querySelector('[data-msg-id="%d"]');
		if (!msg) return 'not loaded';
		if (msg.dataset.highlighted !== 'true') return 'not highlighted';
		let el = msg.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		if (!el) return 'no scroll container';
		const box = el.getBoundingClientRect(), r = msg.getBoundingClientRect();
		return r.bottom > box.top && r.top < box.bottom ? 'ok' : 'out of view';
	})()`, tc.LinkedMessageID)
	var state string
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &state)); err != nil {
			return err
		}
		if state == "ok" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("message %d: %s", tc.LinkedMessageID, state)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// assertMessageHighlighted waits for the message with the given id to be
// highlighted and in view, as when the chat's find bar steps to it.
func (tc *TestContext) assertMessageHighlighted(idStr string) error {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid message id %q: %w", idStr, err)
	}
	tc.LinkedMessageID = id
	return tc.assertLinkedMessageHighlighted()
}

func (tc *TestContext) linkedMessageEval(body string, out any) error {
	js := fmt.Sprintf(`(() => {
		const msg = document.querySelector('[data-msg-id="%d"]');
		if (!msg) return 'not loaded';
		let box = msg.parentElement;
		while (box && getComputedStyle(box).overflowY !== 'auto') box = box.parentElement;
		if (!box) return 'no scroll container';
		%s
	})()`, tc.LinkedMessageID, body)
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, out))
}

func (tc *TestContext) assertLinkedMessageBlinks() error {
	var state string
	if err := tc.linkedMessageEval(`const cs = getComputedStyle(msg);
		return [cs.outlineStyle, cs.animationName, cs.animationIterationCount].join(' ');`, &state); err != nil {
		return err
	}
	if state != "solid loop-msg-blink 2" {
		return fmt.Errorf("message %d: outline and animation %q, want %q", tc.LinkedMessageID, state, "solid loop-msg-blink 2")
	}
	return nil
}

func (tc *TestContext) scrollLinkedMessageAway(wait string) error {
	d, err := time.ParseDuration(wait)
	if err != nil {
		return err
	}
	var state string
	if err := tc.linkedMessageEval(`box.scrollTop = box.scrollHeight;
		const b = box.getBoundingClientRect(), r = msg.getBoundingClientRect();
		return r.bottom > b.top && r.top < b.bottom ? 'still in view' : 'ok';`, &state); err != nil {
		return err
	}
	if state != "ok" {
		return fmt.Errorf("message %d: %s", tc.LinkedMessageID, state)
	}
	time.Sleep(d)
	return nil
}

func (tc *TestContext) scrollLinkedMessageBack() error {
	var state string
	if err := tc.linkedMessageEval(`msg.scrollIntoView({ block: 'center' }); return 'ok';`, &state); err != nil {
		return err
	}
	if state != "ok" {
		return fmt.Errorf("message %d: %s", tc.LinkedMessageID, state)
	}
	return nil
}

// assertLinkedHighlightClears checks the highlight is still there after
// stay, and gone by clear, both counted from now.
func (tc *TestContext) assertLinkedHighlightClears(stay, clear string) error {
	stayFor, err := time.ParseDuration(stay)
	if err != nil {
		return err
	}
	clearBy, err := time.ParseDuration(clear)
	if err != nil {
		return err
	}
	start := time.Now()
	for {
		var state string
		if err := tc.linkedMessageEval(`return msg.dataset.highlighted === 'true' ? 'highlighted' : 'cleared';`, &state); err != nil {
			return err
		}
		elapsed := time.Since(start)
		switch {
		case state == "cleared" && elapsed < stayFor:
			return fmt.Errorf("message %d: highlight cleared after %s, want at least %s", tc.LinkedMessageID, elapsed.Round(time.Millisecond), stayFor)
		case state == "cleared":
			return nil
		case state != "highlighted":
			return fmt.Errorf("message %d: %s", tc.LinkedMessageID, state)
		case elapsed > clearBy:
			return fmt.Errorf("message %d: still highlighted after %s", tc.LinkedMessageID, clearBy)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (tc *TestContext) injectBotMessage(doc *godog.DocString) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	p, err := json.Marshal(map[string]any{
		"type":       "message.created",
		"channel_id": tc.ChannelID,
		"timestamp":  2,
		"data": map[string]any{
			"msg_id":       "bdd-bot-doc",
			"author_id":    "bot",
			"author_name":  "bot",
			"content":      tc.resolvePlaceholders(doc.Content),
			"is_bot":       true,
			"is_processed": true,
			"priority":     0,
		},
	})
	if err != nil {
		return err
	}
	return tc.dispatchTestEvents(p)
}

// seedChatTimeline injects a synthetic message.created event so
// ChatMessages mounts. ChatView.tsx falls back to a welcome screen when the
// chat is empty, which keeps the ExitPlan/AskUserQuestion cards offscreen.
func (tc *TestContext) seedChatTimeline() ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":       "message.created",
		"channel_id": tc.ChannelID,
		"timestamp":  1,
		"data": map[string]any{
			"msg_id":       "bdd-seed-1",
			"author_id":    "user",
			"author_name":  "tester",
			"content":      "seed",
			"is_bot":       false,
			"is_processed": true,
			"priority":     0,
		},
	})
}

// dispatchTestEvents fires N synthetic CustomEvents at the chat store via
// the loop:test-event hook. The store handles them like real WS messages.
//
// Waits for window.__loopWsRehydrated first: the store's WS-onOpen rehydrates
// reconcile local cards against the backend's pending lists and drop anything
// without a server-side counterpart. A synthetic card injected before that
// pass settles gets wiped — on slow CI runners the events WS can still be
// connecting when the scenario reaches its inject step, which was the cause
// of the recurring journey_gate_approval timeout flake.
func (tc *TestContext) dispatchTestEvents(payloads ...[]byte) error {
	if err := chromedp.Run(tc.chromeTab.ctx,
		chromedp.Poll("window.__loopWsRehydrated === true", nil, chromedp.WithPollingTimeout(20*time.Second)),
	); err != nil {
		return fmt.Errorf("waiting for WS rehydrate before injecting test events: %w", err)
	}
	dispatches := make([]string, 0, len(payloads))
	for _, p := range payloads {
		dispatches = append(dispatches,
			fmt.Sprintf("window.dispatchEvent(new CustomEvent('loop:test-event', {detail: JSON.stringify(%s)}));", string(p)))
	}
	js := "(() => {" + strings.Join(dispatches, "") + "})()"
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, nil))
}

// injectExitPlanEvent fires a synthetic agent.exit_plan event into the
// page's chat store via the loop:test-event CustomEvent hook. Lets us render
// the ExitPlanCard in BDD without spinning up a real agent run.
//
// ChatMessages (which renders the ExitPlanCard) only mounts when the chat is
// non-empty (ChatView.tsx falls back to a welcome screen otherwise), so we
// first inject a synthetic message.created event to populate the timeline.
func (tc *TestContext) injectExitPlanEvent(planText string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	seed, err := tc.seedChatTimeline()
	if err != nil {
		return fmt.Errorf("marshalling seed payload: %w", err)
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "agent.exit_plan",
		"channel_id": tc.ChannelID,
		"data":       map[string]string{"plan": planText},
	})
	if err != nil {
		return fmt.Errorf("marshalling exit_plan payload: %w", err)
	}
	return tc.dispatchTestEvents(seed, payload)
}

// injectAskUserEvent fires a synthetic agent.ask_user event into the chat
// store. options is a comma-separated list of option labels (e.g. "yes,no"),
// each optionally with a description after "=" ("pg=Relational,kv=Cache").
// Builds one question with those options; for tests that need multi-question
// scenarios extend with a richer step signature.
func (tc *TestContext) injectAskUserEvent(question, options string) error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	seed, err := tc.seedChatTimeline()
	if err != nil {
		return fmt.Errorf("marshalling seed payload: %w", err)
	}
	opts := []map[string]string{}
	for _, label := range strings.Split(options, ",") {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		opt := map[string]string{"label": label}
		if l, desc, ok := strings.Cut(label, "="); ok {
			opt = map[string]string{"label": l, "description": desc}
		}
		opts = append(opts, opt)
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "agent.ask_user",
		"channel_id": tc.ChannelID,
		"data": map[string]any{
			"questions": []map[string]any{
				{
					"question": question,
					"header":   "BDD",
					"options":  opts,
				},
			},
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling ask_user payload: %w", err)
	}
	return tc.dispatchTestEvents(seed, payload)
}

// injectAgentStatusRunning fires a synthetic agent.status "running" event into
// the chat store. Used to prove a running run does NOT clear a still-pending
// ExitPlanCard / AskUserQuestion card — a run starting is not proof the park
// was resolved, so the card must survive until agent.plan_resolved/
// agent.ask_resolved.
func (tc *TestContext) injectAgentStatusRunning() error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	return tc.injectAgentStatusRunningFor(tc.ChannelID)
}

// injectAgentStatusRunningForWorktree marks the worktree thread set up by
// the "I set up a worktree" step as running.
func (tc *TestContext) injectAgentStatusRunningForWorktree() error {
	if tc.WorktreeThreadID == "" {
		return fmt.Errorf("no worktree thread set up")
	}
	return tc.injectAgentStatusRunningFor(tc.WorktreeThreadID)
}

// injectAgentStatusRunningForLastThread marks the thread most recently
// created through the API as running.
func (tc *TestContext) injectAgentStatusRunningForLastThread() error {
	if len(tc.CreatedThreadIDs) == 0 {
		return fmt.Errorf("no thread created; use 'I create a thread' step first")
	}
	return tc.injectAgentStatusRunningFor(tc.CreatedThreadIDs[len(tc.CreatedThreadIDs)-1])
}

func (tc *TestContext) injectAgentStatusRunningFor(channelID string) error {
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "agent.status",
		"channel_id": channelID,
		"data": map[string]any{
			"status": "running",
			"run_id": "bdd-run-1",
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling agent.status payload: %w", err)
	}
	return tc.dispatchTestEvents(payload)
}

// injectEventWithData fires a synthetic WS event of the given type into the
// chat store, addressed to the current channel or its seeded learn thread.
// The data doc string is the event's JSON data; {placeholders} such as
// {learn_channel_id} are resolved first.
var nowAgoPlaceholder = regexp.MustCompile(`\{now-(\d+)s\}`)

func (tc *TestContext) injectEventWithData(eventType, target string, data *godog.DocString) error {
	channelID := tc.ChannelID
	if target == "the learn thread" {
		channelID = tc.LearnChannelID
	}
	if channelID == "" {
		return fmt.Errorf("no id for %s; set up the channel (and its learn thread) first", target)
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	// {now-Ns}: the time N seconds ago, for data that says when it happened.
	content := nowAgoPlaceholder.ReplaceAllStringFunc(data.Content, func(m string) string {
		secs, _ := strconv.Atoi(nowAgoPlaceholder.FindStringSubmatch(m)[1])
		return time.Now().Add(-time.Duration(secs) * time.Second).UTC().Format(time.RFC3339Nano)
	})
	var d any
	if err := json.Unmarshal([]byte(tc.resolvePlaceholders(content)), &d); err != nil {
		return fmt.Errorf("parsing %s event data: %w", eventType, err)
	}
	// Stamped as the events hub stamps real events: handlers such as the
	// sidebar's review.status one take the event's time as activity.
	payload, err := json.Marshal(map[string]any{
		"type":       eventType,
		"channel_id": channelID,
		"timestamp":  time.Now().UnixMilli(),
		"data":       d,
	})
	if err != nil {
		return fmt.Errorf("marshalling %s payload: %w", eventType, err)
	}
	return tc.dispatchTestEvents(payload)
}

// injectChannelID returns the channel to address synthetic gate events to:
// the per-scenario API channel when set, else the shared sample-project
// channel (the @docs walkthrough deliberately leaves tc.ChannelID unset so
// per-scenario cleanup can't delete the shared channel).
func (tc *TestContext) injectChannelID() string {
	if tc.ChannelID != "" {
		return tc.ChannelID
	}
	return sampleProject.channelID
}

// injectGateApprovalRequested fires a synthetic gate.approval_requested event
// into the chat store. `source` is the per-pane routing tag the backend
// attaches: "chat" (or empty → defaults to chat) routes the ApprovalCard to
// ChatMessages; "terminal:<leafId>" routes it to the matching Terminal pane
// overlay (see WorkspaceLayout's paneSourceTag wiring). `target` is the path
// or arg the card displays — use a unique value per scenario so text
// assertions are unambiguous.
func (tc *TestContext) injectGateApprovalRequested(reqID, source, target string) error {
	channelID := tc.injectChannelID()
	if channelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	return tc.injectGateApprovalRequestedFor(channelID, reqID, source, target)
}

// injectGateApprovalRequestedForLastThread fires a chat-sourced
// gate.approval_requested event for the most recently created thread, so
// its own row (not its channel's) is the one waiting on the user.
func (tc *TestContext) injectGateApprovalRequestedForLastThread(reqID, target string) error {
	if len(tc.CreatedThreadIDs) == 0 {
		return fmt.Errorf("no thread created; use 'I create a thread' step first")
	}
	return tc.injectGateApprovalRequestedFor(tc.CreatedThreadIDs[len(tc.CreatedThreadIDs)-1], reqID, "chat", target)
}

func (tc *TestContext) injectGateApprovalRequestedFor(channelID, reqID, source, target string) error {
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	// "terminal:newest-docker-agent" resolves to the highest-numbered
	// docker-agent pane currently in the layout. Scenarios must not hardcode
	// "docker-agent-1": the leaf-id counter's start value depends on which
	// features ran earlier in the suite, so the first added pane is not
	// always #1 — the cause of the recurring gate-approval flake.
	if source == "terminal:newest-docker-agent" {
		// Pane header slots carry id="pane-header-slot-<leafId>"; poll because
		// the pane mounts a React tick after the add-panel click.
		js := `(() => {
			const ids = Array.from(document.querySelectorAll('[id^="pane-header-slot-docker-agent-"]'))
				.map(el => el.id.replace('pane-header-slot-', ''));
			ids.sort((a, b) => Number(a.split('-').pop()) - Number(b.split('-').pop()));
			return ids.length ? ids[ids.length - 1] : "";
		})()`
		var leafID string
		if err := chromedp.Run(tc.chromeTab.ctx,
			chromedp.Poll(js, &leafID, chromedp.WithPollingTimeout(10*time.Second)),
		); err != nil {
			return fmt.Errorf("resolving newest docker-agent pane: %w", err)
		}
		source = "terminal:" + leafID
	}
	seed, err := tc.seedChatTimeline()
	if err != nil {
		return fmt.Errorf("marshalling seed payload: %w", err)
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "gate.approval_requested",
		"channel_id": channelID,
		"data": map[string]any{
			"req_id": reqID,
			"kind":   "exec",
			"target": target,
			"source": source,
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling gate.approval_requested payload: %w", err)
	}
	return tc.dispatchTestEvents(seed, payload)
}

// injectGateApprovalRequestedExpiring fires a chat-sourced
// gate.approval_requested event whose expires_at is `ms` milliseconds from
// now — the field the daemon stamps with its authoritative approval
// deadline. Drives the ApprovalCard's local expiry path: at the deadline the
// buttons give way to the expired notice, and shortly after the card
// retracts.
func (tc *TestContext) injectGateApprovalRequestedExpiring(reqID, target string, ms int) error {
	channelID := tc.injectChannelID()
	if channelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	seed, err := tc.seedChatTimeline()
	if err != nil {
		return fmt.Errorf("marshalling seed payload: %w", err)
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "gate.approval_requested",
		"channel_id": channelID,
		"data": map[string]any{
			"req_id":     reqID,
			"kind":       "exec",
			"target":     target,
			"source":     "chat",
			"expires_at": time.Now().Add(time.Duration(ms) * time.Millisecond).UTC().Format(time.RFC3339Nano),
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling gate.approval_requested payload: %w", err)
	}
	return tc.dispatchTestEvents(seed, payload)
}

// injectGateApprovalResolved fires a synthetic gate.approval_resolved event
// into the chat store. The store walks gateApprovals and drops the entry
// whose req_id matches, regardless of source — mirrors what happens when a
// real approval is resolved over the wire.
func (tc *TestContext) injectGateApprovalResolved(reqID string) error {
	channelID := tc.injectChannelID()
	if channelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "gate.approval_resolved",
		"channel_id": channelID,
		"data": map[string]any{
			"req_id":   reqID,
			"decision": "once",
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling gate.approval_resolved payload: %w", err)
	}
	return tc.dispatchTestEvents(payload)
}

// recordFrameMessages collects every postMessage payload the page receives,
// so steps can observe sandboxed iframes whose DOM is cross-origin.
// delayRequests holds each request whose URL matches pattern (a CDP glob:
// * is any run, ? is one character, \ escapes) for the given duration before
// letting it through, to open timing windows such as a panel rendering
// before its content has loaded.
func (tc *TestContext) delayRequests(pattern, durStr string) error {
	d, err := time.ParseDuration(durStr)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", durStr, err)
	}
	ctx := tc.chromeTab.ctx
	chromedp.ListenTarget(ctx, func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		// Listeners must not block, so continue the request from a goroutine.
		go func() {
			time.Sleep(d)
			_ = fetch.ContinueRequest(e.RequestID).Do(cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Target))
		}()
	})
	return chromedp.Run(ctx, fetch.Enable().WithPatterns([]*fetch.RequestPattern{{URLPattern: pattern}}))
}

// recordRequests notes the page's fetches to URLs matching pattern from now
// on, in window.__recordedRequests. The browser's resource timings can't show
// them: the dev server's modules fill that buffer before the app calls the API.
func (tc *TestContext) recordRequests(pattern string) error {
	js := fmt.Sprintf(`(() => {
		const pattern = new RegExp(%q), realFetch = window.fetch;
		window.__recordedRequests = [];
		window.fetch = (input, init) => {
			const url = typeof input === "string" ? input : input.url;
			if (pattern.test(url)) window.__recordedRequests.push(url);
			return realFetch(input, init);
		};
	})()`, pattern)
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, nil))
}

// noRecordedRequests fails if a recorded request was sent, watching for a
// second to catch one that follows another response.
func (tc *TestContext) noRecordedRequests() error {
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var url string
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`window.__recordedRequests[0] || ""`, &url)); err != nil {
			return err
		}
		if url != "" {
			return fmt.Errorf("request sent: %s", url)
		}
	}
	return nil
}

// markElement tags the element matching selector once it's in the DOM, so a
// later step can tell whether the element there now is the same one or a
// replacement.
func (tc *TestContext) markElement(selector string) error {
	var ok bool
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); if (!el) return false; el.dataset.bddMark = "1"; return true; })()`, selector)
	// Present in the DOM is enough: the element may still be hidden.
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.WaitReady(selector, chromedp.ByQuery), chromedp.Evaluate(js, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no element %q to mark", selector)
	}
	return nil
}

func (tc *TestContext) assertElementNotMarked(selector string) error {
	var marked bool
	js := fmt.Sprintf(`document.querySelector(%q)?.dataset.bddMark === "1"`, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &marked)); err != nil {
		return err
	}
	if marked {
		return fmt.Errorf("element %q is still the marked one", selector)
	}
	return nil
}

func (tc *TestContext) recordFrameMessages() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`(() => {
		window.__frameMessages = [];
		window.addEventListener("message", (e) => window.__frameMessages.push(String(e.data)));
	})()`, nil))
}

func (tc *TestContext) waitForFrameMessage(msg string) error {
	js := fmt.Sprintf(`(window.__frameMessages || []).includes(%q)`, msg)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second))); err != nil {
		var got []string
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(`window.__frameMessages || []`, &got))
		return fmt.Errorf("no frame message %q (got %q): %w", msg, got, err)
	}
	return nil
}

// waitForElementHeight polls until the element is at least minPx tall, for
// frames that size themselves to their content after loading.
func (tc *TestContext) waitForElementHeight(selector string, minPx int) error {
	js := fmt.Sprintf(`(document.querySelector(%q)?.getBoundingClientRect().height ?? 0) >= %d`, selector, minPx)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second))); err != nil {
		var h float64
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q)?.getBoundingClientRect().height ?? -1`, selector), &h))
		return fmt.Errorf("element %q is %.0fpx tall, want at least %dpx: %w", selector, h, minPx, err)
	}
	return nil
}

// waitForElementMaxHeight is waitForElementHeight's counterpart: it waits
// until the element is no taller than maxPx (e.g. the composer shrinking back
// after a send).
func (tc *TestContext) waitForElementMaxHeight(selector string, maxPx int) error {
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); return !!el && el.getBoundingClientRect().height <= %d; })()`, selector, maxPx)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(js, nil, chromedp.WithPollingTimeout(15*time.Second))); err != nil {
		var h float64
		_ = chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q)?.getBoundingClientRect().height ?? -1`, selector), &h))
		return fmt.Errorf("element %q is %.0fpx tall, want at most %dpx: %w", selector, h, maxPx, err)
	}
	return nil
}

// noteElementHeight notes how tall the element is, for
// assertElementHeightKept.
func (tc *TestContext) noteElementHeight(selector string) error {
	var ok bool
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); if (!el) return false; (window.__notedHeights ??= {})[%q] = el.getBoundingClientRect().height; return true; })()`, selector, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("element %q not found", selector)
	}
	return nil
}

// assertElementHeightKept checks the element is as tall as noteElementHeight
// noted.
func (tc *TestContext) assertElementHeightKept(selector string) error {
	var got []float64
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); return [window.__notedHeights?.[%q] ?? -1, el ? el.getBoundingClientRect().height : -1]; })()`, selector, selector)
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &got)); err != nil {
		return err
	}
	if len(got) != 2 || got[0] < 0 || got[1] < 0 || math.Abs(got[0]-got[1]) > 0.5 {
		return fmt.Errorf("element %q height changed: noted vs now %v", selector, got)
	}
	return nil
}

// clickLast clicks the last element matching selector, e.g. the header
// button of the bottom-most pane.
func (tc *TestContext) clickLast(selector string) error {
	js := fmt.Sprintf(`(() => {
		const els = document.querySelectorAll(%q);
		if (!els.length) return false;
		els[els.length - 1].click();
		return true;
	})()`, selector)
	var ok bool
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &ok)); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no element matches %q", selector)
	}
	return nil
}

// assertElementInsideWindow checks the element's box lies fully within the
// viewport, so no part of it (e.g. a dropdown's last items) is cut off.
func (tc *TestContext) assertElementInsideWindow(selector string) error {
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return "not found";
		const r = el.getBoundingClientRect();
		if (r.top < 0 || r.left < 0 || r.bottom > window.innerHeight || r.right > window.innerWidth) {
			return "box " + JSON.stringify(r) + " outside " + window.innerWidth + "x" + window.innerHeight;
		}
		return "ok";
	})()`, selector)
	var res string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(`!!document.querySelector(`+strconv.Quote(selector)+`)`, nil, chromedp.WithPollingTimeout(5*time.Second))); err != nil {
		return err
	}
	// A layout change (a resize, a scroll) moves the element a frame later,
	// so give it a moment to settle inside.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res)); err != nil {
			return err
		}
		if res == "ok" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("element %q: %s", selector, res)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// resizeWindow overrides the viewport size, which fires the page's resize
// event the way a user dragging the window edge does.
func (tc *TestContext) resizeWindow(width, height int64) error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetDeviceMetricsOverride(width, height, 1, false).Do(ctx)
	}))
}

// assertElementBelow checks the first element matching selector starts at or
// below where the first one matching other ends.
func (tc *TestContext) assertElementBelow(selector, other string) error {
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q), ref = document.querySelector(%q);
		if (!el || !ref) return "not found: " + [!el && %q, !ref && %q].filter(Boolean).join(", ");
		const a = el.getBoundingClientRect(), b = ref.getBoundingClientRect();
		return a.top >= b.bottom - 1 ? "ok" : "top " + a.top + " above the other's bottom " + b.bottom;
	})()`, selector, other, selector, other)
	var res string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &res)); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("element %q isn't below %q: %s", selector, other, res)
	}
	return nil
}

// serveChatHistory answers the chat's timeline requests in the page with a
// history of n bot messages, "hist-0" (oldest) to "hist-<n-1>", paged by the
// request's limit and cursor like the API. Requests for the latest page are
// counted in window.__timelineHeadFetches. The channel's message search is
// answered from the same history, so the find bar can step through it. The
// harness can't store old messages, and paging needs more than a page of them.
func (tc *TestContext) serveChatHistory(countStr string) error {
	n, err := strconv.Atoi(countStr)
	if err != nil {
		return fmt.Errorf("invalid count %q: %w", countStr, err)
	}
	if err := tc.ensureChromeTab(); err != nil {
		return err
	}
	js := fmt.Sprintf(`(() => {
		const total = %d, channel = %q;
		const realFetch = window.fetch;
		window.fetch = (input, init) => {
			const url = new URL(typeof input === "string" ? input : input.url, location.href);
			const content = (i) => "history message " + i + "\n\nwith a second paragraph";
			if (url.pathname.endsWith("/channels/" + channel + "/messages/search")) {
				const q = url.searchParams.get("q").toLowerCase();
				const ids = [];
				for (let i = total - 1; i >= 0; i--) if (content(i).toLowerCase().includes(q)) ids.push(i + 1);
				return Promise.resolve(new Response(JSON.stringify({ ids }), { headers: { "Content-Type": "application/json" } }));
			}
			if (!url.pathname.endsWith("/channels/" + channel + "/timeline")) return realFetch(input, init);
			const limit = Number(url.searchParams.get("limit") || 50);
			const head = !url.searchParams.has("cursor_position");
			if (head) window.__timelineHeadFetches = (window.__timelineHeadFetches || 0) + 1;
			const before = head ? total + 1 : Number(url.searchParams.get("cursor_position"));
			const items = [];
			for (let pos = before - 1; pos >= 1 && items.length < limit; pos--) {
				const i = pos - 1;
				items.push({ kind: "message", position: pos, id: pos, data: {
					id: pos, channel_id: channel, msg_id: "hist-" + i, author_id: "bot", author_name: "bot",
					content: content(i), is_bot: true, is_processed: true,
					created_at: new Date(Date.UTC(2026, 0, 1, 0, i)).toISOString() } });
			}
			const last = items[items.length - 1];
			const next = last && last.position > 1 ? { position: last.position, id: last.id } : null;
			return Promise.resolve(new Response(JSON.stringify({ items, next_cursor: next }), { headers: { "Content-Type": "application/json" } }));
		};
	})()`, n, tc.ChannelID)
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, nil))
}

// scrollChatToTopNotingFirst scrolls the chat to its top, which pages in
// older messages, and notes the first message there and where it is on
// screen, before the older page arrives.
func (tc *TestContext) scrollChatToTopNotingFirst() error {
	js := `(() => {
		const first = document.querySelector('[data-msg-uuid]');
		if (!first) return 'no message bubble';
		let el = first.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		if (!el) return 'no scroll container';
		el.scrollTop = 0;
		const top = document.querySelector('[data-msg-uuid]');
		window.__noted = { id: top.dataset.msgUuid, top: top.getBoundingClientRect().top };
		el.dispatchEvent(new Event('scroll'));
		return 'ok';
	})()`
	var result string
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &result)); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("scrollChatToTopNotingFirst: %s", result)
	}
	return nil
}

// assertChatAtBottom waits for the chat's messages to be scrolled to their
// bottom, where the latest message is.
func (tc *TestContext) assertChatAtBottom() error {
	atBottom := `(() => {
		const bubble = document.querySelector('[data-msg-uuid]');
		let el = bubble && bubble.parentElement;
		while (el && getComputedStyle(el).overflowY !== 'auto') el = el.parentElement;
		return !!el && el.scrollHeight - el.scrollTop - el.clientHeight < 2;
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(atBottom, nil, chromedp.WithPollingTimeout(5*time.Second))); err != nil {
		return fmt.Errorf("the chat isn't scrolled to its bottom: %w", err)
	}
	return nil
}

// assertOlderPageKeepsNoted waits for messages to appear above the noted one
// and checks it's still where it was on screen, so the reader stays on it.
func (tc *TestContext) assertOlderPageKeepsNoted() error {
	loaded := `document.querySelector('[data-msg-uuid]')?.dataset.msgUuid !== window.__noted.id`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(loaded, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		return fmt.Errorf("no older messages loaded above the noted one: %w", err)
	}
	js := `new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => {
		const el = document.querySelector('[data-msg-uuid="' + window.__noted.id + '"]');
		resolve(el ? el.getBoundingClientRect().top - window.__noted.top : 99999);
	})))`
	var moved float64
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &moved, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	})); err != nil {
		return err
	}
	if moved < -2 || moved > 2 {
		return fmt.Errorf("the noted message moved %.0fpx on screen when the older page loaded", moved)
	}
	return nil
}

// injectAgentStatusCompleted fires a synthetic agent.status "completed"
// event for the run injectAgentStatusRunning started, which ends it and
// makes the chat refetch the head of its timeline.
func (tc *TestContext) injectAgentStatusCompleted() error {
	if tc.ChannelID == "" {
		return fmt.Errorf("no channel_id set; use 'I set up a test channel via API' step first")
	}
	payload, err := json.Marshal(map[string]any{
		"type":       "agent.status",
		"channel_id": tc.ChannelID,
		"data": map[string]any{
			"status": "completed",
			"run_id": "bdd-run-1",
		},
	})
	if err != nil {
		return fmt.Errorf("marshalling agent.status payload: %w", err)
	}
	return tc.dispatchTestEvents(payload)
}

// assertNoDuplicateChatMessages checks that every message bubble in the chat
// is shown once.
func (tc *TestContext) assertNoDuplicateChatMessages() error {
	var dupes []string
	js := `(() => {
		const seen = new Set(), dupes = new Set();
		for (const el of document.querySelectorAll('[data-msg-uuid]')) {
			const id = el.dataset.msgUuid;
			if (seen.has(id)) dupes.add(id);
			seen.add(id);
		}
		return [...dupes];
	})()`
	if err := chromedp.Run(tc.chromeTab.ctx, chromedp.Evaluate(js, &dupes)); err != nil {
		return err
	}
	if len(dupes) > 0 {
		return fmt.Errorf("%d chat messages are shown more than once, e.g. %q", len(dupes), dupes[0])
	}
	return nil
}

// waitForTimelineHeadRefetch waits for the chat to ask the served history
// for its latest page a second time, as it does when a run ends.
func (tc *TestContext) waitForTimelineHeadRefetch() error {
	return chromedp.Run(tc.chromeTab.ctx, chromedp.Poll(`(window.__timelineHeadFetches || 0) >= 2`, nil, chromedp.WithPollingTimeout(10*time.Second)))
}
