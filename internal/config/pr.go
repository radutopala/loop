package config

import (
	"errors"
	"path/filepath"
	"slices"
)

// Defaults for the pr block.
const (
	DefaultPRMaxAttempts = 3
	DefaultPRPollSec     = 30
	DefaultPRIdlePollSec = 300
)

// PRMergeMethods are the merge methods pr.merge_method accepts.
var PRMergeMethods = []string{"squash", "merge", "rebase"}

// PR events: what the watcher sees on a thread's PR/MR that sends the
// thread's agent a prompt.
const (
	// PREventChecksFailed: checks failed on the agent's own commit.
	PREventChecksFailed = "checks_failed"
	// PREventConflict: the PR/MR conflicts with its base.
	PREventConflict = "conflict"
	// PREventComments: new review comments.
	PREventComments = "comments"
)

// PREvents are the PR events, in the order they're shown.
var PREvents = []string{PREventChecksFailed, PREventConflict, PREventComments}

// prEventBuiltinPrompts are each event's text when the config has none:
// Go templates on prwatch.PromptData.
// One line per paragraph: the chat renders each newline as a line break.
var prEventBuiltinPrompts = map[string]string{
	PREventChecksFailed: "CI failed on {{short .HeadSHA}} for {{.Label}}.\n{{.Failures}}\n" +
		"Fix the cause, commit and push. If the failure is unrelated to this branch " +
		"(flaky test, infra, base branch), don't change code — re-run it with {{.RerunCommand}} and say why.\n",
	PREventConflict: "{{.Label}} conflicts with {{.Base}}.\n\n" +
		"Merge the latest {{.Base}} into {{.Branch}}, resolve the conflicts, run the tests, commit and push. " +
		"If both sides changed the same behaviour and the right result isn't clear, don't guess: stop and say what needs deciding.\n",
	PREventComments: "New review comments on {{.Label}}:\n{{.Comments}}\n" +
		"Address each: where it's right, change the code, commit and push. " +
		"Reply on its thread with what you did, or why you didn't.\n",
}

// PREventBuiltinPrompt returns the event's built-in prompt, "" for an
// unknown event.
func PREventBuiltinPrompt(event string) string {
	return prEventBuiltinPrompts[event]
}

// PRConfig is how Loop watches a thread's PR/MR: which events send the
// thread's agent a prompt and with what text, how many fixes a PR/MR gets,
// the method "merge when ready" uses (empty: the first the repo allows,
// squash first), and how often checks are polled while they run and an open
// PR/MR otherwise. Layered per global/project the same way as ReviewConfig.
type PRConfig struct {
	Events      PREventsConfig `json:"events"`
	MaxAttempts int            `json:"max_attempts"`
	MergeMethod string         `json:"merge_method"`
	PollSec     int            `json:"poll_sec"`
	IdlePollSec int            `json:"idle_poll_sec"`
}

// PREventsConfig is the config of each PR event.
type PREventsConfig struct {
	ChecksFailed PREventConfig `json:"checks_failed"`
	Conflict     PREventConfig `json:"conflict"`
	Comments     PREventConfig `json:"comments"`
}

// Event returns the config of the event name, the zero value for an
// unknown one.
func (c PREventsConfig) Event(name string) PREventConfig {
	switch name {
	case PREventChecksFailed:
		return c.ChecksFailed
	case PREventConflict:
		return c.Conflict
	case PREventComments:
		return c.Comments
	}
	return PREventConfig{}
}

// PREventConfig is whether a PR event sends the agent a prompt, and the
// prompt's text: Prompt, or the file PromptPath names under pr-events/;
// neither is the built-in text.
type PREventConfig struct {
	Enabled    bool   `json:"enabled"`
	Prompt     string `json:"prompt"`
	PromptPath string `json:"prompt_path"`
	// ProjectDir is the project whose config set the text, "" when the
	// global config did: PromptPath is looked up in its .loop/pr-events/
	// first.
	ProjectDir string `json:"-"`
}

// Custom reports whether the event has text of its own.
func (c PREventConfig) Custom() bool {
	return c.Prompt != "" || c.PromptPath != ""
}

