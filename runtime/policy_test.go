package runtime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestDefaultPolicyLingerByTurnCount(t *testing.T) {
	cfg := domain.WakeConfig{Debounce: domain.Duration(300 * time.Millisecond), DebounceInitial: domain.Duration(10 * time.Millisecond), DebounceAfterTurns: 2}
	p := DefaultPolicy{}
	user := []domain.Message{{Kind: domain.KindUserMsg}}
	assert.Equal(t, 10*time.Millisecond, p.Linger(domain.Agent{TurnCount: 0}, cfg, user))
	assert.Equal(t, 10*time.Millisecond, p.Linger(domain.Agent{TurnCount: 2}, cfg, user))
	assert.Equal(t, 300*time.Millisecond, p.Linger(domain.Agent{TurnCount: 3}, cfg, user))
	assert.Equal(t, 10*time.Millisecond, p.Linger(domain.Agent{TurnCount: 0}, cfg, []domain.Message{{Kind: domain.KindBoot}}), "the boot is a fast first turn")
	// tasks 29a: events alone (no one waits on a reply) linger the debounce
	// in the first turns too, so a burst of them is one turn
	events := []domain.Message{{Kind: domain.KindClientEvent}, {Kind: domain.KindChildReport}}
	assert.Equal(t, 300*time.Millisecond, p.Linger(domain.Agent{TurnCount: 1}, cfg, events))
	assert.Equal(t, 300*time.Millisecond, p.Linger(domain.Agent{TurnCount: 1}, cfg, nil))
	assert.Equal(t, 10*time.Millisecond, p.Linger(domain.Agent{TurnCount: 1}, cfg, append(events, domain.Message{Kind: domain.KindUserMsg})), "a user message among them is answered fast")
}

func TestDefaultPolicyClaimsOnlyWithDueMessages(t *testing.T) {
	p := DefaultPolicy{}
	assert.False(t, p.ShouldClaim(domain.Agent{}, domain.DefaultWake(), nil, nil, time.Time{}))
	assert.True(t, p.ShouldClaim(domain.Agent{}, domain.DefaultWake(), []domain.Message{{Seq: 1}}, nil, time.Time{}))
}

// wake.on: only the listed kinds wake the agent; the rest queue and ride
// along. A boot, a terminate, or the agent's own timer always wakes.
func TestDefaultPolicyOnLimitsWhatWakes(t *testing.T) {
	p := DefaultPolicy{}
	cfg := domain.WakeConfig{On: []domain.MessageKind{domain.KindWiretap}}
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{{Kind: domain.KindUserMsg, DeliverAt: at}}, nil, at), "a user message alone does not wake an observer")
	tap := domain.Message{Kind: "reply", FromAgent: "src", DeliverAt: at, Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundOutbox}}
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{{Kind: domain.KindUserMsg, DeliverAt: at}, tap}, nil, at),
		"a listener's delivery (the entry itself) is a tap as On reads it: it wakes, and the queued message rides along")
	report := domain.Message{Kind: domain.KindChildReport, FromAgent: "kid", DeliverAt: at, Via: &domain.Delivery{Made: domain.MadeBySpawn}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{report}, nil, at), "a child's report is no tap")
	fact := domain.Message{Kind: domain.LedgerEventParticipantJoined, DeliverAt: at, Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent}}
	onClient := domain.WakeConfig{On: []domain.MessageKind{domain.KindClientEvent}}
	assert.True(t, p.ShouldClaim(domain.Agent{}, onClient, []domain.Message{fact}, nil, at), "a session fact is a client_event as On reads it")
	for _, k := range []domain.MessageKind{domain.KindBoot, domain.KindTerminate, domain.KindWake} {
		assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{{Kind: k, DeliverAt: at}}, nil, at), string(k)+" always wakes")
	}
}

