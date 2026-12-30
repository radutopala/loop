package agentgate

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/radutopala/loop/internal/types"
)

// Bot renders approval prompts for one transport (Discord/Slack/Local).
type Bot interface {
	SendApproval(ctx context.Context, channelID string, req ApprovalRequest) (messageID string, err error)
	RemoveApproval(ctx context.Context, channelID, messageID string) error
}

// BotRouter resolves the Bot for a given channel. Returns nil if the channel
// has no bound bot (which Manager treats as deny).
type BotRouter interface {
	For(channelID string) Bot
}

// ApprovalRequest is handed to Manager.Request. ID is assigned by the manager
// when empty; the bot echoes it so the click-handler can correlate.
// CacheKey of "" disables caching for this request. It keys "Allow for
// session" and "Deny for session". BurstKey keys the few-second memo of a
// once-scoped decision (see burstCacheTTL); empty, CacheKey keys it too.
//
// Details carries optional structured key/value fields the renderer can show
// alongside Target — e.g. {"image": "alpine", "binds": "/etc:/host-etc:ro"}
// for a "POST /containers/create" approval. Order is not preserved across
// JSON transit, so renderers should sort keys for stable display.
//
// Source identifies which process originated the request inside the agent
// container, so the renderer can target the right UI surface:
//   - "chat" — the chat agent (container entrypoint, PID 1 ancestor).
//   - "terminal:<leafId>" — the terminal pane whose exec carried
//     LOOP_TERMINAL_LEAF=<leafId> (set by the WS handler when the FE creates
//     an agent-pane terminal). Multiple panes in the same container produce
//     distinct leafIds, so each pane only shows its own approval cards.
//
// OnPrompt, when non-nil, is invoked by the Approver immediately before the
// prompt is dispatched. For *Manager (in-process), the call happens after
// cache and rate-limit checks pass, so cache hits and rate-limited denies
// never produce a "request" audit entry. For httpapprover (cross-process),
// the call happens before the HTTP POST — the server-side cache/rate-limit
// status is unknown to the caller, so a "request" entry may fire even for
// a cache hit. Callers should treat the OnPrompt firing as "the agent
// intended to prompt", not as a strict pre-prompt-only signal.
type ApprovalRequest struct {
	ID       string
	Kind     string
	Target   string
	Source   string
	Message  string
	CacheKey string
	BurstKey string
	Details  map[string]string
	OnPrompt func()

	// ExpiresAt is stamped by Manager.Request from its approval timeout so
	// transports (and ultimately the FE card) know the request's deadline.
	ExpiresAt time.Time
}

// Outcome is what Request returns. Decision is always Allow or Deny.
// Reason is an operator-facing tag when the decision didn't come from a user
// click (cache-hit, bot-error, rate-limit, context cancel).
type Outcome struct {
	Decision    types.Decision
	Actor       string
	FromCache   bool
	RateLimited bool
	Reason      string
}

// User decisions that may be reported via Resolve.
const (
	DecisionOnce        = "once"
	DecisionSession     = "session"
	DecisionDeny        = "deny"
	DecisionDenySession = "deny-session"
)

// actorContainerGone is the actor of the denials Shutdown gives.
const actorContainerGone = "container-gone"

// reasonTimeout is the Reason of a denial nobody answered in time.
const reasonTimeout = "timeout"

// ErrNoSuchRequest is returned by Resolve for an unknown reqID (late click or
// already resolved).
var ErrNoSuchRequest = errors.New("agentgate: no pending approval for request ID")

// PendingApproval is the read-only view of an in-flight approval, returned by
// Manager.ListPending. The FE uses these to rehydrate gateApprovals after a
// WS reconnect or renderer reload, and the electron-main bouncer uses the
// req_id set to reconcile its dock-bounce list.
type PendingApproval struct {
	ReqID     string
	ChannelID string
	Kind      string
	Target    string
	Source    string
	Message   string
	Details   map[string]string
	ExpiresAt time.Time
}

// Manager coordinates approval prompts, per-container decision cache, and
// rate limits. One Manager per container; lifecycle = container lifecycle.
type Manager struct {
	bots   BotRouter
	limits types.RateLimits
	now    func() time.Time
	idGen  func() string

	mu           sync.Mutex
	cache        map[string]types.Decision
	burst        map[string]burstEntry
	burstTTL     time.Duration // burst-memo lifetime; see burstCacheTTL
	pending      map[string]*pendingEntry
	totalPrompts int
	timeout      time.Duration // prompt deadline; see ApprovalTimeout
	recent       []time.Time
	totalTripped bool
}

// burstEntry is a short-lived memo of a once-scoped decision, used to collapse
// a burst of identical traps into a single prompt. See burstCacheTTL.
type burstEntry struct {
	decision types.Decision
	expires  time.Time
}

// pendingEntry is the internal record of an in-flight approval — the
// resolution channel plus the metadata needed to surface the request to a
// reconnecting FE via ListPending.
type pendingEntry struct {
	ch        chan resolution
	channelID string
	req       ApprovalRequest
}

