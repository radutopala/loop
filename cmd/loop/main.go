package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	// Embed the IANA timezone database so time.LoadLocation works regardless of
	// host tzdata — needed to parse Claude session-limit reset times like
	// "resets 11:30pm (Europe/Bucharest)".
	_ "time/tzdata"

	"github.com/bwmarrin/discordgo"
	dockerclient "github.com/docker/docker/client"
	"github.com/gorilla/websocket"
	goslack "github.com/slack-go/slack"
	"github.com/slack-go/slack/socketmode"
	"github.com/spf13/cobra"

	"github.com/radutopala/loop/internal/api"
	"github.com/radutopala/loop/internal/apiauth"
	"github.com/radutopala/loop/internal/attest"
	"github.com/radutopala/loop/internal/browser"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/daemon"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/discord"
	"github.com/radutopala/loop/internal/dockerproxy"
	"github.com/radutopala/loop/internal/embeddings"
	"github.com/radutopala/loop/internal/fsmigrate"
	"github.com/radutopala/loop/internal/local"
	"github.com/radutopala/loop/internal/mcpserver"
	"github.com/radutopala/loop/internal/orchestrator"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/pdfrender"
	"github.com/radutopala/loop/internal/playground"
	_ "github.com/radutopala/loop/internal/quality"
	"github.com/radutopala/loop/internal/quality/evolution"
	"github.com/radutopala/loop/internal/quality/parser"
	"github.com/radutopala/loop/internal/readme"
	"github.com/radutopala/loop/internal/scheduler"
	slackbot "github.com/radutopala/loop/internal/slack"
	"github.com/radutopala/loop/internal/terminal"
)

func init() {
	cobra.EnablePrefixMatching = true
	version = resolveVersion(version)
}

// resolveVersion uses debug.ReadBuildInfo to replace "dev" with the actual
// module version when installed via `go install`.
func resolveVersion(v string) string {
	return doResolveVersion(v, debug.ReadBuildInfo)
}

func doResolveVersion(v string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if v != "dev" {
		return v
	}
	if info, ok := readBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return v
}

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// appSystem abstracts OS operations needed by the CLI app.
type appSystem interface {
	UserHomeDir() (string, error)
	Stat(name string) (os.FileInfo, error)
	MkdirAll(path string, perm os.FileMode) error
	WriteFile(name string, data []byte, perm os.FileMode) error
	Getwd() (string, error)
	ReadFile(name string) ([]byte, error)
	Remove(name string) error
	Executable() (string, error)
	EvalSymlinks(path string) (string, error)
	Chmod(name string, mode os.FileMode) error
	Rename(oldpath, newpath string) error
	CreateTemp(dir, pattern string) (*os.File, error)
	// The *In methods reach name, under root, without leaving root through a
	// symlink; see osutil.WriteFileIn.
	ReadFileIn(root, name string) ([]byte, error)
	WriteFileIn(root, name string, data []byte, perm os.FileMode) error
	MkdirAllIn(root, name string, perm os.FileMode) error
}

