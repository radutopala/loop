package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agentgate"
	"github.com/radutopala/loop/internal/local"
	"github.com/radutopala/loop/internal/types"
)

// gateResolverCall captures a single Resolve invocation for assertion.
type gateResolverCall struct {
	reqID    string
	decision string
	actor    string
}

type fakeGateResolver struct {
	mu    sync.Mutex
	calls []gateResolverCall
	err   error
}

func (f *fakeGateResolver) Resolve(reqID, decision, actorID string) error {
	f.mu.Lock()
	f.calls = append(f.calls, gateResolverCall{reqID: reqID, decision: decision, actor: actorID})
	f.mu.Unlock()
	return f.err
}

func (f *fakeGateResolver) snapshot() []gateResolverCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]gateResolverCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (s *ServerSuite) TestGateApprovalResolverNotConfigured() {
	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-1", `{"decision":"once"}`)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestGateApprovalMissingDecision() {
	r := &fakeGateResolver{}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-1", `{}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Empty(s.T(), r.snapshot())
}

func (s *ServerSuite) TestGateApprovalInvalidJSON() {
	r := &fakeGateResolver{}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-1", `not-json`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Empty(s.T(), r.snapshot())
}

func (s *ServerSuite) TestGateApprovalOKWithActor() {
	r := &fakeGateResolver{}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-42",
		`{"decision":"session","author_id":"user-7"}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	calls := r.snapshot()
	require.Len(s.T(), calls, 1)
	require.Equal(s.T(), "req-42", calls[0].reqID)
	require.Equal(s.T(), "session", calls[0].decision)
	require.Equal(s.T(), "user-7", calls[0].actor)
}

func (s *ServerSuite) TestGateApprovalOKDefaultActor() {
	r := &fakeGateResolver{}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-8",
		`{"decision":"deny"}`)
	require.Equal(s.T(), http.StatusNoContent, rec.Code)

	calls := r.snapshot()
	require.Len(s.T(), calls, 1)
	require.Equal(s.T(), local.DefaultAuthorID, calls[0].actor)
}

func (s *ServerSuite) TestGateApprovalUnknownRequestReturns404() {
	r := &fakeGateResolver{err: agentgate.ErrNoSuchRequest}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/ghost",
		`{"decision":"once"}`)
	require.Equal(s.T(), http.StatusNotFound, rec.Code)
}

func (s *ServerSuite) TestGateApprovalOtherErrorReturns400() {
	r := &fakeGateResolver{err: errors.New("invalid decision")}
	s.srv.SetApprovalResolver(r)

	rec := s.testRequest(http.MethodPost, "/api/gate/approvals/req-1",
		`{"decision":"bogus"}`)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

// TestGateHandlerRejectsEmptyReqID confirms that a bare POST with no id
// segment returns 400. The mux wouldn't route "/api/gate/approvals/" to our
// handler, so we invoke it directly to cover the explicit-empty branch.
func TestGateHandlerRejectsEmptyReqID(t *testing.T) {
	srv := &Server{approvalResolver: &fakeGateResolver{}}
	req, err := http.NewRequest(http.MethodPost, "/api/gate/approvals/", nil)
	require.NoError(t, err)
	rec := newRecorder()
	srv.handleResolveGateApproval(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// ----------------------------------------------------------------------------
// POST /api/gate/container-approval
// ----------------------------------------------------------------------------

type byTokenCall struct {
	token     string
	channelID string
	req       agentgate.ApprovalRequest
}

type fakeContainerRouter struct {
	mu          sync.Mutex
	calls       []byTokenCall
	mgr         ContainerApprovalManager
	channelID   string
	containerID string
	knownToken  string
}

func (f *fakeContainerRouter) ByToken(token string) (string, ContainerApprovalManager, string, bool) {
	f.mu.Lock()
	f.calls = append(f.calls, byTokenCall{token: token})
	f.mu.Unlock()
	if token != f.knownToken {
		return "", nil, "", false
	}
	return f.containerID, f.mgr, f.channelID, true
}

type fakeContainerManager struct {
	mu      sync.Mutex
	calls   []byTokenCall
	outcome agentgate.Outcome
	delay   time.Duration
}

func (m *fakeContainerManager) Request(ctx context.Context, channelID string, req agentgate.ApprovalRequest) agentgate.Outcome {
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return agentgate.Outcome{Decision: types.DecisionDeny, Reason: "cancelled"}
		}
	}
	m.mu.Lock()
	m.calls = append(m.calls, byTokenCall{channelID: channelID, req: req})
	m.mu.Unlock()
	return m.outcome
}

func (m *fakeContainerManager) snapshot() []byTokenCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]byTokenCall, len(m.calls))
	copy(out, m.calls)
	return out
}

func (s *ServerSuite) TestContainerApprovalNotConfigured() {
	rec := s.testRequest(http.MethodPost, "/api/gate/container-approval", `{}`)
	require.Equal(s.T(), http.StatusServiceUnavailable, rec.Code)
}

func (s *ServerSuite) TestContainerApprovalMissingBearer() {
	s.srv.SetContainerApprovalRouter(&fakeContainerRouter{})
	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusUnauthorized, rec.Code)
}

func (s *ServerSuite) TestContainerApprovalWrongBearer() {
	r := &fakeContainerRouter{knownToken: "real-tok"}
	s.srv.SetContainerApprovalRouter(r)
	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", nil)
	req.Header.Set("Authorization", "Bearer wrong-tok")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusUnauthorized, rec.Code)
}

func (s *ServerSuite) TestContainerApprovalMalformedAuthHeader() {
	s.srv.SetContainerApprovalRouter(&fakeContainerRouter{knownToken: "tok"})
	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", nil)
	req.Header.Set("Authorization", "Basic abc") // not Bearer
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusUnauthorized, rec.Code)
}

func (s *ServerSuite) TestContainerApprovalHappyAllow() {
	mgr := &fakeContainerManager{outcome: agentgate.Outcome{
		Decision: types.DecisionAllow, Actor: "u-3", Reason: "",
	}}
	r := &fakeContainerRouter{
		knownToken: "tok-1", mgr: mgr, channelID: "ch-42", containerID: "cid-1",
	}
	s.srv.SetContainerApprovalRouter(r)

	body := `{"kind":"docker-http","target":"GET /containers/json","message":"list?","cache_key":"docker:GET:/containers/json","burst_key":"argv","details":{"image":"alpine","privileged":"true"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", bytesReader(body))
	req.Header.Set("Authorization", "Bearer tok-1")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)

	require.Equal(s.T(), http.StatusOK, rec.Code)
	var resp containerApprovalResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(s.T(), "allow", resp.Decision)
	require.Equal(s.T(), "u-3", resp.Actor)

	calls := mgr.snapshot()
	require.Len(s.T(), calls, 1)
	require.Equal(s.T(), "ch-42", calls[0].channelID)
	require.Equal(s.T(), "docker-http", calls[0].req.Kind)
	require.Equal(s.T(), "GET /containers/json", calls[0].req.Target)
	require.Equal(s.T(), "docker:GET:/containers/json", calls[0].req.CacheKey)
	require.Equal(s.T(), "argv", calls[0].req.BurstKey)
	require.Equal(s.T(), map[string]string{"image": "alpine", "privileged": "true"}, calls[0].req.Details)
}

func (s *ServerSuite) TestContainerApprovalHappyDeny() {
	mgr := &fakeContainerManager{outcome: agentgate.Outcome{
		Decision: types.DecisionDeny, Actor: "u-9", Reason: "user-denied",
	}}
	r := &fakeContainerRouter{
		knownToken: "tok-1", mgr: mgr, channelID: "ch-42", containerID: "cid-1",
	}
	s.srv.SetContainerApprovalRouter(r)

	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", bytesReader(`{"kind":"x","target":"t"}`))
	req.Header.Set("Authorization", "Bearer tok-1")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)

	require.Equal(s.T(), http.StatusOK, rec.Code)
	var resp containerApprovalResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(s.T(), "deny", resp.Decision)
	require.Equal(s.T(), "user-denied", resp.Reason)
}

