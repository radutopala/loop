package fsmigrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tailscale/hujson"

	containerimage "github.com/radutopala/loop/internal/container/image"
	"github.com/radutopala/loop/internal/osutil"
)

// migrations holds all filesystem migrations in order. Position in the slice
// is the version number (index 0 is the bootstrap placeholder, never executed).
// Append a new entry to ship a new filesystem change; never reorder or delete
// existing entries. fsmigrate_spec_test.go checks each one is idempotent and
// stays inside the dirs it is handed.
var migrations = []Migration{
	{Description: "bootstrap"},
	{
		Description: "refresh embedded container/ files",
		Apply:       refreshContainerFiles,
	},
	{
		Description: "refresh container/ files for Debian base switch",
		Apply:       refreshContainerFiles,
	},
	{
		Description: "refresh container/ files: HOST_UID/HOST_GID pinning + chrome alpine revert",
		Apply:       refreshContainerFiles,
	},
	{
		Description: "seed builtin code review prompt shortcut",
		Apply: func(ctx context.Context, c *Ctx) error {
			_, err := seedBuiltinCodeReviewShortcut(ctx, c)
			return err
		},
	},
	{
		Description: "seed review-loop and review-fix-loop workflows",
		Apply: func(ctx context.Context, c *Ctx) error {
			_, err := seedReviewLoopWorkflows(ctx, c)
			return err
		},
	},
	{
		Description: "patch review-fix-loop verify step to commit leftover changes",
		Apply:       patchReviewFixVerifyScript,
	},
	{
		// Re-runs the patcher to swap the interim `git add -A` verify
		// script (shipped on dev builds of this branch before merge) for
		// the safer `git add -u` version. Users who already advanced past
		// migration #7 with the buggy script in place wouldn't be caught
		// by #7 a second time; this dedicated entry fixes them.
		Description: "patch review-fix-loop verify step: replace unsafe git add -A with git add -u",
		Apply:       patchReviewFixVerifyScript,
	},
	{
		// Backfill body-child `depends_on` so the FE WorkflowGraph draws
		// review → fix → verify edges within each iteration. Without this
		// the graph only shows cross-iteration verify[i-1] → review[i]
		// links because expandLoopBodies emits edges from depends_on only;
		// executeLoopNode runs body children in array order regardless,
		// so the change is purely visual.
		Description: "patch review-fix-loop body children with explicit depends_on",
		Apply:       patchReviewFixLoopBodyDeps,
	},
	{
		// Upgrade path: installs that seeded the old "builtin code review"
		// shortcut (bare /code-review) get the new review-panel-derived
		// prompt. Skip-if-present seeding can't do this; the patcher rewrites
		// only an unmodified entry, never a user-edited one.
		Description: "patch builtin code review shortcut to the review-panel-derived prompt",
		Apply:       patchBuiltinCodeReviewShortcutPrompt,
	},
	{
		Description: "seed builtin simplify prompt shortcut",
		Apply: func(ctx context.Context, c *Ctx) error {
			_, err := seedBuiltinSimplifyShortcut(ctx, c)
			return err
		},
	},
	{
		Description: "refresh container/ files: Node 24 via nodesource (Debian's Node 20 is EOL)",
		Apply:       refreshContainerFiles,
	},
	{
		// Upgrade path: existing review-loop / review-fix-loop installs get the
		// env-based review command (`loop review run --pr {{.Inputs.pr}} --wait`,
		// reading CHANNEL_ID/API_URL from the container env) + a `pr` input.
		// Only rewrites an unmodified review script; ships with the new binary
		// so the container's `loop` understands the new flags.
		Description: "patch review-loop/review-fix-loop to env-based review command + pr input",
		Apply:       patchReviewLoopEnvAndPRInput,
	},
	{
		// Claude Code ships the code-review/simplify skills with
		// disable-model-invocation, so the Skill-tool prompts these
		// shortcuts carried always error and degrade to the fallback
		// self-review. Rewrite unmodified entries to slash-command form —
		// a message that IS the slash command counts as a user invocation
		// and runs the full skill.
		Description: "patch builtin code review shortcut back to slash-command form",
		Apply:       patchBuiltinCodeReviewShortcutPrompt,
	},
	{
		Description: "patch builtin simplify shortcut back to slash-command form",
		Apply:       patchBuiltinSimplifyShortcutPrompt,
	},
	{
		// Ships the entrypoint.sh chown-skip guard: `chown -R` over the
		// multi-GB named cache volumes (/go, ~/.npm, ~/.cache) ran on every
		// container start and dominated cold-spawn latency (~15s observed);
		// the refreshed entrypoint stats the volume root and skips the walk
		// when it is already agent-owned.
		Description: "refresh container/ files: skip redundant chown -R over cache volumes",
		Apply:       refreshContainerFiles,
	},
	{
		// The Go 1.27 upgrade bumped both stages of the embedded agent
		// Dockerfile to golang:1.27. Existing installs kept the 1.26 copy
		// an earlier refresh wrote, so their agent image stayed a release
		// behind the toolchain the daemon builds and tests with.
		Description: "refresh container/ files: golang 1.27 base image",
		Apply:       refreshContainerFiles,
	},
	{
		// Ships the system-level git safe.directory entry: VirtioFS stats
		// host bind mounts as uid 0 on a random fraction of calls, which
		// made git abort with "detected dubious ownership" mid-run. The
		// Dockerfile carries the fix, so existing installs need the
		// refreshed copy before their next image rebuild.
		Description: "refresh container/ files: git safe.directory for VirtioFS uid flap",
		Apply:       refreshContainerFiles,
	},
	{
		// Adds git-lfs to the agent image. A repo whose .gitattributes
		// points at lfs aborts every checkout with "git-lfs was not found
		// on your path" when the binary is missing, so existing installs
		// need the refreshed Dockerfile before their next image rebuild.
		Description: "refresh container/ files: git-lfs in the agent image",
		Apply:       refreshContainerFiles,
	},
	{
		// Moves --disable-extensions out of the chrome entrypoint and into
		// the sidecar's CMD args, so browser.extensions can turn extensions
		// on. Chrome has no switch that undoes --disable-extensions, so an
		// install still running the old entrypoint would silently ignore
		// every configured extension.
		Description: "refresh container/ files: chrome entrypoint without --disable-extensions",
		Apply:       refreshContainerFiles,
	},
	{
		// Moves the Docker CLI and its plugins to Docker's own apt repo and
		// adds buildx. Without the buildx plugin a `docker build --platform`
		// falls back to the classic builder, which cannot cross-build and
		// dies at the first COPY with "does not provide the specified
		// platform". Existing installs keep their old Dockerfile until this
		// refresh lands, so their next image rebuild would still ship
		// without it.
		Description: "refresh container/ files: Docker CLI + buildx/compose plugins from Docker's apt repo",
		Apply:       refreshContainerFiles,
	},
	{
		// Gives the Chrome sidecar the daemon's proxy settings and teaches its
		// entrypoint to load the image's CAs into NSS. Chrome ignores
		// /etc/ssl/certs, so without the second half every host behind a
		// locally added CA answers with an interstitial. Existing installs keep
		// their old chrome.Dockerfile until this refresh lands, so their next
		// sidecar rebuild would still ship without certutil.
		Description: "refresh container/ files: Chrome sidecar loads image CAs into its NSS store",
		Apply:       refreshContainerFiles,
	},
	{
		// no_proxy_hosts shipped in v2026.9.16 and v2026.9.17 and is now
		// spelled no_proxy. Config loading ignores keys it does not know, so
		// an install that upgrades past those versions would keep a config
		// that reads fine and quietly proxies the hosts it used to bypass —
		// which surfaces as a request that hangs, not as a config error.
		Description: "rename no_proxy_hosts to no_proxy in config.json",
		Apply:       renameNoProxyHosts,
	},
	{
		// Settles what the sidecar's Chromium can and cannot do. It renders
		// WebGL through SwiftShader, in place of the
		// --disable-gpu/--disable-software-rasterizer pair that left the
		// container with no rasterizer at all; it stops offering WebGPU and
		// the on-device model, neither of which works without a GPU and each
		// of which logged its own failure every time a page asked; and it
		// starts a D-Bus the password-store and battery probes can be told
		// "no" by. Until this refresh lands an install keeps the old
		// entrypoint, so its next sidecar rebuild still starts a Chromium
		// whose WebGL contexts come back null and whose log fills with a
		// missing Vulkan driver and a missing bus.
		Description: "refresh container/ files: Chrome sidecar graphics and D-Bus",
		Apply:       refreshContainerFiles,
	},
	{
		// With the docker proxy on, the agent entrypoint no longer adds the
		// agent to the group owning /var/run/docker.sock. That socket is the
		// proxy's, created by root, so the old entrypoint put the agent in
		// the root group. Until this refresh lands an install keeps doing so.
		Description: "refresh container/ files: agent stays out of the root group under the docker proxy",
		Apply:       refreshContainerFiles,
	},
	{
		// Pins npm 12 in the agent image in place of the npm 11 Node 24
		// bundles. npm 12 blocks dependency install scripts unless the
		// project's allowScripts policy allows them. Until this refresh lands
		// an install keeps the old Dockerfile, so its next image rebuild
		// still ships npm 11.
		Description: "refresh container/ files: npm 12 in the agent image",
		Apply:       refreshContainerFiles,
	},
	{
		// Drops the agent bashrc's `claude` alias to `loop syscallwrap`.
		// Terminal shells now run under the gate themselves, and a nested
		// wrapper there, running as the agent, can't read the gate token.
		// Until this refresh lands an install's gated terminals keep the
		// alias, so their claude fails to start.
		Description: "refresh container/ files: no syscallwrap alias in the agent bashrc",
		Apply:       refreshContainerFiles,
	},
	{
		// Mounts, extra dirs, gates, envs and the other project config
		// fields that reach the host now apply only once the owner trusts
		// them. Projects set up before that keep working as they did: their
		// configs as they are at the upgrade are trusted.
		Description: "trust existing project configs",
		Apply:       adoptProjectConfigs,
	},
	{
		// This once gave an unmodified review-loop a final dedup node, which
		// a later migration drops again now that the daemon dedups after
		// every run. It keeps its slot, so the versions after it stay put,
		// but does nothing: a fresh install would only add the node to drop
		// it.
		Description: "patch review-loop with a final dedup node",
		Apply:       func(context.Context, *Ctx) error { return nil },
	},
	{
		// http_proxy, https_proxy and no_proxy now live in a proxies block.
		// Config loading ignores keys it does not know, so an install that
		// upgrades without this would quietly lose its proxy — a container
		// request that hangs or is refused, not a config error.
		Description: "move http_proxy, https_proxy and no_proxy into a proxies block in config.json",
		Apply:       moveProxiesIntoBlock,
	},
	{
		// Swaps pip's awscli (v1, no [sso-session] or `aws sso login`) for
		// AWS CLI v2 from AWS's installer. Until this refresh lands an
		// install's next image rebuild still ships v1, so IAM Identity
		// Center profiles can't authenticate in the container.
		Description: "refresh container/ files: AWS CLI v2 in the agent image",
		Apply:       refreshContainerFiles,
	},
	{
		// Copies AWS CLI v2 from the amazon/aws-cli image instead of
		// downloading AWS's installer, whose transfer through a proxy could
		// stall a rebuild indefinitely, and sets AWS_CA_BUNDLE in the image.
		Description: "refresh container/ files: AWS CLI v2 from the amazon/aws-cli image",
		Apply:       refreshContainerFiles,
	},
	{
		// The runner now sets LOOP_HOST_UID/LOOP_HOST_GID/LOOP_HOST_USER and
		// LOOP_CHOWN_PATHS in place of the unprefixed names. An install's
		// old entrypoint.sh reads only the old names, so without this
		// refresh its agent user would lose the host uid pinning.
		Description: "refresh container/ files: LOOP_-prefixed container env",
		Apply:       refreshContainerFiles,
	},
	{
		// The daemon runs the dedup pass after every review run, so an
		// unmodified review-loop's final pass has nothing left to fold.
		Description: "drop review-loop's final dedup node",
		Apply:       patchReviewLoopDropDedupNode,
	},
	{
		// The image's Debian python3 packages include python3-packaging, which
		// pip can't uninstall when pre-commit wants a newer one, so the
		// image build stops at the pre-commit install. The refreshed
		// Dockerfile installs pip's copy beside it; until it lands an
		// install's next image rebuild fails.
		Description: "refresh container/ files: pre-commit beside Debian's python3-packaging",
		Apply:       refreshContainerFiles,
	},
	{
		// The seeded review loops now run `loop review:run`, the colon path
		// the help lists. The spaced form still works; this keeps an
		// unmodified seeded script the same as a fresh seed's.
		Description: "patch review-loop/review-fix-loop to loop review:run",
		Apply:       patchReviewLoopEnvAndPRInput,
	},
	{
		// Agent messages are typed into the target's terminal now, so
		// claude_dangerously_load_development_channels no longer does
		// anything. Config loading ignores it; this drops the dead setting,
		// and the commented-out copy onboarding wrote from the example.
		Description: "drop claude_dangerously_load_development_channels from config.json",
		Apply:       dropDevChannelsKey,
	},
	{
		// A review run now ends with the verification step. The seeded
		// loops skip it on each iteration and run it once, after the last.
		Description: "patch review-loop/review-fix-loop to verify the comments once, at the end",
		Apply:       patchReviewLoopFinalCheck,
	},
	{
		// Project workflows now apply only once the owner trusts them: a
		// workflow's bash nodes can run on the host, and a project workflow
		// replaces the global one of the same name. Projects that had
		// workflows keep running them: the workflows as they are at the
		// upgrade join each project's trusted config.
		Description: "trust existing project workflows",
		Apply:       adoptProjectWorkflows,
	},
	{
		// container_image and container_image_autobuild now apply only once
		// the owner trusts them: the image is where the gate and the docker
		// proxy run from. Projects keep running in the image they had.
		Description: "trust existing project container images",
		Apply:       adoptProjectContainerImages,
	},
	{
		// The ci block is the pr block now: it watches the PR/MR's merge
		// conflicts and review threads too, beyond its CI. The trust a
		// project's ci block had carries over to its pr block.
		Description: "rename the ci config block to pr",
		Apply:       renameCIBlock,
	},
	{
		// The image build looked up the latest release through GitHub's REST
		// API, whose anonymous limit is per IP, so a shared address could
		// fail the build with a 403. The refreshed Dockerfile follows the
		// release page's redirect instead.
		Description: "refresh container/ files: latest release tag without the GitHub API",
		Apply:       refreshContainerFiles,
	},
	{
		// GitHub's release pages and downloads can answer with a 504 or an
		// empty reply for a while, which failed the image build at the
		// loop or tk step. The refreshed Dockerfile retries every request
		// and falls back to GitHub's API for the tag and the tarball.
		Description: "refresh container/ files: retry GitHub release lookups and downloads",
		Apply:       refreshContainerFiles,
	},
	{
		// Auto-save on blur and preview tabs are editor settings now, which
		// a project can set too: they leave the global desktop block for
		// the editor block.
		Description: "move auto_save_on_blur and preview_tabs from desktop to editor",
		Apply:       moveEditorPrefs,
	},
	{
		// The Chrome sidecar reports the user agent its Chromium has with a
		// window, without "Headless": people use it from the browser panel,
		// and some sites turn a HeadlessChrome away even when the person
		// answers their challenge. Until this refresh lands an install keeps
		// the old chrome-entrypoint.sh.
		Description: "refresh container/ files: Chrome sidecar without HeadlessChrome in its user agent",
		Apply:       refreshContainerFiles,
	},
	{
		// The editor's code intelligence runs basedpyright for Python files
		// and tsgo for TypeScript and JavaScript in the shell container; the
		// refreshed Dockerfile installs them.
		Description: "refresh container/ files: basedpyright and tsgo for the editor's code intelligence",
		Apply:       refreshContainerFiles,
	},
	{
		// A Docker shell shares its channel's history, kept in loop's DB:
		// the refreshed agent-bashrc runs loop's history init from the
		// first prompt.
		Description: "refresh container/ files: a channel's Docker shell history",
		Apply:       refreshContainerFiles,
	},
	{
		// Failed checks are one of the PR events that send the thread's
		// agent a prompt now, beside a merge conflict and review comments:
		// pr.auto_fix is pr.events.checks_failed.enabled. The trust a
		// project's pr block had carries over.
		Description: "move pr.auto_fix to pr.events.checks_failed.enabled",
		Apply:       movePRAutoFix,
	},
	{
		// The agent and browser images start FROM bases Loop pulls, or builds
		// from the new base.Dockerfile and chrome-base.Dockerfile. A corporate-ca.pem in container/ is picked up
		// by every Dockerfile, so the edit that copied it in isn't needed.
		Description: "refresh container/ files: agent and browser images on shared base images",
		Apply:       refreshContainerFiles,
	},
}

