package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/gitutil"
	"github.com/radutopala/loop/internal/osutil"
)

// cleanRelPath applies the lexical checks shared by every workspace path: it
// must be non-empty, relative, free of NUL bytes, and must not climb out of
// the root. It returns the cleaned path.
func cleanRelPath(relativePath string) (string, error) {
	if relativePath == "" {
		return "", fmt.Errorf("path is required")
	}

	// Reject absolute paths.
	if filepath.IsAbs(relativePath) {
		return "", fmt.Errorf("absolute paths are not allowed")
	}

	// Reject null bytes which can truncate paths on some systems.
	if strings.ContainsRune(relativePath, 0) {
		return "", fmt.Errorf("path contains invalid characters")
	}

	cleaned := filepath.Clean(relativePath)

	// Reject paths that try to escape.
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path traversal not allowed")
	}
	return cleaned, nil
}

// validateFilePath validates a relative path against a root directory.
// Returns the symlink-resolved absolute path (so the I/O that follows acts on
// the checked location, not on a link that could be re-pointed), or — for a
// path that does not exist yet — the resolved parent joined with the base name.
func (s *Server) validateFilePath(rootDir, relativePath string) (string, error) {
	cleaned, err := cleanRelPath(relativePath)
	if err != nil {
		return "", err
	}

	absPath := filepath.Join(rootDir, cleaned)

	// Resolve symlinks and verify the real path is still under rootDir.
	realRoot, err := s.sys.EvalSymlinks(rootDir)
	if err != nil {
		return "", fmt.Errorf("invalid root directory: %w", err)
	}

	realPath, err := s.sys.EvalSymlinks(absPath)
	if err != nil {
		// File might not exist yet (for write). Check the parent.
		return s.resolveEntryIn(realRoot, absPath)
	}

	if !pathWithin(realPath, realRoot) {
		return "", fmt.Errorf("path traversal not allowed")
	}

	return realPath, nil
}

// validateEntryPath resolves every component of relativePath except the last
// one and requires the resolved parent to sit inside the resolved root. The
// returned path names the entry itself, so an Lstat/Remove on it acts on a
// symlink rather than on whatever the link points at. The root itself is not
// a valid entry (its parent lies outside the root).
func (s *Server) validateEntryPath(rootDir, relativePath string) (string, error) {
	cleaned, err := cleanRelPath(relativePath)
	if err != nil {
		return "", err
	}
	realRoot, err := s.sys.EvalSymlinks(rootDir)
	if err != nil {
		return "", fmt.Errorf("invalid root directory: %w", err)
	}
	return s.resolveEntryIn(realRoot, filepath.Join(rootDir, cleaned))
}

// resolveEntryIn resolves absPath's parent via EvalSymlinks, requires it to be
// realRoot or inside it, and returns the resolved parent joined with the base.
func (s *Server) resolveEntryIn(realRoot, absPath string) (string, error) {
	realParent, err := s.sys.EvalSymlinks(filepath.Dir(absPath))
	if err != nil {
		return "", fmt.Errorf("path not found")
	}
	if !pathWithin(realParent, realRoot) {
		return "", fmt.Errorf("path traversal not allowed")
	}
	return filepath.Join(realParent, filepath.Base(absPath)), nil
}

