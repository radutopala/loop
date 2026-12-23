// Package attest checks that an image was built by Loop's own CI, from its
// signed build provenance (a GitHub artifact attestation).
package attest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/theupdateframework/go-tuf/v2/metadata/fetcher"
)

const (
	// attestationsURL lists a digest's attestations. It needs no login.
	attestationsURL = "https://api.github.com/repos/radutopala/loop/attestations/"
	repository      = "https://github.com/radutopala/loop"
	issuer          = "https://token.actions.githubusercontent.com"

	// signer is the workflow that publishes the images, on main or a release.
	signer = `^https://github\.com/radutopala/loop/\.github/workflows/base-images\.yaml@refs/(heads/main|tags/v[0-9.]+)$`

	// timeout bounds each request, so a blocked host can't hold up the build.
	timeout = 30 * time.Second

	maxResponse = 16 << 20
)

// Verifier checks images against their attestations.
type Verifier struct {
	client *http.Client
	url    string
	signer string
	// trusted returns the certificates and logs that signatures are checked
	// against.
	trusted func() (root.TrustedMaterial, error)
}

// New creates a Verifier. It keeps Sigstore's trusted root in cacheDir, and
// checks for a newer one on each use.
func New(cacheDir string, transport http.RoundTripper) *Verifier {
	client := &http.Client{Transport: transport, Timeout: timeout}
	return &Verifier{
		client: client, url: attestationsURL, signer: signer,
		trusted: func() (root.TrustedMaterial, error) {
			return root.FetchTrustedRootWithOptions(tuf.DefaultOptions().WithCachePath(cacheDir).
				WithFetcher(fetcher.NewDefaultFetcher().NewFetcherWithHTTPClient(client)))
		},
	}
}

// Verify returns an error unless the image with that digest ("sha256:…") has
// an attestation signed by the workflow that publishes Loop's images.
func (v *Verifier) Verify(ctx context.Context, digest string) error {
	sum, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	if err != nil || len(sum) != 32 || !strings.HasPrefix(digest, "sha256:") {
		return fmt.Errorf("not a sha256 digest: %q", digest)
	}
	bundles, err := v.fetch(ctx, digest)
	if err != nil {
		return fmt.Errorf("getting the attestations of %s: %w", digest, err)
	}
	trusted, err := v.trusted()
	if err != nil {
		return fmt.Errorf("getting Sigstore's trusted root: %w", err)
	}

	verifier, verifierErr := verify.NewVerifier(trusted, verify.WithSignedCertificateTimestamps(1),
		verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	san, sanErr := verify.NewSANMatcher("", v.signer)
	iss, issErr := verify.NewIssuerMatcher(issuer, "")
	// The signer alone isn't enough: another repository can call our workflow.
	identity, identityErr := verify.NewCertificateIdentity(san, iss, certificate.Extensions{
		SourceRepositoryURI: repository, RunnerEnvironment: "github-hosted",
	})
	if err := errors.Join(verifierErr, sanErr, issErr, identityErr); err != nil {
		return err
	}
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithCertificateIdentity(identity))

	errs := []error{fmt.Errorf("no valid attestation for %s", digest)}
	for _, raw := range bundles {
		b := new(bundle.Bundle)
		err := b.UnmarshalJSON(raw)
		if err == nil {
			_, err = verifier.Verify(b, policy)
		}
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// fetch returns the digest's attestations, each a Sigstore bundle.
func (v *Verifier) fetch(ctx context.Context, digest string) ([]json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.url+digest, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %s", resp.Status)
	}
	var body struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(&body); err != nil {
		return nil, err
	}
	bundles := make([]json.RawMessage, 0, len(body.Attestations))
	for _, a := range body.Attestations {
		bundles = append(bundles, a.Bundle)
	}
	return bundles, nil
}
