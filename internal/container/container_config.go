// container_config.go holds env, mount, MCP-config, and policy-file building
// helpers used by DockerRunner when preparing a container for launch.
package container

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/explain"
	"github.com/radutopala/loop/internal/learn"
	"github.com/radutopala/loop/internal/promptedit"
	"github.com/radutopala/loop/internal/types"
)

// mcpConfig represents the MCP config structure written to .loop/mcp.json.
type mcpConfig struct {
	MCPServers map[string]mcpServerEntry `json:"mcpServers"`
}

// mcpServerEntry represents a single MCP server in the config.
type mcpServerEntry struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// mountSpec represents a parsed mount specification (host:container[:mode]).
type mountSpec struct {
	Host      string
	Container string
	Mode      string // optional, e.g. "ro"
}

// parseMountSpec splits a mount string into its components.
func parseMountSpec(mount string) (mountSpec, error) {
	parts := strings.Split(mount, ":")
	if len(parts) < 2 {
		return mountSpec{}, fmt.Errorf("invalid mount format: %s", mount)
	}
	ms := mountSpec{Host: parts[0], Container: parts[1]}
	if len(parts) > 2 {
		ms.Mode = parts[2]
	}
	return ms, nil
}

// String returns the mount spec as a bind string (host:container[:mode]).
func (m mountSpec) String() string {
	s := m.Host + ":" + m.Container
	if m.Mode != "" {
		s += ":" + m.Mode
	}
	return s
}

// filterProxySockConflicts removes binds whose container target is
// /var/run/docker.sock. The in-container docker proxy needs that path free
// so it can listen there; a user-configured mount there would shadow the
// listener with a bind to the host socket. Each skipped entry is logged to
// stderr so the user can remove it from their config.
func filterProxySockConflicts(binds []string) []string {
	out := make([]string, 0, len(binds))
	for _, b := range binds {
		if ms, err := parseMountSpec(b); err == nil && ms.Container == "/var/run/docker.sock" {
			fmt.Fprintf(os.Stderr,
				"Warning: dropping mount %q: docker proxy listens on /var/run/docker.sock; remove this entry from your config.mounts\n",
				b,
			)
			continue
		}
		out = append(out, b)
	}
	return out
}

// expandPath expands ~ in paths to the user's home directory.
func (r *DockerRunner) expandPath(path string) (string, error) {
	if !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := r.sys.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, path[2:]), nil
}

// processMount processes a single mount specification and returns the expanded bind string.
// Returns empty string if the mount should be skipped.
func (r *DockerRunner) processMount(mount string) (string, error) {
	ms, err := parseMountSpec(mount)
	if err != nil {
		return "", err
	}

	// Docker named volumes (e.g. "gomodcache:/go/pkg/mod") are passed through
	// without host path expansion or existence checks — Docker manages them.
	// The container path still needs ~ expansion since Docker requires absolute paths.
	if config.IsNamedVolume(ms.Host) {
		containerPath, err := r.expandPath(ms.Container)
		if err != nil {
			return "", fmt.Errorf("expanding container path %s: %w", ms.Container, err)
		}
		ms.Container = containerPath
		return ms.String(), nil
	}

	expanded, err := r.expandPath(ms.Host)
	if err != nil {
		return "", fmt.Errorf("expanding path %s: %w", ms.Host, err)
	}

	// Check if path exists
	if _, err := r.sys.Stat(expanded); os.IsNotExist(err) {
		// Skip non-existent paths silently
		return "", nil
	}

	// Expand ~ in the container path too — container HOME matches host HOME.
	containerPath, err := r.expandPath(ms.Container)
	if err != nil {
		return "", fmt.Errorf("expanding container path %s: %w", ms.Container, err)
	}
	ms.Host = expanded
	ms.Container = containerPath
	return ms.String(), nil
}

// withCLIConfigMounts returns cfg.Mounts plus the gh and glab config dirs
// the config mounts into agent containers (github.mount_gh_config,
// gitlab.mount_glab_config). Settings writes these into the mounts list;
// this covers a config edited by hand. glab's default dir is under
// Application Support on macOS; inside the container it is always
// ~/.config/glab-cli. A configured mount at the same container path, or
// inside it, wins.
func (r *DockerRunner) withCLIConfigMounts(cfg *config.Config) []string {
	var extra []string
	if cfg.GitHub.MountGHConfig {
		extra = append(extra, config.GHConfigMount)
	}
	if cfg.GitLab.MountGlabConfig {
		extra = append(extra, config.GlabConfigMount(r.goos, cfg.GitLab.GlabConfigDir))
	}
	if len(extra) == 0 {
		return cfg.Mounts
	}
	target := func(m string) string {
		ms, err := parseMountSpec(m)
		if err != nil {
			return ""
		}
		p, _ := r.expandPath(ms.Container)
		return p
	}
	mounts := append([]string(nil), cfg.Mounts...)
	for _, m := range extra {
		t := target(m)
		if !slices.ContainsFunc(cfg.Mounts, func(c string) bool {
			ct := target(c)
			return ct == t || strings.HasPrefix(ct, t+"/")
		}) {
			mounts = append(mounts, m)
		}
	}
	return mounts
}

// gitExcludesMount detects the host git core.excludesFile and returns a bind
// mount string so the file is available inside the container at the path git
// will look for it. Returns "" if unconfigured or the file doesn't exist.
func (r *DockerRunner) gitExcludesMount() string {
	out, err := r.sys.ExecCommandOutput("git", "config", "--global", "--get", "core.excludesFile")
	if err != nil {
		return ""
	}
	raw := strings.TrimSpace(string(out))
	if raw == "" {
		return ""
	}

	// Expand ~ for the host path (source)
	hostPath := raw
	if strings.HasPrefix(hostPath, "~/") {
		home, err := r.sys.UserHomeDir()
		if err != nil {
			return ""
		}
		hostPath = filepath.Join(home, hostPath[2:])
	}

	// Check if the file exists on the host
	if _, err := r.sys.Stat(hostPath); err != nil {
		return ""
	}

	// Container HOME matches host HOME, so the expanded host path works in both.
	return hostPath + ":" + hostPath + ":ro"
}

