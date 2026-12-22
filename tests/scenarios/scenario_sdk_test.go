package scenarios_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/usecase"
)

// sdkApp exercises what the seeds do not (docs/2026-10-04-design-kernel.md 1e): a
// recorded call that throws, caught and uncaught; ctx.send with `at` (a
// timer); ctx.subscribe to a name that is not an address it holds; a
// projection returned and read; ctx.memory (ctx.use('memory')) with
// repeated call ids, in a turn and across a crash.
const sdkApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: { mood: 'calm', timers: 0 } }).wake('chat').participants(['gm', 'player']).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (m.type === 'ring') {
      ctx.state.timers += 1;
      ctx.emit('reply', { text: 'rang ' + JSON.stringify(m.body) });
      continue;
    }
    if (!isMessage(m, 'user_msg')) continue;
    const [verb, arg = ''] = m.body.text.split(' ');
    switch (verb) {
      case 'throw-caught':
        try {
          await ctx.call('fragile', () => { throw new Error('the index is not loaded'); });
          ctx.emit('reply', { text: 'not reached' });
        } catch (e) {
          ctx.emit('reply', { text: 'caught ' + String(e) });
        }
        break;
      case 'throw-uncaught': {
        // fails until a note (a resource: it outlives the crash) says the
        // index is loaded: the first attempt crashes the turn, the retry
        // runs the call again
        const v = await ctx.call('loader', async () => {
          if ((await ctx.memory.read('loaded')) === undefined) {
            await ctx.memory.write('loaded', 'yes', { id: 'loader-mark' });
            throw new Error('not yet');
          }
          return 'loaded';
        });
        ctx.emit('reply', { text: 'uncaught then ' + v });
        break;
      }
      case 'timer':
        ctx.send(ctx.self, 'ring', { n: 1 }, { at: arg });
        ctx.emit('reply', { text: 'timer set' });
        break;
      case 'subscribe-definition': {
        // a definition's name is not an address; a definition source is
        // the supervisor's (@session), not this actor's
        const tried: string[] = [];
        for (const source of ['helper', { definition: 'desk' }, { session: true }] as const) {
          try {
            ctx.subscribe(source, ['reply']);
            tried.push('subscribed');
          } catch (e) {
            tried.push('refused ' + String(e));
          }
        }
        ctx.emit('reply', { text: tried.join(' | ') });
        break;
      }
      case 'mood':
        ctx.state.mood = arg;
        ctx.emit('reply', { text: 'mood ' + arg });
        return { mood: arg, shown: true };
      case 'memory': {
        const a = await ctx.memory.write('plan', 'first', { id: 'w1' });
        const b = await ctx.memory.write('plan', 'second', { id: 'w1' });
        const c = await ctx.memory.write('plan', 'third', { id: 'w2' });
        const listed = (await ctx.memory.list()).map((n) => n.key + '=' + n.text);
        const d1 = await ctx.memory.delete('plan', { id: 'd1' });
        const d2 = await ctx.memory.delete('plan', { id: 'd1' });
        const gone = await ctx.memory.read('plan');
        ctx.emit('reply', { text: JSON.stringify({ a: a.written, b: b.written, c: c.written, listed, d1: d1.deleted, d2: d2.deleted, gone: gone === undefined }) });
        break;
      }
      case 'memory-crash': {
        // the write runs in a recorded call that throws after it once: the
        // retry writes again under the same call id, which writes nothing
        const v = await ctx.call('save', async () => {
          const had = await ctx.memory.read('draft');
          const w = await ctx.memory.write('draft', 'v' + String(Math.random()).slice(2, 8));
          if (!had) throw new Error('crash after the write');
          return { written: w.written };
        });
        ctx.emit('reply', { text: 'saved ' + JSON.stringify(v) + ' ' + (await ctx.memory.text('draft')) });
        break;
      }
    }
  }
});

const helper = actor('helper', { state: {} }).receive(async () => {});

