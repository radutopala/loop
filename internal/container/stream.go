// stream.go holds the stream-JSON parsing helpers for Claude's output format.
package container

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/radutopala/loop/internal/agent"
)

// claudeResponse represents a stream-json event from claude --output-format stream-json.
// The final event has Type "result" and contains the response.
type claudeResponse struct {
	Type       string `json:"type"`
	Result     string `json:"result"`
	SessionID  string `json:"session_id"`
	IsError    bool   `json:"is_error"`
	DurationMs int    `json:"duration_ms"`
	NumTurns   int    `json:"num_turns"`
	StopReason string `json:"stop_reason"`
	// Subtype and Errors describe an error result that has no Result text
	// (e.g. "error_during_execution").
	Subtype string   `json:"subtype"`
	Errors  []string `json:"errors"`
	// Origin is set on a result the CLI emits by itself rather than in
	// answer to a turn, e.g. {"kind":"task-notification"}.
	Origin struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Model  string `json:"-"` // set by scanStreamJSON from assistant events
	Output string `json:"-"` // set by scanStreamJSON: the non-JSON output tail
}

// flush reports whether the result is an empty one a resumed process emits
// by itself while it drains a pending background-task notification. It
// answers no turn. A result of that origin that did run turns carries the
// answer of the turn it ended, so it isn't one.
func (r *claudeResponse) flush() bool {
	return r.Origin.Kind != "" && r.NumTurns == 0
}

// errorText is what an error result says went wrong. Result is empty for
// some error subtypes, and a blank "claude returned error: " would hide why
// the run failed.
func (r *claudeResponse) errorText() string {
	if r.Result != "" {
		return r.Result
	}
	parts := []string{}
	if r.Subtype != "" {
		parts = append(parts, r.Subtype)
	}
	parts = append(parts, r.Errors...)
	if r.Output != "" {
		parts = append(parts, "last output:\n"+r.Output)
	}
	if len(parts) == 0 {
		return "no error details"
	}
	return strings.Join(parts, "; ")
}

