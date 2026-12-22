package quality

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// Case is a kept slice (docs/2026-11-08-design-eval-v2.md §3): the ledger up to the
// slice's start as a prefix (the module's archive file, Origin), the slice
// itself as the original outcome with its grades (Slice, Grades: what the
// evals said of it where it happened), the intercepts the replay gets
// (domain.Intercept: those the probe it was kept from ran with), a
// scenario note, a seed, a feed, an until (the slice's extent by default),
// and where it came from (Source). It has exactly one owner, an
// experiment or a benchmark (keeping it into another copies the row; the
// prefix, stored by its hash, is shared), and an experiment's case is
// tuning or held out (Holdout, the console's confirmation: never replayed
// while the experiment iterates, graded once by its holdout run).
// Immutable but for its holdout; deleted explicitly, or with its owner.
type Case struct {
	ID         string             `json:"id"`
	App        string             `json:"app"`
	Name       string             `json:"name"`
	Experiment string             `json:"experiment,omitempty"`
	Benchmark  string             `json:"benchmark,omitempty"`
	Holdout    bool               `json:"holdout,omitempty"`
	Regression bool               `json:"regression,omitempty"`
	Origin     Origin             `json:"origin"`
	Slice      *match.Slice       `json:"slice,omitempty"`
	Grades     []Grade            `json:"grades,omitempty"`
	Intercepts []domain.Intercept `json:"intercepts,omitempty"`
	Scenario   string             `json:"scenario,omitempty"`
	Seed       *int64             `json:"seed,omitempty"`
	Feed       Feed               `json:"feed"`
	Until      Until              `json:"until"`
	Source     *Source            `json:"source,omitempty"`
	CreatedAt  time.Time          `json:"created_at"`
	CreatedBy  string             `json:"created_by,omitempty"`
	// Transcript is the original as it stood when the case was cut, as a
	// judge reads it (match.Transcript: its slice, else everything past
	// its point, the window marked), at most MaxKeptTranscript bytes; ""
	// a fresh start's, or an original the node could not read. A cell
	// shows it once the original is gone.
	Transcript string `json:"transcript,omitempty"`
}

// Source is where a case came from: the probe it was kept from, the case
// it was copied from (kept into another owner), the grade that found it
// (an eval's version, the session and the slice's start), or the hit
// finding matches answered (KeepHit).
type Source struct {
	Probe string    `json:"probe,omitempty"`
	Case  string    `json:"case,omitempty"`
	Grade *GradeRef `json:"grade,omitempty"`
	Hit   *HitRef   `json:"hit,omitempty"`
}

// CaseFilter narrows ListCases: one experiment's or one benchmark's cases
// ("" any).
type CaseFilter struct {
	Experiment string
	Benchmark  string
}

// Matches says the filter holds c (what every store applies).
func (f CaseFilter) Matches(c Case) bool {
	return (f.Experiment == "" || c.Experiment == f.Experiment) && (f.Benchmark == "" || c.Benchmark == f.Benchmark)
}

// Owner names the owner a case is kept into: an experiment or a benchmark
// (exactly one), and the marks it is kept with (CaseMarks; unset, the
// owner's defaults: an experiment's holdout policy, a benchmark's tuning,
// no regression).
type Owner struct {
	Experiment string `json:"experiment"`
	Benchmark  string `json:"benchmark"`
	CaseMarks
}

// CaseMarks are the fields of a case that change (each nil: kept):
// Holdout (held out, or tuning) and Regression (a benchmark's case kept as
// the check of a fixed bug; an experiment's case is never one).
type CaseMarks struct {
	Holdout    *bool `json:"holdout,omitempty"`
	Regression *bool `json:"regression,omitempty"`
}

// Apply is c with the marks k gives.
func (k CaseMarks) Apply(c Case) Case {
	if k.Holdout != nil {
		c.Holdout = *k.Holdout
	}
	if k.Regression != nil {
		c.Regression = *k.Regression
	}
	return c
}

// GradeRef names a grade: its eval and version, its session and its
// slice's start (Grade.Key's parts).
type GradeRef struct {
	Eval    string `json:"eval"`
	Version int    `json:"version"`
	Session string `json:"session"`
	From    int64  `json:"from"`
}

