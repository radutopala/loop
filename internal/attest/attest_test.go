package attest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	// testDigest is the v2026.12.58 release's checksums.txt, whose real
	// attestation is in testdata, with the trusted root of that time.
	testDigest = "sha256:14ce8e6906b44faaecf8af2883ec7d69e1fac84dc71bdd59e512e06bcbb9ff62"

	// testSigner is the workflow that signed it.
	testSigner = `^https://github\.com/radutopala/loop/\.github/workflows/release\.yaml@refs/tags/v[0-9.]+$`
)

type VerifierSuite struct {
	suite.Suite
	status   int
	body     string
	verifier *Verifier
}

func TestVerifierSuite(t *testing.T) {
	suite.Run(t, new(VerifierSuite))
}

func (s *VerifierSuite) SetupTest() {
	body, err := os.ReadFile("testdata/attestations.json")
	require.NoError(s.T(), err)
	s.status, s.body = http.StatusOK, string(body)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/sha256:") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.body))
	}))
	s.T().Cleanup(server.Close)

	s.verifier = New(s.T().TempDir(), http.DefaultTransport)
	s.verifier.url = server.URL + "/"
	s.verifier.signer = testSigner
	s.verifier.trusted = func() (root.TrustedMaterial, error) {
		data, err := os.ReadFile("testdata/trusted_root.json")
		if err != nil {
			return nil, err
		}
		return root.NewTrustedRootFromJSON(data)
	}
}

func (s *VerifierSuite) TestVerified() {
	require.NoError(s.T(), s.verifier.Verify(context.Background(), testDigest))

	// One that doesn't verify beside it changes nothing.
	s.body = strings.Replace(s.body, `"attestations": [`, `"attestations": [{"bundle": {}},`, 1)
	require.NoError(s.T(), s.verifier.Verify(context.Background(), testDigest))
}

func (s *VerifierSuite) TestRejected() {
	other := "sha256:" + strings.Repeat("ab", 32)
	tests := []struct {
		name    string
		digest  string
		setup   func()
		wantErr string
	}{
		{name: "another digest", digest: other, wantErr: "does not match any digest"},
		{name: "another workflow", digest: testDigest, setup: func() { s.verifier.signer = signer }, wantErr: "no valid attestation"},
		{name: "altered statement", digest: testDigest, setup: func() {
			s.body = strings.Replace(s.body, `"payload": "ey`, `"payload": "eyI`, 1)
		}, wantErr: "no valid attestation"},
		{name: "no attestations", digest: testDigest, setup: func() { s.body = `{"attestations": []}` }, wantErr: "no valid attestation"},
		{name: "none known", digest: testDigest, setup: func() { s.status = http.StatusNotFound }, wantErr: "404"},
		{name: "not JSON", digest: testDigest, setup: func() { s.body = "<html>" }, wantErr: "getting the attestations"},
		{name: "unreachable", digest: testDigest, setup: func() { s.verifier.url = "http://127.0.0.1:0/" }, wantErr: "getting the attestations"},
		{name: "bad URL", digest: testDigest, setup: func() { s.verifier.url = "\x00" }, wantErr: "getting the attestations"},
		{name: "bad signer", digest: testDigest, setup: func() { s.verifier.signer = "(" }, wantErr: "missing closing"},
		{name: "not hex", digest: "sha256:zz", wantErr: "not a sha256 digest"},
		{name: "short", digest: "sha256:abcd", wantErr: "not a sha256 digest"},
		{name: "no algorithm", digest: strings.TrimPrefix(testDigest, "sha256:"), wantErr: "not a sha256 digest"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.setup != nil {
				tt.setup()
			}
			require.ErrorContains(s.T(), s.verifier.Verify(context.Background(), tt.digest), tt.wantErr)
		})
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("blocked")
}

func (s *VerifierSuite) TestTrustedRootUnreachable() {
	s.verifier.trusted = New(s.T().TempDir(), failingTransport{}).trusted
	require.ErrorContains(s.T(), s.verifier.Verify(context.Background(), testDigest), "getting Sigstore's trusted root")
}

// Only the workflow that publishes the images counts, on main or a release.
func (s *VerifierSuite) TestSigner() {
	const workflow = "https://github.com/radutopala/loop/.github/workflows/base-images.yaml@refs/"
	require.Regexp(s.T(), signer, workflow+"heads/main")
	require.Regexp(s.T(), signer, workflow+"tags/v2026.12.58")
	require.NotRegexp(s.T(), signer, workflow+"heads/main2")
	require.NotRegexp(s.T(), signer, workflow+"pull/1/merge")
	require.NotRegexp(s.T(), signer, strings.Replace(workflow, "radutopala", "someone", 1)+"heads/main")
}
