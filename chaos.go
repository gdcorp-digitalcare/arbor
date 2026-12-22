package arbor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Chaos is the kernel's cutpoints (kernel:<fault>, docs/2026-10-21-design-eval.md §10
// "Chaos", model.md §2.12 "Intercepts"): a decorator over the node's
// stores that injects the faults the in-memory stores model, and the
// kernel is proven to survive (runtime/*_fault_test.go), into one
// session's calls. It is composed only on a --dev node (Config.Dev), so
// production never runs through it; it is the registry the use cases arm
// a replay's kernel rows with (domain.KernelFaults), before the replay is
// written. A row applies to its session alone and is counted per actor as
// domain.Intercept.Faults counts, so the same rows fault the same calls of
// any two replays that do the same thing, whatever their seed:
//
//   - commit: the actor's k-th step commit is refused, unavailable and
//     retryable, applying nothing (the memory store's FailCommitWhen): the
//     turn crashes and the kernel retries it in the next epoch.
//   - lease: the actor's lease is lost as its k-th step commits: it is let
//     go in the store, as one that lapsed, and the commit is refused as the
//     epoch fence refuses it (conflict.stale_epoch), applying nothing; the
//     next claim takes the actor over at once and resumes the turn.
//   - ephemeral: the session's ephemeral calls fail, unavailable and
//     retryable (the memory store's Unavailable), counted per actor by the
//     key's agent (the session's event stream is no actor's): deltas are
//     lost, the pump re-pumps, the context is rebuilt from the steps.
//   - artifact: the session's artifact writes (Put, SetDescription) fail,
//     unavailable and retryable, counted per actor by a Put's creator: an
//     exchange record is lost, a large result keeps its preview.
//
// The kernel's own record of a fault, a crash marker or a park, is no step
// of the actor's: it is neither counted nor refused, so the kernel can
// always say what happened. An artifact read or delete is never faulted.
// The rows go when the session closes or is purged, or on Disarm (a write that
// failed). With no row armed every call goes straight through. The rows
// live in this process: a node that restarts forgets them.
type Chaos struct {
	inner Stores

	mu     sync.Mutex
	rows   map[string]domain.Intercepts
	counts map[chaosCount]int
	// agents is each agent's session, read through the store once while a
	// row is armed (a step commit names its agent only)
	agents map[string]string
}

type chaosCount struct{ session, cutpoint, actor string }

var _ domain.KernelFaults = (*Chaos)(nil)

// NewChaos is the decorator over s.
func NewChaos(s Stores) *Chaos {
	return &Chaos{inner: s, rows: map[string]domain.Intercepts{}, counts: map[chaosCount]int{}, agents: map[string]string{}}
}

// Stores is the stores the node runs on: s, each of the kernel's, the
// ephemeral and the artifact store through the decorator.
func (c *Chaos) Stores() Stores {
	out := c.inner
	if out.Coord != nil {
		out.Coord = chaosCoord{CoordinationStore: c.inner.Coord, c: c}
	}
	if out.Ephemeral != nil {
		out.Ephemeral = chaosEphemeral{EphemeralStore: c.inner.Ephemeral, c: c}
	}
	if out.Artifacts != nil {
		out.Artifacts = chaosArtifacts{ArtifactStore: c.inner.Artifacts, c: c}
	}
	return out
}

// Arm implements domain.KernelFaults: the session's kernel rows, its calls
// counted from none.
func (c *Chaos) Arm(sessionID string, rows domain.Intercepts) {
	rows = rows.Kernel()
	if len(rows) == 0 {
		c.Disarm(sessionID)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropCounts(sessionID)
	c.rows[sessionID] = append(domain.Intercepts(nil), rows...)
}

// Disarm implements domain.KernelFaults.
func (c *Chaos) Disarm(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.rows, sessionID)
	c.dropCounts(sessionID)
	if len(c.rows) == 0 {
		c.agents = map[string]string{}
	}
}

// Armed says the session has rows armed.
func (c *Chaos) Armed(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.rows[sessionID]
	return ok
}

func (c *Chaos) dropCounts(sessionID string) {
	for k := range c.counts {
		if k.session == sessionID {
			delete(c.counts, k)
		}
	}
}

func (c *Chaos) any() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.rows) > 0
}

func (c *Chaos) armed() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.rows))
	for s := range c.rows {
		out = append(out, s)
	}
	return out
}

// decide counts one call of the actor under the session's kernel:<fault>
// row: the row, the call's number under it, and whether the row faults it.
func (c *Chaos) decide(session, fault, actor string) (domain.Intercept, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, row := range c.rows[session] {
		if strings.TrimSpace(row.Cutpoint) != domain.CutKernel+":"+fault {
			continue
		}
		k := chaosCount{session: session, cutpoint: fault, actor: actor}
		c.counts[k]++
		n := c.counts[k]
		return row, n, row.Faults(n)
	}
	return domain.Intercept{}, 0, false
}

