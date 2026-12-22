package edge_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loaapp/arbor/uplink"
	"github.com/loaapp/arbor/uplink/edge"
	"github.com/loaapp/arbor/uplink/uplinktest"
)

// testLimits are small, so the limits' checks move little data.
var testLimits = uplink.Limits{Frame: 16 << 10, RequestBody: 64 << 10, ResponseBody: 64 << 10, Streams: 8, PingMS: 30000, IdleMS: 120000, MaxAgeMS: 3600000}

// verify takes tokens of the form tok:<tenant>:<app>:ok.
func verify(_ context.Context, token, _, _ string) (edge.Claims, bool) {
	parts := strings.Split(token, ":")
	if len(parts) != 4 || parts[0] != "tok" || parts[3] != "ok" {
		return edge.Claims{}, false
	}
	return edge.Claims{Tenant: parts[1], App: parts[2]}, true
}

type control struct {
	*edge.Edge
	clock *uplinktest.ManualClock
}

func (c control) Advance(d time.Duration) { c.clock.Advance(d) }

// reference is the reference edge in process on a loopback listener, every
// host dialed to it, on a driven clock.
func reference(t *testing.T, limits uplink.Limits) (uplinktest.Edge, *edge.Edge) {
	clock := uplinktest.NewManualClock(time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
	var n atomic.Int64
	e, err := edge.New(edge.Options{Domain: "uplink.test", Scheme: "http", CallbackHost: "id.uplink.test", Verify: verify, Limits: limits, Clock: clock,
		IDs: func() string { return fmt.Sprintf("ws_%d", n.Add(1)) }})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	return uplinktest.Edge{Origin: "http://support--acme.uplink.test", Token: "tok:acme:support:ok", Callback: "http://id.uplink.test/t/acme/callback",
		NetDial: dial, Control: control{e, clock}}, e
}

// The conformance suite against the reference edge: every check passes.
func TestTheReferenceEdgeConforms(t *testing.T) {
	uplinktest.Run(t, func(t *testing.T) uplinktest.Edge {
		e, _ := reference(t, testLimits)
		return e
	})
}

// And with the document's own numbers, the checks that do not move
// limits' worth of data.
func TestTheReferenceEdgeConformsAtTheDocumentsLimits(t *testing.T) {
	e, _ := reference(t, uplink.Limits{})
	res, err := uplinktest.Check(context.Background(), e, uplinktest.Options{Only: []string{"HelloAnsweredWithWelcome", "HelloBoundsEnforced", "RequestRoundTrip", "BodyChunkedWithinFrame", "UnknownFrame", "OversizedFrame", "SlowCallerOverflows"}, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Status != uplinktest.StatusPass {
			t.Errorf("%s: %s %v", r.Name, r.Status, r.Failures)
		}
	}
}

// The suite sees an edge that breaks the protocol: one that adds a prefix
// to the path, and one that answers its own 404 outside the envelope. Each
// fails the check that holds an edge to the rule it breaks, and passes the
// others it was run with.
func TestTheSuiteCatchesABrokenEdge(t *testing.T) {
	for _, c := range []struct {
		name   string
		wrap   func(http.Handler) http.Handler
		fails  string
		passes string
	}{
		{"a prefix added", func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.RequestURI, "/pathnotrewritten/") {
					r.RequestURI = strings.Replace(r.RequestURI, "/pathnotrewritten/", "/pathnotrewritten/prefix/", 1)
				}
				h.ServeHTTP(w, r)
			})
		}, "PathNotRewritten", "HelloAnsweredWithWelcome"},
		{"a plain 404", func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/admin/nodes" {
					http.NotFound(w, r)
					return
				}
				h.ServeHTTP(w, r)
			})
		}, "PathOutsideRulesIs404", "RequestRoundTrip"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ue, e := reference(t, testLimits)
			srv := httptest.NewServer(c.wrap(e))
			t.Cleanup(srv.Close)
			addr := srv.Listener.Addr().String()
			ue.NetDial = func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", addr)
			}
			res, err := uplinktest.Check(context.Background(), ue, uplinktest.Options{Only: []string{c.passes, c.fails}, Timeout: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res {
				if r.Name == c.passes && r.Status != uplinktest.StatusPass {
					t.Errorf("%s: %s %v", r.Name, r.Status, r.Failures)
				}
				if r.Name == c.fails && (r.Status != uplinktest.StatusFail || len(r.Failures) == 0) {
					t.Errorf("%s should fail against %s: %s %v", r.Name, c.name, r.Status, r.Failures)
				}
			}
		})
	}
}