// buildMCPConfig creates the merged MCP config with the built-in loop
// and any user-defined servers from the config. The built-in loop always
// takes precedence over a user-defined server with the same name.
func buildMCPConfig(channelID, apiURL, workDir, authorID, agentID string, mcpArgs []string, memoryEnabled bool, browserCfg config.BrowserConfig, userServers map[string]config.MCPServerConfig) mcpConfig {
	// A learn pass, an explanation, a prompt edit or a plugin's agent gets the built-in
	// loop server alone, not the user's servers or the browser, whose tools
	// can change things.
	if agentID == learn.AgentID || agentID == explain.AgentID || agentID == promptedit.AgentID || strings.HasPrefix(agentID, agent.PluginAgentPrefix) {
		userServers, browserCfg.Enabled = nil, false
	}
	servers := make(map[string]mcpServerEntry, len(userServers)+1)
	for name, srv := range userServers {
		servers[name] = mcpServerEntry{
			Command: srv.Command,
			Args:    srv.Args,
			Env:     srv.Env,
		}
	}
	// Add built-in loop only if the user hasn't defined one.
	if _, exists := userServers["loop"]; !exists {
		args := []string{"mcp", "--channel-id", channelID, "--api-url", apiURL, "--log", filepath.Join(workDir, ".loop", "mcp.log")}
		if authorID != "" {
			args = append(args, "--author-id", authorID)
		}
		if memoryEnabled {
			args = append(args, "--memory")
		}
		if agentID != "" {
			args = append(args, "--agent-id", agentID)
		}
		args = append(args, mcpArgs...)
		servers["loop"] = mcpServerEntry{
			Command: "/usr/local/bin/loop",
			Args:    args,
		}
	}
	// Add built-in browser MCP server that proxies actions through the host API.
	if browserCfg.Enabled {
		if _, exists := userServers["loop-browser"]; !exists {
			browserArgs := []string{"mcp-browser", "--log", filepath.Join(workDir, ".loop", "mcp-browser.log"), "--api-url", apiURL, "--channel-id", channelID}
			if browserCfg.DevTools {
				browserArgs = append(browserArgs, "--devtools")
			}
			servers["loop-browser"] = mcpServerEntry{
				Command: "/usr/local/bin/loop",
				Args:    browserArgs,
			}
		}
	}
	return mcpConfig{MCPServers: servers}
}

// systemPath is the container's PATH after the user's own directories when
// its image sets none.
const systemPath = "/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// goBin is where `go install` puts binaries in the golang images. The
// example mounts share one volume at /go across every container, so a binary
// installed there by any project would shadow the image's own, such as an old
// build of loop; it goes last instead.
const goBin = "/go/bin"

// containerPath is the user's own bin directories, then the image's PATH, so
// tools a custom image installs outside the standard directories are found.
// goBin comes last.
func containerPath(hostHome string, imageEnv []string) string {
	rest := systemPath
	for _, kv := range imageEnv {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok && v != "" {
			rest = v
		}
	}
	dirs := []string{hostHome + "/.local/bin", hostHome + "/bin", hostHome + "/go/bin"}
	seen := map[string]bool{}
	var out []string
	hasGoBin := false
	for _, d := range append(dirs, strings.Split(rest, ":")...) {
		if d == goBin {
			hasGoBin = true
			continue
		}
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	if hasGoBin {
		out = append(out, goBin)
	}
	return strings.Join(out, ":")
}

// buildContainerEnv assembles environment variables for the container,
// including auth credentials, proxy settings, timezone, and custom envs.
// imageEnv is the environment the image sets: its PATH extends the container's.
func (r *DockerRunner) buildContainerEnv(cfg *config.Config, channelID, apiURL string, imageEnv []string) ([]string, error) {
	hostHome, err := r.sys.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("getting home directory: %w", err)
	}

	env := []string{
		"LOOP_CHANNEL_ID=" + channelID,
		"LOOP_API_URL=" + apiURL,
		"HOME=" + hostHome,
		"LOOP_HOST_USER=" + r.sys.Getenv("USER"),
		fmt.Sprintf("LOOP_HOST_UID=%d", r.sys.Getuid()),
		fmt.Sprintf("LOOP_HOST_GID=%d", r.sys.Getgid()),
		"TZ=" + r.localTimezone(),
		"PATH=" + containerPath(hostHome, imageEnv),
		// Default Claude to the no-flicker (alternate-screen) renderer for any
		// claude launched in the container — including a manual `claude` in a
		// Docker Shell — so its TUI stays pinned instead of scrolling away. A
		// user-set envs.CLAUDE_CODE_NO_FLICKER (appended below) overrides this.
		"CLAUDE_CODE_NO_FLICKER=1",
	}
	env = addAuthEnv(env, cfg)
	// The Chrome sidecar is a bare hostname on the shared Docker network, so
	// dockerBridgeCIDR does not cover it — CDP would go through the proxy and
	// come back 502. Every sibling reached by name has the same problem, hence
	// config.no_proxy for a project's own compose services.
	env = r.addProxyEnv(env, cfg, ChromeHostname(channelID))

	for k, v := range cfg.Envs {
		expanded, err := r.expandPath(v)
		if err != nil {
			return nil, fmt.Errorf("expanding env %s value: %w", k, err)
		}
		env = append(env, k+"="+expanded)
	}

	return env, nil
}

// addAuthEnv appends authentication environment variables to env.
// Prefers OAuth token over API key. A localhost base URL is rewritten to
// host.docker.internal, so a gateway on the host is reachable.
func addAuthEnv(env []string, cfg *config.Config) []string {
	if cfg.AnthropicBaseURL != "" {
		env = append(env, "ANTHROPIC_BASE_URL="+localhostToDockerHost(cfg.AnthropicBaseURL))
	}
	if cfg.ClaudeCodeOAuthToken != "" {
		return append(env, "CLAUDE_CODE_OAUTH_TOKEN="+cfg.ClaudeCodeOAuthToken)
	}
	if cfg.AnthropicAPIKey != "" {
		return append(env, "ANTHROPIC_API_KEY="+cfg.AnthropicAPIKey)
	}
	return env
}

// ChromeContainerPrefix is the name and hostname prefix of the Chrome sidecar
// container. It lives here rather than in internal/browser so container env
// can name the sidecar without an import cycle — browser already imports this
// package.
const ChromeContainerPrefix = "loop-chrome-"

// ChromeHostname returns the Chrome sidecar hostname for a channel.
func ChromeHostname(channelID string) string {
	return ChromeContainerPrefix + SanitizeName(channelID)
}

// EnvShellHistory, set on a shell container, makes its interactive bash
// share its channel's shell history through loop.
const EnvShellHistory = "LOOP_SHELL_HISTORY"

// DownloadsDir is the host directory a channel's Chrome sidecar saves
// downloads into. The agent container mounts it at the same path, so a file
// the browser downloads is one the agent can open.
func DownloadsDir(loopDir, channelID string) string {
	return filepath.Join(loopDir, "downloads", SanitizeName(channelID))
}

// proxyEnvKeys pairs each proxy variable's upper- and lower-case spellings,
// in the order they are emitted. Both are set from one resolved value: tools
// in the container disagree about which spelling they read.
var proxyEnvKeys = []struct{ upper, lower string }{
	{"HTTP_PROXY", "http_proxy"},
	{"HTTPS_PROXY", "https_proxy"},
	{"NO_PROXY", "no_proxy"},
}

// ProxySettings is the configured proxy for a container: the config's proxies
// block, resolved through the config layers (global → project → worktree).
type ProxySettings = config.ProxiesConfig

// ProxySettingsFromConfig reads the proxy a container configured by cfg runs
// with.
func ProxySettingsFromConfig(cfg *config.Config) ProxySettings {
	if cfg == nil {
		return ProxySettings{}
	}
	return cfg.Proxies
}

// dockerBridgeCIDR covers the address space Docker hands out to the default
// bridge and to user-defined networks. Sibling-container addresses have to
// bypass the proxy: a proxy reached via host.docker.internal runs on the Docker
// host, which has no route back into the bridge, so a proxied request to a
// sibling hangs until it times out rather than failing fast.
const dockerBridgeCIDR = "172.16.0.0/12"