// pathWithin reports whether path is root or lies beneath it, comparing whole
// path components so "/projects/foo" does not contain "/projects/foobar".
// Both arguments must already be clean absolute paths.
func pathWithin(path, root string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// allDirPaths returns the primary dir_path followed by any extra_dirs from
// project config. Tilde-prefixed extra_dirs entries (e.g. "~/dev/foo") are
// expanded to the user's home directory so downstream filesystem and git
// operations can chdir into them — the OS does not expand "~" itself.
func (s *Server) allDirPaths(ctx context.Context, channelID string) ([]string, error) {
	dirPath, parentDirPath, err := s.resolveWorkflowConfigPaths(ctx, channelID)
	if err != nil {
		return nil, err
	}
	paths := []string{dirPath}
	// Seed the merge from the daemon's global config so global-level
	// extra_dirs surface as file-tree roots — the agent container mounts
	// them (the runner seeds from currentConfig()), so the file tree must
	// list them too. Fall back to an empty base when the global config
	// can't be loaded.
	base := &config.Config{}
	loadCfg := s.configs.load
	if loadCfg == nil {
		loadCfg = config.Load
	}
	if global, loadErr := loadCfg(); loadErr == nil && global != nil {
		base = global
	}
	// Worktree channels resolve extra_dirs with three-layer merging
	// (global → parent → worktree) so the file tree shows the same roots the
	// agent gets — the parent channel's extra_dirs, not just the parent dir
	// the worktree config seeds. Regular channels (parentDirPath == "") use
	// the plain project-config load.
	var cfg *config.Config
	if parentDirPath != "" {
		cfg, err = s.configs.worktreeLoader()(dirPath, parentDirPath, base)
	} else {
		cfg, err = s.configs.projectLoader()(dirPath, base)
	}
	if err == nil && len(cfg.ExtraDirs) > 0 {
		for _, p := range cfg.ExtraDirs {
			paths = append(paths, s.expandHomePath(p))
		}
	}
	return paths, nil
}

// expandHomePath expands a leading "~/" to the user's home directory.
// Returns the path unchanged if it doesn't start with "~/" or if the home
// directory cannot be resolved.
func (s *Server) expandHomePath(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := s.sys.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	return filepath.Join(home, path[2:])
}

// resolveRootDir returns the root directory for file operations, supporting

// resolveRootParam applies the optional ?root=N workspace selector shared by
// the git and diff endpoints: absent or 0 keeps dirPath (the channel's
// primary dir); root>0 resolves the extra_dirs entry via resolveRootDir. On
// a bad index or resolve failure it writes a 400 and returns ("", false).
func (s *Server) resolveRootParam(w http.ResponseWriter, r *http.Request, channelID, dirPath string) (string, bool) {
	rootStr := r.URL.Query().Get("root")
	if rootStr == "" {
		return dirPath, true
	}
	rootIdx, err := strconv.Atoi(rootStr)
	if err != nil || rootIdx < 0 {
		http.Error(w, "invalid root index", http.StatusBadRequest)
		return "", false
	}
	if rootIdx == 0 {
		return dirPath, true
	}
	resolved, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return resolved, true
}

// multi-root workspaces via the "root" query parameter (0-indexed, default 0).
func (s *Server) resolveRootDir(ctx context.Context, channelID string, r *http.Request) (string, error) {
	rootIdx, _ := strconv.Atoi(r.URL.Query().Get("root")) // default 0
	return s.rootDirByIndex(ctx, channelID, rootIdx)
}

// rootDirByIndex returns the channel's workspace root at rootIdx: 0 is the
// primary directory, 1+ the extra directories in config order.
func (s *Server) rootDirByIndex(ctx context.Context, channelID string, rootIdx int) (string, error) {
	if rootIdx == 0 {
		return s.workspace.resolveDirPath(ctx, "", channelID)
	}

	allPaths, err := s.allDirPaths(ctx, channelID)
	if err != nil {
		return "", err
	}
	if rootIdx < 0 || rootIdx >= len(allPaths) {
		return "", fmt.Errorf("invalid root index %d", rootIdx)
	}
	return allPaths[rootIdx], nil
}

type rootEntry struct {
	Index int    `json:"index"`
	Path  string `json:"path"`
	// DisplayPath is Path with the daemon user's home shown as ~.
	DisplayPath string `json:"display_path"`
	Name        string `json:"name"`
}

type listRootsResponse struct {
	Roots []rootEntry `json:"roots"`
}

func (s *Server) handleListRoots(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	allPaths, err := s.allDirPaths(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	home, _ := s.sys.UserHomeDir()
	roots := make([]rootEntry, 0, len(allPaths))
	for i, p := range allPaths {
		if p == "" {
			continue
		}
		roots = append(roots, rootEntry{
			Index:       i,
			Path:        p,
			DisplayPath: homeDisplayPath(home, p),
			Name:        filepath.Base(p),
		})
	}

	writeHTTPJSON(w, http.StatusOK, listRootsResponse{Roots: roots}, s.logger)
}

type fileEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
}

type listFilesResponse struct {
	Entries []fileEntry `json:"entries"`
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		relPath = "."
	}

	absPath, err := s.validateFilePath(dirPath, relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	entries, err := listDir(s.sys.ReadDir, absPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, listFilesResponse{Entries: entries}, s.logger)
}

func listDir(readDir func(string) ([]fs.DirEntry, error), absPath string) ([]fileEntry, error) {
	dirEntries, err := readDir(absPath)
	if err != nil {
		return nil, fmt.Errorf("reading directory: %w", err)
	}

	entries := make([]fileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		e := fileEntry{Name: de.Name()}
		if de.IsDir() {
			e.Type = "dir"
		} else {
			e.Type = "file"
			info, err := de.Info()
			if err == nil {
				e.Size = info.Size()
			}
		}
		entries = append(entries, e)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	return entries, nil
}

// fileSearchResult is a single match returned by handleSearchFiles.
type fileSearchResult struct {
	RootIndex int    `json:"root_index"`
	RelPath   string `json:"rel_path"`
	Name      string `json:"name"`
	IsDir     bool   `json:"is_dir,omitempty"`
}

type fileSearchResponse struct {
	Results []fileSearchResult `json:"results"`
}

// Directories that are always skipped during file search. Hard-coded; cheap and covers the common cases.
var fileSearchSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	".next":        true,
	"dist":         true,
	"build":        true,
	"__pycache__":  true,
}

// walkRoot visits the files and dirs under rootAbs that the file search
// shows, with their slash-separated path from the root: it skips
// fileSearchSkipDirs, what .gitignore ignores and what the editor config
// excludes, and the subtrees it can't read.
func (s *Server) walkRoot(rootAbs string, ec config.EditorConfig, visit func(rel string, d fs.DirEntry)) {
	patterns := loadGitignorePatterns(s.sys, rootAbs)
	err := s.sys.WalkDir(rootAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// Skip unreadable subtrees but keep walking siblings.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == rootAbs {
			return nil
		}
		rel, err := filepath.Rel(rootAbs, path)
		if err != nil {
			return nil
		}
		skipped := gitignoreMatch(patterns, rel) || ec.Excluded(filepath.ToSlash(rel))
		if d.IsDir() {
			if fileSearchSkipDirs[d.Name()] || skipped {
				return fs.SkipDir
			}
		} else if skipped {
			return nil
		}
		visit(filepath.ToSlash(rel), d)
		return nil
	})
	if err != nil {
		s.logger.Warn("file search walk error", "root", rootAbs, "err", err)
	}
}

