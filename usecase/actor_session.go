package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ActorSession is the session an actor is of, by the actor's id alone: what
// an edge that names an actor and no session (a protocol whose ids are an
// actor's) needs before it resolves the caller against the session
// (Callers.Session), which decides what the caller may do there. An id no
// live store row has is not_found.agent; it reveals nothing more.
type ActorSession struct {
	Coord domain.Actors
}

// Do runs the query.
func (u ActorSession) Do(ctx context.Context, actorID string) (string, error) {
	if actorID == "" {
		return "", domain.NotFound("agent", actorID)
	}
	a, err := u.Coord.GetAgent(ctx, actorID)
	if err != nil {
		return "", err
	}
	return a.SessionID, nil
}
