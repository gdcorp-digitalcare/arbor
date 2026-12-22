package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Experiment is the formal what-if (docs/2026-11-08-design-eval-v2.md §3, §4 "The
// experiment is a loop"): a question in a sentence; a base revision (the
// configuration as served, the baseline every delta is against, one per
// experiment); its candidates, each an overlay on that base, numbered and
// immutable; the gather (a saved find-matches query, run by RunGather in
// find.go); its cases (Case.Experiment: each tuning or held out, the
// default share held out by its policy, Holdout); the evals it
// decides by and the objective; its runs (each naming the experiment); the
// conclusion. Proposed → testing (its first run) → concluded (a candidate
// promoted, or abandoned: every candidate dropped).
type Experiment struct {
	ID         string           `json:"id"`
	App        string           `json:"app"`
	Question   string           `json:"question"`
	Base       int              `json:"base"`
	Candidates []Candidate      `json:"candidates"`
	Gather     *Gather          `json:"gather,omitempty"`
	Holdout    HoldoutPolicy    `json:"holdout"`
	Skipped    []MatchRef       `json:"skipped,omitempty"`
	Evals      []string         `json:"evals,omitempty"`
	Objective  *Objective       `json:"objective,omitempty"`
	Status     ExperimentStatus `json:"status"`
	Conclusion *Conclusion      `json:"conclusion,omitempty"`
	// Rev counts the experiment's writes: a write names the one it read
	// (Store.UpdateExperiment), so two writers never lose one's change.
	Rev       int       `json:"rev"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ExperimentStatus is where an experiment is in its loop.
type ExperimentStatus string

// The experiment's statuses.
const (
	ExperimentProposed  ExperimentStatus = "proposed"
	ExperimentTesting   ExperimentStatus = "testing"
	ExperimentConcluded ExperimentStatus = "concluded"
)

// Candidate is the change an experiment proposes: an overlay of
// configuration keys on the experiment's base revision, numbered within
// the experiment (c1, c2, …) and immutable (a tweak is a new candidate, so
// every run's summary keeps describing what it ran). Proposed → run (a run
// named it) → dropped (hidden by default, kept in the run history; restored
// to where it was) or promoted.
type Candidate struct {
	Name      string          `json:"name"`
	Overlay   domain.Overlay  `json:"overlay"`
	Note      string          `json:"note,omitempty"`
	Status    CandidateStatus `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
	CreatedBy string          `json:"created_by,omitempty"`
	// Runs is the runs that included it, oldest first; DroppedAt is when
	// it was dropped; Promoted its promote.
	Runs      []string   `json:"runs,omitempty"`
	DroppedAt *time.Time `json:"dropped_at,omitempty"`
	Promoted  *Promotion `json:"promoted,omitempty"`
	// Promoting is a promote begun and not yet recorded (what it stages
	// over, when, by whom): written before the host stages the draft, so a
	// promote whose record failed after the stage is known on its retry,
	// which tells the host the draft pending is this promote's own
	// (Host.Promote's again). Cleared when the promote is recorded.
	Promoting *Promotion `json:"promoting,omitempty"`
}

// CandidateStatus is where a candidate is.
type CandidateStatus string

// The candidate's statuses.
const (
	CandidateProposed CandidateStatus = "proposed"
	CandidateRun      CandidateStatus = "run"
	CandidateDropped  CandidateStatus = "dropped"
	CandidatePromoted CandidateStatus = "promoted"
)

// Promotion is a candidate's promote: when, by whom, and what it was
// staged over (PromoteFromLatest, PromoteFromTested). No revision exists
// yet: publishing the draft is the operator's, in the review.
type Promotion struct {
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"`
	From string    `json:"from"`
}

// Gather is an experiment's saved find-matches query (§6 "Finding
// matches"): the eval whose matcher finds the moments, how far back to
// look (Window), the bounds a session is prefiltered by (its revision,
// its ingress, its labels; Open: open sessions only, or closed ones only
// when false; nil both) and the most hits to keep (Limit, 0:
// DefaultGatherLimit). Run by RunGather (find.go), which records LastRun.
type Gather struct {
	Eval     string            `json:"eval"`
	Window   domain.Duration   `json:"window,omitempty"`
	Revision int               `json:"revision,omitempty"`
	Ingress  string            `json:"ingress,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Open     *bool             `json:"open,omitempty"`
	Limit    int               `json:"limit,omitempty"`
	// LastRun is when the gather last ran (RunGather writes it; none:
	// never run).
	LastRun *time.Time `json:"last_run,omitempty"`
}

// MatchRef names a hit of a gather: a session and a slice's start. The
// experiment remembers the hits its author skipped (Skipped), so a
// gather run again does not offer them again (SkipHit, RunGather).
type MatchRef struct {
	Session string `json:"session"`
	From    int64  `json:"from"`
}

// The gather's bounds.
const (
	DefaultGatherWindow = 7 * 24 * time.Hour
	DefaultGatherLimit  = 50
	MaxGatherLimit      = 500
)

// Objective is what an experiment's runs rank their arms by (§4): which
// evals' means, each weighed (Weight, and an optional Floor: an arm whose
// mean on the eval is under it ranks after every arm that is not), and
// cost (CostWeight × the arm's cost over the costliest arm's, subtracted).
// None: the evals the experiment decides by, weighed alike.
type Objective struct {
	Evals      []ObjectiveTerm `json:"evals"`
	CostWeight float64         `json:"cost_weight,omitempty"`
}

// ObjectiveTerm is one eval's weight in an objective, and its floor.
type ObjectiveTerm struct {
	Eval   string   `json:"eval"`
	Weight float64  `json:"weight"`
	Floor  *float64 `json:"floor,omitempty"`
}

// Conclusion is how an experiment ended: promoted (the candidate staged
// into the draft) or abandoned, when, by whom, and the author's note.
type Conclusion struct {
	Outcome   string    `json:"outcome"`
	Candidate string    `json:"candidate,omitempty"`
	Note      string    `json:"note,omitempty"`
	At        time.Time `json:"at"`
	By        string    `json:"by,omitempty"`
}

// The conclusions.
const (
	OutcomePromoted  = "promoted"
	OutcomeAbandoned = "abandoned"
)

// BaseArm is the name of an experiment's baseline arm: its base revision
// with no overlay.
const BaseArm = "base"

// Candidate is the experiment's candidate of name.
func (e Experiment) Candidate(name string) (Candidate, bool) {
	for _, c := range e.Candidates {
		if c.Name == name {
			return c, true
		}
	}
	return Candidate{}, false
}

// UTC is the experiment with its times in UTC.
func (e Experiment) UTC() Experiment {
	e.CreatedAt, e.UpdatedAt = e.CreatedAt.UTC(), e.UpdatedAt.UTC()
	e.Candidates = slices.Clone(e.Candidates)
	for i := range e.Candidates {
		c := &e.Candidates[i]
		c.CreatedAt, c.DroppedAt = c.CreatedAt.UTC(), utcp(c.DroppedAt)
		if c.Promoted != nil {
			p := *c.Promoted
			p.At = p.At.UTC()
			c.Promoted = &p
		}
	}
	if e.Conclusion != nil {
		c := *e.Conclusion
		c.At = c.At.UTC()
		e.Conclusion = &c
	}
	return e
}

// ---- writing an experiment ------------------------------------------------------------------

// ExperimentBody is what POST /experiments takes: the question, the base
// (a revision or a label, resolved to its revision now; neither: the
// latest), the evals it decides by and the objective, the gather, the
// holdout policy and the cases to keep into it first (each a copy), and
// the first candidates.
type ExperimentBody struct {
	Question   string          `json:"question"`
	Base       Base            `json:"base"`
	Evals      []string        `json:"evals"`
	Objective  *Objective      `json:"objective"`
	Gather     *Gather         `json:"gather"`
	Holdout    HoldoutPolicy   `json:"holdout"`
	Cases      []string        `json:"cases"`
	Candidates []CandidateBody `json:"candidates"`
}

// CandidateBody is a candidate as written: its overlay and a note.
type CandidateBody struct {
	Overlay domain.Overlay `json:"overlay"`
	Note    string         `json:"note"`
}

// NewExperiment writes app's experiment by its author, proposed: the base
// resolved to its revision, each eval named one of the app's, the
// objective's evals among them, the candidates numbered from c1, each case
// named (the app's) kept into it, a copy.
func (m *Module) NewExperiment(ctx context.Context, app, by string, b ExperimentBody) (Experiment, error) {
	if m.d.Host == nil {
		return Experiment{}, noHost()
	}
	now := m.d.Clock.Now().UTC()
	e := Experiment{ID: m.d.IDs.NewID(), App: app, Question: strings.TrimSpace(b.Question), Evals: b.Evals, Objective: b.Objective,
		Gather: b.Gather, Holdout: b.Holdout, Candidates: []Candidate{}, Status: ExperimentProposed, Rev: 1, CreatedAt: now, CreatedBy: by, UpdatedAt: now}
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	switch {
	case e.Question == "":
		add("question", "required", "an experiment asks a question in a sentence")
	case len(e.Question) > MaxNoteBytes:
		add("question", "too_large", fmt.Sprintf("at most %d bytes", MaxNoteBytes))
	}
	switch {
	case b.Base.Revision < 0:
		add("base.revision", "range.min", "a revision is 1 or more")
	case b.Base.Revision > 0 && b.Base.Label != "":
		add("base", "one_of", "a revision or a label, not both")
	case b.Base.Label != "" && !ValidHandle(b.Base.Label):
		add("base.label", "format", "a label: "+handleRule)
	}
	edss, err := m.evalsDetails(ctx, app, e.Evals, e.Objective)
	if err != nil {
		return Experiment{}, err
	}
	ds = append(ds, edss...)
	if e.Gather != nil {
		gds, err := m.gatherDetails(ctx, app, e.Gather)
		if err != nil {
			return Experiment{}, err
		}
		ds = append(ds, gds...)
	}
	for i, cb := range b.Candidates {
		c, cds := newCandidate(i+1, cb, by, now)
		for _, d := range cds {
			d.Field = fmt.Sprintf("candidates[%d].%s", i, d.Field)
			ds = append(ds, d)
		}
		e.Candidates = append(e.Candidates, c)
	}
	ds = append(ds, b.Holdout.details("holdout")...)
	seen := map[string]bool{}
	for i, id := range b.Cases {
		if seen[id] {
			add(fmt.Sprintf("cases[%d]", i), "duplicate", "case "+id+" is named already")
		}
		seen[id] = true
	}
	unknown, err := m.unknownCases(ctx, app, b.Cases, "cases")
	if err != nil {
		return Experiment{}, err
	}
	ds = append(ds, unknown...)
	if len(ds) > 0 {
		return Experiment{}, domain.Invalid("the experiment is malformed", ds...)
	}
	rev, err := m.d.Host.Revision(ctx, app, b.Base)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return Experiment{}, domain.Invalid("the base names no revision of the app", domain.FieldDetail("base", "unknown", errText(err)))
		}
		return Experiment{}, err
	}
	e.Base = rev
	if err := m.d.Store.CreateExperiment(ctx, e); err != nil {
		return Experiment{}, err
	}
	for _, id := range b.Cases {
		if _, err := m.KeepCase(ctx, app, by, id, Owner{Experiment: e.ID}); err != nil {
			return Experiment{}, err
		}
	}
	return e, nil
}

// newCandidate is candidate n as written, proposed, and what is wrong
// with it.
func newCandidate(n int, b CandidateBody, by string, now time.Time) (Candidate, []domain.Detail) {
	c := Candidate{Name: "c" + strconv.Itoa(n), Overlay: b.Overlay, Note: strings.TrimSpace(b.Note), Status: CandidateProposed, CreatedAt: now, CreatedBy: by}
	var ds []domain.Detail
	if c.Overlay.Empty() {
		ds = append(ds, domain.FieldDetail("overlay", "required", "a candidate is a change on the base: an overlay of one key or more"))
	}
	ds = append(ds, overlayDetails("overlay", c.Overlay)...)
	if len(c.Note) > MaxNoteBytes {
		ds = append(ds, domain.FieldDetail("note", "too_large", fmt.Sprintf("at most %d bytes", MaxNoteBytes)))
	}
	return c, ds
}

// evalsDetails checks the evals an experiment decides by (each an eval of
// app, once) and its objective (each term's eval among them, or among the
// app's when it decides by none; weights and floors in range).
func (m *Module) evalsDetails(ctx context.Context, app string, evals []string, o *Objective) ([]domain.Detail, error) {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	have, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, e := range have {
		known[e.Name] = true
	}
	seen := map[string]bool{}
	for i, name := range evals {
		switch {
		case !known[name]:
			add(fmt.Sprintf("evals[%d]", i), "unknown", "app "+app+" has no eval "+name)
		case seen[name]:
			add(fmt.Sprintf("evals[%d]", i), "duplicate", "eval "+name+" is named already")
		}
		seen[name] = true
	}
	if o == nil {
		return ds, nil
	}
	if len(o.Evals) == 0 {
		add("objective.evals", "required", "an objective weighs one eval or more")
	}
	terms := map[string]bool{}
	for i, t := range o.Evals {
		at := fmt.Sprintf("objective.evals[%d]", i)
		switch {
		case len(evals) > 0 && !seen[t.Eval]:
			add(at+".eval", "unknown", "the objective weighs the evals the experiment decides by: "+t.Eval+" is not one")
		case !known[t.Eval]:
			add(at+".eval", "unknown", "app "+app+" has no eval "+t.Eval)
		case terms[t.Eval]:
			add(at+".eval", "duplicate", "eval "+t.Eval+" is weighed already")
		}
		terms[t.Eval] = true
		if t.Weight < 0 || t.Weight > 1 || math.IsNaN(t.Weight) {
			add(at+".weight", "range", "from 0 to 1")
		}
		if t.Floor != nil && (*t.Floor < 0 || *t.Floor > 1 || math.IsNaN(*t.Floor)) {
			add(at+".floor", "range", "from 0 to 1")
		}
	}
	if o.CostWeight < 0 || o.CostWeight > 1 || math.IsNaN(o.CostWeight) {
		add("objective.cost_weight", "range", "from 0 to 1")
	}
	return ds, nil
}

// gatherDetails checks a gather: its eval one of app's, its window and
// limit in range, its labels well formed; the defaults filled.
func (m *Module) gatherDetails(ctx context.Context, app string, g *Gather) ([]domain.Detail, error) {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail("gather."+field, code, msg)) }
	g.Ingress = strings.TrimSpace(g.Ingress)
	switch {
	case g.Eval == "":
		add("eval", "required", "the eval whose matcher finds the moments")
	default:
		if _, err := m.d.Store.GetEval(ctx, app, g.Eval, 0); domain.HasCode(err, CodeEvalNotFound) {
			add("eval", "unknown", "app "+app+" has no eval "+g.Eval)
		} else if err != nil {
			return nil, err
		}
	}
	switch {
	case g.Window < 0:
		add("window", "range.min", "how far back to look: a duration")
	case g.Window == 0:
		g.Window = domain.Duration(DefaultGatherWindow)
	}
	if g.Revision < 0 {
		add("revision", "range.min", "a revision is 1 or more")
	}
	switch {
	case g.Limit < 0 || g.Limit > MaxGatherLimit:
		add("limit", "range", fmt.Sprintf("1 to %d (%d by default)", MaxGatherLimit, DefaultGatherLimit))
	case g.Limit == 0:
		g.Limit = DefaultGatherLimit
	}
	for _, k := range sortedKeys(g.Labels) {
		if strings.TrimSpace(k) == "" {
			add("labels", "format", "a label has a key")
		}
	}
	if len(g.Labels) == 0 {
		g.Labels = nil
	}
	return ds, nil
}

// GetExperiment is one experiment of app.
func (m *Module) GetExperiment(ctx context.Context, app, id string) (Experiment, error) {
	return m.d.Store.GetExperiment(ctx, app, id)
}

// Candidates is app's experiment's candidates, oldest first: the dropped
// too when all.
func (m *Module) Candidates(ctx context.Context, app, id string, all bool) ([]Candidate, error) {
	e, err := m.d.Store.GetExperiment(ctx, app, id)
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, c := range e.Candidates {
		if all || c.Status != CandidateDropped {
			out = append(out, c)
		}
	}
	return out, nil
}

// ListExperiments is app's experiments, newest first (one status, "" any).
func (m *Module) ListExperiments(ctx context.Context, app string, status ExperimentStatus) ([]Experiment, error) {
	return m.d.Store.ListExperiments(ctx, app, ExperimentFilter{Status: status})
}

// updateTries bounds the retries of an experiment's write that lost to
// another writer.
const updateTries = 8

// update changes app's experiment id as fn says, writing what fn left
// (fn sees the experiment as stored; an error from it is the change's),
// read again and retried when another writer won the row first.
func (m *Module) update(ctx context.Context, app, id string, fn func(*Experiment) error) (Experiment, error) {
	for try := 0; ; try++ {
		e, err := m.d.Store.GetExperiment(ctx, app, id)
		if err != nil {
			return Experiment{}, err
		}
		if err := fn(&e); err != nil {
			return Experiment{}, err
		}
		e.Rev++
		e.UpdatedAt = m.d.Clock.Now().UTC()
		err = m.d.Store.UpdateExperiment(ctx, e)
		if err == nil {
			return e, nil
		}
		if !domain.HasCode(err, CodeExperimentChanged) || try+1 >= updateTries {
			return Experiment{}, err
		}
	}
}

// open refuses a change of a concluded experiment.
func open(e *Experiment) error {
	if e.Status == ExperimentConcluded {
		return domain.Conflict(CodeExperimentConcluded, "experiment "+e.ID+" is concluded ("+e.Conclusion.Outcome+"): its record is kept as it ended").WithRetryable(false)
	}
	return nil
}

// AddCandidate proposes a new candidate on app's experiment: the next
// number, immutable once written.
func (m *Module) AddCandidate(ctx context.Context, app, by, id string, b CandidateBody) (Experiment, Candidate, error) {
	var out Candidate
	e, err := m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		if len(e.Candidates) >= MaxCandidates {
			return domain.Invalid("the experiment is full", domain.FieldDetail("candidates", "too_large", fmt.Sprintf("at most %d candidates", MaxCandidates)))
		}
		b.Overlay = maps.Clone(b.Overlay)
		c, ds := newCandidate(len(e.Candidates)+1, b, by, m.d.Clock.Now().UTC())
		if len(ds) > 0 {
			return domain.Invalid("the candidate is malformed", ds...)
		}
		e.Candidates = append(e.Candidates, c)
		out = c
		return nil
	})
	return e, out, err
}

// DropCandidate drops app's experiment's candidate ("that didn't work"):
// kept in the run history, left out of the next runs.
func (m *Module) DropCandidate(ctx context.Context, app, id, name string) (Experiment, error) {
	return m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		for i := range e.Candidates {
			c := &e.Candidates[i]
			if c.Name != name {
				continue
			}
			if c.Status == CandidateDropped {
				return domain.Conflict(CodeCandidateStatus, "candidate "+name+" is dropped already").WithRetryable(false)
			}
			now := m.d.Clock.Now().UTC()
			c.Status, c.DroppedAt = CandidateDropped, &now
			return nil
		}
		return CandidateNotFound(id, name)
	})
}

// RestoreCandidate restores app's experiment's dropped candidate to where
// it was: run when a run has included it, else proposed.
func (m *Module) RestoreCandidate(ctx context.Context, app, id, name string) (Experiment, error) {
	return m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		for i := range e.Candidates {
			c := &e.Candidates[i]
			if c.Name != name {
				continue
			}
			if c.Status != CandidateDropped {
				return domain.Conflict(CodeCandidateStatus, "candidate "+name+" is "+string(c.Status)+": only a dropped candidate is restored").WithRetryable(false)
			}
			c.Status, c.DroppedAt = CandidateProposed, nil
			if len(c.Runs) > 0 {
				c.Status = CandidateRun
			}
			return nil
		}
		return CandidateNotFound(id, name)
	})
}

// SetGather stores app's experiment's gather (the saved find-matches
// query; RunGather runs it).
func (m *Module) SetGather(ctx context.Context, app, id string, g Gather) (Experiment, error) {
	g.LastRun = nil
	gds, err := m.gatherDetails(ctx, app, &g)
	if err != nil {
		return Experiment{}, err
	}
	if len(gds) > 0 {
		return Experiment{}, domain.Invalid("the gather is malformed", gds...)
	}
	return m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		if e.Gather != nil {
			g.LastRun = e.Gather.LastRun
		}
		e.Gather = &g
		return nil
	})
}

// markRun moves app's experiment to testing and the candidates a run names
// to run, noting the run on each, once the run has started.
func (m *Module) markRun(ctx context.Context, app, id, run string, names []string) error {
	_, err := m.update(ctx, app, id, func(e *Experiment) error {
		if e.Status == ExperimentProposed {
			e.Status = ExperimentTesting
		}
		for i := range e.Candidates {
			c := &e.Candidates[i]
			if !slices.Contains(names, c.Name) {
				continue
			}
			if c.Status == CandidateProposed {
				c.Status = CandidateRun
			}
			if !slices.Contains(c.Runs, run) {
				c.Runs = append(c.Runs, run)
			}
		}
		return nil
	})
	return err
}

// DeleteExperiment removes app's experiment, its cases (each prefix file
// with the last case holding it) and its runs (each run's kept replays let
// go). A run of it still going is refused (cancel it first).
func (m *Module) DeleteExperiment(ctx context.Context, app, id string) error {
	e, err := m.d.Store.GetExperiment(ctx, app, id)
	if err != nil {
		return err
	}
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{Owner: OfExperiment(id)})
	if err != nil {
		return err
	}
	for _, r := range runs {
		if !r.Status.Final() {
			return domain.Conflict(CodeRunStatus, "run "+r.ID+" of experiment "+id+" is "+string(r.Status)+": cancel it first").WithRetryable(false)
		}
	}
	for _, r := range runs {
		if m.d.Host != nil {
			if err := m.letGo(ctx, r); err != nil {
				return err
			}
		}
		if err := m.d.Store.DeleteRun(ctx, app, r.ID); err != nil && !domain.HasCode(err, CodeRunNotFound) {
			return err
		}
	}
	if err := m.deleteCases(ctx, app, CaseFilter{Experiment: e.ID}); err != nil {
		return err
	}
	return m.d.Store.DeleteExperiment(ctx, app, id)
}

// ---- the conclusion -------------------------------------------------------------------------

// ConcludeBody is what POST /experiments/{id}/conclude takes: the
// candidate to promote (staged into the app's draft, from latest, the
// default, or tested), or abandon (every candidate left dropped), and the
// author's note.
type ConcludeBody struct {
	Promote string `json:"promote"`
	Abandon bool   `json:"abandon"`
	From    string `json:"from"`
	Note    string `json:"note"`
}

// Concluded is what a conclusion answers: the experiment as concluded,
// and for a promote the draft it was staged into, the base diff and the
// warnings (base_moved; an empty list when none).
type Concluded struct {
	Experiment Experiment      `json:"experiment"`
	Draft      json.RawMessage `json:"draft,omitempty"`
	BaseDiff   []BaseDiff      `json:"base_diff,omitempty"`
	Warnings   []Warning       `json:"warnings,omitempty"`
}

// Conclude ends app's experiment: a promote stages the candidate's overlay
// into the draft (Promote) and records it; an abandon drops every
// candidate left. CodeExperimentConcluded for one ended already; a
// candidate never run, or dropped, is not promoted (CodeCandidateStatus).
func (m *Module) Conclude(ctx context.Context, app, by, id string, b ConcludeBody) (Concluded, error) {
	switch {
	case b.Promote == "" && !b.Abandon:
		return Concluded{}, domain.Invalid("a conclusion promotes a candidate or abandons the experiment", domain.FieldDetail("promote", "one_of", "promote: <cN>, or abandon: true"))
	case b.Promote != "" && b.Abandon:
		return Concluded{}, domain.Invalid("a conclusion promotes a candidate or abandons the experiment, not both", domain.FieldDetail("promote", "one_of", "promote or abandon"))
	case b.Abandon && b.From != "":
		return Concluded{}, domain.Invalid("only a promote stages over latest or tested", domain.FieldDetail("from", "forbidden", "a promote's"))
	}
	note := strings.TrimSpace(b.Note)
	if len(note) > MaxNoteBytes {
		return Concluded{}, domain.Invalid("the note is too large", domain.FieldDetail("note", "too_large", fmt.Sprintf("at most %d bytes", MaxNoteBytes)))
	}
	e, err := m.d.Store.GetExperiment(ctx, app, id)
	if err != nil {
		return Concluded{}, err
	}
	if err := open(&e); err != nil {
		return Concluded{}, err
	}
	now := m.d.Clock.Now().UTC()
	if b.Abandon {
		e, err := m.update(ctx, app, id, func(e *Experiment) error {
			if err := open(e); err != nil {
				return err
			}
			for i := range e.Candidates {
				if c := &e.Candidates[i]; c.Status != CandidateDropped {
					c.Status, c.DroppedAt = CandidateDropped, &now
				}
			}
			e.Status, e.Conclusion = ExperimentConcluded, &Conclusion{Outcome: OutcomeAbandoned, Note: note, At: now, By: by}
			return nil
		})
		return Concluded{Experiment: e}, err
	}
	c, ok := e.Candidate(b.Promote)
	switch {
	case !ok:
		return Concluded{}, CandidateNotFound(id, b.Promote)
	case c.Status != CandidateRun:
		return Concluded{}, domain.Conflict(CodeCandidateStatus, "candidate "+c.Name+" is "+string(c.Status)+": a candidate is promoted once a run has tried it, and while it is not dropped").WithRetryable(false)
	}
	p, err := m.promote(ctx, e, c, b.From, note, by)
	if err != nil {
		return Concluded{}, err
	}
	e, err = m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		for i := range e.Candidates {
			if cc := &e.Candidates[i]; cc.Name == c.Name {
				cc.Status, cc.Promoted, cc.Promoting = CandidatePromoted, &Promotion{At: now, By: by, From: p.from}, nil
			}
		}
		e.Status, e.Conclusion = ExperimentConcluded, &Conclusion{Outcome: OutcomePromoted, Candidate: c.Name, Note: note, At: now, By: by}
		return nil
	})
	if err != nil {
		return Concluded{}, err
	}
	return Concluded{Experiment: e, Draft: p.res.Draft, BaseDiff: p.diff, Warnings: p.warnings}, nil
}
