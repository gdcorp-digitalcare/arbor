package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Schedules (docs/2026-10-04-design-resource.md §6): the bundle declares each by name
// (domain.Manifest.Schedules), the environment arms it (settings
// schedule.<name>), the schedules module fires it. The use cases here are
// what the module reaches the node through (ScheduleSource, FireSchedule)
// and what the operator reads and changes (ReadSchedules, PauseSchedule).

// ScheduleSource is every app's schedules as the module fires them: the
// latest release's declarations (the release the app's latest label runs)
// against the app's live settings (never a revision's snapshot: a
// schedule is the environment's, and a pause takes effect at once). Use
// it by pointer: it keeps the manifests it parsed, by build digest (a
// build never changes).
type ScheduleSource struct {
	Catalog catalog.Store

	manifests sync.Map // app + "@" + digest → domain.Manifest
}

// Schedules is every app's schedules, by app then name. An app whose
// latest release does not parse is left out; a catalog that fails fails
// the read.
func (u *ScheduleSource) Schedules(ctx context.Context) ([]domain.Schedule, error) {
	releases, err := u.Catalog.ListReleases(ctx, "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var apps []string
	for _, r := range releases {
		if !seen[r.App] {
			seen[r.App] = true
			apps = append(apps, r.App)
		}
	}
	sort.Strings(apps)
	var out []domain.Schedule
	for _, app := range apps {
		_, scheds, found, err := u.Of(ctx, app)
		if err != nil {
			if domain.HasCode(err, "req.invalid") {
				continue
			}
			return nil, err
		}
		if found {
			out = append(out, scheds...)
		}
	}
	return out, nil
}

// Of is one app's schedules against its live settings, with the manifest
// they were declared in; found is false when the app has no latest
// release.
func (u *ScheduleSource) Of(ctx context.Context, app string) (domain.Manifest, []domain.Schedule, bool, error) {
	rev, ok, err := labeledRevision(ctx, u.Catalog, app, catalog.LabelLatest)
	if err != nil || !ok {
		return domain.Manifest{}, nil, false, err
	}
	rel, err := u.Catalog.GetRelease(ctx, app, rev.ReleaseVersion)
	if err != nil {
		return domain.Manifest{}, nil, false, err
	}
	key := app + "@" + rel.Digest
	var m domain.Manifest
	if v, ok := u.manifests.Load(key); ok {
		m = v.(domain.Manifest)
	} else {
		b, err := u.Catalog.GetBuild(ctx, app, rel.Digest)
		if err != nil {
			return domain.Manifest{}, nil, false, err
		}
		if m, err = domain.ParseManifest(b.Manifest); err != nil {
			return domain.Manifest{}, nil, false, err
		}
		u.manifests.Store(key, m)
	}
	s, err := u.Catalog.GetAppSettings(ctx, app)
	switch {
	case domain.HasCode(err, "not_found"):
		s = domain.AppSettings{App: app}
	case err != nil:
		return domain.Manifest{}, nil, false, err
	}
	s.App = app
	return m, domain.SchedulesOf(m, s), true, nil
}

// scheduledPartition is the inputs of a schedule's open in its partition
// (p): the release's partition input set to it, whatever the session
// declaration's partition source (the schedule chose it, not a caller). An
// app that declares no partition takes none (req.invalid.partition when
// one is given); a partitioned app needs one.
func scheduledPartition(m domain.Manifest, app, p string, params json.RawMessage) (string, json.RawMessage, error) {
	if m.PartitionInput() == "" {
		if p != "" {
			return "", nil, domain.New(domain.CodeInvalidPartition, fmt.Sprintf("app %q declares no partition: its schedules post to the app", app))
		}
		return "", params, nil
	}
	if p == "" {
		return "", nil, domain.Invalid(fmt.Sprintf("app %q is partitioned: a schedule names its partition", app), domain.FieldDetail("partition", "required", "the partition the schedule posts to"))
	}
	if !domain.ValidPartition(p) {
		return "", nil, domain.Invalid(fmt.Sprintf("partition %q is malformed", p), domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	fields := map[string]json.RawMessage{}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &fields); err != nil {
			return "", nil, domain.Invalid("inputs must be a JSON object", domain.FieldDetail("params", "format.json", "inputs must be a JSON object"))
		}
	}
	key, _ := json.Marshal(p)
	fields[m.PartitionInput()] = key
	out, err := json.Marshal(fields)
	if err != nil {
		return "", nil, domain.Internal("encode inputs", err)
	}
	return p, out, nil
}

// FireSchedule is a schedule's firing as the node makes it: a post to the
// partition (PostToPartition's: it reaches the partition's running session
// under one, opens one otherwise; either way to the schedule's root), or, for an app with no partition, an open of a session of the
// app and a post to that root, through the schedule's ingress (its
// setting's, latest when it names none) to its root (the declaration's,
// which is required, exposed or not: a schedule is Arbor's own) as they stand, as the app's own service identity
// (domain.ScheduleIdentity: "app:<app>"). The settings' audiences are not
// asked: the environment armed the schedule.
type FireSchedule struct {
	Post  PostToPartition
	Coord domain.Sessions
	// Events appends the firing's fact (domain.LedgerEventScheduleFired)
	// to the session it posted to; nil records none
	Events interface {
		AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error
	}
	Clock domain.Clock
}

// Do posts s's message; traceContext is the firing's (the post's message
// carries it, so the turn it wakes links to the firing's span).
func (u FireSchedule) Do(ctx context.Context, s domain.Schedule, tick time.Time, traceContext string) (PostToPartitionResult, error) {
	ctx = domain.WithIdentity(ctx, domain.ScheduleIdentity(s.App))
	firing := FiringKey(s, tick)
	cmd := PostToPartitionCmd{App: s.App, Partition: s.Partition, Kind: s.Kind, Payload: s.Payload, TraceContext: traceContext, Ingress: s.Ingress, Root: s.Root,
		MessageID: firing}
	o, err := u.Post.Create.prepare(ctx, CreateSessionCmd{App: s.App, Partition: s.Partition, Ingress: s.Ingress, Root: s.Root, ExternalID: firing, scheduled: true})
	if err != nil {
		return PostToPartitionResult{}, err
	}
	res, err := u.Post.reach(ctx, o, cmd, false)
	if err != nil || u.Events == nil {
		return res, err
	}
	// which schedule this tick is, where a ledger reader finds it: the
	// message's payload is the app's own and its id is on no ledger row. A
	// failure fails the firing, which is retried, and its post, idempotent
	// on the firing's id, lands nothing new.
	raw, _ := json.Marshal(domain.ScheduleFiredPayload{Schedule: s.Name, Tick: tick.UTC(), Seq: res.Posted.Seq})
	if err := u.Events.AppendEvents(ctx, res.Session.ID, []domain.LedgerEvent{{AgentID: res.AgentID, Kind: domain.LedgerEventScheduleFired, Payload: raw}}, u.Clock.Now()); err != nil {
		return PostToPartitionResult{}, err
	}
	return res, nil
}

// FiringKey is a firing's identity, the app's schedule and its tick: the
// external id of the session the firing opens and the id of the message it
// posts, so a firing made again (a node that died between the post and its
// record, docs/2026-10-04-design-resource.md §6) finds what the first opened and
// posted, and lands nothing new.
func FiringKey(s domain.Schedule, tick time.Time) string {
	return ScheduleExternalPrefix + s.Name + ":" + tick.UTC().Format(time.RFC3339)
}

// Running is the running session a firing of s under skip would overlap:
// the partition's running session (not a fork's), or, for an app with no
// partition, the session the schedule last reached (last) while it runs;
// "" when there is none. own says that session is this tick's own: its
// external id is the one the tick's post derives (FiringKey), so a node
// that died after the post and before its record finds, in a firing made
// again, the session the first one opened, not an overlap. When several
// run in a partition the tick's own is the one returned.
func (u FireSchedule) Running(ctx context.Context, s domain.Schedule, last string, tick time.Time) (id string, own bool, err error) {
	key := FiringKey(s, tick)
	if s.Partition != "" {
		found, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: s.App, Partition: s.Partition, Status: domain.SessionRunning})
		if err != nil {
			return "", false, err
		}
		for _, f := range found {
			if f.ForkedFrom != nil {
				continue
			}
			if f.ExternalID == key {
				return f.ID, true, nil
			}
			if id == "" {
				id = f.ID
			}
		}
		return id, false, nil
	}
	if last == "" {
		return "", false, nil
	}
	sess, err := u.Coord.GetSession(ctx, last)
	switch {
	case domain.HasCode(err, "not_found"):
		return "", false, nil
	case err != nil:
		return "", false, err
	case sess.Status == domain.SessionRunning:
		return sess.ID, sess.ExternalID == key, nil
	}
	return "", false, nil
}

