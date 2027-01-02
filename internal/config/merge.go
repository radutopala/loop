// merge.go holds the project-config loading and merge logic that layers
// project-level .loop/config.json overrides onto the global Config.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/types"
)

// projectGitHubConfig is the project layer's github block; MountGHConfig is
// a pointer so an unset value keeps the global one. It needs trust.
type projectGitHubConfig struct {
	GHUser        string `json:"gh_user"`
	MountGHConfig *bool  `json:"mount_gh_config"`
}

// projectGitLabConfig is the project layer's gitlab block. Both fields need
// trust: they hand glab's credentials to the agent or pick where glab reads
// them from.
type projectGitLabConfig struct {
	GlabConfigDir   string `json:"glab_config_dir"`
	MountGlabConfig *bool  `json:"mount_glab_config"`
}

// projectConfig is the structure for project-specific .loop/config.json files.
type projectConfig struct {
	Mounts                     []string                   `json:"mounts"`
	InheritMounts              *bool                      `json:"inherit_mounts"`
	Proxies                    ProxiesConfig              `json:"proxies"`
	CopyFiles                  []string                   `json:"copy_files"`
	Envs                       map[string]any             `json:"envs"`
	MCP                        *jsonMCPConfig             `json:"mcp"`
	ClaudeModel                string                     `json:"claude_model"`
	ClaudeEffort               string                     `json:"claude_effort"`
	ClaudeBinPath              string                     `json:"claude_bin_path"`
	ClaudeBatchDisallowedTools []string                   `json:"claude_batch_disallowed_tools"`
	ClaudePromptSuggestions    *bool                      `json:"claude_prompt_suggestions"`
	ClaudeRetry                *jsonAgentRetryConfig      `json:"claude_retry"`
	ClaudeCodeOAuthToken       string                     `json:"claude_code_oauth_token"`
	AnthropicAPIKey            string                     `json:"anthropic_api_key"`
	AnthropicBaseURL           string                     `json:"anthropic_base_url"`
	ContainerImage             string                     `json:"container_image"`
	ContainerImageAutobuild    *bool                      `json:"container_image_autobuild"`
	ShellIdleSec               *int                       `json:"shell_idle_sec"`
	ContainerMemoryMB          *int64                     `json:"container_memory_mb"`
	ContainerCPUs              *float64                   `json:"container_cpus"`
	KeepMCPConfigs             *bool                      `json:"keep_mcp_configs"`
	Browser                    *jsonBrowserConfig         `json:"browser"`
	TaskTemplates              []TaskTemplate             `json:"task_templates"`
	Workflows                  []WorkflowDef              `json:"workflows"`
	WorkflowConcurrency        *WorkflowConcurrency       `json:"workflow_concurrency"`
	PromptShortcuts            []PromptShortcut           `json:"prompt_shortcuts"`
	BashShortcuts              []BashShortcut             `json:"bash_shortcuts"`
	ChatComponents             []ChatComponent            `json:"chat_components"`
	Memory                     *jsonMemoryConfig          `json:"memory"`
	Quality                    *jsonQualityConfig         `json:"quality"`
	Permissions                *jsonPermissionsConfig     `json:"permissions"`
	ExtraDirs                  []string                   `json:"extra_dirs"`
	Gates                      *jsonGatesConfig           `json:"gates"`
	GitHub                     *projectGitHubConfig       `json:"github"`
	GitLab                     *projectGitLabConfig       `json:"gitlab"`
	Review                     *jsonReviewConfig          `json:"review"`
	PlaygroundShare            *jsonPlaygroundShareConfig `json:"playground_share"`
	Editor                     *jsonEditorConfig          `json:"editor"`
	PR                         *jsonPRConfig              `json:"pr"`
	Learn                      *jsonLearnConfig           `json:"learn"`
	Explain                    *jsonExplainConfig         `json:"explain"`
	Plugins                    *PluginsConfig             `json:"plugins"`
}

// LoadProjectConfig loads project-specific config from {workDir}/.loop/config.json
// and merges it with the main config. Each field has its own merge rule, which
// merge_spec_test.go lists and checks. Among them:
//   - Mounts: Project mounts are added to the global ones, a project mount
//     replacing a global one at the same container path; inherit_mounts: false
//     makes them replace the global list instead. A project that turns
//     github.mount_gh_config or gitlab.mount_glab_config off also drops the
//     mounts at that config's container path
//   - Proxies.HTTPProxy/HTTPSProxy: Project value replaces the global one when set
//   - Proxies.NoProxy: Project entries are appended to the global ones
//   - MCP Servers: Merged with project servers taking precedence over main config
//
// Relative paths in project mounts are resolved relative to workDir.
// If the project config file doesn't exist, returns the main config unchanged.
func LoadProjectConfig(workDir string, mainConfig *Config) (*Config, error) {
	return newLoader().loadProjectConfig(workDir, mainConfig)
}

