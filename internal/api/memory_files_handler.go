package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/radutopala/loop/internal/db"
)

type memoryFilesResponse struct {
	Files []db.MemoryFileInfo `json:"files"`
}

// listMemoryFiles lists the memory files indexed for dirPath and, for a
// worktree channel, the ones indexed for its root checkout: the root's
// auto-memory, which the worktree's agents read too, is indexed once there.
func (s *Server) listMemoryFiles(ctx context.Context, dirPath, channelID string) ([]db.MemoryFileInfo, error) {
	files, err := s.store.ListDistinctMemoryFilePaths(ctx, dirPath)
	if err != nil {
		return nil, err
	}
	root := s.workspace.resolveParentDirPath(ctx, channelID)
	if root == "" || root == dirPath {
		return files, nil
	}
	rootFiles, err := s.store.ListDistinctMemoryFilePaths(ctx, root)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f.FilePath] = true
	}
	for _, f := range rootFiles {
		if !listed[f.FilePath] {
			files = append(files, f)
		}
	}
	slices.SortFunc(files, func(a, b db.MemoryFileInfo) int { return strings.Compare(a.FilePath, b.FilePath) })
	return files, nil
}

func (s *Server) handleListMemoryFiles(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "store not configured") {
		return
	}

	channelID := r.URL.Query().Get("channel_id")
	dirPathParam := r.URL.Query().Get("dir_path")

	dirPath, err := s.workspace.resolveDirPath(r.Context(), dirPathParam, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	files, err := s.listMemoryFiles(r.Context(), dirPath, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	existing := make([]db.MemoryFileInfo, 0, len(files))
	for _, f := range files {
		if _, err := s.sys.Stat(f.FilePath); err == nil {
			existing = append(existing, f)
		}
	}

	writeHTTPJSON(w, http.StatusOK, memoryFilesResponse{Files: existing}, s.logger)
}

func (s *Server) handleSearchMemoryFiles(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "store not configured") {
		return
	}

	channelID := r.URL.Query().Get("channel_id")
	dirPathParam := r.URL.Query().Get("dir_path")
	query := strings.ToLower(r.URL.Query().Get("q"))

	dirPath, err := s.workspace.resolveDirPath(r.Context(), dirPathParam, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	files, err := s.listMemoryFiles(r.Context(), dirPath, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	matched := make([]db.MemoryFileInfo, 0)
	for _, f := range files {
		if _, statErr := s.sys.Stat(f.FilePath); statErr != nil {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(f.FilePath), query) {
			matched = append(matched, f)
		}
	}

	writeHTTPJSON(w, http.StatusOK, memoryFilesResponse{Files: matched}, s.logger)
}

// handleGrepMemoryFiles searches the contents of the channel's memory
// files, as the editor's content search does a root's. A file's RelPath is
// its absolute path; RootIndex is always 0.
func (s *Server) handleGrepMemoryFiles(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "store not configured") {
		return
	}
	q := r.URL.Query()
	g := grepQuery{q: q.Get("q"), regex: q.Get("regex") == "1", caseSensitive: q.Get("case") == "1"}
	if utf8.RuneCountInString(g.q) < grepMinQuery {
		writeHTTPJSON(w, http.StatusOK, grepResponse{Files: []grepFile{}, Engine: "builtin"}, s.logger)
		return
	}
	re, err := g.pattern()
	if err != nil {
		http.Error(w, "invalid regex: "+err.Error(), http.StatusBadRequest)
		return
	}
	channelID := q.Get("channel_id")
	dirPath, err := s.workspace.resolveDirPath(r.Context(), q.Get("dir_path"), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	files, err := s.listMemoryFiles(r.Context(), dirPath, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.FilePath)
	}
	slices.Sort(paths)
	c := &grepCollector{files: []grepFile{}}
	for _, path := range paths {
		data, err := s.sys.ReadFile(path)
		if err != nil {
			continue
		}
		if grepLines(c, 0, path, string(data), re) != nil {
			break
		}
	}
	writeHTTPJSON(w, http.StatusOK, grepResponse{Files: c.files, Truncated: c.truncated, Engine: "builtin"}, s.logger)
}

// validateMemoryFilePath validates that path is absolute, ends with .md, and
// belongs to an indexed memory directory for the given channel. Returns an HTTP
// error and false if validation fails.
func (s *Server) validateMemoryFilePath(w http.ResponseWriter, r *http.Request, path string) bool {
	if path == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return false
	}

	if !filepath.IsAbs(path) {
		http.Error(w, "path must be absolute", http.StatusBadRequest)
		return false
	}

	if strings.ContainsRune(path, 0) {
		http.Error(w, "path contains invalid characters", http.StatusBadRequest)
		return false
	}

	if !strings.HasSuffix(strings.ToLower(path), ".md") {
		http.Error(w, "only .md files are supported", http.StatusBadRequest)
		return false
	}

	if !requireConfigured(w, s.store, "store not configured") {
		return false
	}

	channelID := r.URL.Query().Get("channel_id")
	dirPathParam := r.URL.Query().Get("dir_path")
	dirPath, err := s.workspace.resolveDirPath(r.Context(), dirPathParam, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}

	files, err := s.listMemoryFiles(r.Context(), dirPath, channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}

	cleanPath := filepath.Clean(path)
	for _, f := range files {
		if filepath.Clean(f.FilePath) == cleanPath {
			return true
		}
	}

	http.Error(w, "path is not an indexed memory file", http.StatusForbidden)
	return false
}

func (s *Server) handleReadMemoryFile(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if !s.validateMemoryFilePath(w, r, path) {
		return
	}

	data, err := s.sys.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(data) //nolint:errcheck
}

func (s *Server) handleWriteMemoryFile(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if !s.validateMemoryFilePath(w, r, path) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxFileSize+1))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusInternalServerError)
		return
	}
	if len(body) > maxFileSize {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}

	// Preserve original file permissions if the file exists.
	perm := os.FileMode(0644)
	if info, err := s.sys.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}

	if err := s.sys.WriteFile(path, body, perm); err != nil {
		http.Error(w, "failed to write file", http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}