// ProxyEnv returns the proxy environment entries a container should run with:
// proxy taking precedence over getenv per variable, with localhost addresses
// rewritten to host.docker.internal. extraNoProxyHosts are added to NO_PROXY
// (e.g. the Chrome sidecar hostname, which the agent reaches over the shared
// network). The result is empty when neither the config nor the daemon names a
// proxy, so callers can append it unconditionally.
func ProxyEnv(proxy ProxySettings, getenv func(string) string, extraNoProxyHosts ...string) []string {
	// NO_PROXY has no entry here: proxy.NoProxy adds to whatever the daemon
	// carries rather than replacing it, and is applied by ensureNoProxy below.
	configured := []string{proxy.HTTPProxy, proxy.HTTPSProxy, ""}
	var env []string
	hasProxy := false
	for i, key := range proxyEnvKeys {
		v := configured[i]
		if v == "" {
			// A daemon may carry only one spelling; either answers for both.
			if v = getenv(key.upper); v == "" {
				v = getenv(key.lower)
			}
		}
		if v == "" {
			continue
		}
		v = localhostToDockerHost(v)
		env = append(env, key.upper+"="+v, key.lower+"="+v)
		if key.upper != "NO_PROXY" {
			hasProxy = true
		}
	}
	if hasProxy {
		env = ensureNoProxy(env, slices.Concat(extraNoProxyHosts, proxy.NoProxy)...)
	}
	return env
}

// ProxySummary describes the proxy the next container will be created with:
// the proxy URL, and where it was resolved from. An empty value means
// containers get no proxy at all — the failure mode worth naming out loud,
// since a container's proxy is fixed at create time and cannot be repaired
// afterwards.
func ProxySummary(proxy ProxySettings, getenv func(string) string) (value, source string) {
	for _, e := range ProxyEnv(proxy, getenv) {
		for _, key := range []string{"HTTP_PROXY=", "HTTPS_PROXY="} {
			if v, ok := strings.CutPrefix(e, key); ok && value == "" {
				value = v
			}
		}
	}
	switch {
	case value == "":
		return "", "none"
	case proxy.HTTPProxy != "" || proxy.HTTPSProxy != "":
		return value, "config"
	default:
		return value, "daemon environment"
	}
}

// dockerCLIConfigName is the file the Docker CLI reads its client-side
// settings from, inside the directory dockerCLIConfigDir resolves.
const dockerCLIConfigName = "config.json"

// dockerCLIConfigDir returns the directory the Docker CLI *inside the
// container* reads its config from: $DOCKER_CONFIG when the container env sets
// one, otherwise $HOME/.docker. Later entries win, matching how Docker resolves
// a duplicated variable. Returns "" when the env names neither.
func dockerCLIConfigDir(env []string) string {
	var home, dockerConfig string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "DOCKER_CONFIG="); ok {
			dockerConfig = v
		} else if v, ok := strings.CutPrefix(e, "HOME="); ok {
			home = v
		}
	}
	switch {
	case dockerConfig != "":
		return dockerConfig
	case home != "":
		return filepath.Join(home, ".docker")
	default:
		return ""
	}
}

// proxiesFromEnv picks the proxy settings out of a container env, returning
// them in the key names the Docker CLI config uses. Both cases are accepted
// because a daemon may only export the lowercase names; later entries win, as
// they do for the container itself. ok is false when no proxy is configured —
// the whole feature is then a no-op.
func proxiesFromEnv(env []string) (httpProxy, httpsProxy, noProxy string, ok bool) {
	for _, e := range env {
		k, v, found := strings.Cut(e, "=")
		if !found {
			continue
		}
		switch strings.ToUpper(k) {
		case "HTTP_PROXY":
			httpProxy = v
		case "HTTPS_PROXY":
			httpsProxy = v
		case "NO_PROXY":
			noProxy = v
		}
	}
	return httpProxy, httpsProxy, noProxy, httpProxy != "" || httpsProxy != ""
}

// dockerCLIProxyConfig renders Docker CLI config content carrying nothing but
// proxies.default, taken from env. Returns nil when env names no proxy, so the
// caller writes nothing at all.
//
// Docker CLI proxy injection is client-side: the CLI stamps
// proxies.default.{httpProxy,httpsProxy,noProxy} into every container it builds
// or creates, and does not pass on its own environment. So forwarding the proxy
// into the agent container covers what the agent itself talks to, but leaves
// any container the agent starts with no proxy — which is what this file fixes.
//
// Proxies are the only key written. The host's config is not a template for
// this one: it carries machine-local settings — currentContext naming a Docker
// Desktop context, credsStore naming a helper binary — that are meaningless in
// the container and break the CLI outright there.
func dockerCLIProxyConfig(env []string) []byte {
	httpProxy, httpsProxy, noProxy, ok := proxiesFromEnv(env)
	if !ok {
		return nil
	}

	def := map[string]string{}
	for key, val := range map[string]string{"httpProxy": httpProxy, "httpsProxy": httpsProxy, "noProxy": noProxy} {
		if val == "" {
			continue
		}
		def[key] = val
	}

	out, _ := json.Marshal(map[string]any{"proxies": map[string]any{"default": def}}) // strings only, never fails
	return out
}

// writeDockerCLIConfig renders the Docker CLI config into the container so that
// containers the agent creates inherit the proxy (see mergeDockerCLIProxies).
// The values are the ones the container itself got — already rewritten to
// host.docker.internal, already carrying the full NO_PROXY bypass list — so
// there is one source of truth for them.
//
// The file is written from scratch rather than derived from the host's, whose
// machine-local keys would break the CLI inside the container. Loop's own agent
// image ships no Docker CLI config, so there is nothing to preserve; a custom
// container_image that bakes one in has it replaced.
//
// Nothing is written when no proxy is configured. The file is stamped with the
// agent user's ids rather than relying on the entrypoint's chown, which skips
// directories that are already agent-owned.
//
// The tar is extracted at / and carries every ancestor directory, because the
// daemon rejects a copy whose destination does not exist yet and the home dir
// often does not: the image has no /home/<user>, and the container mirrors the
// host home path, which only appears once a bind mount under it materialises.
func (r *DockerRunner) writeDockerCLIConfig(ctx context.Context, containerID string, env []string) error {
	// Checked before anything else so that a daemon with no proxy configured
	// costs nothing: no config read, no copy, no Docker API call at all.
	if _, _, _, ok := proxiesFromEnv(env); !ok {
		return nil
	}
	dir := dockerCLIConfigDir(env)
	if dir == "" {
		return nil
	}

	data := dockerCLIProxyConfig(env)

	uid, gid := r.sys.Getuid(), r.sys.Getgid()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// Ancestors stay 0755 so any other uid can still traverse them; only the
	// config dir itself, which may end up holding credentials, is locked down.
	for _, ancestor := range ancestorDirs(dir) {
		_ = tw.WriteHeader(&tar.Header{
			Name:     ancestor + "/",
			Typeflag: tar.TypeDir,
			Mode:     0755,
			Uid:      uid,
			Gid:      gid,
		})
	}
	rel := strings.TrimPrefix(dir, "/")
	_ = tw.WriteHeader(&tar.Header{
		Name:     rel + "/",
		Typeflag: tar.TypeDir,
		Mode:     0700,
		Uid:      uid,
		Gid:      gid,
	})
	_ = tw.WriteHeader(&tar.Header{
		Name: filepath.Join(rel, dockerCLIConfigName),
		Mode: 0600,
		Size: int64(len(data)),
		Uid:  uid,
		Gid:  gid,
	})
	_, _ = tw.Write(data)
	_ = tw.Close()

	return r.client.CopyToContainer(ctx, containerID, "/", &buf)
}

