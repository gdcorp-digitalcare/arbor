package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// ReplayReader is what ReadActivityReplay reads: an actor's own ledger, and
// a spawned child's row (for its template).
type ReplayReader interface {
	ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error)
	GetAgent(ctx context.Context, id string) (domain.Agent, error)
}

const replayPage = 64

// ReadActivityReplay is agent's activity after its newest step as the claim
// read it before the note carried the open state: the newest step's note
// for the activity's number and epoch, and, for an open one, the actor's
// commits since the activity's first step applied one by one
// (domain.ActivityState.Commit, the busy rule). It is the oracle the note
// is held equal to, and nothing at run time reads it.
func ReadActivityReplay(ctx context.Context, r ReplayReader, sessionID, agentID string, man *domain.Manifest) (*domain.ActivityState, error) {
	var tail []domain.ActorEntry // newest first
	var note *domain.ActivityNote
	from := int64(0)
	for note == nil {
		page, err := r.ActorLedger(ctx, sessionID, agentID, from, replayPage, true)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return &domain.ActivityState{}, nil
		}
		for _, e := range page {
			tail = append(tail, e)
			if e.Kind == domain.ActorRecorded && e.Recorded != nil && note == nil {
				n, err := domain.ActivityNoteIn(e.Recorded.Notes)
				if err != nil {
					return nil, err
				}
				note = &n
			}
		}
		from = page[len(page)-1].Index - 1
		if from < 1 && note == nil {
			return &domain.ActivityState{}, nil
		}
	}
	if note.Inline {
		return &domain.ActivityState{}, nil
	}
	if !note.Open {
		return domain.ActivityStateAt(agentID, note.Epoch, note.N), nil
	}
	for from >= 1 && tail[len(tail)-1].Epoch >= note.Epoch {
		page, err := r.ActorLedger(ctx, sessionID, agentID, from, replayPage, true)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		tail = append(tail, page...)
		from = page[len(page)-1].Index - 1
	}
	st := &domain.ActivityState{N: note.N - 1}
	var first int64
	for _, e := range tail {
		if e.Epoch == note.Epoch && e.Step == 1 && (first == 0 || e.Index < first) {
			first = e.Index
		}
	}
	type commitKey struct {
		epoch int64
		step  int
	}
	rows := map[commitKey][]domain.ActorEntry{}
	for i := len(tail) - 1; i >= 0; i-- {
		if e := tail[i]; e.Index >= first {
			k := commitKey{e.Epoch, e.Step}
			rows[k] = append(rows[k], e)
		}
	}
	for i := len(tail) - 1; i >= 0; i-- {
		e := tail[i]
		if e.Index < first || e.Kind != domain.ActorRecorded || e.Recorded == nil {
			continue
		}
		if err := replayRows(ctx, r, st, agentID, e, rows[commitKey{e.Epoch, e.Step}], man); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// replayRows applies the commit whose step row is e, with its entries, as
// the commit's own ApplyCommit would have.
func replayRows(ctx context.Context, r ReplayReader, s *domain.ActivityState, agent string, e domain.ActorEntry, commit []domain.ActorEntry, man *domain.Manifest) error {
	x := domain.ActivityStep{Epoch: e.Epoch, FirstStep: e.Step == 1, Final: e.Recorded.Final}
	x.Held, x.Settled = domain.HeldCalls(e.Recorded.Notes)
	x.Calls, x.Results = domain.ActivityCalls(e.Recorded.Entries)
	var events []domain.ActivityEvent
	for _, o := range commit {
		switch {
		case o.Kind == domain.ActorReceived && (o.Type == string(domain.KindChildReport) || o.Type == string(domain.KindChildEvent)) && o.From != "":
			x.Reported = append(x.Reported, o.From)
		case o.Kind == domain.ActorSent && o.Entry == domain.EntryEvent && o.Type == domain.LedgerEventSpawn:
			var p struct {
				Child string `json:"child"`
			}
			_ = json.Unmarshal(o.Body, &p)
			if p.Child == "" {
				continue
			}
			child, err := r.GetAgent(ctx, p.Child)
			if err != nil {
				return err
			}
			if domain.ActivityReports(man, child) {
				x.Spawned = append(x.Spawned, p.Child)
			}
		case o.Kind == domain.ActorSent && o.Entry == "message" && o.To == agent && o.Type == string(domain.KindTerminate):
			x.Closing = true
		case o.Kind == domain.ActorSent && o.Entry == domain.EntryEvent:
			events = append(events, domain.ActivityEventOf(o.Type, o.Body))
		}
	}
	s.Commit(agent, x, events)
	return nil
}

// ActivityDifference says how two activity states differ in everything the
// busy rule reads (and their id and number), "" when they do not.
func ActivityDifference(a, b *domain.ActivityState) string {
	var d []string
	add := func(name string, x, y any) {
		if fmt.Sprint(x) != fmt.Sprint(y) {
			d = append(d, fmt.Sprintf("%s: %v != %v", name, x, y))
		}
	}
	add("id", a.ID, b.ID)
	add("epoch", a.Epoch, b.Epoch)
	add("n", a.N, b.N)
	add("open", a.Open(), b.Open())
	add("held", a.Held(), b.Held())
	add("owed", a.OwedBy(), b.OwedBy())
	add("pending", a.Pending(), b.Pending())
	add("crashed", a.Crashed, b.Crashed)
	add("parked", a.Parked, b.Parked)
	add("turn_open", a.TurnOpen, b.TurnOpen)
	add("closing", a.Closing, b.Closing)
	return strings.Join(d, "; ")
}
