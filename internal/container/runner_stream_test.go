package container

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/config"
)

// errReader always returns an error on Read.
type errReader struct {
	err error
}

func (r *errReader) Read([]byte) (int, error) {
	return 0, r.err
}

// --- Tests for scanStreamJSON ---

func TestParseStreamJSON(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantResp *claudeResponse
		wantErr  string
	}{
		{
			name:  "single result line",
			input: `{"type":"result","result":"hello","session_id":"s1","is_error":false}`,
			wantResp: &claudeResponse{
				Type:      "result",
				Result:    "hello",
				SessionID: "s1",
			},
		},
		{
			name: "multiple events with result last",
			input: `{"type":"system","data":"init"}
{"type":"assistant","message":"thinking..."}
{"type":"result","result":"done","session_id":"s2","is_error":false}`,
			wantResp: &claudeResponse{
				Type:      "result",
				Result:    "done",
				SessionID: "s2",
			},
		},
		{
			name:  "skips blank lines and non-JSON",
			input: "\nsome garbage\n\n" + `{"type":"result","result":"ok","session_id":"s3","is_error":false}` + "\n",
			wantResp: &claudeResponse{
				Type:      "result",
				Result:    "ok",
				SessionID: "s3",
				Output:    "some garbage",
			},
		},
		{
			name:    "no result event",
			input:   `{"type":"assistant","message":"hi"}`,
			wantErr: "no result event found",
		},
		{
			name:    "empty input",
			input:   "",
			wantErr: "no result event found",
		},
		{
			name:    "no result event carries the output tail",
			input:   "Error: ENOSPC: no space left on device, write\n" + `{"type":"assistant","message":"hi"}`,
			wantErr: "parsing claude response: no result event found; last output:\nError: ENOSPC: no space left on device, write",
		},
		{
			name:  "error result keeps subtype and errors",
			input: `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["boom"],"session_id":"s5"}`,
			wantResp: &claudeResponse{
				Type:      "result",
				Subtype:   "error_during_execution",
				IsError:   true,
				Errors:    []string{"boom"},
				SessionID: "s5",
			},
		},
		{
			name:  "large intermediate line exceeding default scanner buffer",
			input: `{"type":"assistant","message":"` + strings.Repeat("x", 128*1024) + `"}` + "\n" + `{"type":"result","result":"done","session_id":"s4","is_error":false}`,
			wantResp: &claudeResponse{
				Type:      "result",
				Result:    "done",
				SessionID: "s4",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := scanStreamJSON(strings.NewReader(tc.input), streamCallbacks{})
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				require.Nil(t, resp)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.wantResp, resp)
			}
		})
	}
}

func TestParseStreamJSONReaderError(t *testing.T) {
	resp, err := scanStreamJSON(&errReader{err: errors.New("read error")}, streamCallbacks{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "reading container output")
	require.Nil(t, resp)
}

// --- Tests for assistantMessage.extractText ---

func TestAssistantMessageExtractText(t *testing.T) {
	tests := []struct {
		name     string
		msg      assistantMessage
		expected string
	}{
		{
			name: "single text block",
			msg: func() assistantMessage {
				var m assistantMessage
				m.Message.Content = append(m.Message.Content, assistantContentBlock{Type: "text", Text: "Hello!"})
				return m
			}(),
			expected: "Hello!",
		},
		{
			name: "multiple text blocks joined",
			msg: func() assistantMessage {
				var m assistantMessage
				m.Message.Content = append(m.Message.Content,
					assistantContentBlock{Type: "text", Text: "Line one"},
					assistantContentBlock{Type: "text", Text: "Line two"},
				)
				return m
			}(),
			expected: "Line one\nLine two",
		},
		{
			name: "tool_use only returns empty",
			msg: func() assistantMessage {
				var m assistantMessage
				m.Message.Content = append(m.Message.Content, assistantContentBlock{Type: "tool_use", Text: ""})
				return m
			}(),
			expected: "",
		},
		{
			name: "mixed content skips non-text",
			msg: func() assistantMessage {
				var m assistantMessage
				m.Message.Content = append(m.Message.Content,
					assistantContentBlock{Type: "tool_use", Text: ""},
					assistantContentBlock{Type: "text", Text: "Result"},
				)
				return m
			}(),
			expected: "Result",
		},
		{
			name:     "empty content",
			msg:      assistantMessage{},
			expected: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.msg.extractText()
			require.Equal(t, tc.expected, result)
		})
	}
}

func TestExtractToolUses(t *testing.T) {
	t.Run("extracts tool_use blocks", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}},{"type":"text","text":"Running tests"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		tools := msg.extractToolUses()
		require.Len(t, tools, 1)
		require.Equal(t, "Bash", tools[0].Name)
		require.Equal(t, "go test ./...", tools[0].Input)
	})

	t.Run("no tool_use blocks", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"text","text":"Hello"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Empty(t, msg.extractToolUses())
	})

	t.Run("empty name skipped", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"","input":{}}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Empty(t, msg.extractToolUses())
	})
}

