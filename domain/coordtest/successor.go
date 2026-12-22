package coordtest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The successor (docs/model.md §2.1 "The successor"): a root ends its
// session naming the session that continues it. The write that closes the
// session owes the successor's open (a KernelSessionSuccessor lifecycle
// row), which holds a one or once partition for it; the transaction that
// creates the successor (CreateSession with Predecessor) links both rows
// and acknowledges the owed row. In every store the successor wins its
// partition: nothing else opens between the close and its open.

// successorScenarios are the successor's contract scenarios, run by Run.
var successorScenarios = map[string]func(*testing.T, SessionsStore){
	"SuccessorOwedAtCloseLinkedAtOpen": testSuccessorOwedAndLinked,
	"SuccessorWinsItsPartition":        testSuccessorWinsItsPartition,
	"SuccessorRefusals":                testSuccessorRefusals,
}

const successorSpec = `{"params":{"level":2},"labels":{"chapter":"2"}}`

// endWithSuccessor runs f's session to its close the way a root that ends
// it does (ctx.endSession): f.one commits its outcome naming the successor
// (spec, "" for none), a terminate to f.two and its own closing; then each
// runs its final turn. f.one must hold AddressEndSession, and both roots
// must be booted.
func endWithSuccessor(t *testing.T, s SessionsStore, f forest, spec string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	outcome := `{"status":"succeeded","end_reason":"resolved"}`
	if spec != "" {
		outcome = `{"status":"succeeded","end_reason":"resolved","successor":` + spec + `}`
	}
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
		Status: domain.AgentClosing, Done: true, Send: []domain.Send{
			domain.OutboxSend(domain.OutboxEvent{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Kind: domain.KindOutcome, Payload: raw(outcome)}),
			domain.TerminateSend(f.two.ID),
			domain.MessageSend(domain.Message{ID: id("t"), SessionID: f.session.ID, ToAgent: f.one.ID, FromAgent: f.one.ID, Kind: domain.KindTerminate,
				Payload: raw(`{"reason":"resolved"}`), DeliverAt: now, CreatedAt: now}),
		}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	assert.Empty(t, successorCalls(t, s, f.session.ID), "a session not yet closed owes no successor")
	for _, a := range []domain.Agent{f.two, f.one} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok, "%s is claimable for its final turn", a.ID)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
			Status: domain.AgentClosed, Done: true}}, now))
	}
	require.Equal(t, domain.SessionClosed, sessionRow(t, s, f.session.ID).Status)
}

// successorCalls is the owed KernelSessionSuccessor rows of a session.
func successorCalls(t *testing.T, s domain.Sessions, sessionID string) []domain.LifecycleCall {
	t.Helper()
	var out []domain.LifecycleCall
	for _, c := range owedCalls(t, s, sessionID) {
		if c.Call == domain.KernelSessionSuccessor {
			out = append(out, c)
		}
	}
	return out
}

// endingForest is a forest in partition acme of app care under mode, whose
// root one may end the session, created and booted.
func endingForest(t *testing.T, s SessionsStore, prefix string, mode domain.PartitionMode, at time.Time) forest {
	t.Helper()
	f := partitionForest(id(prefix), "acme", mode, at)
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, createIn(context.Background(), s, f))
	f.one = bootAgent(t, s, f.one, at)
	f.two = bootAgent(t, s, f.two, at)
	return f
}

// successorOf is a forest that continues pred: same app, same partition.
func successorOf(pred forest, prefix string, mode domain.PartitionMode, at time.Time) forest {
	f := partitionForest(id(prefix), pred.session.Partition, mode, at)
	f.session.Predecessor = pred.session.ID
	return f
}

func testSuccessorOwedAndLinked(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p := endingForest(t, s, "sp", domain.PartitionOne, T0())
	endWithSuccessor(t, s, p, successorSpec, T0().Add(time.Minute))

	owed := successorCalls(t, s, p.session.ID)
	require.Len(t, owed, 1, "the close owes the successor's open")
	c := owed[0]
	assert.Equal(t, p.session.ID, c.Session)
	assert.Equal(t, "care", c.App)
	assert.Equal(t, "acme", c.Partition)
	assert.Empty(t, c.Module, "the kernel's call, no module's")
	assert.JSONEq(t, successorSpec, string(c.Successor), "the row carries the request")
	spec, err := domain.SuccessorSpecOf(c)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"chapter": "2"}, spec.Labels)

	// the partition is held for it
	refusedFor(t, createIn(ctx, s, partitionForest(id("sx"), "acme", domain.PartitionOne, T0().Add(2*time.Minute))),
		domain.CodePartitionContinuing, p.session.ID)

	// the successor opens in its place, and the two rows are linked
	next := successorOf(p, "ss", domain.PartitionOne, T0().Add(3*time.Minute))
	require.NoError(t, createIn(ctx, s, next))
	assert.Equal(t, next.session.ID, sessionRow(t, s, p.session.ID).Successor, "the ended session names its successor")
	assert.Equal(t, p.session.ID, sessionRow(t, s, next.session.ID).Predecessor, "the successor names its predecessor")
	assert.Empty(t, successorCalls(t, s, p.session.ID), "the open acknowledged the owed row in its own write")
	found, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "acme"})
	require.NoError(t, err)
	links := map[string][2]string{}
	for _, x := range found {
		links[x.ID] = [2]string{x.Predecessor, x.Successor}
	}
	assert.Equal(t, [2]string{"", next.session.ID}, links[p.session.ID], "a listing carries the links")
	assert.Equal(t, [2]string{p.session.ID, ""}, links[next.session.ID])

	// the successor is the partition's running session now: what the
	// operator's partitions listing names (the console's Partitions tab)
	parts, err := s.ListPartitions(ctx, "care")
	require.NoError(t, err)
	running := ""
	for _, p := range parts {
		if p.Partition == "acme" {
			running = p.RunningSession
		}
	}
	assert.Equal(t, next.session.ID, running, "the partition's running session follows the successor")
	refusedFor(t, createIn(ctx, s, partitionForest(id("sx"), "acme", domain.PartitionOne, T0().Add(4*time.Minute))),
		domain.CodePartitionRunning, next.session.ID)

	// a session ended naming none owes none
	q := partitionForest(id("sq"), "globex", domain.PartitionOne, T0())
	q.one.Granted = domain.RootGrants(q.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, createIn(ctx, s, q))
	q.one, q.two = bootAgent(t, s, q.one, T0()), bootAgent(t, s, q.two, T0())
	endWithSuccessor(t, s, q, "", T0().Add(time.Minute))
	assert.Empty(t, successorCalls(t, s, q.session.ID))
	require.NoError(t, createIn(ctx, s, partitionForest(id("sx"), "globex", domain.PartitionOne, T0().Add(2*time.Minute))),
		"a partition whose session ended naming no successor is free")
}

