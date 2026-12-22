//go:build integration

package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	artmod "github.com/loaapp/arbor/module/artifacts"
	memmod "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The end-to-end test on the real stores: one node on Postgres (embedded)
// and Redis (miniredis), the TypeScript host, the real build pipeline, and
// a scripted model behind the real gateway. The ten seed apps are published
// from their sources through the admin API, as `arbor seed` does, and each
// README's scenario runs through the HTTP API with its assertions made on
// the session ledger.

var pgAdminURL string

func TestMain(m *testing.M) {
	// integtest.RunWithPostgres's body, with the runtime roots' check at the end
	url, stop, err := integtest.StartPostgres()
	if err != nil {
		fmt.Fprintln(os.Stderr, "postgres integration bootstrap:", err)
		os.Exit(1)
	}
	pgAdminURL = url
	code := m.Run()
	stop()
	os.Exit(runtimeRootsChecked(code))
}

// e2e is one booted system.
type e2e struct {
	t      *testing.T
	ctx    context.Context
	app    *arbor.App
	srv    *httptest.Server
	clock  *memory.Clock
	model  *scripted.Provider
	svcTok string   // service: admin read/write, publish, settings
	opened []string // the sessions the running scenario opened
}

// e2eModel is the model every agent runs on: the scripted provider,
// registered under an API name of its own (model configs are validated
// against the registry's APIs, so a registered provider is usable as is).
const (
	e2eAPI   = "scripted"
	e2eModel = "scripted-1"
)

// bootE2E boots the system on the real stores (Postgres, Redis), or with
// real false on the in-memory ones: the same scenarios on both tell a store
// difference from a runtime bug.
func bootE2E(t *testing.T, real bool) *e2e {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clock := memory.NewClock(time.Now().UTC().Truncate(time.Second))

	var coord domain.CoordinationStore = memory.NewCoordinationStore()
	var eph domain.EphemeralStore = memory.NewEphemeralStore()
	if real {
		coord = integtest.NewCoordinationStore(t, pgAdminURL)
		eph, _ = integtest.NewEphemeralStore(t, clock.Now())
	}
	arts, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
	require.NoError(t, err)

	prov := scripted.New(e2eAPI, nil)
	reg := providers.New()
	reg.Register(e2eAPI, func(model.Endpoint) (model.Provider, error) { return prov, nil })

	sdk := buildtest.SDK(t)
	cfg := arbor.Config{
		Secret: "e2e-secret", NodeID: "node-e2e", LeaseTTL: 30 * time.Second, Behavior: "script",
		Model: e2eModel, ModelAPI: e2eAPI, ModelBaseURL: "http://scripted.invalid", SDK: sdk,
		// seed 17's experiments service is a stand-in on loopback (--http-allow)
		HTTPAllow: []string{"127.0.0.0/8"},
	}
	if path := os.Getenv("ARBOR_E2E_LOG"); path != "" {
		// the node's text log, for reading a failure after the fact
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })
		cfg.LogWriter = f
	}
	a, err := arbor.New(ctx, cfg,
		arbor.WithStores(coord, eph, arts, nil),
		arbor.WithClock(clock),
		arbor.WithProviders(reg),
	)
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
	svc, err := a.Issuer.MintUserToken(ctx, "e2e-ops", domain.AudienceService, nil, 24*time.Hour)
	require.NoError(t, err)
	return &e2e{t: t, ctx: ctx, app: a, srv: srv, clock: clock, model: prov, svcTok: svc}
}

// ---- HTTP ---------------------------------------------------------------------

// call makes a request with a JSON body (nil for none) and returns the status
// and the body.
func (s *e2e) call(method, path, token string, body any, header ...string) (int, []byte) {
	s.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(s.t, err)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(s.ctx, method, s.srv.URL+path, rd)
	require.NoError(s.t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := s.srv.Client().Do(req)
	require.NoError(s.t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return res.StatusCode, b.Bytes()
}

// must calls and requires the status, decoding the body into out when given.
func (s *e2e) must(want int, method, path, token string, body, out any) {
	s.t.Helper()
	status, raw := s.call(method, path, token, body)
	require.Equal(s.t, want, status, "%s %s: %s", method, path, raw)
	if out != nil {
		require.NoError(s.t, json.Unmarshal(raw, out), string(raw))
	}
}

// mustFor is must with the service's token delegated for subject (the
// delegation authenticator: X-Arbor-On-Behalf-Of).
func (s *e2e) mustFor(want int, method, path, token, subject string, body, out any) {
	s.t.Helper()
	status, raw := s.call(method, path, token, body, auth.HeaderOnBehalfOf, subject)
	require.Equal(s.t, want, status, "%s %s for %s: %s", method, path, subject, raw)
	if out != nil {
		require.NoError(s.t, json.Unmarshal(raw, out), string(raw))
	}
}

// ---- seeding ------------------------------------------------------------------

// seed publishes every app under examples/seed as `arbor seed` does: store
// prompts, build from sources as latest, settings, and the same sources
// again so a revision snapshots the settings. It returns the app names
// by directory.
func (s *e2e) seed() map[string]string {
	s.t.Helper()
	dir := filepath.Join("examples", "seed")
	entries, err := os.ReadDir(dir)
	require.NoError(s.t, err)
	apps := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		appDir := filepath.Join(dir, e.Name())
		settings, err := arbor.ReadSettingsFile(filepath.Join(appDir, "settings.yaml"))
		require.NoError(s.t, err, e.Name())
		app := url.PathEscape(settings.App)
		if raw, err := os.ReadFile(filepath.Join(appDir, "prompts.yaml")); err == nil {
			var prompts map[string]string
			require.NoError(s.t, yaml.Unmarshal(raw, &prompts))
			ids := make([]string, 0, len(prompts))
			for id := range prompts {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+app+"/prompts/"+url.PathEscape(id), s.svcTok, map[string]string{"text": prompts[id]}, nil)
			}
		}
		src, err := usecase.CollectBundleSources(appDir, "app.ts")
		require.NoError(s.t, err)
		var res struct {
			OK          bool              `json:"ok"`
			Diagnostics []json.RawMessage `json:"diagnostics"`
			Published   *struct {
				Version string `json:"version"`
			} `json:"published"`
		}
		s.must(http.StatusOK, http.MethodPost, "/v1/admin/build", s.svcTok,
			map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &res)
		require.True(s.t, res.OK, "%s: build failed: %s", e.Name(), res.Diagnostics)
		require.NotNil(s.t, res.Published, e.Name())
		s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+app+"/settings/environment", s.svcTok, settings, nil)
		// Sessions run a revision's settings snapshot, never the live record
		// (model.md §6 "Builds, releases, revisions"): publishing the same
		// sources again, as `arbor seed` does, reuses the build and the
		// release and publishes a revision with the settings just put.
		var again struct {
			Published *struct {
				Version  string `json:"version"`
				Revision int    `json:"revision"`
			} `json:"published"`
		}
		s.must(http.StatusOK, http.MethodPost, "/v1/admin/build", s.svcTok,
			map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &again)
		require.NotNil(s.t, again.Published, e.Name())
		require.Equal(s.t, res.Published.Version, again.Published.Version, "%s: the same sources reuse the release", e.Name())
		require.Equal(s.t, 2, again.Published.Revision, "%s: r1 snapshotted no settings; r2 has them", e.Name())
		apps[e.Name()] = settings.App
	}
	require.Len(s.t, apps, 24, "the twenty-four seed apps")
	return apps
}

// ---- sessions -----------------------------------------------------------------

type session struct {
	App   string // the session's app: its routes sit under it
	ID    string
	Roots map[string]string
	Token string // the creator's token
}

// open creates a session of app as a customer and returns it with the
// customer's token.
func (s *e2e) open(app string, labels map[string]string) session {
	s.t.Helper()
	tok, err := s.app.Issuer.MintUserToken(s.ctx, "cust-"+app, domain.AudienceCustomer, nil, 24*time.Hour)
	require.NoError(s.t, err)
	var created struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Token     string            `json:"token"`
	}
	body := map[string]any{}
	if labels != nil {
		body["labels"] = labels
	}
	s.must(http.StatusCreated, http.MethodPost, openPath(s.t, s.app, app), tok, body, &created)
	if created.Token != "" {
		tok = created.Token
	}
	s.opened = append(s.opened, created.SessionID)
	// the open answers a customer the exposed roots alone
	// (docs/2026-11-06-design-exposure.md D3); the scenarios reach internal roots
	// (a watcher, a supervisor) by id, so Roots is the store's view
	agents, err := s.app.Stores.Coord.ListAgents(s.ctx, created.SessionID)
	require.NoError(s.t, err)
	roots := map[string]string{}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" {
			roots[a.Template()] = a.ID
		}
	}
	for name, id := range created.Roots {
		require.Equal(s.t, roots[name], id, "the open's %s is the store's", name)
	}
	return session{App: app, ID: created.SessionID, Roots: roots, Token: tok}
}

// say posts a user message to the session's front agent.
func (s *e2e) say(ses session, text string) {
	s.t.Helper()
	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+ses.Roots["front"]+"/messages", ses.Token,
		map[string]any{"payload": map[string]string{"text": text}}, nil)
	s.app.Node.Kick()
}

// ---- the ledger ---------------------------------------------------------------

type ledgerStep struct {
	AgentID string          `json:"agent_id"`
	Epoch   int64           `json:"epoch"`
	Step    int             `json:"step"`
	Entries json.RawMessage `json:"entries"`
	Meter   domain.Meter    `json:"meter"`
	Cost    *struct {
		LLMMicros  int64             `json:"llm_micros"`
		ToolMicros int64             `json:"tool_micros"`
		Calls      []domain.CostCall `json:"calls"` // read from the entries (domain.CallsOf)
	} `json:"cost"`
	Final bool `json:"final"`
	// Notes are the loop's notes of the step (docs/2026-10-04-design-agent.md
	// decision 3).
	Notes []domain.Note `json:"notes"`
}

type ledgerRow struct {
	Pos       int64           `json:"pos"`
	Entry     string          `json:"entry"`
	Kind      string          `json:"kind"`
	FromAgent string          `json:"from_agent"`
	ToAgent   string          `json:"to_agent"`
	Payload   json.RawMessage `json:"payload"`
	Step      *ledgerStep     `json:"step"`
}

type ledgerAgent struct {
	ID            string `json:"id"`
	ParentID      string `json:"parent_id"`
	DefinitionURN string `json:"definition_urn"`
	Status        string `json:"status"`
	Name          string `json:"name"`
	TurnCount     int    `json:"turn_count"`
	FailedTurns   int    `json:"failed_turns"`
	Parked        *struct {
		Reason string `json:"reason"`
	} `json:"parked"`
	Held []struct {
		CallID      string                `json:"call_id"`
		Reason      string                `json:"reason"`
		To          *domain.CallAddressee `json:"to"`
		Correlation string                `json:"correlation"`
	} `json:"held"`
}

type ledgerView struct {
	Session struct {
		ID     string            `json:"id"`
		Status string            `json:"status"`
		Labels map[string]string `json:"labels"`
		Params json.RawMessage   `json:"params"`
	} `json:"session"`
	Agents  []ledgerAgent `json:"agents"`
	Entries []ledgerRow   `json:"entries"`
}

// ledger reads the whole session ledger as the operator.
func (s *e2e) ledger(id string) ledgerView {
	s.t.Helper()
	ses, err := s.app.Stores.Coord.GetSession(s.ctx, id)
	require.NoError(s.t, err)
	var v ledgerView
	s.must(http.StatusOK, http.MethodGet, "/v1/apps/"+ses.App+"/sessions/"+id+"/ledger?limit=1000", s.svcTok, nil, &v)
	return v
}

// rows are the ledger rows of an entry type and kind ("" matches any).
func (v ledgerView) rows(entry, kind string) []ledgerRow {
	var out []ledgerRow
	for _, r := range v.Entries {
		if (entry == "" || r.Entry == entry) && (kind == "" || r.Kind == kind) {
			out = append(out, r)
		}
	}
	return out
}

// events are the event rows of a kind, optionally of one agent.
// events are the rows of a kind: the event rows, and for one of the
// loop's own kinds that it does not also emit, its notes on the steps that
// recorded them (docs/2026-10-04-design-agent.md decision 3), each as a row of that
// kind at its step's position.
func (v ledgerView) events(kind, agent string) []ledgerRow {
	var out []ledgerRow
	if loop, emitted := domain.IsLoopKind(kind); loop && !emitted {
		for _, r := range v.rows(domain.EntryStep, "") {
			if r.Step == nil || (agent != "" && r.Step.AgentID != agent) {
				continue
			}
			for _, n := range r.Step.Notes {
				if n.Type == domain.LoopNoteType(kind) {
					out = append(out, ledgerRow{Pos: r.Pos, Entry: "note", Kind: kind, FromAgent: r.Step.AgentID, Payload: n.Body})
				}
			}
		}
		return out
	}
	for _, r := range v.rows(domain.EntryEvent, kind) {
		if agent == "" || r.FromAgent == agent || r.ToAgent == agent {
			out = append(out, r)
		}
	}
	return out
}

// modelCalls is how many model calls the agent's committed steps counted
// on the meter (every agent's when agent is ""): the loop's, and a script
// host's ctx.llm.text, which records no item of its own.
func (v ledgerView) modelCalls(agent string) int64 {
	var n int64
	for _, r := range v.rows(domain.EntryStep, "") {
		if r.Step != nil && (agent == "" || r.Step.AgentID == agent) {
			n += r.Step.Meter.Get(domain.CounterModelCalls)
		}
	}
	return n
}

// llmCalls are the model calls the agent's committed steps recorded (every
// agent's when agent is "").
func (v ledgerView) llmCalls(agent string) []domain.CostCall {
	var out []domain.CostCall
	for _, r := range v.rows(domain.EntryStep, "") {
		if r.Step == nil || r.Step.Cost == nil || (agent != "" && r.Step.AgentID != agent) {
			continue
		}
		for _, c := range r.Step.Cost.Calls {
			if c.Kind == domain.CostKindLLM {
				out = append(out, c)
			}
		}
	}
	return out
}

