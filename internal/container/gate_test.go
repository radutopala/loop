package container

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/agentgate"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/testutil"
	"github.com/radutopala/loop/internal/types"
)

type GateSuite struct {
	suite.Suite

	client *MockDockerClient
	runner *DockerRunner
}

func TestGateSuite(t *testing.T) {
	suite.Run(t, new(GateSuite))
}

func (s *GateSuite) SetupTest() {
	s.client = new(MockDockerClient)
	s.client.On("ImageEnv", mock.Anything, mock.Anything).Maybe().Return(nil, nil)
	s.runner = NewDockerRunner(s.client, &config.Config{}, nil)
}

// newCompiledPolicy returns a fresh default-allow Policy — callers keep
// CompilePolicy as a black-box dep.
func (s *GateSuite) newCompiledPolicy() *agentgate.Policy {
	p, err := agentgate.CompilePolicy(types.DecisionAllow, nil, nil, nil)
	require.NoError(s.T(), err)
	return p
}

// --- SetGatePolicy ---

func (s *GateSuite) TestSetGatePolicyStoresFields() {
	policy := s.newCompiledPolicy()
	s.runner.SetGatePolicy(policy, "/custom/dir")

	require.Same(s.T(), policy, s.runner.gatePolicy)
	require.Equal(s.T(), "/custom/dir", s.runner.policyDir)
}

func (s *GateSuite) TestSetGatePolicyEmptyDirLeavesExisting() {
	// policyDir was set via SetDockerProxyDeps; SetGatePolicy("") must not
	// clobber it — the proxy path already configured it.
	s.runner.SetDockerProxyDeps("/shared/dir", "")
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "")
	require.Equal(s.T(), "/shared/dir", s.runner.policyDir)
}

func (s *GateSuite) TestSetGatePolicyNilClearsPolicy() {
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "x")
	s.runner.SetGatePolicy(nil, "")
	require.Nil(s.T(), s.runner.gatePolicy)
}

// --- writeGatePolicyFile ---

func (s *GateSuite) TestWriteGatePolicyFileDisabledReturnsEmpty() {
	path, err := s.runner.writeGatePolicyFile(&config.Config{}, "ch-1", "", "", nil)
	require.NoError(s.T(), err)
	require.Empty(s.T(), path)
}

func (s *GateSuite) TestWriteGatePolicyFileNoPolicyDirReturnsEmpty() {
	cfg := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{Enabled: true}}}
	path, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "", "", nil)
	require.NoError(s.T(), err)
	require.Empty(s.T(), path)
}

func (s *GateSuite) TestWriteGatePolicyFileMkdirError() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(errors.New("eacces"))

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"
	cfg := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{Enabled: true}}}

	_, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "", "", nil)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating policy dir")
}

func (s *GateSuite) TestWriteGatePolicyFileWriteError() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).Return(errors.New("enospc"))

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"
	cfg := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{Enabled: true}}}

	_, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "", "", nil)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing gate policy")
}

func (s *GateSuite) TestWriteGatePolicyFileSerialisesSubset() {
	sys := newDefaultMockSystem()
	var captured []byte
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("WriteFile", "/run/loop/ch-1/gate-policy.json", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { captured = append([]byte(nil), args.Get(1).([]byte)...) }).
		Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"
	cfg := &config.Config{
		Gates: config.GatesConfig{
			Agentgate: config.AgentgateConfig{
				Enabled:         true,
				DefaultDecision: types.DecisionAllow,
				PathRules: []types.PathRule{{
					Pattern:  "/etc/secret",
					Decision: types.DecisionDeny,
				}},
			},
		},
	}

	path, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "", "", nil)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/run/loop/ch-1/gate-policy.json", path)

	// Unmarshal into the same shape cmd/loop-syscallwrap decodes.
	var got struct {
		DefaultDecision types.Decision      `json:"default_decision"`
		PathRules       []types.PathRule    `json:"path_rules"`
		CommandRules    []types.CommandRule `json:"command_rules"`
		FileRules       []types.FileRule    `json:"file_rules"`
	}
	require.NoError(s.T(), json.Unmarshal(captured, &got))
	require.Equal(s.T(), cfg.Gates.Agentgate.DefaultDecision, got.DefaultDecision)
	require.Equal(s.T(), cfg.Gates.Agentgate.PathRules, got.PathRules)
}

// projectPolicies writes a project config with fileRules (a JSON array),
// then compiles the policy file the container would get for it over
// Loop's defaults, before and after the owner trusts it.
func (s *GateSuite) projectPolicies(fileRules string) (proj string, untrusted, trusted *agentgate.Policy) {
	proj = s.T().TempDir()
	require.NoError(s.T(), os.MkdirAll(proj+"/.loop", 0o755))
	require.NoError(s.T(), os.WriteFile(proj+"/.loop/config.json", []byte(`{"gates": {"agentgate": {"file_rules": `+fileRules+`}}}`), 0o644))
	trustDir := s.T().TempDir()
	trust := config.NewTrustStoreIn(func() (string, error) { return trustDir, nil })
	loader := config.NewProjectLoader(trust)
	global := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{
		Enabled:         true,
		DefaultDecision: types.DecisionAllow,
		PathRules:       config.DefaultGatePathRules(),
		CommandRules:    config.DefaultGateCommandRules(),
		FileRules:       config.DefaultGateFileRules(),
	}}}

	// compile writes cfg's policy file and compiles what the gate would read.
	compile := func(cfg *config.Config) *agentgate.Policy {
		var captured []byte
		sys := newDefaultMockSystem()
		sys.ExpectedCalls = nil
		sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
		sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { captured = append([]byte(nil), args.Get(1).([]byte)...) }).
			Return(nil)
		s.runner.sys = sys
		s.runner.policyDir = "/run/loop"
		_, err := s.runner.writeGatePolicyFile(cfg, "ch-1", proj, "", nil)
		require.NoError(s.T(), err)
		var got gatePolicyJSON
		require.NoError(s.T(), json.Unmarshal(captured, &got))
		p, err := agentgate.CompilePolicy(got.DefaultDecision, got.PathRules, got.CommandRules, got.FileRules)
		require.NoError(s.T(), err)
		return p
	}

	cfg, err := loader.LoadProject(proj, global)
	require.NoError(s.T(), err)
	untrusted = compile(cfg)
	require.NoError(s.T(), trust.Trust(proj, ""))
	cfg, err = loader.LoadProject(proj, global)
	require.NoError(s.T(), err)
	return proj, untrusted, compile(cfg)
}