func testSuccessorRefusals(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p := endingForest(t, s, "sr", domain.PartitionOne, T0())

	// a predecessor still running is not this one's to continue
	err := createIn(ctx, s, successorOf(p, "srx", domain.PartitionOne, T0().Add(time.Minute)))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSuccessor), "%v", err)
	missing := successorOf(p, "srx", domain.PartitionOne, T0().Add(time.Minute))
	missing.session.Predecessor = beside(missing.session.ID, "no-such-session")
	assert.True(t, domain.HasCode(createIn(ctx, s, missing), "not_found.session"))
	// a successor is placed with its predecessor (domain.PlacedWith): the
	// link is written to both rows in one transaction
	misplaced := inApp(successorOf(p, "srx", domain.PartitionOne, T0().Add(time.Minute)), "elsewhere")
	misplaced.session.App = p.session.App
	err = createIn(ctx, s, misplaced)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "a successor placed elsewhere: %v", err)

	endWithSuccessor(t, s, p, `{}`, T0().Add(time.Minute))
	elsewhere := successorOf(p, "srx", domain.PartitionOne, T0().Add(2*time.Minute))
	elsewhere.session.Partition = "globex"
	assert.True(t, domain.HasCode(createIn(ctx, s, elsewhere), domain.CodeInvalidSuccessor), "a successor is in its predecessor's partition")
	_, err = s.GetSession(ctx, elsewhere.session.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "a refused successor writes nothing: %v", err)
	assert.Len(t, successorCalls(t, s, p.session.ID), 1, "and leaves the owed row")

	first := successorOf(p, "srs", domain.PartitionOne, T0().Add(3*time.Minute))
	require.NoError(t, createIn(ctx, s, first))
	second := successorOf(p, "srs", domain.PartitionOne, T0().Add(4*time.Minute))
	err = createIn(ctx, s, second)
	require.True(t, domain.HasCode(err, domain.CodeSuccessorExists), "one successor per session: %v", err)
	assert.Equal(t, first.session.ID, domain.As(err).Details[0].Value, "the refusal names it")
	assert.Equal(t, first.session.ID, sessionRow(t, s, p.session.ID).Successor, "the first link stands")
}

func testSuccessorWinsItsPartition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p := endingForest(t, s, "sw", domain.PartitionOne, T0())
	endWithSuccessor(t, s, p, successorSpec, T0().Add(time.Minute))

	const n = 8
	forests := make([]forest, n)
	for i := range forests {
		forests[i] = partitionForest(id("swc"), "acme", domain.PartitionOne, T0().Add(2*time.Minute))
	}
	forests[n/2] = successorOf(p, "sws", domain.PartitionOne, T0().Add(2*time.Minute))
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range forests {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for attempt := 0; attempt < 5; attempt++ {
				errs[i] = createIn(ctx, s, forests[i])
				if errs[i] == nil || !domain.HasCode(errs[i], domain.CodeStoreRetry) {
					return
				}
			}
		}(i)
	}
	wg.Wait()
	succ := forests[n/2].session.ID
	require.NoError(t, errs[n/2], "the successor opens, whatever races it")
	for i := range forests {
		if i == n/2 {
			continue
		}
		require.Error(t, errs[i], "an open racing the successor of a one partition is refused")
		if domain.HasCode(errs[i], domain.CodePartitionContinuing) {
			assert.Equal(t, p.session.ID, domain.PartitionSessionOf(errs[i]), "before it: held for the successor")
		} else {
			refusedFor(t, errs[i], domain.CodePartitionRunning, succ)
		}
	}
	running, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "acme", Status: domain.SessionRunning})
	require.NoError(t, err)
	require.Len(t, running, 1)
	assert.Equal(t, succ, running[0].ID)
	assert.Equal(t, succ, sessionRow(t, s, p.session.ID).Successor)
	assert.Equal(t, p.session.ID, sessionRow(t, s, succ).Predecessor)
}
