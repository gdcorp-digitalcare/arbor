package workflows_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/tooltest"
)

// stressLeg is one leg of the plan's matrix (scripts/scheduled-inputs.sh,
// stress_legs).
type stressLeg struct {
	Leg       string `json:"leg"`
	Store     string `json:"store"`
	Run       string `json:"run"`
	Seeds     int64  `json:"seeds"`
	First     int64  `json:"first"`
	Timeout   int    `json:"timeout"`
	GoTimeout int    `json:"gotimeout"`
}

// planStress runs the plan as stress.yml's plan job does and returns its
// matrix and its printed lines.
func planStress(t *testing.T, env ...string) ([]stressLeg, string) {
	t.Helper()
	bash := tooltest.Path(t, tooltest.Bash)
	out := filepath.Join(t.TempDir(), "out")
	cmd := exec.Command(bash, "scripts/scheduled-inputs.sh", "plan-stress", out)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), append([]string{"SURVEY_ID=x", "SURVEY_HIT="}, env...)...)
	printed, err := cmd.CombinedOutput()
	require.NoError(t, err, string(printed))
	raw, err := os.ReadFile(out)
	require.NoError(t, err)
	var legs []stressLeg
	for _, line := range strings.Split(string(raw), "\n") {
		if m, ok := strings.CutPrefix(line, "matrix="); ok {
			require.NoError(t, json.Unmarshal([]byte(m), &legs), m)
		}
	}
	require.NotEmpty(t, legs, "the plan wrote no matrix")
	return legs, string(printed)
}

// TestTheSqliteHalvesRunExactlyTheOneLegsSeeds: sqlite's two legs (each on an
// instance of its own, since one outgrew the pool's limits) run between them
// exactly the seeds the one leg ran, none dropped and none twice, from the
// night's first seed, at an even and an odd budget; each half is a leg of the
// run, named for its half, and the plan prints each half's range.
func TestTheSqliteHalvesRunExactlyTheOneLegsSeeds(t *testing.T) {
	for _, budget := range []int64{2000, 2010} {
		legs, printed := planStress(t, "EVENT=workflow_dispatch", "WEEKLY=true", "PLAN_DATE=2026-12-20", "ARBOR_STRESS_SEEDS="+itoa(budget))
		first := int64(20807) * 100000 // 2026-12-20, days since 1970-01-01, × 100,000
		var halves []stressLeg
		for _, l := range legs {
			if l.Store == "sqlite" {
				halves = append(halves, l)
			}
		}
		require.Len(t, halves, 2, "budget %d", budget)
		sort.Slice(halves, func(i, j int) bool { return halves[i].First < halves[j].First })
		assert.Equal(t, "sqlite-1-of-2", halves[0].Leg)
		assert.Equal(t, "sqlite-2-of-2", halves[1].Leg)
		assert.Equal(t, first, halves[0].First, "the first half starts at the night's first seed")
		assert.Equal(t, halves[0].First+halves[0].Seeds, halves[1].First, "the second starts where the first ends: no gap, no overlap")
		assert.Equal(t, budget/10, halves[0].Seeds+halves[1].Seeds, "together the one leg's seeds (budget / 10)")
		for _, h := range halves {
			assert.Equal(t, "TestStress", h.Run, "each half runs every TestStress test over its seeds")
			assert.Contains(t, printed, "- stress ("+h.Leg+"): runs tonight, "+itoa(h.Seeds)+" seeds, "+itoa(h.First)+" to "+itoa(h.First+h.Seeds-1))
		}
		for _, l := range legs {
			if l.Leg != "sqlite-2-of-2" {
				assert.Equal(t, first, l.First, "every other leg starts from the night's first seed (%s)", l.Leg)
			}
		}
	}
}

// TestEveryStressLegCarriesItsTimeouts: every leg has the job's minutes and a
// go test timeout a few minutes under them (the timeout's goroutine dump
// prints before the job is killed), within the pool instance's life (330
// minutes, loaapp/loa-ci), and the leg names are unique (they name the
// job, the log and the artifact).
func TestEveryStressLegCarriesItsTimeouts(t *testing.T) {
	legs, _ := planStress(t, "EVENT=workflow_dispatch", "WEEKLY=true", "PLAN_DATE=2026-12-20")
	seen := map[string]bool{}
	for _, l := range legs {
		assert.False(t, seen[l.Leg], "leg %s twice", l.Leg)
		seen[l.Leg] = true
		assert.Positive(t, l.GoTimeout, l.Leg)
		assert.GreaterOrEqual(t, l.Timeout-l.GoTimeout, 5, "%s: go test's timeout at least 5 minutes under the job's", l.Leg)
		assert.LessOrEqual(t, l.Timeout, 320, "%s: within the instance's 330-minute life, setup included", l.Leg)
	}
	for _, s := range []string{"memory", "sqlite-1-of-2", "sqlite-2-of-2", "postgres", "runtime"} {
		assert.True(t, seen[s], "the weekly run has the leg %s", s)
	}
}

// TestANightThatIsNotSundayHasNoSqliteLeg: sqlite is weekly, and its halves
// with it.
func TestANightThatIsNotSundayHasNoSqliteLeg(t *testing.T) {
	legs, _ := planStress(t, "EVENT=schedule", "PLAN_DATE=2026-12-14")
	for _, l := range legs {
		assert.NotEqual(t, "sqlite", l.Store, l.Leg)
	}
	assert.Len(t, legs, 3)
}

// TestTheStressJobRunsThePlansLegs: stress.yml's stress job takes its name,
// its timeout, its seeds and go test's timeout from the plan's leg, so the
// plan's numbers are the ones the run uses.
func TestTheStressJobRunsThePlansLegs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(dir, "stress.yml"))
	require.NoError(t, err)
	var wf struct {
		Jobs map[string]struct {
			Name    string `yaml:"name"`
			Timeout string `yaml:"timeout-minutes"`
			Steps   []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &wf))
	job, ok := wf.Jobs["stress"]
	require.True(t, ok)
	assert.Equal(t, "stress (${{ matrix.leg }})", job.Name)
	assert.Equal(t, "${{ matrix.timeout }}", job.Timeout)
	var run string
	for _, s := range job.Steps {
		if strings.Contains(s.Run, "go test") {
			run = s.Run
		}
	}
	for _, want := range []string{`ARBOR_STRESS_SEEDS="${{ matrix.seeds }}"`, `ARBOR_STRESS_FIRST="${{ matrix.first }}"`, "-timeout ${{ matrix.gotimeout }}m"} {
		assert.Contains(t, run, want)
	}
	assert.NotContains(t, string(raw), "matrix.store }}", "a leg's files are named by its leg, so sqlite's halves do not overwrite each other")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
