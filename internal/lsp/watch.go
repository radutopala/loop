package lsp

import (
	"context"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// LSP's FileChangeType.
const (
	FileCreated = 1
	FileChanged = 2
	FileDeleted = 3
)

// FileEvent is one entry of workspace/didChangeWatchedFiles.
type FileEvent struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

// DefaultPollInterval is how often a Poller looks for changes.
const DefaultPollInterval = 2 * time.Second

// MaxPolledFiles caps the files one Poller tracks. A tree past it stops
// being polled: its server sees only the editor's own edits.
const MaxPolledFiles = 50000

// skippedDirs are never walked: VCS data, dependency and build output that
// the servers index from their own caches, or don't need.
var skippedDirs = []string{"node_modules", "target", "vendor", "venv", "__pycache__", "dist", "build"}

// Poller finds the files under a project that changed on disk, for the
// servers that don't watch files themselves (gopls, rust-analyzer). Agents
// edit files from their own containers, so the server can't learn of it
// any other way.
//
// It polls rather than subscribing to file events: a project is a whole
// tree, and kqueue (macOS) holds a descriptor per watched file. A walk that
// stats a few thousand source files every couple of seconds costs far less.
type Poller struct {
	// FS is the project tree; Root is its path, for the URIs.
	FS   fs.FS
	Root string
	// Watches picks the files to track.
	Watches func(name string) bool
	// Interval is the time between walks.
	Interval time.Duration
	// MaxFiles caps the tracked files.
	MaxFiles int

	seen map[string]time.Time
}

// Run walks the tree every Interval and calls emit with the changes since
// the walk before, until ctx ends or the tree outgrows MaxFiles. The first
// walk only records the tree.
func (p *Poller) Run(ctx context.Context, emit func([]FileEvent)) {
	if _, ok := p.Poll(); !ok {
		return
	}
	t := time.NewTicker(p.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			events, ok := p.Poll()
			if !ok {
				return
			}
			if len(events) > 0 {
				emit(events)
			}
		}
	}
}

// Poll walks the tree once and returns what changed since the last walk.
// It reports false once the tree is past MaxFiles.
func (p *Poller) Poll() ([]FileEvent, bool) {
	now := map[string]time.Time{}
	tooMany := false
	_ = fs.WalkDir(p.FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if name != "." && (strings.HasPrefix(d.Name(), ".") || slices.Contains(skippedDirs, d.Name())) {
				return fs.SkipDir
			}
			return nil
		}
		if !p.Watches(name) {
			return nil
		}
		if len(now) >= p.MaxFiles {
			tooMany = true
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		now[name] = info.ModTime()
		return nil
	})
	if tooMany {
		return nil, false
	}
	first := p.seen == nil
	var events []FileEvent
	if !first {
		for name, mod := range now {
			old, ok := p.seen[name]
			switch {
			case !ok:
				events = append(events, FileEvent{URI: p.uri(name), Type: FileCreated})
			case !old.Equal(mod):
				events = append(events, FileEvent{URI: p.uri(name), Type: FileChanged})
			}
		}
		for name := range p.seen {
			if _, ok := now[name]; !ok {
				events = append(events, FileEvent{URI: p.uri(name), Type: FileDeleted})
			}
		}
	}
	p.seen = now
	slices.SortFunc(events, func(a, b FileEvent) int { return strings.Compare(a.URI, b.URI) })
	return events, true
}

// uri is the file URI of name, a path under Root.
func (p *Poller) uri(name string) string {
	return FileURI(path.Join(p.Root, name))
}

// FileURI is the file:// URI of an absolute path.
func FileURI(p string) string {
	return (&url.URL{Scheme: "file", Path: p}).String()
}
