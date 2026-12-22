package quality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// The run (docs/2026-11-08-design-eval-v2.md §3 "Run", §4): one execution of an
// owner's cases under arms, always an owner's: an experiment's cases under
// its base and the candidates it names, or a benchmark's under revisions,
// the new against the one serving. Planned → running → done | failed | cancelled. Starting a run
// pins what it is measured with (every arm's prompt pointers resolved once,
// Run.Resolutions; the latest version of every eval of the app, Run.Evals)
// and hands it to a goroutine of the module's (Run, the node's service,
// owns them all): its cells, cases × arms, run up to the policy's
// parallelism, a case's baseline arm first so its other cells compare with
// it. Each cell is a replay, a session of kind replay: started (an import
// of the case's prefix, a fork of a probe's live session, a fresh open) on
// the arm's revision with its overlay, the case's intercepts, seed and
// scenario, fed, waited on until its until, terminated, read, graded by
// every pinned eval whose matcher fires on it past its point (the cell is
// the replay's grades), compared with the baseline's, archived, and once
// every cell of its case is in purged (unless the policy keeps it). A
// cell's replay is written running as soon as its session stands, so a
// node that stops mid-run resumes it when it boots again (the runs it was
// running, by its node id); the run is done when every cell is in, its
// summary written as the cells come in. A cell that cannot start is a
// failed replay, not a failed run, unless the policy fails fast; a
// cancelled run is cancelled at once, and its replays terminated and
// purged.

// RunStatus is where a run is in its lifecycle.
type RunStatus string

// The run's statuses.
const (
	RunPlanned   RunStatus = "planned"
	RunRunning   RunStatus = "running"
	RunDone      RunStatus = "done"
	RunFailed    RunStatus = "failed"
	RunCancelled RunStatus = "cancelled"
)

// Final says the run is over.
func (s RunStatus) Final() bool { return s == RunDone || s == RunFailed || s == RunCancelled }

// moves is the lifecycle: from a status, the statuses a run may move to (a
// move to the same status is no move, and always allowed). A function, so
// the package holds no table anyone could write.
func moves(from RunStatus) []RunStatus {
	switch from {
	case RunPlanned:
		return []RunStatus{RunRunning, RunFailed, RunCancelled}
	case RunRunning:
		return []RunStatus{RunDone, RunFailed, RunCancelled}
	}
	return nil
}

// CodeRunStatus refuses a run's move its lifecycle does not have, or one
// from a status the caller did not expect (RunUpdate.From).
const CodeRunStatus = "conflict.quality_run_status"

// CheckMove says whether a run may move from one status to another.
func CheckMove(from, to RunStatus) error {
	if from == to {
		return nil
	}
	for _, s := range moves(from) {
		if s == to {
			return nil
		}
	}
	return domain.Conflict(CodeRunStatus, fmt.Sprintf("a run does not move from %s to %s", from, to))
}

// Arm is one of a run's arms: its name (an experiment's BaseArm or a
// candidate's, cN; a benchmark's r<revision>; a probe's ProbeArm), the
// revision it runs and the overlay over it (a candidate's; none for a
// base or a revision).
type Arm struct {
	Name      string         `json:"name"`
	Revision  int            `json:"revision"`
	Candidate string         `json:"candidate,omitempty"`
	Overlay   domain.Overlay `json:"overlay,omitempty"`
}

// Run is one execution of an owner's cases under arms (the first the
// baseline), one row for every owner (docs/2026-11-08-design-eval-v2.md §3 "Run"):
// its owner (a probe, an experiment or a benchmark, with the owner's id;
// Holdout: an experiment's holdout run, its held-out cases); the cases as
// run (the owner's, listed when the run is made); the arms (an
// experiment's: its base and the candidates it names; a benchmark's:
// revisions, never candidates; a probe's: its change, and the base when
// asked); a replay per case × arm, grades per replay; the policy; the
// tuner's space; what it was measured with (Evals: the version of every
// eval that graded it; the prompt pointers each arm resolved to); the
// objective it ranks its arms by (an experiment's); its status and
// summary. A probe's run is owned by the probe, its id the run's own
// (Probe: its point, inline).
type Run struct {
	ID      string   `json:"id"`
	App     string   `json:"app"`
	Label   string   `json:"label,omitempty"`
	Owner   RunOwner `json:"owner"`
	Holdout bool     `json:"holdout,omitempty"`
	Cases   []string `json:"cases"`
	Arms    []Arm    `json:"arms"`
	Policy  Policy   `json:"policy"`
	// Space is the keys the tuner may patch (docs/2026-10-23-design-overlay.md §3.5,
	// §3.6): each a key or a key prefix under domain.OverlayPrefixes.
	// Stored and read; the tuner is what consumes it.
	Space []string `json:"space,omitempty"`
	// Objective is what the summary ranks the arms by (an experiment's
	// run): nil ranks none.
	Objective *Objective `json:"objective,omitempty"`
	// Evals is the version of every eval of the app when the run started,
	// by name: each replay is graded by them, so two runs measured with
	// different rulers say so.
	Evals map[string]int `json:"evals,omitempty"`
	// Resolutions is what each arm's prompt pointers resolved to when the
	// run started (docs/2026-10-23-design-overlay.md §3.3), keyed
	// "<arm>.prompt.<id>", each a domain.PinnedPrompt: every replay pins it.
	Resolutions map[string]json.RawMessage `json:"resolutions,omitempty"`
	Status      RunStatus                  `json:"status"`
	Summary     json.RawMessage            `json:"summary,omitempty"`
	Error       string                     `json:"error,omitempty"`
	CreatedAt   time.Time                  `json:"created_at"`
	CreatedBy   string                     `json:"created_by,omitempty"`
	StartedAt   *time.Time                 `json:"started_at,omitempty"`
	DoneAt      *time.Time                 `json:"done_at,omitempty"`
	// StartedBy is who started it; Node the node that runs it (the one
	// that resumes it when it boots again).
	StartedBy string `json:"started_by,omitempty"`
	Node      string `json:"node,omitempty"`
	// Probe is a probe's point (its one case, inline); nil for every other
	// run.
	Probe *Probe `json:"probe,omitempty"`
}

// RunOwner is what owns a run: its kind and the owner's id (a probe's is
// its run's).
type RunOwner struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// The kinds of a run's owner.
const (
	OwnerProbe      = "probe"
	OwnerExperiment = "experiment"
	OwnerBenchmark  = "benchmark"
)

// OfExperiment is an experiment's ownership of a run.
func OfExperiment(id string) RunOwner { return RunOwner{Kind: OwnerExperiment, ID: id} }

// OfBenchmark is a benchmark's ownership of a run.
func OfBenchmark(name string) RunOwner { return RunOwner{Kind: OwnerBenchmark, ID: name} }

// Experiment is the id of the run's experiment ("" when another owns it).
func (r Run) Experiment() string {
	if r.Owner.Kind == OwnerExperiment {
		return r.Owner.ID
	}
	return ""
}

// Benchmark is the name of the run's benchmark ("" when another owns it).
func (r Run) Benchmark() string {
	if r.Owner.Kind == OwnerBenchmark {
		return r.Owner.ID
	}
	return ""
}

// Probe is a probe's point, inline on its run (never in the app's cases):
// the case of the live session forked at a position (no prefix is
// captured; keeping it captures one).
type Probe struct {
	Case Case `json:"case"`
}

// ProbeOrigin is where a probe's case was cut from: the session and its
// origin's app and partition (all "" for a run that is no probe, and for
// a probe of a session outside any partition, which names none). The stores
// keep them in columns, to find a probe by its session or its origin.
func (r Run) ProbeOrigin() Origin {
	if r.Probe == nil {
		return Origin{}
	}
	o := r.Probe.Case.Origin
	return Origin{Session: o.Session, App: o.App, Partition: o.Partition}
}

// Source is the source of the grades the run takes: a probe's, or a
// run's of its kind (an experiment's tuning run, its holdout run, a
// benchmark's run).
func (r Run) Source() GradeSource {
	switch {
	case r.Owner.Kind == OwnerProbe:
		return GradeSource{Kind: SourceProbe, Probe: r.ID}
	case r.Holdout:
		return GradeSource{Kind: SourceRun, Run: r.ID, RunKind: RunHoldout}
	case r.Owner.Kind == OwnerExperiment:
		return GradeSource{Kind: SourceRun, Run: r.ID, RunKind: RunExperiment}
	}
	return GradeSource{Kind: SourceRun, Run: r.ID, RunKind: RunOfBenchmark}
}