// app holds all injectable dependencies for the CLI, replacing package-level
// var mocks with struct-field injection.
type app struct {
	sys         appSystem
	templatesFS fs.ReadFileFS
	shortcutsFS fs.ReadFileFS

	// Build info (set from package-level ldflags vars)
	version string
	commit  string
	date    string

	// Config & DB
	configLoad     func() (*config.Config, error)
	configReload   func() (*config.Config, error)
	newSQLiteStore func(string) (db.Store, error)
	fsMigrateRun   func(ctx context.Context, sqlDB *sql.DB, c *fsmigrate.Ctx) error

	// Bots
	discordgoNew  func(string) (*discordgo.Session, error)
	newDiscordBot func(string, string, string, *slog.Logger) (orchestrator.Bot, error)
	// startOrchestrator can't fail on a bot: BotRouter retries those itself.
	startOrchestrator func(*orchestrator.Orchestrator, context.Context) error
	newSlackBot       func(string, string, *slog.Logger) (orchestrator.Bot, error)
	newLocalBot       func(db.Store, *slog.Logger) orchestrator.Bot

	// Outbound proxy: serve points all three at the configured proxy. The
	// chat platforms dial through them — HTTP via the default transport,
	// Discord's websocket via the default dialer, Slack's via its own.
	httpTransport *http.Transport
	wsDialer      *websocket.Dialer
	slackDialer   *websocket.Dialer

	// Daemon
	daemonStart  func(daemon.System, string) error
	daemonStop   func(daemon.System) error
	daemonStatus func(daemon.System) (string, error)
	newSystem    func() daemon.System

	// Channel helpers
	ensureChannelFn     func(string, string, string) (string, error)
	ensureAllChannelsFn func(string, string) ([]ensureResult, error)

	// Serve dependencies
	newAPIServer           func(scheduler.Scheduler, api.ChannelEnsurer, api.ThreadEnsurer, api.ChannelLister, api.MessageSender, *slog.Logger, ...api.Option) *api.Server
	newMCPServer           func(string, string, string, mcpserver.HTTPClient, *slog.Logger, ...mcpserver.MemoryOption) *mcpserver.Server
	newDockerClient        func() (container.DockerClient, error)
	newPluginDocker        func() (pluginDockerClient, error)
	runDocker              func(ctx context.Context, stdout, stderr io.Writer, args ...string) error
	ensureImage            func(context.Context, container.DockerClient, *config.Config, func(string)) error
	newImageVerifier       func(cacheDir string) container.ImageVerifier
	imageRetryWaits        []time.Duration // waits before retrying a startup image build that failed on the network
	newEmbedder            func(*config.Config) (embeddings.Embedder, error)
	loadProjectMemoryPaths func(string) []string
	memoryTrust            *config.TrustStore // long-lived: each reindex asks it about every dir
	newDockerExecClient    func() (terminal.ExecClient, error)
	newHostExecClient      func() terminal.ExecClient
	newBrowserProvider     func(config.BrowserConfig, *slog.Logger) (api.BrowserProvider, error)
	newPDFRenderer         func(image string, gate pdfrender.ImageGate, logger *slog.Logger) (pdfService, error)
	discoverWSEndpoint     func() (string, error)
	openLogFile            func(string) (*os.File, error)
	userConfigDir          func() (string, error)
	apiClient              *http.Client // sends this machine's API token
	newSigner              func() (*apiauth.Signer, error)

	// Update dependencies
	httpGet            func(string) (*http.Response, error)
	getLatestVersionFn func() (string, error)

	// reviewClient is the HTTP client used by `loop review:run` to talk to
	// the daemon. Tests inject an httptest-backed client so the CLI can be
	// driven against a fake review endpoint without spinning up serve.
	reviewClient reviewHTTPClient

	// reviewPollInterval is the gap between successful poll-and-not-terminal
	// GETs on /api/channels/{id}/review. reviewPollTransportBackoff is the
	// gap used after a transient transport error (TCP reset, momentary
	// daemon restart, proxy 502) so a single hiccup doesn't kill a 30-minute
	// review run. Held as struct fields so tests can shrink them without
	// resorting to package-level var save/restore.
	reviewPollInterval         time.Duration
	reviewPollTransportBackoff time.Duration

	// reviewPostTimeout bounds the kickoff POST when --wait is false. Held
	// as a struct field so tests can shrink it without resorting to
	// global-var save/restore. See cmd/loop/review.go for why a fixed
	// timeout is needed in the fire-and-forget path.
	reviewPostTimeout time.Duration

	// Embedded FS for playground examples (overridable for testing)
	playgroundExamplesFS fs.FS

	// In-container subcommand wrappers. Injected so tests can observe the
	// exit code without actually exiting the test process.
	osExit         func(int)
	dockerproxyRun func(stdout, stderr io.Writer) int
	syscallwrapRun func(forwardArgs, selfArgv []string) int

	// Quality-scan parser factory. Held as an injectable field so tests
	// can exercise both the success and init-failure paths without
	// invoking gotreesitter directly.
	newQualityParser func() (parser.Parser, error)

	// Evolution history-reader factory. Held as an injectable field so
	// tests can substitute a fake reader without provisioning a real
	// git repo.
	newEvolutionReader func() evolution.HistoryReader

	// serveReady is closed by serve() once the API server and orchestrator
	// are running and the SIGINT/SIGTERM handler is wired. Tests use it to
	// wait deterministically for readiness before sending a shutdown signal,
	// avoiding fixed time.Sleep races on slow CI runners.
	serveReady chan struct{}
}

