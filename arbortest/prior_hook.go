package arbortest

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// priorHook checks every Activation.Prior a node a test booted gives against
// the store's own steps of that epoch (arbor.WithPriorCheck): the resident's
// record of its commits stands in for the ledger's rows in the agent loop's
// history walk (K-60), so it must be every step of the epoch, each as the
// store keeps it but for its position. A difference withholds that prior
// (the turn walks) and fails the test at its cleanup.
type priorHook struct {
	mu    sync.Mutex
	given int
	diffs []string
}

func (h *priorHook) check(_ context.Context, given, stored []domain.TurnStep) error {
	err := samePrior(given, stored)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.given++
	if err != nil {
		h.diffs = append(h.diffs, err.Error())
	}
	return err
}

func (h *priorHook) require(t testing.TB) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.diffs {
		t.Errorf("arbortest: a turn's Activation.Prior is not the ledger's steps of its epoch: %s", d)
	}
}

// samePrior says how given differs from stored, or nil: every field of
// every step but Pos and CommittedAt (the store's own), the entries and the
// notes' bodies compared as JSON values.
func samePrior(given, stored []domain.TurnStep) error {
	if len(given) != len(stored) {
		return fmt.Errorf("%d steps given, %d in the store", len(given), len(stored))
	}
	for i := range given {
		g, s := given[i], stored[i]
		// the store appends arbor.closed (domain.NoteClosed) to the step of a
		// commit that closed actors: a note the runtime cannot know when it
		// keeps its record, and the history walk never reads. The runtime's
		// record must never hold one; it is dropped from the stored side alone
		if slices.ContainsFunc(g.Notes, func(n domain.Note) bool { return n.Type == domain.NoteClosed }) {
			return fmt.Errorf("step %d.%d: the resident record holds an %s note, which only a store writes", g.Epoch, g.Step, domain.NoteClosed)
		}
		s.Notes = withoutClosed(s.Notes)
		switch {
		case g.AgentID != s.AgentID || g.Epoch != s.Epoch || g.Step != s.Step:
			return fmt.Errorf("step %d: %s/%d/%d given, %s/%d/%d stored", i, g.AgentID, g.Epoch, g.Step, s.AgentID, s.Epoch, s.Step)
		case g.Final != s.Final:
			return fmt.Errorf("step %d.%d: final %v given, %v stored", g.Epoch, g.Step, g.Final, s.Final)
		case !reflect.DeepEqual(nilIfEmpty(g.Processed), nilIfEmpty(s.Processed)):
			return fmt.Errorf("step %d.%d: consumed %v given, %v stored", g.Epoch, g.Step, g.Processed, s.Processed)
		case !reflect.DeepEqual(meterOrNil(g.Meter), meterOrNil(s.Meter)):
			return fmt.Errorf("step %d.%d: meter %v given, %v stored", g.Epoch, g.Step, g.Meter, s.Meter)
		case !sameJSON(g.Entries, s.Entries):
			return fmt.Errorf("step %d.%d: entries differ", g.Epoch, g.Step)
		case len(g.Notes) != len(s.Notes):
			return fmt.Errorf("step %d.%d: %d notes given, %d stored", g.Epoch, g.Step, len(g.Notes), len(s.Notes))
		}
		for j := range g.Notes {
			if g.Notes[j].Type != s.Notes[j].Type || !sameJSON(g.Notes[j].Body, s.Notes[j].Body) {
				return fmt.Errorf("step %d.%d: note %d (%s) differs", g.Epoch, g.Step, j, g.Notes[j].Type)
			}
		}
	}
	return nil
}

// withoutClosed is notes without the note the store writes of the actors a
// commit closed.
func withoutClosed(notes []domain.Note) []domain.Note {
	if !slices.ContainsFunc(notes, func(n domain.Note) bool { return n.Type == domain.NoteClosed }) {
		return notes
	}
	return slices.DeleteFunc(slices.Clone(notes), func(n domain.Note) bool { return n.Type == domain.NoteClosed })
}

func nilIfEmpty(xs []int64) []int64 {
	if len(xs) == 0 {
		return nil
	}
	return xs
}

func meterOrNil(m domain.Meter) domain.Meter {
	if len(m) == 0 {
		return nil
	}
	return m
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(x, y)
}
