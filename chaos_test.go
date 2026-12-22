package arbor_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The kernel's cutpoints on a replay (docs/2026-10-21-design-eval.md §10 "Chaos"): a
// fork with a kernel:<fault> row on a --dev node, its front asked where
// the order is (a turn of two step commits: the lookup, then the reply),
// recovers exactly as the kernel's own fault tests say it does
// (runtime/commit_fault_test.go, lease_fault_test.go,
// ephemeral_fault_test.go; the script host's side store_faults_test.go):
// one reply, never two.

// chaosNode is a node of the variants app on qualityModel, its ephemeral
// and artifact stores the memory ones handed back, and a live session that
// answered once, whole (its end is where a replay forks).
type chaosNode struct {
	n     *arbortest.Node
	sid   string
	front string
	at    int64
	eph   *memory.EphemeralStore
	arts  *memory.ArtifactStore
	svc   arbortest.Caller
}

func newChaosNode(t *testing.T, dev bool) chaosNode {
	t.Helper()
	eph, arts := memory.NewEphemeralStore(), memory.NewArtifactStore()
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = dev }), arbortest.WithResponder(qualityModel),
		arbortest.WithArborOptions(arbor.WithStores(memory.NewCoordinationStore(), eph, arts, nil)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid := n.Open(app, nil).Session.ID
	front := n.Say(sid, "front", "where is my order?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	entries := n.WaitQuiet(sid).Entries
	return chaosNode{n: n, sid: sid, front: front, at: entries[len(entries)-1].Pos, eph: eph, arts: arts, svc: svc}
}

// replay forks the session at its end as a replay under rows and asks the
// fork's front again; the fork and its front.
func (c chaosNode) replay(t *testing.T, rows ...domain.Intercept) (string, string, error) {
	t.Helper()
	n := c.n
	fork, err := arbortest.CallAs(c.svc.Context(n.Ctx), n.App.ForkSession.Coord, c.sid, "", n.App.ForkSession.Do,
		usecase.ForkSessionCmd{At: c.at, Replay: true, Intercepts: rows})
	if err != nil {
		return "", "", err
	}
	n.Say(fork.Session.ID, "front", "and now?", c.svc)
	return fork.Session.ID, fork.Agents[c.front], nil
}

// answered waits for the replay's reply and its quiet: the ledger.
func (c chaosNode) answered(t *testing.T, fid, ffront string) usecase.ReadLedgerResult {
	t.Helper()
	c.n.WaitLedger(fid, func(r usecase.ReadLedgerResult) bool { return len(c.replies(r, ffront)) > 0 })
	return c.n.WaitQuiet(fid)
}

// crashes is the replay's turn_crashed facts, by reason.
// replies is the replay's own replies: past its question (the rows
// before are the origin's, copied).
func (c chaosNode) replies(r usecase.ReadLedgerResult, ffront string) []string {
	var out []string
	asked := false
	for _, e := range r.Entries {
		asked = asked || e.Entry == "message" && strings.Contains(string(e.Payload), "and now?")
		if asked && e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == ffront {
			out = append(out, string(e.Payload))
		}
	}
	return out
}

// asked is where the replay was asked its question.
func (c chaosNode) asked(r usecase.ReadLedgerResult) int64 {
	for _, e := range r.Entries {
		if e.Entry == "message" && strings.Contains(string(e.Payload), "and now?") {
			return e.Pos
		}
	}
	return 0
}

func crashes(r usecase.ReadLedgerResult) []string {
	var out []string
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed {
			var p domain.TurnCrashedPayload
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p.Reason)
		}
	}
	return out
}

