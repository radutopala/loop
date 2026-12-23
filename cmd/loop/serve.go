package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"database/sql"

	"github.com/spf13/cobra"

	"github.com/radutopala/loop/internal/agentgate"
	"github.com/radutopala/loop/internal/agentregistry"
	"github.com/radutopala/loop/internal/api"
	"github.com/radutopala/loop/internal/backup"
	"github.com/radutopala/loop/internal/bot"
	"github.com/radutopala/loop/internal/browser"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/embeddings"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
	"github.com/radutopala/loop/internal/fsmigrate"
	"github.com/radutopala/loop/internal/githubapi"
	"github.com/radutopala/loop/internal/gitlabapi"
	"github.com/radutopala/loop/internal/local"
	"github.com/radutopala/loop/internal/logging"
	"github.com/radutopala/loop/internal/lsp"
	"github.com/radutopala/loop/internal/memory"
	"github.com/radutopala/loop/internal/monitor"
	"github.com/radutopala/loop/internal/orchestrator"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/pdfrender"
	"github.com/radutopala/loop/internal/pprofserver"
	"github.com/radutopala/loop/internal/quality/engine"
	"github.com/radutopala/loop/internal/quality/evolution"
	"github.com/radutopala/loop/internal/quality/graph"
	"github.com/radutopala/loop/internal/quality/metrics"
	"github.com/radutopala/loop/internal/quality/rules"
	"github.com/radutopala/loop/internal/quality/snapshot"
	"github.com/radutopala/loop/internal/review"
	"github.com/radutopala/loop/internal/scheduler"
	"github.com/radutopala/loop/internal/terminal"
	"github.com/radutopala/loop/internal/tunnel"
	"github.com/radutopala/loop/internal/types"
	"github.com/radutopala/loop/internal/workflow"
	"github.com/radutopala/loop/internal/worktree"
)

func (a *app) newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "serve",
		Aliases: []string{"s"},
		Short:   "Start the bot",
		RunE: func(_ *cobra.Command, _ []string) error {
			return a.serve()
		},
	}
}

func (a *app) ensureImageAsync(ctx context.Context, client container.DockerClient, cfg *config.Config, mgr *container.ImageLifecycleManager, logger *slog.Logger) {
	// Begun here rather than in the goroutine, so a run the daemon starts
	// right after this returns already waits for the build.
	endAgent := mgr.BeginBuild(cfg.ContainerImage)
	endChrome := mgr.BeginBuild(cfg.Browser.ChromeImage)
	go a.ensureImageWithBroadcast(ctx, client, cfg, mgr, logger, endAgent, endChrome)
}

// ensureImageWithBroadcast ensures the agent and Chrome images, then rebuilds
// the project images on the agent image. endAgent and endChrome end the
// builds ensureImageAsync began: the Chrome image's once it is ensured, the
// agent image's once the project image cascade has taken over from it.
func (a *app) ensureImageWithBroadcast(ctx context.Context, client container.DockerClient, cfg *config.Config, mgr *container.ImageLifecycleManager, logger *slog.Logger, endAgent, endChrome func()) {
	defer endAgent()
	mgr.SetStatus(container.ImageBuildStatus{State: "building", Phase: "checking"})
	logger.Info("ensuring agent image", "image", cfg.ContainerImage)
	setPhase := func(phase string) {
		mgr.SetStatus(container.ImageBuildStatus{State: "building", Phase: phase})
	}
	err := a.ensureImageRetrying(ctx, client, cfg, setPhase, logger)
	endChrome()
	if err != nil {
		logger.Error("ensuring agent image failed", "error", err)
		mgr.SetStatus(container.ImageBuildStatus{State: "failed", Error: err.Error()})
	} else {
		mgr.SetStatus(container.ImageBuildStatus{State: "completed"})
		mgr.RebuildChildren(ctx, endAgent)
		logger.Info("agent image ready", "image", cfg.ContainerImage)
	}
	go mgr.RunUpdateChecker(ctx, 30*time.Minute)
}

// ensureImageRetrying ensures the images, trying again after each of
// imageRetryWaits while the build fails on the registry or the network: a
// registry answering 429 or timing out once would otherwise leave the daemon
// without an agent image until it restarts, and every container start
// failing with "No such image". The builds stay begun meanwhile, so those
// starts wait for the retry instead.
func (a *app) ensureImageRetrying(ctx context.Context, client container.DockerClient, cfg *config.Config, setPhase func(string), logger *slog.Logger) error {
	err := a.ensureImage(ctx, client, cfg, setPhase)
	for _, wait := range a.imageRetryWaits {
		if err == nil || !transientImageError(err) {
			return err
		}
		logger.Warn("ensuring agent image failed, retrying", "retry_in", wait, "error", err)
		setPhase("retrying")
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		err = a.ensureImage(ctx, client, cfg, setPhase)
	}
	return err
}

// transientImageErrors are the image build failures that a later try can
// get past: the registry throttling or failing, or the network dropping.
var transientImageErrors = []string{
	"429 Too Many Requests",
	"toomanyrequests",
	"500 Internal Server Error",
	"502 Bad Gateway",
	"503 Service Unavailable",
	"504 Gateway Timeout",
	"TLS handshake timeout",
	"i/o timeout",
	"connection reset by peer",
}