// ancestorDirs returns dir's ancestors below the root, outermost first and
// relative to /, as tar entry names. The root itself is left out — it always
// exists, and an entry for it would rewrite its mode and owner.
func ancestorDirs(dir string) []string {
	rel := strings.Trim(dir, "/")
	parts := strings.Split(rel, "/")
	var out []string
	for i := 1; i < len(parts); i++ {
		out = append(out, strings.Join(parts[:i], "/"))
	}
	return out
}

// addProxyEnv adds cfg's proxy — falling back to the daemon's own environment
// — to env, rewriting localhost addresses to host.docker.internal.
// extraNoProxyHosts are added to NO_PROXY (e.g. Chrome container hostname).
func (r *DockerRunner) addProxyEnv(env []string, cfg *config.Config, extraNoProxyHosts ...string) []string {
	proxyEnv := ProxyEnv(ProxySettingsFromConfig(cfg), r.sys.Getenv, extraNoProxyHosts...)
	r.warnProxyMissing(cfg, proxyEnv)
	return append(env, proxyEnv...)
}

// warnProxyMissing logs when a container is about to be created with no proxy
// even though the config carries proxy settings — no_proxy is only worth
// setting behind a proxy. Without this the container looks healthy right up
// until an outbound call fails minutes later, and the cause (a daemon launched
// before the proxy was exported) is invisible from inside.
func (r *DockerRunner) warnProxyMissing(cfg *config.Config, proxyEnv []string) {
	if len(proxyEnv) > 0 || r.logger == nil || cfg == nil || len(cfg.Proxies.NoProxy) == 0 {
		return
	}
	r.logger.Warn("creating container with no proxy: config sets proxies.no_proxy but neither config nor the daemon environment names a proxy",
		"hint", "set proxies.http_proxy/https_proxy in config")
}

// ensureNoProxy ensures host.docker.internal (and any extra hosts) are in
// NO_PROXY and no_proxy so the container's API calls bypass the proxy.
func ensureNoProxy(env []string, extraHosts ...string) []string {
	hosts := append([]string{"host.docker.internal", "localhost", "127.0.0.1", "::1", dockerBridgeCIDR}, extraHosts...)
	found := false
	for i, e := range env {
		for _, key := range []string{"NO_PROXY=", "no_proxy="} {
			if strings.HasPrefix(e, key) {
				found = true
				val := strings.TrimPrefix(e, key)
				for _, host := range hosts {
					if !strings.Contains(val, host) {
						if val != "" {
							val += ","
						}
						val += host
					}
				}
				env[i] = key + val
			}
		}
	}
	if !found {
		all := strings.Join(hosts, ",")
		env = append(env, "NO_PROXY="+all, "no_proxy="+all)
	}
	return env
}

// AgentAPIBase returns the base URL agent containers use to reach the loop API.
// Defaults to host.docker.internal (correct when the daemon runs on the Docker
// host), but honors cfg.APIAdvertiseURL when set — needed when the daemon ITSELF
// runs in a container, so agents reach it over the Docker network rather than
// the host (where host.docker.internal:<port> would hit a different daemon).
func AgentAPIBase(cfg *config.Config) string {
	if cfg.APIAdvertiseURL != "" {
		return cfg.APIAdvertiseURL
	}
	return "http://host.docker.internal" + cfg.APIAddr
}

// localhostToDockerHost rewrites localhost proxy addresses so they resolve
// inside the container. E.g. ":3128" → "http://host.docker.internal:3128",
// "http://127.0.0.1:3128" → "http://host.docker.internal:3128".
func localhostToDockerHost(v string) string {
	// Bare port like ":3128"
	if strings.HasPrefix(v, ":") {
		return "http://host.docker.internal" + v
	}

	r := strings.NewReplacer(
		"://localhost:", "://host.docker.internal:",
		"://localhost/", "://host.docker.internal/",
		"://127.0.0.1:", "://host.docker.internal:",
		"://127.0.0.1/", "://host.docker.internal/",
	)
	result := r.Replace(v)
	// Handle trailing-slash-less variants like "http://localhost"
	for _, suffix := range []string{"://localhost", "://127.0.0.1"} {
		if before, ok := strings.CutSuffix(result, suffix); ok {
			result = before + "://host.docker.internal"
		}
	}
	return result
}

// writeMCPConfig creates host directories and writes the per-channel MCP
// config file. Returns the config file path. The .loop dir and the file stay
// in workDir: the agent writes there, and a symlink it planted can't turn
// the write onto a host file.
func (r *DockerRunner) writeMCPConfig(workDir, channelID, apiURL, authorID, agentID string, mcpArgs []string, cfg *config.Config) (string, error) {
	if err := r.sys.MkdirAll(workDir, 0o755); err != nil {
		return "", fmt.Errorf("creating host directory %s: %w", workDir, err)
	}
	loopDir := filepath.Join(workDir, ".loop")
	if err := r.sys.MkdirAllIn(workDir, loopDir, 0o755); err != nil {
		return "", fmt.Errorf("creating host directory %s: %w", loopDir, err)
	}

	mcpConfigPath := mcpConfigPathForAgent(workDir, channelID, agentID)
	mcpCfg := buildMCPConfig(channelID, apiURL, workDir, authorID, agentID, mcpArgs, cfg.Memory.Enabled, cfg.Browser, cfg.MCPServers)
	mcpJSON, _ := json.MarshalIndent(mcpCfg, "", "  ")
	if err := r.sys.WriteFileIn(workDir, mcpConfigPath, mcpJSON, 0o644); err != nil {
		return "", fmt.Errorf("writing mcp config: %w", err)
	}
	return mcpConfigPath, nil
}

