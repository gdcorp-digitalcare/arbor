package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// newTunedHarness is a node reflecting every 2s over the fleet's settings
// kept in a catalog (in process).
func newTunedHarness(t *testing.T, mod func(*Config)) (*harness, domain.Tunables) {
	t.Helper()
	var fleet domain.Tunables
	h := newHarnessDeps(t, func(c *Config) {
		c.ReflectInterval = 2 * time.Second
		if mod != nil {
			mod(c)
		}
	}, func(d *Deps) {
		fleet = catalog.Tunables(catmem.New(), d.Clock)
		d.Tunables = fleet
	})
	return h, fleet
}

func (h *harness) setKnob(s domain.Tunables, key, value string) {
	h.t.Helper()
	require.NoError(h.t, s.Set(context.Background(), key, domain.TunableValue{Value: value, UpdatedAt: h.clock.Now(), By: "ops"}))
}

// tick moves the node through two reflections after anything the test set
// before calling it. The reflect loop arms its next tick before each write
// (reflect), so once a reflection is seen, advancing the clock one interval
// and firing the fake timers makes the next: each pass waits for one write,
// never for a while. The first write seen may have read the knobs before
// the test set them (it was in flight); the second ticked after this call
// began, so it read them after.
func (h *harness) tick() {
	h.t.Helper()
	for len(h.reflections) > 0 {
		<-h.reflections
	}
	for got := 0; got < 2; got++ {
		h.clock.Advance(h.cfg.ReflectInterval)
		h.timers.Fire()
		recv(h.t, h.reflections, "a reflection")
	}
}

// A fleet value for a live knob is read on the next reflect tick, not on
// every call, and from then on the node runs it: here the idle window of
// the next turn (4m boot, 1m fleet; one resident of four scales it to 45s).
func TestFleetSetChangesTheIdleWindowOnTheNextTick(t *testing.T) {
	h, fleet := newTunedHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	recv(t, h.reflections, "first reflection")
	assert.Equal(t, "4m0s", h.node.Tunable(domain.TunableIdleHibernate), "boot value")
	assert.Equal(t, "4m0s", h.fleet()[nodeA].Config[domain.TunableIdleHibernate], "the reflection carries the effective value")

	h.setKnob(fleet, domain.TunableIdleHibernate, "1m")
	assert.Equal(t, "4m0s", h.node.Tunable(domain.TunableIdleHibernate), "not before the next tick")
	h.tick()
	assert.Equal(t, "1m0s", h.node.Tunable(domain.TunableIdleHibernate), "canonical fleet value after the tick")
	assert.Equal(t, "1m0s", h.fleet()[nodeA].Config[domain.TunableIdleHibernate])

	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")
	h.clock.Advance(45*time.Second - time.Second)
	h.ticks.Fire()
	assert.Zero(t, h.ticks.Others(), "the idle hold's timer was not delivered: only the loops' timers fired")
	assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "still resident before the fleet's scaled idle elapses")
	h.clock.Advance(time.Second)
	h.ticks.Fire()
	recv(t, h.hibernates, "hibernated at 45s, not the boot 3m")

	// Unset: back to the boot value on the next tick.
	require.NoError(t, fleet.Unset(context.Background(), domain.TunableIdleHibernate))
	h.tick()
	assert.Equal(t, "4m0s", h.node.Tunable(domain.TunableIdleHibernate))
}

// A live max_residents bounds the poll's claims from the next tick.
func TestFleetMaxResidentsBoundsClaims(t *testing.T) {
	h, fleet := newTunedHarness(t, nil)
	h.start()
	recv(t, h.reflections, "first reflection")
	h.setKnob(fleet, domain.TunableMaxResidents, "1")
	h.tick()
	assert.Equal(t, 1, h.node.maxResidents())
}

// A boot-only knob is reported (its boot value, so the fleet's differing
// value shows as drift) but never applied while the node runs.
func TestBootOnlyKnobIsReportedNotApplied(t *testing.T) {
	h, fleet := newTunedHarness(t, nil)
	h.start()
	recv(t, h.reflections, "first reflection")
	h.setKnob(fleet, domain.TunablePollInterval, "5s")
	h.setKnob(fleet, domain.TunableLeaseTTL, "1m")
	h.tick()
	assert.Equal(t, "1s", h.node.Tunable(domain.TunablePollInterval))
	cfg := h.fleet()[nodeA].Config
	assert.Equal(t, "1s", cfg[domain.TunablePollInterval])
	assert.Equal(t, ttl.String(), cfg[domain.TunableLeaseTTL])
}

// Every registered knob is in the reflection; keys the node does not own
// come from Config.Knobs, and the registry's default fills the rest.
func TestReflectionCarriesEveryKnob(t *testing.T) {
	h, _ := newTunedHarness(t, func(c *Config) { c.Knobs = map[string]string{domain.TunableMaxCalls: "10"} })
	h.start()
	recv(t, h.reflections, "first reflection")
	cfg := h.fleet()[nodeA].Config
	for _, k := range domain.TunableKeys().All() {
		assert.Contains(t, cfg, k.Key)
	}
	assert.Equal(t, "10", cfg[domain.TunableMaxCalls])
	assert.Equal(t, "8", cfg[domain.TunableMaxParallelTool], "registry default")
	assert.Equal(t, "4", cfg[domain.TunableMaxResidents])
	assert.Equal(t, "2s", cfg[domain.TunableReflectInterval])
}

// A value that does not validate (written by hand into the hash) is
// ignored: the node keeps its boot value.
func TestInvalidFleetValueIsIgnored(t *testing.T) {
	h, fleet := newTunedHarness(t, nil)
	h.start()
	recv(t, h.reflections, "first reflection")
	h.setKnob(fleet, domain.TunableIdleHibernate, "soon")
	h.setKnob(fleet, domain.TunableMaxResidents, "0")
	h.tick()
	assert.Equal(t, "4m0s", h.node.Tunable(domain.TunableIdleHibernate))
	assert.Equal(t, "4", h.node.Tunable(domain.TunableMaxResidents))
}

// A read-only (static) store leaves the node on its boot values: it says
// what was set at boot, and the boot configuration is that.
func TestReadOnlyStoreLeavesBootValues(t *testing.T) {
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		d.Tunables = domain.NewStaticTunables(map[string]string{domain.TunableIdleHibernate: "1m0s"})
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	h.tick()
	assert.Equal(t, "4m0s", h.node.Tunable(domain.TunableIdleHibernate))
}

// node.events off at the fleet silences the node's event window.
func TestFleetNodeEventsOffSilencesActivity(t *testing.T) {
	act := &recordingActivity{}
	var fleet domain.Tunables
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		fleet = catalog.Tunables(catmem.New(), d.Clock)
		d.Tunables = fleet
		d.Activity = act
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	h.setKnob(fleet, domain.TunableNodeEvents, "off")
	h.tick()
	before := len(act.of(domain.NodeEventSweep))
	h.node.emit(domain.NodeEventSweep, nil)
	assert.Equal(t, before, len(act.of(domain.NodeEventSweep)), "off: nothing emitted")
	require.NoError(t, fleet.Unset(context.Background(), domain.TunableNodeEvents))
	h.tick()
	h.node.emit(domain.NodeEventSweep, nil)
	assert.Equal(t, before+1, len(act.of(domain.NodeEventSweep)))
}
