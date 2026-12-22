package arbor_test

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// End to end through the real loop and gateway (tasks 25): every model
// call answers the Workers AI daily-allocation error, a spent budget, so
// the turn parks the actor at once with no retry wake and a plain "error"
// outbox event for the participants, no crash loop; once the allowance is
// back and the hold is over, the next message the player sends is
// answered. (Before 2026-11-11 a spent quota staged retry wakes: six calls
// over about 95 minutes for one message.)
func TestASpentQuotaParksWithNoRetryWakeAndThenAnswers(t *testing.T) {
	var out atomic.Bool
	out.Store(true)
	quota := model.FromStatus("scripted", 429, nil, `{"errors":[{"message":"you have used up your daily free allocation of 10,000 neurons"}]}`)
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply {
		if out.Load() {
			return scripted.Reply{Err: quota}
		}
		return scripted.Text("the shop opens at nine")
	}))
	app := n.PublishDir("examples/seed/03-labels") // the first agent of the seeds: one chat root
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "when do you open?", cust)

	errorEvent := func(r usecase.ReadLedgerResult) map[string]any {
		for _, e := range r.Entries {
			if e.Entry == "outbox" && e.Kind == "error" && e.FromAgent == front {
				var p map[string]any
				_ = json.Unmarshal(e.Payload, &p)
				return p
			}
		}
		return nil
	}
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return errorEvent(r) != nil })
	ev := errorEvent(r)
	assert.Equal(t, "budget_spent", ev["reason"], arbortest.Dump(r))
	assert.Equal(t, domain.CodeLimitBudget, ev["code"])
	for _, e := range r.Entries {
		assert.NotEqual(t, domain.LedgerEventTurnCrashed, e.Kind, "no crash loop: %s", arbortest.Dump(r))
	}
	_, retrying := r.Retries[front]
	assert.False(t, retrying, "no retry wake: %s", arbortest.Dump(r))
	calls := len(n.Model.Requests())
	assert.Equal(t, 1, calls, "one call: a spent budget is not retried")

	out.Store(false)
	n.Clock.Advance(gateway.BudgetHold)
	n.Say(ses.Session.ID, "front", "and now?", cust)
	r = n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	assert.Equal(t, []string{"the shop opens at nine"}, arbortest.Replies(r, front))
}