// Fired says the original's grades hold one of eval: the eval fired on
// the case where it happened.
func (c Case) Fired(eval string) bool {
	return slices.ContainsFunc(c.Grades, func(g Grade) bool { return g.Eval == eval })
}

// UTC is the case with its times in UTC.
func (c Case) UTC() Case {
	c.CreatedAt = c.CreatedAt.UTC()
	if c.Grades != nil {
		c.Grades = slices.Clone(c.Grades)
		for i := range c.Grades {
			c.Grades[i] = c.Grades[i].UTC()
		}
	}
	return c
}

// normalize checks the case as written and puts it in its stored form
// (defaults filled, JSON compacted); the details name the fields at fault.
// The intercepts are checked for shape only: whether a row names what the
// definition has is the replay's to check, against the arm it runs under.
func (c *Case) normalize() []domain.Detail {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	c.Name = strings.TrimSpace(c.Name)
	switch {
	case c.Name == "":
		add("name", "required", "a case has a name")
	case len(c.Name) > MaxNameBytes:
		add("name", "too_large", fmt.Sprintf("at most %d bytes", MaxNameBytes))
	}
	if len(c.Scenario) > MaxScenarioBytes {
		add("scenario", "too_large", fmt.Sprintf("at most %d bytes", MaxScenarioBytes))
	}
	if c.Origin.App != "" {
		add("origin.app", "forbidden", "the node records the app a prefix first came from")
	}
	if c.Origin.Partition != "" {
		if !c.Origin.Fresh() {
			add("origin.partition", "forbidden", "a case from a prefix runs where the prefix is imported: a partition is a fresh start's")
		} else if !domain.ValidPartition(c.Origin.Partition) {
			add("origin.partition", "format.partition", "a partition matches "+domain.PartitionPattern)
		}
	}
	if s := c.Slice; s != nil {
		switch {
		case c.Origin.Fresh():
			add("slice", "forbidden", "a slice is of a session: a fresh start has none")
		case s.From < 1 || s.To < s.From:
			add("slice", "range", "a slice runs from a ledger position (1 or more) to one at or after it")
		case s.Fork < 0 || s.Fork >= s.From:
			add("slice.fork", "range", "the fork point is before the slice's start")
		}
	}
	for i, in := range c.Intercepts {
		at := fmt.Sprintf("intercepts[%d]", i)
		cut, err := domain.ParseCutpoint(in.Cutpoint)
		if err != nil {
			add(at+".cutpoint", "format", domain.As(err).Reason)
			continue
		}
		c.Intercepts[i].Cutpoint = cut.String()
		if strings.TrimSpace(in.Mode) == "" {
			add(at+".mode", "required", "a row names the mode that answers its calls")
		}
		for j, v := range in.Values {
			cv, ok := compact(v)
			if !ok {
				add(fmt.Sprintf("%s.values[%d]", at, j), "format", "not JSON")
				continue
			}
			c.Intercepts[i].Values[j] = cv
		}
	}
	switch c.Feed.Kind {
	case "":
		c.Feed.Kind = FeedRecorded
		if len(c.Feed.Items) > 0 {
			c.Feed.Kind = FeedGiven
		}
	case FeedRecorded, FeedGiven, FeedSimulated:
	default:
		add("feed.kind", "enum", "recorded | given | simulated")
	}
	switch {
	case c.Feed.Kind == FeedGiven && len(c.Feed.Items) == 0:
		add("feed.items", "required", "a given feed has its items")
	case c.Feed.Kind == FeedRecorded && len(c.Feed.Items) > 0:
		add("feed.items", "forbidden", "only a given or a simulated feed has items")
	case len(c.Feed.Items) > MaxFeedItems:
		add("feed.items", "too_large", fmt.Sprintf("at most %d items", MaxFeedItems))
	}
	c.Feed.Persona, c.Feed.Goal = strings.TrimSpace(c.Feed.Persona), strings.TrimSpace(c.Feed.Goal)
	c.Feed.Participant = strings.TrimSpace(c.Feed.Participant)
	if c.Feed.Kind == FeedSimulated {
		switch {
		case c.Feed.Persona == "":
			add("feed.persona", "required", "a simulated user plays a persona")
		case len(c.Feed.Persona) > MaxPersonaBytes:
			add("feed.persona", "too_large", fmt.Sprintf("at most %d bytes", MaxPersonaBytes))
		}
		switch {
		case c.Feed.Goal == "":
			add("feed.goal", "required", "a simulated user pursues a goal")
		case len(c.Feed.Goal) > MaxGoalBytes:
			add("feed.goal", "too_large", fmt.Sprintf("at most %d bytes", MaxGoalBytes))
		}
		switch {
		case c.Feed.Turns == 0:
			c.Feed.Turns = DefaultTurns
		case c.Feed.Turns < 1 || c.Feed.Turns > MaxTurns:
			add("feed.turns", "range", fmt.Sprintf("the user's messages: 1 to %d (%d by default)", MaxTurns, DefaultTurns))
		}
		if len(c.Feed.Participant) > MaxNameBytes {
			add("feed.participant", "too_large", fmt.Sprintf("at most %d bytes", MaxNameBytes))
		}
	} else {
		for _, f := range []struct {
			field string
			set   bool
		}{{"feed.persona", c.Feed.Persona != ""}, {"feed.goal", c.Feed.Goal != ""}, {"feed.turns", c.Feed.Turns != 0}, {"feed.participant", c.Feed.Participant != ""}} {
			if f.set {
				add(f.field, "forbidden", "only a simulated feed has a persona, a goal, turns and a participant")
			}
		}
	}
	for i, it := range c.Feed.Items {
		cv, ok := compact(it)
		if !ok {
			add(fmt.Sprintf("feed.items[%d]", i), "format", "not JSON")
			continue
		}
		if _, err := ParseGiven(cv); err != nil {
			add(fmt.Sprintf("feed.items[%d]", i), "format", domain.As(err).Reason)
			continue
		}
		c.Feed.Items[i] = cv
	}
	if c.Feed.Kind == FeedRecorded && c.Origin.Fresh() {
		add("feed.kind", "invalid", "a fresh start has no record to feed from: give the items")
	}
	if c.Until.Kind == "" {
		c.Until.Kind = UntilReply
	}
	switch c.Until.Kind {
	case UntilSteps:
		if c.Until.Steps < 1 {
			add("until.steps", "range.min", "steps: 1 or more")
		}
	case UntilReply, UntilTurn:
		if c.Until.Steps < 0 {
			add("until.steps", "range.min", "a backstop of 1 or more steps, or 0 for the run's")
		}
	case UntilRest, UntilClose, UntilNone:
		if c.Until.Steps != 0 {
			add("until.steps", "forbidden", "only steps, reply and turn take steps")
		}
	default:
		add("until.kind", "enum", "steps | reply | turn | rest | close | none")
	}
	return ds
}

