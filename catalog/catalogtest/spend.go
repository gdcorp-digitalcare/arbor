package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
)

// testSpendRecordOnce: a session's final meter is added to its (app,
// revision, ingress, day) row once; recording it again, with any
// numbers, changes nothing; sessions of the same group add up; another
// ingress, revision or app is a row of its own.
func testSpendRecordOnce(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	rows, err := s.ReadSpend(ctx, "", time.Time{})
	require.NoError(t, err)
	assert.Empty(t, rows)

	rec := catalog.SpendRecord{Session: "s1", App: "care", Revision: 1, Ingress: "prod", Opened: T0, ModelMicros: 700, ToolMicros: 300}
	got, err := s.RecordSpend(ctx, rec)
	require.NoError(t, err)
	assert.True(t, got)
	rec2, err := s.SpendRecorded(ctx, []string{"s1", "nope"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"s1": true}, rec2, "recorded, and only what was")
	again := rec
	again.ModelMicros = 9999
	got, err = s.RecordSpend(ctx, again)
	require.NoError(t, err)
	assert.False(t, got, "a session already recorded is a no-op")

	for _, r := range []catalog.SpendRecord{
		{Session: "s2", App: "care", Revision: 1, Ingress: "prod", Opened: T0.Add(time.Hour), ModelMicros: 50, ToolMicros: 0},
		{Session: "s6", App: "care", Revision: 1, Ingress: "latest", Opened: T0, ModelMicros: 4},
		{Session: "s3", App: "care", Revision: 2, Opened: T0, ModelMicros: 1},
		{Session: "s4", App: "care", Revision: 1, Opened: T0, ToolMicros: 2},
		{Session: "s5", App: "other", Revision: 1, Opened: T0, ModelMicros: 3},
	} {
		got, err := s.RecordSpend(ctx, r)
		require.NoError(t, err)
		assert.True(t, got, r.Session)
	}

	rows, err = s.ReadSpend(ctx, "care", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []catalog.SpendRow{
		{App: "care", Revision: 1, Ingress: "", Day: "2026-09-13", Sessions: 1, ToolMicros: 2, TotalMicros: 2},
		{App: "care", Revision: 1, Ingress: "latest", Day: "2026-09-13", Sessions: 1, ModelMicros: 4, TotalMicros: 4},
		{App: "care", Revision: 1, Ingress: "prod", Day: "2026-09-13", Sessions: 2, ModelMicros: 750, ToolMicros: 300, TotalMicros: 1050},
		{App: "care", Revision: 2, Ingress: "", Day: "2026-09-13", Sessions: 1, ModelMicros: 1, TotalMicros: 1},
	}, rows, "ordered by app, revision, ingress, day; the app's rows only")
	all, err := s.ReadSpend(ctx, "", time.Time{})
	require.NoError(t, err)
	assert.Len(t, all, 5, "an empty app is every app")
}

// testSpendReadWindow: a read keeps the rows on or after the UTC day of
// since; a session is counted under the UTC day it opened.
func testSpendReadWindow(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	late := time.Date(2026, 9, 13, 23, 59, 0, 0, time.FixedZone("west", -5*3600)) // 2026-09-14 04:59 UTC
	for i, o := range []time.Time{T0.Add(-48 * time.Hour), T0, late} {
		_, err := s.RecordSpend(ctx, catalog.SpendRecord{Session: string(rune('a' + i)), App: "care", Revision: 1, Opened: o, ModelMicros: 10})
		require.NoError(t, err)
	}
	days := func(since time.Time) []string {
		rows, err := s.ReadSpend(ctx, "care", since)
		require.NoError(t, err)
		var out []string
		for _, r := range rows {
			out = append(out, r.Day)
		}
		return out
	}
	assert.Equal(t, []string{"2026-09-11", "2026-09-13", "2026-09-14"}, days(time.Time{}))
	assert.Equal(t, []string{"2026-09-13", "2026-09-14"}, days(T0.Add(-time.Hour)), "the day of since is kept whole")
	assert.Equal(t, []string{"2026-09-14"}, days(T0.Add(12*time.Hour)))
	assert.Empty(t, days(T0.Add(72*time.Hour)))
}

// testSpendByTheHourSpent: a record that says when its money was spent
// puts each hour's on the UTC day it was spent (the session's count on the
// day it opened), and keeps the hours themselves: a read from an hour on
// lists them by hour, then session, with the first commit of each.
func testSpendByTheHourSpent(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	opened := T0.Add(11 * time.Hour) // 2026-09-13 23:00 UTC
	h1 := catalog.SpendHour{Hour: opened, At: opened.Add(10 * time.Minute), ModelMicros: 100, ToolMicros: 5}
	h2 := catalog.SpendHour{Hour: opened.Add(2 * time.Hour), At: opened.Add(2*time.Hour + time.Minute), ModelMicros: 40}
	got, err := s.RecordSpend(ctx, catalog.SpendRecord{Session: "s1", App: "care", Revision: 1, Ingress: "prod", Opened: opened,
		ModelMicros: 140, ToolMicros: 5, Spent: []catalog.SpendHour{h1, h2}})
	require.NoError(t, err)
	require.True(t, got)
	other := catalog.SpendHour{Hour: opened, At: opened.Add(30 * time.Minute), ToolMicros: 7}
	_, err = s.RecordSpend(ctx, catalog.SpendRecord{Session: "s0", App: "care", Revision: 2, Opened: opened, ToolMicros: 7, Spent: []catalog.SpendHour{other}})
	require.NoError(t, err)
	_, err = s.RecordSpend(ctx, catalog.SpendRecord{Session: "x", App: "other", Revision: 1, Opened: opened, ModelMicros: 1, Spent: []catalog.SpendHour{{Hour: opened, At: opened, ModelMicros: 1}}})
	require.NoError(t, err)

	rows, err := s.ReadSpend(ctx, "care", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []catalog.SpendRow{
		{App: "care", Revision: 1, Ingress: "prod", Day: "2026-09-13", Sessions: 1, ModelMicros: 100, ToolMicros: 5, TotalMicros: 105},
		{App: "care", Revision: 1, Ingress: "prod", Day: "2026-09-14", ModelMicros: 40, TotalMicros: 40},
		{App: "care", Revision: 2, Ingress: "", Day: "2026-09-13", Sessions: 1, ToolMicros: 7, TotalMicros: 7},
	}, rows, "the money on the day it was spent, the session on the day it opened")

	hours, err := s.ReadSpendHours(ctx, "care", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []catalog.SpendHourRow{
		{Session: "s0", App: "care", Revision: 2, SpendHour: other},
		{Session: "s1", App: "care", Revision: 1, Ingress: "prod", SpendHour: h1},
		{Session: "s1", App: "care", Revision: 1, Ingress: "prod", SpendHour: h2},
	}, hours)
	late, err := s.ReadSpendHours(ctx, "care", opened.Add(time.Hour+30*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []catalog.SpendHourRow{{Session: "s1", App: "care", Revision: 1, Ingress: "prod", SpendHour: h2}}, late, "from the hour of since on")
	all, err := s.ReadSpendHours(ctx, "", time.Time{})
	require.NoError(t, err)
	assert.Len(t, all, 4)
	_, err = s.RecordSpend(ctx, catalog.SpendRecord{Session: "s1", App: "care", Revision: 1, Opened: opened, Spent: []catalog.SpendHour{h1}})
	require.NoError(t, err)
	again, err := s.ReadSpendHours(ctx, "care", time.Time{})
	require.NoError(t, err)
	assert.Len(t, again, 3, "a session recorded again keeps its hours as they were")
}
