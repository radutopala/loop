package mcpbrowser

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getCookiesInput struct {
	URL    string `json:"url,omitempty" jsonschema:"Only cookies a request to this URL would carry"`
	Domain string `json:"domain,omitempty" jsonschema:"Only cookies of this domain and its subdomains"`
	Name   string `json:"name,omitempty" jsonschema:"Only the cookie with this name"`
}

type cookieInput struct {
	Name         string         `json:"name"`
	Value        string         `json:"value"`
	URL          string         `json:"url,omitempty" jsonschema:"Sets domain, path and scheme from a URL; give this or domain"`
	Domain       string         `json:"domain,omitempty"`
	Path         string         `json:"path,omitempty"`
	Expires      float64        `json:"expires,omitempty" jsonschema:"Unix seconds; leave out for a session cookie"`
	HTTPOnly     bool           `json:"httpOnly,omitempty"`
	Secure       bool           `json:"secure,omitempty"`
	SameSite     string         `json:"sameSite,omitempty" jsonschema:"Strict, Lax or None"`
	PartitionKey map[string]any `json:"partitionKey,omitempty" jsonschema:"As get_cookies returns it: topLevelSite and hasCrossSiteAncestor"`
}

type setCookiesInput struct {
	Cookies []cookieInput `json:"cookies" jsonschema:"The cookies to set; one with the same name, domain and path is replaced"`
}

type networkLogInput struct {
	Op            string `json:"op" jsonschema:"start, read, body or stop"`
	URLPattern    string `json:"url_pattern,omitempty" jsonschema:"read: regex the URL must match"`
	HeaderPattern string `json:"header_pattern,omitempty" jsonschema:"read: regex a request or response header must match, written as name: value (e.g. ^set-cookie:)"`
	Limit         int    `json:"limit,omitempty" jsonschema:"read: newest requests to return (default 20)"`
	Clear         bool   `json:"clear,omitempty" jsonschema:"read: forget the recorded requests afterwards"`
	ID            int    `json:"id,omitempty" jsonschema:"body: the number read shows after #"`
}

type netExportInput struct {
	Op string `json:"op" jsonschema:"start or stop"`
}

type cdpSendInput struct {
	Method string         `json:"method" jsonschema:"CDP method, e.g. Network.getCookies"`
	Params map[string]any `json:"params,omitempty" jsonschema:"The method's parameters"`
	Target string         `json:"target,omitempty" jsonschema:"The active tab when left out; 'browser' for browser-wide methods; or a target ID"`
}

type cdpEventsInput struct {
	Pattern string `json:"pattern,omitempty" jsonschema:"Regex the event's method or params must match"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Newest events to return (default 50)"`
	Clear   bool   `json:"clear,omitempty" jsonschema:"Forget the kept events afterwards"`
}

type storageInput struct {
	Area     string `json:"area" jsonschema:"local, session or indexeddb"`
	Op       string `json:"op" jsonschema:"get, set, remove or clear; indexeddb has get and clear"`
	Origin   string `json:"origin,omitempty" jsonschema:"e.g. https://example.com; the active tab's when left out"`
	Key      string `json:"key,omitempty" jsonschema:"local, session: the key; get without it returns every item"`
	Value    string `json:"value,omitempty" jsonschema:"local, session: the value to set"`
	Database string `json:"database,omitempty" jsonschema:"indexeddb: the database; get without database and store lists them all"`
	Store    string `json:"store,omitempty" jsonschema:"indexeddb: the object store"`
	Skip     int    `json:"skip,omitempty" jsonschema:"indexeddb: records to skip"`
	Limit    int    `json:"limit,omitempty" jsonschema:"indexeddb: records to return (default 50)"`
}

// EnableDevTools adds the tools that read past the page. The daemon runs them
// only when browser.devtools is on for the channel.
func (s *Server) EnableDevTools() {
	addDevTool[getCookiesInput](s, "get_cookies",
		"Read the browser's cookies, HttpOnly ones included: value, domain, path, expiry, flags and partition key. "+
			"The values are secrets: don't repeat them in messages or files.")
	addDevTool[setCookiesInput](s, "set_cookies",
		"Set cookies in the browser. To delete one, use cdp_send with Network.deleteCookies.")
	addDevTool[networkLogInput](s, "network_log",
		"Record requests with the headers that really went over the wire, Set-Cookie and Cookie included, from every tab, frame and service worker. "+
			"op=start before loading the page, op=read to list requests, op=body for one response's body, op=stop when done. "+
			"The first request of a tab opened straight on a URL can be missed: open about:blank, then navigate. "+
			"Headers hold secrets: don't repeat them in messages or files.")
	addDevTool[netExportInput](s, "net_export",
		"Record Chrome's NetLog, the events of its network stack, which also covers requests the browser makes for itself. "+
			"op=start, reproduce the problem, op=stop: the file's path is returned, in Chrome's trace format ({traceEvents: [...]}), "+
			"which chrome://net-export's viewer doesn't open. Cookie values are left out of it, but "+
			"URLs and custom headers are kept, and can hold tokens: treat the file as a secret, and don't share it.")
	addDevTool[cdpSendInput](s, "cdp_send",
		"Send a raw Chrome DevTools Protocol command and return its result. It runs on a session kept for these tools, "+
			"so a domain you enable stays enabled, and its events can be read with cdp_events.")
	addDevTool[cdpEventsInput](s, "cdp_events",
		"Read the events of the domains enabled with cdp_send (e.g. Network.enable, Page.enable), oldest first. The last 1000 are kept.")
	addDevTool[storageInput](s, "storage",
		"Read or change a site's localStorage, sessionStorage or IndexedDB. The site has to be open in the active tab, as the page or a frame. "+
			"To write IndexedDB records, use evaluate, which awaits promises.")
}

// addDevTool registers a tool that passes its input to the daemon action of
// the same name.
func addDevTool[In any](s *Server, name, description string) {
	mcp.AddTool(s.mcpServer, &mcp.Tool{Name: name, Description: description},
		func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
			resp, err := s.callAction(ctx, name, toParams(input))
			if err != nil {
				return errorResult(fmt.Sprintf("%s failed: %v", name, err)), nil, nil
			}
			return textResult(resp.Result), nil, nil
		})
}

// toParams turns a tool's input into action params, under its JSON names.
func toParams(input any) map[string]any {
	data, _ := json.Marshal(input) // plain data always encodes
	params := map[string]any{}
	_ = json.Unmarshal(data, &params)
	return params
}