// ScheduleFiring is one firing as the operator reads it.
type ScheduleFiring struct {
	Tick    time.Time `json:"tick"`
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Session string    `json:"session_id,omitempty"`
	Opened  bool      `json:"opened,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// ScheduleRun is the module's state of one schedule: its next run (zero
// when not armed), the failed attempts at its tick, and its firings,
// newest first (the latest is the last run).
type ScheduleRun struct {
	NextRun  time.Time
	Attempts int
	// PausedReason is why the schedules module itself holds it paused
	// ("partition_erased"; "" when it does not): the settings' own pause is
	// ScheduleView.Paused alone.
	PausedReason string
	Firings      []ScheduleFiring
}

// SchedulePauses is the schedules module as a partition's erase and the
// operator's resume reach it: the module pauses what fires into an erased
// partition in its own state (never in the configuration), and a resume
// clears it.
type SchedulePauses interface {
	// PausePartition pauses the app's schedules that fire into the
	// partition, and answers those it paused and those paused already.
	PausePartition(ctx context.Context, app, partition string) (paused, already []PausedSchedule, err error)
	// Resume clears the module's pause of one schedule.
	Resume(ctx context.Context, app, name string) (bool, error)
}

// ScheduleRuns is the schedules module's state of an app's schedules, by
// name (nil: the node has no schedules module).
type ScheduleRuns interface {
	Runs(ctx context.Context, app string) (map[string]ScheduleRun, error)
}

// ScheduleView is one schedule as the operator reads it
// (GET /v1/admin/apps/{app}/schedules): the declaration (what it posts,
// to which root), the environment's setting (spec, partition and
// whose it is, overlap, paused), whether it is armed and why not, its
// next run, its last run and recent firings.
type ScheduleView struct {
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	Spec            string `json:"spec,omitempty"`
	Partition       string `json:"partition,omitempty"`
	PartitionSource string `json:"partition_source,omitempty"`
	Overlap         string `json:"overlap"`
	Paused          bool   `json:"paused"`
	// PausedReason says why the module holds it paused when Paused is
	// not the settings' doing: "partition_erased", the schedule's
	// partition was erased and an operator resumes it by hand.
	PausedReason string           `json:"paused_reason,omitempty"`
	Armed        bool             `json:"armed"`
	Reason       string           `json:"reason,omitempty"`
	Root         string           `json:"root,omitempty"`
	Ingress      string           `json:"ingress,omitempty"`
	Kind         string           `json:"kind"`
	NextRun      *time.Time       `json:"next_run,omitempty"`
	Attempts     int              `json:"attempts,omitempty"`
	LastRun      *ScheduleFiring  `json:"last_run,omitempty"`
	Firings      []ScheduleFiring `json:"firings"`
}

// ReadSchedulesResult is an app's schedules, by name.
type ReadSchedulesResult struct {
	App       string         `json:"app"`
	Schedules []ScheduleView `json:"schedules"`
}

// ReadSchedules is an operator's read of an app's schedules: every one
// its latest release declares, with the environment's setting and the
// module's runs. not_found.app when the app has no latest release.
type ReadSchedules struct {
	Source *ScheduleSource
	Runs   ScheduleRuns // nil: the node has no schedules module (none armed)
}

// Do runs the query.
func (u ReadSchedules) Do(ctx context.Context, app string) (ReadSchedulesResult, error) {
	_, scheds, found, err := u.Source.Of(ctx, app)
	if err != nil {
		return ReadSchedulesResult{}, err
	}
	if !found {
		return ReadSchedulesResult{}, domain.NotFound("app", app)
	}
	runs := map[string]ScheduleRun{}
	if u.Runs != nil {
		if runs, err = u.Runs.Runs(ctx, app); err != nil {
			return ReadSchedulesResult{}, err
		}
	}
	out := ReadSchedulesResult{App: app, Schedules: []ScheduleView{}}
	for _, s := range scheds {
		v := ScheduleView{Name: s.Name, Description: s.Description, Spec: s.Spec, Partition: s.Partition, PartitionSource: s.PartitionSource,
			Overlap: s.Overlap, Paused: s.Paused, Armed: s.Armed, Reason: s.Reason, Root: s.Root, Ingress: s.Ingress, Kind: string(s.Kind), Firings: []ScheduleFiring{}}
		if u.Runs == nil && v.Armed {
			v.Armed, v.Reason = false, "this node has no schedules module: nothing here fires it"
		}
		if r, ok := runs[s.Name]; ok {
			if v.Armed && !r.NextRun.IsZero() {
				next := r.NextRun.UTC()
				v.NextRun = &next
			}
			v.Attempts = r.Attempts
			if r.PausedReason != "" {
				v.Paused, v.PausedReason = true, r.PausedReason
			}
			v.Firings = append(v.Firings, r.Firings...)
			if len(r.Firings) > 0 {
				last := r.Firings[0]
				v.LastRun = &last
			}
		}
		out.Schedules = append(out.Schedules, v)
	}
	return out, nil
}

// PauseSchedule pauses or resumes one of an app's schedules: it writes
// paused (true, or removes it to resume) on the schedule's setting in the
// environment document, through PutAppSettings, so the settings stay the
// one source of truth (the next pass reads it; Kick, when set, wakes the
// module at once). A schedule the latest release does not declare is
// not_found.schedule; a pause the overrides document decides
// (schedule.<name>.paused set there) is conflict.schedule_overridden,
// since a write to the environment would change nothing.
//
// A resume is also the one way out of the schedules module's own hold (a
// partition's erase pauses what fires into it there, never in the
// configuration): it is cleared whatever the overrides say. With the overrides
// deciding, the settings are not written and the answer says whether they still
// pause the schedule (PausedBySettings); when there was no hold to clear
// either, nothing changed and the refusal stands. Otherwise the settings are
// written first and the hold cleared after, so a settings write that fails
// leaves the schedule held, never live under an error answer.
type PauseSchedule struct {
	Settings PutAppSettings
	Source   *ScheduleSource
	Kick     func()
	// Runs is the schedules module: a resume clears its own pause (a
	// partition's erase) beside the settings' (nil: none).
	Runs SchedulePauses
}

// PauseScheduleResult is what a pause or resume did.
type PauseScheduleResult struct {
	// Settings is the schedule's setting as it stands (the environment's).
	Settings domain.ScheduleSettings
	// ModuleResumed says a resume cleared the schedules module's own hold
	// (a partition's erase).
	ModuleResumed bool
	// PausedBySettings says the overrides still pause the schedule after a
	// resume that could change only the module's hold: resume it by
	// changing schedule.<name>.paused there.
	PausedBySettings bool
}

// CodeScheduleNotFound and CodeScheduleOverridden are PauseSchedule's
// refusals.
const (
	CodeScheduleNotFound   = "not_found.schedule"
	CodeScheduleOverridden = "conflict.schedule_overridden"
)

// Do runs the command and returns the schedule's setting as it stands.
func (u PauseSchedule) Do(ctx context.Context, app, name string, paused bool) (PauseScheduleResult, error) {
	m, scheds, found, err := u.Source.Of(ctx, app)
	if err != nil {
		return PauseScheduleResult{}, err
	}
	if !found {
		return PauseScheduleResult{}, domain.NotFound("app", app)
	}
	if _, ok := m.Schedules[name]; !ok {
		return PauseScheduleResult{}, domain.New(CodeScheduleNotFound, fmt.Sprintf("app %q declares no schedule %q", app, name))
	}
	overridden, pausedByOverrides := false, false
	if over, err := u.Settings.Coord.GetAppSettingsDoc(ctx, app, catalog.SettingsOverrides); err == nil {
		pausedByOverrides, overridden = pausedIn(over.Doc, name)
	} else if !domain.HasCode(err, "not_found") {
		return PauseScheduleResult{}, err
	}
	refused := domain.Conflict(CodeScheduleOverridden,
		fmt.Sprintf("the overrides decide whether schedule %s is paused (schedule.%s.paused): change it there", name, name)).WithRetryable(false)
	if overridden {
		if paused || u.Runs == nil {
			return PauseScheduleResult{}, refused
		}
		// the overrides win over the environment: no write would change
		// anything, but the module's hold is the operator's to lift
		cleared, err := u.Runs.Resume(ctx, app, name)
		if err != nil {
			return PauseScheduleResult{}, err
		}
		if !cleared {
			return PauseScheduleResult{}, refused
		}
		if u.Kick != nil {
			u.Kick()
		}
		eff := domain.ScheduleSettings{Paused: pausedByOverrides}
		for _, sc := range scheds {
			if sc.Name == name {
				eff.Spec, eff.Partition, eff.Overlap, eff.Ingress = sc.Spec, sc.Partition, sc.Overlap, sc.Ingress
			}
		}
		return PauseScheduleResult{Settings: eff, ModuleResumed: true, PausedBySettings: pausedByOverrides}, nil
	}
	doc, version := json.RawMessage(`{}`), 0
	if d, err := u.Settings.Coord.GetAppSettingsDoc(ctx, app, catalog.SettingsEnvironment); err == nil {
		doc, version = d.Doc, d.Version
	} else if !domain.HasCode(err, "not_found") {
		return PauseScheduleResult{}, err
	}
	next, err := withPaused(doc, name, paused)
	if err != nil {
		return PauseScheduleResult{}, err
	}
	res, err := u.Settings.Do(ctx, PutAppSettingsCmd{App: app, Kind: catalog.SettingsEnvironment, Doc: next, Version: version})
	if err != nil {
		return PauseScheduleResult{}, err
	}
	out := PauseScheduleResult{Settings: res.Schedules[name]}
	if !paused && u.Runs != nil {
		// resuming is the operator's explicit act: it lets a schedule whose
		// partition was erased fire again, which re-creates the partition;
		// after the settings, so a failed write leaves the hold
		cleared, err := u.Runs.Resume(ctx, app, name)
		if err != nil {
			return PauseScheduleResult{}, fmt.Errorf("schedule %s: the settings no longer pause it, but the module's own hold stays (resume it again): %w", name, err)
		}
		out.ModuleResumed = cleared
	}
	if u.Kick != nil {
		u.Kick()
	}
	return out, nil
}

// pausedIn reads schedule.<name>.paused of a settings document: its value
// and whether the document sets it.
func pausedIn(doc json.RawMessage, name string) (bool, bool) {
	var d struct {
		Schedules map[string]map[string]json.RawMessage `json:"schedule"`
	}
	if json.Unmarshal(doc, &d) != nil {
		return false, false
	}
	raw, ok := d.Schedules[name]["paused"]
	if !ok || string(raw) == "null" {
		return false, false
	}
	var v bool
	_ = json.Unmarshal(raw, &v)
	return v, true
}

// withPaused is doc with schedule.<name>.paused set (paused) or removed
// (resumed), everything else as it was.
func withPaused(doc json.RawMessage, name string, paused bool) (json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(doc) > 0 {
		if err := json.Unmarshal(doc, &fields); err != nil {
			return nil, domain.Internal("decode the environment document", err)
		}
	}
	scheds := map[string]map[string]json.RawMessage{}
	if raw, ok := fields["schedule"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &scheds); err != nil {
			return nil, domain.Internal("decode the environment's schedules", err)
		}
	}
	one := scheds[name]
	if one == nil {
		one = map[string]json.RawMessage{}
	}
	if paused {
		one["paused"] = json.RawMessage(`true`)
	} else {
		delete(one, "paused")
	}
	if len(one) == 0 {
		delete(scheds, name)
	} else {
		scheds[name] = one
	}
	if len(scheds) == 0 {
		delete(fields, "schedule")
	} else {
		raw, err := json.Marshal(scheds)
		if err != nil {
			return nil, domain.Internal("encode the environment's schedules", err)
		}
		fields["schedule"] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode the environment document", err)
	}
	return out, nil
}
