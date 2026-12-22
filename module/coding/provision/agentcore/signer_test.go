package agentcore_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/smithy-go"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/agentcore"
	"github.com/loaapp/arbor/module/coding/provision/agentcore/agentcoretest"
	"github.com/loaapp/arbor/module/coding/provision/provisiontest"
)

const (
	testKey    = "AKIDEXAMPLEEXAMPLE"
	testSecret = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
	testRegion = "us-east-1"
)

// verifier is a front door that checks a request's SigV4 signature for real (agentcoretest.Verify).
type verifier struct {
	mu       sync.Mutex
	verified int
	refused  []string
	seen     []http.Header
	signed   []string
}

func (v *verifier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	creds := aws.Credentials{AccessKeyID: testKey, SecretAccessKey: testSecret}
	if why := agentcoretest.Verify(r, body, creds, testRegion); why != "" {
		v.mu.Lock()
		v.refused = append(v.refused, why)
		v.mu.Unlock()
		http.Error(w, "forbidden: "+why, http.StatusForbidden)
		return
	}
	v.mu.Lock()
	v.verified++
	v.seen = append(v.seen, r.Header.Clone())
	v.signed = agentcoretest.SignedHeaders(r)
	v.mu.Unlock()
	_, _ = io.WriteString(w, "ok")
}

func newSigner(t *testing.T) (*agentcore.Signer, *provisiontest.Clock) {
	t.Helper()
	clock := provisiontest.NewClock()
	signer := agentcore.NewSigner(credentials.NewStaticCredentialsProvider(testKey, testSecret, ""), testRegion, clock)
	// these tests verify signatures against a server on loopback, which no AgentCore rule admits: the rule's own tests follow
	signer.SetHostRule(func(*url.URL) error { return nil })
	return signer, clock
}

func signedClient(s provision.Signer, tamper func(*http.Request)) *http.Client {
	var base http.RoundTripper = http.DefaultTransport
	if tamper != nil {
		base = roundTrip(func(r *http.Request) (*http.Response, error) { tamper(r); return http.DefaultTransport.RoundTrip(r) })
	}
	return &http.Client{Transport: provision.SignedTransport(base, s)}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func send(t *testing.T, c *http.Client, method, url, body string, hdr map[string]string) int {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

func TestARequestIsSignedOverTheExactRequestSent(t *testing.T) {
	v := &verifier{}
	srv := httptest.NewServer(v)
	defer srv.Close()
	signer, _ := newSigner(t)
	c := signedClient(signer, nil)
	token := map[string]string{"X-Workspace-Token": "wst_secret-token"}
	for name, req := range map[string]struct{ method, path, body string }{
		"a GET with a query":    {"GET", "/control/status?wait=25s", ""},
		"a PUT with a body":     {"PUT", "/control/setup", `{"version":1}`},
		"a POST of an MCP call": {"POST", "/mcp", `{"jsonrpc":"2.0","method":"tools/call"}`},
	} {
		if got := send(t, c, req.method, srv.URL+req.path, req.body, token); got != http.StatusOK {
			t.Errorf("%s: status %d, want 200 (refused: %v)", name, got, v.refused)
		}
	}
	if v.verified != 3 {
		t.Fatalf("verified %d requests, refused %v", v.verified, v.refused)
	}
	// the signature covers the host, the payload hash and the daemon's token header
	signed := strings.Join(v.signed, ";")
	for _, want := range []string{"host", "x-amz-content-sha256", "x-workspace-token", "x-amz-date"} {
		if !strings.Contains(signed, want) {
			t.Errorf("signed headers %q lack %s", signed, want)
		}
	}
	for _, hd := range v.seen {
		if hd.Get("Authorization") == "" || !strings.Contains(hd.Get("Authorization"), "Signature=") {
			t.Error("a request arrived without a signature")
		}
	}
}

func TestARequestChangedAfterItWasSignedDoesNotVerify(t *testing.T) {
	signer, _ := newSigner(t)
	cases := map[string]func(*http.Request){
		"the body":           func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(`{"version":2}`)); r.ContentLength = 13 },
		"the daemon's token": func(r *http.Request) { r.Header.Set("X-Workspace-Token", "wst_another") },
		"the path":           func(r *http.Request) { r.URL.Path = "/control/other" },
		"the method":         func(r *http.Request) { r.Method = http.MethodPost },
	}
	for name, tamper := range cases {
		v := &verifier{}
		srv := httptest.NewServer(v)
		got := send(t, signedClient(signer, tamper), "PUT", srv.URL+"/control/setup", `{"version":1}`, map[string]string{"X-Workspace-Token": "wst_secret-token"})
		srv.Close()
		if got != http.StatusForbidden || v.verified != 0 {
			t.Errorf("a request whose %s changed after the signature: status %d verified %d (refused %v), want 403", name, got, v.verified, v.refused)
		}
	}
	// and a request nobody signed does not verify either
	v := &verifier{}
	srv := httptest.NewServer(v)
	defer srv.Close()
	if got := send(t, http.DefaultClient, "GET", srv.URL+"/ping", "", nil); got != http.StatusForbidden {
		t.Errorf("an unsigned request: status %d, want 403", got)
	}
}

