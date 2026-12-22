package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Schedules (docs/2026-10-04-design-resource.md §6): the bundle declares them, the
// environment arms them, a firing is a post to the partition as the app's
// own service identity.

const scheduledCampaign = `{"app": "rpg", "roots": ["table"], "session": {"partition": {"by": "campaign", "mode": "one", "from": "identity.subject"}, "exposed": ["table"]},
  "inputs": {"campaign": "string"},
  "agents": {"table": {"modules": {}}},
  "schedules": {"recap": {"text": "recap the night", "description": "the nightly recap", "root": "table"},
                "fixed": {"kind": "client_event", "payload": {"type": "tick"}, "partition": "ashfall", "root": "table"},
                "idle":  {"text": "z", "root": "table"}}}`

// newScheduledEnv is the campaign app with its schedules, the partition
// taken from the caller's subject and the settings admitting players only:
// neither stops a schedule.
func newScheduledEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, scheduledCampaign)
	s := domain.AppSettings{App: "rpg", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("player")}},
		Schedules: map[string]domain.ScheduleSettings{"recap": {Spec: "0 3 * * *", Partition: "ashfall"}, "fixed": {Spec: "every 5m", Overlap: domain.ScheduleOverlapAllow}}}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "rpg")
	return e
}

func (e *env) fireSchedule() usecase.FireSchedule {
	return usecase.FireSchedule{Post: e.partitionPost(), Coord: e.coord}
}

func (e *env) scheduleSource() *usecase.ScheduleSource {
	return &usecase.ScheduleSource{Catalog: e.cat}
}

func scheduleNamed(t *testing.T, e *env, app, name string) domain.Schedule {
	t.Helper()
	_, scheds, found, err := e.scheduleSource().Of(context.Background(), app)
	require.NoError(t, err)
	require.True(t, found)
	for _, s := range scheds {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no schedule %s", name)
	return domain.Schedule{}
}

// The source reads every app's schedules from its latest release and its
// live settings.
func TestScheduleSource(t *testing.T) {
	e := newScheduledEnv(t)
	e.publishCare(t)
	all, err := e.scheduleSource().Schedules(context.Background())
	require.NoError(t, err)
	var names []string
	for _, s := range all {
		names = append(names, s.App+"/"+s.Name)
	}
	assert.Equal(t, []string{"rpg/fixed", "rpg/idle", "rpg/recap"}, names, "care declares none")
	recap := scheduleNamed(t, e, "rpg", "recap")
	assert.True(t, recap.Armed)
	assert.Equal(t, "ashfall", recap.Partition)
	assert.Equal(t, "0 3 * * *", recap.Spec)
	assert.False(t, scheduleNamed(t, e, "rpg", "idle").Armed)

	// live: a settings put is seen with no revision
	_, err = e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "rpg", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"schedule":{"idle":{"spec":"@daily","partition":"redmoor"}}}`)})
	require.NoError(t, err)
	assert.True(t, scheduleNamed(t, e, "rpg", "idle").Armed)

	_, _, found, err := e.scheduleSource().Of(context.Background(), "nope")
	require.NoError(t, err)
	assert.False(t, found)
}

// A firing opens the partition's session as the app's service identity,
// though the session declaration takes the partition from the caller's subject and the
// settings admit players only; under one the next reaches it.
func TestFireSchedule_PostsToThePartition(t *testing.T) {
	e := newScheduledEnv(t)
	fire := e.fireSchedule()
	recap := scheduleNamed(t, e, "rpg", "recap")
	res, err := fire.Do(context.Background(), recap, tick(1), "")
	require.NoError(t, err)
	assert.True(t, res.Opened)
	assert.Equal(t, "ashfall", res.Session.Partition)
	assert.Equal(t, "app:rpg", res.Session.Participants[0].Subject, "the creator is the app's own identity")
	assert.Equal(t, domain.AudienceService, res.Session.Participants[0].Audience)
	assert.Equal(t, []string{"recap the night"}, userMessages(t, e, res.Session.ID))

	again, err := fire.Do(context.Background(), recap, tick(2), "")
	require.NoError(t, err)
	assert.False(t, again.Opened, "under one it reaches the running session")
	assert.Equal(t, res.Session.ID, again.Session.ID)

	running, own, err := fire.Running(context.Background(), recap, "", tick(3))
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, running, "the overlap question: the partition's running session")
	assert.False(t, own, "tick 3 did not open it")
	running, own, err = fire.Running(context.Background(), recap, "", tick(1))
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, running)
	assert.True(t, own, "tick 1's post opened it: a firing made again fired")
	elsewhere := recap
	elsewhere.Partition = "redmoor"
	none, _, err := fire.Running(context.Background(), elsewhere, res.Session.ID, tick(1))
	require.NoError(t, err)
	assert.Empty(t, none, "another partition runs nothing")

	// a declaration's kind and payload, and its fixed partition
	fixed := scheduleNamed(t, e, "rpg", "fixed")
	got, err := fire.Do(context.Background(), fixed, tick(1), "")
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, got.Session.ID, "fixed posts to ashfall too")
}

// tick is the n-th day's tick of a daily schedule.
func tick(n int) time.Time { return time.Date(2026, 10, 12+n, 0, 0, 0, 0, time.UTC) }

// A firing made again (a node that died between its post and its record)
// is the same post: the tick's firing key is the open's external id and the
// message's id, so it finds the session the first opened and lands no
// second message, partitioned or not.
func TestFireSchedule_AFiringMadeAgainLandsOnce(t *testing.T) {
	e := newScheduledEnv(t)
	fire := e.fireSchedule()
	recap := scheduleNamed(t, e, "rpg", "recap")
	first, err := fire.Do(context.Background(), recap, tick(1), "")
	require.NoError(t, err)
	again, err := fire.Do(context.Background(), recap, tick(1), "")
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.Equal(t, first.Posted.MessageID, again.Posted.MessageID)
	assert.Equal(t, []string{"recap the night"}, userMessages(t, e, first.Session.ID), "one message")

	u := newEnv(t)
	m := strings.Replace(manifestJSON, `"app": "care",`, `"app": "care", "schedules": {"nightly": {"text": "night", "root": "one"}},`, 1)
	u.publishManifest(t, m)
	_, err = u.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"schedule":{"nightly":{"spec":"@daily"}}}`)})
	require.NoError(t, err)
	nightly := scheduleNamed(t, u, "care", "nightly")
	one, err := u.fireSchedule().Do(context.Background(), nightly, tick(1), "")
	require.NoError(t, err)
	two, err := u.fireSchedule().Do(context.Background(), nightly, tick(1), "")
	require.NoError(t, err)
	assert.Equal(t, one.Session.ID, two.Session.ID, "the firing's session, not a second")
	assert.Equal(t, []string{"night"}, userMessages(t, u, one.Session.ID), "one message")
}

