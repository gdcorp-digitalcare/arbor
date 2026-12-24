package provision_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

func TestTheZeroAccessEncodesAsTheBareEndpoint(t *testing.T) {
	tr := provision.NewTransport("http://127.0.0.1:49153/", provision.LocalAccess())
	if got := tr.Encode(); got != "http://127.0.0.1:49153" {
		t.Fatalf("encoded = %q, want the bare URL a Docker row always held", got)
	}
	back, err := provision.DecodeTransport(tr.Encode())
	if err != nil || back != tr {
		t.Fatalf("decoded = %+v, %v", back, err)
	}
}

func TestAnAccessRoundTripsThroughTheRowsField(t *testing.T) {
	tr := provision.NewTransport("https://hosts.example.test/x", provision.Access{TokenHeader: "X-Workspace-Token", Signer: provision.SignByBackend})
	enc := tr.Encode()
	if strings.Contains(enc, "wst_") || !strings.HasPrefix(enc, "{") {
		t.Fatalf("encoded = %q", enc)
	}
	back, err := provision.DecodeTransport(enc)
	if err != nil || back != tr {
		t.Fatalf("decoded = %+v, %v", back, err)
	}
	if back.Scheme() != "https" {
		t.Fatalf("scheme = %q", back.Scheme())
	}
	if e, err := provision.DecodeTransport(`{"endpoint":"https://a","token":"wst_x"}`); err == nil || !domain.HasCode(err, "req.invalid") {
		t.Fatalf("a field the node never writes (%v) = %v, want internal", e, err)
	}
	if got, err := provision.DecodeTransport(""); err != nil || got != (provision.Transport{}) {
		t.Fatalf("empty = %+v, %v", got, err)
	}
}

func TestATransportIsValidatedWhereItIsUsed(t *testing.T) {
	ok := provision.NewTransport("https://h.example.test", provision.Access{TokenHeader: "X-T", Signer: provision.SignByBackend})
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, tr := range map[string]provision.Transport{
		"not a url":           provision.NewTransport("::", provision.Access{}),
		"no host":             provision.NewTransport("https://", provision.Access{}),
		"ftp":                 provision.NewTransport("ftp://h", provision.Access{}),
		"unknown signer":      provision.NewTransport("https://h", provision.Access{Signer: "any"}),
		"bad header":          provision.NewTransport("https://h", provision.Access{TokenHeader: "X T"}),
		"not local over http": provision.NewTransport("http://h.example.test", provision.Access{}),
		"signed and local":    provision.NewTransport("https://h", provision.Access{Local: true, Signer: provision.SignByBackend}),
		"authorization":       provision.NewTransport("https://h", provision.Access{TokenHeader: "Authorization"}),
		"content type":        provision.NewTransport("https://h", provision.Access{TokenHeader: "Content-Type"}),
		"host header":         provision.NewTransport("https://h", provision.Access{TokenHeader: "Host"}),
	} {
		if err := tr.Validate(); !domain.HasCode(err, "req.invalid") {
			t.Errorf("%s: %v, want req.invalid", name, err)
		}
	}
	if err := provision.NewTransport("http://127.0.0.1:1", provision.LocalAccess()).Validate(); err != nil {
		t.Fatalf("a local published host over http: %v", err)
	}
}

type fakeSigner struct {
	sawBody string
	err     error
}

func (f *fakeSigner) Sign(_ context.Context, req *http.Request) error {
	if f.err != nil {
		return f.err
	}
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		f.sawBody = string(b)
		req.Body, _ = req.GetBody()
	}
	req.Header.Set("X-Signed", "yes")
	return nil
}

func TestASignedTransportSignsAClonedRequestAndStillSendsItsBody(t *testing.T) {
	var gotSigned, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotSigned, gotBody = r.Header.Get("X-Signed"), string(b)
	}))
	defer srv.Close()
	f := &fakeSigner{}
	c := &http.Client{Transport: provision.SignedTransport(nil, f)}
	req, _ := http.NewRequest(http.MethodPost, srv.URL, io.NopCloser(strings.NewReader("payload")))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotSigned != "yes" || gotBody != "payload" || f.sawBody != "payload" {
		t.Fatalf("signed=%q body=%q signer saw %q", gotSigned, gotBody, f.sawBody)
	}
	if req.Header.Get("X-Signed") != "" {
		t.Fatal("the caller's request was changed")
	}
}

func TestASignerThatFailsSendsNothing(t *testing.T) {
	sent := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent = true }))
	defer srv.Close()
	want := errors.New("credentials expired")
	c := &http.Client{Transport: provision.SignedTransport(nil, &fakeSigner{err: want})}
	_, err := c.Get(srv.URL)
	if !errors.Is(err, want) || sent {
		t.Fatalf("err=%v sent=%v", err, sent)
	}
}

func TestMemoryReportsTheAccessItWasGiven(t *testing.T) {
	m := newMemory()
	m.SetAccess(provision.Access{TokenHeader: "X-T", Signer: provision.SignByBackend})
	spec := provision.Spec{WorkspaceID: "ws_1", TokenSHA256: strings.Repeat("a", 64)}
	h, err := m.Provision(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	st, err := m.Status(context.Background(), h.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if h.Access != st.Access || h.Access.Local || h.Access.Signer != provision.SignByBackend {
		t.Fatalf("host %+v status %+v", h.Access, st.Access)
	}
	if h.Transport().Encode() == h.Endpoint {
		t.Fatal("a remote host's transport encodes as a bare URL")
	}
}

func TestStrictDecodingRefusesWhatTheNodeNeverWrote(t *testing.T) {
	for _, field := range []string{`{"endpoint":"https://a","signer":"x"}`, `{"endpoint":"https://a"} trailing`, `{"endpoint":`, `{"endpoint":"https://a","extra":1}`} {
		tr, err := provision.DecodeTransport(field)
		if err == nil {
			err = tr.Validate()
		}
		if err == nil {
			t.Errorf("%q was read as %+v", field, tr)
		}
	}
}