// buildContainerMounts processes config mounts and adds the workDir bind.
// If parentDirPath is set and workDir is inside it (worktree), also mounts
// the parent so the container sees the main .git directory. Binds exposing a
// protected dir are dropped, or masked when read-only ancestors (see
// dropProtectedBinds).
// Returns the bind strings, the container paths to cover with an empty
// read-only tmpfs, and any named-volume container paths that need chown.
func (r *DockerRunner) buildContainerMounts(mounts []string, workDir, parentDirPath string, extraDirs []string) (binds, masks, chownPaths []string) {
	for _, mount := range mounts {
		if ms, err := parseMountSpec(mount); err == nil && config.IsNamedVolume(ms.Host) {
			expanded, _ := r.expandPath(ms.Container)
			if expanded != "" {
				chownPaths = append(chownPaths, expanded)
			}
		}
		bind, err := r.processMount(mount)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: skipping mount %s: %v\n", mount, err)
			continue
		}
		if bind != "" {
			binds = append(binds, bind)
		}
	}

	if excludesBind := r.gitExcludesMount(); excludesBind != "" {
		binds = append(binds, excludesBind)
	}

	// Worktree threads: mount the parent project dir (which includes the
	// worktree subdir) so the container sees the main .git directory.
	// Otherwise mount just the workDir.
	if parentDirPath != "" && strings.HasPrefix(workDir, parentDirPath+"/") {
		// Worktree is inside the parent — mounting parent covers both.
		binds = append(binds, parentDirPath+":"+parentDirPath)
	} else {
		binds = append(binds, workDir+":"+workDir)
		// External worktree (outside parent dir): mount parent separately for .git access.
		// Skip when parent == workDir (e.g. a worktree task whose thread was
		// deleted mid-flight) — Docker rejects duplicate mount targets.
		if parentDirPath != "" && parentDirPath != workDir {
			binds = append(binds, parentDirPath+":"+parentDirPath)
		}
	}

	// Mount extra directories for multi-dir workspaces.
	// Build a set of already-mounted container paths to avoid duplicates.
	mounted := make(map[string]bool, len(binds))
	for _, b := range binds {
		if parts := strings.SplitN(b, ":", 3); len(parts) >= 2 {
			mounted[parts[1]] = true
		}
	}
	for _, dir := range extraDirs {
		expanded, err := r.expandPath(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: skipping extra dir %s: %v\n", dir, err)
			continue
		}
		if expanded == workDir || expanded == parentDirPath || mounted[expanded] {
			continue
		}
		if parentDirPath != "" && strings.HasPrefix(expanded, parentDirPath+"/") {
			continue
		}
		binds = append(binds, expanded+":"+expanded)
	}

	binds, masks = r.dropProtectedBinds(binds)
	return binds, masks, chownPaths
}

// filterMountedCopyFiles removes entries from copyFiles whose expanded paths
// are already bind-mounted into the container, avoiding "device or resource busy"
// errors from CopyToContainer.
func (r *DockerRunner) filterMountedCopyFiles(copyFiles, binds []string) []string {
	// Build set of bind-mounted container paths.
	mounted := make(map[string]struct{}, len(binds))
	for _, b := range binds {
		if ms, err := parseMountSpec(b); err == nil {
			mounted[ms.Container] = struct{}{}
		}
	}

	var filtered []string
	for _, f := range copyFiles {
		expanded, err := r.expandPath(f)
		if err != nil {
			filtered = append(filtered, f) // keep on error; copyFiles handles it
			continue
		}
		if _, ok := mounted[expanded]; ok {
			continue // skip — already bind-mounted
		}
		filtered = append(filtered, f)
	}
	return filtered
}

// copyFiles copies the given host files into the container so that each
// container gets its own copy instead of sharing a Docker volume.
// Files that don't exist are silently skipped. For ~/.claude.json the consent
// flags are merged in (see mergeClaudeFlags), keyed on workDir, so the
// interactive agent TUI skips the onboarding / bypass / trust dialogs it can't
// answer — without disturbing the user's auth or other files.
func (r *DockerRunner) copyFiles(ctx context.Context, containerID string, files []string, workDir string) error {
	for _, f := range files {
		expanded, err := r.expandPath(f)
		if err != nil {
			return fmt.Errorf("expanding path %s: %w", f, err)
		}

		data, err := r.sys.ReadFile(expanded)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading %s: %w", f, err)
		}

		dir := filepath.Dir(expanded)
		name := filepath.Base(expanded)
		if name == ".claude.json" {
			data = mergeClaudeFlags(data, workDir)
		}

		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0644,
			Size: int64(len(data)),
		})
		_, _ = tw.Write(data)
		_ = tw.Close()

		if err := r.client.CopyToContainer(ctx, containerID, dir, &buf); err != nil {
			return err
		}
	}
	return nil
}

// mergeClaudeFlags returns ~/.claude.json content with the consent flags Loop's
// sandboxed agents need, merged into `existing` (which may be empty/nil/invalid).
// Every existing key is preserved — notably oauthAccount auth — and only these
// are added/overwritten:
//   - global: hasCompletedOnboarding, bypassPermissionsModeAccepted
//   - projects[workDir]: hasTrustDialogAccepted, hasCompletedProjectOnboarding
//
// Without them the interactive Claude TUI (Chat Terminals) stalls on the
// onboarding, "Bypass Permissions mode" consent, and "trust this folder" dialogs
// — which an automated agent can't answer. Invalid JSON is treated as empty.
func mergeClaudeFlags(existing []byte, workDir string) []byte {
	m := map[string]any{}
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &m); err != nil || m == nil {
			m = map[string]any{}
		}
	}
	m["hasCompletedOnboarding"] = true
	m["bypassPermissionsModeAccepted"] = true

	projects, ok := m["projects"].(map[string]any)
	if !ok || projects == nil {
		projects = map[string]any{}
	}
	entry, ok := projects[workDir].(map[string]any)
	if !ok || entry == nil {
		entry = map[string]any{}
	}
	entry["hasTrustDialogAccepted"] = true
	entry["hasCompletedProjectOnboarding"] = true

	// Inherit project-scoped MCP servers from the nearest ancestor project.
	// Claude Code keys `projects[<cwd>].mcpServers` by the exact working dir,
	// but a git worktree agent runs at the worktree path — not the repo root
	// where the user configured them. Without this, worktree
	// (and nested-worktree task) agents silently lose those MCP servers. Only
	// fill in when the worktree has none of its own so an explicit override wins.
	if _, has := entry["mcpServers"]; !has {
		if servers := nearestAncestorMCPServers(projects, workDir); servers != nil {
			entry["mcpServers"] = servers
		}
	}

	projects[workDir] = entry
	m["projects"] = projects

	out, _ := json.Marshal(m) // a map decoded from JSON always re-marshals
	return out
}

// nearestAncestorMCPServers returns the non-empty mcpServers value of the
// deepest project path in projects that is a filesystem ancestor of workDir
// (workDir itself is excluded). Returns nil when no ancestor defines any.
func nearestAncestorMCPServers(projects map[string]any, workDir string) any {
	best := ""
	var bestServers any
	for path, v := range projects {
		if !isAncestorDir(path, workDir) {
			continue
		}
		pm, ok := v.(map[string]any)
		if !ok {
			continue
		}
		servers, ok := pm["mcpServers"]
		if !ok || servers == nil {
			continue
		}
		if sm, ok := servers.(map[string]any); ok && len(sm) == 0 {
			continue
		}
		if len(path) > len(best) {
			best, bestServers = path, servers
		}
	}
	return bestServers
}

// isAncestorDir reports whether ancestor is a strict parent directory of child.
func isAncestorDir(ancestor, child string) bool {
	if ancestor == "" {
		return false
	}
	return strings.HasPrefix(child, strings.TrimRight(ancestor, "/")+"/")
}

