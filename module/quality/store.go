package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store is the quality module's storage (quality_case, quality_benchmark,
// quality_experiment, quality_run, quality_replay, quality_eval,
// quality_grade, quality_monitor, quality_follow, quality_match,
// quality_counts): a memory, a SQLite and a Postgres implementation, held to
// one contract (storetest). Every entity is the app's (a replay its run's);
// a read of an id under another app is not found. Times are stored as
// given, in UTC.
type Store interface {
	// CreateCase writes a new case; an id the app has is conflict.duplicate.
	// A case is never changed.
	CreateCase(ctx context.Context, c Case) error
	// GetCase is not_found.quality_case for an id the app does not have.
	GetCase(ctx context.Context, app, id string) (Case, error)
	// ListCases is the app's cases, oldest first (created, then id),
	// filtered.
	ListCases(ctx context.Context, app string, f CaseFilter) ([]Case, error)
	// SetCaseMarks writes the case's marks (its holdout, its regression),
	// the fields a case changes, as k gives them; not_found.quality_case.
	// It returns the case as stored.
	SetCaseMarks(ctx context.Context, app, id string, k CaseMarks) (Case, error)
	// DeleteCase removes the case; not_found.quality_case.
	DeleteCase(ctx context.Context, app, id string) error
	// CasesWithPrefix is the ids of the app's cases holding the prefix
	// (the prefix file's reference count), oldest first.
	CasesWithPrefix(ctx context.Context, app, digest string) ([]string, error)
	// CaseAt is the oldest of the app's cases captured from session at
	// position at (Origin.Session, Origin.At); found false when none.
	CaseAt(ctx context.Context, app, session string, at int64) (c Case, found bool, err error)

	// ListCasesOfOrigin is the cases, in every app, that hold a prefix whose
	// origin is the partition of originApp (Origin.App, Origin.Partition: a
	// case cut from an import lives in the importing app), oldest first; a
	// fresh start's, which names a partition its replays open in and holds
	// none of its content, is not among them; none for "" in either.
	ListCasesOfOrigin(ctx context.Context, originApp, partition string) ([]Case, error)
	// ListProbeRunsOfSession is the app's probe runs of the session
	// (Run.Probe.Case.Origin.Session), newest first, found without reading
	// the app's other runs; none for "".
	ListProbeRunsOfSession(ctx context.Context, app, session string) ([]Run, error)
	// ListProbeRunsOfOrigin is the probe runs, in every app, whose case's
	// origin is the partition of originApp, newest first; none for "" in
	// either.
	ListProbeRunsOfOrigin(ctx context.Context, originApp, partition string) ([]Run, error)
	// ListCasesOfSession is the app's cases cut from the session
	// (Origin.Session), oldest first; none for "".
	ListCasesOfSession(ctx context.Context, app, session string) ([]Case, error)
	// DeleteSessionRows removes the app's grades of the session as a live
	// session (those no run took: Run ""), the matches that name it and its
	// follow; a replay's grades are its run's and stay. Made again it
	// removes nothing.
	DeleteSessionRows(ctx context.Context, app, session string) error
	// DeleteReplays removes every replay of the case in the run (every
	// arm); none is not an error.
	DeleteReplays(ctx context.Context, run, caseID string) error
	// ListGradesOfPartition is the app's grades recording the partition, or
	// naming one of sessions (the replays of erased cases); none for "" and
	// no sessions.
	ListGradesOfPartition(ctx context.Context, app, partition string, sessions []string) ([]Grade, error)
	// DeletePartitionRows removes those grades, the app's matches recording
	// the partition and the app's follows of it; none for "" and no
	// sessions. Made again it removes nothing.
	DeletePartitionRows(ctx context.Context, app, partition string, sessions []string) error

	// PutBenchmark writes the benchmark whole: a new one, or its fields
	// replaced.
	PutBenchmark(ctx context.Context, b Benchmark) error
	// GetBenchmark is not_found.quality_benchmark for a name the app does
	// not have.
	GetBenchmark(ctx context.Context, app, name string) (Benchmark, error)
	// ListBenchmarks is the app's benchmarks by name.
	ListBenchmarks(ctx context.Context, app string) ([]Benchmark, error)
	// DeleteBenchmark removes the benchmark; not_found.quality_benchmark.
	DeleteBenchmark(ctx context.Context, app, name string) error

	// CreateExperiment writes a new experiment; an id the app has is
	// conflict.duplicate.
	CreateExperiment(ctx context.Context, e Experiment) error
	// GetExperiment is not_found.quality_experiment for an id the app does
	// not have.
	GetExperiment(ctx context.Context, app, id string) (Experiment, error)
	// ListExperiments is the app's experiments, newest first (created, then
	// id descending), filtered.
	ListExperiments(ctx context.Context, app string, f ExperimentFilter) ([]Experiment, error)
	// UpdateExperiment writes the experiment whole over the one it was
	// read as: the stored one's Rev must be e.Rev-1, else
	// CodeExperimentChanged (another writer won); not_found.quality_experiment.
	UpdateExperiment(ctx context.Context, e Experiment) error
	// DeleteExperiment removes the experiment; not_found.quality_experiment.
	DeleteExperiment(ctx context.Context, app, id string) error

	// CreateRun writes a new run; an id that exists is conflict.duplicate.
	CreateRun(ctx context.Context, r Run) error
	// GetRun is not_found.quality_run for an id the app does not have.
	GetRun(ctx context.Context, app, id string) (Run, error)
	// ListRuns is the app's runs, newest first (created, then id
	// descending), filtered.
	ListRuns(ctx context.Context, app string, f RunFilter) ([]Run, error)
	// UpdateRun changes a run as u says, in one transaction:
	// not_found.quality_run; CodeRunStatus when the run is not in one of
	// u.From, or the move to u.Status is not in its lifecycle (CheckMove).
	// It returns the run as stored.
	UpdateRun(ctx context.Context, app, id string, u RunUpdate) (Run, error)
	// DeleteRun removes the run and its replays; not_found.quality_run.
	DeleteRun(ctx context.Context, app, id string) error

	// PutReplay writes a cell's replay, replacing the one it had (Run, Case,
	// Arm). The run must exist: not_found.quality_run.
	PutReplay(ctx context.Context, r Replay) error
	// GetReplay is the cell's replay; not_found.quality_replay.
	GetReplay(ctx context.Context, run, caseID, arm string) (Replay, error)
	// ListReplays is the run's replays by case, then arm.
	ListReplays(ctx context.Context, run string) ([]Replay, error)

	// PutEval writes a version of an eval whole; a version the app's eval
	// has is conflict.duplicate. A version is never changed.
	PutEval(ctx context.Context, e Eval) error
	// GetEval is a version of the app's eval (0: its latest);
	// not_found.quality_eval for a name or a version it does not have.
	GetEval(ctx context.Context, app, name string, version int) (Eval, error)
	// ListEvals is the latest version of each of the app's evals, by name.
	ListEvals(ctx context.Context, app string) ([]Eval, error)
	// DeleteEval removes every version of the app's eval and every grade
	// it took; not_found.quality_eval.
	DeleteEval(ctx context.Context, app, name string) error

	// PutGrade writes a grade, replacing the one with its key (Grade.Key:
	// its session, version and slice's start, under its app and eval).
	// The version must exist: not_found.quality_eval.
	PutGrade(ctx context.Context, g Grade) error
	// ListGrades is the app's eval's grades, newest first (MatchedAt, then
	// Key, descending), filtered.
	ListGrades(ctx context.Context, app, eval string, f GradeFilter) ([]Grade, error)

	// PutMonitor writes the monitor whole: a new one, or its fields
	// replaced.
	PutMonitor(ctx context.Context, m Monitor) error
	// GetMonitor is not_found.quality_monitor for an id the app does not
	// have.
	GetMonitor(ctx context.Context, app, id string) (Monitor, error)
	// ListMonitors is the app's monitors by id.
	ListMonitors(ctx context.Context, app string) ([]Monitor, error)
	// DeleteMonitor removes the monitor; not_found.quality_monitor.
	DeleteMonitor(ctx context.Context, app, id string) error

	// OpenFollow writes a new follow of its session; a session it follows
	// already is kept as it is (idempotent: an open told again).
	OpenFollow(ctx context.Context, f Follow) error
	// GetFollow is not_found.quality_follow for a session it does not
	// follow.
	GetFollow(ctx context.Context, session string) (Follow, error)
	// ClaimFollows leases to node, until until, every follow not done whose
	// lease is node's or ran out by now, at most limit (0: all), oldest
	// first (created, then session), and returns them as stored.
	ClaimFollows(ctx context.Context, node string, now, until time.Time, limit int) ([]Follow, error)
	// SaveFollow writes what the reader moves of a follow node holds (its
	// position, its last row's time, its labels, done) and nothing else (a
	// close told meanwhile stays): CodeLeaseLost when node does not hold
	// its lease; not_found.quality_follow.
	SaveFollow(ctx context.Context, node string, f Follow) error
	// CloseFollow marks the session's follow closed, whoever holds it; it
	// says whether there was one.
	CloseFollow(ctx context.Context, session string, now time.Time) (bool, error)
	// FollowSessionsAfter is the sessions that hold a follow, in session
	// order, at most limit of those after the session after ("" starts):
	// the consistency checker's sweep, read from the primary key.
	FollowSessionsAfter(ctx context.Context, after string, limit int) ([]string, error)
	// HasLiveGrade says whether the app has a grade of the session as a
	// live session (not a replay's): the residue check's one read, over
	// the (app, session) index, for every eval at once.
	HasLiveGrade(ctx context.Context, app, session string) (bool, error)
	// DeleteFollow removes the session's follow (none: nothing).
	DeleteFollow(ctx context.Context, session string) error

	// AddMatch writes a new match; one with its key (Match.Key, under its
	// app) is kept as it is, and found false says so.
	AddMatch(ctx context.Context, m Match) (bool, error)
	// UpdateMatch writes the match whole over the one with its key;
	// not_found.quality_match.
	UpdateMatch(ctx context.Context, m Match) error
	// ListMatches is the app's matches, newest first (MatchedAt, then Key,
	// descending), filtered.
	ListMatches(ctx context.Context, app string, f MatchFilter) ([]Match, error)
	// ClaimDue leases to node, until until, every app's due match whose
	// due time has come by now (DueAt set, at or before now) and whose
	// lease is node's or ran out, at most limit (0: all), soonest due first
	// (then app, then key), and returns them as stored.
	ClaimDue(ctx context.Context, node string, now, until time.Time, limit int) ([]Match, error)

	// AddCounts adds c to the monitor's counters of the hour hour starts
	// (truncated to the hour, UTC).
	AddCounts(ctx context.Context, app, monitor string, hour time.Time, c Counts) error
	// ListCounts is the app's monitor's counters ("" every monitor's) of the
	// hours starting at or after since and before until (zero: no bound),
	// by monitor, then hour.
	ListCounts(ctx context.Context, app, monitor string, since, until time.Time) ([]HourCounts, error)
}

