package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
)

type mockContainerFiles struct {
	mock.Mock
}

func (m *mockContainerFiles) StatContainerFile(ctx context.Context, containerID, path string) (int64, error) {
	args := m.Called(ctx, containerID, path)
	return int64(args.Int(0)), args.Error(1)
}

func (m *mockContainerFiles) ReadContainerFile(ctx context.Context, containerID, path string, limit int64) ([]byte, error) {
	args := m.Called(ctx, containerID, path, limit)
	var data []byte
	if v := args.Get(0); v != nil {
		data = v.([]byte)
	}
	return data, args.Error(1)
}

// setupContainerFiles registers agent container ctr-1 for channel ch1, shell
// container sh-1 for ch1, and returns the file reader mock.
func (s *ServerSuite) setupContainerFiles() *mockContainerFiles {
	files := new(mockContainerFiles)
	s.srv.SetContainerFiles(files)
	s.srv.SetContainerRegistry(&mockContainerManager{byChannel: []*container.ContainerInfo{
		{ContainerID: "ctr-1", ChannelID: "ch1", Type: container.ContainerTypeAgent},
		{ContainerID: "sh-1", ChannelID: "ch1", Type: container.ContainerTypeShell},
	}})
	return files
}

func (s *ServerSuite) TestContainerFilesNotConfigured() {
	rec := s.testRequest("POST", "/api/channels/ch1/container-files/exists", `{"container_id":"ctr-1","paths":["/tmp/a"]}`)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
	rec = s.testRequest("GET", "/api/channels/ch1/container-file?container_id=ctr-1&path=/tmp/a", "")
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestContainerFilesExistsBadBody() {
	s.setupContainerFiles()
	rec := s.testRequest("POST", "/api/channels/ch1/container-files/exists", `{`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestContainerFilesExists() {
	files := s.setupContainerFiles()
	files.On("StatContainerFile", mock.Anything, "ctr-1", "/tmp/a.output").Return(10, nil)
	files.On("StatContainerFile", mock.Anything, "ctr-1", "/tmp/mem1202").Return(3, nil)
	files.On("StatContainerFile", mock.Anything, "ctr-1", "/tmp/gone").Return(0, container.ErrContainerFileMissing)

	body := `{"container_id":"ctr-1","paths":["/tmp/a.output","/tmp/x/../mem1202","/tmp/gone","rel/path.go"]}`
	rec := s.testRequest("POST", "/api/channels/ch1/container-files/exists", body)
	require.Equal(s.T(), http.StatusOK, rec.Code)
	var resp containerFilesExistsResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(s.T(), []containerFileExistsResult{
		{Path: "/tmp/a.output", Exists: true},
		{Path: "/tmp/x/../mem1202", Exists: true},
		{Path: "/tmp/gone", Exists: false},
		{Path: "rel/path.go", Exists: false},
	}, resp.Results)
}

func (s *ServerSuite) TestContainerFilesExistsCapsTheBatch() {
	files := s.setupContainerFiles()
	files.On("StatContainerFile", mock.Anything, "ctr-1", mock.Anything).Return(1, nil)
	paths := make([]string, maxExistsBatch+5)
	for i := range paths {
		paths[i] = fmt.Sprintf("/tmp/f%d", i)
	}
	b, err := json.Marshal(containerFilesExistsRequest{ContainerID: "ctr-1", Paths: paths})
	require.NoError(s.T(), err)
	rec := s.testRequest("POST", "/api/channels/ch1/container-files/exists", string(b))
	require.Equal(s.T(), http.StatusOK, rec.Code)
	var resp containerFilesExistsResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(s.T(), resp.Results, maxExistsBatch)
}

func (s *ServerSuite) TestContainerFilesContainerScope() {
	tests := []struct {
		name      string
		channelID string
		container string
		channels  map[string]*db.Channel
		want      int
	}{
		{name: "no container", channelID: "ch1", container: "", want: http.StatusNotFound},
		{name: "unknown container", channelID: "ch1", container: "nope", want: http.StatusNotFound},
		{name: "shell container", channelID: "ch1", container: "sh-1", want: http.StatusOK},
		{name: "another channel's shell container", channelID: "ch2", container: "sh-1", want: http.StatusNotFound},
		{name: "browser container", channelID: "ch1", container: "br-1", want: http.StatusNotFound},
		{name: "own container", channelID: "ch1", container: "ctr-1", want: http.StatusOK},
		{
			name: "parent's container in a thread", channelID: "th1", container: "ctr-1",
			channels: map[string]*db.Channel{"th1": {ChannelID: "th1", ParentID: "ch1"}},
			want:     http.StatusOK,
		},
		{
			name: "thread's container in its parent", channelID: "ch1", container: "ctr-th",
			channels: map[string]*db.Channel{"ch1": {ChannelID: "ch1"}, "th1": {ChannelID: "th1", ParentID: "ch1"}},
			want:     http.StatusOK,
		},
		{
			name: "another channel's container", channelID: "ch2", container: "ctr-1",
			channels: map[string]*db.Channel{"ch2": {ChannelID: "ch2"}, "ch1": {ChannelID: "ch1"}},
			want:     http.StatusNotFound,
		},
		{name: "channel lookups fail", channelID: "ch2", container: "ctr-1", want: http.StatusNotFound},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			files := new(mockContainerFiles)
			s.srv.SetContainerFiles(files)
			s.srv.SetContainerRegistry(&mockContainerManager{byChannel: []*container.ContainerInfo{
				{ContainerID: "ctr-1", ChannelID: "ch1", Type: container.ContainerTypeAgent},
				{ContainerID: "ctr-th", ChannelID: "th1", Type: container.ContainerTypeAgent},
				{ContainerID: "sh-1", ChannelID: "ch1", Type: container.ContainerTypeShell},
				{ContainerID: "br-1", ChannelID: "ch1", Type: container.ContainerTypeChrome},
			}})
			for _, id := range []string{"ch1", "ch2", "th1"} {
				if ch, ok := tc.channels[id]; ok {
					s.store.On("GetChannel", mock.Anything, id).Return(ch, nil).Maybe()
				} else {
					s.store.On("GetChannel", mock.Anything, id).Return(nil, errors.New("no channel")).Maybe()
				}
			}
			files.On("ReadContainerFile", mock.Anything, tc.container, "/tmp/a", int64(maxFileSize)).Return([]byte("ok"), nil).Maybe()
			rec := s.testRequest("GET", "/api/channels/"+tc.channelID+"/container-file?container_id="+tc.container+"&path=/tmp/a", "")
			require.Equal(s.T(), tc.want, rec.Code)
		})
	}
}

func (s *ServerSuite) TestReadContainerFile() {
	tests := []struct {
		name       string
		path       string
		data       []byte
		err        error
		want       int
		wantBody   string
		wantBinary bool
	}{
		{name: "text", path: "/tmp/a.output", data: []byte("hello\n"), want: http.StatusOK, wantBody: "hello\n"},
		{name: "binary", path: "/tmp/a.bin", data: []byte{'a', 0, 'b'}, want: http.StatusOK, wantBinary: true},
		{name: "missing", path: "/tmp/gone", err: container.ErrContainerFileMissing, want: http.StatusNotFound},
		{name: "too large", path: "/tmp/big", err: container.ErrContainerFileTooLarge, want: http.StatusRequestEntityTooLarge},
		{name: "docker fails", path: "/tmp/a", err: errors.New("docker down"), want: http.StatusInternalServerError, wantBody: "docker down"},
		{name: "relative path", path: "rel/a.go", want: http.StatusBadRequest},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			files := s.setupContainerFiles()
			files.On("ReadContainerFile", mock.Anything, "ctr-1", tc.path, int64(maxFileSize)).Return(tc.data, tc.err).Maybe()
			rec := s.testRequest("GET", "/api/channels/ch1/container-file?container_id=ctr-1&path="+tc.path, "")
			require.Equal(s.T(), tc.want, rec.Code)
			require.Equal(s.T(), tc.wantBinary, rec.Header().Get("X-File-Binary") == "true")
			if tc.wantBody != "" {
				require.True(s.T(), strings.Contains(rec.Body.String(), tc.wantBody), rec.Body.String())
			}
		})
	}
}