// CaseBody is what POST /cases takes: a case as written. Origin is a fresh
// start ({} or {partition}), a prefix the app holds ({prefix}) or a session
// to capture one from ({session, at}: at a ledger position, 0 its head).
// Slice, given, is the original's slice in that session (its fork point
// the origin's at: the prefix is cut there); its grades are the ones the
// app's evals took of it, and the until defaults to its extent.
type CaseBody struct {
	Owner
	Name       string             `json:"name"`
	Origin     Origin             `json:"origin"`
	Slice      *match.Slice       `json:"slice"`
	Intercepts []domain.Intercept `json:"intercepts"`
	Scenario   string             `json:"scenario"`
	Seed       *int64             `json:"seed"`
	Feed       Feed               `json:"feed"`
	Until      Until              `json:"until"`
	// Hit, in place of an origin and a slice, keeps a hit: the slice an
	// eval found (or a slice from:to) of a session (KeepHit).
	Hit *HitRef `json:"hit"`
}

// KeepHit keeps a hit of finding matches as a case of the owner o names:
// the slice the hit names (its eval's moment there, or from:to cut at the
// write before it), its prefix captured at the slice's fork point as a
// case's is, the tool calls its window records as stubs answering from the
// record (unless c names its own intercepts), the original's grades, the
// until its extent by default, its source the hit; named for the hit when
// c names none.
func (m *Module) KeepHit(ctx context.Context, app, by string, o Owner, c Case, h HitRef) (Case, error) {
	if c.Origin != (Origin{}) || c.Slice != nil {
		return Case{}, domain.Invalid("a hit is the case's origin and slice", domain.FieldDetail("origin", "forbidden", "a hit or an origin, not both"))
	}
	s, snap, err := m.sliceOfHit(ctx, app, h)
	if err != nil {
		return Case{}, err
	}
	c.App, c.ID, c.CreatedBy = app, m.d.IDs.NewID(), by
	c.CreatedAt = m.d.Clock.Now().UTC()
	c.Grades = nil
	c.Origin, c.Slice = Origin{Session: h.Session, At: s.Fork}, &s
	if len(c.Intercepts) == 0 {
		c.Intercepts = recordedIntercepts(snap, s)
	}
	if strings.TrimSpace(c.Name) == "" {
		c.Name = fmt.Sprintf("%s %d..%d", h.Session, s.From, s.To)
		if h.Eval != "" {
			c.Name = h.Eval + ": " + c.Name
		}
	}
	if err := m.own(ctx, app, o, &c); err != nil {
		return Case{}, err
	}
	c.Source = &Source{Hit: &HitRef{Eval: h.Eval, Session: h.Session, From: s.From, To: s.To}}
	out, err := m.cutCase(ctx, app, by, c)
	if err != nil {
		return Case{}, err
	}
	return out, nil
}