// Baseline is the run's baseline arm's name.
func (r Run) Baseline() string {
	if len(r.Arms) == 0 {
		return ""
	}
	return r.Arms[0].Name
}

// ArmOf is the run's arm of name.
func (r Run) ArmOf(name string) (Arm, bool) {
	for _, a := range r.Arms {
		if a.Name == name {
			return a, true
		}
	}
	return Arm{}, false
}

// UTC is the run with its times in UTC.
func (r Run) UTC() Run {
	r.CreatedAt = r.CreatedAt.UTC()
	r.StartedAt, r.DoneAt = utcp(r.StartedAt), utcp(r.DoneAt)
	if r.Probe != nil {
		p := *r.Probe
		p.Case = p.Case.UTC()
		r.Probe = &p
	}
	return r
}

// resolutionsFor is the run's resolutions of arm's prompts, by the pointer
// each resolved (domain.PromptResolutions): what its replays pin.
func (r Run) resolutionsFor(arm string) domain.PromptResolutions {
	var out domain.PromptResolutions
	for _, k := range sortedKeys(r.Resolutions) {
		path, err := domain.SplitKey(k)
		if err != nil || len(path) != 3 || path[0] != arm || path[1] != domain.KeyPrefixPrompt {
			continue
		}
		var pin domain.PinnedPrompt
		if json.Unmarshal(r.Resolutions[k], &pin) != nil || pin.From == "" {
			continue
		}
		if out == nil {
			out = domain.PromptResolutions{}
		}
		out[pin.From] = pin
	}
	return out
}

