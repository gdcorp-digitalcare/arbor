package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func importingManifest(t *testing.T, imports ...string) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "care", "roots": []string{"front"}, "session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": imports,
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

func TestManifestImportsMustBeHostModules(t *testing.T) {
	m := importingManifest(t, "arbor:crypto", "arbor:http")
	assert.Equal(t, []string{"arbor:crypto", "arbor:http"}, m.Imports)

	_, err := domain.ParseManifest(json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"modules":{}}},"imports":["lodash","arbor:"]}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	fields := map[string]bool{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = true
	}
	assert.True(t, fields["imports[0]"])
	assert.True(t, fields["imports[1]"])
}

// An import's session meter is the sum of the meters of the steps it
// carries, each exactly one step, whatever the archive's own session meter
// said: the count of the ledger's step rows, which the ledger view's
// window numbers an imported session by (usecase ledgerWindow trusts the
// meter of any session that is no fork).
func TestPlanImportMeterCountsTheStepsItCarries(t *testing.T) {
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cmd := importCmdAt(at)
	cmd.Archive.Session.Meter = domain.Meter{domain.CounterSteps: 7} // the origin counted steps its file does not hold
	cmd.Archive.Head = 4
	for i := int64(1); i <= 3; i++ {
		cmd.Archive.Entries = append(cmd.Archive.Entries, domain.LedgerEntry{Pos: 1 + i, Entry: domain.EntryStep, FromAgent: "r", At: at,
			Step: &domain.TurnStep{AgentID: "r", Epoch: 1, Step: int(i), Pos: 1 + i, SessionStep: i, Meter: domain.Meter{domain.CounterSteps: 1}}})
	}
	cmd.Archive.Entries[3].ForkPoint = true
	plan, err := domain.PlanImport(cmd, at, func() int64 { return 100 })
	require.NoError(t, err)
	assert.Len(t, plan.Steps, 3)
	assert.Equal(t, int64(3), plan.Session.Meter.Get(domain.CounterSteps))
	assert.Nil(t, plan.Session.ForkedFrom)
}