// TestTrustedProjectAllowCoversAtomicReplace drives the gate the way the AWS
// CLI and kubectl write their caches: create a temp file, rename it over the
// cache file, unlink a leftover temp. A rename within one directory checks the
// old name as a write, so an allow for write and create covers the replace;
// unlinking the temp, or moving the file out of the directory, is a delete.
func (s *GateSuite) TestTrustedProjectAllowCoversAtomicReplace() {
	_, untrusted, trusted := s.projectPolicies(`[
		{"paths": ["**/.kube/**", "**/.aws/**"], "operations": ["read", "write", "create"], "decision": "allow"}
	]`)
	_, _, readOnly := s.projectPolicies(`[
		{"paths": ["**/.aws/**"], "operations": ["read"], "decision": "allow"}
	]`)
	// The rules docs/configuration.md suggests for aws and kubectl.
	_, _, cleanup := s.projectPolicies(`[
		{"paths": ["**/.aws/**", "**/.kube/**"], "operations": ["read", "write", "create"], "decision": "allow"},
		{"paths": ["**/.aws/**/tmp*.tmp"], "operations": ["delete"], "decision": "allow"}
	]`)

	const (
		tmpAddr = 0x100
		dstAddr = 0x200
		oCreat  = 0x40
		oWronly = 0x1
	)
	fdcwd := int64(agentgate.AtFDCWD)
	cwd := uint64(fdcwd)
	// replace returns the gate's answers to each step of the pattern.
	replace := func(policy *agentgate.Policy, renameSyscall, tmp, dst string) []bool {
		tr := &agentgate.FakeTracee{Strings: map[uintptr]string{tmpAddr: tmp, dstAddr: dst}}
		srv := &agentgate.Server{
			Factory:   func(int) agentgate.Tracee { return tr },
			File:      agentgate.NewFileHandler(policy, nil, 8),
			ChannelID: "ch-1",
		}
		rename := agentgate.Trap{ID: 2, Syscall: renameSyscall, Args: [6]uint64{cwd, tmpAddr, cwd, dstAddr}}
		if renameSyscall == "rename" {
			rename.Args = [6]uint64{tmpAddr, dstAddr}
		}
		var got []bool
		for _, trap := range []agentgate.Trap{
			{ID: 1, Syscall: "openat", Args: [6]uint64{cwd, tmpAddr, oCreat | oWronly, 0o600}},
			rename,
			{ID: 3, Syscall: "unlinkat", Args: [6]uint64{cwd, tmpAddr, 0}},
		} {
			got = append(got, srv.Dispatch(context.Background(), trap).Allow)
		}
		return got
	}

	tests := []struct {
		name           string
		policy         *agentgate.Policy
		syscall        string
		dir            string
		create, swap   bool
		unlinkLeftover bool
	}{
		{"aws sso cache", trusted, "renameat2", "/home/agent/.aws/sso/cache", true, true, false},
		{"aws cli cache, aarch64 rename", trusted, "renameat", "/home/agent/.aws/cli/cache", true, true, false},
		{"aws cache under a HOME in /tmp", trusted, "renameat2", "/tmp/home/.aws/sso/cache", true, true, false},
		{"kube cache, x86_64 rename", trusted, "rename", "/home/agent/.kube/cache/discovery", true, true, false},
		{"untrusted", untrusted, "renameat2", "/home/agent/.aws/sso/cache", false, false, false},
		{"a rule without write", readOnly, "renameat2", "/home/agent/.aws/sso/cache", false, false, false},
		{"temp-file delete allowed", cleanup, "renameat2", "/home/agent/.aws/sso/cache", true, true, true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			got := replace(tt.policy, tt.syscall, tt.dir+"/tmpab12.tmp", tt.dir+"/0123abcd.json")
			require.Equal(s.T(), []bool{tt.create, tt.swap, tt.unlinkLeftover}, got, "create temp, rename over, unlink leftover")
		})
	}
	s.Run("the temp-file delete rule allows no other delete", func() {
		got := replace(cleanup, "renameat2", "/home/agent/.aws/credentials", "/home/agent/.aws/credentials.bak")
		require.Equal(s.T(), []bool{true, true, false}, got)
	})
	s.Run("moving a cache file out of the directory is a delete", func() {
		got := replace(trusted, "renameat2", "/home/agent/.aws/sso/cache/0123abcd.json", "/home/agent/.aws/0123abcd.json")
		require.False(s.T(), got[1])
	})
}

