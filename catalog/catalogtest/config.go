package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// testPriceSheet: no sheet is not_found.price_sheet; a put is read back
// byte for byte with its time and author; a second put replaces it; the
// stored bytes are the store's own.
func testPriceSheet(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetPriceSheet(ctx)
	assert.True(t, domain.HasCode(err, "not_found.price_sheet"), "%v", err)

	sheet := []byte("version: p1\nmodels: {}\n")
	require.NoError(t, s.PutPriceSheet(ctx, catalog.PriceSheet{Sheet: sheet, UpdatedAt: T0, By: "ops@example"}))
	sheet[0] = 'X' // the caller's bytes are theirs
	got, err := s.GetPriceSheet(ctx)
	require.NoError(t, err)
	assert.Equal(t, "version: p1\nmodels: {}\n", string(got.Sheet))
	assert.True(t, got.UpdatedAt.Equal(T0), "updated_at round-trips: %v", got.UpdatedAt)
	assert.Equal(t, "ops@example", got.By)
	got.Sheet[0] = 'Y' // nor a reader's
	again, err := s.GetPriceSheet(ctx)
	require.NoError(t, err)
	assert.Equal(t, "version: p1\nmodels: {}\n", string(again.Sheet))

	require.NoError(t, s.PutPriceSheet(ctx, catalog.PriceSheet{Sheet: []byte(`{"version":"p2"}`), UpdatedAt: T0.Add(time.Minute), By: "ops2"}))
	got, err = s.GetPriceSheet(ctx)
	require.NoError(t, err)
	assert.Equal(t, `{"version":"p2"}`, string(got.Sheet), "a put replaces the sheet")
	assert.True(t, got.UpdatedAt.Equal(T0.Add(time.Minute)))
	assert.Equal(t, "ops2", got.By)
}

// testTunables: an empty catalog lists no tunables (an empty map, not
// nil); a put is listed with its time and author, stored as given; a
// second put of a key replaces it; a delete removes one, and deleting a
// key not set is not an error; the listing is the caller's to change.
func testTunables(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	all, err := s.ListTunables(ctx)
	require.NoError(t, err)
	assert.NotNil(t, all)
	assert.Empty(t, all)

	require.NoError(t, s.PutTunable(ctx, domain.TunableMaxResidents, domain.TunableValue{Value: "64", UpdatedAt: T0, By: "ops"}))
	require.NoError(t, s.PutTunable(ctx, domain.TunableIdleHibernate, domain.TunableValue{Value: "3m", UpdatedAt: T0.Add(time.Second)}))
	all, err = s.ListTunables(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "64", all[domain.TunableMaxResidents].Value)
	assert.Equal(t, "ops", all[domain.TunableMaxResidents].By)
	assert.True(t, all[domain.TunableMaxResidents].UpdatedAt.Equal(T0))
	assert.Equal(t, "3m", all[domain.TunableIdleHibernate].Value, "stored as given; canonicalizing is the caller's")
	assert.Empty(t, all[domain.TunableIdleHibernate].By)
	delete(all, domain.TunableMaxResidents)

	require.NoError(t, s.PutTunable(ctx, domain.TunableMaxResidents, domain.TunableValue{Value: "128", UpdatedAt: T0.Add(time.Minute), By: "ops2"}))
	all, err = s.ListTunables(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2, "an upsert, not a second row")
	assert.Equal(t, domain.TunableValue{Value: "128", UpdatedAt: T0.Add(time.Minute), By: "ops2"}, normTunable(all[domain.TunableMaxResidents]))

	require.NoError(t, s.DeleteTunable(ctx, domain.TunableIdleHibernate))
	require.NoError(t, s.DeleteTunable(ctx, domain.TunableIdleHibernate), "deleting a key not set is quiet")
	require.NoError(t, s.DeleteTunable(ctx, domain.TunableMaxCalls))
	all, err = s.ListTunables(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{domain.TunableMaxResidents}, keys(all))
}

func normTunable(v domain.TunableValue) domain.TunableValue {
	v.UpdatedAt = v.UpdatedAt.UTC()
	return v
}

func keys(m map[string]domain.TunableValue) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