func TestSummarizeToolInput(t *testing.T) {
	tests := []struct {
		name     string
		toolName string
		input    string
		expected string
	}{
		{"Bash command", "Bash", `{"command":"go build ./..."}`, "go build ./..."},
		{"Read file", "Read", `{"file_path":"/tmp/foo.go"}`, "/tmp/foo.go"},
		{"Edit file", "Edit", `{"file_path":"/tmp/bar.go"}`, "/tmp/bar.go"},
		{"Write file", "Write", `{"file_path":"/tmp/baz.go"}`, "/tmp/baz.go"},
		{"Glob pattern", "Glob", `{"pattern":"**/*.ts"}`, "**/*.ts"},
		{"Grep pattern", "Grep", `{"pattern":"TODO"}`, "TODO"},
		{"Agent desc", "Agent", `{"description":"search code"}`, "search code"},
		{"fallback key", "WebSearch", `{"query":"golang testing"}`, "golang testing"},
		{"empty input", "Bash", `{}`, ""},
		{"invalid json", "Bash", `not json`, ""},
		{"empty raw", "Bash", ``, ""},
		{"command under cap kept in full", "Bash", `{"command":"` + strings.Repeat("x", 200) + `"}`, strings.Repeat("x", 200)},
		{"command over cap truncated", "Bash", `{"command":"` + strings.Repeat("x", toolInputSummaryMax+100) + `"}`, strings.Repeat("x", toolInputSummaryMax) + "..."},
		{"fallback over cap truncated", "WebSearch", `{"query":"` + strings.Repeat("y", toolInputSummaryMax+100) + `"}`, strings.Repeat("y", toolInputSummaryMax) + "..."},
		{"AskUserQuestion raw", "AskUserQuestion", `{"questions":[{"question":"What?"}]}`, `{"questions":[{"question":"What?"}]}`},
		{"ExitPlanMode raw", "ExitPlanMode", `{"plan":"# My Plan","planFilePath":"/tmp/p.md"}`, `{"plan":"# My Plan","planFilePath":"/tmp/p.md"}`},
		{"chat_component show", "mcp__loop__chat_component", `{"action":"show","template":"math","title":"Fracții","html":"<p>x</p>"}`, "math: Fracții"},
		{"chat_component untitled", "mcp__loop__chat_component", `{"action":"show","template":"canvas","js":"draw()"}`, "canvas"},
		{"chat_component templates", "mcp__loop__chat_component", `{"action":"templates"}`, "templates"},
		{"propose_learnings", "mcp__loop__propose_learnings", `{"proposals":[{"title":"Add lint","payload":{"prompt":"p"}},{"kind":"mount"},"x"]}`, "Add lint"},
		{"propose_learnings none", "mcp__loop__propose_learnings", `{"proposals":[]}`, ""},
		{"TodoWrite raw", "TodoWrite", `{"todos":[{"content":"Do thing","status":"pending","activeForm":"Doing thing"}]}`, `{"todos":[{"content":"Do thing","status":"pending","activeForm":"Doing thing"}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := SummarizeToolInput(tc.toolName, json.RawMessage(tc.input))
			require.Equal(t, tc.expected, result)
		})
	}
}

func TestScanStreamJSONOnToolUse(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test"}}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var tools []string
	cb := streamCallbacks{
		onToolUse: func(toolUseID, name, input string) {
			tools = append(tools, name+":"+input)
		},
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"Bash:go test"}, tools)
}

// onSession reports the run's session from the turn's init event, before the
// model answers, and again only when it changes. A subagent's events and
// events without a session don't count.
func TestScanStreamJSONOnSession(t *testing.T) {
	input := `{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"text","text":"no session"}]}}
{"type":"system","subtype":"init","session_id":"fork-1"}
{"type":"assistant","session_id":"fork-1","uuid":"u1","message":{"content":[{"type":"tool_use","id":"tu-1","name":"AskUserQuestion","input":{}}]}}
{"type":"assistant","session_id":"fork-1","uuid":"u2","message":{"content":[{"type":"text","text":"same"}]}}
{"type":"assistant","session_id":"sub-1","uuid":"u3","parent_tool_use_id":"tu-9","message":{"content":[{"type":"text","text":"subagent"}]}}
{"type":"assistant","session_id":"fork-2","uuid":"u4","message":{"content":[{"type":"text","text":"changed"}]}}
{"type":"result","result":"OK","session_id":"fork-2","is_error":false}
`
	var sessions []string
	resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{
		onSession: func(id string) { sessions = append(sessions, id) },
	})
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"fork-1", "fork-2"}, sessions)
}

// A run stopped while its first request is in flight has seen only the init
// event; that still names the session it forked.
func TestScanStreamJSONOnSessionFromInit(t *testing.T) {
	input := `{"type":"system","subtype":"init","session_id":"fork-1"}
{"type":"result","result":"","session_id":"fork-1","is_error":false}
`
	var sessions []string
	_, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{
		onSession: func(id string) { sessions = append(sessions, id) },
	})
	require.NoError(t, err)
	require.Equal(t, []string{"fork-1"}, sessions)
}

// onToolUseRaw gets the input JSON untouched. The ReportFindings case is the
// reason it exists: SummarizeToolInput has no case for it and none of the
// fallback keys match, so onToolUse alone hands the consumer an empty string.
func TestScanStreamJSONOnToolUseRaw(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"ReportFindings","input":{"findings":[{"file":"a.go","line":2}]}}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var summaries, raws []string
	cb := streamCallbacks{
		onToolUse:    func(_, name, in string) { summaries = append(summaries, name+":"+in) },
		onToolUseRaw: func(id, name, raw string) { raws = append(raws, id+":"+name+":"+raw) },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"ReportFindings:"}, summaries)
	require.Equal(t, []string{`tu-1:ReportFindings:{"findings":[{"file":"a.go","line":2}]}`}, raws)
}

// The raw callback still fires when onToolUse is unset — the two are dispatched
// from one loop guarded by "either is set".
func TestScanStreamJSONOnToolUseRawOnly(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var raws []string
	cb := streamCallbacks{
		onToolUseRaw: func(_, name, raw string) { raws = append(raws, name+":"+raw) },
	}
	_, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, []string{`Bash:{"command":"ls"}`}, raws)
}

func TestScanStreamJSONOnActivity(t *testing.T) {
	t.Run("model detected from assistant events", func(t *testing.T) {
		input := `{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"Hello"}]}}
{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"World"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		resp, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
		require.Equal(t, "claude-opus-4-6", resp.Model)
		// Model should only fire once (same model repeated)
		require.Equal(t, []string{"model:claude-opus-4-6"}, activities)
	})

	t.Run("model change fires again", func(t *testing.T) {
		input := `{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"Hello"}]}}
{"type":"assistant","message":{"model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"Sub"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		resp, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		// Last model wins
		require.Equal(t, "claude-haiku-4-5-20251001", resp.Model)
		require.Equal(t, []string{
			"model:claude-opus-4-6",
			"model:claude-haiku-4-5-20251001",
		}, activities)
	})

	t.Run("system events dispatched", func(t *testing.T) {
		input := `{"type":"system","subtype":"init","cwd":"/work"}
{"type":"system","subtype":"task_started","description":"Deep analysis"}
{"type":"system","subtype":"task_progress","description":"Reading files"}
{"type":"system","subtype":"status","status":"compacting"}
{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"Done"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		resp, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
		require.Equal(t, []string{
			"subagent_started:Deep analysis",
			"subagent_progress:Reading files",
			"compacting:",
			"model:claude-opus-4-6",
		}, activities)
	})

	t.Run("thinking_tokens emit a thinking activity with the running token count", func(t *testing.T) {
		input := `{"type":"system","subtype":"thinking_tokens","estimated_tokens":200,"estimated_tokens_delta":150}
{"type":"system","subtype":"thinking_tokens","estimated_tokens":450,"estimated_tokens_delta":250}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"thinking:200", "thinking:450"}, activities)
	})

	t.Run("tool_progress heartbeats emit an activity; malformed lines are skipped", func(t *testing.T) {
		input := `{"type":"tool_progress","tool_use_id":"t1-heartbeat-2","tool_name":"Bash","elapsed_time_seconds":90,"heartbeat":true}
{"type":"tool_progress","tool_name":""}
{"type":"tool_progress","elapsed_time_seconds":"bad"}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"tool_progress:Bash — running 90s"}, activities)
	})

	t.Run("task_notification summaries emit an activity; empty summaries are skipped", func(t *testing.T) {
		input := `{"type":"system","subtype":"task_notification","status":"completed","summary":"tests green"}
{"type":"system","subtype":"task_notification","status":"completed"}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"task_notification:tests green"}, activities)
	})

	t.Run("background tasks are reported each time the set changes", func(t *testing.T) {
		// The CLI's own sequence: a task starts mid-turn, the turn ends with
		// it still running, it finishes, and a second turn produces the
		// final result.
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"watch CI"}]}
{"type":"assistant","message":{"content":[{"type":"text","text":"Started."}]}}
{"type":"result","result":"Started.","session_id":"s1","is_error":false}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","description":"watch CI"},{"task_id":"b2"}]}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"assistant","message":{"content":[{"type":"text","text":"CI passed."}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b3"}]}
{"type":"result","result":"CI passed.","session_id":"s1","is_error":false}
`
		var events []string
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{
			onBackgroundTasks: func(tasks []agent.BackgroundTask) {
				sets = append(sets, tasks)
				events = append(events, "background_tasks:"+agent.BackgroundSummary(tasks))
			},
			onTurn: func(text string, _ agent.TurnRef) {
				events = append(events, "turn:"+text)
			},
		}
		resp, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, "CI passed.", resp.Result, "the last turn's result is the response")
		require.Equal(t, []string{
			"background_tasks:1 background task: watch CI",
			"turn:Started.",
			"background_tasks:2 background tasks: watch CI",
			"background_tasks:",
			"turn:CI passed.",
			"background_tasks:1 background task",
		}, events, "a task started mid-turn is reported at once; an empty set clears it")
		require.Len(t, sets, 4)
		first := sets[0][0]
		require.Equal(t, "b1", first.ID)
		require.Equal(t, "local_bash", first.Type)
		require.False(t, first.StartedAt.IsZero())
		require.Equal(t, first.StartedAt, sets[1][0].StartedAt, "a task keeps the time it was first seen")
		require.False(t, sets[1][1].StartedAt.Before(first.StartedAt))
		require.Empty(t, sets[2])
		require.Equal(t, "b3", sets[3][0].ID)
	})

	t.Run("tasks Monitor calls start are monitors", func(t *testing.T) {
		// The CLI reports a Monitor's task as local_bash, in the set just
		// before the task_started event that names the call; m2's comes
		// first, and b1 is a plain background command.
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"m1","name":"Monitor","input":{}},{"type":"tool_use","id":"m2","name":"Monitor","input":{}},{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"bm1","task_type":"local_bash","description":"clock"}]}
{"type":"system","subtype":"task_started","task_id":"bm1","tool_use_id":"m1","task_type":"local_bash"}
{"type":"system","subtype":"task_started","task_id":"bm2","tool_use_id":"m2","task_type":"local_bash"}
{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","task_type":"local_bash"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"bm1","task_type":"local_bash"},{"task_id":"bm2","task_type":"local_bash"},{"task_id":"b1","task_type":"local_bash"}]}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"bm1","task_type":"local_bash"}]}
{"type":"result","result":"ok"}
`
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{onBackgroundTasks: func(tasks []agent.BackgroundTask) { sets = append(sets, tasks) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		types := func(tasks []agent.BackgroundTask) []string {
			out := []string{}
			for _, t := range tasks {
				out = append(out, t.ID+":"+t.Type)
			}
			return out
		}
		require.Len(t, sets, 5)
		require.Equal(t, []string{"bm1:local_bash"}, types(sets[0]), "the set reported before is left as it was")
		require.Equal(t, []string{"bm1:monitor"}, types(sets[1]), "the set is reported again once the call is known")
		require.Equal(t, sets[0][0].StartedAt, sets[1][0].StartedAt)
		require.Equal(t, []string{"bm1:monitor", "bm2:monitor", "b1:local_bash"}, types(sets[2]))
		require.Empty(t, sets[3])
		require.Equal(t, []string{"bm1:local_bash"}, types(sets[4]), "an ended task's id is forgotten")
	})

	t.Run("a background task carries the command its call runs", func(t *testing.T) {
		// b1's set comes before its task_started; b2's after. The Read
		// call starts no task, and the Bash call t3 is done by its result,
		// so a task_started naming it later is ignored.
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make test > /tmp/t.log 2>&1","run_in_background":true}},{"type":"tool_use","id":"m1","name":"Monitor","input":{"command":"tail -f /tmp/x"}},{"type":"tool_use","id":"r1","name":"Read","input":{"file_path":"/x"}},{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"ls"}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"}]}
{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","task_type":"local_bash"}
{"type":"system","subtype":"task_started","task_id":"b2","tool_use_id":"m1","task_type":"local_bash"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"ok"}]}}
{"type":"system","subtype":"task_started","task_id":"b3","tool_use_id":"t3","task_type":"local_bash"}
{"type":"system","subtype":"task_started","task_id":"b4","tool_use_id":"r1","task_type":"local_bash"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"},{"task_id":"b2","task_type":"local_bash"},{"task_id":"b3","task_type":"local_bash"}]}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"}]}
{"type":"result","result":"ok"}
`
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{onBackgroundTasks: func(tasks []agent.BackgroundTask) { sets = append(sets, tasks) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		commands := func(tasks []agent.BackgroundTask) []string {
			out := []string{}
			for _, t := range tasks {
				out = append(out, t.ID+":"+t.Type+":"+t.Command)
			}
			return out
		}
		require.Len(t, sets, 5)
		require.Equal(t, []string{"b1:local_bash:"}, commands(sets[0]), "the set reported before is left as it was")
		require.Equal(t, []string{"b1:local_bash:make test > /tmp/t.log 2>&1"}, commands(sets[1]), "the set is reported again with the command")
		require.Equal(t, []string{"b1:local_bash:make test > /tmp/t.log 2>&1", "b2:monitor:tail -f /tmp/x", "b3:local_bash:"}, commands(sets[2]))
		require.Empty(t, sets[3])
		require.Equal(t, []string{"b1:local_bash:"}, commands(sets[4]), "an ended task's command is forgotten")
	})

	t.Run("a background command's output file comes from its tool result", func(t *testing.T) {
		// The CLI's order: the set with the task, then the result of the
		// call that started it, which names the file. b2's result comes
		// before its task is reported; the last result names no file.
		const out1 = "/tmp/claude-1000/-work/s1/tasks/b1.output"
		const out2 = "/tmp/claude-1000/-work/s1/tasks/b2.output"
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"build"}]}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Command running in background with ID: b1. Output is being written to: ` + out1 + `. You will be notified when it completes."}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Command running in background with ID: b1. Output is being written to: ` + out1 + `. You will be notified when it completes."}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"Command running in background with ID: b2. Output is being written to: ` + out2 + `. You will be notified when it completes."}]}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"},{"task_id":"b2","task_type":"local_bash"}]}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"ok"}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"}]}
{"type":"result","result":"ok"}
`
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{onBackgroundTasks: func(tasks []agent.BackgroundTask) { sets = append(sets, tasks) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		paths := func(tasks []agent.BackgroundTask) []string {
			out := []string{}
			for _, t := range tasks {
				out = append(out, t.ID+":"+t.OutputPath)
			}
			return out
		}
		require.Len(t, sets, 5, "a result naming a known file again isn't reported")
		require.Equal(t, []string{"b1:"}, paths(sets[0]), "the set reported before is left as it was")
		require.Equal(t, []string{"b1:" + out1}, paths(sets[1]), "the set is reported again with the file")
		require.Equal(t, sets[0][0].StartedAt, sets[1][0].StartedAt)
		require.Equal(t, []string{"b1:" + out1, "b2:" + out2}, paths(sets[2]), "a file named before its task shows is kept for it")
		require.Empty(t, sets[3])
		require.Equal(t, []string{"b1:"}, paths(sets[4]), "an ended task's file is forgotten")
	})

	t.Run("output files are noted without a background listener", func(t *testing.T) {
		input := `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Command running in background with ID: b1. Output is being written to: /tmp/b1.output. Done."}]}}
{"type":"result","result":"ok"}
`
		var results []string
		cb := streamCallbacks{onToolResult: func(id, out string, _ bool, _ []string) { results = append(results, id) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"t1"}, results, "tool results still reach their listener")
	})

	t.Run("a background task names the session that started it", func(t *testing.T) {
		input := `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b0"}]}
{"type":"system","subtype":"init","session_id":"s1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}
{"type":"result","result":"ok"}
`
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{onBackgroundTasks: func(tasks []agent.BackgroundTask) { sets = append(sets, tasks) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Len(t, sets, 2)
		require.Empty(t, sets[0][0].SessionID, "no session is known before the first turn starts")
		require.Equal(t, "s1", sets[1][0].SessionID)
	})

	t.Run("a Monitor's task is retyped without a background listener", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"m1","name":"Monitor","input":{}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"bm1","task_type":"local_bash"}]}
{"type":"system","subtype":"task_started","task_id":"bm1","tool_use_id":"m1","description":"clock"}
{"type":"result","result":"ok"}
`
		var activities []string
		cb := streamCallbacks{onActivity: func(activity, detail string) { activities = append(activities, activity+":"+detail) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"subagent_started:clock"}, activities)
	})

	t.Run("background tasks without an id get each event's time", func(t *testing.T) {
		input := `{"type":"system","subtype":"background_tasks_changed","tasks":[{"description":"a"}]}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"description":"a"}]}
{"type":"result","result":"ok"}
`
		var sets [][]agent.BackgroundTask
		cb := streamCallbacks{onBackgroundTasks: func(tasks []agent.BackgroundTask) { sets = append(sets, tasks) }}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Len(t, sets, 2)
		require.Empty(t, sets[0][0].ID)
		require.False(t, sets[1][0].StartedAt.Before(sets[0][0].StartedAt))
	})

	t.Run("api_retry emits an activity with attempt and backoff", func(t *testing.T) {
		input := `{"type":"system","subtype":"api_retry","attempt":3,"max_retries":10,"retry_delay_ms":2133,"error_status":529,"error":"overloaded"}
{"type":"system","subtype":"api_retry"}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		cb := streamCallbacks{
			onActivity: func(activity, detail string) {
				activities = append(activities, activity+":"+detail)
			},
		}
		_, err := scanStreamJSON(strings.NewReader(input), cb)
		require.NoError(t, err)
		require.Equal(t, []string{"api_retry:overloaded (529) — retry 3/10 in 2.1s"}, activities,
			"malformed retry line (attempt 0) is skipped")
	})

	t.Run("result metadata parsed", func(t *testing.T) {
		input := `{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"Done"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false,"duration_ms":5000,"num_turns":3,"stop_reason":"end_turn"}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{})
		require.NoError(t, err)
		require.Equal(t, 5000, resp.DurationMs)
		require.Equal(t, 3, resp.NumTurns)
		require.Equal(t, "end_turn", resp.StopReason)
		require.Equal(t, "claude-opus-4-6", resp.Model)
	})

	t.Run("malformed system event JSON skipped", func(t *testing.T) {
		// The line passes initial typeCheck unmarshal (has "type":"system") but fails
		// the second unmarshal into systemEvent because of a bad field value.
		input := `{"type":"system","subtype":123}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		var activities []string
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{
			onActivity: func(kind, desc string) {
				activities = append(activities, kind+":"+desc)
			},
		})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
		require.Empty(t, activities) // malformed system event was skipped
	})

	t.Run("no activity callback ignores system events", func(t *testing.T) {
		input := `{"type":"system","subtype":"task_started","description":"test"}
{"type":"assistant","message":{"model":"claude-opus-4-6","content":[{"type":"text","text":"Done"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
		// No onActivity — should not panic
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
	})
}

// --- Tests for scanStreamJSON with onTurn ---

func TestParseStreamingJSON(t *testing.T) {
	t.Run("happy path with assistant and result events", func(t *testing.T) {
		input := `{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"text","text":"Let me check..."}]}}
{"type":"user","message":{"content":[{"type":"tool_result"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Here is the answer."}]}}
{"type":"result","result":"Here is the answer.","session_id":"sess-1","is_error":false}
`
		var turns []string
		onTurn := func(text string, _ agent.TurnRef) {
			turns = append(turns, text)
		}

		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: onTurn})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Equal(t, "Here is the answer.", resp.Result)
		require.Equal(t, "sess-1", resp.SessionID)
		require.False(t, resp.IsError)
		require.Equal(t, []string{"Let me check...", "Here is the answer."}, turns)
	})

	t.Run("no result event", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"text","text":"Hello"}]}}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(string, agent.TurnRef) {}})
		require.Error(t, err)
		require.Nil(t, resp)
		require.Contains(t, err.Error(), "no result event found")
	})

	t.Run("empty assistant text skipped", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"tool_use","text":""}]}}
{"type":"result","result":"Done.","session_id":"sess-2","is_error":false}
`
		var turns []string
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(text string, _ agent.TurnRef) {
			turns = append(turns, text)
		}})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Equal(t, "Done.", resp.Result)
		require.Empty(t, turns)
	})

	t.Run("non-JSON lines skipped", func(t *testing.T) {
		input := `not json at all
{"type":"result","result":"OK","session_id":"sess-3","is_error":false}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(string, agent.TurnRef) {}})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
	})

	t.Run("empty lines skipped", func(t *testing.T) {
		input := `

{"type":"result","result":"OK","session_id":"sess-4","is_error":false}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(string, agent.TurnRef) {}})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
	})

	t.Run("malformed assistant event skipped", func(t *testing.T) {
		input := `{"type":"assistant","message":"not an object"}
{"type":"result","result":"OK","session_id":"sess-5","is_error":false}
`
		var turns []string
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(text string, _ agent.TurnRef) {
			turns = append(turns, text)
		}})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
		require.Empty(t, turns)
	})

	t.Run("malformed result event skipped finds later result", func(t *testing.T) {
		input := `{"type":"result","result":123}
{"type":"result","result":"OK","session_id":"sess-6","is_error":false}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(string, agent.TurnRef) {}})
		require.NoError(t, err)
		require.Equal(t, "OK", resp.Result)
	})

	t.Run("error result", func(t *testing.T) {
		input := `{"type":"result","result":"something broke","session_id":"sess-err","is_error":true}
`
		resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{onTurn: func(string, agent.TurnRef) {}})
		require.NoError(t, err)
		require.True(t, resp.IsError)
		require.Equal(t, "something broke", resp.Result)
	})
}

