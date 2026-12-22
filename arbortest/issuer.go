package arbortest

import (
	"context"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
)

// IssuerTenant is the made-up tenant id in a served issuer's URL.
const IssuerTenant = "2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c"

// Issuer is an outside identity issuer (auth/oidc/fakeissuer) served by an
// httptest server on loopback, and the issuer file a node reads it by
// (--identity-issuer): a test's issuer the node reaches through its own
// address guard, which WithIssuer allows as --http-allow would.
type Issuer struct {
	Fake *fakeissuer.Issuer
	// URL is the issuer URL (http://127.0.0.1:<port>/t/<tenant>), the iss
	// its tokens carry; Host its host:port.
	URL, Host string
	// File is the issuer file's path.
	File string
}

// ServeIssuer starts a fake issuer on loopback, closed with the test, and
// writes its issuer file: "issuer: <its URL>" followed by body, the rest
// of the file's keys in YAML (apps, subject, attributes, …).
func ServeIssuer(t testing.TB, body string) *Issuer {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	url := "http://" + host + "/t/" + IssuerTenant
	fake := fakeissuer.New(url, "arbortest-"+t.Name())
	srv.Config.Handler = fake
	srv.Start()
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "issuer.yaml")
	if err := os.WriteFile(file, []byte("issuer: "+url+"\n"+body), 0o600); err != nil {
		t.Fatalf("arbortest: write the issuer file: %v", err)
	}
	return &Issuer{Fake: fake, URL: url, Host: host, File: file}
}

// WithIssuer is a node that trusts i (Config.IdentityIssuer) and whose
// address guard allows i's loopback address (Config.HTTPAllow).
func WithIssuer(i *Issuer) Option {
	return WithConfig(func(c *arbor.Config) {
		c.IdentityIssuer = i.File
		c.HTTPAllow = append(c.HTTPAllow, i.Host)
	})
}

// AwaitIssuer waits for the outside issuer's fetch in flight (the boot's
// first, which the boot does not wait for) to land, joining it (the
// provider's single flight), and fetches nothing when the set has already
// landed (Provider.Await; Refresh would fetch again, flakes.md 2026-12-13):
// a test that needs the key set fetched calls it first. It does nothing on
// a node with no outside issuer.
func (n *Node) AwaitIssuer() {
	n.T.Helper()
	if n.App.OutsideIssuer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(n.Ctx, startGuard)
	defer cancel()
	_ = n.App.OutsideIssuer.Provider.Await(ctx)
}

// Claims are a good access token's claims at now for subject at app (aud
// arbor:<app>, a 15 minute life, a fresh jti), with the changes given (a
// nil value leaves a claim out).
func (i *Issuer) Claims(now time.Time, subject, app string, change map[string]any) map[string]any {
	c := map[string]any{
		"iss": i.URL, "sub": subject, "aud": "arbor:" + app,
		"iat": now.Unix(), "exp": now.Add(15 * time.Minute).Unix(), "jti": i.Fake.NextJTI(),
	}
	maps.Copy(c, change)
	for k, v := range change {
		if v == nil {
			delete(c, k)
		}
	}
	return c
}

// Token is a token the issuer signs over claims, with the fake's options.
func (i *Issuer) Token(t testing.TB, claims map[string]any, opts ...fakeissuer.MintOption) string {
	t.Helper()
	tok, err := i.Fake.Mint(claims, opts...)
	if err != nil {
		t.Fatalf("arbortest: mint an outside token: %v", err)
	}
	return tok
}