// adoptProjectConfigs trusts the project config of every project checkout
// Loop has a channel for, where none is trusted yet.
func adoptProjectConfigs(_ context.Context, c *Ctx) error {
	return adoptEach(c, c.AdoptProjectConfig, "config")
}

// adoptProjectWorkflows adds the workflows of every project checkout Loop
// has a channel for to its trusted config.
func adoptProjectWorkflows(_ context.Context, c *Ctx) error {
	return adoptEach(c, c.AdoptProjectWorkflows, "workflows")
}

// adoptProjectContainerImages adds the container image settings of every
// project checkout Loop has a channel for to its trusted config.
func adoptProjectContainerImages(_ context.Context, c *Ctx) error {
	return adoptEach(c, c.AdoptProjectContainerImage, "container image")
}

// adoptEach runs adopt on every project dir, stopping at the first error.
// A nil adopt skips the migration.
func adoptEach(c *Ctx, adopt func(dir string) error, what string) error {
	if adopt == nil {
		return nil
	}
	for _, dir := range c.ProjectDirs {
		if err := adopt(dir); err != nil {
			return fmt.Errorf("trusting the project %s of %s: %w", what, dir, err)
		}
	}
	return nil
}

// versionedContainerFiles are tracked by the daemon: each release ships a
// canonical version, and the migration overwrites stale on-disk copies after
// backing up any user changes to <name>.bkp. setup.sh is intentionally absent
// — it is treated as user-editable (skip-if-exists).
var versionedContainerFiles = []string{
	"Dockerfile",
	"base.Dockerfile",
	"entrypoint.sh",
	"agent-bashrc",
	"chrome.Dockerfile",
	"chrome-base.Dockerfile",
	"chrome-entrypoint.sh",
}

