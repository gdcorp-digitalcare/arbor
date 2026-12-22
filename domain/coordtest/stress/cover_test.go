package stress

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// modelCover is the sequential mode's coverage of seeds first..first+n-1
// at ops operations, the generator against the model alone (the model's
// counts are the run's counts on every store: Model.cover).
func modelCover(first int64, n, ops int) Coverage {
	ctx := context.Background()
	cover := Coverage{}
	for seed := first; seed < first+int64(n); seed++ {
		m := NewModel()
		g := NewGen(seed, m)
		g.Skip = skipped()
		apply := func(op Op) { g.Observe(op, Exec(ctx, m, op)) }
		for i := 0; i < ops; i++ {
			apply(g.Next())
		}
		for op, ok := g.Drain(); ok; op, ok = g.Drain() {
			apply(op)
		}
		cover.merge(m.cover)
	}
	return cover
}

// The generator reaches every sequential situation at the default budgets
// of the stores' stress tests (memory's, Postgres's and SQLite's, the
// smallest of them), read off the model alone: a store's coverage subtest
// then fails only for what the store's own run did differently. A change
// to the generator reruns this, and the stores' coverage, before it is
// assumed to keep the situations (checkCoverage).
func TestTheGeneratorReachesEverySituationAtTheStoresBudgets(t *testing.T) {
	for _, b := range []struct {
		store string
		seeds int
		ops   int
	}{{"sqlite", 4, 150}, {"postgres", 8, 150}, {"memory", 12, 250}} {
		for _, name := range modelCover(1, b.seeds, b.ops).Missing("sequential") {
			t.Errorf("%s's budget (%d seeds from 1 × %d ops): situation %s never occurred", b.store, b.seeds, b.ops, name)
		}
	}
}

// Coverage is asserted at the per-push default; at another budget only with
// ARBOR_STRESS_COVER set (the nightly), each missing situation named with
// the seeds the run took.
func TestCoverageIsAssertedOffTheDefaultOnlyWhenAsked(t *testing.T) {
	given := Budget{Seeds: 3, First: 1, Ops: 150, Cover: true}
	nightly := given
	nightly.Seeds, nightly.First = 400, 2000000
	empty := Coverage{}

	missing, skip := coverageVerdict("sequential", given, given, empty)
	assert.Empty(t, skip, "the default budget is checked")
	assert.NotEmpty(t, missing)

	_, skip = coverageVerdict("sequential", given, nightly, empty)
	assert.NotEmpty(t, skip, "another budget is skipped by default")

	nightly.Process = Process{Getenv: func(k string) string {
		if k == "ARBOR_STRESS_COVER" {
			return "1"
		}
		return ""
	}}
	missing, skip = coverageVerdict("sequential", given, nightly, empty)
	assert.Empty(t, skip)
	require.NotEmpty(t, missing)
	assert.Contains(t, missing[0], "seeds 2000000 to 2000399 × 150 ops")
	assert.Contains(t, missing[0], "sequential run")
}
