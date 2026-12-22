package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An app's view/sessions through a whole node (docs/2026-11-08-design-console-views.md
// §6.1 "App Sessions"): the open session listed in its derived state,
// counted, its facets, the drawer's read by id; an operator's.
func TestTheAppSessionsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	app := "inbox"

	code, v := getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.AppSessionsRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, s.sid, rows[0].ID)
	assert.Equal(t, "desk", rows[0].Root)
	assert.Positive(t, rows[0].Steps)
	var counts usecase.AppSessionCounts
	require.NoError(t, json.Unmarshal(v["counts"], &counts))
	assert.Equal(t, 1, counts.Idle+counts.Running)
	var head usecase.AppSessionsHead
	require.NoError(t, json.Unmarshal(v["head"], &head))
	assert.Equal(t, "serving", head.State)
	assert.NotNil(t, head.Retention.ArchiveAfterDays)
	var opened map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(v["opened"], &opened), "the strip is served")
	for _, k := range []string{"from", "to", "step_seconds", "buckets", "older"} {
		assert.Contains(t, opened, k)
	}
	assert.NotContains(t, opened, "complete_from", "not truncated")
	var strip usecase.AppSessionsOpened
	require.NoError(t, json.Unmarshal(v["opened"], &strip))
	assert.NotEmpty(t, strip.Buckets)
	var buckets []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(opened["buckets"], &buckets))
	require.NotEmpty(t, buckets)
	assert.Contains(t, buckets[0], "at")
	assert.Contains(t, buckets[0], "counts")
	code, day := getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions?opened_within=24h", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(day["opened"], &strip))
	assert.Equal(t, 1800, strip.StepSeconds)

	code, one := getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions?id="+s.sid+"&state=closed", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(one["rows"], &rows))
	assert.Len(t, rows, 1, "the drawer's read")
	code, none := getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions?state=closed", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[]`, string(none["rows"]))

	code, _ = getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions?opened_within=1y", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/apps/"+app+"/view/sessions", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// views/apps through a whole node: the app by name with what is live, its