func newApp() *app {
	// Slack's socket-mode defaults, kept so that only the proxy differs.
	slackDialer := &websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: 45 * time.Second,
		WriteBufferSize:  32 * 1024,
	}
	a := &app{
		sys:                  osutil.RealSystem{},
		templatesFS:          config.Templates,
		shortcutsFS:          config.Shortcuts,
		playgroundExamplesFS: playground.Examples,
		version:              version,
		commit:               commit,
		date:                 date,

		// Config & DB
		configLoad:   config.Load,
		configReload: config.Reload,
		newSQLiteStore: func(path string) (db.Store, error) {
			return db.NewSQLiteStore(path)
		},
		fsMigrateRun: fsmigrate.Run,

		// Bots
		discordgoNew:      discordgo.New,
		startOrchestrator: (*orchestrator.Orchestrator).Start,
		newSlackBot: func(botToken, appToken string, logger *slog.Logger) (orchestrator.Bot, error) {
			sapi := goslack.New(botToken, goslack.OptionAppLevelToken(appToken))
			smClient := socketmode.New(sapi, socketmode.OptionDialer(slackDialer))
			return slackbot.NewBot(sapi, slackbot.NewSocketModeAdapter(smClient), logger), nil
		},
		newLocalBot: func(store db.Store, logger *slog.Logger) orchestrator.Bot {
			return local.NewBot(store, logger)
		},
		httpTransport: http.DefaultTransport.(*http.Transport),
		wsDialer:      websocket.DefaultDialer,
		slackDialer:   slackDialer,

		// Daemon
		daemonStart:  daemon.Start,
		daemonStop:   daemon.Stop,
		daemonStatus: daemon.Status,
		newSystem:    func() daemon.System { return daemon.RealSystem{} },

		// Serve dependencies
		newAPIServer:  api.NewServer,
		userConfigDir: os.UserConfigDir,
		apiClient:     apiauth.NewHTTPClient(),
		newSigner:     apiauth.NewSigner,
		newMCPServer:  mcpserver.New,
		newDockerClient: func() (container.DockerClient, error) {
			return container.NewClient()
		},
		newPluginDocker: func() (pluginDockerClient, error) {
			return dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
		},
		runDocker: execRunner("docker"),
		newDockerExecClient: func() (terminal.ExecClient, error) {
			return terminal.NewDockerExecClient()
		},
		newHostExecClient: func() terminal.ExecClient {
			return terminal.NewHostExecClient()
		},
		newBrowserProvider: func(cfg config.BrowserConfig, logger *slog.Logger) (api.BrowserProvider, error) {
			dockerClient, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
			if err != nil {
				return nil, err
			}
			return browser.NewDockerProvider(dockerClient, browser.DockerProviderConfig{
				Image:          cfg.ChromeImage,
				Screen:         "1920,1080",
				PersistProfile: cfg.PersistProfile,
				Extensions:     cfg.Extensions,
				MemoryMB:       cfg.MemoryMB,
				CPUs:           cfg.CPUs,
			}, logger), nil
		},

		newPDFRenderer: func(image string, gate pdfrender.ImageGate, logger *slog.Logger) (pdfService, error) {
			dockerClient, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
			if err != nil {
				return nil, err
			}
			return pdfrender.New(dockerClient, image, gate, logger), nil
		},

		// MCP host browser
		discoverWSEndpoint: browser.DiscoverWSEndpoint,
		openLogFile: func(path string) (*os.File, error) {
			return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		},

		// Update dependencies
		httpGet: http.Get,

		// In-container subcommand wrappers
		osExit:         os.Exit,
		dockerproxyRun: dockerproxy.Run,
		syscallwrapRun: runSyscallwrap,

		// Quality-scan parser factory
		newQualityParser: defaultNewQualityParser,

		// Evolution history-reader factory
		newEvolutionReader: func() evolution.HistoryReader { return evolution.NewExecReader() },

		// Poll cadences for `loop review:run --wait`. Production defaults tuned
		// for a real daemon that takes seconds, not microseconds, to recover.
		reviewPollInterval:         time.Second,
		reviewPollTransportBackoff: 2 * time.Second,
		reviewPostTimeout:          30 * time.Second,

		serveReady: make(chan struct{}),
	}
	// Wire up functions that reference methods on a.
	a.newDiscordBot = func(token, appID, guildID string, logger *slog.Logger) (orchestrator.Bot, error) {
		session, err := a.discordgoNew("Bot " + token)
		if err != nil {
			return nil, err
		}
		session.Identify.Intents |= discordgo.IntentMessageContent
		return discord.NewBot(session, appID, guildID, logger), nil
	}
	a.ensureChannelFn = a.ensureChannel
	a.ensureAllChannelsFn = a.ensureAllChannels
	a.ensureImage = a.defaultEnsureImage
	a.newImageVerifier = func(cacheDir string) container.ImageVerifier {
		return attest.New(cacheDir, a.httpTransport)
	}
	a.imageRetryWaits = []time.Duration{15 * time.Second, 30 * time.Second, time.Minute}
	a.newEmbedder = a.defaultNewEmbedder
	a.memoryTrust = config.NewTrustStoreIn(func() (string, error) { return a.userConfigDir() })
	a.loadProjectMemoryPaths = a.defaultLoadProjectMemoryPaths
	a.getLatestVersionFn = func() (string, error) {
		return getLatestVersion(fmt.Sprintf("https://github.com/%s/%s/releases/latest", repoOwner, repoName))
	}
	return a
}

