package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A session's money by the UTC hour its steps committed in, each hour at
// its first commit; a step that spent nothing counts nothing.
func TestSpendHoursOfASessionsSteps(t *testing.T) {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	step := func(at time.Duration, model, tool int64) domain.TurnStep {
		return domain.TurnStep{CommittedAt: t0.Add(at), Meter: domain.Meter{domain.CounterModelMicros: model, domain.CounterToolMicros: tool}}
	}
	got := catalog.SpendHoursOf([]domain.TurnStep{step(70*time.Minute, 5, 0), step(10*time.Minute, 100, 2), step(50*time.Minute, 1, 0), step(20*time.Minute, 0, 0)})
	assert.Equal(t, []catalog.SpendHour{
		{Hour: t0, At: t0.Add(10 * time.Minute), ModelMicros: 101, ToolMicros: 2},
		{Hour: t0.Add(time.Hour), At: t0.Add(70 * time.Minute), ModelMicros: 5},
	}, got)
	days := catalog.SpendRecord{Spent: []catalog.SpendHour{{Hour: t0.Add(15 * time.Hour), ModelMicros: 3}, {Hour: t0, ModelMicros: 1, ToolMicros: 1}}}.SpendDays()
	assert.Equal(t, map[string][2]int64{"2026-11-10": {1, 1}, "2026-11-11": {3, 0}}, days)
	assert.Equal(t, map[string][2]int64{"2026-11-10": {7, 8}}, catalog.SpendRecord{Opened: t0, ModelMicros: 7, ToolMicros: 8}.SpendDays(), "no hours: the totals on the day it opened")
}
