package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/radutopala/loop/internal/browser"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/osutil"
)

// errDevToolsOff explains how the DevTools tools are turned on.
const errDevToolsOff = `the DevTools tools are off for this project: the user can set "browser": {"devtools": true} in Loop's config`

// maxResponseBody is how much of a response body network_log returns.
const maxResponseBody = 100_000

// devToolsHandler runs one DevTools action against the active tab.
type devToolsHandler func(s *browserService, ctx context.Context, d *browser.DevTools, tab string, req browserActionRequest) (string, error)

// devToolsActions are the actions that need browser.devtools.
var devToolsActions = map[string]devToolsHandler{
	"get_cookies": (*browserService).devToolsGetCookies,
	"set_cookies": (*browserService).devToolsSetCookies,
	"network_log": (*browserService).devToolsNetworkLog,
	"net_export":  (*browserService).devToolsNetExport,
	"cdp_send":    (*browserService).devToolsSend,
	"cdp_events":  (*browserService).devToolsEvents,
	"storage":     (*browserService).devToolsStorage,
}

// devToolsPages are the chrome:// pages navigate opens when browser.devtools
// is on.
var devToolsPages = []string{"net-export", "net-internals", "inspect"}

// devToolsHandlerFor returns the handler of an action that needs
// browser.devtools, or nil for any other action.
func devToolsHandlerFor(req browserActionRequest) devToolsHandler {
	if req.Action == "navigate" {
		if u, err := url.Parse(paramStr(req.Params, "url")); err == nil && u.Scheme == "chrome" && slices.Contains(devToolsPages, u.Host) {
			return (*browserService).devToolsNavigate
		}
		return nil
	}
	return devToolsActions[req.Action]
}

// devToolsEnabled reports whether browser.devtools is on for a channel.
func (s *browserService) devToolsEnabled(ctx context.Context, channelID string) bool {
	bc, ok := s.channelBrowserConfig(ctx, channelID)
	return ok && bc.DevTools
}

// runDevTools runs a DevTools action once the browser is up.
func (s *browserService) runDevTools(req browserActionRequest, handler devToolsHandler) browserActionResponse {
	// Detached from the request, as dispatchBrowserAction is.
	ctx := context.Background()
	mgr := s.getActiveCDPManager(req.ChannelID)
	if mgr == nil {
		return browserActionResponse{Error: "the browser isn't running"}
	}
	d, err := mgr.DevTools(ctx)
	if err != nil {
		return browserActionResponse{Error: err.Error()}
	}
	tab := mgr.ActiveTargetID()
	result, err := handler(s, ctx, d, tab, req)
	if err != nil {
		return browserActionResponse{Error: err.Error()}
	}
	if req.Action == "navigate" {
		mgr.NotifyTargetSwitch(tab)
	}
	return browserActionResponse{Result: result}
}

func (s *browserService) devToolsNavigate(ctx context.Context, d *browser.DevTools, tab string, req browserActionRequest) (string, error) {
	page := paramStr(req.Params, "url")
	if err := d.Navigate(ctx, tab, page); err != nil {
		return "", err
	}
	return "Navigated to " + page, nil
}

func (s *browserService) devToolsGetCookies(ctx context.Context, d *browser.DevTools, tab string, req browserActionRequest) (string, error) {
	cookies, err := d.Cookies(ctx, tab, browser.CookieFilter{
		URL:    paramStr(req.Params, "url"),
		Domain: paramStr(req.Params, "domain"),
		Name:   paramStr(req.Params, "name"),
	})
	if err != nil {
		return "", err
	}
	if len(cookies) == 0 {
		return "No cookies match", nil
	}
	type cookie struct {
		browser.CookieInfo
		ExpiresAt string `json:"expiresAt,omitempty"`
	}
	out := make([]cookie, len(cookies))
	for i, c := range cookies {
		out[i].CookieInfo = c
		if c.Expires > 0 {
			out[i].ExpiresAt = time.Unix(int64(c.Expires), 0).UTC().Format(time.RFC3339)
		}
	}
	return indentJSON(out), nil
}

func (s *browserService) devToolsSetCookies(ctx context.Context, d *browser.DevTools, _ string, req browserActionRequest) (string, error) {
	cookies, _ := req.Params["cookies"].([]any)
	if len(cookies) == 0 {
		return "", errors.New("cookies is required")
	}
	if err := d.SetRawCookies(ctx, cookies); err != nil {
		return "", err
	}
	return fmt.Sprintf("Set %d cookie(s)", len(cookies)), nil
}