// assistantContentBlock is a single content block within an assistant message.
// A block is one of: "text" (Text), "thinking" (Thinking), or "tool_use"
// (ID + Name + Input). Other fields are zero on a given block.
type assistantContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`     // text blocks
	Thinking string          `json:"thinking"` // thinking blocks
	ID       string          `json:"id"`       // tool_use id
	Name     string          `json:"name"`     // tool_use name
	Input    json.RawMessage `json:"input"`    // tool_use input
}

// assistantMessage represents an "assistant" event from Claude's stream-json output.
// Each assistant turn contains a message with content blocks.
type assistantMessage struct {
	Type string `json:"type"`
	// UUID is the event's transcript entry uuid and SessionID the session
	// it was written to; ParentToolUseID is set on a subagent's events,
	// which live in the subagent's own transcript.
	UUID            string `json:"uuid"`
	SessionID       string `json:"session_id"`
	ParentToolUseID string `json:"parent_tool_use_id"`
	Message         struct {
		Model   string                  `json:"model"`
		Content []assistantContentBlock `json:"content"`
	} `json:"message"`
}

// systemEvent represents a "system" event from Claude's stream-json output.
type systemEvent struct {
	Type            string `json:"type"`
	Subtype         string `json:"subtype"`
	SessionID       string `json:"session_id"`
	Description     string `json:"description"`
	Status          string `json:"status"`
	EstimatedTokens int    `json:"estimated_tokens"`
	Summary         string `json:"summary"`
	// api_retry fields: the CLI is backing off on an upstream API error
	// (e.g. 529 overloaded) before retrying the request itself.
	Attempt      int    `json:"attempt"`
	MaxRetries   int    `json:"max_retries"`
	RetryDelayMs int    `json:"retry_delay_ms"`
	Error        string `json:"error"`
	ErrorStatus  int    `json:"error_status"`
	// background_tasks_changed: the tasks still running in the background.
	Tasks []backgroundTask `json:"tasks"`
	// task_started: the task and the tool call that started it.
	TaskID    string `json:"task_id"`
	ToolUseID string `json:"tool_use_id"`
}

// backgroundTask is one entry of a background_tasks_changed event.
type backgroundTask struct {
	TaskID      string `json:"task_id"`
	TaskType    string `json:"task_type"`
	Description string `json:"description"`
}

// extractText joins all text content blocks from an assistant message.
func (m *assistantMessage) extractText() string {
	var texts []string
	for _, c := range m.Message.Content {
		if c.Type == "text" && c.Text != "" {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// turnRef returns where the event sits in the session's transcript, or a
// zero TurnRef for a subagent's event, which isn't in the main chain.
func (m *assistantMessage) turnRef() agent.TurnRef {
	if m.ParentToolUseID != "" {
		return agent.TurnRef{}
	}
	return agent.TurnRef{SessionID: m.SessionID, UUID: m.UUID}
}

// extractThinking joins all thinking content blocks from an assistant message.
func (m *assistantMessage) extractThinking() string {
	var parts []string
	for _, c := range m.Message.Content {
		if c.Type == "thinking" && c.Thinking != "" {
			parts = append(parts, c.Thinking)
		}
	}
	return strings.Join(parts, "\n")
}

// ToolUse represents a tool invocation extracted from an assistant message.
type ToolUse struct {
	ID    string // per-block tool_use id, pairs with the matching tool_result
	Name  string
	Input string // short summary of the input
	Raw   string // the tool input JSON, verbatim
}

// extractToolUses returns tool_use content blocks from an assistant message.
// Input is a chat-facing summary and is lossy — SummarizeToolInput returns ""
// for any tool whose schema it doesn't know. Raw keeps the untouched JSON for
// callers that need to decode the arguments (see onToolUseRaw).
func (m *assistantMessage) extractToolUses() []ToolUse {
	var tools []ToolUse
	for _, c := range m.Message.Content {
		if c.Type == "tool_use" && c.Name != "" {
			summary := SummarizeToolInput(c.Name, c.Input)
			tools = append(tools, ToolUse{ID: c.ID, Name: c.Name, Input: summary, Raw: string(c.Input)})
		}
	}
	return tools
}

// toolInputSummaryMax caps the tool-input summary sent to the chat. It is a
// safety net against pathological inputs, not a display limit — the FE collapses
// long summaries to a one-line preview and expands them on click, so the full
// command must survive to the client (the old 120-char cap hid most of a
// multi-line Bash command even when expanded).
const toolInputSummaryMax = 2000

// SummarizeToolInput extracts a short description from tool input JSON.
func SummarizeToolInput(name string, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	switch name {
	case "Bash":
		if cmd, ok := m["command"].(string); ok {
			if len(cmd) > toolInputSummaryMax {
				cmd = cmd[:toolInputSummaryMax] + "..."
			}
			return cmd
		}
	case "Read":
		if fp, ok := m["file_path"].(string); ok {
			return fp
		}
	case "Edit":
		if fp, ok := m["file_path"].(string); ok {
			return fp
		}
	case "Write":
		if fp, ok := m["file_path"].(string); ok {
			return fp
		}
	case "Glob":
		if p, ok := m["pattern"].(string); ok {
			return p
		}
	case "Grep":
		if p, ok := m["pattern"].(string); ok {
			return p
		}
	case "Agent":
		if desc, ok := m["description"].(string); ok {
			return desc
		}
	case "AskUserQuestion", "ExitPlanMode", "TodoWrite", "TaskCreate", "TaskUpdate":
		return string(raw)
	case "mcp__loop__chat_component":
		// Its html/css/js can run to hundreds of KB and none of the fallback
		// keys match; the template and title say what's being shown.
		tmpl, _ := m["template"].(string)
		if tmpl == "" {
			action, _ := m["action"].(string)
			return action
		}
		if title, _ := m["title"].(string); title != "" {
			return tmpl + ": " + title
		}
		return tmpl
	case "mcp__loop__propose_learnings":
		// Its only top-level key is "proposals", which the fallback keys
		// miss; the titles say what's proposed.
		items, _ := m["proposals"].([]any)
		titles := make([]string, 0, len(items))
		for _, item := range items {
			if p, ok := item.(map[string]any); ok {
				if title, _ := p["title"].(string); title != "" {
					titles = append(titles, title)
				}
			}
		}
		return strings.Join(titles, "; ")
	}
	// For other tools, try common keys.
	for _, key := range []string{"description", "query", "prompt", "path", "url"} {
		if v, ok := m[key].(string); ok {
			if len(v) > toolInputSummaryMax {
				v = v[:toolInputSummaryMax] + "..."
			}
			return v
		}
	}
	return ""
}

// streamCallbacks holds optional callbacks for scanStreamJSON.
type streamCallbacks struct {
	onTurn    func(string, agent.TurnRef)
	onToolUse func(toolUseID, name, input string)
	// onToolUseRaw sees the same tool_use blocks as onToolUse but with the
	// input JSON verbatim rather than summarized, for callers that decode it.
	onToolUseRaw func(toolUseID, name, rawInput string)
	onActivity   func(activity, detail string)
	// onBackgroundTasks gets the tasks running in the background each time
	// that set changes.
	onBackgroundTasks func(tasks []agent.BackgroundTask)
	onThinking        func(text string)
	onToolResult      func(toolUseID, output string, isError bool, images []string)
	onSession         func(sessionID string)
	// onTurnStart is called when a turn starts (a "system" "init" event),
	// before any of the turn's other events.
	onTurnStart func()
	// onSystem gets every "system" event but a turn's "init", by subtype,
	// as the CLI wrote it.
	onSystem func(subtype string, line []byte)
	// onControlResponse gets each "control_response" event: the answer to
	// a control request written to the process's stdin, as the CLI wrote
	// it.
	onControlResponse func(requestID string, line []byte)
	// onPrompt gets the user message of a turn started from outside the
	// process's stdin, which the CLI replays with --replay-user-messages.
	onPrompt func(text string)
	// onInput gets the uuid of each line of the process's own stdin the
	// CLI replays with --replay-user-messages, which it does when it takes
	// the line in.
	onInput func(uuid string)
	// onSuggestion gets each prompt_suggestion: the next prompt the CLI
	// predicts, written after the turn's result.
	onSuggestion func(text string)
}

// any reports whether at least one callback is set. collectOutput uses it to
// pick between following the container's logs live and reading them once at
// exit — with nothing to deliver mid-run the cheaper batch read wins, and it
// drops the callbacks entirely. Every field must be listed: a callback left
// out here is silently never invoked for a request that sets only that one.
// A review request sets only onToolUseRaw, and that is exactly how the
// ReportFindings findings went missing.
func (cb streamCallbacks) any() bool {
	return cb.onTurn != nil || cb.onToolUse != nil || cb.onToolUseRaw != nil ||
		cb.onActivity != nil || cb.onBackgroundTasks != nil || cb.onThinking != nil ||
		cb.onToolResult != nil || cb.onSession != nil || cb.onTurnStart != nil ||
		cb.onSystem != nil || cb.onControlResponse != nil || cb.onPrompt != nil ||
		cb.onInput != nil || cb.onSuggestion != nil
}

// requestCallbacks are the stream callbacks req sets.
func requestCallbacks(req *agent.AgentRequest) streamCallbacks {
	return streamCallbacks{
		onTurn:            req.OnTurn,
		onToolUse:         req.OnToolUse,
		onToolUseRaw:      req.OnToolUseRaw,
		onActivity:        req.OnActivity,
		onBackgroundTasks: req.OnBackgroundTasks,
		onThinking:        req.OnThinking,
		onToolResult:      req.OnToolResult,
		onSession:         req.OnSession,
		onSuggestion:      req.OnSuggestion,
	}
}

// userEventMaxBytes caps the size of "user" stream-json lines we will fully
// read. Above this we drain the line (without buffering it), so one runaway
// result can't exhaust memory. It leaves room for screenshots, which take
// several MB and reach the chat with the rest of the result.
const userEventMaxBytes = 32 * 1024 * 1024

// toolResultMaxInline caps the live tool_result output we forward over SSE
// and persist via OnToolResult. Anything above is truncated at this boundary;
// /timeline re-applies the same cap defensively when serving the row.
const toolResultMaxInline = 8 * 1024

// scannerBufInit is the initial reader buffer capacity.
const scannerBufInit = 64 * 1024

// userMessage represents a "user" event from Claude's stream-json output, used
// only to surface tool_result blocks live. The Message.Content is polymorphic:
// each block's Content is either a plain string OR an array of {type, text|image}
// blocks; both shapes are handled by parseToolResultContent.
type userMessage struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
}

// replayedInput returns the uuid of a user event the CLI replays for a line
// of the process's own stdin: a replay without an origin.
func replayedInput(line []byte) (string, bool) {
	var evt struct {
		IsReplay bool            `json:"isReplay"`
		Origin   json.RawMessage `json:"origin"`
		UUID     string          `json:"uuid"`
	}
	if json.Unmarshal(line, &evt) != nil || !evt.IsReplay || evt.Origin != nil || evt.UUID == "" {
		return "", false
	}
	return evt.UUID, true
}

// replayedPrompt returns the text of a user event the CLI replays for a
// prompt a person sent from outside the process's stdin. The process's own
// stdin lines are replayed too, but without an origin.
func replayedPrompt(line []byte) (string, bool) {
	var evt struct {
		IsReplay bool `json:"isReplay"`
		Origin   struct {
			Kind string `json:"kind"`
		} `json:"origin"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &evt) != nil || !evt.IsReplay || evt.Origin.Kind != "human" {
		return "", false
	}
	return parseToolResultContent(evt.Message.Content), true
}