// TestWriteGatePolicyFileTrustedProjectOverridesCredentialDenies runs a
// project config through trust, the merge and the policy file into the
// gate's own matcher: once trusted, its allow for ~/.kube and ~/.aws wins
// over the built-in credentials deny, and nothing else moves.
func (s *GateSuite) TestWriteGatePolicyFileTrustedProjectOverridesCredentialDenies() {
	proj, before, after := s.projectPolicies(`[
		{"paths": ["**/.kube/**", "**/.aws/**"], "operations": ["read", "write", "create"], "decision": "allow"}
	]`)

	tests := []struct {
		name   string
		policy *agentgate.Policy
		op     string
		path   string
		want   types.Decision
	}{
		{"untrusted: kube still denied", before, "read", "/home/agent/.kube/config", types.DecisionDeny},
		{"trusted: kube read", after, "read", "/home/agent/.kube/config", types.DecisionAllow},
		{"trusted: kube cache write", after, "create", "/home/agent/.kube/cache/discovery/x.json", types.DecisionAllow},
		{"trusted: aws credentials", after, "read", "/home/agent/.aws/credentials", types.DecisionAllow},
		{"trusted: an op the project didn't allow", after, "chmod", "/home/agent/.kube/config", types.DecisionDeny},
		{"trusted: other credentials stay denied", after, "read", "/home/agent/.ssh/id_ed25519", types.DecisionDeny},
		{"trusted: credentials in the workspace stay denied", after, "read", proj + "/.ssh/id_ed25519", types.DecisionDeny},
		{"trusted: root credentials stay denied", after, "read", "/etc/shadow", types.DecisionDeny},
		{"trusted: the policy dir stays pinned", after, "write", "/etc/loop/gate-policy.json", types.DecisionDeny},
		{"trusted: the project config still asks", after, "write", proj + "/.loop/config.json", types.DecisionApprove},
		{"trusted: the workspace still allows", after, "write", proj + "/main.go", types.DecisionAllow},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			require.Equal(s.T(), tt.want, tt.policy.MatchFile(tt.op, tt.path).Decision)
		})
	}
}

// --- ensureGateAuditDir ---

func (s *GateSuite) TestEnsureGateAuditDirNoPolicyDirReturnsEmpty() {
	path, err := s.runner.ensureGateAuditDir("ch1", "")
	require.NoError(s.T(), err)
	require.Empty(s.T(), path)
}

// The dir is keyed by channel/thread (not container), so every restart of
// the same channel reuses /run/loop/<channel>/audit/ and the rotating jsonl
// files accumulate one history per channel instead of fragmenting into
// thousands of per-spawn dirs. Channel is the primary key so all per-channel
// artifacts live under one tree.
func (s *GateSuite) TestEnsureGateAuditDirCreatesAndReturnsPath() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", "/run/loop/ch1/audit", os.FileMode(0o770)).Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"

	path, err := s.runner.ensureGateAuditDir("ch1", "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/run/loop/ch1/audit", path)
	sys.AssertExpectations(s.T())
}

// With no channelID, fall back to the dirPath basename so ad-hoc one-shot
// runs still get a stable (per-worktree) audit dir.
func (s *GateSuite) TestEnsureGateAuditDirFallsBackToDirBasenameWhenNoChannel() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", "/run/loop/wt-abc/audit", os.FileMode(0o770)).Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"

	path, err := s.runner.ensureGateAuditDir("", "/some/path/wt-abc")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/run/loop/wt-abc/audit", path)
	sys.AssertExpectations(s.T())
}

func (s *GateSuite) TestEnsureGateAuditDirMkdirError() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(errors.New("eacces"))

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"

	_, err := s.runner.ensureGateAuditDir("ch1", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating audit dir")
}

// Both channelID empty AND dirPath basename degenerate ("/", ".", "") should
// hit the _unkeyed fallback bucket instead of crashing. SanitizeName strips
// the leading underscore, so the on-disk bucket is just "unkeyed".
func (s *GateSuite) TestEnsureGateAuditDirFallsBackToUnkeyedWhenNoBase() {
	sys := newDefaultMockSystem()
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", "/run/loop/unkeyed/audit", os.FileMode(0o770)).Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"

	path, err := s.runner.ensureGateAuditDir("", "/")
	require.NoError(s.T(), err)
	require.Equal(s.T(), "/run/loop/unkeyed/audit", path)
	sys.AssertExpectations(s.T())
}

// --- AuditDir ---

func (s *GateSuite) TestAuditDirNoPolicyDirReturnsEmpty() {
	s.runner.policyDir = ""
	require.Empty(s.T(), s.runner.AuditDir("ch1"))
}

// Read-only resolver used by the API server to list / read jsonl audit
// files. Mirrors the same path that ensureGateAuditDir creates at spawn.
func (s *GateSuite) TestAuditDirReturnsSanitizedChannelPath() {
	s.runner.policyDir = "/run/loop"
	require.Equal(s.T(), "/run/loop/ch1/audit", s.runner.AuditDir("ch1"))
}

func (s *GateSuite) TestAuditDirEmptyChannelFallsBackToUnkeyed() {
	s.runner.policyDir = "/run/loop"
	require.Equal(s.T(), "/run/loop/unkeyed/audit", s.runner.AuditDir(""))
}

// --- injectWorkspaceRule ---

func (s *GateSuite) TestInjectWorkspaceRuleEmptyWorkDirReturnsInput() {
	in := []types.FileRule{{Paths: []string{"/tmp/**"}, Decision: types.DecisionAllow}}
	out := injectWorkspaceRule(in, "", "")
	require.Equal(s.T(), in, out)
}

