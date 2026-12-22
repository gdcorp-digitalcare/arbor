package faults_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The fault sweep over the session's ends (docs/2026-10-04-design-archive.md §3):
// ArchiveSession and PurgeSession, each with any one store call failing,
// the blob store's, the ephemeral store's, a module's export and its
// SessionDeleted, and the owed lifecycle calls' list and acknowledgment
// among them, leave the session as it was or as a run with no fault leaves
// it, and the retry (and the node's next sweep, which makes a module call
// the command could not) finishes.

func (c faultCoord) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	ctx, err := c.check(ctx, "SessionSnapshot")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.SessionSnapshot(ctx, q)
}

func (c faultCoord) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	ctx, err := c.check(ctx, "ArchiveSession")
	if err != nil {
		return err
	}
	return c.CoordinationStore.ArchiveSession(ctx, sessionID, rec)
}

func (c faultCoord) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	ctx, err := c.check(ctx, "DeleteSession")
	if err != nil {
		return false, err
	}
	return c.CoordinationStore.DeleteSession(ctx, sessionID)
}

func (c faultCoord) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	ctx, err := c.check(ctx, "OwedLifecycleCalls")
	if err != nil {
		return nil, err
	}
	return c.CoordinationStore.OwedLifecycleCalls(ctx, sessionID, limit)
}

func (c faultCoord) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	ctx, err := c.check(ctx, "AckLifecycleCall")
	if err != nil {
		return err
	}
	return c.CoordinationStore.AckLifecycleCall(ctx, sessionID, id)
}

// faultBlobs is the in-memory blob store with every call the session's
// ends make able to fail in a context marked for the sweep.
type faultBlobs struct {
	*memory.ArtifactStore
	f *faults
}

func (b faultBlobs) check(ctx context.Context, op string) error {
	if !inSweep(ctx) {
		return nil
	}
	return b.f.call("blobs." + op)
}

func (b faultBlobs) Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := b.check(ctx, "Put"); err != nil {
		return domain.Artifact{}, err
	}
	return b.ArtifactStore.Put(ctx, sessionID, mime, data, createdBy, now)
}

func (b faultBlobs) Get(ctx context.Context, sessionID, ref string) (domain.Artifact, []byte, error) {
	if err := b.check(ctx, "Get"); err != nil {
		return domain.Artifact{}, nil, err
	}
	return b.ArtifactStore.Get(ctx, sessionID, ref)
}

func (b faultBlobs) List(ctx context.Context, sessionID string) ([]domain.Artifact, error) {
	if err := b.check(ctx, "List"); err != nil {
		return nil, err
	}
	return b.ArtifactStore.List(ctx, sessionID)
}

func (b faultBlobs) Delete(ctx context.Context, sessionID, ref string) (bool, error) {
	if err := b.check(ctx, "Delete"); err != nil {
		return false, err
	}
	return b.ArtifactStore.Delete(ctx, sessionID, ref)
}

func (b faultBlobs) DeleteSession(ctx context.Context, sessionID string) (int, error) {
	if err := b.check(ctx, "DeleteSession"); err != nil {
		return 0, err
	}
	return b.ArtifactStore.DeleteSession(ctx, sessionID)
}

// faultEph is the in-memory ephemeral store with every call able to fail
// in a context marked for the sweep (the node's own calls, its deltas and
// streams, never fail).
type faultEph struct {
	*memory.EphemeralStore
	f *faults
}

func (e faultEph) check(ctx context.Context, op string) error {
	if !inSweep(ctx) {
		return nil
	}
	return e.f.call("eph." + op)
}

func (e faultEph) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if err := e.check(ctx, "AppendStream"); err != nil {
		return domain.StreamID{}, err
	}
	return e.EphemeralStore.AppendStream(ctx, key, id, fields, opts, now)
}

func (e faultEph) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	if err := e.check(ctx, "ReadStreams"); err != nil {
		return nil, err
	}
	return e.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

func (e faultEph) StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error) {
	if err := e.check(ctx, "StreamInfo"); err != nil {
		return domain.StreamInfo{}, err
	}
	return e.EphemeralStore.StreamInfo(ctx, key, now)
}