// withClaudeConfig ensures ~/.claude.json is the first copy_files entry so every
// agent container gets a flag-merged copy (see mergeClaudeFlags) regardless of
// the user's copy_files config — the merge happens in copyFiles, keyed on the
// basename. Deduped if the caller already listed it.
func withClaudeConfig(copyFiles []string) []string {
	const claudeJSON = "~/.claude.json"
	out := make([]string, 0, len(copyFiles)+1)
	out = append(out, claudeJSON)
	for _, f := range copyFiles {
		if f != claudeJSON {
			out = append(out, f)
		}
	}
	return out
}

// newGateToken returns 32 bytes of crypto/rand hex. Per-container bearer
// token used to authenticate HTTP callbacks from in-container loop-
// dockerproxy + loop-syscallwrap parent. Uses osRandRead so tests can
// inject a deterministic value.
func (r *DockerRunner) newGateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := r.osRandRead(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// proxyPolicyJSON mirrors the subset of config.DockerProxyConfig that
// loop-dockerproxy reads. Keeping it explicit (rather than serialising the
// whole DockerProxyConfig) avoids leaking the Enabled flag into the container
// and lets us splice in per-container body rules without mutating cfg.
type proxyPolicyJSON struct {
	DefaultDecision types.Decision          `json:"default_decision"`
	HTTPRules       []types.HTTPServiceRule `json:"http_rules"`
	BodyRules       []types.BodyRule        `json:"body_rules"`
}

// writeProxyPolicyFile serialises cfg.DockerProxy to JSON at
// {policyDir}/<channel>/proxy-policy.json and returns the host path. Returns
// ("", nil) when the proxy is disabled OR when policyDir is unset (tests).
// loop-dockerproxy reads the same JSON shape.
//
// Keyed by channel (not cid) so all per-channel artifacts — policy files and
// audit logs — share one tree. Concurrent same-channel spawns are safe: the
// payload is derived from global config plus the channel's stable workDir,
// so overwrites are idempotent.
//
// binds are the agent container's own mounts; the bind allowlist is injected
// here (not in the static defaults) because it depends on them.
func (r *DockerRunner) writeProxyPolicyFile(cfg *config.Config, channelID string, binds []string) (string, error) {
	if !cfg.Gates.DockerProxy.Enabled {
		return "", nil
	}
	if r.policyDir == "" {
		return "", nil
	}
	dir := filepath.Join(r.policyDir, policyChannelKey(channelID))
	if err := r.sys.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("creating policy dir: %w", err)
	}
	rw, ro := agentMountDirs(binds)
	payload := proxyPolicyJSON{
		DefaultDecision: cfg.Gates.DockerProxy.DefaultDecision,
		HTTPRules:       cfg.Gates.DockerProxy.HTTPRules,
		BodyRules:       append(r.protectedDirBodyRules(), injectBindAllowlist(cfg.Gates.DockerProxy.BodyRules, rw, ro)...),
	}
	raw, _ := json.Marshal(payload)
	path := filepath.Join(dir, "proxy-policy.json")
	if err := r.sys.WriteFile(path, raw, 0o640); err != nil {
		return "", fmt.Errorf("writing proxy policy: %w", err)
	}
	return path, nil
}

// gatePolicyJSON mirrors the subset of config.AgentgateConfig that
// loop-syscallwrap parent reads. Keeping it here (rather than
// serialising the whole AgentgateConfig) makes the wire format
// explicit and avoids leaking the Enabled flag into the container.
type gatePolicyJSON struct {
	DefaultDecision types.Decision      `json:"default_decision"`
	PathRules       []types.PathRule    `json:"path_rules"`
	CommandRules    []types.CommandRule `json:"command_rules"`
	FileRules       []types.FileRule    `json:"file_rules"`
	GitGuardRoots   []string            `json:"git_guard_roots,omitempty"`
}

// writeGatePolicyFile serialises the subset of cfg.Gates.Agentgate that the
// in-container seccomp gate needs and writes it to
// {policyDir}/<channel>/gate-policy.json. Returns ("", nil) when the gate is
// disabled OR when policyDir is unset.
//
// Keyed by channel (shared with proxy policy + audit) so all per-channel
// artifacts live under one tree. Concurrent same-channel spawns are safe:
// the payload derives from global config and the channel's stable workDir,
// so overwrites are idempotent.
//
// workDir/parentDirPath come from the per-channel mount setup — the workspace
// allow rule is injected here (not in the static defaults) because the real
// workspace path is the host bind-mount path, not a fixed /work.
func (r *DockerRunner) writeGatePolicyFile(cfg *config.Config, channelID, workDir, parentDirPath string, binds []string) (string, error) {
	if !cfg.Gates.Agentgate.Enabled {
		return "", nil
	}
	if r.policyDir == "" {
		return "", nil
	}
	dir := filepath.Join(r.policyDir, policyChannelKey(channelID))
	if err := r.sys.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("creating policy dir: %w", err)
	}
	payload := gatePolicyJSON{
		DefaultDecision: cfg.Gates.Agentgate.DefaultDecision,
		PathRules:       cfg.Gates.Agentgate.PathRules,
		CommandRules:    injectWorkspaceRmRfRule(cfg.Gates.Agentgate.CommandRules, workDir, parentDirPath),
		FileRules:       GateFileRules(cfg, workDir, parentDirPath),
		GitGuardRoots:   gitGuardRoots(binds),
	}
	raw, _ := json.Marshal(payload)
	path := filepath.Join(dir, "gate-policy.json")
	if err := r.sys.WriteFile(path, raw, 0o640); err != nil {
		return "", fmt.Errorf("writing gate policy: %w", err)
	}
	return path, nil
}

// GateFileRules returns the agentgate file rules an agent container working
// in workDir runs under: cfg's, with the workspace allow and the project
// config and policy self-denies in place.
func GateFileRules(cfg *config.Config, workDir, parentDirPath string) []types.FileRule {
	return injectPolicySelfDenyRule(injectClaudeSettingsRule(injectProjectConfigRule(injectWorkspaceRule(cfg.Gates.Agentgate.FileRules, workDir, parentDirPath), workDir, parentDirPath), workDir, parentDirPath))
}

// policyChannelKey returns the sanitized channel-directory name used as the
// per-channel root under policyDir. Falls back to "unkeyed" when channelID
// is empty (ad-hoc one-shot runs) so the path is always well-formed.
func policyChannelKey(channelID string) string {
	if channelID == "" {
		return "unkeyed"
	}
	return SanitizeName(channelID)
}

// ensureGateAuditDir creates the host dir that backs the in-container
// /var/log/loop-gate bind. Returns ("", nil) when policyDir is unset (tests).
//
// Keyed by channel/thread, NOT by container: every restart of the same
// channel reuses the same dir, so the rotating jsonl files accumulate one
// ongoing history instead of fragmenting across thousands of per-spawn
// dirs. Path: {policyDir}/<sanitized-channel>/audit/ — channel is the
// primary key so all per-channel artifacts (policy file, audit log, future
// per-channel state) live under one tree. Falls back to the dirPath
// basename when channelID is empty (ad-hoc one-shot runs).
//
// The dir is created 0o770 so the in-container parent (uid 0) can write
// into it; host owner is whoever runs the loop daemon.
func (r *DockerRunner) ensureGateAuditDir(channelID, dirPath string) (string, error) {
	if r.policyDir == "" {
		return "", nil
	}
	base := channelID
	if base == "" {
		base = filepath.Base(dirPath)
	}
	if base == "" || base == "." || base == "/" {
		base = ""
	}
	dir := filepath.Join(r.policyDir, policyChannelKey(base), "audit")
	if err := r.sys.MkdirAll(dir, 0o770); err != nil {
		return "", fmt.Errorf("creating audit dir: %w", err)
	}
	return dir, nil
}

