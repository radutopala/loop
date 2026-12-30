// Package mcpbrowser provides an MCP server for browser automation via the host API.
// It runs as a separate subcommand (`loop mcp-browser`) inside agent containers.
package mcpbrowser

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/browser"
)

// HTTPClient abstracts HTTP requests for testing.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// actionDispatcher handles a browser action and returns the response.
type actionDispatcher func(ctx context.Context, action string, params map[string]any) (*actionResponse, error)

// Server provides MCP tools for browser automation via the host API.
type Server struct {
	mcpServer  *mcp.Server
	logger     *slog.Logger
	refs       []browser.ElementRef // cached from host
	apiURL     string
	channelID  string
	httpClient HTTPClient
	dispatch   actionDispatcher // pluggable action handler
	// sleep pauses for d or until ctx ends; tests swap it to skip real waits.
	sleep func(ctx context.Context, d time.Duration) error
	// uploadMaxBytes caps the files one upload_file call reads.
	uploadMaxBytes int64
}

// sleepCtx pauses for d, returning early with ctx's error if it ends first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// New creates a new MCP browser server that proxies actions through the host API.
func New(apiURL, channelID string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		apiURL:    apiURL,
		channelID: channelID,
		logger:    logger,
		sleep:     sleepCtx,

		uploadMaxBytes: defaultUploadMaxBytes,
	}

	s.httpClient = &http.Client{
		Timeout:   2 * time.Minute,
		Transport: &apiauth.Transport{Token: apiauth.NewClientTokenSource().Token},
	}
	s.dispatch = s.callAPIAction

	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    "loop-browser",
		Version: "1.0.0",
	}, &mcp.ServerOptions{Logger: logger})

	s.registerTools()
	s.registerUploadTools()
	s.registerDownloadTools()
	s.registerDialogTools()
	return s
}

// NewDirect creates a standalone MCP browser server that connects directly to Chrome via CDP.
// Used by `loop mcp-host-browser` for standalone operation without `loop serve`.
func NewDirect(cdpEndpoint string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		logger: logger,
		sleep:  sleepCtx,

		uploadMaxBytes: defaultUploadMaxBytes,
	}

	s.dispatch = newCDPDispatcher(cdpEndpoint, logger)

	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    "loop-host-browser",
		Version: "1.0.0",
	}, &mcp.ServerOptions{Logger: logger})

	s.registerTools()
	s.registerUploadTools()
	return s
}

// Run starts the MCP server over the given transport.
func (s *Server) Run(ctx context.Context, transport mcp.Transport) error {
	return s.mcpServer.Run(ctx, transport)
}

// actionResponse mirrors the host API's browserActionResponse.
type actionResponse struct {
	Result         string               `json:"result,omitempty"`
	Image          string               `json:"image,omitempty"`
	ScreenshotPath string               `json:"screenshot_path,omitempty"`
	Error          string               `json:"error,omitempty"`
	ElementRefs    []browser.ElementRef `json:"element_refs,omitempty"`
	Tabs           []browser.TabInfo    `json:"tabs,omitempty"`
	PageInfo       *browser.PageInfo    `json:"page_info,omitempty"`
	PageHeight     int                  `json:"page_height,omitempty"`
}

// callAction dispatches a browser action via the configured dispatcher.
func (s *Server) callAction(ctx context.Context, action string, params map[string]any) (*actionResponse, error) {
	return s.dispatch(ctx, action, params)
}

// daemonDownHint explains a refused connection to the host API: the Loop
// daemon is down, most often because it is restarting, and it stops the browser
// with it.
const daemonDownHint = "the Loop daemon is not reachable, most likely restarting; " +
	"retry in a few seconds, and navigate again once it is back — " +
	"a restart starts the browser afresh on about:blank, so tabs and pages from before it are gone"