// transientImageError reports whether err is one of transientImageErrors.
func transientImageError(err error) bool {
	msg := err.Error()
	for _, s := range transientImageErrors {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// imageVerifier returns the check for the published base images. Its cache is
// in the loop directory, beside containerDir.
func (a *app) imageVerifier(containerDir string) container.ImageVerifier {
	return a.newImageVerifier(filepath.Join(filepath.Dir(containerDir), "sigstore"))
}

// buildChromeImage builds the browser sidecar image from the container/ files,
// stamping it with the version that built it so a later start can tell whether
// it has fallen behind. Shared by the startup check and the rebuild action, so
// the two cannot label the same image differently.
//
// Its base brings in the current Chromium. A chrome.Dockerfile that doesn't
// start FROM the base is built fresh instead, for the same reason.
func (a *app) buildChromeImage(ctx context.Context, client container.DockerClient, containerDir, baseSource, chromeImage string) error {
	labels := map[string]string{"loop.built_at": time.Now().UTC().Format(time.RFC3339)}
	if container.IsReleaseVersion(a.version) {
		labels["loop.version"] = a.version
	}
	base := container.NewChromeBaseImage(client, a.sys, a.imageVerifier(containerDir), containerDir, baseSource, slog.Default())
	used, err := base.Used()
	if err != nil {
		return err
	}
	if !used {
		return client.ImageBuildFileFresh(ctx, containerDir, "chrome.Dockerfile", chromeImage, labels)
	}
	if err := base.Ensure(ctx); err != nil {
		return err
	}
	return client.ImageBuildFileLabels(ctx, containerDir, "chrome.Dockerfile", chromeImage, labels)
}

// chromeRebuilder binds the sidecar build to the deps it needs, so the
// lifecycle manager can ask for one without knowing about config or the
// version. A named type rather than a closure so it can be tested directly.
type chromeRebuilder struct {
	app          *app
	client       container.DockerClient
	containerDir string
	baseSource   string
	image        string
}

// rebuild matches the signature SetSidecarRebuilder wants.
func (c chromeRebuilder) rebuild(ctx context.Context) error {
	return c.app.buildChromeImage(ctx, c.client, c.containerDir, c.baseSource, c.image)
}

func (a *app) defaultEnsureImage(ctx context.Context, client container.DockerClient, cfg *config.Config, setPhase func(string)) error {
	// container/ files are populated by fsmigrate.Run earlier in serve(),
	// so we only need to manage the docker images here.
	containerDir := filepath.Join(cfg.LoopDir, "container")

	// Build agent image if missing or if Loop version changed.
	ids, err := client.ImageList(ctx, cfg.ContainerImage)
	if err != nil {
		return fmt.Errorf("listing images: %w", err)
	}
	needsBuild := len(ids) == 0
	if !needsBuild && container.IsReleaseVersion(a.version) {
		if labels, err := client.ImageInspectLabels(ctx, cfg.ContainerImage); err == nil && labels != nil {
			if imgVersion := labels["loop.version"]; imgVersion != "" && imgVersion != a.version {
				needsBuild = true
			}
		}
	}
	built := false
	if needsBuild {
		if err := container.NewBaseImage(client, a.sys, a.imageVerifier(containerDir), containerDir, cfg.ContainerBaseImage, a.version, slog.Default()).Ensure(ctx); err != nil {
			return err
		}
		if err := client.ImageBuild(ctx, containerDir, cfg.ContainerImage); err != nil {
			return err
		}
		built = true
	}

	// Build the chrome sidecar image if it is missing, unlabelled (every
	// install from before the image was stamped), or built by a different
	// loop version. Without this the image is built once and frozen, so
	// Chromium never picks up an upstream security fix.
	chromeIDs, err := client.ImageList(ctx, cfg.Browser.ChromeImage)
	if err != nil {
		return fmt.Errorf("listing chrome images: %w", err)
	}
	needsChromeBuild := len(chromeIDs) == 0
	if !needsChromeBuild && container.IsReleaseVersion(a.version) {
		if labels, err := client.ImageInspectLabels(ctx, cfg.Browser.ChromeImage); err == nil {
			if labels["loop.version"] != a.version {
				needsChromeBuild = true
			}
		}
	}
	if needsChromeBuild {
		if setPhase != nil {
			setPhase("browser")
		}
		if err := a.buildChromeImage(ctx, client, containerDir, cfg.ChromeBaseImage, cfg.Browser.ChromeImage); err != nil {
			return err
		}
		built = true
	}

	// Drop BuildKit cache entries not used in the last 30 days. Loop's
	// images get rebuilt on every `make restart` and on cold daemon
	// starts; without periodic eviction the build cache grew to 100GB+
	// in real-world installs. Logged-and-ignored on failure — a stale
	// cache is preferable to a failed startup.
	if built {
		if _, err := client.PruneBuildCache(ctx, 30*24*time.Hour, false); err != nil {
			slog.Warn("build cache prune failed", "error", err)
		}
	}

	return nil
}

func (a *app) defaultNewEmbedder(cfg *config.Config) (embeddings.Embedder, error) {
	switch cfg.Memory.Embeddings.Provider {
	case "ollama":
		opts := []embeddings.OllamaOption{
			embeddings.WithOllamaURL(cfg.Memory.Embeddings.OllamaURL),
			embeddings.WithOllamaLoopDir(cfg.LoopDir),
			embeddings.WithOllamaCPUs(cfg.Memory.Embeddings.OllamaCPUs),
		}
		if cfg.Memory.Embeddings.Model != "" {
			opts = append(opts, embeddings.WithOllamaModel(cfg.Memory.Embeddings.Model))
		}
		return embeddings.NewOllamaEmbedder(opts...), nil
	default:
		return nil, fmt.Errorf("unsupported embeddings provider: %q", cfg.Memory.Embeddings.Provider)
	}
}

type memIndexer interface {
	Index(ctx context.Context, memoryPath, dirPath string, excludePaths []string) (int, error)
	Search(ctx context.Context, dirPaths []string, query string, topK int) ([]memory.SearchResult, error)
}

type memoryPathEntry struct {
	path   string
	global bool
	// scope, when set, indexes the path under that dir instead of the
	// channel's, so the channels of that dir share the rows.
	scope string
}

// scopeFor returns the dir the entry's rows are indexed under for a channel
// of dirPath: none for a global entry.
func (e memoryPathEntry) scopeFor(dirPath string) string {
	switch {
	case e.global:
		return ""
	case e.scope != "":
		return e.scope
	}
	return dirPath
}

type multiDirIndexer struct {
	indexer           memIndexer
	logger            *slog.Logger
	globalMemoryPaths []string
	app               *app
	// channels finds the root checkout of a worktree channel's dir: a
	// worktree's agents read the root's auto-memory too, so it is indexed
	// once under the root and searched alongside the worktree's own.
	channels worktreeStore
}

func (m *multiDirIndexer) Search(ctx context.Context, dirPath, query string, topK int) ([]memory.SearchResult, error) {
	entries, excludePaths := m.resolveMemoryPaths(ctx, dirPath)
	scopes := []string{dirPath}
	for _, e := range entries {
		scope := e.scopeFor(dirPath)
		if _, err := m.indexer.Index(ctx, e.path, scope, excludePaths); err != nil {
			m.logger.Warn("memory index error", "path", e.path, "error", err)
		}
		if scope != "" && !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return m.indexer.Search(ctx, scopes, query, topK)
}

func (m *multiDirIndexer) Index(ctx context.Context, dirPath string) (int, error) {
	entries, excludePaths := m.resolveMemoryPaths(ctx, dirPath)
	total := 0
	for _, e := range entries {
		n, err := m.indexer.Index(ctx, e.path, e.scopeFor(dirPath), excludePaths)
		if err != nil {
			m.logger.Warn("memory index error", "path", e.path, "error", err)
			continue
		}
		total += n
	}
	return total, nil
}

type channelLister interface {
	ListChannels(ctx context.Context) ([]*db.Channel, error)
}

const defaultReindexInterval = 5 * time.Minute

// pprofSyncInterval is how often the daemon re-reads the pprof config block,
// so turning it on or off takes effect without a restart.
const pprofSyncInterval = 5 * time.Second

// scanIntervalEnv overrides how often the daemon's background loops re-read
// config and files: the config history scan, the backup schedule check and
// the pprof sync. The component tests set it short, so a scenario waiting on
// one of them doesn't sit through the minute-long default.
const scanIntervalEnv = "LOOP_SCAN_INTERVAL"

// scanInterval is def, or the duration getenv holds under scanIntervalEnv
// when that is a positive one.
func scanInterval(getenv func(string) string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(getenv(scanIntervalEnv)); err == nil && d > 0 {
		return d
	}
	return def
}

func (m *multiDirIndexer) reindexAll(ctx context.Context, store channelLister) {
	channels, err := store.ListChannels(ctx)
	if err != nil {
		m.logger.Warn("re-index: listing channels", "error", err)
		return
	}
	for _, ch := range channels {
		if ch.DirPath == "" {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		n, _ := m.Index(ctx, ch.DirPath)
		if n > 0 {
			m.logger.Info("re-index", "channel", ch.ChannelID, "dir", ch.DirPath, "chunks", n)
		}
	}
}

func (m *multiDirIndexer) reindexLoop(ctx context.Context, store channelLister, intervalSec int) {
	m.reindexAll(ctx, store)
	m.logger.Info("startup re-index complete")

	interval := defaultReindexInterval
	if intervalSec > 0 {
		interval = time.Duration(intervalSec) * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reindexAll(ctx, store)
		}
	}
}

func (m *multiDirIndexer) resolveMemoryPaths(ctx context.Context, dirPath string) ([]memoryPathEntry, []string) {
	var entries []memoryPathEntry
	var excludePaths []string

	addPath := func(p string, global bool) {
		if strings.HasPrefix(p, "!") {
			resolved := resolveRelativePath(dirPath, p[1:])
			excludePaths = append(excludePaths, resolved)
			return
		}
		entries = append(entries, memoryPathEntry{
			path:   resolveRelativePath(dirPath, p),
			global: global,
		})
	}

	// A worktree's root auto-memory is indexed once, under the root. The
	// worktree's own is skipped when it links to the root's, so its notes
	// aren't listed twice.
	memoryDirs := []memoryPathEntry{{path: dirPath}}
	if m.channels != nil {
		if root := worktreeRootDir(ctx, m.channels, dirPath); root != "" {
			if m.sameMemoryDir(dirPath, root) {
				memoryDirs = nil
			}
			memoryDirs = append(memoryDirs, memoryPathEntry{path: root, scope: root})
		}
	}
	for _, d := range memoryDirs {
		if memDir, err := m.app.memoryDir(d.path); err == nil {
			d.path = memDir
			entries = append(entries, d)
		}
	}

	// Index Claude Code CLAUDE.md files so agents can search project context.
	if home, err := m.app.sys.UserHomeDir(); err == nil {
		// Global user instructions.
		entries = append(entries, memoryPathEntry{
			path:   filepath.Join(home, ".claude", "CLAUDE.md"),
			global: true,
		})
	}
	// Project-level CLAUDE.md (root and .claude/).
	entries = append(entries,
		memoryPathEntry{path: filepath.Join(dirPath, "CLAUDE.md"), global: false},
		memoryPathEntry{path: filepath.Join(dirPath, ".claude", "CLAUDE.md"), global: false},
	)

	for _, p := range m.globalMemoryPaths {
		addPath(p, filepath.IsAbs(strings.TrimPrefix(p, "!")))
	}
	for _, p := range m.app.loadProjectMemoryPaths(dirPath) {
		addPath(p, filepath.IsAbs(strings.TrimPrefix(p, "!")))
	}

	seen := make(map[string]struct{}, len(entries))
	deduped := entries[:0]
	for _, e := range entries {
		if _, ok := seen[e.path]; !ok {
			seen[e.path] = struct{}{}
			deduped = append(deduped, e)
		}
	}
	return deduped, excludePaths
}

func resolveRelativePath(dirPath, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dirPath, p)
}

// defaultLoadProjectMemoryPaths returns the project's memory paths, once
// the owner trusts them: the daemon indexes them, and agents can search
// what it indexed.
func (a *app) defaultLoadProjectMemoryPaths(dirPath string) []string {
	return a.memoryTrust.MemoryPaths(dirPath)
}

// worktreeStore is what worktreeRootDir reads channels through.
type worktreeStore interface {
	GetWorktreeChannelsByDirPath(ctx context.Context, dirPath string) ([]*db.Channel, error)
	db.ChannelGetter
}

// worktreeRootDir returns the root checkout of the worktree channel working
// in dirPath, or "" when no worktree channel does. The root comes from the
// channels' parent chain, not from the worktree's .git file, which the
// agent can rewrite.
func worktreeRootDir(ctx context.Context, store worktreeStore, dirPath string) string {
	channels, err := store.GetWorktreeChannelsByDirPath(ctx, dirPath)
	if err != nil {
		return ""
	}
	for _, ch := range channels {
		if root := db.WorktreeRootDirPath(ctx, store, ch); root != "" {
			return root
		}
	}
	return ""
}

// sameMemoryDir reports whether the auto-memory dirs of dir and root
// resolve to the same dir: a worktree's linked to its root's (see
// osutil.LinkClaudeMemoryDir).
func (m *multiDirIndexer) sameMemoryDir(dir, root string) bool {
	a, errA := m.app.memoryDir(dir)
	b, errB := m.app.memoryDir(root)
	if errA != nil || errB != nil {
		return false
	}
	ra, errA := m.app.sys.EvalSymlinks(a)
	rb, errB := m.app.sys.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func (a *app) memoryDir(dirPath string) (string, error) {
	home, err := a.sys.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("getting home directory: %w", err)
	}
	encoded := osutil.EncodeClaudeProjectPath(dirPath)
	return filepath.Join(home, ".claude", "projects", encoded, "memory"), nil
}

// logContainerProxy records the proxy containers created by this daemon will
// run with. A daemon launched before the proxy was exported resolves none, and
// every container it creates inherits that for its whole life — so the empty
// case is logged as a warning with the way out, not passed over in silence.
// projectDirs returns the distinct checkouts Loop has channels for, so a
// filesystem migration can reach the .loop/config.json inside them as well as
// the global one. Listing failures are not fatal: migrations then run against
// ~/.loop alone rather than the daemon refusing to start.
func projectDirs(ctx context.Context, store db.Store, logger *slog.Logger) []string {
	channels, err := store.ListChannels(ctx)
	if err != nil {
		logger.Warn("listing channels for fs migrations", "error", err)
		return nil
	}
	seen := make(map[string]bool, len(channels))
	dirs := make([]string, 0, len(channels))
	for _, ch := range channels {
		if ch.DirPath == "" || seen[ch.DirPath] {
			continue
		}
		seen[ch.DirPath] = true
		dirs = append(dirs, ch.DirPath)
	}
	return dirs
}

func logContainerProxy(logger *slog.Logger, cfg *config.Config, getenv func(string) string) {
	value, source := container.ProxySummary(container.ProxySettingsFromConfig(cfg), getenv)
	if value == "" {
		logger.Warn("no proxy for containers: neither config nor this daemon's environment names one",
			"hint", "set proxies.http_proxy/https_proxy in ~/.loop/config.json")
		return
	}
	logger.Info("container proxy", "url", value, "source", source)
}

func (a *app) serve() error {
	cfg, err := a.configLoad()
	if err != nil {
		return err
	}

	logger := logging.NewLogger(cfg.LogLevel, cfg.LogFormat)
	logger.Info("starting loop", "db_path", cfg.DBPath)
	logContainerProxy(logger, cfg, os.Getenv)

	// One shared mtime-cached reloader backs every hot-reload consumer, so a
	// config edit is still picked up immediately but unchanged files are
	// parsed once instead of on every message/run/request.
	reloadConfig := config.NewCachedReloader().Reload
	// The daemon's own connections follow the configured proxy per request,
	// like containers do, rather than whatever environment it was started in.
	hostProxy := container.HostProxyFunc(reloadConfig, os.Getenv)
	a.httpTransport.Proxy = hostProxy
	a.wsDialer.Proxy = hostProxy
	a.slackDialer.Proxy = hostProxy
	// gh and git read their proxy only from the environment, which no
	// longer carries one, so the daemon's subprocesses get it per call too.
	hostProxyEnv := container.HostProxyEnv(reloadConfig, os.Getenv)

	store, err := a.newSQLiteStore(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer store.Close()

	// Run filesystem migrations once the DB writer is available. State is
	// tracked in the fs_migrations table alongside schema_migrations.
	if w, ok := store.(interface{ WriterDB() *sql.DB }); ok {
		if writer := w.WriterDB(); writer != nil {
			trust := config.NewTrustStoreIn(a.userConfigDir)
			if err := a.fsMigrateRun(context.Background(), writer, &fsmigrate.Ctx{
				Sys:                        a.sys,
				LoopDir:                    cfg.LoopDir,
				Version:                    a.version,
				ProjectDirs:                projectDirs(context.Background(), store, logger),
				ProjectSys:                 func(dir string) fsmigrate.System { return osutil.RootFS{Root: dir} },
				AdoptProjectConfig:         trust.Adopt,
				AdoptProjectWorkflows:      trust.AdoptWorkflows,
				AdoptProjectContainerImage: trust.AdoptContainerImage,
				RenameTrustedField:         trust.RenameField,
			}); err != nil {
				return fmt.Errorf("running fs migrations: %w", err)
			}
		}
	}

	localBot := a.newLocalBot(store, logger)

	// Agentgate stage-2 resolver: a single multiplexer that routes approval
	// clicks from any platform (Discord / Slack / Local) to the per-container
	// Manager that created the request. Constructed once, shared by every
	// bot's SetApprovalResolver call below and by the HTTP /api/gate handler.
	var gateResolver *agentgate.MultiManagerResolver
	if cfg.Gates.Agentgate.Enabled || cfg.Gates.DockerProxy.Enabled {
		gateResolver = agentgate.NewMultiManagerResolver()
	}

	bots := make(map[types.Platform]orchestrator.Bot)
	for _, p := range cfg.Platforms {
		switch p {
		case types.PlatformLocal:
			bots[p] = localBot
		case types.PlatformSlack:
			slackBot, slackErr := a.newSlackBot(cfg.SlackBotToken, cfg.SlackAppToken, logger)
			if slackErr != nil {
				return fmt.Errorf("creating slack bot: %w", slackErr)
			}
			bots[p] = slackBot
		case types.PlatformDiscord:
			discordBot, discordErr := a.newDiscordBot(cfg.DiscordToken, cfg.DiscordAppID, cfg.DiscordGuildID, logger)
			if discordErr != nil {
				return fmt.Errorf("creating discord bot: %w", discordErr)
			}
			bots[p] = discordBot
		}
		if gateResolver != nil {
			if r, ok := bots[p].(interface{ SetApprovalResolver(bot.ApprovalResolver) }); ok {
				r.SetApprovalResolver(gateResolver)
			}
		}
	}

	chatBot := orchestrator.NewBotRouter(bots, store, logger)

	dockerClient, err := a.newDockerClient()
	if err != nil {
		return fmt.Errorf("creating docker client: %w", err)
	}
	dockerClient.SetLoopVersion(a.version)
	if closer, ok := dockerClient.(io.Closer); ok {
		defer closer.Close()
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	dockerClient.SetConfigReloader(reloadConfig)
	runner := container.NewDockerRunner(dockerClient, cfg, reloadConfig)
	runner.SetLogger(logger)
	// Per-container policy files live under ~/.loop/run/<cid>/ (not
	// /run/loop/<cid>/) because macOS /run is on the read-only system
	// volume. Linux hosts could use /run/loop but we keep one path for both
	// OSes so the bind-mount code paths stay identical.
	policyDir := filepath.Join(cfg.LoopDir, "run")
	if cfg.Gates.Agentgate.Enabled || cfg.Gates.DockerProxy.Enabled {
		if err := os.MkdirAll(policyDir, 0o750); err != nil {
			return fmt.Errorf("creating policy dir: %w", err)
		}
	}
	if gateResolver != nil {
		runner.SetGateDeps(gateResolver, &orchestrator.GateBotRouter{Bot: chatBot}, cfg.Gates.RateLimits)
	}
	runner.SetDockerProxyDeps(policyDir, "")
	runner.SetProtectedDirs(container.DefaultProtectedDirs(policyDir, a.userConfigDir))

	// Compile the shared seccomp policy once per daemon. The compiled form
	// stays on the host for sanity checking at startup; the runner writes
	// the JSON form into each container's policyDir and loop-syscallwrap
	// recompiles it inside the container. Compile here primarily to fail
	// fast on a broken user config before any container spawn.
	a.wireGatePolicy(cfg, runner, policyDir, logger)

	agentReg := agentregistry.New()

	executor := orchestrator.NewTaskExecutor(runner, chatBot, store, logger, cfg.ContainerTimeout, reloadConfig)
	executor.SetWorktreeCreator(&worktree.Creator{
		Sys: osutil.RealSystem{},
		Run: worktree.ExecCommandRunner,
	})
	sched := scheduler.NewTaskScheduler(store, executor, cfg.PollInterval, logger)

	channelCreators := make(map[types.Platform]api.ChannelCreator, len(bots))
	for p, b := range bots {
		if cc, ok := b.(api.ChannelCreator); ok {
			channelCreators[p] = cc
		}
	}
	channelSvc := api.NewChannelService(store, channelCreators, cfg.LoopDir)
	threadSvc := api.NewThreadService(store, chatBot, logger)

	containerReg := container.NewRegistry(nil)
	containerReg.SetLogger(logger)
	// Remove via runner so the per-container docker proxy (stage 2 of
	// agentgate) is torn down on the same code path as docker removal.
	// Runner delegates to dockerClient for the actual container remove.
	containerReg.SetContainerRemover(runner)
	containerReg.SetShellCreator(runner)
	runner.SetContainerRegistry(containerReg)

	// Agent API tokens are kept for every container still around; when
	// docker can't be listed, none are dropped.
	infos, listErr := dockerClient.ListContainerInfos(ctx)
	alive := func(string) bool { return true }
	if listErr == nil {
		known := make(map[string]bool, len(infos))
		for _, info := range infos {
			known[info.ContainerID] = true
		}
		alive = func(id string) bool { return known[id] }
	}
	auth, err := a.newAPIAuth(ctx, store, alive, logger)
	if err != nil {
		return err
	}
	// Before the restore below: removing a restored container revokes its
	// token through the issuer.
	runner.SetTokenIssuer(agentTokens{agents: auth.agents, logger: logger})

	// Restore registry from running Docker containers (survives daemon restarts).
	// Skip running containers owned by a different daemon instance — they are
	// actively managed by another daemon sharing the same Docker socket.
	// Stopped containers from any instance are restored (orphaned after crash/restart).
	if listErr != nil {
		logger.Warn("failed to restore container registry", "error", listErr)
	} else if len(infos) > 0 {
		instanceID := runner.InstanceID()
		var ownInfos []*container.ContainerInfo
		for _, info := range infos {
			foreignRunning := info.InstanceID != "" && info.InstanceID != instanceID && info.Status == container.ContainerStatusRunning
			if !foreignRunning {
				ownInfos = append(ownInfos, info)
			}
		}
		containerReg.Restore(ownInfos)
		logger.Info("restored container registry", "count", len(ownInfos))
		// Schedule removal for containers that are already stopped.
		for _, info := range ownInfos {
			if info.Status == container.ContainerStatusStopped {
				containerReg.ScheduleRemove(info.ContainerID, cfg.ContainerKeepAlive)
			}
		}
	}

	// Stage-2 domain dependencies are constructed up front and injected at
	// server construction via options — none of them need the server; only
	// the engine's progress hook flows the other way and is wired after.
	ghClient := githubapi.NewClient(hostProxyEnv)
	glClient := gitlabapi.NewClient(hostProxyEnv)
	reviewPrompt, reviewErr := cfg.Review.ResolvePrompt(cfg.LoopDir, os.ReadFile)
	if reviewErr != nil {
		logger.Warn("review prompt resolve failed, using built-in default", "error", reviewErr)
		reviewPrompt = ""
	}
	// One trust store and project loader for the API and workflows, so the
	// files they parse are parsed again only when they change.
	trust := config.NewTrustStoreIn(a.userConfigDir)
	projects := config.NewProjectLoader(trust)
	serverOpts := []api.Option{
		api.WithGitHubLookup(ghClient),
		api.WithGitLabLookup(glClient),
		api.WithTunnel(tunnel.NewManager(filepath.Join(cfg.LoopDir, "bin"), logger)),
		api.WithReview(ghClient, review.NewStore(), &review.GitPR{Run: worktree.ExecCommandRunnerWithEnv(hostProxyEnv), Token: ghClient.TokenEnv}),
		api.WithReviewAgent(&review.Runner{Agent: runner}, "", reviewPrompt),
		// Ceilings for the daemon-side review run, the dedup pass and the
		// verification after it. Together they stay below the CLI's `loop
		// review:run --timeout` default (90m) so the daemon flips the
		// session to status=error first and the CLI surfaces the daemon's
		// "timed out" message instead of its own generic wrapper.
		api.WithReviewRunTimeout(50 * time.Minute),
		api.WithReviewDedupTimeout(15 * time.Minute),
		api.WithReviewVerifyTimeout(15 * time.Minute),
		api.WithAuth(auth.deps),
		api.WithWorkflowBashLocal(cfg.WorkflowBashLocal),
		api.WithProjectTrust(trust),
		api.WithConfigLoaders(reloadConfig, projects.LoadProject, projects.LoadWorktreeProject),
		api.WithConfigHistory(store),
		api.WithReviewHistory(store),
		api.WithContainerKeepAlive(cfg.ContainerKeepAlive),
	}

	// Quality engine: parser + graph cache + SQL-backed snapshot store. The
	// HTTP handlers stay 501 unless all deps are wired; CLI (`loop quality
	// scan`) uses its own ephemeral instances. Scans are manual or
	// agent-triggered (via the MCP `scan` tool); there is no live-rescan loop.
	var qEngine *engine.Engine
	if w, ok := store.(interface{ WriterDB() *sql.DB }); ok && w.WriterDB() != nil {
		qParser, qErr := a.newQualityParser()
		if qErr != nil {
			logger.Warn("quality engine disabled: parser init failed", "error", qErr)
		} else {
			qCache := graph.NewCache()
			qStore := snapshot.NewSQLStore(w.WriterDB())
			qEngine = engine.New(qParser, qStore, qCache, engine.OSFileSystem{}, engine.Config{
				MaxFiles:     cfg.Quality.MaxFiles,
				ExcludePaths: cfg.Quality.ExcludePaths,
				Metrics:      buildMetricsConfig(cfg.Quality),
			}, qualityConfigLoader(cfg, reloadConfig), nil)
			serverOpts = append(serverOpts, api.WithQuality(api.QualityDeps{
				Scanner:       qEngine,
				Graph:         qCache,
				Snapshots:     qStore,
				RulesLoader:   qualityRulesLoader(cfg, reloadConfig),
				MetricsLoader: qualityMetricsLoader(cfg, reloadConfig),
				History:       evolution.NewExecReader(),
			}))
		}
	} else {
		logger.Warn("quality engine disabled: store does not expose WriterDB")
	}

	var chromeProvider *browser.DockerProvider // gated on image builds below
	if cfg.Browser.Enabled {
		dockerProvider, browserErr := a.newBrowserProvider(cfg.Browser, logger)
		if browserErr != nil {
			logger.Warn("browser docker provider unavailable", "error", browserErr)
		} else if dp, ok := dockerProvider.(*browser.DockerProvider); ok {
			dp.SetContainerRegistry(containerReg)
			dp.EnableDownloads(cfg.LoopDir)
			serverOpts = append(serverOpts, api.WithBrowserDownloads(cfg.LoopDir))
			chromeProvider = dp
		}

		// Always initialize host browser provider so the UI pill can switch to it.
		hostProvider := browser.NewHostProvider(cfg.Browser.HostCDPPort, logger)

		serverOpts = append(serverOpts,
			api.WithBrowserProviders(dockerProvider, hostProvider),
			api.WithBrowserKeepAlive(cfg.ContainerKeepAlive),
		)
	}

	screenshotDir := filepath.Join(cfg.LoopDir, "screenshots")
	_ = os.MkdirAll(screenshotDir, 0o755)
	serverOpts = append(serverOpts, api.WithScreenshotDir(screenshotDir))

	apiSrv := a.newAPIServer(sched, channelSvc, threadSvc, store, chatBot, logger, serverOpts...)
	apiSrv.SetLoopDir(cfg.LoopDir)
	apiSrv.SetProtectedDirs([]string{auth.tokenDir, policyDir})
	if qEngine != nil {
		qEngine.SetProgress(apiSrv.EmitQualityProgress)
	}
	apiSrv.SetContainerRegistry(containerReg)
	if files, ok := dockerClient.(api.ContainerFiles); ok {
		apiSrv.SetContainerFiles(files)
	}
	apiSrv.SetAgentRegistry(agentReg)
	apiSrv.SetAuditDirResolver(runner)
	if gateResolver != nil {
		apiSrv.SetApprovalResolver(gateResolver)
		apiSrv.SetContainerApprovalRouter(containerApprovalAdapter{gateResolver})
		apiSrv.SetPendingApprovalLister(gateResolver)
	}

	execClient, err := a.newDockerExecClient()
	if err != nil {
		logger.Warn("terminal manager unavailable", "error", err)
	} else {
		termMgr := terminal.NewManager(execClient, logger)
		apiSrv.SetTerminalManager(terminal.NewManagerAdapter(termMgr))
		apiSrv.SetInteractiveCmdBuilder(container.NewClaudeCmdBuilder(cfg, reloadConfig))
		if stdio, ok := execClient.(stdioExecer); ok {
			apiSrv.SetLanguageServers(lsp.NewManager(lspStart(stdio), os.DirFS, logger))
		}
	}

	hostExecClient := a.newHostExecClient()
	hostTermMgr := terminal.NewManager(hostExecClient, logger)
	apiSrv.SetHostTerminalManager(terminal.NewManagerAdapter(hostTermMgr))
	go apiSrv.RunTerminalReaper(ctx)

	if cfg.Browser.Enabled {
		// Idle monitoring for browser sessions (CDPManagers + containers).
		go apiSrv.RunBrowserIdleMonitor(ctx, 5*time.Minute)
	}

	if cfg.Memory.Enabled {
		emb, embErr := a.newEmbedder(cfg)
		if embErr != nil {
			logger.Warn("skipping embeddings", "error", embErr)
		} else {
			indexer := memory.NewIndexer(emb, store, logger, cfg.Memory.MaxChunkChars)
			mdi := &multiDirIndexer{indexer: indexer, logger: logger, globalMemoryPaths: cfg.Memory.Paths, app: a, channels: store}
			apiSrv.SetMemoryIndexer(mdi)
			if ollamaEmb, ok := emb.(*embeddings.OllamaEmbedder); ok {
				go ollamaEmb.RunIdleMonitor(ctx)
			}
			go mdi.reindexLoop(ctx, store, cfg.Memory.ReindexIntervalSec)
		}
	}

	dictationSvc, whisperServer := newDictation(ctx, cfg, reloadConfig, a.httpTransport, logger)
	apiSrv.SetDictation(dictationSvc)
	go whisperServer.RunIdleMonitor(ctx, 30*time.Second)
	go dictationSvc.RunAutoDownload(ctx, dictationAutoDownloadInterval)

	eventsHub := api.NewEventsHub(logger)
	apiSrv.SetEventsHub(eventsHub)
	if ns, ok := store.(api.NotificationStore); ok {
		apiSrv.SetNotifications(ns)
		eventsHub.Observe(apiSrv.RecordNotifications)
	}
	branchPoller := api.NewBranchPoller(store, eventsHub, cfg.LoopDir, 0, logger)
	apiSrv.SetBranchPoller(branchPoller)
	branchPoller.SetOnDirChange(apiSrv.InvalidatePRCacheForDir)
	go branchPoller.Run(ctx)
	go apiSrv.RunConfigHistory(ctx, scanInterval(os.Getenv, time.Minute))
	go apiSrv.RunReviewHistoryPrune(ctx, 24*time.Hour)
	go apiSrv.RestoreReviewSessions(ctx)
	home, _ := a.sys.UserHomeDir()
	backups := backup.NewRunner(backup.Deps{
		Store:    store,
		Config:   reloadConfig,
		LoopDir:  cfg.LoopDir,
		WorkDir:  filepath.Dir(cfg.DBPath),
		Home:     home,
		Version:  a.version,
		Projects: apiSrv.ProjectDirs,
		Logger:   logger,
	})
	apiSrv.SetBackup(backups)
	go backups.Run(ctx, scanInterval(os.Getenv, time.Minute))
	go pprofserver.New(reloadConfig, logger).Run(ctx, scanInterval(os.Getenv, pprofSyncInterval))
	containerReg.SetBroadcaster(eventsHub)
	// Unconditional: the local bot renders ask/plan cards through the hub
	// even when no gate is enabled.
	if lb, ok := localBot.(interface{ SetBroadcaster(local.Broadcaster) }); ok {
		lb.SetBroadcaster(eventsHub)
	}

	if streamer, ok := dockerClient.(container.OOMEventStreamer); ok {
		watcher := container.NewOOMWatcher(streamer.OOMEvents, func(noticeCtx context.Context, channelID, content string) {
			orchestrator.StoreSystemNotice(noticeCtx, store, eventsHub, channelID, content)
		}, logger)
		go watcher.Run(ctx)
	}

	containerDir := filepath.Join(cfg.LoopDir, "container")
	lifecycleMgr := container.NewImageLifecycleManager(
		dockerClient, eventsHub, a.sys, logger,
		containerDir, cfg.ContainerImage, a.version,
		dockerClient.LatestClaudeVersion,
	)
	lifecycleMgr.SetContainerRegistry(containerReg)
	lifecycleMgr.SetSidecarRebuilder(cfg.Browser.ChromeImage, chromeRebuilder{
		app: a, client: dockerClient, containerDir: containerDir, baseSource: cfg.ChromeBaseImage, image: cfg.Browser.ChromeImage,
	}.rebuild)
	lifecycleMgr.SetBaseEnsurer(container.NewBaseImage(dockerClient, a.sys, a.imageVerifier(containerDir), containerDir, cfg.ContainerBaseImage, a.version, logger).Ensure)
	apiSrv.SetImageManager(lifecycleMgr)

	// Child-image cascade: projects overriding container_image with a
	// .loop/container/Dockerfile FROM the agent image get rebuilt whenever
	// the base image is (re)built, so they never linger on an old base.
	listChildProjects := childProjectsLister(store, cfg, config.LoadProjectConfig)
	childImages := container.NewChildImageManager(dockerClient, cfg.ContainerImage,
		listChildProjects, lifecycleMgr.BeginBuild, logger)
	childImages.SetBuildTrust(config.NewTrustStoreIn(a.userConfigDir))
	lifecycleMgr.SetReclaimScope(reclaimScope(store, cfg, listChildProjects, pluginImagesLister(store)))
	lifecycleMgr.SetChildRebuilder(childImages.RebuildStale)
	runner.SetImageGate(lifecycleMgr, a.version, cfg.ContainerImage)
	runner.SetMissingImageBuilder(childImages)
	if chromeProvider != nil {
		chromeProvider.SetImageGate(lifecycleMgr)
	}
	pdf := a.startPDFRenderer(ctx, apiSrv, cfg.Browser.ChromeImage, lifecycleMgr, logger)

	plug, err := a.newPlugins(ctx, cfg, reloadConfig, store, auth.agents, lifecycleMgr, containerReg, logger)
	if err != nil {
		return err
	}
	if plug != nil {
		apiSrv.SetPluginManager(plug.service)
		apiSrv.SetPluginBadges(plug.store)
		apiSrv.SetPluginSwitches(plug.store)
		eventsHub.Observe(apiSrv.ForwardToPlugins)
		go plug.service.Run(ctx, pluginIdleInterval, apiSrv.PluginsStopped, logger)
		executor.SetPluginActions(pluginActionRunner(plug.service))
	}

	// Ensure agent image asynchronously so the API is available during builds.
	a.ensureImageAsync(ctx, dockerClient, cfg, lifecycleMgr, logger)

	executor.SetEventBroadcaster(eventsHub)
	sched.SetEventBroadcaster(eventsHub)

	// Workflow engine: uses the same runner for prompt nodes; for bash nodes,
	// optionally fall back to local shell execution when Docker is unavailable.
	var bashRunner workflow.BashRunner = runner
	if cfg.WorkflowBashLocal {
		bashRunner = &workflow.LocalBashRunner{SafeDir: cfg.LoopDir, APIURL: localAPIURL(cfg.APIAddr)}
		logger.Info("workflow bash nodes will execute locally (workflow_bash_local=true)")
	}
	var wfOpts []workflow.Option
	if plug != nil {
		wfOpts = append(wfOpts, workflow.WithPlugins(workflowPlugins{svc: plug.service}))
	}
	wfEngine := workflow.NewEngine(store, runner, bashRunner, eventsHub, workflowsFromConfig(cfg, reloadConfig, projects), cfg.LoopDir, cfg.WorkflowConcurrency, logger, wfOpts...)
	if err := wfEngine.RecoverRuns(ctx); err != nil {
		logger.Error("failed to recover workflow runs", "error", err)
	}
	apiSrv.SetWorkflowEngine(wfEngine)
	executor.SetWorkflowEngine(wfEngine)

	orch := orchestrator.New(store, chatBot, runner, sched, logger, *cfg, reloadConfig)
	orch.SetEventBroadcaster(eventsHub)
	orch.SetWorkflowEngine(wfEngine)
	executor.SetActiveRuns(orch.ActiveRunsMap())
	executor.SetActiveTaskRuns(orch.ActiveTaskRunsMap())
	executor.SetChannelLocks(orch.ChannelLocksMap())
	executor.SetCardParker(orch)
	apiSrv.SetIncomingMessageHandler(chatBot)
	startPRWatcher(ctx, apiSrv, store, eventsHub, chatBot, map[string]forge.Forge{forge.KindPR: ghClient, forge.KindMR: glClient}, logger)
	monitors := monitor.NewManager(runner, apiSrv.WakeChannel, apiSrv.PublishChannelEvent, logger)
	apiSrv.SetMonitors(monitors)
	orch.SetLiveRunner(runner, apiSrv.PublishChannelEvent)
	executor.SetLiveSessions(orch)
	apiSrv.SetLiveSessions(orch)
	orch.SetLiveSystem(apiSrv.ForwardLiveSystem)
	apiSrv.SetRunCanceller(orch)
	apiSrv.SetExplainer(orch)
	apiSrv.SetPromptEditor(orch)
	apiSrv.SetLearnTurner(orch)
	apiSrv.SetPlanResolver(orch)
	apiSrv.SetSessionSwitcher(orch)
	apiSrv.SetAskResolver(orch)
	apiSrv.SetQueuedEditor(orch)
	apiSrv.SetPluginRunner(orch)
	if plug != nil {
		orch.SetPluginRunNotifier(plug.service)
		orch.SetPluginRunStore(plug.store)
	}
	if statsClient, ok := dockerClient.(api.ContainerStatsFetcher); ok {
		apiSrv.SetContainerStatsFetcher(statsClient)
	}
	apiSrv.SetPendingAsksLister(orch)
	apiSrv.SetPendingPlansLister(orch)
	apiSrv.SetInteractionHandler(orch)
	apiSrv.SetActiveChatLister(orch)

	// Restore persisted ask/plan card parks BEFORE the API server begins
	// serving, so GET /api/plans/pending and /api/asks/pending never hand a
	// freshly-(re)connected renderer an empty snapshot. Restarting the desktop
	// app also restarts the daemon, so the renderer's card rehydrate races
	// daemon startup: if the API answered before RestoreParkedChannels populated
	// the in-memory park maps, the parked channel showed no card (leaving it
	// unapprovable) until the next reconnect. Wiring every apiSrv handler above
	// before Start closes the same startup window for the other endpoints too.
	orch.RestoreParkedChannels(ctx)

	if err := apiSrv.Start(cfg.APIAddr); err != nil {
		return fmt.Errorf("starting api server: %w", err)
	}
	go apiSrv.WakePluginSwitches(ctx)

	// Start the bot + scheduler only after the API is listening so any run they
	// trigger (a due scheduled task, an inbound message) can call back into the
	// loop API.
	if err := a.startOrchestrator(orch, ctx); err != nil {
		_ = apiSrv.Stop(context.Background())
		return fmt.Errorf("starting orchestrator: %w", err)
	}

	// Resume DB-queued messages from the prior daemon run: clear stale
	// is_running rows (their agent runs cannot survive a restart), then
	// kick off a drain per channel that still has unprocessed triggered rows.
	if stale, err := store.ResetStaleRunningMessages(ctx); err != nil {
		logger.Error("resetting stale running messages", "error", err)
	} else if len(stale) > 0 {
		logger.Warn("reset stale running messages from prior daemon run", "count", len(stale))
		if eventsHub != nil {
			byChan := make(map[string][]string, len(stale))
			for _, rec := range stale {
				if rec.MsgID == "" {
					continue
				}
				byChan[rec.ChannelID] = append(byChan[rec.ChannelID], rec.MsgID)
			}
			for ch, ids := range byChan {
				eventsHub.BroadcastMessagesProcessed(ch, events.MessagesProcessedData{MsgIDs: ids})
			}
		}
	}
	// Explanations whose run the reset just dropped (or that were never
	// queued) fail; those still queued resume with their explain thread.
	if n, err := store.FailInterruptedExplanations(ctx); err != nil {
		logger.Error("failing interrupted explanations", "error", err)
	} else if n > 0 {
		logger.Warn("failed explanations interrupted by the prior daemon run", "count", n)
	}
	// Learn passes likewise.
	if n, err := store.FailInterruptedLearnPasses(ctx); err != nil {
		logger.Error("failing interrupted learn passes", "error", err)
	} else if n > 0 {
		logger.Warn("failed learn passes interrupted by the prior daemon run", "count", n)
	}
	// Plugin runs likewise; their plugins are told of those that fail.
	orch.RecoverPluginRuns(ctx)
	// Messages added to a turn the prior daemon run was running were never
	// taken in; requeue them so the wake below runs them as ordinary turns.
	if n, err := store.RequeueAddedMessages(ctx, "", ""); err != nil {
		logger.Error("requeueing added messages", "error", err)
	} else if n > 0 {
		logger.Warn("requeued messages added to a turn the prior daemon run left", "count", n)
	}
	if pending, err := store.ListPendingChannels(ctx); err != nil {
		logger.Error("listing pending channels", "error", err)
	} else {
		for _, ch := range pending {
			go orch.ResumeChannel(ctx, ch)
		}
	}

	// Periodic registry reconciliation: detect containers that disappeared
	// externally (OOM kill, docker rm, daemon restart) and remove stale entries.
	go containerReg.RunReconcileLoop(ctx, dockerClient, 30*time.Second, cfg.ContainerKeepAlive, logger)

	// Signal readiness: API server, orchestrator, and signal handler are wired.
	// Tests block on this channel before sending SIGINT to avoid timing flakes.
	close(a.serveReady)

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := apiSrv.Stop(shutdownCtx); err != nil {
		slog.Error("api server stop error", "error", err)
	}

	// Clean up Chrome sidecar containers.
	apiSrv.CleanupBrowsers(shutdownCtx)
	if pdf != nil {
		pdf.Stop(shutdownCtx)
	}

	if plug != nil {
		plug.stop(shutdownCtx)
	}

	// Stops the monitors' containers; a monitor stopped this way wakes nobody.
	monitors.Stop()
	// Stops the live sessions' containers, which would otherwise run on.
	runner.CloseLiveSessions()

	if err := orch.Stop(); err != nil {
		slog.Error("shutdown error", "error", err)
	}

	return nil
}

// pdfService prints the editor's Markdown previews to PDF in a Chrome
// sidecar of its own.
type pdfService interface {
	api.PDFRenderer
	RunIdleMonitor(ctx context.Context, interval, idle time.Duration)
	Stop(ctx context.Context)
}

// startPDFRenderer serves POST /api/pdf from a renderer on the Chrome image,
// started on the first export and removed once idle. It returns nil, and
// the route answers 501, when Docker can't be reached.
func (a *app) startPDFRenderer(ctx context.Context, apiSrv *api.Server, image string, gate pdfrender.ImageGate, logger *slog.Logger) pdfService {
	pdf, err := a.newPDFRenderer(image, gate, logger)
	if err != nil {
		logger.Warn("PDF export unavailable", "error", err)
		return nil
	}
	apiSrv.SetPDFRenderer(pdf)
	go pdf.RunIdleMonitor(ctx, time.Minute, pdfrender.IdleTimeout)
	return pdf
}

// buildRulesConfig overlays project-config rule overrides on top of the
// rules-engine defaults. Returns nil when the user hasn't configured any
// rule overrides — the api server then falls through to rules.DefaultConfig
// at evaluation time, keeping behaviour identical to the unconfigured case.
func buildRulesConfig(overrides map[string]config.QualityRuleConfig) *rules.Config {
	if len(overrides) == 0 {
		return nil
	}
	cfg := rules.DefaultConfig()
	for name, override := range overrides {
		rc, ok := cfg.Rules[name]
		if !ok {
			continue
		}
		rc.Enabled = override.Enabled
		if override.Threshold > 0 {
			rc.Threshold = override.Threshold
		}
		cfg.Rules[name] = rc
	}
	return &cfg
}

// wireGatePolicy compiles the shared seccomp policy and hands it to the
// runner. Compilation happens once at startup so a broken user config fails
// fast; the runner serialises the policy to JSON per-container and
// loop-syscallwrap recompiles it inside the container before installing the
// filter. Compile failure logs a warning and disables the gate (runner leaves
// LOOP_GATE_ENABLED unset, entrypoint.sh skips loop-syscallwrap).
func (a *app) wireGatePolicy(
	cfg *config.Config,
	runner *container.DockerRunner,
	policyDir string,
	logger *slog.Logger,
) {
	if !cfg.Gates.Agentgate.Enabled {
		return
	}
	policy, err := agentgate.CompilePolicy(
		cfg.Gates.Agentgate.DefaultDecision,
		cfg.Gates.Agentgate.PathRules,
		cfg.Gates.Agentgate.CommandRules,
		cfg.Gates.Agentgate.FileRules,
	)
	if err != nil {
		logger.Warn("gate policy compile failed; gate disabled", "error", err)
		return
	}
	runner.SetGatePolicy(policy, policyDir)
}

// mergedProjectConfig resolves the effective config for a scan, layering
// global → [parent →] project. dirPath="" falls through to global;
// parentDirPath !="" triggers the three-layer worktree merge. Reload
// errors fall back silently to the initial cfg; project-load errors
// propagate to the caller.
func mergedProjectConfig(
	cfg *config.Config,
	reload func() (*config.Config, error),
	dirPath, parentDirPath string,
) (*config.Config, error) {
	base := cfg
	if fresh, err := reload(); err == nil {
		base = fresh
	}
	switch {
	case parentDirPath != "" && dirPath != "":
		return config.LoadWorktreeProjectConfig(dirPath, parentDirPath, base)
	case dirPath != "":
		return config.LoadProjectConfig(dirPath, base)
	default:
		return base, nil
	}
}

// qualityConfigLoader returns an engine.ConfigLoader that maps the
// merged project config (global → [parent →] project) into the
// engine-only Config the scanner consumes.
//
// Loader errors propagate to the engine, which falls back to its
// last-known-good Config rather than failing the scan — see
// engine.currentConfig.
func qualityConfigLoader(cfg *config.Config, reload func() (*config.Config, error)) engine.ConfigLoader {
	return func(dirPath, parentDirPath string) (engine.Config, error) {
		merged, err := mergedProjectConfig(cfg, reload, dirPath, parentDirPath)
		if err != nil {
			return engine.Config{}, err
		}
		return engine.Config{
			MaxFiles:     merged.Quality.MaxFiles,
			ExcludePaths: merged.Quality.ExcludePaths,
			Metrics:      buildMetricsConfig(merged.Quality),
		}, nil
	}
}

// buildMetricsConfig overlays project-config complexity / clones
// thresholds on top of metrics.DefaultConfig(). A zero on any field
// means "leave the default in place" — projects can tweak just one
// dimension without restating the rest.
func buildMetricsConfig(qc config.QualityConfig) metrics.Config {
	cfg := metrics.DefaultConfig()
	if qc.Complexity.CyclomaticT > 0 {
		cfg.Complexity.CyclomaticT = qc.Complexity.CyclomaticT
	}
	if qc.Complexity.CognitiveT > 0 {
		cfg.Complexity.CognitiveT = qc.Complexity.CognitiveT
	}
	if qc.Complexity.NestingT > 0 {
		cfg.Complexity.NestingT = qc.Complexity.NestingT
	}
	if qc.Complexity.ParamsT > 0 {
		cfg.Complexity.ParamsT = qc.Complexity.ParamsT
	}
	if qc.Complexity.LOCT > 0 {
		cfg.Complexity.LOCT = qc.Complexity.LOCT
	}
	if qc.Clones.MinLOC > 0 {
		cfg.Clones.MinLOC = qc.Clones.MinLOC
	}
	if d := qc.Clones.MaxDistance; d != nil && *d >= 0 {
		cfg.Clones.MaxDistance = *d
	}
	cfg.Clones.IncludeTests = qc.Clones.IncludeTests
	return cfg
}

// qualityRulesLoader returns a function that resolves the rules.Config
// for a scan, applying project-level overrides on top of the
// rules-engine defaults. Returns nil when neither global nor project
// config sets any rule overrides — callers (collectRules,
// handleQualityRules) treat nil as "use rules.DefaultConfig()".
//
// On project-config load error, falls back to the initial cfg's rule
// overrides rather than failing the scan.
func qualityRulesLoader(cfg *config.Config, reload func() (*config.Config, error)) func(dirPath, parentDirPath string) *rules.Config {
	return func(dirPath, parentDirPath string) *rules.Config {
		merged, err := mergedProjectConfig(cfg, reload, dirPath, parentDirPath)
		if err != nil {
			merged = cfg
		}
		return buildRulesConfig(merged.Quality.Rules)
	}
}

// qualityMetricsLoader returns a function that resolves the
// metrics.Config for the diagnostics handlers (rules, whatif) on the
// cached graph. Mirrors qualityRulesLoader so per-project Complexity /
// Clones threshold overrides reach those endpoints on every request
// without a daemon restart.
//
// On project-config load error, falls back to the initial cfg's
// thresholds rather than failing the request.
func qualityMetricsLoader(cfg *config.Config, reload func() (*config.Config, error)) func(dirPath, parentDirPath string) metrics.Config {
	return func(dirPath, parentDirPath string) metrics.Config {
		merged, err := mergedProjectConfig(cfg, reload, dirPath, parentDirPath)
		if err != nil {
			merged = cfg
		}
		return buildMetricsConfig(merged.Quality)
	}
}

// workflowsFromConfig returns a function that loads workflows from the
// latest config, merging project-level config when dirPath is provided.
// When parentDirPath is set (worktree channels), uses three-layer merging:
// global → parent project → worktree project. Project workflows apply
// once loader's trust store trusts them.
// Falls back to the initial config on reload error.
func workflowsFromConfig(cfg *config.Config, reload func() (*config.Config, error), loader *config.Loader) func(dirPath, parentDirPath string) []config.WorkflowDef {
	return func(dirPath, parentDirPath string) []config.WorkflowDef {
		base := cfg
		if fresh, err := reload(); err == nil {
			base = fresh
		}
		if parentDirPath != "" && dirPath != "" {
			// Worktree channel: global → parent project → worktree project
			if merged, err := loader.LoadWorktreeProject(dirPath, parentDirPath, base); err == nil {
				return merged.Workflows
			}
		} else if dirPath != "" {
			// Regular channel/thread: global → project
			if merged, err := loader.LoadProject(dirPath, base); err == nil {
				return merged.Workflows
			}
		}
		return base.Workflows
	}
}

// containerApprovalAdapter bridges *agentgate.MultiManagerResolver to
// api.ContainerApprovalRouter. The resolver's ByToken returns *agentgate.Manager
// concretely; the api interface uses a narrower ContainerApprovalManager so test
// doubles can skip the full Manager shape.
type containerApprovalAdapter struct {
	r *agentgate.MultiManagerResolver
}

func (a containerApprovalAdapter) ByToken(token string) (string, api.ContainerApprovalManager, string, bool) {
	cid, mgr, channelID, ok := a.r.ByToken(token)
	if !ok {
		return "", nil, "", false
	}
	return cid, mgr, channelID, true
}

// childProjectsLister resolves the registered projects' container_image
// overrides for the child-image cascade: one entry per distinct non-worktree
// channel dir_path, with the project's merged image + autobuild flag.
// loadProject is injectable for tests (production: config.LoadProjectConfig).
func childProjectsLister(store channelLister, cfg *config.Config, loadProject func(string, *config.Config) (*config.Config, error)) func(ctx context.Context) ([]container.ChildProject, error) {
	return func(ctx context.Context) ([]container.ChildProject, error) {
		chs, err := store.ListChannels(ctx)
		if err != nil {
			return nil, err
		}
		seenDirs := map[string]bool{}
		var out []container.ChildProject
		for _, ch := range chs {
			// A hidden thread or side chat shares its parent's dir without
			// carrying the worktree flag, so a worktree thread's would pass
			// for a project.
			if ch.DirPath == "" || ch.Worktree || db.IsUnlistedKind(ch.Kind) || seenDirs[ch.DirPath] {
				continue
			}
			seenDirs[ch.DirPath] = true
			pc, perr := loadProject(ch.DirPath, cfg)
			if perr != nil || pc == nil {
				continue
			}
			out = append(out, container.ChildProject{DirPath: ch.DirPath, Image: pc.ContainerImage, Autobuild: pc.ContainerImageAutobuild})
		}
		return out, nil
	}
}

// pluginStateLister lists the installed plugins.
type pluginStateLister interface {
	ListPluginStates(ctx context.Context) ([]*db.PluginState, error)
}

// pluginImagesLister lists the images the installed plugins are pinned to,
// or is nil when store doesn't keep plugins.
func pluginImagesLister(store any) func(context.Context) ([]string, error) {
	ps, ok := store.(pluginStateLister)
	if !ok {
		return nil
	}
	return func(ctx context.Context) ([]string, error) {
		states, err := ps.ListPluginStates(ctx)
		if err != nil {
			return nil, err
		}
		images := make([]string, 0, len(states))
		for _, st := range states {
			images = append(images, st.Image)
		}
		return images, nil
	}
}

// reclaimScope tells reclaiming Docker space what's Loop's: its agent, base,
// Chrome, embeddings, project and installed plugin images stay even when no
// container uses them, and the Chrome profile volumes of channels that are
// gone are orphans. listPluginImages may be nil.
func reclaimScope(store channelLister, cfg *config.Config, listChildProjects func(context.Context) ([]container.ChildProject, error), listPluginImages func(context.Context) ([]string, error)) func(context.Context) (container.ReclaimScope, error) {
	return func(ctx context.Context) (container.ReclaimScope, error) {
		chs, err := store.ListChannels(ctx)
		if err != nil {
			return container.ReclaimScope{}, err
		}
		projects, err := listChildProjects(ctx)
		if err != nil {
			return container.ReclaimScope{}, err
		}
		keep := []string{cfg.ContainerImage, container.BaseImageName, cfg.Browser.ChromeImage, container.ChromeBaseImageName, embeddings.OllamaImage}
		for _, p := range projects {
			keep = append(keep, p.Image)
		}
		if listPluginImages != nil {
			images, err := listPluginImages(ctx)
			if err != nil {
				return container.ReclaimScope{}, err
			}
			keep = append(keep, images...)
		}
		profiles := make(map[string]bool, len(chs))
		for _, ch := range chs {
			profiles[browser.ChromeProfileVolume(ch.ChannelID)] = true
		}
		return container.ReclaimScope{
			KeepImages: keep,
			OrphanVolume: func(name string) bool {
				return strings.HasPrefix(name, browser.ProfileVolumePrefix) && !profiles[name]
			},
		}, nil
	}
}

// localAPIURL turns the daemon's listen address into a URL that a process on
// the same host can call: ":8222" and "0.0.0.0:8222" become
// "http://localhost:8222"; an address with an explicit host is used as-is.
func localAPIURL(apiAddr string) string {
	host, port, err := net.SplitHostPort(apiAddr)
	if err != nil || port == "" {
		return "http://localhost:8222"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}
