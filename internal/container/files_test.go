package container

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	cerrdefs "github.com/containerd/errdefs"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// tarStream is a tar archive holding one entry, as the archive API sends it.
func tarStream(typ byte, name string, body []byte) io.ReadCloser {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Mode: 0o644, Size: int64(len(body))})
	_, _ = tw.Write(body)
	_ = tw.Close()
	return io.NopCloser(&buf)
}

func (s *ClientSuite) TestStatContainerFile() {
	file := containertypes.PathStat{Name: "x.output", Size: 12, Mode: 0o644}
	link := containertypes.PathStat{Name: "latest", Mode: os.ModeSymlink | 0o777, LinkTarget: "/tmp/real.log"}
	dir := containertypes.PathStat{Name: "tmp", Mode: os.ModeDir | 0o755}
	notFound := fmt.Errorf("no such file: %w", cerrdefs.ErrNotFound)
	boom := errors.New("docker down")

	tests := []struct {
		name    string
		stats   map[string]any
		path    string
		size    int64
		wantErr error
	}{
		{name: "regular file", stats: map[string]any{"/tmp/x.output": file}, path: "/tmp/x.output", size: 12},
		{name: "symlink followed", stats: map[string]any{"/tmp/latest": link, "/tmp/real.log": file}, path: "/tmp/latest", size: 12},
		{name: "symlink to nothing", stats: map[string]any{"/tmp/latest": link, "/tmp/real.log": notFound}, path: "/tmp/latest", wantErr: ErrContainerFileMissing},
		{name: "directory", stats: map[string]any{"/tmp": dir}, path: "/tmp", wantErr: ErrContainerFileMissing},
		{name: "missing", stats: map[string]any{"/tmp/none": notFound}, path: "/tmp/none", wantErr: ErrContainerFileMissing},
		{name: "docker error", stats: map[string]any{"/tmp/x": boom}, path: "/tmp/x", wantErr: boom},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.api = new(mockDockerAPI)
			s.client.api = s.api
			for p, v := range tc.stats {
				if err, ok := v.(error); ok {
					s.api.On("ContainerStatPath", mock.Anything, "ctr", p).Return(containertypes.PathStat{}, err).Once()
				} else {
					s.api.On("ContainerStatPath", mock.Anything, "ctr", p).Return(v, nil).Once()
				}
			}
			size, err := s.client.StatContainerFile(s.T().Context(), "ctr", tc.path)
			if tc.wantErr != nil {
				require.ErrorIs(s.T(), err, tc.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.size, size)
			s.api.AssertExpectations(s.T())
		})
	}
}

func (s *ClientSuite) TestReadContainerFile() {
	body := []byte("hello\nworld\n")
	file := containertypes.PathStat{Name: "x.output", Size: int64(len(body)), Mode: 0o644}
	big := containertypes.PathStat{Name: "x.output", Size: 100, Mode: 0o644}
	notFound := fmt.Errorf("no such container: %w", cerrdefs.ErrNotFound)
	boom := errors.New("docker down")

	tests := []struct {
		name    string
		stat    containertypes.PathStat
		statErr error
		copy    func() io.ReadCloser
		copyErr error
		limit   int64
		want    []byte
		wantErr error
	}{
		{name: "reads the file", stat: file, copy: func() io.ReadCloser { return tarStream(tar.TypeReg, "x.output", body) }, limit: 64, want: body},
		{name: "stat fails", statErr: notFound, limit: 64, wantErr: ErrContainerFileMissing},
		{name: "over the limit by stat", stat: big, limit: 64, wantErr: ErrContainerFileTooLarge},
		{name: "grew past the limit", stat: file, copy: func() io.ReadCloser { return tarStream(tar.TypeReg, "x.output", bytes.Repeat([]byte("a"), 80)) }, limit: 64, wantErr: ErrContainerFileTooLarge},
		{name: "copy not found", stat: file, copyErr: notFound, limit: 64, wantErr: ErrContainerFileMissing},
		{name: "copy fails", stat: file, copyErr: boom, limit: 64, wantErr: boom},
		{name: "empty archive", stat: file, copy: func() io.ReadCloser { return io.NopCloser(bytes.NewReader(nil)) }, limit: 64, wantErr: io.EOF},
		{name: "replaced by a directory", stat: file, copy: func() io.ReadCloser { return tarStream(tar.TypeDir, "x.output/", nil) }, limit: 64, wantErr: ErrContainerFileMissing},
		{name: "truncated body", stat: file, copy: func() io.ReadCloser {
			full := tarStream(tar.TypeReg, "x.output", body)
			data, _ := io.ReadAll(full)
			return io.NopCloser(bytes.NewReader(data[:512+4]))
		}, limit: 64, wantErr: io.ErrUnexpectedEOF},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.api = new(mockDockerAPI)
			s.client.api = s.api
			s.api.On("ContainerStatPath", mock.Anything, "ctr", "/tmp/x.output").Return(tc.stat, tc.statErr).Once()
			if tc.copy != nil || tc.copyErr != nil {
				var rc any
				if tc.copy != nil {
					rc = tc.copy()
				}
				s.api.On("CopyFromContainer", mock.Anything, "ctr", "/tmp/x.output").Return(rc, tc.copyErr).Once()
			}
			data, err := s.client.ReadContainerFile(s.T().Context(), "ctr", "/tmp/x.output", tc.limit)
			if tc.wantErr != nil {
				require.ErrorIs(s.T(), err, tc.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, data)
			s.api.AssertExpectations(s.T())
		})
	}
}
