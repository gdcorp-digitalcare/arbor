package scenarios_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Seed 24 on every store (examples/seed/24-debounce): three messages inside
// desk's window make one answer, the two earlier wakes withdrawn by the steps
// that set the next and never delivered; the ticker ticks twice and stops when
// its pending tick is withdrawn.
func scnSeedDebounce(t *testing.T, boot booter) {
	n := boot(t)
	app := n.PublishDir("../../examples/seed/24-debounce")
	everyoneUses(n, app)
	ses := n.Open(app, nil)
	sid, desk, ticker := ses.Session.ID, ses.Roots["desk"], ses.Roots["ticker"]
	took := func(r usecase.ReadLedgerResult, root string, kind domain.MessageKind) int {
		k := 0
		for _, e := range r.Entries {
			if e.Entry == "processed" && e.ToAgent == root && e.Kind == string(kind) {
				k++
			}
		}
		return k
	}
	for i, text := range []string{"I want", "a book", "about bees"} {
		n.Say(sid, "desk", text, arbortest.ServiceCaller)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return took(r, desk, domain.KindUserMsg) == i+1 })
		n.Clock.Advance(2 * time.Second)
	}
	n.Clock.Advance(10 * time.Second)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	assert.Equal(t, "Got 3 messages: I want / a book / about bees", arbortest.Replies(r, desk)[0])
	withdrawn := 0
	for _, e := range r.Entries {
		if e.Entry == domain.EntryWithdrawn && e.ToAgent == desk {
			withdrawn++
		}
	}
	assert.Equal(t, 2, withdrawn, "the two earlier wakes withdrawn")
	assert.Equal(t, 1, took(r, desk, "settled"), "the last delivered alone")

	n.Say(sid, "ticker", "start", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ticker)) == 1 })
	for i := 2; i <= 3; i++ {
		n.Clock.Advance(time.Minute)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ticker)) == i })
	}
	n.Say(sid, "ticker", "stop", arbortest.ServiceCaller)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ticker)) == 4 })
	assert.Equal(t, "stopped after 2 ticks", arbortest.Replies(r, ticker)[3])
	n.Clock.Advance(10 * time.Minute)
	due, err := n.App.Stores.Coord.PeekDue(n.Ctx, ticker, n.Clock.Now())
	require.NoError(t, err)
	assert.Empty(t, due, "no tick comes again")
}
