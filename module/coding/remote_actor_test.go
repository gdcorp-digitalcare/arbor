package coding_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// The workspace actor on a node, over a host that is made while an agent
// asks: its call waits in the actor's own state and is answered, in order, at
// the host's notice (or refused, readably, when the host is lost).

const actorApp = `
import { agent, bundle, workspace } from '@arbor/sdk';

const fixer = agent('fixer', { instructions: 'You work on the repository app.' }).subagents(workspace);

export default bundle({ app: 'host-actor', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {} } });
`

type actorWorld struct {
	n    *arbortest.Node
	d    *daemontest.Daemon
	prov *provision.Memory
	ses  domain.Session
	cust arbortest.Caller
	mu   sync.Mutex
	reqs []model.Request
}

func newActorWorld(t *testing.T, deadline time.Duration, opts ...arbortest.Option) *actorWorld {
	return newActorWorldCalling(t, deadline, 1, opts...)
}

// newActorWorldCalling is a world whose agent calls ws_status that many times, one after another.
func newActorWorldCalling(t *testing.T, deadline time.Duration, statuses int, opts ...arbortest.Option) *actorWorld {
	t.Helper()
	return newActorWorldGated(t, deadline, statuses, nil, opts...)
}

// newActorWorldGated is newActorWorldCalling where the agent waits for the gate to open before it
// makes its second call: the test does what it needs to the host in between.
func newActorWorldGated(t *testing.T, deadline time.Duration, statuses int, gate chan struct{}, opts ...arbortest.Option) *actorWorld {
	t.Helper()
	return newActorWorldWith(t, deadline, statuses, gate, nil, opts...)
}

// newActorWorldWith is newActorWorldGated with the coding module's own waits given: nil is the wall's, as a served node's.
func newActorWorldWith(t *testing.T, deadline time.Duration, statuses int, gate chan struct{}, after func(time.Duration) <-chan time.Time, opts ...arbortest.Option) *actorWorld {
	t.Helper()
	tooltest.Path(t, tooltest.Git)
	w := &actorWorld{}
	clock := memory.NewClock(storetest.T0)
	w.prov = provision.NewMemory(clock)
	w.d = daemontest.New(t, daemontest.Config{Token: hostToken})
	w.prov.RouteTo(func(provision.HostRef) string { return w.d.URL() })
	hosts := arbor.WithCodingHosts(arbor.CodingHosts{
		Provisioners:      map[string]provision.Provisioner{provision.MemoryBackend: w.prov},
		ProvisionDeadline: deadline,
		After:             after,
		HostToken: func(context.Context, string, int) (string, string, error) {
			return hostToken, tokenHash(hostToken), nil
		},
	})
	w.n = arbortest.New(t, append(opts, arbortest.WithArborOptions(hosts), arbortest.WithResponder(func(req model.Request) scripted.Reply {
		w.mu.Lock()
		w.reqs = append(w.reqs, req)
		w.mu.Unlock()
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case statusCalls(req) < statuses:
			if gate != nil && statusCalls(req) == 1 {
				<-gate
			}
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return scripted.Text("done")
	}))...)
	app := w.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorApp)}})
	w.n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(coding.Name, onTheMemoryBackend(t, `{"repo":{"app":{"url":"https://git.example.test/app.git"}}}`)))
	w.cust = w.n.Identity("cust", domain.AudienceCustomer)
	ses := w.n.OpenAs(w.cust, app, nil)
	w.ses = ses.Session
	w.n.Say(ses.Session.ID, "fixer", "look around", w.cust)
	return w
}

// waits until the agent's call is queued in the workspace's own state.
func (w *actorWorld) queued(t *testing.T) {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if strings.Contains(a.DefinitionURN, ":workspace:") && strings.Contains(string(domain.ShownOf(a.Projection)["arbor.coding.workspace"]), `"waiting":1`) {
				return true
			}
		}
		return false
	})
}

