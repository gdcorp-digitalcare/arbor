package quality

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// The second design (docs/2026-11-08-design-eval-v2.md §3, §4): an eval is a question
// asked of any ledger, "when this happens, was it good?": its matcher
// finds the moments, its judgements score each one, its grade rule folds
// them into one number, a grade, so grades add up (a mean and a count by
// revision, by time, by arm).

// Eval is one version of an app's eval: its name (the app's once), a note
// (what it tests and why), the matcher, the judgements (checks, read
// against the window; at most one judge) and the grade rule. An edit is a
// new version; every grade records the version it was taken by.
type Eval struct {
	App     string            `json:"app"`
	Name    string            `json:"name"`
	Version int               `json:"version"`
	Note    string            `json:"note,omitempty"`
	Matcher match.Matcher     `json:"matcher"`
	Checks  []json.RawMessage `json:"checks,omitempty"`
	Judge   *EvalJudge        `json:"judge,omitempty"`
	Rule    string            `json:"rule"`
	// Threshold is the mean at or above which the eval passes on a revision;
	// ReadableN the grades a mean needs before it is read (below it the
	// console greys it, and no event is raised on it).
	Threshold float64   `json:"threshold"`
	ReadableN int       `json:"readable_n"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// An eval's defaults: its threshold and its readable n.
const (
	DefaultThreshold = 0.7
	DefaultReadableN = 10
	MaxReadableN     = 1_000_000
)

// RuleDefault is the grade rule, and the only one until someone needs
// another (docs/2026-11-08-design-eval-v2.md §4): checks gate, the judge scores. Any
// failed check is 0; otherwise the judge's named grade score; no judge, 1.
const RuleDefault = "default"

// EvalJudge is an eval's judge: an agent with a rubric (Agent "": Grader,
// the one arbor-quality ships; else a root of the app's own bundle, which
// answers the same score call), and the name of the score it answers that
// is the grade (Score, default DefaultScore); its other named scores are
// the grade's measures.
type EvalJudge struct {
	Agent  string `json:"agent"`
	Rubric string `json:"rubric,omitempty"`
	Score  string `json:"score,omitempty"`
}

// Grader is the judge arbor-quality ships for evals (apps/quality): fed the
// context with the window marked and the rubric, it answers named scores
// from 0 to 1 through its score call.
const Grader = "grader"

// DefaultScore is the grade's score name when the judge names none.
const DefaultScore = "score"

// ScoreName is the named score that is the grade.
func (j EvalJudge) ScoreName() string {
	if j.Score == "" {
		return DefaultScore
	}
	return j.Score
}

// Shipped says the judge is arbor-quality's grader.
func (j EvalJudge) Shipped() bool { return j.Agent == "" }

// Grade is one eval's verdict on one moment of one ledger: the eval and
// its version, the session and the slice, each judgement's result (the
// checks' verdicts, the judge's answer), the grade (Value, 0 to 1; nil
// when it could not be taken: the judge could not answer, Error says
// why), the judge's other named scores (Measures), what judging it cost,
// and the session's ingress, revision and, for a replay, its arm, so
// grades aggregate by them, and the run whose replay it graded (none: a
// live session's, where it happened). MatchedAt is when the moment ended (its
// window's last row); At when it was graded.
type Grade struct {
	App        string             `json:"app"`
	Eval       string             `json:"eval"`
	Version    int                `json:"version"`
	Session    string             `json:"session"`
	Slice      match.Slice        `json:"slice"`
	Checks     []check.Verdict    `json:"checks,omitempty"`
	Judge      *JudgeGrade        `json:"judge,omitempty"`
	Value      *float64           `json:"value"`
	Measures   map[string]float64 `json:"measures,omitempty"`
	CostMicros int64              `json:"cost_micros"`
	Error      string             `json:"error,omitempty"`
	Ingress    string             `json:"ingress,omitempty"`
	Revision   int                `json:"revision,omitempty"`
	Arm        string             `json:"arm,omitempty"`
	Run        string             `json:"run,omitempty"`
	// Partition is the partition of the session graded, as the session
	// stood when it was graded ("" for an app with no partition, and for a
	// replay, which belongs to its case): what a partition's erase finds
	// the grade by.
	Partition string      `json:"partition,omitempty"`
	Source    GradeSource `json:"source"`
	MatchedAt time.Time   `json:"matched_at"`
	At        time.Time   `json:"at"`
}

// JudgeGrade is the judge's part of a grade: who judged (the agent and its
// app), its session while it is kept, the named scores it answered and its
// reason, what it cost, why it could not answer (Error), or that it was not
// asked because a check had failed (Skipped: checks gate).
type JudgeGrade struct {
	Agent      string             `json:"agent"`
	App        string             `json:"app"`
	Session    string             `json:"session,omitempty"`
	Scores     map[string]float64 `json:"scores,omitempty"`
	Reason     string             `json:"reason,omitempty"`
	CostMicros int64              `json:"cost_micros"`
	Error      string             `json:"error,omitempty"`
	Skipped    bool               `json:"skipped,omitempty"`
}

// Key is the grade's key, unique per app and eval: its session, version,
// slice start and source (GradeSource.Key); a regrade of the same moment
// by the same version from the same source replaces it. Its byte order is the listing's
// tiebreak.
func (g Grade) Key() string {
	return fmt.Sprintf("%s/%010d/%020d/%s", g.Session, g.Version, g.Slice.From, g.Source.Key())
}

// GradeSource is the component that took a grade: the grade route
// (on_demand), a run (its id, and whether it was an experiment's tuning
// run, its holdout run, or a benchmark's run), or a probe
// (its id: its replay's grades, and its original's when its point was
// kept), or a monitor (its id: a moment of a live session it followed).
type GradeSource struct {
	Kind    string `json:"kind"`
	Run     string `json:"run,omitempty"`
	RunKind string `json:"run_kind,omitempty"`
	Probe   string `json:"probe,omitempty"`
	Monitor string `json:"monitor,omitempty"`
}

// The grade sources' kinds and a run's kinds.
const (
	SourceOnDemand = "on_demand"
	SourceRun      = "run"
	SourceProbe    = "probe"
	SourceMonitor  = "monitor"
	RunExperiment  = "experiment"
	RunHoldout     = "holdout"
	RunOfBenchmark = "benchmark"
)

// Key is the source in a grade's key: on_demand, monitor:<id>, run:<id>
// or probe:<id>. One moment graded by two sources is two grades, each
// taken when its source took it over the ledger as it stood then (an
// alerting monitor on the match, a quality monitor a day later); a regrade
// from the same source replaces its own.
func (s GradeSource) Key() string {
	switch s.Kind {
	case SourceMonitor:
		return SourceMonitor + ":" + s.Monitor
	case SourceRun:
		return SourceRun + ":" + s.Run
	case SourceProbe:
		return SourceProbe + ":" + s.Probe
	case "":
		return SourceOnDemand
	}
	return s.Kind
}

// Group is the source's grouping in an aggregate by source: its kind, a
// run's with its kind (run:experiment, run:holdout, run:benchmark), a
// monitor's with its id (monitor:<id>).
func (s GradeSource) Group() string {
	switch {
	case s.Kind == SourceRun && s.RunKind != "":
		return s.Kind + ":" + s.RunKind
	case s.Kind == SourceMonitor:
		return s.Key()
	}
	return s.Kind
}

// GradeFilter narrows ListGrades: one version (0 any), one session ("" any),
// one run's ("" any) or the live sessions' only (Live: no run's), the
// moments that ended at or after Since and before Until (zero: no bound),
// at most Limit (0 all), after a cursor (the last grade a page held: its
// MatchedAt and Key).
type GradeFilter struct {
	Version int
	Session string
	Run     string
	Live    bool
	Since   time.Time
	Until   time.Time
	Limit   int
	After   *GradeCursor
}

// GradeCursor is a position in the grades' order: newest first by
// MatchedAt, then Key descending.
type GradeCursor struct {
	MatchedAt time.Time
	Key       string
}

// Before says g comes after the cursor in the listing's order.
func (c GradeCursor) Before(g Grade) bool {
	t := g.MatchedAt.UTC()
	return t.Before(c.MatchedAt.UTC()) || t.Equal(c.MatchedAt.UTC()) && g.Key() < c.Key
}

// UTC is the eval with its time in UTC.
func (e Eval) UTC() Eval { e.CreatedAt = e.CreatedAt.UTC(); return e }

// UTC is the grade with its times in UTC.
func (g Grade) UTC() Grade {
	g.MatchedAt, g.At = g.MatchedAt.UTC(), g.At.UTC()
	return g
}

// CodeEvalNotFound is the store's answer for an eval, or a version of it,
// the app does not have.
const CodeEvalNotFound = "not_found.quality_eval"

// EvalNotFound is that error.
func EvalNotFound(name string, version int) error {
	if version > 0 {
		return domain.NotFound("quality_eval", fmt.Sprintf("%s version %d", name, version))
	}
	return domain.NotFound("quality_eval", name)
}

// EvalBody is an eval as written (PUT …/evals/{eval}): its note, its
// matcher (match.Parse's JSON form), its checks (check.ParseList's), its
// judge (none: checks only) and its rule ("" the default).
type EvalBody struct {
	Note    string            `json:"note"`
	Matcher json.RawMessage   `json:"matcher"`
	Checks  []json.RawMessage `json:"checks"`
	Judge   *EvalJudge        `json:"judge"`
	Rule    string            `json:"rule"`
	// Threshold and ReadableN (nil: the defaults) are the eval's reading
	// of a revision: passing at or above the threshold, read from n grades.
	Threshold *float64 `json:"threshold"`
	ReadableN *int     `json:"readable_n"`
}

// scoreNameRE is a named score: lower snake case, as a judge's tool call
// carries it.
var scoreNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// PutEval writes app's eval of name as b says, by its author: a new eval
// is version 1, an edit the next version, and a put of what the latest
// version says already writes nothing and answers it. Everything is
// checked first: the name, the matcher (its details under matcher.), the
// checks, the judge (a root of the app when it names one, asked of the
// host; the shipped grader needs a rubric), the rule.
func (m *Module) PutEval(ctx context.Context, app, by, name string, b EvalBody) (Eval, error) {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	if !ValidHandle(name) {
		add("name", "format", "an eval's name: "+handleRule)
	}
	e := Eval{App: app, Name: name, Note: strings.TrimSpace(b.Note), Rule: b.Rule, CreatedBy: by, CreatedAt: m.d.Clock.Now().UTC()}
	if len(e.Note) > MaxRubricBytes {
		add("note", "too_large", fmt.Sprintf("at most %d bytes", MaxRubricBytes))
	}
	e.Threshold, e.ReadableN = DefaultThreshold, DefaultReadableN
	if b.Threshold != nil {
		e.Threshold = *b.Threshold
	}
	if b.ReadableN != nil {
		e.ReadableN = *b.ReadableN
	}
	if e.Threshold < 0 || e.Threshold > 1 || e.Threshold != e.Threshold {
		add("threshold", "range", "the mean a revision passes at: 0 to 1")
	}
	if e.ReadableN < 1 || e.ReadableN > MaxReadableN {
		add("readable_n", "range", fmt.Sprintf("the grades a mean is read from: 1 to %d", MaxReadableN))
	}
	switch e.Rule {
	case "":
		e.Rule = RuleDefault
	case RuleDefault:
	default:
		add("rule", "enum", "default: checks gate, the judge scores")
	}
	if len(bytes.TrimSpace(b.Matcher)) == 0 || string(bytes.TrimSpace(b.Matcher)) == "null" {
		add("matcher", "required", "when the eval applies: {when, once?, window?, context?}")
	}
	if len(b.Checks) > MaxChecks {
		add("checks", "too_large", fmt.Sprintf("at most %d checks", MaxChecks))
	}
	if j := b.Judge; j != nil {
		e.Judge = &EvalJudge{Agent: strings.TrimSpace(j.Agent), Rubric: strings.TrimSpace(j.Rubric), Score: strings.TrimSpace(j.Score)}
		j = e.Judge
		switch {
		case len(j.Rubric) > MaxRubricBytes:
			add("judge.rubric", "too_large", fmt.Sprintf("at most %d bytes", MaxRubricBytes))
		case j.Shipped() && j.Rubric == "":
			add("judge.rubric", "required", "the shipped grader scores against a rubric")
		}
		if j.Score != "" && !scoreNameRE.MatchString(j.Score) {
			add("judge.score", "format", "a score's name: lower snake case, at most 64 bytes")
		}
		if !j.Shipped() && m.d.Host != nil {
			roots, err := m.d.Host.Roots(ctx, app)
			if err != nil && !domain.HasCode(err, "not_found") {
				return Eval{}, err
			}
			if !slices.Contains(roots, j.Agent) {
				add("judge.agent", "unknown", "a root of the app's own (none: the shipped grader): app "+app+" has no root "+j.Agent)
			}
		}
	}
	if len(ds) > 0 {
		return Eval{}, domain.Invalid("the eval is malformed", ds...)
	}
	mt, err := match.Parse(b.Matcher)
	if err != nil {
		return Eval{}, under("matcher", err)
	}
	e.Matcher = mt
	for _, c := range b.Checks {
		cv, ok := compact(c)
		if !ok {
			cv = c
		}
		e.Checks = append(e.Checks, cv)
	}
	if len(e.Checks) > 0 {
		if _, err := check.ParseList(mustJSON(e.Checks)); err != nil {
			return Eval{}, err
		}
	}
	prev, err := m.d.Store.GetEval(ctx, app, name, 0)
	switch {
	case err == nil:
		if sameEval(prev, e) {
			return prev, nil
		}
		e.Version = prev.Version + 1
	case domain.HasCode(err, CodeEvalNotFound):
		e.Version = 1
	default:
		return Eval{}, err
	}
	if err := m.d.Store.PutEval(ctx, e); err != nil {
		return Eval{}, err
	}
	return e, nil
}

// sameEval says two versions say the same thing.
func sameEval(a, b Eval) bool {
	a.Version, a.CreatedAt, a.CreatedBy = 0, time.Time{}, ""
	b.Version, b.CreatedAt, b.CreatedBy = 0, time.Time{}, ""
	return bytes.Equal(mustJSON(a), mustJSON(b))
}

// under is a refusal with each detail's field under prefix.
func under(prefix string, err error) error {
	de := domain.As(err)
	if de == nil {
		return err
	}
	out := *de
	out.Details = nil
	for _, d := range de.Details {
		if d.Field == "" {
			d.Field = prefix
		} else {
			d.Field = prefix + "." + d.Field
		}
		out.Details = append(out.Details, d)
	}
	return &out
}

// GetEval is a version of app's eval (0: the latest).
func (m *Module) GetEval(ctx context.Context, app, name string, version int) (Eval, error) {
	return m.d.Store.GetEval(ctx, app, name, version)
}

// ListEvals is the latest version of each of app's evals, by name.
func (m *Module) ListEvals(ctx context.Context, app string) ([]Eval, error) {
	return m.d.Store.ListEvals(ctx, app)
}

// DeleteEval removes app's eval, every version, and the grades it took.
func (m *Module) DeleteEval(ctx context.Context, app, name string) error {
	return m.d.Store.DeleteEval(ctx, app, name)
}

// Matches says the filter holds g, but for its cursor and its limit (what
// every store applies).
func (f GradeFilter) Matches(g Grade) bool {
	switch {
	case f.Version > 0 && g.Version != f.Version,
		f.Session != "" && g.Session != f.Session,
		f.Run != "" && g.Run != f.Run,
		f.Live && g.Run != "",
		!f.Since.IsZero() && g.MatchedAt.Before(f.Since),
		!f.Until.IsZero() && !g.MatchedAt.Before(f.Until):
		return false
	}
	return true
}