func TestTheSigningTimeIsTheNodesClock(t *testing.T) {
	v := &verifier{}
	srv := httptest.NewServer(v)
	defer srv.Close()
	signer, clock := newSigner(t)
	c := signedClient(signer, nil)
	send(t, c, "GET", srv.URL+"/ping", "", nil)
	clock.Advance(3 * time.Hour)
	send(t, c, "GET", srv.URL+"/ping", "", nil)
	if len(v.seen) != 2 || v.seen[0].Get("X-Amz-Date") == v.seen[1].Get("X-Amz-Date") {
		t.Fatalf("dates %v: the signature is made at the injected clock's time, per request", v.seen)
	}
}

type failingCreds struct{ err error }

func (f failingCreds) Retrieve(context.Context) (aws.Credentials, error) {
	return aws.Credentials{}, f.err
}

// Credentials that cannot be loaded (an SSO session that expired) refuse the request before it is sent: never
// unsigned, never retried by the node, and the error carries no credential.
func TestCredentialsThatCannotBeLoadedStopTheRequestUnsent(t *testing.T) {
	v := &verifier{}
	srv := httptest.NewServer(v)
	defer srv.Close()
	secretish := errors.New("the SSO session expired: SECRET-ACCESS-KEY-FRAGMENT")
	signer := agentcore.NewSigner(failingCreds{secretish}, testRegion, provisiontest.NewClock())
	signer.SetHostRule(func(*url.URL) error { return nil })
	req, _ := http.NewRequest("GET", srv.URL+"/ping", nil)
	_, err := (&http.Client{Transport: provision.SignedTransport(http.DefaultTransport, signer)}).Do(req)
	if err == nil || !strings.Contains(err.Error(), "AWS credentials") {
		t.Fatalf("Do = %v, want the credentials refusal", err)
	}
	if !domain.HasCode(unwrapURL(err), provision.CodeUnavailable) {
		t.Fatalf("error %v is not an unavailable.workspace_host", err)
	}
	if domain.IsRetryable(unwrapURL(err)) {
		t.Fatal("expired credentials are the operator's to renew, not retried")
	}
	if v.verified+len(v.refused) != 0 {
		t.Fatal("a request was sent")
	}
}

// unwrapURL is the domain error inside the *url.Error an http.Client wraps a RoundTripper's error in.
func unwrapURL(err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if domain.As(e) != nil {
			return e
		}
	}
	return err
}

// counting is a base transport that says it was reached.
type counting struct{ sent int }

func (c *counting) RoundTrip(*http.Request) (*http.Response, error) {
	c.sent++
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
}

type countingCreds struct{ asked int }

func (c *countingCreds) Retrieve(context.Context) (aws.Credentials, error) {
	c.asked++
	return aws.Credentials{AccessKeyID: testKey, SecretAccessKey: testSecret}, nil
}