// refreshContainerFiles writes the container build assets embedded in the
// binary into ~/.loop/container/. It exists because defaultEnsureImage
// previously skipped this whole block when the Dockerfile was already
// present, leaving stale entrypoint.sh / agent-bashrc on disk after a
// daemon upgrade.
//
// Versioned files are overwritten so they track the daemon. Any pre-existing
// copy whose contents differ from the embedded version is preserved as
// <name>.bkp before the overwrite, so user edits are never silently lost.
// setup.sh is treated as user-editable: written only when missing.
func refreshContainerFiles(_ context.Context, c *Ctx) error {
	containerDir := filepath.Join(c.LoopDir, "container")
	if err := c.Sys.MkdirAll(containerDir, 0755); err != nil {
		return fmt.Errorf("creating container directory: %w", err)
	}
	for _, name := range versionedContainerFiles {
		data := containerimage.MustRead(name)
		path := filepath.Join(containerDir, name)
		existing, err := c.Sys.ReadFile(path)
		switch {
		case err == nil:
			if !bytes.Equal(existing, data) {
				if err := c.Sys.WriteFile(path+".bkp", existing, 0644); err != nil {
					return fmt.Errorf("backing up %s: %w", name, err)
				}
			}
		case errors.Is(err, os.ErrNotExist):
			// no prior file, nothing to back up
		default:
			return fmt.Errorf("reading existing %s: %w", name, err)
		}
		if err := c.Sys.WriteFile(path, data, 0644); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	setupPath := filepath.Join(containerDir, "setup.sh")
	if _, err := c.Sys.Stat(setupPath); err != nil {
		if err := c.Sys.WriteFile(setupPath, containerimage.MustRead("setup.sh"), 0644); err != nil {
			return fmt.Errorf("writing setup.sh: %w", err)
		}
	}
	return nil
}

// builtinCodeReviewShortcutName is the unique name we look for / write under.
// Whitespace is intentional — it's how the entry renders in the # picker.
const builtinCodeReviewShortcutName = "builtin code review"

// builtinCodeReviewShortcutPrompt is the prompt seeded for the "builtin code
// review" shortcut. It leads with the bare /code-review slash command — the
// built-in skill ships with disable-model-invocation, so a Skill-tool call
// from the model is rejected, but a message that starts with the slash
// command counts as a user invocation and runs the full skill (trailing
// lines ride along as extra instructions). Adds an importance grouping plus
// a triage question so the user decides what to fix.
// Kept in sync with the same entry in config.global.example.json.
const builtinCodeReviewShortcutPrompt = `/code-review

When the review completes, present the findings grouped by importance — Critical, High, Medium, Low — each as a short bullet with file:line, the bug, and the concrete trigger and resulting wrong behavior. Report them as regular text — do not call or emulate the ReportFindings tool. Don't fix anything yet. After listing them, ask me which findings to address (for example: all Critical and High, specific items by number, or none).`

// builtinCodeReviewShortcutDescription is the stock description seeded with the
// shortcut. Kept in sync with config.global.example.json.
const builtinCodeReviewShortcutDescription = "Run /code-review, group findings by importance, and ask what to address"

// oldBuiltinCodeReviewShortcut{Prompt,Description} are the original seeded
// values — a bare slash command. The upgrade patcher rewrites only entries
// still holding these exact values (i.e. unmodified by the user); a
// user-edited prompt is left untouched.
const (
	oldBuiltinCodeReviewShortcutPrompt      = "/code-review"
	oldBuiltinCodeReviewShortcutDescription = "Run Claude Code's built-in /code-review slash command"
)

// skillToolBuiltin*ShortcutPrompt are the interim prompts that told the model
// to invoke the skills via the Skill tool. Claude Code now ships those skills
// with disable-model-invocation, so the Skill call always errors and the run
// degrades to the fallback self-review. The patchers rewrite entries still
// holding these exact values back to slash-command form; user edits are left
// untouched.
const skillToolBuiltinCodeReviewShortcutPrompt = `Run the built-in code-review skill (via the Skill tool with skill="code-review") — it runs the full multi-angle find / verify / sweep pass and returns findings, each with at least a file, line, and description. If the skill is unavailable, fall back to a recall-focused review yourself: read the diff (git diff @{upstream}...HEAD plus any working-tree changes) and surface every real bug you can confirm or reasonably suspect.

When the review completes, present the findings grouped by importance — Critical, High, Medium, Low — each as a short bullet with file:line, the bug, and the concrete trigger and resulting wrong behavior. Don't fix anything yet. After listing them, ask me which findings to address (for example: all Critical and High, specific items by number, or none).`

const skillToolBuiltinSimplifyShortcutPrompt = `Run the built-in simplify skill (via the Skill tool with skill="simplify") — it reviews the changed code for reuse, simplification, efficiency, and altitude cleanups and applies the fixes (quality only — it does not hunt for bugs; use the code-review skill for that). If the skill is unavailable, do the cleanup review yourself on the diff (git diff @{upstream}...HEAD plus any working-tree changes) and apply the safe cleanups.

When it completes, summarize the cleanups grouped by category — reuse, simplification, efficiency, altitude — each as a short bullet with file:line and what changed.`

// builtinSimplifyShortcutName is the unique name for the simplify shortcut, as
// it renders in the # picker.
const builtinSimplifyShortcutName = "builtin simplify"

// builtinSimplifyShortcutPrompt leads with the bare /simplify slash command
// (user-invoked skill — same reasoning as builtinCodeReviewShortcutPrompt).
// Unlike code-review, simplify applies the cleanups, so the closing step
// summarizes what changed rather than asking what to address. Kept in sync
// with config.global.example.json.
const builtinSimplifyShortcutPrompt = `/simplify

When it completes, summarize the cleanups grouped by category — reuse, simplification, efficiency, altitude — each as a short bullet with file:line and what changed.`

// builtinSimplifyShortcutDescription is the stock description seeded with the
// shortcut. Kept in sync with config.global.example.json.
const builtinSimplifyShortcutDescription = "Run /simplify — apply reuse/simplification/efficiency/altitude cleanups to the changed code"

// seedBuiltinShortcut appends a built-in prompt shortcut to the user's
// existing ~/.loop/config.json. Fresh installs get the same entries via
// config.global.example.json on first onboard; these migrations cover the
// upgrade path for installs that already have a config.
//
// No-ops when the file doesn't exist (onboard will handle it) or when an
// entry with the same name is already present (user may have added it
// themselves; never duplicate). Mutations go through the hujson AST so the
// user's HJSON comments and key ordering survive — round-tripping through
// json.Unmarshal would silently strip both. Returns the seeded name, or nil
// when nothing was written.
func seedBuiltinShortcut(c *Ctx, name, description, prompt string) ([]string, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return nil, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	existing := arrayMemberStringValues(rootObj, "prompt_shortcuts", "name")
	if _, present := existing[name]; present {
		return nil, nil
	}

	def := map[string]any{
		"name":        name,
		"description": description,
		"prompt":      prompt,
	}
	if err := appendOrCreateArrayMember(v, "prompt_shortcuts", def); err != nil {
		return nil, fmt.Errorf("patching %s: %w", configPath, err)
	}
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return nil, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return []string{name}, nil
}

func seedBuiltinCodeReviewShortcut(_ context.Context, c *Ctx) ([]string, error) {
	return seedBuiltinShortcut(c, builtinCodeReviewShortcutName, builtinCodeReviewShortcutDescription, builtinCodeReviewShortcutPrompt)
}

func seedBuiltinSimplifyShortcut(_ context.Context, c *Ctx) ([]string, error) {
	return seedBuiltinShortcut(c, builtinSimplifyShortcutName, builtinSimplifyShortcutDescription, builtinSimplifyShortcutPrompt)
}

// seededReviewLoopName / seededReviewFixLoopName are the canonical names of
// the two seeded review workflows. The FE's split button refers to these by
// name when starting a run, so the names must stay stable across releases.
const (
	seededReviewLoopName    = "review-loop"
	seededReviewFixLoopName = "review-fix-loop"
)

// reviewFixWhenExpr gates the seeded fix and verify body children. It fires
// when the latest review produced findings AND the bash node's output
// parsed cleanly into a review envelope. ParseFailed=true (unparseable
// output, daemon-side `status:error` envelope, or a failed bash child)
// would otherwise let the fix prompt run with empty CommentsJSON, asking
// the agent to fix nothing — wasting an iteration and confusing the agent.
const reviewFixWhenExpr = "{{ and (not .Review.NoComments) (not .Review.ParseFailed) }}"

// reviewFixVerifyScript is the post-fix bash. The fix prompt asks the agent
// to commit, but that's best-effort; this stages any leftover changes and
// commits them deterministically. `git add -u` is deliberate: it stages
// modifications and deletions of *tracked* files only, so scratch files,
// debug logs, or dependency caches the agent leaves around don't get swept
// into the auto-generated commit. New files the agent intentionally creates
// must be committed by the agent itself (per the fix prompt). `git diff
// --cached --quiet` exits 0 when there's nothing to commit (agent already
// committed, or `-u` found no tracked changes) which short-circuits `git
// commit` via `||`. The fallback commit message intentionally omits
// {{.Iteration}} to keep the script template-free — distinct iterations
// produce distinct commits by content.
const reviewFixVerifyScript = "git add -u && (git diff --cached --quiet || git commit -m 'fix: address review feedback')"

// reviewFixVerifyScriptOld was the original verify script (a no-op HEAD
// print). Migration #7 patches in-place only when the user's config still
// has this exact value, so a customized verify step is left alone.
const reviewFixVerifyScriptOld = "git rev-parse HEAD"

// reviewFixVerifyScriptBuggyAddAll was an interim version of the verify
// script (briefly shipped on this branch before merge) that used `git add
// -A`, which swept untracked files into the auto-commit. Migration #8 looks
// for this exact value and rewrites it to `reviewFixVerifyScript`.
const reviewFixVerifyScriptBuggyAddAll = "git add -A && (git diff --cached --quiet || git commit -m 'fix: address review feedback')"

// patchBuiltinCodeReviewShortcutPrompt upgrades an unmodified "builtin code
// review" prompt shortcut (prompt still the bare "/code-review") to the
// current review-panel-derived prompt + description. A user-edited prompt is
// left untouched. Covers the upgrade path for installs that seeded the old
// shortcut before this prompt existed — seedBuiltinCodeReviewShortcut only
// ever adds a missing entry, never rewrites a present one.
func patchBuiltinCodeReviewShortcutPrompt(ctx context.Context, c *Ctx) error {
	_, err := patchBuiltinCodeReviewShortcutPromptReport(ctx, c)
	return err
}

// patchBuiltinCodeReviewShortcutPromptReport is the (bool, error) variant used
// by RestoreBuiltinShortcuts to surface a patched-but-not-added shortcut to
// the FE. The bool is true iff the patcher wrote to disk.
func patchBuiltinCodeReviewShortcutPromptReport(_ context.Context, c *Ctx) (bool, error) {
	return patchBuiltinShortcutPrompt(c, builtinCodeReviewShortcutName,
		[]string{oldBuiltinCodeReviewShortcutPrompt, skillToolBuiltinCodeReviewShortcutPrompt},
		builtinCodeReviewShortcutPrompt,
		oldBuiltinCodeReviewShortcutDescription, builtinCodeReviewShortcutDescription)
}

// patchBuiltinSimplifyShortcutPrompt rewrites an unmodified "builtin
// simplify" shortcut from the Skill-tool-era prompt back to slash-command
// form. A user-edited prompt is left untouched.
func patchBuiltinSimplifyShortcutPrompt(ctx context.Context, c *Ctx) error {
	_, err := patchBuiltinSimplifyShortcutPromptReport(ctx, c)
	return err
}

// patchBuiltinSimplifyShortcutPromptReport is the (bool, error) variant used
// by RestoreBuiltinShortcuts.
func patchBuiltinSimplifyShortcutPromptReport(_ context.Context, c *Ctx) (bool, error) {
	return patchBuiltinShortcutPrompt(c, builtinSimplifyShortcutName,
		[]string{skillToolBuiltinSimplifyShortcutPrompt},
		builtinSimplifyShortcutPrompt,
		builtinSimplifyShortcutDescription, builtinSimplifyShortcutDescription)
}

// patchBuiltinShortcutPrompt rewrites the named prompt shortcut's prompt to
// newPrompt when the on-disk value exactly matches one of oldPrompts, and
// refreshes the stock description the same way. Entries the user has edited
// (any other value) are never overwritten. Operates on the hujson AST so the
// user's HJSON comments and key ordering survive.
func patchBuiltinShortcutPrompt(c *Ctx, name string, oldPrompts []string, newPrompt, oldDesc, newDesc string) (bool, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return false, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return false, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}
	scsVal := findObjectMember(rootObj, "prompt_shortcuts")
	if scsVal == nil {
		return false, nil
	}
	scsArr, ok := scsVal.Value.(*hujson.Array)
	if !ok {
		return false, nil
	}
	patched := false
	for i := range scsArr.Elements {
		elemObj, ok := scsArr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		if n, _ := memberString(elemObj, "name"); n != name {
			continue
		}
		promptVal := findObjectMember(elemObj, "prompt")
		if promptVal == nil {
			continue
		}
		lit, ok := promptVal.Value.(hujson.Literal)
		if !ok || !slices.Contains(oldPrompts, lit.String()) {
			continue // user-edited (or unexpected shape) — never overwrite
		}
		promptVal.Value = hujson.String(newPrompt)
		// Refresh the stock description too, but only when it's unmodified.
		if descVal := findObjectMember(elemObj, "description"); descVal != nil {
			if dlit, ok := descVal.Value.(hujson.Literal); ok && dlit.String() == oldDesc {
				descVal.Value = hujson.String(newDesc)
			}
		}
		patched = true
	}
	if !patched {
		return false, nil
	}
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return false, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return true, nil
}

