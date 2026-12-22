package arbortest_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func reflectionOf(t *testing.T, n *arbortest.Node) domain.NodeReflection {
	t.Helper()
	raw, ok, err := n.App.Stores.Ephemeral.HashGet(n.Ctx, domain.FleetKey(), "node-arbortest", n.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "the node's reflection is in the fleet hash")
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(raw), &r))
	return r
}

// ReflectNow is the pass the tick does: the reflection is written at the
// clock's now, the metrics are sampled into it, and the fleet's tunables are
// read (a live knob set after the start takes effect only then).
func TestReflectNowDoesTheTicksPass(t *testing.T) {
	n := arbortest.New(t)
	before := n.App.Node.Tunable(domain.TunableIdleHibernate)
	row, err := n.App.SetConfig.Do(domain.WithIdentity(n.Ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead, domain.ScopeAdminWrite}}), domain.TunableIdleHibernate, "7m")
	require.NoError(t, err)
	require.Equal(t, "7m0s", row.Value)
	n.ReflectNow() // brings the start's pass in order: the knob may or may not have been read there
	n.Clock.Advance(time.Minute)
	n.ReflectNow()

	assert.Equal(t, "7m0s", n.App.Node.Tunable(domain.TunableIdleHibernate), "the tunable was read (before: %s)", before)
	r := reflectionOf(t, n)
	assert.Equal(t, n.Clock.Now(), r.Seen.UTC(), "the reflection was written at the clock's now")
	assert.NotEmpty(t, r.Metrics, "the metrics were sampled into it")
}

// A test node's reflect loop is ticked by nothing but ReflectNow: its timer
// is the harness's and is armed once at the start and once per pass, never
// on a real source, and nothing runs a pass between two explicit
// calls however many turns run or however far the clock moves.
func TestAnArbortestNodesReflectLoopTicksOnlyWhenTold(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }))
	n.ReflectNow()
	require.Equal(t, 2, n.ReflectPasses(), "the start's pass and the call's")
	assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second}, n.ReflectArms(), "armed at the start and once for the pass, on the harness's source")

	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "hello", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.Clock.Advance(time.Hour)
	n.Kick()
	n.WaitQuiet(ses.Session.ID)

	assert.Equal(t, 2, n.ReflectPasses(), "turns and an hour of the injected clock finished no pass")
	assert.Len(t, n.ReflectArms(), 2, "and armed nothing")
	n.ReflectNow()
	assert.Equal(t, 3, n.ReflectPasses())
}

// A pass whose reflection write the store refuses is a finished pass:
// ReflectNow returns, and the reflection in the fleet hash is the older one.
func TestReflectNowReturnsWhenTheStoreRefusesTheWrite(t *testing.T) {
	n := arbortest.New(t)
	n.ReflectNow()
	older := reflectionOf(t, n)
	eph, ok := n.App.Opened.Ephemeral.(*memory.EphemeralStore)
	require.True(t, ok)
	eph.FailNext("HashSet", nil)
	n.Clock.Advance(time.Second) // inside the hash's ttl, so the older reflection is still there
	n.ReflectNow()
	assert.Equal(t, 3, n.ReflectPasses())
	assert.Equal(t, older.Seen, reflectionOf(t, n).Seen, "the refused write left the older reflection")
	n.ReflectNow()
	assert.Equal(t, n.Clock.Now(), reflectionOf(t, n).Seen.UTC(), "and the next pass writes")
}