func (e faultEph) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error) {
	if err := e.check(ctx, "StreamExpiry"); err != nil {
		return time.Time{}, err
	}
	return e.EphemeralStore.StreamExpiry(ctx, key, now)
}

func (e faultEph) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error {
	if err := e.check(ctx, "HashSet"); err != nil {
		return err
	}
	return e.EphemeralStore.HashSet(ctx, key, field, value, ttl, now)
}

func (e faultEph) HashGet(ctx context.Context, key domain.Key, field string, now time.Time) (string, bool, error) {
	if err := e.check(ctx, "HashGet"); err != nil {
		return "", false, err
	}
	return e.EphemeralStore.HashGet(ctx, key, field, now)
}

func (e faultEph) HashGetAll(ctx context.Context, key domain.Key, now time.Time) (map[string]string, error) {
	if err := e.check(ctx, "HashGetAll"); err != nil {
		return nil, err
	}
	return e.EphemeralStore.HashGetAll(ctx, key, now)
}

func (e faultEph) HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error {
	if err := e.check(ctx, "HashDel"); err != nil {
		return err
	}
	return e.EphemeralStore.HashDel(ctx, key, field, now)
}

func (e faultEph) Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) error {
	if err := e.check(ctx, "Set"); err != nil {
		return err
	}
	return e.EphemeralStore.Set(ctx, key, value, ttl, now)
}

func (e faultEph) Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error) {
	if err := e.check(ctx, "Get"); err != nil {
		return nil, false, err
	}
	return e.EphemeralStore.Get(ctx, key, now)
}

func (e faultEph) Del(ctx context.Context, key domain.Key) error {
	if err := e.check(ctx, "Del"); err != nil {
		return err
	}
	return e.EphemeralStore.Del(ctx, key)
}

// sweepCounter is the reference module, its export and its SessionDeleted
// able to fail in a context marked for the sweep.
type sweepCounter struct {
	*moduletest.Counter
	f    *faults
	hold <-chan struct{} // when set, SessionClosed waits for it to close
}

func (c sweepCounter) SessionClosed(ctx context.Context, s module.SessionRef) error {
	if c.hold != nil {
		<-c.hold
	}
	return c.Counter.SessionClosed(ctx, s)
}

func (c sweepCounter) SessionExport(ctx context.Context, s module.SessionRef) (json.RawMessage, error) {
	if inSweep(ctx) {
		if err := c.f.call("module.SessionExport"); err != nil {
			return nil, err
		}
	}
	return c.Counter.SessionExport(ctx, s)
}

func (c sweepCounter) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	if inSweep(ctx) {
		if err := c.f.call("module.SessionDeleted"); err != nil {
			return err
		}
	}
	return c.Counter.SessionDeleted(ctx, s)
}

// bootEndSweep is bootSweep with the blob store, the ephemeral store and
// the counter module able to fail, and a model that counts when asked.
func bootEndSweep(t *testing.T) (*sweepNode, *moduletest.Counter) {
	t.Helper()
	return bootEndSweepHolding(t, nil)
}

// bootEndSweepHolding is bootEndSweep with the module's SessionClosed held
// until hold closes (nil: not held).
func bootEndSweepHolding(t *testing.T, hold <-chan struct{}) (*sweepNode, *moduletest.Counter) {
	t.Helper()
	n := bootSweep(t)
	counter := moduletest.NewCounter()
	// bootSweep's node has its own stores: a node of our own, sharing its faults
	f := n.f
	node := arbortest.New(t, arbortest.WithStart(arbortest.Start),
		arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }),
		arbortest.WithArborOptions(
			arbor.WithStores(faultCoord{CoordinationStore: memory.NewCoordinationStore(), f: f}, faultEph{EphemeralStore: memory.NewEphemeralStore(), f: f}, faultBlobs{ArtifactStore: memory.NewArtifactStore(), f: f}, nil),
			arbor.WithModule(sweepCounter{Counter: counter, f: f, hold: hold})),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "counter_add") {
				return scripted.Text("counted")
			}
			return scripted.Calls(scripted.Call{Name: "counter_add", Args: map[string]any{"by": 2}})
		}))
	return &sweepNode{Node: node, f: f, cat: n.cat, dir: n.dir}, counter
}