export default bundle({
  app: 'sdkcheck', roots: [desk], session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [desk] },
  uses: { memory: {} },
});
`

// The SDK and the script host on a real node (§3.4, §8; docs/kernel-design
// .md 1e), each behavior in a turn of its own.
func scnSDKBehaviors(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(sdkApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})
	sid := n.Open(app, nil).Session.ID
	svc := arbortest.Caller{Identity: arbortest.Service}
	say := func(text string, replies int) usecase.ReadLedgerResult {
		t.Helper()
		desk := n.Say(sid, "desk", text, svc)
		return n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) >= replies })
	}
	last := func(r usecase.ReadLedgerResult) string {
		for _, a := range r.Agents {
			if a.ParentID == "" {
				rs := arbortest.Replies(r, a.ID)
				return rs[len(rs)-1]
			}
		}
		return ""
	}
	recordedNamed := func(r usecase.ReadLedgerResult, name string) int {
		c := 0
		for _, st := range r.Steps {
			var items []map[string]any
			_ = json.Unmarshal(st.Entries, &items)
			for _, it := range items {
				if it["role"] == "call" && it["name"] == name {
					c++
				}
			}
		}
		return c
	}

	// a recorded call that throws, caught: the handler sees the error,
	// nothing is recorded, nothing crashed
	r := say("throw-caught", 1)
	assert.Contains(t, last(r), "caught Error: the index is not loaded")
	assert.Zero(t, recordedNamed(r, "fragile"), "a call that threw records nothing")
	assert.Zero(t, countCrashes(r))

	// uncaught: the turn crashes, the retry runs the call again (it was
	// never recorded) and goes on
	r = say("throw-uncaught", 2)
	assert.Equal(t, "uncaught then loaded", last(r), arbortest.Dump(r))
	assert.Equal(t, 1, countCrashes(r), "one crash, then the retry")
	assert.Equal(t, 1, recordedNamed(r, "loader"), "recorded once, by the retry")

	// ctx.send with at: a timer to itself, delivered when the clock gets there
	due := n.Clock.Now().Add(10 * time.Minute)
	r = say("timer "+due.Format(time.RFC3339), 3)
	assert.Equal(t, "timer set", last(r))
	n.Clock.Advance(9 * time.Minute)
	n.Kick()
	r = n.Ledger(sid)
	assert.Equal(t, "timer set", last(r), "not before its time")
	n.Clock.Set(due)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return strings.HasPrefix(last(r), "rang") })
	assert.Equal(t, `rang {"n":1}`, last(r))

	// subscribing to a definition's name, not an address it holds, is
	// refused; so are a definition and a session source, which only a holder
	// of @session binds (script/actor_test.go makes them for one)
	r = say("subscribe-definition", 5)
	tried := strings.Split(last(r), " | ")
	require.Len(t, tried, 3, last(r))
	assert.Contains(t, tried[0], "refused", "a definition's name is not an address an actor holds: %s", tried[0])
	assert.Contains(t, tried[1], domain.CodeNotAddressable, "a definition source needs @session: %s", tried[1])
	assert.Contains(t, tried[2], domain.CodeNotAddressable, "a session source needs @session: %s", tried[2])

	// a projection returned is stored with the step and read without the state
	r = say("mood stormy", 6)
	var desk domain.Agent
	for _, a := range r.Agents {
		if a.ParentID == "" {
			desk = a
		}
	}
	assert.JSONEq(t, `{"mood":"stormy","shown":true}`, string(desk.Projection))
	ana := n.Identity("ana", "player")
	_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)
	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid, ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"stormy"`, "a participant reads the projection")
	assert.NotContains(t, body, `"timers"`, "never the state")

	// ctx.memory with repeated call ids: one write per id, one delete per id
	r = say("memory", 7)
	// a repeated id answers what its first call answered (written, deleted)
	// and does nothing again: the second write under w1 did not land
	assert.JSONEq(t, `{"a":true,"b":true,"c":true,"listed":["loaded=yes","plan=third"],"d1":true,"d2":true,"gone":true}`, last(r))

	// across a crash: the retry's write under the same call id writes nothing
	r = say("memory-crash", 8)
	assert.Equal(t, 2, countCrashes(r), arbortest.Dump(r))
	assert.True(t, strings.HasPrefix(last(r), `saved {"written":true} v`), last(r))
	notes, err := n.App.Memory.List(n.Ctx, memory.Viewer{App: app, Session: sid, Operator: true, By: "operator:ops"}, memory.Decl{}, "", "")
	require.NoError(t, err)
	var draft *memory.Note
	for i := range notes {
		if notes[i].Key == "draft" {
			draft = &notes[i]
		}
	}
	require.NotNil(t, draft)
	assert.Equal(t, int64(1), draft.Version, "the retry's write under the same call id wrote nothing again")
	assert.Equal(t, "saved {\"written\":true} "+draft.Text, last(r), "the note is the first attempt's")
}

func countCrashes(r usecase.ReadLedgerResult) int {
	c := 0
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed {
			c++
		}
	}
	return c
}
