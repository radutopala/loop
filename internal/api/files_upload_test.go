package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

func (s *ServerSuite) TestUploadFile() {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		require.NoError(s.T(), err)
		return string(data)
	}
	failCreate := func(err error) func(string) {
		return func(string) {
			s.sys.On("CreateFileIn", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(err)
			s.srv.sys = &realOpenSys{s.sys}
		}
	}
	tests := []struct {
		name     string
		query    string
		setup    func(dir string)
		wantCode int
		wantBody string
		check    func(dir string)
	}{
		{name: "creates a file", query: "path=new.txt", wantCode: http.StatusOK, check: func(dir string) {
			require.Equal(s.T(), "body", read(filepath.Join(dir, "new.txt")))
		}},
		{name: "creates the missing dirs", query: "path=x/y/z.txt", wantCode: http.StatusOK, check: func(dir string) {
			require.Equal(s.T(), "body", read(filepath.Join(dir, "x", "y", "z.txt")))
		}},
		{name: "keeps an existing file", query: "path=a.txt", wantCode: http.StatusConflict, wantBody: "already exists", check: func(dir string) {
			require.Equal(s.T(), "a", read(filepath.Join(dir, "a.txt")))
		}},
		{name: "empty path", query: "path=", wantCode: http.StatusBadRequest, wantBody: "invalid path"},
		{name: "the root itself", query: "path=.", wantCode: http.StatusBadRequest, wantBody: "invalid path"},
		{name: "outside the root", query: "path=../x.txt", wantCode: http.StatusBadRequest, wantBody: "invalid path"},
		{name: "root out of range", query: "root=5&path=x.txt", wantCode: http.StatusBadRequest},
		{name: "unresolvable root", query: "path=x.txt", setup: func(string) { s.srv.sys = &failEvalSys{realOpenSys{s.sys}} }, wantCode: http.StatusBadRequest, wantBody: "invalid root directory"},
		{name: "a file in the way of the dir", query: "path=a.txt/b.txt", wantCode: http.StatusBadRequest, wantBody: "failed to create directory"},
		{name: "a link out of the root on the way", query: "path=out/b.txt", setup: func(dir string) {
			require.NoError(s.T(), os.Symlink(s.T().TempDir(), filepath.Join(dir, "out")))
		}, wantCode: http.StatusBadRequest},
		{name: "a link out of the root as the file", query: "path=sub/leak.txt", setup: failCreate(&os.PathError{Op: "openat", Path: "leak.txt", Err: errors.New("path escapes from parent")}), wantCode: http.StatusBadRequest, wantBody: "path traversal not allowed"},
		{name: "too large", query: "path=big.bin", setup: failCreate(&http.MaxBytesError{Limit: 1}), wantCode: http.StatusRequestEntityTooLarge, wantBody: "file too large"},
		{name: "created meanwhile", query: "path=new.txt", setup: failCreate(fs.ErrExist), wantCode: http.StatusConflict, wantBody: "already exists"},
		{name: "write fails", query: "path=new.txt", setup: failCreate(fmt.Errorf("injected write error")), wantCode: http.StatusInternalServerError, wantBody: "failed to write file"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			dir := s.T().TempDir()
			require.NoError(s.T(), os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644))
			require.NoError(s.T(), os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
			s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: dir}, nil)
			s.store.On("ListChannels", mock.Anything).Return(([]*db.Channel)(nil), nil)
			if tt.setup != nil {
				tt.setup(dir)
			}

			rec := s.testRequest("POST", "/api/channels/ch-1/file/upload?"+tt.query, "body")
			require.Equal(s.T(), tt.wantCode, rec.Code, rec.Body.String())
			require.Contains(s.T(), rec.Body.String(), tt.wantBody)
			if tt.check != nil {
				tt.check(dir)
			}
		})
	}
}

func (s *ServerSuite) TestUploadFile_NotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/channels/{id}/file/upload", srv.handleUploadFile)

	req, _ := http.NewRequest("POST", "/api/channels/ch-1/file/upload?path=a", nil)
	rec := newRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}
