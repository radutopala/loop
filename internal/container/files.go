package container

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"

	cerrdefs "github.com/containerd/errdefs"
	containertypes "github.com/docker/docker/api/types/container"
)

// ErrContainerFileMissing reports a path that isn't a regular file in the
// container, or a container that is gone.
var ErrContainerFileMissing = errors.New("no such file in the container")

// ErrContainerFileTooLarge reports a file over the read limit.
var ErrContainerFileTooLarge = errors.New("file too large")

// statContainerFile stats the regular file at path in a container, a
// symlink's target in its place. It returns the path the file is at.
func (c *Client) statContainerFile(ctx context.Context, containerID, path string) (string, containertypes.PathStat, error) {
	st, err := c.api.ContainerStatPath(ctx, containerID, path)
	if err == nil && st.Mode&os.ModeSymlink != 0 && st.LinkTarget != "" {
		path = st.LinkTarget
		st, err = c.api.ContainerStatPath(ctx, containerID, path)
	}
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return "", st, ErrContainerFileMissing
		}
		return "", st, err
	}
	if !st.Mode.IsRegular() {
		return "", st, ErrContainerFileMissing
	}
	return path, st, nil
}

// StatContainerFile returns the size of the regular file at path in a
// container, running or stopped.
func (c *Client) StatContainerFile(ctx context.Context, containerID, path string) (int64, error) {
	_, st, err := c.statContainerFile(ctx, containerID, path)
	return st.Size, err
}

// ReadContainerFile reads the regular file at path in a container, running
// or stopped, failing with ErrContainerFileTooLarge past limit bytes.
func (c *Client) ReadContainerFile(ctx context.Context, containerID, path string, limit int64) ([]byte, error) {
	resolved, st, err := c.statContainerFile(ctx, containerID, path)
	if err != nil {
		return nil, err
	}
	if st.Size > limit {
		return nil, ErrContainerFileTooLarge
	}
	rc, _, err := c.api.CopyFromContainer(ctx, containerID, resolved)
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil, ErrContainerFileMissing
		}
		return nil, err
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		return nil, err
	}
	// The file may have been replaced since the stat.
	if hdr.Typeflag != tar.TypeReg {
		return nil, ErrContainerFileMissing
	}
	data, err := io.ReadAll(io.LimitReader(tr, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrContainerFileTooLarge
	}
	return data, nil
}
