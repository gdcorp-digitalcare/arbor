package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func TestPriceSheetPutAndGet(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC))
	store := catmem.New()
	validate := func(raw []byte) (string, error) {
		if string(raw) == "bad" {
			return "", domain.Invalid("bad sheet")
		}
		return "v-" + string(raw), nil
	}
	effective := func(raw []byte) ([]byte, string, error) {
		v, err := validate(raw)
		return []byte(string(raw) + "+assumed"), v, err
	}
	put := usecase.PutPriceSheet{Store: store, Clock: clock, Validate: validate}
	get := usecase.GetPriceSheet{Store: store, Clock: clock, Effective: effective, BuiltIn: []byte("builtin")}

	// no live sheet: the built-in one, which is what prices every call
	got, err := get.Do(ctx)
	require.NoError(t, err)
	assert.True(t, got.BuiltIn)
	assert.Equal(t, "builtin+assumed", string(got.Sheet))
	assert.Equal(t, "v-builtin", got.Version)
	_, err = put.Do(ctx, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = put.Do(ctx, []byte("bad"))
	require.Error(t, err, "validation refuses before storing")
	got, err = get.Do(ctx)
	require.NoError(t, err)
	assert.True(t, got.BuiltIn, "nothing was stored")

	res, err := put.Do(domain.WithIdentity(ctx, domain.Identity{Subject: "cfo", Audience: domain.AudienceEmployee}), []byte("sheet-1"))
	require.NoError(t, err)
	assert.Equal(t, "v-sheet-1", res.Version)
	assert.Equal(t, clock.Now(), res.UpdatedAt)
	stored, err := store.GetPriceSheet(ctx)
	require.NoError(t, err)
	assert.Equal(t, "sheet-1", string(stored.Sheet), "stored as the operator wrote it")
	got, err = get.Do(ctx)
	require.NoError(t, err)
	assert.False(t, got.BuiltIn)
	assert.Equal(t, "sheet-1+assumed", string(got.Sheet), "served as the node bills by it")
	assert.Equal(t, "v-sheet-1", got.Version)
	assert.Equal(t, "cfo", res.By, "the put names who put it")
	assert.Equal(t, "cfo", got.By, "and the read names it back")
}