// seedReviewLoopWorkflows ensures both built-in review workflows are present
// in the user's ~/.loop/config.json. Each is skipped individually if an entry
// with the same name already exists (user may have customized it). No-ops
// when the config file doesn't exist (onboard handles fresh installs).
//
// Mutations go through the hujson AST so the user's HJSON comments and key
// ordering survive. The previous implementation round-tripped through
// json.Unmarshal + json.MarshalIndent, which silently stripped every comment
// and re-sorted keys alphabetically — a real problem now that
// /api/builtins/restore lets the user trigger this on-demand from Settings.
func seedReviewLoopWorkflows(_ context.Context, c *Ctx) ([]string, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return nil, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	existing := arrayMemberStringValues(rootObj, "workflows", "name")

	type seed struct {
		name string
		def  map[string]any
	}
	seeds := []seed{
		{seededReviewLoopName, builtinReviewLoopDef()},
		{seededReviewFixLoopName, builtinReviewFixLoopDef()},
	}
	var added []string
	for _, s := range seeds {
		if _, present := existing[s.name]; present {
			continue
		}
		if err := appendOrCreateArrayMember(v, "workflows", s.def); err != nil {
			return nil, fmt.Errorf("patching %s: %w", configPath, err)
		}
		added = append(added, s.name)
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return nil, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return added, nil
}

// patchReviewFixVerifyScript walks ~/.loop/config.json, finds the
// `review-fix-loop` workflow, and rewrites its `verify` bash node's script
// to the current `reviewFixVerifyScript` value when the existing script
// matches one of the known-replaceable old versions (original no-op
// `git rev-parse HEAD` or the buggy interim `git add -A` variant). Any
// other script value is treated as a user customization and left alone.
// No-ops when the config file is missing or the workflow is absent.
//
// Operates on the hujson AST and mutates only the script literal in place,
// so the user's surrounding comments, key ordering, and formatting survive.
func patchReviewFixVerifyScript(ctx context.Context, c *Ctx) error {
	_, err := patchReviewFixVerifyScriptReport(ctx, c)
	return err
}

// patchReviewFixVerifyScriptReport is the (bool, error) variant of
// patchReviewFixVerifyScript used by RestoreBuiltinWorkflows to surface
// patched-but-not-added workflows to the FE. The bool is true iff the
// patcher wrote to disk.
func patchReviewFixVerifyScriptReport(_ context.Context, c *Ctx) (bool, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return false, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return false, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	replaceable := map[string]struct{}{
		reviewFixVerifyScriptOld:         {},
		reviewFixVerifyScriptBuggyAddAll: {},
	}
	patched := false
	forEachReviewFixLoopBodyChild(rootObj, func(childObj *hujson.Object) {
		id, _ := memberString(childObj, "id")
		if id != "verify" {
			return
		}
		scriptVal := findObjectMember(childObj, "script")
		if scriptVal == nil {
			return
		}
		scriptLit, ok := scriptVal.Value.(hujson.Literal)
		if !ok {
			return
		}
		if _, ok := replaceable[scriptLit.String()]; !ok {
			return
		}
		scriptVal.Value = hujson.String(reviewFixVerifyScript)
		patched = true
	})
	if !patched {
		return false, nil
	}
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return false, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return true, nil
}

// patchReviewFixLoopBodyDeps walks ~/.loop/config.json, finds the
// `review-fix-loop` workflow, and adds explicit `depends_on` to its `fix`
// and `verify` body children (fix→review, verify→fix) when they're absent.
// Only fills in missing deps — never overwrites a user-set value — so a
// customized workflow with deliberate parallel siblings is preserved.
// No-ops when the config file is missing or the workflow is absent.
//
// Operates on the hujson AST and patches each body child individually via
// JSON Patch ops so user comments and key ordering survive.
func patchReviewFixLoopBodyDeps(ctx context.Context, c *Ctx) error {
	_, err := patchReviewFixLoopBodyDepsReport(ctx, c)
	return err
}

// patchReviewFixLoopBodyDepsReport is the (bool, error) variant used by
// RestoreBuiltinWorkflows. The bool is true iff the patcher wrote to disk.
//
// Patches in two cases:
//   - depends_on is absent → add it
//   - depends_on is null or an empty array → replace it
//
// Leaves the field alone when it's any non-empty array (treated as a
// deliberate user customization) so a workflow with intentional parallel
// siblings survives. Patches are applied via v.Patch (RFC 6902) rather than
// raw AST mutation so the user's surrounding comments and key ordering
// survive the rewrite.
func patchReviewFixLoopBodyDepsReport(_ context.Context, c *Ctx) (bool, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return false, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return false, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	wantDeps := map[string]string{"fix": "review", "verify": "fix"}
	type pendingOp struct {
		pointer string // JSON Pointer to the body child object
		op      string // "add" (key absent) or "replace" (key present but value unusable)
		dep     string // the dependency id to write
	}
	var pending []pendingOp
	forEachReviewFixLoopBodyChildWithPath(rootObj, func(childObj *hujson.Object, pointer string) {
		id, _ := memberString(childObj, "id")
		dep, want := wantDeps[id]
		if !want {
			return
		}
		existing := findObjectMember(childObj, "depends_on")
		if existing == nil {
			pending = append(pending, pendingOp{pointer: pointer, op: "add", dep: dep})
			return
		}
		// Only patch null or empty array. A non-empty array — even with a
		// stale id — is treated as user customization. Strings, objects,
		// numbers are pathological shapes the user wrote on purpose; leave
		// them alone to avoid silently rewriting non-canonical configs.
		if isNullLiteral(existing) {
			pending = append(pending, pendingOp{pointer: pointer, op: "replace", dep: dep})
			return
		}
		if arr, ok := existing.Value.(*hujson.Array); ok && len(arr.Elements) == 0 {
			pending = append(pending, pendingOp{pointer: pointer, op: "replace", dep: dep})
			return
		}
	})
	if len(pending) == 0 {
		return false, nil
	}

	// The patch is built deterministically from a fixed set of `op`s
	// ("add"/"replace"), pointers we just walked in the AST, and a string
	// dep that json.Marshal cannot fail on. A v.Patch error here would
	// represent a programmer mistake, not a runtime condition — discard.
	var ops []string
	for _, p := range pending {
		b, _ := json.Marshal([]string{p.dep})
		ops = append(ops, fmt.Sprintf(`{"op":%q,"path":"%s/depends_on","value":%s}`, p.op, p.pointer, b))
	}
	patch := "[" + strings.Join(ops, ",") + "]"
	_ = v.Patch([]byte(patch))
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return false, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return true, nil
}

// patchReviewLoopEnvAndPRInput walks ~/.loop/config.json and upgrades the
// seeded review-loop / review-fix-loop workflows to the env-based review
// command: it rewrites each `review` body child's script from an earlier
// seeded form (reviewRunScriptOld, reviewRunScriptSpaced) to `reviewRunScript`
// (only when the script is unmodified) and adds the `pr` input when absent.
// Never touches a user-customized review script. No-ops when the config file
// is missing or the workflows are absent.
func patchReviewLoopEnvAndPRInput(ctx context.Context, c *Ctx) error {
	_, err := patchReviewLoopEnvAndPRInputReport(ctx, c)
	return err
}

// patchReviewLoopEnvAndPRInputReport is the ([]patchedNames, error) variant
// used by RestoreBuiltinWorkflows. Patches are applied via v.Patch (RFC 6902)
// so the user's surrounding comments and key ordering survive.
func patchReviewLoopEnvAndPRInputReport(_ context.Context, c *Ctx) ([]string, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return nil, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}
	wfsVal := findObjectMember(rootObj, "workflows")
	if wfsVal == nil {
		return nil, nil
	}
	wfsArr, ok := wfsVal.Value.(*hujson.Array)
	if !ok {
		return nil, nil
	}

	var ops []jsonPatchOp
	patchedSet := map[string]struct{}{}
	for i := range wfsArr.Elements {
		wfObj, ok := wfsArr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		name, _ := memberString(wfObj, "name")
		if name != seededReviewLoopName && name != seededReviewFixLoopName {
			continue
		}

		// (1) Upgrade the review node's script when it's the known old form.
		nodesVal := findObjectMember(wfObj, "nodes")
		if nodesArr, ok := arrayValue(nodesVal); ok {
			for j := range nodesArr.Elements {
				nodeObj, ok := nodesArr.Elements[j].Value.(*hujson.Object)
				if !ok {
					continue
				}
				if t, _ := memberString(nodeObj, "type"); t != "loop" {
					continue
				}
				bodyArr, ok := arrayValue(findObjectMember(nodeObj, "body"))
				if !ok {
					continue
				}
				for k := range bodyArr.Elements {
					childObj, ok := bodyArr.Elements[k].Value.(*hujson.Object)
					if !ok {
						continue
					}
					if id, _ := memberString(childObj, "id"); id != "review" {
						continue
					}
					if sc, ok := memberString(childObj, "script"); ok && (sc == reviewRunScriptOld || sc == reviewRunScriptSpaced) {
						ops = append(ops, jsonPatchOp{
							Op:    "replace",
							Path:  fmt.Sprintf("/workflows/%d/nodes/%d/body/%d/script", i, j, k),
							Value: reviewRunScript,
						})
						patchedSet[name] = struct{}{}
					}
				}
			}
		}

		// (2) Add the `pr` input when the workflow declares inputs but lacks it.
		if inputsVal := findObjectMember(wfObj, "inputs"); inputsVal != nil {
			if inputsObj, ok := inputsVal.Value.(*hujson.Object); ok && findObjectMember(inputsObj, "pr") == nil {
				ops = append(ops, jsonPatchOp{
					Op:    "add",
					Path:  fmt.Sprintf("/workflows/%d/inputs/pr", i),
					Value: workflowInputValue{Description: reviewPRInputDesc, Default: ""},
				})
				patchedSet[name] = struct{}{}
			}
		}
	}
	if len(ops) == 0 {
		return nil, nil
	}
	// Marshal the whole RFC 6902 op list at once so every string value
	// (script, description) is JSON-escaped by the encoder — never by hand-
	// rolled string formatting — which keeps the patch injection-safe. The
	// ops hold only strings and a fixed struct, so marshaling cannot fail.
	patch, _ := json.Marshal(ops)
	_ = v.Patch(patch)
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return nil, fmt.Errorf("writing %s: %w", configPath, err)
	}
	var patched []string
	for n := range patchedSet {
		patched = append(patched, n)
	}
	return patched, nil
}

