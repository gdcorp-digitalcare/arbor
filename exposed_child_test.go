package arbor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An exposed child (ctx.spawn(…, { expose: true }), docs/model.md §2.6)
// speaks to the clients itself: its emits are outbox rows under its own
// id, and they reach the clients exactly as its root's do: in the outbox
// read of every reader the audience admits, and in the Gateway stream of
// the root above it (the root's tail). An unexposed child's emits stay
// its own (its parent hears the ones it wants).

const exposedChildApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const speaker = actor('speaker', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (m.type === 'boot') {
        ctx.emit('reply', { text: 'the step speaks' });
        ctx.emit('step.done', { summary: 'spoke' });
      }
    }
  },
});

const quiet = actor('quiet', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (m.type === 'boot') ctx.emit('found', { what: 'kept to itself' });
    }
  },
});

const front = actor('front', { state: {} })
  .subagents(speaker, quiet)
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.spawn(quiet, {}, { name: 'quiet', wants: ['found'] });
        ctx.spawn(speaker, {}, { name: 'speaker', expose: true, wants: ['step.done'] });
        ctx.emit('reply', { text: 'spawned' });
      } else if (m.type === 'step.done') {
        ctx.emit('progress', { done: true });
      }
    }
  });

export default bundle({ app: 'exposed', roots: [front], session: { exposed: [front] } });
`

const exposedChildSettings = "name: exposed\nrole: {user: [customer, employee]}\n"

func TestAnExposedChildSpeaksToTheClientsInMemory(t *testing.T) {
	runExposedChild(t, arbortest.New(t))
}

func TestAnExposedChildSpeaksToTheClientsOnSQLite(t *testing.T) {
	runExposedChild(t, arbortest.New(t, arbortest.WithSQLite()))
}

func runExposedChild(t *testing.T, n *arbortest.Node) {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(exposedChildApp)}})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte(exposedChildSettings), 0o644))
	n.PutSettingsFile(filepath.Join(dir, "settings.yaml"))

	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	ses := n.OpenAs(cust, app, nil)
	sid, front := ses.Session.ID, ses.Roots["front"]
	n.Say(sid, "front", "begin", cust)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "outbox" && e.Kind == "progress" {
				return true
			}
		}
		return false
	})
	r := n.WaitAtRest(sid)

	var speaker, quiet string
	for _, a := range r.Agents {
		switch a.Name {
		case "speaker":
			speaker = a.ID
		case "quiet":
			quiet = a.ID
		}
	}
	require.NotEmpty(t, speaker, arbortest.Dump(r))
	require.NotEmpty(t, quiet, arbortest.Dump(r))
	require.Equal(t, []string{"the step speaks"}, arbortest.Replies(r, speaker), "the ledger has the child's reply, from the child:\n%s", arbortest.Dump(r))

	// the outbox read: every reader the audience admits, the entry the child's
	for _, who := range []arbortest.Caller{ops, cust} {
		var replies []string
		var found bool
		for _, e := range n.Outbox(sid, who) {
			if e.Entry != domain.OutsideEmitted {
				continue
			}
			if e.Kind == "reply" {
				var p struct{ Text string }
				require.NoError(t, json.Unmarshal(e.Payload, &p))
				replies = append(replies, e.Agent+": "+p.Text)
			}
			found = found || e.Agent == quiet
		}
		assert.Equal(t, []string{front + ": spawned", speaker + ": the step speaks"}, replies, "%s reads the exposed child's reply as the child's", who.Subject)
		assert.False(t, found, "%s does not read an unexposed child's emits", who.Subject)
	}

	// the root's tail (an operator does not tail without a grant; the
	// customer who opened the session does): the Gateway's stream carries
	// the child's reply
	for _, who := range []arbortest.Caller{cust} {
		var replies []string
		for _, f := range n.Tail(sid, "front", who) {
			if f.Event == "reply" {
				var p struct{ Text string }
				require.NoError(t, json.Unmarshal([]byte(f.Data), &p))
				replies = append(replies, p.Text)
			}
			assert.NotEqual(t, "found", f.Event, "an unexposed child's emit is not on the Gateway")
		}
		assert.Equal(t, []string{"spawned", "the step speaks"}, replies, "%s tails the root and hears the exposed child", who.Subject)
	}
}
