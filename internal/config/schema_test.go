package config

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type SchemaSuite struct {
	suite.Suite
}

func TestSchemaSuite(t *testing.T) {
	suite.Run(t, new(SchemaSuite))
}

func (s *SchemaSuite) TestGlobalConfigSchemaReturnsNonNil() {
	schema := GlobalConfigSchema()
	require.NotNil(s.T(), schema)
	require.Equal(s.T(), "object", schema.Type)
	require.NotEmpty(s.T(), schema.Properties)
}

func (s *SchemaSuite) TestGlobalConfigSchemaSingleton() {
	schema1 := GlobalConfigSchema()
	schema2 := GlobalConfigSchema()
	// Same pointer — singleton behavior via sync.Once.
	require.Same(s.T(), schema1, schema2)
}

func (s *SchemaSuite) TestTopLevelProperties() {
	schema := GlobalConfigSchema()
	expectedKeys := []string{
		"claude_model", "claude_bin_path",
		"claude_code_oauth_token", "anthropic_api_key", "anthropic_base_url",
		"container_image", "container_base_image", "chrome_base_image", "container_memory_mb", "container_cpus",
		"container_timeout_sec", "keep_mcp_configs",
		"container_image_autobuild",
		"claude_batch_disallowed_tools", "claude_retry",
		"browser", "memory", "playground_share", "editor", "backup", "pprof", "dictation", "review",
		"extra_dirs", "mounts", "copy_files",
		"proxies",
		"platforms",
		"discord_token", "discord_app_id", "discord_guild_id",
		"slack_bot_token", "slack_app_token",
		"envs",
		"log_level", "log_format", "log_file",
		"api_addr", "api_advertise_url", "db_path", "poll_interval_sec",
		"desktop", "workflow_bash_local",
		"gates",
	}
	for _, key := range expectedKeys {
		s.Run(key, func() {
			require.Contains(s.T(), schema.Properties, key)
		})
	}
}

func (s *SchemaSuite) TestClaudeModelHasEnum() {
	prop := GlobalConfigSchema().Properties["claude_model"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "string", prop.Type)
	require.NotEmpty(s.T(), prop.Enum)
	// Should contain the empty string (for "no override") plus model names.
	require.Contains(s.T(), prop.Enum, "")
}

func (s *SchemaSuite) TestClaudeEffortHasEnum() {
	prop := GlobalConfigSchema().Properties["claude_effort"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "string", prop.Type)
	require.Equal(s.T(), "Claude", prop.XSection)
	// Empty string (no override, model default) plus the effort levels.
	require.Equal(s.T(), []any{"", "low", "medium", "high", "xhigh", "max"}, prop.Enum)
}

func (s *SchemaSuite) TestContainerMemoryMBIsInteger() {
	prop := GlobalConfigSchema().Properties["container_memory_mb"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "integer", prop.Type)
	require.Equal(s.T(), 2048, prop.Default)
}

func (s *SchemaSuite) TestDiscordTokenIsSecret() {
	prop := GlobalConfigSchema().Properties["discord_token"]
	require.NotNil(s.T(), prop)
	require.True(s.T(), prop.XSecret)
}