// fuzzyMatchSeq is a sequential, case-insensitive fuzzy match: every rune of q
// must appear in s in order. Empty q always matches.
func fuzzyMatchSeq(q, s string) bool {
	if q == "" {
		return true
	}
	qr := []rune(strings.ToLower(q))
	i := 0
	for _, c := range strings.ToLower(s) {
		if c == qr[i] {
			i++
			if i == len(qr) {
				return true
			}
		}
	}
	return false
}

// loadGitignorePatterns reads <root>/.gitignore and returns the simple patterns
// (skipping comments, blanks, and negations). Best-effort; nested .gitignore
// files are not consulted.
func loadGitignorePatterns(sys serverSystem, root string) []string {
	data, err := sys.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		// Trim leading "/" so simple patterns work with our basename matcher.
		line = strings.TrimPrefix(line, "/")
		// Trim trailing slash for directory-only patterns; we treat them the same.
		line = strings.TrimSuffix(line, "/")
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// gitignoreMatch checks whether relPath (or any ancestor segment) matches any
// of the supplied patterns. We match the basename and the full relPath against
// each pattern via filepath.Match.
func gitignoreMatch(patterns []string, relPath string) bool {
	if len(patterns) == 0 {
		return false
	}
	base := filepath.Base(relPath)
	for _, pat := range patterns {
		if ok, _ := filepath.Match(pat, base); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, relPath); ok {
			return true
		}
	}
	return false
}

