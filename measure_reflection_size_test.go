//go:build measure

package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The size of a node's reflection after turns, by series, window and figure
// (docs/bugs.md, "What a node's reflection carries against what its readers
// use"). Run: go test -tags measure -run TestMeasureReflectionSize -v .
func TestMeasureReflectionSize(t *testing.T) {
	a, _ := twoNodes(t, "")
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	for i := 0; i < 3; i++ {
		cust := a.Identity(fmt.Sprintf("cust-%d", i), domain.AudienceCustomer)
		ses := a.OpenAs(cust, app, nil)
		front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
		a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
		a.WaitQuiet(ses.Session.ID)
	}
	for i := 0; i < 3; i++ {
		a.Clock.Advance(2 * time.Minute)
		a.ReflectNow()
	}
	raw, ok, err := a.App.Opened.Ephemeral.HashGet(context.Background(), domain.FleetKey(), "node-a", a.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(raw), &r))

	var hist, other int
	byName := map[string][2]int{}
	byWin := map[string][2]int{}
	byStat := map[string][2]int{}
	histSeries := map[string]bool{}
	total := 0
	for k, v := range r.Metrics {
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(v)
		n := len(kb) + len(vb) + 2
		total += n
		open, at, hash := strings.IndexByte(k, '{'), strings.LastIndex(k, "}@"), strings.LastIndexByte(k, '#')
		name, win, stat := k[:open], k[at+2:hash], k[hash+1:]
		bump := func(m map[string][2]int, key string) { c := m[key]; c[0]++; c[1] += n; m[key] = c }
		bump(byName, name)
		bump(byWin, win)
		bump(byStat, stat)
		if stat != "v" {
			hist += n
			histSeries[k[:at+1]] = true
		} else {
			other += n
		}
	}
	fmt.Printf("REFLECTION total=%d bytes, metrics=%d bytes in %d entries, histogram entries=%d bytes in %d series, counters/gauges=%d bytes\n",
		len(raw), total, len(r.Metrics), hist, len(histSeries), other)
	dump := func(title string, m map[string][2]int) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]][1] > m[keys[j]][1] })
		fmt.Println("BY", title)
		for _, k := range keys {
			fmt.Printf("  %-60s entries=%-4d bytes=%d\n", k, m[k][0], m[k][1])
		}
	}
	dump("name", byName)
	dump("window", byWin)
	dump("stat", byStat)
	// the cuts proposed in docs/2026-11-21-report-reflection-readers.md, each
	// on top of the one before: bytes of the metrics map left (the JSON of
	// its entries) and what the whole reflection would be
	unread := func(name string) bool {
		for _, p := range []string{"arbor.runtime.step.", "arbor.runtime.commit.", "arbor.runtime.notices", "arbor.meter.unpriced_calls",
			"arbor.redis.pool.", "arbor.views.books.", "arbor.runtime.lease.renew.", "arbor.runtime.node_events.", "arbor.runtime.wake."} {
			if strings.HasPrefix(name, p) {
				return true
			}
		}
		return false
	}
	steps := []struct {
		label string
		drop  func(name, win, stat string) bool
	}{
		{"as is", func(string, string, string) bool { return false }},
		{"A: drop the series no reader decodes", func(n, w, st string) bool { return unread(n) }},
		{"B: A and the histograms' sum", func(n, w, st string) bool { return unread(n) || st == "sum" }},
		{"C: B and the 15m window", func(n, w, st string) bool { return unread(n) || st == "sum" || w == "15m" }},
	}
	meta := len(raw) - total
	for _, st := range steps {
		left, n := 0, 0
		for k, v := range r.Metrics {
			open, at, hash := strings.IndexByte(k, '{'), strings.LastIndex(k, "}@"), strings.LastIndexByte(k, '#')
			if st.drop(k[:open], k[at+2:hash], k[hash+1:]) {
				continue
			}
			kb, _ := json.Marshal(k)
			vb, _ := json.Marshal(v)
			left += len(kb) + len(vb) + 2
			n++
		}
		fmt.Printf("CUT %-45s metrics=%d bytes in %d entries, reflection=%d bytes\n", st.label, left, n, meta+left)
	}
	var rest domain.NodeReflection = r
	rest.Metrics = nil
	rb, _ := json.Marshal(rest)
	fmt.Printf("REFLECTION without metrics=%d bytes\n", len(rb))
}
