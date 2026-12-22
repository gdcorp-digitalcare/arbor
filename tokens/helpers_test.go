package tokens_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tokens"
)

const (
	iss     = "https://id.example.test/t/4d3c2b1a-0f9e-4d8c-b7a6-5f4e3d2c1b0a"
	subject = "service:9a8b7c6d-5e4f-4a3b-9c2d-1e0f9a8b7c6d"
)

var t0 = time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)

// uplink and blobs are two requests the fake answers.
var (
	uplink = domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk", Scope: "edge.uplink:connect"}
	blobs  = domain.TokenRequest{Audience: "edge:blobs", App: "helpdesk", Scope: "edge.blobs:use"}
)

// logs records a source's log lines.
type logs struct {
	mu    sync.Mutex
	lines []slog.Record
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }
func (l *logs) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, r)
	return nil
}
func (l *logs) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logs) WithGroup(string) slog.Handler      { return l }

// count is the lines at level whose message holds text.
func (l *logs) count(level slog.Level, text string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, r := range l.lines {
		if r.Level == level && strings.Contains(r.Message, text) {
			n++
		}
	}
	return n
}

// attr is the value of key on the last line whose message holds text.
func (l *logs) attr(text, key string) slog.Value {
	l.mu.Lock()
	defer l.mu.Unlock()
	var v slog.Value
	for _, r := range l.lines {
		if strings.Contains(r.Message, text) {
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == key {
					v = a.Value
				}
				return true
			})
		}
	}
	return v
}

// rig is a source against the fake issuer in process, on a manual clock
// both read, with the fleet's key made and registered.
type rig struct {
	clock *memory.Clock
	fake  *fakeissuer.Issuer
	keys  *tokens.MemoryKeys
	key   tokens.Key
	logs  *logs
	src   *tokens.Source
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{clock: memory.NewClock(t0), fake: fakeissuer.New(iss, "tokens"), keys: tokens.NewMemoryKeys(), logs: &logs{}}
	r.fake.SetClock(r.clock.Now)
	r.fake.Serve(subject, "helpdesk")
	k, err := tokens.NewKey()
	require.NoError(t, err)
	require.NoError(t, r.keys.Put(context.Background(), k))
	require.NoError(t, r.keys.SetActive(context.Background(), k.Kid, ""))
	r.key = k
	r.register(t, k)
	r.src = r.source(t, r.keys, "")
	return r
}

// register makes k a key of the principal at the fake.
func (r *rig) register(t *testing.T, k tokens.Key) {
	t.Helper()
	kid, err := r.fake.Register(subject, &k.Private.PublicKey)
	require.NoError(t, err)
	require.Equal(t, k.Kid, kid, "the fake's thumbprint and the source's agree")
}

// source is another source on the rig's issuer and clock, over keys,
// signing as sub ("" the principal), closed with the test.
func (r *rig) source(t *testing.T, keys tokens.Keys, sub string) *tokens.Source {
	t.Helper()
	if sub == "" {
		sub = subject
	}
	return r.sourceWith(t, func(c *tokens.Config) { c.Keys, c.Subject = keys, sub })
}

// sourceWith is another source on the rig's issuer, clock, keys and logs,
// with the changes given to its configuration, closed with the test.
func (r *rig) sourceWith(t *testing.T, change func(*tokens.Config)) *tokens.Source {
	t.Helper()
	cfg := tokens.Config{Issuer: iss, Subject: subject, Client: r.fake.Client(), Keys: r.keys, Clock: r.clock,
		IDs: memory.NewIDGen("jti"), Random: domain.SeededRandom(7), Logger: slog.New(r.logs)}
	change(&cfg)
	s := tokens.New(cfg)
	t.Cleanup(s.Close)
	return s
}

// has is whether the last line whose message holds text carries key.
func (l *logs) has(text, key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	found := false
	for _, r := range l.lines {
		if strings.Contains(r.Message, text) {
			found = false
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == key {
					found = true
				}
				return true
			})
		}
	}
	return found
}

// fetches is the token endpoint's count.
func (r *rig) fetches() int { return r.fake.Fetches(fakeissuer.Token) }

// arrived waits for a request to reach the fake's gate.
func (r *rig) arrived(t *testing.T) {
	t.Helper()
	select {
	case <-r.fake.Arrived():
	case <-time.After(10 * time.Second):
		t.Fatal("no request reached the issuer's gate")
	}
}

type result struct {
	tok domain.AccessToken
	err error
}

// async asks src for req on a goroutine.
func async(src domain.TokenSource, ctx context.Context, req domain.TokenRequest) <-chan result {
	out := make(chan result, 1)
	go func() {
		tok, err := src.Token(ctx, req)
		out <- result{tok, err}
	}()
	return out
}

func await(t *testing.T, c <-chan result) result {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the caller was never answered")
	}
	return result{}
}