// answered waits until the workspace actor has committed the turn that answered the call it queued: its projection no
// longer shows a call waiting. The module posts the answer to the agent while that turn runs, so the agent (and the model's
// request that carries the result) can be ahead of the commit, and a projection read then is the one from before it.
func (w *actorWorld) answered(t *testing.T) {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if strings.Contains(a.DefinitionURN, ":workspace:") {
				shown := string(domain.ShownOf(a.Projection)["arbor.coding.workspace"])
				return strings.Contains(shown, `"host":"open"`) && !strings.Contains(shown, `"waiting"`)
			}
		}
		return false
	})
}

// the output the model was handed for its ws_status call, once it has one.
func (w *actorWorld) result() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := map[string]bool{}
	for _, req := range w.reqs {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == "ws_status" {
				ids[it.CallID] = true
			}
		}
	}
	for _, req := range w.reqs {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult && ids[it.CallID] {
				return it.OutputText(), true
			}
		}
	}
	return "", false
}

// statusOutput waits for it.
func (w *actorWorld) statusOutput(t *testing.T) string {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { _, ok := w.result(); return ok })
	w.n.WaitQuiet(w.ses.ID)
	out, _ := w.result()
	return out
}

func TestACallBeforeTheHostIsReadyIsAnsweredWhenItIs(t *testing.T) {
	w := newActorWorld(t, time.Hour)
	w.queued(t)
	ctx := context.Background()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.d.Control().Advance()
	w.d.Control().Advance()
	w.n.Clock.Advance(10 * time.Second)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	out := w.statusOutput(t)
	assert.NotContains(t, out, "unavailable", "the call was answered with the host's result")
	assert.NotEmpty(t, out)
	rows, err := w.n.App.Coding.Store().List(ctx, w.ses.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, coding.HostOpen, rows[0].Host.State)
}

func TestACallQueuedForALostHostIsRefusedReadably(t *testing.T) {
	w := newActorWorld(t, 5*time.Minute)
	w.queued(t)
	ctx := context.Background()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.Clock.Advance(6 * time.Minute) // past the provisioning deadline, not the call's timeout
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	out := w.statusOutput(t)
	assert.Contains(t, out, "unavailable.workspace_host")
	assert.Contains(t, out, "lost")
}

// A call whose held-call timeout fires before the host is ready is answered
// once, by the timeout; the operation is not run afterwards.
func TestAQueuedCallThatTimedOutIsNotRunWhenTheHostIsReady(t *testing.T) {
	w := newActorWorld(t, time.Hour)
	w.queued(t)
	ctx := context.Background()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.Clock.Advance(coding.OpTimeout + time.Minute)
	out := w.statusOutput(t)
	assert.Contains(t, strings.ToLower(out), "timed out", "the timeout answered the call")
	before := toolCalls(w.d)
	w.d.Control().Advance()
	w.d.Control().Advance()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.WaitQuiet(w.ses.ID)
	assert.Empty(t, before)
	// the workspace read and the one git_status are the open's own looks at the host; a performed ws_status would be another
	assert.Equal(t, []string{"workspace", "git_status"}, toolCalls(w.d), "the queued operation was not run after its call timed out")
	assert.Equal(t, out, w.statusOutput(t), "answered once")
}

func toolCalls(d *daemontest.Daemon) []string {
	var out []string
	for _, q := range d.Requests() {
		if q.Tool != "" {
			out = append(out, q.Tool)
		}
	}
	return out
}

func statusCalls(req model.Request) int {
	ids := map[string]bool{}
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == "ws_status" {
			ids[it.CallID] = true
		}
	}
	return len(ids)
}

// results are the outputs the model was handed for its ws_status calls, in order.
func (w *actorWorld) results() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var order []string
	out := map[string]string{}
	for _, req := range w.reqs {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == "ws_status" {
				if _, seen := out[it.CallID]; !seen {
					out[it.CallID] = ""
					order = append(order, it.CallID)
				}
			}
		}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult {
				if _, ok := out[it.CallID]; ok {
					out[it.CallID] = it.OutputText()
				}
			}
		}
	}
	var res []string
	for _, id := range order {
		if out[id] != "" {
			res = append(res, out[id])
		}
	}
	return res
}