func (s *Server) handleSearchFiles(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	limit, ok := parseQueryInt(w, r, "limit", 30, 100)
	if !ok {
		return
	}
	q := r.URL.Query().Get("q")
	withDirs := r.URL.Query().Get("dirs") == "1"

	allPaths, err := s.allDirPaths(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	results := make([]fileSearchResult, 0)
	qLower := strings.ToLower(q)
	ec := s.editorConfig(r.Context(), channelID)

	for rootIdx, rootAbs := range allPaths {
		if rootAbs == "" {
			continue
		}
		s.walkRoot(rootAbs, ec, func(rel string, d fs.DirEntry) {
			if d.IsDir() && !withDirs || !fuzzyMatchSeq(q, rel) {
				return
			}
			results = append(results, fileSearchResult{RootIndex: rootIdx, RelPath: rel, Name: d.Name(), IsDir: d.IsDir()})
		})
	}

	// Rank: (a) basename starts with q, (b) relPath contains q, (c) fuzzy-only.
	sort.SliceStable(results, func(i, j int) bool {
		return rankFileSearchResult(results[i], qLower) < rankFileSearchResult(results[j], qLower)
	})
	if len(results) > limit {
		results = results[:limit]
	}

	writeHTTPJSON(w, http.StatusOK, fileSearchResponse{Results: results}, s.logger)
}

func rankFileSearchResult(r fileSearchResult, qLower string) int {
	if qLower == "" {
		return 2
	}
	nameLower := strings.ToLower(r.Name)
	if strings.HasPrefix(nameLower, qLower) {
		return 0
	}
	if strings.Contains(strings.ToLower(r.RelPath), qLower) {
		return 1
	}
	return 2
}

const maxFileSize = 5 * 1024 * 1024 // 5MB

func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	relPath := r.URL.Query().Get("path")

	// ?ref=<sha> reads the file as it was in that commit (the git panel's
	// commit diff expands context from it). The file may no longer exist on
	// disk, so only the lexical checks apply; git resolves it in the tree.
	if ref := r.URL.Query().Get("ref"); ref != "" {
		s.readFileAtCommit(w, r, dirPath, relPath, ref)
		return
	}

	absPath, err := s.validateFilePath(dirPath, relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	info, err := s.sys.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to stat file", http.StatusInternalServerError)
		return
	}

	if info.IsDir() {
		http.Error(w, "path is a directory", http.StatusBadRequest)
		return
	}

	// Video and PDF files: stream straight from disk with Range support so the
	// editor's <video> player can seek and its PDF viewer can fetch ranges. This
	// runs before the maxFileSize check and never buffers the whole file into
	// memory — both are routinely larger than the text cap. We open through s.sys (an *os.File, hence an io.ReadSeeker)
	// rather than calling http.ServeFile, which is a path-injection sink: the
	// user-supplied path would reach it even though validateFilePath already
	// contains the request to the channel dir.
	if mime := streamedMIMEByExt(absPath); mime != "" {
		f, openErr := s.sys.Open(absPath)
		if openErr != nil {
			http.Error(w, "failed to read file", http.StatusInternalServerError)
			return
		}
		defer f.Close() //nolint:errcheck
		w.Header().Set("Content-Type", mime)
		http.ServeContent(w, r, filepath.Base(absPath), info.ModTime(), f)
		return
	}

	if info.Size() > maxFileSize {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}

	data, err := s.sys.ReadFile(absPath)
	if err != nil {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return
	}

	// Image files: serve the bytes with a real Content-Type so the editor's
	// <img src=...> branch can render them directly.
	if mime := imageMIMEByExt(absPath); mime != "" {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
		w.Write(data) //nolint:errcheck
		return
	}

	writeTextOrBinary(w, data)
}

