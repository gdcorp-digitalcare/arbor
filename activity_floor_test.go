package arbor_test

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// A harness node runs with the books' floor off (arbortest: its clock is
// moved by the test, not by work): a clock advanced while the views are
// read, and between them, never holds a stale book, so view/ledger and
// view/activity show every new head at once.
func TestTheHarnessViewsAreFreshUnderAMovingClock(t *testing.T) {
	n, app := activityDeskNode(t, func(model.Request) scripted.Reply { return scripted.Text("Noted.") })
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	ledgerView := func() usecase.SessionLedgerView {
		t.Helper()
		code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger", activityOps(n).Token, nil)
		require.Equal(t, http.StatusOK, code, string(body))
		var v usecase.SessionLedgerView
		require.NoError(t, json.Unmarshal(body, &v))
		return v
	}
	for i := 0; i < 4; i++ {
		desk := n.Say(sid, "desk", "Note this.", cust)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > i })
		quiet := n.WaitQuiet(sid)
		var last int64 // the newest step's position: a row of view/ledger is a step
		for _, e := range quiet.Entries {
			if e.Step != nil {
				last = e.Pos
			}
		}
		steps := quiet.Session.Meter.Get(domain.CounterSteps)

		// the clock moves while the views assemble: an assembly measures
		// what the clock moved under it, never its work
		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 20000; k++ {
				select {
				case <-stop:
					return
				default:
					n.Clock.Advance(time.Millisecond)
				}
			}
		}()
		v := ledgerView()
		act := activityView(t, n, sid)
		close(stop)
		wg.Wait()
		require.NotEmpty(t, v.Rows)
		assert.Equal(t, last, v.Rows[len(v.Rows)-1].Pos, "round %d: view/ledger at the head", i)
		assert.Equal(t, steps, v.Steps.Count, "round %d", i)
		assert.Len(t, arbortest.Replies(quiet, desk), i+1)
		assert.Equal(t, i+1, countReplied(act, "desk"), "round %d: view/activity at the head", i)

		// and a day on in the last round (a book held by a floor would
		// outlast the steps between the others, which move the clock
		// only under the reads)
		if i == 2 {
			n.Clock.Advance(24 * time.Hour)
			after := ledgerView()
			require.NotEmpty(t, after.Rows)
			assert.Equal(t, last, after.Rows[len(after.Rows)-1].Pos, "a day on")
		}
	}
}

// countReplied is how many of an actor's activities replied.
func countReplied(v usecase.SessionActivityView, actor string) int {
	k := 0
	for _, a := range activitiesOf(v, actor) {
		if a.Outcome == usecase.OutcomeReplied {
			k++
		}
	}
	return k
}
