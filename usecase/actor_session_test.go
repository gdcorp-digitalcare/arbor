package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An actor's session is found by the actor's id alone; an id that is no
// actor's is not_found.
func TestActorSession(t *testing.T) {
	r := newRPG(t)
	u := usecase.ActorSession{Coord: r.coord}
	sid, err := u.Do(context.Background(), r.res.Roots["table"])
	require.NoError(t, err)
	assert.Equal(t, r.sid, sid)
	_, err = u.Do(context.Background(), "nope")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = u.Do(context.Background(), "")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}
