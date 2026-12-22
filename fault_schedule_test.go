package arbor_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// The fault schedule on the model cutpoint across activations
// (docs/2026-10-21-design-eval.md §5.3: after: n from the n-th call on, every: n each
// n-th, both: from the n-th, the multiples; counted per actor, the seed
// irrelevant). A replay's front is asked questions one at a time; each
// faulted call crashes its turn and the kernel retries it, the retry being
// the actor's next call. The calls are counted from the actor's own
// record across its turns (the faulted ones included), so the sequence of
// what each call did is the schedule's: every 2nd: live, fault, live,
// fault, ...; after 3: live, live, then faults until its retries (lifetime.maxRetries,
// 3) park the actor; after 3 every 2: live, live, live, fault, live. The same rows
// under another seed, in another replay, fault the same calls.
func TestAModelFaultScheduleCountsTheActorsCallsAcrossTurns(t *testing.T) {
	var mu sync.Mutex
	live := map[string]int{} // the questions the model was asked, by replay
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		mu.Lock()
		defer mu.Unlock()
		q := scripted.LastUserText(req)
		live[q]++
		return scripted.Text("answer to " + q)
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	replay := 0
	run := func(seed int64, questions int, row domain.Intercept) []string {
		t.Helper()
		replay++
		res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay, Intercepts: []domain.Intercept{row}, Seed: &seed})
		require.NoError(t, err)
		sid := res.Session.ID
		var front string
		for i := 1; i <= questions; i++ {
			front = n.Say(sid, "front", fmt.Sprintf("t%d q%d", replay, i), svc)
			// asserted the retry at once (K-40: a repeated crash waits its backoff)
			n.WaitLedgerAdvancing(sid, front, func(r usecase.ReadLedgerResult) bool { return processedQuestions(r) >= i && arbortest.Quiet(r) })
		}
		return callsOf(n.WaitLedgerAdvancing(sid, front, arbortest.Quiet), front)
	}
	every := run(1, 4, domain.Intercept{Cutpoint: "model", Mode: "fault", Every: 2})
	assert.Equal(t, []string{"live", "fault", "live", "fault", "live", "fault", "live"}, every)
	assert.Equal(t, every, run(99, 4, domain.Intercept{Cutpoint: "model", Mode: "fault", Every: 2}), "another seed, another replay: the same calls")
	assert.Equal(t, []string{"live", "live", "fault", "fault", "fault", "park"}, run(1, 3, domain.Intercept{Cutpoint: "model", Mode: "fault", After: 3}))
	assert.Equal(t, []string{"live", "live", "live", "fault", "live"}, run(1, 4, domain.Intercept{Cutpoint: "model", Mode: "fault", After: 3, Every: 2})[:5])
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, live["t1 q2"], "a faulted call never reached the model; its retry did")
}

// The fault schedule on a module method's cutpoint across turns, counted
// from the actor's own intercepted notes: after 2 faults the 2nd call and
// every one after; after 3 every 2 only the 4th of four.
func TestAModuleFaultScheduleCountsTheActorsCallsAcrossTurns(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(interceptedApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	run := func(row domain.Intercept, calls int) []string {
		t.Helper()
		res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay, Intercepts: []domain.Intercept{row}})
		require.NoError(t, err)
		var tally string
		var r usecase.ReadLedgerResult
		for i := 1; i <= calls; i++ {
			tally = n.Say(res.Session.ID, "tally", fmt.Sprintf("call %d", i), svc)
			r = n.WaitLedger(res.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == i })
		}
		return arbortest.Replies(r, tally)
	}
	failed := "failed unavailable.module: the module is unavailable"
	assert.Equal(t, []string{`tally {"value":11}`, failed, failed}, run(domain.Intercept{Cutpoint: "module:counter.add", Mode: "fault", After: 2}, 3))
	assert.Equal(t, []string{`tally {"value":11}`, `tally {"value":21}`, `tally {"value":31}`, failed}, run(domain.Intercept{Cutpoint: "module:counter.add", Mode: "fault", After: 3, Every: 2}, 4))
}

// processedQuestions is how many questions were taken.
func processedQuestions(r usecase.ReadLedgerResult) int {
	n := 0
	for _, e := range r.Entries {
		if e.Entry == "processed" && e.Kind == string(domain.KindUserMsg) {
			n++
		}
	}
	return n
}

// callsOf is what each of the actor's model calls did, in order: live (a
// reply), fault (its turn crashed), and park when the retries ran out.
func callsOf(r usecase.ReadLedgerResult, front string) []string {
	var out []string
	for _, e := range r.Entries {
		if e.FromAgent != front {
			continue
		}
		switch {
		case e.Entry == "outbox" && e.Kind == "reply":
			out = append(out, "live")
		case e.Kind == domain.LedgerEventTurnCrashed:
			var p domain.TurnCrashedPayload
			if json.Unmarshal(e.Payload, &p) == nil && p.Reason == domain.TurnEndCrash {
				out = append(out, "fault")
			}
		case e.Kind == domain.LedgerEventPark:
			out = append(out, "park")
		}
	}
	return out
}
