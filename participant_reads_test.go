package arbor_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// A table where the narrator keeps secrets: a note among the narrators, a
// roll it records as its own event, lore only the gm may read, a handout
// every participant may read, and a roll it asks one player for by name.
const secretsAppTS = `import { agent, bundle, clientTool } from '@arbor/sdk';

const table = agent('table', { instructions: 'You narrate.' })
  .wake('chat')
  .participants(['gm', 'player'])
  .artifacts(['lore', 'handout'], { write: ['lore', 'handout'] })
  .tool({
    name: 'roll',
    description: 'Roll dice behind the screen.',
    params: { type: 'object', properties: { dice: { type: 'string' } }, required: ['dice'] },
    handler: (args, ctx) => {
      ctx.event('secrets.roll', { dice: String(args['dice'] ?? ''), total: 17, secret: true });
      return { total: 17 };
    },
  })
  .tool(clientTool({
    name: 'player_roll',
    description: 'Ask a player, by name, to roll.',
    params: { type: 'object', properties: { for: { type: 'string' }, stat: { type: 'string' } }, required: ['for', 'stat'] },
    to: { arg: 'for' },
    timeout: '10m',
  }));

export default bundle({
  app: 'secrets',
  roots: [table],
  session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [table] },
  uses: {
    artifacts: { kinds: { lore: {}, handout: {} } },
    memory: { groups: { narrator: [table] }, notes: { secrets: { among: 'narrator' } } },
  },
});
`

// What a participant reads (docs/2026-10-04-design-access.md §4 "Decided" 1): the
// outbox, never the ledger. A player at the table, reading the session in
// process or over HTTP (even in a deployment that grants
// its players admin:read without sessions:read_all), or tailing the table,
// gets the posts, the agent's voice and the session's participant facts;
// the ledger read refuses her, so never a step (the model's output, tool
// calls and their arguments and results), the narrators' note, the secret
// roll's event, lore only the gm reads, or the arguments of a roll asked of
// another player. The player asked reads that call whole; an operator
// reads everything.
func TestAParticipantReadsTheOutboxNotTheLedger(t *testing.T) {
	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.AudienceScopes = map[domain.Audience][]string{
				"player": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeAdminRead},
			}
		}),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "roll") {
				return scripted.Text("")
			}
			return scripted.Reply{Text: "The duke smiles; behind the screen, dice rattle.", Calls: []scripted.Call{
				{Name: "remember", Args: map[string]any{"key": "secrets", "text": "the duke is a vampire"}},
				{Name: "roll", Args: map[string]any{"dice": "1d20+3"}},
				{Name: "artifact_write", Args: map[string]any{"kind": "lore", "name": "duke", "content": "a vampire since 1312"}},
				{Name: "artifact_write", Args: map[string]any{"kind": "handout", "name": "map", "content": "a map of the vale"}},
				{Name: "player_roll", Args: map[string]any{"for": "Bo", "stat": "stealth"}},
			}}
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(secretsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})

	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	ses := n.Open(app, nil)
	sid := ses.Session.ID
	for _, p := range []struct {
		who  arbortest.Caller
		name string
	}{{ana, "Ana"}, {bo, "Bo"}} {
		_, err := arbortest.CallAs(p.who.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: p.name})
		require.NoError(t, err)
	}
	table := n.Say(sid, "table", "we enter the duke's hall", ana)
	op := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting {
				return true
			}
		}
		return false
	})

	// The operator's read holds everything the player must not see: the
	// test is about something.
	kinds := ledgerKinds(op.Entries)
	for _, k := range []string{"step", "event:secrets.roll", "event:artifact_written:lore", "event:artifact_written:handout", "outbox:call_waiting", "event:participant_joined"} {
		assert.Contains(t, kinds, k, "the operator reads %s", k)
	}
	require.NotEmpty(t, op.Steps)
	requested := false // the loop's note of the request, on its step (docs/2026-10-04-design-agent.md decision 3)
	for _, st := range op.Steps {
		requested = requested || len(domain.NotesOf(st, domain.LoopNoteType(domain.LedgerEventCallRequested))) > 0
	}
	assert.True(t, requested, "the operator reads the loop's note of the call request")

	// The ledger is not hers, in process or over HTTP.
	_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.ReadLedger.Coord, sid, "", n.App.ReadLedger.Do, usecase.ReadLedgerQuery{Limit: 1000})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "in process: %v", err)
	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/ledger?limit=1000", ana.Token)
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/ledger?follow=true", ana.Token)
	assert.Equal(t, http.StatusForbidden, code, body)

	// The outbox, in process: what an in-process feed gets as her.
	assertOutboxOnly(t, "in process", n.Outbox(sid, ana), table)

	// Over HTTP, one read from the first entry.
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox?limit=1000", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	var wire struct {
		Entries []struct {
			Pos     int64           `json:"pos"`
			Entry   string          `json:"entry"`
			Agent   string          `json:"agent"`
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
			For     string          `json:"for"`
		} `json:"entries"`
		Next struct {
			After int64 `json:"after"`
		} `json:"next"`
		More bool `json:"more"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &wire))
	entries := make([]domain.OutsideEntry, 0, len(wire.Entries))
	for _, e := range wire.Entries {
		entries = append(entries, domain.OutsideEntry{Pos: e.Pos, Entry: e.Entry, Agent: e.Agent, Kind: e.Kind, Payload: e.Payload, For: domain.EntryFor(e.For)})
	}
	assertOutboxOnly(t, "over HTTP", entries, table)
	assert.False(t, wire.More)
	require.NotEmpty(t, entries)
	assert.Equal(t, entries[len(entries)-1].Pos, wire.Next.After, "the cursor a reader resumes from")
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox?after="+strconv.FormatInt(wire.Next.After, 10), ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"entries":[]`, "nothing past the cursor yet")

	// The session read shows her that the call waits on someone else, not
	// its arguments.
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid, ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, "stealth")

	// Bo, whom the roll is asked of, reads that call whole.
	var sawArgs bool
	for _, e := range n.Outbox(sid, bo) {
		if e.Entry == domain.OutsideEmitted && e.Kind == domain.OutboxCallWaiting {
			sawArgs = strings.Contains(string(e.Payload), "stealth")
		}
	}
	assert.True(t, sawArgs, "the addressee reads the call's arguments")

	// The agent's tail: the call_waiting signal without its arguments.
	frame := firstFrame(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+table+"/events", ana.Token, domain.OutboxCallWaiting)
	assert.NotContains(t, frame, "stealth", "the tail shows Ana that Bo is asked to roll, not what")
	assert.Contains(t, frame, "player_roll")
	frame = firstFrame(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+table+"/events", bo.Token, domain.OutboxCallWaiting)
	assert.Contains(t, frame, "stealth", "Bo's tail carries what he is asked")

	// The journal's other reads are an operator's: the narrators' note, the
	// agents' logs, the model's exchanges, and the
	// lore's bytes by the ref an artifact event names.
	loreRef := ""
	for _, e := range op.Entries {
		var p struct{ Kind, Ref string }
		if e.Kind == "artifact_written" && json.Unmarshal(e.Payload, &p) == nil && p.Kind == "lore" {
			loreRef = p.Ref
		}
	}
	require.NotEmpty(t, loreRef)
	for _, path := range []string{"/exchanges/any", "/logs", "/artifacts/" + loreRef, "/costs"} {
		code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+path, ana.Token)
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", path, body)
	}
	// the notes are the memory module's: a player holding admin:read
	// without sessions:read_all is no operator (an admin scope opens admin
	// routes, not a module's actions) and her role is granted no memory
	// action, so the route is closed to her, the narrators' secret with it;
	// an operator reads it
	notes := "/v1/apps/" + app + "/m/memory/session/notes?session=" + sid
	code, body = arbortest.HTTPGet(t, n, notes, ana.Token)
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.NotContains(t, body, "vampire")
	ops := n.Identity("ops", domain.AudienceEmployee)
	code, body = arbortest.HTTPGet(t, n, notes, ops.Token)
	assert.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "the duke is a vampire")
	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/artifacts/"+loreRef, ops.Token)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "vampire", "an operator reads it")
}

