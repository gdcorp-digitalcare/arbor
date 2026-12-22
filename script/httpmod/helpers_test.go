package httpmod_test

import (
	"context"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// fakeLoop is the loop runner of an agent's receive: it calls the agent's
// tools as onRun says.
type fakeLoop struct {
	onRun func(ctx context.Context, req script.LoopRequest)
}

func (l *fakeLoop) Run(ctx context.Context, req script.LoopRequest) (script.LoopResult, error) {
	if l.onRun != nil {
		l.onRun(ctx, req)
	}
	return script.LoopResult{Reply: "ok"}, nil
}

// sliceLedger is a LedgerReader over a slice, oldest first.
type sliceLedger struct{ entries []domain.ActorEntry }

func (l *sliceLedger) Head(context.Context) (int64, error) {
	if len(l.entries) == 0 {
		return 0, nil
	}
	return l.entries[len(l.entries)-1].Index, nil
}

func (l *sliceLedger) From(_ context.Context, index int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for _, e := range l.entries {
		if e.Index >= index {
			out = append(out, e)
		}
	}
	return &sliceIter{es: out}
}

func (l *sliceLedger) Back(_ context.Context, from int64) domain.LedgerIterator {
	var out []domain.ActorEntry
	for i := len(l.entries) - 1; i >= 0; i-- {
		if from <= 0 || l.entries[i].Index <= from {
			out = append(out, l.entries[i])
		}
	}
	return &sliceIter{es: out}
}

type sliceIter struct{ es []domain.ActorEntry }

func (it *sliceIter) Next(context.Context) (domain.ActorEntry, bool, error) {
	if len(it.es) == 0 {
		return domain.ActorEntry{}, false, nil
	}
	e := it.es[0]
	it.es = it.es[1:]
	return e, true, nil
}
