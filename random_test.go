package arbor_test

import (
	"context"
	"encoding/json"
	"strconv"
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
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

var drawApp = fstest.MapFS{
	"app.ts": {Data: []byte(`import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'Draw when asked.' }).wake('chat').tools('draw');
export default bundle({ app: 'draws', roots: [front], session: { exposed: [front] } });
`)},
	"settings.yaml": {Data: []byte("name: draws\nrole: {user: [employee]}\n")},
}

// A composer's Go tool draws from the node's injected Random through its
// call's handle (domain.ToolCall.Random): the same seed draws the same
// numbers, another seed others.
func TestWithRandomReachesGoTools(t *testing.T) {
	drawsWith := func(seed uint64) []string {
		var mu sync.Mutex
		var got []string
		draw := domain.LoopTool{Name: "draw", Parameters: json.RawMessage(`{"type":"object"}`),
			Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
				n := strconv.Itoa(call.Random().Intn(1_000_000))
				mu.Lock()
				got = append(got, n)
				mu.Unlock()
				return json.RawMessage(n), nil
			}}
		n := arbortest.New(t, arbortest.WithSeed(seed), arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{draw})),
			arbortest.WithResponder(func(req model.Request) scripted.Reply {
				if scripted.CalledSinceUser(req, "draw") {
					return scripted.Text("drawn")
				}
				return scripted.Calls(scripted.Call{Name: "draw", Args: map[string]any{}})
			}))
		app := n.Publish(drawApp)
		ops := n.Identity("ops", domain.AudienceEmployee)
		ses := n.OpenAs(ops, app, nil)
		for i := range 3 {
			front := n.Say(ses.Session.ID, "front", "draw", ops)
			n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > i })
		}
		mu.Lock()
		defer mu.Unlock()
		require.Len(t, got, 3)
		return got
	}
	assert.Equal(t, drawsWith(11), drawsWith(11))
	assert.NotEqual(t, drawsWith(11), drawsWith(12))
}

// App.Random hands back the node's injected source, so a test draws from
// it instead of wiring its own beside WithRandom; with
// none injected it is the node's own.
func TestAppHandsBackItsRandom(t *testing.T) {
	n := arbortest.New(t, arbortest.WithSeed(7))
	want := domain.SeededRandom(7)
	r := n.App.Random()
	require.NotNil(t, r)
	assert.Equal(t, want.Intn(1_000_000), r.Intn(1_000_000), "the seeded source WithRandom injected")
}
