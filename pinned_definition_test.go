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
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

const pinnedApp = `import { agent, bundle } from '@arbor/sdk';
const helper = agent('helper', { instructions: 'You are the helper.' });
const front = agent('front', { instructions: 'You are the front.' }).subagents(helper).wake('chat');
export default bundle({ app: 'pinned', roots: [front], session: { exposed: [front] } });
`

// The pinned definition is the kernel's only view of an app
// (docs/2026-10-04-design-catalog.md §2, 5b): once a session is created, the runtime,
// the loop and the script host run it with a catalog that refuses every
// call but the code lookup by build digest. The front agent's turns (the
// loop), a spawn from a template (the definition read from the session's
// tree), the child's turn and its report back all run; nothing asked the
// catalog which release is the latest, or for anything else.
func TestTheEngineRunsOnThePinnedDefinitionAndCodeByDigest(t *testing.T) {
	cat := catmem.New()
	var mu sync.Mutex
	spawned := false
	// The fleet's tunables are static here: kept in the catalog, the node's
	// reflect loop would read them every ReflectInterval on a real timer,
	// which is the node's own read, not the engine's, and reaches the
	// catalog whenever the test runs past it.
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithCatalog(cat), arbor.WithTunables(domain.NewStaticTunables(nil))),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if strings.Contains(req.Instructions, "helper") {
				return scripted.Text("helped")
			}
			items, _ := json.Marshal(req.Items)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case !spawned && scripted.Offers(req, "spawn"):
				spawned = true
				return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "helper", "task": "help"}})
			case strings.Contains(string(items), "helped"):
				return scripted.Text("after report")
			}
			return scripted.Text("spawned")
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(pinnedApp)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	ses := n.OpenAs(ops, app, nil)
	require.NotEmpty(t, ses.Session.Build, "the session pins its build's digest")
	require.NotEmpty(t, ses.Session.Manifest, "and its tree")

	var refused []string
	cat.FailWhen(func(op string) error {
		if op == "GetBuild" {
			return nil // the code by digest: the one read the engine makes
		}
		mu.Lock()
		refused = append(refused, op)
		mu.Unlock()
		return domain.Unavailable("the catalog refuses "+op+" after session creation", nil)
	})

	front := n.Say(ses.Session.ID, "front", "go", ops)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		for _, s := range arbortest.Replies(r, front) {
			if s == "after report" {
				return true
			}
		}
		return false
	})
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, ses.Session.ID)
	require.NoError(t, err)
	var child *domain.Agent
	for i := range agents {
		if agents[i].ParentID == front {
			child = &agents[i]
		}
	}
	require.NotNil(t, child, "the child was spawned from the pinned tree:\n%s", arbortest.Dump(r))
	assert.Equal(t, "pinned:helper:0.1.0-dev.1", child.DefinitionURN)
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, refused, "nothing but the code lookup reached the catalog after creation")
}