// LoadWorktreeProjectConfig loads project config for a worktree channel.
// It first checks worktreeDir/.loop/config.json; if absent, falls back to parentDir.
// This ensures worktree threads inherit the parent project's config unless the
// worktree has its own overrides.
func LoadWorktreeProjectConfig(worktreeDir, parentDir string, mainConfig *Config) (*Config, error) {
	return newLoader().loadWorktreeProjectConfig(worktreeDir, parentDir, mainConfig)
}

// NewProjectLoader returns a Loader whose project config loads gate the
// trusted fields with trust; a nil trust applies them as written.
func NewProjectLoader(trust *TrustStore) *Loader {
	l := newLoader()
	l.trust = trust
	l.projects = newProjectCache()
	return l
}

// LoadProject is LoadProjectConfig with this loader's trust store.
func (l *Loader) LoadProject(workDir string, mainConfig *Config) (*Config, error) {
	return l.loadProjectConfig(workDir, mainConfig)
}

// LoadWorktreeProject is LoadWorktreeProjectConfig with this loader's trust
// store.
func (l *Loader) LoadWorktreeProject(worktreeDir, parentDir string, mainConfig *Config) (*Config, error) {
	return l.loadWorktreeProjectConfig(worktreeDir, parentDir, mainConfig)
}

func (l *Loader) loadWorktreeProjectConfig(worktreeDir, parentDir string, mainConfig *Config) (*Config, error) {
	// Always apply parent project config first (global → parent).
	parentMerged := mainConfig
	if parentDir != "" {
		var err error
		parentMerged, err = l.loadProjectConfig(parentDir, mainConfig)
		if err != nil {
			return nil, err
		}
	}
	// Then layer worktree-specific overrides on top (global → parent → worktree).
	worktreeMerged, err := l.loadProjectConfig(worktreeDir, parentMerged)
	if err != nil {
		return nil, err
	}
	if worktreeMerged == parentMerged {
		// No worktree config, nor a trusted version of one that was deleted.
		return parentMerged, nil
	}
	// extra_dirs use replace semantics in loadProjectConfig, but a worktree's
	// seeded config sets extra_dirs to the parent project dir — which would
	// otherwise wipe the parent project's own extra_dirs. Union them so a
	// worktree container mounts the same extra dirs as the parent channel
	// (plus the parent dir for --add-dir access), not just the parent dir.
	worktreeMerged.ExtraDirs = unionExtraDirs(parentMerged.ExtraDirs, worktreeMerged.ExtraDirs)
	// The seeded parent dir is the project the worktree belongs to, so it
	// needs no trust: worktree configs seeded before trust existed, or
	// rewritten by an agent, keep it.
	seeded, _ := l.projectConfig(worktreeDir)
	if parentDir != "" && seedsParentDir(seeded, parentDir) {
		worktreeMerged.ExtraDirs = unionExtraDirs(worktreeMerged.ExtraDirs, []string{parentDir})
	}
	if parentDir != "" {
		worktreeMerged.PR.Events = worktreeMerged.PR.Events.inParent(worktreeDir, parentDir)
	}
	return worktreeMerged, nil
}

// seedsParentDir reports whether the worktree config pc, nil for none,
// lists parentDir in extra_dirs.
func seedsParentDir(pc *projectConfig, parentDir string) bool {
	if pc == nil {
		return false
	}
	return slices.ContainsFunc(pc.ExtraDirs, func(d string) bool { return filepath.Clean(d) == filepath.Clean(parentDir) })
}

// layerRules puts project rules under the global deny rules and over the
// rest of the global rules, keeping each group's order. With no project
// rules the global list is returned as is.
//
// A trusted project's rules also go above the built-in denies marked
// overridable: the global denies that stay first are the ones the user wrote
// and the built-in ones that guard more than credentials. The overridable
// denies keep their place among the rest of the global rules, so a built-in
// allow written ahead of one (rm under /tmp) still comes first. An untrusted
// project's rules (the last approved version, while the file has changed
// since) stay under every global deny.
func layerRules[T any](global, project []T, decision func(T) types.Decision, overridable func(T) bool, trusted bool) []T {
	if len(project) == 0 {
		return global
	}
	first := func(r T) bool {
		return decision(r) == types.DecisionDeny && (!trusted || !overridable(r))
	}
	out := make([]T, 0, len(global)+len(project))
	for _, r := range global {
		if first(r) {
			out = append(out, r)
		}
	}
	out = append(out, project...)
	for _, r := range global {
		if !first(r) {
			out = append(out, r)
		}
	}
	return out
}

