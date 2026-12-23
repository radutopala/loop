package container

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"
)

const (
	// BaseImageName is the local name of the image the agent Dockerfile
	// starts FROM. It's the same whether the image was pulled or built here,
	// so the agent build doesn't depend on a registry.
	BaseImageName = "loop-agent-base:latest"

	// baseHashLabel holds the hash of the base.Dockerfile an image was built
	// from. CI stamps it on the published images too.
	baseHashLabel = "loop.base_hash"

	// basePullStall is how long the pull may go without progress before the
	// base is built locally instead.
	basePullStall = time.Minute
)

// baseImageSystem abstracts the OS calls BaseImage needs.
type baseImageSystem interface {
	ReadFile(name string) ([]byte, error)
}

// BaseImage gets the image the agent image starts FROM.
type BaseImage struct {
	client DockerClient
	sys    baseImageSystem
	dir    string
	source string
	logger *slog.Logger
}

// NewBaseImage creates a BaseImage for the Dockerfiles in containerDir. source
// is the repository the published base is pulled from, without a tag.
func NewBaseImage(client DockerClient, sys baseImageSystem, containerDir, source string, logger *slog.Logger) *BaseImage {
	return &BaseImage{client: client, sys: sys, dir: containerDir, source: source, logger: logger}
}

// Ensure makes BaseImageName match base.Dockerfile. It pulls the image
// published for that file, which also brings in the security updates it was
// republished with. When the pull fails for any reason, it keeps a local image
// that already matches, or else builds one.
//
// An agent Dockerfile that doesn't start FROM the base needs none of this.
func (b *BaseImage) Ensure(ctx context.Context) error {
	agent, err := b.sys.ReadFile(filepath.Join(b.dir, "Dockerfile"))
	if err != nil {
		return fmt.Errorf("reading the agent Dockerfile: %w", err)
	}
	if !dockerfileFromBase(string(agent), BaseImageName) {
		return nil
	}
	base, err := b.sys.ReadFile(filepath.Join(b.dir, "base.Dockerfile"))
	if err != nil {
		return fmt.Errorf("reading the base Dockerfile: %w", err)
	}
	sum := sha256.Sum256(base)
	hash := hex.EncodeToString(sum[:])[:12]

	pullErr := b.pull(ctx, b.source+":df-"+hash)
	if pullErr == nil {
		b.logger.Info("base image: pulled", "source", b.source, "hash", hash)
		return nil
	}
	if ctx.Err() != nil {
		return pullErr
	}
	if labels, err := b.client.ImageInspectLabels(ctx, BaseImageName); err == nil && labels[baseHashLabel] == hash {
		b.logger.Info("base image: pull failed, using the local one", "hash", hash, "reason", pullErr)
		return nil
	}
	b.logger.Warn("base image: pull failed, building it locally", "hash", hash, "reason", pullErr)
	if err := b.client.ImageBuildFileLabels(ctx, b.dir, "base.Dockerfile", BaseImageName, map[string]string{baseHashLabel: hash}); err != nil {
		return fmt.Errorf("base image: %w", err)
	}
	b.logger.Info("base image: built locally", "hash", hash)
	return nil
}

// pull pulls ref and names it BaseImageName, dropping the registry's name.
func (b *BaseImage) pull(ctx context.Context, ref string) error {
	if err := b.client.ImagePull(ctx, ref, basePullStall); err != nil {
		return err
	}
	if err := b.client.ImageTag(ctx, ref, BaseImageName); err != nil {
		return err
	}
	if err := b.client.RemoveImage(ctx, ref); err != nil {
		b.logger.Warn("base image: removing the pulled name failed", "ref", ref, "error", err)
	}
	return nil
}
