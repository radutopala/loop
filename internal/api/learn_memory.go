package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/learn"
	"github.com/radutopala/loop/internal/unidiff"
)

// isLearnMemoryKind reports whether v, a decoded proposal payload, is one
// editLearnMemory writes to Claude Code's auto-memory.
func isLearnMemoryKind(v any) bool {
	_, ok := v.(*learn.Memory)
	return ok
}

// editLearnMemory adds a memory proposal to Claude Code's auto-memory for the
// channel's project (the root checkout's, for a worktree thread, whose
// agents read the root's too): the memory's own file, and its pointer in
// MEMORY.md. It returns the memory file's path and a diff of both files.
// With write false it only works out the edit, for the preview. The index
// stays locked from the duplicate check to the write, so proposals applied
// at once (Apply all) don't drop each other's pointers. A memory file that
// already holds this memory counts as written, so a retry after a failed
// index write finishes the job.
func (s *Server) editLearnMemory(ctx context.Context, ch *db.Channel, m *learn.Memory, write bool) (string, string, error) {
	dir, err := s.resolveProjectConfigDirPath(ctx, ch.ChannelID)
	if err != nil {
		return "", "", err
	}
	memDir, err := claudeMemoryDir(s.sys, dir)
	if err != nil {
		return "", "", err
	}
	path, indexPath := filepath.Join(memDir, m.File()), filepath.Join(memDir, learn.MemoryIndex)
	defer s.configLocks.lock(indexPath)()
	content := m.Content()
	// The file holding this very memory is a retry's, after the index
	// write failed: only the index is left to do.
	existing, err := s.sys.ReadFile(path)
	written := err == nil && string(existing) == content
	switch {
	case written:
	case err == nil:
		return path, "", fmt.Errorf("a memory named %q already exists", m.Name)
	case !errors.Is(err, fs.ErrNotExist):
		return path, "", fmt.Errorf("checking the memory file: %w", err)
	}
	index, err := s.sys.ReadFile(indexPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return path, "", fmt.Errorf("reading %s: %w", learn.MemoryIndex, err)
	}
	indexFrom := indexPath
	if err != nil {
		indexFrom = "/dev/null"
	}
	newIndex := string(index)
	if !m.Indexed(newIndex) {
		if newIndex != "" && newIndex[len(newIndex)-1] != '\n' {
			newIndex += "\n"
		}
		newIndex += m.IndexLine() + "\n"
	}
	if write {
		// The index as it was, should an agent have edited it since the
		// last scan, then both files as Learn's in the history.
		s.recordConfig(indexPath, db.ConfigSourceExternal)
		defer func() {
			s.recordConfig(indexPath, "learn")
			unlock := s.configLocks.lock(path)
			s.recordConfig(path, "learn")
			unlock()
		}()
		if err := s.sys.MkdirAll(memDir, 0o700); err != nil {
			return path, "", fmt.Errorf("creating the memory dir: %w", err)
		}
		if !written {
			if err := s.sys.WriteFile(path, []byte(content), 0o644); err != nil {
				return path, "", fmt.Errorf("writing the memory file: %w", err)
			}
		}
		if newIndex != string(index) {
			if err := s.sys.WriteFile(indexPath, []byte(newIndex), 0o644); err != nil {
				return path, "", fmt.Errorf("writing %s: %w", learn.MemoryIndex, err)
			}
		}
	}
	diff := unidiff.Diff(indexFrom, indexPath, string(index), newIndex)
	if !written {
		diff = unidiff.Diff("/dev/null", path, "", content) + diff
	}
	return path, diff, nil
}
