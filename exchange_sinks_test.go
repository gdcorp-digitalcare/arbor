package arbor_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// countingSink counts the exchanges it is handed.
type countingSink struct{ n atomic.Int32 }

func (s *countingSink) Record(context.Context, *domain.Exchange) error {
	s.n.Add(1)
	return nil
}

// exchangesNode is a node on the scripted model with sink added through
// WithExchangeSink and Config.Exchanges set to mode, its seed 03 app
// published; ask has its front answer one message.
func exchangesNode(t *testing.T, sink *countingSink, mode string) (*arbortest.Node, func(text string)) {
	t.Helper()
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Exchanges = mode }),
		arbortest.WithArborOptions(arbor.WithExchangeSink(sink)),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("ok") }))
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := ses.Roots["front"]
	asked := 0
	return n, func(text string) {
		t.Helper()
		asked++
		n.Say(ses.Session.ID, "front", text, cust)
		n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == asked })
	}
}

// Exchanges is the kill switch for every sink (behavior.go exchangeSinks):
// a sink an embedder adds with WithExchangeSink records nothing under
// --exchanges off, as the artifact record and every other sink record nothing.
func TestExchangesOffReachesEverySink(t *testing.T) {
	on := &countingSink{}
	_, ask := exchangesNode(t, on, "")
	ask("hi")
	assert.Positive(t, on.n.Load(), "exchanges on: the added sink is handed the call")

	off := &countingSink{}
	_, ask = exchangesNode(t, off, "off")
	ask("hi")
	assert.Zero(t, off.n.Load(), "exchanges off: the added sink records nothing")
}

// The live knob (domain.TunableExchanges) switches the added sinks too:
// turned off at run time, the next call reaches none; turned on again,
// recording resumes.
func TestTheLiveExchangesKnobSwitchesEverySink(t *testing.T) {
	sink := &countingSink{}
	n, ask := exchangesNode(t, sink, "")
	ask("hi")
	require.Positive(t, sink.n.Load())

	ops := domain.WithIdentity(n.Ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead, domain.ScopeAdminWrite}})
	set := func(v string) {
		t.Helper()
		_, err := n.App.SetConfig.Do(ops, domain.TunableExchanges, v)
		require.NoError(t, err)
		n.ReflectNow() // the node reads the fleet's tunables on its reflect pass
		require.Equal(t, v, n.App.Node.Tunable(domain.TunableExchanges))
	}
	set("off")
	before := sink.n.Load()
	ask("quiet now")
	assert.Equal(t, before, sink.n.Load(), "turned off live: the added sink records nothing")

	set("artifacts")
	ask("back on")
	assert.Greater(t, sink.n.Load(), before, "turned on again: it records")
}