type liveNote struct{ channelID, containerID, text string }

type fakeLiveNoter struct {
	notes []liveNote
	err   error
}

func (f *fakeLiveNoter) NoteLive(channelID, containerID, text string) error {
	f.notes = append(f.notes, liveNote{channelID, containerID, text})
	return f.err
}

func (s *ServerSuite) TestContainerApprovalDenialNote() {
	denied := agentgate.Outcome{Decision: types.DecisionDeny, Actor: "u-9"}
	tests := []struct {
		name    string
		outcome agentgate.Outcome
		noter   *fakeLiveNoter
		noted   bool
	}{
		{name: "denied", outcome: denied, noter: &fakeLiveNoter{}, noted: true},
		{name: "no live session", outcome: denied, noter: &fakeLiveNoter{err: errors.New("no live session")}, noted: true},
		{name: "allowed", outcome: agentgate.Outcome{Decision: types.DecisionAllow, Actor: "u-9"}, noter: &fakeLiveNoter{}},
		{name: "no noter", outcome: denied},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.srv.SetContainerApprovalRouter(&fakeContainerRouter{
				knownToken: "tok-1", mgr: &fakeContainerManager{outcome: tc.outcome}, channelID: "ch-42", containerID: "cid-1",
			})
			if tc.noter != nil {
				s.srv.SetLiveNoter(tc.noter)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval",
				bytesReader(`{"kind":"exec","target":"git push","source":"chat"}`))
			req.Header.Set("Authorization", "Bearer tok-1")
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, req)
			require.Equal(s.T(), http.StatusOK, rec.Code)
			require.Contains(s.T(), rec.Body.String(), encodeDecision(tc.outcome.Decision))
			if tc.noter == nil {
				return
			}
			if !tc.noted {
				require.Empty(s.T(), tc.noter.notes)
				return
			}
			require.Len(s.T(), tc.noter.notes, 1)
			require.Equal(s.T(), "ch-42", tc.noter.notes[0].channelID)
			require.Equal(s.T(), "cid-1", tc.noter.notes[0].containerID)
			require.Contains(s.T(), tc.noter.notes[0].text, `"git push"`)
		})
	}
}

