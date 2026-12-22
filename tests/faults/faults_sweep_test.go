package faults_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/directory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Failure paths of the writing use cases (docs/model.md §7 "Test
// coverage"): each use case runs once with every store call it makes
// recorded; then, on a fresh node each time, it runs with its k-th call
// failing, for every k. The failure must surface as the store's error
// (unavailable, retryable), nothing half-written may be visible to the
// reads an operator or a client makes, and the same command run again
// must succeed. The kernel's store is wrapped (faultCoord) so any of its
// calls can fail, scoped to the use case's own context; the catalog's and
// the directory's in-memory stores fail through their own hooks.

// sweepKey marks a context whose store calls the sweep counts and fails.
type sweepKey struct{}

// sweepCtx is ctx marked for the sweep.
func sweepCtx(ctx context.Context) context.Context { return context.WithValue(ctx, sweepKey{}, true) }

func inSweep(ctx context.Context) bool { v, _ := ctx.Value(sweepKey{}).(bool); return v }

// faults decides, call by call, whether a store call fails: it records
// every call (op names in order) and fails the one numbered failAt (from
// 0; -1 fails none). Armed with armDone, the kernel store's call numbered
// failAt is not failed but made under a context that is already done
// (errSweepDone tells faultCoord to): the store must refuse it as
// unavailable, as a real one does.
type faults struct {
	mu     sync.Mutex
	on     bool
	done   bool
	ops    []string
	failAt int
}

// errSweepDone is faults.call's word to faultCoord: make this call under a
// done context.
var errSweepDone = errors.New("sweep: call under a done context")

func (f *faults) arm(failAt int) {
	f.mu.Lock()
	f.on, f.done, f.ops, f.failAt = true, false, nil, failAt
	f.mu.Unlock()
}

// armDone is arm for the kernel store's call failAt, made under a done
// context.
func (f *faults) armDone(failAt int) {
	f.mu.Lock()
	f.on, f.done, f.ops, f.failAt = true, true, nil, failAt
	f.mu.Unlock()
}
func (f *faults) disarm() { f.mu.Lock(); f.on = false; f.mu.Unlock() }
func (f *faults) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

// call is one store call: it fails with the store's unavailable error
// when it is the one armed (errSweepDone when armed with armDone: only
// faultCoord makes a call under a done context; any other store's call
// is not failed in that mode).
func (f *faults) call(op string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on {
		return nil
	}
	n := len(f.ops)
	f.ops = append(f.ops, op)
	if n != f.failAt {
		return nil
	}
	if f.done {
		if strings.HasPrefix(op, "coord.") {
			return errSweepDone
		}
		return nil
	}
	return domain.Unavailable("store unavailable: "+op+" (injected by the sweep)", nil)
}

// faultCoord is the in-memory kernel store with every session-plane call
// a use case makes able to fail, but only in a context marked for the
// sweep (the node's own calls, its claims and commits, are never failed).
type faultCoord struct {
	*memory.CoordinationStore
	f *faults
}

// check is the context the call is made under (a done one when the
// sweep says so), or the error it fails with.
func (c faultCoord) check(ctx context.Context, op string) (context.Context, error) {
	if !inSweep(ctx) {
		return ctx, nil
	}
	err := c.f.call("coord." + op)
	if errors.Is(err, errSweepDone) {
		dead, cancel := context.WithCancel(ctx)
		cancel()
		return dead, nil
	}
	return ctx, err
}

func (c faultCoord) CreateSession(ctx context.Context, s domain.Session, roots []domain.Agent, boots []domain.Message, b []domain.Binding) error {
	ctx, err := c.check(ctx, "CreateSession")
	if err != nil {
		return err
	}
	return c.CoordinationStore.CreateSession(ctx, s, roots, boots, b)
}

func (c faultCoord) GetSession(ctx context.Context, id string) (domain.Session, error) {
	ctx, err := c.check(ctx, "GetSession")
	if err != nil {
		return domain.Session{}, err
	}
	return c.CoordinationStore.GetSession(ctx, id)
}

func (c faultCoord) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	ctx, err := c.check(ctx, "ForkSession")
	if err != nil {
		return domain.Session{}, err
	}
	return c.CoordinationStore.ForkSession(ctx, cmd, now)
}

func (c faultCoord) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	ctx, err := c.check(ctx, "ImportSession")
	if err != nil {
		return domain.Session{}, err
	}
	return c.CoordinationStore.ImportSession(ctx, cmd, now)
}

func (c faultCoord) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	ctx, err := c.check(ctx, "FindSessions")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.FindSessions(ctx, f)
}

func (c faultCoord) TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error) {
	ctx, err := c.check(ctx, "TallySessions")
	if err != nil {
		return domain.SessionTally{}, err
	}
	return c.CoordinationStore.TallySessions(ctx, f, q)
}

func (c faultCoord) SetCaps(ctx context.Context, sessionID, agentID string, caps []domain.Cap) error {
	ctx, err := c.check(ctx, "SetCaps")
	if err != nil {
		return err
	}
	return c.CoordinationStore.SetCaps(ctx, sessionID, agentID, caps)
}

func (c faultCoord) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	ctx, err := c.check(ctx, "TerminateSession")
	if err != nil {
		return 0, err
	}
	return c.CoordinationStore.TerminateSession(ctx, sessionID, now)
}