// A row from an older build, an edited database or a bug can carry any address with the signer kind of this backend. The signer
// is the last place the address is judged, for every request, by the provisioner's own rule: nothing is signed, no credential
// is asked for, nothing is sent, and the refusal says why.
func TestAStoredHostThatIsNotASessionAddressIsNeverSignedTo(t *testing.T) {
	r := newProvisionerFor(t)
	creds := &countingCreds{}
	signer := agentcore.NewSigner(creds, testRegion, provisiontest.NewClock())
	signer.SetHostRule(r.HostRule())
	base := &counting{}
	client := &http.Client{Transport: provision.SignedTransport(base, signer)}
	for name, target := range map[string]string{
		"an S3 bucket named like the service": "https://x--bedrock-agentcore.s3.us-east-1.amazonaws.com/control/status",
		"the same with no region":             "https://x--bedrock-agentcore.s3.amazonaws.com/mcp",
		"another region":                      "https://abc123.bedrock-agentcore.eu-west-1.amazonaws.com/mcp",
		"another service":                     "https://abc123.execute-api.us-east-1.amazonaws.com/",
		"a look-alike":                        "https://abc123.bedrock-agentcore.us-east-1.amazonaws.com.evil.example/",
		"an address":                          "https://203.0.113.9/mcp",
		"plain http":                          "http://abc123.bedrock-agentcore.us-east-1.amazonaws.com/mcp",
		"another port":                        "https://abc123.bedrock-agentcore.us-east-1.amazonaws.com:8443/mcp",
		"a user":                              "https://u:p@abc123.bedrock-agentcore.us-east-1.amazonaws.com/mcp",
	} {
		req, _ := http.NewRequest("PUT", target, strings.NewReader(`{"credential":{"token":"GIT-CREDENTIAL"}}`))
		req.Header.Set("X-Workspace-Token", "wst_secret-token")
		_, err := client.Do(req)
		if err == nil {
			t.Errorf("%s: the request went", name)
			continue
		}
		if !domain.HasCode(unwrapURL(err), provision.CodeUnavailable) || domain.IsRetryable(unwrapURL(err)) {
			t.Errorf("%s: %v, want a refusal that is not retried", name, err)
		}
		if !strings.Contains(err.Error(), "not signed and was not sent") {
			t.Errorf("%s: the refusal is not readable: %v", name, err)
		}
		for _, secret := range []string{"GIT-CREDENTIAL", "wst_secret-token"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the refusal carries %s", name, secret)
			}
		}
	}
	if base.sent != 0 || creds.asked != 0 {
		t.Fatalf("sent %d, credentials asked for %d: a request to a host that is no session address got further than the rule", base.sent, creds.asked)
	}
	// and a session address passes, signed
	req, _ := http.NewRequest("GET", "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws/ping", nil)
	if _, err := client.Do(req); err != nil || base.sent != 1 || creds.asked != 1 {
		t.Fatalf("a session address: %v, sent %d, credentials %d", err, base.sent, creds.asked)
	}
	// a signer with no rule signs nothing
	bare := agentcore.NewSigner(creds, testRegion, provisiontest.NewClock())
	req, _ = http.NewRequest("GET", "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws/ping", nil)
	if _, err := (&http.Client{Transport: provision.SignedTransport(base, bare)}).Do(req); err == nil || base.sent != 1 {
		t.Fatalf("a signer with no rule: %v, sent %d, want a refusal and nothing sent", err, base.sent)
	}
}

func newProvisionerFor(t *testing.T) *agentcore.Provisioner {
	t.Helper()
	clock := provisiontest.NewClock()
	p, err := agentcore.New(agentcore.Config{Runtimes: runtimes(), Client: agentcore.NewFake(clock), Clock: clock, IDs: &provisiontest.IDs{}, Environment: environment("env-a")})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type apiError struct{ code string }

func (e apiError) Error() string                 { return e.code }
func (e apiError) ErrorCode() string             { return e.code }
func (e apiError) ErrorMessage() string          { return e.code }
func (e apiError) ErrorFault() smithy.ErrorFault { return smithy.FaultUnknown }

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// A failure to read the credentials is retryable when a retry can mend it (the network, a service that asked for time or that
// failed) and final when the operator has to act (nothing configured, an expired SSO session, access denied).
func TestCredentialFailuresAreClassifiedAsTransientOrFinal(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		retry bool
	}{
		{"the network timed out", timeoutErr{}, true},
		{"the connection was cut", io.ErrUnexpectedEOF, true},
		{"throttled by STS", apiError{"ThrottlingException"}, true},
		{"the service is unavailable", apiError{"ServiceUnavailable"}, true},
		{"an internal failure", apiError{"InternalFailure"}, true},
		{"the token is expired", apiError{"ExpiredToken"}, false},
		{"access denied", apiError{"AccessDenied"}, false},
		{"a bad token", apiError{"InvalidClientTokenId"}, false},
		{"no credentials configured", errors.New("failed to refresh cached credentials, no EC2 IMDS role found"), false},
		{"the SSO session expired", errors.New("the SSO session has expired or is invalid: run aws sso login"), false},
	}
	for _, c := range cases {
		signer := agentcore.NewSigner(failingCreds{c.err}, testRegion, provisiontest.NewClock())
		signer.SetHostRule(func(*url.URL) error { return nil })
		req, _ := http.NewRequest("GET", "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws/ping", nil)
		_, err := (&http.Client{Transport: provision.SignedTransport(&counting{}, signer)}).Do(req)
		if err == nil || domain.IsRetryable(unwrapURL(err)) != c.retry {
			t.Errorf("%s: %v (retryable %v), want retryable=%v", c.name, err, domain.IsRetryable(unwrapURL(err)), c.retry)
		}
	}
}
