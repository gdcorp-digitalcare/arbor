package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Found by the e2e (06-team on Postgres): a step commit the store refused
// (a deadlock victim) lost the step, and the turn that resumed it did not
// redo it. A child whose second model response was lost resumed into an
// empty boot step and never reported; a parent whose final step (the join's
// state and deadline wake) was lost asked the model again after the join
// and sent "(waiting)" to the user. A failed commit takes the crash path:
// the lease is released, the next claim resumes from the last committed
// step, and the behavior redoes what was lost, respecting a call that
// ended the turn. These run the seed team app on the in-memory stores with
// one commit failed on demand.

// cfTeam is the seed team app booted on the in-memory stores, the scripted
// model, and the real TypeScript host and loop.
type cfTeam struct {
	t     *testing.T
	ctx   context.Context
	app   *arbor.App
	srv   *httptest.Server
	coord *memory.CoordinationStore
	model *scripted.Provider
	svc   string

	sessionApp            string // the session's app: its routes sit under it
	session, front, token string
}

func cfBootTeam(t *testing.T) *cfTeam {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clock := memory.NewClock(time.Now().UTC().Truncate(time.Second))
	coord := memory.NewCoordinationStore()
	arts, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
	require.NoError(t, err)
	prov := scripted.New("chat", nil)
	reg := providers.New()
	reg.Register("chat", func(model.Endpoint) (model.Provider, error) { return prov, nil })
	sdk := buildtest.SDK(t)
	a, err := arbor.New(ctx, arbor.Config{
		Secret: "cf-secret", NodeID: "node-cf", LeaseTTL: 30 * time.Second, Behavior: "script",
		Model: "scripted-1", ModelAPI: "chat", ModelBaseURL: "http://scripted.invalid", SDK: sdk,
	}, arbor.WithStores(coord, memory.NewEphemeralStore(), arts, nil), arbor.WithClock(clock), arbor.WithProviders(reg))
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Node.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-a.Node.Ready():
	case <-time.After(30 * time.Second):
		t.Fatal("node not ready")
	}
	srv := httptest.NewServer(a.Handler)
	t.Cleanup(srv.Close)
	svc, err := a.Issuer.MintUserToken(ctx, "cf-ops", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	tm := &cfTeam{t: t, ctx: ctx, app: a, srv: srv, coord: coord, model: prov, svc: svc}

	// publish examples/seed/06-team from its sources, as `arbor seed` does
	appDir := filepath.Join("examples", "seed", "06-team")
	settings, err := arbor.ReadSettingsFile(filepath.Join(appDir, "settings.yaml"))
	require.NoError(t, err)
	src, err := usecase.CollectBundleSources(appDir, "app.ts")
	require.NoError(t, err)
	var built struct {
		OK          bool              `json:"ok"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	tm.must(http.StatusOK, http.MethodPost, "/v1/admin/build", svc,
		map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &built)
	require.True(t, built.OK, "build: %s", built.Diagnostics)
	tm.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+url.PathEscape(settings.App)+"/settings/environment", svc, settings, nil)
	// sessions run a revision's settings (model.md §6): publishing the same
	// sources again snapshots the settings just put, as `arbor seed` does
	tm.must(http.StatusOK, http.MethodPost, "/v1/admin/build", svc,
		map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &built)

	tok, err := a.Issuer.MintUserToken(ctx, "cust-cf", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	var created struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Token     string            `json:"token"`
	}
	tm.must(http.StatusCreated, http.MethodPost, openPath(t, a, settings.App), tok, map[string]any{}, &created)
	if created.Token != "" {
		tok = created.Token
	}
	tm.sessionApp = settings.App
	tm.session, tm.front, tm.token = created.SessionID, created.Roots["front"], tok
	return tm
}

func (tm *cfTeam) must(want int, method, path, token string, body, out any) {
	tm.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(tm.t, err)
	req, err := http.NewRequestWithContext(tm.ctx, method, tm.srv.URL+path, bytes.NewReader(raw))
	require.NoError(tm.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := tm.srv.Client().Do(req)
	require.NoError(tm.t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	require.Equal(tm.t, want, res.StatusCode, "%s %s: %s", method, path, b.String())
	if out != nil {
		require.NoError(tm.t, json.Unmarshal(b.Bytes(), out), b.String())
	}
}

func (tm *cfTeam) say(text string) {
	tm.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+tm.sessionApp+"/sessions/"+tm.session+"/agents/"+tm.front+"/messages", tm.token,
		map[string]any{"payload": map[string]string{"text": text}}, nil)
	tm.app.Node.Kick()
}

// waitFor polls cond (kicking the node, so a released agent is reclaimed
// at once) until it holds.
func (tm *cfTeam) waitFor(what string, cond func() bool) {
	tm.t.Helper()
	// a poll of the condition, paced by a ticker (as arbortest's
	// WaitLedger): the condition decides, never the time
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			tm.t.Fatalf("timed out waiting for %s\n%s", what, tm.dump())
		}
		tm.app.Node.Kick()
		<-tick.C
	}
}

func (tm *cfTeam) agents() []domain.Agent {
	as, err := tm.coord.ListAgents(tm.ctx, tm.session)
	require.NoError(tm.t, err)
	return as
}

func (tm *cfTeam) children() []domain.Agent {
	var out []domain.Agent
	for _, a := range tm.agents() {
		if a.ParentID == tm.front {
			out = append(out, a)
		}
	}
	return out
}

// steps is every committed step of the agent, epoch by epoch.
func (tm *cfTeam) steps(id string) []domain.TurnStep {
	a, err := tm.coord.GetAgent(tm.ctx, id)
	require.NoError(tm.t, err)
	var out []domain.TurnStep
	for e := int64(1); e <= a.Epoch; e++ {
		st, err := tm.coord.LoadSteps(tm.ctx, id, e)
		require.NoError(tm.t, err)
		out = append(out, st...)
	}
	return out
}

func (tm *cfTeam) ledger() []domain.LedgerEntry {
	es, err := tm.coord.LedgerSince(tm.ctx, tm.session, 0, 10000)
	require.NoError(tm.t, err)
	return es
}

func (tm *cfTeam) dump() string {
	var b strings.Builder
	for _, a := range tm.agents() {
		b.WriteString(a.ID + " " + a.DefinitionURN + " " + string(a.Status) + "\n")
		for _, st := range tm.steps(a.ID) {
			b.WriteString("  step " + strconv.FormatInt(st.Epoch, 10) + "/" + strconv.Itoa(st.Step))
			if st.Final {
				b.WriteString(" final")
			}
			b.WriteString(" " + string(st.Entries) + "\n")
		}
	}
	return b.String()
}

// requests is the model requests made for the agent whose instructions
// start with prefix and whose newest user text contains about ("" for any).
func (tm *cfTeam) requests(prefix, about string) int {
	n := 0
	for _, r := range tm.model.Requests() {
		if strings.HasPrefix(r.Instructions, prefix) && strings.Contains(scripted.LastUserText(r), about) {
			n++
		}
	}
	return n
}

const (
	cfResearcher = "You research one question"
	cfFront      = "You are the assistant of a small bookshop"
	cfAnswer     = "War and Peace: 1869. The first English Don Quixote: Thomas Shelton."
)

// cfResponder is the 06-team scenario's model (e2e_integration_test.go):
// researchers set a status then report; the front spawns two, joins, and
// on the reports closes them and answers. gate, when set, holds every
// researcher request until it is closed.
func cfResponder(gate <-chan struct{}) scripted.Responder {
	names := []string{"tolstoy-dates", "quixote-translator"}
	calls := func(req model.Request, tool string) int {
		n := 0
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
				n++
			}
		}
		return n
	}
	return func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, cfResearcher) {
			if gate != nil {
				select {
				case <-gate:
				case <-time.After(20 * time.Second):
				}
			}
			if !scripted.CalledSinceUser(req, "set_status") {
				return scripted.Calls(scripted.Call{Name: "set_status", Args: map[string]string{"text": "checking publication dates"}})
			}
			if strings.Contains(scripted.LastUserText(req), "Peace") {
				return scripted.Text("Report: first published in full in 1869.")
			}
			return scripted.Text("Report: Thomas Shelton, 1612.")
		}
		// a report is a user message too, and both may land before the join
		// (which then waits for nothing and the turn goes on): whether they
		// are in is read off the whole request, never off the newest user
		// message
		reported := false
		for _, it := range req.Items {
			reported = reported || (it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), "Report:"))
		}
		if calls(req, "join") > 0 && reported {
			if calls(req, "close") == 0 {
				return scripted.Calls(scripted.Call{Name: "close", Args: map[string]any{"child_ids": names}})
			}
			return scripted.Text(cfAnswer)
		}
		switch {
		case calls(req, "spawn") == 0:
			return scripted.Calls(
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "researcher", "name": names[0], "task": "When was War and Peace published?"}},
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "researcher", "name": names[1], "task": "Who translated the first English Don Quixote?"}},
			)
		case !scripted.CalledSinceUser(req, "join"):
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": names}})
		}
		return scripted.Text("(waiting)")
	}
}

// Both researchers reported before the front's second model call: the join
// met at once and the turn went on. The responder closes them; it once read
// the join as newer than the newest user message and answered "(waiting)".
func TestCFResponderClosesWhenTheReportsLandBeforeTheJoin(t *testing.T) {
	reply := cfResponder(nil)(model.Request{Instructions: cfFront + ".", Items: []domain.Item{
		domain.UserText("When was War and Peace published, and who translated the first English Don Quixote?"),
		domain.FunctionCall("c1", "spawn", `{"template":"researcher","name":"tolstoy-dates"}`),
		domain.FunctionCall("c2", "spawn", `{"template":"researcher","name":"quixote-translator"}`),
		domain.FunctionResult("c1", "spawn", "{}"),
		domain.FunctionResult("c2", "spawn", "{}"),
		domain.UserText("[report from a1] Report: first published in full in 1869."),
		domain.UserText("[report from a2] Report: Thomas Shelton, 1612."),
		domain.FunctionCall("c3", "join", `{"child_ids":["tolstoy-dates","quixote-translator"]}`),
		domain.FunctionResult("c3", "join", "{}"),
	}})
	require.Len(t, reply.Calls, 1, "%+v", reply)
	assert.Equal(t, "close", reply.Calls[0].Name)
}

// journaled reports whether any committed step of the agent journals text.
func (tm *cfTeam) journaled(id, text string) bool {
	for _, st := range tm.steps(id) {
		if bytes.Contains(st.Entries, []byte(text)) {
			return true
		}
	}
	return false
}

// done is the scenario's end: the front answered and both children closed.
func (tm *cfTeam) done() bool {
	if !tm.journaled(tm.front, cfAnswer) {
		return false
	}
	closed := 0
	for _, c := range tm.children() {
		if c.Status == domain.AgentClosed {
			closed++
		}
	}
	return closed == 2
}

func (tm *cfTeam) crashed(id string) []domain.TurnCrashedPayload {
	var out []domain.TurnCrashedPayload
	for _, e := range tm.ledger() {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == id {
			var p domain.TurnCrashedPayload
			require.NoError(tm.t, json.Unmarshal(e.Payload, &p))
			out = append(out, p)
		}
	}
	return out
}

// (i) A child loses a non-final step (the one journaling its second model
// response, the report): the lease goes back, the next claim resumes from
// its last committed step, and the re-run asks the model again and reports.
// The child made the calls of an unbroken run plus the retried one.
func TestCommitFailureChildResumesTheLostStepAndReports(t *testing.T) {
	tm := cfBootTeam(t)
	tm.model.SetResponder(cfResponder(nil))
	tm.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return !c.Out.Done && bytes.Contains(c.Out.Recorded, []byte("Report: first published"))
	}, domain.Internal("store: deadlock detected (injected)", nil))

	tm.say("When was War and Peace published, and who translated the first English Don Quixote?")
	tm.waitFor("the combined answer and closed children", tm.done)

	var tolstoy domain.Agent
	for _, c := range tm.children() {
		if c.Name == "tolstoy-dates" {
			tolstoy = c
		}
	}
	require.NotEmpty(t, tolstoy.ID)
	assert.Equal(t, 2+1, tm.requests(cfResearcher, "Peace"), "set_status, the report, and the report again after the lost step")
	assert.Equal(t, 2, tm.requests(cfResearcher, "Don Quixote"), "the other researcher was never disturbed")
	assert.True(t, tm.journaled(tolstoy.ID, "Report: first published"), "the redone step is journaled")
	reports := 0
	for _, e := range tm.ledger() {
		if e.Entry == "message" && e.Kind == string(domain.KindChildReport) && e.FromAgent == tolstoy.ID {
			reports++
		}
	}
	assert.Equal(t, 1, reports, "the child reported, once")
	crashes := tm.crashed(tolstoy.ID)
	require.Len(t, crashes, 1, "the lost turn is on the record")
	assert.Equal(t, domain.TurnEndCrash, crashes[0].Reason, "recorded by the turn's own crash marker: a refused commit is a crash")
}

// (ii) A parent loses its final step, the one carrying the join's state and
// deadline wake: the re-run respects the join that ended the turn (no model
// call) and schedules the join's timeout; the reports then wake it as in an
// unbroken run.
func TestCommitFailureParentLosingItsJoinStepDoesNotAskTheModelAgain(t *testing.T) {
	tm := cfBootTeam(t)
	gate := make(chan struct{})
	tm.model.SetResponder(cfResponder(gate))
	tm.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == tm.front && c.Out.Done && bytes.Contains(c.Out.State, []byte(`"join"`))
	}, domain.Internal("store: deadlock detected (injected)", nil))

	tm.say("When was War and Peace published, and who translated the first English Don Quixote?")
	// The researchers are held until the front's turn is redone, so their
	// reports cannot be what ends it.
	joinWake := func() bool {
		for _, e := range tm.ledger() {
			if e.Entry == "message" && e.ToAgent == tm.front && domain.IsJoinTimeout(domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload}) {
				return true
			}
		}
		return false
	}
	tm.waitFor("the join's timeout wake", joinWake)
	front, err := tm.coord.GetAgent(tm.ctx, tm.front)
	require.NoError(t, err)
	join, pending := domain.JoinOf(front.State)
	require.True(t, pending, "the join is pending on the parent")
	assert.Len(t, join.Children, 2)
	assert.Equal(t, 2, tm.requests(cfFront, ""), "spawn, join: the redone turn did not ask the model again")
	require.Len(t, tm.crashed(tm.front), 1, "the lost turn is on the record")

	close(gate)
	tm.waitFor("the combined answer and closed children", tm.done)
	assert.Equal(t, 4, tm.requests(cfFront, ""), "spawn, join; close, answer: an unbroken run's calls")
	assert.False(t, tm.journaled(tm.front, "(waiting)"), "the model was never asked past the join")
}