// CreateCase writes a new case of app by its author: c as written (its id,
// app and time are the module's). An origin naming a session captures the
// prefix there (at: a position, 0 the session's head), or reuses the file
// of a case cut at the same point; one naming a prefix must name a file
// the app holds. A slice of the session takes the original's grades of it
// (the grades the app's evals hold of the session starting there) and,
// when no until is given, the until of its extent (the steps from its fork
// point to its end). The case is the owner's o names: an experiment's
// held out as its policy holds a case by default.
func (m *Module) CreateCase(ctx context.Context, app, by string, o Owner, c Case) (Case, error) {
	c.App, c.ID, c.CreatedBy = app, m.d.IDs.NewID(), by
	c.CreatedAt = m.d.Clock.Now().UTC()
	c.Grades, c.Source = nil, nil
	if err := m.own(ctx, app, o, &c); err != nil {
		return Case{}, err
	}
	return m.cutCase(ctx, app, by, c)
}

// own makes c the owner's: o names exactly one experiment (open) or
// benchmark of app; an experiment's case is held out as its policy holds
// it by default, a benchmark's tuning; the marks o gives override those.
func (m *Module) own(ctx context.Context, app string, o Owner, c *Case) error {
	switch {
	case o.Experiment == "" && o.Benchmark == "":
		return domain.Invalid("a case has an owner", domain.FieldDetail("experiment", "required", "an experiment or a benchmark"))
	case o.Experiment != "" && o.Benchmark != "":
		return domain.Invalid("a case has one owner", domain.FieldDetail("experiment", "one_of", "an experiment or a benchmark, not both"))
	case o.Benchmark != "":
		if _, err := m.d.Store.GetBenchmark(ctx, app, o.Benchmark); err != nil {
			return err
		}
		c.Experiment, c.Benchmark, c.Holdout, c.Regression = "", o.Benchmark, false, false
		*c = o.Apply(*c)
		return nil
	}
	if o.Regression != nil && *o.Regression {
		return domain.Invalid("a regression check is a benchmark's case", domain.FieldDetail("regression", "forbidden", "an experiment's case is tuning or held out"))
	}
	e, err := m.d.Store.GetExperiment(ctx, app, o.Experiment)
	if err != nil {
		return err
	}
	if err := open(&e); err != nil {
		return err
	}
	c.Experiment, c.Benchmark, c.Holdout, c.Regression = e.ID, "", e.Holdout.Held(c.ID), false
	*c = o.Apply(*c)
	return nil
}