// jsonPatchOp is a single RFC 6902 operation. Building ops as typed values and
// marshaling them (rather than fmt.Sprintf-ing JSON fragments) guarantees every
// string value is properly escaped, so a value containing a quote can't break
// out of the patch document.
type jsonPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// workflowInputValue is the shape of a workflow input definition, used as a
// patch `value` when adding the `pr` input.
type workflowInputValue struct {
	Description string `json:"description"`
	Default     string `json:"default"`
}

// renameNoProxyHosts renames the no_proxy_hosts key to no_proxy in every config
// Loop owns: the global one and the .loop/config.json in each project checkout
// it has a channel for, since a project is the likelier place for the key. The
// rename is done on the AST rather than by rewriting the file, so the entries
// keep their order, their indentation and whatever comments the author wrote
// around them.
//
// When a config carries both spellings the old entries are appended to the new
// list: the two are additive bypass lists, so neither spelling winning outright
// would match what the author asked for. A no-op when the file is missing, when
// the old key is absent, or when either key holds something that is not an
// array.
func renameNoProxyHosts(_ context.Context, c *Ctx) error {
	return eachConfig(c, renameNoProxyHostsAt)
}

// eachConfig runs fn on every config file Loop owns: the global one, then
// one per project checkout it has a channel for. A project's is reached
// through c.ProjectSys, which keeps it, and the temp file beside it, in the
// project: the agent may write the project's .loop. One that a symlink
// leads out of the project isn't Loop's to migrate, and is skipped, as is
// one that isn't a readable JSON object: failing on it would keep the
// daemon from starting over a file the agent can write.
func eachConfig(c *Ctx, fn func(sys System, configPath string) error) error {
	if err := fn(c.Sys, filepath.Join(c.LoopDir, "config.json")); err != nil {
		return err
	}
	for _, dir := range c.ProjectDirs {
		sys := c.Sys
		if c.ProjectSys != nil {
			sys = c.ProjectSys(dir)
		}
		path := filepath.Join(dir, ".loop", "config.json")
		if !isObjectConfig(sys, path) {
			continue
		}
		if err := fn(sys, path); err != nil && !osutil.IsEscape(err) {
			return err
		}
	}
	return nil
}

// isObjectConfig reports whether configPath reads, through sys, as an
// HJSON object.
func isObjectConfig(sys System, configPath string) bool {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return false
	}
	_, ok := v.Value.(*hujson.Object)
	return ok
}