type resolution struct {
	decision string
	actor    string
}

// ApprovalTimeout bounds how long a prompt waits for a decision before the
// gate denies it. Daemon-authoritative: the container-side caller may give up
// on its own schedule, but the daemon resolves (and retracts the card) at
// this deadline regardless, so the FE never shows a live card for a dead
// request.
const ApprovalTimeout = 10 * time.Minute

// burstCacheTTL is how long a once-scoped decision ("Allow once" / "Deny") is
// remembered so an immediately-repeated identical request reuses it instead of
// prompting again.
//
// Why this exists: a single logical command can trap the gate many times. The
// common case is a PATH search — anything launched through a wrapper such as
// timeout(1), env(1) or nohup(1) is resolved with execvp(3), which issues one
// execve(2) per PATH entry until one succeeds. Each of those probes carries
// byte-identical argv, so each produced its own approval card and one
// `timeout 110 git push …` could stack ten of them. Bare `git push` traps once
// because the shell stats its way to the absolute path first.
//
// The window only has to span the burst itself (probes arrive ~1ms apart), so
// it is deliberately short: a genuinely new invocation a few seconds later
// still prompts. The trade-off is that a script re-running the same command
// inside the window rides the first decision — which is why this is measured
// in seconds, not minutes, and why "Allow for session" remains the only way to
// stop being asked at all.
const burstCacheTTL = 5 * time.Second

// NewManager constructs a Manager. Zero-valued RateLimits fields disable that cap.
func NewManager(bots BotRouter, limits types.RateLimits) *Manager {
	return &Manager{
		bots:     bots,
		limits:   limits,
		timeout:  ApprovalTimeout,
		burstTTL: burstCacheTTL,
		now:      time.Now,
		idGen:    randomID,
		cache:    map[string]types.Decision{},
		burst:    map[string]burstEntry{},
		pending:  map[string]*pendingEntry{},
	}
}

// Request prompts the user (or returns a cached / rate-limited result).
// Outcome.Decision is always Allow or Deny — never Approve.
func (m *Manager) Request(ctx context.Context, channelID string, req ApprovalRequest) Outcome {
	cacheKey, burstKey := requestCacheKeys(req)
	if cacheKey != "" {
		if out, ok := m.lookupCached(cacheKey, burstKey); ok {
			return out
		}
	}

	if out, ok := m.checkLimits(); !ok {
		return out
	}

	id := req.ID
	if id == "" {
		id = m.idGen()
	}
	req.ID = id
	// Enforce the deadline daemon-side and stamp it on the request so the
	// transports can surface it: the card knows when it dies.
	if m.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.timeout)
		defer cancel()
		req.ExpiresAt = m.now().Add(m.timeout)
	}
	ch := make(chan resolution, 1)
	entry := &pendingEntry{ch: ch, channelID: channelID, req: req}

	m.mu.Lock()
	m.pending[id] = entry
	m.totalPrompts++
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.pending, id)
		m.mu.Unlock()
	}()

	bot := m.bots.For(channelID)
	if bot == nil {
		return Outcome{Decision: types.DecisionDeny, Reason: "no-bot"}
	}
	if req.OnPrompt != nil {
		req.OnPrompt()
	}
	msgID, err := bot.SendApproval(ctx, channelID, req)
	if err != nil {
		return Outcome{Decision: types.DecisionDeny, Reason: "bot-send-failed"}
	}

	select {
	case r := <-entry.ch:
		_ = bot.RemoveApproval(ctx, channelID, msgID)
		return m.applyResolution(cacheKey, burstKey, r)
	case <-ctx.Done():
		// RemoveApproval broadcasts gate.approval_resolved so the FE
		// retracts the card; use a fresh context since ours is done.
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = bot.RemoveApproval(rmCtx, channelID, msgID)
		rmCancel()
		reason := "cancelled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = reasonTimeout
		}
		return Outcome{Decision: types.DecisionDeny, Reason: reason}
	}
}

// Shutdown drains every pending approval by pushing a deny resolution onto
// its channel. Each blocked Request goroutine then runs its own deferred
// cleanup — including bot.RemoveApproval, which broadcasts
// gate.approval_resolved so the desktop UI can dismiss the card and the
// electron-main dock-bounce loop can drop the request id.
//
// Called by MultiManagerResolver.Remove on container teardown. Without this
// path, a container that exits while a prompt is open leaves the FE/electron
// state stuck on a phantom approval until the user quits the app.
//
// Sends are non-blocking via select/default because each pending channel is
// buffered (cap 1) and may already hold a pending resolution from a
// concurrent click.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	pending := m.pending
	m.pending = map[string]*pendingEntry{}
	m.mu.Unlock()
	for _, entry := range pending {
		select {
		case entry.ch <- resolution{decision: DecisionDeny, actor: actorContainerGone}:
		default:
		}
	}
}

