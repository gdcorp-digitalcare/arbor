//go:build measure && integration

package redis_test

import (
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// The success path of the store on a real server (K-51: the classifier runs
// on the error path only): the median of 200 calls of an AppendStream and of
// a non-blocking ReadStreams, with the machine's load average. Run on the
// store before and after the change:
//
//	ARBOR_VALKEY_SERVER=... go test -tags measure -run TestMeasure_SuccessPath -v ./store/redis/
func TestMeasure_SuccessPath(t *testing.T) {
	srv := integtest.StartValkey(t)
	s := arborredis.NewEphemeralStore(srv.Client(failFast), "m")
	k := domain.OutboxStreamKey("s1", "a1")
	t0 := time.Unix(1000, 0)
	const n = 200
	median := func(f func(i int)) time.Duration {
		d := make([]time.Duration, n)
		for i := 0; i < n; i++ {
			st := time.Now()
			f(i)
			d[i] = time.Since(st)
		}
		sort.Slice(d, func(a, b int) bool { return d[a] < d[b] })
		return d[n/2]
	}
	for i := 0; i < 20; i++ { // warm the connection
		_, _ = s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{MaxLen: 100}, t0)
	}
	load, _ := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	app := median(func(i int) {
		if _, err := s.AppendStream(bg, k, nil, map[string]string{"a": "b"}, domain.AppendOpts{MaxLen: 100}, t0); err != nil {
			t.Fatal(err)
		}
	})
	read := median(func(i int) {
		if _, err := s.ReadStreams(bg, []domain.StreamRead{{Key: k}}, 10, false, t0); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("MEASURE AppendStream median of %d: %v; ReadStreams (no block) median of %d: %v; load %s", n, app, n, read, strings.TrimSpace(string(load)))
}
