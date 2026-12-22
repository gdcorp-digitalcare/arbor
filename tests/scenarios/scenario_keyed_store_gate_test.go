package scenarios_test

import (
	"context"
	"encoding/json"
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

// The store gate of the keyed post (docs/tasks.md, the keyed post's row):
// a message posted again under the id it landed with answers the stored
// message's seq and stores nothing, on every store, even after a turn
// consumed the first (the retry of a client whose reply was lost arrives
// after the agent has already answered). The keyed post's repeat rests on
// this: the store's insert answers whether it stored (domain.Inbox.
// InsertMessage's stored, false for an id held), and the use case takes a
// keyed post as a repeat exactly when it is false, with no read of the
// ledger's head before. If a store inserted a second message here, or
// answered stored for a held id, the keyed post would be wrong.

const keyedGateApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You answer.' }).wake('chat').participants(['host']);

export default bundle({
  app: 'keyedgate',
  roots: [desk],
  session: { roles: { host: { max: 1, principal: true } }, exposed: [desk] },
});
`

func keyedGateModel(model.Request) scripted.Reply { return scripted.Text("ok") }

func runKeyedStoreGate(t *testing.T, stores sharedStores) {
	t.Run("ByMessageID", func(t *testing.T) { keyedStoreGate(t, stores, "gate-1", "") })
	t.Run("ByKey", func(t *testing.T) { keyedStoreGate(t, stores, "", "gate-key") })
}

// keyedStoreGate posts under id (a message id the caller names) or key
// (the keyed post: the use case derives the id), lets a turn consume it,
// posts again, and states what the second got and that nothing was stored.
func keyedStoreGate(t *testing.T, stores sharedStores, id, key string) {
	n := arbortest.New(t, arbortest.WithResponder(keyedGateModel), arbortest.WithArborOptions(stores(t)...))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(keyedGateApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"host": {domain.AdmitAudience(domain.AudienceService)}}})
	sid := n.Open(app, nil).Session.ID
	desk := n.Roots(sid)["desk"]
	require.NotEmpty(t, desk)

	post := func() usecase.PostMessageResult {
		t.Helper()
		res, err := arbortest.CallAs(arbortest.ServiceCaller.Context(context.Background()), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
			usecase.PostMessageCmd{AgentID: desk, Payload: json.RawMessage(`{"text":"hello"}`), MessageID: id, Key: key})
		require.NoError(t, err)
		n.Kick()
		return res
	}
	first := post()
	// the turn consumes the first message and answers
	before := n.WaitQuiet(sid)
	require.Equal(t, []string{"ok"}, arbortest.Replies(before, desk), arbortest.Dump(before))

	again := post()
	// the store's own answer to the same message: held, so not stored,
	// and the first's seq
	heldSeq, held, err := n.App.Stores.Coord.InsertMessage(context.Background(), domain.Message{ID: first.MessageID, SessionID: sid, ToAgent: desk,
		Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"hello"}`), DeliverAt: n.Clock.Now(), CreatedAt: n.Clock.Now()}, n.Clock.Now())
	require.NoError(t, err)
	assert.False(t, held, "the store says the id is held")
	assert.Equal(t, first.Seq, heldSeq)
	assert.Equal(t, first.MessageID, again.MessageID)
	assert.Equal(t, first.Seq, again.Seq, "the post made again answers the stored message")
	assert.False(t, first.Repeated)
	assert.Equal(t, key != "", again.Repeated, "a keyed post is told it is a repeat")
	after := n.WaitQuiet(sid)
	assert.Equal(t, len(before.Entries), len(after.Entries), "nothing was stored: %s", arbortest.Dump(after))
	assert.Equal(t, []string{"ok"}, arbortest.Replies(after, desk), "no second turn ran")
	users := 0
	for _, e := range after.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			users++
		}
	}
	assert.Equal(t, 1, users)
}

func TestAKeyedPostRepeatedAfterItsTurnInMemory(t *testing.T) { runKeyedStoreGate(t, memoryShared) }

func TestAKeyedPostRepeatedAfterItsTurnOnSQLite(t *testing.T) { runKeyedStoreGate(t, sqliteShared) }
