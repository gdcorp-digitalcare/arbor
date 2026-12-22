package quality

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// The probe (docs/2026-11-08-design-eval-v2.md §3 "Probe", §6): the ad hoc what-if,
// a run the probe owns (owner probe, its id the run's) whose one case is
// inline (a live session forked at a position, no prefix captured) under
// one arm (a revision, the session's own by default, with a change
// inline), with the base (the revision unchanged) as its baseline when
// asked; kept; each replay graded by every eval of the app whose matcher
// fires on it (no opt-in; the grade's source the probe); the call answers
// the probe's replay when it is in. Nothing is kept unless the author keeps the point as a case (keep)
// or formalizes it as an experiment (formalize).

// ProbeArm is a probe's one arm.
const ProbeArm = "probe"

// DefaultProbeWait is how long the probe's call waits for its replay.
const DefaultProbeWait = 60 * time.Second

// MaxProbeWait bounds the wait a probe's call may name.
const MaxProbeWait = 10 * time.Minute

// ProbeSpec is a probe: the live session and the position its replay
// forks at, the revision it runs (0: the session's own) and the change
// over it (an overlay), the case's intercepts, seed, scenario and until
// (default reply), a label, and Base: the revision unchanged run beside it
// as the baseline (the run's first arm, BaseArm), its replay compared.
type ProbeSpec struct {
	Session    string             `json:"session"`
	At         int64              `json:"at"`
	Revision   int                `json:"revision"`
	Overlay    domain.Overlay     `json:"overlay"`
	Intercepts []domain.Intercept `json:"intercepts"`
	Seed       *int64             `json:"seed"`
	Scenario   string             `json:"scenario"`
	Until      Until              `json:"until"`
	Label      string             `json:"label"`
	Base       bool               `json:"base"`
}

// Probe makes a probe of app by its author and starts it: a run whose case
// is inline (Run.Probe) under one arm, kept.
func (m *Module) Probe(ctx context.Context, app, by string, p ProbeSpec) (Run, error) {
	if m.d.Host == nil {
		return Run{}, noHost()
	}
	var ds []domain.Detail
	if p.Session == "" {
		ds = append(ds, domain.FieldDetail("session", "required", "the live session the replay forks from"))
	}
	if p.At <= 0 {
		ds = append(ds, domain.FieldDetail("at", "range.min", "the ledger position the replay forks at (> 0)"))
	}
	if p.Revision < 0 {
		ds = append(ds, domain.FieldDetail("revision", "range.min", "a revision is 1 or more, or 0 for the session's own"))
	}
	if len(p.Label) > MaxNameBytes {
		ds = append(ds, domain.FieldDetail("label", "too_large", fmt.Sprintf("at most %d bytes", MaxNameBytes)))
	}
	now := m.d.Clock.Now().UTC()
	c := Case{ID: m.d.IDs.NewID(), App: app, Name: fmt.Sprintf("probe of %s at %d", p.Session, p.At), Origin: Origin{Session: p.Session, At: p.At},
		Intercepts: p.Intercepts, Scenario: p.Scenario, Seed: p.Seed, Feed: Feed{Kind: FeedRecorded}, Until: p.Until, CreatedAt: now, CreatedBy: by}
	ds = append(ds, c.normalize()...)
	overlay := maps.Clone(p.Overlay)
	ds = append(ds, overlayDetails("overlay", overlay)...)
	if len(ds) > 0 {
		return Run{}, domain.Invalid("the probe is malformed", ds...)
	}
	rev := p.Revision
	// the session's origin (its own app and partition, or the origin of the
	// import it is) is the probe's case's: what its erase finds the probe by (a session the node no longer holds has
	// none to erase)
	rd, err := m.d.Host.Snapshot(ctx, p.Session)
	switch {
	case err == nil && rd.Snapshot.Session.App != app:
		return Run{}, domain.NotFound("session", p.Session)
	case err == nil:
		o := domain.ImportOriginOf(rd.Snapshot.Session)
		c.Origin.App, c.Origin.Partition = o.App, o.Partition
		if rev == 0 {
			rev = rd.Snapshot.Session.Revision
		}
	case rev == 0 || !domain.HasCode(err, "not_found"):
		return Run{}, err
	}
	transcript, err := m.originalTranscript(ctx, app, c)
	if err != nil {
		return Run{}, err
	}
	c.Transcript = transcript
	arms := []Arm{{Name: ProbeArm, Revision: rev, Overlay: overlay}}
	if p.Base {
		arms = append([]Arm{{Name: BaseArm, Revision: rev}}, arms...)
	}
	id := m.d.IDs.NewID()
	r := Run{ID: id, App: app, Label: p.Label, Owner: RunOwner{Kind: OwnerProbe, ID: id}, Cases: []string{c.ID}, Arms: arms,
		Policy: Policy{Parallel: 1, Keep: true}, Status: RunPlanned, CreatedAt: now, CreatedBy: by, Probe: &Probe{Case: c}}
	if err := m.d.Store.CreateRun(ctx, r); err != nil {
		return Run{}, err
	}
	return m.StartRun(ctx, app, r.ID, by)
}