// Resolve records a user decision for reqID. decision must be one of
// DecisionOnce, DecisionSession, DecisionDeny, DecisionDenySession.
func (m *Manager) Resolve(reqID, decision, actorID string) error {
	switch decision {
	case DecisionOnce, DecisionSession, DecisionDeny, DecisionDenySession:
	default:
		return fmt.Errorf("agentgate: unknown decision %q", decision)
	}
	m.mu.Lock()
	entry, ok := m.pending[reqID]
	if ok {
		delete(m.pending, reqID)
	}
	m.mu.Unlock()
	if !ok {
		return ErrNoSuchRequest
	}
	entry.ch <- resolution{decision: decision, actor: actorID}
	return nil
}

// ListPending returns a snapshot of all in-flight approvals on this Manager.
// Result is a copy, safe to use without holding any lock. Order is not
// stable across calls.
func (m *Manager) ListPending() []PendingApproval {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PendingApproval, 0, len(m.pending))
	for id, e := range m.pending {
		out = append(out, PendingApproval{
			ReqID:     id,
			ChannelID: e.channelID,
			Kind:      e.req.Kind,
			Target:    e.req.Target,
			Source:    e.req.Source,
			Message:   e.req.Message,
			Details:   e.req.Details,
			ExpiresAt: e.req.ExpiresAt,
		})
	}
	return out
}

// checkLimits enforces rate caps. On block, returns (denial-outcome, false).
// On pass, increments the per-minute counter and returns (zero, true).
func (m *Manager) checkLimits() (Outcome, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.totalTripped {
		return Outcome{Decision: types.DecisionDeny, RateLimited: true, Reason: "rate-limit-total"}, false
	}
	if m.limits.Total > 0 && m.totalPrompts >= m.limits.Total {
		m.totalTripped = true
		return Outcome{Decision: types.DecisionDeny, RateLimited: true, Reason: "rate-limit-total"}, false
	}
	if m.limits.Pending > 0 && len(m.pending) >= m.limits.Pending {
		return Outcome{Decision: types.DecisionDeny, RateLimited: true, Reason: "rate-limit-pending"}, false
	}
	if m.limits.PerMinute > 0 {
		cutoff := m.now().Add(-time.Minute)
		i := 0
		for i < len(m.recent) && m.recent[i].Before(cutoff) {
			i++
		}
		m.recent = m.recent[i:]
		if len(m.recent) >= m.limits.PerMinute {
			return Outcome{Decision: types.DecisionDeny, RateLimited: true, Reason: "rate-limit-per-minute"}, false
		}
		m.recent = append(m.recent, m.now())
	}
	return Outcome{}, true
}

// scopedCacheKey namespaces a request's CacheKey by its Kind, so a decision
// remembered for one kind of trap (a file path, say) never answers another
// (a docker request whose key happens to spell the same string).
func scopedCacheKey(kind, key string) string {
	return kind + "\x00" + key
}

// requestCacheKeys returns req's scoped session and burst keys. Both are
// empty when req isn't cacheable.
func requestCacheKeys(req ApprovalRequest) (cacheKey, burstKey string) {
	if req.CacheKey == "" {
		return "", ""
	}
	return scopedCacheKey(req.Kind, req.CacheKey), scopedCacheKey(req.Kind, cmp.Or(req.BurstKey, req.CacheKey))
}

// lookupCached resolves key against the session cache first, then burstKey
// against the short-lived burst memo. An expired burst entry is dropped on
// read so the caller prompts again.
func (m *Manager) lookupCached(key, burstKey string) (Outcome, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.cache[key]; ok {
		return Outcome{Decision: d, FromCache: true, Reason: "cache-hit"}, true
	}
	e, ok := m.burst[burstKey]
	if !ok {
		return Outcome{}, false
	}
	if !m.now().Before(e.expires) {
		delete(m.burst, burstKey)
		return Outcome{}, false
	}
	return Outcome{Decision: e.decision, FromCache: true, Reason: "burst-hit"}, true
}

// rememberBurstLocked memoises a once-scoped decision for burstTTL, sweeping
// entries that have already expired. Caller holds m.mu.
func (m *Manager) rememberBurstLocked(key string, d types.Decision) {
	now := m.now()
	for k, e := range m.burst {
		if !now.Before(e.expires) {
			delete(m.burst, k)
		}
	}
	m.burst[key] = burstEntry{decision: d, expires: now.Add(m.burstTTL)}
}

func (m *Manager) applyResolution(cacheKey, burstKey string, r resolution) Outcome {
	var d types.Decision
	persist := false
	switch r.decision {
	case DecisionOnce:
		d = types.DecisionAllow
	case DecisionSession:
		d = types.DecisionAllow
		persist = true
	case DecisionDeny:
		d = types.DecisionDeny
	case DecisionDenySession:
		d = types.DecisionDeny
		persist = true
	}
	if cacheKey != "" {
		m.mu.Lock()
		switch {
		case persist:
			// Session scope supersedes any burst memo for the same key.
			m.cache[cacheKey] = d
			delete(m.burst, burstKey)
		case m.burstTTL > 0:
			m.rememberBurstLocked(burstKey, d)
		}
		m.mu.Unlock()
	}
	return Outcome{Decision: d, Actor: r.actor}
}

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
