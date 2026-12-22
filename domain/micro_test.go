package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An instant a node makes that is not its clock's own is cut to the
// microsecond where it is made, the kernel's rule, so every store reads
// back the time that was written.
func TestMicroCutsToTheMicrosecond(t *testing.T) {
	x := time.Date(2026, 11, 21, 12, 0, 0, 123456000, time.UTC)
	assert.Equal(t, x, domain.Micro(x.Add(789*time.Nanosecond)))
	assert.True(t, domain.Micro(time.Time{}).IsZero())
}

func TestMicroRowsCutsEveryTimeItHolds(t *testing.T) {
	x := time.Date(2026, 11, 21, 12, 0, 0, 123456000, time.UTC)
	dirty := x.Add(400 * time.Nanosecond)
	type row struct {
		At   time.Time
		Due  *time.Time
		List []time.Time
		Raw  json.RawMessage
	}
	in := []row{{At: dirty, Due: &dirty, List: []time.Time{dirty}, Raw: json.RawMessage(`{}`)}}
	out := domain.MicroRows(in)
	assert.Equal(t, x, out[0].At)
	assert.Equal(t, x, *out[0].Due)
	assert.Equal(t, x, out[0].List[0])
	assert.Equal(t, dirty, in[0].At, "the input is never written")
	assert.Equal(t, dirty, *in[0].Due)
}

// A duration a bundle or a setting declares with ns or us is cut to the
// microsecond, so now plus it (a wake, a held call's expiry, an actor's
// lifetime) is an instant at the microsecond.
func TestADurationIsCutToTheMicrosecondWhereItIsRead(t *testing.T) {
	for in, want := range map[string]time.Duration{
		`"1500ns"`: time.Microsecond, `"2us"`: 2 * time.Microsecond, `"500ns"`: time.Microsecond, `"0s"`: 0, `"-1ns"`: -time.Nanosecond, `"-1500ns"`: -1500 * time.Nanosecond, `"999ns"`: time.Microsecond,
		`"1m"`: time.Minute, `250`: 250 * time.Millisecond,
	} {
		var d domain.Duration
		require.NoError(t, json.Unmarshal([]byte(in), &d), in)
		assert.Equal(t, want, d.D(), in)
	}
	var life domain.LifetimeConfig
	require.NoError(t, json.Unmarshal([]byte(`{"max":"1h0m0s1500ns"}`), &life))
	assert.Equal(t, time.Hour+time.Microsecond, life.Max.D())

	// a positive delay under a microsecond is never "at once"
	var short domain.LifetimeConfig
	require.NoError(t, json.Unmarshal([]byte(`{"max":"999ns"}`), &short))
	assert.Equal(t, time.Microsecond, short.Max.D())
}

// The rows of an imported archive keep the microsecond, as a fork's do.
func TestPlanImportCutsTheArchivesTimesToTheMicrosecond(t *testing.T) {
	x := time.Date(2026, 11, 10, 12, 0, 0, 123456000, time.UTC)
	dirty := x.Add(400 * time.Nanosecond)
	plan, err := domain.PlanImport(importCmdAt(dirty), x, func() int64 { return 1 })
	require.NoError(t, err)
	require.NotEmpty(t, plan.Messages)
	for _, m := range plan.Messages {
		assert.Equal(t, 0, m.CreatedAt.Nanosecond()%1000, "created")
		assert.Equal(t, 0, m.DeliverAt.Nanosecond()%1000, "due")
	}
	for _, a := range plan.Agents {
		assert.Equal(t, 0, a.CreatedAt.Nanosecond()%1000, "agent")
		assert.Equal(t, 0, a.MaxLifetimeAt.Nanosecond()%1000, "lifetime")
	}
	assert.Equal(t, 0, plan.Session.CreatedAt.Nanosecond()%1000)
}

func importCmdAt(at time.Time) domain.ImportCmd {
	due := at.Add(time.Hour)
	return domain.ImportCmd{NewID: "I", By: "op", AgentIDs: map[string]string{"r": "I-r"},
		Archive: domain.Archive{Head: 1,
			Session: domain.Session{ID: "S", App: "app", CreatedAt: at},
			Actors:  []domain.Agent{{ID: "r", SessionID: "S", CreatedAt: at, MaxLifetimeAt: due}},
			Entries: []domain.LedgerEntry{{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "r", Seq: 1, At: at, DeliverAt: &due, ForkPoint: true}}}}
}