// Replay is one cell of a run, (Run, Case, Arm): the replay's session
// (""once purged) and its point (the position its grades and its compare
// read from), its grades (the cell: every pinned eval's that fired past
// the point), the compare against the baseline arm's replay, its meter,
// how its until ended (reached, met, closed, none) and why it ended.
type Replay struct {
	Run       string          `json:"run"`
	Case      string          `json:"case"`
	Arm       string          `json:"arm"`
	Session   string          `json:"session,omitempty"`
	Point     int64           `json:"point,omitempty"`
	Grades    []Grade         `json:"grades,omitempty"`
	Compare   json.RawMessage `json:"compare,omitempty"`
	Meter     domain.Meter    `json:"meter,omitempty"`
	Until     string          `json:"until,omitempty"`
	EndReason string          `json:"end_reason,omitempty"`
	At        time.Time       `json:"at"`
	// State is the cell's progress: running while its replay runs (Session
	// and Point name it, Fed counts the given items and the simulated
	// user's messages posted, so a node that boots again resumes it), done
	// once it is graded. Failed says the cell could not start or broke
	// (EndReason the error).
	State  string `json:"state,omitempty"`
	Fed    int    `json:"fed,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	// Simulated is the cell's simulated user (a simulated feed's), written
	// as soon as its session stands.
	Simulated *Simulated `json:"simulated,omitempty"`
	// Repeats are a repeated cell's replays (Policy.Repeat above 1), each
	// written once graded; Repeat is the index of the one in flight, which
	// Session, Point, Fed and Simulated name while it runs. Once every
	// repeat is in, the cell's Grades are all of theirs, Meter their sum
	// with CostSpread beside it, and Session, Point, Compare, Until,
	// EndReason and Simulated the first repeat's. A cell run once has no
	// Repeats.
	Repeat     int         `json:"repeat,omitempty"`
	Repeats    []Repeat    `json:"repeats,omitempty"`
	CostSpread *CostSpread `json:"cost_spread,omitempty"`
	// Transcript is the replay as it was graded (its first repeat's), as a
	// judge reads it (match.Transcript over its ledger, the window from
	// its point to its end marked), at most MaxKeptTranscript bytes: the
	// cell's view shows it once the replay is purged.
	Transcript string `json:"transcript,omitempty"`
	// AdvancedMS is how far its replay advanced the fork's clock, in
	// milliseconds, and Timers how many of the fork's messages that made
	// due (usecase.FeedReplay: the origin's time between its inputs spent
	// on the fork's timers; its first repeat's, as Until).
	AdvancedMS int64 `json:"advanced_ms,omitempty"`
	Timers     int   `json:"timers,omitempty"`
}

// UTC is the replay with its times in UTC.
func (r Replay) UTC() Replay {
	r.At = r.At.UTC()
	r.Grades = utcGrades(r.Grades)
	if r.Repeats != nil {
		r.Repeats = slices.Clone(r.Repeats)
		for i := range r.Repeats {
			r.Repeats[i].Grades = utcGrades(r.Repeats[i].Grades)
		}
	}
	return r
}

func utcGrades(gs []Grade) []Grade {
	if gs == nil {
		return nil
	}
	out := slices.Clone(gs)
	for i := range out {
		out[i] = out[i].UTC()
	}
	return out
}

// Repeat is one replay of a repeated cell: its index and seed (the case's
// seed, 0 when it names none, plus the index), its session (while it runs
// or is kept) and point, its grades, its simulated user, its meter, how
// its until ended and why, and whether it broke.
type Repeat struct {
	Index     int          `json:"index"`
	Seed      int64        `json:"seed"`
	Session   string       `json:"session,omitempty"`
	Point     int64        `json:"point,omitempty"`
	Grades    []Grade      `json:"grades,omitempty"`
	Simulated *Simulated   `json:"simulated,omitempty"`
	Meter     domain.Meter `json:"meter,omitempty"`
	Until     string       `json:"until,omitempty"`
	EndReason string       `json:"end_reason,omitempty"`
	Failed    bool         `json:"failed,omitempty"`
	// AdvancedMS and Timers are its replay's clock advanced and the
	// timers that made due, as the Replay's.
	AdvancedMS int64 `json:"advanced_ms,omitempty"`
	Timers     int   `json:"timers,omitempty"`
}

// CostSpread is the least and the most a cell's replays cost (cost_micros
// of their meters), over its repeats; an arm's over its cells' replays.
type CostSpread struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
}

// A replay's states.
const (
	ReplayRunning = "running"
	ReplayDone    = "done"
)

// The marks on a run's replays (domain.HarnessLabel admits them on a
// replay): the run, the case, the arm, a repeat's index, and a judge's or
// a simulated user's role.
const (
	LabelRun    = "quality.run"
	LabelCase   = "quality.case"
	LabelArm    = "quality.arm"
	LabelRepeat = "quality.repeat"
	LabelRole   = "quality.role"
)

// CodeFeedUnavailable refuses a run of a case whose feed this node cannot
// run: a simulated user on a node without the quality app's user root.
const CodeFeedUnavailable = "unavailable.quality_feed"

// resumeRetry is the wait before a node that could not list its runs at
// boot tries again.
const resumeRetry = 30 * time.Second

// ---- planning and starting --------------------------------------------------------------------

// RunBody is what a run is made with beside its owner and arms: a label,
// the policy and the tuner's space.
type RunBody struct {
	Label  string   `json:"label"`
	Policy Policy   `json:"policy"`
	Space  []string `json:"space"`
}

// details checks the body.
func (b RunBody) details() []domain.Detail {
	var ds []domain.Detail
	if len(b.Label) > MaxNameBytes {
		ds = append(ds, domain.FieldDetail("label", "too_large", fmt.Sprintf("at most %d bytes", MaxNameBytes)))
	}
	ds = append(ds, b.Policy.details()...)
	for i, key := range b.Space {
		if d := spaceDetail(key); d != "" {
			ds = append(ds, domain.FieldDetail("space", "invalid", fmt.Sprintf("space[%d] %q: %s", i, key, d)))
		}
	}
	return ds
}

// plan writes r planned (its id, app, author and time the module's) and
// starts it: its cases each a case of the app (one gone is a cell's
// failure, not the run's), its arms each named once.
func (m *Module) plan(ctx context.Context, app, by string, r Run) (Run, error) {
	if m.d.Host == nil {
		return Run{}, noHost()
	}
	r.App, r.ID, r.CreatedBy = app, m.d.IDs.NewID(), by
	r.CreatedAt = m.d.Clock.Now().UTC()
	r.Status = RunPlanned
	if err := m.runnable(ctx, r); err != nil {
		return Run{}, err
	}
	if err := m.d.Store.CreateRun(ctx, r); err != nil {
		return Run{}, err
	}
	return m.StartRun(ctx, app, r.ID, by)
}

// BenchmarkRunBody is what POST /benchmarks/{name}/runs takes: the
// revisions to run the benchmark against, an arm each (none: the latest's
// alone), beside the run's label, policy and space.
type BenchmarkRunBody struct {
	RunBody
	Revisions []int `json:"revisions"`
}

// MaxBenchmarkArms is the most revisions one benchmark run measures.
const MaxBenchmarkArms = 10

// RunBenchmark runs app's benchmark against revisions: its cases under an
// arm per revision, named r<revision> (never a candidate), the latest's
// alone by default (the run on a new revision: the comparison with the
// serving one is read from the history), several when asked. No ranking.
func (m *Module) RunBenchmark(ctx context.Context, app, by, name string, b BenchmarkRunBody) (Run, error) {
	if m.d.Host == nil {
		return Run{}, noHost()
	}
	bm, err := m.d.Store.GetBenchmark(ctx, app, name)
	if err != nil {
		return Run{}, err
	}
	cases, err := m.d.Store.ListCases(ctx, app, CaseFilter{Benchmark: name})
	if err != nil {
		return Run{}, err
	}
	ds := b.details()
	revs := b.Revisions
	if len(revs) == 0 {
		revs = []int{0}
	}
	if len(revs) > MaxBenchmarkArms {
		ds = append(ds, domain.FieldDetail("revisions", "too_many", fmt.Sprintf("at most %d revisions a run", MaxBenchmarkArms)))
	}
	for i, n := range revs {
		if n < 0 || (n == 0 && len(b.Revisions) > 0) {
			ds = append(ds, domain.FieldDetail(fmt.Sprintf("revisions[%d]", i), "range.min", "a revision is 1 or more"))
		}
	}
	if len(cases) == 0 {
		ds = append(ds, domain.FieldDetail("benchmark", "empty", "benchmark "+name+" has no case"))
	}
	if len(ds) > 0 {
		return Run{}, domain.Invalid("the run is malformed", ds...)
	}
	arms := []Arm{}
	for i, n := range revs {
		rev, err := m.revision(ctx, app, n, fmt.Sprintf("revisions[%d]", i))
		if err != nil {
			return Run{}, err
		}
		a := Arm{Name: "r" + strconv.Itoa(rev), Revision: rev}
		if slices.ContainsFunc(arms, func(b Arm) bool { return b.Revision == rev }) {
			return Run{}, domain.Invalid("the run is malformed", domain.FieldDetail(fmt.Sprintf("revisions[%d]", i), "duplicate", "revision "+strconv.Itoa(rev)+" is named twice"))
		}
		arms = append(arms, a)
	}
	return m.plan(ctx, app, by, Run{Label: b.Label, Owner: OfBenchmark(bm.Name), Cases: caseIDs(cases), Arms: arms, Policy: b.Policy, Space: b.Space})
}

func caseIDs(cs []Case) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// split is an experiment's cases' ids, the held-out ones (holdout) or the
// tuning ones, oldest first.
func split(cs []Case, holdout bool) []string {
	out := []string{}
	for _, c := range cs {
		if c.Holdout == holdout {
			out = append(out, c.ID)
		}
	}
	return out
}

// revision is revision n of app (0: the latest's), checked to exist.
func (m *Module) revision(ctx context.Context, app string, n int, field string) (int, error) {
	rev, err := m.d.Host.Revision(ctx, app, Base{Revision: n})
	if domain.HasCode(err, "not_found") {
		return 0, domain.Invalid("no such revision", domain.FieldDetail(field, "unknown", errText(err)))
	}
	return rev, err
}

// ExperimentRunBody is what POST /experiments/{id}/runs takes: the
// candidates to run beside the base (none: every one not dropped), beside
// the run's label, policy and space.
type ExperimentRunBody struct {
	RunBody
	Candidates []string `json:"candidates"`
}

// RunExperiment runs app's experiment: its tuning cases (the
// holdout is its holdout run's) under its base and the candidates named (none:
// every one proposed or run), ranked by its objective. The experiment moves
// to testing and each candidate run to run.
func (m *Module) RunExperiment(ctx context.Context, app, by, id string, b ExperimentRunBody) (Run, error) {
	e, cs, arms, err := m.experimentArms(ctx, app, id, b.Candidates, func(c Candidate) bool {
		return c.Status == CandidateProposed || c.Status == CandidateRun
	})
	if err != nil {
		return Run{}, err
	}
	ds := b.details()
	if len(arms) < 2 {
		ds = append(ds, domain.FieldDetail("candidates", "empty", "the experiment has no candidate to run beside its base: propose one"))
	}
	cases := split(cs, false)
	if len(cases) == 0 {
		ds = append(ds, domain.FieldDetail("cases", "empty", "the experiment has no case to tune on: keep cases into it (its held-out cases are the holdout run's)"))
	}
	if len(ds) > 0 {
		return Run{}, domain.Invalid("the run is malformed", ds...)
	}
	r, err := m.plan(ctx, app, by, Run{Label: b.Label, Owner: OfExperiment(e.ID), Cases: cases, Arms: arms, Policy: b.Policy, Space: b.Space,
		Objective: objectiveOf(e)})
	if err != nil {
		return Run{}, err
	}
	return r, m.markRun(ctx, app, id, r.ID, candidateNames(arms))
}

// HoldoutBody is what POST /experiments/{id}/holdout takes: the candidates
// whose holdout to grade (none: every one run, not dropped, whose holdout
// no holdout run has graded yet), beside the run's label and policy.
type HoldoutBody struct {
	Label      string   `json:"label"`
	Policy     Policy   `json:"policy"`
	Candidates []string `json:"candidates"`
}

// Holdout grades app's experiment's holdout (docs/2026-11-08-design-eval-v2.md §4,
// the brief's verdict): a run flagged holdout of the experiment's held-out
// cases under the base and the candidates, each candidate's holdout graded
// once (CodeHoldoutGiven when none is left), reported apart from the
// tuning cases.
func (m *Module) Holdout(ctx context.Context, app, by, id string, b HoldoutBody) (Run, error) {
	given, err := m.holdouts(ctx, app, id)
	if err != nil {
		return Run{}, err
	}
	for _, name := range b.Candidates {
		if given[name] {
			return Run{}, domain.Conflict(CodeHoldoutGiven, "candidate "+name+"'s holdout was graded already: the holdout is graded once").WithRetryable(false)
		}
	}
	e, cs, arms, err := m.experimentArms(ctx, app, id, b.Candidates, func(c Candidate) bool { return c.Status == CandidateRun && !given[c.Name] })
	if err != nil {
		return Run{}, err
	}
	ds := RunBody{Label: b.Label, Policy: b.Policy}.details()
	cases := split(cs, true)
	if len(cases) == 0 {
		ds = append(ds, domain.FieldDetail("cases", "empty", "the experiment holds no case out: hold one out, or keep cases under a holdout share"))
	}
	if len(ds) > 0 {
		return Run{}, domain.Invalid("the holdout run is malformed", ds...)
	}
	if len(arms) < 2 {
		return Run{}, domain.Conflict(CodeHoldoutGiven, "no candidate of experiment "+id+" is left whose holdout is ungraded: a candidate's holdout is graded once, after a run has tried it").WithRetryable(false)
	}
	for _, a := range arms[1:] {
		if c, _ := e.Candidate(a.Candidate); c.Status != CandidateRun {
			return Run{}, domain.Conflict(CodeCandidateStatus, "candidate "+c.Name+" is "+string(c.Status)+": a holdout run grades a candidate a run has tried").WithRetryable(false)
		}
	}
	r, err := m.plan(ctx, app, by, Run{Label: b.Label, Owner: OfExperiment(e.ID), Holdout: true, Cases: cases, Arms: arms, Policy: b.Policy,
		Objective: objectiveOf(e)})
	if err != nil {
		return Run{}, err
	}
	return r, m.markRun(ctx, app, id, r.ID, candidateNames(arms))
}

// holdouts is the candidates of app's experiment whose holdout a holdout
// run has graded (one of it that did not fail or was cancelled).
func (m *Module) holdouts(ctx context.Context, app, id string) (map[string]bool, error) {
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{Owner: OfExperiment(id)})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range runs {
		if !r.Holdout || r.Status == RunFailed || r.Status == RunCancelled {
			continue
		}
		for _, a := range r.Arms {
			if a.Candidate != "" {
				out[a.Candidate] = true
			}
		}
	}
	return out, nil
}

// experimentArms is app's experiment (open), its cases, and the arms a run
// of it runs: the base, then the candidates named (each one of the
// experiment's, once, not dropped or promoted) or, when none is, every
// candidate keep holds of.
func (m *Module) experimentArms(ctx context.Context, app, id string, names []string, keep func(Candidate) bool) (Experiment, []Case, []Arm, error) {
	if m.d.Host == nil {
		return Experiment{}, nil, nil, noHost()
	}
	e, err := m.d.Store.GetExperiment(ctx, app, id)
	if err != nil {
		return Experiment{}, nil, nil, err
	}
	if err := open(&e); err != nil {
		return Experiment{}, nil, nil, err
	}
	cs, err := m.d.Store.ListCases(ctx, app, CaseFilter{Experiment: e.ID})
	if err != nil {
		return Experiment{}, nil, nil, err
	}
	arms := []Arm{{Name: BaseArm, Revision: e.Base}}
	var ds []domain.Detail
	seen := map[string]bool{}
	for i, name := range names {
		c, ok := e.Candidate(name)
		switch {
		case !ok:
			ds = append(ds, domain.FieldDetail(fmt.Sprintf("candidates[%d]", i), "unknown", "experiment "+id+" has no candidate "+name))
		case seen[name]:
			ds = append(ds, domain.FieldDetail(fmt.Sprintf("candidates[%d]", i), "duplicate", "candidate "+name+" is named already"))
		case c.Status == CandidateDropped || c.Status == CandidatePromoted:
			ds = append(ds, domain.FieldDetail(fmt.Sprintf("candidates[%d]", i), string(c.Status), "candidate "+name+" is "+string(c.Status)+": propose a new one"))
		default:
			arms = append(arms, Arm{Name: c.Name, Candidate: c.Name, Revision: e.Base, Overlay: c.Overlay})
		}
		seen[name] = true
	}
	if len(ds) > 0 {
		return Experiment{}, nil, nil, domain.Invalid("the run names candidates it cannot run", ds...)
	}
	if len(names) == 0 {
		for _, c := range e.Candidates {
			if keep(c) {
				arms = append(arms, Arm{Name: c.Name, Candidate: c.Name, Revision: e.Base, Overlay: c.Overlay})
			}
		}
	}
	return e, cs, arms, nil
}

func candidateNames(arms []Arm) []string {
	var out []string
	for _, a := range arms {
		if a.Candidate != "" {
			out = append(out, a.Candidate)
		}
	}
	return out
}

// objectiveOf is what an experiment's runs rank their arms by: its
// objective, else its evals weighed alike, else every eval that graded the
// run weighed alike (an objective of no terms).
func objectiveOf(e Experiment) *Objective {
	if e.Objective != nil {
		o := *e.Objective
		return &o
	}
	o := &Objective{}
	for _, name := range e.Evals {
		o.Evals = append(o.Evals, ObjectiveTerm{Eval: name, Weight: 1})
	}
	return o
}

// StartRun moves a planned run of app to running and runs it on this node:
// every arm's prompt pointers resolved once, the latest version of every
// eval of the app pinned. unavailable.quality_run on a node without a
// host; CodeRunStatus for a run not planned; CodeFeedUnavailable for a
// case whose feed this node cannot run.
func (m *Module) StartRun(ctx context.Context, app, id, by string) (Run, error) {
	r, err := m.d.Store.GetRun(ctx, app, id)
	if err != nil {
		return Run{}, err
	}
	if m.d.Host == nil {
		return Run{}, noHost()
	}
	if err := m.runnable(ctx, r); err != nil {
		return Run{}, err
	}
	resolutions, err := m.resolve(ctx, r)
	if err != nil {
		return Run{}, err
	}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return Run{}, err
	}
	pinned := map[string]int{}
	for _, e := range evals {
		pinned[e.Name] = e.Version
	}
	now, node := m.d.Clock.Now().UTC(), m.d.Node
	r, err = m.d.Store.UpdateRun(ctx, app, id, RunUpdate{From: []RunStatus{RunPlanned}, Status: RunRunning, StartedAt: &now, StartedBy: &by, Node: &node,
		Resolutions: resolutions, Evals: pinned})
	if err != nil {
		return Run{}, err
	}
	m.launch(ctx, r)
	return r, nil
}

// resolve is the run's resolution at its start (Run.Resolutions,
// docs/2026-10-23-design-overlay.md §3.3): each arm's revision's document with its
// overlay over it, every prompt pointer resolved once (Host.Resolve),
// keyed ResolutionKey; an empty map when nothing points. An arm whose
// document does not resolve (an overlay that does not fit, a pointer that
// does not resolve) gets none: its cells fail at their own creation with
// that error, as any cell's does.
func (m *Module) resolve(ctx context.Context, r Run) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for _, a := range r.Arms {
		pins, err := m.d.Host.Resolve(ctx, r.App, Base{Revision: a.Revision}, a.Overlay)
		if err != nil {
			m.d.Logger.WarnContext(ctx, "quality: an arm's pointers were not resolved at the run's start", "run", r.ID, "arm", a.Name, "err", err)
			continue
		}
		for _, prompt := range sortedKeys(pins) {
			out[ResolutionKey(a.Name, prompt)] = mustJSON(pins[prompt])
		}
	}
	return out, nil
}

// runnable refuses a run of a case whose feed this node cannot run: a
// simulated user without the quality app's user (userReady).
func (m *Module) runnable(ctx context.Context, r Run) error {
	for _, id := range r.Cases {
		c, ok, err := m.caseOf(ctx, r, id)
		if err != nil {
			return err
		}
		if ok && c.Feed.Kind == FeedSimulated {
			if err := m.userReady(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- reading and ending runs ------------------------------------------------------------------

// GetRun is one run of app.
func (m *Module) GetRun(ctx context.Context, app, id string) (Run, error) {
	return m.d.Store.GetRun(ctx, app, id)
}

// ListRuns is app's runs, newest first.
func (m *Module) ListRuns(ctx context.Context, app string, f RunFilter) ([]Run, error) {
	return m.d.Store.ListRuns(ctx, app, f)
}

// Replays is a run of app's replays, by case then arm.
func (m *Module) Replays(ctx context.Context, app, run string) ([]Replay, error) {
	if _, err := m.d.Store.GetRun(ctx, app, run); err != nil {
		return nil, err
	}
	return m.d.Store.ListReplays(ctx, run)
}

// Replay is one cell's replay of a run of app.
func (m *Module) Replay(ctx context.Context, app, run, caseID, arm string) (Replay, error) {
	if _, err := m.d.Store.GetRun(ctx, app, run); err != nil {
		return Replay{}, err
	}
	return m.d.Store.GetReplay(ctx, run, caseID, arm)
}

// CancelRun cancels a planned or running run of app and lets its replays
// go: terminated and purged (their records stay). Its summary keeps the
// cells graded before the cancel.
func (m *Module) CancelRun(ctx context.Context, app, id string) (Run, error) {
	msg, now := EndCancelled, m.d.Clock.Now().UTC()
	r, err := m.d.Store.UpdateRun(ctx, app, id, RunUpdate{From: []RunStatus{RunPlanned, RunRunning}, Status: RunCancelled, Error: &msg, DoneAt: &now})
	if err != nil {
		return Run{}, err
	}
	m.mu.Lock()
	x := m.active[id]
	m.mu.Unlock()
	if x != nil {
		x.stop(EndCancelled)
		return r, nil
	}
	if m.d.Host != nil {
		// a run not executing here (planned, waiting, another node's): its
		// replays are let go by a goroutine of this node's
		m.launch(ctx, r)
	}
	return r, nil
}

// DropRun lets an ended run's kept replays go (terminated if they still
// run, purged): its records stay, each with no session. CodeRunStatus for
// a run not over (cancel it first).
func (m *Module) DropRun(ctx context.Context, app, id string) error {
	r, err := m.d.Store.GetRun(ctx, app, id)
	if err != nil {
		return err
	}
	if !r.Status.Final() {
		return domain.Conflict(CodeRunStatus, "run "+id+" is "+string(r.Status)+": a run's replays are dropped once it is over (cancel it first)").WithRetryable(false)
	}
	if m.d.Host == nil {
		return noHost()
	}
	return m.letGo(ctx, r)
}

// letGo terminates and purges every replay a record of r still names, its
// cell's, its repeats' and its users', and marks a record left running as
// cancelled.
func (m *Module) letGo(ctx context.Context, r Run) error {
	replays, err := m.d.Store.ListReplays(ctx, r.ID)
	if err != nil {
		return err
	}
	var errs []error
	for _, res := range replays {
		changed := false
		res.Repeats = slices.Clone(res.Repeats)
		for i := range res.Repeats {
			rp := &res.Repeats[i]
			for _, session := range []*string{&rp.Session, simSession(rp.Simulated)} {
				if session == nil || *session == "" || *session == res.Session {
					continue
				}
				if err := m.release(ctx, *session); err != nil {
					errs = append(errs, err)
					m.d.Logger.WarnContext(ctx, "quality: a repeat's replay was not let go", "run", r.ID, "session", *session, "err", err)
					continue
				}
				*session, changed = "", true
			}
		}
		if sim := res.Simulated; sim != nil && sim.Session != "" {
			if err := m.release(ctx, sim.Session); err != nil {
				errs = append(errs, err)
				m.d.Logger.WarnContext(ctx, "quality: a simulated user's replay was not let go", "run", r.ID, "session", sim.Session, "err", err)
			} else {
				cp := *sim
				cp.Session, changed = "", true
				if cp.Outcome == "" {
					cp.Outcome, cp.Reason = OutcomeError, EndCancelled
				}
				res.Simulated = &cp
			}
		}
		if res.Session != "" {
			if err := m.release(ctx, res.Session); err != nil {
				errs = append(errs, err)
				m.d.Logger.WarnContext(ctx, "quality: a replay was not let go", "run", r.ID, "session", res.Session, "err", err)
			} else {
				for i := range res.Repeats {
					if res.Repeats[i].Session == res.Session {
						res.Repeats[i].Session = "" // the first repeat's, the cell's own
					}
				}
				res.Session, changed = "", true
			}
		}
		if res.Session == "" && res.State == ReplayRunning {
			// cancelled with its replay let go, or between two repeats
			if len(res.Repeats) > 0 {
				aggregate(&res)
				res.Session = ""
			}
			res.State, res.Failed, res.EndReason, res.At, changed = ReplayDone, true, EndCancelled, m.d.Clock.Now().UTC(), true
		}
		if !changed {
			continue
		}
		if err := m.d.Store.PutReplay(ctx, res); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// cancelLeft writes a cancelled run's cells that have no replay yet (never
// started) as failed "cancelled", so every cell says how it ended; a
// cell's running replay is letGo's to mark. The summary counts none of
// them (it is the cells graded before the cancel).
func (m *Module) cancelLeft(ctx context.Context, r Run) {
	replays, err := m.d.Store.ListReplays(ctx, r.ID)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "quality: a cancelled run's cells were not marked", "run", r.ID, "err", err)
		return
	}
	have := map[string]bool{}
	for _, res := range replays {
		have[cellKey(res.Case, res.Arm)] = true
	}
	now := m.d.Clock.Now().UTC()
	for _, c := range r.Cases {
		for _, a := range r.Arms {
			if have[cellKey(c, a.Name)] {
				continue
			}
			res := Replay{Run: r.ID, Case: c, Arm: a.Name, State: ReplayDone, Failed: true, EndReason: EndCancelled, At: now}
			if err := m.d.Store.PutReplay(ctx, res); err != nil {
				m.d.Logger.WarnContext(ctx, "quality: a cancelled run's cell was not marked", "run", r.ID, "case", c, "arm", a.Name, "err", err)
			}
		}
	}
}

// simSession is a simulated user's session field, nil for none.
func simSession(s *Simulated) *string {
	if s == nil {
		return nil
	}
	return &s.Session
}

// release terminates a replay if it runs, waits for it to close, and
// purges it; a replay already gone is released.
func (m *Module) release(ctx context.Context, session string) error {
	h := m.d.Host
	rd, err := h.Snapshot(ctx, session)
	if domain.HasCode(err, "not_found") {
		return nil
	}
	if err != nil {
		return err
	}
	if !rd.Closed() {
		if err := h.Terminate(ctx, session); err != nil && !domain.HasCode(err, "not_found") {
			return err
		}
		if _, err := h.Wait(ctx, session, Reading.Closed); err != nil && !domain.HasCode(err, "not_found") {
			return err
		}
	}
	if err := h.Purge(ctx, session); err != nil && !domain.HasCode(err, "not_found") {
		return err
	}
	return nil
}

// ---- executing a run --------------------------------------------------------------------------

// execution is one run executing on this node.
type execution struct {
	run    Run
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	reason string // why it was stopped: EndCancelled, or a fail-fast cell's error
}

// stop ends the execution for reason (the first reason wins).
func (x *execution) stop(reason string) {
	x.mu.Lock()
	if x.reason == "" {
		x.reason = reason
	}
	x.mu.Unlock()
	x.cancel()
}

func (x *execution) stopped() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.reason
}

// Run is the module's service: it runs the runs started on this node (the
// ones started before it, then each as it is started) and resumes the runs
// this node was running when it stopped, until ctx ends; then it waits for
// them to stop (each is left running, resumed when the node boots again).
func (m *Module) Run(ctx context.Context) {
	m.mu.Lock()
	m.base = ctx
	pending := m.pending
	m.pending = nil
	for _, r := range pending {
		m.spawnLocked(r)
	}
	m.mu.Unlock()
	if m.d.Host != nil {
		m.resume(ctx)
	}
	m.readyOnce.Do(func() { close(m.ready) })
	<-ctx.Done()
	m.wg.Wait()
	m.mu.Lock()
	m.base = nil
	m.mu.Unlock()
}

// Ready is closed once Run has launched the runs this node was running
// when it stopped (or its context ended first).
func (m *Module) Ready() <-chan struct{} { return m.ready }

// resume launches the runs this node was running, trying again after
// resumeRetry while the listing fails.
func (m *Module) resume(ctx context.Context) {
	for ctx.Err() == nil {
		err := m.resumeOnce(ctx)
		if err == nil {
			return
		}
		m.d.Logger.WarnContext(ctx, "quality: the runs to resume could not be listed", "err", err)
		select {
		case <-ctx.Done():
		case <-m.d.Tick(resumeRetry):
		}
	}
}

func (m *Module) resumeOnce(ctx context.Context) error {
	apps, err := m.d.Host.Apps(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{Status: RunRunning})
		if err != nil {
			return err
		}
		for _, r := range runs {
			if r.Node == m.d.Node {
				m.d.Logger.InfoContext(ctx, "quality: resuming a run", "app", app, "run", r.ID)
				m.launch(ctx, r)
			}
		}
	}
	return nil
}

// launch hands r to a goroutine of its own, or to Run when it has not
// started yet; nothing when r runs here already, or when r is a copy read
// running (a start's, a boot's listing) of a run that has ended since: an
// execution here may have finished it between the read and the launch,
// and a second one would take the run's end for a cancel from another
// node and let its kept replays go. A run handed over cancelled (a
// cancel's) is launched to let its replays go.
func (m *Module) launch(ctx context.Context, r Run) {
	for {
		m.mu.Lock()
		if _, ok := m.active[r.ID]; ok {
			m.mu.Unlock()
			return
		}
		gen := m.spawned
		m.mu.Unlock()
		if !r.Status.Final() {
			// an execution that ended before the check above wrote its end
			// before it left active, so this read sees it
			fresh, err := m.d.Store.GetRun(ctx, r.App, r.ID)
			switch {
			case err != nil:
				m.d.Logger.WarnContext(ctx, "quality: a run was not read again before its launch", "run", r.ID, "err", err)
			case fresh.Status.Final():
				return
			default:
				r = fresh
			}
		}
		m.mu.Lock()
		if m.spawned != gen {
			// an execution started meanwhile, and may have ended: read again
			m.mu.Unlock()
			continue
		}
		m.launchLocked(r)
		m.mu.Unlock()
		return
	}
}

func (m *Module) launchLocked(r Run) {
	m.settledLocked(r.ID)
	if m.base == nil {
		for _, p := range m.pending {
			if p.ID == r.ID {
				return
			}
		}
		m.pending = append(m.pending, r)
		return
	}
	m.spawnLocked(r)
}

func (m *Module) settledLocked(id string) chan struct{} {
	ch, ok := m.settled[id]
	if !ok {
		ch = make(chan struct{})
		m.settled[id] = ch
	}
	return ch
}

func (m *Module) spawnLocked(r Run) {
	ctx, cancel := context.WithCancel(m.base)
	x := &execution{run: r, cancel: cancel, done: m.settledLocked(r.ID)}
	m.active[r.ID] = x
	m.spawned++
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		m.execute(ctx, x)
		m.mu.Lock()
		delete(m.active, r.ID)
		ch := m.settled[r.ID]
		delete(m.settled, r.ID)
		m.mu.Unlock()
		if ch != nil {
			close(ch)
		}
	}()
}

// Settled is closed once the run's goroutine on this node has stopped: the
// run is over (done, failed, cancelled, its replays let go) or the node is
// stopping. Closed at once for a run not executing here.
func (m *Module) Settled(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch, ok := m.settled[id]; ok {
		return ch
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

// runState is what a run's cells share: the cases resolved, the evals
// pinned, the replays so far, the bounds.
type runState struct {
	x     *execution
	run   Run
	cases map[string]*Case
	evals []Eval
	cells chan struct{}

	mu      sync.Mutex
	replays map[string]Replay
	// wmu orders the writes of replays, so the store holds the last one
	// remembered
	wmu sync.Mutex
}

func cellKey(caseID, arm string) string { return caseID + "/" + arm }

func (s *runState) replay(caseID, arm string) (Replay, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.replays[cellKey(caseID, arm)]
	return r, ok
}

// cellOut is a cell as its case's other cells see it: its replay record
// and its session (the baseline's, for a compare).
type cellOut struct {
	res     Replay
	started Started
	stopped bool // the run stopped before the cell was graded
}

// execute runs x's run to its end on this node.
func (m *Module) execute(ctx context.Context, x *execution) {
	r := x.run
	base := context.WithoutCancel(ctx)
	if r.Status == RunCancelled {
		// cancelled while not executing here: let its replays go
		if err := m.letGo(base, r); err != nil {
			m.d.Logger.WarnContext(ctx, "quality: a cancelled run's replays were not all let go", "run", r.ID, "err", err)
		}
		m.cancelLeft(base, r)
		return
	}
	st, err := m.prepare(ctx, x)
	if err != nil {
		if ctx.Err() == nil {
			m.finish(base, x, nil, "the run could not be read: "+errText(err))
		}
		return
	}
	parallel := r.Policy.Parallel
	if parallel <= 0 {
		parallel = DefaultParallel
	}
	st.cells = make(chan struct{}, parallel)
	cases := make(chan struct{}, parallel)
	var wg sync.WaitGroup
loop:
	for _, id := range r.Cases {
		select {
		case cases <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer func() { <-cases }()
			m.runCase(ctx, st, id)
		}(id)
	}
	wg.Wait()
	reason := x.stopped()
	switch {
	case reason == "" && ctx.Err() != nil:
		// the node is stopping: the run stays running, resumed when it boots
		return
	case reason != "":
		if err := m.letGo(base, r); err != nil {
			m.d.Logger.WarnContext(ctx, "quality: a stopped run's replays were not all let go", "run", r.ID, "err", err)
		}
		if reason != EndCancelled {
			m.finish(base, x, st, reason)
		} else {
			m.cancelLeft(base, r)
			m.progress(base, st)
		}
		return
	}
	m.finish(base, x, st, "")
}

// finish writes the run's end: done with its summary, or failed with why.
func (m *Module) finish(ctx context.Context, x *execution, st *runState, failure string) {
	r := x.run
	u := RunUpdate{From: []RunStatus{RunRunning}, Status: RunDone}
	if st != nil {
		u.Summary = m.summaryOf(st)
	}
	if failure != "" {
		u.Status, u.Error = RunFailed, &failure
	}
	now := m.d.Clock.Now().UTC()
	u.DoneAt = &now
	if _, err := m.d.Store.UpdateRun(ctx, r.App, r.ID, u); err != nil {
		if domain.HasCode(err, CodeRunStatus) {
			// cancelled meanwhile (from another node): its replays go
			if err := m.letGo(ctx, r); err != nil {
				m.d.Logger.WarnContext(ctx, "quality: a cancelled run's replays were not all let go", "run", r.ID, "err", err)
			}
			return
		}
		m.d.Logger.WarnContext(ctx, "quality: the run's end was not written (it is resumed when the node boots)", "run", r.ID, "err", err)
	}
}

// progress writes the summary of the cells graded so far on a running
// run, or on one cancelled while its cells ran: a cancelled run keeps the
// summary of the cells it graded, a cell left running counted in no total.
func (m *Module) progress(ctx context.Context, st *runState) {
	if _, err := m.d.Store.UpdateRun(ctx, st.run.App, st.run.ID, RunUpdate{From: []RunStatus{RunRunning, RunCancelled}, Summary: m.summaryOf(st)}); err != nil && !domain.HasCode(err, CodeRunStatus) {
		m.d.Logger.WarnContext(ctx, "quality: the run's progress was not written", "run", st.run.ID, "err", err)
	}
}

// prepare resolves the run's cases (a probe's inline; one missing is a
// cell's failure, not the run's) and its pinned evals (one gone since the
// start grades nothing), and reads its replays so far.
func (m *Module) prepare(ctx context.Context, x *execution) (*runState, error) {
	r := x.run
	st := &runState{x: x, run: r, cases: map[string]*Case{}, replays: map[string]Replay{}}
	for _, id := range r.Cases {
		c, ok, err := m.caseOf(ctx, r, id)
		if err != nil {
			return nil, err
		}
		if ok {
			st.cases[id] = &c
		}
	}
	for _, name := range sortedKeys(r.Evals) {
		e, err := m.d.Store.GetEval(ctx, r.App, name, r.Evals[name])
		if domain.HasCode(err, CodeEvalNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		st.evals = append(st.evals, e)
	}
	replays, err := m.d.Store.ListReplays(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	for _, res := range replays {
		st.replays[cellKey(res.Case, res.Arm)] = res
	}
	return st, nil
}

func (m *Module) caseOf(ctx context.Context, r Run, id string) (Case, bool, error) {
	if r.Probe != nil && r.Probe.Case.ID == id {
		return r.Probe.Case, true, nil
	}
	c, err := m.d.Store.GetCase(ctx, r.App, id)
	if domain.HasCode(err, CodeCaseNotFound) {
		return Case{}, false, nil
	}
	return c, err == nil, err
}

// runCase runs a case's cells: the baseline arm's first, then the others
// at once (each in a slot of the run's parallelism); once all are graded,
// its replays are purged unless the policy keeps them.
func (m *Module) runCase(ctx context.Context, st *runState, caseID string) {
	r := st.run
	base := m.cell(ctx, st, caseID, r.Arms[0], nil)
	if base.stopped || ctx.Err() != nil {
		return
	}
	outs := []cellOut{base}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, a := range r.Arms[1:] {
		wg.Add(1)
		go func(a Arm) {
			defer wg.Done()
			out := m.cell(ctx, st, caseID, a, &base)
			mu.Lock()
			outs = append(outs, out)
			mu.Unlock()
		}(a)
	}
	wg.Wait()
	if ctx.Err() != nil || r.Policy.Keep {
		return
	}
	bg := context.WithoutCancel(ctx)
	for _, out := range outs {
		if out.stopped {
			continue
		}
		res, released := out.res, map[string]bool{}
		// released: a broken cell's replay may still be closing
		let := func(session string) bool {
			if session == "" || released[session] {
				return true
			}
			if err := m.release(bg, session); err != nil {
				m.d.Logger.WarnContext(ctx, "quality: a replay was not purged", "run", r.ID, "session", session, "err", err)
				return false
			}
			released[session] = true
			return true
		}
		changed := false
		for i := range res.Repeats {
			if s := res.Repeats[i].Session; s != "" && let(s) {
				res.Repeats[i].Session, changed = "", true
			}
		}
		if res.Session != "" && let(res.Session) {
			res.Session, changed = "", true
		}
		if changed {
			m.put(bg, st, res)
		}
	}
}

// put writes a cell's replay and remembers it (its simulated user and its
// repeats copied, so the cell's later moves never reach the copy
// remembered).
func (m *Module) put(ctx context.Context, st *runState, res Replay) {
	st.wmu.Lock()
	defer st.wmu.Unlock()
	if res.Simulated != nil {
		sim := *res.Simulated
		res.Simulated = &sim
	}
	res.Repeats = slices.Clone(res.Repeats)
	res.Grades = slices.Clone(res.Grades)
	st.mu.Lock()
	st.replays[cellKey(res.Case, res.Arm)] = res
	st.mu.Unlock()
	if err := m.d.Store.PutReplay(ctx, res); err != nil {
		m.d.Logger.WarnContext(ctx, "quality: a replay was not written", "run", res.Run, "case", res.Case, "arm", res.Arm, "err", err)
	}
}

// fail ends a cell that could not start or broke: a failed replay with the
// error as its end reason; the run fails with it when its policy fails
// fast.
func (m *Module) fail(ctx context.Context, st *runState, res Replay, err error) cellOut {
	res.State, res.Failed, res.EndReason, res.At = ReplayDone, true, errText(err), m.d.Clock.Now().UTC()
	bg := context.WithoutCancel(ctx)
	m.put(bg, st, res)
	m.progress(bg, st)
	if st.run.Policy.FailFast {
		st.x.stop("cell " + res.Case + "/" + res.Arm + ": " + res.EndReason)
	}
	return cellOut{res: res, started: Started{Session: res.Session, Point: res.Point}}
}

// cell runs one cell to its end: its replay started (or resumed), fed and
// waited on to its until, stopped, read, graded, archived. Under a policy
// that repeats, the cell runs its repeats one after the other (repeat.go),
// each a replay of its own, and its grades are all of theirs.
func (m *Module) cell(ctx context.Context, st *runState, caseID string, a Arm, baseline *cellOut) cellOut {
	r := st.run
	prev, had := st.replay(caseID, a.Name)
	if had && prev.State == ReplayDone {
		return cellOut{res: prev, started: Started{Session: prev.Session, Point: prev.Point}}
	}
	res := Replay{Run: r.ID, Case: caseID, Arm: a.Name, State: ReplayRunning}
	c := st.cases[caseID]
	if c == nil {
		return m.fail(ctx, st, res, CaseNotFound(caseID))
	}
	select {
	case st.cells <- struct{}{}:
	case <-ctx.Done():
		return cellOut{stopped: true}
	}
	defer func() { <-st.cells }()
	if had && prev.State == ReplayRunning {
		res = prev
	}
	n := r.Policy.Repeats()
	if n == 1 {
		t, stopped, err := m.play(ctx, st, c, a, baseline, &res, 0, n)
		switch {
		case stopped:
			return cellOut{stopped: true}
		case err != nil:
			return m.fail(ctx, st, res, err)
		}
		res.State, res.At = ReplayDone, m.d.Clock.Now().UTC()
		bg := context.WithoutCancel(ctx)
		m.put(bg, st, res)
		m.progress(bg, st)
		return cellOut{res: res, started: t}
	}
	return m.repeats(ctx, st, c, a, baseline, res, n)
}

// play runs one replay of a cell (the cell's own, or its repeat idx of n):
// started (or the one res names resumed), fed and waited on to its until,
// stopped, read, graded, compared with the baseline cell (the first repeat
// only), its meter kept on res, archived. stopped says the run stopped
// first; an error is the cell's (its replay terminated, its user let go).
func (m *Module) play(ctx context.Context, st *runState, c *Case, a Arm, baseline *cellOut, res *Replay, idx, n int) (Started, bool, error) {
	r, h := st.run, m.d.Host
	var t Started
	var err error
	if res.Session != "" {
		t = Started{Session: res.Session, Point: res.Point}
		if _, err := h.Snapshot(ctx, t.Session); domain.HasCode(err, "not_found") {
			t, res.Session, res.Point, res.Fed = Started{}, "", 0, 0
		}
	}
	if t.Session == "" {
		t, err = m.startReplay(ctx, r, c, a, idx, n)
		if err != nil {
			if ctx.Err() != nil {
				return Started{}, true, nil
			}
			return Started{}, false, err
		}
		res.Session, res.Point, res.At = t.Session, t.Point, m.d.Clock.Now().UTC()
		m.put(context.WithoutCancel(ctx), st, *res)
	}

	// the cell's deadline (Policy.CellTimeout) runs from the replay's
	// start, so a cell resumed on boot keeps the deadline it had
	limit := r.Policy.Timeout()
	dctx, stop := m.deadline(ctx, res.At, limit)
	rd, until, end, err := m.drive(dctx, st, c, t, res)
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(dctx), errCellTimeout) {
		err = errors.New(EndTimeout + ": the replay did not come to rest within " + shortDuration(limit))
	}
	stop()
	if err == nil && !rd.Closed() {
		if err = h.Terminate(ctx, t.Session); err == nil {
			rd, err = h.Wait(ctx, t.Session, Reading.Closed)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return Started{}, true, nil
		}
		// the replay stands: it stops with its cell (and is purged with its
		// case's others unless the policy keeps it); its user goes now
		if res.Simulated != nil && res.Simulated.Outcome == "" {
			m.endUser(ctx, st, res, OutcomeError, errText(err))
		}
		if terr := h.Terminate(context.WithoutCancel(ctx), t.Session); terr != nil && !domain.HasCode(terr, "not_found") {
			m.d.Logger.WarnContext(ctx, "quality: a broken cell's replay was not terminated", "run", r.ID, "session", t.Session, "err", terr)
		}
		return t, false, err
	}
	grades, err := m.gradeReplay(ctx, st, rd, t)
	if err != nil {
		if ctx.Err() != nil {
			return Started{}, true, nil
		}
		return t, false, err
	}
	res.Grades = grades
	if idx == 0 {
		res.Transcript = windowTranscript(rd.Snapshot, t.Point)
	}
	if idx == 0 && baseline != nil && baseline.started.Session != "" && !baseline.res.Failed {
		cmp, err := h.Compare(ctx, baseline.started, t)
		if err == nil {
			cmp.Baseline = r.Baseline()
			res.Compare = mustJSON(cmp)
		} else if ctx.Err() != nil {
			return Started{}, true, nil
		} else {
			m.d.Logger.WarnContext(ctx, "quality: a cell was not compared", "run", r.ID, "case", c.ID, "arm", a.Name, "err", err)
		}
	}
	res.Meter = meterOf(check.SideOf(rd.Snapshot, t.Point))
	res.Until, res.EndReason = until, end
	if err := h.Archive(context.WithoutCancel(ctx), t.Session); err != nil {
		m.d.Logger.WarnContext(ctx, "quality: a replay was not archived", "run", r.ID, "session", t.Session, "err", err)
	}
	return t, false, nil
}

// gradeReplay grades a replay's reading by every eval the run pinned whose
// matcher fires past its point (its prefix is the case's, graded where it
// happened), the run's grades.
func (m *Module) gradeReplay(ctx context.Context, st *runState, rd Reading, t Started) ([]Grade, error) {
	var out []Grade
	past := domain.PastPoint(t.Point, rd.Snapshot.Session.ForkedFrom != nil)
	for _, e := range st.evals {
		gs, err := m.grade(ctx, e, rd, gradeScope{run: st.run.ID, past: past, source: st.run.Source()})
		if err != nil {
			return nil, err
		}
		out = append(out, gs...)
	}
	return out, nil
}

// errCellTimeout is the cause a cell's deadline cancels its drive with.
var errCellTimeout = errors.New("the cell's deadline passed")

// deadline is ctx cancelled (cause errCellTimeout) once limit has passed
// since from on the node's clock, at once when it has already, on the
// module's timer; stop releases it.
func (m *Module) deadline(ctx context.Context, from time.Time, limit time.Duration) (context.Context, func()) {
	dctx, cancel := context.WithCancelCause(ctx)
	stop := func() { cancel(nil) }
	now := m.d.Clock.Now()
	if from.IsZero() {
		from = now
	}
	wait := from.Add(limit).Sub(now)
	if wait <= 0 {
		cancel(errCellTimeout)
		return dctx, stop
	}
	timer := m.d.After(wait)
	go func() {
		select {
		case <-dctx.Done():
		case <-timer:
			cancel(errCellTimeout)
		}
	}()
	return dctx, stop
}

// shortDuration is d as a person writes it: 5m, 1h, 1m30s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// startReplay starts a cell's replay (its repeat idx of n): the case's
// prefix imported, a probe's live session forked, or a fresh open, on the
// arm's revision with its overlay, the case's intercepts, seed (a
// repeat's, seedOf) and scenario, the until's step cap behind it, marked
// with the run, the case and the arm (and a repeat's index).
func (m *Module) startReplay(ctx context.Context, r Run, c *Case, a Arm, idx, n int) (Started, error) {
	spec := SessionSpec{App: r.App, Base: Base{Revision: a.Revision}, Overlay: a.Overlay, Resolutions: r.resolutionsFor(a.Name), Intercepts: c.Intercepts,
		Seed: seedOf(c, idx, n), Scenario: c.Scenario, Until: capOf(c.Until, r.Policy),
		Labels: map[string]string{LabelRun: r.ID, LabelCase: c.ID, LabelArm: a.Name}}
	if n > 1 {
		spec.Labels[LabelRepeat] = strconv.Itoa(idx)
	}
	switch {
	case c.Origin.Prefix != "":
		file, err := m.Prefix(ctx, r.App, c.Origin.Prefix)
		if domain.HasCode(err, "not_found") {
			return Started{}, domain.New("not_found.quality_prefix",
				"case "+c.ID+" ("+c.Name+") has no prefix file "+c.Origin.Prefix+" in the app's home: a delete of the case that stopped half-way took it; delete the case (arbor quality case rm) and cut it again")
		}
		if err != nil {
			return Started{}, err
		}
		return m.d.Host.Import(ctx, spec, file)
	case c.Origin.Session != "":
		spec.Session, spec.At, spec.Labels = c.Origin.Session, c.Origin.At, nil
		return m.d.Host.Fork(ctx, spec)
	default:
		spec.Partition = c.Origin.Partition
		return m.d.Host.Open(ctx, spec)
	}
}

// capOf is the step cap behind a case's until: its steps; for a reply or a
// turn its own backstop or the policy's (DefaultBackstop); none for rest,
// close and none.
func capOf(u Until, p Policy) domain.Until {
	switch u.Kind {
	case UntilSteps:
		return domain.Until{Steps: u.Steps}
	case UntilReply, UntilTurn:
		switch {
		case u.Steps > 0:
			return domain.Until{Steps: u.Steps}
		case p.Backstop > 0:
			return domain.Until{Steps: p.Backstop}
		}
		return domain.Until{Steps: DefaultBackstop}
	}
	return domain.Until{}
}

// drive feeds the replay and waits for its until: the reading that ended
// it, how its until ended and why it ended.
func (m *Module) drive(ctx context.Context, st *runState, c *Case, t Started, res *Replay) (Reading, string, string, error) {
	h := m.d.Host
	spent := c.Feed.Kind == FeedGiven && res.Fed >= len(c.Feed.Items) || c.Feed.Kind == FeedSimulated && simulatedSpent(res)
	if sim := res.Simulated; c.Feed.Kind == FeedSimulated && sim != nil && sim.Outcome == OutcomeError {
		// resumed after its user broke: the cell ends as it would have
		rd, err := h.Snapshot(ctx, t.Session)
		return rd, "", EndSimulated + ": " + sim.Reason, err
	}
	for {
		rd, err := h.Wait(ctx, t.Session, func(rd Reading) bool {
			_, _, stop := untilOf(c.Until, t, rd, spent)
			return stop || rd.AtRest
		})
		if err != nil {
			return Reading{}, "", "", err
		}
		if until, end, stop := untilOf(c.Until, t, rd, spent); stop {
			return rd, until, end, nil
		}
		if !spent {
			switch c.Feed.Kind {
			case FeedRecorded:
				fed, err := h.Feed(ctx, t.Session)
				if err != nil {
					return Reading{}, "", "", err
				}
				res.AdvancedMS, res.Timers = fed.Advanced.Milliseconds(), fed.Timers
				if fed.Stopped != "" {
					// the replay could not match the origin's next input:
					// the cell says so, never grades another conversation
					return rd, "", EndReplay + ": " + fed.Stopped, nil
				}
				spent = fed.Done
			case FeedSimulated:
				if res.Fed >= len(c.Feed.Items) {
					srd, until, end, ended, err := m.converse(ctx, st, c, t, res)
					if err != nil {
						return Reading{}, "", "", err
					}
					if ended {
						return srd, until, end, nil
					}
					spent = true
					continue
				}
				// the items first, as a given feed's
				g, err := ParseGiven(c.Feed.Items[res.Fed])
				if err != nil {
					return Reading{}, "", "", err
				}
				if err := h.Post(ctx, t.Session, g); err != nil {
					return Reading{}, "", "", err
				}
				res.Fed++
				m.put(context.WithoutCancel(ctx), st, *res)
			case FeedGiven:
				g, err := ParseGiven(c.Feed.Items[res.Fed])
				if err != nil {
					return Reading{}, "", "", err
				}
				if err := h.Post(ctx, t.Session, g); err != nil {
					return Reading{}, "", "", err
				}
				res.Fed++
				spent = res.Fed >= len(c.Feed.Items)
				m.put(context.WithoutCancel(ctx), st, *res)
			}
			continue
		}
		// at rest, nothing left to feed, the until not met
		switch c.Until.Kind {
		case UntilClose, UntilNone:
			rd, err := h.Wait(ctx, t.Session, Reading.Closed)
			if err != nil {
				return Reading{}, "", "", err
			}
			until, end, _ := untilOf(c.Until, t, rd, spent)
			return rd, until, end, nil
		}
		return rd, "", EndAtRest, nil
	}
}

// untilOf judges a reading of a replay against its case's until (§5.4):
// whether it stops there, how the until ended and why. A closed replay
// stops (met for close, none for none, closed otherwise); an actor parked
// stops it (reached when the cap parked it, else an end of its own);
// reply is the subject's reply past the point once it has gone out
// (repliedOf), turn its turn ended, rest the session at rest once the feed
// is spent (spent).
func untilOf(u Until, t Started, rd Reading, spent bool) (string, string, bool) {
	snap := rd.Snapshot
	if rd.Closed() {
		switch u.Kind {
		case UntilClose:
			return UntilMet, EndUntil, true
		case UntilNone:
			return UntilNever, EndClosed, true
		}
		return UntilClosed, EndClosed, true
	}
	var parks map[string]domain.Park
	for _, a := range snap.Agents {
		if a.Status != domain.AgentParked {
			continue
		}
		if parks == nil {
			parks = domain.LastParks(snap.Entries)
		}
		p := parks[a.ID]
		if p.Reason == domain.ParkReasonCapReached {
			return UntilReached, EndUntil, true
		}
		return "", EndParked + ": " + p.Reason + ": " + p.Error, true
	}
	switch u.Kind {
	case UntilReply, UntilTurn:
		subject, steps := subjectSteps(snap, t.Point)
		final := map[int64]bool{}
		for _, s := range snap.Steps {
			final[s.Pos] = s.Final
		}
		recorded := false
		for _, s := range steps {
			if s.AgentID != subject {
				continue
			}
			if u.Kind == UntilTurn && final[s.Pos] {
				return UntilMet, EndUntil, true
			}
			if u.Kind == UntilReply {
				recorded = recorded || slices.ContainsFunc(s.Recorded, func(it domain.RecordedItem) bool { return it.Kind == domain.RecordedReply })
				if recorded && repliedOf(s, final[s.Pos]) {
					return UntilMet, EndUntil, true
				}
			}
		}
	case UntilRest:
		if rd.AtRest && spent {
			return UntilMet, EndUntil, true
		}
	}
	return "", "", false
}

// repliedOf says the subject's step s, at or after the step that recorded
// its reply, let the reply out: it sent a reply, or it ended the turn
// (final). The loop commits each model response as a step of its own and
// the final reply in the turn's final step after it (an interim reply
// beside its calls goes out in the response's own step), so a reading can
// fall between the two: briefly on any turn, and for as long as a retry
// takes when a commit is refused there and the turn resumes in its next
// epoch, re-emitting the reply its crashed epoch journaled
// (loop/resume.go, journaledReply). A reply until stopped there would
// terminate the replay with its reply never sent; it waits for the send,
// or for the turn's end (a reply screened to nothing, a child's report
// to its parent), whichever comes first. A session at rest has its
// subject's newest step final, so rest is covered; the step cap stays
// the backstop.
func repliedOf(s domain.CanonicalStep, final bool) bool {
	return final || slices.ContainsFunc(s.Sent, func(x domain.SentEntry) bool { return x.Kind == "reply" })
}

// subjectSteps is the subject's id (the entry root, else the first root)
// and the session's steps past the point, as the checks read them.
func subjectSteps(snap domain.SessionSnapshot, point int64) (string, []domain.CanonicalStep) {
	side := check.SideOf(snap, point)
	return subjectOf(side), side.Steps
}

func subjectOf(side check.Side) string {
	for _, a := range side.Actors {
		if a.Place == side.Entry {
			return a.ID
		}
	}
	return ""
}

// meterOf is what every actor's steps past the point added up to.
func meterOf(side check.Side) domain.Meter {
	m := domain.Meter{}
	for _, s := range side.Steps {
		m = m.Plus(s.Meter)
	}
	return m
}
