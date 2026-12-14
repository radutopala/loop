package config

import (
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
		{"every field", `, "pr": {"events": {"checks_failed": {"enabled": false}, "conflict": {"enabled": true, "prompt": "p"}, "comments": {"enabled": true, "prompt_path": "c.md"}}, "max_attempts": 5, "merge_method": "rebase", "poll_sec": 10, "idle_poll_sec": 60}`,
			PRConfig{
				Events: PREventsConfig{
					ChecksFailed: PREventConfig{Enabled: off},
					Conflict:     PREventConfig{Enabled: true, Prompt: "p"},
					Comments:     PREventConfig{Enabled: true, PromptPath: "c.md"},
				},
				MaxAttempts: 5, MergeMethod: "rebase", PollSec: 10, IdlePollSec: 60,
			}},
		{"empty events", `, "pr": {"events": {"conflict": {}}}`, defaults},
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

func (s *PRConfigSuite) TestOverlayNil() {
	c := PRConfig{Events: PREventsConfig{ChecksFailed: PREventConfig{Enabled: true}}, MaxAttempts: 2}
	require.Equal(s.T(), c, c.overlay(nil))
}

func (s *PRConfigSuite) TestEventOverlay() {
	on, off := true, false
	base := PREventConfig{Enabled: true, Prompt: "global"}
	tests := []struct {
		name string
		jc   *jsonPREventConfig
		want PREventConfig
	}{
		{"unset", nil, base},
		{"switch only keeps the text", &jsonPREventConfig{Enabled: &off}, PREventConfig{Prompt: "global"}},
		{"path replaces the prompt", &jsonPREventConfig{PromptPath: "p.md"}, PREventConfig{Enabled: true, PromptPath: "p.md"}},
		{"prompt replaces the prompt", &jsonPREventConfig{Enabled: &on, Prompt: "project"}, PREventConfig{Enabled: true, Prompt: "project"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, base.overlay(tc.jc))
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
	for _, ev := range PREvents {
		require.NotEmpty(s.T(), PREventBuiltinPrompt(ev), ev)
	}
	require.Contains(s.T(), PREventBuiltinPrompt(PREventConflict), "{{.Base}}")
	require.Empty(s.T(), PREventBuiltinPrompt("nope"))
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
			got, err := tc.c.ResolvePrompt("conflict", "/loop", read)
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
