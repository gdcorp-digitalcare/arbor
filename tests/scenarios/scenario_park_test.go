package scenarios_test

import (
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// deskApp is one agent root a customer talks to.
const deskApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'You answer briefly.' }).wake('chat');

export default bundle({ app: 'desk', roots: [front], session: { exposed: [front] } });
`

// switchable is a scripted model that is out of reach (every call a
// transient failure: the endpoint does not answer) until it is switched on.
type switchable struct{ up atomic.Bool }

func (s *switchable) respond(model.Request) scripted.Reply {
	if !s.up.Load() {
		return scripted.Reply{Err: model.FromStatus(arbortest.ModelAPI, 503, nil, `upstream connect error or disconnect/reset before headers`)}
	}
	return scripted.Text("we open at nine")
}

// An actor whose model is unreachable is not crashed and not lost (§2.9):
// its turn ends with a retry wake and an error for the participants; when
// the model is back the wake answers the message that waited. When the
// model stays away past lifetime.retry_wakes, the park is final, a post to
// the parked actor is refused, and an operator's unpark returns it to
// service: the next message is answered.
func scnParkRetryAndUnpark(t *testing.T, boot booter) {
	m := &switchable{}
	n := boot(t, arbortest.WithResponder(m.respond))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(deskApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(24 * 60 * 60 * 1e9), OnCrash: domain.CrashRetry, MaxRetries: 3, RetryWakes: 1}}})
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	sid := n.OpenAs(cust, app, nil).Session.ID
	front := n.Say(sid, "front", "when do you open?", cust)

	// 1. the model is out: a retry wake, no crash, no park (the read is one
	// snapshot: the retry shows with the error the same commit sent)
	// this waited with the clock still, the crashes retried at once: a repeated crash waits its backoff (K-40)
	r := n.WaitLedgerAdvancing(sid, front, func(r usecase.ReadLedgerResult) bool {
		_, ok := r.Retries[front]
		return ok
	})
	retry := r.Retries[front]
	assert.Equal(t, 1, retry.Attempt, arbortest.Dump(r))
	assert.True(t, retry.DueAt.After(n.Clock.Now()), "the wake is due later")
	// an unreachable endpoint (transient) crashes the turn at most
	// lifetime.max_retries times before the wake is staged: no crash loop
	crashes := 0
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed {
			crashes++
		}
	}
	assert.LessOrEqual(t, crashes, 3, "bounded by max_retries: %s", arbortest.Dump(r))
	ag := arbortest.AgentOf(t, r, front)
	assert.Equal(t, domain.AgentRunning, ag.Status, "between attempts the actor is running, not parked")
	assert.True(t, arbortest.HasOutboxKind(r, front, "error"), "the participants hear an error: %s", arbortest.Dump(r))
	assert.Empty(t, arbortest.Replies(r, front))

	// 2. the model is back: the retry wake answers the message that waited
	m.up.Store(true)
	n.Clock.Set(retry.DueAt)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	assert.Equal(t, []string{"we open at nine"}, arbortest.Replies(r, front))
	assert.Empty(t, r.Retries, "no wake pending once answered")

	// 3. the model goes away for longer than retry_wakes allows
	m.up.Store(false)
	n.Say(sid, "front", "and on sunday?", cust)
	// these waited with the clock still, the crashes retried at once: a repeated crash waits its backoff (K-40)
	r = n.WaitLedgerAdvancing(sid, front, func(r usecase.ReadLedgerResult) bool { _, ok := r.Retries[front]; return ok })
	n.Clock.Set(r.Retries[front].DueAt)
	n.Kick()
	r = n.WaitLedgerAdvancing(sid, front, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, front).Status == domain.AgentParked
	})
	park, ok := r.Parks[front]
	require.True(t, ok, arbortest.Dump(r))
	assert.True(t, park.Final(), "the park is final: %+v", park)
	assert.True(t, park.RetryExhausted, "a provider park past retry_wakes: %+v", park)
	assert.Empty(t, r.Retries)

	// 4. an operator unparks it; the model is back; the next message is answered
	m.up.Store(true)
	_, err := arbortest.UnparkAs(n.Ctx, n.App, sid, usecase.UnparkAgentCmd{AgentID: front})
	require.NoError(t, err)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, front).Status == domain.AgentRunning
	})
	assert.Empty(t, r.Parks, "the park is lifted")
	_, err = arbortest.UnparkAs(n.Ctx, n.App, sid, usecase.UnparkAgentCmd{AgentID: front})
	assert.True(t, domain.HasCode(err, usecase.CodeNotParked), "a second unpark is refused: %v", err)
	n.Say(sid, "front", "and on sunday?", cust)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 2 })
	assert.Equal(t, []string{"we open at nine", "we open at nine"}, arbortest.Replies(r, front))
}