func (s *SchemaSuite) TestBrowserNestedObject() {
	prop := GlobalConfigSchema().Properties["browser"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.NotNil(s.T(), prop.Properties)
	require.Contains(s.T(), prop.Properties, "enabled")
	require.Contains(s.T(), prop.Properties, "chrome_image")

	enabled := prop.Properties["enabled"]
	require.Equal(s.T(), "boolean", enabled.Type)
	require.Equal(s.T(), true, enabled.Default)

	chromeImage := prop.Properties["chrome_image"]
	require.Equal(s.T(), "string", chromeImage.Type)
	require.Equal(s.T(), "loop-chrome:latest", chromeImage.XPlaceholder)

	// The settings UI renders straight off the schema, so the sidecar's
	// resource caps are only reachable without hand-editing config.json if
	// they are declared here.
	memoryMB := prop.Properties["memory_mb"]
	require.Equal(s.T(), "integer", memoryMB.Type)
	require.Equal(s.T(), 2048, memoryMB.Default)

	cpus := prop.Properties["cpus"]
	require.Equal(s.T(), "number", cpus.Type)
	require.Equal(s.T(), 1.0, cpus.Default)
	require.Equal(s.T(), 0.5, cpus.XStep)
}

// The settings UI renders straight off the schema, so a field missing here
// is a field the user cannot set without hand-editing config.json.
func (s *SchemaSuite) TestCookieImportNestedObject() {
	prop := GlobalConfigSchema().Properties["browser"].Properties["cookie_import"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	for _, key := range []string{"source", "domains", "auto"} {
		require.Contains(s.T(), prop.Properties, key)
	}
	require.Equal(s.T(), "string", prop.Properties["domains"].Items.Type)
	require.Equal(s.T(), false, prop.Properties["auto"].Default)
}

func (s *SchemaSuite) TestPlaygroundShareNestedObject() {
	prop := GlobalConfigSchema().Properties["playground_share"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Equal(s.T(), "Playground Share", prop.XSection)
	require.Contains(s.T(), prop.Properties, "enabled")

	enabled := prop.Properties["enabled"]
	require.Equal(s.T(), "boolean", enabled.Type)
	require.Equal(s.T(), false, enabled.Default)
}

func (s *SchemaSuite) TestPRNestedObject() {
	prop := GlobalConfigSchema().Properties["pr"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Equal(s.T(), "PR", prop.XSection)
	events := prop.Properties["events"].Properties
	require.Equal(s.T(), true, events[PREventChecksFailed].Properties["enabled"].Default)
	require.Equal(s.T(), false, events[PREventConflict].Properties["enabled"].Default)
	require.Equal(s.T(), "textarea", events[PREventComments].Properties["prompt"].XWidget)
	// The behind event sends no prompt: it's only a switch.
	require.Equal(s.T(), []string{"enabled"}, slices.Collect(maps.Keys(events[PREventBehind].Properties)))
	require.Equal(s.T(), false, events[PREventBehind].Properties["enabled"].Default)
	for _, ev := range PRPromptEvents {
		require.Equal(s.T(), PREventBuiltinPrompt(ev), events[ev].Properties["prompt"].XBuiltin, ev)
		require.NotEmpty(s.T(), events[ev].Properties["prompt"].XBuiltin, ev)
		require.Equal(s.T(), "prompt_path", events[ev].Properties["prompt"].XFileField, ev)
		require.Equal(s.T(), "pr-events", events[ev].Properties["prompt"].XFileDir, ev)
		require.Contains(s.T(), events[ev].Properties["prompt_path"].Description, "~/.loop/pr-events/", ev)
		require.Contains(s.T(), events[ev].Properties["prompt_path"].XProjectDescription, "project's .loop/pr-events/", ev)
	}
	require.Equal(s.T(), DefaultPRMaxAttempts, prop.Properties["max_attempts"].Default)
	require.Equal(s.T(), DefaultPRPollSec, prop.Properties["poll_sec"].Default)
	require.Equal(s.T(), []any{"", "squash", "merge", "rebase"}, prop.Properties["merge_method"].Enum)
}

func (s *SchemaSuite) TestBackupNestedObject() {
	prop := GlobalConfigSchema().Properties["backup"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Equal(s.T(), "Backup", prop.XSection)
	require.True(s.T(), prop.XGlobalOnly)
	for _, key := range []string{"enabled", "path", "times_per_day", "keep_last", "keep_daily", "keep_weekly", "keep_monthly", "recipient"} {
		require.Contains(s.T(), prop.Properties, key)
	}
	require.Equal(s.T(), "integer", prop.Properties["times_per_day"].Type)
	require.Equal(s.T(), DefaultBackupTimesPerDay, prop.Properties["times_per_day"].Default)
	require.Equal(s.T(), DefaultBackupKeepMonthly, prop.Properties["keep_monthly"].Default)
}

func (s *SchemaSuite) TestPprofNestedObject() {
	prop := GlobalConfigSchema().Properties["pprof"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Equal(s.T(), "Profiling", prop.XSection)
	require.True(s.T(), prop.XGlobalOnly)
	require.Equal(s.T(), false, prop.Properties["enabled"].Default)
	require.Equal(s.T(), DefaultPprofAddr, prop.Properties["addr"].Default)
}

func (s *SchemaSuite) TestDictationNestedObject() {
	prop := GlobalConfigSchema().Properties["dictation"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "Dictation", prop.XSection)
	require.True(s.T(), prop.XGlobalOnly)
	require.Equal(s.T(), []any{DefaultDictationModel, "large-v3-turbo"}, prop.Properties["model"].Enum)
	require.Equal(s.T(), DefaultDictationModel, prop.Properties["model"].Default)
	lang := prop.Properties["language"]
	require.Equal(s.T(), DefaultDictationLanguage, lang.Default)
	require.Equal(s.T(), DefaultDictationLanguage, lang.Enum[0], "auto comes first")
	require.Len(s.T(), lang.Enum, len(DictationLanguages())+1)
	require.Contains(s.T(), lang.Enum, "ro")
	require.Equal(s.T(), "Romanian (ro)", lang.XEnumLabels["ro"])
	require.Equal(s.T(), "Detect automatically", lang.XEnumLabels[DefaultDictationLanguage])
	require.Equal(s.T(), "array", prop.Properties["send_phrases"].Type)
	require.Equal(s.T(), DefaultDictationIdleStopSec, prop.Properties["idle_stop_sec"].Default)
	require.Equal(s.T(), 0, prop.Properties["threads"].Default)
}

func (s *SchemaSuite) TestLearnNestedObject() {
	prop := GlobalConfigSchema().Properties["learn"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "Learn", prop.XSection)
	for _, k := range []string{"enabled", "min_turns", "model", "effort", "prompt"} {
		require.Contains(s.T(), prop.Properties, k)
	}
	require.Equal(s.T(), 3, prop.Properties["min_turns"].Default)
	root := GlobalConfigSchema().Properties
	require.Equal(s.T(), root["claude_model"].Enum, prop.Properties["model"].Enum)
	require.Equal(s.T(), root["claude_effort"].Enum, prop.Properties["effort"].Enum)
}

func (s *SchemaSuite) TestExplainNestedObject() {
	prop := GlobalConfigSchema().Properties["explain"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "Explain", prop.XSection)
	for _, k := range []string{"enabled", "model", "effort", "prompt"} {
		require.Contains(s.T(), prop.Properties, k)
	}
	require.Equal(s.T(), false, prop.Properties["enabled"].Default)
	root := GlobalConfigSchema().Properties
	require.Equal(s.T(), root["claude_model"].Enum, prop.Properties["model"].Enum)
	require.Equal(s.T(), root["claude_effort"].Enum, prop.Properties["effort"].Enum)
}

func (s *SchemaSuite) TestMemoryNestedObject() {
	prop := GlobalConfigSchema().Properties["memory"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Contains(s.T(), prop.Properties, "enabled")
	require.Contains(s.T(), prop.Properties, "paths")
	require.Contains(s.T(), prop.Properties, "reindex_interval_sec")
	require.Contains(s.T(), prop.Properties, "embeddings")

	paths := prop.Properties["paths"]
	require.Equal(s.T(), "array", paths.Type)
	require.NotNil(s.T(), paths.Items)
	require.Equal(s.T(), "string", paths.Items.Type)

	embeddings := prop.Properties["embeddings"]
	require.Equal(s.T(), "object", embeddings.Type)
	require.Contains(s.T(), embeddings.Properties, "provider")
	require.Contains(s.T(), embeddings.Properties, "model")
}

func (s *SchemaSuite) TestGlobalOnlyFields() {
	schema := GlobalConfigSchema()
	globalOnlyKeys := []string{
		"platforms",
		"discord_token", "discord_app_id", "discord_guild_id",
		"slack_bot_token", "slack_app_token",
		"log_level", "log_format", "log_file",
		"container_timeout_sec", "container_base_image", "chrome_base_image",
		"api_addr", "db_path", "poll_interval_sec",
	}
	for _, key := range globalOnlyKeys {
		s.Run(key, func() {
			prop := schema.Properties[key]
			require.NotNil(s.T(), prop)
			require.True(s.T(), prop.XGlobalOnly, "expected x-global-only for %s", key)
		})
	}
}

func (s *SchemaSuite) TestInheritMountsIsProjectOnly() {
	prop := GlobalConfigSchema().Properties["inherit_mounts"]
	require.NotNil(s.T(), prop)
	require.True(s.T(), prop.XProjectOnly)
	require.False(s.T(), prop.XGlobalOnly)
	require.Equal(s.T(), "boolean", prop.Type)
	require.Equal(s.T(), true, prop.Default)
}

func (s *SchemaSuite) TestNonGlobalOnlyFields() {
	schema := GlobalConfigSchema()
	// These fields should NOT have x-global-only set.
	nonGlobalKeys := []string{
		"claude_model", "claude_bin_path",
		"container_image", "container_image_autobuild",
		"container_memory_mb", "container_cpus",
		"claude_batch_disallowed_tools", "claude_retry",
		"browser", "memory", "review", "extra_dirs", "mounts", "copy_files", "envs",
		"proxies",
	}
	for _, key := range nonGlobalKeys {
		s.Run(key, func() {
			prop := schema.Properties[key]
			require.NotNil(s.T(), prop)
			require.False(s.T(), prop.XGlobalOnly, "expected no x-global-only for %s", key)
		})
	}
}

func (s *SchemaSuite) TestProxiesProperties() {
	prop := GlobalConfigSchema().Properties["proxies"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)

	tests := []struct {
		key      string
		wantType string
	}{
		{key: "http_proxy", wantType: "string"},
		{key: "https_proxy", wantType: "string"},
		{key: "no_proxy", wantType: "array"},
	}
	for _, tt := range tests {
		s.Run(tt.key, func() {
			child := prop.Properties[tt.key]
			require.NotNil(s.T(), child)
			require.Equal(s.T(), tt.wantType, child.Type)
		})
	}
}

func (s *SchemaSuite) TestSecretFields() {
	schema := GlobalConfigSchema()
	secretKeys := []string{
		"discord_token",
		"claude_code_oauth_token",
		"anthropic_api_key",
		"slack_bot_token",
		"slack_app_token",
	}
	for _, key := range secretKeys {
		s.Run(key, func() {
			prop := schema.Properties[key]
			require.NotNil(s.T(), prop)
			require.True(s.T(), prop.XSecret, "expected x-secret for %s", key)
		})
	}
}

func (s *SchemaSuite) TestContainerCPUsHasStep() {
	prop := GlobalConfigSchema().Properties["container_cpus"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "number", prop.Type)
	require.Equal(s.T(), 0.5, prop.XStep)
	require.Equal(s.T(), 1.0, prop.Default)
}

func (s *SchemaSuite) TestEnvsHasAdditionalProperties() {
	prop := GlobalConfigSchema().Properties["envs"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.NotNil(s.T(), prop.AdditionalProperties)
	require.Equal(s.T(), "string", prop.AdditionalProperties.Type)
}

func (s *SchemaSuite) TestLogLevelEnum() {
	prop := GlobalConfigSchema().Properties["log_level"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "string", prop.Type)
	require.Equal(s.T(), []any{"info", "debug", "warn", "error"}, prop.Enum)
}

func (s *SchemaSuite) TestDesktopNestedObject() {
	prop := GlobalConfigSchema().Properties["desktop"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.True(s.T(), prop.XGlobalOnly, "desktop should be global-only")
	require.True(s.T(), prop.XAutoSave, "desktop should have x-auto-save")
	require.Equal(s.T(), "Desktop", prop.XSection)
	require.Contains(s.T(), prop.Properties, "theme")
	require.Contains(s.T(), prop.Properties, "font_sizes")
	require.Contains(s.T(), prop.Properties, "stop_daemon_on_quit")

	// The sidebar's pill kinds, as app/src/components/sidebar/pills.ts lists them.
	pills := prop.Properties["hidden_pills"]
	require.NotNil(s.T(), pills)
	require.Equal(s.T(), "array", pills.Type)
	require.Equal(s.T(), []any{"gate", "rev", "ask", "plan", "trust", "ci", "conflict", "comment"}, pills.Items.Enum)

	// The composer's send modes, as app/src/api/channels.ts MessageDelivery lists them.
	sendMode := prop.Properties["send_mode"]
	require.NotNil(s.T(), sendMode)
	require.Equal(s.T(), []any{"queue", "add", "steer"}, sendMode.Enum)
	require.Equal(s.T(), "queue", sendMode.Default)
}

func (s *SchemaSuite) TestGatesNestedObject() {
	prop := GlobalConfigSchema().Properties["gates"]
	require.NotNil(s.T(), prop)
	require.Equal(s.T(), "object", prop.Type)
	require.Equal(s.T(), "Gates", prop.XSection)

	require.Contains(s.T(), prop.Properties, "rate_limits")
	require.Contains(s.T(), prop.Properties, "audit")
	require.Contains(s.T(), prop.Properties, "agentgate")
	require.Contains(s.T(), prop.Properties, "docker_proxy")

	rate := prop.Properties["rate_limits"]
	require.Equal(s.T(), "object", rate.Type)
	require.Contains(s.T(), rate.Properties, "pending")
	require.Contains(s.T(), rate.Properties, "per_minute")
	require.Contains(s.T(), rate.Properties, "total")
	require.Equal(s.T(), "integer", rate.Properties["per_minute"].Type)

	audit := prop.Properties["audit"]
	require.Equal(s.T(), "object", audit.Type)
	require.Equal(s.T(), "integer", audit.Properties["retention_days"].Type)
	require.Equal(s.T(), "boolean", audit.Properties["verbose"].Type)

	ag := prop.Properties["agentgate"]
	require.Equal(s.T(), "object", ag.Type)
	require.Equal(s.T(), "boolean", ag.Properties["enabled"].Type)
	require.Equal(s.T(), []any{"allow", "deny", "approve"}, ag.Properties["default_decision"].Enum)

	pathRules := ag.Properties["path_rules"]
	require.Equal(s.T(), "array", pathRules.Type)
	require.NotNil(s.T(), pathRules.Items)
	require.Equal(s.T(), "object", pathRules.Items.Type)
	require.Contains(s.T(), pathRules.Items.Properties, "pattern")
	require.Equal(s.T(), []any{"allow", "deny", "approve"}, pathRules.Items.Properties["decision"].Enum)

	cmdRules := ag.Properties["command_rules"]
	require.Equal(s.T(), "array", cmdRules.Type)
	require.Equal(s.T(), "array", cmdRules.Items.Properties["commands"].Type)
	require.Equal(s.T(), "string", cmdRules.Items.Properties["commands"].Items.Type)
	require.Equal(s.T(), "array", cmdRules.Items.Properties["args_patterns"].Type)

	fileRules := ag.Properties["file_rules"]
	require.Equal(s.T(), "array", fileRules.Type)
	require.Contains(s.T(), fileRules.Items.Properties, "paths")
	require.Contains(s.T(), fileRules.Items.Properties, "operations")

	dp := prop.Properties["docker_proxy"]
	require.Equal(s.T(), "object", dp.Type)
	require.Equal(s.T(), "boolean", dp.Properties["enabled"].Type)
	require.Equal(s.T(), []any{"allow", "deny", "approve"}, dp.Properties["default_decision"].Enum)

	httpRules := dp.Properties["http_rules"]
	require.Equal(s.T(), "array", httpRules.Type)
	require.Contains(s.T(), httpRules.Items.Properties, "methods")
	require.Contains(s.T(), httpRules.Items.Properties, "paths")
	require.Equal(s.T(), []any{"allow", "deny", "approve"}, httpRules.Items.Properties["decision"].Enum)

	bodyRules := dp.Properties["body_rules"]
	require.Equal(s.T(), "array", bodyRules.Type)
	require.Contains(s.T(), bodyRules.Items.Properties, "applies_to")
	require.Contains(s.T(), bodyRules.Items.Properties, "content_types")
	require.Equal(s.T(), "integer", bodyRules.Items.Properties["max_body_bytes"].Type)
	require.Equal(s.T(), []any{"allow", "deny", "approve"}, bodyRules.Items.Properties["decision"].Enum)

	jsonChecks := bodyRules.Items.Properties["json_checks"]
	require.Equal(s.T(), "array", jsonChecks.Type)
	require.NotNil(s.T(), jsonChecks.Items)
	require.Equal(s.T(), "object", jsonChecks.Items.Type)
	require.Contains(s.T(), jsonChecks.Items.Properties, "path")
	require.Equal(s.T(), []any{"source_path_in", "source_path_not_in", "path_in", "equals", "contains_any", "starts_with_any", "not_in", "capability_not_in", "present", "empty_array"}, jsonChecks.Items.Properties["op"].Enum)
	require.Equal(s.T(), "array", jsonChecks.Items.Properties["values"].Type)
	require.Equal(s.T(), "string", jsonChecks.Items.Properties["values"].Items.Type)
}

func (s *SchemaSuite) TestSectionAssignment() {
	schema := GlobalConfigSchema()
	sectionChecks := map[string]string{
		"claude_model":              "Claude",
		"claude_code_oauth_token":   "Authentication",
		"container_image":           "Container",
		"container_image_autobuild": "Container",
		"proxies":                   "Proxies",
		"claude_retry":              "Claude",
		"api_advertise_url":         "API",
		"review":                    "Review",
		"browser":                   "Browser",
		"memory":                    "Memory",
		"extra_dirs":                "Workspace",
		"platforms":                 "Platforms",
		"discord_token":             "Discord",
		"slack_bot_token":           "Slack",
		"envs":                      "Environment",
		"log_level":                 "Logging",
		"api_addr":                  "API",
		"gates":                     "Gates",
	}
	for key, expectedSection := range sectionChecks {
		s.Run(key, func() {
			prop := schema.Properties[key]
			require.NotNil(s.T(), prop)
			require.Equal(s.T(), expectedSection, prop.XSection)
		})
	}
}

func (s *SchemaSuite) TestCLIConfigMountHints() {
	tests := []struct {
		goos string
		glab string
	}{
		{goos: "darwin", glab: "~/Library/Application Support/glab-cli:~/.config/glab-cli"},
		{goos: "linux", glab: "~/.config/glab-cli:~/.config/glab-cli"},
	}
	for _, tt := range tests {
		s.Run(tt.goos, func() {
			props := buildSchema(tt.goos).Properties
			gh := props["github"].Properties["mount_gh_config"]
			require.Equal(s.T(), "~/.config/gh:~/.config/gh", gh.XMount)
			require.Empty(s.T(), gh.XMountSource)
			glab := props["gitlab"].Properties["mount_glab_config"]
			require.Equal(s.T(), tt.glab, glab.XMount)
			require.Equal(s.T(), "gitlab.glab_config_dir", glab.XMountSource)
		})
	}
}

func (s *SchemaSuite) TestGlabConfigMount() {
	require.Equal(s.T(), "~/glab-work:~/.config/glab-cli", GlabConfigMount("darwin", "~/glab-work"))
	require.Equal(s.T(), "~/.config/glab-cli:~/.config/glab-cli", GlabConfigMount("linux", ""))
}
