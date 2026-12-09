package osutil

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// RealSystem delegates to real OS calls. Consumer packages define their own
// narrow interfaces that RealSystem satisfies via structural typing.
type RealSystem struct{}

// safePath cleans `name` and rejects any result that still contains a ".."
// traversal segment. Returning the cleaned path keeps the compiler's taint
// analysis (and CodeQL) happy: callers use this single validated value in
// their subsequent OS call.
func safePath(name string) (string, error) {
	clean := filepath.Clean(name)
	if strings.Contains(clean, "..") {
		return "", fmt.Errorf("path contains disallowed traversal: %s", clean)
	}
	return clean, nil
}

func (RealSystem) Stat(name string) (os.FileInfo, error) {
	clean, err := safePath(name)
	if err != nil {
		return nil, err
	}
	return os.Stat(clean)
}
func (RealSystem) Lstat(name string) (os.FileInfo, error) {
	clean, err := safePath(name)
	if err != nil {
		return nil, err
	}
	return os.Lstat(clean)
}
func (RealSystem) ReadFile(name string) ([]byte, error) {
	clean, err := safePath(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(clean)
}
func (RealSystem) WriteFile(name string, data []byte, perm os.FileMode) error {
	clean, err := safePath(name)
	if err != nil {
		return err
	}
	return os.WriteFile(clean, data, perm)
}
func (RealSystem) ReadDir(name string) ([]fs.DirEntry, error) {
	clean, err := safePath(name)
	if err != nil {
		return nil, err
	}
	return os.ReadDir(clean)
}
func (RealSystem) Remove(name string) error {
	clean, err := safePath(name)
	if err != nil {
		return err
	}
	return os.Remove(clean)
}
func (RealSystem) RemoveAll(path string) error {
	clean, err := safePath(path)
	if err != nil {
		return err
	}
	return os.RemoveAll(clean)
}

func (RealSystem) Open(name string) (*os.File, error) {
	clean, err := safePath(name)
	if err != nil {
		return nil, err
	}
	return os.Open(clean)
}
func (RealSystem) MkdirAll(path string, perm os.FileMode) error {
	clean, err := safePath(path)
	if err != nil {
		return err
	}
	return os.MkdirAll(clean, perm)
}

// Symlink creates newname as a symlink to oldname. Only newname is checked
// for traversal: oldname is the link's content, not a path opened here.
func (RealSystem) Symlink(oldname, newname string) error {
	clean, err := safePath(newname)
	if err != nil {
		return err
	}
	return os.Symlink(oldname, clean)
}
func (RealSystem) Readlink(name string) (string, error)         { return os.Readlink(name) }
func (RealSystem) UserHomeDir() (string, error)                 { return os.UserHomeDir() }
func (RealSystem) Getenv(key string) string                     { return os.Getenv(key) }
func (RealSystem) Getuid() int                                  { return os.Getuid() }
func (RealSystem) Getgid() int                                  { return os.Getgid() }
func (RealSystem) EvalSymlinks(path string) (string, error)     { return filepath.EvalSymlinks(path) }
func (RealSystem) WalkDir(root string, fn fs.WalkDirFunc) error { return filepath.WalkDir(root, fn) }
func (RealSystem) ExecCommandOutput(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).Output()
}
func (RealSystem) Getwd() (string, error)                    { return os.Getwd() }
func (RealSystem) Executable() (string, error)               { return os.Executable() }
func (RealSystem) Chmod(name string, mode os.FileMode) error { return os.Chmod(name, mode) }

// Rename refuses a path that holds a ".." element after cleaning, like the
// other path methods: either side could otherwise leave the dir it was
// built under.
func (RealSystem) Rename(oldpath, newpath string) error {
	cleanOld, err := safePath(oldpath)
	if err != nil {
		return err
	}
	cleanNew, err := safePath(newpath)
	if err != nil {
		return err
	}
	return os.Rename(cleanOld, cleanNew)
}
func (RealSystem) CreateTemp(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}

// maxClaudeProjectName is the longest project directory name Claude Code
// keeps whole; longer names are cut and given a hash suffix.
const maxClaudeProjectName = 200

// EncodeClaudeProjectPath encodes a directory path the same way Claude Code
// names its ~/.claude/projects directories: every character other than
// A-Z, a-z and 0-9 becomes "-", counted in UTF-16 code units as JavaScript
// does. A name over 200 units is cut to 200 and followed by "-" and the
// path's hash (see claudePathHash).
func EncodeClaudeProjectPath(dirPath string) string {
	units := utf16.Encode([]rune(dirPath))
	var b strings.Builder
	b.Grow(len(units))
	for _, u := range units {
		switch {
		case u >= 'a' && u <= 'z', u >= 'A' && u <= 'Z', u >= '0' && u <= '9':
			b.WriteByte(byte(u))
		default:
			b.WriteByte('-')
		}
	}
	name := b.String()
	if len(name) <= maxClaudeProjectName {
		return name
	}
	return name[:maxClaudeProjectName] + "-" + claudePathHash(units)
}

// claudePathHash is Claude Code's suffix hash for long project names: the
// Java-style string hash (h = h*31 + unit, wrapping at 32 bits) over the
// path's UTF-16 code units, made non-negative and written in base 36.
func claudePathHash(units []uint16) string {
	var h int32
	for _, u := range units {
		h = h*31 + int32(u)
	}
	n := int64(h)
	if n < 0 {
		n = -n
	}
	return strconv.FormatInt(n, 36)
}
