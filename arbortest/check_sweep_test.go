package arbortest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The consistency checker holds no false finding on what a real node
// writes: a session that took a turn (steps, a state, a meter), closed,
// then archived, is clean in every form the checker reads it in. This is
// the soundness proof of its counters and positions against the real
// kernel (the memory stores here, the others by the kernel's contract).
func TestTheSweepFindsNothingInWhatARealNodeWrites(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the shop opens at nine") }))
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)

	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "when do you open?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })

	found, skipped := arbortest.SweepConsistency(t, n)
	assert.Empty(t, found)
	assert.Equal(t, []domain.CheckSkipped{{Session: ses.Session.ID, Reason: "live"}}, skipped, "a live session is listed, not looked at")

	arbortest.CloseAndWait(t, n, ses.Session.ID, cust)
	found, skipped = arbortest.SweepConsistency(t, n)
	assert.Empty(t, found, "a closed session that took a turn")
	assert.Empty(t, skipped)

	// a fork copies the ledger's steps with their numbers and meters: it is as consistent as its origin
	led := n.Ledger(ses.Session.ID)
	var at int64
	for _, e := range led.Entries {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.Positive(t, at, "the origin has a fork point")
	svc := n.Identity("ops", domain.AudienceService, domain.ScopeSessionsReadAll)
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, ses.Session.ID, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	n.WaitLedger(fork.Session.ID, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	found, skipped = arbortest.SweepConsistency(t, n)
	assert.Empty(t, found, "a fork")
	assert.Empty(t, skipped)
	// the sweep did look: its ledger has steps whose counters it added up
	snap, err := domain.SessionSnapshotOf(n.Ctx, n.App.Stores.Coord, domain.SnapshotQuery{SessionIDs: []string{ses.Session.ID}, Ledger: true})
	require.NoError(t, err)
	steps := 0
	for _, e := range snap.Entries {
		if e.Step != nil {
			steps++
		}
	}
	require.Positive(t, steps, "the session took steps")
	require.Positive(t, snap.Session.Meter.Get(domain.CounterSteps))

	_, err = arbortest.ArchiveAs(n.Ctx, n.App, ses.Session.ID)
	require.NoError(t, err)
	found, skipped = arbortest.SweepConsistency(t, n)
	assert.Empty(t, found, "the same session through its archive file")
	assert.Empty(t, skipped)

	// a page of a row at a time reaches the same answer
	after, pages := "", 0
	for {
		pages++
		require.Less(t, pages, 1000)
		got, err := n.App.CheckConsistency.Do(n.Ctx, usecase.CheckCmd{Limit: 1, After: after})
		require.NoError(t, err)
		assert.Empty(t, got.Findings)
		if got.Next == "" {
			break
		}
		after = got.Next
	}
}