func TestScanStreamJSONSkipsUserEvents(t *testing.T) {
	// "user" events (tool results) should be skipped — they can be very large (screenshots).
	input := `{"type":"assistant","message":{"content":[{"type":"text","text":"Taking screenshot"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"` + strings.Repeat("x", 100000) + `"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Done"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var turns []string
	cb := streamCallbacks{
		onTurn: func(text string, _ agent.TurnRef) { turns = append(turns, text) },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"Taking screenshot", "Done"}, turns)
}

func TestScanStreamJSONUserEventAtEOF(t *testing.T) {
	// "user" event as the last line without trailing newline.
	input := `{"type":"assistant","message":{"content":[{"type":"text","text":"Hi"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
{"type":"user","message":{"content":[{"type":"tool_result","content":"big data"}]}}`
	resp, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{})
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
}

func TestReadLineOrSkipEmptyInput(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader(""), 64*1024)
	line, err := readLineOrSkip(br)
	require.ErrorIs(t, err, io.EOF)
	require.Nil(t, line)
}

type errorReader struct{ err error }

func (r *errorReader) Read([]byte) (int, error) { return 0, r.err }

func TestReadLineOrSkipReadError(t *testing.T) {
	// Reader that returns an error (not EOF) with no data.
	r := &errorReader{err: errors.New("read broken")}
	br := bufio.NewReaderSize(r, 64*1024)
	_, err := readLineOrSkip(br)
	require.Error(t, err)
}

func TestReadLineOrSkipUserEventUnderCap(t *testing.T) {
	// Small user event (well under userEventMaxBytes) — returned in full so
	// scanStreamJSON can dispatch the tool_result block.
	input := `{"type":"user","message":{"content":[{"type":"tool_result"}]}}` + "\n"
	br := bufio.NewReaderSize(strings.NewReader(input), 64*1024)
	line, err := readLineOrSkip(br)
	require.NoError(t, err)
	require.Equal(t, `{"type":"user","message":{"content":[{"type":"tool_result"}]}}`, string(line))
}

func TestReadLineOrSkipUserEventOverCap(t *testing.T) {
	// Multi-MB user event (over userEventMaxBytes) — drained without buffering,
	// returns nil so subsequent lines (e.g. result) still parse.
	input := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` +
		strings.Repeat("x", userEventMaxBytes+1) + `"}]}}` + "\n" +
		`{"type":"result","result":"OK","session_id":"s1","is_error":false}` + "\n"
	br := bufio.NewReaderSize(strings.NewReader(input), 64*1024)
	line, err := readLineOrSkip(br)
	require.NoError(t, err)
	require.Nil(t, line)
	// Next call returns the result line in full.
	next, err := readLineOrSkip(br)
	require.NoError(t, err)
	require.Contains(t, string(next), `"type":"result"`)
}

func TestReadLineOrSkipLastLineNoNewline(t *testing.T) {
	// Last line without trailing newline — ReadBytes returns data + io.EOF.
	input := `{"type":"assistant","message":"hello"}`
	br := bufio.NewReaderSize(strings.NewReader(input), 64*1024)
	line, err := readLineOrSkip(br)
	require.NoError(t, err)
	require.Equal(t, `{"type":"assistant","message":"hello"}`, string(line))
}

// peekThenErrorReader returns data for the first Read (to fill Peek), then errors.
type peekThenErrorReader struct {
	data     string
	readOnce bool
}

func (r *peekThenErrorReader) Read(p []byte) (int, error) {
	if !r.readOnce {
		r.readOnce = true
		n := copy(p, r.data)
		return n, nil
	}
	return 0, errors.New("read error after peek")
}

func TestReadLineOrSkipReadErrorAfterPeek(t *testing.T) {
	// Peek succeeds (30 bytes of non-user data), but ReadBytes fails with no data.
	// Use a custom reader: first Read provides 30 bytes (no newline), second Read errors.
	r := &peekThenErrorReader{data: `{"type":"assistant","msg":"x"}`}
	br := bufio.NewReaderSize(r, 64*1024)
	line, err := readLineOrSkip(br)
	// ReadBytes will drain the buffer (data from peek), return it with the error.
	// Since len(line) > 0, we get the trimmed line back (not the error path at 1039).
	if err != nil {
		// If ReadBytes returned error with no data, that's the uncovered path.
		require.Nil(t, line)
	} else {
		require.NotNil(t, line)
	}
}

func TestScanStreamJSONUserEventWithNewline(t *testing.T) {
	// "user" event followed by newline — the normal case.
	input := `{"type":"user","message":{"content":[{"type":"tool_result","content":"tool output"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Got it"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var turns []string
	cb := streamCallbacks{
		onTurn: func(text string, _ agent.TurnRef) { turns = append(turns, text) },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"Got it"}, turns)
}
func TestClaudeCmdBuilderCurrentConfigReloads(t *testing.T) {
	initial := &config.Config{ClaudeBinPath: "old-claude"}
	b := NewClaudeCmdBuilder(initial, func() (*config.Config, error) {
		return &config.Config{ClaudeBinPath: "new-claude"}, nil
	})

	cfg := b.currentConfig()
	require.Equal(t, "new-claude", cfg.ClaudeBinPath)
	require.Equal(t, "new-claude", b.cfg.Load().ClaudeBinPath)
}

func TestClaudeCmdBuilderCurrentConfigFallbackOnError(t *testing.T) {
	initial := &config.Config{ClaudeBinPath: "original"}
	b := NewClaudeCmdBuilder(initial, func() (*config.Config, error) {
		return nil, errors.New("fail")
	})

	cfg := b.currentConfig()
	require.Equal(t, "original", cfg.ClaudeBinPath)
}

func TestClaudeCmdBuilderCurrentConfigNilLoader(t *testing.T) {
	initial := &config.Config{ClaudeBinPath: "frozen"}
	b := NewClaudeCmdBuilder(initial, nil)

	cfg := b.currentConfig()
	require.Equal(t, "frozen", cfg.ClaudeBinPath)
}

// --- Tests for thinking + tool_result extraction (peppy-mapping-pudding plan) ---

func TestExtractThinking(t *testing.T) {
	t.Run("single thinking block", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"reasoning about the problem"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Equal(t, "reasoning about the problem", msg.extractThinking())
	})

	t.Run("multiple thinking blocks joined", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"first"},{"type":"thinking","thinking":"second"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Equal(t, "first\nsecond", msg.extractThinking())
	})

	t.Run("mixed text + thinking returns only thinking", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"text","text":"answer"},{"type":"thinking","thinking":"hidden"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Equal(t, "hidden", msg.extractThinking())
		require.Equal(t, "answer", msg.extractText())
	})

	t.Run("no thinking blocks returns empty", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Empty(t, msg.extractThinking())
	})

	t.Run("empty thinking string skipped", func(t *testing.T) {
		input := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":""}]}}`
		var msg assistantMessage
		require.NoError(t, json.Unmarshal([]byte(input), &msg))
		require.Empty(t, msg.extractThinking())
	})
}

func TestExtractToolUsesIncludesID(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_abc","name":"Read","input":{"file_path":"/x"}}]}}`
	var msg assistantMessage
	require.NoError(t, json.Unmarshal([]byte(input), &msg))
	tools := msg.extractToolUses()
	require.Len(t, tools, 1)
	require.Equal(t, "toolu_abc", tools[0].ID)
	require.Equal(t, "Read", tools[0].Name)
	require.Equal(t, "/x", tools[0].Input)
}

func TestParseToolResultStringContent(t *testing.T) {
	body := parseToolResultContent(json.RawMessage(`"plain string output"`))
	require.Equal(t, "plain string output", body)
}

func TestParseToolResultMixedContent(t *testing.T) {
	body := parseToolResultContent(json.RawMessage(`[{"type":"text","text":"first"},{"type":"image","source":{"type":"base64"}},{"type":"text","text":"second"}]`))
	require.Equal(t, "first\nsecond", body)
}

func TestParseToolResultEmptyAndInvalid(t *testing.T) {
	require.Empty(t, parseToolResultContent(nil))
	require.Empty(t, parseToolResultContent(json.RawMessage(``)))
	require.Empty(t, parseToolResultContent(json.RawMessage(`{not valid}`)))
}

func TestScanStreamJSONOnThinking(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"deep thoughts"},{"type":"text","text":"answer"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var turns, thinks []string
	cb := streamCallbacks{
		onTurn:     func(text string, _ agent.TurnRef) { turns = append(turns, text) },
		onThinking: func(text string) { thinks = append(thinks, text) },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"answer"}, turns)
	require.Equal(t, []string{"deep thoughts"}, thinks)
}

func TestScanStreamJSONOnToolResult(t *testing.T) {
	input := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/x"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"file body"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	type capturedResult struct {
		toolUseID string
		output    string
		isError   bool
	}
	var results []capturedResult
	var tools []string
	cb := streamCallbacks{
		onToolUse: func(toolUseID, name, input string) {
			tools = append(tools, toolUseID+":"+name)
		},
		onToolResult: func(toolUseID, output string, isError bool, _ []string) {
			results = append(results, capturedResult{toolUseID, output, isError})
		},
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.Equal(t, []string{"toolu_1:Read"}, tools)
	require.Equal(t, []capturedResult{{"toolu_1", "file body", false}}, results)
}

func TestScanStreamJSONOnToolResultIsError(t *testing.T) {
	input := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"command failed","is_error":true}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var gotErr bool
	cb := streamCallbacks{
		onToolResult: func(toolUseID, output string, isError bool, _ []string) {
			gotErr = isError
		},
	}
	_, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.True(t, gotErr)
}