// ExperimentFilter narrows ListExperiments: one status ("" any).
type ExperimentFilter struct {
	Status ExperimentStatus
}

// RunFilter narrows ListRuns: one status ("" any), the runs of one kind
// of owner (Owner.Kind, "" any) and of one owner (Owner.ID, "" any), and
// at most Limit (0: all).
type RunFilter struct {
	Status RunStatus
	Owner  RunOwner
	Limit  int
}

// Matches says the filter holds r (what every store applies).
func (f RunFilter) Matches(r Run) bool {
	switch {
	case f.Status != "" && r.Status != f.Status,
		f.Owner.Kind != "" && r.Owner.Kind != f.Owner.Kind,
		f.Owner.ID != "" && r.Owner.ID != f.Owner.ID:
		return false
	}
	return true
}

// RunUpdate is a change of a run. Each field nil (or "") keeps what the
// run has. From, when given, is the statuses the run must be in.
type RunUpdate struct {
	From      []RunStatus
	Status    RunStatus
	Summary   json.RawMessage
	Error     *string
	StartedAt *time.Time
	DoneAt    *time.Time
	StartedBy *string
	Node      *string
	// Resolutions is the run's resolution at its start (Run.Resolutions);
	// Evals the eval versions it is graded by (Run.Evals); nil keeps what
	// the run has.
	Resolutions map[string]json.RawMessage
	Evals       map[string]int
}

