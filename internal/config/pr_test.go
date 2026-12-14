package config

import (
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type PRConfigSuite struct {
	suite.Suite
}

func TestPRConfigSuite(t *testing.T) {
	suite.Run(t, new(PRConfigSuite))
}

func (s *PRConfigSuite) TestLoad() {
	off := false
	defaults := DefaultPRConfig()
	tests := []struct {
		name string
		json string
		want PRConfig
	}{
		{"unset", ``, defaults},
		{"empty block", `, "pr": {}`, defaults},
		{"every field", `, "pr": {"events": {"checks_failed": {"enabled": false}, "conflict": {"enabled": true, "prompt": "p"}, "comments": {"enabled": true, "prompt_path": "c.md", "authors": ["alice"]}}, "max_attempts": 5, "merge_method": "rebase", "poll_sec": 10, "idle_poll_sec": 60}`,
			PRConfig{
				Events: PREventsConfig{
					ChecksFailed: PREventConfig{Enabled: off},
					Conflict:     PREventConfig{Enabled: true, Prompt: "p"},
					Comments:     PREventConfig{Enabled: true, PromptPath: "c.md", Authors: []string{"alice"}},
				},
				MaxAttempts: 5, MergeMethod: "rebase", PollSec: 10, IdlePollSec: 60,
			}},
		{"empty events", `, "pr": {"events": {"conflict": {}, "comments": {}}}`, defaults},
		{"empty authors clear Copilot", `, "pr": {"events": {"comments": {"authors": []}}}`,
			PRConfig{
				Events:      PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Comments: PREventConfig{Authors: []string{}}},
				MaxAttempts: DefaultPRMaxAttempts, PollSec: DefaultPRPollSec, IdlePollSec: DefaultPRIdlePollSec,
			}},
		{"invalid values keep the defaults", `, "pr": {"max_attempts": -1, "merge_method": "octopus", "poll_sec": 0, "idle_poll_sec": -5}`, defaults},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			l := &Loader{
				userHomeDir: func() (string, error) { return "/home/testuser", nil },
				readFile: func(string) ([]byte, error) {
					return []byte(`{"platforms": ["discord"], "discord_token": "t", "discord_app_id": "a"` + tc.json + `}`), nil
				},
			}
			cfg, err := l.load()
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, cfg.PR)
		})
	}
}

func (s *PRConfigSuite) TestCommentAuthors() {
	defaults := DefaultPRConfig()
	tests := []struct {
		name string
		jc   *jsonPRConfig
		want []string
	}{
		{"unset keeps Copilot", &jsonPRConfig{Events: &jsonPREventsConfig{Comments: &jsonPRCommentsConfig{Enabled: new(true)}}}, []string{DefaultPRCommentAuthor}},
		{"a list replaces it", &jsonPRConfig{Events: &jsonPREventsConfig{Comments: &jsonPRCommentsConfig{Authors: []string{"alice", "renovate[bot]"}}}}, []string{"alice", "renovate[bot]"}},
		{"an empty list clears it", &jsonPRConfig{Events: &jsonPREventsConfig{Comments: &jsonPRCommentsConfig{Authors: []string{}}}}, []string{}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			got := defaults.overlay(tc.jc, "/proj")
			require.Equal(s.T(), tc.want, got.Events.Comments.Authors)
		})
	}
	// The overlay copies the list, so the layer's slice isn't shared.
	authors := []string{"alice"}
	got := defaults.overlay(&jsonPRConfig{Events: &jsonPREventsConfig{Comments: &jsonPRCommentsConfig{Authors: authors}}}, "")
	authors[0] = "mallory"
	require.Equal(s.T(), []string{"alice"}, got.Events.Comments.Authors)
}

func (s *PRConfigSuite) TestOverlayNil() {
	c := PRConfig{Events: PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}}, MaxAttempts: 2}
	require.Equal(s.T(), c, c.overlay(nil, "/proj"))
}