func TestScanStreamJSONToolResultTruncated(t *testing.T) {
	big := strings.Repeat("x", toolResultMaxInline*2)
	input := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"` + big + `"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var output string
	cb := streamCallbacks{
		onToolResult: func(toolUseID, out string, isError bool, _ []string) {
			output = out
		},
	}
	_, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Len(t, output, toolResultMaxInline)
}

func TestScanStreamJSONOversizedUserEventStillCompletes(t *testing.T) {
	// A user line that exceeds userEventMaxBytes is drained without dispatching
	// onToolResult, but the surrounding result still parses.
	input := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"` +
		strings.Repeat("z", userEventMaxBytes+1) + `"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var dispatched bool
	cb := streamCallbacks{
		onToolResult: func(string, string, bool, []string) { dispatched = true },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.False(t, dispatched, "oversized user event should be drained, not dispatched")
}

func TestScanStreamJSONOversizedUserEventNoTrailingNewline(t *testing.T) {
	// Same drain path as the trailing-newline variant but the oversized user
	// line ends with EOF directly — exercises the "over && EOF" return.
	input := `{"type":"result","result":"OK","session_id":"s1","is_error":false}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"` +
		strings.Repeat("z", userEventMaxBytes+1) + `"}]}}`
	var dispatched bool
	cb := streamCallbacks{
		onToolResult: func(string, string, bool, []string) { dispatched = true },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.False(t, dispatched, "oversized user event without trailing newline should still drain")
}

func TestScanStreamJSONUserMessageMalformed(t *testing.T) {
	// type=user passes typeCheck but message field doesn't match userMessage
	// shape → unmarshal fails, parser continues and surfaces the result.
	input := `{"type":"user","message":42}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var dispatched bool
	cb := streamCallbacks{
		onToolResult: func(string, string, bool, []string) { dispatched = true },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.False(t, dispatched)
}

func TestScanStreamJSONUserNonToolResultBlocksSkipped(t *testing.T) {
	// user content blocks that aren't tool_result are skipped without dispatch.
	input := `{"type":"user","message":{"content":[{"type":"text","text":"hi"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var dispatched bool
	cb := streamCallbacks{
		onToolResult: func(string, string, bool, []string) { dispatched = true },
	}
	resp, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, "OK", resp.Result)
	require.False(t, dispatched)
}

func TestScanStreamJSONInterleavedTextThinkingToolUse(t *testing.T) {
	// Regression: text + thinking + tool_use in one assistant turn each fires
	// the matching callback, in input order across turns.
	input := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"plan"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/x"}}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	var calls []string
	cb := streamCallbacks{
		onTurn:     func(t string, _ agent.TurnRef) { calls = append(calls, "text:"+t) },
		onThinking: func(t string) { calls = append(calls, "think:"+t) },
		onToolUse:  func(id, name, _ string) { calls = append(calls, "tool:"+id+":"+name) },
	}
	_, err := scanStreamJSON(strings.NewReader(input), cb)
	require.NoError(t, err)
	require.Equal(t, []string{"think:plan", "tool:toolu_1:Read", "text:done"}, calls)
}

func TestScanStreamJSONTurnRef(t *testing.T) {
	tests := []struct {
		name  string
		event string
		want  agent.TurnRef
	}{
		{
			name:  "main chain text",
			event: `{"type":"assistant","uuid":"u-1","session_id":"s-1","parent_tool_use_id":null,"message":{"content":[{"type":"text","text":"hi"}]}}`,
			want:  agent.TurnRef{SessionID: "s-1", UUID: "u-1"},
		},
		{
			name:  "subagent text",
			event: `{"type":"assistant","uuid":"u-2","session_id":"s-1","parent_tool_use_id":"toolu_1","message":{"content":[{"type":"text","text":"hi"}]}}`,
		},
		{
			name:  "older CLI without ids",
			event: `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var refs []agent.TurnRef
			_, err := scanStreamJSON(strings.NewReader(tc.event+"\n"+`{"type":"result","result":"hi","session_id":"s-1"}`), streamCallbacks{onTurn: func(_ string, ref agent.TurnRef) {
				refs = append(refs, ref)
			}})
			require.NoError(t, err)
			require.Equal(t, []agent.TurnRef{tc.want}, refs)
		})
	}
}

func TestScanStreamJSONToolResultImages(t *testing.T) {
	// A screenshot larger than any text result still comes through.
	shot := strings.Repeat("A", 1024*1024)
	input := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"Page"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + shot + `"}},{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"plain"}]}}
{"type":"result","result":"OK","session_id":"s1","is_error":false}
`
	texts := map[string]string{}
	images := map[string][]string{}
	_, err := scanStreamJSON(strings.NewReader(input), streamCallbacks{
		onToolResult: func(id, out string, _ bool, imgs []string) { texts[id], images[id] = out, imgs },
	})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"t1": "Page", "t2": "plain"}, texts)
	require.Equal(t, map[string][]string{"t1": {shot}, "t2": nil}, images)
}
