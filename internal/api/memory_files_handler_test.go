package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

// TestResolveParentDirPath_EarlyReturn covers the early-return guard at
// the top of resolveParentDirPath: empty channelID and nil store. The
// channelID="" branch is reachable from callers that pass through an
// unset path parameter; the s.store==nil branch is a defensive guard
// for servers wired without a store.
func (s *ServerSuite) TestResolveParentDirPath_EarlyReturn() {
	require.Equal(s.T(), "", s.srv.workspace.resolveParentDirPath(context.Background(), ""))

	bare := nilServer()
	require.Equal(s.T(), "", bare.workspace.resolveParentDirPath(context.Background(), "ch-1"))
}

func (s *ServerSuite) TestListMemoryFiles_Success() {
	tmpDir := s.T().TempDir()
	aPath := filepath.Join(tmpDir, "a.md")
	bPath := filepath.Join(tmpDir, "b.md")
	require.NoError(s.T(), os.WriteFile(aPath, []byte("a"), 0644))
	require.NoError(s.T(), os.WriteFile(bPath, []byte("b"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: aPath, DirPath: tmpDir},
		{FilePath: bPath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "a.md")
	require.Contains(s.T(), rec.Body.String(), "b.md")
}

func (s *ServerSuite) TestListMemoryFiles_Worktree() {
	tmpDir := s.T().TempDir()
	wtDir := filepath.Join(tmpDir, ".worktrees", "wt")
	shared := filepath.Join(tmpDir, "CLAUDE.md")
	wtNote := filepath.Join(tmpDir, "b-wt.md")
	rootNote := filepath.Join(tmpDir, "a-root.md")
	for _, p := range []string{shared, wtNote, rootNote} {
		require.NoError(s.T(), os.WriteFile(p, []byte("x"), 0o644))
	}

	tests := []struct {
		name     string
		rootErr  error
		wantCode int
		wantBody string
	}{
		{name: "lists the root's files too", wantCode: http.StatusOK, wantBody: `{"files":[` +
			`{"file_path":"` + shared + `","dir_path":""},` +
			`{"file_path":"` + rootNote + `","dir_path":"` + tmpDir + `"},` +
			`{"file_path":"` + wtNote + `","dir_path":"` + wtDir + `"}]}`},
		{name: "root listing fails", rootErr: errors.New("db error"), wantCode: http.StatusInternalServerError, wantBody: "db error"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.store.On("GetChannel", mock.Anything, "wt").Return(&db.Channel{ChannelID: "wt", DirPath: wtDir, ParentID: "root", Worktree: true}, nil)
			s.store.On("GetChannel", mock.Anything, "root").Return(&db.Channel{ChannelID: "root", DirPath: tmpDir}, nil)
			s.store.On("ListDistinctMemoryFilePaths", mock.Anything, wtDir).Return([]db.MemoryFileInfo{
				{FilePath: shared}, {FilePath: wtNote, DirPath: wtDir},
			}, nil)
			s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
				{FilePath: rootNote, DirPath: tmpDir}, {FilePath: shared},
			}, tt.rootErr)

			rec := s.testRequest("GET", "/api/memory/files?channel_id=wt", "")
			require.Equal(s.T(), tt.wantCode, rec.Code)
			require.Contains(s.T(), rec.Body.String(), tt.wantBody)
		})
	}
}