// notOverridable is layerRules' overridable for the rule kinds whose
// built-in denies all stay ahead of project rules.
func notOverridable[T any](T) bool { return false }

// unionExtraDirs returns the union of two extra_dirs slices, preserving order
// (a entries first, then b entries not already present) and removing duplicates.
func unionExtraDirs(a, b []string) []string {
	if len(a) == 0 {
		return b
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, dirs := range [][]string{a, b} {
		for _, d := range dirs {
			if seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// projectConfig decodes the project config file in workDir. A missing one
// gives an error matching fs.ErrNotExist.
func (l *Loader) projectConfig(workDir string) (*projectConfig, error) {
	path := filepath.Join(workDir, ".loop", "config.json")
	if l.projects != nil {
		return l.projects.read(workDir, path)
	}
	data, err := l.readIn(workDir, path)
	if err != nil {
		return nil, fmt.Errorf("reading project config file: %w", err)
	}
	return parseProjectConfig(data)
}

func (l *Loader) loadProjectConfig(workDir string, mainConfig *Config) (*Config, error) {
	pc, err := l.projectConfig(workDir)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return nil, err
	}
	if missing {
		pc = &projectConfig{}
	}
	// Until the owner trusts them, the fields that reach past the container
	// keep their last trusted values. Gate rules go above the overridable
	// built-in denies only once the owner trusts the file as it is. A
	// deleted file is a change too: the version the owner trusted stays.
	trusted := false
	if l.trust != nil {
		var fields trustedFields
		fields, trusted = l.trust.resolve(workDir, pc)
		fields.apply(pc)
	}
	if missing && string(trustedFieldsOf(pc).canonical()) == "{}" {
		// No project config, use main config as-is
		return mainConfig, nil
	}

	// Create a copy of main config to avoid mutating it
	merged := *mainConfig

	// Merge mounts: project mounts are added to the global ones, unless the
	// project opts out with inherit_mounts: false. Resolve relative paths
	// relative to workDir.
	resolvedMounts := make([]string, 0, len(pc.Mounts))
	for _, mount := range pc.Mounts {
		resolved, err := ResolveMount(mount, workDir)
		if err != nil {
			return nil, err
		}
		resolvedMounts = append(resolvedMounts, resolved)
	}
	if pc.InheritMounts != nil && !*pc.InheritMounts {
		merged.Mounts = resolvedMounts
	} else {
		merged.Mounts = mergeByName(mainConfig.Mounts, resolvedMounts, mountTarget)
	}

	// A project behind its own proxy overrides the global one outright —
	// unlike NoProxy below, two proxy URLs cannot be combined.
	if pc.Proxies.HTTPProxy != "" {
		merged.Proxies.HTTPProxy = pc.Proxies.HTTPProxy
	}
	if pc.Proxies.HTTPSProxy != "" {
		merged.Proxies.HTTPSProxy = pc.Proxies.HTTPSProxy
	}

	// Appended, not replaced: a project declares the sibling names its own
	// compose stack uses, on top of whatever the global config bypasses.
	// Into a new slice: appending in place would write into the global
	// config's spare capacity, which the next project's merge overwrites.
	if len(pc.Proxies.NoProxy) > 0 {
		merged.Proxies.NoProxy = slices.Concat(merged.Proxies.NoProxy, pc.Proxies.NoProxy)
	}

	// CopyFiles: project replaces global when set.
	if len(pc.CopyFiles) > 0 {
		merged.CopyFiles = pc.CopyFiles
	}

	// Merge MCP servers: project takes precedence
	if pc.MCP != nil && len(pc.MCP.Servers) > 0 {
		// Start with main config servers
		mergedServers := make(map[string]MCPServerConfig)
		maps.Copy(mergedServers, mainConfig.MCPServers)
		// Override with project servers
		maps.Copy(mergedServers, pc.MCP.Servers)
		merged.MCPServers = mergedServers
	}

	if pc.ClaudeModel != "" {
		merged.ClaudeModel = pc.ClaudeModel
	}

	if pc.ClaudeEffort != "" {
		merged.ClaudeEffort = pc.ClaudeEffort
	}

	if pc.ClaudeBinPath != "" {
		merged.ClaudeBinPath = pc.ClaudeBinPath
	}

	if len(pc.ClaudeBatchDisallowedTools) > 0 {
		merged.ClaudeBatchDisallowedTools = pc.ClaudeBatchDisallowedTools
	}

	if pc.ClaudePromptSuggestions != nil {
		merged.ClaudePromptSuggestions = *pc.ClaudePromptSuggestions
	}

	if pc.ClaudeRetry != nil {
		if pc.ClaudeRetry.MaxAttempts != nil {
			merged.AgentRetry.MaxAttempts = *pc.ClaudeRetry.MaxAttempts
		}
		if pc.ClaudeRetry.BackoffBaseSec != nil {
			merged.AgentRetry.BackoffBase = time.Duration(*pc.ClaudeRetry.BackoffBaseSec) * time.Second
		}
		if pc.ClaudeRetry.BackoffMaxSec != nil {
			merged.AgentRetry.BackoffMax = time.Duration(*pc.ClaudeRetry.BackoffMaxSec) * time.Second
		}
		if pc.ClaudeRetry.SessionLimitAutoContinue != nil {
			merged.AgentRetry.SessionLimitAutoContinue = *pc.ClaudeRetry.SessionLimitAutoContinue
		}
	}

	if pc.ClaudeCodeOAuthToken != "" {
		merged.ClaudeCodeOAuthToken = pc.ClaudeCodeOAuthToken
		merged.AnthropicAPIKey = "" // OAuth takes precedence
	} else if pc.AnthropicAPIKey != "" {
		merged.AnthropicAPIKey = pc.AnthropicAPIKey
		merged.ClaudeCodeOAuthToken = "" // Clear OAuth so API key is used
	}
	if pc.AnthropicBaseURL != "" {
		merged.AnthropicBaseURL = pc.AnthropicBaseURL
	}

	if pc.ContainerImage != "" {
		merged.ContainerImage = pc.ContainerImage
	}
	if pc.ContainerImageAutobuild != nil {
		merged.ContainerImageAutobuild = *pc.ContainerImageAutobuild
	}
	if pc.ShellIdleSec != nil {
		merged.ShellIdle = time.Duration(*pc.ShellIdleSec) * time.Second
	}
	if pc.ContainerMemoryMB != nil {
		merged.ContainerMemoryMB = *pc.ContainerMemoryMB
	}
	if pc.ContainerCPUs != nil {
		merged.ContainerCPUs = *pc.ContainerCPUs
	}
	if pc.KeepMCPConfigs != nil {
		merged.KeepMCPConfigs = *pc.KeepMCPConfigs
	}
	if pc.Browser != nil {
		if pc.Browser.Enabled != nil {
			merged.Browser.Enabled = *pc.Browser.Enabled
		}
		if pc.Browser.ChromeImage != "" {
			merged.Browser.ChromeImage = pc.Browser.ChromeImage
		}
		if pc.Browser.Mode != "" {
			merged.Browser.Mode = pc.Browser.Mode
		}
		if pc.Browser.HostCDPPort != nil {
			merged.Browser.HostCDPPort = *pc.Browser.HostCDPPort
		}
		if pc.Browser.PersistProfile != nil {
			merged.Browser.PersistProfile = *pc.Browser.PersistProfile
		}
		if pc.Browser.DevTools != nil {
			merged.Browser.DevTools = *pc.Browser.DevTools
		}
		if pc.Browser.Extensions != nil {
			merged.Browser.Extensions = pc.Browser.Extensions
		}
		if pc.Browser.MemoryMB != nil {
			merged.Browser.MemoryMB = *pc.Browser.MemoryMB
		}
		if pc.Browser.CPUs != nil {
			merged.Browser.CPUs = *pc.Browser.CPUs
		}
		mergeCookieImport(&merged.Browser.CookieImport, pc.Browser.CookieImport)
	}

	// Quality config: project overrides global per-key. Rules merge by
	// name — project entries replace global entries with the same name;
	// global entries that aren't mentioned in the project block survive.
	// Complexity / Clones override per-field — only fields the project
	// explicitly sets replace the global value, so a project that wants
	// to tweak just one threshold doesn't have to restate the rest.
	if pc.Quality != nil {
		if pc.Quality.MaxFiles != nil {
			merged.Quality.MaxFiles = *pc.Quality.MaxFiles
		}
		if pc.Quality.ExcludePaths != nil {
			merged.Quality.ExcludePaths = pc.Quality.ExcludePaths
		}
		if len(pc.Quality.Rules) > 0 {
			cloned := make(map[string]QualityRuleConfig, len(merged.Quality.Rules)+len(pc.Quality.Rules))
			maps.Copy(cloned, merged.Quality.Rules)
			for name, jrc := range pc.Quality.Rules {
				rc, existed := cloned[name]
				if jrc.Enabled != nil {
					rc.Enabled = *jrc.Enabled
				} else if !existed {
					rc.Enabled = true
				}
				if jrc.Threshold > 0 {
					rc.Threshold = jrc.Threshold
				}
				cloned[name] = rc
			}
			merged.Quality.Rules = cloned
		}
		if pc.Quality.Complexity != nil {
			if pc.Quality.Complexity.CyclomaticT != nil {
				merged.Quality.Complexity.CyclomaticT = *pc.Quality.Complexity.CyclomaticT
			}
			if pc.Quality.Complexity.CognitiveT != nil {
				merged.Quality.Complexity.CognitiveT = *pc.Quality.Complexity.CognitiveT
			}
			if pc.Quality.Complexity.NestingT != nil {
				merged.Quality.Complexity.NestingT = *pc.Quality.Complexity.NestingT
			}
			if pc.Quality.Complexity.ParamsT != nil {
				merged.Quality.Complexity.ParamsT = *pc.Quality.Complexity.ParamsT
			}
			if pc.Quality.Complexity.LOCT != nil {
				merged.Quality.Complexity.LOCT = *pc.Quality.Complexity.LOCT
			}
		}
		if pc.Quality.Clones != nil {
			if pc.Quality.Clones.MinLOC != nil {
				merged.Quality.Clones.MinLOC = *pc.Quality.Clones.MinLOC
			}
			if pc.Quality.Clones.MaxDistance != nil {
				merged.Quality.Clones.MaxDistance = new(*pc.Quality.Clones.MaxDistance)
			}
			if pc.Quality.Clones.IncludeTests != nil {
				merged.Quality.Clones.IncludeTests = *pc.Quality.Clones.IncludeTests
			}
		}
	}

	// Merge memory config: project paths appended, project embeddings override
	if pc.Memory != nil {
		if len(pc.Memory.Paths) > 0 {
			merged.Memory.Paths = slices.Concat(merged.Memory.Paths, pc.Memory.Paths)
		}
		if pc.Memory.MaxChunkChars > 0 {
			merged.Memory.MaxChunkChars = pc.Memory.MaxChunkChars
		}
		if pc.Memory.Embeddings != nil {
			merged.Memory.Embeddings = EmbeddingsConfig{
				Provider:   pc.Memory.Embeddings.Provider,
				Model:      pc.Memory.Embeddings.Model,
				OllamaURL:  stringDefault(pc.Memory.Embeddings.OllamaURL, "http://localhost:11434"),
				OllamaCPUs: pc.Memory.Embeddings.OllamaCPUs,
			}
		}
	}

	// Merge envs: project takes precedence over global
	if len(pc.Envs) > 0 {
		mergedEnvs := make(map[string]string)
		maps.Copy(mergedEnvs, mainConfig.Envs)
		maps.Copy(mergedEnvs, stringifyEnvs(pc.Envs))
		merged.Envs = mergedEnvs
	}

	// Permissions: project config replaces global when set.
	if pc.Permissions != nil {
		merged.Permissions = types.Permissions{}
		if pc.Permissions.Owners != nil {
			merged.Permissions.Owners.Users = pc.Permissions.Owners.Users
			merged.Permissions.Owners.Roles = pc.Permissions.Owners.Roles
		}
		if pc.Permissions.Members != nil {
			merged.Permissions.Members.Users = pc.Permissions.Members.Users
			merged.Permissions.Members.Roles = pc.Permissions.Members.Roles
		}
	}

	// Gates: a project adds rules with any decision (allow/deny/approve), so
	// it can punch surgical holes (e.g. allow a specific bind-mount) without
	// turning a whole layer off. The global config stays the baseline:
	//   - Enabled: ignored. A project can't turn a gate off (the project
	//     config is in the agent's workspace), nor on when global is off.
	//   - DefaultDecision: ignored (global wins).
	//   - Rules: the global deny rules come first, then the project rules,
	//     then the rest of the global rules. First match wins, so project
	//     rules apply before the global allows and approves, never before a
	//     deny the user wrote globally. Once the owner trusts the project
	//     config as it is, its rules also go before the built-in credential
	//     denies (see layerRules); the hard pins the container adds after
	//     the merge stay ahead of everything.
	//   - RateLimits / Audit: ignored (they live at the Gates umbrella; global wins).
	if pc.Gates != nil {
		if ag := pc.Gates.Agentgate; ag != nil {
			// The one built-in path deny (the daemon's own socket) would bypass
			// the docker proxy, so no path rule is overridable.
			merged.Gates.Agentgate.PathRules = layerRules(merged.Gates.Agentgate.PathRules, ag.PathRules, func(r types.PathRule) types.Decision { return r.Decision }, notOverridable, trusted)
			merged.Gates.Agentgate.CommandRules = layerRules(merged.Gates.Agentgate.CommandRules, ag.CommandRules, func(r types.CommandRule) types.Decision { return r.Decision }, func(r types.CommandRule) bool { return r.Overridable }, trusted)
			merged.Gates.Agentgate.FileRules = layerRules(merged.Gates.Agentgate.FileRules, ag.FileRules, func(r types.FileRule) types.Decision { return r.Decision }, func(r types.FileRule) bool { return r.Overridable }, trusted)
		}
		// The built-in docker proxy denies each block a container escape or
		// the swarm secrets API, so none is overridable.
		if dp := pc.Gates.DockerProxy; dp != nil {
			merged.Gates.DockerProxy.HTTPRules = layerRules(merged.Gates.DockerProxy.HTTPRules, dp.HTTPRules, func(r types.HTTPServiceRule) types.Decision { return r.Decision }, notOverridable, trusted)
			merged.Gates.DockerProxy.BodyRules = layerRules(merged.Gates.DockerProxy.BodyRules, dp.BodyRules, func(r types.BodyRule) types.Decision { return r.Decision }, notOverridable, trusted)
		}
	}

	// Merge task templates: project templates override global by name
	if len(pc.TaskTemplates) > 0 {
		byName := make(map[string]int, len(merged.TaskTemplates))
		mergedTemplates := make([]TaskTemplate, len(merged.TaskTemplates))
		copy(mergedTemplates, merged.TaskTemplates)
		for i, t := range mergedTemplates {
			byName[t.Name] = i
		}
		for _, pt := range pc.TaskTemplates {
			if idx, ok := byName[pt.Name]; ok {
				mergedTemplates[idx] = pt
			} else {
				mergedTemplates = append(mergedTemplates, pt)
			}
		}
		merged.TaskTemplates = mergedTemplates
	}

	// Merge workflows: project workflows override global by name
	if len(pc.Workflows) > 0 {
		byName := make(map[string]int, len(merged.Workflows))
		mergedWorkflows := make([]WorkflowDef, len(merged.Workflows))
		copy(mergedWorkflows, merged.Workflows)
		for i, w := range mergedWorkflows {
			byName[w.Name] = i
		}
		for _, pw := range pc.Workflows {
			if idx, ok := byName[pw.Name]; ok {
				mergedWorkflows[idx] = pw
			} else {
				mergedWorkflows = append(mergedWorkflows, pw)
			}
		}
		merged.Workflows = mergedWorkflows
	}

	if pc.WorkflowConcurrency != nil {
		if pc.WorkflowConcurrency.MaxConcurrentRuns > 0 {
			merged.WorkflowConcurrency.MaxConcurrentRuns = pc.WorkflowConcurrency.MaxConcurrentRuns
		}
		if pc.WorkflowConcurrency.MaxConcurrentNodes > 0 {
			merged.WorkflowConcurrency.MaxConcurrentNodes = pc.WorkflowConcurrency.MaxConcurrentNodes
		}
	}

	// Merge prompt shortcuts: project shortcuts override global by name
	if len(pc.PromptShortcuts) > 0 {
		byName := make(map[string]int, len(merged.PromptShortcuts))
		mergedShortcuts := make([]PromptShortcut, len(merged.PromptShortcuts))
		copy(mergedShortcuts, merged.PromptShortcuts)
		for i, s := range mergedShortcuts {
			byName[s.Name] = i
		}
		for _, ps := range pc.PromptShortcuts {
			if idx, ok := byName[ps.Name]; ok {
				mergedShortcuts[idx] = ps
			} else {
				mergedShortcuts = append(mergedShortcuts, ps)
			}
		}
		merged.PromptShortcuts = mergedShortcuts
	}

	// Merge bash shortcuts: project shortcuts override global by name
	if len(pc.BashShortcuts) > 0 {
		byName := make(map[string]int, len(merged.BashShortcuts))
		mergedShortcuts := make([]BashShortcut, len(merged.BashShortcuts))
		copy(mergedShortcuts, merged.BashShortcuts)
		for i, s := range mergedShortcuts {
			byName[s.Name] = i
		}
		for _, ps := range pc.BashShortcuts {
			if idx, ok := byName[ps.Name]; ok {
				mergedShortcuts[idx] = ps
			} else {
				mergedShortcuts = append(mergedShortcuts, ps)
			}
		}
		merged.BashShortcuts = mergedShortcuts
	}

	// Chat components: project templates override global ones by name.
	merged.ChatComponents = mergeByName(merged.ChatComponents, pc.ChatComponents, func(c ChatComponent) string { return c.Name })

	// ExtraDirs: project replaces global when set.
	if len(pc.ExtraDirs) > 0 {
		merged.ExtraDirs = pc.ExtraDirs
	}

	// GitHub: project overrides global when gh_user is set.
	if pc.GitHub != nil && pc.GitHub.GHUser != "" {
		merged.GitHub.GHUser = pc.GitHub.GHUser
	}
	if pc.GitHub != nil && pc.GitHub.MountGHConfig != nil {
		merged.GitHub.MountGHConfig = *pc.GitHub.MountGHConfig
		if !merged.GitHub.MountGHConfig {
			merged.Mounts = dropMountsAt(merged.Mounts, mountTarget(GHConfigMount))
		}
	}

	// GitLab: each field overrides global only when set in the project.
	if pc.GitLab != nil {
		if pc.GitLab.GlabConfigDir != "" {
			merged.GitLab.GlabConfigDir = pc.GitLab.GlabConfigDir
		}
		if pc.GitLab.MountGlabConfig != nil {
			merged.GitLab.MountGlabConfig = *pc.GitLab.MountGlabConfig
			if !merged.GitLab.MountGlabConfig {
				merged.Mounts = dropMountsAt(merged.Mounts, GlabConfigTarget)
			}
		}
	}

	// Review: each field overrides global only when explicitly set in the
	// project layer. Enabled is *bool so we can distinguish "unset" from
	// "false"; prompt and prompt_path override only when non-empty so an
	// empty project block doesn't wipe the global prompt.
	if pc.Review != nil {
		if pc.Review.Enabled != nil {
			merged.Review.Enabled = *pc.Review.Enabled
		}
		if pc.Review.Prompt != "" {
			merged.Review.Prompt = pc.Review.Prompt
		}
		if pc.Review.PromptPath != "" {
			merged.Review.PromptPath = pc.Review.PromptPath
		}
		if pc.Review.Verify != nil {
			merged.Review.Verify = *pc.Review.Verify
		}
		if pc.Review.VerifyPrompt != "" {
			merged.Review.VerifyPrompt = pc.Review.VerifyPrompt
		}
		if pc.Review.MaxIterations != 0 {
			merged.Review.MaxIterations = pc.Review.MaxIterations
		}
		if pc.Review.UpdateBase != nil {
			merged.Review.UpdateBase = *pc.Review.UpdateBase
		}
	}

	// PlaygroundShare: Enabled overrides global only when explicitly set.
	if pc.PlaygroundShare != nil && pc.PlaygroundShare.Enabled != nil {
		merged.PlaygroundShare.Enabled = *pc.PlaygroundShare.Enabled
	}

	// Editor: the flags override only when set; formatters go before the
	// outer layer's, so a project's win.
	merged.Editor = merged.Editor.overlay(pc.Editor, FromProject)

	// CI: each field overrides only when set in the project.
	merged.PR = merged.PR.overlay(pc.PR, workDir)

	// Learn: like Review, each field overrides only when set in the project.
	if pc.Learn != nil {
		if pc.Learn.Enabled != nil {
			merged.Learn.Enabled = *pc.Learn.Enabled
		}
		if pc.Learn.MinTurns != nil {
			merged.Learn.MinTurns = *pc.Learn.MinTurns
		}
		if pc.Learn.Model != "" {
			merged.Learn.Model = pc.Learn.Model
		}
		if pc.Learn.Effort != "" {
			merged.Learn.Effort = pc.Learn.Effort
		}
		if pc.Learn.Prompt != "" {
			merged.Learn.Prompt = pc.Learn.Prompt
		}
	}

	// Explain: like Learn, each field overrides only when set in the project.
	if pc.Explain != nil {
		if pc.Explain.Enabled != nil {
			merged.Explain.Enabled = *pc.Explain.Enabled
		}
		if pc.Explain.Model != "" {
			merged.Explain.Model = pc.Explain.Model
		}
		if pc.Explain.Effort != "" {
			merged.Explain.Effort = pc.Explain.Effort
		}
		if pc.Explain.Prompt != "" {
			merged.Explain.Prompt = pc.Explain.Prompt
		}
	}

	// Plugins: a project turns each plugin on or off for itself and
	// overrides its settings one by one; the plugins block's own keys are
	// global only.
	if pc.Plugins != nil && len(pc.Plugins.ByID) > 0 {
		byID := maps.Clone(merged.Plugins.ByID)
		if byID == nil {
			byID = map[string]PluginConfig{}
		}
		for id, c := range pc.Plugins.ByID {
			pl := byID[id]
			if c.Enabled != nil {
				pl.Enabled = c.Enabled
			}
			if len(c.Settings) > 0 {
				settings := maps.Clone(pl.Settings)
				if settings == nil {
					settings = map[string]any{}
				}
				maps.Copy(settings, c.Settings)
				pl.Settings = settings
			}
			if len(c.Schedules) > 0 {
				schedules := maps.Clone(pl.Schedules)
				if schedules == nil {
					schedules = map[string]PluginSchedule{}
				}
				maps.Copy(schedules, c.Schedules)
				pl.Schedules = schedules
			}
			byID[id] = pl
		}
		merged.Plugins.ByID = byID
	}

	return &merged, nil
}

// mergeCookieImport applies a project-level browser.cookie_import block over
// the global one, per key: a project that only sets "auto" keeps the global
// source and domain list.
func mergeCookieImport(merged *CookieImportConfig, pc *jsonCookieImportConfig) {
	if pc == nil {
		return
	}
	if pc.Source != "" {
		merged.Source = pc.Source
	}
	if pc.Domains != nil {
		merged.Domains = pc.Domains
	}
	if pc.Auto != nil {
		merged.Auto = *pc.Auto
	}
}

// mergeByName layers overlay onto base: an overlay entry replaces the base
// entry with the same name in place, and new names are appended. base is
// never mutated.
func mergeByName[T any](base, overlay []T, name func(T) string) []T {
	if len(overlay) == 0 {
		return base
	}
	out := slices.Clone(base)
	idx := make(map[string]int, len(out))
	for i, it := range out {
		idx[name(it)] = i
	}
	for _, it := range overlay {
		if i, ok := idx[name(it)]; ok {
			out[i] = it
			continue
		}
		idx[name(it)] = len(out)
		out = append(out, it)
	}
	return out
}

// mountTarget returns a mount's container path, without a trailing slash,
// so "~/.tools/" and "~/.tools" count as the same target. Merged by
// it, a project mount replaces the global mount at the same path.
func mountTarget(mount string) string {
	_, rest, _ := strings.Cut(mount, ":")
	target, _, _ := strings.Cut(rest, ":")
	return strings.TrimSuffix(target, "/")
}

// mountCovers reports whether mount's container path is target or lies
// inside it.
func mountCovers(mount, target string) bool {
	t := mountTarget(mount)
	return t == target || strings.HasPrefix(t, target+"/")
}

// dropMountsAt returns mounts without those at or inside target: a project
// that turns a config mount off drops the global entry for it too.
func dropMountsAt(mounts []string, target string) []string {
	var out []string
	for _, m := range mounts {
		if !mountCovers(m, target) {
			out = append(out, m)
		}
	}
	return out
}

// ResolveMount returns a project config mount with a relative host path
// resolved against workDir, the project dir, as a project config's mounts
// are merged. Absolute and ~ paths and named volumes (e.g.
// "loop-npmcache:~/.npm", no path separators) are kept as they are.
func ResolveMount(mount, workDir string) (string, error) {
	parts := strings.Split(mount, ":")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid mount format in project config: %s", mount)
	}
	hostPath := parts[0]
	if !filepath.IsAbs(hostPath) && !strings.HasPrefix(hostPath, "~") && !IsNamedVolume(hostPath) {
		hostPath = filepath.Join(workDir, hostPath)
	}
	parts[0] = hostPath
	return strings.Join(parts, ":"), nil
}