func (c faultCoord) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	ctx, err := c.check(ctx, "ListAgents")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.ListAgents(ctx, sessionID)
}

func (c faultCoord) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	ctx, err := c.check(ctx, "GetAgent")
	if err != nil {
		return domain.Agent{}, err
	}
	return c.CoordinationStore.GetAgent(ctx, id)
}

func (c faultCoord) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	ctx, err := c.check(ctx, "EnsureRootInstance")
	if err != nil {
		return domain.Agent{}, false, err
	}
	return c.CoordinationStore.EnsureRootInstance(ctx, inst, now)
}

func (c faultCoord) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	ctx, err := c.check(ctx, "JoinParticipant")
	if err != nil {
		return domain.Participant{}, err
	}
	return c.CoordinationStore.JoinParticipant(ctx, sessionID, p, max)
}

func (c faultCoord) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	ctx, err := c.check(ctx, "LeaveParticipant")
	if err != nil {
		return domain.Participant{}, err
	}
	return c.CoordinationStore.LeaveParticipant(ctx, sessionID, participantID, now)
}

func (c faultCoord) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	ctx, err := c.check(ctx, "IdentifyParticipant")
	if err != nil {
		return domain.Participant{}, err
	}
	return c.CoordinationStore.IdentifyParticipant(ctx, sessionID, participantID, subject, audience, scopes, now)
}

func (c faultCoord) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	ctx, err := c.check(ctx, "InsertMessage")
	if err != nil {
		return 0, false, err
	}
	return c.CoordinationStore.InsertMessage(ctx, m, now)
}

func (c faultCoord) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	ctx, err := c.check(ctx, "PeekDue")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.PeekDue(ctx, agentID, now)
}

func (c faultCoord) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	ctx, err := c.check(ctx, "AppendEvents")
	if err != nil {
		return err
	}
	return c.CoordinationStore.AppendEvents(ctx, sessionID, events, now)
}

func (c faultCoord) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	ctx, err := c.check(ctx, "LedgerEvents")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.LedgerEvents(ctx, sessionID, kinds, afterPos, limit)
}

func (c faultCoord) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	ctx, err := c.check(ctx, "LedgerSince")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.LedgerSince(ctx, sessionID, afterPos, limit)
}

func (c faultCoord) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	ctx, err := c.check(ctx, "ListBindings")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.ListBindings(ctx, sessionID)
}

func (c faultCoord) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	ctx, err := c.check(ctx, "ListPartitions")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.ListPartitions(ctx, app)
}

// faultDir is the in-memory directory with every call able to fail in a
// context marked for the sweep.
type faultDir struct {
	*dirmem.Store
	f *faults
}

func (d faultDir) check(ctx context.Context, op string) error {
	if !inSweep(ctx) {
		return nil
	}
	return d.f.call("directory." + op)
}

func (d faultDir) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	if err := d.check(ctx, "GetIdentity"); err != nil {
		return directory.ManagedIdentity{}, err
	}
	return d.Store.GetIdentity(ctx, subject)
}

func (d faultDir) PutIdentity(ctx context.Context, m directory.ManagedIdentity) error {
	if err := d.check(ctx, "PutIdentity"); err != nil {
		return err
	}
	return d.Store.PutIdentity(ctx, m)
}

func (d faultDir) ListIdentities(ctx context.Context) ([]directory.ManagedIdentity, error) {
	if err := d.check(ctx, "ListIdentities"); err != nil {
		return nil, err
	}
	return d.Store.ListIdentities(ctx)
}

func (d faultDir) RevokeIdentity(ctx context.Context, subject string, now time.Time) (directory.ManagedIdentity, error) {
	if err := d.check(ctx, "RevokeIdentity"); err != nil {
		return directory.ManagedIdentity{}, err
	}
	return d.Store.RevokeIdentity(ctx, subject, now)
}

func (d faultDir) PutInvite(ctx context.Context, inv directory.Invite, now time.Time) error {
	if err := d.check(ctx, "PutInvite"); err != nil {
		return err
	}
	return d.Store.PutInvite(ctx, inv, now)
}

func (d faultDir) RedeemInvite(ctx context.Context, code, name string, now time.Time) (directory.ManagedIdentity, error) {
	if err := d.check(ctx, "RedeemInvite"); err != nil {
		return directory.ManagedIdentity{}, err
	}
	return d.Store.RedeemInvite(ctx, code, name, now)
}

// faultCat is the in-memory catalog with every call able to fail in a
// context marked for the sweep (the node's own reads, its tunables and
// code by digest, are never failed).
type faultCat struct {
	*catmem.Store
	f *faults
}

func (c faultCat) PutBuild(ctx context.Context, b catalog.Build) (stored catalog.Build, created bool, err error) {
	if err := c.check(ctx, "PutBuild"); err != nil {
		return catalog.Build{}, false, err
	}
	return c.Store.PutBuild(ctx, b)
}

func (c faultCat) GetBuild(ctx context.Context, app, digest string) (catalog.Build, error) {
	if err := c.check(ctx, "GetBuild"); err != nil {
		return catalog.Build{}, err
	}
	return c.Store.GetBuild(ctx, app, digest)
}