func (s *GateSuite) TestInjectWorkspaceRuleInsertsBeforeFirstAllow() {
	in := []types.FileRule{
		{Paths: []string{"**/.ssh/**"}, Decision: types.DecisionDeny, Message: "creds"},
		{Paths: []string{"**/approve-me*"}, Decision: types.DecisionApprove, Message: "approve marker"},
		{Paths: []string{"/tmp/**"}, Decision: types.DecisionAllow, Message: "tmp fast-path"},
	}
	out := injectWorkspaceRule(in, "/host/work", "")

	require.Len(s.T(), out, 4)
	require.Equal(s.T(), types.DecisionDeny, out[0].Decision)
	require.Equal(s.T(), types.DecisionApprove, out[1].Decision)
	require.Equal(s.T(), types.DecisionAllow, out[2].Decision, "workspace allow inserted before tmp fast-path")
	require.Equal(s.T(), "workspace fast-path", out[2].Message)
	require.Equal(s.T(), []string{"/host/work/**"}, out[2].Paths)
	require.Equal(s.T(), "tmp fast-path", out[3].Message)
}

func (s *GateSuite) TestInjectWorkspaceRuleInsertsAfterOverridableDenies() {
	in := []types.FileRule{
		{Paths: []string{"/etc/shadow"}, Decision: types.DecisionDeny, Message: "pinned"},
		{Paths: []string{"**/.kube/**"}, Decision: types.DecisionAllow, Message: "trusted project"},
		{Paths: []string{"**/.ssh/**"}, Decision: types.DecisionDeny, Message: "creds", Overridable: true},
		{Paths: []string{"/tmp/**"}, Decision: types.DecisionAllow, Message: "tmp fast-path"},
	}
	out := injectWorkspaceRule(in, "/host/work", "")

	require.Equal(s.T(), []string{"pinned", "trusted project", "creds", "workspace fast-path", "tmp fast-path"},
		[]string{out[0].Message, out[1].Message, out[2].Message, out[3].Message, out[4].Message},
		"a project allow ahead of the overridable denies must not pull the workspace allow in front of them")
}

func (s *GateSuite) TestInjectWorkspaceRuleIncludesParentDirPath() {
	in := []types.FileRule{{Paths: []string{"/tmp/**"}, Decision: types.DecisionAllow}}
	out := injectWorkspaceRule(in, "/host/repo/.worktrees/wt-1", "/host/repo")

	require.Len(s.T(), out, 2)
	require.Equal(s.T(), []string{"/host/repo/.worktrees/wt-1/**", "/host/repo/**"}, out[0].Paths)
}

func (s *GateSuite) TestInjectWorkspaceRuleSkipsParentWhenEqual() {
	in := []types.FileRule{{Paths: []string{"/tmp/**"}, Decision: types.DecisionAllow}}
	out := injectWorkspaceRule(in, "/host/repo", "/host/repo")

	require.Equal(s.T(), []string{"/host/repo/**"}, out[0].Paths, "parent path deduped when equal to workDir")
}

func (s *GateSuite) TestInjectWorkspaceRuleAppendsWhenNoAllow() {
	in := []types.FileRule{
		{Paths: []string{"**/.ssh/**"}, Decision: types.DecisionDeny},
	}
	out := injectWorkspaceRule(in, "/host/work", "")

	require.Len(s.T(), out, 2)
	require.Equal(s.T(), types.DecisionDeny, out[0].Decision)
	require.Equal(s.T(), types.DecisionAllow, out[1].Decision, "appended at end when no existing Allow")
}

// --- gitGuardRoots ---

func (s *GateSuite) TestGitGuardRoots() {
	cases := []struct {
		name  string
		binds []string
		want  []string
	}{
		{"none", nil, nil},
		{"rw bind", []string{"/host/work:/host/work"}, []string{"/host/work"}},
		{"explicit rw", []string{"/host/a:/a:rw"}, []string{"/a"}},
		{"ro skipped", []string{"/host/a:/a:ro"}, nil},
		{"ro with selinux label skipped", []string{"/host/a:/a:ro,z"}, nil},
		{"rw with selinux label kept", []string{"/host/a:/a:z"}, []string{"/a"}},
		{"named volume skipped", []string{"gomod:/go/pkg/mod"}, nil},
		{"malformed skipped", []string{"nocolon"}, nil},
		{"mixed keeps order", []string{"/h/w:/w", "/h/r:/r:ro", "/h/x:/x"}, []string{"/w", "/x"}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, gitGuardRoots(tc.binds))
		})
	}
}

func (s *GateSuite) TestWriteGatePolicyFileCarriesGitGuardRoots() {
	sys := newDefaultMockSystem()
	var captured []byte
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { captured = append([]byte(nil), args.Get(1).([]byte)...) }).
		Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"
	cfg := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{Enabled: true}}}

	_, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "/host/work", "",
		[]string{"/host/work:/host/work", "/host/ref:/ref:ro", "cache:/cache"})
	require.NoError(s.T(), err)

	var got gatePolicyJSON
	require.NoError(s.T(), json.Unmarshal(captured, &got))
	require.Equal(s.T(), []string{"/host/work"}, got.GitGuardRoots)
}

// --- injectPolicySelfDenyRule ---

func (s *GateSuite) TestInjectPolicySelfDenyRuleShape() {
	out := injectPolicySelfDenyRule(nil)

	require.Len(s.T(), out, 1)
	require.Equal(s.T(), []string{"/etc/loop/**"}, out[0].Paths)
	require.Equal(s.T(), types.DecisionDeny, out[0].Decision)
	// link closes the hardlink route: linkat is matched on the new path, so a
	// link into the (blanket-allowed) workspace would otherwise hand the agent
	// a writable second name for the same inode.
	require.Contains(s.T(), out[0].Operations, "link")
	// Reads stay allowed — seeing the active policy helps debug a denial.
	require.NotContains(s.T(), out[0].Operations, "read")
}

