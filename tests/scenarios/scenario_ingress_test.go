package scenarios_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// helpdesk is the two-root app of the ingress scenario, in three releases
// (docs/2026-10-23-design-ingress.md §1, the owner's question: "same app, two roots,
// each reached from outside, pointing to different versions; one version
// might not have the other root exposed"), restated over exposure
// (docs/2026-11-06-design-exposure.md). v1 has the support root, exposed; v2 adds the
// customer root but keeps it internal; v3 exposes it. Each root's gate is
// its own (support takes staff's posts, customer the customer's). Both
// roots answer in words that say who answered and on which release; the
// support root ends its session naming a successor when told "next". The
// app is partitioned by room, one session per room, the room the caller's
// token's partition claim (session.partition.from), staff and customers
// alike.
const helpdeskV1 = `import { actor, bundle, isMessage } from '@arbor/sdk';

const support = actor('support', { endsSession: true }).wake('voice').participants(['staff']).receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    if (m.body.text === 'next') {
      ctx.endSession({ summary: 'handed on', successor: {} });
      ctx.emit('reply', { text: 'onward' });
      return;
    }
    ctx.emit('reply', { text: 'support (RELEASE): ' + m.body.text });
  }
});
`

const helpdeskCustomer = `
const customer = actor('customer').wake('voice').participants(['customer']).receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'customer (RELEASE): ' + m.body.text });
  }
});
`

const helpdeskBundle = `
export default bundle({ app: 'helpdesk', roots: ROOTS,
  session: { roles: { staff: { max: 4, principal: true }, customer: { max: 1 } }, partition: { by: 'room', mode: 'one', from: 'identity.partition' }, exposed: EXPOSED },
  inputs: { room: 'string' } });
`

// helpdeskSource is release rel of helpdesk: v1 (support, exposed), v2
// (and the customer root, internal) or v3 (the customer root exposed).
func helpdeskSource(rel string) string {
	roots, exposed := "[support]", "[support]"
	src := helpdeskV1
	if rel != "v1" {
		src += helpdeskCustomer
		roots = "[support, customer]"
	}
	if rel == "v3" {
		exposed = "[support, customer]"
	}
	src += strings.NewReplacer("ROOTS", roots, "EXPOSED", exposed).Replace(helpdeskBundle)
	return strings.ReplaceAll(src, "RELEASE", rel)
}