// sessionOf is the agent's session ("" when the store has no such agent).
func (c *Chaos) sessionOf(ctx context.Context, agentID string) string {
	c.mu.Lock()
	s, ok := c.agents[agentID]
	c.mu.Unlock()
	if ok {
		return s
	}
	a, err := c.inner.Coord.GetAgent(ctx, agentID)
	if err != nil {
		return ""
	}
	c.mu.Lock()
	if len(c.rows) > 0 {
		c.agents[agentID] = a.SessionID
	}
	c.mu.Unlock()
	return a.SessionID
}

// settle drops the rows of a session that has closed (or gone).
func (c *Chaos) settle(ctx context.Context, sessionID string) {
	if !c.Armed(sessionID) {
		return
	}
	s, err := c.inner.Coord.GetSession(context.WithoutCancel(ctx), sessionID)
	if err == nil && s.Status == domain.SessionRunning {
		return
	}
	if err != nil && !domain.HasCode(err, "not_found") {
		return
	}
	c.Disarm(sessionID)
}

// failure is the error a faulted call returns: the row's message, else
// what the fault is.
func failure(row domain.Intercept, n int, what string) string {
	if f := row.FaultOf(); f.Message != "" {
		return f.Message
	}
	return fmt.Sprintf("chaos (%s, call %d): %s", strings.TrimSpace(row.Cutpoint), n, what)
}

// kernelRecord says a commit is the kernel's own record of a fault (a
// crash marker, a park), which no kernel row counts or refuses.
func kernelRecord(cm domain.StepCommit) bool {
	for _, s := range cm.Out.Send {
		if s.To != domain.ToNoOne {
			continue
		}
		switch s.Type {
		case domain.LedgerEventPark:
			return true
		case domain.LedgerEventTurnCrashed:
			var p domain.TurnCrashedPayload
			if json.Unmarshal(s.Body, &p) == nil && p.Recorded == domain.TurnCrashedMarked {
				return true
			}
		}
	}
	return false
}

// chaosCoord is the kernel's store through the decorator: a step commit
// under the commit and lease rows; the ends of a session clear its rows.
type chaosCoord struct {
	domain.CoordinationStore
	c *Chaos
}

func (s chaosCoord) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	if !s.c.any() || kernelRecord(cm) {
		return s.CoordinationStore.CommitStep(ctx, cm, now)
	}
	session := s.c.sessionOf(ctx, cm.AgentID)
	if session == "" || !s.c.Armed(session) {
		return s.CoordinationStore.CommitStep(ctx, cm, now)
	}
	commit, cn, refuse := s.c.decide(session, domain.KernelCommit, cm.AgentID)
	lease, ln, lose := s.c.decide(session, domain.KernelLease, cm.AgentID)
	switch {
	case refuse:
		return domain.Unavailable(failure(commit, cn, "the store refused the actor's step commit"), nil)
	case lose:
		// the lease lapses under the turn: let go in the store, so the
		// next claim takes the actor at once, and the commit refused as
		// the fence refuses a stale epoch's
		_ = s.CoordinationStore.ReleaseLease(context.WithoutCancel(ctx), cm.AgentID, cm.Epoch)
		return domain.Conflict(domain.CodeStaleEpoch, failure(lease, ln, fmt.Sprintf("the actor's lease was lost; epoch %d is stale", cm.Epoch)))
	}
	err := s.CoordinationStore.CommitStep(ctx, cm, now)
	if err == nil && cm.Out.Status != "" {
		s.c.settle(ctx, session)
	}
	return err
}

func (s chaosCoord) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	n, err := s.CoordinationStore.TerminateSession(ctx, sessionID, now)
	s.c.settle(ctx, sessionID)
	return n, err
}

func (s chaosCoord) KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	n, err := s.CoordinationStore.KillSubtree(ctx, rootID, now)
	if s.c.any() {
		s.c.settle(ctx, s.c.sessionOf(ctx, rootID))
	}
	return n, err
}

func (s chaosCoord) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	r, err := s.CoordinationStore.Sweep(ctx, now)
	for _, id := range s.c.armed() {
		s.c.settle(ctx, id)
	}
	return r, err
}

func (s chaosCoord) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	err := s.CoordinationStore.ArchiveSession(ctx, sessionID, rec)
	if err == nil {
		s.c.Disarm(sessionID)
	}
	return err
}

func (s chaosCoord) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	deleted, err := s.CoordinationStore.DeleteSession(ctx, sessionID)
	if err == nil && deleted {
		s.c.Disarm(sessionID)
	}
	return deleted, err
}

// chaosEphemeral is the ephemeral store through the decorator: each call
// on a key of an armed session under its ephemeral row.
type chaosEphemeral struct {
	domain.EphemeralStore
	c *Chaos
}