func ledgerKinds(entries []domain.LedgerEntry) []string {
	var out []string
	for _, e := range entries {
		k := e.Entry
		if e.Entry != domain.EntryStep {
			k += ":" + e.Kind
		}
		if e.Kind == "artifact_written" {
			var p struct{ Kind string }
			_ = json.Unmarshal(e.Payload, &p)
			k += ":" + p.Kind
		}
		out = append(out, k)
	}
	return out
}

// assertOutboxOnly checks a participant's outbox read: posts, the voice,
// the facts; never a step, an event of the journal, the secrets, or the
// arguments of a call asked of someone else.
func assertOutboxOnly(t *testing.T, how string, entries []domain.OutsideEntry, table string) {
	t.Helper()
	var kinds []string
	for _, e := range entries {
		kinds = append(kinds, e.Entry+":"+e.Kind)
		assert.Contains(t, []string{domain.OutsideEmitted, domain.OutsidePosted, domain.OutsideFact}, e.Entry, "%s: only the outside", how)
		assert.NotEqual(t, domain.ForNone, e.For, "%s: nothing for no one", how)
		if e.Entry != domain.OutsideFact {
			assert.Equal(t, table, e.Agent, "%s: the table's", how)
		}
		s := string(e.Payload)
		assert.NotContains(t, s, "vampire", "%s: %s %s leaks the secret", how, e.Entry, e.Kind)
		assert.NotContains(t, s, "1d20", "%s: %s %s leaks the roll", how, e.Entry, e.Kind)
		assert.NotContains(t, s, "a map of the vale", "%s: %s %s leaks an artifact", how, e.Entry, e.Kind)
		if e.Kind == domain.OutboxCallWaiting {
			assert.NotContains(t, s, "stealth", "%s: a call asked of Bo shows Ana it waits, not its arguments", how)
			assert.Contains(t, s, `"to"`, "%s: and for whom", how)
		}
	}
	for _, k := range []string{"posted:user_msg", "fact:participant_joined", "emitted:call_waiting"} {
		assert.Contains(t, kinds, k, "%s: the outbox keeps %s", how, k)
	}
}

// firstFrame tails an SSE route until a frame of the event named event
// arrives, and returns its data.
func firstFrame(t *testing.T, n *arbortest.Node, path, token, event string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(n.Ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	name := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && name == event:
			return strings.TrimPrefix(line, "data: ")
		case line == "":
			name = ""
		}
	}
	t.Fatalf("no %s frame on %s", event, path)
	return ""
}