func (m *Module) cutCase(ctx context.Context, app, by string, c Case) (Case, error) {
	o := c.Origin
	var ds []domain.Detail
	switch {
	case o.Prefix != "" && o.Session != "":
		ds = append(ds, domain.FieldDetail("origin", "one_of", "a prefix or a session to capture one from, not both"))
	case o.Session == "" && o.At != 0:
		ds = append(ds, domain.FieldDetail("origin.at", "forbidden", "a position is a session's: name the session"))
	case o.At < 0:
		ds = append(ds, domain.FieldDetail("origin.at", "range.min", "a ledger position, or 0 for the session's head"))
	}
	if s := c.Slice; s != nil {
		switch {
		case o.Session == "" && o.Prefix != "":
			ds = append(ds, domain.FieldDetail("slice", "forbidden", "a slice is of the session the case is cut from: name it"))
		case o.Session == "":
		case o.At == 0:
			c.Origin.At, o.At = s.Fork, s.Fork
		case o.At != s.Fork:
			ds = append(ds, domain.FieldDetail("origin.at", "invalid", "a case with a slice is cut at the slice's fork point"))
		}
	}
	until := c.Until
	ds = append(ds, c.normalize()...)
	if len(ds) > 0 {
		return Case{}, domain.Invalid("the case is malformed", ds...)
	}
	if c.Slice != nil {
		grades, extent, err := m.original(ctx, app, o.Session, *c.Slice)
		if err != nil {
			return Case{}, err
		}
		c.Grades = grades
		if until == (Until{}) && extent > 0 {
			c.Until = Until{Kind: UntilSteps, Steps: extent}
		}
	}
	return m.writeCase(ctx, app, by, c)
}

// writeCase captures a case's prefix (or checks the one it names) and
// writes the case.
func (m *Module) writeCase(ctx context.Context, app, by string, c Case) (Case, error) {
	o := c.Origin
	var data []byte
	switch {
	case o.Session != "":
		digest, captured, err := m.capture(ctx, app, o.Session, o.At)
		if err != nil {
			return Case{}, err
		}
		c.Origin.Prefix, c.Origin.At, c.Origin.App, c.Origin.Partition, data = digest, captured.Head, captured.OriginApp, captured.OriginPartition, captured.Data
		if c.Transcript, err = m.originalTranscript(ctx, app, c); err != nil {
			return Case{}, err
		}
		// a prefix is one session's file: a case of another partition
		// holding it would keep it past this partition's erase
		holders, err := m.d.Store.CasesWithPrefix(ctx, app, digest)
		if err != nil {
			return Case{}, err
		}
		for _, id := range holders {
			h, err := m.d.Store.GetCase(ctx, app, id)
			if err != nil {
				return Case{}, err
			}
			if h.Origin.Partition != c.Origin.Partition || h.Origin.App != c.Origin.App {
				return Case{}, domain.Internal("quality: the prefix "+digest+" is held by a case of another partition", nil)
			}
		}
	case o.Prefix != "":
		// the origin of a file named by its digest is the origin of the
		// cases holding it: a file no case holds names none, and is refused
		if _, err := m.d.Blobs.Stat(ctx, Home(app), blobRef(o.Prefix)); err != nil {
			if domain.HasCode(err, "not_found") {
				return Case{}, domain.Invalid("the app holds no such prefix", domain.FieldDetail("origin.prefix", "unknown", "no prefix "+o.Prefix))
			}
			return Case{}, err
		}
		holders, err := m.d.Store.CasesWithPrefix(ctx, app, o.Prefix)
		if err != nil {
			return Case{}, err
		}
		if len(holders) == 0 {
			return Case{}, domain.Invalid("no case of the app holds that prefix, so its origin is not known", domain.FieldDetail("origin.prefix", "unknown", "no case holds prefix "+o.Prefix))
		}
		h, err := m.d.Store.GetCase(ctx, app, holders[0])
		if err != nil {
			return Case{}, err
		}
		c.Origin.App, c.Origin.Partition = h.Origin.App, h.Origin.Partition
	}
	if err := m.d.Store.CreateCase(ctx, c); err != nil {
		return Case{}, err
	}
	// a delete of the last case holding the file may have raced this one:
	// the case holds its file
	if data != nil {
		if _, err := m.d.Blobs.Stat(ctx, Home(app), blobRef(c.Origin.Prefix)); domain.HasCode(err, "not_found") {
			if _, err := m.d.Blobs.Put(ctx, Home(app), domain.ArchiveMime, data, by, c.CreatedAt); err != nil {
				return Case{}, err
			}
		}
	}
	return c, nil
}

