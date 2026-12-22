package arbortest

import (
	"context"
	"slices"
	"testing"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// requireActivityNotes checks, as a node a test booted ends, that every step
// of every session its store holds carries its activity note
// (domain.NoteActivity, written at the commit by the runtime or by a
// fixture's coordtest.CommitStamped), and that the note names the activity
// the session's activity walk puts the step in: the same id
// (domain.ActivityID of the step's actor and the note's epoch) and the same
// number among the actor's. An inline actor's step (told inside the actor it
// serves) carries Inline and is not compared. The newest note of each actor
// also carries what its activity waits on (domain.ActivityNote.Owed and
// Held), which the walk tells as who an open, replied activity expects
// (usecase.Activity.Expecting: the children that owe it a report and the
// actors serving the calls it holds): every child the note owes is among
// them, and with no call held they are the same. A test that already failed
// is not checked again.
func requireActivityNotes(t testing.TB, a *arbor.App) {
	t.Helper()
	if t.Failed() {
		return
	}
	ctx := context.Background()
	var after *domain.SessionCursor
	for {
		sessions, err := a.Stores.Coord.FindSessions(ctx, domain.SessionFilter{Limit: 200, After: after})
		if err != nil || len(sessions) == 0 {
			return
		}
		for _, ses := range sessions {
			checkActivityNotes(t, a, ses.ID)
		}
		if len(sessions) < 200 {
			return
		}
		last := sessions[len(sessions)-1]
		after = &domain.SessionCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
}

// checkActivityNotes is requireActivityNotes for one session.
func checkActivityNotes(t testing.TB, a *arbor.App, sid string) {
	t.Helper()
	ctx := context.Background()
	rows, err := a.Stores.Coord.LedgerSince(ctx, sid, 0, 0)
	if err != nil {
		return // archived or purged: its rows left the kernel's tables
	}
	notes := map[int64]domain.ActivityNote{}
	agentOf := map[int64]string{}
	for _, e := range rows {
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		n, err := domain.ActivityNoteIn(e.Step.Notes)
		if err != nil {
			t.Errorf("arbortest: session %s: the step of %s at %d (epoch %d, step %d) has no activity note: %v", sid, e.Step.AgentID, e.Pos, e.Step.Epoch, e.Step.Step, err)
			continue
		}
		notes[e.Pos], agentOf[e.Pos] = n, e.Step.AgentID
	}
	if len(notes) == 0 {
		return
	}
	cctx, caller, err := SessionCaller(ctx, a, sid)
	if err != nil {
		return
	}
	links := map[int64]*usecase.RowActivity{}
	var before int64
	for {
		v, err := a.SessionViews.Ledger(cctx, caller, usecase.LedgerViewQuery{BeforeStep: before, Limit: 500})
		if err != nil {
			return
		}
		for _, r := range v.Rows {
			links[r.Pos] = r.Activity
		}
		if v.Next == nil || v.Next.BeforeStep == 0 {
			break
		}
		before = v.Next.BeforeStep
	}
	nOf := map[string]int{}
	expecting := map[string][]string{} // an activity's id to the actors the walk tells it expects, when it does
	var beforeAct string
	for {
		v, err := a.SessionViews.Activity(cctx, caller, usecase.ActivityViewQuery{BeforeActivity: beforeAct, Limit: 200})
		if err != nil {
			return
		}
		for _, act := range v.Activities {
			nOf[act.ID] = act.N
			if len(act.Expecting) > 0 {
				for _, x := range act.Expecting {
					expecting[act.ID] = append(expecting[act.ID], x.Actor)
				}
			}
		}
		if v.Next == nil || v.Next.BeforeActivity == "" {
			break
		}
		beforeAct = v.Next.BeforeActivity
	}
	newest := map[string]int64{} // each actor's newest step
	for pos, who := range agentOf {
		if pos > newest[who] {
			newest[who] = pos
		}
	}
	for who, pos := range newest {
		n := notes[pos]
		if n.Inline || !n.Open {
			continue
		}
		want, ok := expecting[domain.ActivityID(who, n.Epoch)]
		if !ok {
			continue // the walk tells nothing it waits on: a turn, a crash, a park or a person's call
		}
		for _, c := range n.Owed {
			if !slices.Contains(want, c) {
				t.Errorf("arbortest: session %s: the note of %s at %d says it is owed a report by %s; the walk expects %v", sid, who, pos, c, want)
			}
		}
		if len(n.Held) == 0 {
			got := slices.Clone(n.Owed)
			wanted := slices.Clone(want)
			slices.Sort(got)
			slices.Sort(wanted)
			if !slices.Equal(got, wanted) {
				t.Errorf("arbortest: session %s: the note of %s at %d owes %v with no call held; the walk expects %v", sid, who, pos, got, wanted)
			}
		}
	}
	for pos, n := range notes {
		if n.Inline {
			continue
		}
		link := links[pos]
		if link == nil || link.ID == "" {
			continue // the walk tells the step under no activity of its own
		}
		want := domain.ActivityID(agentOf[pos], n.Epoch)
		if link.ID != want {
			t.Errorf("arbortest: session %s: the step at %d is in activity %s by the walk, %s by its note %+v", sid, pos, link.ID, want, n)
			continue
		}
		if got, ok := nOf[link.ID]; ok && got != n.N {
			t.Errorf("arbortest: session %s: activity %s is its actor's %d-th by the walk, %d-th by the note at %d", sid, link.ID, got, n.N, pos)
		}
	}
}
