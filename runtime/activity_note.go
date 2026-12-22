package runtime

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// The activity a step is in (domain.NoteActivity, the Activity view's unit,
// an actor's busy period) is computed here, at the commit, from the actor's
// activity before the step and the step's own facts
// (domain.ActivityState.ApplyCommit, the rule the session's activity walk
// applies), and kept on the step, so a reader finds it on the row.
//
// The actor's activity lives on its resident between commits. A resident
// that has none yet (a claim) reads it from the actor's own ledger
// (domain.ReadActivity): the newest step's note, which carries the whole
// state, open or over. A claim reads one page.

// activityNote is c's NoteActivity note and the actor's activity after c,
// which the caller keeps once c is committed (nil for an inline actor's step,
// which has no activity of its own).
func (t *turnRun) activityNote(ctx context.Context, c domain.StepCommit) (domain.Note, *domain.ActivityState, error) {
	if domain.ActivityInline(t.manifest(), t.agent) {
		return domain.InlineActivityNote(), nil, nil
	}
	prev, err := t.activityOf(ctx)
	if err != nil {
		return domain.Note{}, nil, err
	}
	st := prev.Clone()
	st.ApplyCommit(t.agent.ID, c, domain.ActivityCommit{
		ReportFrom: func(seq int64) (string, bool) {
			t.xmu.Lock() // tookReport writes it under xmu, from a drain
			defer t.xmu.Unlock()
			child, ok := t.reports[seq]
			return child, ok
		},
		ChildReports: func(child domain.Agent) bool { return domain.ActivityReports(t.manifest(), child) },
	})
	return domain.ActivityNoteOf(st), st, nil
}

// manifest is the session's pinned manifest, nil when none was read.
func (t *turnRun) manifest() *domain.Manifest {
	if !t.hasMan {
		return nil
	}
	return &t.man
}

// activityOf is the turn's actor's activity before the step in hand: the
// resident's, or read from the actor's own ledger when the resident has none
// or its last commit failed (and kept on it).
func (t *turnRun) activityOf(ctx context.Context) (*domain.ActivityState, error) {
	if t.res != nil && t.res.activity != nil && !t.res.activityStale {
		return t.res.activity, nil
	}
	st, err := domain.ReadActivity(ctx, stampingReader{Store: t.n.d.Coord, stamp: t.act.stamp, paged: t.n.hooks.activityPage}, t.agent.SessionID, t.agent.ID)
	if err != nil {
		// never the state from before a failed commit: that commit may have
		// applied (a reply lost), and a note computed from it would be on
		// the row for good; the commit in hand fails as the read did
		return nil, err
	}
	if t.res != nil {
		t.res.activity, t.res.activityStale = st, false
	}
	return st, nil
}

// tookReport records m when it is a child's report or child event handed to
// a step: the child it is from (ApplyCommit's reports).
func (t *turnRun) tookReport(m domain.Message) {
	if (m.Kind == domain.KindChildReport || m.Kind == domain.KindChildEvent) && m.FromAgent != "" && !domain.IsChildHeld(m) {
		t.reports[m.Seq] = m.FromAgent
	}
}

// stampingReader is the actor's own ledger as ReadActivity reads it at a
// turn's start: each page it returns stamps the turn's progress (the
// watchdog's and the renewal's activity); a page that never returns stamps
// nothing, and the stall watchdog ends the turn.
type stampingReader struct {
	Store
	stamp func()
	paged func(agentID string) // the test hook of a page read (hooks.activityPage), nil in production
}

func (r stampingReader) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	es, err := r.Store.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	if err == nil && r.stamp != nil {
		r.stamp()
	}
	if err == nil && r.paged != nil {
		r.paged(agentID)
	}
	return es, err
}