// An app with no partition: every firing opens a session of the app (it
// is many) and the overlap question asks after the one the schedule last
// reached.
func TestFireSchedule_AnUnpartitionedApp(t *testing.T) {
	e := newEnv(t)
	m := strings.Replace(manifestJSON, `"app": "care",`, `"app": "care", "schedules": {"nightly": {"text": "night", "root": "one"}},`, 1)
	require.Contains(t, m, "schedules")
	e.publishManifest(t, m)
	_, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "care", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"schedule":{"nightly":{"spec":"@daily"}}}`)})
	require.NoError(t, err)
	nightly := scheduleNamed(t, e, "care", "nightly")
	require.True(t, nightly.Armed, nightly.Reason)
	fire := e.fireSchedule()
	one, err := fire.Do(context.Background(), nightly, tick(1), "")
	require.NoError(t, err)
	two, err := fire.Do(context.Background(), nightly, tick(2), "")
	require.NoError(t, err)
	assert.True(t, one.Opened)
	assert.True(t, two.Opened)
	assert.NotEqual(t, one.Session.ID, two.Session.ID, "many: every firing a session")
	assert.Empty(t, one.Session.Partition)

	running, own, err := fire.Running(context.Background(), nightly, two.Session.ID, tick(2))
	require.NoError(t, err)
	assert.Equal(t, two.Session.ID, running)
	assert.True(t, own, "tick 2 opened it")
	_, own, err = fire.Running(context.Background(), nightly, two.Session.ID, tick(3))
	require.NoError(t, err)
	assert.False(t, own, "a later tick's overlap is not its own")
	_, err = call0(as(service), e.terminate.Coord, two.Session.ID, e.terminate.Do)
	require.NoError(t, err)
	running, _, err = fire.Running(context.Background(), nightly, two.Session.ID, tick(3))
	require.NoError(t, err)
	assert.Empty(t, running, "it closed")
	running, _, err = fire.Running(context.Background(), nightly, "", tick(3))
	require.NoError(t, err)
	assert.Empty(t, running, "no firing yet")
}

// A partitioned app's schedule with no partition is refused (the module
// arms none such; the use case says why).
func TestFireSchedule_APartitionedAppNeedsAPartition(t *testing.T) {
	e := newScheduledEnv(t)
	idle := scheduleNamed(t, e, "rpg", "idle")
	_, err := e.fireSchedule().Do(context.Background(), idle, tick(1), "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// runs is a module state for the read.
type runs map[string]usecase.ScheduleRun

func (r runs) Runs(context.Context, string) (map[string]usecase.ScheduleRun, error) { return r, nil }

// The operator's read: every declared schedule, its setting, armed or not
// and why, its next run, its last run and firings.
func TestReadSchedules(t *testing.T) {
	e := newScheduledEnv(t)
	next := T0.Add(3 * time.Hour)
	last := usecase.ScheduleFiring{Tick: T0, At: T0.Add(time.Second), Outcome: domain.ScheduleSkipped, Session: "s1"}
	read := usecase.ReadSchedules{Source: e.scheduleSource(), Runs: runs{
		"recap": {NextRun: next, Firings: []usecase.ScheduleFiring{last, {Tick: T0.Add(-time.Hour), Outcome: domain.ScheduleFired}}},
		"idle":  {NextRun: next},
	}}
	res, err := read.Do(context.Background(), "rpg")
	require.NoError(t, err)
	assert.Equal(t, "rpg", res.App)
	require.Len(t, res.Schedules, 3)
	by := map[string]usecase.ScheduleView{}
	for _, v := range res.Schedules {
		by[v.Name] = v
	}
	recap := by["recap"]
	assert.Equal(t, "the nightly recap", recap.Description)
	assert.Equal(t, "0 3 * * *", recap.Spec)
	assert.Equal(t, domain.SchedulePartitionFromSettings, recap.PartitionSource)
	assert.Equal(t, domain.ScheduleOverlapSkip, recap.Overlap)
	assert.True(t, recap.Armed)
	assert.Equal(t, "user_msg", recap.Kind)
	require.NotNil(t, recap.NextRun)
	assert.Equal(t, next, *recap.NextRun)
	require.NotNil(t, recap.LastRun)
	assert.Equal(t, last, *recap.LastRun)
	assert.Len(t, recap.Firings, 2)
	assert.Equal(t, domain.SchedulePartitionFromBundle, by["fixed"].PartitionSource)
	assert.Empty(t, by["fixed"].Firings, "no firing yet: an empty list")
	assert.Nil(t, by["fixed"].NextRun)
	assert.False(t, by["idle"].Armed)
	assert.Nil(t, by["idle"].NextRun, "a run left from when it was armed shows no next run")
	assert.NotEmpty(t, by["idle"].Reason)

	noModule, err := usecase.ReadSchedules{Source: e.scheduleSource()}.Do(context.Background(), "rpg")
	require.NoError(t, err)
	for _, v := range noModule.Schedules {
		assert.False(t, v.Armed, v.Name)
	}
	_, err = read.Do(context.Background(), "nope")
	assert.True(t, domain.HasCode(err, "not_found.app"), "%v", err)
}

// Pause and resume write the environment document's paused through the
// settings use case: one source of truth.
func TestPauseSchedule(t *testing.T) {
	e := newScheduledEnv(t)
	kicked := 0
	pause := usecase.PauseSchedule{Settings: e.putSettings, Source: e.scheduleSource(), Kick: func() { kicked++ }}
	ctx := as(employee)

	res, err := pause.Do(ctx, "rpg", "recap", true)
	require.NoError(t, err)
	got := res.Settings
	assert.True(t, got.Paused)
	assert.Equal(t, "0 3 * * *", got.Spec, "the rest of the setting stays")
	assert.Equal(t, 1, kicked)
	doc, err := e.cat.GetAppSettingsDoc(context.Background(), "rpg", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.Contains(t, string(doc.Doc), `"paused":true`)
	assert.True(t, scheduleNamed(t, e, "rpg", "recap").Paused)
	assert.Equal(t, "emp-1", doc.UpdatedBy, "the operator's write")

	res, err = pause.Do(ctx, "rpg", "recap", false)
	require.NoError(t, err)
	assert.False(t, res.Settings.Paused)
	doc, err = e.cat.GetAppSettingsDoc(context.Background(), "rpg", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.NotContains(t, string(doc.Doc), `paused`)
	assert.Contains(t, string(doc.Doc), `"0 3 * * *"`)

	// a schedule with no setting yet takes paused alone
	res, err = pause.Do(ctx, "rpg", "idle", true)
	require.NoError(t, err)
	assert.True(t, res.Settings.Paused)

	_, err = pause.Do(ctx, "rpg", "nope", true)
	assert.True(t, domain.HasCode(err, usecase.CodeScheduleNotFound), "%v", err)
	_, err = pause.Do(ctx, "ghost", "recap", true)
	assert.True(t, domain.HasCode(err, "not_found.app"), "%v", err)

	_, err = e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "rpg", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"schedule":{"fixed":{"paused":false}}}`)})
	require.NoError(t, err)
	_, err = pause.Do(ctx, "rpg", "fixed", true)
	assert.True(t, domain.HasCode(err, usecase.CodeScheduleOverridden), "%v", err)
}