func renameNoProxyHostsAt(sys System, configPath string) error {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	// A key given twice is renamed, then joined, like any other pair.
	changed := false
	for legacy := objectMemberIndex(rootObj, "no_proxy_hosts"); legacy >= 0; legacy = objectMemberIndex(rootObj, "no_proxy_hosts") {
		if current := findObjectMember(rootObj, "no_proxy"); current != nil {
			from, fromOK := arrayValue(&rootObj.Members[legacy].Value)
			into, intoOK := arrayValue(current)
			if !fromOK || !intoOK {
				break
			}
			into.Elements = append(into.Elements, from.Elements...)
			rootObj.Members = slices.Delete(rootObj.Members, legacy, legacy+1)
		} else {
			rootObj.Members[legacy].Name.Value = hujson.String("no_proxy")
		}
		changed = true
	}
	if !changed {
		return nil
	}

	if err := atomicWriteConfig(sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// legacyProxyKeys are the top-level keys moveProxiesIntoBlock folds into the
// proxies block.
var legacyProxyKeys = []string{"http_proxy", "https_proxy", "no_proxy"}

func moveProxiesIntoBlock(_ context.Context, c *Ctx) error {
	return eachConfig(c, moveProxiesIntoBlockAt)
}

// moveProxiesIntoBlockAt moves the legacy top-level proxy keys into a proxies
// object, in file order and with their comments. A new block takes the place
// of the first key moved. When the block already names a key, its value wins,
// except no_proxy lists, which are joined as the old rename did. A proxies
// member that is not an object is left alone, file untouched.
func moveProxiesIntoBlockAt(sys System, configPath string) error {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	first := slices.IndexFunc(rootObj.Members, func(m hujson.ObjectMember) bool {
		return slices.ContainsFunc(legacyProxyKeys, func(k string) bool { return memberNamed(m, k) })
	})
	if first < 0 {
		return nil
	}
	block := findObjectMember(rootObj, "proxies")
	if block != nil {
		if _, ok := block.Value.(*hujson.Object); !ok {
			return nil
		}
	}

	// The members' own whitespace sits one level too shallow once they move
	// into the block, so each line is indented by the root's own indent.
	indent := ""
	before := string(rootObj.Members[first].Name.BeforeExtra)
	if i := strings.LastIndex(before, "\n"); i >= 0 {
		indent = before[i+1:]
	}
	var moved []hujson.ObjectMember
	rootObj.Members = slices.DeleteFunc(rootObj.Members, func(m hujson.ObjectMember) bool {
		if !slices.ContainsFunc(legacyProxyKeys, func(k string) bool { return memberNamed(m, k) }) {
			return false
		}
		indentExtras(&m.Name, indent)
		indentExtras(&m.Value, indent)
		moved = append(moved, m)
		return true
	})

	if block == nil {
		last := &moved[len(moved)-1].Value
		if strings.TrimSpace(string(last.AfterExtra)) == "" {
			last.AfterExtra = nil // no trailing comma inside the new block
		}
		newBefore, closing := hujson.Extra(before), hujson.Extra(nil)
		if strings.Contains(before, "\n") {
			newBefore = hujson.Extra("\n" + indent)
			closing = hujson.Extra("\n" + indent)
		}
		member := hujson.ObjectMember{
			Name: hujson.Value{BeforeExtra: newBefore, Value: hujson.String("proxies")},
			Value: hujson.Value{
				BeforeExtra: hujson.Extra(" "),
				Value:       &hujson.Object{Members: moved, AfterExtra: closing},
			},
		}
		rootObj.Members = slices.Insert(rootObj.Members, first, member)
	} else {
		// The members moved out of the root shifted the block's slot, so it
		// is found again rather than read through the old pointer.
		obj := findObjectMember(rootObj, "proxies").Value.(*hujson.Object)
		for _, m := range moved {
			name := m.Name.Value.(hujson.Literal).String()
			existing := findObjectMember(obj, name)
			switch {
			case existing == nil:
				obj.Members = append(obj.Members, m)
			case name == "no_proxy":
				from, fromOK := arrayValue(&m.Value)
				into, intoOK := arrayValue(existing)
				if fromOK && intoOK {
					into.Elements = append(into.Elements, from.Elements...)
				}
			}
		}
	}

	if err := atomicWriteConfig(sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// devChannelsKey is the removed setting dropDevChannelsKey cleans out.
const devChannelsKey = "claude_dangerously_load_development_channels"

func dropDevChannelsKey(_ context.Context, c *Ctx) error {
	return eachConfig(c, dropDevChannelsKeyAt)
}

// dropDevChannelsKeyAt removes devChannelsKey from the top level of a config,
// with the comment on its line, and the comment lines that name it, as the
// example config's commented-out copy does. The comments above the key stay.
// The file is untouched when there is nothing to drop.
func dropDevChannelsKeyAt(sys System, configPath string) error {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	changed := false
	for i := objectMemberIndex(rootObj, devChannelsKey); i >= 0; i = objectMemberIndex(rootObj, devChannelsKey) {
		deleteMember(rootObj, i)
		changed = true
	}

	extras := []*hujson.Extra{&rootObj.AfterExtra}
	for i := range rootObj.Members {
		extras = append(extras, &rootObj.Members[i].Name.BeforeExtra)
	}
	for _, e := range extras {
		if dropCommentLinesNaming(e, devChannelsKey) {
			changed = true
		}
	}

	if !changed {
		return nil
	}
	if err := atomicWriteConfig(sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// deleteMember removes the member at i from obj with the comment on its
// line. The comments above it stay.
func deleteMember(obj *hujson.Object, i int) {
	// The key's leading extra loses the indent of its own line; what
	// follows it loses the rest of that line, the key's comment.
	head := string(obj.Members[i].Name.BeforeExtra)
	if j := strings.LastIndex(head, "\n"); j >= 0 {
		head = head[:j]
	} else {
		head = ""
	}
	next := &obj.AfterExtra
	if i+1 < len(obj.Members) {
		next = &obj.Members[i+1].Name.BeforeExtra
	} else if i > 0 {
		prev := &obj.Members[i-1].Value
		if strings.TrimSpace(string(prev.AfterExtra)) == "" {
			prev.AfterExtra = nil // no trailing comma on the new last member
		}
	}
	tail := string(*next)
	if j := strings.Index(tail, "\n"); j >= 0 {
		tail = tail[j:]
	}
	*next = hujson.Extra(head + tail)
	obj.Members = slices.Delete(obj.Members, i, i+1)
}

// dropCommentLinesNaming removes from e the // comment lines that name key as
// a quoted string, and reports whether it removed any. The text before e's
// first line break is left alone: it sits on the line of the member before.
func dropCommentLinesNaming(e *hujson.Extra, key string) bool {
	lines := strings.Split(string(*e), "\n")
	kept := []string{lines[0]}
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") && strings.Contains(trimmed, `"`+key+`"`) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == len(lines) {
		return false
	}
	*e = hujson.Extra(strings.Join(kept, "\n"))
	return true
}

// memberNamed reports whether m's name is the string literal name.
func memberNamed(m hujson.ObjectMember, name string) bool {
	lit, ok := m.Name.Value.(hujson.Literal)
	return ok && lit.String() == name
}

// indentExtras adds indent after every line break in v's comments and
// whitespace, and in those of its elements when v is an array (the proxy
// keys hold strings and string lists). Nil extras stay nil: a nil AfterExtra
// on a last member is what tells Pack not to emit a trailing comma.
func indentExtras(v *hujson.Value, indent string) {
	v.BeforeExtra = indentExtra(v.BeforeExtra, indent)
	v.AfterExtra = indentExtra(v.AfterExtra, indent)
	if arr, ok := v.Value.(*hujson.Array); ok {
		for i := range arr.Elements {
			indentExtras(&arr.Elements[i], indent)
		}
		arr.AfterExtra = indentExtra(arr.AfterExtra, indent)
	}
}

func indentExtra(e hujson.Extra, indent string) hujson.Extra {
	if e == nil {
		return nil
	}
	return hujson.Extra(strings.ReplaceAll(string(e), "\n", "\n"+indent))
}

// objectMemberIndex returns the index of the named member, or -1.
// findObjectMember answers with the value; renaming or removing a member needs
// its position instead.
func objectMemberIndex(obj *hujson.Object, name string) int {
	return slices.IndexFunc(obj.Members, func(m hujson.ObjectMember) bool {
		lit, ok := m.Name.Value.(hujson.Literal)
		return ok && lit.String() == name
	})
}

// arrayValue returns v's underlying hujson.Array when v is non-nil and holds
// an array. A small guard used by the review-loop patcher's node/body walk.
func arrayValue(v *hujson.Value) (*hujson.Array, bool) {
	if v == nil {
		return nil, false
	}
	arr, ok := v.Value.(*hujson.Array)
	return arr, ok
}

// isNullLiteral reports whether v holds a JSON null literal. Used by the
// depends_on patcher to recognize `"depends_on": null` as "missing" so it
// gets replaced with the canonical [dep] array. Caller must pass non-nil.
func isNullLiteral(v *hujson.Value) bool {
	lit, ok := v.Value.(hujson.Literal)
	if !ok {
		return false
	}
	return lit.Kind() == 'n'
}

// reviewRunScriptNoVerify is the current review-node bash: channel-id /
// api-url come from the container's injected env (LOOP_CHANNEL_ID /
// LOOP_API_URL), an optional `pr` input reviews a specific PR (blank = the
// channel's already-loaded review), and --no-verify leaves the verification
// step to the loop's final check node (reviewCheckScript). The patchers
// upgrade the earlier forms: reviewRunScriptOld, from before the env,
// reviewRunScriptSpaced, from before the colon paths, and reviewRunScript,
// from before the final check.
const (
	reviewRunScriptNoVerify = "loop review:run --pr {{.Inputs.pr}} --wait --no-verify"
	reviewRunScript         = "loop review:run --pr {{.Inputs.pr}} --wait"
	reviewRunScriptSpaced   = "loop review run --pr {{.Inputs.pr}} --wait"
	reviewRunScriptOld      = "loop review run --channel-id {{.ChannelID}} --api-url $API_URL --wait"
	reviewPRInputDesc       = "PR number or URL to review (blank = the channel's already-loaded review)."
)

// reviewBashBodyChild is the bash node every seeded review loop pins as its
// first body child. The loop body parser keys off `id == "review"` to
// populate runCtx.Review with the CLI's JSON output (see
// internal/workflow/dag.go reviewBodyNodeID).
func reviewBashBodyChild() map[string]any {
	return map[string]any{
		"id":     "review",
		"type":   "bash",
		"script": reviewRunScriptNoVerify,
	}
}

// reviewCheckScript is the seeded review loops' last node: once the loop is
// done, the verification step checks the comments it left.
const reviewCheckScript = "loop review:verify --wait"

// reviewCheckNode is the seeded review loops' final node, running
// reviewCheckScript after the loop.
func reviewCheckNode() map[string]any {
	return map[string]any{
		"id":         "check",
		"type":       "bash",
		"script":     reviewCheckScript,
		"depends_on": []any{"loop"},
	}
}

// builtinLoopDef builds the outer shape (name, description, inputs, the loop
// node with same-IDs stop-condition, then the final check node) shared by
// both seeded review workflows. The body children differ between the two —
// see callers.
func builtinLoopDef(name, description, inputDesc string, body []any) map[string]any {
	return map[string]any{
		"name":        name,
		"description": description,
		"inputs": map[string]any{
			"max_iterations": map[string]any{
				"description": inputDesc,
				"default":     "1",
			},
			"pr": map[string]any{
				"description": reviewPRInputDesc,
				"default":     "",
			},
		},
		"nodes": []any{
			map[string]any{
				"id":        "loop",
				"type":      "loop",
				"condition": "{{ or .Review.NoComments .Review.SameAsPrev }}",
				"body":      body,
			},
			reviewCheckNode(),
		},
	}
}

// builtinReviewLoopDef is the JSON-shaped definition of the review-only loop.
// Each iteration runs `loop review:run --wait` inside the agent container,
// and the daemon folds the run's reworded repeats of earlier comments before
// the run is done (its dedup pass after every run); the workflow stops when
// the iteration produces zero comments OR leaves the same comment-id set as
// the previous iteration. With max_iterations=1 the behavior matches
// today's single-shot Review button.
func builtinReviewLoopDef() map[string]any {
	return builtinLoopDef(
		seededReviewLoopName,
		"Run review N times in a row, deduping comments across iterations.",
		"Number of review passes (1-10).",
		[]any{reviewBashBodyChild()},
	)
}

// reviewDedupScript is the script of the final dedup node the seeded
// review-loop once had (see patchReviewLoopDropDedupNode).
const reviewDedupScript = "loop review dedup"

// seededReviewLoopNode reports whether node is the seeded review-loop's loop
// node: id and type "loop", its body the single review child running
// reviewRunScript, or reviewRunScriptSpaced on an install that hasn't yet
// had the colon-path patch.
func seededReviewLoopNode(node hujson.Value) bool {
	loopObj, ok := node.Value.(*hujson.Object)
	if !ok {
		return false
	}
	if id, _ := memberString(loopObj, "id"); id != "loop" {
		return false
	}
	if t, _ := memberString(loopObj, "type"); t != "loop" {
		return false
	}
	bodyArr, ok := arrayValue(findObjectMember(loopObj, "body"))
	if !ok || len(bodyArr.Elements) != 1 {
		return false
	}
	childObj, ok := bodyArr.Elements[0].Value.(*hujson.Object)
	if !ok {
		return false
	}
	id, _ := memberString(childObj, "id")
	script, _ := memberString(childObj, "script")
	return id == "review" && (script == reviewRunScript || script == reviewRunScriptSpaced)
}

// patchReviewLoopDropDedupNode drops the review-loop's final dedup node
// when the workflow is still as seeded: the loop node,
// then that node. The daemon now runs the pass after every review run.
// Any other shape is the user's and is left alone, as is a missing config
// or workflow.
func patchReviewLoopDropDedupNode(ctx context.Context, c *Ctx) error {
	_, err := patchReviewLoopDropDedupNodeReport(ctx, c)
	return err
}

// patchReviewLoopDropDedupNodeReport is the (bool, error) variant used by
// RestoreBuiltinWorkflows. The bool is true iff the patcher wrote to disk.
func patchReviewLoopDropDedupNodeReport(_ context.Context, c *Ctx) (bool, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return false, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return false, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}
	wfsArr, ok := arrayValue(findObjectMember(rootObj, "workflows"))
	if !ok {
		return false, nil
	}
	var ops []jsonPatchOp
	for i := range wfsArr.Elements {
		wfObj, ok := wfsArr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		if name, _ := memberString(wfObj, "name"); name != seededReviewLoopName || !seededReviewLoopFinalDedupShape(wfObj) {
			continue
		}
		ops = append(ops, jsonPatchOp{Op: "remove", Path: fmt.Sprintf("/workflows/%d/nodes/1", i)})
	}
	if len(ops) == 0 {
		return false, nil
	}
	// The ops hold only fixed values, so marshaling cannot fail, and the
	// pointers were just walked in the AST, so the patch applies.
	patch, _ := json.Marshal(ops)
	_ = v.Patch(patch)
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return false, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return true, nil
}

// seededReviewLoopFinalDedupShape reports whether wfObj's nodes are the
// seeded review-loop's with the final dedup node: the seeded loop node,
// then the dedup node running reviewDedupScript.
func seededReviewLoopFinalDedupShape(wfObj *hujson.Object) bool {
	nodesArr, ok := arrayValue(findObjectMember(wfObj, "nodes"))
	if !ok || len(nodesArr.Elements) != 2 {
		return false
	}
	dedupObj, ok := nodesArr.Elements[1].Value.(*hujson.Object)
	if !ok {
		return false
	}
	id, _ := memberString(dedupObj, "id")
	script, _ := memberString(dedupObj, "script")
	return id == "dedup" && script == reviewDedupScript && seededReviewLoopNode(nodesArr.Elements[0])
}

// patchReviewLoopFinalCheck moves the verification step of the seeded review
// loops to their end: each iteration's `loop review:run` gets --no-verify
// and a final check node runs `loop review:verify` once the loop is done.
// It applies to review-loop and review-fix-loop while their only node is the
// loop and its first body child still runs reviewRunScript; any other shape
// is the user's and is left alone, as is a missing config or workflow.
func patchReviewLoopFinalCheck(ctx context.Context, c *Ctx) error {
	_, err := patchReviewLoopFinalCheckReport(ctx, c)
	return err
}

// patchReviewLoopFinalCheckReport is the variant used by
// RestoreBuiltinWorkflows: it returns the names of the workflows it patched.
func patchReviewLoopFinalCheckReport(_ context.Context, c *Ctx) ([]string, error) {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return nil, err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return nil, fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}
	wfsArr, ok := arrayValue(findObjectMember(rootObj, "workflows"))
	if !ok {
		return nil, nil
	}
	var ops []jsonPatchOp
	var patched []string
	for i := range wfsArr.Elements {
		wfObj, ok := wfsArr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		name, _ := memberString(wfObj, "name")
		if (name != seededReviewLoopName && name != seededReviewFixLoopName) || !seededReviewLoopWithoutCheck(wfObj) {
			continue
		}
		ops = append(ops,
			jsonPatchOp{Op: "replace", Path: fmt.Sprintf("/workflows/%d/nodes/0/body/0/script", i), Value: reviewRunScriptNoVerify},
			jsonPatchOp{Op: "add", Path: fmt.Sprintf("/workflows/%d/nodes/-", i), Value: reviewCheckNode()},
		)
		patched = append(patched, name)
	}
	if len(ops) == 0 {
		return nil, nil
	}
	// The ops hold only fixed values, so marshaling cannot fail, and the
	// pointers were just walked in the AST, so the patch applies.
	patch, _ := json.Marshal(ops)
	_ = v.Patch(patch)
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return nil, fmt.Errorf("writing %s: %w", configPath, err)
	}
	return patched, nil
}

// seededReviewLoopWithoutCheck reports whether wfObj's nodes are a seeded
// review loop's from before the final check: one node, the loop, whose
// first body child is the review node running reviewRunScript.
func seededReviewLoopWithoutCheck(wfObj *hujson.Object) bool {
	nodesArr, ok := arrayValue(findObjectMember(wfObj, "nodes"))
	if !ok || len(nodesArr.Elements) != 1 {
		return false
	}
	loopObj, ok := nodesArr.Elements[0].Value.(*hujson.Object)
	if !ok {
		return false
	}
	if id, _ := memberString(loopObj, "id"); id != "loop" {
		return false
	}
	bodyArr, ok := arrayValue(findObjectMember(loopObj, "body"))
	if !ok || len(bodyArr.Elements) == 0 {
		return false
	}
	childObj, ok := bodyArr.Elements[0].Value.(*hujson.Object)
	if !ok {
		return false
	}
	id, _ := memberString(childObj, "id")
	script, _ := memberString(childObj, "script")
	return id == "review" && script == reviewRunScript
}

// builtinReviewFixLoopDef defines the review → fix → verify loop. Same stop
// condition as the review-only variant; adds two body children gated on
// `not .Review.NoComments` so the fix prompt and verification only run when
// the latest review surfaced findings.
func builtinReviewFixLoopDef() map[string]any {
	return builtinLoopDef(
		seededReviewFixLoopName,
		"Iterate review → fix → re-review until clean or max_iterations.",
		"Maximum review/fix iterations (1-10).",
		[]any{
			reviewBashBodyChild(),
			map[string]any{
				"id":         "fix",
				"type":       "prompt",
				"when":       reviewFixWhenExpr,
				"prompt":     "Fix the following review comments and commit your changes:\n\n{{.Review.CommentsJSON}}",
				"depends_on": []any{"review"},
			},
			map[string]any{
				"id":         "verify",
				"type":       "bash",
				"when":       reviewFixWhenExpr,
				"script":     reviewFixVerifyScript,
				"depends_on": []any{"fix"},
			},
		},
	)
}

// atomicWriteConfig writes data to a sibling temp file and renames it over
// path so the swap is durable against SIGKILL / OOM / power loss. The plain
// WriteFile opens with O_TRUNC, which leaves the user's config.json empty if
// the daemon dies between the truncate and the bytes landing — a rare-but-
// observed failure mode on memory-pressured machines, and irreversible since
// fsmigrate is the only piece that knows the canonical content.
func atomicWriteConfig(sys System, path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := sys.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := sys.Rename(tmp, path); err != nil {
		// Best-effort cleanup of the orphaned tmp file so a successful
		// retry doesn't trip over it. Ignore the Remove error: if the
		// rename failed because the source is gone, the cleanup will
		// also fail and there's nothing useful to do with the result.
		_ = sys.Remove(tmp)
		return err
	}
	return nil
}

// loadConfigHJSON reads ~/.loop/config.json and parses it via hujson so the
// returned AST retains every comment and key ordering from the source. A
// missing file returns (nil, path, nil) so callers can treat it as a no-op
// — the caller usually short-circuits with `if v == nil { return ..., err }`.
func loadConfigHJSON(c *Ctx) (*hujson.Value, string, error) {
	configPath := filepath.Join(c.LoopDir, "config.json")
	v, err := loadHJSONAt(c.Sys, configPath)
	return v, configPath, err
}

// loadHJSONAt is loadConfigHJSON for a config that is not the global one —
// a project's .loop/config.json. Same contract: a missing file is (nil, nil).
func loadHJSONAt(sys System, configPath string) (*hujson.Value, error) {
	data, err := sys.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", configPath, err)
	}
	v, err := hujson.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", configPath, err)
	}
	return &v, nil
}