// A commit the store refuses (kernel:commit, every 3rd: the turn's third
// of four step commits) ends the turn crashed with steps 1 and 2 standing
// (runtime/commit_fault_test.go); the kernel retries it in the next epoch,
// resuming from them; the turn's own crash marker records the lost turn
// (turn_crashed, crash: a refused commit is a crash): the reply is
// committed once, the lookup made once.
func TestAKernelCommitFaultIsRetriedOnAReplay(t *testing.T) {
	c := newChaosNode(t, true)
	fid, ffront, err := c.replay(t, domain.Intercept{Cutpoint: "kernel:commit", Mode: "fault", Every: 3})
	require.NoError(t, err)
	assert.True(t, c.n.App.Chaos.Armed(fid))
	r := c.answered(t, fid, ffront)
	dump := arbortest.Dump(r)
	assert.Equal(t, []string{domain.TurnEndCrash}, crashes(r), "one lost turn, recorded by its crash marker:\n%s", dump)
	assert.Len(t, c.replies(r, ffront), 1, "the reply committed once:\n%s", dump)
	lookups := 0
	for _, st := range r.Steps {
		if st.AgentID == ffront && st.Pos > c.asked(r) {
			var items []domain.Item
			_ = json.Unmarshal(st.Entries, &items)
			for _, it := range items {
				if it.Kind() == domain.ItemFunctionCall && it.Name == "lookup" {
					lookups++
				}
			}
		}
	}
	assert.Equal(t, 1, lookups, "the committed lookup is never redone:\n%s", dump)
	a, err := c.n.App.Stores.Coord.GetAgent(c.n.Ctx, ffront)
	require.NoError(t, err)
	assert.Greater(t, a.Epoch, int64(1), "retried in a later epoch")
	assert.NotEqual(t, domain.AgentParked, a.Status)
}

// A lease lost as the third step commits (kernel:lease, from the 3rd on,
// every 3rd) is refused by the fence; the next claim takes the actor over
// at once (no TTL to wait out) and resumes from the committed steps, the
// ledger saying the lease went (turn_crashed lease_lost, written by the
// resume): one reply.
func TestAKernelLeaseFaultIsTakenOverOnAReplay(t *testing.T) {
	c := newChaosNode(t, true)
	fid, ffront, err := c.replay(t, domain.Intercept{Cutpoint: "kernel:lease", Mode: "fault", After: 3, Every: 3})
	require.NoError(t, err)
	r := c.answered(t, fid, ffront)
	dump := arbortest.Dump(r)
	assert.Equal(t, []string{domain.TurnEndLeaseLost}, crashes(r), "the resume records the lost lease:\n%s", dump)
	assert.Len(t, c.replies(r, ffront), 1, "%s", dump)
}

// The ephemeral store failing for the replay (kernel:ephemeral, every
// call): no deltas, nothing pumped, the context rebuilt from the steps;
// the turn completes and commits, nothing crashed. Another session's
// stream is untouched.
func TestAKernelEphemeralFaultLeavesTheCommitsOnAReplay(t *testing.T) {
	c := newChaosNode(t, true)
	fid, ffront, err := c.replay(t, domain.Intercept{Cutpoint: "kernel:ephemeral", Mode: "fault"})
	require.NoError(t, err)
	r := c.answered(t, fid, ffront)
	assert.Empty(t, crashes(r), "%s", arbortest.Dump(r))
	assert.Len(t, c.replies(r, ffront), 1)
	info, err := c.eph.StreamInfo(c.n.Ctx, domain.OutboxStreamKey(fid, ffront), c.n.Clock.Now())
	require.NoError(t, err)
	assert.Zero(t, info.Length, "nothing reached the replay's outbox stream")
	origin, err := c.eph.StreamInfo(c.n.Ctx, domain.OutboxStreamKey(c.sid, c.front), c.n.Clock.Now())
	require.NoError(t, err)
	assert.Positive(t, origin.Length, "the origin's stream is its own")
}