func (s *PRConfigSuite) TestEventOverlay() {
	on, off := true, false
	base := PREventConfig{Enabled: true, Prompt: "global"}
	tests := []struct {
		name string
		jc   *jsonPREventConfig
		dir  string
		want PREventConfig
	}{
		{"unset", nil, "/proj", base},
		{"switch only keeps the text and where it came from", &jsonPREventConfig{Enabled: &off}, "/proj", PREventConfig{Prompt: "global"}},
		{"project path replaces the prompt", &jsonPREventConfig{PromptPath: "p.md"}, "/proj", PREventConfig{Enabled: true, PromptPath: "p.md", ProjectDir: "/proj"}},
		{"project prompt replaces the prompt", &jsonPREventConfig{Enabled: &on, Prompt: "project"}, "/proj", PREventConfig{Enabled: true, Prompt: "project", ProjectDir: "/proj"}},
		{"global path has no project", &jsonPREventConfig{PromptPath: "p.md"}, "", PREventConfig{Enabled: true, PromptPath: "p.md"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, base.overlay(tc.jc, tc.dir))
		})
	}
}

func (s *PRConfigSuite) TestEvent() {
	c := PREventsConfig{
		ChecksFailed: PREventConfig{Prompt: "f"},
		Conflict:     PREventConfig{Prompt: "c"},
		Comments:     PREventConfig{Prompt: "m"},
	}
	require.Equal(s.T(), "f", c.Event(PREventChecksFailed).Prompt)
	require.Equal(s.T(), "c", c.Event(PREventConflict).Prompt)
	require.Equal(s.T(), "m", c.Event(PREventComments).Prompt)
	require.Equal(s.T(), PREventConfig{}, c.Event("nope"))
}

func (s *PRConfigSuite) TestBuiltinPrompt() {
	for _, ev := range PRPromptEvents {
		require.NotEmpty(s.T(), PREventBuiltinPrompt(ev), ev)
	}
	require.Empty(s.T(), PREventBuiltinPrompt(PREventBehind))
	require.Contains(s.T(), PREventBuiltinPrompt(PREventConflict), "{{.Base}}")
	require.Empty(s.T(), PREventBuiltinPrompt("nope"))
}

// TestResolvePromptLookup is where a prompt_path is read: a project's in
// its .loop/pr-events/, then ~/.loop/pr-events/; a global one only there.
func (s *PRConfigSuite) TestResolvePromptLookup() {
	const (
		projectFile = "/proj/.loop/pr-events/c.md"
		globalFile  = "/loop/pr-events/c.md"
	)
	tests := []struct {
		name    string
		c       PREventConfig
		files   []string
		want    string
		wantErr []string
		reads   []string
		file    string
	}{
		{"project file found", PREventConfig{PromptPath: "c.md", ProjectDir: "/proj"}, []string{projectFile, globalFile}, "from " + projectFile, nil, []string{projectFile}, projectFile},
		{"project falls back to the global file", PREventConfig{PromptPath: "c.md", ProjectDir: "/proj"}, []string{globalFile}, "from " + globalFile, nil, []string{projectFile, globalFile}, globalFile},
		{"project file in neither", PREventConfig{PromptPath: "c.md", ProjectDir: "/proj"}, nil, "", []string{"open " + projectFile, "open " + globalFile}, []string{projectFile, globalFile}, ""},
		{"global only looks in the global dir", PREventConfig{PromptPath: "c.md"}, []string{projectFile, globalFile}, "from " + globalFile, nil, []string{globalFile}, globalFile},
		{"global file missing", PREventConfig{PromptPath: "c.md"}, []string{projectFile}, "", []string{"open " + globalFile}, []string{globalFile}, ""},
		{"project prompt text", PREventConfig{Prompt: "p", ProjectDir: "/proj"}, nil, "p", nil, nil, ""},
		{"project escape rejected in each dir", PREventConfig{PromptPath: "../../x.md", ProjectDir: "/proj"}, []string{"/proj/x.md", "/x.md"}, "",
			[]string{"escapes /proj/.loop/pr-events", "escapes /loop/pr-events"}, nil, ""},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			var reads []string
			read := func(path string) ([]byte, error) {
				reads = append(reads, path)
				if slices.Contains(tc.files, path) {
					return []byte("from " + path), nil
				}
				return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
			}
			got, file, err := tc.c.ResolvePrompt("comments", "/loop", read)
			require.Equal(s.T(), tc.reads, reads)
			require.Equal(s.T(), tc.file, file)
			if tc.wantErr != nil {
				for _, want := range tc.wantErr {
					require.ErrorContains(s.T(), err, want)
				}
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, got)
		})
	}
}