func (s *ServerSuite) TestReadMemoryFile_WorktreeReadsRootFile() {
	tmpDir := s.T().TempDir()
	wtDir := filepath.Join(tmpDir, ".worktrees", "wt")
	rootNote := filepath.Join(tmpDir, "root.md")
	require.NoError(s.T(), os.WriteFile(rootNote, []byte("root memory"), 0o644))
	s.store.On("GetChannel", mock.Anything, "wt").Return(&db.Channel{ChannelID: "wt", DirPath: wtDir, ParentID: "root", Worktree: true}, nil)
	s.store.On("GetChannel", mock.Anything, "root").Return(&db.Channel{ChannelID: "root", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, wtDir).Return([]db.MemoryFileInfo(nil), nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{{FilePath: rootNote, DirPath: tmpDir}}, nil)

	rec := s.testRequest("GET", "/api/memory/file?channel_id=wt&path="+rootNote, "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Equal(s.T(), "root memory", rec.Body.String())
}

func (s *ServerSuite) TestListMemoryFiles_FiltersNonExisting() {
	tmpDir := s.T().TempDir()
	existPath := filepath.Join(tmpDir, "exists.md")
	require.NoError(s.T(), os.WriteFile(existPath, []byte("ok"), 0644))
	gonePath := filepath.Join(tmpDir, "gone.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: existPath, DirPath: tmpDir},
		{FilePath: gonePath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "exists.md")
	require.NotContains(s.T(), rec.Body.String(), "gone.md")
}

func (s *ServerSuite) TestListMemoryFiles_Empty() {
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/projects/foo"}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, "/projects/foo").Return(nil, nil)

	rec := s.testRequest("GET", "/api/memory/files?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), `"files":[]`)
}

func (s *ServerSuite) TestListMemoryFiles_StoreNotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/memory/files", srv.handleListMemoryFiles)

	req := httptest.NewRequest("GET", "/api/memory/files?channel_id=ch1", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestListMemoryFiles_MissingParams() {
	rec := s.testRequest("GET", "/api/memory/files", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestListMemoryFiles_StoreError() {
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/projects/foo"}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, "/projects/foo").Return(nil, os.ErrPermission)

	rec := s.testRequest("GET", "/api/memory/files?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

// --- Read memory file tests ---

func (s *ServerSuite) TestReadMemoryFile_Success() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")
	require.NoError(s.T(), os.WriteFile(fpath, []byte("# Hello\nWorld"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/file?channel_id=ch1&path="+fpath, "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Equal(s.T(), "# Hello\nWorld", rec.Body.String())
	require.Contains(s.T(), rec.Result().Header.Get("Content-Type"), "text/plain")
}

func (s *ServerSuite) TestReadMemoryFile_NotFound() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "missing.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/file?channel_id=ch1&path="+fpath, "")
	require.Equal(s.T(), http.StatusNotFound, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_RelativePath() {
	rec := s.testRequest("GET", "/api/memory/file?path=relative/file.md", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_NonMdExtension() {
	rec := s.testRequest("GET", "/api/memory/file?path=/tmp/file.txt", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_MissingPath() {
	rec := s.testRequest("GET", "/api/memory/file", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_NotIndexed() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "secret.md")
	require.NoError(s.T(), os.WriteFile(fpath, []byte("secret"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: filepath.Join(tmpDir, "other.md"), DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/file?channel_id=ch1&path="+fpath, "")
	require.Equal(s.T(), http.StatusForbidden, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "not an indexed memory file")
}

func (s *ServerSuite) TestReadMemoryFile_NullByte() {
	// Null bytes are rejected by Go's HTTP server at the URL level, so we
	// construct a request with the null byte injected into the query params
	// directly to test the handler's defense-in-depth check.
	req := httptest.NewRequest("GET", "/api/memory/file?channel_id=ch1&path=/tmp/test.md", nil)
	req.URL.RawQuery = "channel_id=ch1&path=/tmp/file%00.md"
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "invalid characters")
}

func (s *ServerSuite) TestWriteMemoryFile_NullByte() {
	req := httptest.NewRequest("PUT", "/api/memory/file?channel_id=ch1&path=/tmp/test.md", nil)
	req.URL.RawQuery = "channel_id=ch1&path=/tmp/file%00.md"
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "invalid characters")
}

func (s *ServerSuite) TestReadMemoryFile_MissingChannelID() {
	rec := s.testRequest("GET", "/api/memory/file?path=/tmp/test.md", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_StoreNotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/memory/file", srv.handleReadMemoryFile)

	req := httptest.NewRequest("GET", "/api/memory/file?channel_id=ch1&path=/tmp/test.md", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_ReadError() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	s.sys.Override("ReadFile", mock.Anything).Return(nil, os.ErrPermission)
	s.srv.sys = s.sys

	rec := s.testRequest("GET", "/api/memory/file?channel_id=ch1&path="+fpath, "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

func (s *ServerSuite) TestReadMemoryFile_IndexStoreError() {
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/projects/foo"}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, "/projects/foo").Return(nil, os.ErrPermission)

	rec := s.testRequest("GET", "/api/memory/file?channel_id=ch1&path=/projects/foo/test.md", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

// --- Write memory file tests ---

func (s *ServerSuite) TestWriteMemoryFile_Success() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")
	require.NoError(s.T(), os.WriteFile(fpath, []byte("old"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, "# Updated\nContent")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), `"ok":true`)

	data, err := os.ReadFile(fpath)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "# Updated\nContent", string(data))
}

func (s *ServerSuite) TestWriteMemoryFile_MissingPath() {
	rec := s.testRequest("PUT", "/api/memory/file", "content")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestWriteMemoryFile_RelativePath() {
	rec := s.testRequest("PUT", "/api/memory/file?path=relative/file.md", "content")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestWriteMemoryFile_NonMdExtension() {
	rec := s.testRequest("PUT", "/api/memory/file?path=/tmp/file.txt", "content")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestWriteMemoryFile_NotIndexed() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "evil.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: filepath.Join(tmpDir, "legit.md"), DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, "malicious content")
	require.Equal(s.T(), http.StatusForbidden, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "not an indexed memory file")

	// Verify file was NOT created.
	_, err := os.Stat(fpath)
	require.True(s.T(), os.IsNotExist(err))
}

func (s *ServerSuite) TestWriteMemoryFile_WriteError() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	s.sys.Override("WriteFile", mock.Anything, mock.Anything, mock.Anything).Return(os.ErrPermission)
	s.srv.sys = s.sys

	rec := s.testRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, "content")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

func (s *ServerSuite) TestWriteMemoryFile_BodyReadError() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	req, _ := http.NewRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, &errReader{})
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusInternalServerError, w.Code)
	require.Contains(s.T(), w.Body.String(), "failed to read request body")
}

func (s *ServerSuite) TestWriteMemoryFile_TooLarge() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "test.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	bigBody := string(make([]byte, maxFileSize+1))
	rec := s.testRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, bigBody)
	require.Equal(s.T(), http.StatusRequestEntityTooLarge, rec.Code)
}

func (s *ServerSuite) TestWriteMemoryFile_PreservesPermissions() {
	tmpDir := s.T().TempDir()
	fpath := filepath.Join(tmpDir, "perms.md")
	require.NoError(s.T(), os.WriteFile(fpath, []byte("old"), 0755))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: fpath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("PUT", "/api/memory/file?channel_id=ch1&path="+fpath, "new content")
	require.Equal(s.T(), http.StatusOK, rec.Code)

	info, err := os.Stat(fpath)
	require.NoError(s.T(), err)
	require.Equal(s.T(), os.FileMode(0755), info.Mode().Perm())
}

// --- Search memory files tests ---

func (s *ServerSuite) TestSearchMemoryFiles_Success() {
	tmpDir := s.T().TempDir()
	aPath := filepath.Join(tmpDir, "alpha.md")
	bPath := filepath.Join(tmpDir, "beta.md")
	require.NoError(s.T(), os.WriteFile(aPath, []byte("a"), 0644))
	require.NoError(s.T(), os.WriteFile(bPath, []byte("b"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: aPath, DirPath: tmpDir},
		{FilePath: bPath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files/search?channel_id=ch1&q=alpha", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "alpha.md")
	require.NotContains(s.T(), rec.Body.String(), "beta.md")
}

func (s *ServerSuite) TestSearchMemoryFiles_EmptyQuery() {
	tmpDir := s.T().TempDir()
	aPath := filepath.Join(tmpDir, "alpha.md")
	require.NoError(s.T(), os.WriteFile(aPath, []byte("a"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: aPath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files/search?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "alpha.md")
}

func (s *ServerSuite) TestSearchMemoryFiles_NoMatch() {
	tmpDir := s.T().TempDir()
	aPath := filepath.Join(tmpDir, "alpha.md")
	require.NoError(s.T(), os.WriteFile(aPath, []byte("a"), 0644))

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: aPath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files/search?channel_id=ch1&q=zzz", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), `"files":[]`)
}

func (s *ServerSuite) TestSearchMemoryFiles_StoreNotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/memory/files/search", srv.handleSearchMemoryFiles)

	req := httptest.NewRequest("GET", "/api/memory/files/search?channel_id=ch1&q=test", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestSearchMemoryFiles_MissingParams() {
	rec := s.testRequest("GET", "/api/memory/files/search", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestSearchMemoryFiles_StoreError() {
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/projects/foo"}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, "/projects/foo").Return(nil, os.ErrPermission)

	rec := s.testRequest("GET", "/api/memory/files/search?channel_id=ch1&q=test", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

func (s *ServerSuite) TestSearchMemoryFiles_FiltersNonExisting() {
	tmpDir := s.T().TempDir()
	existPath := filepath.Join(tmpDir, "exists.md")
	require.NoError(s.T(), os.WriteFile(existPath, []byte("ok"), 0644))
	gonePath := filepath.Join(tmpDir, "gone.md")

	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
		{FilePath: existPath, DirPath: tmpDir},
		{FilePath: gonePath, DirPath: tmpDir},
	}, nil)

	rec := s.testRequest("GET", "/api/memory/files/search?channel_id=ch1", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "exists.md")
	require.NotContains(s.T(), rec.Body.String(), "gone.md")
}

// --- Grep memory files tests ---

func (s *ServerSuite) grepMemory(query string) (int, grepResponse) {
	rec := s.testRequest("GET", "/api/memory/files/grep?channel_id=ch1&"+query, "")
	var resp grepResponse
	if rec.Code == http.StatusOK {
		require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	}
	return rec.Code, resp
}

func (s *ServerSuite) TestGrepMemoryFiles() {
	tmpDir := s.T().TempDir()
	aPath := filepath.Join(tmpDir, "a.md")
	bPath := filepath.Join(tmpDir, "sub", "b.md")
	gonePath := filepath.Join(tmpDir, "gone.md")
	require.NoError(s.T(), os.MkdirAll(filepath.Dir(bPath), 0o755))
	require.NoError(s.T(), os.WriteFile(aPath, []byte("# Notes\nUse the héllo API\nHELLO again\n"), 0o644))
	require.NoError(s.T(), os.WriteFile(bPath, []byte("nothing\nhello there\n"), 0o644))

	tests := []struct {
		name  string
		query string
		want  []grepFile
	}{
		{
			name:  "ignores case by default, files in path order",
			query: "q=hello",
			want: []grepFile{
				{RelPath: aPath, Matches: []grepMatch{{Line: 3, Column: 1, Length: 5, Text: "HELLO again"}}},
				{RelPath: bPath, Matches: []grepMatch{{Line: 2, Column: 1, Length: 5, Text: "hello there"}}},
			},
		},
		{
			name:  "matches case",
			query: "q=HELLO&case=1",
			want:  []grepFile{{RelPath: aPath, Matches: []grepMatch{{Line: 3, Column: 1, Length: 5, Text: "HELLO again"}}}},
		},
		{
			name:  "regex",
			query: "q=h.llo%20API&regex=1",
			want:  []grepFile{{RelPath: aPath, Matches: []grepMatch{{Line: 2, Column: 9, Length: 9, Text: "Use the héllo API"}}}},
		},
		{
			name:  "a literal query doesn't match as a regex",
			query: "q=h.llo",
			want:  []grepFile{},
		},
		{
			name:  "too short a query searches nothing",
			query: "q=h",
			want:  []grepFile{},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
			s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return([]db.MemoryFileInfo{
				{FilePath: bPath, DirPath: tmpDir},
				{FilePath: gonePath, DirPath: tmpDir},
				{FilePath: aPath, DirPath: tmpDir},
			}, nil)

			code, resp := s.grepMemory(tt.query)
			require.Equal(s.T(), http.StatusOK, code)
			require.Equal(s.T(), "builtin", resp.Engine)
			require.False(s.T(), resp.Truncated)
			require.Equal(s.T(), tt.want, resp.Files)
		})
	}
}

func (s *ServerSuite) TestGrepMemoryFiles_Truncated() {
	tmpDir := s.T().TempDir()
	var files []db.MemoryFileInfo
	for i := range grepMaxFiles + 1 {
		p := filepath.Join(tmpDir, fmt.Sprintf("n%03d.md", i))
		require.NoError(s.T(), os.WriteFile(p, []byte("needle\n"), 0o644))
		files = append(files, db.MemoryFileInfo{FilePath: p, DirPath: tmpDir})
	}
	s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: tmpDir}, nil)
	s.store.On("ListDistinctMemoryFilePaths", mock.Anything, tmpDir).Return(files, nil)

	code, resp := s.grepMemory("q=needle")
	require.Equal(s.T(), http.StatusOK, code)
	require.True(s.T(), resp.Truncated)
	require.Len(s.T(), resp.Files, grepMaxFiles)
}

func (s *ServerSuite) TestGrepMemoryFiles_Errors() {
	tests := []struct {
		name     string
		query    string
		setup    func()
		wantCode int
		wantBody string
	}{
		{name: "invalid regex", query: "channel_id=ch1&q=(ab&regex=1", wantCode: http.StatusBadRequest, wantBody: "invalid regex"},
		{name: "no channel", query: "q=ab", wantCode: http.StatusBadRequest},
		{
			name:  "listing fails",
			query: "channel_id=ch1&q=ab",
			setup: func() {
				s.store.On("GetChannel", mock.Anything, "ch1").Return(&db.Channel{ChannelID: "ch1", DirPath: "/projects/foo"}, nil)
				s.store.On("ListDistinctMemoryFilePaths", mock.Anything, "/projects/foo").Return(nil, errors.New("db error"))
			},
			wantCode: http.StatusInternalServerError,
			wantBody: "db error",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.setup != nil {
				tt.setup()
			}
			rec := s.testRequest("GET", "/api/memory/files/grep?"+tt.query, "")
			require.Equal(s.T(), tt.wantCode, rec.Code)
			require.Contains(s.T(), rec.Body.String(), tt.wantBody)
		})
	}

	rec := httptest.NewRecorder()
	nilServer().handleGrepMemoryFiles(rec, httptest.NewRequest("GET", "/api/memory/files/grep?channel_id=ch1&q=ab", nil))
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}