// ResolvePrompt returns the event's own text: Prompt, or the file
// PromptPath names under pr-events/. A project's file is looked up in
// {ProjectDir}/.loop/pr-events/, then in {loopDir}/pr-events/; a global
// one only in the latter. Each dir keeps PromptPath inside it.
func (c PREventConfig) ResolvePrompt(name, loopDir string, readFile func(string) ([]byte, error)) (string, error) {
	global := filepath.Join(loopDir, "pr-events")
	if c.ProjectDir == "" || c.PromptPath == "" {
		return resolvePromptField(name, c.Prompt, c.PromptPath, global, readFile)
	}
	text, projectErr := resolvePromptField(name, c.Prompt, c.PromptPath, filepath.Join(c.ProjectDir, ".loop", "pr-events"), readFile)
	if projectErr == nil {
		return text, nil
	}
	text, globalErr := resolvePromptField(name, c.Prompt, c.PromptPath, global, readFile)
	if globalErr == nil {
		return text, nil
	}
	return "", errors.Join(projectErr, globalErr)
}

// jsonPRConfig is the JSON representation, with pointers so an unset value
// inherits the outer layer. It stays comparable: trustedFieldsOf compares
// it with the empty one.
type jsonPRConfig struct {
	Events      *jsonPREventsConfig `json:"events,omitempty"`
	MaxAttempts int                 `json:"max_attempts,omitempty"`
	MergeMethod string              `json:"merge_method,omitempty"`
	PollSec     int                 `json:"poll_sec,omitempty"`
	IdlePollSec int                 `json:"idle_poll_sec,omitempty"`
}

type jsonPREventsConfig struct {
	ChecksFailed *jsonPREventConfig `json:"checks_failed,omitempty"`
	Conflict     *jsonPREventConfig `json:"conflict,omitempty"`
	Comments     *jsonPREventConfig `json:"comments,omitempty"`
}

type jsonPREventConfig struct {
	Enabled    *bool  `json:"enabled,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	PromptPath string `json:"prompt_path,omitempty"`
}

// DefaultPRConfig is the pr block when no config sets it: only failed
// checks send the agent a prompt.
func DefaultPRConfig() PRConfig {
	return PRConfig{
		Events:      PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}},
		MaxAttempts: DefaultPRMaxAttempts, PollSec: DefaultPRPollSec,
		IdlePollSec: DefaultPRIdlePollSec,
	}
}

// prConfigOf returns the global pr block with its defaults filled in.
func prConfigOf(jc *jsonPRConfig) PRConfig {
	return DefaultPRConfig().overlay(jc, "")
}

// overlay returns c with the fields jc sets on top, jc being the config of
// the project at projectDir, or the global one for "". A non-positive count
// and an unknown merge method are ignored.
func (c PRConfig) overlay(jc *jsonPRConfig, projectDir string) PRConfig {
	if jc == nil {
		return c
	}
	if e := jc.Events; e != nil {
		c.Events.ChecksFailed = c.Events.ChecksFailed.overlay(e.ChecksFailed, projectDir)
		c.Events.Conflict = c.Events.Conflict.overlay(e.Conflict, projectDir)
		c.Events.Comments = c.Events.Comments.overlay(e.Comments, projectDir)
	}
	if jc.MaxAttempts > 0 {
		c.MaxAttempts = jc.MaxAttempts
	}
	if slices.Contains(PRMergeMethods, jc.MergeMethod) {
		c.MergeMethod = jc.MergeMethod
	}
	if jc.PollSec > 0 {
		c.PollSec = jc.PollSec
	}
	if jc.IdlePollSec > 0 {
		c.IdlePollSec = jc.IdlePollSec
	}
	return c
}

// overlay returns c with what jc, from the project at projectDir or the
// global config for "", sets on top. Text replaces text whichever kind each
// layer used.
func (c PREventConfig) overlay(jc *jsonPREventConfig, projectDir string) PREventConfig {
	if jc == nil {
		return c
	}
	if jc.Enabled != nil {
		c.Enabled = *jc.Enabled
	}
	if jc.Prompt != "" || jc.PromptPath != "" {
		c.Prompt, c.PromptPath, c.ProjectDir = jc.Prompt, jc.PromptPath, projectDir
	}
	return c
}

// inParent returns the events with the text a worktree's own config set
// looked up in its parent project instead, whose checkout holds the
// project's .loop/pr-events/.
func (c PREventsConfig) inParent(worktreeDir, parentDir string) PREventsConfig {
	for _, e := range []*PREventConfig{&c.ChecksFailed, &c.Conflict, &c.Comments} {
		if e.ProjectDir == worktreeDir {
			e.ProjectDir = parentDir
		}
	}
	return c
}
