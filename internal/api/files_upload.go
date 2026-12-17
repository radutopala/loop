package api

import (
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"

	"github.com/radutopala/loop/internal/osutil"
)

// maxUploadSize caps one file dropped into the file tree.
const maxUploadSize = 1 << 30 // 1 GiB

// handleUploadFile creates a new file at ?path under ?root from the raw
// request body: a file dropped onto the file tree from the desktop. Missing
// parent dirs are created, so a dropped folder arrives file by file. An
// existing file is never overwritten (409), and everything goes through an
// os.Root at the root, so neither ".." nor a symlink can lead outside it.
func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	dirPath, err := s.resolveRootDir(r.Context(), r.PathValue("id"), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cleaned, err := cleanRelPath(r.URL.Query().Get("path"))
	if err != nil || cleaned == "." {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	realRoot, err := s.sys.EvalSymlinks(dirPath)
	if err != nil {
		http.Error(w, "invalid root directory", http.StatusBadRequest)
		return
	}
	to := filepath.Join(realRoot, cleaned)
	if err := s.sys.MkdirAllIn(realRoot, filepath.Dir(to), 0o755); err != nil {
		http.Error(w, "failed to create directory", http.StatusBadRequest)
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := s.sys.CreateFileIn(realRoot, to, body, 0o644); err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.Is(err, fs.ErrExist):
			http.Error(w, "already exists", http.StatusConflict)
		case errors.As(err, &tooBig):
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		case osutil.IsEscape(err):
			http.Error(w, "path traversal not allowed", http.StatusBadRequest)
		default:
			http.Error(w, "failed to write file", http.StatusInternalServerError)
		}
		return
	}
	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}