// A denied request of the Shell view shows its card in the chat, but the
// chat's agent isn't told of it.
func (s *ServerSuite) TestContainerApprovalChatShell() {
	mgr := &fakeContainerManager{outcome: agentgate.Outcome{Decision: types.DecisionDeny, Actor: "u-9"}}
	noter := &fakeLiveNoter{}
	s.srv.SetContainerApprovalRouter(&fakeContainerRouter{knownToken: "tok-1", mgr: mgr, channelID: "ch-42", containerID: "cid-1"})
	s.srv.SetLiveNoter(noter)

	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval",
		bytesReader(`{"kind":"exec","target":"git push","source":"terminal:chat-shell"}`))
	req.Header.Set("Authorization", "Bearer tok-1")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)

	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Empty(s.T(), noter.notes)
	calls := mgr.snapshot()
	require.Len(s.T(), calls, 1)
	require.Equal(s.T(), agentgate.SourceChat, calls[0].req.Source)
}

func (s *ServerSuite) TestContainerApprovalMalformedJSON() {
	mgr := &fakeContainerManager{}
	r := &fakeContainerRouter{knownToken: "tok", mgr: mgr, channelID: "ch", containerID: "c"}
	s.srv.SetContainerApprovalRouter(r)

	req := httptest.NewRequest(http.MethodPost, "/api/gate/container-approval", bytesReader(`not-json`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Empty(s.T(), mgr.snapshot())
}

func (s *ServerSuite) TestSetContainerApprovalRouter() {
	srv := nilServer()
	require.Nil(s.T(), srv.containerApprovalRouter)
	r := &fakeContainerRouter{}
	srv.SetContainerApprovalRouter(r)
	require.Same(s.T(), r, srv.containerApprovalRouter)
}

func bytesReader(s string) *bytes.Reader {
	return bytes.NewReader([]byte(s))
}

// ----------------------------------------------------------------------------
// GET /api/gate/approvals
// ----------------------------------------------------------------------------

type fakePendingLister struct {
	entries []agentgate.ContainerPendingApproval
}

func (f *fakePendingLister) ListPending() []agentgate.ContainerPendingApproval {
	return f.entries
}

func (s *ServerSuite) TestListGateApprovalsNotConfigured() {
	rec := s.testRequest(http.MethodGet, "/api/gate/approvals", "")
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

func (s *ServerSuite) TestListGateApprovalsEmpty() {
	s.srv.SetPendingApprovalLister(&fakePendingLister{})
	rec := s.testRequest(http.MethodGet, "/api/gate/approvals", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)

	var resp pendingApprovalsResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(s.T(), resp.Approvals) // [] not null — FE iterates unconditionally
	require.Empty(s.T(), resp.Approvals)
}

func (s *ServerSuite) TestListGateApprovalsEncodesFullEntry() {
	s.srv.SetPendingApprovalLister(&fakePendingLister{
		entries: []agentgate.ContainerPendingApproval{
			{
				ContainerID: "cid-1",
				PendingApproval: agentgate.PendingApproval{
					ReqID:     "bd446d95",
					ChannelID: "ab6370970542",
					Kind:      "exec",
					Target:    "git push origin v2026.5.32",
					Source:    "terminal:leaf-7",
					Message:   "Allow exec?",
					Details:   map[string]string{"cwd": "/work"},
				},
			},
		},
	})
	rec := s.testRequest(http.MethodGet, "/api/gate/approvals", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Equal(s.T(), "application/json", rec.Header().Get("Content-Type"))

	var resp pendingApprovalsResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(s.T(), resp.Approvals, 1)
	require.Equal(s.T(), pendingApprovalJSON{
		ReqID:       "bd446d95",
		ContainerID: "cid-1",
		ChannelID:   "ab6370970542",
		Kind:        "exec",
		Target:      "git push origin v2026.5.32",
		Source:      "terminal:leaf-7",
		Message:     "Allow exec?",
		Details:     map[string]string{"cwd": "/work"},
	}, resp.Approvals[0])
}

func (s *ServerSuite) TestSetPendingApprovalLister() {
	srv := nilServer()
	require.Nil(s.T(), srv.pendingApprovals)
	l := &fakePendingLister{}
	srv.SetPendingApprovalLister(l)
	require.Same(s.T(), l, srv.pendingApprovals)
}