// holds is the schedules module as a resume reaches it: the schedules it
// holds paused (a partition's erase), cleared by Resume.
type moduleHolds struct{ held map[string]bool }

func (h *moduleHolds) PausePartition(context.Context, string, string) ([]usecase.PausedSchedule, []usecase.PausedSchedule, error) {
	return nil, nil, nil
}

func (h *moduleHolds) Resume(_ context.Context, _, name string) (bool, error) {
	was := h.held[name]
	delete(h.held, name)
	return was, nil
}

// Resume clears the module's own pause (a partition's erase) even when the
// overrides set schedule.<name>.paused: the hold is the operator's to lift,
// and the answer says whether the schedule is still paused by the overrides.
func TestResumeClearsTheModulesHoldWhenTheOverridesDecide(t *testing.T) {
	e := newScheduledEnv(t)
	ctx := as(employee)
	h := &moduleHolds{held: map[string]bool{"fixed": true, "recap": true}}
	pause := usecase.PauseSchedule{Settings: e.putSettings, Source: e.scheduleSource(), Runs: h}
	_, err := e.putSettings.Do(as(service), usecase.PutAppSettingsCmd{App: "rpg", Kind: catalog.SettingsOverrides, Doc: json.RawMessage(`{"schedule":{"fixed":{"paused":true},"recap":{"paused":false}}}`)})
	require.NoError(t, err)

	res, err := pause.Do(ctx, "rpg", "fixed", false)
	require.NoError(t, err, "the hold is cleared, the answer says the overrides still pause it")
	assert.True(t, res.ModuleResumed)
	assert.True(t, res.PausedBySettings, "the overrides' paused: true stands")
	assert.False(t, h.held["fixed"], "the module's hold is gone")

	res, err = pause.Do(ctx, "rpg", "recap", false)
	require.NoError(t, err)
	assert.True(t, res.ModuleResumed)
	assert.False(t, res.PausedBySettings, "the overrides say paused: false: it fires again")

	// nothing held and the overrides decide: nothing changed, and it says why
	_, err = pause.Do(ctx, "rpg", "fixed", false)
	assert.True(t, domain.HasCode(err, usecase.CodeScheduleOverridden), "%v", err)
	// a pause the overrides decide stays refused, and holds nothing
	_, err = pause.Do(ctx, "rpg", "fixed", true)
	assert.True(t, domain.HasCode(err, usecase.CodeScheduleOverridden), "%v", err)
}

// A resume whose settings write fails leaves the module's hold: the schedule
// stays paused, and the error says so, never live with an error answer.
func TestAFailedResumeLeavesTheScheduleHeld(t *testing.T) {
	e := newScheduledEnv(t)
	ctx := as(employee)
	h := &moduleHolds{held: map[string]bool{"recap": true}}
	pause := usecase.PauseSchedule{Settings: e.putSettings, Source: e.scheduleSource(), Runs: h}
	e.cat.FailWhen(func(op string) error {
		if op == "PutAppSettingsDoc" {
			return domain.Unavailable("the catalog is down", nil)
		}
		return nil
	})
	_, err := pause.Do(ctx, "rpg", "recap", false)
	require.Error(t, err)
	assert.True(t, h.held["recap"], "the hold stays: the schedule is still paused")
}