// writeTextOrBinary sends data as text, or — when its first 512 bytes hold a
// NUL — only flags it binary via X-File-Binary with an empty body.
func writeTextOrBinary(w http.ResponseWriter, data []byte) {
	if bytes.IndexByte(data[:min(len(data), 512)], 0) >= 0 {
		w.Header().Set("X-File-Binary", "true")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusOK)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(data) //nolint:errcheck
}

// readFileAtCommit serves relPath as it was in commit ref (a hash, or HEAD). The path is
// resolved against dirPath (the "./" prefix makes git read it relative to the
// working directory rather than the repo root), so a channel rooted in a repo
// subdirectory addresses the same files it does on disk.
func (s *Server) readFileAtCommit(w http.ResponseWriter, r *http.Request, dirPath, relPath, ref string) {
	// HEAD is the one ref name taken: the editor diffs against it.
	if ref != "HEAD" && !validCommitHash.MatchString(ref) {
		http.Error(w, "invalid commit hash", http.StatusBadRequest)
		return
	}
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// cat-file reads one object name per line, so a newline would end this
	// one and start another.
	if strings.ContainsAny(cleaned, "\r\n") {
		http.Error(w, "path contains invalid characters", http.StatusBadRequest)
		return
	}

	data, ok := readBlob(r.Context(), dirPath, ref+":./"+filepath.ToSlash(cleaned))
	if !ok {
		http.Error(w, "file not found at commit", http.StatusNotFound)
		return
	}
	if len(data) > maxFileSize {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	writeTextOrBinary(w, data)
}

// readBlob returns the contents of the blob spec names (`<rev>:<path>`), read
// in dir with `git cat-file --batch`. The spec goes over stdin, so request data
// never becomes a git argument; cat-file applies no textconv or filters. ok is
// false when spec names nothing, or something other than a blob.
func readBlob(ctx context.Context, dir, spec string) ([]byte, bool) {
	cmd := gitutil.Command(ctx, dir, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(spec + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return parseBatchBlob(out)
}

// parseBatchBlob extracts the contents from one `git cat-file --batch`
// record: "<oid> blob <size>\n<contents>\n". Any other record ("<spec>
// missing", a tree, a truncated body) yields ok false.
func parseBatchBlob(out []byte) ([]byte, bool) {
	header, rest, _ := bytes.Cut(out, []byte("\n"))
	fields := strings.Fields(string(header))
	if len(fields) != 3 || fields[1] != "blob" {
		return nil, false
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil || size < 0 || size > len(rest) {
		return nil, false
	}
	return rest[:size], true
}

// handleRawFile serves a workspace file by path:
// GET /api/channels/{id}/raw/{root}/{path...}. Unlike GET .../file?path=, the
// root and path live in the URL path, so relative URLs inside a served HTML
// page (style.css, img/logo.png) resolve against it — the editor's HTML
// preview points its <base href> here. Every file is served as-is with its
// extension's MIME type; the CSP sandbox keeps a page opened directly from
// running with the API's origin.
func (s *Server) handleRawFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	rootIdx, err := strconv.Atoi(r.PathValue("root"))
	if err != nil {
		http.Error(w, "invalid root index", http.StatusBadRequest)
		return
	}
	dirPath, err := s.rootDirByIndex(r.Context(), r.PathValue("id"), rootIdx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	absPath, err := s.validateFilePath(dirPath, r.PathValue("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	info, err := s.sys.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to stat file", http.StatusInternalServerError)
		return
	}
	if info.IsDir() {
		http.Error(w, "path is a directory", http.StatusBadRequest)
		return
	}

	// Opened through s.sys rather than http.ServeFile, which is a
	// path-injection sink (see the streaming branch in handleReadFile).
	f, err := s.sys.Open(absPath)
	if err != nil {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return
	}
	defer f.Close() //nolint:errcheck

	ct := mime.TypeByExtension(filepath.Ext(absPath))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts")
	// Without these the browser may show an old copy of a file that has changed
	// since. The ETag tells apart two writes within the same second, which
	// Last-Modified can't.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
	http.ServeContent(w, r, filepath.Base(absPath), info.ModTime(), f)
}

// imageMIMEByExt returns the MIME type for known image extensions, or "" for
// non-image files. Extension match only — we don't sniff content because the
// editor will trust whatever Content-Type the browser receives.
func imageMIMEByExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return ""
}

// streamedMIMEByExt returns the MIME type for the video and PDF extensions the
// editor streams with Range support, or "" for anything else. Extension match
// only (same approach as imageMIMEByExt).
func streamedMIMEByExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pdf":
		return "application/pdf"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	}
	return ""
}

type writeFileResponse struct {
	OK bool `json:"ok"`
	// Content is the file as written when a formatter changed it.
	Content *string `json:"content,omitempty"`
	// FormatError is why the formatter didn't run over the file, which was
	// saved as sent.
	FormatError string `json:"format_error,omitempty"`
}

func (s *Server) handleWriteFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	relPath := r.URL.Query().Get("path")
	// A symlink whose target resolves inside the root is followed, so the
	// write lands on the real file; one resolving outside is refused here.
	absPath, err := s.validateFilePath(dirPath, relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// A symlink left at this point is dangling (or was swapped in after the
	// check): refuse it, since WriteFile would create its target wherever
	// it points.
	perm := os.FileMode(0644)
	if info, err := s.sys.Lstat(absPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			http.Error(w, "refusing to write through a symlink", http.StatusBadRequest)
			return
		}
		// Preserve original file permissions if the file exists.
		perm = info.Mode().Perm()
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

	// ?format=1 is the editor's save, which gets the channel's save-time
	// cleanups and, when format on save is on, its formatter.
	var formatted formatResult
	if r.URL.Query().Get("format") == "1" {
		formatted = s.formatForSave(r.Context(), channelID, dirPath, filepath.ToSlash(relPath), absPath, body)
		body = formatted.content
	}

	if err := s.sys.WriteFile(absPath, body, perm); err != nil {
		http.Error(w, "failed to write file", http.StatusInternalServerError)
		return
	}

	resp := writeFileResponse{OK: true, FormatError: formatted.err}
	if formatted.changed {
		content := string(body)
		resp.Content = &content
	}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	relPath := r.URL.Query().Get("path")

	// The entry itself (not a symlink's target) is what gets removed.
	absPath, err := s.validateEntryPath(dirPath, relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	info, err := s.sys.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to stat path", http.StatusInternalServerError)
		return
	}

	if info.IsDir() {
		if err := s.sys.RemoveAll(absPath); err != nil {
			http.Error(w, "failed to delete directory", http.StatusInternalServerError)
			return
		}
	} else {
		if err := s.sys.Remove(absPath); err != nil {
			http.Error(w, "failed to delete file", http.StatusInternalServerError)
			return
		}
	}

	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}

// handleRenameFile renames or moves the file or directory at path to to,
// both relative to the same root. The entry itself is renamed, not a
// symlink's target; to's parent must exist and to must not.
// handleCopyFile copies the file or dir at path, under root, to to, under
// to_root (default root), which must not exist yet.
func (s *Server) handleCopyFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	q := r.URL.Query()
	srcDir, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dstDir := srcDir
	if toRoot := q.Get("to_root"); toRoot != "" {
		idx, err := strconv.Atoi(toRoot)
		if err == nil {
			dstDir, err = s.rootDirByIndex(r.Context(), channelID, idx)
		}
		if err != nil {
			http.Error(w, "invalid to_root", http.StatusBadRequest)
			return
		}
	}

	from, err := s.validateEntryPath(srcDir, q.Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	to, err := s.validateEntryPath(dstDir, q.Get("to"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// validateEntryPath resolved both roots, so these can't fail.
	realSrc, _ := s.sys.EvalSymlinks(srcDir)
	realDst, _ := s.sys.EvalSymlinks(dstDir)

	if _, err := s.sys.Lstat(from); err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	if err := s.sys.CopyIn(realSrc, from, realDst, to); err != nil {
		switch {
		case errors.Is(err, osutil.ErrCopyIntoItself):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, fs.ErrExist):
			http.Error(w, "already exists", http.StatusConflict)
		default:
			http.Error(w, "failed to copy", http.StatusInternalServerError)
		}
		return
	}

	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}

func (s *Server) handleRenameFile(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	realRoot, err := s.sys.EvalSymlinks(dirPath)
	if err != nil {
		http.Error(w, "invalid root directory", http.StatusBadRequest)
		return
	}

	q := r.URL.Query()
	from, err := s.validateEntryPath(dirPath, q.Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	to, err := s.validateEntryPath(dirPath, q.Get("to"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if _, err := s.sys.Lstat(from); err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if _, err := s.sys.Lstat(to); err == nil {
		http.Error(w, "already exists", http.StatusConflict)
		return
	}

	if err := s.sys.RenameIn(realRoot, from, to); err != nil {
		http.Error(w, "failed to rename", http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}

// validateDirPath is like validateFilePath but allows non-existent intermediate
// parents (for MkdirAll). It walks up to the first existing ancestor to verify
// the path stays under rootDir.
func (s *Server) validateDirPath(rootDir, relativePath string) (string, error) {
	if relativePath == "" {
		return "", fmt.Errorf("path is required")
	}
	if filepath.IsAbs(relativePath) {
		return "", fmt.Errorf("absolute paths are not allowed")
	}
	if strings.ContainsRune(relativePath, 0) {
		return "", fmt.Errorf("path contains invalid characters")
	}
	cleaned := filepath.Clean(relativePath)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path traversal not allowed")
	}
	absPath := filepath.Join(rootDir, cleaned)

	realRoot, err := s.sys.EvalSymlinks(rootDir)
	if err != nil {
		return "", fmt.Errorf("invalid root directory: %w", err)
	}
	rootPrefix := realRoot + string(filepath.Separator)

	// Walk up to the first existing ancestor.
	ancestor := absPath
	for {
		realAncestor, err2 := s.sys.EvalSymlinks(ancestor)
		if err2 == nil {
			if realAncestor != realRoot && !strings.HasPrefix(realAncestor, rootPrefix) {
				return "", fmt.Errorf("path traversal not allowed")
			}
			return absPath, nil
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", fmt.Errorf("path not found")
		}
		ancestor = parent
	}
}

func (s *Server) handleCreateDir(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	dirPath, err := s.resolveRootDir(r.Context(), channelID, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	relPath := r.URL.Query().Get("path")
	absPath, err := s.validateDirPath(dirPath, relPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := s.sys.MkdirAll(absPath, 0o755); err != nil {
		http.Error(w, "failed to create directory", http.StatusInternalServerError)
		return
	}

	writeHTTPJSON(w, http.StatusOK, writeFileResponse{OK: true}, s.logger)
}

// filesExistsRequest is a batch existence check.
// Each candidate is either a relative path (tried against every root)
// or an absolute path (matched against root prefixes).
type filesExistsRequest struct {
	Paths []string `json:"paths"`
}

type filesExistsResult struct {
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	RootIndex int    `json:"root_index"`
	RelPath   string `json:"rel_path"`
}

type filesExistsResponse struct {
	Results []filesExistsResult `json:"results"`
}

// resolveAndStat returns true if path exists as a regular file under any root.
// For relative input, every root is tried in order. For absolute input, the
// first root that prefixes the path is used.
func (s *Server) resolveAndStat(roots []string, path string) (bool, int, string) {
	if path == "" {
		return false, 0, ""
	}
	if filepath.IsAbs(path) {
		realPath, err := s.sys.EvalSymlinks(path)
		if err != nil {
			return false, 0, ""
		}
		info, err := s.sys.Stat(realPath)
		if err != nil || info.IsDir() {
			return false, 0, ""
		}
		for i, root := range roots {
			realRoot, err := s.sys.EvalSymlinks(root)
			if err != nil {
				continue
			}
			rootPrefix := realRoot + string(filepath.Separator)
			if realPath != realRoot && !strings.HasPrefix(realPath, rootPrefix) {
				continue
			}
			// realPath is realRoot or starts with rootPrefix → string trim is safe.
			rel := strings.TrimPrefix(strings.TrimPrefix(realPath, realRoot), string(filepath.Separator))
			return true, i, filepath.ToSlash(rel)
		}
		return false, 0, ""
	}
	for i, root := range roots {
		absPath, err := s.validateFilePath(root, path)
		if err != nil {
			continue
		}
		info, err := s.sys.Stat(absPath)
		if err != nil || info.IsDir() {
			continue
		}
		return true, i, filepath.ToSlash(filepath.Clean(path))
	}
	return false, 0, ""
}

// suffixCandidate reports whether a path not found at a root may name a
// file deeper down: a relative path that stays inside the root.
func suffixCandidate(p string) bool {
	if p == "" || filepath.IsAbs(p) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// resolveBySuffix resolves the results at the indexes given, relative paths
// not found at any root, to the one file under the roots whose path ends
// with them: a chat names a file by its name (chatShared.tsx) or from a
// subdir (src/hooks/useChat.ts) as often as from the root. A path more than
// one file ends with stays unresolved.
func (s *Server) resolveBySuffix(ctx context.Context, channelID string, roots []string, results []filesExistsResult, idxs []int) {
	byName := make(map[string][]int)
	for _, i := range idxs {
		clean := filepath.ToSlash(filepath.Clean(results[i].Path))
		byName[path.Base(clean)] = append(byName[path.Base(clean)], i)
	}
	matches := make(map[int]int)
	ec := s.editorConfig(ctx, channelID)
	for rootIdx, root := range roots {
		if root == "" {
			continue
		}
		s.walkRoot(root, ec, func(rel string, d fs.DirEntry) {
			if d.IsDir() {
				return
			}
			for _, i := range byName[d.Name()] {
				want := filepath.ToSlash(filepath.Clean(results[i].Path))
				if rel != want && !strings.HasSuffix(rel, "/"+want) {
					continue
				}
				matches[i]++
				results[i].RootIndex, results[i].RelPath = rootIdx, rel
			}
		})
	}
	for _, i := range idxs {
		if matches[i] == 1 {
			results[i].Exists = true
		} else {
			results[i].RootIndex, results[i].RelPath = 0, ""
		}
	}
}

const maxExistsBatch = 200

func (s *Server) handleFilesExists(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}

	channelID := r.PathValue("id")
	roots, err := s.allDirPaths(r.Context(), channelID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var req filesExistsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.Paths) > maxExistsBatch {
		req.Paths = req.Paths[:maxExistsBatch]
	}

	results := make([]filesExistsResult, 0, len(req.Paths))
	var unresolved []int
	for _, p := range req.Paths {
		exists, idx, rel := s.resolveAndStat(roots, p)
		if !exists && suffixCandidate(p) {
			unresolved = append(unresolved, len(results))
		}
		results = append(results, filesExistsResult{Path: p, Exists: exists, RootIndex: idx, RelPath: rel})
	}
	if len(unresolved) > 0 {
		s.resolveBySuffix(r.Context(), channelID, roots, results, unresolved)
	}

	writeHTTPJSON(w, http.StatusOK, filesExistsResponse{Results: results}, s.logger)
}
