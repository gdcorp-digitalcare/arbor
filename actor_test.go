package arbor_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Plain actors on the real node (docs/2026-10-04-design-kernel.md §9): the runtime,
// the in-memory stores with commit faults on demand, the TypeScript host.

const actorsE2EApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const worker = actor('worker', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (m.type === 'dig' || (m.type === 'boot' && (m.body as { task?: string }).task === 'dig')) {
        ctx.emit('found', { what: 'a harbour key' });
        ctx.emit('reply', { text: 'dug' });
      }
    }
  },
});

const front = actor('front', { state: { n: 0, child: '' } })
  .subagents(worker)
  .wake('chat')
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) {
        if (m.from !== '') ctx.emit('reply', { text: 'heard ' + m.type + ' ' + JSON.stringify(m.body) + (m.via ? ' via ' + m.via.made : '') });
        continue;
      }
      ctx.state.n += 1;
      switch (m.body.text) {
        case 'recap':
          ctx.emit('reply', { text: await ctx.call('summarize', () => ctx.llm.text('summarize the evening')) });
          break;
        case 'spawn':
          ctx.spawn(worker, { task: 'dig' }, { wants: ['reply', 'found'] });
          break;
        case 'watch':
          ctx.state.child = ctx.spawn(worker, { task: 'wait' }).id;
          ctx.emit('reply', { text: 'watching' });
          break;
        case 'subscribe':
          ctx.subscribe(ctx.state.child, ['found']);
          ctx.emit('reply', { text: 'subscribed' });
          break;
        case 'poke':
          ctx.send(ctx.state.child, 'dig', {});
          break;
        default:
          ctx.emit('reply', { text: 'count ' + ctx.state.n });
      }
    }
  });

