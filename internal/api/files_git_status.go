package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/gitutil"
)

// gitStatusTimeout bounds one status run: a huge repo answers late rather
// than piling up the file tree's polls.
const gitStatusTimeout = 10 * time.Second

// gitStatusResponse maps a path, relative to the root, to its git status:
// M modified, A added, R renamed, D deleted, U untracked, C conflicted and
// I ignored. A path ending in "/" is a directory git reports whole (an
// untracked or ignored one): the status holds for everything in it.
type gitStatusResponse struct {
	Files map[string]string `json:"files"`
}

// handleFilesGitStatus reports what git sees changed under a root, for the
// file tree to mark. A root outside a git repo has nothing to report.
func (s *Server) handleFilesGitStatus(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	dir, err := s.resolveRootDir(r.Context(), r.PathValue("id"), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), gitStatusTimeout)
	defer cancel()
	writeHTTPJSON(w, http.StatusOK, gitStatusResponse{Files: gitStatusIn(ctx, dir)}, s.logger)
}

// gitStatusIn runs git status in dir, which may lie deep in its repo, and
// returns the entries under it with paths relative to it. Optional locks
// are off, so the tree's polling never takes the index lock from under a
// git command the agent runs.
func gitStatusIn(ctx context.Context, dir string) map[string]string {
	files := map[string]string{}
	if !gitutil.MayBeRepo(dir) {
		return files
	}
	repo := gitutil.Open(ctx, dir)
	prefix, err := repo.Command(ctx, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return files
	}
	out, err := repo.Command(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignored=traditional", "--", ".").Output()
	if err != nil {
		return files
	}
	parseGitStatus(string(out), strings.TrimSpace(string(prefix)), files)
	return files
}

// parseGitStatus reads `git status --porcelain=v1 -z` into files: each
// record is "XY path", and a rename or copy is followed by a record holding
// its old path. Paths are relative to the repo's top, so prefix, the root's
// place in the repo, is cut off them.
func parseGitStatus(out, prefix string, files map[string]string) {
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		if x == 'R' || x == 'C' {
			i++ // the old path
		}
		rel, ok := strings.CutPrefix(rec[3:], prefix)
		if !ok || rel == "" {
			continue
		}
		files[rel] = gitStatusCode(x, y)
	}
}

// gitStatusCode is the one letter the tree shows for a porcelain XY pair.
func gitStatusCode(x, y byte) string {
	switch {
	case x == '?':
		return "U"
	case x == '!':
		return "I"
	case x == 'U' || y == 'U' || x == y && (x == 'A' || x == 'D'):
		return "C"
	case x == 'D' || y == 'D':
		return "D"
	case x == 'R':
		return "R"
	case x == 'A' || x == 'C':
		return "A"
	default:
		return "M"
	}
}
