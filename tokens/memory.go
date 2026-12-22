package tokens

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultMemoryLife is a Memory token's life unless its Life says.
const DefaultMemoryLife = 15 * time.Minute

// Memory is the in-memory domain.TokenSource, for other packages' tests
// (and the token's first consumer's): a token per request, minted on the
// clock and cached while it has more than domain.MinValid left, with the
// failures an issuer has: unreachable (Unavailable), refusing (Refuse),
// one fetch failing (FailNext). It passes tokenstest.Run as Source does.
// Safe for concurrent use.
type Memory struct {
	Clock domain.Clock
	Life  time.Duration // a token's life; 0 = DefaultMemoryLife

	mu       sync.Mutex
	tokens   map[domain.TokenRequest]domain.AccessToken
	fetches  int
	n        int
	down     bool
	refuse   string
	failNext []error
	asked    []domain.TokenRequest
}

var _ domain.TokenSource = (*Memory)(nil)

// NewMemory is a Memory on clock.
func NewMemory(clock domain.Clock) *Memory {
	return &Memory{Clock: clock, tokens: map[domain.TokenRequest]domain.AccessToken{}}
}

// Unavailable makes every fetch fail domain.CodeTokenIssuer (true), or
// succeed again; a cached token is still served.
func (m *Memory) Unavailable(down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down = down
}

// Refuse makes every fetch refused with the issuer's error code
// (invalid_client, …; "" stops refusing).
func (m *Memory) Refuse(code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refuse = code
}

// FailNext makes the next fetch fail with err (nil: domain.CodeTokenIssuer).
func (m *Memory) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		err = IssuerUnavailable("the memory token source's fetch failed")
	}
	m.failNext = append(m.failNext, err)
}

// Fetches is how many fetches were made (a failed one counted).
func (m *Memory) Fetches() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.fetches
}

// Asked is every request a fetch was made for, in order.
func (m *Memory) Asked() []domain.TokenRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.TokenRequest(nil), m.asked...)
}

// Token implements domain.TokenSource.
func (m *Memory) Token(ctx context.Context, r domain.TokenRequest) (domain.AccessToken, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccessToken{}, domain.Unavailable("token source: the caller's context is done", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens == nil {
		m.tokens = map[domain.TokenRequest]domain.AccessToken{}
	}
	now := m.Clock.Now()
	if t, ok := m.tokens[r]; ok && t.ExpiresAt.Sub(now) > domain.MinValid {
		return t, nil
	}
	m.fetches++
	m.asked = append(m.asked, r)
	switch {
	case len(m.failNext) > 0:
		err := m.failNext[0]
		m.failNext = m.failNext[1:]
		return domain.AccessToken{}, err
	case m.down:
		return domain.AccessToken{}, IssuerUnavailable("the memory token source is unavailable")
	case m.refuse != "":
		return domain.AccessToken{}, Refused(m.refuse)
	}
	life := m.Life
	if life <= 0 {
		life = DefaultMemoryLife
	}
	m.n++
	t := domain.AccessToken{Value: "memory-token-" + strconv.Itoa(m.n), ExpiresAt: now.Add(life)}
	m.tokens[r] = t
	return t, nil
}
