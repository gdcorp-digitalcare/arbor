package arbor_test

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ctx.withdraw (docs/scripting.md "Timers and withdrawal"): a send to
// oneself returns a handle, and a later step (or the same one) takes the
// message back while it is pending; a handle already received, or unknown,
// withdraws nothing and says so. Seed 24 is the debounce and the recurring
// tick; withdrawApp's probe and its agent are the edges.

const sdkWithdrawApp = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';

const probe = actor('probe', { state: { h: '', pings: 0 } })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      const text = isMessage(m, 'user_msg') ? m.body.text : '';
      if (text === 'set') {
        ctx.state.h = ctx.send(ctx.self, 'ping', {}, { in: '1s' });
        ctx.emit('reply', { text: 'set' });
      } else if (text === 'set and take back') {
        const h = ctx.send(ctx.self, 'ping', {}, { in: '1s' });
        ctx.emit('reply', { text: 'same step: ' + ctx.withdraw(h).withdrawn });
      } else if (text === 'withdraw') {
        ctx.emit('reply', { text: 'withdrawn: ' + ctx.withdraw(ctx.state.h).withdrawn });
      } else if (text === 'unknown') {
        ctx.emit('reply', { text: 'unknown: ' + ctx.withdraw('no-such-message').withdrawn });
      } else if (m.type === 'ping') {
        ctx.state.pings += 1;
        ctx.emit('reply', { text: 'ping ' + ctx.state.pings });
      }
    }
  });

const minder = agent('minder').wake('chat').hooks({
  beforeTurn: (ctx) => {
    const last = ctx.messages[ctx.messages.length - 1];
    const text = last?.kind === 'user_msg' ? last.payload.text : '';
    if (text === 'arm') {
      const h = ctx.wake({ in: '1h', kind: 'nudge' });
      ctx.setState({ h });
      return ctx.answer('armed');
    }
    if (text === 'disarm') return ctx.answer('disarmed: ' + ctx.withdraw(String(ctx.agent.state['h'] ?? '')).withdrawn);
    return ctx.answer('nudged');
  },
});