// The whole point of injecting here rather than in the static defaults: config
// layers prepend their rules and first-match-wins, and the project layer lives
// in the agent-writable workspace. An allow the agent authors for itself must
// not be able to get in front of this deny.
func (s *GateSuite) TestInjectPolicySelfDenyRulePrecedesConfigSuppliedAllow() {
	in := []types.FileRule{
		{Paths: []string{"/etc/**"}, Operations: []string{"write"}, Decision: types.DecisionAllow, Message: "project override"},
		{Paths: []string{"**/.ssh/**"}, Decision: types.DecisionDeny},
	}
	out := injectPolicySelfDenyRule(in)

	require.Len(s.T(), out, 3)
	require.Equal(s.T(), "gate policy directory is read-only to the agent", out[0].Message)
	require.Equal(s.T(), "project override", out[1].Message, "config rules keep their order behind the pinned deny")
}

func (s *GateSuite) TestWriteGatePolicyFilePinsSelfDenyFirst() {
	sys := newDefaultMockSystem()
	var captured []byte
	sys.ExpectedCalls = nil
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { captured = append([]byte(nil), args.Get(1).([]byte)...) }).
		Return(nil)

	s.runner.sys = sys
	s.runner.policyDir = "/run/loop"
	cfg := &config.Config{
		Gates: config.GatesConfig{
			Agentgate: config.AgentgateConfig{
				Enabled: true,
				FileRules: []types.FileRule{
					{Paths: []string{"/etc/loop/**"}, Operations: []string{"write"}, Decision: types.DecisionAllow},
				},
			},
		},
	}

	_, err := s.runner.writeGatePolicyFile(cfg, "ch-1", "/host/work", "", nil)
	require.NoError(s.T(), err)

	var got gatePolicyJSON
	require.NoError(s.T(), json.Unmarshal(captured, &got))
	require.Equal(s.T(), []string{"/etc/loop/**"}, got.FileRules[0].Paths)
	require.Equal(s.T(), types.DecisionDeny, got.FileRules[0].Decision, "self-deny wins over a config allow on the same path")
	// Then the pinned workspace Claude settings deny and project-config
	// approve. The config allow is the list's first Allow, so the workspace
	// allow lands ahead of it.
	require.Equal(s.T(), "claude settings file is read-only to the agent", got.FileRules[1].Message)
	require.Equal(s.T(), types.DecisionApprove, got.FileRules[2].Decision)
	require.Equal(s.T(), "/host/work/.loop/config.json", got.FileRules[2].Paths[1])
	require.Equal(s.T(), "workspace fast-path", got.FileRules[3].Message)
	require.Equal(s.T(), types.DecisionAllow, got.FileRules[4].Decision)
	require.Empty(s.T(), got.GitGuardRoots, "no binds, no guard roots")
}

func (s *GateSuite) TestInjectProjectConfigRule() {
	in := []types.FileRule{{Paths: []string{"/w/**"}, Decision: types.DecisionAllow}}
	require.Equal(s.T(), in, injectProjectConfigRule(in, "", ""))

	cases := []struct {
		name            string
		workDir, parent string
		want            []string
	}{
		{"workspace", "/w", "", []string{"/w/.loop", "/w/.loop/config.json", "/w/.loop/container", "/w/.loop/container/**"}},
		{"parent same as workDir", "/w", "/w", []string{"/w/.loop", "/w/.loop/config.json", "/w/.loop/container", "/w/.loop/container/**"}},
		{"worktree", "/p/wt", "/p", []string{
			"/p/wt/.loop", "/p/wt/.loop/config.json", "/p/wt/.loop/container", "/p/wt/.loop/container/**",
			"/p/.loop", "/p/.loop/config.json", "/p/.loop/container", "/p/.loop/container/**",
		}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			out := injectProjectConfigRule(in, tc.workDir, tc.parent)
			require.Len(s.T(), out, 2)
			require.Equal(s.T(), tc.want, out[0].Paths)
			require.Equal(s.T(), []string{"write", "create", "delete", "chmod", "chown", "link"}, out[0].Operations)
			require.Equal(s.T(), types.DecisionApprove, out[0].Decision)
			require.Equal(s.T(), in[0], out[1])
		})
	}
}

func (s *GateSuite) TestInjectClaudeSettingsRule() {
	in := []types.FileRule{{Paths: []string{"/w/**"}, Decision: types.DecisionAllow}}
	require.Equal(s.T(), in, injectClaudeSettingsRule(in, "", ""))

	cases := []struct {
		name            string
		workDir, parent string
		want            []string
	}{
		{"workspace", "/w", "", []string{"/w/**/.claude/settings.json", "/w/**/.claude/settings.local.json"}},
		{"parent same as workDir", "/w", "/w", []string{"/w/**/.claude/settings.json", "/w/**/.claude/settings.local.json"}},
		{"worktree", "/p/wt", "/p", []string{
			"/p/wt/**/.claude/settings.json", "/p/wt/**/.claude/settings.local.json",
			"/p/**/.claude/settings.json", "/p/**/.claude/settings.local.json",
		}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			out := injectClaudeSettingsRule(in, tc.workDir, tc.parent)
			require.Len(s.T(), out, 2)
			require.Equal(s.T(), tc.want, out[0].Paths)
			require.Equal(s.T(), []string{"write", "create", "delete", "chmod", "link"}, out[0].Operations)
			require.Equal(s.T(), types.DecisionDeny, out[0].Decision)
			require.Equal(s.T(), in[0], out[1])
		})
	}
}