func (c faultCat) ListBuilds(ctx context.Context, app string) ([]catalog.Build, error) {
	if err := c.check(ctx, "ListBuilds"); err != nil {
		return nil, err
	}
	return c.Store.ListBuilds(ctx, app)
}

func (c faultCat) CreateRelease(ctx context.Context, r catalog.Release) (catalog.Release, error) {
	if err := c.check(ctx, "CreateRelease"); err != nil {
		return catalog.Release{}, err
	}
	return c.Store.CreateRelease(ctx, r)
}

func (c faultCat) GetRelease(ctx context.Context, app string, version string) (catalog.Release, error) {
	if err := c.check(ctx, "GetRelease"); err != nil {
		return catalog.Release{}, err
	}
	return c.Store.GetRelease(ctx, app, version)
}

func (c faultCat) ListReleases(ctx context.Context, app string) ([]catalog.Release, error) {
	if err := c.check(ctx, "ListReleases"); err != nil {
		return nil, err
	}
	return c.Store.ListReleases(ctx, app)
}

func (c faultCat) CreateRevision(ctx context.Context, r catalog.Revision) (catalog.Revision, error) {
	if err := c.check(ctx, "CreateRevision"); err != nil {
		return catalog.Revision{}, err
	}
	return c.Store.CreateRevision(ctx, r)
}

func (c faultCat) GetRevision(ctx context.Context, app string, number int) (catalog.Revision, error) {
	if err := c.check(ctx, "GetRevision"); err != nil {
		return catalog.Revision{}, err
	}
	return c.Store.GetRevision(ctx, app, number)
}

func (c faultCat) ListRevisions(ctx context.Context, app string) ([]catalog.Revision, error) {
	if err := c.check(ctx, "ListRevisions"); err != nil {
		return nil, err
	}
	return c.Store.ListRevisions(ctx, app)
}

func (c faultCat) PutLabel(ctx context.Context, l catalog.Label) error {
	if err := c.check(ctx, "PutLabel"); err != nil {
		return err
	}
	return c.Store.PutLabel(ctx, l)
}

func (c faultCat) DeleteLabel(ctx context.Context, app, label string) (bool, error) {
	if err := c.check(ctx, "DeleteLabel"); err != nil {
		return false, err
	}
	return c.Store.DeleteLabel(ctx, app, label)
}

func (c faultCat) PublishBuild(ctx context.Context, p catalog.BuildPublish) (catalog.Published, error) {
	if err := c.check(ctx, "PublishBuild"); err != nil {
		return catalog.Published{}, err
	}
	return c.Store.PublishBuild(ctx, p)
}

func (c faultCat) ReviseRelease(ctx context.Context, r catalog.Revise) (catalog.Published, error) {
	if err := c.check(ctx, "ReviseRelease"); err != nil {
		return catalog.Published{}, err
	}
	return c.Store.ReviseRelease(ctx, r)
}

func (c faultCat) GetLabel(ctx context.Context, app, label string) (catalog.Label, error) {
	if err := c.check(ctx, "GetLabel"); err != nil {
		return catalog.Label{}, err
	}
	return c.Store.GetLabel(ctx, app, label)
}

func (c faultCat) ListLabels(ctx context.Context, app string) ([]catalog.Label, error) {
	if err := c.check(ctx, "ListLabels"); err != nil {
		return nil, err
	}
	return c.Store.ListLabels(ctx, app)
}

func (c faultCat) PutAppSettingsDoc(ctx context.Context, d catalog.SettingsDoc) (catalog.SettingsDoc, error) {
	if err := c.check(ctx, "PutAppSettingsDoc"); err != nil {
		return catalog.SettingsDoc{}, err
	}
	return c.Store.PutAppSettingsDoc(ctx, d)
}

func (c faultCat) GetAppSettingsDoc(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	if err := c.check(ctx, "GetAppSettingsDoc"); err != nil {
		return catalog.SettingsDoc{}, err
	}
	return c.Store.GetAppSettingsDoc(ctx, app, kind)
}

func (c faultCat) GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error) {
	if err := c.check(ctx, "GetAppSettings"); err != nil {
		return domain.AppSettings{}, err
	}
	return c.Store.GetAppSettings(ctx, app)
}

func (c faultCat) PutPrompt(ctx context.Context, p catalog.Prompt) (catalog.Prompt, bool, error) {
	if err := c.check(ctx, "PutPrompt"); err != nil {
		return catalog.Prompt{}, false, err
	}
	return c.Store.PutPrompt(ctx, p)
}

func (c faultCat) GetPrompt(ctx context.Context, app, id string, version int) (catalog.Prompt, error) {
	if err := c.check(ctx, "GetPrompt"); err != nil {
		return catalog.Prompt{}, err
	}
	return c.Store.GetPrompt(ctx, app, id, version)
}

func (c faultCat) ListPrompts(ctx context.Context, app string) ([]catalog.PromptSummary, error) {
	if err := c.check(ctx, "ListPrompts"); err != nil {
		return nil, err
	}
	return c.Store.ListPrompts(ctx, app)
}

func (c faultCat) ListPromptVersions(ctx context.Context, app, id string) ([]catalog.Prompt, error) {
	if err := c.check(ctx, "ListPromptVersions"); err != nil {
		return nil, err
	}
	return c.Store.ListPromptVersions(ctx, app, id)
}

