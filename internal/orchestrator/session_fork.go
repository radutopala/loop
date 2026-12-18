package orchestrator

// SessionForker copies session sessionID's transcript from srcDir's project
// to dstDir's under a new id, cut after transcript entry cut when that's set,
// and returns the new id (see transcript.Forker).
type SessionForker interface {
	Fork(srcDir, sessionID, dstDir, cut string) (string, error)
}

// copySession gives a new thread in dir its own copy of its parent's session
// sessionID. A failed copy keeps the parent's id: the thread's first run then
// forks it (see prepareAgentRequest), so it still never writes into the
// parent's conversation.
func (o *Orchestrator) copySession(dir, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	newID, err := o.forker.Fork(dir, sessionID, dir, "")
	if err != nil {
		o.logger.Warn("copying the parent's session", "error", err, "session_id", sessionID)
		return sessionID
	}
	return newID
}