// The default rule names host trees and the workspace deny is pinned per
// container, so a module cache that ships a .claude/settings.json unpacks,
// while the host's and the workspace's settings stay read-only — even under a
// trusted project allow, which the merge puts ahead of the overridable denies.
func (s *GateSuite) TestGateFileRulesClaudeSettingsScope() {
	rules := slices.Concat(
		[]types.FileRule{{Paths: []string{"/**"}, Operations: []string{"create", "write"}, Decision: types.DecisionAllow, Message: "project allow"}},
		config.DefaultGateFileRules(),
	)
	cfg := &config.Config{Gates: config.GatesConfig{Agentgate: config.AgentgateConfig{FileRules: rules}}}
	policy, err := agentgate.CompilePolicy(types.DecisionAllow, nil, nil, GateFileRules(cfg, "/opt/work", ""))
	require.NoError(s.T(), err)

	cases := []struct {
		path string
		want types.Decision
	}{
		{"/go/pkg/mod/example.com/dep@v1.0.0/.claude/settings.json", types.DecisionAllow},
		{"/opt/work/.claude/settings.json", types.DecisionDeny},
		{"/opt/work/sub/.claude/settings.local.json", types.DecisionDeny},
		{"/opt/work/.claude/CLAUDE.md", types.DecisionAllow},
	}
	for _, tc := range cases {
		s.Run(tc.path, func() {
			require.Equal(s.T(), tc.want, policy.MatchFile("create", tc.path).Decision)
		})
	}

	defaults, err := agentgate.CompilePolicy(types.DecisionAllow, nil, nil, config.DefaultGateFileRules())
	require.NoError(s.T(), err)
	for _, p := range []string{
		"/root/.claude/settings.json",
		"/home/dev/.claude/settings.local.json",
		"/Users/dev/.claude/settings.json",
		"/Users/dev/src/repo/.claude/settings.json",
	} {
		require.Equal(s.T(), types.DecisionDeny, defaults.MatchFile("write", p).Decision, p)
	}
	require.Equal(s.T(), types.DecisionAllow,
		defaults.MatchFile("create", "/go/pkg/mod/x@v1/.claude/settings.json").Decision)
}

// --- injectWorkspaceRmRfRule ---

func (s *GateSuite) TestInjectWorkspaceRmRfRuleEmptyWorkDirReturnsInput() {
	in := []types.CommandRule{{Commands: []string{"rm"}, Decision: types.DecisionDeny}}
	out := injectWorkspaceRmRfRule(in, "", "")
	require.Equal(s.T(), in, out)
}

func (s *GateSuite) TestInjectWorkspaceRmRfRulePrependsAllowBeforeDeny() {
	in := []types.CommandRule{
		{Commands: []string{"rm"}, Decision: types.DecisionDeny, Message: "rm -rf"},
	}
	out := injectWorkspaceRmRfRule(in, "/host/work", "")

	require.Len(s.T(), out, 2)
	require.Equal(s.T(), types.DecisionAllow, out[0].Decision)
	require.Equal(s.T(), []string{"rm"}, out[0].Commands)
	require.Equal(s.T(), "rm under workspace", out[0].Message)
	require.Equal(s.T(), in[0], out[1])

	// Verify the regex actually matches expected shapes.
	pat := out[0].ArgsPatterns[0]
	re := regexp.MustCompile(pat)
	require.True(s.T(), re.MatchString("/host/work/build"), "single workspace path should match")
	require.True(s.T(), re.MatchString("-rf /host/work/build"), "rm -rf workspace should match")
	require.True(s.T(), re.MatchString("-rf /host/work"), "rm -rf workspace root should match")
	require.True(s.T(), re.MatchString("-rf /host/work/a /host/work/b"), "multiple workspace paths should match")
	require.False(s.T(), re.MatchString("-rf /etc/passwd"), "non-workspace path must not match")
	require.False(s.T(), re.MatchString("-rf /host/work/a /etc/passwd"), "mixed bag must not match")
	require.False(s.T(), re.MatchString("-rf /host/workshop"), "prefix-only must not match (path must end or start with /)")
}

func (s *GateSuite) TestInjectWorkspaceRmRfRuleIncludesParentDir() {
	out := injectWorkspaceRmRfRule(nil, "/host/repo/.worktrees/wt-1", "/host/repo")
	require.Len(s.T(), out, 1)

	re := regexp.MustCompile(out[0].ArgsPatterns[0])
	require.True(s.T(), re.MatchString("-rf /host/repo/.worktrees/wt-1/build"))
	require.True(s.T(), re.MatchString("-rf /host/repo/dist"), "parent dir should also match")
	require.False(s.T(), re.MatchString("-rf /host/other"))
}

func (s *GateSuite) TestInjectWorkspaceRmRfRuleSkipsParentWhenEqual() {
	out := injectWorkspaceRmRfRule(nil, "/host/repo", "/host/repo")
	require.Len(s.T(), out, 1)
	// Pattern must include /host/repo only once — not "(/host/repo|/host/repo)".
	require.NotContains(s.T(), out[0].ArgsPatterns[0], "|", "parent should be deduped when equal to workDir")
}

