package credentials

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultMemoryLife is a Memory token's life unless Issue says.
const DefaultMemoryLife = 15 * time.Minute

// MemoryConfig is what a Memory is built from.
type MemoryConfig struct {
	Clock  domain.Clock
	Random domain.Random
	Logger *slog.Logger
	PerApp bool
}

// Memory is the in-memory domain.CredentialSource, for other packages' tests
// and the contract suite: tokens minted on the clock behind the same cache
// every kind has (Source), with the failures a minting side has: down
// (Unavailable), one fetch failing (FailNext), fetches held until released
// (Slow), the next token chosen (Issue), what is cached dropped (Revoke).
// Safe for concurrent use.
type Memory struct {
	src *Source

	mu       sync.Mutex
	fetches  int
	n        int
	down     bool
	failNext []error
	issue    []issued
	gate     *gate
}

type issued struct {
	token string
	life  time.Duration
}

type gate struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

var _ domain.CredentialSource = (*Memory)(nil)

// NewMemory is a Memory.
func NewMemory(cfg MemoryConfig) *Memory {
	m := &Memory{}
	m.src = New(Config{Name: "memory", Fetch: m.fetch, PerApp: cfg.PerApp, Clock: cfg.Clock, Random: cfg.Random, Logger: cfg.Logger})
	return m
}

// Credential implements domain.CredentialSource.
func (m *Memory) Credential(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
	return m.src.Credential(ctx, in)
}

// Close stops the fetches in flight.
func (m *Memory) Close() { m.src.Close() }

// Fetches is how many fetches began.
func (m *Memory) Fetches() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.fetches
}

// Unavailable makes every fetch fail (true), or succeed again (false); a
// cached token is still served by the rules of the cache.
func (m *Memory) Unavailable(down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down = down
}

// FailNext makes the next fetch fail with err (nil: domain.CodeCredentialSource).
func (m *Memory) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext = append(m.failNext, err)
}

// Issue makes the next fetch answer token, valid for life from its start; a
// life that is not positive makes a token that is already expired.
func (m *Memory) Issue(token string, life time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.issue = append(m.issue, issued{token, life})
}

// Slow holds every fetch until the returned release is called; started is
// closed when the first held fetch has begun. Calling Slow again replaces
// the hold.
func (m *Memory) Slow() (started <-chan struct{}, release func()) {
	g := &gate{started: make(chan struct{}), release: make(chan struct{})}
	m.mu.Lock()
	m.gate = g
	m.mu.Unlock()
	return g.started, func() {
		g.once.Do(func() { close(g.release) })
	}
}

// Revoke drops what the cache holds, as a 401 does: the next request
// fetches.
func (m *Memory) Revoke() { m.src.ExpireAll() }

func (m *Memory) fetch(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
	m.mu.Lock()
	m.fetches++
	g := m.gate
	m.mu.Unlock()
	if g != nil {
		select {
		case <-g.started:
		default:
			close(g.started)
		}
		select {
		case <-g.release:
		case <-ctx.Done():
			return domain.AccessToken{}, ctx.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.failNext) > 0 {
		err := m.failNext[0]
		m.failNext = m.failNext[1:]
		if err == nil {
			err = domain.New(domain.CodeCredentialSource, "memory: fetch failed").WithRetryable(true)
		}
		return domain.AccessToken{}, err
	}
	if m.down {
		return domain.AccessToken{}, domain.New(domain.CodeCredentialSource, "memory: the source is down").WithRetryable(true)
	}
	now := m.src.cfg.Clock.Now()
	if len(m.issue) > 0 {
		i := m.issue[0]
		m.issue = m.issue[1:]
		return domain.AccessToken{Value: i.token, ExpiresAt: now.Add(i.life)}, nil
	}
	m.n++
	return domain.AccessToken{Value: "memory-token-" + strconv.Itoa(m.n), ExpiresAt: now.Add(DefaultMemoryLife)}, nil
}
