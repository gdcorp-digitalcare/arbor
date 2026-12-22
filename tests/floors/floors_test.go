package floors_test

import (
	"bufio"
	"context"
	"net/http"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The floors (docs/2026-10-04-design-access.md, "Three floors"): whatever a bundle's
// code does, a ledger is private, an emit addressed to one participant
// reaches no other, and a route nobody was granted is closed. Each secret
// below is a marker only one kind of row carries.
const floorsAppTS = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';

const table = agent('table', { instructions: 'definition-marker: you narrate.' })
  .wake('chat')
  .participants(['gm', 'player'])
  .tool({
    name: 'note',
    description: 'Note something behind the screen.',
    params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    handler: (args, ctx) => {
      ctx.event('floors.secret', { text: 'none-marker' });
      return { ok: true };
    },
  });

const whisperer = actor('whisperer', {
  async receive(ctx, batch) {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      ctx.state.secret = 'state-marker';
      await ctx.call('lookup', async () => ({ found: 'recorded-marker' }));
      ctx.emit('reply', { text: 'heard by all' });
      for (const p of ctx.participants) ctx.emit('whisper', { text: 'whisper-for-' + p.id }, { for: p.id });
    }
  },
}).wake('chat').participants(['player']);

export default bundle({
  app: 'floors',
  roots: [table, whisperer],
  session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [table, whisperer] },
});
`

// floorMarkers are what no participant's read may carry, by what carries
// them: a step (a tool call's arguments, a recorded call's result), an
// entry for no one, an actor's state, the pinned definition, and the
// whisper to the other player (added once the seats are known).
var floorMarkers = map[string]string{
	"tool-arg-marker":   "a step (a tool call's arguments)",
	"recorded-marker":   "a recorded entry (a recorded call's result)",
	"none-marker":       "an entry for no one",
	"state-marker":      "an actor's state",
	"definition-marker": "the pinned definition",
}

// A participant's every readable route, enumerated from the route table:
// none returns a step, a recorded entry, another participant's whisper, an
// entry for no one, an actor's state or a definition. The routes she may
// read are pinned: a new one must be added here, and pass.
func TestTheFloorsHoldOnEveryRouteAParticipantReads(t *testing.T) {
	n := arbortest.New(t,
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "note") {
				return scripted.Text("the table answers")
			}
			return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{"text": "tool-arg-marker"}})
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(floorsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 2_000_000}, Caps: []domain.Cap{{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1000, Action: domain.CapNotify}}}}}})
	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	sid := n.Open(app, nil).Session.ID
	var seats []string
	for _, p := range []arbortest.Caller{ana, bo} {
		seat, err := arbortest.CallAs(p.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
		seats = append(seats, seat.ID)
	}
	markers := map[string]string{"whisper-for-" + seats[1]: "another participant's whisper"}
	for m, what := range floorMarkers {
		markers[m] = what
	}
	table := n.Say(sid, "table", "hello table", ana)
	whisperer := n.Say(sid, "whisperer", "hello whisperer", ana)
	op := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		return strings.Contains(text, "whisper-for-"+seats[1]) && strings.Contains(text, "the table answers")
	})

	// The operator's ledger holds every marker: the test is about something.
	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/ledger?limit=1000", n.Identity("ops", domain.AudienceEmployee).Token)
	require.Equal(t, http.StatusOK, code, body)
	for m, what := range markers {
		if m == "definition-marker" || m == "state-marker" {
			continue // the session row's and the agent row's, not the ledger's
		}
		assert.Contains(t, body, m, "the operator reads %s", what)
	}
	require.NotEmpty(t, op.Steps)
	// Spend is the operator's (live RPG third run N9): the operator's
	// session read carries every spend field, so their absence below is
	// about something.
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid, n.Identity("ops", domain.AudienceEmployee).Token)
	require.Equal(t, http.StatusOK, code, body)
	for _, f := range spendFields {
		if f == `"cap_micros"` || f == `"spent_micros"` {
			continue // the costs read's and a child report's, not the session read's
		}
		assert.Contains(t, body, f, "the operator's session read carries %s", f)
	}
	// and ana reads her own whisper on the outbox: the floor is not a wall
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "whisper-for-"+seats[0])
	assert.Contains(t, body, "the table answers")

	subst := map[string][]string{
		"{id}": {sid}, "{agent}": {table, whisperer}, "{name}": {"table", "whisperer"}, "{ref}": {"any"}, "{trace_id}": {"0123"},
		"{pid}": {seats[0]}, "{app}": {app}, "{module}": {"memory"}, "{rest...}": {"session/notes"}, "{version}": {"1"},
		"{revision}": {"1"}, "{label}": {"latest"}, "{key}": {"x"}, "{subject}": {"ana"}, "{view}": {"x"},
		"{call_id}": {"c"}, "{tag}": {"x"}, "{mid}": {"nomessage"},
	}
	readable := map[string]bool{}
	for _, rt := range httpapi.Routes() {
		if rt.Method != http.MethodGet {
			continue
		}
		for _, path := range expand(rt.Pattern, subst) {
			for _, query := range []string{"", "?follow=true", "?mine=true", "?session=" + sid} {
				code, body := readFor(t, n, path+query, ana.Token)
				if code == http.StatusOK {
					readable[rt.Name] = true
				}
				for m, what := range markers {
					assert.NotContains(t, body, m, "%s %s%s returns %s to a participant", rt.Name, path, query, what)
				}
				for _, f := range spendFields {
					assert.NotContains(t, body, f, "%s %s%s returns spend (%s) to a participant", rt.Name, path, query, f)
				}
			}
		}
	}
	var names []string
	for name := range readable {
		names = append(names, name)
	}
	sort.Strings(names)
	assert.Equal(t, []string{"calls.list", "capabilities.get", "connections.declared", "connections.list", "events.tail", "me.get", "outbox.read", "participants.list", "registry.ping", "roots.get", "roots.tail", "sessions.find", "sessions.get", "view.session.actor", "view.session.overview", "view.session.topology"}, names,
		"the routes a participant reads (the floors hold on each)")
}

// spendFields are the keys of what was spent and what may be (live RPG
// third run N9): the meters, the caps, the budget and the counters. Spend
// is the operator's: only a ledger reader (domain.Caller.ReadsLedger)
// reads them.
var spendFields = []string{`"meter"`, `"subtree"`, `"caps"`, `"spent_micros"`, `"budget_micros"`, `"cap_micros"`,
	`"cost_micros"`, `"model_calls"`, `"tokens_in"`, `"tokens_out"`}

// expand is pattern with every path parameter replaced by each of its
// values.
func expand(pattern string, subst map[string][]string) []string {
	out := []string{pattern}
	for k, vs := range subst {
		var next []string
		for _, p := range out {
			if !strings.Contains(p, k) {
				next = append(next, p)
				continue
			}
			for _, v := range vs {
				next = append(next, strings.ReplaceAll(p, k, v))
			}
		}
		out = next
	}
	return out
}

// readFor GETs path as token: a JSON body whole, an SSE stream for what it
// sends in a moment.
func readFor(t *testing.T, n *arbortest.Node, path, token string) (int, string) {
	t.Helper()
	// Ten seconds is a hang guard, not a budget: a loaded machine made a
	// capability sheet take longer than the 700 ms this once allowed (CI,
	// 2026-11-09), and a read's status is what the matrix judges.
	ctx, cancel := context.WithTimeout(n.Ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	if err != nil {
		return 0, ""
	}
	defer res.Body.Close()
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		// a stream's body never ends: the status is the answer
		return res.StatusCode, ""
	}
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		b.WriteString(sc.Text())
		b.WriteByte('\n')
	}
	return res.StatusCode, b.String()
}

// A ledger is private (docs/core-model.md, the floors): admin:read covers
// the catalog, the nodes and the views, not the journal, so a caller who
// holds it without sessions:read_all reads no session's ledger, whether
// through the archive file (the ledger whole) or a compare (two ledgers'
// steps side by side). With sessions:read_all as well, both answer.
func TestAdminReadAloneReadsNoLedger(t *testing.T) {
	n := arbortest.New(t,
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "note") {
				return scripted.Text("the table answers")
			}
			return scripted.Calls(scripted.Call{Name: "note", Args: map[string]any{"text": "tool-arg-marker"}})
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(floorsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})
	ana := n.Identity("ana", "player")
	var sids []string
	for range 2 {
		sid := n.Open(app, nil).Session.ID
		_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
		n.Say(sid, "table", "hello table", ana)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return strings.Contains(arbortest.Dump(r), "the table answers") })
		sids = append(sids, sid)
	}
	archive := "/v1/admin/sessions/" + sids[0] + "/archive"
	compare := "/v1/admin/sessions/" + sids[0] + "/compare?with=" + sids[1]

	auditor := n.Identity("audrey", "auditor", domain.ScopeAdminRead)
	for _, path := range []string{archive, compare} {
		code, body := arbortest.HTTPGet(t, n, path, auditor.Token)
		assert.Equal(t, http.StatusForbidden, code, "admin:read alone at %s: %s", path, body)
		assert.NotContains(t, body, "tool-arg-marker")
	}

	reader := n.Identity("rita", "auditor", domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	code, body := arbortest.HTTPGet(t, n, archive, reader.Token)
	assert.Equal(t, http.StatusOK, code, body)
	code, body = arbortest.HTTPGet(t, n, compare, reader.Token)
	assert.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "tool-arg-marker", "the ledger reader's compare carries the steps")
}