var osExit = os.Exit

func main() {
	osExit(newApp().run())
}

func (a *app) run() int {
	root := a.newRootCmd()
	root.SetArgs(expandArgs(root, os.Args[1:]))
	if err := root.Execute(); err != nil {
		return 1
	}
	return 0
}

func (a *app) newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "loop",
		Short: "Loop bot powered by Claude",
		Long:  rootLong,
		// Flags and args are checked before this runs, so a mistyped command
		// still prints its usage; an error from the command itself doesn't.
		PersistentPreRun: func(cmd *cobra.Command, _ []string) { cmd.SilenceUsage = true },
	}
	root.AddCommand(a.newServeCmd())
	root.AddCommand(a.newMCPCmd())
	root.AddCommand(a.newDaemonStartCmd())
	root.AddCommand(a.newDaemonStopCmd())
	root.AddCommand(a.newDaemonRestartCmd())
	root.AddCommand(a.newDaemonStatusCmd())
	root.AddCommand(a.newBackupRestoreCmd())
	root.AddCommand(a.newOnboardGlobalCmd())
	root.AddCommand(a.newOnboardLocalCmd())
	root.AddCommand(a.newVersionCmd())
	root.AddCommand(a.newReadmeCmd())
	root.AddCommand(a.newUpdateCmd())
	root.AddCommand(a.newImageRebuildCmd())
	root.AddCommand(a.newImageStatusCmd())
	root.AddCommand(a.newVerifyImageCmd())
	root.AddCommand(a.newMCPBrowserCmd())
	root.AddCommand(a.newMCPHostBrowserCmd())
	root.AddCommand(a.newSyscallwrapCmd())
	root.AddCommand(a.newDockerproxyCmd())
	root.AddCommand(a.newQualityCmd())
	root.AddCommand(a.newReviewCmd())
	root.AddCommand(a.newUICmd())
	root.AddCommand(a.newPluginCmd())
	root.AddCommand(a.newAPIRotateTokenCmd())
	root.AddCommand(a.newAppURLCmd())
	root.AddCommand(a.newHistoryInitCmd())
	root.AddCommand(a.newHistorySyncCmd())
	nameHelpFlags(root)
	root.SetHelpFunc(help)
	root.SetUsageFunc(usage)
	return root
}