// original is what the app's evals said of a slice of session: the grades
// they hold of it (each eval's grade whose slice starts where the slice
// does, of its latest version holding one), and the slice's extent (the
// steps from its fork point to its end, every actor's) when the node can
// read the session (0 when it cannot: the until is then the caller's).
func (m *Module) original(ctx context.Context, app, session string, s match.Slice) ([]Grade, int64, error) {
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return nil, 0, err
	}
	var grades []Grade
	for _, e := range evals {
		gs, err := m.d.Store.ListGrades(ctx, app, e.Name, GradeFilter{Session: session})
		if err != nil {
			return nil, 0, err
		}
		for _, g := range gs {
			if g.Slice.From == s.From && g.Run == "" {
				grades = append(grades, g)
				break // newest first: the latest version's
			}
		}
	}
	var extent int64
	if m.d.Host != nil {
		rd, err := m.d.Host.Snapshot(ctx, session)
		switch {
		case err == nil && rd.Snapshot.Session.App != app:
			return nil, 0, domain.NotFound("session", session)
		case err == nil:
			for _, x := range rd.Snapshot.Entries {
				if x.Entry == domain.EntryStep && x.Pos > s.Fork && x.Pos <= s.To {
					extent++
				}
			}
		case !domain.HasCode(err, "not_found"):
			return nil, 0, err
		}
	}
	return grades, extent, nil
}

// capture is the prefix of session at at: the file of a case cut there
// when the app holds one, else the session archived to at and stored.
func (m *Module) capture(ctx context.Context, app, session string, at int64) (string, Captured, error) {
	if at > 0 {
		prev, ok, err := m.d.Store.CaseAt(ctx, app, session, at)
		if err != nil {
			return "", Captured{}, err
		}
		if ok {
			if _, err := m.d.Blobs.Stat(ctx, Home(app), blobRef(prev.Origin.Prefix)); err == nil {
				return prev.Origin.Prefix, Captured{App: app, OriginApp: prev.Origin.App, OriginPartition: prev.Origin.Partition, Head: at}, nil
			} else if !domain.HasCode(err, "not_found") {
				return "", Captured{}, err
			}
		}
	}
	got, err := m.d.Archiver.Archive(ctx, session, at)
	if err != nil {
		return "", Captured{}, err
	}
	if got.App != app {
		return "", Captured{}, domain.NotFound("session", session)
	}
	if len(got.Data) == 0 {
		return "", Captured{}, domain.Internal("quality: the archive of "+session+" is empty", nil)
	}
	digest := Digest(got.Data)
	art, err := m.d.Blobs.Put(ctx, Home(app), domain.ArchiveMime, got.Data, "quality", m.d.Clock.Now().UTC())
	if err != nil {
		return "", Captured{}, err
	}
	if art.Ref != blobRef(digest) {
		return "", Captured{}, domain.Internal("quality: the blob store named the prefix "+art.Ref+", not by its digest "+digest, nil)
	}
	return digest, got, nil
}

// GetCase is one case of app.
func (m *Module) GetCase(ctx context.Context, app, id string) (Case, error) {
	return m.d.Store.GetCase(ctx, app, id)
}

// ListCases is app's cases, oldest first, filtered.
func (m *Module) ListCases(ctx context.Context, app string, f CaseFilter) ([]Case, error) {
	return m.d.Store.ListCases(ctx, app, f)
}

