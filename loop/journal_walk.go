package loop

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// historySource yields an agent's prior epochs newest first, each with its
// committed steps in step order: what loadHistory walks back through until
// the cover rule, the context cache or the epoch bound stops it.
//
// It reads the agent's own ledger (domain.LedgerReader, docs/2026-10-04-design-kernel.md
// §2) backward from its head, keeping the recorded entries: the reader the
// runtime binds to the turn (Activation.Ledger), or, for a host that binds
// none, one over the engine's ActorLedgers (Config.ActorLedgers). With
// neither, it loads the journal an epoch at a time (Steps.LoadSteps).
type historySource interface {
	// next is the newest epoch not yet yielded that may have steps, at or
	// after the floor; false when there is none.
	next(ctx context.Context) (int64, bool, error)
	// steps are that epoch's steps, in step order.
	steps(ctx context.Context, epoch int64) ([]domain.TurnStep, error)
	// skip passes over that epoch without needing its steps.
	skip(ctx context.Context, epoch int64) error
}

// historySource picks the walk for this activation: epochs before the
// agent's current one, down to floor (inclusive). When the activation read
// its journal whole already (walkJournal), the walk is over what it read.
func (r *run) historySource(ctx context.Context, floor int64) historySource {
	if w := r.conv.walked; w != nil && floor >= w.floor {
		return &walkedHistory{w: w, floor: floor}
	}
	if steps, ok := r.priorAt(floor); ok {
		return &priorHistory{epoch: floor, given: steps}
	}
	return r.readHistory(ctx, floor)
}

// priorAt is the runtime's Activation.Prior when the walk needs exactly
// that epoch (the one before the agent's, the floor the context cache
// leaves): its steps are every step of it (domain.Activation.Prior), so the
// walk reads nothing. False otherwise, and the walk reads the ledger.
func (r *run) priorAt(floor int64) ([]domain.TurnStep, bool) {
	tc := r.req.Turn
	if !tc.PriorGiven || len(tc.Prior) == 0 || floor != r.agent.Epoch-1 || tc.Prior[0].Epoch != floor {
		return nil, false
	}
	return tc.Prior, true
}

// priorHistory is one epoch's steps the runtime handed the activation
// (Activation.Prior): the walk's only epoch.
type priorHistory struct {
	epoch int64
	given []domain.TurnStep
	done  bool
}

func (h *priorHistory) next(context.Context) (int64, bool, error) {
	if h.done {
		return 0, false, nil
	}
	return h.epoch, true, nil
}

func (h *priorHistory) steps(context.Context, int64) ([]domain.TurnStep, error) {
	h.done = true
	return h.given, nil
}

func (h *priorHistory) skip(context.Context, int64) error {
	h.done = true
	return nil
}

// readHistory is the walk over the store: the agent's own ledger, or its
// journal an epoch at a time.
func (r *run) readHistory(ctx context.Context, floor int64) historySource {
	below := r.agent.Epoch
	if reader := r.ledger(); reader != nil {
		return &ledgerHistory{it: reader.Back(ctx, 0), below: below, floor: floor}
	}
	return &stepsHistory{load: r.e.cfg.Steps, agentID: r.agent.ID, epoch: below, floor: floor}
}

// ledgerHistory walks the agent's own ledger backward, grouping its
// recorded entries by epoch. An agent's epochs never go down along its
// ledger, so an epoch's steps are contiguous among them.
type ledgerHistory struct {
	it           domain.LedgerIterator
	below, floor int64
	pending      *domain.TurnStep // the newest step not yet yielded: its epoch is next
	done         bool
}

// read is the next older recorded step before below; nil at the floor or
// the start of the ledger.
func (h *ledgerHistory) read(ctx context.Context) (*domain.TurnStep, error) {
	for !h.done {
		e, ok, err := h.it.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			h.done = true
			break
		}
		if e.Kind != domain.ActorRecorded || e.Recorded == nil || e.Epoch >= h.below {
			continue
		}
		if e.Epoch < h.floor {
			h.done = true
			break
		}
		return e.Recorded, nil
	}
	return nil, nil
}

func (h *ledgerHistory) next(ctx context.Context) (int64, bool, error) {
	if h.pending == nil {
		st, err := h.read(ctx)
		if err != nil || st == nil {
			return 0, false, err
		}
		h.pending = st
	}
	return h.pending.Epoch, true, nil
}

func (h *ledgerHistory) steps(ctx context.Context, epoch int64) ([]domain.TurnStep, error) {
	var newest []domain.TurnStep // newest first
	for {
		if h.pending == nil {
			st, err := h.read(ctx)
			if err != nil {
				return nil, err
			}
			if st == nil {
				break
			}
			h.pending = st
		}
		if h.pending.Epoch != epoch {
			break
		}
		newest = append(newest, *h.pending)
		h.pending = nil
	}
	out := make([]domain.TurnStep, len(newest))
	for i, st := range newest {
		out[len(newest)-1-i] = st
	}
	return out, nil
}

func (h *ledgerHistory) skip(ctx context.Context, epoch int64) error {
	_, err := h.steps(ctx, epoch)
	return err
}

// stepsHistory loads the journal one epoch at a time, every epoch from the
// newest down, with steps or not.
type stepsHistory struct {
	load         Steps
	agentID      string
	epoch, floor int64 // epoch: the last yielded (the agent's own to start)
}

func (h *stepsHistory) next(context.Context) (int64, bool, error) {
	if h.epoch-1 < h.floor || h.epoch-1 < 1 {
		return 0, false, nil
	}
	h.epoch--
	return h.epoch, true, nil
}

func (h *stepsHistory) steps(ctx context.Context, epoch int64) ([]domain.TurnStep, error) {
	return h.load.LoadSteps(ctx, h.agentID, epoch)
}

func (h *stepsHistory) skip(context.Context, int64) error { return nil }

// walkedHistory walks the journal an earlier walk of this activation read
// (journalWalk), newest first, down to floor.
type walkedHistory struct {
	w     *journalWalk
	floor int64
	at    int
}

func (h *walkedHistory) next(context.Context) (int64, bool, error) {
	if h.at >= len(h.w.epochs) || h.w.epochs[h.at] < h.floor {
		return 0, false, nil
	}
	return h.w.epochs[h.at], true, nil
}

func (h *walkedHistory) steps(_ context.Context, epoch int64) ([]domain.TurnStep, error) {
	if h.at < len(h.w.epochs) && h.w.epochs[h.at] == epoch {
		h.at++
	}
	return h.w.steps[epoch], nil
}

func (h *walkedHistory) skip(ctx context.Context, epoch int64) error {
	_, err := h.steps(ctx, epoch)
	return err
}