func (c faultCat) TagPrompt(ctx context.Context, t catalog.PromptTag) error {
	if err := c.check(ctx, "TagPrompt"); err != nil {
		return err
	}
	return c.Store.TagPrompt(ctx, t)
}

func (c faultCat) UntagPrompt(ctx context.Context, app, id, tag string) (bool, error) {
	if err := c.check(ctx, "UntagPrompt"); err != nil {
		return false, err
	}
	return c.Store.UntagPrompt(ctx, app, id, tag)
}

func (c faultCat) ResolvePrompt(ctx context.Context, app, id, ref string) (catalog.Prompt, error) {
	if err := c.check(ctx, "ResolvePrompt"); err != nil {
		return catalog.Prompt{}, err
	}
	return c.Store.ResolvePrompt(ctx, app, id, ref)
}

func (c faultCat) PutPriceSheet(ctx context.Context, p catalog.PriceSheet) error {
	if err := c.check(ctx, "PutPriceSheet"); err != nil {
		return err
	}
	return c.Store.PutPriceSheet(ctx, p)
}

func (c faultCat) GetPriceSheet(ctx context.Context) (catalog.PriceSheet, error) {
	if err := c.check(ctx, "GetPriceSheet"); err != nil {
		return catalog.PriceSheet{}, err
	}
	return c.Store.GetPriceSheet(ctx)
}

func (c faultCat) ListTunables(ctx context.Context) (map[string]domain.TunableValue, error) {
	if err := c.check(ctx, "ListTunables"); err != nil {
		return nil, err
	}
	return c.Store.ListTunables(ctx)
}

func (c faultCat) PutTunable(ctx context.Context, key string, v domain.TunableValue) error {
	if err := c.check(ctx, "PutTunable"); err != nil {
		return err
	}
	return c.Store.PutTunable(ctx, key, v)
}

func (c faultCat) DeleteTunable(ctx context.Context, key string) error {
	if err := c.check(ctx, "DeleteTunable"); err != nil {
		return err
	}
	return c.Store.DeleteTunable(ctx, key)
}

func (c faultCat) check(ctx context.Context, op string) error {
	if !inSweep(ctx) {
		return nil
	}
	return c.f.call("catalog." + op)
}

// sweepNode is a node whose stores the sweep can fail: the wrapped kernel
// store, the in-memory catalog and directory (managed identities on).
type sweepNode struct {
	*arbortest.Node
	f   *faults
	cat *catmem.Store
	dir *dirmem.Store
}

func bootSweep(t *testing.T, extra ...arbortest.Option) *sweepNode {
	t.Helper()
	f := &faults{failAt: -1}
	cat, dir := catmem.New(), dirmem.New()
	// a publishing operation's internal writes ("PublishBuild/release" …)
	// are cells too: each fails inside the one call, which must leave
	// nothing (only a use case under the sweep publishes, so no context
	// check is needed; disarmed, the faults fail nothing)
	cat.FailWhen(func(op string) error {
		if strings.Contains(op, "/") {
			return f.call("catalog." + op)
		}
		return nil
	})
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithStart(arbortest.Start),
		arbortest.WithConfig(func(c *arbor.Config) { c.Auth = "users,jwt"; c.Dev = true }),
		arbortest.WithArborOptions(
			arbor.WithStores(faultCoord{CoordinationStore: memory.NewCoordinationStore(), f: f}, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
			arbor.WithCatalog(faultCat{Store: cat, f: f}), arbor.WithDirectory(faultDir{Store: dir, f: f}))}, extra...)...)
	return &sweepNode{Node: n, f: f, cat: cat, dir: dir}
}

// bootSweepFor boots c's node, with c's options, and releases what they
// hold when the test ends (before the node stops, which waits on a turn).
func bootSweepFor(t *testing.T, c sweepCase) *sweepNode {
	t.Helper()
	if c.options == nil {
		return bootSweep(t)
	}
	opts, release := c.options()
	n := bootSweep(t, opts...)
	t.Cleanup(release)
	return n
}

// sweepCase is one writing use case: prepare builds its world on a fresh
// node and returns the command (run in the sweep's context) and the view
// of what it writes as a reader sees it.
type sweepCase struct {
	name string
	// options is for a case that needs a scripted model; the release it
	// returns runs when the cell's test ends, after the node is up (a
	// responder that holds a reply until then lets the sweep decide when
	// the node's turn moves on, see holdingAskResponder)
	options func() ([]arbortest.Option, func())
	prepare func(t *testing.T, n *sweepNode) (run func(ctx context.Context) error, visible func() string)
	// known says why the failure of call k (of ops) leaves a state between
	// before and after today ("" when it does not); each is reported in
	// docs/tasks.md. The sweep asserts it still does, so a fix is noticed.
	known func(ops []string, k int) string
}

// sweepCells runs one cell per recorded call: each call failing with the
// store's error, then each of the kernel store's calls made under a done
// context (done/…), on a fresh world each time.
func sweepCells(t *testing.T, ops []string, cell func(t *testing.T, k int, op string, arm func(*faults))) {
	t.Helper()
	for k, op := range ops {
		t.Run(fmt.Sprintf("%02d_%s", k, op), func(t *testing.T) { cell(t, k, op, func(f *faults) { f.arm(k) }) })
	}
	for k, op := range ops {
		if !strings.HasPrefix(op, "coord.") {
			continue
		}
		t.Run(fmt.Sprintf("done/%02d_%s", k, op), func(t *testing.T) { cell(t, k, op, func(f *faults) { f.armDone(k) }) })
	}
}

