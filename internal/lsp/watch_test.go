package lsp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type WatchSuite struct {
	suite.Suite
	fs     fstest.MapFS
	poller *Poller
}

func TestWatchSuite(t *testing.T) {
	suite.Run(t, new(WatchSuite))
}

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func (s *WatchSuite) SetupTest() {
	s.fs = fstest.MapFS{
		"main.go":                  {ModTime: t0},
		"go.mod":                   {ModTime: t0},
		"README.md":                {ModTime: t0},
		"pkg/a.go":                 {ModTime: t0},
		".git/x.go":                {ModTime: t0},
		"node_modules/m/x.go":      {ModTime: t0},
		"vendor/github.com/x/y.go": {ModTime: t0},
	}
	srv, _ := Lookup("go")
	s.poller = &Poller{FS: s.fs, Root: "/proj dir", Watches: srv.Watches, Interval: time.Millisecond, MaxFiles: 10}
}

func (s *WatchSuite) TestPollReportsChanges() {
	events, ok := s.poller.Poll()
	require.True(s.T(), ok)
	require.Empty(s.T(), events, "the first walk only records the tree")
	require.Len(s.T(), s.poller.seen, 3)

	s.fs["main.go"] = &fstest.MapFile{ModTime: t0.Add(time.Second)}
	s.fs["pkg/b.go"] = &fstest.MapFile{ModTime: t0}
	s.fs["README.md"] = &fstest.MapFile{ModTime: t0.Add(time.Second)}
	s.fs[".git/x.go"] = &fstest.MapFile{ModTime: t0.Add(time.Second)}
	delete(s.fs, "pkg/a.go")

	events, ok = s.poller.Poll()
	require.True(s.T(), ok)
	require.Equal(s.T(), []FileEvent{
		{URI: "file:///proj%20dir/main.go", Type: FileChanged},
		{URI: "file:///proj%20dir/pkg/a.go", Type: FileDeleted},
		{URI: "file:///proj%20dir/pkg/b.go", Type: FileCreated},
	}, events)

	events, _ = s.poller.Poll()
	require.Empty(s.T(), events)
}

func (s *WatchSuite) TestPollStopsPastMaxFiles() {
	s.poller.MaxFiles = 2
	_, ok := s.poller.Poll()
	require.False(s.T(), ok)
}

// errFS fails to stat or list some entries.
type errFS struct{ fstest.MapFS }

func (e errFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "bad" {
		return nil, errors.New("unreadable")
	}
	entries, err := e.MapFS.ReadDir(name)
	for i, d := range entries {
		if d.Name() == "gone.go" {
			entries[i] = goneEntry{d}
		}
	}
	return entries, err
}

type goneEntry struct{ fs.DirEntry }

func (goneEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrNotExist }

func (s *WatchSuite) TestPollSkipsUnreadable() {
	s.poller.FS = errFS{fstest.MapFS{
		"bad/x.go": {ModTime: t0},
		"gone.go":  {ModTime: t0},
		"ok.go":    {ModTime: t0},
	}}
	_, ok := s.poller.Poll()
	require.True(s.T(), ok)
	require.Equal(s.T(), []string{"ok.go"}, keys(s.poller.seen))
}

func keys(m map[string]time.Time) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// walkFS is a fresh tree on every walk: walk n has n+1 files, all just
// modified. Each walk opens "." once.
type walkFS struct{ walks atomic.Int32 }

func (w *walkFS) Open(name string) (fs.File, error) {
	if name == "." {
		w.walks.Add(1)
	}
	m := fstest.MapFS{}
	for i := range w.walks.Load() {
		m[fmt.Sprintf("f%d.go", i)] = &fstest.MapFile{ModTime: time.Now().Add(time.Duration(w.walks.Load()))}
	}
	return m.Open(name)
}

func (s *WatchSuite) TestRunEmitsUntilCancelled() {
	s.poller.FS = &walkFS{}
	s.poller.MaxFiles = 1000
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan []FileEvent, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.poller.Run(ctx, func(e []FileEvent) {
			select {
			case got <- e:
			default:
			}
		})
	}()
	require.NotEmpty(s.T(), <-got)
	cancel()
	<-done
}

func (s *WatchSuite) TestRunStopsPastMaxFiles() {
	s.poller.MaxFiles = 2
	s.poller.Run(context.Background(), func([]FileEvent) { s.Fail("no events") })

	// The tree grows a file a walk: past MaxFiles on the third.
	s.poller.FS = &walkFS{}
	s.poller.seen = nil
	s.poller.Run(context.Background(), func([]FileEvent) {})
}
