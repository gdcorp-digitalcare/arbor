package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A label is put on any revision the app has and moves on a second put,
// stamped with the clock; nothing else moves.
func TestPutLabel_PutsAndMoves(t *testing.T) {
	e := newEnv(t)
	put := usecase.PutLabel{Coord: e.cat, Clock: e.clock}
	e.publishCare(t)
	e.publishCareAgain(t)
	e.publishCareAgain(t) // r1..r3, latest -> 3

	e.clock.Advance(time.Minute)
	l, err := put.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 2})
	require.NoError(t, err)
	assert.Equal(t, catalog.Label{App: "care", Label: "stable", Revision: 2, UpdatedAt: T0.Add(time.Minute), By: "emp-1"}, l, "the mover is named")
	got, err := e.cat.GetLabel(context.Background(), "care", "stable")
	require.NoError(t, err)
	assert.Equal(t, l, got)

	l, err = put.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "latest", Revision: 1})
	require.NoError(t, err, "latest may be moved back: a rollback")
	assert.Equal(t, 1, l.Revision)
	got, err = e.cat.GetLabel(context.Background(), "care", "stable")
	require.NoError(t, err)
	assert.Equal(t, 2, got.Revision, "the other label stays")
}

func TestPutLabel_Validation(t *testing.T) {
	e := newEnv(t)
	put := usecase.PutLabel{Coord: e.cat, Clock: e.clock}
	e.publishCare(t)

	_, err := put.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 7})
	assert.Equal(t, "not_found.revision", domain.CodeOf(err))
	_, err = put.Do(as(employee), usecase.PutLabelCmd{App: "sales", Label: "stable", Revision: 1})
	assert.Equal(t, "not_found.revision", domain.CodeOf(err), "revisions are per app")

	for name, tc := range map[string]struct {
		cmd   usecase.PutLabelCmd
		field string
	}{
		"no app":         {usecase.PutLabelCmd{Label: "stable", Revision: 1}, "app"},
		"no label":       {usecase.PutLabelCmd{App: "care", Revision: 1}, "label"},
		"uppercase":      {usecase.PutLabelCmd{App: "care", Label: "Stable", Revision: 1}, "label"},
		"slash":          {usecase.PutLabelCmd{App: "care", Label: "a/b", Revision: 1}, "label"},
		"too long":       {usecase.PutLabelCmd{App: "care", Label: "abcdefghijklmnopqrstuvwxyz0123456", Revision: 1}, "label"},
		"revision-like":  {usecase.PutLabelCmd{App: "care", Label: "r2", Revision: 1}, "label"},
		"zero revision":  {usecase.PutLabelCmd{App: "care", Label: "stable"}, "revision"},
		"minus revision": {usecase.PutLabelCmd{App: "care", Label: "stable", Revision: -1}, "revision"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := put.Do(as(employee), tc.cmd)
			require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
			assert.Contains(t, fields(err), tc.field)
		})
	}
}

// Deleting removes a label; latest is the system's and is never removed;
// a label the app does not have is not_found.label.
func TestDeleteLabel(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	_, err := usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 1})
	require.NoError(t, err)
	del := usecase.DeleteLabel{Coord: e.cat}

	require.NoError(t, del.Do(as(employee), "care", "stable"))
	_, err = e.cat.GetLabel(context.Background(), "care", "stable")
	assert.Equal(t, "not_found.label", domain.CodeOf(err))
	assert.Equal(t, "not_found.label", domain.CodeOf(del.Do(as(employee), "care", "stable")))

	err = del.Do(as(employee), "care", "latest")
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Contains(t, fields(err), "label")
	_, err = e.cat.GetLabel(context.Background(), "care", "latest")
	assert.NoError(t, err, "latest stays")

	labels, err := usecase.ListLabels{Coord: e.cat}.Do(as(employee), "care")
	require.NoError(t, err)
	require.Len(t, labels, 1)
	assert.Equal(t, "latest", labels[0].Label)
}

// Moving a label changes which revision new sessions through an ingress
// that follows it get; sessions already created keep theirs (§2).
func TestPutLabel_OnlyAffectsNewSessions(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	e.publishCareAgain(t) // v2, latest -> 2
	before, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{}`)})
	require.NoError(t, err)
	require.Equal(t, "0.1.0-dev.2", before.Session.Release)

	_, err = usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "latest", Revision: 1})
	require.NoError(t, err)
	after, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{}`)})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.1", after.Session.Release, "new sessions follow the label")
	got, err := call0(as(customer), e.get.Coord, before.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Equal(t, "0.1.0-dev.2", got.Session.Release, "an existing session keeps its version")
}

func fields(err error) []string {
	var out []string
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			out = append(out, d.Field)
		}
	}
	return out
}
