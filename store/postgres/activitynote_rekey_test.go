//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// fork_session re-keys an activity note's ids with _fork_rekey_activity_note
// and the memory and SQLite stores' plan with domain.RekeyActivityNote: the
// two give the same lists in the same order, for a note whose owed, held and
// pending all need re-keying (a minted call id among them), through a fork
// and a fork of that fork whose new ids hold the old ones as tokens.
func TestTheActivityNoteIsRekeyedAsDomainRekeysIt(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	owed := []string{"Zed", "alpha-1", "alpha_1", "Alpha", "gone"}
	note := domain.ActivityNote{Epoch: 3, N: 2, Open: true,
		Owed:     sortedBytes(owed),
		Held:     sortedBytes([]string{"alpha-1:3:0:0", "Zed:3:0:1", "model-gave-this", "Alpha:2:5:0"}),
		Pending:  sortedBytes([]string{"alpha-1:3:0:0", "Zed:3:0:1", "model-gave-this", "Alpha:2:5:0", "alpha_1:3:1:0"}),
		TurnOpen: true}
	body, err := json.Marshal(note)
	require.NoError(t, err)
	state := domain.Note{Type: "arbor.state", Body: json.RawMessage(`{"sha256":"alpha-1"}`)}
	notes := []domain.Note{state, {Type: domain.NoteActivity, Body: body}}

	// the first fork's ids hold the old as tokens; the second's the first's
	ids1 := map[string]string{"Zed": "Zed~f1", "alpha-1": "alpha-1~f1", "alpha_1": "alpha_1~f1", "Alpha": "Alpha~f1"}
	ids2 := map[string]string{"Zed~f1": "Zed~f1~f2", "alpha-1~f1": "alpha-1~f1~f2", "alpha_1~f1": "alpha_1~f1~f2", "Alpha~f1": "Alpha~f1~f2"}

	inSQL := func(ns []domain.Note, ids map[string]string) []domain.Note {
		t.Helper()
		var out []domain.Note
		for _, n := range ns {
			doc, err := json.Marshal(n)
			require.NoError(t, err)
			idDoc, err := json.Marshal(ids)
			require.NoError(t, err)
			var got []byte
			require.NoError(t, pool.QueryRow(ctx, `SELECT _fork_rekey_activity_note($1::jsonb, $2::jsonb)`, string(doc), string(idDoc)).Scan(&got))
			var r domain.Note
			require.NoError(t, json.Unmarshal(got, &r))
			out = append(out, r)
		}
		return out
	}
	step := func(name string, ids map[string]string) {
		t.Helper()
		want := domain.RekeyActivityNote(notes, ids)
		got := inSQL(notes, ids)
		require.Len(t, got, len(want), name)
		for i := range want {
			assert.Equal(t, want[i].Type, got[i].Type, name)
			if want[i].Type != domain.NoteActivity {
				assert.JSONEq(t, string(want[i].Body), string(got[i].Body), "%s: another note is as it was", name)
				continue
			}
			var w, g domain.ActivityNote
			require.NoError(t, json.Unmarshal(want[i].Body, &w))
			require.NoError(t, json.Unmarshal(got[i].Body, &g))
			assert.Equal(t, w.Owed, g.Owed, "%s: owed, in order", name)
			assert.Equal(t, w.Held, g.Held, "%s: held, in order", name)
			assert.Equal(t, w.Pending, g.Pending, "%s: pending, in order", name)
			assert.Equal(t, w, g, "%s: the rest of the note", name)
			assert.NotEqual(t, note.Held, w.Held, "%s: the ids were renamed", name)
		}
		notes = want
	}
	step("the fork", ids1)
	step("the fork of the fork", ids2)
	var last domain.ActivityNote
	require.NoError(t, json.Unmarshal(notes[1].Body, &last))
	assert.Contains(t, last.Held, "alpha-1~f1~f2:3:0:0", "a minted call id follows its actor through both forks")
	assert.Contains(t, last.Owed, "gone", "an id the map has no key for is kept")
}

func sortedBytes(l []string) []string {
	out := append([]string(nil), l...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