// runSweep runs c: once to record its calls, then once per call failing
// that call (sweepCells).
func runSweep(t *testing.T, c sweepCase) {
	n := bootSweepFor(t, c)
	run, visible := c.prepare(t, n)
	before := visible()
	n.f.arm(-1)
	err := run(sweepCtx(n.Ctx))
	ops := n.f.recorded()
	n.f.disarm()
	require.NoError(t, err, "the command succeeds with no fault")
	after := visible()
	require.NotEqual(t, before, after, "the command writes something a reader sees")
	require.NotEmpty(t, ops)
	t.Logf("%s makes %d calls: %s", c.name, len(ops), strings.Join(ops, " "))

	sweepCells(t, ops, func(t *testing.T, k int, op string, arm func(*faults)) {
		{
			n := bootSweepFor(t, c)
			run, visible := c.prepare(t, n)
			before := visible()
			arm(n.f)
			err := run(sweepCtx(n.Ctx))
			n.f.disarm()
			got := visible()
			if err == nil {
				// the use case tolerates this call failing (a module told
				// later, a best-effort read): it must have done its work
				assert.Equal(t, after, got, "%s failed and the command reported success: it must have done its work", op)
				return
			}
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error, not another: %v", err)
			assert.True(t, domain.As(err).Retryable, "unavailable is retryable: %v", err)
			// atomic as a reader sees it: as before, or (a read after the
			// write failed) as after, never in between
			if why := knownAt(c, ops, k); why != "" {
				require.NoError(t, run(sweepCtx(n.Ctx)), "the retry succeeds")
				assert.NotEqual(t, after, visible(), "known (%s) now fixed: the retry converges; remove it from known", why)
				return
			}
			if got != before {
				assert.Equal(t, after, got, "nothing half-written is visible after %s failed", op)
			}
			require.NoError(t, run(sweepCtx(n.Ctx)), "the retry succeeds")
			assert.Equal(t, after, visible(), "the retry ends where a run with no fault does")
		}
	})
}

func knownAt(c sweepCase, ops []string, k int) string {
	if c.known == nil {
		return ""
	}
	return c.known(ops, k)
}

// catalogView is what the catalog shows of app: releases, revisions,
// labels, routes, settings and prompts (builds are content-addressed: an
// orphan one is reused by the retry and is in no reader's way).
func catalogView(t *testing.T, n *sweepNode, app string) string {
	t.Helper()
	ctx := n.Ctx
	var b strings.Builder
	rels, err := n.cat.ListReleases(ctx, app)
	require.NoError(t, err)
	for _, r := range rels {
		fmt.Fprintf(&b, "release %s build=%s\n", r.Version, r.Digest)
	}
	revs, err := n.cat.ListRevisions(ctx, app)
	require.NoError(t, err)
	for _, r := range revs {
		fmt.Fprintf(&b, "revision r%d of %s\n", r.Number, r.ReleaseVersion)
	}
	labels, err := n.cat.ListLabels(ctx, app)
	require.NoError(t, err)
	for _, l := range labels {
		fmt.Fprintf(&b, "label %s -> r%d\n", l.Label, l.Revision)
	}
	ingresses, err := n.cat.ListIngresses(ctx, app)
	require.NoError(t, err)
	for _, in := range ingresses {
		raw, _ := json.Marshal(in)
		fmt.Fprintf(&b, "ingress %s\n", raw)
	}
	if s, err := n.cat.GetAppSettings(ctx, app); err == nil {
		raw, _ := json.Marshal(s)
		fmt.Fprintf(&b, "settings %s\n", raw)
	}
	ps, err := n.cat.ListPrompts(ctx, app)
	require.NoError(t, err)
	for _, p := range ps {
		raw, _ := json.Marshal(p)
		fmt.Fprintf(&b, "prompt %s\n", raw)
	}
	if sheet, err := n.cat.GetPriceSheet(ctx); err == nil {
		raw, _ := json.Marshal(sheet)
		fmt.Fprintf(&b, "prices %s\n", raw)
	}
	return b.String()
}

// sessionView is what a reader sees of the app's sessions: each session's
// status, labels, participants, agents and the messages waiting in its
// inbox, without ids (a failed attempt may spend some).
func sessionView(t *testing.T, n *sweepNode, app string) string {
	t.Helper()
	ctx := n.Ctx
	ss, err := n.App.Stores.Coord.FindSessions(ctx, domain.SessionFilter{App: app})
	require.NoError(t, err)
	var rows []string
	for _, s := range ss {
		var b strings.Builder
		status := string(s.Status)
		if s.Status == domain.SessionClosing || s.Status == domain.SessionClosed {
			status = "ended" // closing becomes closed when the node gets to it
		}
		fmt.Fprintf(&b, "session %s labels=%v caps=%d", status, s.Labels, len(s.Caps))
		for _, p := range s.Participants {
			fmt.Fprintf(&b, " participant(%s %s present=%v)", p.Subject, p.Role, p.Present())
		}
		agents, err := n.App.Stores.Coord.ListAgents(ctx, s.ID)
		require.NoError(t, err)
		page, err := n.App.Stores.Coord.LedgerSince(ctx, s.ID, 0, 1000)
		require.NoError(t, err)
		var as []string
		for _, a := range agents {
			// the messages it was sent (consumed or not: the node runs
			// on), not its status, which the node moves on its own
			var kinds []string
			for _, e := range page {
				if e.Entry == "message" && e.ToAgent == a.ID {
					kinds = append(kinds, e.Kind)
				}
			}
			as = append(as, fmt.Sprintf("agent(%s caps=%v sent=%v)", a.DefinitionURN, a.Caps, kinds))
		}
		sort.Strings(as)
		b.WriteString(" " + strings.Join(as, " "))
		rows = append(rows, b.String())
	}
	sort.Strings(rows)
	return strings.Join(rows, "\n")
}