// findObjectMember returns a pointer to the named member's Value, or nil if
// no such member exists. Pointer return lets callers mutate the value in
// place (e.g. swap a script literal) without rebuilding the parent object.
func findObjectMember(obj *hujson.Object, name string) *hujson.Value {
	for i := range obj.Members {
		nameLit, ok := obj.Members[i].Name.Value.(hujson.Literal)
		if !ok {
			continue
		}
		if nameLit.String() == name {
			return &obj.Members[i].Value
		}
	}
	return nil
}

// memberString returns the string value of the named member when it is
// present and is a JSON string literal. Anything else (missing, non-string,
// nested object) returns "", false so the caller's `if` chain keeps walking.
func memberString(obj *hujson.Object, name string) (string, bool) {
	v := findObjectMember(obj, name)
	if v == nil {
		return "", false
	}
	lit, ok := v.Value.(hujson.Literal)
	if !ok || lit.Kind() != '"' {
		return "", false
	}
	return lit.String(), true
}

// arrayMemberStringValues returns the set of string values found under
// memberKey across each object element of rootObj[arrayKey]. Used to dedupe
// seeded entries by name: if the user already has a workflow / shortcut with
// the same name, we leave it alone.
func arrayMemberStringValues(rootObj *hujson.Object, arrayKey, memberKey string) map[string]struct{} {
	out := map[string]struct{}{}
	arrVal := findObjectMember(rootObj, arrayKey)
	if arrVal == nil {
		return out
	}
	arr, ok := arrVal.Value.(*hujson.Array)
	if !ok {
		return out
	}
	for i := range arr.Elements {
		elemObj, ok := arr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		if s, present := memberString(elemObj, memberKey); present {
			out[s] = struct{}{}
		}
	}
	return out
}

// appendOrCreateArrayMember appends item to the array at rootObj[key], or
// creates a new array with item as its only element when the key is absent.
// Implemented via hujson.Value.Patch (RFC 6902) so the user's surrounding
// comments and key ordering survive the rewrite — round-tripping through
// json.Unmarshal would strip both.
func appendOrCreateArrayMember(v *hujson.Value, key string, item map[string]any) error {
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("expected JSON object at top level")
	}
	itemBytes, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("marshaling item: %w", err)
	}
	pointer := jsonPointerEscape(key)
	var ops string
	existing := findObjectMember(rootObj, key)
	switch {
	case existing == nil:
		ops = fmt.Sprintf(`[{"op":"add","path":"/%s","value":[%s]}]`, pointer, itemBytes)
	case isArrayValue(existing):
		ops = fmt.Sprintf(`[{"op":"add","path":"/%s/-","value":%s}]`, pointer, itemBytes)
	default:
		// User-edited config has a non-array (null, object, scalar) at this
		// key. Patching `/key/-` would emit RFC6902 "path not an array" and
		// surface as a HTTP 500 to the FE. Refuse explicitly so the
		// Restore-built-ins handler returns a clear 4xx-shaped error instead.
		return fmt.Errorf("cannot append %q: existing value is not a JSON array", key)
	}
	return v.Patch([]byte(ops))
}

// isArrayValue reports whether the hujson value is an array. Used by
// appendOrCreateArrayMember to refuse patching when the user clobbered a
// canonical array key with null/object/scalar.
func isArrayValue(v *hujson.Value) bool {
	if v == nil {
		return false
	}
	_, ok := v.Value.(*hujson.Array)
	return ok
}

// jsonPointerEscape encodes a JSON Pointer reference token per RFC 6901
// section 4 ("~" → "~0", "/" → "~1"). Our keys are simple identifiers but
// kept defensive — a stray "/" in a future key would silently produce a
// malformed path otherwise.
func jsonPointerEscape(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	return s
}

// forEachReviewFixLoopBodyChild walks rootObj.workflows looking for the
// review-fix-loop workflow, then for each top-level loop node within it
// invokes fn on every object-typed body child. Non-object entries at any
// level are skipped silently so a malformed user config can't panic the
// migration.
func forEachReviewFixLoopBodyChild(rootObj *hujson.Object, fn func(*hujson.Object)) {
	forEachReviewFixLoopBodyChildWithPath(rootObj, func(childObj *hujson.Object, _ string) {
		fn(childObj)
	})
}

// forEachReviewFixLoopBodyChildWithPath is like forEachReviewFixLoopBodyChild
// but also passes the JSON Pointer (RFC 6901) path to the child object. Used
// by patchers that need to apply RFC 6902 Patch operations rather than
// mutating the AST in place. The path starts with `/workflows/<i>/...`.
func forEachReviewFixLoopBodyChildWithPath(rootObj *hujson.Object, fn func(*hujson.Object, string)) {
	wfsVal := findObjectMember(rootObj, "workflows")
	if wfsVal == nil {
		return
	}
	wfsArr, ok := wfsVal.Value.(*hujson.Array)
	if !ok {
		return
	}
	for i := range wfsArr.Elements {
		wfObj, ok := wfsArr.Elements[i].Value.(*hujson.Object)
		if !ok {
			continue
		}
		if name, _ := memberString(wfObj, "name"); name != seededReviewFixLoopName {
			continue
		}
		nodesVal := findObjectMember(wfObj, "nodes")
		if nodesVal == nil {
			continue
		}
		nodesArr, ok := nodesVal.Value.(*hujson.Array)
		if !ok {
			continue
		}
		for j := range nodesArr.Elements {
			nodeObj, ok := nodesArr.Elements[j].Value.(*hujson.Object)
			if !ok {
				continue
			}
			if t, _ := memberString(nodeObj, "type"); t != "loop" {
				continue
			}
			bodyVal := findObjectMember(nodeObj, "body")
			if bodyVal == nil {
				continue
			}
			bodyArr, ok := bodyVal.Value.(*hujson.Array)
			if !ok {
				continue
			}
			for k := range bodyArr.Elements {
				childObj, ok := bodyArr.Elements[k].Value.(*hujson.Object)
				if !ok {
					continue
				}
				path := fmt.Sprintf("/workflows/%d/nodes/%d/body/%d", i, j, k)
				fn(childObj, path)
			}
		}
	}
}