// Against an edge with no Control, the reference's checks are skipped
// with the document's reason.
func TestTheReferencesChecksAreSkippedWithoutControl(t *testing.T) {
	ue, _ := reference(t, testLimits)
	ue.Control = nil
	res, err := uplinktest.Check(context.Background(), ue, uplinktest.Options{Only: []string{"GoawayDeployHandled", "Close1001Handled", "StaleStreamIdAfterHibernation", "RedeployDropsEverySocket", "GoawayDrainsThenCloses"}, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Name == "GoawayDrainsThenCloses" {
			if r.Status != uplinktest.StatusPass {
				t.Errorf("the node's half of %s runs against any edge: %s %v", r.Name, r.Status, r.Failures)
			}
		} else if r.Status != uplinktest.StatusSkip || r.Reason == "" {
			t.Errorf("%s: %s %q", r.Name, r.Status, r.Reason)
		}
	}
	if _, err := uplinktest.Check(context.Background(), ue, uplinktest.Options{Only: []string{"Nope"}}); err == nil {
		t.Error("an unknown check is refused")
	}
}

// wholeBodies is a front door that hands the edge a request only once its
// whole body has arrived, as Cloudflare's does a Worker (uplink-review.md,
// "The conformance run (2026-11-11)").
func wholeBodies(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		h.ServeHTTP(w, r)
	})
}

// knownLengths is a front door that has the whole body before the edge
// runs and tells the edge its length, as a platform that holds the body
// does (uplink-review.md, "The rerun (2026-11-11)"): the reference edge
// then refuses a chunked body past request_body as it does a declared
// Content-Length, 413 with no stream opened (§2.3).
func knownLengths(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		r.TransferEncoding = nil
		h.ServeHTTP(w, r)
	})
}

// Against an edge by URL whose front door delivers a request only once its
// body is complete, the two checks that once waited on the node while the
// caller was still sending pass: ChunkedBodyPastLimitReset whole, and
// ResponseBeforeRequestEnds but for its reference-only half, which its skip
// names; and the same where the front door also tells the edge the body's
// length, so the edge refuses a body past request_body without opening a
// stream. Against the reference edge by URL, the same.
func TestTheBodyChecksPassAnEdgeThatDeliversWholeBodies(t *testing.T) {
	for _, front := range []struct {
		name string
		wrap func(http.Handler) http.Handler
	}{{"whole bodies", wholeBodies}, {"whole bodies of known length", knownLengths}, {"the reference edge by URL", func(h http.Handler) http.Handler { return h }}} {
		t.Run(front.name, func(t *testing.T) {
			ue, e := reference(t, testLimits)
			srv := httptest.NewServer(front.wrap(e))
			t.Cleanup(srv.Close)
			addr := srv.Listener.Addr().String()
			ue.NetDial = func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", addr)
			}
			ue.Control = nil
			res, err := uplinktest.Check(context.Background(), ue, uplinktest.Options{Only: []string{"ResponseBeforeRequestEnds", "ChunkedBodyPastLimitReset"}, Timeout: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res {
				switch r.Name {
				case "ChunkedBodyPastLimitReset":
					if r.Status != uplinktest.StatusPass {
						t.Errorf("%s: %s %v", r.Name, r.Status, r.Failures)
					}
				case "ResponseBeforeRequestEnds":
					if r.Status != uplinktest.StatusSkip || !strings.Contains(r.Reason, "request still open") || len(r.Failures) != 0 {
						t.Errorf("%s: its remote half passes and its skip names the reference-only half: %s %q %v", r.Name, r.Status, r.Reason, r.Failures)
					}
				}
			}
		})
	}
}
