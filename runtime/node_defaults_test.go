package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/store/memory"
)

// The node's defaults are what Config's comments and the quality report
// (docs/quality-report.md §1: a 30-second lease renewed every 10 seconds, a
// poll every second) say they are, whether a node is built from
// DefaultConfig or from a Config that leaves a field zero: a changed
// default changes every deployment that does not set it.

func TestDefaultConfigIsTheDocumentedDefaults(t *testing.T) {
	assert.Equal(t, Config{
		NodeID: "n1", LeaseTTL: 30 * time.Second, PollInterval: time.Second, MaxResidents: 256,
		IdleHibernate: 5 * time.Minute, OutboxMaxLen: 1000, DeltaMaxLen: 1000, StreamTTL: time.Hour,
		ClaimDelayBase: 5 * time.Millisecond, StallTimeout: 2 * time.Minute, MaxTurnDuration: 15 * time.Minute,
		ReflectInterval: 2 * time.Second, StoreWait: 250 * time.Millisecond,
	}, DefaultConfig("n1"))
}

func TestANodeFillsTheFieldsAConfigLeavesZero(t *testing.T) {
	deps := Deps{Coord: memory.NewCoordinationStore(), Streams: memory.NewEphemeralStore(), Behavior: newFakeBehavior(), Clock: memory.NewClock(t0)}
	got := New(Config{NodeID: "n1"}, deps).cfg
	assert.Equal(t, 30*time.Second, got.LeaseTTL)
	assert.Equal(t, time.Second, got.PollInterval)
	assert.Equal(t, 256, got.MaxResidents)
	assert.Equal(t, 10*time.Second, got.SweepInterval, "PollInterval*10")
	assert.Equal(t, time.Minute, got.RepumpAge, "2 × LeaseTTL")
	assert.Equal(t, 2*time.Minute, got.StallTimeout)
	assert.Equal(t, 15*time.Minute, got.MaxTurnDuration)
	assert.Equal(t, CommitEveryEvent, got.CommitPolicy)
	assert.Equal(t, 250*time.Millisecond, got.StoreWait)

	// a field the Config sets is kept, and the derived defaults follow it
	got = New(Config{NodeID: "n1", LeaseTTL: 12 * time.Second, PollInterval: 3 * time.Second}, deps).cfg
	assert.Equal(t, 12*time.Second, got.LeaseTTL)
	assert.Equal(t, 30*time.Second, got.SweepInterval)
	assert.Equal(t, 24*time.Second, got.RepumpAge)
}

func TestANodeRefusesToBuildWithoutItsRequiredDeps(t *testing.T) {
	full := Deps{Coord: memory.NewCoordinationStore(), Streams: memory.NewEphemeralStore(), Behavior: newFakeBehavior(), Clock: memory.NewClock(t0)}
	for name, drop := range map[string]func(*Deps){
		"Coord":    func(d *Deps) { d.Coord = nil },
		"Streams":  func(d *Deps) { d.Streams = nil },
		"Behavior": func(d *Deps) { d.Behavior = nil },
		"Clock":    func(d *Deps) { d.Clock = nil },
	} {
		d := full
		drop(&d)
		assert.PanicsWithValue(t, "runtime: Deps."+name+" is required", func() { New(Config{NodeID: "n1"}, d) }, name)
	}
}
