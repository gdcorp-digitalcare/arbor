package scenarios_test

import (
	"bytes"
	"encoding/json"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// counterAppTS counts the messages its root has read in its state and
// answers each batch with the count.
const counterAppTS = `import { actor, bundle, isMessage } from '@arbor/sdk';
const front = actor('front', {
  state: { n: 0 },
  receive(ctx, batch) {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      ctx.state.n += 1;
      ctx.emit('reply', { text: String(ctx.state.n) });
    }
  },
}).wake('chat');
export default bundle({ app: 'counter', roots: [front], session: { exposed: [front] } });
`

// counterAt opens a counter session, counts one message (the point: n is 1),
// then two more after it (n is 3), and answers the node, the session, the
// root's id and the point.
func counterAt(t *testing.T, boot booter) (*arbortest.Node, string, string, string, int64) {
	t.Helper()
	n := boot(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true })) // forks and imports are a development node's
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(counterAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	sid := res.Session.ID
	said := 0
	say := func(text string) usecase.ReadLedgerResult {
		said++
		root := n.Say(sid, "front", text, svc)
		return n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == said })
	}
	led := say("one")
	at := led.Entries[len(led.Entries)-1].Pos
	require.True(t, led.Entries[len(led.Entries)-1].ForkPoint)
	say("two")
	say("three")
	root := n.Roots(sid)["front"]
	require.Equal(t, 3, stateN(t, n, sid, root), "the origin ran on to 3")
	return n, app, sid, root, at
}

// stateN is the n an actor's stored state holds.
func stateN(t *testing.T, n *arbortest.Node, sid, agentID string) int {
	t.Helper()
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sid)
	require.NoError(t, err)
	for _, a := range agents {
		if a.ID == agentID || (agentID == "" && a.ParentID == "") {
			var s struct {
				N int `json:"n"`
			}
			require.NoError(t, json.Unmarshal(a.State, &s), "%s", a.State)
			return s.N
		}
	}
	t.Fatalf("no actor %q in %s", agentID, sid)
	return 0
}

// A fork at a point starts each actor from its state at that point, never
// the state the origin reached later: a counter cut at 1 and run on to 3,
// forked at the cut, holds 1 and answers its next message 2.
func scnForkStartsFromTheActorsStateAtThePoint(t *testing.T, boot booter) {
	n, _, sid, _, at := counterAt(t, boot)
	svc := arbortest.Caller{Identity: arbortest.Service}
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	fid := fork.Session.ID
	assert.Equal(t, 1, stateN(t, n, fid, n.Roots(fid)["front"]), "the fork's counter as of the point")
	assert.Equal(t, 2, nextReply(t, n, fid), "the fork counts on from the point")
}

// A case's replay starts from its prefix: an archive cut at the point,
// imported. Its actors start from their state at that point, never the
// state the origin reached by the time the case was captured.
func scnAnImportedPrefixStartsFromTheActorsStateAtThePoint(t *testing.T, boot booter) {
	n, app, sid, _, at := counterAt(t, boot)
	svc := arbortest.Caller{Identity: arbortest.Service}
	_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, at)
	require.NoError(t, err)
	imp, err := n.App.ImportSession.Do(svc.Context(n.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file)})
	require.NoError(t, err)
	iid := imp.Session.ID
	assert.Equal(t, 1, stateN(t, n, iid, n.Roots(iid)["front"]), "the imported prefix's counter as of its point")
	assert.Equal(t, 2, nextReply(t, n, iid), "the replay counts on from the point")
}

// nextReply says one more message to a copy of the counter (its one copied
// reply, the point's) and answers the count its reply says.
func nextReply(t *testing.T, n *arbortest.Node, sid string) int {
	t.Helper()
	root := n.Say(sid, "front", "four", arbortest.Caller{Identity: arbortest.Service})
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 2 })
	got, err := strconv.Atoi(arbortest.Replies(led, root)[1])
	require.NoError(t, err)
	return got
}

// An actor with no step at or before the point starts from the state it
// had then, its boot state, which its first step after the point changed
// from: a fork at the session's first write, before the root's first step,
// counts from the start.
func scnAForkBeforeAnActorsFirstStepStartsFromItsBootState(t *testing.T, boot booter) {
	n, _, sid, _, _ := counterAt(t, boot)
	svc := arbortest.Caller{Identity: arbortest.Service}
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: firstWriteEnd(t, n, sid)})
	require.NoError(t, err)
	assert.Equal(t, 1, firstReply(t, n, fork.Session.ID), "the fork's counter starts from the boot state, not 3")
}

// firstWriteEnd is the position the session's first write ends at.
func firstWriteEnd(t *testing.T, n *arbortest.Node, sid string) int64 {
	t.Helper()
	led := n.Ledger(sid)
	for _, e := range led.Entries {
		if e.ForkPoint {
			return e.Pos
		}
	}
	t.Fatalf("no write end in %s", sid)
	return 0
}

// firstReply says a message to a copy with no reply yet and answers the
// count its first reply says.
func firstReply(t *testing.T, n *arbortest.Node, sid string) int {
	t.Helper()
	root := n.Say(sid, "front", "one", arbortest.Caller{Identity: arbortest.Service})
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	got, err := strconv.Atoi(arbortest.Replies(led, root)[0])
	require.NoError(t, err)
	return got
}