// endedSession is a closed session of the counting app that counted once,
// with an upload.
func endedSession(t *testing.T, n *sweepNode) string {
	t.Helper()
	app := arbortest.PublishCounting(t, n.Node)
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	// both roots' boot turns first: a message that arrives while a root is
	// still booting joins its boot's turn on a slow machine and takes a turn
	// of its own on a fast one, and the two runs a cell compares would
	// differ by a step
	n.WaitQuiet(sid)
	tally := n.Say(sid, "tally", "count", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	n.WaitQuiet(sid)
	_, err := n.App.Stores.Artifacts.Put(n.Ctx, sid, "text/plain", []byte("an upload"), "ops", n.Clock.Now())
	require.NoError(t, err)
	arbortest.CloseAndWait(t, n.Node, sid, ops)
	// the node still has the close's own work to do (the owed lifecycle
	// calls, the pump): a cell's views must be of a session at rest
	n.WaitAtRest(sid)
	return sid
}

// A session whose status reads closed is not at rest: the node tells the
// modules after the commit that closed it. With the module's call held the
// calls are owed when the status turns, which is what a view taken then
// would count and a view taken a moment later would not; WaitAtRest waits
// for them to be made and acknowledged.
func TestACloseIsNotAtRestUntilTheModulesAreTold(t *testing.T) {
	hold := make(chan struct{})
	n, _ := bootEndSweepHolding(t, hold)
	app := arbortest.PublishCounting(t, n.Node)
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.WaitQuiet(sid)
	arbortest.CloseAndWait(t, n.Node, sid, ops)
	owed, err := n.App.Stores.Coord.OwedLifecycleCalls(n.Ctx, sid, 0)
	require.NoError(t, err)
	require.NotEmpty(t, owed, "the session reads closed with its modules not yet told")
	close(hold)
	n.WaitAtRest(sid)
	owed, err = n.App.Stores.Coord.OwedLifecycleCalls(n.Ctx, sid, 0)
	require.NoError(t, err)
	require.Empty(t, owed)
}

// endView is what a reader sees of a session at its ends: its status and
// archive record, its ledger and outbox as an operator reads them, the
// module's value and the calls still owed to it, its blobs, and which of
// its well-known ephemeral keys still hold something (ephemeralKeys over
// the actors it had). A
// session's blobs are reached through the session, so a purged session
// shows none; an archive file no row points to (one an attempt wrote
// before the kernel refused or failed) is garbage the next attempt
// removes (docs/2026-10-04-design-archive.md §3) and is not part of what a reader
// sees.
func endView(t *testing.T, n *sweepNode, counter *moduletest.Counter, sid string, actors []domain.Agent) string {
	t.Helper()
	ctx := n.Ctx
	keys := ephemeralKeys(t, n, sid, actors)
	// the lifecycle calls still owed to the modules for it (none once every
	// end's call was made and acknowledged)
	owed, err := n.App.Stores.Coord.OwedLifecycleCalls(ctx, sid, 0)
	require.NoError(t, err)
	s, err := n.App.Stores.Coord.GetSession(ctx, sid)
	if domain.HasCode(err, "not_found.session") {
		return keys + fmt.Sprintf("\npurged, owed=%d", len(owed))
	}
	require.NoError(t, err)
	var b strings.Builder
	b.WriteString(keys + "\n")
	fmt.Fprintf(&b, "status=%s", s.Status)
	if s.Archive != nil {
		// the file's ref is its content's, which holds the trace ids of the
		// node that ran it: one node's run and another's differ there only
		fmt.Fprintf(&b, " archive@%d", s.Archive.Head)
	}
	ops := n.Identity("ops", domain.AudienceEmployee)
	// the rows, by what they are and whose (each node schedules its two
	// roots' first turns in its own order: one node's ledger and another's
	// interleave differently)
	l, err := arbortest.CallAs(ops.Context(ctx), n.App.ReadLedger.Coord, sid, "", n.App.ReadLedger.Do, usecase.ReadLedgerQuery{Limit: 1000})
	require.NoError(t, err)
	def := map[string]string{}
	for _, a := range l.Agents {
		def[a.ID] = a.DefinitionURN + "/" + string(a.Status)
	}
	var rows []string
	for _, e := range l.Entries {
		rows = append(rows, e.Entry+":"+e.Kind+":"+def[e.FromAgent]+">"+def[e.ToAgent])
	}
	sort.Strings(rows)
	fmt.Fprintf(&b, "\nledger %d steps: %s", len(l.Steps), strings.Join(rows, " "))
	o, err := arbortest.CallAs(ops.Context(ctx), n.App.ReadOutbox.Coord, sid, "", n.App.ReadOutbox.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	rows = nil
	for _, e := range o.Entries {
		rows = append(rows, e.Entry+":"+e.Kind+":"+def[e.Agent])
	}
	sort.Strings(rows)
	fmt.Fprintf(&b, "\noutbox: %s", strings.Join(rows, " "))
	v, ok := counter.Value(sid)
	fmt.Fprintf(&b, "\ncounter=%d,%v owed=%d", v, ok, len(owed))
	blobs, err := n.App.Stores.Artifacts.List(ctx, sid)
	require.NoError(t, err)
	var lines []string
	for _, a := range blobs {
		if a.Mime == domain.ArchiveMime && (s.Archive == nil || a.Ref != s.Archive.Ref) {
			continue
		}
		if a.Mime == domain.ArchiveMime {
			lines = append(lines, "blob the archive file")
			continue
		}
		lines = append(lines, fmt.Sprintf("blob %s %s", a.Mime, a.Ref))
	}
	sort.Strings(lines)
	b.WriteString("\n" + strings.Join(lines, "\n"))
	return traceIDs.ReplaceAllString(b.String(), "(trace)")
}

// ephemeralKeys names the session's well-known ephemeral keys
// (domain.SessionKeys over actors) that hold something: a stream with
// entries, a hash with fields, a value. An actor's id is written as its
// definition, so two nodes' runs compare.
func ephemeralKeys(t *testing.T, n *sweepNode, sid string, actors []domain.Agent) string {
	t.Helper()
	e, now := n.App.Stores.Ephemeral, n.Clock.Now()
	ids := make([]string, 0, len(actors))
	for _, a := range actors {
		ids = append(ids, a.ID)
	}
	var held []string
	for _, k := range domain.SessionKeys(sid, ids) {
		info, err := e.StreamInfo(n.Ctx, k, now)
		require.NoError(t, err)
		h, err := e.HashGetAll(n.Ctx, k, now)
		require.NoError(t, err)
		_, ok, err := e.Get(n.Ctx, k, now)
		require.NoError(t, err)
		if info.Length == 0 && len(h) == 0 && !ok {
			continue
		}
		name := strings.ReplaceAll(fmt.Sprint(k), sid, "(session)")
		for _, a := range actors {
			name = strings.ReplaceAll(name, a.ID, a.DefinitionURN)
		}
		held = append(held, name)
	}
	sort.Strings(held)
	return "ephemeral: " + strings.Join(held, " ")
}

// sessionActors is a session's actors, read before its end so a purged
// session's keys can still be named.
func sessionActors(t *testing.T, n *sweepNode, sid string) []domain.Agent {
	t.Helper()
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sid)
	require.NoError(t, err)
	return agents
}

// traceIDs are W3C trace contexts: random per node.
var traceIDs = regexp.MustCompile(`00-[0-9a-f]{32}-[0-9a-f]{16}-0[0-9a-f]`)

func endSweepCases() []struct {
	name    string
	prepare func(t *testing.T) (*sweepNode, func(context.Context) error, func() string)
} {
	return []struct {
		name    string
		prepare func(t *testing.T) (*sweepNode, func(context.Context) error, func() string)
	}{
		{"ArchiveSession", func(t *testing.T) (*sweepNode, func(context.Context) error, func() string) {
			n, counter := bootEndSweep(t)
			sid := endedSession(t, n)
			actors := sessionActors(t, n, sid)
			return n, func(ctx context.Context) error { _, err := arbortest.ArchiveAs(ctx, n.App, sid); return err },
				func() string { return endView(t, n, counter, sid, actors) }
		}},
		{"PurgeAnArchivedSession", func(t *testing.T) (*sweepNode, func(context.Context) error, func() string) {
			n, counter := bootEndSweep(t)
			sid := endedSession(t, n)
			actors := sessionActors(t, n, sid)
			_, err := arbortest.ArchiveAs(n.Ctx, n.App, sid)
			require.NoError(t, err)
			return n, func(ctx context.Context) error { _, err := arbortest.PurgeAs(ctx, n.App, sid); return err },
				func() string { return endView(t, n, counter, sid, actors) }
		}},
		{"PurgeAClosedSession", func(t *testing.T) (*sweepNode, func(context.Context) error, func() string) {
			n, counter := bootEndSweep(t)
			sid := endedSession(t, n)
			actors := sessionActors(t, n, sid)
			return n, func(ctx context.Context) error { _, err := arbortest.PurgeAs(ctx, n.App, sid); return err },
				func() string { return endView(t, n, counter, sid, actors) }
		}},
	}
}

// readerView is endView without its ephemeral line: what a reader of the
// session sees (the ephemeral store is a cache, not part of the record).
func readerView(view string) string {
	_, rest, _ := strings.Cut(view, "\n")
	return rest
}

// Every store call of an archive or a purge may fail (faults_sweep_test.go's
// rule, sweepCells: each call failing, then each kernel call made under a
// done context): the failure surfaces as the store's error, a reader sees
// the session as before or as after, never between, and the retry ends
// where a run with no fault does, the session's ephemeral keys removed
// with it.
func TestEveryCallOfASessionsEndMayFail(t *testing.T) {
	for _, c := range endSweepCases() {
		t.Run(c.name, func(t *testing.T) {
			n, run, visible := c.prepare(t)
			before := visible()
			n.f.arm(-1)
			err := run(sweepCtx(n.Ctx))
			ops := n.f.recorded()
			n.f.disarm()
			require.NoError(t, err, "the command succeeds with no fault")
			after := visible()
			require.NotEqual(t, readerView(before), readerView(after), "the command changes what a reader sees")
			if c.name != "PurgeAnArchivedSession" {
				require.NotEqual(t, "ephemeral: ", strings.SplitN(before, "\n", 2)[0], "the session has ephemeral keys to remove")
			}
			require.Contains(t, after, "ephemeral: \n", "the command removes the session's ephemeral keys")
			require.NotEmpty(t, ops)
			lifecycle := []string{"coord.OwedLifecycleCalls", "module.SessionDeleted", "coord.AckLifecycleCall"}
			reaches := map[string][]string{
				"ArchiveSession":         append([]string{"module.SessionExport", "blobs.Put", "coord.ArchiveSession", "eph.Del"}, lifecycle...),
				"PurgeAnArchivedSession": append([]string{"coord.DeleteSession", "blobs.DeleteSession"}, lifecycle...),
				"PurgeAClosedSession":    append([]string{"eph.Del", "coord.DeleteSession", "blobs.DeleteSession"}, lifecycle...),
			}
			for _, want := range reaches[c.name] {
				require.Contains(t, ops, want, "the sweep reaches %s", want)
			}
			t.Logf("%s makes %d calls: %s", c.name, len(ops), strings.Join(ops, " "))
			sweepCells(t, ops, func(t *testing.T, k int, op string, arm func(*faults)) {
				{
					n, run, visible := c.prepare(t)
					before := visible()
					arm(n.f)
					err := run(sweepCtx(n.Ctx))
					n.f.disarm()
					got := visible()
					if err == nil {
						// a module call the command could not make (or
						// acknowledge) is owed: the node's next sweep makes it
						n.App.Node.Sweep()
						require.Equal(t, after, visible(), "%s failed and the command reported success: it, or the next sweep, must have done its work", op)
						return
					}
					require.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error, not another: %v", err)
					require.True(t, domain.IsRetryable(err), "%v", err)
					// the ephemeral keys are a cache, removed key by key and
					// before the kernel's rows (a purge that removed the rows
					// first could not name its actors' keys again): a failure
					// may leave any of them; the retry removes the rest
					if read := readerView(got); read != readerView(before) {
						require.Equal(t, readerView(after), read, "nothing half-done is visible after %s failed", op)
					}
					require.NoError(t, run(sweepCtx(n.Ctx)), "the retry succeeds")
					n.App.Node.Sweep()
					require.Equal(t, after, visible(), "the retry (and the next sweep) ends where a run with no fault does")
				}
			})
		})
	}
}