// The ingress end to end (docs/2026-10-23-design-ingress.md §3), the two-root story,
// restated over exposure. helpdesk has four revisions: r1 (v1, support
// exposed, the default configuration), r2 (the role map: employees and the
// platform to staff, customers to customer), r3 (v2, the customer root
// internal) and r4 (v3, the customer root exposed; latest). The operator
// puts the ingress prod on a split, r3 at 90 and r4 at 10. At support, a
// session lands on either side of the split (the draw injected); at
// customer, always on r4, the one revision of the split exposing it (§3.4),
// which the ingress view says as the effective split per exposed root. A
// customer may not open at support (its gate takes staff), and the latest
// ingress needs no step. A customer's post to a room whose session runs r3
// is refused at customer (internal there; the customer holds no grant on
// it) and staff's is delivered to support; a room on r4 takes the
// customer's post at the customer root (§3.5). prod moves to r4 through the
// draft over HTTP, logged; a session of prod on r3 that names its
// successor then continues on r4, through prod at support (§3.7). A
// private ingress refuses a customer and admits the operator; no header
// chooses a revision; an operator opens a revision outright (an internal
// root refused it off a development node) and a customer may not (§3.3).
// Every session carries its ingress, never a gateway; the stats count
// sessions by ingress, and its turns (the session.ingress facet), refuse a
// grouping by gateway, and a purged session still counts under its
// ingress.
func scnIngressTwoRoots(t *testing.T, boot booter) {
	n := boot(t)
	staffScopes := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsReadAll, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite, domain.ScopeSettingsWrite, domain.ScopeSessionsCreate, domain.ScopeSessionsReadAll)
	// every caller's room is their token's partition claim
	callers := map[string]arbortest.Caller{}
	in := func(who, room string, audience domain.Audience, scopes ...string) arbortest.Caller {
		key := who + "@" + room
		if c, ok := callers[key]; ok {
			return c
		}
		callers[key] = n.IdentityIn(room, who+"-"+room, audience, scopes...)
		return callers[key]
	}
	custIn := func(room string) arbortest.Caller { return in("cust", room, domain.AudienceCustomer) }
	staffIn := func(room string) arbortest.Caller { return in("agent", room, domain.AudienceEmployee, staffScopes...) }
	opsIn := func(room string) arbortest.Caller {
		return in("ops", room, domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsCreate, domain.ScopeSessionsReadAll)
	}
	cust := custIn("lobby")

	call := func(as arbortest.Caller, method, path string, body any, header map[string]string) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+as.Token)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		raw, _ := io.ReadAll(res.Body)
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		}
		return res.StatusCode, out
	}
	admin := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		code, out := call(ops, method, "/v1/admin/apps/helpdesk"+path, body, nil)
		require.Equal(t, want, code, "%s %s: %v", method, path, out)
		return out
	}
	detail := func(out map[string]any) map[string]string {
		t.Helper()
		got := map[string]string{}
		ds, _ := out["details"].([]any)
		for _, d := range ds {
			m := d.(map[string]any)
			v, _ := m["value"].(string)
			if v == "" {
				if f, ok := m["value"].(float64); ok {
					v = catalog.RevisionName(int(f))
				}
			}
			got[m["field"].(string)] = v
		}
		return got
	}

	// ---- the four revisions ----
	publish := func(rel string) {
		t.Helper()
		require.Equal(t, "helpdesk", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(helpdeskSource(rel))}}))
	}
	publish("v1") // r1
	n.PutSettings(domain.AppSettings{App: "helpdesk", Roles: map[string][]domain.Admit{
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)},
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
	}}) // r2
	publish("v2") // r3
	publish("v3") // r4
	latest, err := n.App.Stores.Catalog.GetLabel(n.Ctx, "helpdesk", catalog.LabelLatest)
	require.NoError(t, err)
	require.Equal(t, 4, latest.Revision)

	// ---- prod: r3 at 90, r4 at 10 ----
	n.PutIngress("helpdesk", catalog.Ingress{Name: "prod", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: 3, Weight: 90}, {Revision: 4, Weight: 10}}}})
	view := admin(http.MethodGet, "/ingress/prod", nil, http.StatusOK)
	effective := view["effective"].(map[string]any)
	assert.Equal(t, []any{map[string]any{"revision": 3.0, "weight": 90.0}, map[string]any{"revision": 4.0, "weight": 10.0}}, effective["support"], "support sees the whole split")
	assert.Equal(t, []any{map[string]any{"revision": 4.0, "weight": 100.0}}, effective["customer"], "customer sees only the revision exposing it")
	assert.Equal(t, "http", view["kind"])
	list := admin(http.MethodGet, "/ingress", nil, http.StatusOK)["ingresses"].([]any)
	require.Len(t, list, 2)
	assert.Equal(t, catalog.IngressLatest, list[0].(map[string]any)["name"], "latest, the system's, first")

	type opened struct {
		id, ingress, root string
		revision          int
		as                arbortest.Caller
	}
	var sessions []opened
	record := func(res usecase.CreateSessionResult, ingress, root string, as arbortest.Caller) usecase.CreateSessionResult {
		sessions = append(sessions, opened{res.Session.ID, ingress, root, res.Session.Revision, as})
		return res
	}

	// ---- the draw is per root (§3.4), injected ----
	draws := []int{0, 89, 90, 99}
	open := n.App.CreateSession
	open.Ramp = func() int { d := draws[0]; draws = draws[1:]; return d }
	at := func(as arbortest.Caller, ingress, root string) usecase.CreateSessionResult {
		t.Helper()
		res, err := open.Do(as.Context(n.Ctx), usecase.CreateSessionCmd{App: "helpdesk", Ingress: ingress, Root: root})
		require.NoError(t, err)
		return record(res, ingress, root, as)
	}
	var onSupport []int
	for _, room := range []string{"a0", "a89", "a90", "a99"} {
		res := at(staffIn(room), "prod", "support")
		assert.Equal(t, room, res.Session.Partition, "the room is the token's claim")
		onSupport = append(onSupport, res.Session.Revision)
	}
	assert.Equal(t, []int{3, 3, 4, 4}, onSupport, "at support: draws below 90 run r3, the rest r4")
	draws = []int{0, 50, 99}
	for _, room := range []string{"b0", "b50", "b99"} {
		res := at(custIn(room), "prod", "customer")
		assert.Equal(t, 4, res.Session.Revision, "at customer: r4 whatever the draw, the one revision of the split exposing it")
		assert.Equal(t, res.Roots["customer"], res.Session.EntryAgent, "the session's entry is the customer root")
	}

	// ---- over HTTP: the address is the path, the root the body's (§3.3) ----
	httpOpen := func(as arbortest.Caller, ingress, root string, header map[string]string) (int, map[string]any) {
		t.Helper()
		code, out := call(as, http.MethodPost, "/v1/apps/helpdesk/ingress/"+ingress+"/sessions", map[string]any{"root": root}, header)
		if code == http.StatusCreated {
			sid := out["session_id"].(string)
			sessions = append(sessions, opened{sid, ingress, root, int(out["revision"].(float64)), as})
			assert.Equal(t, ingress, out["ingress"])
			assert.NotContains(t, out, "gateway")
		}
		return code, out
	}
	code, out := httpOpen(cust, "prod", "support", nil)
	require.Equal(t, http.StatusForbidden, code, "a customer holds no role support's gate takes: %v", out)
	assert.Equal(t, domain.CodeForbidden, out["code"])
	assert.Contains(t, detail(out), "role")
	code, out = httpOpen(custIn("dev"), catalog.IngressLatest, "customer", nil)
	require.Equal(t, http.StatusCreated, code, "%v", out)
	assert.Equal(t, 4.0, out["revision"], "latest follows the label latest")
	code, out = call(cust, http.MethodPost, "/v1/apps/helpdesk/ingress/nowhere/sessions", map[string]any{"root": "customer"}, nil)
	require.Equal(t, http.StatusNotFound, code, "%v", out)
	assert.Equal(t, "not_found.ingress", out["code"])

	// ---- the partition address resolves the same way (§3.5) ----
	partitionPost := func(as arbortest.Caller, root, room, text string) (int, map[string]any) {
		t.Helper()
		return call(as, http.MethodPost, "/v1/apps/helpdesk/ingress/prod/partitions/"+room+"/roots/"+root+"/messages",
			map[string]any{"payload": map[string]any{"text": text}}, nil)
	}
	onR3 := sessions[0] // room a0, r3, opened by staff at support
	require.Equal(t, 3, onR3.revision)
	code, out = partitionPost(custIn("a0"), "customer", "a0", "where is my order")
	require.Equal(t, http.StatusForbidden, code, "a room on r3 has the customer root internal: %v", out)
	assert.Equal(t, domain.CodeForbidden, out["code"])
	code, out = call(staffIn("a0"), http.MethodGet, "/v1/apps/helpdesk/partitions/a0", nil, nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, 3.0, out["running_revision"])
	assert.Equal(t, []any{"support"}, out["roots"], "the roots the running revision exposes, so a caller sees why")

	code, out = partitionPost(staffIn("a0"), "support", "a0", "hello")
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	assert.Equal(t, onR3.id, out["session_id"], "the running session")
	r := n.WaitLedger(onR3.id, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, out["agent_id"].(string))) > 0 })
	assert.Equal(t, []string{"support (v2): hello"}, arbortest.Replies(r, out["agent_id"].(string)), "delivered to the support root")

	onR4 := sessions[4] // room b0, r4, opened by the customer at customer
	require.Equal(t, 4, onR4.revision)
	code, out = partitionPost(custIn("b0"), "customer", "b0", "hi")
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	assert.Equal(t, onR4.id, out["session_id"])
	r = n.WaitLedger(onR4.id, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, out["agent_id"].(string))) > 0 })
	assert.Equal(t, []string{"customer (v3): hi"}, arbortest.Replies(r, out["agent_id"].(string)), "the post reaches the customer root")

	// ---- prod moves to r4 through the draft, over HTTP ----
	live, err := n.App.Stores.Catalog.GetAppSettings(n.Ctx, "helpdesk")
	require.NoError(t, err)
	admin(http.MethodPut, "/draft", map[string]any{"base_settings": live.Version, "base_revision": 4, "settings": live,
		"ingresses": map[string]any{"prod": map[string]any{"public": true, "target": map[string]any{"kind": "revision", "revision": 4}}}}, http.StatusOK)
	review := admin(http.MethodGet, "/draft/review", nil, http.StatusOK)
	assert.Empty(t, review["blocks"])
	changes := review["changes"].([]any)
	require.Len(t, changes, 1, "%v", changes)
	assert.Equal(t, catalog.ChangeIngress, changes[0].(map[string]any)["kind"])
	admin(http.MethodPost, "/draft/publish", map[string]string{"note": "prod onto r4"}, http.StatusCreated)
	revs, err := n.App.Stores.Catalog.ListRevisions(n.Ctx, "helpdesk")
	require.NoError(t, err)
	assert.Len(t, revs, 4, "an ingress move mints no revision")
	moves := admin(http.MethodGet, "/ingress/prod/log", nil, http.StatusOK)["moves"].([]any)
	require.Len(t, moves, 2, "split, then fixed on r4: each move logged")
	assert.Equal(t, "ops", moves[1].(map[string]any)["by"])

	// ---- the successor rolls forward through prod (§3.7) ----
	n.Say(onR3.id, "support", "next", staffIn("a0"))
	next := arbortest.SuccessorOf(t, n, onR3.id)
	assert.Equal(t, onR3.id, next.Predecessor)
	assert.Equal(t, "a0", next.Partition, "in the predecessor's room")
	assert.Equal(t, 4, next.Revision, "prod gives r4 now")
	assert.Equal(t, "prod", next.Labels[domain.LabelIngress])
	sessions = append(sessions, opened{next.ID, "prod", "support", 4, staffIn("a0")})
	code, out = partitionPost(staffIn("a0"), "support", "a0", "again")
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	assert.Equal(t, next.ID, out["session_id"], "the room's post reaches the successor")
	r = n.WaitLedger(next.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, out["agent_id"].(string))) > 0 })
	assert.Equal(t, []string{"support (v3): again"}, arbortest.Replies(r, out["agent_id"].(string)))

	// ---- a private ingress; no header; the explicit open (§3.2, §3.3) ----
	n.PutIngress("helpdesk", catalog.Ingress{Name: "staging", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 3}})
	code, out = httpOpen(custIn("s1"), "staging", "support", nil)
	require.Equal(t, http.StatusForbidden, code, "%v", out)
	assert.Equal(t, map[string]string{"ingress": "staging"}, detail(out))
	code, out = httpOpen(opsIn("s2"), "staging", "support", nil)
	require.Equal(t, http.StatusCreated, code, "an operator opens a private ingress: %v", out)
	assert.Equal(t, 3.0, out["revision"])
	code, out = httpOpen(custIn("h1"), catalog.IngressLatest, "customer", map[string]string{"x-arbor-revision": "r1"})
	require.Equal(t, http.StatusCreated, code, "%v", out)
	assert.Equal(t, 4.0, out["revision"], "no header chooses a revision")
	code, out = call(opsIn("e1"), http.MethodPost, "/v1/apps/helpdesk/sessions", map[string]any{"revision": 2, "root": "support"}, nil)
	require.Equal(t, http.StatusCreated, code, "%v", out)
	assert.Equal(t, 2.0, out["revision"])
	sessions = append(sessions, opened{out["session_id"].(string), "", "support", 2, opsIn("e1")})
	code, out = call(opsIn("e2"), http.MethodPost, "/v1/apps/helpdesk/sessions", map[string]any{"revision": 3, "root": "customer"}, nil)
	require.Equal(t, http.StatusForbidden, code, "r3's customer root is internal, and this is no development node: %v", out)
	assert.Equal(t, map[string]string{"root": "customer"}, detail(out))
	code, out = call(opsIn("e3"), http.MethodPost, "/v1/apps/helpdesk/sessions", map[string]any{"revision": 3, "root": "nowhere"}, nil)
	require.Equal(t, http.StatusNotFound, code, "r3 has no root nowhere: %v", out)
	assert.Equal(t, "not_found.root", out["code"])
	code, out = call(custIn("e4"), http.MethodPost, "/v1/apps/helpdesk/sessions", map[string]any{"revision": 4, "root": "customer"}, nil)
	require.Equal(t, http.StatusForbidden, code, "%v", out)
	assert.Contains(t, detail(out), "revision")

	// ---- every session carries its ingress, never a gateway ----
	count := map[string]int{} // ingress -> sessions
	for _, s := range sessions {
		got, err := n.App.Stores.Coord.GetSession(n.Ctx, s.id)
		require.NoError(t, err)
		assert.Equal(t, s.revision, got.Revision, s.id)
		_, gateway := got.Labels["arbor.gateway"]
		assert.False(t, gateway, "no gateway is stamped: %s", s.id)
		entry, err := n.App.Stores.Coord.GetAgent(n.Ctx, got.EntryAgent)
		require.NoError(t, err)
		assert.Equal(t, s.root, entry.Template(), "the session talks to the root it was opened at: %s", s.id)
		ingress, stamped := got.Labels[domain.LabelIngress]
		assert.Equal(t, s.ingress != "", stamped, "an explicit open carries no ingress: %s", s.id)
		assert.Equal(t, s.ingress, ingress, s.id)
		if s.ingress == "" {
			count[usecase.StatsNoIngress]++
		} else {
			count[s.ingress]++
		}
	}

	// ---- the stats, by ingress; none by gateway ----
	require.NoError(t, n.App.Telemetry.Instruments().Sample(n.Ctx, n.Clock.Now()))
	stats := func(by string) map[string]map[string]any {
		t.Helper()
		out := admin(http.MethodGet, "/stats?window=all&by="+by, nil, http.StatusOK)
		rows := map[string]map[string]any{}
		for _, r := range out["rows"].([]any) {
			row := r.(map[string]any)
			rows[row["key"].(string)] = row
		}
		return rows
	}
	openedOf := func(row map[string]any) int { return int(row["sessions"].(map[string]any)["opened"].(float64)) }
	byIngress := stats("ingress")
	require.Len(t, byIngress, 4, "%v", byIngress)
	for _, k := range []string{"prod", catalog.IngressLatest, "staging", usecase.StatsNoIngress} {
		assert.Equal(t, count[k], openedOf(byIngress[k]), k)
	}
	assert.Positive(t, int(byIngress["prod"]["turns"].(float64)), "prod's sessions took turns, counted by the session.ingress facet")
	assert.Positive(t, int(byIngress["prod"]["steps"].(float64)))
	admin(http.MethodGet, "/stats?window=all&by=gateway", nil, http.StatusBadRequest)

	// ---- a purged session still counts under its ingress ----
	before := byIngress["prod"]
	arbortest.CloseAndWait(t, n, onR4.id, custIn("b0"))
	_, err = arbortest.ArchiveAs(n.Ctx, n.App, onR4.id)
	require.NoError(t, err)
	res, err := arbortest.PurgeAs(n.Ctx, n.App, onR4.id)
	require.NoError(t, err)
	require.True(t, res.Purged)
	after := stats("ingress")["prod"]
	assert.Equal(t, openedOf(before), openedOf(after), "the purged session still counts as opened, by the spend record's ingress")
}