func (s *GateSuite) TestInjectWorkspaceRmRfRuleQuotesRegexMetacharsInPath() {
	out := injectWorkspaceRmRfRule(nil, "/host/foo.bar", "")
	require.Len(s.T(), out, 1)

	re := regexp.MustCompile(out[0].ArgsPatterns[0])
	require.True(s.T(), re.MatchString("-rf /host/foo.bar/build"))
	// Without QuoteMeta the dot would match any char and let "/host/fooXbar"
	// through. With QuoteMeta it must not.
	require.False(s.T(), re.MatchString("-rf /host/fooXbar/build"))
}

// --- End-to-end Run() with gate enabled ---

func (s *GateSuite) gateRunCfg() *config.Config {
	c := &config.Config{
		ClaudeBinPath:      "claude",
		ContainerImage:     "loop-agent:latest",
		ContainerMemoryMB:  512,
		ContainerCPUs:      1.0,
		APIAddr:            ":8222",
		LoopDir:            "/home/testuser/.loop",
		ContainerKeepAlive: 1,
	}
	c.Browser.Enabled = true
	c.Gates.Agentgate.Enabled = true
	c.Gates.Agentgate.DefaultDecision = types.DecisionAllow
	return c
}

func (s *GateSuite) installRunnerDefaults(cfg *config.Config) {
	s.runner = NewDockerRunner(s.client, cfg, nil)
	s.runner.sys = newDefaultMockSystem()
	s.runner.instanceID = "test-instance"
	s.runner.osRandRead = func(b []byte) (int, error) {
		for i := range b {
			b[i] = 0xbb
		}
		return len(b), nil
	}
	s.runner.osTimeLocalName = func() string { return "Local" }
	s.client.On("NetworkEnsure", mock.Anything, mock.Anything).Maybe().Return(nil)
}

func (s *GateSuite) expectRunCompletes(ctx context.Context, cid string) {
	waitCh := make(chan WaitResponse, 1)
	waitCh <- WaitResponse{StatusCode: 0}
	errCh := make(chan error, 1)
	s.client.On("CopyToContainer", ctx, cid, "/", mock.Anything).Maybe().Return(nil)
	s.client.On("ContainerStart", ctx, cid).Return(nil)
	s.client.On("ContainerWait", ctx, cid).Return((<-chan WaitResponse)(waitCh), (<-chan error)(errCh))
	s.client.On("ContainerLogs", ctx, cid).Return(
		newStringReader(`{"type":"result","result":"ok","session_id":"s1","is_error":false}`), nil,
	)
}

func (s *GateSuite) TestRunGateEnabledWritesPolicyFileAndBindsIt() {
	cfg := s.gateRunCfg()
	s.installRunnerDefaults(cfg)
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "/run/loop")

	resolver := agentgate.NewMultiManagerResolver()
	s.runner.SetGateDeps(resolver, &stubGateRouter{bot: stubGateBot{}}, types.RateLimits{})

	ctx := context.Background()
	var captured *ContainerConfig
	s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cc *ContainerConfig) bool {
		captured = cc
		return true
	}), "loop-ch-1-bbbbbb").Return("cid-real", nil)
	s.expectRunCompletes(ctx, "cid-real")

	_, err := s.runner.Run(ctx, &agent.AgentRequest{ChannelID: "ch-1"})
	require.NoError(s.T(), err)
	require.NotNil(s.T(), captured)

	wantBind := "/run/loop/ch-1/gate-policy.json:/etc/loop/gate-policy.json:ro"
	require.True(s.T(), slices.Contains(captured.Binds, wantBind),
		"binds should include %q; got %v", wantBind, captured.Binds)
	require.False(s.T(), slices.ContainsFunc(captured.Binds, func(b string) bool {
		return strings.Contains(b, "gate.sock")
	}), "no socket bind-mounts — gate is now purely in-container")

	require.Equal(s.T(), "1", findEnv(captured.Env, "LOOP_GATE_ENABLED"))
	require.Equal(s.T(), "/etc/loop/gate-policy.json", findEnv(captured.Env, "LOOP_GATE_POLICY_FILE"))
	require.Equal(s.T(), "ch-1", findEnv(captured.Env, "LOOP_CHANNEL_ID"))
	require.Empty(s.T(), findEnv(captured.Env, "LOOP_GATE_TOKEN"), "the token travels as a file, not env")
	token := copiedFiles(s.T(), s.client)["run/loop/gate-token"].data
	require.Len(s.T(), token, 64)
	require.Equal(s.T(), "loop-ch-1-bbbbbb", findEnv(captured.Env, "LOOP_CONTAINER_ID"))

	// Audit dir is keyed by channel (not containerName), so restarts of the
	// same channel share one accumulating audit history.
	wantAuditBind := "/run/loop/ch-1/audit:/var/log/loop-gate:rw"
	require.True(s.T(), slices.Contains(captured.Binds, wantAuditBind),
		"binds should include audit bind %q; got %v", wantAuditBind, captured.Binds)
	require.Equal(s.T(), "/var/log/loop-gate", findEnv(captured.Env, "LOOP_GATE_AUDIT_DIR"))
	require.Equal(s.T(), "0", findEnv(captured.Env, "LOOP_GATE_AUDIT_RETENTION_DAYS"),
		"retention defaults to 0 when cfg.Gates.Audit.RetentionDays is unset in this test cfg")
	require.Equal(s.T(), "", findEnv(captured.Env, "LOOP_GATE_AUDIT_VERBOSE"),
		"verbose defaults to unset when cfg.Gates.Audit.Verbose is false")

	gotCid, mgr, gotChannel, ok := resolver.ByToken(token)
	require.True(s.T(), ok)
	require.Equal(s.T(), "cid-real", gotCid)
	require.NotNil(s.T(), mgr)
	require.Equal(s.T(), "ch-1", gotChannel)
}

