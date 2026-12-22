package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

func keepDoc(t *testing.T, blobs *memory.ArtifactStore, session string, state json.RawMessage) string {
	t.Helper()
	_, err := blobs.Put(context.Background(), session, domain.StateMIME, domain.StateDocument(state), domain.StateDocCreatedBy, time.Time{})
	require.NoError(t, err)
	return domain.StateHash(state)
}

// The step's drawer gives the state the step left for any step, not only
// the actor's newest: the document by the hash the step's note records,
// the state before it with its document, and the merge patch from one to
// the other.
func TestTheStepDrawerGivesTheStateBeforeAndAfterWithADiff(t *testing.T) {
	f := newJournalFixture()
	blobs := memory.NewArtifactStore()
	before := json.RawMessage(`{"hp":10,"bag":["rope"],"seen":true}`)
	after := json.RawMessage(`{"hp":7,"bag":["rope","lamp"]}`)
	b := keepDoc(t, blobs, f.session.ID, before)
	keepDoc(t, blobs, f.session.ID, after)
	f.rows[4].Step.Notes = []domain.Note{domain.StateNoteAfter(after, b)}
	views := f.views()
	views.States = usecase.StateDocs{Artifacts: blobs}.Read

	v, err := views.Step(context.Background(), domain.SessionCaller(employee, f.session), 1)
	require.NoError(t, err)
	st := v.State
	assert.True(t, st.Changed)
	assert.Equal(t, domain.StateHash(after), st.SHA256)
	assert.JSONEq(t, string(after), string(st.Document), "an older step's document, though the actor's state moved on")
	require.NotNil(t, st.Before)
	assert.Equal(t, b, st.Before.SHA256)
	assert.JSONEq(t, string(before), string(st.Before.Document))
	assert.JSONEq(t, `{"hp":7,"bag":["rope","lamp"],"seen":null}`, string(st.Diff))
	assert.True(t, st.DiffExact)
	assert.Empty(t, st.DiffOmitted)
	assert.Empty(t, st.Release, "the release is the actor row's, for its own state")

	// a document past the cap is given; its diff is not computed
	big := json.RawMessage(`{"text":"` + strings.Repeat("x", usecase.StateDiffMax) + `"}`)
	keepDoc(t, blobs, f.session.ID, big)
	f.rows[4].Step.Notes = []domain.Note{domain.StateNoteAfter(big, b)}
	v, err = views.Step(context.Background(), domain.SessionCaller(employee, f.session), 1)
	require.NoError(t, err)
	assert.NotEmpty(t, v.State.Document)
	assert.NotEmpty(t, v.State.Before.Document)
	assert.Nil(t, v.State.Diff)
	assert.Equal(t, "too_large", v.State.DiffOmitted)

	// a step that wrote the state it had says it changed nothing, and gives no diff
	f.rows[4].Step.Notes = []domain.Note{domain.StateNoteAfter(before, b)}
	v, err = views.Step(context.Background(), domain.SessionCaller(employee, f.session), 1)
	require.NoError(t, err)
	assert.False(t, v.State.Changed)
	assert.JSONEq(t, string(before), string(v.State.Document))
	assert.Nil(t, v.State.Before)
	assert.Nil(t, v.State.Diff)
}

// A fork owns its state documents (F-5): a read is of the session's own
// home alone, never its origin's, so a document only the origin holds is
// not the fork's and an origin purged since changes nothing.
func TestAStateReadIsOfTheSessionsOwnHome(t *testing.T) {
	blobs := memory.NewArtifactStore()
	origin := domain.Session{ID: "eu.origin"}
	fork := domain.Session{ID: "eu.fork", ForkedFrom: &domain.ForkOrigin{Session: origin.ID, At: 7}}
	h := keepDoc(t, blobs, origin.ID, json.RawMessage(`{"n":1}`))
	own := keepDoc(t, blobs, fork.ID, json.RawMessage(`{"n":2}`))
	docs := usecase.StateDocs{Artifacts: blobs}

	_, ok, err := docs.Read(context.Background(), fork, h)
	require.NoError(t, err)
	assert.False(t, ok, "a fork does not read through its origin")
	got, ok, err := docs.Read(context.Background(), fork, own)
	require.NoError(t, err)
	require.True(t, ok)
	assert.JSONEq(t, `{"n":2}`, string(got))
	_, ok, err = docs.Read(context.Background(), origin, own)
	require.NoError(t, err)
	assert.False(t, ok, "an origin never reads its fork's")

	blobs.FailNext("Get", nil)
	_, _, err = docs.Read(context.Background(), fork, own)
	assert.True(t, domain.HasCode(err, "unavailable"), "a store down is no miss")
}
