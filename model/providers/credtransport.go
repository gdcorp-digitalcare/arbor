package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// A model header that names a credential source, ${credential:<name>}
// (docs/2026-12-20-design-credential-sources.md), is not resolved when the
// endpoint is built: a token that rotates would make a new client each time.
// The registry keeps the header's pieces (its literal text, resolved as any
// header's, and its credential parts) and wraps the endpoint's HTTP client with
// a RoundTripper that fills the header from the source on each request. The
// client is the same across refreshes: its identity holds the reference and the
// declaration's id, never a token.

// credHeader is one header whose value names credential sources.
type credHeader struct {
	name  string
	parts []domain.TemplatePart
}

// credUse is an endpoint's credential headers and the sources they name,
// looked up when the client was asked for.
type credUse struct {
	app      string
	headers  []credHeader
	bindings map[string]domain.CredentialBinding
}

// slot is what the client's cache key holds of the credential headers,
// apart from the sources' generations: the call's app, the headers' names
// and texts (hashed); never a token. A client in a slot is replaced, not
// added to, when a source's generation changes.
func (u *credUse) slot() string {
	if u == nil || len(u.headers) == 0 {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "app=%s", u.app)
	for _, ch := range u.headers {
		fmt.Fprintf(h, "\x00%s", ch.name)
		for _, p := range ch.parts {
			if p.Credential != "" {
				fmt.Fprintf(h, "\x01%s", p.Credential)
			} else {
				fmt.Fprintf(h, "\x02%s", p.Text)
			}
		}
	}
	return "|cred:" + hex.EncodeToString(h.Sum(nil))
}

// generations is the sources' ids (each a declaration's generation at the
// node), in name order: another is another client.
func (u *credUse) generations() string {
	if u == nil || len(u.headers) == 0 {
		return ""
	}
	names := make([]string, 0, len(u.bindings))
	for n := range u.bindings {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "|%s=%s", n, u.bindings[n].ID)
	}
	return b.String()
}

// wrap is base with the credential headers filled on each request. A nil base
// is a default client; base's timeout, redirect policy and jar are kept.
func (u *credUse) wrap(base *http.Client) *http.Client {
	if base == nil {
		base = &http.Client{}
	}
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	names := make([]string, 0, len(u.bindings))
	for n := range u.bindings {
		names = append(names, n)
	}
	sort.Strings(names)
	return &http.Client{
		Transport:     &credTransport{base: rt, use: u, names: names},
		CheckRedirect: base.CheckRedirect,
		Jar:           base.Jar,
		Timeout:       base.Timeout,
	}
}

// credTransport fills the credential headers of each request, after checking
// the request's scheme, host and port against every source's hosts: a request to another host
// (a redirect included: the client sends it through here again) is refused
// before it is made, with the token never read.
type credTransport struct {
	base  http.RoundTripper
	use   *credUse
	names []string // the sources, sorted
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

func (t *credTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for _, n := range t.names {
		if reason, ok := t.use.bindings[n].AllowsRequest(req.URL.Scheme, req.URL.Hostname(), req.URL.Port()); !ok {
			closeBody(req)
			return nil, domain.New(domain.CodeCredentialHost, fmt.Sprintf("the credential source %q is not sent to %s://%s: %s", n, req.URL.Scheme, req.URL.Host, reason))
		}
	}
	resp, err := t.send(req, req.Body)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// The gateway refused the token: drop what is cached and, when the request
	// can be sent again whole, send it once more with a new one.
	expired := false
	in := domain.SecretContext{App: t.use.app}
	for _, n := range t.names {
		if e, ok := t.use.bindings[n].Source.(domain.CredentialExpirer); ok {
			e.Expire(in)
			expired = true
		}
	}
	if !expired {
		return resp, nil
	}
	var body io.ReadCloser
	switch {
	case req.Body == nil || req.Body == http.NoBody:
		body = req.Body
	case req.GetBody != nil:
		b, gerr := req.GetBody()
		if gerr != nil {
			return resp, nil
		}
		body = b
	default:
		return resp, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	return t.send(req, body)
}

// send is one attempt: a clone of req with body and the headers filled.
func (t *credTransport) send(req *http.Request, body io.ReadCloser) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Body = body
	in := domain.SecretContext{App: t.use.app}
	tokens := map[string]string{}
	for _, ch := range t.use.headers {
		var b strings.Builder
		for _, p := range ch.parts {
			if p.Credential == "" {
				b.WriteString(p.Text)
				continue
			}
			tok, ok := tokens[p.Credential]
			if !ok {
				at, err := t.use.bindings[p.Credential].Source.Credential(req.Context(), in)
				if err != nil {
					closeBody(out)
					return nil, err
				}
				tok = at.Value
				tokens[p.Credential] = tok
			}
			b.WriteString(tok)
		}
		out.Header.Set(ch.name, b.String())
	}
	return t.base.RoundTrip(out)
}