// replies are the texts of the agent's reply outbox rows.
func (v ledgerView) replies(agent string) []string {
	var out []string
	for _, r := range v.rows("outbox", "reply") {
		if agent != "" && r.FromAgent != agent {
			continue
		}
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(r.Payload, &p)
		out = append(out, p.Text)
	}
	return out
}

func (v ledgerView) agent(id string) (ledgerAgent, bool) {
	for _, a := range v.Agents {
		if a.ID == id {
			return a, true
		}
	}
	return ledgerAgent{}, false
}

// dump is the ledger in one line per row, for failure messages.
func (v ledgerView) dump() string {
	var b strings.Builder
	for _, r := range v.Entries {
		p := string(r.Payload)
		if len(p) > 240 {
			p = p[:240] + "…"
		}
		extra := ""
		if r.Step != nil {
			extra = fmt.Sprintf(" step=%d/%d final=%v", r.Step.Epoch, r.Step.Step, r.Step.Final)
			if r.Step.Cost != nil {
				extra += fmt.Sprintf(" calls=%d", len(r.Step.Cost.Calls))
			}
			p = stepSummary(r.Step.Entries)
		}
		fmt.Fprintf(&b, "  %4d %-9s %-20s from=%s to=%s%s %s\n", r.Pos, r.Entry, r.Kind, r.FromAgent, r.ToAgent, extra, p)
	}
	for _, a := range v.Agents {
		fmt.Fprintf(&b, "  agent %s %s status=%s turns=%d failed=%d parked=%v\n", a.ID, a.DefinitionURN, a.Status, a.TurnCount, a.FailedTurns, a.Parked != nil)
	}
	return b.String()
}

// stepSummary is a step's journal in brief: who said what, which calls.
func stepSummary(entries json.RawMessage) string {
	var items []domain.Item
	if json.Unmarshal(entries, &items) != nil {
		return ""
	}
	var parts []string
	clip := func(s string) string {
		if len(s) > 60 {
			return s[:60] + "…"
		}
		return s
	}
	for _, it := range items {
		switch it.Kind() {
		case domain.ItemFunctionCall:
			parts = append(parts, "call:"+it.Name+clip(it.Arguments))
		case domain.ItemFunctionCallResult:
			parts = append(parts, "result:"+it.Name+"="+clip(it.OutputText()))
		case domain.ItemMessage:
			kind := ""
			if it.Arbor != nil {
				kind = it.Arbor.Kind
			}
			parts = append(parts, string(it.Role)+"("+kind+"):"+clip(it.Text()))
		default:
			parts = append(parts, string(it.Kind()))
		}
	}
	return "[" + strings.Join(parts, " | ") + "]"
}

// exchange reads a model call's exchange record.
func (s *e2e) exchange(ses session, ref string) domain.Exchange {
	s.t.Helper()
	var x domain.Exchange
	s.must(http.StatusOK, http.MethodGet, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/exchanges/"+url.PathEscape(ref), s.svcTok, nil, &x)
	return x
}

// ---- waiting ------------------------------------------------------------------

// waitFor kicks the node's poll and rechecks cond until it holds, failing
// with dump() when it does not within the deadline. advance moves the
// synthetic clock on every pass (0 leaves it): the node's retries, batch
// holds and wake timers are measured on that clock, so a scenario that
// waits on one moves time instead of sleeping on it.
func (s *e2e) waitFor(what string, advance time.Duration, cond func() bool, dump func() string) {
	s.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s:\n%s", what, dump())
		}
		if advance > 0 {
			s.advance(advance)
		}
		s.app.Node.Kick()
		<-tick.C
	}
}

// advance moves the synthetic clock and has every resident ask its wake
// policy again, as the node asks of whoever moves its clock
// (runtime.Node.WakeResidents): a moved clock sends no work notice, and a
// resident holding its lease idle waits on a real timer the jump does not
// reach, while the poll never claims a leased agent. Without it a jump past
// a message's due time is seen only once the lease lapses on the moved
// clock, and a renewal landing between the jump and the next poll holds the
// message for the whole idle hold (seen on a runner, 2026-11-20: the held
// calls' second timeout never narrated). A resident that is not yet holding
// keeps the wake (its channel holds one) and reads it when it does.
func (s *e2e) advance(d time.Duration) {
	s.clock.Advance(d)
	s.app.Node.WakeResidents()
}

// waitLedger rereads the ledger until cond holds and returns it.
func (s *e2e) waitLedger(id, what string, cond func(ledgerView) bool) ledgerView {
	s.t.Helper()
	return s.waitLedgerAdvancing(id, what, 0, cond)
}

func (s *e2e) waitLedgerAdvancing(id, what string, advance time.Duration, cond func(ledgerView) bool) ledgerView {
	s.t.Helper()
	var v ledgerView
	s.waitFor(what, advance, func() bool { v = s.ledger(id); return cond(v) }, func() string { return "ledger:\n" + v.dump() })
	return v
}