// wake.batch: ten messages or ten seconds, whichever comes first.
func TestDefaultPolicyBatchByCountOrAge(t *testing.T) {
	p := DefaultPolicy{}
	cfg := domain.WakeConfig{Batch: &domain.WakeBatch{Count: 3, Within: domain.Duration(10 * time.Second)}}
	t0 := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0), "one message, fresh: hold")
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0.Add(9*time.Second)), "still young")
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0.Add(10*time.Second)), "old enough: the age wins")
	three := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}, {Kind: domain.KindWiretap, DeliverAt: t0.Add(time.Second)}, {Kind: domain.KindWiretap, DeliverAt: t0.Add(2 * time.Second)}}
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, three, nil, t0.Add(2*time.Second)), "three messages: the count wins")
	assert.Equal(t, t0.Add(10*time.Second), BatchDeadline(cfg, three), "the hold ends when the oldest has waited Within")
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{{Kind: domain.KindTerminate, DeliverAt: t0}}, nil, t0), "a terminate never waits for a batch")
	countOnly := domain.WakeConfig{Batch: &domain.WakeBatch{Count: 2}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, countOnly, one, nil, t0.Add(time.Hour)), "no age set: only the count releases it")
	assert.True(t, BatchDeadline(countOnly, one).IsZero())
	// with wake.on, a batch holding no waking kind never passes on age: no deadline to hold for
	onUser := domain.WakeConfig{On: []domain.MessageKind{domain.KindUserMsg}, Batch: cfg.Batch}
	assert.False(t, p.ShouldClaim(domain.Agent{}, onUser, one, nil, t0.Add(time.Hour)), "a tap alone does not wake an agent on user_msg")
	assert.True(t, BatchDeadline(onUser, one).IsZero(), "so it has no batch deadline")
	mixed := append([]domain.Message{{Kind: domain.KindUserMsg, DeliverAt: t0.Add(time.Second)}}, one...)
	assert.Equal(t, t0.Add(10*time.Second), BatchDeadline(onUser, mixed), "a waking kind in the batch: the oldest ages it, as in predicatesPass")
}

// A parked agent (status parked) is not claimable: no message claims it, not a
// user message, a child event, a wake, nor its own timer, until a terminate
// is due, which claims it to close (model.md §7.2).
func TestDefaultPolicyNeverClaimsAParkedAgentButToClose(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	a := domain.Agent{Status: domain.AgentParked, State: json.RawMessage(`{"n":0}`)}
	for _, k := range []domain.MessageKind{domain.KindUserMsg, domain.KindChildEvent, domain.KindChildReport, domain.KindWake, domain.KindBoot} {
		assert.False(t, p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{{Kind: k, DeliverAt: t0}}, nil, t0), string(k)+" does not claim a parked agent")
	}
	assert.True(t, p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{{Kind: domain.KindUserMsg, DeliverAt: t0}, {Kind: domain.KindTerminate, DeliverAt: t0}}, nil, t0), "a terminate claims it, with the rest riding along")
}

// A closing actor claims without the linger: the kernel's terminate made it
// closing in the terminate's own write, and its inbox takes nothing more
// (an insert to it is refused, ErrAgentClosing), so a debounce would only
// delay its close (a cascaded close of 100 children waited 300 ms on
// every store). A running actor's own terminate (a send to itself, which
// leaves it running) keeps the debounce: a message in that window is still
// read by its closing receive.
func TestDefaultPolicyAClosingActorLingersNotAtAll(t *testing.T) {
	cfg := domain.WakeConfig{Debounce: domain.Duration(300 * time.Millisecond), DebounceAfterTurns: 1}
	p := DefaultPolicy{}
	terminate := []domain.Message{{Kind: domain.KindTerminate}}
	assert.Equal(t, time.Duration(0), p.Linger(domain.Agent{Status: domain.AgentClosing, TurnCount: 5}, cfg, terminate))
	assert.Equal(t, time.Duration(0), p.Linger(domain.Agent{Status: domain.AgentClosing, TurnCount: 5}, cfg, nil), "whatever is due")
	assert.Equal(t, 300*time.Millisecond, p.Linger(domain.Agent{Status: domain.AgentRunning, TurnCount: 5}, cfg, terminate), "a running actor's own terminate keeps the debounce")
	assert.Equal(t, 300*time.Millisecond, p.Linger(domain.Agent{Status: domain.AgentParked, TurnCount: 5}, cfg, terminate), "so does a parked one's")
}