func (a *app) newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Aliases: []string{"v"},
		Short:   "Print version information",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Printf("loop %s\n", a.version)
			if a.commit != "none" {
				fmt.Printf("  commit: %s\n", a.commit)
			}
			if a.date != "unknown" {
				fmt.Printf("  built:  %s\n", a.date)
			}
		},
	}
}

func (a *app) newReadmeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "readme",
		Aliases: []string{"r"},
		Short:   "Print the README documentation",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Print(readme.Content)
		},
	}
}

type ensureResult struct {
	Platform  string `json:"platform"`
	ChannelID string `json:"channel_id"`
	Created   bool   `json:"created"`
}

func (a *app) ensureChannel(apiURL, dirPath, platform string) (string, error) {
	body := fmt.Sprintf(`{"dir_path":%q,"platform":%q}`, dirPath, platform)
	resp, err := a.apiClient.Post(apiURL+"/api/channels", "application/json", strings.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("calling ensure channel API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ensure channel API returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		ChannelID string `json:"channel_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decoding ensure channel response: %w", err)
	}
	return result.ChannelID, nil
}

func (a *app) ensureAllChannels(apiURL, dirPath string) ([]ensureResult, error) {
	body := fmt.Sprintf(`{"dir_path":%q}`, dirPath)
	resp, err := a.apiClient.Post(apiURL+"/api/channels/ensure-all", "application/json", strings.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("calling ensure-all channels API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("ensure-all channels API returned %d: %s", resp.StatusCode, string(respBody))
	}

	var results []ensureResult
	if err := json.NewDecoder(resp.Body).Decode(&results); err != nil {
		return nil, fmt.Errorf("decoding ensure-all channels response: %w", err)
	}
	return results, nil
}

// --- Daemon commands ---

func (a *app) newDaemonStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "daemon:start",
		Aliases: []string{"d:start", "up"},
		Short:   "Install and start the daemon",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := a.configLoad()
			if err != nil {
				return err
			}
			if err := a.daemonStart(a.newSystem(), cfg.LogFile); err != nil {
				return err
			}
			fmt.Println("Daemon started.")
			return nil
		},
	}
}

func (a *app) newDaemonStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "daemon:stop",
		Aliases: []string{"d:stop", "down"},
		Short:   "Stop and uninstall the daemon",
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.daemonStop(a.newSystem()); err != nil {
				return err
			}
			fmt.Println("Daemon stopped.")
			return nil
		},
	}
}

func (a *app) newDaemonRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "daemon:restart",
		Aliases: []string{"d:restart", "restart"},
		Short:   "Restart the daemon",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := a.configLoad()
			if err != nil {
				return err
			}
			_ = a.daemonStop(a.newSystem()) // ignore error — may not be running
			if err := a.daemonStart(a.newSystem(), cfg.LogFile); err != nil {
				return err
			}
			fmt.Println("Daemon restarted.")
			return nil
		},
	}
}

func (a *app) newDaemonStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "daemon:status",
		Aliases: []string{"d:status"},
		Short:   "Show daemon status",
		RunE: func(_ *cobra.Command, _ []string) error {
			status, err := a.daemonStatus(a.newSystem())
			if err != nil {
				return err
			}
			fmt.Println(status)
			return nil
		},
	}
}