// ingresses, its exposed roots with their kinds, the day's figures, and
// with ?app= its items.
func TestTheEnvAppsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)

	code, v := getView(t, s.n, "/v1/admin/views/apps?tz=Europe/Paris", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var apps []usecase.EnvAppsRow
	require.NoError(t, json.Unmarshal(v["apps"], &apps))
	var inbox *usecase.EnvAppsRow
	for i := range apps {
		if apps[i].Name == "inbox" {
			inbox = &apps[i]
		}
	}
	require.NotNil(t, inbox)
	assert.Equal(t, "serving", inbox.State)
	require.NotNil(t, inbox.Live)
	assert.Equal(t, "latest", inbox.Live.Ingress)
	assert.NotEmpty(t, inbox.Ingresses)
	require.Len(t, inbox.Roots, 2)
	assert.Equal(t, "desk", inbox.Roots[0].Name)
	assert.Equal(t, 1, inbox.Sessions.Live)
	assert.Nil(t, inbox.Items)

	code, one := getView(t, s.n, "/v1/admin/views/apps?app=inbox", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(one["apps"], &apps))
	require.Len(t, apps, 1)
	assert.NotNil(t, apps[0].Items)
	code, _ = getView(t, s.n, "/v1/admin/views/apps?app=nope", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getView(t, s.n, "/v1/admin/views/apps", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// views/nodes through a whole node: this node up with its residents and
// process, its stores once each, its runtime events tagged by node.
func TestTheEnvNodesViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	s.n.ReflectNow() // the row is the node's reflection

	code, v := getView(t, s.n, "/v1/admin/views/nodes?events_limit=20", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var nodes []usecase.EnvNodesRow
	require.NoError(t, json.Unmarshal(v["nodes"], &nodes))
	require.NotEmpty(t, nodes)
	assert.Equal(t, "up", nodes[0].State)
	var stores []usecase.EnvStore
	require.NoError(t, json.Unmarshal(v["stores"], &stores))
	assert.Len(t, stores, 3, "the node probes its three stores")
	var events []usecase.EnvNodeEvent
	require.NoError(t, json.Unmarshal(v["events"], &events))
	for _, e := range events {
		assert.Equal(t, nodes[0].ID, e.Node)
	}
	code, _ = getView(t, s.n, "/v1/admin/views/nodes?events_limit=5000", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/views/nodes", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// views/spend through a whole node: the five windows, the chart of the
// chosen one, an operator's.
func TestTheEnvSpendViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	code, v := getView(t, s.n, "/v1/admin/views/spend?window=7d&tz=UTC", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var strip []usecase.SpendStrip
	require.NoError(t, json.Unmarshal(v["strip"], &strip))
	assert.Len(t, strip, 5)
	var chart usecase.SpendChart
	require.NoError(t, json.Unmarshal(v["chart"], &chart))
	assert.EqualValues(t, (6 * time.Hour).Milliseconds(), chart.BucketMS)
	code, _ = getView(t, s.n, "/v1/admin/views/spend?window=2y", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/views/spend", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// views/settings through a whole node: the audiences resolved, the
// tunables, the reference.
func TestTheEnvSettingsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/admin/views/settings", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var access usecase.EnvAccess
	require.NoError(t, json.Unmarshal(v["access"], &access))
	assert.NotEmpty(t, access.Audiences)
	assert.Contains(t, access.OperatorAudiences, domain.AudienceEmployee)
	var ref usecase.EnvReference
	require.NoError(t, json.Unmarshal(v["reference"], &ref))
	assert.Positive(t, ref.SchemaKeys)
	assert.Contains(t, v, "tunables")
	assert.Contains(t, v, "prices")
	code, _ = getView(t, s.n, "/v1/admin/views/settings", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// view/deployments through a whole node: latest, the system's, with the
// revision it gives now and the session opened through it.
func TestTheAppDeploymentsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/deployments", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var ins []usecase.DeployIngress
	require.NoError(t, json.Unmarshal(v["ingresses"], &ins))
	require.NotEmpty(t, ins)
	var latest *usecase.DeployIngress
	for i := range ins {
		if ins[i].Name == "latest" {
			latest = &ins[i]
		}
	}
	require.NotNil(t, latest)
	assert.True(t, latest.System)
	require.Len(t, latest.Target.Routes, 1)
	assert.Positive(t, latest.Target.Routes[0].Revision)
	code, _ = getView(t, s.n, "/v1/admin/apps/nope/view/deployments", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/deployments", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// An app's view/spend through a whole node: the cut by actor, the strip,
// the limits latest pins; an unknown cut refused.
func TestTheAppSpendViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/spend?window=72h&cut=actor", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `"actor"`, string(v["cut"]))
	var strip []usecase.SpendStrip
	require.NoError(t, json.Unmarshal(v["strip"], &strip))
	assert.Len(t, strip, 5)
	var limits usecase.AppSpendLimits
	require.NoError(t, json.Unmarshal(v["limits"], &limits))
	assert.Positive(t, limits.Revision)
	var top []usecase.AppSpendTop
	require.NoError(t, json.Unmarshal(v["top"], &top))
	require.Len(t, top, 1)
	assert.Equal(t, s.sid, top[0].ID)
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/spend?cut=colour", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/spend", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// view/revisions through a whole node: the published revision with latest
// on it and the session pinning it.
func TestTheAppRevisionsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/revisions", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var revs []usecase.RevisionsRow
	require.NoError(t, json.Unmarshal(v["revisions"], &revs))
	require.NotEmpty(t, revs)
	assert.Contains(t, revs[0].Labels, "latest")
	assert.Equal(t, 1, revs[0].Sessions.Pinned)
	code, _ = getView(t, s.n, "/v1/admin/apps/nope/view/revisions", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
}

// view/compare through a whole node: a revision against itself is no
// change; two revisions named are required.
func TestTheAppCompareViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/compare?a=1&b=1", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[]`, string(v["keys"]))
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/compare?a=1", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/compare?a=1&b=99", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
}

// The app's view/settings through a whole node: latest's revision, the
// capabilities reading, the schedules.
func TestTheAppSettingsViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/settings", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var latest usecase.AppSettingsLatest
	require.NoError(t, json.Unmarshal(v["latest"], &latest))
	assert.Positive(t, latest.Revision)
	assert.Contains(t, v, "capabilities")
	assert.Contains(t, v, "keys")
	assert.Contains(t, v, "schedules")
	code, _ = getView(t, s.n, "/v1/admin/apps/nope/view/settings", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
}

// The evals matrix's cell through a whole node, at the quality module's
// view/quality/…: a cell names its revision; an unknown eval is not found.
func TestTheCellsGradesViewThroughANode(t *testing.T) {
	s := inboxNode(t)
	code, _ := getView(t, s.n, "/v1/admin/apps/inbox/view/quality/evals/nope/grades", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code, "a cell names its revision")
	code, _ = getView(t, s.n, "/v1/admin/apps/inbox/view/quality/evals/nope/grades?revision=1", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
}

// The environment's name, a node option, on views/home's head and every
// other view's head as env (docs/2026-11-08-design-console-views.md §6.1 "Found while
// mapping"); none without it.
func TestTheEnvironmentNameOnTheViews(t *testing.T) {
	s := inboxNode(t, arbortest.WithArborOptions(arbor.WithEnvironmentName("staging")))
	_, home := getView(t, s.n, "/v1/admin/views/home", s.ops.Token)
	var head usecase.EnvHead
	require.NoError(t, json.Unmarshal(home["head"], &head))
	assert.Equal(t, "staging", head.Name)
	_, apps := getView(t, s.n, "/v1/admin/views/apps", s.ops.Token)
	assert.Contains(t, string(apps["head"]), `"name":"staging"`)
	_, ov := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/overview", s.ops.Token)
	assert.Contains(t, string(ov["head"]), `"env":"staging"`)
	_, aov := getView(t, s.n, "/v1/admin/apps/inbox/view/overview", s.ops.Token)
	assert.Contains(t, string(aov["head"]), `"env":"staging"`)
	_, att := getView(t, s.n, "/v1/admin/views/attention", s.ops.Token)
	assert.JSONEq(t, `"staging"`, string(att["env"]))

	plain := inboxNode(t)
	_, home = getView(t, plain.n, "/v1/admin/views/home", plain.ops.Token)
	assert.NotContains(t, string(home["head"]), `"name"`)
}

// The app's view/overview carries the capability sheet of what latest
// runs: its first line and the whole.
func TestTheAppOverviewCarriesTheSheet(t *testing.T) {
	s := inboxNode(t)
	code, aov := getView(t, s.n, "/v1/admin/apps/inbox/view/overview", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var sheet usecase.AppSheet
	require.NoError(t, json.Unmarshal(aov["sheet"], &sheet))
	assert.NotEmpty(t, sheet.Markdown)
	assert.Positive(t, sheet.Revision)
}