// Apply is u applied to r, as every store applies it: the From and the
// move checked, then each given field set.
func (u RunUpdate) Apply(r Run) (Run, error) {
	if len(u.From) > 0 {
		ok := false
		for _, s := range u.From {
			ok = ok || r.Status == s
		}
		if !ok {
			return Run{}, domain.Conflict(CodeRunStatus, "run "+r.ID+" is "+string(r.Status))
		}
	}
	if u.Status != "" {
		if err := CheckMove(r.Status, u.Status); err != nil {
			return Run{}, err
		}
		r.Status = u.Status
	}
	if u.Summary != nil {
		r.Summary = append(json.RawMessage(nil), u.Summary...)
	}
	if u.Error != nil {
		r.Error = *u.Error
	}
	if u.StartedAt != nil {
		t := u.StartedAt.UTC()
		r.StartedAt = &t
	}
	if u.StartedBy != nil {
		r.StartedBy = *u.StartedBy
	}
	if u.Node != nil {
		r.Node = *u.Node
	}
	if u.Resolutions != nil {
		r.Resolutions = u.Resolutions
	}
	if u.Evals != nil {
		r.Evals = u.Evals
	}
	if u.DoneAt != nil {
		t := u.DoneAt.UTC()
		r.DoneAt = &t
	}
	return r, nil
}

