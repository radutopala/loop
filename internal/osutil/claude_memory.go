package osutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ClaudeMemoryFS is the file system LinkClaudeMemoryDir works through;
// RealSystem implements it.
type ClaudeMemoryFS interface {
	Lstat(name string) (os.FileInfo, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	MkdirAll(path string, perm os.FileMode) error
	Remove(name string) error
	Symlink(oldname, newname string) error
}

// ErrMemoryDirInUse reports a worktree auto-memory dir that already holds
// notes, which LinkClaudeMemoryDir leaves alone.
var ErrMemoryDirInUse = errors.New("auto-memory dir holds notes")

// ClaudeMemoryDir returns the auto-memory dir Claude Code keeps, under home,
// for the project in dirPath.
func ClaudeMemoryDir(home, dirPath string) string {
	return filepath.Join(home, ".claude", "projects", EncodeClaudeProjectPath(dirPath), "memory")
}

// LinkClaudeMemoryDir makes the auto-memory dir of dir, a worktree of root,
// a symlink to root's. Claude Code shares root's dir with the worktree only
// when git resolves the worktree to root; when it doesn't (git failing, or
// the worktree turned into a clone of its own), the agent would write notes
// to a dir of the worktree's own, which root's sessions never read. A
// missing or empty dir is replaced by the link; a symlink is kept, wherever
// it points; a dir holding notes is kept and reported with
// ErrMemoryDirInUse. It returns whether it made the link.
func LinkClaudeMemoryDir(fsys ClaudeMemoryFS, home, dir, root string) (bool, error) {
	if dir == "" || root == "" || filepath.Clean(dir) == filepath.Clean(root) {
		return false, nil
	}
	target := ClaudeMemoryDir(home, root)
	link := ClaudeMemoryDir(home, dir)
	info, err := fsys.Lstat(link)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
		if !info.IsDir() {
			return false, fmt.Errorf("%s is not a directory", link)
		}
		if entries, err := fsys.ReadDir(link); err != nil || len(entries) > 0 {
			return false, fmt.Errorf("%w: %s", ErrMemoryDirInUse, link)
		}
	}
	if err := fsys.MkdirAll(target, 0o755); err != nil {
		return false, err
	}
	if err == nil {
		if err := fsys.Remove(link); err != nil {
			return false, err
		}
	} else if err := fsys.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return false, err
	}
	if err := fsys.Symlink(target, link); err != nil {
		return false, err
	}
	return true, nil
}
