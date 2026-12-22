package coordtest

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// StampStore is what CommitStamped reads and writes: the actor and its
// session, the actor's own ledger, and the commit.
type StampStore interface {
	GetAgent(ctx context.Context, id string) (domain.Agent, error)
	GetSession(ctx context.Context, id string) (domain.Session, error)
	ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error)
	CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error
}

// CommitStamped commits c as a node's runtime would, with the step's
// activity note (domain.NoteActivity): the actor's activity before the step,
// read from its own ledger (domain.ReadActivity), with c applied
// (domain.ActivityState.ApplyCommit, the rule the runtime applies at every
// commit). due is the messages the claim handed the step, which say who a
// consumed child's report is from; nil when it consumed none.
//
// Every test fixture that writes a step itself and then runs a node over it,
// or reads its session's activity, commits through this, so the step carries
// the note every step a node writes carries: a step without it is refused
// (domain.ActivityNoteIn), and a new fixture gets the note by using this, not
// by remembering. The stores' own contract suites commit bare steps on
// purpose: the note is the runtime's fact, computed above the store, and the
// kernel's contract neither writes nor reads it.
func CommitStamped(ctx context.Context, s StampStore, due []domain.Message, c domain.StepCommit, now time.Time) error {
	a, err := s.GetAgent(ctx, c.AgentID)
	if err != nil {
		return err
	}
	var man *domain.Manifest
	if ses, err := s.GetSession(ctx, a.SessionID); err == nil {
		if m, err := domain.ManifestOf(ses); err == nil {
			man = &m
		}
	}
	c.Out.Notes = append([]domain.Note(nil), c.Out.Notes...)
	if domain.ActivityInline(man, a) {
		c.Out.Notes = append(c.Out.Notes, domain.InlineActivityNote())
		return s.CommitStep(ctx, c, now)
	}
	st, err := domain.ReadActivity(ctx, s, a.SessionID, a.ID)
	if err != nil {
		return err
	}
	from := map[int64]string{}
	for _, m := range due {
		if (m.Kind == domain.KindChildReport || m.Kind == domain.KindChildEvent) && m.FromAgent != "" {
			from[m.Seq] = m.FromAgent
		}
	}
	st.ApplyCommit(a.ID, c, domain.ActivityCommit{
		ReportFrom:   func(seq int64) (string, bool) { child, ok := from[seq]; return child, ok },
		ChildReports: func(child domain.Agent) bool { return domain.ActivityReports(man, child) },
	})
	c.Out.Notes = append(c.Out.Notes, domain.ActivityNoteOf(st))
	return s.CommitStep(ctx, c, now)
}
