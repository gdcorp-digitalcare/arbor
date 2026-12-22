//go:build load

package load_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// K-85: a single node on SQLite with the memory ephemeral store, sessions
// opened, talked to and terminated over a simulated hour on the injected
// clock (300 of them, one every 12 s); the store's key count and bytes and
// the Go heap read every simulated 10 minutes, and again once the clock is
// past the streams' and the context's TTLs and a few more calls have been
// made. It asserts nothing: it is a measure.
//
//	go test -tags load -run TestMeasureK85 ./tests/load/ -v
func TestMeasureK85SingleNodeEphemeral(t *testing.T) {
	const (
		sessions = 300
		turns    = 3
		step     = 12 * time.Second
	)
	sq := arbortest.OpenSQLite(t, "")
	eph := memory.NewEphemeralStore()
	n := arbortest.New(t, arbortest.WithResponder(answer),
		arbortest.WithArborOptions(arbor.WithStores(sq, eph, memory.NewArtifactStore(), func(context.Context) error { return sq.Close() })))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(loadApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}})

	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	var table strings.Builder
	table.WriteString("| minute | sessions done | keys | bytes | heap |\n|---|---|---|---|---|\n")
	row := func(label string, done int) (int, int64) {
		k, b := eph.Size()
		fmt.Fprintf(&table, "| %s | %d | %d | %d | %d |\n", label, done, k, b, heap())
		return k, b
	}
	start := n.Clock.Now()
	row("0", 0)
	nextRead := 10 * time.Minute
	var kAtHour int
	for i := 1; i <= sessions; i++ {
		ses := n.Open(app, nil)
		sid := ses.Session.ID
		for j := range turns {
			n.Say(sid, "desk", loadTurns[j%len(loadTurns)], arbortest.ServiceCaller)
			n.WaitQuiet(sid)
		}
		arbortest.CloseAndWait(t, n, sid, arbortest.ServiceCaller)
		n.WaitAtRest(sid)
		n.Clock.Advance(step)
		if el := n.Clock.Now().Sub(start); el >= nextRead {
			row(fmt.Sprintf("%d", int(el.Minutes())), i)
			nextRead += 10 * time.Minute
		}
	}
	kAtHour, _ = row("end of hour", sessions)
	sessionsOpened := sessions
	// past the streams' TTL (1 h), then a few more calls; then a day and a
	// half later (the context cache's TTL is the agent's remaining lifetime)
	var kAfter int
	for _, h := range []time.Duration{3 * time.Hour, 36 * time.Hour} {
		n.Clock.Advance(h)
		for range 5 {
			ses := n.Open(app, nil)
			n.Say(ses.Session.ID, "desk", "after the hour", arbortest.ServiceCaller)
			n.WaitQuiet(ses.Session.ID)
			n.Clock.Advance(step)
		}
		sessionsOpened += 5
		kAfter, _ = row(fmt.Sprintf("+%s (+5 sessions open)", h), sessionsOpened)
	}
	t.Logf("MEASURE k85 (memory ephemeral on SQLite, %d sessions x %d turns, one per %s):\n%s", sessions, turns, step, table.String())
	t.Logf("MEASURE k85 keys per finished session at the hour: %.2f; keys after the clock passed the TTLs and more calls: %d (hour: %d)", float64(kAtHour)/sessions, kAfter, kAtHour)
	require.NotZero(t, kAtHour)
}
