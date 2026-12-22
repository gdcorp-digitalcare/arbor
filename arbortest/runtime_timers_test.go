package arbortest_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Under WithFakeRuntimeTimers the node's own loops (the claim poll, the
// lease renewal, the sweeper and the rest) arm on Node.RuntimeTimers, fake
// timers over the node's clock, never on the wall's: a turn whose work
// notice was lost waits for the poll, and the poll comes only when the test
// moves the clock past it and fires.
func TestFakeRuntimeTimersHoldTheNodesLoopsToTheTest(t *testing.T) {
	n := arbortest.New(t, arbortest.WithFakeRuntimeTimers(),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }))
	require.NotNil(t, n.RuntimeTimers)
	require.True(t, n.RuntimeTimers.Await(3, 10*time.Second), "the node's loops arm on the harness's timers")

	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.WaitQuiet(ses.Session.ID)

	coord, ok := n.App.Stores.Coord.(*memory.CoordinationStore)
	require.True(t, ok, "arbortest's node is on the memory store")
	coord.DropWorkNotices(1)
	front := n.Say(ses.Session.ID, "front", "hello", cust)
	assert.Empty(t, arbortest.Replies(n.Ledger(ses.Session.ID), front), "no turn yet: its notice was lost and the poll has not fired")

	n.Clock.Advance(time.Second) // the runtime's PollInterval
	n.RuntimeTimers.Fire()
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
}

// Without the option the runtime's loops keep their own timers, as a served
// node's do, and Node.RuntimeTimers is nil.
func TestWithoutFakeRuntimeTimersTheNodesLoopsKeepTheirOwn(t *testing.T) {
	n := arbortest.New(t)
	assert.Nil(t, n.RuntimeTimers)
}
