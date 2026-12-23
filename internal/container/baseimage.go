package container

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
)

const (
	// BaseImageName is the local name of the image the agent Dockerfile
	// starts FROM. It's the same whether the image was pulled or built here,
	// so the agent build doesn't depend on a registry.
	BaseImageName = "loop-agent-base:latest"

	// ChromeBaseImageName is the local name chrome.Dockerfile starts FROM.
	ChromeBaseImageName = "loop-chrome-base:latest"

	// baseHashLabel holds the hash of the base.Dockerfile an image was built
	// from. CI stamps it on the published images too.
	baseHashLabel = "loop.base_hash"

	// baseVersionLabel holds the loop release in the image.
	baseVersionLabel = "loop.base_version"

	baseDockerfile       = "base.Dockerfile"
	chromeBaseDockerfile = "chrome-base.Dockerfile"

	// basePullStall is how long the pull may go without progress before the
	// base is built locally instead.
	basePullStall = time.Minute
)

// baseImageSystem abstracts the OS calls BaseImage needs.
type baseImageSystem interface {
	ReadFile(name string) ([]byte, error)
}

// ImageVerifier checks that the image with a digest was published by Loop's
// own CI.
type ImageVerifier interface {
	Verify(ctx context.Context, digest string) error
}

// BaseImage gets the image that the agent image, or the browser's, starts FROM.
type BaseImage struct {
	client         DockerClient
	sys            baseImageSystem
	verifier       ImageVerifier
	dir            string
	source         string
	image          string // its local name
	dockerfile     string // the Dockerfile that starts FROM it
	baseDockerfile string // the one it's built from
	version        string // the release whose loop it holds, if known
	// build builds it locally, from the base Dockerfile with that hash.
	build  func(ctx context.Context, hash string) error
	logger *slog.Logger
}

// IsReleaseVersion reports whether v looks like a tagged release rather than a
// local or development build. Only release builds carry a version worth
// comparing against an image label; dev builds would otherwise trigger a
// rebuild on every start.
func IsReleaseVersion(v string) bool {
	return v != "" && v != "dev" && !strings.Contains(v, "-g") && !strings.Contains(v, "-dirty")
}

// NewBaseImage creates a BaseImage for the Dockerfiles in containerDir. source
// is the repository the published base is pulled from, without a tag. The base
// holds the loop release of loopVersion, or the latest one for a development
// build, which has no release of its own.
func NewBaseImage(client DockerClient, sys baseImageSystem, verifier ImageVerifier, containerDir, source, loopVersion string, logger *slog.Logger) *BaseImage {
	version := ""
	if IsReleaseVersion(loopVersion) {
		version = strings.TrimPrefix(loopVersion, "v")
	}
	return &BaseImage{
		client: client, sys: sys, verifier: verifier, dir: containerDir, source: source, logger: logger,
		image: BaseImageName, dockerfile: "Dockerfile", baseDockerfile: baseDockerfile, version: version,
		build: func(ctx context.Context, hash string) error {
			return client.ImageBuildBase(ctx, containerDir, version, map[string]string{baseHashLabel: hash, baseVersionLabel: version})
		},
	}
}

// NewChromeBaseImage creates a BaseImage for the browser image. It has no loop
// in it, so its tag has no version. A local build is always a fresh one, which
// is what brings in the current Chromium.
func NewChromeBaseImage(client DockerClient, sys baseImageSystem, verifier ImageVerifier, containerDir, source string, logger *slog.Logger) *BaseImage {
	return &BaseImage{
		client: client, sys: sys, verifier: verifier, dir: containerDir, source: source, logger: logger,
		image: ChromeBaseImageName, dockerfile: "chrome.Dockerfile", baseDockerfile: chromeBaseDockerfile,
		build: func(ctx context.Context, hash string) error {
			return client.ImageBuildFileFresh(ctx, containerDir, chromeBaseDockerfile, ChromeBaseImageName, map[string]string{baseHashLabel: hash})
		},
	}
}