// The replay's artifact writes failing (kernel:artifact, every write): the
// model calls' exchange records are lost, never the turn: it completes
// and commits, nothing crashed, nothing stored for the replay beyond the copies the fork made.
func TestAKernelArtifactFaultLeavesTheTurnOnAReplay(t *testing.T) {
	c := newChaosNode(t, true)
	stored, err := c.arts.List(c.n.Ctx, c.sid)
	require.NoError(t, err)
	require.NotEmpty(t, stored, "the origin's exchanges are recorded")
	fid, ffront, err := c.replay(t, domain.Intercept{Cutpoint: "kernel:artifact", Mode: "fault"})
	require.NoError(t, err)
	r := c.answered(t, fid, ffront)
	assert.Empty(t, crashes(r), "%s", arbortest.Dump(r))
	assert.Len(t, c.replies(r, ffront), 1)
	got, err := c.arts.List(c.n.Ctx, fid)
	require.NoError(t, err)
	// what the fork copied from its origin when it was made (F-5) is its own
	// and is no write of the replay's; the replay's writes were all refused
	had := map[string]bool{}
	for _, a := range stored {
		had[a.Ref] = true
	}
	for _, a := range got {
		assert.True(t, had[a.Ref] && a.Mime != domain.ExchangeMIME, "no write of the replay's reached the store: %s %s", a.Mime, a.Ref)
	}
}

// A chaos run is reproducible (§10 "the seed makes a chaos run
// reproducible"): two replays of one origin under the same seed and the
// same kernel rows fault at the same calls, so they read alike step for
// step (epoch, step, finality, what each sent); a failure a draw found is
// a case the next day.
func TestTwoReplaysUnderOneSeedFaultAtTheSameCalls(t *testing.T) {
	c := newChaosNode(t, true)
	rows := []domain.Intercept{{Cutpoint: "kernel:commit", Mode: "fault", Every: 3}, {Cutpoint: "kernel:lease", Mode: "fault", After: 4, Every: 4}}
	seed := int64(42)
	reading := func() []string {
		t.Helper()
		n := c.n
		fork, err := arbortest.CallAs(c.svc.Context(n.Ctx), n.App.ForkSession.Coord, c.sid, "", n.App.ForkSession.Do,
			usecase.ForkSessionCmd{At: c.at, Replay: true, Intercepts: rows, Seed: &seed})
		require.NoError(t, err)
		fid, ffront := fork.Session.ID, fork.Agents[c.front]
		n.Say(fid, "front", "and now?", c.svc)
		// asserted the retry at once (K-40: a repeated crash waits its backoff)
		r := n.WaitLedgerAdvancing(fid, ffront, func(r usecase.ReadLedgerResult) bool {
			return len(c.replies(r, ffront)) > 0 || r.Stuck.Parks[ffront].Reason != ""
		})
		r = n.WaitLedgerAdvancing(fid, ffront, arbortest.Quiet)
		// each of the front's steps past its question, and what its write
		// sent (the rows after it, to the next step)
		var out []string
		asked := c.asked(r)
		for _, e := range r.Entries {
			switch {
			case e.Pos <= asked || e.FromAgent != ffront:
			case e.Entry == domain.EntryStep && e.Step != nil:
				out = append(out, fmt.Sprintf("epoch %d step %d final %t", e.Step.Epoch, e.Step.Step, e.Step.Final))
			case len(out) > 0:
				out[len(out)-1] += " " + e.Kind
			}
		}
		require.NotEmpty(t, out, "%s", arbortest.Dump(r))
		return out
	}
	one := reading()
	assert.Equal(t, one, reading(), "the same calls faulted, the same steps")
	faulted := false
	for _, l := range one {
		faulted = faulted || strings.Contains(l, domain.LedgerEventTurnCrashed)
	}
	assert.True(t, faulted, "the rows faulted something: %v", one)
}

// Off --dev a kernel row is refused, naming --dev, and nothing is armed:
// the node runs on its stores as they are.
func TestAKernelRowIsADevNodes(t *testing.T) {
	c := newChaosNode(t, false)
	assert.Nil(t, c.n.App.Chaos)
	_, _, err := c.replay(t, domain.Intercept{Cutpoint: "kernel:commit", Mode: "fault"})
	require.True(t, domain.HasCode(err, domain.CodeInterceptUnavailable), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "--dev")
	_, isMemory := c.n.App.Stores.Coord.(*memory.CoordinationStore)
	assert.True(t, isMemory, "no decorator off --dev")
}