// agentMountDirs returns the host paths the agent already has at the same
// path inside its container, read-write (the workspace, the worktree parent,
// extra dirs, the playground and same-path config mounts) and read-only
// (~/.gitconfig, ~/.ssh and the like). A nested container binding one of
// them the same way gets no access the agent lacks. Named volumes and the
// docker socket are left out.
func agentMountDirs(binds []string) (rw, ro []string) {
	for _, b := range binds {
		ms, err := parseMountSpec(b)
		if err != nil || !strings.HasPrefix(ms.Host, "/") || ms.Host != ms.Container ||
			ms.Host == "/var/run/docker.sock" || ms.Host == "/run/docker.sock" ||
			slices.Contains(rw, ms.Host) || slices.Contains(ro, ms.Host) {
			continue
		}
		if slices.Contains(strings.Split(ms.Mode, ","), "ro") {
			ro = append(ro, ms.Host)
		} else {
			rw = append(rw, ms.Host)
		}
	}
	return rw, ro
}

// bindRoots returns the directories among rw, the mounts the docker proxy
// pins binds to (LOOP_DOCKERPROXY_BIND_ROOTS). A volume can't be bound to
// a file ("not a directory" at start), and a file needs no pinning: it's a
// mount point in the agent container, so the agent can't replace it with a
// symlink (EBUSY). Paths that can't be stat'ed are kept.
func (r *DockerRunner) bindRoots(rw []string) []string {
	var roots []string
	for _, d := range rw {
		if fi, err := r.sys.Stat(d); err == nil && !fi.IsDir() {
			continue
		}
		roots = append(roots, d)
	}
	return roots
}

// bindHostPaths returns root=path pairs (LOOP_DOCKERPROXY_BIND_HOST_PATHS)
// for the roots whose host path differs once symlinks are resolved, e.g.
// /tmp/x=/private/tmp/x on macOS. Docker Desktop reports a bind volume's
// device that way, so the proxy needs it to recognise the volume it made.
func (r *DockerRunner) bindHostPaths(roots []string) []string {
	var pairs []string
	for _, root := range roots {
		if p, err := r.sys.EvalSymlinks(root); err == nil && p != root {
			pairs = append(pairs, root+"="+p)
		}
	}
	return pairs
}

// injectBindAllowlist confines the bind mounts of containers the agent
// creates to the agent's own mounts (rw, and ro for read-only binds):
//
//   - deny rules keep firing on their source_path_in values, except that a
//     value matching one of the mounts outright (`^/home(/|$)` against a
//     workspace under /home on Linux) no longer fires for sources that
//     resolve inside them — the value is split into its own check with an
//     Except list, so narrower values (a user's `^<workspace>/secrets`)
//     still fire;
//   - an approve rule appended last asks for any host-path bind that
//     resolves outside the rw mounts, unless it is a read-only bind inside
//     the ro ones. On Docker Desktop the daemon resolves binds on the
//     host's shared folders, so without it `-v /Users/<me>:/h` would hand a
//     container the whole home directory.
//
// Deny rules are matched per request, first match wins, so an allow rule
// can't express "these binds are fine" without also skipping the denies for
// the request's other fields.
func injectBindAllowlist(rules []types.BodyRule, rw, ro []string) []types.BodyRule {
	patterns := func(dirs []string) []string {
		var out []string
		for _, d := range dirs {
			out = append(out, "^"+regexp.QuoteMeta(d)+"($|/)")
		}
		return out
	}
	allowed, readOnly := patterns(rw), patterns(ro)
	dirs := append(slices.Clone(rw), ro...)
	exempt := append(slices.Clone(allowed), readOnly...)
	out := make([]types.BodyRule, 0, len(rules)+1)
	for _, r := range rules {
		if r.Decision == types.DecisionDeny {
			r.JSONChecks = exemptAgentMounts(r.JSONChecks, dirs, exempt)
		}
		out = append(out, r)
	}
	notIn := func(path string) types.JSONCheck {
		return types.JSONCheck{Path: path, Op: "source_path_not_in", Values: allowed, ReadOnlyValues: readOnly}
	}
	return append(out, types.BodyRule{
		AppliesTo:    "POST ^/containers/create$",
		ContentTypes: []string{"application/json"},
		MaxBodyBytes: 1048576,
		// Whole mounts, so the check sees ReadOnly next to Source.
		JSONChecks: []types.JSONCheck{notIn("HostConfig.Binds[*]"), notIn("HostConfig.Mounts[*]")},
		Decision:   types.DecisionApprove,
		Message:    "bind mount outside the agent's own mounts",
	})
}

// exemptAgentMounts splits each source_path_in check into the values that
// match one of dirs (which get allowed as Except) and the rest, which are
// left as they were. Checks within a rule are ORed, so the split keeps the
// rule's meaning for every other source.
func exemptAgentMounts(checks []types.JSONCheck, dirs, allowed []string) []types.JSONCheck {
	out := make([]types.JSONCheck, 0, len(checks))
	for _, c := range checks {
		var narrow, broad []string
		for _, v := range c.Values {
			if re, err := regexp.Compile(v); err == nil && slices.ContainsFunc(dirs, re.MatchString) {
				broad = append(broad, v)
			} else {
				narrow = append(narrow, v)
			}
		}
		if c.Op != "source_path_in" || len(broad) == 0 {
			out = append(out, c)
			continue
		}
		if len(narrow) > 0 {
			n := c
			n.Values = narrow
			out = append(out, n)
		}
		b := c
		b.Values = broad
		b.Except = append(slices.Clone(c.Except), allowed...)
		out = append(out, b)
	}
	return out
}

// injectWorkspaceRmRfRule inserts an Allow command rule for `rm` whose
// ArgsPattern accepts any combination of flags followed by paths under the
// channel's workspace (workDir, optionally also parentDirPath). The rule is
// prepended so it fires before the static `rm -rf on absolute path` deny —
// agents routinely `rm -rf` build outputs inside their own project tree, and
// without this whitelist the deny would block legitimate cleanup.
//
// Mirrors the /tmp allow's "every positional arg must be a workspace path"
// shape: a mixed `rm -rf /workspace/build /etc/passwd` won't match (the /etc
// path falls outside the alternation) and falls through to the deny.
//
// Returns rules unchanged when workDir is empty (ad-hoc one-shot runs).
func injectWorkspaceRmRfRule(rules []types.CommandRule, workDir, parentDirPath string) []types.CommandRule {
	if workDir == "" {
		return rules
	}
	prefixes := []string{regexp.QuoteMeta(workDir)}
	if parentDirPath != "" && parentDirPath != workDir {
		prefixes = append(prefixes, regexp.QuoteMeta(parentDirPath))
	}
	alt := "(?:" + strings.Join(prefixes, "|") + ")"
	pattern := `^(-[a-zA-Z]+\s+)*` + alt + `(/\S*)?(\s+` + alt + `(/\S*)?)*$`
	ws := types.CommandRule{
		Commands:     []string{"rm"},
		ArgsPatterns: []string{pattern},
		Decision:     types.DecisionAllow,
		Message:      "rm under workspace",
	}
	out := make([]types.CommandRule, 0, len(rules)+1)
	out = append(out, ws)
	out = append(out, rules...)
	return out
}