// sweepApp is an agent root, a plain actor root and participants.
const sweepApp = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';

const table = agent('table', { instructions: 'You narrate.' }).wake('chat').participants(['gm', 'player']);
const counter = actor('counter', { state: { n: 0 } }).wake('chat').participants(['gm', 'player']).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    await ctx.call('unit', async () => ({ ok: true }), { meter: { units: 1 } });
    ctx.state.n += 1;
  }
});

export default bundle({
  app: 'sweep', roots: [table, counter], session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [table, counter] },
});
`

func publishSweep(t *testing.T, n *sweepNode) string {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(sweepApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})
	return app
}

func sweepCases() []sweepCase {
	return []sweepCase{
		{name: "PublishABuild", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			src, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(sweepApp)}}, "")
			require.NoError(t, err)
			return func(ctx context.Context) error {
					res, err := n.App.Build.Do(arbortest.ServiceCaller.Context(ctx), usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Dev: true, Label: "latest"})
					if err == nil && !res.OK {
						return fmt.Errorf("did not build: %v", res.Diagnostics)
					}
					return err
				},
				func() string { return catalogView(t, n, "sweep") }
		}},
		{name: "PutAppSettings", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			return func(ctx context.Context) error {
					s := domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceCustomer)}}}
					_, err := n.App.PutAppSettings.Do(arbortest.ServiceCaller.Context(ctx), usecase.PutSettingsOf(catalog.SettingsEnvironment, s))
					return err
				},
				func() string { return catalogView(t, n, app) }
		}},
		{name: "PublishRevision", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			_, err := n.App.PutAppSettings.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.PutSettingsOf(catalog.SettingsEnvironment, domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceCustomer)}}}))
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := n.App.PublishRevision.Do(arbortest.ServiceCaller.Context(ctx), usecase.PublishRevisionCmd{App: app})
					return err
				},
				func() string { return catalogView(t, n, app) }
		}},
		{name: "PutLabel", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			_, err := n.App.PublishRevision.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.PublishRevisionCmd{App: app, Label: "canary", NoLabel: true})
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := n.App.PutLabel.Do(arbortest.ServiceCaller.Context(ctx), usecase.PutLabelCmd{App: app, Label: "canary", Revision: 1})
					return err
				},
				func() string { return catalogView(t, n, app) }
		}},
		{name: "PutPrompt", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			return func(ctx context.Context) error {
					_, err := n.App.PutPrompt.Do(arbortest.ServiceCaller.Context(ctx), usecase.PutPromptCmd{App: app, ID: "greeting", Text: "Hello, traveller."})
					return err
				},
				func() string { return catalogView(t, n, app) }
		}},
		{name: "TagPrompt", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			p, err := n.App.PutPrompt.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.PutPromptCmd{App: app, ID: "greeting", Text: "Hello, traveller."})
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := n.App.TagPrompt.Do(arbortest.ServiceCaller.Context(ctx), usecase.TagPromptCmd{App: app, ID: "greeting", Tag: "live", Version: p.Prompt.Version})
					return err
				},
				func() string { return catalogView(t, n, app) }
		}},
		{name: "PutPriceSheet", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			return func(ctx context.Context) error {
					_, err := n.App.PutPriceSheet.Do(arbortest.ServiceCaller.Context(ctx), []byte("version: v1\nmodels:\n  - match: scripted\n    per_million: {input: 1, output: 2, cache_read: 0.1, cache_write: 1}\n"))
					return err
				},
				func() string { return catalogView(t, n, "sweep") }
		}},
		{name: "CreateSession", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			ana := n.Identity("ana", "player")
			return func(ctx context.Context) error {
					_, err := n.App.CreateSession.Do(ana.Context(ctx), usecase.CreateSessionCmd{App: app, Root: "table", Labels: map[string]string{}})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "JoinParticipant", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			bo := n.Identity("bo", "player")
			return func(ctx context.Context) error {
					_, err := arbortest.CallAs(bo.Context(ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "LeaveParticipant", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			bo := n.Identity("bo", "player")
			seat, err := arbortest.CallAs(bo.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := arbortest.CallAs(bo.Context(ctx), n.App.LeaveParticipant.Coord, sid, "", n.App.LeaveParticipant.Do, usecase.LeaveParticipantCmd{ParticipantID: seat.ID})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		// the fork reads nothing after its write (it answers from the
		// origin, read before): any failure leaves no fork, and the retry
		// makes the one fork a run with no fault makes
		{name: "ForkSession", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			counter := n.Say(sid, "counter", "count", arbortest.ServiceCaller)
			r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.AgentOf(t, r, counter).Meter["units"] == 1 })
			at := r.Entries[len(r.Entries)-1].Pos
			return func(ctx context.Context) error {
					_, err := arbortest.CallAs(arbortest.ServiceCaller.Context(ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		// the import reads the file and the build before its one write,
		// and nothing after it: any failure leaves no session, and the
		// retry makes the one session a run with no fault makes
		{name: "ImportSession", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			counter := n.Say(sid, "counter", "count", arbortest.ServiceCaller)
			n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.AgentOf(t, r, counter).Meter["units"] == 1 })
			n.WaitQuiet(sid)
			_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, 0)
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := n.App.ImportSession.Do(arbortest.ServiceCaller.Context(ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file)})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "PostMessage", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			ana := n.Identity("ana", "player")
			sid := n.OpenAs(ana, app, nil).Session.ID
			return func(ctx context.Context) error {
					ctx = ana.Context(ctx)
					c, err := n.App.Callers.Session(ctx, sid)
					if err != nil {
						return err
					}
					root, err := n.App.Roots.OpenRoot(ctx, c, "counter", domain.ActionPost)
					if err != nil {
						return err
					}
					_, err = n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: root.Agent.ID, Payload: json.RawMessage(`{"text":"count"}`)})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "TerminateSession", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			return func(ctx context.Context) error {
					_, err := arbortest.Call0(arbortest.ServiceCaller.Context(ctx), n.App.TerminateSession.Coord, sid, n.App.TerminateSession.Do)
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "SetCaps", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			sid := n.Open(app, nil).Session.ID
			counter := n.Say(sid, "counter", "count", arbortest.ServiceCaller)
			n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.AgentOf(t, r, counter).Meter["units"] == 1 })
			return func(ctx context.Context) error {
					_, err := arbortest.SetCapsAs(arbortest.ServiceCaller.Context(ctx), n.App, sid, usecase.SetCapsCmd{AgentID: counter,
						Caps: []domain.Cap{{Counter: "units", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 5, Action: domain.CapStop}}}}})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "InviteIdentity", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			return func(ctx context.Context) error {
					_, err := n.App.InviteIdentity.Do(arbortest.ServiceCaller.Context(ctx), usecase.InviteIdentityCmd{Name: "Sam", Audience: domain.AudienceCustomer})
					return err
				},
				func() string { return directoryView(t, n) }
		}},
		{name: "RedeemInvite", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			inv, err := n.App.InviteIdentity.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.InviteIdentityCmd{Name: "Sam", Audience: domain.AudienceCustomer})
			require.NoError(t, err)
			return func(ctx context.Context) error {
					_, err := n.App.RedeemInvite.Do(ctx, usecase.RedeemInviteCmd{Code: inv.Code, Name: "Sam"})
					return err
				},
				func() string { return directoryView(t, n) }
		}},
		{name: "RevokeIdentity", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			subject := redeemedIdentity(t, n)
			return func(ctx context.Context) error {
					_, err := n.App.RevokeIdentity.Do(arbortest.ServiceCaller.Context(ctx), subject)
					return err
				},
				func() string { return directoryView(t, n) }
		}},
		{name: "ReissueIdentity", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			subject := redeemedIdentity(t, n)
			return func(ctx context.Context) error {
					_, err := n.App.ReissueIdentity.Do(arbortest.ServiceCaller.Context(ctx), usecase.ReissueIdentityCmd{Subject: subject})
					return err
				},
				func() string { return directoryView(t, n) }
		}},
	}
}

// askApp is an agent with a client tool: the model asks a participant to
// pick, and the call waits for the answer.
const askApp = `import { agent, bundle, clientTool } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You ask.' }).wake('chat').participants(['gm', 'player'])
  .tool(clientTool({
    name: 'pick',
    description: 'Ask the player to pick a day.',
    params: { type: 'object', properties: { day: { type: 'string' } }, required: ['day'] },
    timeout: '10m',
  }));