// A host notice the module cannot answer once (its look at the host fails)
// refuses the call that waited; the notice does not come again, and the next
// operation is the module's to judge from its row: it runs, the host being open.
func TestAHostNoticeThatFailsOnceDoesNotStrandTheWorkspace(t *testing.T) {
	w := newActorWorldCalling(t, time.Hour, 2)
	w.queued(t)
	ctx := context.Background()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.d.Control().Advance()
	w.d.Control().Advance()
	w.d.FailNext("git_status", daemontest.Refusal{Code: "unavailable.busy", Reason: "the host is busy", Now: "it is busy", Next: "try again", Retry: "yes"})
	w.n.Clock.Advance(10 * time.Second)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { return len(w.results()) >= 2 })
	res := w.results()
	require.Len(t, res, 2)
	assert.Contains(t, res[0], "busy", "the call that waited was refused with the module's reason")
	assert.NotContains(t, res[1], "error", "the next operation ran on the open host")
	assert.Equal(t, []string{"workspace", "git_status", "git_status"}, toolCalls(w.d))
}

// The first call after an idle stop: the host is stopped when nobody uses it, the call is
// answered by the module that the host is starting, the actor keeps it, and it runs at the
// notice of the host started again: slow, and nothing else.
func TestTheFirstCallAfterAnIdleStopWaitsForTheHostAndIsAnswered(t *testing.T) {
	gate := make(chan struct{})
	// The node's own sweep of the hosts runs on a real timer beside the injected clock (docs/flakes.md, "a real timer beside an injected
	// clock"): on a loaded runner a tick falls between this test's moves and its reads and moves the row or answers the call on its own.
	// Each pass here is the test's, so the module's own waits never fire.
	w := newActorWorldWith(t, time.Hour, 2, gate, func(time.Duration) <-chan time.Time { return nil })
	ctx := context.Background()
	w.queued(t)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.d.Control().Advance()
	w.d.Control().Advance()
	w.n.Clock.Advance(10 * time.Second)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { return len(w.results()) >= 1 })
	w.answered(t)

	// nobody uses the host: it is stopped
	w.n.Clock.Advance(coding.DefaultIdleStop + time.Minute)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	rows, err := w.n.App.Coding.Store().List(ctx, w.ses.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, coding.HostStopped, rows[0].Host.State)

	close(gate) // the agent's second call
	w.queued(t) // kept in the workspace's own state
	rows, _ = w.n.App.Coding.Store().List(ctx, w.ses.ID)
	assert.Equal(t, coding.HostProvisioning, rows[0].Host.State, "the call asked for the host")
	w.n.Clock.Advance(10 * time.Second)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { return len(w.results()) >= 2 })
	res := w.results()
	require.Len(t, res, 2)
	assert.NotContains(t, res[1], "unavailable", "the call was answered with the host's result")
	assert.NotContains(t, res[1], "stopped")
	assert.Equal(t, 1, w.prov.Calls(provision.OpStart))
	rows, _ = w.n.App.Coding.Store().List(ctx, w.ses.ID)
	assert.Equal(t, coding.HostOpen, rows[0].Host.State)
}

// onTheMemoryBackend is a coding section with the environment's setting that puts its workspaces on the
// memory provisioner, as an operator's puts them on Docker: the node's own wiring decides, not a test's seam.
func onTheMemoryBackend(t *testing.T, section string) json.RawMessage {
	t.Helper()
	var sec map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(section), &sec))
	ws := map[string]any{}
	if raw, ok := sec["workspace"]; ok {
		require.NoError(t, json.Unmarshal(raw, &ws))
	}
	ws["provisioner"] = provision.MemoryBackend
	raw, err := json.Marshal(ws)
	require.NoError(t, err)
	sec["workspace"] = raw
	out, err := json.Marshal(sec)
	require.NoError(t, err)
	return out
}