export default bundle({ app: 'actors', roots: [front], session: { exposed: [front] } });
`

const actorsE2ESettings = "name: actors\nrole: {user: [anonymous, customer, employee]}\n"

func actorsNode(t *testing.T, coord *memory.CoordinationStore, eph *memory.EphemeralStore, opts ...arbortest.Option) *arbortest.Node {
	t.Helper()
	opts = append([]arbortest.Option{arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the party crossed the ice") })}, opts...)
	if coord != nil {
		opts = append(opts, arbortest.WithArborOptions(arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil)))
	}
	return arbortest.New(t, opts...)
}

func publishActors(t *testing.T, n *arbortest.Node) string {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorsE2EApp)}})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte(actorsE2ESettings), 0o644))
	n.PutSettingsFile(filepath.Join(dir, "settings.yaml"))
	return app
}

func repliesAre(front string, want ...string) func(usecase.ReadLedgerResult) bool {
	return func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) >= len(want) }
}

// A recorded call commits as a step of its own. The node's commit of the
// step after it fails (as if it died there): the next claim runs receive
// again over the same batch, the call returns what was recorded, and the
// model is asked once in all.
func TestAnActorsRecordedCallIsNotRerunAfterACrash(t *testing.T) {
	coord, eph := memory.NewCoordinationStore(), memory.NewEphemeralStore()
	n := actorsNode(t, coord, eph)
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := ses.Roots["front"]
	coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == front && c.Out.Done && len(c.Out.Send) > 0 }, errors.New("the node died here"))

	n.Say(ses.Session.ID, "front", "recap", cust)
	r := n.WaitLedger(ses.Session.ID, repliesAre(front, "the party crossed the ice"))
	assert.Equal(t, []string{"the party crossed the ice"}, arbortest.Replies(r, front))
	assert.Len(t, n.Model.Requests(), 1, "the call ran once:\n%s", arbortest.Dump(r))
}

// A one-step actor whose commit fails committed nothing: the next claim
// hands it the same batch over the same state (at-least-once), and the
// count says the message was counted once.
func TestAOneStepActorWhoseCommitFailsRunsAgainWithTheSameBatch(t *testing.T) {
	coord, eph := memory.NewCoordinationStore(), memory.NewEphemeralStore()
	n := actorsNode(t, coord, eph)
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := ses.Roots["front"]
	coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == front && len(c.Out.Consumed) > 0 }, errors.New("the node died here"))

	n.Say(ses.Session.ID, "front", "hello", cust)
	r := n.WaitLedger(ses.Session.ID, repliesAre(front, "count 1"))
	assert.Equal(t, []string{"count 1"}, arbortest.Replies(r, front), arbortest.Dump(r))
}

// A plain actor spawns a child; the child's emits of the types the parent
// wants reach the parent's inbox through its spawn binding, and the parent
// answers what it heard.
func TestAPlainActorHearsItsChildsReport(t *testing.T) {
	n := actorsNode(t, nil, nil)
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := ses.Roots["front"]
	n.Say(ses.Session.ID, "front", "spawn", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		for _, s := range arbortest.Replies(r, front) {
			if strings.Contains(s, "a harbour key") {
				return true
			}
		}
		return false
	})
	heard := strings.Join(arbortest.Replies(r, front), "\n")
	assert.Contains(t, heard, "a harbour key", arbortest.Dump(r))
	assert.Contains(t, heard, "dug", arbortest.Dump(r))
}

// ctx.subscribe makes a binding from a source the actor holds (here its
// child, whose default spawn binding brings only its reports): the
// child's found entry reaches the parent through the subscription.
func TestAPlainActorSubscribesToItsChild(t *testing.T) {
	n := actorsNode(t, nil, nil)
	app := publishActors(t, n)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := ses.Roots["front"]
	n.Say(ses.Session.ID, "front", "watch", cust)
	n.WaitLedger(ses.Session.ID, repliesAre(front, "watching"))
	n.Say(ses.Session.ID, "front", "subscribe", cust)
	n.WaitLedger(ses.Session.ID, repliesAre(front, "watching", "subscribed"))
	n.Say(ses.Session.ID, "front", "poke", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		var found, dug bool
		for _, s := range arbortest.Replies(r, front) {
			found = found || strings.Contains(s, "a harbour key")
			dug = dug || strings.Contains(s, "dug")
		}
		return found && dug
	})
	heard := strings.Join(arbortest.Replies(r, front), "\n")
	assert.Contains(t, heard, `heard found {"what":"a harbour key"} via behavior`, "the entry itself, from the binding the subscription made:\n%s", arbortest.Dump(r))
}

// The actor's state is the committed row's: a node that stops and another
// that claims the actor next go on counting from where the first left it.
func TestAnActorsStateSurvivesAClaimByAnotherNodeOnTheRealRuntime(t *testing.T) {
	coord, eph := memory.NewCoordinationStore(), memory.NewEphemeralStore()
	shared := arbortest.WithArborOptions(arbor.WithCatalog(catmem.New())) // one fleet, one catalog
	var sessionID, front string
	t.Run("node a", func(t *testing.T) {
		a := actorsNode(t, coord, eph, shared, arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = "node-a" }))
		app := publishActors(t, a)
		cust := a.Identity("cust-1", domain.AudienceCustomer)
		ses := a.OpenAs(cust, app, nil)
		sessionID, front = ses.Session.ID, ses.Roots["front"]
		a.Say(sessionID, "front", "one", cust)
		a.Say(sessionID, "front", "two", cust)
		a.WaitLedger(sessionID, repliesAre(front, "count 1", "count 2"))
	}) // node a stops here
	var b *arbortest.Node
	b = actorsNode(t, coord, eph, shared, arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = "node-b" }),
		arbortest.WithArborOptions(arbor.WithIDs(memory.NewIDGen("b"))), arbortest.WithStart(time.Now().UTC().Add(time.Hour)))
	cust := b.Identity("cust-1", domain.AudienceCustomer)
	b.Say(sessionID, "front", "three", cust)
	r := b.WaitLedger(sessionID, repliesAre(front, "count 1", "count 2", "count 3"))
	assert.Equal(t, []string{"count 1", "count 2", "count 3"}, arbortest.Replies(r, front))
}