// notes is the memory module's notes of app an operator reads at query
// (session=, partition=), by key (the last of a key wins).
func (s *e2e) notes(app, query string) map[string]memmod.NoteJSON {
	s.t.Helper()
	var out struct {
		Items []memmod.NoteJSON `json:"items"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/m/memory/notes?"+query, s.svcTok, nil, &out)
	byKey := map[string]memmod.NoteJSON{}
	for _, n := range out.Items {
		byKey[n.Key] = n
	}
	return byKey
}

// waitNotes waits until cond holds of the notes at query.
func (s *e2e) waitNotes(app, query, what string, cond func(map[string]memmod.NoteJSON) bool) map[string]memmod.NoteJSON {
	s.t.Helper()
	var ns map[string]memmod.NoteJSON
	s.waitFor(what, 0, func() bool { ns = s.notes(app, query); return cond(ns) }, func() string { return fmt.Sprintf("notes: %+v", ns) })
	return ns
}

// ---- reading requests (the scripted model's side) ------------------------------

// Who is asking, by the instructions the bundle gave the agent.
func isCompaction(req model.Request) bool {
	return strings.HasPrefix(req.Instructions, "You are condensing")
}
func isSupervisor(req model.Request) bool {
	return strings.HasPrefix(req.Instructions, "You are the supervisor")
}
func isResearcher(req model.Request) bool {
	return strings.HasPrefix(req.Instructions, "You research one question")
}

// callCount is how many calls to tool the request's history holds.
func callCount(req model.Request, tool string) int {
	n := 0
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
			n++
		}
	}
	return n
}

// ---- reading the record -------------------------------------------------------

// stepItems are the journal items the agent's committed steps wrote.
func (v ledgerView) stepItems(agent string) []domain.Item {
	var out []domain.Item
	for _, r := range v.rows(domain.EntryStep, "") {
		if r.Step == nil || (agent != "" && r.Step.AgentID != agent) || len(r.Step.Entries) == 0 {
			continue
		}
		var items []domain.Item
		if json.Unmarshal(r.Step.Entries, &items) == nil {
			out = append(out, items...)
		}
	}
	return out
}

// results are the outputs of the agent's journaled calls to tool.
func (v ledgerView) results(agent, tool string) []string {
	var out []string
	for _, it := range v.stepItems(agent) {
		if it.Kind() == domain.ItemFunctionCallResult && it.Name == tool {
			out = append(out, it.OutputText())
		}
	}
	return out
}

// lastExchange is the exchange of the agent's newest model call.
func (s *e2e) lastExchange(ses session, v ledgerView, agent string) domain.Exchange {
	s.t.Helper()
	calls := v.llmCalls(agent)
	require.NotEmpty(s.t, calls, "no model call recorded for %s:\n%s", agent, v.dump())
	ref := calls[len(calls)-1].Exchange
	require.NotEmpty(s.t, ref, "the model call names its exchange")
	return s.exchange(ses, ref)
}

func exchangeInstructions(t *testing.T, x domain.Exchange) string {
	var req struct {
		Instructions string `json:"instructions"`
	}
	require.NoError(t, json.Unmarshal(x.Request, &req), string(x.Request))
	return req.Instructions
}

// ---- the scenarios -------------------------------------------------------------

func TestE2ESeedAppsOnRealStores(t *testing.T) { runSeedScenarios(t, true) }

// The same scenarios on the in-memory stores: what fails here too is not a
// store difference.
func TestE2ESeedAppsInMemory(t *testing.T) { runSeedScenarios(t, false) }

func runSeedScenarios(t *testing.T, real bool) {
	start := time.Now()
	s := bootE2E(t, real)
	apps := s.seed()
	t.Logf("booted and seeded %d apps in %s", len(apps), time.Since(start).Round(time.Millisecond))

	run := func(dir string, scenario func(app string)) {
		t.Run(dir, func(t *testing.T) {
			parent := s.t
			s.t = t
			defer func() { s.t = parent }()
			began := time.Now()
			s.opened = nil
			if os.Getenv("ARBOR_E2E_DUMP") != "" {
				// every ledger the scenario wrote, pass or fail
				defer func() {
					for _, id := range s.opened {
						t.Logf("ledger of %s:\n%s", id, s.ledger(id).dump())
					}
				}()
			}
			scenario(apps[dir])
			t.Logf("%s took %s", dir, time.Since(began).Round(time.Millisecond))
		})
	}
	run("01-echo", s.echo)
	run("02-hooks", s.hooks)
	run("03-labels", s.labels)
	run("04-memory", s.memory)
	run("05-notes", s.notesSeed)
	run("06-team", s.team)
	run("07-watcher", s.watcher)
	run("08-guarded", s.guarded)
	run("09-supervisor", s.supervisor)
	run("10-prompts", s.prompts)
	run("11-participants", s.participants)
	run("12-instances", s.instances)
	run("13-campaign", s.campaign)
	run("14-skills", s.skills)
	run("15-held-calls", s.heldCalls)
	run("16-artifacts", s.artifacts)
	run("17-router", s.router)
	run("18-run", s.runTool)
	run("19-typed-reply", s.typedReply)
	run("21-a2a", s.a2aSeed)
	t.Logf("the whole run took %s", time.Since(start).Round(time.Millisecond))
}

// 01 echo: a plain actor. A user message is one reply, its own text, and
// no model call.
func (s *e2e) echo(app string) {
	t := s.t
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("unused: an actor has no loop") })
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "Do you have any books about gardening?")
	v := s.waitLedger(ses.ID, "the reply", func(v ledgerView) bool { return len(v.replies(front)) > 0 })
	assert.Len(t, v.rows("message", "user_msg"), 1, v.dump())
	assert.Zero(t, v.modelCalls(front), "an actor calls no model:\n%s", v.dump())
	assert.Equal(t, []string{"Do you have any books about gardening?"}, v.replies(front))
}

// 02 state and a recorded call: `ping` is answered from a var with no
// model call; a real question goes to the model once, through ctx.call,
// whose result commits as a step of its own before the reply.
func (s *e2e) hooks(app string) {
	t := s.t
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("Tolstoy wrote it.") })
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "ping")
	v := s.waitLedger(ses.ID, "pong", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	assert.Equal(t, []string{"pong"}, v.replies(front))
	assert.Zero(t, v.modelCalls(""), "ping never reaches the model:\n%s", v.dump())

	s.say(ses, "Who wrote War and Peace?")
	v = s.waitLedger(ses.ID, "the model's answer", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })
	assert.Equal(t, []string{"pong", "Tolstoy wrote it."}, v.replies(front))
	assert.EqualValues(t, 1, v.modelCalls(front), "one model call in all, counted on the meter:\n%s", v.dump())

	// The recorded call is its own step, ahead of the step that replies.
	var calls []string
	for _, r := range v.rows(domain.EntryStep, "") {
		if r.Step == nil || r.Step.AgentID != front {
			continue
		}
		var entries []struct {
			Role   string `json:"role"`
			Result string `json:"result"`
		}
		_ = json.Unmarshal(r.Step.Entries, &entries)
		for _, e := range entries {
			if e.Role == "call" {
				calls = append(calls, e.Result)
				assert.False(t, r.Step.Final, "the call commits before the reply's step")
			}
		}
	}
	assert.Equal(t, []string{"Tolstoy wrote it."}, calls, v.dump())

	// Each message emits turn_done beside its reply, on the outbox.
	var done []string
	for _, r := range v.rows("outbox", "turn_done") {
		if r.FromAgent == front {
			done = append(done, string(r.Payload))
		}
	}
	require.Len(t, done, 2, "both turns emitted turn_done:\n%s", v.dump())
	assert.JSONEq(t, `{"model":false,"chars":4}`, done[0])
	assert.JSONEq(t, `{"model":true,"chars":17}`, done[1])
}

// 03 labels: the model sets sale_captured with set_label; the session's
// labels show it, and FindSessions finds the session by it.
func (s *e2e) labels(app string) {
	t := s.t
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if strings.Contains(scripted.LastUserText(req), "buy") && !scripted.CalledSinceUser(req, "set_label") {
			return scripted.Calls(scripted.Call{Name: "set_label", Args: map[string]string{"key": "sale_captured", "value": "true"}})
		}
		if strings.Contains(scripted.LastUserText(req), "buy") {
			return scripted.Text("Your order for War and Peace is placed.")
		}
		return scripted.Text("Yes, we have War and Peace.")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "Do you have War and Peace?")
	s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	s.say(ses, "I'd like to buy it")
	v := s.waitLedger(ses.ID, "the order confirmation", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })
	assert.Equal(t, "Your order for War and Peace is placed.", v.replies(front)[1])
	assert.Len(t, v.results(front, "set_label"), 1, "the set_label call is journaled:\n%s", v.dump())
	assert.Equal(t, "true", v.Session.Labels["sale_captured"], "the label committed with the call: %v", v.Session.Labels)

	var found struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/sessions?"+url.Values{"app": {app}, "label": {"sale_captured=true"}}.Encode(), s.svcTok, nil, &found)
	var ids []string
	for _, f := range found.Sessions {
		ids = append(ids, f.ID)
	}
	assert.Contains(t, ids, ses.ID, "FindSessions by label finds it")
	other := s.open(app, nil)
	s.must(http.StatusOK, http.MethodGet, "/v1/sessions?"+url.Values{"app": {app}, "label": {"sale_captured=true"}}.Encode(), s.svcTok, nil, &found)
	for _, f := range found.Sessions {
		assert.NotEqual(t, other.ID, f.ID, "a session without the label is not found by it")
	}
}

// 04 memory: remember keeps a note in the agent's working memory (the
// memory module's, session/actor, read here through its route); a long paste
// overflows maxInputTokens (4000) and the window folds into a summary; recall
// brings the remembered fact back.
func (s *e2e) memory(app string) {
	t := s.t
	const fact = "Prefers Russian novels; her name is Ada."
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		user := scripted.LastUserText(req)
		switch {
		case isCompaction(req):
			return scripted.Text("The customer introduced herself and pasted a long text about the weather to summarize.")
		case strings.Contains(user, "My name is Ada"):
			if !scripted.CalledSinceUser(req, "remember") {
				return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]string{"key": "reading", "text": fact}})
			}
			return scripted.Text("Noted, Ada.")
		case strings.Contains(user, "What did I say"):
			if !scripted.CalledSinceUser(req, "recall") {
				return scripted.Calls(scripted.Call{Name: "recall", Args: map[string]string{"key": "fact:reading"}})
			}
			return scripted.Text("You said you only read Russian novels.")
		}
		return scripted.Text("It is a long text about the weather.")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "My name is Ada and I only read Russian novels.")
	v := s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	assert.Empty(t, v.events("memory_write", ""), "the ledger records nothing for a note")
	ns := s.notes(app, "session="+ses.ID)
	require.Contains(t, ns, "reading", "remember wrote a note:\n%s", v.dump())
	assert.Equal(t, fact, ns["reading"].Text)
	assert.Equal(t, "session/actor", ns["reading"].Scope, "the agent's working memory")
	assert.Equal(t, front, ns["reading"].Owner)
	assert.Equal(t, front, ns["reading"].By)
	assert.EqualValues(t, 1, ns["reading"].Version)

	// a few pages of filler: well past 4000 tokens at a token per four characters
	filler := strings.Repeat("The weather over the moors was grey and the wind came in from the sea all afternoon. ", 220)
	s.say(ses, filler+"\nPlease summarize this.")
	s.waitLedger(ses.ID, "the summary reply", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })
	s.say(ses, "What did I say I like to read?")
	v = s.waitLedger(ses.ID, "the recall answer", func(v ledgerView) bool { return len(v.replies(front)) >= 3 })

	assert.NotEmpty(t, v.events(domain.LedgerEventCompacted, ""), "the window folded (context_compacted):\n%s", v.dump())
	var summaries int
	for _, it := range v.stepItems(front) {
		if it.Arbor != nil && it.Arbor.Kind == domain.ItemKindCompaction {
			summaries++
		}
	}
	assert.Positive(t, summaries, "a summary item is journaled")
	recalled := v.results(front, "recall")
	require.Len(t, recalled, 1, "one recall:\n%s", v.dump())
	assert.Contains(t, recalled[0], fact, "recall returns the remembered text")
	assert.Equal(t, "You said you only read Russian novels.", v.replies(front)[2])
}

// 05 notes: the staff's app note (written through the memory module's
// route) and the model's tone note (remember) both reach the next request.
func (s *e2e) notesSeed(app string) {
	t := s.t
	const house = "Sign every reply with -- The Bookshop"
	const tone = "Speak formally to this customer."
	s.must(http.StatusOK, http.MethodPut, "/v1/apps/"+app+"/m/memory/notes/house_style", s.svcTok, map[string]string{"text": house}, nil)
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if strings.Contains(scripted.LastUserText(req), "formal") && !scripted.CalledSinceUser(req, "remember") {
			return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]string{"key": "tone", "text": tone}})
		}
		return scripted.Text("Certainly. -- The Bookshop")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "please be more formal from now on")
	v := s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	ns := s.notes(app, "session="+ses.ID)
	require.Contains(t, ns, "tone", "remember wrote the declared note:\n%s", v.dump())
	assert.Equal(t, tone, ns["tone"].Text)
	assert.Equal(t, "session/subtree", ns["tone"].Scope, "at its declared scope")
	assert.True(t, ns["tone"].Declared)
	assert.Equal(t, "app/all", ns["house_style"].Scope)
	assert.Contains(t, ns["house_style"].By, "operator:", "one path, one stamp of who wrote")

	s.say(ses, "Any new arrivals?")
	v = s.waitLedger(ses.ID, "the second reply", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })
	x := s.lastExchange(ses, v, front)
	assert.Contains(t, string(x.Request), tone, "the next request carries the tone note")
	assert.Contains(t, string(x.Request), house, "and the app's house_style note")
}

// 06 team: spawn twice, join, the children report, close; the children's
// rows exist and end closed, their reports are child_report messages.
func (s *e2e) team(app string) {
	t := s.t
	names := []string{"tolstoy-dates", "quixote-translator"}
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if isResearcher(req) {
			if !scripted.CalledSinceUser(req, "set_status") {
				return scripted.Calls(scripted.Call{Name: "set_status", Args: map[string]string{"text": "checking publication dates"}})
			}
			if strings.Contains(scripted.LastUserText(req), "Peace") {
				return scripted.Text("Report: first published in full in 1869.")
			}
			return scripted.Text("Report: Thomas Shelton, 1612.")
		}
		// The reports arrive as the next turn's user items after the join,
		// or, when the children were quick, in the join's own turn: the join
		// then waits for nothing and the turn goes on. Either way, once join
		// is in the history, close the researchers and answer.
		if callCount(req, "join") > 0 {
			if callCount(req, "close") == 0 {
				return scripted.Calls(scripted.Call{Name: "close", Args: map[string]any{"child_ids": names}})
			}
			return scripted.Text("War and Peace: 1869. The first English Don Quixote: Thomas Shelton.")
		}
		switch {
		case callCount(req, "spawn") == 0:
			return scripted.Calls(
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "researcher", "name": names[0], "task": "When was War and Peace published?"}},
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "researcher", "name": names[1], "task": "Who translated the first English Don Quixote?"}},
			)
		case !scripted.CalledSinceUser(req, "join"):
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": names}})
		}
		return scripted.Text("(waiting)")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "When was War and Peace published, and who translated the first English Don Quixote?")
	v := s.waitLedger(ses.ID, "the combined answer and closed children", func(v ledgerView) bool {
		if len(v.replies(front)) == 0 {
			return false
		}
		closed := 0
		for _, a := range v.Agents {
			if a.ParentID == front && a.Status == string(domain.AgentClosed) {
				closed++
			}
		}
		return closed == 2
	})
	assert.Equal(t, []string{"War and Peace: 1869. The first English Don Quixote: Thomas Shelton."}, v.replies(front))
	var children []ledgerAgent
	for _, a := range v.Agents {
		if a.ParentID == front {
			children = append(children, a)
		}
	}
	require.Len(t, children, 2, v.dump())
	var got []string
	for _, c := range children {
		got = append(got, c.Name)
		assert.Equal(t, string(domain.AgentClosed), c.Status)
		assert.Contains(t, c.DefinitionURN, "researcher")
	}
	assert.ElementsMatch(t, names, got)
	assert.Len(t, v.events(domain.LedgerEventSpawn, ""), 2, v.dump())
	reports := v.rows("message", string(domain.KindChildReport))
	assert.Len(t, reports, 2, "each child's report is a child_report message:\n%s", v.dump())
	for _, r := range reports {
		assert.Equal(t, front, r.ToAgent)
	}
	assert.Len(t, v.results(front, "join"), 1)
	assert.Len(t, v.results(front, "close"), 1)
}

// 07 watcher: the wiretap delivers front's replies to the script-only
// watcher (an actor), which wakes on its batch window and adds them to the
// count in its state.
func (s *e2e) watcher(app string) {
	t := s.t
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("Hello from the bookshop.") })
	ses := s.open(app, nil)
	front, watcher := ses.Roots["front"], ses.Roots["watcher"]
	require.NotEmpty(t, watcher)
	s.say(ses, "hi")
	s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	s.say(ses, "anything new?")
	s.waitLedger(ses.ID, "the second reply", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })

	// The watcher is an actor: its count is its state.
	seen := func() (int, bool) {
		row, err := s.app.Stores.Coord.GetAgent(s.ctx, watcher)
		require.NoError(t, err)
		var st struct {
			Seen int `json:"seen"`
		}
		if len(row.State) == 0 {
			return 0, false
		}
		require.NoError(t, json.Unmarshal(row.State, &st), string(row.State))
		return st.Seen, true
	}
	// An actor's step journals no entries for what it consumed; the
	// ledger's processed rows name the taps it took, in order.
	watcherTaps := func(v ledgerView) []string {
		var taps []string
		for _, r := range v.rows("processed", "") {
			if r.ToAgent == watcher && (r.Kind == "heard" || r.Kind == "reply") {
				taps = append(taps, r.Kind)
			}
		}
		return taps
	}
	// The batch waits for ten taps or ten seconds: move the clock past it.
	// Wait for the taps' processed rows, which commit with the step that
	// holds the count in its state.
	var v ledgerView
	s.waitFor("the watcher's turn", time.Second, func() bool {
		v = s.ledger(ses.ID)
		return len(watcherTaps(v)) >= 4
	}, func() string {
		n, ok := seen()
		return fmt.Sprintf("seen=%d (%v)\n%s", n, ok, v.dump())
	})
	// The tap copies what front receives as well as what it sends (no
	// inbound list: the default taps the user's messages): two messages in,
	// two replies out, one batch of four.
	n, _ := seen()
	assert.Equal(t, 4, n, "two messages in and two replies out, counted")
	assert.Equal(t, []string{"heard", "reply", "heard", "reply"}, watcherTaps(v), "the watcher's turns consumed the four taps:\n%s", v.dump())
	assert.Zero(t, v.modelCalls(watcher), "the watcher never calls a model")
}

// 08 guarded: refund waits for approval (guardrail_warn, approval_requested,
// call_waiting); approving runs it and the reply follows; a second
// refund in the same turn is capped.
func (s *e2e) guarded(app string) {
	t := s.t
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		switch callCount(req, "refund") {
		case 0:
			return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]string{"order": "1042"}})
		case 1:
			if last := scripted.Last(req); last.Kind() == domain.ItemFunctionCallResult && last.Name == "refund" {
				return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]string{"order": "1043"}})
			}
		}
		return scripted.Text("Your refund for order 1042 went through.")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "I'd like a refund for order 1042")
	v := s.waitLedger(ses.ID, "the approval request", func(v ledgerView) bool {
		return len(v.events(domain.LedgerEventApprovalRequested, "")) > 0
	})
	var req struct {
		CallID string `json:"call_id"`
		Tool   string `json:"tool"`
	}
	require.NoError(t, json.Unmarshal(v.events(domain.LedgerEventApprovalRequested, "")[0].Payload, &req))
	assert.Equal(t, "refund", req.Tool)
	require.NotEmpty(t, req.CallID)
	assert.Len(t, v.rows("outbox", domain.OutboxCallWaiting), 1, "the client is told:\n%s", v.dump())
	assert.Len(t, v.events(domain.LedgerEventGuardrailWarn, ""), 1, "the warn rule records the call as it is made:\n%s", v.dump())
	fa, ok := v.agent(front)
	require.True(t, ok)
	assert.NotEmpty(t, fa.Held, "front shows the call awaiting approval")
	assert.Empty(t, v.replies(front), "nothing runs until a person answers")
	assert.Empty(t, v.results(front, "refund"), "the refund has not run")

	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+front+"/calls/"+url.PathEscape(req.CallID), ses.Token,
		map[string]any{"approved": true, "note": "ok"}, nil)
	s.app.Node.Kick()
	v = s.waitLedger(ses.ID, "the reply after approval", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	assert.Equal(t, []string{"Your refund for order 1042 went through."}, v.replies(front))
	results := v.results(front, "refund")
	require.NotEmpty(t, results, v.dump())
	assert.Contains(t, results[0], `"refunded":true`, "the approved call ran")
	assert.Contains(t, results[0], "1042")
	warns := v.events(domain.LedgerEventGuardrailWarn, "")
	require.NotEmpty(t, warns, "the warn rule records the refund:\n%s", v.dump())
	assert.Contains(t, string(warns[0].Payload), "weekly audit")
	// One refund call was made and ran: one record of it. (The call is
	// judged again when the approved call runs on the resumed turn.)
	perCall := map[string]int{}
	for _, w := range warns {
		var p struct {
			CallID string `json:"call_id"`
		}
		require.NoError(t, json.Unmarshal(w.Payload, &p))
		perCall[p.CallID]++
	}
	assert.Equal(t, map[string]int{req.CallID: 1}, perCall, "one guardrail_warn per refund call:\n%s", v.dump())
	blocks := v.events(domain.LedgerEventGuardrailBlock, "")
	require.Len(t, blocks, 1, "the second refund in the turn is capped:\n%s", v.dump())
	assert.Contains(t, string(blocks[0].Payload), "cap")
	if len(results) > 1 {
		assert.NotContains(t, results[1], `"refunded":true`, "the capped call did not run: %s", results[1])
	}
}

// 09 supervisor: `crash now` crashes the turn (turn_crashed), the retries run out
// and front parks (status parked); the supervisor wakes on the events, inspects,
// and records a supervisor.diagnosis. The parked front refuses a post, and a
// session terminate closes it.
func (s *e2e) supervisor(app string) {
	t := s.t
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	var supervisorID string
	for name, id := range ses.Roots {
		if name == "supervisor" {
			supervisorID = id
		}
	}
	require.NotEmpty(t, supervisorID, "the supervisor is a root: %v", ses.Roots)
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if isSupervisor(req) {
			switch {
			case !scripted.CalledSinceUser(req, "supervisor.inspect"):
				return scripted.Calls(scripted.Call{Name: "supervisor.inspect", Args: map[string]string{"agent_id": front}})
			case !scripted.CalledSinceUser(req, "supervisor.diagnosis"):
				return scripted.Calls(scripted.Call{Name: "supervisor.diagnosis", Args: map[string]string{
					"agent_id": front, "summary": "beforeTurn throws on the message 'crash now'", "cause": "bundle_bug", "action": "fix the hook"}})
			}
			return scripted.Text("")
		}
		return scripted.Text("Hello from the bookshop.")
	})
	s.say(ses, "hello")
	s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	s.say(ses, "crash now")
	// The supervisor is woken by the crashes as well as by the park (supervisorEvents,
	// batched five within five seconds of wall clock), so on a slow machine
	// its first batch may hold crashes alone and its first diagnosis come
	// before the park; the one this scenario reads is the park's, the first
	// diagnosis after it.
	afterPark := func(v ledgerView) []ledgerRow {
		parks := v.events(domain.LedgerEventPark, "")
		if len(parks) == 0 {
			return nil
		}
		var out []ledgerRow
		for _, d := range v.events(domain.LedgerEventSupervisorDiagnosis, "") {
			if d.Pos > parks[0].Pos {
				out = append(out, d)
			}
		}
		return out
	}
	v := s.waitLedgerAdvancing(ses.ID, "the crash, the park and the park's diagnosis", time.Second, func(v ledgerView) bool {
		return len(afterPark(v)) > 0
	})
	crashed := v.events(domain.LedgerEventTurnCrashed, "")
	assert.Len(t, crashed, 3, "a crash and its retries (lifetime.max_retries 3), each a turn_crashed row:\n%s", v.dump())
	for _, c := range crashed {
		var p domain.TurnCrashedPayload
		require.NoError(t, json.Unmarshal(c.Payload, &p))
		assert.Equal(t, domain.TurnEndCrash, p.Reason)
		assert.Contains(t, p.Error, "crash requested")
		assert.Contains(t, p.Error, "app.ts:", "the stack is in TypeScript positions")
	}
	parks := v.events(domain.LedgerEventPark, "")
	require.Len(t, parks, 1, v.dump())
	if len(crashed) > 0 {
		assert.Less(t, crashed[0].Pos, parks[0].Pos, "the crashes come before the park")
	}
	fa, ok := v.agent(front)
	require.True(t, ok)
	assert.Equal(t, string(domain.AgentParked), fa.Status, "front's status is parked")
	require.NotNil(t, fa.Parked, "front is parked")
	assert.Equal(t, "max_retries", fa.Parked.Reason, "the facts are its park event's")
	diag := afterPark(v)
	require.NotEmpty(t, diag, v.dump())
	assert.Less(t, parks[0].Pos, diag[0].Pos, "the diagnosis follows the park")
	var d domain.SupervisorDiagnosisPayload
	require.NoError(t, json.Unmarshal(diag[0].Payload, &d))
	assert.Equal(t, front, d.AgentID)
	assert.Equal(t, "bundle_bug", d.Cause)
	assert.Equal(t, supervisorID, d.By)
	assert.GreaterOrEqual(t, len(v.results(supervisorID, "supervisor.inspect")), 1, "one inspect per batch of events")

	// A parked agent takes no message: the client door refuses it.
	status, raw := s.call(http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+front+"/messages", ses.Token,
		map[string]any{"payload": map[string]string{"text": "hello?"}})
	assert.Equal(t, http.StatusConflict, status, string(raw))
	assert.Contains(t, string(raw), domain.CodeParked)
	// The way out is a terminate: parked -> closing -> closed, and the
	// session closes with its last agent.
	s.must(http.StatusAccepted, http.MethodDelete, "/v1/apps/"+ses.App+"/sessions/"+ses.ID, ses.Token, nil, nil)
	s.app.Node.Kick()
	v = s.waitLedgerAdvancing(ses.ID, "the terminate closes the parked front and the session", time.Second, func(v ledgerView) bool {
		a, ok := v.agent(front)
		return ok && a.Status == string(domain.AgentClosed) && v.Session.Status == string(domain.SessionClosed)
	})
	fa, _ = v.agent(front)
	assert.Nil(t, fa.Parked, "a closed agent carries no park")
}

// 10 prompts: the bundle ships both prompts (prompts/style.md,
// prompts/helper.md) and a session pins the shipped defaults; the store
// prompt the seed put is used only once settings override style with it
// (`store:style@latest`) and a revision is published (model.md §6
// "Prompts"). An override the store cannot resolve blocks the publish. The
// model roles the seed declares are unmapped: warnings, never a block.
func (s *e2e) prompts(app string) {
	t := s.t
	raw, err := os.ReadFile(filepath.Join("examples", "seed", "10-prompts", "prompts.yaml"))
	require.NoError(t, err)
	var store map[string]string
	require.NoError(t, yaml.Unmarshal(raw, &store))
	shipped, err := os.ReadFile(filepath.Join("examples", "seed", "10-prompts", "prompts", "style.md"))
	require.NoError(t, err)
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("Hello from the bookshop.") })

	pinned := func(ses session) map[string]domain.PinnedPrompt {
		var params domain.SessionParams
		v := s.ledger(ses.ID)
		require.NoError(t, json.Unmarshal(v.Session.Params, &params), string(v.Session.Params))
		return params.Prompts
	}
	instructionsAfterHello := func(ses session) string {
		front := ses.Roots["front"]
		s.say(ses, "hello")
		v := s.waitLedger(ses.ID, "the reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
		return exchangeInstructions(t, s.lastExchange(ses, v, front))
	}

	// No override: the shipped default, though the store has a style too.
	ses := s.open(app, nil)
	pins := pinned(ses)
	style, ok := pins["file:style"]
	require.True(t, ok, "file:style is pinned: %v", pins)
	assert.Equal(t, domain.PinnedPrompt{From: "file:prompts/style.md", Text: string(shipped)}, style)
	_, fromStore := pins["store:style"]
	assert.False(t, fromStore, "the store is never read without an override")
	helper, ok := pins["file:helper"]
	require.True(t, ok, "file:helper is pinned: %v", pins)
	assert.Contains(t, helper.Text, "You research one question")
	instr := instructionsAfterHello(ses)
	assert.True(t, strings.HasPrefix(instr, strings.TrimSpace(string(shipped))), "the instructions start with the shipped prompt:\n%s", instr)
	assert.NotContains(t, instr, "book recommendation")

	// The override, in settings only, published as a revision.
	settings, err := arbor.ReadSettingsFile(filepath.Join("examples", "seed", "10-prompts", "settings.yaml"))
	require.NoError(t, err)
	var rel struct {
		Version string `json:"version"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/admin/apps/"+app+"/releases/latest", s.svcTok, nil, &rel)
	require.NotEmpty(t, rel.Version)

	settings.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:nope@latest")}
	s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+app+"/settings/environment", s.svcTok, settings, nil)
	code, body := s.call(http.MethodPost, "/v1/admin/apps/"+app+"/revisions", s.svcTok, map[string]any{"release": rel.Version})
	require.Equal(t, http.StatusBadRequest, code, "an override the store cannot resolve blocks the publish: %s", body)
	assert.Contains(t, string(body), "prompt.style")

	settings.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@latest")}
	s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+app+"/settings/environment", s.svcTok, settings, nil)
	var pub struct {
		Warnings []domain.Detail `json:"warnings"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/admin/apps/"+app+"/revisions", s.svcTok, map[string]any{"release": rel.Version}, &pub)
	warned := map[string]string{}
	for _, w := range pub.Warnings {
		warned[w.Field] = w.Code
	}
	assert.Equal(t, "unmapped", warned["model.fast"], "the seed maps no roles: a warning, never a block: %v", pub.Warnings)

	ses = s.open(app, nil)
	pins = pinned(ses)
	assert.Equal(t, domain.PinnedPrompt{Version: 1, From: "store:style@latest", Text: store["style"]}, pins["file:style"])
	_, storeKey := pins["store:style"]
	assert.False(t, storeKey, "the pin is the declaration's, recording the pointer that chose it")
	instr = instructionsAfterHello(ses)
	assert.True(t, strings.HasPrefix(instr, strings.TrimSpace(store["style"])), "the instructions start with the store prompt:\n%s", instr)
	assert.Contains(t, instr, "book recommendation")
}

// 11 participants: the customer opens the session, an operator invites a
// staff, both speak; the front agent admits both roles, so the model reads
// who said each message (model.md §4 "Participants").
func (s *e2e) participants(app string) {
	t := s.t
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("Happy to help.") })
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "Do you have any books about gardening?")
	v := s.waitLedger(ses.ID, "the reply", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	x := s.lastExchange(ses, v, front)
	assert.Contains(t, string(x.Request), "[customer] Do you have any books about gardening?", "a two-role root names the speaker")
	row, err := s.app.Stores.Coord.GetAgent(s.ctx, front)
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), row.Principal, "the front acts for the customer who opened (principal: opener)")
	var outbox struct {
		Entries []struct {
			Kind string          `json:"kind"`
			For  string          `json:"for"`
			Data json.RawMessage `json:"payload"`
		} `json:"entries"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/outbox", ses.Token, nil, &outbox)
	var mine []string
	for _, e := range outbox.Entries {
		if e.Kind == "reply" {
			mine = append(mine, e.For)
		}
	}
	require.NotEmpty(t, mine, "she reads its reply")
	for _, f := range mine {
		assert.Equal(t, string(domain.ForParticipant("p1")), f, "its replies are for her")
	}

	staff, err := s.app.Issuer.MintUserToken(s.ctx, "emp-sam", domain.AudienceEmployee, nil, 24*time.Hour)
	require.NoError(t, err)
	var joined struct {
		Participant domain.Participant `json:"participant"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/participants", staff,
		map[string]any{"role": "staff", "subject": "emp-sam", "name": "Sam"}, &joined)
	assert.Equal(t, "staff", joined.Participant.Role)
	s.app.Node.Kick()
	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+front+"/messages", staff,
		map[string]any{"payload": map[string]string{"text": "We just got one on herb gardens."}}, nil)
	s.app.Node.Kick()
	v = s.waitLedger(ses.ID, "the staff heard", func(v ledgerView) bool {
		for _, c := range v.llmCalls(front) {
			if c.Exchange != "" && strings.Contains(string(s.exchange(ses, c.Exchange).Request), "[staff Sam] We just got one on herb gardens.") {
				return true
			}
		}
		return false
	})
	assert.NotEmpty(t, v.events(domain.LedgerEventParticipantJoined, ""), v.dump())
}

// 12 instances: the creator runs the table as dm; two players join and
// each posts to whisper by name, which opens an instance per player (model.md
// §4 "Route modes"); each player sees only its own; the table, a singleton
// admitting both roles, hears both players by name.
func (s *e2e) instances(app string) {
	t := s.t
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("The torchlight flickers.") })
	ses := s.open(app, nil)
	table := ses.Roots["table"]
	require.NotEmpty(t, table, "the singleton has a row from creation")
	_, hasWhisper := ses.Roots["whisper"]
	assert.False(t, hasWhisper, "an instanced root has none until someone addresses it")

	players := map[string]string{}
	for _, name := range []string{"Ann", "Bob"} {
		tok, err := s.app.Issuer.MintUserToken(s.ctx, "player-"+name, domain.AudienceCustomer, nil, 24*time.Hour)
		require.NoError(t, err)
		var joined struct {
			Participant domain.Participant `json:"participant"`
		}
		s.must(http.StatusCreated, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/participants", tok, map[string]any{"role": "player", "name": name}, &joined)
		assert.Equal(t, "player", joined.Participant.Role)
		players[joined.Participant.ID] = tok
	}
	require.Len(t, players, 2)

	whispers := map[string]string{} // participant -> instance id
	for pid, tok := range players {
		var posted struct {
			AgentID string `json:"agent_id"`
		}
		s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/roots/whisper/messages", tok,
			map[string]any{"payload": map[string]string{"text": "Psst, is there treasure here?"}}, &posted)
		require.NotEmpty(t, posted.AgentID)
		whispers[pid] = posted.AgentID
		s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/roots/table/messages", tok,
			map[string]any{"payload": map[string]string{"text": "I light a torch."}}, nil)
	}
	s.app.Node.Kick()
	require.Len(t, whispers, 2)
	for pid, id := range whispers {
		row, err := s.app.Stores.Coord.GetAgent(s.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, domain.ParticipantPrincipal(pid), row.Principal, "a player's line acts for its player")
	}
	if row, err := s.app.Stores.Coord.GetAgent(s.ctx, table); assert.NoError(t, err) {
		assert.Equal(t, domain.AppPrincipal(), row.Principal, "the shared table acts for the app")
	}
	ids := []string{}
	for _, id := range whispers {
		ids = append(ids, id)
	}
	assert.NotEqual(t, ids[0], ids[1], "two players, two instances")

	// Each player sees only its own instance.
	for pid, tok := range players {
		var read struct {
			Session struct {
				Instances map[string][]struct {
					Key     string `json:"key"`
					AgentID string `json:"agent_id"`
				} `json:"instances"`
				Me struct {
					Instances map[string]string `json:"instances"`
				} `json:"me"`
			} `json:"session"`
		}
		s.must(http.StatusOK, http.MethodGet, "/v1/apps/"+ses.App+"/sessions/"+ses.ID, tok, nil, &read)
		require.Len(t, read.Session.Instances["whisper"], 1, "a player sees its own whisper only")
		assert.Equal(t, pid, read.Session.Instances["whisper"][0].Key)
		assert.Equal(t, whispers[pid], read.Session.Instances["whisper"][0].AgentID)
		assert.Equal(t, pid, read.Session.Me.Instances["whisper"])
		other := ""
		for p, id := range whispers {
			if p != pid {
				other = id
			}
		}
		status, _ := s.call(http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+other+"/messages", tok, map[string]any{"payload": map[string]string{"text": "peek"}})
		assert.Equal(t, http.StatusForbidden, status, "never another player's whisper, even by id")
	}

	v := s.waitLedger(ses.ID, "both whispers answered and the table heard both players", func(v ledgerView) bool {
		for _, id := range whispers {
			if len(v.replies(id)) < 1 {
				return false
			}
		}
		heard := map[string]bool{}
		for _, c := range v.llmCalls(table) {
			if c.Exchange == "" {
				continue
			}
			req := string(s.exchange(ses, c.Exchange).Request)
			for _, name := range []string{"Ann", "Bob"} {
				if strings.Contains(req, "[player "+name+"] I light a torch.") {
					heard[name] = true
				}
			}
		}
		return heard["Ann"] && heard["Bob"]
	})
	opened := v.events(domain.LedgerEventInstanceOpened, "")
	assert.Len(t, opened, 2, v.dump())
	for _, a := range v.Agents {
		for pid, id := range whispers {
			if a.ID == id {
				assert.Equal(t, "whisper["+pid+"]", a.Name)
			}
		}
	}
}

// 13 campaign: evenings of one campaign share the partition's notes. The
// table of the first evening writes the world, a player's whisper the
// narrators' secrets; a second evening of the same campaign reads both, an
// NPC the table spawns there reads the world and not the secrets, an
// evening of another campaign reads neither, and an anonymous caller may
// not choose a campaign.
func (s *e2e) campaign(app string) {
	t := s.t
	const world = "The river froze on the night the bell fell silent."
	const secret = "Ann plans to steal the temple bell."
	const npcLine = "Welcome, traveller. Mind the ice."
	isTable := func(req model.Request) bool {
		return strings.HasPrefix(req.Instructions, "You are the game master of a long-running campaign")
	}
	isWhisper := func(req model.Request) bool {
		return strings.HasPrefix(req.Instructions, "You are the game master, in a private line")
	}
	isNPC := func(req model.Request) bool { return strings.HasPrefix(req.Instructions, "You voice one character") }
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		last := scripted.LastUserText(req)
		switch {
		case isNPC(req):
			return scripted.Text(npcLine)
		case isWhisper(req):
			if strings.Contains(last, "steal") && !scripted.CalledSinceUser(req, "remember") {
				return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]string{"key": "secrets", "text": secret}})
			}
			return scripted.Text("Your secret is safe with me.")
		case isTable(req):
			if strings.Contains(last, "river") && !scripted.CalledSinceUser(req, "remember") {
				return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]string{"key": "world", "text": world}})
			}
			// the report is a user message too: it arrives as the next
			// turn's after the join, or, when the innkeeper was quick,
			// before the join (which then waits for nothing and the turn
			// goes on). Either way, once join is in the history, relay the
			// line; what was asked is read off the whole request.
			if callCount(req, "join") > 0 {
				return scripted.Text("The innkeeper says: " + npcLine)
			}
			asked := false
			for _, it := range req.Items {
				asked = asked || (it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), "innkeeper"))
			}
			if asked {
				if callCount(req, "spawn") == 0 {
					return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "npc", "name": "innkeeper", "task": "Voice the innkeeper greeting newcomers."}})
				}
				return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"innkeeper"}}})
			}
			return scripted.Text("The torchlight flickers.")
		}
		return scripted.Text("ok")
	})

	type opened struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
		Partition string            `json:"partition"`
	}
	openEvening := func(campaign string) opened {
		var o opened
		s.must(http.StatusCreated, http.MethodPost, openPath(s.t, s.app, app), s.svcTok, map[string]any{"params": map[string]string{"campaign": campaign}}, &o)
		s.opened = append(s.opened, o.SessionID)
		assert.Equal(t, campaign, o.Partition, "the create answer names the partition")
		return o
	}
	atTable := func(o opened, text string) {
		s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+app+"/sessions/"+o.SessionID+"/roots/table/messages", s.svcTok, map[string]any{"payload": map[string]string{"text": text}}, nil)
		s.app.Node.Kick()
	}
	requestOf := func(ses string, v ledgerView, agent string) string {
		x := s.lastExchange(session{App: app, ID: ses}, v, agent)
		return string(x.Request)
	}

	// an untrusted caller never chooses a campaign
	status, raw := s.call(http.MethodPost, openPath(s.t, s.app, app), "", map[string]any{"params": map[string]string{"campaign": "ashfall"}})
	assert.Equal(t, http.StatusForbidden, status, "an anonymous caller supplying the campaign: %s", raw)

	// the first evening: the table settles the world, a player's whisper keeps a secret
	first := openEvening("ashfall")
	ann, err := s.app.Issuer.MintUserToken(s.ctx, "player-ann", domain.AudienceCustomer, nil, 24*time.Hour)
	require.NoError(t, err)
	s.must(http.StatusCreated, http.MethodPost, "/v1/apps/"+app+"/sessions/"+first.SessionID+"/participants", ann, map[string]any{"role": "player", "name": "Ann"}, nil)
	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+app+"/sessions/"+first.SessionID+"/roots/whisper/messages", ann,
		map[string]any{"payload": map[string]string{"text": "Tonight I will steal the bell."}}, nil)
	atTable(first, "Let it be known: the river froze.")
	ns := s.waitNotes(app, "partition=ashfall", "the world and the secret written", func(ns map[string]memmod.NoteJSON) bool {
		return ns["world"].Text != "" && ns["secrets"].Text != ""
	})
	v := s.waitLedger(first.SessionID, "the table's reply", func(v ledgerView) bool { return len(v.replies(first.Roots["table"])) >= 1 })
	scopes := map[string]string{}
	for k, n := range ns {
		scopes[k] = n.Scope + "@" + n.Partition
	}
	assert.Equal(t, map[string]string{"world": "partition/all@ashfall", "secrets": "partition/narrator@ashfall"}, scopes, v.dump())

	// the second evening of the same campaign reads both; its NPC only the world
	second := openEvening("ashfall")
	table2 := second.Roots["table"]
	atTable(second, "A stranger enters. I talk to the innkeeper.")
	v = s.waitLedger(second.SessionID, "the innkeeper's line relayed", func(v ledgerView) bool {
		for _, r := range v.replies(table2) {
			if strings.Contains(r, npcLine) {
				return true
			}
		}
		return false
	})
	req := requestOf(second.SessionID, v, table2)
	assert.Contains(t, req, world, "the second evening's table reads the world")
	assert.Contains(t, req, secret, "and the narrators' secret")
	var npcID string
	for _, a := range v.Agents {
		if a.ParentID == table2 && strings.Contains(a.DefinitionURN, ":npc:") {
			npcID = a.ID
		}
	}
	require.NotEmpty(t, npcID, v.dump())
	npcReq := requestOf(second.SessionID, v, npcID)
	assert.Contains(t, npcReq, world, "an NPC child reads the campaign's world")
	assert.NotContains(t, npcReq, secret, "and never the narrators' secrets")

	// another campaign reads neither
	other := openEvening("redmoor")
	atTable(other, "We arrive at the crossroads.")
	v = s.waitLedger(other.SessionID, "redmoor's first reply", func(v ledgerView) bool { return len(v.replies(other.Roots["table"])) >= 1 })
	req = requestOf(other.SessionID, v, other.Roots["table"])
	assert.NotContains(t, req, world)
	assert.NotContains(t, req, secret)

	// the operator's views
	var parts struct {
		Partitions []domain.PartitionSummary `json:"partitions"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/admin/apps/"+url.PathEscape(app)+"/partitions", s.svcTok, nil, &parts)
	require.Len(t, parts.Partitions, 2, "%+v", parts)
	assert.Equal(t, "ashfall", parts.Partitions[0].Partition)
	assert.Equal(t, 2, parts.Partitions[0].Sessions)
	assert.Equal(t, 2, parts.Partitions[0].Notes)
	assert.Equal(t, "redmoor", parts.Partitions[1].Partition)
	assert.Equal(t, 1, parts.Partitions[1].Sessions)
	var found struct {
		Sessions []struct {
			ID        string `json:"id"`
			Partition string `json:"partition"`
		} `json:"sessions"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/sessions?app="+url.QueryEscape(app)+"&partition=ashfall", s.svcTok, nil, &found)
	require.Len(t, found.Sessions, 2)
	for _, x := range found.Sessions {
		assert.Equal(t, "ashfall", x.Partition)
	}
	got := map[string]string{}
	for k, n := range s.notes(app, "partition=ashfall") {
		if n.Across == memmod.AcrossPartition {
			got[k] = n.Scope
		}
	}
	assert.Equal(t, map[string]string{"world": "partition/all", "secrets": "partition/narrator"}, got, "the module's route lists the partition's notes")
}

// 14 skills: the narrator lists its skills and loads combat; the next
// request carries the [skill: combat] block in its dynamic tail (never in the
// instructions) and offers strike; it searches the rule book, strikes, and
// unloads combat, after which block and tool are gone. The ledger records
// skill_loaded and skill_unloaded, and search found the initiative section
// of the shipped rule book.
func (s *e2e) skills(app string) {
	t := s.t
	const narrator = "You are the narrator of a short fantasy adventure"
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if !strings.HasPrefix(req.Instructions, narrator) {
			return scripted.Text("ok")
		}
		switch {
		case !scripted.CalledSinceUser(req, "skill_list"):
			return scripted.Calls(scripted.Call{Name: "skill_list", Args: map[string]any{}})
		case !scripted.CalledSinceUser(req, "skill_load"):
			return scripted.Calls(scripted.Call{Name: "skill_load", Args: map[string]string{"name": "combat"}})
		case !scripted.CalledSinceUser(req, "search"):
			return scripted.Calls(scripted.Call{Name: "search", Args: map[string]any{"query": "initiative", "limit": 3}})
		case !scripted.CalledSinceUser(req, "strike"):
			return scripted.Calls(scripted.Call{Name: "strike", Args: map[string]int{"edge": 1, "guard": 8}})
		case !scripted.CalledSinceUser(req, "skill_unload"):
			return scripted.Calls(scripted.Call{Name: "skill_unload", Args: map[string]string{"name": "combat"}})
		}
		return scripted.Text("The goblin flees into the brambles.")
	})
	before := len(s.model.Requests())
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "A goblin leaps out of the bushes!")
	v := s.waitLedger(ses.ID, "the reply", func(v ledgerView) bool { return len(v.replies(front)) > 0 })
	assert.Equal(t, []string{"The goblin flees into the brambles."}, v.replies(front))

	var seen []model.Request
	for _, r := range s.model.Requests()[before:] {
		if strings.HasPrefix(r.Instructions, narrator) {
			seen = append(seen, r)
		}
	}
	require.Len(t, seen, 6, "list, load, search, strike, unload, reply")
	block := func(req model.Request) string {
		for _, it := range req.Items {
			if it.Role == domain.RoleSystem && strings.HasPrefix(it.Text(), "[skill: ") {
				return it.Text()
			}
		}
		return ""
	}
	// before the load: the skill tools and the doc tools are offered, strike is not, no block
	for _, r := range seen[:2] {
		assert.Empty(t, block(r))
		assert.False(t, scripted.Offers(r, "strike"))
		assert.True(t, scripted.Offers(r, "skill_load"))
		assert.True(t, scripted.Offers(r, "search"))
	}
	// loaded: the block in the tail, strike offered, the instructions unchanged
	for _, r := range seen[2:5] {
		assert.True(t, strings.HasPrefix(block(r), "[skill: combat]\nCombat is told in rounds."), block(r))
		assert.True(t, scripted.Offers(r, "strike"))
		assert.False(t, scripted.Offers(r, "forage"), "travel is not loaded")
		assert.Equal(t, seen[0].Instructions, r.Instructions, "the tail, never the instructions")
		assert.NotContains(t, r.Instructions, "Combat is told in rounds")
	}
	// unloaded: both gone
	assert.Empty(t, block(seen[5]))
	assert.False(t, scripted.Offers(seen[5], "strike"))

	// the skill_list result, the search over the shipped rule book, the strike
	list := v.results(front, "skill_list")
	require.Len(t, list, 1)
	assert.Contains(t, list[0], `"name":"combat"`)
	assert.Contains(t, list[0], `"name":"travel"`)
	found := v.results(front, "search")
	require.Len(t, found, 1)
	var search struct {
		Results []artmod.Hit `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(found[0]), &search), found[0])
	require.NotEmpty(t, search.Results)
	assert.Equal(t, "docs/rules/combat.md", search.Results[0].Ref)
	assert.Equal(t, "Combat > Initiative", search.Results[0].Section)
	struck := v.results(front, "strike")
	require.Len(t, struck, 1)
	assert.Contains(t, struck[0], `"guard":8`)

	// the ledger records the transitions
	loaded, unloaded := v.events(domain.LedgerEventSkillLoaded, front), v.events(domain.LedgerEventSkillUnloaded, front)
	require.Len(t, loaded, 1, v.dump())
	require.Len(t, unloaded, 1, v.dump())
	assert.JSONEq(t, `{"agent_id":"`+front+`","skill":"combat"}`, string(loaded[0].Payload))
	assert.JSONEq(t, `{"agent_id":"`+front+`","skill":"combat"}`, string(unloaded[0].Payload))
	row, err := s.app.Stores.Coord.GetAgent(s.ctx, front)
	require.NoError(t, err)
	loadedNow, _ := domain.SkillsOf(row.State)
	assert.Empty(t, loadedNow.Loaded, "the agent's own state: nothing loaded at the end (no fold of the entries)")
}