export default bundle({ app: 'sdkwithdraw', roots: [probe, minder], session: { exposed: [probe, minder] } });
`

func withdrawNode(t *testing.T, src fstest.MapFS, dir string, opts ...arbortest.Option) (*arbortest.Node, string, map[string]string) {
	n := arbortest.New(t, opts...)
	var app string
	if dir != "" {
		app = n.PublishDir(dir)
	} else {
		app = n.Publish(src)
	}
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ses := n.Open(app, nil)
	return n, ses.Session.ID, ses.Roots
}

// tell says text to root and waits for its replies to number want; the
// last is returned.
func tell(t *testing.T, n *arbortest.Node, sid, root, text string, want int) string {
	t.Helper()
	id := n.Say(sid, root, text, arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, id)) >= want && stepped(r, id) })
	rs := arbortest.Replies(r, id)
	return rs[len(rs)-1]
}

// stepped says root's newest step ended its turn: its reply's step is
// through (a session with a timer of its own kind is never Quiet, which
// counts only wakes as timers).
func stepped(r usecase.ReadLedgerResult, root string) bool {
	for i := len(r.Entries) - 1; i >= 0; i-- {
		if e := r.Entries[i]; e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == root {
			return e.Step.Final
		}
	}
	return false
}

// rowsOf counts root's withdrawn rows and its wakes to itself of kind.
func rowsOf(n *arbortest.Node, sid, root, kind string) (sent, withdrawn, consumed int) {
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return stepped(r, root) })
	for _, e := range r.Entries {
		if e.FromAgent != root || e.ToAgent != root || e.Kind != kind {
			continue
		}
		switch e.Entry {
		case "message":
			sent++
		case domain.EntryWithdrawn:
			withdrawn++
		case "processed":
			consumed++
		}
	}
	return
}

func TestADebounceActsOnceForThreeMessages(t *testing.T) {
	n, sid, roots := withdrawNode(t, nil, "examples/seed/24-debounce")
	desk := roots["desk"]
	for i, text := range []string{"I want", "a book", "about bees"} {
		n.Say(sid, "desk", text, arbortest.ServiceCaller)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { // each its own step: it withdraws the last wake and sets its own
			n := 0
			for _, e := range r.Entries {
				if e.Entry == "processed" && e.ToAgent == desk && e.Kind == string(domain.KindUserMsg) {
					n++
				}
			}
			return n == i+1 && stepped(r, desk)
		})
		n.Clock.Advance(2 * time.Second)
	}
	n.Clock.Advance(10 * time.Second)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	assert.Equal(t, "Got 3 messages: I want / a book / about bees", arbortest.Replies(r, desk)[0])
	sent, withdrawn, consumed := rowsOf(n, sid, desk, "settled")
	assert.Equal(t, 3, sent, "a wake per message")
	assert.Equal(t, 2, withdrawn, "the two earlier wakes withdrawn, each by the step that set the next")
	assert.Equal(t, 1, consumed, "and only the last delivered")
	n.Clock.Advance(time.Hour)
	due, err := n.App.Stores.Coord.PeekDue(n.Ctx, desk, n.Clock.Now())
	require.NoError(t, err)
	assert.Empty(t, due, "nothing left to come due")
	assert.Len(t, arbortest.Replies(n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return stepped(r, desk) }), desk), 1, "one action")
}

func TestARecurringTickStopsWhenItsNextIsWithdrawn(t *testing.T) {
	n, sid, roots := withdrawNode(t, nil, "examples/seed/24-debounce")
	ticker := roots["ticker"]
	assert.Equal(t, "ticking every minute", tell(t, n, sid, "ticker", "start", 1))
	for i := 2; i <= 3; i++ {
		n.Clock.Advance(time.Minute)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			return len(arbortest.Replies(r, ticker)) == i && stepped(r, ticker)
		})
	}
	assert.Equal(t, "stopped after 2 ticks", tell(t, n, sid, "ticker", "stop", 4))
	sent, withdrawn, consumed := rowsOf(n, sid, ticker, "tick")
	assert.Equal(t, []int{3, 1, 2}, []int{sent, withdrawn, consumed}, "two ticks delivered, the third withdrawn")
	n.Clock.Advance(10 * time.Minute)
	due, err := n.App.Stores.Coord.PeekDue(n.Ctx, ticker, n.Clock.Now())
	require.NoError(t, err)
	assert.Empty(t, due, "no tick comes again")
	assert.Equal(t, "not ticking", tell(t, n, sid, "ticker", "stop", 5))
}

func TestWithdrawingAReceivedOrUnknownHandleIsNothing(t *testing.T) {
	n, sid, roots := withdrawNode(t, fstest.MapFS{"app.ts": {Data: []byte(sdkWithdrawApp)}}, "")
	probe := roots["probe"]
	tell(t, n, sid, "probe", "set", 1)
	n.Clock.Advance(time.Second)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, probe)) == 2 })
	assert.Equal(t, "withdrawn: false", tell(t, n, sid, "probe", "withdraw", 3), "the ping was received")
	assert.Equal(t, "unknown: false", tell(t, n, sid, "probe", "unknown", 4))
	_, withdrawn, _ := rowsOf(n, sid, probe, "ping")
	assert.Zero(t, withdrawn, "nothing reached the kernel")
}

func TestWithdrawingInTheSameStepUnsendsIt(t *testing.T) {
	n, sid, roots := withdrawNode(t, fstest.MapFS{"app.ts": {Data: []byte(sdkWithdrawApp)}}, "")
	probe := roots["probe"]
	assert.Equal(t, "same step: true", tell(t, n, sid, "probe", "set and take back", 1))
	sent, _, _ := rowsOf(n, sid, probe, "ping")
	assert.Zero(t, sent, "never sent")
	tell(t, n, sid, "probe", "set", 2)
	assert.Equal(t, "withdrawn: true", tell(t, n, sid, "probe", "withdraw", 3), "a pending one is taken back")
	n.Clock.Advance(time.Minute)
	due, err := n.App.Stores.Coord.PeekDue(n.Ctx, probe, n.Clock.Now())
	require.NoError(t, err)
	assert.Empty(t, due)
}

func TestAnAgentsHookWithdrawsItsWake(t *testing.T) {
	n, sid, roots := withdrawNode(t, fstest.MapFS{"app.ts": {Data: []byte(sdkWithdrawApp)}}, "")
	minder := roots["minder"]
	assert.Equal(t, "armed", tell(t, n, sid, "minder", "arm", 1))
	assert.Equal(t, "disarmed: true", tell(t, n, sid, "minder", "disarm", 2))
	sent, withdrawn, _ := rowsOf(n, sid, minder, "nudge")
	assert.Equal(t, []int{1, 1}, []int{sent, withdrawn})
	assert.Equal(t, "disarmed: false", tell(t, n, sid, "minder", "disarm", 3), "a second time: nothing")
}