// injectWorkspaceRule inserts a workspace fast-path Allow rule into the file
// rules list at the first position following any Deny/Approve rules. This
// keeps generic denies (**/.ssh/**, etc.) and Approve markers (approve-me*)
// matching first, while granting blanket access to the real workspace path.
// A trusted project's allows come before the overridable built-in denies
// (see config.layerRules), so the search starts after the last of those:
// the workspace allow never lets a credentials path in the workspace through.
// Git config and hooks in the workspace aren't rules here: the gate's git
// guard covers them under every writable host mount (see gitGuardRoots).
func injectWorkspaceRule(rules []types.FileRule, workDir, parentDirPath string) []types.FileRule {
	if workDir == "" {
		return rules
	}
	roots := []string{workDir}
	if parentDirPath != "" && parentDirPath != workDir {
		roots = append(roots, parentDirPath)
	}
	var paths []string
	for _, root := range roots {
		paths = append(paths, root+"/**")
	}
	ws := types.FileRule{
		Paths:      paths,
		Operations: []string{"read", "write", "create", "delete", "stat", "list", "chmod", "chown", "link"},
		Decision:   types.DecisionAllow,
		Message:    "workspace fast-path",
	}
	start := 0
	for i, r := range rules {
		if r.Overridable {
			start = i + 1
		}
	}
	insertAt := len(rules)
	for i := start; i < len(rules); i++ {
		if rules[i].Decision == types.DecisionAllow {
			insertAt = i
			break
		}
	}
	out := make([]types.FileRule, 0, len(rules)+1)
	out = append(out, rules[:insertAt]...)
	out = append(out, ws)
	out = append(out, rules[insertAt:]...)
	return out
}

// gitGuardRoots returns the container paths of the writable host binds.
// A repo's config and hooks there run code the next time anyone uses git
// on the host (core.fsmonitor, core.sshCommand, a pre-commit hook), so the
// gate's git guard covers them. Read-only binds and named volumes don't
// reach the host's git, and scratch repos in the container (/tmp) don't
// either.
func gitGuardRoots(binds []string) []string {
	var roots []string
	for _, b := range binds {
		ms, err := parseMountSpec(b)
		if err != nil || config.IsNamedVolume(ms.Host) || slices.Contains(strings.Split(ms.Mode, ","), "ro") {
			continue
		}
		roots = append(roots, ms.Container)
	}
	return roots
}

// gatePolicyMountDir is where runner.go bind-mounts the gate and docker-proxy
// policy files (read-only) inside the agent container.
const gatePolicyMountDir = "/etc/loop"

// projectConfigDirs returns the .loop directories loop builds the channel's
// containers from: the project config in each, and the child image's
// Dockerfile under container/. Worktree threads also read the parent's.
func projectConfigDirs(workDir, parentDirPath string) []string {
	if workDir == "" {
		return nil
	}
	dirs := []string{filepath.Join(workDir, ".loop")}
	if parentDirPath != "" && parentDirPath != workDir {
		dirs = append(dirs, filepath.Join(parentDirPath, ".loop"))
	}
	return dirs
}

// injectProjectConfigRule prepends an approve rule for changes to the
// project config and the child image's Dockerfile. Both sit in the workspace
// the agent may otherwise write freely, and the next container is built from
// them: mounts, copy_files, extra_dirs, gates, container_image. The .loop
// directory itself is covered too, so it can't be swapped for another by
// rename. Prepended after the merge like injectPolicySelfDenyRule, so no
// config layer — the project's included — can precede it.
func injectProjectConfigRule(rules []types.FileRule, workDir, parentDirPath string) []types.FileRule {
	dirs := projectConfigDirs(workDir, parentDirPath)
	if len(dirs) == 0 {
		return rules
	}
	var paths []string
	for _, d := range dirs {
		paths = append(paths, d, d+"/config.json", d+"/container", d+"/container/**")
	}
	rule := types.FileRule{
		Paths:      paths,
		Operations: []string{"write", "create", "delete", "chmod", "chown", "link"},
		Decision:   types.DecisionApprove,
		Message:    "project config: loop builds the next container from .loop/config.json and .loop/container/",
	}
	return append([]types.FileRule{rule}, rules...)
}

// injectClaudeSettingsRule prepends a Deny on Claude settings files anywhere
// in the workspace. The default rule only covers home-dir trees, and a
// workspace may sit elsewhere; a settings file there would add hooks and
// permission allows to the next host session opened in the repo. Prepended
// after the merge like injectPolicySelfDenyRule, so no config layer can
// precede it.
func injectClaudeSettingsRule(rules []types.FileRule, workDir, parentDirPath string) []types.FileRule {
	if workDir == "" {
		return rules
	}
	roots := []string{workDir}
	if parentDirPath != "" && parentDirPath != workDir {
		roots = append(roots, parentDirPath)
	}
	var paths []string
	for _, root := range roots {
		paths = append(paths, root+"/**/.claude/settings.json", root+"/**/.claude/settings.local.json")
	}
	rule := types.FileRule{
		Paths:      paths,
		Operations: []string{"write", "create", "delete", "chmod", "link"},
		Decision:   types.DecisionDeny,
		Message:    "claude settings file is read-only to the agent",
	}
	return append([]types.FileRule{rule}, rules...)
}

// injectPolicySelfDenyRule pins a Deny on the gate's own policy directory at
// the head of the file rules, so the gate cannot be talked out of protecting
// the file it was compiled from.
//
// Position matters. Both config layers author rules by *prepending* them
// (config.mergeProjectConfig), and the project layer is {workDir}/.loop/
// config.json — which sits inside the workspace the agent may write. So a rule
// that reaches the policy through config can always be shadowed by an `allow`
// the agent writes for itself, taking effect on the next container start.
// Injecting here, after every merge, is the one position no config can precede.
//
// `link` belongs in the operation list even though the generic /etc/** deny
// omits it: linkat/symlinkat are matched on the *new* path only (see
// agentgate.syscallSpecs), so without it an agent could hardlink the policy
// file into the workspace — same filesystem, blanket-allowed — and write
// through the second name. Reads stay allowed; the file is not a secret and
// seeing the active policy is useful when debugging a denial.
func injectPolicySelfDenyRule(rules []types.FileRule) []types.FileRule {
	self := types.FileRule{
		Paths:      []string{gatePolicyMountDir + "/**"},
		Operations: []string{"write", "create", "delete", "chmod", "chown", "link"},
		Decision:   types.DecisionDeny,
		Message:    "gate policy directory is read-only to the agent",
	}
	out := make([]types.FileRule, 0, len(rules)+1)
	out = append(out, self)
	out = append(out, rules...)
	return out
}
