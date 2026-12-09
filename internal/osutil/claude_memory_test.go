package osutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ClaudeMemorySuite struct {
	suite.Suite
	home string
}

func TestClaudeMemorySuite(t *testing.T) {
	suite.Run(t, new(ClaudeMemorySuite))
}

func (s *ClaudeMemorySuite) SetupTest() {
	s.home = s.T().TempDir()
}

const (
	memRoot     = "/projects/app"
	memWorktree = "/projects/app/.worktrees/feat"
)

func (s *ClaudeMemorySuite) TestClaudeMemoryDir() {
	require.Equal(s.T(), "/h/.claude/projects/-projects-app/memory", ClaudeMemoryDir("/h", memRoot))
}

func (s *ClaudeMemorySuite) TestNothingToLink() {
	for _, tc := range []struct{ name, dir, root string }{
		{"no dir", "", memRoot},
		{"no root", memWorktree, ""},
		{"same dir", memRoot, memRoot + "/"},
	} {
		s.Run(tc.name, func() {
			linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, tc.dir, tc.root)
			require.NoError(s.T(), err)
			require.False(s.T(), linked)
		})
	}
}

func (s *ClaudeMemorySuite) requireLinked(link, target string) {
	got, err := os.Readlink(link)
	require.NoError(s.T(), err)
	require.Equal(s.T(), target, got)
	info, err := os.Stat(target)
	require.NoError(s.T(), err)
	require.True(s.T(), info.IsDir())
}

func (s *ClaudeMemorySuite) TestLinksMissingDir() {
	linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, memWorktree, memRoot)
	require.NoError(s.T(), err)
	require.True(s.T(), linked)
	s.requireLinked(ClaudeMemoryDir(s.home, memWorktree), ClaudeMemoryDir(s.home, memRoot))
}

func (s *ClaudeMemorySuite) TestReplacesEmptyDir() {
	link := ClaudeMemoryDir(s.home, memWorktree)
	require.NoError(s.T(), os.MkdirAll(link, 0o755))
	linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, memWorktree, memRoot)
	require.NoError(s.T(), err)
	require.True(s.T(), linked)
	s.requireLinked(link, ClaudeMemoryDir(s.home, memRoot))
}

func (s *ClaudeMemorySuite) TestKeepsSymlink() {
	link := ClaudeMemoryDir(s.home, memWorktree)
	require.NoError(s.T(), os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(s.T(), os.Symlink("/elsewhere", link))
	linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, memWorktree, memRoot)
	require.NoError(s.T(), err)
	require.False(s.T(), linked)
	got, err := os.Readlink(link)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/elsewhere", got)
}

func (s *ClaudeMemorySuite) TestKeepsDirWithNotes() {
	link := ClaudeMemoryDir(s.home, memWorktree)
	require.NoError(s.T(), os.MkdirAll(link, 0o755))
	require.NoError(s.T(), os.WriteFile(filepath.Join(link, "note.md"), []byte("x"), 0o644))
	linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, memWorktree, memRoot)
	require.ErrorIs(s.T(), err, ErrMemoryDirInUse)
	require.False(s.T(), linked)
	_, err = os.Stat(filepath.Join(link, "note.md"))
	require.NoError(s.T(), err)
}

func (s *ClaudeMemorySuite) TestRefusesFile() {
	link := ClaudeMemoryDir(s.home, memWorktree)
	require.NoError(s.T(), os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(s.T(), os.WriteFile(link, nil, 0o644))
	linked, err := LinkClaudeMemoryDir(RealSystem{}, s.home, memWorktree, memRoot)
	require.ErrorContains(s.T(), err, "is not a directory")
	require.False(s.T(), linked)
}

type mockMemoryFS struct{ mock.Mock }

func (m *mockMemoryFS) Lstat(name string) (os.FileInfo, error) {
	args := m.Called(name)
	info, _ := args.Get(0).(os.FileInfo)
	return info, args.Error(1)
}

func (m *mockMemoryFS) ReadDir(name string) ([]fs.DirEntry, error) {
	args := m.Called(name)
	entries, _ := args.Get(0).([]fs.DirEntry)
	return entries, args.Error(1)
}

func (m *mockMemoryFS) MkdirAll(path string, perm os.FileMode) error {
	return m.Called(path, perm).Error(0)
}

func (m *mockMemoryFS) Remove(name string) error { return m.Called(name).Error(0) }

func (m *mockMemoryFS) Symlink(oldname, newname string) error {
	return m.Called(oldname, newname).Error(0)
}

func (s *ClaudeMemorySuite) TestErrors() {
	boom := errors.New("boom")
	link := ClaudeMemoryDir("/h", memWorktree)
	target := ClaudeMemoryDir("/h", memRoot)
	dirInfo, err := os.Stat(s.home)
	require.NoError(s.T(), err)

	for _, tc := range []struct {
		name  string
		setup func(m *mockMemoryFS)
	}{
		{"read dir fails", func(m *mockMemoryFS) {
			m.On("Lstat", link).Return(dirInfo, nil)
			m.On("ReadDir", link).Return(nil, boom)
		}},
		{"target mkdir fails", func(m *mockMemoryFS) {
			m.On("Lstat", link).Return(nil, os.ErrNotExist)
			m.On("MkdirAll", target, os.FileMode(0o755)).Return(boom)
		}},
		{"remove fails", func(m *mockMemoryFS) {
			m.On("Lstat", link).Return(dirInfo, nil)
			m.On("ReadDir", link).Return([]fs.DirEntry{}, nil)
			m.On("MkdirAll", target, os.FileMode(0o755)).Return(nil)
			m.On("Remove", link).Return(boom)
		}},
		{"parent mkdir fails", func(m *mockMemoryFS) {
			m.On("Lstat", link).Return(nil, os.ErrNotExist)
			m.On("MkdirAll", target, os.FileMode(0o755)).Return(nil)
			m.On("MkdirAll", filepath.Dir(link), os.FileMode(0o755)).Return(boom)
		}},
		{"symlink fails", func(m *mockMemoryFS) {
			m.On("Lstat", link).Return(nil, os.ErrNotExist)
			m.On("MkdirAll", mock.Anything, os.FileMode(0o755)).Return(nil)
			m.On("Symlink", target, link).Return(boom)
		}},
	} {
		s.Run(tc.name, func() {
			m := new(mockMemoryFS)
			tc.setup(m)
			linked, err := LinkClaudeMemoryDir(m, "/h", memWorktree, memRoot)
			require.Error(s.T(), err)
			require.False(s.T(), linked)
			m.AssertExpectations(s.T())
		})
	}
}

func (s *RealSystemSuite) TestSymlink() {
	link := filepath.Join(s.dir, "link")
	require.NoError(s.T(), s.sys.Symlink("/target", link))
	got, err := os.Readlink(link)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/target", got)
	require.ErrorContains(s.T(), s.sys.Symlink("/target", "../link"), "disallowed traversal")
}