// The store's and the module's codes.
const (
	CodeCaseNotFound       = "not_found.quality_case"
	CodeBenchmarkNotFound  = "not_found.quality_benchmark"
	CodeExperimentNotFound = "not_found.quality_experiment"
	CodeCandidateNotFound  = "not_found.quality_candidate"
	CodeRunNotFound        = "not_found.quality_run"
	CodeReplayNotFound     = "not_found.quality_replay"
	CodePrefixNotFound     = "not_found.quality_prefix"
	CodeDuplicate          = "conflict.duplicate"
	// CodeExperimentChanged refuses a write of an experiment another
	// writer changed since it was read (Store.UpdateExperiment).
	CodeExperimentChanged = "conflict.quality_experiment_changed"
	// CodeExperimentConcluded refuses a change of a concluded experiment.
	CodeExperimentConcluded = "conflict.quality_experiment_concluded"
	// CodeCandidateStatus refuses what a candidate's status does not
	// allow (a drop of one dropped, a promote of one never run).
	CodeCandidateStatus = "conflict.quality_candidate_status"
	// CodeCaseImmutable refuses a change of a case: an edit is a new case.
	CodeCaseImmutable = "conflict.quality_case_immutable"
	// CodeHoldoutGiven refuses a holdout run with no candidate left whose
	// holdout is ungraded: the holdout is graded once.
	CodeHoldoutGiven = "conflict.quality_holdout_given"
	// CodeRunUnavailable answers what runs a run on a node without a host.
	CodeRunUnavailable = "unavailable.quality_run"
)

// CaseNotFound and its siblings are the store's errors.
func CaseNotFound(id string) error        { return domain.NotFound("quality_case", id) }
func BenchmarkNotFound(name string) error { return domain.NotFound("quality_benchmark", name) }
func ExperimentNotFound(id string) error  { return domain.NotFound("quality_experiment", id) }
func RunNotFound(id string) error         { return domain.NotFound("quality_run", id) }

// CandidateNotFound is the error for a candidate an experiment does not
// have.
func CandidateNotFound(experiment, name string) error {
	return domain.NotFound("quality_candidate", experiment+"/"+name)
}

// ReplayNotFound is the error for a cell with no replay.
func ReplayNotFound(run, caseID, arm string) error {
	return domain.NotFound("quality_replay", run+"/"+caseID+"/"+arm)
}

// Duplicate is the error for an entity whose key exists.
func Duplicate(what, key string) error {
	return domain.Conflict(CodeDuplicate, what+" "+key+" exists").WithRetryable(false)
}

// ExperimentChanged is the error for a write that lost to another.
func ExperimentChanged(id string, rev int) error {
	return domain.Conflict(CodeExperimentChanged, fmt.Sprintf("experiment %s changed since it was read (now at rev %d)", id, rev))
}
