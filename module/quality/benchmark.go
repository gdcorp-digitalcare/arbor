package quality

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Benchmark is the standing owner of cases (docs/2026-11-08-design-eval-v2.md §3): a
// named set of them with a note (what it measures and why), run against
// each new revision beside the one serving (no ranking: two arms), its
// score per revision one scalar (the mean of every grade over the new
// arm's cells, ArmSummary.Score) read against its bands, tracked over
// time (a drop is a regression; a case may be kept as a regression check
// for a fixed bug, Case.Regression), with a flag saying it is run on every
// new revision (EveryRevision: the flag; the run is the operator's, never
// an automatic trigger). Its cases are the ones it owns (Case.Benchmark),
// each tuning or held out (a mark the benchmark's run does not read: it
// runs every case); a case kept into it from another owner is a copy.
type Benchmark struct {
	App           string    `json:"app"`
	Name          string    `json:"name"`
	Note          string    `json:"note,omitempty"`
	EveryRevision bool      `json:"every_revision,omitempty"`
	Bands         Bands     `json:"bands"`
	UpdatedAt     time.Time `json:"updated_at"`
	UpdatedBy     string    `json:"updated_by,omitempty"`
}

// Bands are a benchmark's two thresholds on its score: good at or above
// Good, acceptable at or above Acceptable, poor below.
type Bands struct {
	Good       float64 `json:"good"`
	Acceptable float64 `json:"acceptable"`
}

// DefaultBands are a benchmark's bands when its put gives none.
func DefaultBands() Bands { return Bands{Good: 0.85, Acceptable: 0.70} }

// The bands a score reads as (Bands.Of).
const (
	BandGood       = "good"
	BandAcceptable = "acceptable"
	BandPoor       = "poor"
)

// Of is the band of score.
func (b Bands) Of(score float64) string {
	switch {
	case score >= b.Good:
		return BandGood
	case score >= b.Acceptable:
		return BandAcceptable
	}
	return BandPoor
}

func (b Bands) details() []domain.Detail {
	ok := func(f float64) bool { return f >= 0 && f <= 1 && !math.IsNaN(f) }
	switch {
	case !ok(b.Good) || !ok(b.Acceptable):
		return []domain.Detail{domain.FieldDetail("bands", "range", "a band is a score from 0 to 1")}
	case b.Acceptable > b.Good:
		return []domain.Detail{domain.FieldDetail("bands.acceptable", "range.max", "acceptable is at or below good")}
	}
	return nil
}

// UTC is the benchmark with its time in UTC.
func (b Benchmark) UTC() Benchmark { b.UpdatedAt = b.UpdatedAt.UTC(); return b }

// HoldoutPolicy is an experiment's default holdout: the share of the
// cases kept into it held out (0 to under 1; 0 holds none) and the seed
// that picks them. A case is held out by its own id and the seed alone
// (Held), so keeping a case never moves another in or out; one case can
// be flipped (Case.Holdout).
type HoldoutPolicy struct {
	Share float64 `json:"share,omitempty"`
	Seed  int64   `json:"seed,omitempty"`
}

// Held says the policy holds case id out.
func (p HoldoutPolicy) Held(id string) bool {
	if p.Share <= 0 {
		return false
	}
	h := fnv.New64a()
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(p.Seed))
	_, _ = h.Write(b[:])
	_, _ = h.Write([]byte(id))
	// the hash mixed (splitmix64's finalizer), so ids alike draw apart
	x := h.Sum64()
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return float64(x)/math.MaxUint64 < p.Share
}

func (p HoldoutPolicy) details(field string) []domain.Detail {
	if s := p.Share; s < 0 || s >= 1 || math.IsNaN(s) {
		return []domain.Detail{domain.FieldDetail(field+".share", "range", "the share held out: from 0 (none) to under 1")}
	}
	return nil
}

// BenchmarkBody is what PUT /benchmarks/{name} takes (Bands nil: the
// defaults).
type BenchmarkBody struct {
	Note          string `json:"note"`
	EveryRevision bool   `json:"every_revision"`
	Bands         *Bands `json:"bands"`
}

// PutBenchmark writes app's benchmark: a new one, or its note, flag and
// bands replaced (its cases are the ones it owns).
func (m *Module) PutBenchmark(ctx context.Context, app, by, name string, b BenchmarkBody) (Benchmark, error) {
	bm := Benchmark{App: app, Name: name, Note: strings.TrimSpace(b.Note), EveryRevision: b.EveryRevision, Bands: DefaultBands(), UpdatedBy: by, UpdatedAt: m.d.Clock.Now().UTC()}
	if b.Bands != nil {
		bm.Bands = *b.Bands
	}
	ds := bm.Bands.details()
	if !ValidHandle(name) {
		ds = append(ds, domain.FieldDetail("name", "format", "a benchmark's name: "+handleRule))
	}
	if len(bm.Note) > MaxNoteBytes {
		ds = append(ds, domain.FieldDetail("note", "too_large", fmt.Sprintf("at most %d bytes", MaxNoteBytes)))
	}
	if len(ds) > 0 {
		return Benchmark{}, domain.Invalid("the benchmark is malformed", ds...)
	}
	if err := m.d.Store.PutBenchmark(ctx, bm); err != nil {
		return Benchmark{}, err
	}
	return bm, nil
}