// probeOf is app's probe of id: a run with a probe's point.
func (m *Module) probeOf(ctx context.Context, app, id string) (Run, error) {
	r, err := m.d.Store.GetRun(ctx, app, id)
	if err != nil {
		return Run{}, err
	}
	if r.Owner.Kind != OwnerProbe || r.Probe == nil {
		return Run{}, domain.NotFound("quality_probe", id)
	}
	return r, nil
}

// ProbeAnswer is a probe on the wire: its run, and its replay once it is
// in (Base: the base's, when the probe runs one).
type ProbeAnswer struct {
	Probe  Run     `json:"probe"`
	Replay *Replay `json:"replay,omitempty"`
	Base   *Replay `json:"base,omitempty"`
}

// GetProbe is one probe of app with its replay (once it is in).
func (m *Module) GetProbe(ctx context.Context, app, id string) (ProbeAnswer, error) {
	r, err := m.probeOf(ctx, app, id)
	if err != nil {
		return ProbeAnswer{}, err
	}
	ans := ProbeAnswer{Probe: r}
	for _, a := range r.Arms {
		res, err := m.d.Store.GetReplay(ctx, r.ID, r.Cases[0], a.Name)
		switch {
		case err == nil && a.Name == ProbeArm:
			ans.Replay = &res
		case err == nil:
			ans.Base = &res
		case !domain.HasCode(err, CodeReplayNotFound):
			return ProbeAnswer{}, err
		}
	}
	return ans, nil
}

// ListProbes is app's probes, newest first.
func (m *Module) ListProbes(ctx context.Context, app string) ([]Run, error) {
	return m.d.Store.ListRuns(ctx, app, RunFilter{Owner: RunOwner{Kind: OwnerProbe}})
}

// DeleteProbe drops app's probe: its replay let go, its record removed (a
// case kept from it stays). One still running is cancelled first.
func (m *Module) DeleteProbe(ctx context.Context, app, id string) error {
	r, err := m.probeOf(ctx, app, id)
	if err != nil {
		return err
	}
	if !r.Status.Final() {
		if r, err = m.CancelRun(ctx, app, id); err != nil && !domain.HasCode(err, CodeRunStatus) {
			return err
		}
		<-m.Settled(id)
	}
	if m.d.Host != nil {
		if err := m.letGo(ctx, r); err != nil {
			return err
		}
	}
	return m.d.Store.DeleteRun(ctx, app, id)
}

// KeepBody is what POST /probes/{id}/keep takes: the case's name (none:
// the probe's) and its owner, an experiment or a benchmark.
type KeepBody struct {
	Owner
	Name string `json:"name"`
}

// KeepProbe keeps app's probe's point as a case of the owner the body
// names: its live session captured as a prefix at the point, its
// intercepts, seed, scenario and until copied, its slice the first moment
// past the point an eval of the app matched in the original (the
// earliest), its grades what those evals said of the original there
// (graded now, where it happened, the probe their source), its source the
// probe.
func (m *Module) KeepProbe(ctx context.Context, app, by, id string, b KeepBody) (Case, error) {
	if m.d.Host == nil {
		return Case{}, noHost()
	}
	r, err := m.probeOf(ctx, app, id)
	if err != nil {
		return Case{}, err
	}
	p := r.Probe.Case
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = p.Name
	}
	c := Case{App: app, ID: m.d.IDs.NewID(), Name: name, Origin: Origin{Session: p.Origin.Session, At: p.Origin.At}, Intercepts: p.Intercepts,
		Scenario: p.Scenario, Seed: p.Seed, Feed: p.Feed, Until: p.Until, Source: &Source{Probe: r.ID}, CreatedBy: by, CreatedAt: m.d.Clock.Now().UTC()}
	if ds := c.normalize(); len(ds) > 0 {
		return Case{}, domain.Invalid("the case is malformed", ds...)
	}
	if err := m.own(ctx, app, b.Owner, &c); err != nil {
		return Case{}, err
	}
	slice, grades, err := m.originalPast(ctx, app, p.Origin.Session, p.Origin.At, r.ID)
	if err != nil {
		return Case{}, err
	}
	c.Slice, c.Grades = slice, grades
	return m.writeCase(ctx, app, by, c)
}

