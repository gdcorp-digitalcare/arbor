package runtime

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// priorOf is the turn's Activation.Prior: the steps its resident committed
// at the epoch before the claim's, every one of them, when the claim's epoch
// follows that epoch (priorSteps.before); false otherwise, and the
// behavior's history walks the ledger. Deps.CheckPrior, when set, sees each
// one beside the store's own steps of that epoch first.
func (t *turnRun) priorOf(ctx context.Context) ([]domain.TurnStep, bool) {
	if t.res == nil {
		return nil, false
	}
	steps, ok := t.res.prior.before(t.agent.Epoch)
	if !ok {
		return nil, false
	}
	out := append([]domain.TurnStep(nil), steps...)
	if check := t.n.d.CheckPrior; check != nil {
		stored, err := t.n.d.Coord.LoadSteps(ctx, t.agent.ID, t.agent.Epoch-1)
		if err == nil {
			err = check(ctx, out, stored)
		}
		if err != nil {
			t.log.ErrorContext(ctx, "the resident's prior steps are not the ledger's; withheld", slog.Any("error", err))
			return nil, false
		}
	}
	return out, true
}