// 15 held calls: a refund that runs under $100 and asks for approval over
// it (approved by a service: the handler runs again with ctx.approved); a
// client tool the speaker answers (another participant is refused, 403)
// and, a second time, nobody answers before its timeout (an error result
// the model narrates); external work that returns pending and a service
// completes (a customer without the token is refused). The front agent has
// a wake batch, and every answer resumes it at once: those waits never
// advance the clock the batch is measured on.
func (s *e2e) heldCalls(app string) {
	t := s.t
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		// The newest of the customer's request and a tool's result decides
		// (the request may end with the dynamic tail, after either).
		var last domain.Item
		user := ""
		for i := len(req.Items) - 1; i >= 0; i-- {
			it := req.Items[i]
			if it.Kind() == domain.ItemFunctionCallResult {
				last = it
				break
			}
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), "Please") {
				user = it.Text()
				break
			}
		}
		if last.Kind() == domain.ItemFunctionCallResult {
			out := last.OutputText()
			switch last.Name {
			case "refund":
				return scripted.Text("Refund result: " + out)
			case "pick_delivery_slot":
				if strings.Contains(out, "error") {
					return scripted.Text("You did not pick a slot in time; I can arrange delivery by phone.")
				}
				return scripted.Text("Delivery booked: " + out)
			case "start_export":
				return scripted.Text("Your export is ready: " + out)
			case "ask_signature":
				if strings.Contains(out, "error") {
					return scripted.Text("I could not ask for a signature: " + out)
				}
				return scripted.Text("Signed: " + out)
			}
		}
		switch {
		case strings.Contains(user, "order 7"):
			return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{"order": "7", "amount": 40}})
		case strings.Contains(user, "order 8"):
			return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{"order": "8", "amount": 250}})
		case strings.Contains(user, "friday"):
			return scripted.Calls(scripted.Call{Name: "pick_delivery_slot", Args: map[string]any{"day": "friday"}})
		case strings.Contains(user, "monday"):
			return scripted.Calls(scripted.Call{Name: "pick_delivery_slot", Args: map[string]any{"day": "monday"}})
		case strings.Contains(user, "export"):
			return scripted.Calls(scripted.Call{Name: "start_export", Args: map[string]any{"format": "csv"}})
		case strings.Contains(user, "sign for"):
			who := "bo"
			if strings.Contains(user, "Zed") {
				who = "Zed"
			}
			return scripted.Calls(scripted.Call{Name: "ask_signature", Args: map[string]any{"for": who, "order": "9"}})
		}
		return scripted.Text("Happy to help.")
	})
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	base := "/v1/apps/" + ses.App + "/sessions/" + ses.ID
	// A customer message waits for the batch (2 messages or 5s): the clock
	// is advanced to let it through.
	sayBatched := func(text, what string, cond func(ledgerView) bool) ledgerView {
		s.say(ses, text)
		return s.waitLedgerAdvancing(ses.ID, what, time.Second, cond)
	}
	requested := func(v ledgerView, kind string) []map[string]any {
		var out []map[string]any
		for _, e := range v.events(kind, "") {
			var p map[string]any
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			out = append(out, p)
		}
		return out
	}
	answer := func(want int, token, callID string, body any) {
		s.must(want, http.MethodPost, base+"/agents/"+front+"/calls/"+url.PathEscape(callID), token, body, nil)
		s.app.Node.Kick()
	}

	// (a) a refund under $100 just runs; over it, the tool asks.
	v := sayBatched("Please refund order 7, it was $40", "the small refund", func(v ledgerView) bool { return len(v.replies(front)) >= 1 })
	assert.Contains(t, v.replies(front)[0], `"refunded":true`)
	assert.Empty(t, v.rows("outbox", domain.OutboxCallWaiting), "nothing waits")

	v = sayBatched("Please refund order 8, it was $250", "the approval request", func(v ledgerView) bool {
		return len(v.events(domain.LedgerEventApprovalRequested, "")) > 0
	})
	asked := requested(v, domain.LedgerEventApprovalRequested)[0]
	assert.Equal(t, "a refund of $250 is over $100", asked["prompt"], "the tool's reason")
	refundCall := asked["call_id"].(string)
	waiting := v.rows("outbox", domain.OutboxCallWaiting)
	require.Len(t, waiting, 1, v.dump())
	assert.Contains(t, string(waiting[0].Payload), `"reason":"approval"`)
	fa, _ := v.agent(front)
	require.Len(t, fa.Held, 1)
	assert.Equal(t, "approval", fa.Held[0].Reason)
	// Approvals are addressed (tasks 26): the app declares participants, so
	// an approval that names no addressee is the operators'. The customer
	// reads that it waits, on which tool and for whom, not its arguments,
	// and may not answer it.
	askedTo, _ := json.Marshal(asked["to"])
	assert.JSONEq(t, `{"operators":true}`, string(askedTo), "the request names whom it waits on")
	var custCalls struct {
		Calls []json.RawMessage `json:"calls"`
	}
	s.must(http.StatusOK, http.MethodGet, base+"/calls", ses.Token, nil, &custCalls)
	assert.Empty(t, custCalls.Calls, "the operators' approval is not listed for the customer")
	answer(http.StatusForbidden, ses.Token, refundCall, map[string]any{"approved": true})
	var custView struct {
		Agents []struct {
			ID   string `json:"id"`
			Held []struct {
				CallID    string                `json:"call_id"`
				Tool      string                `json:"tool"`
				Arguments json.RawMessage       `json:"arguments"`
				To        *domain.CallAddressee `json:"to"`
			} `json:"held"`
		} `json:"agents"`
	}
	s.must(http.StatusOK, http.MethodGet, base, ses.Token, nil, &custView)
	sawWaiting := false
	for _, a := range custView.Agents {
		for _, c := range a.Held {
			if c.CallID != refundCall {
				continue
			}
			sawWaiting = true
			assert.Equal(t, "refund", c.Tool)
			assert.Equal(t, &domain.CallAddressee{Operators: true}, c.To)
			assert.NotContains(t, string(c.Arguments), "250", "the customer reads that the refund waits, not its arguments")
		}
	}
	assert.True(t, sawWaiting, "the customer reads that a call waits, on which tool, for whom")
	answer(http.StatusAccepted, s.svcTok, refundCall, map[string]any{"approved": true, "note": "ok"})
	v = s.waitLedger(ses.ID, "the reply after approval, at once", func(v ledgerView) bool { return len(v.replies(front)) >= 2 })
	results := v.results(front, "refund")
	require.Len(t, results, 2, v.dump())
	assert.Contains(t, results[1], `"approved_by":"e2e-ops"`, "the handler ran again with the approval")
	assert.Len(t, v.events(domain.LedgerEventApprovalGranted, ""), 1)

	// (b) a client tool: the speaker answers; a friend may not.
	friend, err := s.app.Issuer.MintUserToken(s.ctx, "friend-"+app, domain.AudienceCustomer, nil, 24*time.Hour)
	require.NoError(t, err)
	var bo struct {
		Participant struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
		} `json:"participant"`
	}
	s.must(http.StatusCreated, http.MethodPost, base+"/participants", friend, map[string]any{"role": "friend", "name": "Bo"}, &bo)
	require.NotEmpty(t, bo.Participant.ID)
	v = sayBatched("Please deliver order 9 on friday", "the client call", func(v ledgerView) bool {
		return len(requested(v, domain.LedgerEventCallRequested)) >= 1
	})
	req := requested(v, domain.LedgerEventCallRequested)[0]
	assert.Equal(t, "client", req["reason"])
	slotCall := req["call_id"].(string)
	var listed struct {
		Calls []struct {
			AgentID string                `json:"agent_id"`
			CallID  string                `json:"call_id"`
			Reason  string                `json:"reason"`
			To      *domain.CallAddressee `json:"to"`
			Params  json.RawMessage       `json:"params"`
		} `json:"calls"`
	}
	s.must(http.StatusOK, http.MethodGet, base+"/calls", ses.Token, nil, &listed)
	require.Len(t, listed.Calls, 1, "the customer finds what waits on them")
	assert.Equal(t, slotCall, listed.Calls[0].CallID)
	require.NotNil(t, listed.Calls[0].To)
	assert.NotEmpty(t, listed.Calls[0].To.Participant, "addressed to the speaker")
	assert.Contains(t, string(listed.Calls[0].Params), `"day"`, "the tool's params, for the client's form")
	s.must(http.StatusOK, http.MethodGet, base+"/calls", friend, nil, &listed)
	assert.Empty(t, listed.Calls, "nothing waits on the friend")
	answer(http.StatusForbidden, friend, slotCall, map[string]any{"result": map[string]string{"slot": "sat-10"}})
	answer(http.StatusAccepted, ses.Token, slotCall, map[string]any{"result": map[string]string{"slot": "fri-09"}})
	v = s.waitLedger(ses.ID, "the booked delivery, at once", func(v ledgerView) bool {
		for _, r := range v.replies(front) {
			if strings.Contains(r, "Delivery booked") {
				return true
			}
		}
		return false
	})
	assert.Contains(t, v.results(front, "pick_delivery_slot")[0], "fri-09")
	answered := requested(v, domain.LedgerEventCallAnswered)
	require.Len(t, answered, 1)
	assert.Equal(t, "result", answered[0]["kind"])

	// ...and a second time nobody answers within its ten minutes.
	v = sayBatched("Please deliver order 9 on monday instead", "the second client call", func(v ledgerView) bool {
		return len(requested(v, domain.LedgerEventCallRequested)) >= 2
	})
	// Past the ten minutes at once, then wait on the turn with the clock
	// still: a clock that keeps jumping a minute per poll outruns the
	// lease of the turn that narrates the timeout, and every poll then
	// reclaims its unfinished turn (docs/model.md §2.3) before it commits.
	s.advance(11 * time.Minute)
	v = s.waitLedger(ses.ID, "the timeout narrated", func(v ledgerView) bool {
		for _, r := range v.replies(front) {
			if strings.Contains(r, "did not pick a slot") {
				return true
			}
		}
		return false
	})
	assert.Len(t, v.events(domain.LedgerEventCallTimedOut, ""), 1)
	slots := v.results(front, "pick_delivery_slot")
	require.Len(t, slots, 2)
	assert.Contains(t, slots[1], "timed out", "the timeout is the call's error result")

	// (c) external work: pending, completed by a service.
	v = sayBatched("Please export my orders", "the export", func(v ledgerView) bool {
		return len(requested(v, domain.LedgerEventCallRequested)) >= 3
	})
	ext := requested(v, domain.LedgerEventCallRequested)[2]
	assert.Equal(t, "external", ext["reason"])
	assert.Contains(t, ext["correlation"], "export-csv-")
	exportCall := ext["call_id"].(string)
	answer(http.StatusForbidden, ses.Token, exportCall, map[string]any{"result": map[string]string{"url": "forged"}})
	answer(http.StatusAccepted, s.svcTok, exportCall, map[string]any{"result": map[string]string{"url": "https://files.example/export.csv"}})
	v = s.waitLedger(ses.ID, "the export reply, at once", func(v ledgerView) bool {
		for _, r := range v.replies(front) {
			if strings.Contains(r, "export is ready") {
				return true
			}
		}
		return false
	})
	assert.Contains(t, v.results(front, "start_export")[0], "export.csv")
	fa, _ = v.agent(front)
	assert.Empty(t, fa.Held, "nothing waits")

	// (d) a client call addressed per call: ask_signature's `for` names Bo
	// (case-insensitively), so the call waits on Bo, not on the speaker.
	// The customer may not answer it; a service delegated for Bo may, and the
	// ledger shows Bo as the answerer and the service as who posted it. A
	// name that matches nobody fails the call with the names present.
	v = sayBatched("Please have bo sign for order 9", "the signature request", func(v ledgerView) bool {
		return len(requested(v, domain.LedgerEventCallRequested)) >= 4
	})
	sig := requested(v, domain.LedgerEventCallRequested)[3]
	assert.Equal(t, map[string]any{"participant": bo.Participant.ID}, sig["to"], "addressed by its argument")
	sigCall := sig["call_id"].(string)
	s.must(http.StatusOK, http.MethodGet, base+"/calls", friend, nil, &listed)
	require.Len(t, listed.Calls, 1, "Bo finds what waits on them")
	assert.Equal(t, sigCall, listed.Calls[0].CallID)
	answer(http.StatusForbidden, ses.Token, sigCall, map[string]any{"result": map[string]string{"signature": "forged"}})
	s.mustFor(http.StatusAccepted, http.MethodPost, base+"/agents/"+front+"/calls/"+url.PathEscape(sigCall), s.svcTok, bo.Participant.Subject,
		map[string]any{"result": map[string]string{"signature": "Bo, on the tablet"}}, nil)
	s.app.Node.Kick()
	v = s.waitLedger(ses.ID, "the signature reply, at once", func(v ledgerView) bool {
		for _, r := range v.replies(front) {
			if strings.HasPrefix(r, "Signed:") {
				return true
			}
		}
		return false
	})
	answered = requested(v, domain.LedgerEventCallAnswered)
	last := answered[len(answered)-1]
	assert.Equal(t, sigCall, last["call_id"])
	assert.Equal(t, bo.Participant.Subject, last["by"], "answered as Bo")
	assert.Equal(t, "e2e-ops", last["posted_by"], "posted by the service")

	v = sayBatched("Please have Zed sign for order 9", "the unknown signer", func(v ledgerView) bool {
		for _, r := range v.replies(front) {
			if strings.HasPrefix(r, "I could not ask for a signature") {
				return true
			}
		}
		return false
	})
	sigs := v.results(front, "ask_signature")
	require.Len(t, sigs, 2, v.dump())
	assert.Contains(t, sigs[1], `\"Zed\" names no participant present`)
	assert.Contains(t, sigs[1], "Bo ("+bo.Participant.ID+", friend)", "the error names who is present")
	assert.Len(t, requested(v, domain.LedgerEventCallRequested), 4, "nothing is held for Zed")
}

