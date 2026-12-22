package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An outside archive's actor row may carry no times at all. The import
// gives such an agent the default lifetime, never "now", which the sweep
// would end at once (F-13).
func TestPlanImportGivesAnActorWithNoTimesTheDefaultLifetime(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	cmd := importCmdAt(at)
	cmd.Archive.Actors[0].CreatedAt = time.Time{}
	cmd.Archive.Actors[0].MaxLifetimeAt = time.Time{}
	plan, err := domain.PlanImport(cmd, now, func() int64 { return 1 })
	require.NoError(t, err)
	require.Len(t, plan.Agents, 1)
	got := plan.Agents[0].MaxLifetimeAt
	assert.True(t, got.After(now), "the imported agent is not past its lifetime at its birth: %v", got)
	assert.Equal(t, now.Add(domain.DefaultLifetime().Max.D()), got)
}

// An outbox row's audience is its own (LedgerEntry.For) when the row
// names one; the outside's rows are the fallback (F-14).
func TestForkSourceOfReadsAnOutboxRowsOwnAudience(t *testing.T) {
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	who := domain.EntryFor("participant:p1")
	src := domain.ForkSourceOf(domain.Archive{Head: 1, Entries: []domain.LedgerEntry{
		{Pos: 1, Entry: "outbox", Kind: "reply", FromAgent: "a", At: at, For: who, ForkPoint: true},
	}})
	require.Len(t, src.Outbox, 1)
	assert.Equal(t, who, src.Outbox[0].For)
}
