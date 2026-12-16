package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"sync"
	"time"
)

// StartFunc starts cmd in a container's workDir, talking over stdio.
type StartFunc func(ctx context.Context, containerID string, cmd, env []string, workDir string) (Process, error)

// Availability values Status reports.
const (
	Available    = "available"
	NotInstalled = "not_installed"
)

// ErrNotInstalled is returned for a server missing from the container's
// image.
var ErrNotInstalled = errors.New("lsp: server not installed in the image")

// ErrUnknownLanguage is returned for a language with no server.
var ErrUnknownLanguage = errors.New("lsp: unknown language")

// Manager starts servers in containers and remembers which servers each
// container has.
type Manager struct {
	start  StartFunc
	logger *slog.Logger
	// dirFS opens a project tree for its Poller.
	dirFS func(dir string) fs.FS
	// pollInterval and shutdownTimeout are the Poller's and the Session's.
	pollInterval    time.Duration
	shutdownTimeout time.Duration

	mu    sync.Mutex
	found map[string]map[string]bool // container id → binaries on its PATH
}

// NewManager returns a Manager that starts servers with start.
func NewManager(start StartFunc, dirFS func(dir string) fs.FS, logger *slog.Logger) *Manager {
	return &Manager{
		start:           start,
		logger:          logger,
		dirFS:           dirFS,
		pollInterval:    DefaultPollInterval,
		shutdownTimeout: DefaultShutdownTimeout,
		found:           map[string]map[string]bool{},
	}
}

// Status reports, for each language, whether the container's image has
// its server.
func (m *Manager) Status(ctx context.Context, containerID string) (map[string]string, error) {
	found, err := m.binaries(ctx, containerID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range servers() {
		out[s.Language] = NotInstalled
		if found[s.Binary] {
			out[s.Language] = Available
		}
	}
	return out, nil
}

// binaries probes a container for the servers' binaries, once per
// container: its image doesn't change while it runs.
func (m *Manager) binaries(ctx context.Context, containerID string) (map[string]bool, error) {
	m.mu.Lock()
	found, ok := m.found[containerID]
	m.mu.Unlock()
	if ok {
		return found, nil
	}
	p, err := m.start(ctx, containerID, probeCmd(), nil, "")
	if err != nil {
		return nil, fmt.Errorf("probing servers: %w", err)
	}
	defer func() { _ = p.Close() }()
	_ = p.CloseStdin()
	go func() { _, _ = io.Copy(io.Discard, p.Stderr()) }()
	out, err := io.ReadAll(io.LimitReader(p.Stdout(), 64*1024))
	if err != nil {
		return nil, fmt.Errorf("probing servers: %w", err)
	}
	found = parseProbe(string(out))
	m.mu.Lock()
	m.found[containerID] = found
	m.mu.Unlock()
	return found, nil
}

// Serve runs language's server in the container, in workDir, for conn,
// until conn closes, ctx ends or the server exits. It tells the server of
// the files that change on disk under workDir and under extraDirs, the
// editor's other workspace folders.
func (m *Manager) Serve(ctx context.Context, conn Conn, containerID, workDir string, extraDirs []string, language string) error {
	srv, ok := Lookup(language)
	if !ok {
		return ErrUnknownLanguage
	}
	found, err := m.binaries(ctx, containerID)
	if err != nil {
		return err
	}
	if !found[srv.Binary] {
		return ErrNotInstalled
	}
	p, err := m.start(ctx, containerID, srv.Cmd(), srv.Env, workDir)
	if err != nil {
		return fmt.Errorf("starting %s: %w", srv.Binary, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	changes := make(chan []FileEvent, 1)
	for _, dir := range append([]string{workDir}, extraDirs...) {
		poller := &Poller{FS: m.dirFS(dir), Root: dir, Watches: srv.Watches, Interval: m.pollInterval, MaxFiles: MaxPolledFiles}
		go poller.Run(ctx, forward(ctx, changes))
	}
	s := &Session{
		Conn:            conn,
		Proc:            p,
		Logger:          m.logger.With("language", language, "container", containerID),
		Changes:         changes,
		ShutdownTimeout: m.shutdownTimeout,
	}
	return s.Run(ctx)
}

// forward returns an emit that hands events to changes, or gives up once
// ctx ends.
func forward(ctx context.Context, changes chan<- []FileEvent) func([]FileEvent) {
	return func(events []FileEvent) {
		select {
		case changes <- events:
		case <-ctx.Done():
		}
	}
}