// callAPIAction sends a browser action to the host API via HTTP.
func (s *Server) callAPIAction(ctx context.Context, action string, params map[string]any) (*actionResponse, error) {
	body := map[string]any{
		"channel_id": s.channelID,
		"action":     action,
		"params":     params,
	}
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshaling request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+"/api/browser/action", bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, fmt.Errorf("calling host API: %w (%s)", err, daemonDownHint)
	}
	if err != nil {
		return nil, fmt.Errorf("calling host API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("host API returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result actionResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	if result.Error != "" {
		return nil, fmt.Errorf("%s", result.Error)
	}

	return &result, nil
}

// waitSpec is what a tool can be told to wait for before it answers, so a
// page that renders after it loads is read once its content is there rather
// than as a skeleton.
type waitSpec struct {
	WaitForSelector string `json:"wait_for_selector,omitempty" jsonschema:"CSS selector to wait for until an element matches it"`
	WaitForText     string `json:"wait_for_text,omitempty" jsonschema:"Text to wait for until the page shows it"`
	WaitTimeoutMs   int    `json:"wait_timeout_ms,omitempty" jsonschema:"How long to wait for wait_for_selector and wait_for_text, in milliseconds (default 10000, max 60000)"`
}

const (
	defaultWaitTimeout = 10 * time.Second
	maxWaitTimeout     = 60 * time.Second
	waitPollInterval   = 250 * time.Millisecond
)

// waitFor polls the page until it matches w, or fails once w's timeout is up.
// It does nothing when w names neither a selector nor text. An evaluate that
// fails mid-poll is treated as "not yet": a page that is still navigating
// throws away the context the expression runs in.
func (s *Server) waitFor(ctx context.Context, w waitSpec) error {
	if w.WaitForSelector == "" && w.WaitForText == "" {
		return nil
	}
	timeout := defaultWaitTimeout
	if w.WaitTimeoutMs > 0 {
		timeout = min(time.Duration(w.WaitTimeoutMs)*time.Millisecond, maxWaitTimeout)
	}
	expr := waitForJS(w)
	var lastErr error
	for waited := time.Duration(0); ; waited += waitPollInterval {
		resp, err := s.callAction(ctx, "evaluate_js", map[string]any{"expression": expr})
		if err == nil && resp.Result == "true" {
			return nil
		}
		lastErr = err
		if waited >= timeout {
			break
		}
		if err := s.sleep(ctx, waitPollInterval); err != nil {
			return err
		}
	}
	msg := fmt.Sprintf("timed out after %s waiting for %s", timeout, describeWait(w))
	if lastErr != nil {
		msg += fmt.Sprintf(" (last check failed: %v)", lastErr)
	}
	return errors.New(msg)
}

// waitForJS is the check waitFor polls. It returns a string because
// EvaluateJS decodes the result into one.
func waitForJS(w waitSpec) string {
	var conds []string
	if w.WaitForSelector != "" {
		conds = append(conds, fmt.Sprintf("document.querySelector(%s) !== null", jsString(w.WaitForSelector)))
	}
	if w.WaitForText != "" {
		conds = append(conds, fmt.Sprintf(`(document.body?.innerText ?? "").includes(%s)`, jsString(w.WaitForText)))
	}
	return fmt.Sprintf(`(() => { try { return String(%s); } catch (e) { return "false"; } })()`, strings.Join(conds, " && "))
}

// jsString quotes v as a JavaScript string literal.
func jsString(v string) string {
	b, _ := json.Marshal(v) //nolint:errchkjson // a string always marshals
	return string(b)
}

// describeWait names what w waits for, for messages.
func describeWait(w waitSpec) string {
	var parts []string
	if w.WaitForSelector != "" {
		parts = append(parts, fmt.Sprintf("selector %q", w.WaitForSelector))
	}
	if w.WaitForText != "" {
		parts = append(parts, fmt.Sprintf("text %q", w.WaitForText))
	}
	return strings.Join(parts, " and ")
}

type computerInput struct {
	Action     string    `json:"action" jsonschema:"The action to perform: click (or left_click),right_click,double_click,triple_click,type,key,scroll,scroll_to,move,hover,screenshot,wait,left_click_drag"`
	Ref        refArg    `json:"ref,omitempty" jsonschema:"Element ref to interact with, from find_elements"`
	X          float64   `json:"x,omitempty" jsonschema:"X coordinate (or end X for left_click_drag)"`
	Y          float64   `json:"y,omitempty" jsonschema:"Y coordinate (or end Y for left_click_drag)"`
	Coordinate pointArg  `json:"coordinate,omitempty" jsonschema:"[x, y], the same as x and y"`
	Text       string    `json:"text,omitempty" jsonschema:"Text to type or key name"`
	DeltaX     float64   `json:"delta_x,omitempty" jsonschema:"Horizontal scroll, in pixels: positive scrolls right"`
	DeltaY     float64   `json:"delta_y,omitempty" jsonschema:"Vertical scroll, in pixels: positive scrolls down"`
	Direction  string    `json:"direction,omitempty" jsonschema:"Scroll direction instead of delta_x and delta_y: up,down,left,right (default down)"`
	Amount     numberArg `json:"amount,omitempty" jsonschema:"With direction: how many wheel notches to scroll, 100 pixels each (default 3)"`
	Button     string    `json:"button,omitempty" jsonschema:"Mouse button: left,right,middle"`
	Duration   int       `json:"duration,omitempty" jsonschema:"For action wait without wait_for_selector or wait_for_text: how long to wait, in milliseconds (max 60000)"`
	StartX     float64   `json:"start_x,omitempty" jsonschema:"Start X coordinate for left_click_drag"`
	StartY     float64   `json:"start_y,omitempty" jsonschema:"Start Y coordinate for left_click_drag"`
	FullPage   bool      `json:"full_page,omitempty" jsonschema:"For action screenshot: capture the whole page, not just the viewport"`
	waitSpec
}

type saveScreenshotInput struct {
	Path     string `json:"path" jsonschema:"Filesystem path to write the PNG screenshot to (e.g. /work/shot.png). Parent directories are created."`
	FullPage bool   `json:"full_page,omitempty" jsonschema:"Capture the whole page, not just the viewport, down to 16384 pixels. Only the page's own scroll counts: a page that scrolls an inner panel comes out viewport-sized."`
	waitSpec
}

type screenshotInput struct {
	FullPage bool `json:"full_page,omitempty" jsonschema:"Capture the whole page, not just the viewport, down to 8000 pixels (save_screenshot goes further). Only the page's own scroll counts: a page that scrolls an inner panel comes out viewport-sized."`
	waitSpec
}

// Full-page screenshots stop at these heights, in CSS pixels: an inline image
// past 8000 pixels is refused by the model, and a file at Chrome's limit.
const (
	inlineFullPageHeight = 8000
	savedFullPageHeight  = browser.MaxFullPageHeight
)

func (s *Server) registerTools() {
	type navigateInput struct {
		URL string `json:"url" jsonschema:"The URL to navigate to"`
		waitSpec
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "navigate",
		Description: "Navigate the browser to a URL. The browser keeps a persistent profile, so logins survive across sessions — if a page needs a sign-in or a CAPTCHA, call AskUserQuestion to ask the user to sign in via the Browser panel, then continue once they answer. Pages that render their content after loading can be waited on with wait_for_selector or wait_for_text.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input navigateInput) (*mcp.CallToolResult, any, error) {
		if input.URL == "" {
			return errorResult("url is required"), nil, nil
		}
		resp, err := s.callAction(ctx, "navigate", map[string]any{"url": input.URL})
		if err != nil {
			return errorResult(fmt.Sprintf("navigate failed: %v", err)), nil, nil
		}
		msg := "Navigated to " + input.URL
		if resp.PageInfo != nil {
			msg = fmt.Sprintf("Navigated to %s — %s", resp.PageInfo.URL, resp.PageInfo.Title)
		}
		if err := s.waitFor(ctx, input.waitSpec); err != nil {
			return errorResult(fmt.Sprintf("%s, but %v", msg, err)), nil, nil
		}
		return textResult(msg), nil, nil
	})

	type findElementsInput struct {
		Query string `json:"query,omitempty" jsonschema:"Optional words that must all appear in an element's role, name or value, ignoring case, such as \"submit button\". Leave out to list every element."`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "find_elements",
		Description: "List the interactive elements on the current page (links, buttons, fields, selects, checkboxes, tabs...) with refs for computer, form_input and upload_file. With a query, only the elements whose role, name or value contains every word of it; when none does, every element, so you can pick. For the page's readable text use get_page_text. If the page turns out to be a login wall or a CAPTCHA, do not try to solve it — call AskUserQuestion so the user can sign in through the Browser panel; the session persists afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input findElementsInput) (*mcp.CallToolResult, any, error) {
		return s.handleFindElements(ctx, input.Query)
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "computer",
		InputSchema: inputSchemaFor[computerInput](),
		Description: "Perform computer actions: click, type, key, scroll, move, screenshot, wait, triple_click, double_click. Target an element by ref, or a point by x and y or coordinate. Use ref from find_elements for precise element targeting. With wait_for_selector or wait_for_text, wait and screenshot first wait for the page to match, and the other actions wait after acting — e.g. for what a click loads.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input computerInput) (*mcp.CallToolResult, any, error) {
		return s.handleComputer(ctx, input)
	})

	type formInputInput struct {
		Ref   refArg `json:"ref" jsonschema:"Element ref from find_elements"`
		Value string `json:"value" jsonschema:"Value to enter in the form field"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "form_input",
		InputSchema: inputSchemaFor[formInputInput](),
		Description: "Fill in a form field by clicking it, clearing existing content, and typing the new value. For a select, picks the option whose value or text is the given value.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input formInputInput) (*mcp.CallToolResult, any, error) {
		ref := int(input.Ref)
		if ref < 1 || ref > len(s.refs) {
			return errorResult(fmt.Sprintf("ref %d out of range (1-%d)", ref, len(s.refs))), nil, nil
		}
		x, y, err := s.refPoint(ctx, ref)
		if err != nil {
			return errorResult(err.Error()), nil, nil
		}
		resp, err := s.callAction(ctx, "evaluate_js", map[string]any{"expression": selectOptionJS(x, y, input.Value)})
		if err != nil {
			return errorResult(fmt.Sprintf("form_input failed: %v", err)), nil, nil
		}
		switch resp.Result {
		case "selected":
			return textResult(fmt.Sprintf("Selected %q in ref_%d", input.Value, input.Ref)), nil, nil
		case "":
		default:
			return errorResult(fmt.Sprintf("form_input failed: %s", resp.Result)), nil, nil
		}
		if _, err := s.callAction(ctx, "mouse_click", map[string]any{"x": x, "y": y, "button": "left", "click_count": 1}); err != nil {
			return errorResult(fmt.Sprintf("click failed: %v", err)), nil, nil
		}
		if _, err := s.callAction(ctx, "key_press", map[string]any{"key": "Control+a"}); err != nil {
			return errorResult(fmt.Sprintf("select all failed: %v", err)), nil, nil
		}
		if _, err := s.callAction(ctx, "type_text", map[string]any{"text": input.Value}); err != nil {
			return errorResult(fmt.Sprintf("type failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Entered %q in ref_%d", input.Value, input.Ref)), nil, nil
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "screenshot",
		Description: "Take a screenshot of the current page's viewport, or with full_page the whole page, optionally once it shows wait_for_selector or wait_for_text.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input screenshotInput) (*mcp.CallToolResult, any, error) {
		if err := s.waitFor(ctx, input.waitSpec); err != nil {
			return errorResult(err.Error()), nil, nil
		}
		return s.screenshotResult(ctx, input.FullPage)
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "save_screenshot",
		Description: "Take a screenshot of the current page and write it to a PNG file on disk at the given path (parent directories are created). Returns the saved path. Use this instead of `screenshot` when you want the image persisted to a file rather than returned inline. Takes the same full_page, wait_for_selector and wait_for_text as `screenshot`, and a full page goes further: down to 16384 pixels.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input saveScreenshotInput) (*mcp.CallToolResult, any, error) {
		path := strings.TrimSpace(input.Path)
		if path == "" {
			return errorResult("path is required"), nil, nil
		}
		if err := s.waitFor(ctx, input.waitSpec); err != nil {
			return errorResult(err.Error()), nil, nil
		}
		maxHeight := 0
		if input.FullPage {
			maxHeight = savedFullPageHeight
		}
		data, pageHeight, err := s.captureScreenshot(ctx, maxHeight)
		if err != nil {
			return errorResult(err.Error()), nil, nil
		}
		if dir := filepath.Dir(path); dir != "" {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
				return errorResult(fmt.Sprintf("creating directory: %v", mkErr)), nil, nil
			}
		}
		if writeErr := os.WriteFile(path, data, 0o644); writeErr != nil {
			return errorResult(fmt.Sprintf("writing screenshot file: %v", writeErr)), nil, nil
		}
		return textResult(fmt.Sprintf("Saved screenshot to %s (%d bytes)", path, len(data)) + cutNote(pageHeight, maxHeight)), nil, nil
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "reload",
		Description: "Reload the current page.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		if _, err := s.callAction(ctx, "reload", nil); err != nil {
			return errorResult(fmt.Sprintf("reload failed: %v", err)), nil, nil
		}
		return textResult("Page reloaded"), nil, nil
	})

	type evaluateInput struct {
		Expression string `json:"expression" jsonschema:"JavaScript expression to evaluate"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "evaluate",
		Description: "Evaluate a JavaScript expression in the page context. A promise is awaited, so the result of an async function or a fetch comes back directly.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evaluateInput) (*mcp.CallToolResult, any, error) {
		if input.Expression == "" {
			return errorResult("expression is required"), nil, nil
		}
		resp, err := s.callAction(ctx, "evaluate_js", map[string]any{"expression": input.Expression})
		if err != nil {
			return errorResult(fmt.Sprintf("evaluate failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_tabs",
		Description: "List all open browser tabs: their number in brackets, title, URL and target ID, with * marking the active tab. switch_tab and close_tab take either the number (as index) or the target ID.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		resp, err := s.callAction(ctx, "list_tabs", nil)
		if err != nil {
			return errorResult(fmt.Sprintf("list tabs failed: %v", err)), nil, nil
		}
		if len(resp.Tabs) == 0 {
			return textResult("No tabs open"), nil, nil
		}
		result := ""
		for i, tab := range resp.Tabs {
			marker := "  "
			if tab.Active {
				marker = "* "
			}
			result += fmt.Sprintf("%s[%d] %s — %s (id: %s)\n", marker, i+1, tab.Title, tab.URL, tab.TargetID)
		}
		return textResult(result), nil, nil
	})

	type newTabInput struct {
		URL string `json:"url" jsonschema:"URL to open in the new tab"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "new_tab",
		Description: "Open a new browser tab with the given URL, wait for it to load and make it the active tab.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input newTabInput) (*mcp.CallToolResult, any, error) {
		// A tab opened on its URL answers before the page loads, so the next
		// tool would read about:blank. Opening it blank and navigating there
		// waits for the load the way navigate does.
		resp, err := s.callAction(ctx, "new_tab", map[string]any{"url": "about:blank"})
		if err != nil {
			return errorResult(fmt.Sprintf("new tab failed: %v", err)), nil, nil
		}
		if input.URL == "" || input.URL == "about:blank" {
			return textResult(resp.Result), nil, nil
		}
		nav, err := s.callAction(ctx, "navigate", map[string]any{"url": input.URL})
		if err != nil {
			return errorResult(fmt.Sprintf("%s, but navigate failed: %v", resp.Result, err)), nil, nil
		}
		msg := resp.Result + ", at " + input.URL
		if nav.PageInfo != nil {
			msg = fmt.Sprintf("%s, at %s — %s", resp.Result, nav.PageInfo.URL, nav.PageInfo.Title)
		}
		return textResult(msg), nil, nil
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "switch_tab",
		Description: "Make a browser tab the active one, which the other tools then act on, and bring it to the front. Pass index or target_id from list_tabs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input tabInput) (*mcp.CallToolResult, any, error) {
		return s.actOnTab(ctx, input, "switch_tab", "switch tab", "Switched to tab ")
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "close_tab",
		Description: "Close a browser tab. Pass index or target_id from list_tabs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input tabInput) (*mcp.CallToolResult, any, error) {
		return s.actOnTab(ctx, input, "close_tab", "close tab", "Closed tab ")
	})

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "page_info",
		Description: "Get the current page URL and title.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		resp, err := s.callAction(ctx, "get_page_info", nil)
		if err != nil {
			return errorResult(fmt.Sprintf("page info failed: %v", err)), nil, nil
		}
		if resp.PageInfo == nil {
			return errorResult("page info failed: no page info returned"), nil, nil
		}
		return textResult(fmt.Sprintf("URL: %s\nTitle: %s", resp.PageInfo.URL, resp.PageInfo.Title)), nil, nil
	})

	// get_page_text: extract all text content from the page.
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "get_page_text",
		Description: "Get all text content from the current page (document.body.innerText).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		resp, err := s.callAction(ctx, "evaluate_js", map[string]any{"expression": "document.body.innerText"})
		if err != nil {
			return errorResult(fmt.Sprintf("get page text failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})

	// read_console_messages: read captured browser console messages.
	type consoleInput struct {
		Pattern    string `json:"pattern,omitempty" jsonschema:"Regex pattern to filter messages"`
		OnlyErrors bool   `json:"onlyErrors,omitempty" jsonschema:"Only return error-level messages"`
		Clear      bool   `json:"clear,omitempty" jsonschema:"Clear the message buffer after reading"`
		Limit      int    `json:"limit,omitempty" jsonschema:"Maximum number of messages to return (default 100)"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "read_console_messages",
		Description: "Read captured browser console messages. Supports filtering by regex pattern and error-only mode.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input consoleInput) (*mcp.CallToolResult, any, error) {
		params := map[string]any{
			"pattern":     input.Pattern,
			"only_errors": input.OnlyErrors,
			"clear":       input.Clear,
			"limit":       input.Limit,
		}
		resp, err := s.callAction(ctx, "read_console", params)
		if err != nil {
			return errorResult(fmt.Sprintf("read console failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})

	// read_network_requests: read captured network requests.
	type networkInput struct {
		Pattern string `json:"pattern,omitempty" jsonschema:"Regex pattern to filter by URL"`
		Clear   bool   `json:"clear,omitempty" jsonschema:"Clear the request buffer after reading"`
		Limit   int    `json:"limit,omitempty" jsonschema:"Maximum number of requests to return (default 50)"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "read_network_requests",
		Description: "Read captured network requests. Supports filtering by URL regex pattern.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input networkInput) (*mcp.CallToolResult, any, error) {
		params := map[string]any{
			"pattern": input.Pattern,
			"clear":   input.Clear,
			"limit":   input.Limit,
		}
		resp, err := s.callAction(ctx, "read_network", params)
		if err != nil {
			return errorResult(fmt.Sprintf("read network failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})

	// resize_window: resize the browser viewport.
	type resizeInput struct {
		Width  int `json:"width" jsonschema:"Viewport width in pixels"`
		Height int `json:"height" jsonschema:"Viewport height in pixels"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "resize_window",
		Description: "Resize the browser viewport to the given dimensions.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input resizeInput) (*mcp.CallToolResult, any, error) {
		if input.Width <= 0 || input.Height <= 0 {
			return errorResult("width and height must be positive"), nil, nil
		}
		if _, err := s.callAction(ctx, "resize_window", map[string]any{"width": input.Width, "height": input.Height}); err != nil {
			return errorResult(fmt.Sprintf("resize failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Resized viewport to %dx%d", input.Width, input.Height)), nil, nil
	})
}

// tabInput names a tab for switch_tab and close_tab.
type tabInput struct {
	Index    int    `json:"index,omitempty" jsonschema:"Number of the tab, as list_tabs shows it in brackets (1 is the first tab)"`
	TargetID string `json:"target_id,omitempty" jsonschema:"Target ID of the tab, as list_tabs shows it after id:. Used instead of index when both are given"`
	TabID    string `json:"tab_id,omitempty" jsonschema:"The same as target_id"`
}

// actOnTab runs a tab action on the tab input names. what names the action in
// errors, and done prefixes the target ID in the result.
func (s *Server) actOnTab(ctx context.Context, input tabInput, action, what, done string) (*mcp.CallToolResult, any, error) {
	targetID, err := s.resolveTab(ctx, input.Index, cmp.Or(input.TargetID, input.TabID))
	if err != nil {
		return errorResult(fmt.Sprintf("%s failed: %v", what, err)), nil, nil
	}
	if _, err := s.callAction(ctx, action, map[string]any{"target_id": targetID}); err != nil {
		return errorResult(fmt.Sprintf("%s failed: %v", what, err)), nil, nil
	}
	return textResult(done + targetID), nil, nil
}

// resolveTab returns targetID, or else the target ID of the index-th tab
// (1-based) that list_tabs shows.
func (s *Server) resolveTab(ctx context.Context, index int, targetID string) (string, error) {
	if targetID != "" {
		return targetID, nil
	}
	if index == 0 {
		return "", errors.New("index or target_id is required (see list_tabs)")
	}
	resp, err := s.callAction(ctx, "list_tabs", nil)
	if err != nil {
		return "", fmt.Errorf("listing tabs: %w", err)
	}
	if index < 1 || index > len(resp.Tabs) {
		return "", fmt.Errorf("index %d out of range: %d tab(s) open", index, len(resp.Tabs))
	}
	return resp.Tabs[index-1].TargetID, nil
}

// handleComputer runs a computer action along with any wait it was given:
// wait and screenshot wait for the page before answering, and the other actions
// act first and then wait for what they bring up.
func (s *Server) handleComputer(ctx context.Context, input computerInput) (*mcp.CallToolResult, any, error) {
	switch input.Action {
	case "wait":
		if input.WaitForSelector != "" || input.WaitForText != "" {
			if err := s.waitFor(ctx, input.waitSpec); err != nil {
				return errorResult(err.Error()), nil, nil
			}
			return textResult("Page shows " + describeWait(input.waitSpec)), nil, nil
		}
		d := min(time.Duration(input.Duration)*time.Millisecond, maxWaitTimeout)
		if d > 0 {
			if err := s.sleep(ctx, d); err != nil {
				return errorResult(fmt.Sprintf("wait failed: %v", err)), nil, nil
			}
		}
		return textResult("Waited"), nil, nil
	case "screenshot":
		if err := s.waitFor(ctx, input.waitSpec); err != nil {
			return errorResult(err.Error()), nil, nil
		}
		return s.runComputer(ctx, input)
	}
	res, out, err := s.runComputer(ctx, input)
	if res.IsError {
		return res, out, err
	}
	if waitErr := s.waitFor(ctx, input.waitSpec); waitErr != nil {
		text := res.Content[0].(*mcp.TextContent).Text
		return errorResult(fmt.Sprintf("%s, but %v", text, waitErr)), nil, nil
	}
	return res, out, err
}

// runComputer performs a computer action other than wait.
func (s *Server) runComputer(ctx context.Context, input computerInput) (*mcp.CallToolResult, any, error) {
	// Resolve coordinates from ref if provided.
	x, y := input.X, input.Y
	if len(input.Coordinate) == 2 {
		x, y = input.Coordinate[0], input.Coordinate[1]
	}
	if input.Ref > 0 {
		if int(input.Ref) > len(s.refs) {
			return errorResult(fmt.Sprintf("ref %d out of range (1-%d), call find_elements first", input.Ref, len(s.refs))), nil, nil
		}
		if input.Action != "scroll_to" {
			var err error
			if x, y, err = s.refPoint(ctx, int(input.Ref)); err != nil {
				return errorResult(err.Error()), nil, nil
			}
		}
	}

	btn := input.Button
	if btn == "" {
		btn = "left"
	}

	switch input.Action {
	case "click", "left_click":
		if _, err := s.callAction(ctx, "mouse_click", map[string]any{"x": x, "y": y, "button": btn, "click_count": 1}); err != nil {
			return errorResult(fmt.Sprintf("click failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Clicked at (%.0f, %.0f)", x, y)), nil, nil

	case "double_click":
		if _, err := s.callAction(ctx, "mouse_click", map[string]any{"x": x, "y": y, "button": btn, "click_count": 2}); err != nil {
			return errorResult(fmt.Sprintf("double click failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Double-clicked at (%.0f, %.0f)", x, y)), nil, nil

	case "triple_click":
		if _, err := s.callAction(ctx, "mouse_click", map[string]any{"x": x, "y": y, "button": btn, "click_count": 3}); err != nil {
			return errorResult(fmt.Sprintf("triple click failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Triple-clicked at (%.0f, %.0f)", x, y)), nil, nil

	case "type":
		if input.Text == "" {
			return errorResult("text is required for type action"), nil, nil
		}
		if _, err := s.callAction(ctx, "type_text", map[string]any{"text": input.Text}); err != nil {
			return errorResult(fmt.Sprintf("type failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Typed %q", input.Text)), nil, nil

	case "key":
		if input.Text == "" {
			return errorResult("text is required for key action (key name)"), nil, nil
		}
		if _, err := s.callAction(ctx, "key_press", map[string]any{"key": input.Text}); err != nil {
			return errorResult(fmt.Sprintf("key failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Pressed key %q", input.Text)), nil, nil

	case "scroll":
		dx, dy := input.DeltaX, input.DeltaY
		if dx == 0 && dy == 0 {
			var err error
			if dx, dy, err = scrollDeltas(input.Direction, float64(input.Amount)); err != nil {
				return errorResult(err.Error()), nil, nil
			}
		}
		if _, err := s.callAction(ctx, "mouse_scroll", map[string]any{"x": x, "y": y, "delta_x": dx, "delta_y": dy}); err != nil {
			return errorResult(fmt.Sprintf("scroll failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Scrolled at (%.0f, %.0f)", x, y)), nil, nil

	case "right_click":
		if _, err := s.callAction(ctx, "mouse_click", map[string]any{"x": x, "y": y, "button": "right", "click_count": 1}); err != nil {
			return errorResult(fmt.Sprintf("right click failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Right-clicked at (%.0f, %.0f)", x, y)), nil, nil

	case "move", "hover":
		if _, err := s.callAction(ctx, "mouse_move", map[string]any{"x": x, "y": y}); err != nil {
			return errorResult(fmt.Sprintf("move failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Moved to (%.0f, %.0f)", x, y)), nil, nil

	case "screenshot":
		return s.screenshotResult(ctx, input.FullPage)

	case "left_click_drag":
		// Move to start position first so Chrome knows cursor location before press.
		if _, err := s.callAction(ctx, "mouse_move", map[string]any{"x": input.StartX, "y": input.StartY}); err != nil {
			return errorResult(fmt.Sprintf("move to start failed: %v", err)), nil, nil
		}
		if _, err := s.callAction(ctx, "mouse_down", map[string]any{"x": input.StartX, "y": input.StartY, "button": "left"}); err != nil {
			return errorResult(fmt.Sprintf("mouse down failed: %v", err)), nil, nil
		}
		if _, err := s.callAction(ctx, "mouse_move", map[string]any{"x": x, "y": y, "buttons": 1.0}); err != nil {
			return errorResult(fmt.Sprintf("drag move failed: %v", err)), nil, nil
		}
		if _, err := s.callAction(ctx, "mouse_up", map[string]any{"x": x, "y": y, "button": "left"}); err != nil {
			return errorResult(fmt.Sprintf("mouse up failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Dragged from (%.0f, %.0f) to (%.0f, %.0f)", input.StartX, input.StartY, x, y)), nil, nil

	case "scroll_to":
		if input.Ref < 1 || int(input.Ref) > len(s.refs) {
			return errorResult(fmt.Sprintf("ref %d out of range (1-%d)", input.Ref, len(s.refs))), nil, nil
		}
		ref := s.refs[input.Ref-1]
		// Refs from the in-page scan carry no backend node id — the scan
		// never asks Chrome to name the nodes it found, which is most of
		// why it is cheap. Their rect is viewport-relative, so scrolling
		// by the difference puts the element on screen.
		if ref.BackendDOMNodeID == 0 {
			if _, _, err := s.refPoint(ctx, int(input.Ref)); err != nil {
				return errorResult(fmt.Sprintf("scroll_to failed: %v", err)), nil, nil
			}
		} else if _, err := s.callAction(ctx, "scroll_into_view", map[string]any{"backend_node_id": ref.BackendDOMNodeID}); err != nil {
			return errorResult(fmt.Sprintf("scroll_to failed: %v", err)), nil, nil
		}
		return textResult(fmt.Sprintf("Scrolled ref %d (%s: %s) into view", input.Ref, ref.Role, ref.Name)), nil, nil

	default:
		return errorResult(fmt.Sprintf("unknown action: %s", input.Action)), nil, nil
	}
}

// wheelNotch is how far one notch of amount scrolls, in CSS pixels.
const wheelNotch = 100

// scrollDeltas turns a direction and a number of wheel notches into scroll
// deltas. Without a direction it scrolls down, and without an amount 3 notches.
func scrollDeltas(direction string, amount float64) (dx, dy float64, err error) {
	if amount == 0 {
		amount = 3
	}
	d := amount * wheelNotch
	switch direction {
	case "", "down":
		return 0, d, nil
	case "up":
		return 0, -d, nil
	case "right":
		return d, 0, nil
	case "left":
		return -d, 0, nil
	}
	return 0, 0, fmt.Errorf("unknown scroll direction %q: use up, down, left or right", direction)
}

// handleFindElements lists the page's element refs, narrowed to those holding
// every word of query when there is one and any do.
func (s *Server) handleFindElements(ctx context.Context, query string) (*mcp.CallToolResult, any, error) {
	resp, err := s.callAction(ctx, "get_element_refs", nil)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to get element refs: %v", err)), nil, nil
	}
	s.refs = resp.ElementRefs

	var b strings.Builder
	if info, _ := s.callAction(ctx, "get_page_info", nil); info != nil && info.PageInfo != nil {
		fmt.Fprintf(&b, "Page: %s — %s\n\n", info.PageInfo.URL, info.PageInfo.Title)
	}
	if len(s.refs) == 0 {
		b.WriteString("No interactive elements found.")
		return textResult(b.String()), nil, nil
	}

	shown := s.refs
	if strings.TrimSpace(query) != "" {
		if matches := matchRefs(s.refs, query); len(matches) > 0 {
			shown = matches
			fmt.Fprintf(&b, "%d of %d elements match %q:\n", len(matches), len(s.refs), query)
		} else {
			fmt.Fprintf(&b, "No element contains every word of %q. All %d elements:\n", query, len(s.refs))
		}
	}
	for _, ref := range shown {
		fmt.Fprintf(&b, "[%s] %s: %s", ref.RefID, ref.Role, ref.Name)
		if ref.Value != "" {
			fmt.Fprintf(&b, " (value: %s)", ref.Value)
		}
		b.WriteString("\n")
	}
	return textResult(b.String()), nil, nil
}

// screenshotResult takes a screenshot for an inline answer: the viewport, or
// the whole page down to inlineFullPageHeight, saying so when it's cut there.
func (s *Server) screenshotResult(ctx context.Context, fullPage bool) (*mcp.CallToolResult, any, error) {
	maxHeight := 0
	if fullPage {
		maxHeight = inlineFullPageHeight
	}
	data, pageHeight, err := s.captureScreenshot(ctx, maxHeight)
	if err != nil {
		return errorResult(err.Error()), nil, nil
	}
	res := imageResult(data)
	if note := cutNote(pageHeight, maxHeight); note != "" {
		text := strings.TrimPrefix(note, "; ") + fmt.Sprintf("; save_screenshot with full_page goes down to %d px", savedFullPageHeight)
		res.Content = append(res.Content, &mcp.TextContent{Text: text})
	}
	return res, nil, nil
}

// cutNote says a full-page screenshot stopped short of the page, if it did.
func cutNote(pageHeight, maxHeight int) string {
	if pageHeight <= maxHeight {
		return ""
	}
	return fmt.Sprintf("; the page is %d px tall, the screenshot shows its top %d px", pageHeight, maxHeight)
}

// captureScreenshot takes a screenshot via the action backend and returns the
// raw PNG bytes: the viewport when maxHeight is 0, else the whole page down to
// maxHeight, with the page's height. When the host returns a file path it
// reads (and removes) the file directly, avoiding base64 over HTTP; otherwise
// it decodes the inline base64. Error messages are kept stable — callers
// surface them verbatim.
func (s *Server) captureScreenshot(ctx context.Context, maxHeight int) ([]byte, int, error) {
	var params map[string]any
	if maxHeight > 0 {
		params = map[string]any{"full_page": true, "max_height": float64(maxHeight)}
	}
	resp, err := s.callAction(ctx, "screenshot", params)
	if err != nil {
		return nil, 0, fmt.Errorf("screenshot failed: %v", err)
	}
	if resp.ScreenshotPath != "" {
		data, readErr := os.ReadFile(resp.ScreenshotPath)
		if readErr != nil {
			return nil, 0, fmt.Errorf("reading screenshot file: %v", readErr)
		}
		os.Remove(resp.ScreenshotPath) //nolint:errcheck
		return data, resp.PageHeight, nil
	}
	data, err := base64.StdEncoding.DecodeString(resp.Image)
	if err != nil {
		return nil, 0, fmt.Errorf("screenshot decode failed: %v", err)
	}
	return data, resp.PageHeight, nil
}

// registerDownloadTools adds the tools that read the downloads dir the daemon
// shares with the agent container. Only the daemon-backed server has one.
func (s *Server) registerDownloadTools() {
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "list_downloads",
		Description: "List the files the browser has downloaded, with their full paths, which you can read directly. Downloads are on by default: clicking a download link saves the file there. A file still downloading is marked as such; call again until it is done.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		resp, err := s.callAction(ctx, "list_downloads", nil)
		if err != nil {
			return errorResult(fmt.Sprintf("list downloads failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}
}

func errorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: msg},
		},
	}
}

func imageResult(data []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.ImageContent{
				Data:     data,
				MIMEType: "image/png",
			},
		},
	}
}

// registerDialogTools adds handle_dialog. Only a session that was watching a
// tab when its dialog opened can answer it, and the daemon keeps that session;
// the standalone server attaches anew for every call, so it never can.
func (s *Server) registerDialogTools() {
	type handleDialogInput struct {
		Accept     bool   `json:"accept" jsonschema:"true presses OK, false presses Cancel"`
		PromptText string `json:"prompt_text,omitempty" jsonschema:"The answer to type into a prompt dialog before accepting it"`
	}
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name: "handle_dialog",
		Description: "Answer the JavaScript dialog (confirm, prompt or beforeunload) blocking the active tab. " +
			"While one is open the page is frozen and other page tools fail with its message. Alerts are accepted on their own.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input handleDialogInput) (*mcp.CallToolResult, any, error) {
		resp, err := s.callAction(ctx, "handle_dialog", map[string]any{"accept": input.Accept, "prompt_text": input.PromptText})
		if err != nil {
			return errorResult(fmt.Sprintf("handle dialog failed: %v", err)), nil, nil
		}
		return textResult(resp.Result), nil, nil
	})
}
