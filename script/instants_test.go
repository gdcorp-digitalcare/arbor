package script

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

func instantEffects(t *testing.T, now time.Time) *effects {
	t.Helper()
	l, err := NewLoader(Options{Clock: memory.NewClock(now), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	a := &activation{app: &App{loader: l}}
	a.tc.Agent.ID = "me"
	return &effects{a: a}
}

// An instant an actor's code names, or a delay it gives with ns or us, is
// cut to the microsecond where the host makes it: the kernel's rule, so
// every store reads the same time back.
func TestASendsAtAndInAreCutToTheMicrosecond(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	e := instantEffects(t, now)

	at, err := e.sendAt("2026-11-21T12:30:00.123456789Z", nil)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 11, 21, 12, 30, 0, 123456000, time.UTC), at)

	var in domain.Duration
	require.NoError(t, json.Unmarshal([]byte(`"1500ns"`), &in))
	due, err := e.sendAt("", &in)
	require.NoError(t, err)
	assert.Equal(t, now.Add(time.Microsecond), due)
}

func TestAWakeAndAChildsLifetimeAreAtTheMicrosecond(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	e := instantEffects(t, now)
	_, err := e.apply("wake", json.RawMessage(`{"in":"2500ns","kind":"tick"}`))
	require.NoError(t, err)
	require.Len(t, e.sends, 1)
	assert.Equal(t, now.Add(2*time.Microsecond), e.sends[0].At)
}