// TestProjectPromptDir is the project a merged event's text came from: a
// worktree's own config looks in its parent project, whose checkout holds
// the .loop/pr-events/ files.
func (s *PRConfigSuite) TestProjectPromptDir() {
	const (
		parent   = "/proj"
		worktree = "/proj/.worktrees/wt1"
	)
	copilot := []string{DefaultPRCommentAuthor}
	tests := []struct {
		name     string
		files    map[string]string
		worktree bool
		want     PREventsConfig
	}{
		{"global", map[string]string{}, false,
			PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Comments: PREventConfig{PromptPath: "g.md", Authors: copilot}}},
		{"project", map[string]string{parent: `{"pr": {"events": {"comments": {"prompt_path": "c.md"}}}}`}, false,
			PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Comments: PREventConfig{PromptPath: "c.md", ProjectDir: parent, Authors: copilot}}},
		{"project switch keeps the global text", map[string]string{parent: `{"pr": {"events": {"comments": {"enabled": true}}}}`}, false,
			PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Comments: PREventConfig{Enabled: true, PromptPath: "g.md", Authors: copilot}}},
		{"worktree inherits the parent's", map[string]string{parent: `{"pr": {"events": {"comments": {"prompt_path": "c.md"}}}}`}, true,
			PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Comments: PREventConfig{PromptPath: "c.md", ProjectDir: parent, Authors: copilot}}},
		{"worktree's own looks in the parent", map[string]string{
			parent:   `{"pr": {"events": {"conflict": {"prompt": "p"}}}}`,
			worktree: `{"pr": {"events": {"comments": {"prompt_path": "w.md"}}}}`,
		}, true,
			PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}, Conflict: PREventConfig{Prompt: "p", ProjectDir: parent}, Comments: PREventConfig{PromptPath: "w.md", ProjectDir: parent, Authors: copilot}}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			l := &Loader{readIn: func(_, path string) ([]byte, error) {
				for dir, body := range tc.files {
					if path == filepath.Join(dir, ".loop", "config.json") {
						return []byte(body), nil
					}
				}
				return nil, fs.ErrNotExist
			}}
			main := &Config{PR: DefaultPRConfig()}
			main.PR.Events.Comments.PromptPath = "g.md"
			var (
				merged *Config
				err    error
			)
			if tc.worktree {
				merged, err = l.loadWorktreeProjectConfig(worktree, parent, main)
			} else {
				merged, err = l.loadProjectConfig(parent, main)
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, merged.PR.Events)
		})
	}
}

func (s *PRConfigSuite) TestResolvePrompt() {
	read := func(path string) ([]byte, error) { return []byte("from " + path), nil }
	tests := []struct {
		name    string
		c       PREventConfig
		want    string
		wantErr string
	}{
		{"prompt", PREventConfig{Prompt: "p"}, "p", ""},
		{"path", PREventConfig{PromptPath: "x.md"}, "from /loop/pr-events/x.md", ""},
		{"both", PREventConfig{Prompt: "p", PromptPath: "x.md"}, "", "mutually exclusive"},
		{"escape", PREventConfig{PromptPath: "../x.md"}, "", "escapes"},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.c.Prompt != "" || tc.c.PromptPath != "", tc.c.Custom())
			got, _, err := tc.c.ResolvePrompt("conflict", "/loop", read)
			if tc.wantErr != "" {
				require.ErrorContains(s.T(), err, tc.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, got)
		})
	}
}

func (s *PRConfigSuite) TestTrustedOnlyWhenSet() {
	pc, err := parseProjectConfig([]byte(`{"pr": {}}`))
	require.NoError(s.T(), err)
	require.Nil(s.T(), trustedFieldsOf(pc).PR)

	pc, err = parseProjectConfig([]byte(`{"pr": {"poll_sec": 5}}`))
	require.NoError(s.T(), err)
	require.Equal(s.T(), &jsonPRConfig{PollSec: 5}, trustedFieldsOf(pc).PR)
}