func renameCIBlock(_ context.Context, c *Ctx) error {
	if err := eachConfig(c, renameCIBlockAt); err != nil {
		return err
	}
	if c.RenameTrustedField == nil {
		return nil
	}
	return c.RenameTrustedField("ci", "pr")
}

// commentedCIKey matches a comment line that starts a commented-out ci
// block, as the example config has.
var commentedCIKey = regexp.MustCompile(`(?m)^(\s*//\s*)"ci"(\s*:)`)

// renameCIBlockAt renames the top-level ci key of a config to pr, and the
// commented-out copy the example config has. A config that sets pr already
// keeps it and loses ci. The file is untouched when there is nothing to
// rename.
func renameCIBlockAt(sys System, configPath string) error {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	changed := false
	for i := objectMemberIndex(rootObj, "ci"); i >= 0; i = objectMemberIndex(rootObj, "ci") {
		if findObjectMember(rootObj, "pr") != nil {
			deleteMember(rootObj, i)
		} else {
			rootObj.Members[i].Name.Value = hujson.String("pr")
		}
		changed = true
	}

	extras := []*hujson.Extra{&rootObj.AfterExtra}
	for i := range rootObj.Members {
		extras = append(extras, &rootObj.Members[i].Name.BeforeExtra)
	}
	for _, e := range extras {
		if renamed := commentedCIKey.ReplaceAll(*e, []byte(`$1"pr"$2`)); !bytes.Equal(renamed, *e) {
			*e = renamed
			changed = true
		}
	}

	if !changed {
		return nil
	}
	if err := atomicWriteConfig(sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// movedEditorPrefs are the desktop keys moveEditorPrefs moves to editor.
var movedEditorPrefs = []string{"auto_save_on_blur", "preview_tabs"}

// moveEditorPrefs moves movedEditorPrefs from the desktop block of the
// global config, the only one with a desktop block, to its editor block.
func moveEditorPrefs(_ context.Context, c *Ctx) error {
	v, configPath, err := loadConfigHJSON(c)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}
	if !moveEditorPrefsIn(rootObj) {
		return nil
	}
	if err := atomicWriteConfig(c.Sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// moveEditorPrefsIn moves movedEditorPrefs out of root's desktop object into
// its editor object, created after desktop when there is none, and reports
// whether it moved any. A key editor sets already keeps editor's value; the
// comments above a moved key stay in desktop. A desktop or editor member
// that is not an object is left alone.
func moveEditorPrefsIn(root *hujson.Object) bool {
	di := objectMemberIndex(root, "desktop")
	if di < 0 {
		return false
	}
	desktop, ok := root.Members[di].Value.Value.(*hujson.Object)
	if !ok {
		return false
	}
	editorVal := findObjectMember(root, "editor")
	if editorVal != nil {
		if _, ok := editorVal.Value.(*hujson.Object); !ok {
			return false
		}
	}

	var moved []hujson.ObjectMember
	for i := 0; i < len(desktop.Members); {
		m := desktop.Members[i]
		if !slices.ContainsFunc(movedEditorPrefs, func(k string) bool { return memberNamed(m, k) }) {
			i++
			continue
		}
		before := " "
		if b := string(m.Name.BeforeExtra); strings.Contains(b, "\n") {
			before = b[strings.LastIndex(b, "\n"):]
		}
		m.Name.BeforeExtra = hujson.Extra(before)
		m.Value.AfterExtra = nil
		moved = append(moved, m)
		deleteMember(desktop, i)
	}
	if len(moved) == 0 {
		return false
	}

	if editorVal == nil {
		indent := " "
		if b := string(root.Members[di].Name.BeforeExtra); strings.Contains(b, "\n") {
			indent = b[strings.LastIndex(b, "\n"):]
		}
		closing := hujson.Extra(nil)
		if strings.Contains(indent, "\n") {
			closing = hujson.Extra(indent)
		}
		var members []hujson.ObjectMember
		for _, m := range moved {
			if findObjectMember(&hujson.Object{Members: members}, m.Name.Value.(hujson.Literal).String()) == nil {
				members = append(members, m)
			}
		}
		member := hujson.ObjectMember{
			Name:  hujson.Value{BeforeExtra: hujson.Extra(indent), Value: hujson.String("editor")},
			Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: &hujson.Object{Members: members, AfterExtra: closing}},
		}
		if di == len(root.Members)-1 {
			// The new last member: the trailing comma desktop had, if any,
			// moves with it.
			member.Value.AfterExtra = root.Members[di].Value.AfterExtra
			root.Members[di].Value.AfterExtra = hujson.Extra("")
		}
		root.Members = slices.Insert(root.Members, di+1, member)
		return true
	}

	editor := editorVal.Value.(*hujson.Object)
	for _, m := range moved {
		if findObjectMember(editor, m.Name.Value.(hujson.Literal).String()) != nil {
			continue
		}
		if n := len(editor.Members); n > 0 {
			// A trailing comma on editor's last member stays the last one's.
			last := &editor.Members[n-1].Value
			m.Value.AfterExtra, last.AfterExtra = last.AfterExtra, hujson.Extra("")
		}
		editor.Members = append(editor.Members, m)
	}
	return true
}

func movePRAutoFix(_ context.Context, c *Ctx) error {
	if err := eachConfig(c, movePRAutoFixAt); err != nil {
		return err
	}
	if c.RenameTrustedField == nil {
		return nil
	}
	return c.RenameTrustedField("pr.auto_fix", "pr.events.checks_failed.enabled")
}

// commentedAutoFix matches a commented-out auto_fix line, as the example
// configs have in their commented-out pr block.
var commentedAutoFix = regexp.MustCompile(`(?m)^(\s*//\s*)"auto_fix"(\s*:\s*)(true|false)`)

// movePRAutoFixAt moves pr.auto_fix of a config to
// pr.events.checks_failed.enabled, in its place and with its comments, and
// rewrites the commented-out copy. A config that sets the new key already
// keeps it and loses auto_fix. The file is untouched when there is nothing
// to move.
func movePRAutoFixAt(sys System, configPath string) error {
	v, err := loadHJSONAt(sys, configPath)
	if err != nil || v == nil {
		return err
	}
	rootObj, ok := v.Value.(*hujson.Object)
	if !ok {
		return fmt.Errorf("parsing %s: expected JSON object at top level", configPath)
	}

	changed := false
	if pr, ok := memberObject(rootObj, "pr"); ok {
		changed = moveAutoFixIn(pr)
	}
	for _, e := range valueExtras(v) {
		if moved := commentedAutoFix.ReplaceAll(*e, []byte(`$1"events"$2{"checks_failed": {"enabled": $3}}`)); !bytes.Equal(moved, *e) {
			*e = moved
			changed = true
		}
	}

	if !changed {
		return nil
	}
	if err := atomicWriteConfig(sys, configPath, v.Pack(), 0644); err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}
	return nil
}

// moveAutoFixIn moves the auto_fix members of the pr object pr to
// events.checks_failed.enabled, and reports whether it had any. Without an
// events object the auto_fix member turns into one; with one, the value
// joins it unless it sets checks_failed.enabled already.
func moveAutoFixIn(pr *hujson.Object) bool {
	changed := false
	for i := objectMemberIndex(pr, "auto_fix"); i >= 0; i = objectMemberIndex(pr, "auto_fix") {
		changed = true
		val := pr.Members[i].Value
		events, ok := memberObject(pr, "events")
		if !ok {
			if findObjectMember(pr, "events") != nil {
				deleteMember(pr, i) // events isn't an object: the config is broken there already
				continue
			}
			m := &pr.Members[i]
			m.Name.Value = hujson.String("events")
			m.Value.Value = &hujson.Object{Members: []hujson.ObjectMember{{
				Name: hujson.Value{Value: hujson.String("checks_failed")},
				Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: &hujson.Object{Members: []hujson.ObjectMember{{
					Name:  hujson.Value{Value: hujson.String("enabled")},
					Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: val.Value},
				}}}},
			}}}
			continue
		}
		deleteMember(pr, i)
		failed, ok := memberObject(events, "checks_failed")
		if !ok {
			if findObjectMember(events, "checks_failed") == nil {
				events.Members = append(events.Members, hujson.ObjectMember{
					Name: hujson.Value{BeforeExtra: memberSeparator(events), Value: hujson.String("checks_failed")},
					Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: &hujson.Object{Members: []hujson.ObjectMember{{
						Name:  hujson.Value{Value: hujson.String("enabled")},
						Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: val.Value},
					}}}},
				})
			}
			continue
		}
		if findObjectMember(failed, "enabled") == nil {
			failed.Members = append(failed.Members, hujson.ObjectMember{
				Name:  hujson.Value{BeforeExtra: memberSeparator(failed), Value: hujson.String("enabled")},
				Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: val.Value},
			})
		}
	}
	return changed
}

// memberObject returns obj's member name when it is an object.
func memberObject(obj *hujson.Object, name string) (*hujson.Object, bool) {
	v := findObjectMember(obj, name)
	if v == nil {
		return nil, false
	}
	o, ok := v.Value.(*hujson.Object)
	return o, ok
}

// memberSeparator is the whitespace before a member appended to obj: what
// its last member has before its name, or a space when it has none.
func memberSeparator(obj *hujson.Object) hujson.Extra {
	if n := len(obj.Members); n > 0 {
		if b := string(obj.Members[n-1].Name.BeforeExtra); strings.Contains(b, "\n") {
			return hujson.Extra(b[strings.LastIndex(b, "\n"):])
		}
	}
	return hujson.Extra(" ")
}

// valueExtras returns every comment and whitespace run in v.
func valueExtras(v *hujson.Value) []*hujson.Extra {
	out := []*hujson.Extra{&v.BeforeExtra, &v.AfterExtra}
	switch c := v.Value.(type) {
	case *hujson.Object:
		out = append(out, &c.AfterExtra)
		for i := range c.Members {
			out = append(out, valueExtras(&c.Members[i].Name)...)
			out = append(out, valueExtras(&c.Members[i].Value)...)
		}
	case *hujson.Array:
		out = append(out, &c.AfterExtra)
		for i := range c.Elements {
			out = append(out, valueExtras(&c.Elements[i])...)
		}
	}
	return out
}
