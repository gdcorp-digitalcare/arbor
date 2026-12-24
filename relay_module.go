package arbor

import (
	"context"

	"github.com/loaapp/arbor/relaymod"
	"github.com/loaapp/arbor/usecase"
)

// arbor:relay (docs/2026-12-19-design-child-holds.md): the module calls the
// App's AnswerChildHold, read when a call runs (the module is built before
// the last of the use cases is wired). The answerer and the session are the
// activation's, handed in by the module; this seam adds nothing.
type relayAnswerer struct{ a *App }

var _ relaymod.Answerer = relayAnswerer{}

func (r relayAnswerer) Do(ctx context.Context, in usecase.ChildHoldAnswer) error {
	return r.a.AnswerChildHold.Do(ctx, in)
}

func (r relayAnswerer) Hold(ctx context.Context, ref usecase.ChildHoldRef) (usecase.ChildHoldView, error) {
	return r.a.AnswerChildHold.Hold(ctx, ref)
}