// Used reports whether the Dockerfile starts FROM the base: an edited one may
// not.
func (b *BaseImage) Used() (bool, error) {
	data, err := b.sys.ReadFile(filepath.Join(b.dir, b.dockerfile))
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", b.dockerfile, err)
	}
	return dockerfileFromBase(string(data), b.image), nil
}

// Ensure makes the local base match its Dockerfile and version. It pulls the
// image published for them, which also brings in the security updates it was
// republished with. When that fails for any reason, its signature included, it
// keeps a local image that already matches, or else builds one.
//
// A Dockerfile that doesn't start FROM the base needs none of this.
func (b *BaseImage) Ensure(ctx context.Context) error {
	used, err := b.Used()
	if err != nil || !used {
		return err
	}
	base, err := b.sys.ReadFile(filepath.Join(b.dir, b.baseDockerfile))
	if err != nil {
		return fmt.Errorf("reading %s: %w", b.baseDockerfile, err)
	}
	sum := sha256.Sum256(base)
	hash := hex.EncodeToString(sum[:])[:12]
	tag := "df-" + hash
	if b.version != "" {
		tag += "-" + b.version
	}
	logger := b.logger.With("image", b.image, "tag", tag)

	pullErr := b.pull(ctx, tag, hash)
	if pullErr == nil {
		logger.Info("base image: pulled", "source", b.source)
		return nil
	}
	if ctx.Err() != nil {
		return pullErr
	}
	if b.localMatches(ctx, hash) {
		logger.Info("base image: pull failed, using the local one", "reason", pullErr)
		return nil
	}
	logger.Warn("base image: pull failed, building it locally", "reason", pullErr)
	if err := b.build(ctx, hash); err != nil {
		return fmt.Errorf("base image: %w", err)
	}
	logger.Info("base image: built locally")
	return nil
}

// localMatches reports whether the local base was made from the Dockerfile
// with that hash and holds the wanted loop. Without a version it never does:
// the local loop, or Chromium, may be an old one by now.
func (b *BaseImage) localMatches(ctx context.Context, hash string) bool {
	if b.version == "" {
		return false
	}
	return b.checkLabels(ctx, b.image, hash) == nil
}

// checkLabels returns an error unless the image was made from the Dockerfile
// with that hash and, if a version is wanted, holds that loop.
func (b *BaseImage) checkLabels(ctx context.Context, image, hash string) error {
	labels, err := b.client.ImageInspectLabels(ctx, image)
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", image, err)
	}
	if labels[baseHashLabel] != hash || (b.version != "" && labels[baseVersionLabel] != b.version) {
		return fmt.Errorf("%s holds another base: Dockerfile %q, loop %q", image, labels[baseHashLabel], labels[baseVersionLabel])
	}
	return nil
}

// pull pulls the image published under tag and names it as the local base,
// dropping the registry's name. It checks the image's signature first, and
// pulls by digest, so the image it gets is the one it checked.
//
// A signed image may still be the wrong one, such as an older release put
// under this tag, so its labels have to match too.
func (b *BaseImage) pull(ctx context.Context, tag, hash string) error {
	digest, err := b.client.ImageDigest(ctx, b.source+":"+tag)
	if err != nil {
		return err
	}
	if err := b.verifier.Verify(ctx, digest); err != nil {
		return fmt.Errorf("checking the signature: %w", err)
	}
	ref := b.source + "@" + digest
	if err := b.client.ImagePull(ctx, ref, basePullStall); err != nil {
		return err
	}
	defer func() {
		if err := b.client.RemoveImage(ctx, ref); err != nil {
			b.logger.Warn("base image: removing the pulled name failed", "ref", ref, "error", err)
		}
	}()
	if err := b.checkLabels(ctx, ref, hash); err != nil {
		return err
	}
	return b.client.ImageTag(ctx, ref, b.image)
}