func (s *browserService) devToolsNetworkLog(ctx context.Context, d *browser.DevTools, _ string, req browserActionRequest) (string, error) {
	switch op := paramStr(req.Params, "op"); op {
	case "start":
		if err := d.StartNetworkLog(ctx); err != nil {
			return "", err
		}
		return "Recording requests from every tab, frame and worker. Load the page, then read the log.", nil
	case "stop":
		if err := d.StopNetworkLog(ctx); err != nil {
			return "", err
		}
		return "Stopped recording. The log can still be read; response bodies can't.", nil
	case "read":
		entries, err := d.ReadNetworkLog(paramStr(req.Params, "url_pattern"), paramStr(req.Params, "header_pattern"),
			cmp.Or(paramInt(req.Params, "limit"), 20), paramBool(req.Params, "clear"))
		if err != nil {
			return "", err
		}
		return formatNetworkLog(entries), nil
	case "body":
		body, err := d.ResponseBody(ctx, paramInt(req.Params, "id"))
		if err != nil {
			return "", err
		}
		return formatBody(body), nil
	default:
		return "", fmt.Errorf("unknown op %q: use start, read, body or stop", op)
	}
}

// formatNetworkLog prints requests with their headers, the way curl -v does:
// ">" for what was sent, "<" for what came back.
func formatNetworkLog(entries []browser.NetworkEntry) string {
	if len(entries) == 0 {
		return "No requests match"
	}
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "#%d [%s] %s %s (%s from %s)", e.ID, e.Time.Format("15:04:05.000"),
			cmp.Or(e.Method, "?"), cmp.Or(e.URL, "(started before the log)"), cmp.Or(e.Type, "Other"), e.Source)
		switch {
		case e.Error != "":
			fmt.Fprintf(&b, " failed: %s", e.Error)
		case e.Status == 0:
			b.WriteString(" no response yet")
		}
		b.WriteByte('\n')
		writeHeaders(&b, ">", e.RequestHeaders)
		if e.Status != 0 {
			fmt.Fprintf(&b, "  < %s\n", strings.TrimSpace(fmt.Sprintf("%d %s", e.Status, e.StatusText)))
		}
		writeHeaders(&b, "<", e.ResponseHeaders)
	}
	return b.String()
}

func writeHeaders(b *strings.Builder, mark string, headers map[string]string) {
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		// Chrome joins a repeated header, such as Set-Cookie, with newlines.
		for value := range strings.SplitSeq(headers[name], "\n") {
			fmt.Fprintf(b, "  %s %s: %s\n", mark, name, value)
		}
	}
}

// formatBody returns a response body as text, cut to maxResponseBody.
func formatBody(body []byte) string {
	if len(body) == 0 {
		return "(empty body)"
	}
	if !utf8.Valid(body) {
		return fmt.Sprintf("(binary body, %d bytes)", len(body))
	}
	if len(body) > maxResponseBody {
		return strings.ToValidUTF8(string(body[:maxResponseBody]), "") + fmt.Sprintf("\n... (cut, %d bytes in all)", len(body))
	}
	return string(body)
}

func (s *browserService) devToolsNetExport(ctx context.Context, d *browser.DevTools, _ string, req browserActionRequest) (string, error) {
	switch op := paramStr(req.Params, "op"); op {
	case "start":
		if err := d.StartNetTrace(ctx); err != nil {
			return "", err
		}
		return "Recording Chrome's NetLog. Reproduce the problem, then stop it to get the file.", nil
	case "stop":
		data, events, err := d.StopNetTrace(ctx)
		if err != nil {
			return "", err
		}
		path, err := s.saveToDownloads(req.ChannelID, fmt.Sprintf("netlog-%s.json", time.Now().Format("20060102-150405.000")), data)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Saved %d NetLog events to %s", events, path), nil
	default:
		return "", fmt.Errorf("unknown op %q: use start or stop", op)
	}
}