// originalPast grades a session past a position by every eval of app (its
// latest version, for probe): each eval's first moment past the point,
// written as the session's grades; the earliest of their slices and the grades.
func (m *Module) originalPast(ctx context.Context, app, session string, at int64, probe string) (*match.Slice, []Grade, error) {
	rd, err := m.d.Host.Snapshot(ctx, session)
	if err != nil {
		return nil, nil, err
	}
	if rd.Snapshot.Session.App != app {
		return nil, nil, domain.NotFound("session", session)
	}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return nil, nil, err
	}
	past := domain.PastPoint(at, false)
	var slice *match.Slice
	var out []Grade
	for _, e := range evals {
		gs, err := m.grade(ctx, e, rd, gradeScope{past: past, first: true, source: GradeSource{Kind: SourceProbe, Probe: probe}})
		if err != nil {
			return nil, nil, err
		}
		for _, g := range gs {
			out = append(out, g)
			if slice == nil || g.Slice.From < slice.From {
				s := g.Slice
				slice = &s
			}
		}
	}
	return slice, out, nil
}

// FormalizeBody is what POST /probes/{id}/formalize takes: the
// experiment's question, the evals it decides by (none: the evals that
// fired on the probe's replay) and its objective, and its holdout policy.
type FormalizeBody struct {
	Question  string        `json:"question"`
	Evals     []string      `json:"evals"`
	Objective *Objective    `json:"objective"`
	Holdout   HoldoutPolicy `json:"holdout"`
}

// Formalized is a formalize's answer: the experiment and the case it
// starts with.
type Formalized struct {
	Experiment Experiment `json:"experiment"`
	Case       Case       `json:"case"`
}

// FormalizeProbe makes an experiment of app's probe: the probe's
// session's revision (the arm's) its base, the probe's change its first
// candidate (c1), the probe's point kept as its first case (tuning), the
// evals that fired on the probe's replay its deciding evals unless the
// body names them.
// A probe that changed nothing is refused (a candidate is a change).
func (m *Module) FormalizeProbe(ctx context.Context, app, by, id string, b FormalizeBody) (Formalized, error) {
	r, err := m.probeOf(ctx, app, id)
	if err != nil {
		return Formalized{}, err
	}
	a, _ := r.ArmOf(ProbeArm)
	if a.Overlay.Empty() {
		return Formalized{}, domain.Invalid("the probe changed nothing to formalize", domain.FieldDetail("overlay", "required", "a probe with a change: its overlay is the experiment's first candidate"))
	}
	if strings.TrimSpace(b.Question) == "" {
		return Formalized{}, domain.Invalid("the experiment is malformed", domain.FieldDetail("question", "required", "an experiment asks a question in a sentence"))
	}
	evals := b.Evals
	if len(evals) == 0 {
		res, err := m.d.Store.GetReplay(ctx, r.ID, r.Cases[0], ProbeArm)
		if err != nil && !domain.HasCode(err, CodeReplayNotFound) {
			return Formalized{}, err
		}
		for _, g := range res.Grades {
			if !slices.Contains(evals, g.Eval) {
				evals = append(evals, g.Eval)
			}
		}
		slices.Sort(evals)
	}
	e, err := m.NewExperiment(ctx, app, by, ExperimentBody{Question: b.Question, Base: Base{Revision: a.Revision}, Evals: evals, Objective: b.Objective,
		Holdout: b.Holdout, Candidates: []CandidateBody{{Overlay: a.Overlay, Note: "formalized from probe " + r.ID}}})
	if err != nil {
		return Formalized{}, err
	}
	tuning := false
	c, err := m.KeepProbe(ctx, app, by, id, KeepBody{Owner: Owner{Experiment: e.ID, CaseMarks: CaseMarks{Holdout: &tuning}}})
	if err != nil {
		// the experiment was made for the point that was not kept: it goes
		if derr := m.DeleteExperiment(context.WithoutCancel(ctx), app, e.ID); derr != nil {
			m.d.Logger.WarnContext(ctx, "quality: a refused formalize's experiment stays", "probe", id, "experiment", e.ID, "err", derr)
		}
		return Formalized{}, err
	}
	return Formalized{Experiment: e, Case: c}, nil
}
