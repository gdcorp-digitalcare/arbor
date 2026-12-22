package quality

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Monitor is a binding of evals to live sessions (docs/2026-11-08-design-eval-v2.md
// §3, §4 "When a monitor grades"): which sessions (Filter: the ingress
// they arrived through, the revision they pinned, their partition, their
// labels), how many of the matches are graded (Sample: a rate from 0 to
// 1 and a ceiling of grades per hour, both decided at grading time, after
// the match, so what was matched and what was not graded are counted),
// the evals it runs, and when a match is graded (Trigger). It is the
// app's, named by its id, on or off; an off monitor follows nothing new
// and records nothing.
type Monitor struct {
	App       string        `json:"app"`
	ID        string        `json:"id"`
	Name      string        `json:"name,omitempty"`
	Note      string        `json:"note,omitempty"`
	On        bool          `json:"on"`
	Filter    MonitorFilter `json:"filter"`
	Sample    Sample        `json:"sample"`
	Evals     []string      `json:"evals"`
	Trigger   Trigger       `json:"trigger"`
	CreatedAt time.Time     `json:"created_at"`
	CreatedBy string        `json:"created_by,omitempty"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// MonitorFilter is which live sessions a monitor follows: each field set
// narrows (none: every live session of the app). Ingress, Revision and
// Partition are read at the session's open; Labels as the session goes:
// a match counts once every label the filter names holds the value it
// names (set at the open, or by a step before the match completed).
type MonitorFilter struct {
	Ingress   string            `json:"ingress,omitempty"`
	Revision  int               `json:"revision,omitempty"`
	Partition string            `json:"partition,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// Sample is how many matches a monitor grades: Rate the share (0 to 1),
// Ceiling the most grades an hour (0: none), both decided when a grade
// would be taken.
type Sample struct {
	Rate    float64 `json:"rate"`
	Ceiling int     `json:"ceiling,omitempty"`
}

// Trigger is when a match is graded: on the match (the window is
// complete), after a duration since the match, when the session has been
// quiet for a duration (no row), or at the session's close. A session
// that closes first is graded at its close; nothing waits on a closed
// session.
type Trigger struct {
	Kind     string          `json:"kind"`
	Duration domain.Duration `json:"duration,omitempty"`
}

// The triggers.
const (
	TriggerOnMatch = "on_match"
	TriggerAfter   = "after"
	TriggerQuiet   = "quiet"
	TriggerAtClose = "at_close"
)

// Delayed says the trigger grades later than the match: its matches are
// due grades (counted due).
func (t Trigger) Delayed() bool { return t.Kind != TriggerOnMatch }

// Admits says the filter takes a session at its open: of revision rev, in
// partition, through ingress (its labels are read as it goes, LabelsHold).
func (f MonitorFilter) Admits(rev int, partition, ingress string) bool {
	return (f.Revision == 0 || f.Revision == rev) && (f.Partition == "" || f.Partition == partition) && (f.Ingress == "" || f.Ingress == ingress)
}

// LabelsHold says every label the filter names holds its value in labels.
func (f MonitorFilter) LabelsHold(labels map[string]string) bool {
	for k, v := range f.Labels {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// UTC is the monitor with its times in UTC.
func (m Monitor) UTC() Monitor {
	m.CreatedAt, m.UpdatedAt = m.CreatedAt.UTC(), m.UpdatedAt.UTC()
	return m
}

// CodeMonitorNotFound is the store's answer for a monitor the app does not
// have.
const CodeMonitorNotFound = "not_found.quality_monitor"

// MonitorNotFound is that error.
func MonitorNotFound(id string) error { return domain.NotFound("quality_monitor", id) }

// MonitorBody is a monitor as written (PUT …/monitors/{id}): every field
// but On replaces what the monitor had; On (nil) keeps it (a new monitor
// is on), Sample.Rate (nil) is 1.
type MonitorBody struct {
	Name    string        `json:"name"`
	Note    string        `json:"note"`
	On      *bool         `json:"on"`
	Filter  MonitorFilter `json:"filter"`
	Sample  SampleBody    `json:"sample"`
	Evals   []string      `json:"evals"`
	Trigger Trigger       `json:"trigger"`
}

// SampleBody is a sample as written: a rate (nil: 1) and a ceiling.
type SampleBody struct {
	Rate    *float64 `json:"rate"`
	Ceiling int      `json:"ceiling"`
}

// The monitor's limits.
const (
	MaxMonitorEvals = 64
	MaxCeiling      = 1_000_000
)

// PutMonitor writes app's monitor id as b says, by its author: a new one,
// or the one it has with every field replaced (On kept unless b gives
// it). Every eval it names must be one of the app's.
func (m *Module) PutMonitor(ctx context.Context, app, by, id string, b MonitorBody) (Monitor, error) {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	if !ValidHandle(id) {
		add("id", "format", "a monitor's id: "+handleRule)
	}
	now := m.d.Clock.Now().UTC()
	mo := Monitor{App: app, ID: id, Name: strings.TrimSpace(b.Name), Note: strings.TrimSpace(b.Note), On: true, Filter: b.Filter,
		Trigger: b.Trigger, CreatedAt: now, CreatedBy: by, UpdatedAt: now}
	prev, err := m.d.Store.GetMonitor(ctx, app, id)
	switch {
	case err == nil:
		mo.On, mo.CreatedAt, mo.CreatedBy = prev.On, prev.CreatedAt, prev.CreatedBy
	case !domain.HasCode(err, CodeMonitorNotFound):
		return Monitor{}, err
	}
	if b.On != nil {
		mo.On = *b.On
	}
	if len(mo.Name) > MaxNameBytes {
		add("name", "too_large", fmt.Sprintf("at most %d bytes", MaxNameBytes))
	}
	if len(mo.Note) > MaxNoteBytes {
		add("note", "too_large", fmt.Sprintf("at most %d bytes", MaxNoteBytes))
	}
	mo.Sample = Sample{Rate: 1, Ceiling: b.Sample.Ceiling}
	if b.Sample.Rate != nil {
		mo.Sample.Rate = *b.Sample.Rate
	}
	if r := mo.Sample.Rate; r < 0 || r > 1 || math.IsNaN(r) {
		add("sample.rate", "range", "the share of matches graded: 0 to 1")
	}
	if c := mo.Sample.Ceiling; c < 0 || c > MaxCeiling {
		add("sample.ceiling", "range", fmt.Sprintf("the most grades an hour: 0 (none) to %d", MaxCeiling))
	}
	f := &mo.Filter
	f.Ingress, f.Partition = strings.TrimSpace(f.Ingress), strings.TrimSpace(f.Partition)
	if f.Revision < 0 {
		add("filter.revision", "range.min", "a revision is 1 or more")
	}
	if f.Partition != "" && !domain.ValidPartition(f.Partition) {
		add("filter.partition", "format.partition", "a partition matches "+domain.PartitionPattern)
	}
	for _, k := range sortedKeys(f.Labels) {
		if strings.TrimSpace(k) == "" {
			add("filter.labels", "format", "a label has a key")
		}
	}
	if len(f.Labels) == 0 {
		f.Labels = nil
	}
	switch mo.Trigger.Kind {
	case TriggerOnMatch, TriggerAtClose:
		if mo.Trigger.Duration != 0 {
			add("trigger.duration", "forbidden", "only after and quiet take a duration")
		}
	case TriggerAfter, TriggerQuiet:
		if mo.Trigger.Duration <= 0 {
			add("trigger.duration", "required", "how long: a duration (24h, 2h)")
		}
	case "":
		add("trigger.kind", "required", "on_match | after | quiet | at_close")
	default:
		add("trigger.kind", "enum", "on_match | after | quiet | at_close")
	}
	mo.Evals = []string{}
	switch {
	case len(b.Evals) == 0:
		add("evals", "required", "the evals the monitor runs")
	case len(b.Evals) > MaxMonitorEvals:
		add("evals", "too_large", fmt.Sprintf("at most %d evals", MaxMonitorEvals))
	}
	for i, name := range b.Evals {
		name = strings.TrimSpace(name)
		field := fmt.Sprintf("evals[%d]", i)
		if slices.Contains(mo.Evals, name) {
			add(field, "duplicate", "eval "+name+" is named twice")
			continue
		}
		if _, err := m.d.Store.GetEval(ctx, app, name, 0); domain.HasCode(err, CodeEvalNotFound) {
			add(field, "unknown", "app "+app+" has no eval "+name)
		} else if err != nil {
			return Monitor{}, err
		}
		mo.Evals = append(mo.Evals, name)
	}
	if len(ds) > 0 {
		return Monitor{}, domain.Invalid("the monitor is malformed", ds...)
	}
	if err := m.d.Store.PutMonitor(ctx, mo); err != nil {
		return Monitor{}, err
	}
	return mo, nil
}

// GetMonitor is one monitor of app.
func (m *Module) GetMonitor(ctx context.Context, app, id string) (Monitor, error) {
	return m.d.Store.GetMonitor(ctx, app, id)
}

// ListMonitors is app's monitors, by id.
func (m *Module) ListMonitors(ctx context.Context, app string) ([]Monitor, error) {
	return m.d.Store.ListMonitors(ctx, app)
}

// DeleteMonitor removes app's monitor: the sessions it followed are
// followed no more by it, its due grades are dropped when they come due,
// and its grades, its matches and its counters stay.
func (m *Module) DeleteMonitor(ctx context.Context, app, id string) error {
	return m.d.Store.DeleteMonitor(ctx, app, id)
}

// SetMonitorOn turns app's monitor on or off.
func (m *Module) SetMonitorOn(ctx context.Context, app, id string, on bool) (Monitor, error) {
	mo, err := m.d.Store.GetMonitor(ctx, app, id)
	if err != nil {
		return Monitor{}, err
	}
	if mo.On == on {
		return mo, nil
	}
	mo.On, mo.UpdatedAt = on, m.d.Clock.Now().UTC()
	if err := m.d.Store.PutMonitor(ctx, mo); err != nil {
		return Monitor{}, err
	}
	return mo, nil
}