// saveToDownloads writes a file into the channel's downloads dir, which the
// agent can read at the same path.
func (s *browserService) saveToDownloads(channelID, name string, data []byte) (string, error) {
	if s.loopDir == "" || container.SanitizeName(channelID) == "" {
		return "", errors.New("this browser has no downloads dir to save to")
	}
	dir := container.DownloadsDir(s.loopDir, channelID)
	// The agent can write to its dir, so it may have put a link there.
	root, err := osutil.OpenRootIn(filepath.Join(s.loopDir, "downloads"), dir)
	if err != nil {
		return "", fmt.Errorf("opening the downloads dir: %w", err)
	}
	defer root.Close()
	if err := root.WriteFile(name, data, 0o644); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func (s *browserService) devToolsSend(ctx context.Context, d *browser.DevTools, tab string, req browserActionRequest) (string, error) {
	method := paramStr(req.Params, "method")
	if method == "" {
		return "", errors.New("method is required")
	}
	params, _ := req.Params["params"].(map[string]any)
	if s.carriesOwnerToken(paramStr(params, "url")) {
		return "", errors.New(errOwnerLink)
	}
	target := cmp.Or(paramStr(req.Params, "target"), tab)
	if target == "browser" {
		target = ""
	}
	var result json.RawMessage
	if err := d.Send(ctx, target, method, params, &result); err != nil {
		return "", err
	}
	return string(result), nil
}

func (s *browserService) devToolsEvents(_ context.Context, d *browser.DevTools, _ string, req browserActionRequest) (string, error) {
	events, err := d.ReadEvents(paramStr(req.Params, "pattern"), cmp.Or(paramInt(req.Params, "limit"), 50), paramBool(req.Params, "clear"))
	if err != nil {
		return "", err
	}
	if len(events) == 0 {
		return "No events. Enable a domain with cdp_send first, such as Page.enable.", nil
	}
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "[%s] %s %s\n", e.Time.Format("15:04:05.000"), e.Method, e.Params)
	}
	return b.String(), nil
}

func (s *browserService) devToolsStorage(ctx context.Context, d *browser.DevTools, tab string, req browserActionRequest) (string, error) {
	origin := paramStr(req.Params, "origin")
	if origin == "" {
		var err error
		if origin, err = d.Origin(ctx, tab); err != nil {
			return "", err
		}
	}
	var result string
	var err error
	switch area := paramStr(req.Params, "area"); area {
	case "local", "session":
		result, err = webStorage(ctx, d, tab, browser.WebStorage{Origin: origin, Local: area == "local"}, req.Params)
	case "indexeddb":
		result, err = indexedDB(ctx, d, tab, origin, req.Params)
	default:
		return "", fmt.Errorf("unknown area %q: use local, session or indexeddb", area)
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "frame") {
		// Chrome answers "Frame not found" or "No document for given frame
		// found", which says little about the fix.
		err = fmt.Errorf("%w (is %s open in the active tab?)", err, origin)
	}
	return result, err
}

// webStorage reads or changes localStorage or sessionStorage.
func webStorage(ctx context.Context, d *browser.DevTools, tab string, w browser.WebStorage, params map[string]any) (string, error) {
	op, key := paramStr(params, "op"), paramStr(params, "key")
	if key == "" && (op == "set" || op == "remove") {
		return "", errors.New("key is required")
	}
	switch op {
	case "get":
		items, err := d.StorageItems(ctx, tab, w)
		if err != nil {
			return "", err
		}
		if key == "" {
			return indentJSON(items), nil
		}
		value, ok := items[key]
		if !ok {
			return "", fmt.Errorf("no key %q", key)
		}
		return value, nil
	case "set":
		return "Set " + key, d.SetStorageItem(ctx, tab, w, key, paramStr(params, "value"))
	case "remove":
		return "Removed " + key, d.RemoveStorageItem(ctx, tab, w, key)
	case "clear":
		return "Cleared", d.ClearStorage(ctx, tab, w)
	}
	return "", fmt.Errorf("unknown op %q: use get, set, remove or clear", op)
}

// indexedDB lists databases, reads an object store or empties one.
func indexedDB(ctx context.Context, d *browser.DevTools, tab, origin string, params map[string]any) (string, error) {
	op, database, store := paramStr(params, "op"), paramStr(params, "database"), paramStr(params, "store")
	if op == "get" && database == "" && store == "" {
		dbs, err := d.IndexedDatabases(ctx, tab, origin)
		if err != nil {
			return "", err
		}
		if len(dbs) == 0 {
			return "No databases", nil
		}
		return indentJSON(dbs), nil
	}
	if op != "get" && op != "clear" {
		return "", fmt.Errorf("unknown op %q: indexeddb has get and clear; write records with evaluate", op)
	}
	if database == "" || store == "" {
		return "", errors.New("database and store are required")
	}
	if op == "clear" {
		return "Cleared", d.ClearIndexedStore(ctx, tab, origin, database, store)
	}
	records, more, err := d.IndexedRecords(ctx, tab, origin, database, store, paramInt(params, "skip"), cmp.Or(paramInt(params, "limit"), 50))
	if err != nil {
		return "", err
	}
	return indentJSON(map[string]any{"records": records, "has_more": more}), nil
}

// indentJSON prints plain data as JSON, leaving &, < and > as they are: they
// are part of the values.
func indentJSON(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return b.String()
}
