package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// SignerKind names how a request to a host is signed. It is a name and
// nothing else: the node looks a signer up by it (Deps.Signers of the module,
// the root's registry) and the row never holds one. Two kinds exist.
type SignerKind string

const (
	// SignNone is a request that carries its token alone: the daemon's bearer
	// token in the token header, nothing signed in front of it.
	SignNone SignerKind = ""
	// SignByBackend is a request the backend signs: the node holds a Signer
	// for the backend and every request to the host passes through it before
	// it is sent (a platform that admits a caller by a signature over the
	// request).
	SignByBackend SignerKind = "backend"
)

// Valid says k is one of the two kinds.
func (k SignerKind) Valid() bool { return k == SignNone || k == SignByBackend }

// Signer signs one outgoing request to a host, in place: it sets what the
// backend's front door needs (headers) from the request as it stands, body
// included (req.GetBody). It reads the node's own credentials and never
// puts one anywhere but on the request. The root implements it for a
// backend; this package ships none. Safe for concurrent use.
type Signer interface {
	Sign(ctx context.Context, req *http.Request) error
}

// Access is how a provisioner's host is reached beyond its endpoint: a
// value the provisioner returns with the host (Host.Access, HostStatus.Access)
// and the row keeps beside the endpoint. It holds no secret: the daemon's
// token is derived on demand and never stored, and a signer is looked up by
// its kind on the node. It comes only from the provisioner, never from an
// application's settings or a caller's request. The zero value is the safe
// one, a host that is not local (guarded, https); a local backend says so with
// LocalAccess.
type Access struct {
	// TokenHeader is the header the daemon's token rides in, as the whole
	// header value. Empty: "Authorization: Bearer <token>".
	TokenHeader string `json:"token_header,omitempty"`
	// Signer is how requests to the host are signed.
	Signer SignerKind `json:"signer,omitempty"`
	// Local says the host is one a local backend of this node started and
	// published at a loopback literal: only then may the node reach a loopback
	// address, and over plain http (the address guard still judges any address
	// that is not a loopback literal). The zero value is a host that is not
	// local: every connection to it goes through the node's address guard and
	// the endpoint is https. A signed host is never local.
	Local bool `json:"local,omitempty"`
}

// Transport is where a host answers and how to reach it: the endpoint (a
// base URL, its scheme included, no trailing slash) with the Access.
type Transport struct {
	Endpoint string
	Access
}

// LocalAccess is the Access of a host a local backend of this node published at
// a loopback literal, as Docker's are: the token in "Authorization: Bearer",
// nothing signed. It is the one Access the row keeps as a bare URL.
func LocalAccess() Access { return Access{Local: true} }

// NewTransport is the endpoint with how to reach it.
func NewTransport(endpoint string, a Access) Transport {
	return Transport{Endpoint: strings.TrimRight(endpoint, "/"), Access: a}
}

// Scheme is the endpoint's scheme, "" when it is not a URL.
func (t Transport) Scheme() string {
	u, err := url.Parse(t.Endpoint)
	if err != nil {
		return ""
	}
	return u.Scheme
}

// Validate says the transport can be used: an http or https endpoint, a
// known signer kind, and a token header that is a header name. A remote host
// is https.
func (t Transport) Validate() error {
	bad := func(field, msg string) error {
		return domain.Invalid("the workspace host's transport does not fit: "+msg, domain.FieldDetail(field, "invalid", msg))
	}
	u, err := url.Parse(t.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return bad("endpoint", "an http or https base URL with a host")
	}
	if !t.Signer.Valid() {
		return bad("signer", "no signer, or the backend's")
	}
	if t.TokenHeader != "" {
		if why := domain.TokenHeaderRefusal(t.TokenHeader); why != "" {
			return bad("token_header", why)
		}
	}
	if t.Signer != SignNone && t.Local {
		return bad("local", "a host whose requests are signed is never a local one")
	}
	if !t.Local && u.Scheme != "https" {
		return bad("endpoint", "a host that is not local is reached over https: the token would cross the network in the clear")
	}
	return nil
}

// transportJSON is the object form of a transport.
type transportJSON struct {
	Endpoint string `json:"endpoint"`
	Access
}

// Encode is the form the row keeps in its endpoint field: the endpoint as it
// is for the zero Access (so a Docker host's row is the bare URL it always
// was; also a host with no endpoint yet), else a JSON object. DecodeTransport reads either; two transports are
// the same when their encodings are equal.
func (t Transport) Encode() string {
	if t.Access == LocalAccess() || t.Endpoint == "" {
		return t.Endpoint
	}
	raw, _ := json.Marshal(transportJSON{t.Endpoint, t.Access})
	return string(raw)
}

// DecodeTransport reads what a row's endpoint field holds: "" is no
// transport (a host with nothing to say yet), a bare URL is LocalAccess,
// a JSON object is a transport. It does not judge it (Validate does).
func DecodeTransport(field string) (Transport, error) {
	if field == "" {
		return Transport{}, nil
	}
	if !strings.HasPrefix(field, "{") {
		return NewTransport(field, LocalAccess()), nil
	}
	var in transportJSON
	dec := json.NewDecoder(strings.NewReader(field))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		return Transport{}, domain.Invalid("the workspace row's host transport is not one this node wrote", domain.FieldDetail("endpoint", "invalid", "a bare URL or one object of the fields the node writes"))
	}
	return NewTransport(in.Endpoint, in.Access), nil
}

// SignedTransport is base with every request passed through signer first.
// The request is cloned (a RoundTripper never changes the caller's), its body
// made readable again so the signer may hash it and the transport still send
// it. A signer that fails fails the request, unsent, with its error.
func SignedTransport(base http.RoundTripper, signer Signer) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return signedTransport{base: base, signer: signer}
}

type signedTransport struct {
	base   http.RoundTripper
	signer Signer
}

func (s signedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	switch {
	case req.GetBody != nil:
		out.Body, _ = req.GetBody()
	case req.Body != nil && req.Body != http.NoBody:
		raw, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
		out.Body, _ = out.GetBody()
		out.ContentLength = int64(len(raw))
	}
	if err := s.signer.Sign(req.Context(), out); err != nil {
		if out.Body != nil {
			_ = out.Body.Close()
		}
		return nil, err
	}
	return s.base.RoundTrip(out)
}
