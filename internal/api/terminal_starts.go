package api

import (
	"regexp"
	"sync"
)

// terminalIDRe matches a session ID a client may pick for its terminal. The
// ID names a file in the container, so nothing else is let through.
var terminalIDRe = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

// terminalStarts tracks the sessions being created under an ID their client
// picked. A pane can go away while its container still starts; its next
// connection then waits here for the session rather than finding none.
type terminalStarts struct {
	mu      sync.Mutex
	pending map[string]chan struct{}
}

// begin marks a session as starting, until the returned func is called. It
// reports false when one is already starting under that ID.
func (s *terminalStarts) begin(id string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pending[id]; ok {
		return nil, false
	}
	if s.pending == nil {
		s.pending = make(map[string]chan struct{})
	}
	started := make(chan struct{})
	s.pending[id] = started
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.pending, id)
		close(started)
	}, true
}

// wait returns once the session isn't starting any more, whether it did
// start or failed.
func (s *terminalStarts) wait(id string) {
	s.mu.Lock()
	started := s.pending[id]
	s.mu.Unlock()
	if started != nil {
		<-started
	}
}
