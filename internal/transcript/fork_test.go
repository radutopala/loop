package transcript

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ForkSuite struct {
	suite.Suite
	home string
	f    *Forker
}

func TestForkSuite(t *testing.T) {
	suite.Run(t, new(ForkSuite))
}

const (
	forkSrcDir = "/work/project"
	forkDstDir = "/work/project/.worktrees/wt"
	forkSrcID  = "src-session"
	forkNewID  = "new-session"
)

// forkLines is a transcript of two turns and a last line still being
// written.
const forkLines = `{"type":"user","uuid":"u1","sessionId":"src-session"}
{"type":"assistant","uuid":"a1","parentUuid":"u1"}
{"type":"user","uuid":"u2","parentUuid":"a1"}
{"type":"assistant","uuid":"a2","parentUuid":"u2"}
{"type":"assistant","uu`

func (s *ForkSuite) SetupTest() {
	s.home = s.T().TempDir()
	s.f = &Forker{
		Home:  func() (string, error) { return s.home, nil },
		NewID: func() string { return forkNewID },
		Clone: func(string, string) error { return errors.ErrUnsupported },
	}
}

func (s *ForkSuite) path(dir, id string) string {
	p, err := Path(s.home, dir, id)
	require.NoError(s.T(), err)
	return p
}

func (s *ForkSuite) writeSource(data string) {
	src := s.path(forkSrcDir, forkSrcID)
	require.NoError(s.T(), os.MkdirAll(filepath.Dir(src), 0o700))
	require.NoError(s.T(), os.WriteFile(src, []byte(data), 0o600))
}

func (s *ForkSuite) read(dir, id string) string {
	data, err := os.ReadFile(s.path(dir, id))
	require.NoError(s.T(), err)
	return string(data)
}

func (s *ForkSuite) TestCopies() {
	const twoTurns = `{"type":"user","uuid":"u1","sessionId":"src-session"}
{"type":"assistant","uuid":"a1","parentUuid":"u1"}
{"type":"user","uuid":"u2","parentUuid":"a1"}
{"type":"assistant","uuid":"a2","parentUuid":"u2"}
`
	const oneTurn = `{"type":"user","uuid":"u1","sessionId":"src-session"}
{"type":"assistant","uuid":"a1","parentUuid":"u1"}
`
	cases := []struct {
		name   string
		dstDir string
		cut    string
		clone  func(src, dst string) error
		want   string
	}{
		{name: "whole session, partial last line left out", dstDir: forkSrcDir, want: twoTurns},
		{name: "cut at a turn", dstDir: forkSrcDir, cut: "a1", want: oneTurn},
		{name: "cut on a parent link only", dstDir: forkSrcDir, cut: "u2x", want: twoTurns},
		{name: "cut the transcript doesn't have", dstDir: forkSrcDir, cut: "nope", want: twoTurns},
		{name: "into another dir", dstDir: forkDstDir, cut: "a1", want: oneTurn},
		{
			name: "cloned, then cut back", dstDir: forkSrcDir, cut: "a1", want: oneTurn,
			clone: func(src, dst string) error {
				data, err := os.ReadFile(src)
				if err != nil {
					return err
				}
				return os.WriteFile(dst, data, 0o600)
			},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			if tc.clone != nil {
				s.f.Clone = tc.clone
			}
			s.writeSource(forkLines)
			id, err := s.f.Fork(forkSrcDir, forkSrcID, tc.dstDir, tc.cut)
			s.Require().NoError(err)
			s.Equal(forkNewID, id)
			s.Equal(tc.want, s.read(tc.dstDir, forkNewID))
			s.Equal(forkLines, s.read(forkSrcDir, forkSrcID))
			s.NoFileExists(s.path(tc.dstDir, forkNewID) + ".partial")
		})
	}
}

func (s *ForkSuite) TestFails() {
	dst := func(s *ForkSuite) string { return s.path(forkSrcDir, forkNewID) }
	cases := []struct {
		name   string
		setup  func(s *ForkSuite)
		id     string
		dstDir string
		want   string
	}{
		{
			name:  "no home",
			setup: func(s *ForkSuite) { s.f.Home = func() (string, error) { return "", errors.New("no home") } },
			id:    forkSrcID, want: "getting home dir: no home",
		},
		{name: "invalid session id", setup: func(*ForkSuite) {}, id: "..", want: "invalid session id"},
		{
			name:  "invalid new id",
			setup: func(s *ForkSuite) { s.f.NewID = func() string { return "" } },
			id:    forkSrcID, want: "invalid session id",
		},
		{name: "no transcript", setup: func(*ForkSuite) {}, id: forkSrcID, want: "opening the session transcript"},
		{
			name: "transcript unreadable",
			setup: func(s *ForkSuite) {
				require.NoError(s.T(), os.MkdirAll(s.path(forkSrcDir, forkSrcID), 0o700))
			},
			id: forkSrcID, want: "reading the session transcript",
		},
		{
			name:  "empty transcript",
			setup: func(s *ForkSuite) { s.writeSource(`{"type":"user"`) },
			id:    forkSrcID, want: "the session transcript is empty",
		},
		{
			name: "transcript dir can't be made",
			setup: func(s *ForkSuite) {
				s.writeSource(forkLines)
				dir := filepath.Dir(s.path(forkDstDir, forkNewID))
				require.NoError(s.T(), os.WriteFile(dir, nil, 0o600))
			},
			id: forkSrcID, dstDir: forkDstDir, want: "creating the transcript dir",
		},
		{
			name: "copy can't be created",
			setup: func(s *ForkSuite) {
				s.writeSource(forkLines)
				s.f.Clone = func(_, dst string) error {
					require.NoError(s.T(), os.Mkdir(dst, 0o700))
					return errors.ErrUnsupported
				}
			},
			id: forkSrcID, want: "copying the session transcript",
		},
		{
			name: "clone can't be cut back",
			setup: func(s *ForkSuite) {
				s.writeSource(forkLines)
				s.f.Clone = func(_, dst string) error { return os.Mkdir(dst, 0o700) }
			},
			id: forkSrcID, want: "copying the session transcript",
		},
		{
			name: "copy can't be put in place",
			setup: func(s *ForkSuite) {
				s.writeSource(forkLines)
				require.NoError(s.T(), os.MkdirAll(filepath.Join(dst(s), "x"), 0o700))
			},
			id: forkSrcID, want: "copying the session transcript",
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			tc.setup(s)
			dstDir := cmp.Or(tc.dstDir, forkSrcDir)
			id, err := s.f.Fork(forkSrcDir, tc.id, dstDir, "")
			s.Require().ErrorContains(err, tc.want)
			s.Empty(id)
			s.NoFileExists(s.path(dstDir, forkNewID) + ".partial")
		})
	}
}

func (s *ForkSuite) TestCutOffsetReadError() {
	_, err := cutOffset(iotest.ErrReader(errors.New("boom")), "")
	s.EqualError(err, "boom")
}

func (s *ForkSuite) TestNewForker() {
	f := NewForker()
	s.NotEmpty(f.NewID())
	home, err := f.Home()
	s.Require().NoError(err)
	s.NotEmpty(home)
	// The platform's clone, or the copy it falls back to, makes the fork.
	f.Home = s.f.Home
	s.writeSource(forkLines)
	id, err := f.Fork(forkSrcDir, forkSrcID, forkSrcDir, "a1")
	s.Require().NoError(err)
	s.Equal(`{"type":"user","uuid":"u1","sessionId":"src-session"}
{"type":"assistant","uuid":"a1","parentUuid":"u1"}
`, s.read(forkSrcDir, id))
}