// TestRunGateAuditVerboseSetsEnv asserts that cfg.Gates.Audit.Verbose=true
// surfaces as LOOP_GATE_AUDIT_VERBOSE=1 in the container env. The in-container
// loop-syscallwrap parent reads this to decide whether the FileAuditor drops
// silent allows or logs every decision.
func (s *GateSuite) TestRunGateAuditVerboseSetsEnv() {
	cfg := s.gateRunCfg()
	cfg.Gates.Audit.Verbose = true
	s.installRunnerDefaults(cfg)
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "/run/loop")

	resolver := agentgate.NewMultiManagerResolver()
	s.runner.SetGateDeps(resolver, &stubGateRouter{bot: stubGateBot{}}, types.RateLimits{})

	ctx := context.Background()
	var captured *ContainerConfig
	s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cc *ContainerConfig) bool {
		captured = cc
		return true
	}), "loop-ch-1-bbbbbb").Return("cid-real", nil)
	s.expectRunCompletes(ctx, "cid-real")

	_, err := s.runner.Run(ctx, &agent.AgentRequest{ChannelID: "ch-1"})
	require.NoError(s.T(), err)
	require.NotNil(s.T(), captured)
	require.Equal(s.T(), "1", findEnv(captured.Env, "LOOP_GATE_AUDIT_VERBOSE"))
}

// TestRunGatePolicyWriteErrorFailsRun covers the writeGatePolicyFile error
// branch in createAndStartContainer when the gate is enabled but the policy
// dir MkdirAll fails.
func (s *GateSuite) TestRunGatePolicyWriteErrorFailsRun() {
	cfg := s.gateRunCfg()
	s.installRunnerDefaults(cfg)
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "/run/loop")

	sys := new(testutil.MockSystem)
	sys.On("MkdirAll", "/run/loop/ch-1", mock.Anything).Return(errors.New("eacces"))
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("Getenv", "USER").Return("testuser")
	sys.On("Getenv", mock.Anything).Return("")
	sys.On("Getuid").Return(1000)
	sys.On("Getgid").Return(1000)
	sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	sys.On("UserHomeDir").Return("/home/testuser", nil)
	sys.On("Stat", mock.Anything).Return(nil, os.ErrNotExist)
	sys.On("ExecCommandOutput", mock.Anything, mock.Anything).Return([]byte{}, nil)
	sys.On("Readlink", mock.Anything).Return("", os.ErrNotExist)
	sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)
	sys.On("Remove", mock.Anything).Return(nil)
	s.runner.sys = sys

	ctx := context.Background()
	_, err := s.runner.Run(ctx, &agent.AgentRequest{ChannelID: "ch-1"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating policy dir")
}

// TestRunGateAuditDirErrorFailsRun covers the ensureGateAuditDir error branch
// in createAndStartContainer: gate is enabled, policy file write succeeds, but
// the audit subdir MkdirAll fails. The whole Run must surface the error.
func (s *GateSuite) TestRunGateAuditDirErrorFailsRun() {
	cfg := s.gateRunCfg()
	s.installRunnerDefaults(cfg)
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "/run/loop")

	sys := new(testutil.MockSystem)
	// Specific error for the channel-keyed audit dir; other MkdirAll calls succeed.
	sys.On("MkdirAll", "/run/loop/ch-1/audit", mock.Anything).Return(errors.New("eacces"))
	sys.On("MkdirAll", mock.Anything, mock.Anything).Return(nil)
	sys.On("Getenv", "USER").Return("testuser")
	sys.On("Getenv", mock.Anything).Return("")
	sys.On("Getuid").Return(1000)
	sys.On("Getgid").Return(1000)
	sys.On("WriteFile", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	sys.On("UserHomeDir").Return("/home/testuser", nil)
	sys.On("Stat", mock.Anything).Return(nil, os.ErrNotExist)
	sys.On("ExecCommandOutput", mock.Anything, mock.Anything).Return([]byte{}, nil)
	sys.On("Readlink", mock.Anything).Return("", os.ErrNotExist)
	sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)
	sys.On("Remove", mock.Anything).Return(nil)
	s.runner.sys = sys

	ctx := context.Background()
	_, err := s.runner.Run(ctx, &agent.AgentRequest{ChannelID: "ch-1"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating audit dir")
}

func (s *GateSuite) TestRunGateDisabledNoBindNoEnv() {
	cfg := s.gateRunCfg()
	cfg.Gates.Agentgate.Enabled = false
	s.installRunnerDefaults(cfg)
	s.runner.SetGatePolicy(s.newCompiledPolicy(), "/run/loop")

	ctx := context.Background()
	var captured *ContainerConfig
	s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cc *ContainerConfig) bool {
		captured = cc
		return true
	}), "loop-ch-1-bbbbbb").Return("cid-real", nil)
	s.expectRunCompletes(ctx, "cid-real")

	_, err := s.runner.Run(ctx, &agent.AgentRequest{ChannelID: "ch-1"})
	require.NoError(s.T(), err)
	require.NotNil(s.T(), captured)

	require.False(s.T(), slices.ContainsFunc(captured.Binds, func(b string) bool {
		return strings.Contains(b, "gate-policy.json")
	}))
	require.False(s.T(), slices.ContainsFunc(captured.Env, func(e string) bool {
		return strings.HasPrefix(e, "LOOP_GATE_ENABLED=")
	}))
}