// GetBenchmark is one benchmark of app.
func (m *Module) GetBenchmark(ctx context.Context, app, name string) (Benchmark, error) {
	return m.d.Store.GetBenchmark(ctx, app, name)
}

// ListBenchmarks is app's benchmarks by name.
func (m *Module) ListBenchmarks(ctx context.Context, app string) ([]Benchmark, error) {
	return m.d.Store.ListBenchmarks(ctx, app)
}

// DeleteBenchmark removes app's benchmark with the cases it owns (each
// prefix file with the last case holding it); its runs stay.
func (m *Module) DeleteBenchmark(ctx context.Context, app, name string) error {
	if _, err := m.d.Store.GetBenchmark(ctx, app, name); err != nil {
		return err
	}
	if err := m.deleteCases(ctx, app, CaseFilter{Benchmark: name}); err != nil {
		return err
	}
	return m.d.Store.DeleteBenchmark(ctx, app, name)
}

// BenchmarkPoint is one revision in a benchmark's history, keyed by
// (benchmark, revision): the newest run that scored the revision (done,
// with an arm of it; else the newest in flight or ended without a score,
// its status saying how it stands), when, its status, the revision's
// score (the mean of every grade over its arm's cells) and band, per eval
// its mean, count and judging cost, and what its arm cost. The comparison
// with the serving revision is read from the history: its point.
type BenchmarkPoint struct {
	Run        string             `json:"run"`
	Revision   int                `json:"revision"`
	At         time.Time          `json:"at"`
	Status     RunStatus          `json:"status"`
	Score      *MeanN             `json:"score"`
	Band       string             `json:"band,omitempty"`
	Evals      []BenchmarkReading `json:"evals"`
	CostMicros int64              `json:"cost_micros"`
}

// BenchmarkReading is one eval's word on a revision in a benchmark run:
// its grade ({mean, n}) and judging cost.
type BenchmarkReading struct {
	Eval       string `json:"eval"`
	Grade      MeanN  `json:"grade"`
	CostMicros int64  `json:"cost_micros"`
}

func inFlight(r Run) bool { return r.Status == RunPlanned || r.Status == RunRunning }

// scored is the run that scored a revision: the newest done, else the
// newest.
func scored(runs []Run) Run {
	for _, r := range runs {
		if r.Status == RunDone {
			return r
		}
	}
	return runs[0]
}

// pointOf is revision rev's point in benchmark b's history from run r.
func pointOf(b Benchmark, r Run, rev int) BenchmarkPoint {
	p := BenchmarkPoint{Run: r.ID, Revision: rev, At: r.CreatedAt, Status: r.Status, Evals: []BenchmarkReading{}}
	var s Summary
	if len(r.Summary) == 0 || jsonUnmarshal(r.Summary, &s) != nil {
		return p
	}
	for _, a := range s.Arms {
		if a.Revision != rev {
			continue
		}
		p.CostMicros = a.CostMicros
		if a.Score != nil {
			p.Score, p.Band = &MeanN{Mean: *a.Score, N: a.Graded}, b.Bands.Of(*a.Score)
		}
		for _, e := range a.Evals {
			p.Evals = append(p.Evals, BenchmarkReading{Eval: e.Eval, Grade: MeanN{Mean: e.Mean, N: e.Count}, CostMicros: e.CostMicros})
		}
		break
	}
	return p
}

// Heatmap is app's benchmarks × its last revisions in one call: the
// revisions, newest first, the serving one marked (the one the latest
// label names), per benchmark its cells, and the newest revision's
// profile (its cells' bands counted).
type Heatmap struct {
	Revisions []HeatRevision `json:"revisions"`
	Serving   int            `json:"serving"`
	Rows      []HeatRow      `json:"rows"`
	Newest    HeatProfile    `json:"newest"`
}

// HeatRevision is one column of the heat map.
type HeatRevision struct {
	Revision int  `json:"revision"`
	Serving  bool `json:"serving,omitempty"`
}

// HeatProfile is one revision's cells counted by band and state: the
// benchmarks good, acceptable and poor on it, running, and not run.
type HeatProfile struct {
	Revision   int `json:"revision"`
	Good       int `json:"good"`
	Acceptable int `json:"acceptable"`
	Poor       int `json:"poor"`
	Running    int `json:"running"`
	NotRun     int `json:"not_run"`
}

// HeatRow is one benchmark's row of the heat map: its name, note, flag and
// bands, and a cell per revision (Heatmap.Revisions' order).
type HeatRow struct {
	Benchmark     string     `json:"benchmark"`
	Note          string     `json:"note,omitempty"`
	EveryRevision bool       `json:"every_revision,omitempty"`
	Bands         Bands      `json:"bands"`
	Cells         []HeatCell `json:"cells"`
}

// HeatCell is a benchmark on one revision: its state (not_run: no run has
// measured it; running: a run of it is in flight; done: a run measured
// it), the score and band of the newest done run (Run) when one did.
type HeatCell struct {
	Revision int    `json:"revision"`
	State    string `json:"state"`
	Run      string `json:"run,omitempty"`
	Score    *MeanN `json:"score,omitempty"`
	Band     string `json:"band,omitempty"`
}

// The heat map's cell states.
const (
	CellNotRun  = "not_run"
	CellRunning = "running"
	CellDone    = "done"
)

// The heat map's revisions: 10 by default, at most 50.
const (
	DefaultHeatRevisions = 10
	MaxHeatRevisions     = 50
)