// callsSinceUser is the tool calls the model made after the newest user
// message, in order.
func callsSinceUser(req model.Request) []string {
	var out []string
	for i := len(req.Items) - 1; i >= 0; i-- {
		it := req.Items[i]
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
			break
		}
		if it.Kind() == domain.ItemFunctionCall {
			out = append([]string{it.Name}, out...)
		}
	}
	return out
}

// rawCall is call with a raw body and extra headers, answering the status,
// the headers and the body.
func (s *e2e) rawCall(method, path, token, body string, headers map[string]string) (int, http.Header, []byte) {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.ctx, method, s.srv.URL+path, strings.NewReader(body))
	require.NoError(s.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := s.srv.Client().Do(req)
	require.NoError(s.t, err)
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return res.StatusCode, res.Header, b.Bytes()
}

// 16 artifacts: the table writes a player's sheet (owned by the player) and
// a handout; a "damage" turn reads the sheet (the content in that turn
// only, a placeholder in the journal), patches hp (version 2, the patch in
// artifact_written), is refused a patch the schema forbids (the tool error
// names the field) and a stale if_version, pins the sheet (the next
// request's tail shows it, and after another patch its new value) and
// searches the handouts. Over the artifacts module's routes the owner reads
// and patches her sheet (If-Match), another player reads nothing of it
// (404) and writes nothing (403); the next request's pin shows the owner's
// version. A second evening of the campaign reads the sheet, an evening of
// another campaign does not. The pin is the table's state. An operator's
// write is idempotent on its Idempotency-Key and lands in no ledger. A
// player searches the handouts and lists what they own (mine=1); the first
// evening ends, and Ana's edit at the campaign's scope lands (a version
// naming her, no session, the patch on the row, nothing in the ledger),
// which the second evening's table reads next.
func (s *e2e) artifacts(app string) {
	t := s.t
	const tableIs = "You are the game master of a long-running campaign, narrating for the whole table."
	var anaID string
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if !strings.HasPrefix(req.Instructions, tableIs) {
			return scripted.Text("ok")
		}
		last, done := scripted.LastUserText(req), callsSinceUser(req)
		step := func(calls ...scripted.Call) scripted.Reply {
			if len(done) < len(calls) {
				return scripted.Calls(calls[len(done)])
			}
			return scripted.Text("Noted.")
		}
		switch {
		case strings.Contains(last, "joins the party"):
			return step(
				scripted.Call{Name: "artifact_write", Args: map[string]any{"kind": "sheet", "name": "Ana", "owner": anaID,
					"content": map[string]any{"name": "Ana", "hp": 12, "stats": map[string]int{"might": 1, "wits": 2, "grace": 3}, "inventory": []string{"rope"}}}},
				scripted.Call{Name: "artifact_write", Args: map[string]any{"kind": "handout", "name": "map-of-the-vale",
					"content": "# The Vale\n\nOrchards on both banks of a slow river.\n\n## The Old Mill\n\nThe mill wheel turns at night, though nobody works it."}},
			)
		case strings.Contains(last, "goblin hits Ana"):
			return step(
				scripted.Call{Name: "read", Args: map[string]any{"ref": "sheet/Ana"}},
				scripted.Call{Name: "artifact_patch", Args: map[string]any{"kind": "sheet", "name": "Ana", "patch": map[string]int{"hp": 7}}},
				scripted.Call{Name: "artifact_patch", Args: map[string]any{"kind": "sheet", "name": "Ana", "patch": map[string]int{"hp": -2}}},
				scripted.Call{Name: "artifact_patch", Args: map[string]any{"kind": "sheet", "name": "Ana", "patch": map[string]int{"hp": 6}, "if_version": 1}},
				scripted.Call{Name: "artifact_pin", Args: map[string]any{"kind": "sheet", "name": "Ana"}},
				scripted.Call{Name: "artifact_patch", Args: map[string]any{"kind": "sheet", "name": "Ana", "patch": map[string]int{"hp": 5}}},
				scripted.Call{Name: "search", Args: map[string]any{"query": "mill wheel night", "in": []string{"handout"}}},
			)
		case strings.Contains(last, "check on Ana"), strings.Contains(last, "Who is in the party"):
			return step(scripted.Call{Name: "read", Args: map[string]any{"ref": "sheet/Ana"}})
		case strings.Contains(last, "glares at Ana"):
			// the live run's mistakes: if_version as a string, and a patch
			// that changes nothing
			return step(scripted.Call{Name: "artifact_patch", Args: map[string]any{"kind": "sheet", "name": "Ana", "patch": map[string]int{"hp": 5}, "if_version": "4"}})
		}
		return scripted.Text("The fire crackles.")
	})
	type opened struct {
		SessionID string            `json:"session_id"`
		Roots     map[string]string `json:"roots"`
	}
	openEvening := func(campaign string) opened {
		var o opened
		s.must(http.StatusCreated, http.MethodPost, openPath(s.t, s.app, app), s.svcTok, map[string]any{"params": map[string]string{"campaign": campaign}}, &o)
		s.opened = append(s.opened, o.SessionID)
		return o
	}
	atTable := func(o opened, text string) {
		s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+app+"/sessions/"+o.SessionID+"/roots/table/messages", s.svcTok, map[string]any{"payload": map[string]string{"text": text}}, nil)
		s.app.Node.Kick()
	}
	tableRequests := func(from int) []model.Request {
		var out []model.Request
		for _, r := range s.model.Requests()[from:] {
			if strings.HasPrefix(r.Instructions, tableIs) {
				out = append(out, r)
			}
		}
		return out
	}
	pinBlock := func(req model.Request) string {
		for _, it := range req.Items {
			if it.Role == domain.RoleSystem && strings.HasPrefix(it.Text(), "[artifact: ") {
				return it.Text()
			}
		}
		return ""
	}
	resultOf := func(req model.Request, tool string) string {
		out := ""
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult && it.Name == tool {
				out = it.OutputText()
			}
		}
		return out
	}

	first := openEvening("vale")
	table := first.Roots["table"]
	player := func(subject string) (string, string) {
		tok, err := s.app.Issuer.MintUserToken(s.ctx, subject, domain.AudienceCustomer, nil, 24*time.Hour)
		require.NoError(t, err)
		var joined struct {
			Participant domain.Participant `json:"participant"`
		}
		s.must(http.StatusCreated, http.MethodPost, "/v1/apps/"+app+"/sessions/"+first.SessionID+"/participants", tok, map[string]any{"role": "player"}, &joined)
		return tok, joined.Participant.ID
	}
	ana, anaPID := player("player-ana")
	bo, _ := player("player-bo")
	anaID = anaPID
	// the joins reach the table through its binding to the session's facts
	// (a client_event to its behavior): their turn runs first, so a later
	// turn never takes them with the message it is waiting on
	s.app.Node.Kick()
	s.waitLedger(first.SessionID, "the joins' turn", func(v ledgerView) bool {
		steps := v.rows("step", "")
		return len(v.rows("processed", domain.LedgerEventParticipantJoined)) >= 2 && steps[len(steps)-1].Step != nil && steps[len(steps)-1].Step.Final
	})
	base := len(s.ledger(first.SessionID).replies(table))

	// the sheet and the handout: version 1 each, the sheet owned by Ana
	atTable(first, "Ana joins the party: make her sheet and hand out the map of the vale.")
	v := s.waitLedger(first.SessionID, "the sheet and the handout written", func(v ledgerView) bool { return len(v.replies(table)) >= base+1 })
	written := v.events(artmod.EventWritten, "")
	require.Len(t, written, 2, v.dump())
	var w1 artmod.Event
	require.NoError(t, json.Unmarshal(written[0].Payload, &w1))
	assert.Equal(t, artmod.Event{AgentID: table, Kind: "sheet", Name: "Ana", Scope: "partition:vale", Version: 1, Ref: w1.Ref, Bytes: w1.Bytes, By: table, Owner: "player-ana", Partition: "vale"}, w1)

	// the damage turn
	before := len(s.model.Requests())
	atTable(first, "A goblin hits Ana for 5.")
	v = s.waitLedger(first.SessionID, "the damage turn", func(v ledgerView) bool { return len(v.replies(table)) >= base+2 })
	seen := tableRequests(before)
	require.Len(t, seen, 8, "read, patch, bad patch, stale patch, pin, patch, search, reply")
	assert.Contains(t, resultOf(seen[1], "read"), `"hp":12`, "the turn that read the sheet has its content")
	assert.Contains(t, resultOf(seen[3], "artifact_patch"), "hp must be at least 0", "the schema refuses, naming the field")
	assert.Contains(t, resultOf(seen[4], "artifact_patch"), "is at version 2, not 1", "a stale if_version is a conflict")
	assert.Empty(t, pinBlock(seen[4]), "not pinned yet")
	assert.True(t, strings.HasPrefix(pinBlock(seen[5]), "[artifact: sheet/Ana@2]\n"), pinBlock(seen[5]))
	assert.Contains(t, pinBlock(seen[5]), `"hp":7`, "the pin shows the latest version")
	assert.True(t, strings.HasPrefix(pinBlock(seen[6]), "[artifact: sheet/Ana@3]\n"), "after another patch the tail shows the new value: %s", pinBlock(seen[6]))
	assert.Contains(t, pinBlock(seen[6]), `"hp":5`)
	var found struct {
		Results []artmod.Hit `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(resultOf(seen[7], "search")), &found), resultOf(seen[7], "search"))
	require.NotEmpty(t, found.Results)
	assert.Equal(t, artmod.Hit{Source: "handout", Ref: "handout/map-of-the-vale@1", Section: "The Vale > The Old Mill", Snippet: found.Results[0].Snippet, Score: found.Results[0].Score}, found.Results[0])
	written = v.events(artmod.EventWritten, "")
	require.Len(t, written, 4, "two patches landed: %s", v.dump())
	var w2 artmod.Event
	require.NoError(t, json.Unmarshal(written[2].Payload, &w2))
	assert.Equal(t, 2, w2.Version)
	assert.JSONEq(t, `{"hp":7}`, string(w2.Patch), "the patch rides in the event")
	reads := v.results(table, "read")
	require.Len(t, reads, 1)
	var ph map[string]any
	require.NoError(t, json.Unmarshal([]byte(reads[0]), &ph), reads[0])
	assert.Equal(t, "artifact", ph["kind"], "the journal keeps a placeholder: %s", reads[0])
	assert.Equal(t, "sheet/Ana@1", ph["artifact"])
	assert.NotContains(t, ph, "content")

	// over HTTP, through the artifacts module's routes (the session's
	// scope): the owner reads and patches hers; another player reads nothing
	// of it and writes nothing (no write grant, not the owner)
	mod := "/v1/apps/" + url.PathEscape(app) + "/m/artifacts"
	inFirst := "?session=" + first.SessionID
	sheetPath := mod + "/items/sheet/Ana"
	status, hdr, body := s.rawCall(http.MethodGet, sheetPath+inFirst, ana, "", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, `"3"`, hdr.Get("ETag"))
	assert.Contains(t, string(body), `"hp":5`)
	status, _, body = s.rawCall(http.MethodGet, sheetPath+inFirst, bo, "", nil)
	assert.Equal(t, http.StatusNotFound, status, "another player reads nothing of Ana's sheet: %s", body)
	status, _, body = s.rawCall(http.MethodPatch, sheetPath+inFirst, bo, `{"hp":30}`, map[string]string{"Content-Type": "application/merge-patch+json"})
	assert.Equal(t, http.StatusForbidden, status, string(body))
	status, _, body = s.rawCall(http.MethodPatch, sheetPath+inFirst, ana, `{"inventory":["rope","lantern"]}`, map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"2"`})
	assert.Equal(t, http.StatusConflict, status, "a stale If-Match: %s", body)
	status, _, body = s.rawCall(http.MethodPatch, sheetPath+inFirst, ana, `{"inventory":["rope","lantern"]}`, map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"3"`})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Contains(t, string(body), `"version":4`)
	assert.Contains(t, string(body), `"created_by":"`+anaPID+`"`)
	type itemList struct {
		Items []struct {
			Kind, Name string
			Version    int
			Owner      string
		} `json:"items"`
	}
	var list itemList
	s.must(http.StatusOK, http.MethodGet, mod+"/items"+inFirst, bo, nil, &list)
	require.Len(t, list.Items, 1, "bo sees the handout only")
	assert.Equal(t, "handout", list.Items[0].Kind)

	// the table's next request shows the owner's version through the pin
	before = len(s.model.Requests())
	atTable(first, "We rest. Let me check on Ana.")
	s.waitLedger(first.SessionID, "the rest turn", func(v ledgerView) bool { return len(v.replies(table)) >= base+3 })
	seen = tableRequests(before)
	require.NotEmpty(t, seen)
	assert.True(t, strings.HasPrefix(pinBlock(seen[0]), "[artifact: sheet/Ana@4]\n"), pinBlock(seen[0]))
	assert.Contains(t, pinBlock(seen[0]), `"lantern"`)
	earlier := ""
	for _, it := range seen[0].Items {
		if it.Kind() == domain.ItemFunctionCallResult && it.Name == "read" {
			earlier = it.OutputText()
		}
	}
	assert.NotContains(t, earlier, `"content"`, "the earlier turn's read is a placeholder now: %s", earlier)
	assert.Contains(t, earlier, `"kind":"artifact"`)

	// the pins are the table's own state, not events
	tableRow, err := s.app.Stores.Coord.GetAgent(s.ctx, table)
	require.NoError(t, err)
	var tableState struct {
		Artifacts artmod.State `json:"artifacts"`
	}
	require.NoError(t, json.Unmarshal(tableRow.State, &tableState), string(tableRow.State))
	assert.Equal(t, []artmod.Pin{{Kind: "sheet", Name: "Ana"}}, tableState.Artifacts.Pinned, "the pin rides the table's state")
	v = s.ledger(first.SessionID)
	patches := 0
	for _, e := range v.events(artmod.EventWritten, "") {
		if strings.Contains(string(e.Payload), `"patch"`) {
			patches++
		}
	}
	assert.Equal(t, 2, patches, "the table's two patches (a route's write is in no ledger)")

	// a no-op patch stores nothing and says so (found by the first live
	// artifact run on an open-weights model, 2026-10-04): the table's patch
	// (its if_version written as a string, coerced) and Ana's over HTTP
	writtenBefore := len(v.events(artmod.EventWritten, ""))
	before = len(s.model.Requests())
	atTable(first, "The goblin glares at Ana.")
	s.waitLedger(first.SessionID, "the no-op turn", func(v ledgerView) bool { return len(v.replies(table)) >= base+4 })
	seen = tableRequests(before)
	require.Len(t, seen, 2, "the patch, then the reply")
	assert.Contains(t, resultOf(seen[1], "artifact_patch"), `"unchanged":true`, resultOf(seen[1], "artifact_patch"))
	assert.Contains(t, resultOf(seen[1], "artifact_patch"), `"version":4`)
	status, hdr, body = s.rawCall(http.MethodPatch, sheetPath+inFirst, ana, `{"inventory":["rope","lantern"]}`, map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"4"`})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Contains(t, string(body), `"unchanged":true`)
	assert.Equal(t, `"4"`, hdr.Get("ETag"))
	v = s.ledger(first.SessionID)
	assert.Len(t, v.events(artmod.EventWritten, ""), writtenBefore, "no-ops record nothing: %s", v.dump())

	// an operator (the service) writes and deletes a sheet over the routes:
	// a version naming it, a tombstone, and nothing in any ledger; a
	// repeat of one Idempotency-Key stores nothing
	boSheet := mod + "/items/sheet/Bo?partition=vale"
	status, _, body = s.rawCall(http.MethodPut, boSheet, s.svcTok, `{"name":"Bo","hp":9}`, map[string]string{"Content-Type": "application/json", "Idempotency-Key": "make-bo"})
	require.Equal(t, http.StatusCreated, status, string(body))
	assert.Contains(t, string(body), `"by_role":"gm"`, "the service is the campaign's gm: its standing writes")
	status, _, body = s.rawCall(http.MethodPut, boSheet, s.svcTok, `{"name":"Bo","hp":9}`, map[string]string{"Content-Type": "application/json", "Idempotency-Key": "make-bo"})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Contains(t, string(body), `"replayed":true`)
	assert.Contains(t, string(body), `"version":1`, "the repeat answers the first version")
	status, _, body = s.rawCall(http.MethodDelete, boSheet, s.svcTok, "", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Contains(t, string(body), `"deleted":true`)
	v = s.ledger(first.SessionID)
	assert.Len(t, v.events(artmod.EventWritten, ""), writtenBefore, "a route's write is in no ledger")
	assert.Empty(t, v.events(artmod.EventDeleted, ""), "nor its delete")

	// a second evening of the campaign reads the sheet; another campaign does not
	second := openEvening("vale")
	before = len(s.model.Requests())
	atTable(second, "Who is in the party?")
	s.waitLedger(second.SessionID, "the second evening", func(v ledgerView) bool { return len(v.replies(second.Roots["table"])) >= 1 })
	seen = tableRequests(before)
	require.GreaterOrEqual(t, len(seen), 2)
	assert.Contains(t, resultOf(seen[1], "read"), `"ref":"sheet/Ana@4"`, "the same campaign reads the sheet")
	other := openEvening("moor")
	before = len(s.model.Requests())
	atTable(other, "Who is in the party?")
	s.waitLedger(other.SessionID, "another campaign", func(v ledgerView) bool { return len(v.replies(other.Roots["table"])) >= 1 })
	seen = tableRequests(before)
	require.GreaterOrEqual(t, len(seen), 2)
	assert.Contains(t, resultOf(seen[1], "read"), "not found", "another campaign has no such sheet")

	// the operator's view of the campaign's artifacts, outside any session
	var adminList itemList
	s.must(http.StatusOK, http.MethodGet, mod+"/items?partition=vale", s.svcTok, nil, &adminList)
	require.Len(t, adminList.Items, 2)
	byName := map[string]int{}
	for i, it := range adminList.Items {
		byName[it.Name] = i
	}
	ana4 := adminList.Items[byName["Ana"]]
	assert.Equal(t, 4, ana4.Version)
	assert.Equal(t, "player-ana", ana4.Owner, "an operator sees whose")

	// search for callers: the handouts, never what the caller may not read
	var found2 struct {
		Results []artmod.Hit `json:"results"`
	}
	s.must(http.StatusOK, http.MethodGet, mod+"/search?q=mill+wheel+night&session="+first.SessionID, bo, nil, &found2)
	require.NotEmpty(t, found2.Results)
	assert.Equal(t, "handout/map-of-the-vale@1", found2.Results[0].Ref)
	// what do I own: Ana her sheet; Bo nothing
	var owned itemList
	s.must(http.StatusOK, http.MethodGet, mod+"/items?mine=1&session="+first.SessionID, ana, nil, &owned)
	require.Len(t, owned.Items, 1)
	assert.Equal(t, "Ana", owned.Items[0].Name)
	s.must(http.StatusOK, http.MethodGet, mod+"/items?mine=1&session="+first.SessionID, bo, nil, &owned)
	assert.Empty(t, owned.Items)

	// the evening ends; Ana edits her sheet between evenings at the
	// campaign's scope, judged by her standing (the ended evening, the
	// newest she sat at) and the owner rule
	s.must(http.StatusAccepted, http.MethodDelete, "/v1/apps/"+app+"/sessions/"+first.SessionID, s.svcTok, nil, nil)
	s.app.Node.Kick()
	s.waitLedger(first.SessionID, "the first evening closing", func(v ledgerView) bool { return v.Session.Status != string(domain.SessionRunning) })
	firstWritten := len(s.ledger(first.SessionID).events(artmod.EventWritten, ""))
	door := mod + "/items/sheet/Ana?partition=vale"
	status, hdr, body = s.rawCall(http.MethodGet, door, ana, "", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, `"4"`, hdr.Get("ETag"))
	status, hdr, body = s.rawCall(http.MethodPatch, door, ana, `{"hp":8}`, map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"4"`})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, `"5"`, hdr.Get("ETag"))
	var history struct {
		Versions []map[string]any `json:"versions"`
	}
	s.must(http.StatusOK, http.MethodGet, mod+"/items/sheet/Ana/versions?partition=vale", ana, nil, &history)
	require.Len(t, history.Versions, 5)
	last := history.Versions[4]
	assert.Equal(t, anaPID, last["created_by"], "her participant record of her standing")
	assert.Equal(t, true, last["by_you"])
	assert.Equal(t, "player", last["by_role"])
	assert.Nil(t, last["session_id"], "written outside any session")
	assert.Equal(t, map[string]any{"hp": float64(8)}, last["patch"], "the patch is on the version")
	assert.Equal(t, first.SessionID, history.Versions[0]["session_id"], "the table's write names its evening")
	assert.Nil(t, last["by_subject"], "a player learns by_you, not whose")
	assert.Len(t, s.ledger(first.SessionID).events(artmod.EventWritten, ""), firstWritten, "nothing lands in the ended evening's ledger")
	status, _, body = s.rawCall(http.MethodPatch, door, bo, `{"hp":1}`, map[string]string{"Content-Type": "application/merge-patch+json"})
	assert.Equal(t, http.StatusForbidden, status, "bo's standing is a player's, and the sheet is not his: %s", body)
	var doorList itemList
	s.must(http.StatusOK, http.MethodGet, mod+"/items?partition=vale", bo, nil, &doorList)
	require.Len(t, doorList.Items, 1, "bo sees the handout only")
	assert.Equal(t, "handout", doorList.Items[0].Kind)
	s.must(http.StatusOK, http.MethodGet, mod+"/search?q=mill+wheel&partition=vale", bo, nil, &found2)
	require.NotEmpty(t, found2.Results)
	s.must(http.StatusOK, http.MethodGet, mod+"/items?mine=1&partition=vale", ana, nil, &owned)
	require.Len(t, owned.Items, 1)
	assert.Equal(t, "Ana", owned.Items[0].Name)
	cy, err := s.app.Issuer.MintUserToken(s.ctx, "player-cy", domain.AudienceCustomer, nil, 24*time.Hour)
	require.NoError(t, err)
	status, _, body = s.rawCall(http.MethodGet, mod+"/items?partition=vale", cy, "", nil)
	assert.Equal(t, http.StatusForbidden, status, "a stranger to the campaign reaches nothing: %s", body)
	status, _, body = s.rawCall(http.MethodGet, mod+"/items?mine=1&partition=vale", cy, "", nil)
	assert.Equal(t, http.StatusForbidden, status, "not even what they own: no standing, no grant: %s", body)

	// the second evening's table reads the door's version on its next turn
	before = len(s.model.Requests())
	atTable(second, "We rest. Let me check on Ana.")
	s.waitLedger(second.SessionID, "the second evening's next turn", func(v ledgerView) bool { return len(v.replies(second.Roots["table"])) >= 2 })
	seen = tableRequests(before)
	require.GreaterOrEqual(t, len(seen), 2)
	assert.Contains(t, resultOf(seen[1], "read"), `"ref":"sheet/Ana@5"`, "a door write is the latest version for every evening")
}

// sayTo posts a user message to the session's agent as its creator.
func (s *e2e) sayTo(ses session, agent, text string) {
	s.t.Helper()
	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+ses.App+"/sessions/"+ses.ID+"/agents/"+agent+"/messages", ses.Token,
		map[string]any{"payload": map[string]string{"text": text}}, nil)
	s.app.Node.Kick()
}

// republish puts the seed's settings as change leaves them and publishes
// its sources again, so the next revision snapshots them (as seed does).
func (s *e2e) republish(dir string, change func(*domain.AppSettings)) {
	s.t.Helper()
	appDir := filepath.Join("examples", "seed", dir)
	settings, err := arbor.ReadSettingsFile(filepath.Join(appDir, "settings.yaml"))
	require.NoError(s.t, err)
	change(&settings)
	src, err := usecase.CollectBundleSources(appDir, "app.ts")
	require.NoError(s.t, err)
	s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+url.PathEscape(settings.App)+"/settings/environment", s.svcTok, settings, nil)
	var res struct {
		Published *struct {
			Revision int `json:"revision"`
		} `json:"published"`
	}
	s.must(http.StatusOK, http.MethodPost, "/v1/admin/build", s.svcTok,
		map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &res)
	require.NotNil(s.t, res.Published, dir)
}

// 17 router (defect pass P11): the router asks the experiments service once
// per conversation (a recorded decision: a stand-in on loopback), keeps the
// cohort in its state and a label, and forwards every user message to the
// cohort's agent over a peer edge; a second message asks nothing.
func (s *e2e) router(app string) {
	t := s.t
	svc := &cohortService{}
	srv := httptest.NewServer(svc)
	defer srv.Close()
	s.republish("17-router", func(st *domain.AppSettings) {
		st.HTTP["experiments"] = domain.HTTPEndpointSettings{URL: srv.URL}
	})
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "Give two short reasons") {
			return scripted.Text("careful: " + scripted.LastUserText(req))
		}
		return scripted.Text("quick: " + scripted.LastUserText(req))
	})
	ses := s.open(app, nil)
	router, careful, quick := ses.Roots["router"], ses.Roots["careful"], ses.Roots["quick"]
	require.NotEmpty(t, router)
	s.sayTo(ses, router, "which plan suits me?")
	s.waitLedger(ses.ID, "the first routed reply", func(v ledgerView) bool { return len(v.replies(careful)) == 1 })
	s.sayTo(ses, router, "and the price?")
	v := s.waitLedger(ses.ID, "the second routed reply", func(v ledgerView) bool { return len(v.replies(careful)) == 2 })

	assert.Equal(t, []string{ses.ID}, svc.calls(), "one request to /cohort for two messages")
	assert.Equal(t, "b", v.Session.Labels["cohort"], "the session's label")
	assert.Empty(t, v.replies(quick), "the other cohort's agent heard nothing")
	forwarded := 0
	for _, r := range v.rows("message", string(domain.KindUserMsg)) {
		if r.FromAgent == router {
			assert.Equal(t, careful, r.ToAgent, "every message reaches the cohort's agent")
			forwarded++
		}
	}
	assert.Equal(t, 2, forwarded, v.dump())
}

// 18 run (defect pass P11): the analyst answers with one program over its
// tools, every inner call an entry of its steps, and returns what the
// program returns; the clerk is offered no run tool.
func (s *e2e) runTool(app string) {
	t := s.t
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if !scripted.Offers(req, domain.RunToolName) {
			return scripted.Text("ok")
		}
		if scripted.CalledSinceUser(req, domain.RunToolName) {
			return scripted.Text(scripted.Last(req).OutputText())
		}
		return scripted.Calls(scripted.Call{Name: domain.RunToolName, Args: map[string]any{"code": seedRunProgram}})
	})
	ses := s.open(app, nil)
	analyst := ses.Roots["analyst"]
	s.sayTo(ses, analyst, "Who were last month's three biggest spenders, and what did each spend?")
	v := s.waitLedger(ses.ID, "the analyst's answer", func(v ledgerView) bool { return len(v.replies(analyst)) == 1 })
	assert.Equal(t, `{"result":[{"name":"Chen Wei","total":1360},{"name":"Ada Brook","total":1120},{"name":"Ben Ortiz","total":1072}]}`, v.replies(analyst)[0])
	var inner []string
	for _, r := range v.rows(domain.EntryStep, "") {
		if r.Step == nil || r.Step.AgentID != analyst {
			continue
		}
		var raws []json.RawMessage
		_ = json.Unmarshal(r.Step.Entries, &raws)
		for _, raw := range raws {
			var e runEntry
			if json.Unmarshal(raw, &e) == nil && e.Role == "run" && e.Kind == "call" && e.Phase == "done" {
				inner = append(inner, e.Name)
			}
		}
	}
	assert.Equal(t, []string{"orders_page", "orders_page", "orders_page", "orders_page", "customer_get", "customer_get", "customer_get"}, inner,
		"four pages and three customers, each a step entry\n%s", v.dump())
}

// 19 typed reply (defect pass P11): the desk answers with one JSON object
// under its schema, the reply leaves as {text, value}, and the hook routes
// it to the queues actor by its category.
func (s *e2e) typedReply(app string) {
	t := s.t
	s.model.SetResponder(func(req model.Request) scripted.Reply {
		if !strings.HasPrefix(req.Instructions, "You triage") {
			return scripted.Text("ok")
		}
		return scripted.Text(seedTriage)
	})
	ses := s.open(app, nil)
	desk, queues := ses.Roots["desk"], ses.Roots["queues"]
	s.sayTo(ses, desk, "I was charged twice for my renewal and I want my money back!")
	v := s.waitLedger(ses.ID, "the handoff", func(v ledgerView) bool { return len(v.rows("outbox", "handoff")) == 1 })
	var replies []map[string]json.RawMessage
	for _, r := range v.rows("outbox", "reply") {
		if r.FromAgent == desk {
			var p map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(r.Payload, &p))
			replies = append(replies, p)
		}
	}
	require.Len(t, replies, 1, v.dump())
	var text string
	require.NoError(t, json.Unmarshal(replies[0]["text"], &text))
	assert.JSONEq(t, seedTriage, text, "the text is the value's JSON")
	assert.JSONEq(t, seedTriage, string(replies[0]["value"]))
	handoff := v.rows("outbox", "handoff")[0]
	assert.Equal(t, queues, handoff.FromAgent)
	assert.JSONEq(t, `{"category":"billing","urgency":"high","summary":"Charged twice for one renewal."}`, string(handoff.Payload))
}
