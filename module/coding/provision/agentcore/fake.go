package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Fake is the in-memory Client: the double of AgentCore's session API that the
// provisioner's contract run and the coding module's tests use. It models what
// the service does to a caller, not only the happy path: a session that
// begins at its first request and keeps one URL for life, a session the service
// ends by itself (idle, lifetime) that the next request makes again with the
// same URL and a fresh machine (Wakes counts them, Fresh says the machine is
// new), a throttled call, an access denial, a runtime that is not READY, a
// command that fails, a response without the session endpoint URL, and a done
// context refused as a call that could not be carried.
type Fake struct {
	clock domain.Clock

	mu       sync.Mutex
	runtimes map[string]bool // ARN -> READY
	sessions map[string]*fakeSession
	fail     map[string][]error
	calls    map[string]int
	noURL    bool
	urlOf    func(runtimeARN, sessionID string) string
}

type fakeSession struct {
	runtime string
	url     string
	started time.Time
	ended   bool
	fresh   bool // the machine was made new by the last request
	wakes   int
}

// The operations a fault may name.
const (
	OpStart = "StartSession"
	OpStop  = "StopSession"
)

// NewFake is a Fake that stamps sessions with the clock. The runtimes it
// knows are those it is told of (AddRuntime): a call that names another is a
// runtime that is not ready.
func NewFake(clock domain.Clock) *Fake {
	return &Fake{clock: clock, runtimes: map[string]bool{}, sessions: map[string]*fakeSession{}, fail: map[string][]error{}, calls: map[string]int{}}
}

// AddRuntime makes the runtime exist and be READY.
func (f *Fake) AddRuntime(arn string) { f.mu.Lock(); f.runtimes[arn] = true; f.mu.Unlock() }

// SetReady says whether the runtime is READY (false: being created or updated).
func (f *Fake) SetReady(arn string, ready bool) { f.mu.Lock(); f.runtimes[arn] = ready; f.mu.Unlock() }

// FailNext makes the next call of op fail with err, applying nothing. The
// errors of this package (ErrThrottled and its siblings) are the ones a
// real client reports.
func (f *Fake) FailNext(op string, err error) {
	f.mu.Lock()
	f.fail[op] = append(f.fail[op], err)
	f.mu.Unlock()
}

// OmitEndpoint makes every start from now on answer with no session endpoint
// URL, as a runtime without allowedPorts does.
func (f *Fake) OmitEndpoint(omit bool) { f.mu.Lock(); f.noURL = omit; f.mu.Unlock() }

// RouteURLs makes every session's endpoint URL what url says of it (a test's refused address); nil goes
// back to the fake's own.
func (f *Fake) RouteURLs(url func(runtimeARN, sessionID string) string) {
	f.mu.Lock()
	f.urlOf = url
	f.mu.Unlock()
}

// End ends a session as the service does by itself (its idle timeout, its
// maximum lifetime): nothing runs, and the next StartSession of it makes a
// fresh machine with the same URL.
func (f *Fake) End(sessionID string) {
	f.mu.Lock()
	if s := f.sessions[sessionID]; s != nil {
		s.ended = true
	}
	f.mu.Unlock()
}

// Alive says the session exists and has not ended.
func (f *Fake) Alive(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[sessionID]
	return s != nil && !s.ended
}

// Fresh says the last request to the session found no machine (it was ended)
// and made one: the daemon on it has to be placed again.
func (f *Fake) Fresh(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[sessionID]
	return s != nil && s.fresh
}

// Wakes is how many times a request found the session ended and made it again.
func (f *Fake) Wakes(sessionID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.sessions[sessionID]; s != nil {
		return s.wakes
	}
	return 0
}

// Calls is how many times op was called, failures included.
func (f *Fake) Calls(op string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[op] }

// Sessions is the ids of the sessions that are alive.
func (f *Fake) Sessions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id, s := range f.sessions {
		if !s.ended {
			out = append(out, id)
		}
	}
	return out
}

func (f *Fake) enter(ctx context.Context, op string) error {
	f.calls[op]++
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("agentcore: the call was not carried: %w", err)
	}
	if q := f.fail[op]; len(q) > 0 {
		f.fail[op] = q[1:]
		return q[0]
	}
	return nil
}

// fakeURL is the session's endpoint URL: opaque, https, stable for the session, of the form the
// provisioner accepts for the runtime's region (the form the first live run recorded: endpoint.go).
func fakeURL(runtimeARN, sessionID string) string {
	sum := sha256.Sum256([]byte(runtimeARN + "\x00" + sessionID))
	region := "us-east-1"
	if p := strings.Split(runtimeARN, ":"); len(p) > 3 {
		region = p[3]
	}
	return "https://" + hex.EncodeToString(sum[:8]) + ".runtime.bedrock-agentcore." + region + ".on.aws"
}

// StartSession implements Client.
func (f *Fake) StartSession(ctx context.Context, runtimeARN, sessionID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx, OpStart); err != nil {
		return "", err
	}
	if !f.runtimes[runtimeARN] {
		return "", ErrRuntimeNotReady
	}
	if len(sessionID) < 33 {
		return "", fmt.Errorf("%w: a session id is 33 characters or more", ErrCommand)
	}
	s := f.sessions[sessionID]
	switch {
	case s == nil:
		s = &fakeSession{runtime: runtimeARN, url: fakeURL(runtimeARN, sessionID), started: f.clock.Now(), fresh: true}
		if f.urlOf != nil {
			s.url = f.urlOf(runtimeARN, sessionID)
		}
		f.sessions[sessionID] = s
	case s.ended:
		s.ended, s.fresh, s.started = false, true, f.clock.Now()
		s.wakes++
	default:
		s.fresh = false
	}
	if f.noURL {
		return "", ErrNoEndpoint
	}
	return s.url, nil
}

// StopSession implements Client.
func (f *Fake) StopSession(ctx context.Context, runtimeARN, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx, OpStop); err != nil {
		return err
	}
	if s := f.sessions[sessionID]; s != nil && strings.EqualFold(s.runtime, runtimeARN) {
		s.ended = true
	}
	return nil
}

var _ Client = (*Fake)(nil)
