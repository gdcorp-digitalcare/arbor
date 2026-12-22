package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestPlaceByAppIsTheAppFoldedIntoThePattern(t *testing.T) {
	for app, want := range map[string]string{
		"care":                  "care",
		"arbor-quality":         "arbor-quality",
		"support_handoff":       "support_handoff",
		"Care.TS":               "care-ts",
		"-lead":                 "lead",
		"__x":                   "x",
		"":                      "",
		"...":                   "",
		strings.Repeat("a", 80): strings.Repeat("a", 64),
	} {
		got := domain.PlaceByApp(app, "any-partition")
		assert.Equal(t, want, got, "app %q", app)
		if got != "" {
			assert.True(t, domain.ValidPlacement(got), "%q is a placement", got)
		}
	}
	assert.Equal(t, domain.PlaceByApp("care", "acme"), domain.PlaceByApp("care", ""), "by app: the partition does not move it")
}

func TestSessionIDCarriesItsPlacement(t *testing.T) {
	id, err := domain.PlacedID("care", "0b6c")
	require.NoError(t, err)
	assert.Equal(t, "care.0b6c", id)
	assert.Equal(t, "care", domain.PlacementOf(id))

	id, err = domain.PlacedID("", "0b6c")
	require.NoError(t, err)
	assert.Equal(t, "0b6c", id, "the default placement adds nothing")
	assert.Equal(t, "", domain.PlacementOf(id))

	for _, bad := range []string{"Care", "-x", "a.b", "a b", strings.Repeat("a", 65)} {
		_, err := domain.PlacedID(bad, "0b6c")
		assert.True(t, domain.HasCode(err, domain.CodeInternal), "placement %q is refused: %v", bad, err)
	}
	_, err = domain.PlacedID("care", "")
	assert.Error(t, err, "an empty raw id")
}

func TestPlacementOfSplitsAtTheFirstDot(t *testing.T) {
	for id, want := range map[string]string{
		"care.00000000-0000-4000-8000-000000000001": "care",
		"care.a.b":       "care",
		"s1":             "",
		"Care.x":         "",
		".x":             "",
		"a b.x":          "",
		"arbor-quality.": "arbor-quality",
	} {
		assert.Equal(t, want, domain.PlacementOf(id), "id %q", id)
	}
}

func TestPlacedWithRefusesAnotherPlacement(t *testing.T) {
	assert.NoError(t, domain.PlacedWith("care.b", "care.a", "new_id"))
	assert.NoError(t, domain.PlacedWith("b", "a", "new_id"), "two of the default placement")
	err := domain.PlacedWith("rpg.b", "care.a", "new_id")
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "new_id", domain.As(err).Details[0].Field)
	assert.Error(t, domain.PlacedWith("b", "care.a", "id"), "the default is a placement of its own")
}

func TestANilPlacerPlacesByApp(t *testing.T) {
	var p domain.Placer
	assert.Equal(t, "care", p.Place("care", "acme"))
	p = func(app, partition string) string { return "t-" + partition }
	assert.Equal(t, "t-acme", p.Place("care", "acme"))
}

func TestPlacedIDsMintWithTheSessionsPlacement(t *testing.T) {
	ids := fixedIDs{"u1", "u2"}
	p := domain.PlacedIDs(&ids, "care.s1")
	assert.Equal(t, "care.u1", p.NewID())
	assert.Equal(t, "u2", domain.PlacedIDs(&ids, "s2").NewID(), "the default placement adds nothing")
	assert.Equal(t, "care", domain.PlacementOf(domain.StreamBindingID("care.r1")), "a stream binding is led by its root")
	assert.Equal(t, "care", domain.PlacementOf(domain.SpawnBindingID("care.c1")), "a spawn binding by its child")
}

func TestPlacedInRefusesARowPlacedApart(t *testing.T) {
	assert.NoError(t, domain.PlacedIn("care.s1", []string{"care.a"}, []string{"care.b", "care.a:stream"}))
	err := domain.PlacedIn("care.s1", []string{"rpg.a"}, []string{"b"})
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Len(t, domain.As(err).Details, 2, "the actor and the binding")
}

type fixedIDs []string

func (f *fixedIDs) NewID() string {
	id := (*f)[0]
	*f = (*f)[1:]
	return id
}