// parseToolResultContent extracts the textual body of a tool_result content
// field. The field is polymorphic: a plain string OR an array of {type, text}
// or {type, image} blocks. Text blocks are joined; image blocks are left to
// toolResultImages.
func parseToolResultContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// toolResultImages returns the base64-encoded images of a tool_result content
// field.
func toolResultImages(raw json.RawMessage) []string {
	var blocks []struct {
		Type   string `json:"type"`
		Source struct {
			Type string `json:"type"`
			Data string `json:"data"`
		} `json:"source"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var images []string
	for _, b := range blocks {
		if b.Type == "image" && b.Source.Type == "base64" {
			images = append(images, b.Source.Data)
		}
	}
	return images
}

// truncateInline trims s to maxBytes and reports whether it was truncated.
func truncateInline(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	return s[:maxBytes], true
}

// readLineOrSkip reads a line from the buffered reader. For "user" events
// (tool results), it caps the buffered bytes at userEventMaxBytes — over the
// cap, the rest of the line is drained without buffering and the function
// returns nil. Under the cap, the full line is
// returned so callers can dispatch tool_result blocks live. Non-user lines
// are returned in full.
func readLineOrSkip(br *bufio.Reader) ([]byte, error) {
	// Peek at the first bytes to detect the event type without reading
	// the full line. Tool results (screenshots) can be several MB.
	peek, peekErr := br.Peek(30)
	if len(peek) == 0 && peekErr != nil {
		return nil, peekErr // EOF or real error
	}
	isUser := strings.Contains(string(peek), `"type":"user"`)

	var (
		buf  []byte
		over bool
	)
	for {
		chunk, err := br.ReadSlice('\n')
		if isUser && !over && len(buf)+len(chunk) > userEventMaxBytes {
			// Over cap — stop buffering and start draining.
			over = true
			buf = nil
		}
		if !over {
			buf = append(buf, chunk...)
		}
		switch {
		case err == nil:
			if over {
				return nil, nil
			}
			return bytes.TrimSpace(buf), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if over {
				return nil, nil
			}
			return bytes.TrimSpace(buf), nil
		default:
			return nil, err
		}
	}
}

// outputTailLines and outputTailMaxBytes bound the non-JSON output kept for
// the error of a run that ends without a result event.
const (
	outputTailLines    = 20
	outputTailMaxBytes = 2000
)

// outputTail keeps the last lines of the container's non-JSON output. The
// log stream carries stderr merged with stdout, so this is where the reason
// a run died shows up — Claude Code's own crash, an ENOSPC from the
// entrypoint — when there is no result event to explain it.
type outputTail struct {
	lines []string
}

// add keeps line, dropping the oldest once outputTailLines are held.
func (t *outputTail) add(line string) {
	t.lines = append(t.lines, line)
	if len(t.lines) > outputTailLines {
		t.lines = t.lines[1:]
	}
}

// String joins the kept lines, trimmed from the front to outputTailMaxBytes.
func (t *outputTail) String() string {
	s := strings.Join(t.lines, "\n")
	if len(s) > outputTailMaxBytes {
		cut := len(s) - outputTailMaxBytes
		for cut < len(s) && !utf8.RuneStart(s[cut]) { // don't split a character
			cut++
		}
		s = "…" + s[cut:]
	}
	return s
}

// withTail appends the kept output to err, when there is any.
func withTail(err error, tail *outputTail) error {
	if len(tail.lines) == 0 {
		return err
	}
	return fmt.Errorf("%w; last output:\n%s", err, tail)
}

// scanStreamJSON scans newline-delimited JSON events from Claude's stream-json output.
// It dispatches "assistant" text to onTurn, tool_use blocks to onToolUse,
// model/system events to onActivity, and returns the final "result" event.
// Without one, the error carries the tail of the non-JSON output.
//
// A turn that ends with background tasks still running doesn't end the run:
// the CLI keeps going, and when a task finishes it starts another turn, so
// the stream holds a "result" per turn and the last one is the response.
// The tasks still running are surfaced as a "background_tasks" activity each
// time the set changes, mid-turn too, so the chat can keep them in view
// until they finish; an empty description means none are left.
func scanStreamJSON(r io.Reader, cb streamCallbacks) (*claudeResponse, error) {
	br := bufio.NewReaderSize(r, scannerBufInit)
	var st streamState
	var result *claudeResponse
	for {
		// Peek at the first bytes to detect the event type without reading
		// the entire line. Tool results (screenshots) can be several MB —
		// we only need to fully read "assistant", "system", and "result" events.
		line, err := readLineOrSkip(br)
		if err != nil {
			if err == io.EOF {
				break
			}
			return result, withTail(fmt.Errorf("reading container output: %w", err), &st.tail)
		}
		if res := st.dispatch(line, cb); res != nil {
			result = res
		}
	}
	if result == nil {
		return nil, withTail(errors.New("parsing claude response: no result event found"), &st.tail)
	}
	result.Output = st.tail.String()
	return result, nil
}

// streamState is what scanning a stream remembers from one line to the next.
type streamState struct {
	lastModel, lastSession string
	tail                   outputTail
	// bgStarted is when each background task still running was first
	// reported, by task id.
	bgStarted map[string]time.Time
	// bg is the last set of background tasks reported.
	bg []agent.BackgroundTask
	// taskUses are the Monitor and Bash tool calls whose task hasn't
	// started yet, by tool call id; monitorTasks the tasks Monitor calls
	// started, and bgCommand the command each task runs, by task id.
	taskUses     map[string]taskUse
	monitorTasks map[string]bool
	bgCommand    map[string]string
	// bgOutput is the output file of each background task, by id.
	bgOutput map[string]string
}

// backgroundOutputRe finds a background task's id and output file in the
// result of the tool call that started it: "Command running in background
// with ID: b1. Output is being written to: /tmp/…/tasks/b1.output. …".
var backgroundOutputRe = regexp.MustCompile(`ID: (\S+?)\. Output is being written to: (\S.*?\.output)\b`)

// noteOutputPath remembers the output file a tool result names for a
// background task. The CLI reports the task before that result, so a task
// already reported is reported again, with its file.
func (st *streamState) noteOutputPath(result string, cb streamCallbacks) {
	m := backgroundOutputRe.FindStringSubmatch(result)
	if m == nil {
		return
	}
	id, path := m[1], m[2]
	if st.bgOutput == nil {
		st.bgOutput = map[string]string{}
	}
	st.bgOutput[id] = path
	i := slices.IndexFunc(st.bg, func(t agent.BackgroundTask) bool { return t.ID == id })
	if i < 0 || st.bg[i].OutputPath == path {
		return
	}
	tasks := slices.Clone(st.bg)
	tasks[i].OutputPath = path
	st.bg = tasks
	if cb.onBackgroundTasks != nil {
		cb.onBackgroundTasks(tasks)
	}
}

// monitorTaskType is the type a background task started by Claude's Monitor
// tool gets. The CLI reports it as local_bash, like any background command;
// only its task_started event names the tool call that started it.
const monitorTaskType = "monitor"

// backgroundTasks turns a background_tasks_changed event's tasks into the
// agent's, each stamped with when it was first reported. The CLI sends the
// whole set on each change and no start times, so a task keeps the time it
// joined the set; a task without an id gets the event's time.
func (st *streamState) backgroundTasks(tasks []backgroundTask) []agent.BackgroundTask {
	at := time.Now()
	started := make(map[string]time.Time, len(tasks))
	out := make([]agent.BackgroundTask, 0, len(tasks))
	for _, t := range tasks {
		begun, ok := st.bgStarted[t.TaskID]
		if !ok || t.TaskID == "" {
			begun = at
		}
		if t.TaskID != "" {
			started[t.TaskID] = begun
		}
		typ := t.TaskType
		if st.monitorTasks[t.TaskID] {
			typ = monitorTaskType
		}
		out = append(out, agent.BackgroundTask{ID: t.TaskID, Type: typ, Description: t.Description, Command: st.bgCommand[t.TaskID], StartedAt: begun, OutputPath: st.bgOutput[t.TaskID], SessionID: st.lastSession})
	}
	for _, old := range st.bg {
		if _, ok := started[old.ID]; !ok {
			delete(st.monitorTasks, old.ID)
			delete(st.bgOutput, old.ID)
			delete(st.bgCommand, old.ID)
		}
	}
	st.bgStarted = started
	st.bg = out
	return out
}

// taskUse is a tool call that can start a background task: whether it is
// a Monitor's, and the command it runs.
type taskUse struct {
	monitor bool
	command string
}

// noteTaskUses remembers msg's Monitor and Bash tool calls, so the tasks
// they start can be told apart and carry their command.
func (st *streamState) noteTaskUses(msg *assistantMessage) {
	for _, c := range msg.Message.Content {
		if c.Type != "tool_use" || (c.Name != "Monitor" && c.Name != "Bash") {
			continue
		}
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(c.Input, &in)
		if st.taskUses == nil {
			st.taskUses = map[string]taskUse{}
		}
		st.taskUses[c.ID] = taskUse{monitor: c.Name == "Monitor", command: in.Command}
	}
}

// startedTask marks the task a Monitor or Bash tool call started: a
// Monitor's as a monitor, and either with its command. The CLI reports the
// task in the background set just before it says which call started it, so
// a task already there is changed and the set reported again.
func (st *streamState) startedTask(evt systemEvent, use taskUse, cb streamCallbacks) {
	delete(st.taskUses, evt.ToolUseID)
	if use.monitor {
		if st.monitorTasks == nil {
			st.monitorTasks = map[string]bool{}
		}
		st.monitorTasks[evt.TaskID] = true
	}
	if use.command != "" {
		if st.bgCommand == nil {
			st.bgCommand = map[string]string{}
		}
		st.bgCommand[evt.TaskID] = use.command
	}
	i := slices.IndexFunc(st.bg, func(t agent.BackgroundTask) bool { return t.ID == evt.TaskID })
	if i < 0 || (!use.monitor && use.command == "") {
		return
	}
	// A copy: the set reported before may still be held.
	st.bg = slices.Clone(st.bg)
	if use.monitor {
		st.bg[i].Type = monitorTaskType
	}
	st.bg[i].Command = use.command
	if cb.onBackgroundTasks != nil {
		cb.onBackgroundTasks(st.bg)
	}
}

// dispatch hands one line of the stream to cb and returns the line's
// "result" event, nil for any other line. The result carries the model the
// stream last reported.
func (st *streamState) dispatch(line []byte, cb streamCallbacks) *claudeResponse {
	if len(line) == 0 {
		return nil
	}
	var typeCheck struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &typeCheck); err != nil {
		st.tail.add(string(line)) // stderr, or ANSI noise
		return nil
	}

	switch typeCheck.Type {
	case "assistant":
		var msg assistantMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return nil
		}
		st.noteSession(msg.turnRef().SessionID, cb)
		st.noteTaskUses(&msg)
		if msg.Message.Model != "" && msg.Message.Model != st.lastModel {
			st.lastModel = msg.Message.Model
			if cb.onActivity != nil {
				cb.onActivity("model", st.lastModel)
			}
		}
		if cb.onTurn != nil {
			if text := msg.extractText(); text != "" {
				cb.onTurn(text, msg.turnRef())
			}
		}
		if cb.onThinking != nil {
			if text := msg.extractThinking(); text != "" {
				cb.onThinking(text)
			}
		}
		if cb.onToolUse != nil || cb.onToolUseRaw != nil {
			for _, tu := range msg.extractToolUses() {
				if cb.onToolUse != nil {
					cb.onToolUse(tu.ID, tu.Name, tu.Input)
				}
				if cb.onToolUseRaw != nil {
					cb.onToolUseRaw(tu.ID, tu.Name, tu.Raw)
				}
			}
		}
	case "user":
		if cb.onInput != nil {
			if uuid, ok := replayedInput(line); ok {
				cb.onInput(uuid)
				return nil
			}
		}
		if cb.onPrompt != nil {
			if text, ok := replayedPrompt(line); ok {
				cb.onPrompt(text)
				return nil
			}
		}
		if cb.onToolResult == nil && cb.onBackgroundTasks == nil {
			return nil
		}
		var um userMessage
		if err := json.Unmarshal(line, &um); err != nil {
			return nil
		}
		for _, blk := range um.Message.Content {
			if blk.Type != "tool_result" {
				continue
			}
			// A call that started a task has reported it by its result;
			// any other is done.
			delete(st.taskUses, blk.ToolUseID)
			body := parseToolResultContent(blk.Content)
			st.noteOutputPath(body, cb)
			if cb.onToolResult != nil {
				out, _ := truncateInline(body, toolResultMaxInline)
				cb.onToolResult(blk.ToolUseID, out, blk.IsError, toolResultImages(blk.Content))
			}
		}
	case "system":
		var evt systemEvent
		if err := json.Unmarshal(line, &evt); err != nil {
			return nil
		}
		st.system(evt, cb)
		if evt.Subtype != "init" && cb.onSystem != nil {
			cb.onSystem(evt.Subtype, line)
		}
	case "control_response":
		var evt struct {
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
		}
		if cb.onControlResponse != nil && json.Unmarshal(line, &evt) == nil {
			cb.onControlResponse(evt.Response.RequestID, line)
		}
	case "tool_progress":
		// Periodic heartbeat the CLI emits while a long-running tool
		// executes (e.g. a multi-minute Bash call): tool name + elapsed
		// seconds. Surfaced as activity so the chat UI can show "Bash —
		// running 90s" instead of a silent spinner.
		if cb.onActivity != nil {
			var evt struct {
				ToolName string  `json:"tool_name"`
				Elapsed  float64 `json:"elapsed_time_seconds"`
			}
			if err := json.Unmarshal(line, &evt); err != nil || evt.ToolName == "" {
				return nil
			}
			cb.onActivity("tool_progress", fmt.Sprintf("%s — running %ds", evt.ToolName, int(evt.Elapsed)))
		}
	case "prompt_suggestion":
		var evt struct {
			Suggestion string `json:"suggestion"`
		}
		if cb.onSuggestion != nil && json.Unmarshal(line, &evt) == nil && evt.Suggestion != "" {
			cb.onSuggestion(evt.Suggestion)
		}
	case "result":
		var evt claudeResponse
		if err := json.Unmarshal(line, &evt); err != nil {
			return nil
		}
		evt.Model = st.lastModel
		return &evt
	}
	return nil
}

// noteSession reports the session the stream writes to when it changes.
func (st *streamState) noteSession(sessionID string, cb streamCallbacks) {
	if sessionID == "" || sessionID == st.lastSession {
		return
	}
	st.lastSession = sessionID
	if cb.onSession != nil {
		cb.onSession(sessionID)
	}
}

// system hands a "system" event to cb.
func (st *streamState) system(evt systemEvent, cb streamCallbacks) {
	if evt.Subtype == "init" {
		// Every turn starts with one, the ones the CLI starts by itself too.
		if cb.onTurnStart != nil {
			cb.onTurnStart()
		}
		// It names the session before the model answers, so a run stopped
		// while its first request is in flight still knows the session it
		// forked.
		st.noteSession(evt.SessionID, cb)
		return
	}
	if evt.Subtype == "background_tasks_changed" {
		// Stamped whether or not anyone listens, so a task's start holds
		// across turns with different callbacks.
		tasks := st.backgroundTasks(evt.Tasks)
		if cb.onBackgroundTasks != nil {
			cb.onBackgroundTasks(tasks)
		}
		return
	}
	if use, ok := st.taskUses[evt.ToolUseID]; ok && evt.Subtype == "task_started" {
		st.startedTask(evt, use, cb)
	}
	if cb.onActivity == nil {
		return
	}
	switch evt.Subtype {
	case "task_started":
		cb.onActivity("subagent_started", evt.Description)
	case "task_progress":
		cb.onActivity("subagent_progress", evt.Description)
	case "task_notification":
		// A background task finished (or was stopped); summary
		// carries its one-line outcome. Surface it so the user
		// sees background completions instead of them vanishing.
		if evt.Summary != "" {
			cb.onActivity("task_notification", evt.Summary)
		}
	case "api_retry":
		// The CLI is retrying an upstream API error with backoff —
		// surface it so long silent stalls (529 storms back off
		// for minutes) are visible instead of looking like a hang.
		if evt.Attempt > 0 {
			cb.onActivity("api_retry", fmt.Sprintf("%s (%d) — retry %d/%d in %.1fs",
				evt.Error, evt.ErrorStatus, evt.Attempt, evt.MaxRetries, float64(evt.RetryDelayMs)/1000))
		}
	case "status":
		cb.onActivity(evt.Status, evt.Description)
	case "thinking_tokens":
		// Opus emits running thinking-token estimates while it
		// reasons (the thinking text itself is redacted). Surface
		// them as a live "thinking" activity so the chat shows a
		// progress indicator, mirroring sonnet's thinking display.
		cb.onActivity("thinking", fmt.Sprintf("%d", evt.EstimatedTokens))
	}
}