export default bundle({
  app: 'ask', roots: [desk], session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [desk] },
});
`

// askResponder calls the client tool once, then closes the turn.
func askResponder(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, "pick") {
		return scripted.Text("thanks")
	}
	return scripted.Reply{Calls: []scripted.Call{{Name: "pick", Args: map[string]any{"day": "fri"}}}}
}

// holdingAskResponder is askResponder with the closing reply held until
// release: the answering turn then stays between its first step and its
// final one, so the call is still the agent's, as when the sweep retries an
// answer whose first attempt landed. Freed, the turn would settle the call
// at once, and a retry after that is conflict.no_pending_call by design
// (docs/held-calls.md H5: "a repeat after that point gets it too").
func holdingAskResponder() ([]arbortest.Option, func()) {
	gate := make(chan struct{})
	var once sync.Once
	return []arbortest.Option{arbortest.WithResponder(func(req model.Request) scripted.Reply {
		r := askResponder(req)
		if len(r.Calls) == 0 {
			<-gate
		}
		return r
	})}, func() { once.Do(func() { close(gate) }) }
}

// parkRoot parks the idle root agent the way a failed turn does: claimed
// by a node of the test's own, a step committing the parked status and its
// park event.
func parkRoot(t *testing.T, n *sweepNode, agentID string) {
	t.Helper()
	ctx := n.Ctx
	coord := n.App.Stores.Coord
	n.Clock.Advance(time.Hour) // the node's own lease on the idle root has run out
	c, ok, err := coord.ClaimAgent(ctx, agentID, "sweep-parker", 30*time.Second, n.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	park := json.RawMessage(`{"reason":"request_invalid","error":"the sweep parked it","step":1}`)
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "sweep-parker",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Done: true,
			Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: park})}}}, n.Clock.Now()))
	require.NoError(t, coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// tunablesView is the fleet's set knobs as an operator reads them.
func tunablesView(t *testing.T, n *sweepNode) string {
	t.Helper()
	all, err := n.cat.ListTunables(n.Ctx)
	require.NoError(t, err)
	var rows []string
	for k, v := range all {
		rows = append(rows, k+"="+v.Value)
	}
	sort.Strings(rows)
	return strings.Join(rows, "\n")
}

func moreSweepCases() []sweepCase {
	return []sweepCase{
		{name: "UnparkAgent", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			open := n.Open(app, nil)
			sid, counter := open.Session.ID, open.Roots["counter"]
			n.Say(sid, "counter", "count", arbortest.ServiceCaller)
			n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.AgentOf(t, r, counter).Meter["units"] == 1 })
			parkRoot(t, n, counter)
			return func(ctx context.Context) error {
					_, err := arbortest.UnparkAs(arbortest.ServiceCaller.Context(ctx), n.App, sid, usecase.UnparkAgentCmd{AgentID: counter})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "AnswerCall", options: holdingAskResponder,
			prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
				app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(askApp)}})
				n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": {domain.AdmitAudience("player")}}})
				ana := n.Identity("ana", "player")
				sid := n.OpenAs(ana, app, nil).Session.ID
				desk := n.Say(sid, "desk", "when can you deliver?", ana)
				n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
					return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
				})
				waiting, err := arbortest.Call0(ana.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
				require.NoError(t, err)
				require.Len(t, waiting, 1)
				answer, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": waiting[0].Call.CallID, "result": map[string]any{"day": "fri"}})
				require.NoError(t, err)
				return func(ctx context.Context) error {
						_, err := arbortest.CallAs(ana.Context(ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
							usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: answer})
						return err
					},
					func() string { return sessionView(t, n, app) }
			}},
		{name: "IdentifyParticipant", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			app := publishSweep(t, n)
			n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})
			anon := arbortest.Caller{Identity: domain.Anonymous()}
			sid := n.OpenAs(anon, app, nil).Session.ID
			seats, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
			require.NoError(t, err)
			require.Len(t, seats.Participants, 1, "the anonymous creator holds the seat")
			pid := seats.Participants[0].ID
			// the signed-in person identifies themselves, proving they hold
			// the session token the anonymous participant was given
			cust := n.Identity("cust-1", "player")
			proof := domain.Identity{Subject: domain.SessionTokenSubject(sid), Audience: domain.AudienceAnonymous}
			return func(ctx context.Context) error {
					_, err := arbortest.CallAs(cust.Context(ctx), n.App.IdentifyParticipant.Coord, sid, "", n.App.IdentifyParticipant.Do,
						usecase.IdentifyParticipantCmd{ParticipantID: pid, Proof: &proof})
					return err
				},
				func() string { return sessionView(t, n, app) }
		}},
		{name: "PutTunable", prepare: func(t *testing.T, n *sweepNode) (func(context.Context) error, func() string) {
			return func(ctx context.Context) error {
					_, err := n.App.SetConfig.Do(arbortest.ServiceCaller.Context(ctx), domain.TunableMaxCalls, "3")
					return err
				},
				func() string { return tunablesView(t, n) }
		}},
	}
}

// redeemedIdentity invites and redeems Sam, a customer; it returns the subject.
func redeemedIdentity(t *testing.T, n *sweepNode) string {
	t.Helper()
	inv, err := n.App.InviteIdentity.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.InviteIdentityCmd{Name: "Sam", Audience: domain.AudienceCustomer})
	require.NoError(t, err)
	res, err := n.App.RedeemInvite.Do(n.Ctx, usecase.RedeemInviteCmd{Code: inv.Code, Name: "Sam"})
	require.NoError(t, err)
	return res.Identity.Subject
}

// directoryView is the directory's identities as an operator lists them.
func directoryView(t *testing.T, n *sweepNode) string {
	t.Helper()
	ms, err := n.dir.ListIdentities(n.Ctx)
	require.NoError(t, err)
	var rows []string
	for _, m := range ms {
		rows = append(rows, fmt.Sprintf("%s %s revoked=%v redeemed=%v generation=%d", m.Name, m.Audience, m.Revoked(), m.RedeemedAt != nil, m.Generation))
	}
	sort.Strings(rows)
	return strings.Join(rows, "\n")
}

func TestEveryStoreCallOfAWritingUseCaseMayFail(t *testing.T) {
	for _, c := range append(sweepCases(), moreSweepCases()...) {
		t.Run(c.name, func(t *testing.T) { runSweep(t, c) })
	}
}
