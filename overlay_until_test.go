package arbor_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

const variantsApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const front = agent('front', { instructions: fromPrompt('style') })
  .wake('chat')
  .tool({
    name: 'lookup',
    description: 'Looks an order up.',
    params: { type: 'object', properties: { order: { type: 'string' } } },
    handler: () => ({ ok: true }),
  });

export default bundle({ app: 'variants', roots: [front], session: { exposed: [front] } });
`

// A replay forked with an overlay and an until (model.md §2.12 "An
// overlay", "An until") runs the overlaid prompt and tool on the origin's
// build, and stops after its one step: the root is parked cap_reached
// after the step that reached the until, and no further model call is
// made (no tell wakes it).
func TestAReplayRunsItsOverlayAndStopsAtItsUntil(t *testing.T) {
	var mu sync.Mutex
	var asked []model.Request
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			mu.Lock()
			asked = append(asked, req)
			mu.Unlock()
			return scripted.Text("noted")
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	front := n.Say(sid, "front", "hi", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid)
	at := n.Ledger(sid).Entries
	pos := at[len(at)-1].Pos
	mu.Lock()
	require.NotEmpty(t, asked)
	assert.Contains(t, asked[0].Instructions, "Be warm.")
	before := len(asked)
	mu.Unlock()

	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: pos, Replay: true,
		Overlay: domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`), "tool.lookup.description": json.RawMessage(`"Looks an order up, overlaid."`)},
		Until:   domain.Until{Steps: 1}})
	require.NoError(t, err)
	fid := fork.Session.ID
	assert.Equal(t, res.Session.Build, fork.Session.Build, "the origin's build: a variant writes nothing to the catalog")
	ffront := fork.Agents[front]

	n.Say(fid, "front", "again", svc)
	r := n.WaitLedger(fid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventPark && e.FromAgent == ffront {
				return true
			}
		}
		return false
	})
	// parked, it is never claimed again: nothing more can ask the model
	held, err := n.App.Stores.Coord.GetAgent(n.Ctx, ffront)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentParked, held.Status)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, asked, before+1, "one model call in the replay, none after its until:\n%s", arbortest.Dump(r))
	got := asked[before]
	assert.Contains(t, got.Instructions, "Be terse.", "the overlaid prompt ran")
	assert.NotContains(t, got.Instructions, "Be warm.")
	var desc string
	for _, tl := range got.Tools {
		if tl.Name == "lookup" {
			desc = tl.Description
		}
	}
	assert.Equal(t, "Looks an order up, overlaid.", desc, "the overlaid tool was offered")
	park := r.Stuck.Parks[ffront]
	assert.Equal(t, domain.ParkReasonCapReached, park.Reason, "a stop, not a failure")
	for _, e := range r.Entries {
		assert.False(t, e.ToAgent == ffront && strings.Contains(string(e.Payload), `"action":"tell"`), "no tell line: nothing told the root")
	}
}

// Compare judges the four slots a step commits (model.md §2.12 "Compare":
// consumed, calls, sent, state) and never the request's instructions: two
// replays of one origin, one with a prompt overlay, whose behaviour is the
// same compare with no differing row, and no slot line carries the
// overlaid text. The overlay itself is on the fork's record
// (params.fork.overlay) and in the request the model was asked. Decided
// 2026-10-22 (docs/2026-10-22-report-eval-verification.md C8): the compare stays as it is.
func TestCompareJudgesTheSlotsAndNotTheOverlaidRequest(t *testing.T) {
	var mu sync.Mutex
	var asked []model.Request
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			mu.Lock()
			asked = append(asked, req)
			mu.Unlock()
			return scripted.Text("noted")
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	front := n.Say(sid, "front", "hi", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid)
	entries := n.Ledger(sid).Entries
	at := entries[len(entries)-1].Pos

	fork := func(overlay domain.Overlay) usecase.ForkSessionResult {
		t.Helper()
		f, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true, Overlay: overlay})
		require.NoError(t, err)
		n.Say(f.Session.ID, "front", "again", svc)
		n.WaitLedger(f.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.Agents[front])) == 2 })
		n.WaitQuiet(f.Session.ID)
		return f
	}
	plain := fork(domain.Overlay{})
	terse := fork(domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`)})

	mark, ok := domain.ForkOf(terse.Session.Params)
	require.True(t, ok)
	require.NotNil(t, mark.Overlay, "the overlay is the fork's record")
	assert.Equal(t, "Be terse.", mark.Overlay.PromptTexts()["style"])
	mu.Lock()
	var terseAsked bool
	for _, req := range asked {
		terseAsked = terseAsked || strings.Contains(req.Instructions, "Be terse.")
	}
	mu.Unlock()
	assert.True(t, terseAsked, "the overlaid prompt reached the model")

	cmp, err := n.App.CompareSessions.Do(n.Ctx, arbortest.OpsCaller, usecase.CompareQuery{A: plain.Session.ID, B: terse.Session.ID, From: &at, FromB: &at})
	require.NoError(t, err)
	require.NotEmpty(t, cmp.Rows, "each replay's turn past the point")
	assert.Equal(t, -1, cmp.FirstDifference, "the same behaviour, so nothing differs:\n%s", arbortest.CompareRows(cmp))
	assert.NotContains(t, arbortest.CompareRows(cmp), "Be terse.", "no slot carries the request's instructions")
	assert.True(t, cmp.A.Replay)
	assert.True(t, cmp.B.Replay)
}