// KeepCase keeps app's case into another owner: a copy of the row (a new
// id, the same prefix, the original's grades), its source the case.
func (m *Module) KeepCase(ctx context.Context, app, by, id string, o Owner) (Case, error) {
	c, err := m.d.Store.GetCase(ctx, app, id)
	if err != nil {
		return Case{}, err
	}
	c.ID, c.CreatedBy, c.CreatedAt, c.Source = m.d.IDs.NewID(), by, m.d.Clock.Now().UTC(), &Source{Case: id}
	if err := m.own(ctx, app, o, &c); err != nil {
		return Case{}, err
	}
	if err := m.d.Store.CreateCase(ctx, c); err != nil {
		return Case{}, err
	}
	return c, nil
}

// MarkCase changes app's case's marks as k gives them: the case must be
// the owner's o names (an experiment's open; never a regression check).
func (m *Module) MarkCase(ctx context.Context, app string, o Owner, id string, k CaseMarks) (Case, error) {
	c, err := m.d.Store.GetCase(ctx, app, id)
	if err != nil {
		return Case{}, err
	}
	if c.Experiment != o.Experiment || c.Benchmark != o.Benchmark {
		return Case{}, CaseNotFound(id)
	}
	if o.Experiment != "" {
		if k.Regression != nil && *k.Regression {
			return Case{}, domain.Invalid("a regression check is a benchmark's case", domain.FieldDetail("regression", "forbidden", "an experiment's case is tuning or held out"))
		}
		e, err := m.d.Store.GetExperiment(ctx, app, o.Experiment)
		if err != nil {
			return Case{}, err
		}
		if err := open(&e); err != nil {
			return Case{}, err
		}
	}
	if k.Holdout == nil && k.Regression == nil {
		return Case{}, domain.Invalid("the marks are empty", domain.FieldDetail("holdout", "required", "holdout or regression: true or false"))
	}
	return m.d.Store.SetCaseMarks(ctx, app, id, k)
}

// deleteCases deletes every case of app the filter holds.
func (m *Module) deleteCases(ctx context.Context, app string, f CaseFilter) error {
	cs, err := m.d.Store.ListCases(ctx, app, f)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := m.DeleteCase(ctx, app, c.ID); err != nil && !domain.HasCode(err, CodeCaseNotFound) {
			return err
		}
	}
	return nil
}

// DeleteCase removes a case from its owner, and its prefix file with it
// when no other case holds the file. The file goes first: a failure to
// delete it is returned and leaves the case, so the call made again finds
// the file (a case row gone with its file staying would leave a
// transcript nothing finds). The row's delete failing after the file went
// leaves a case with no file (a replay of it says so, plainly), and the call
// made again finishes: a delete of a missing file is no error, on every
// blob store (the artifact contract), and then the row goes.
func (m *Module) DeleteCase(ctx context.Context, app, id string) error {
	c, err := m.d.Store.GetCase(ctx, app, id)
	if err != nil {
		return err
	}
	if c.Origin.Prefix != "" {
		holders, err := m.d.Store.CasesWithPrefix(ctx, app, c.Origin.Prefix)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(holders, func(h string) bool { return h != id }) {
			if _, err := m.d.Blobs.Delete(ctx, Home(app), blobRef(c.Origin.Prefix)); err != nil {
				return fmt.Errorf("quality: the prefix file of case %s stays, so the case does too (delete it again): %w", id, err)
			}
		}
	}
	return m.d.Store.DeleteCase(ctx, app, id)
}

// Prefix is a prefix file of app: an archive file an import makes a
// session of. not_found.quality_prefix.
func (m *Module) Prefix(ctx context.Context, app, digest string) ([]byte, error) {
	_, data, err := m.d.Blobs.Get(ctx, Home(app), blobRef(digest))
	if domain.HasCode(err, "not_found") {
		return nil, domain.NotFound("quality_prefix", digest)
	}
	return data, err
}

// unknownCases is a detail per id that is no case of app.
func (m *Module) unknownCases(ctx context.Context, app string, ids []string, field string) ([]domain.Detail, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cs, err := m.d.Store.ListCases(ctx, app, CaseFilter{})
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(cs))
	for _, c := range cs {
		known[c.ID] = true
	}
	var ds []domain.Detail
	for i, id := range ids {
		if !known[id] {
			ds = append(ds, domain.FieldDetail(field+"["+strconv.Itoa(i)+"]", "unknown", "no case "+id))
		}
	}
	return ds, nil
}