func (s chaosEphemeral) fault(k domain.Key) error {
	if !s.c.Armed(k.Session) {
		return nil
	}
	actor := ""
	if _, a, ok := strings.Cut(k.Name, ":"); ok {
		actor = a
	}
	row, n, ok := s.c.decide(k.Session, domain.KernelEphemeral, actor)
	if !ok {
		return nil
	}
	return domain.Unavailable(failure(row, n, "the ephemeral store is unavailable"), nil)
}

func (s chaosEphemeral) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if err := s.fault(key); err != nil {
		return domain.StreamID{}, err
	}
	return s.EphemeralStore.AppendStream(ctx, key, id, fields, opts, now)
}

// KeyCount forwards the inner store's probe of what it holds
// (ephemeraltest.Counter); a store without one says so.
func (s chaosEphemeral) KeyCount() (int, error) {
	if c, ok := s.EphemeralStore.(interface{ KeyCount() (int, error) }); ok {
		return c.KeyCount()
	}
	return 0, fmt.Errorf("ephemeral store %T has no KeyCount", s.EphemeralStore)
}

// Waiting forwards the inner store's ordering hook for a blocking read
// (ephemeraltest: the memory store's Waiting, integtest's ClockBridge), so
// the contract suite runs through the decorator as it runs without it. A
// store without one says so at once.
func (s chaosEphemeral) Waiting(key domain.Key) <-chan struct{} {
	if w, ok := s.EphemeralStore.(interface {
		Waiting(domain.Key) <-chan struct{}
	}); ok {
		return w.Waiting(key)
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

// ReadStreams is one call, under the first read whose session is armed.
func (s chaosEphemeral) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	for _, r := range reads {
		if s.c.Armed(r.Key.Session) {
			if err := s.fault(r.Key); err != nil {
				return nil, err
			}
			break
		}
	}
	return s.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

func (s chaosEphemeral) StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error) {
	if err := s.fault(key); err != nil {
		return domain.StreamInfo{}, err
	}
	return s.EphemeralStore.StreamInfo(ctx, key, now)
}

func (s chaosEphemeral) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error) {
	if err := s.fault(key); err != nil {
		return time.Time{}, err
	}
	return s.EphemeralStore.StreamExpiry(ctx, key, now)
}

func (s chaosEphemeral) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error {
	if err := s.fault(key); err != nil {
		return err
	}
	return s.EphemeralStore.HashSet(ctx, key, field, value, ttl, now)
}

func (s chaosEphemeral) HashGet(ctx context.Context, key domain.Key, field string, now time.Time) (string, bool, error) {
	if err := s.fault(key); err != nil {
		return "", false, err
	}
	return s.EphemeralStore.HashGet(ctx, key, field, now)
}

func (s chaosEphemeral) HashGetAll(ctx context.Context, key domain.Key, now time.Time) (map[string]string, error) {
	if err := s.fault(key); err != nil {
		return nil, err
	}
	return s.EphemeralStore.HashGetAll(ctx, key, now)
}

func (s chaosEphemeral) HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error {
	if err := s.fault(key); err != nil {
		return err
	}
	return s.EphemeralStore.HashDel(ctx, key, field, now)
}

func (s chaosEphemeral) Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) error {
	if err := s.fault(key); err != nil {
		return err
	}
	return s.EphemeralStore.Set(ctx, key, value, ttl, now)
}

func (s chaosEphemeral) Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error) {
	if err := s.fault(key); err != nil {
		return nil, false, err
	}
	return s.EphemeralStore.Get(ctx, key, now)
}

func (s chaosEphemeral) Del(ctx context.Context, key domain.Key) error {
	if err := s.fault(key); err != nil {
		return err
	}
	return s.EphemeralStore.Del(ctx, key)
}

// chaosArtifacts is the artifact store through the decorator: an armed
// session's writes under its artifact row.
type chaosArtifacts struct {
	domain.ArtifactStore
	c *Chaos
}

func (s chaosArtifacts) fault(sessionID, actor string) error {
	if !s.c.Armed(sessionID) {
		return nil
	}
	row, n, ok := s.c.decide(sessionID, domain.KernelArtifact, actor)
	if !ok {
		return nil
	}
	return domain.Unavailable(failure(row, n, "the artifact store is unavailable"), nil)
}

func (s chaosArtifacts) Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := s.fault(sessionID, createdBy); err != nil {
		return domain.Artifact{}, err
	}
	return s.ArtifactStore.Put(ctx, sessionID, mime, data, createdBy, now)
}

func (s chaosArtifacts) SetDescription(ctx context.Context, sessionID, ref, description string) error {
	if err := s.fault(sessionID, ""); err != nil {
		return err
	}
	return s.ArtifactStore.SetDescription(ctx, sessionID, ref, description)
}
