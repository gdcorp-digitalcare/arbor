package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type readSchedulesFn func(context.Context, string) (usecase.ReadSchedulesResult, error)

func (f readSchedulesFn) Do(ctx context.Context, app string) (usecase.ReadSchedulesResult, error) {
	return f(ctx, app)
}

type pauseScheduleFn func(context.Context, string, string, bool) (usecase.PauseScheduleResult, error)

func (f pauseScheduleFn) Do(ctx context.Context, app, name string, paused bool) (usecase.PauseScheduleResult, error) {
	return f(ctx, app, name, paused)
}

// An app's schedules (docs/2026-10-04-design-resource.md §6): admin:read lists them;
// settings:write pauses and resumes one, answered with it as the listing
// reads it.
func TestScheduleRoutes(t *testing.T) {
	e := newEnv(t)
	next := time.Date(2026, 10, 12, 7, 0, 0, 0, time.UTC)
	paused := false
	e.deps.ReadSchedules = readSchedulesFn(func(_ context.Context, app string) (usecase.ReadSchedulesResult, error) {
		if app != "brief" {
			return usecase.ReadSchedulesResult{}, domain.NotFound("app", app)
		}
		return usecase.ReadSchedulesResult{App: app, Schedules: []usecase.ScheduleView{{
			Name: "morning", Spec: "0 7 * * 1-5", Partition: "acme", PartitionSource: domain.SchedulePartitionFromSettings, Overlap: domain.ScheduleOverlapSkip,
			Paused: paused, Armed: true, Kind: "user_msg", NextRun: &next,
			LastRun: &usecase.ScheduleFiring{Tick: next.Add(-24 * time.Hour), At: next.Add(-24 * time.Hour), Outcome: domain.ScheduleFired, Session: "s1", Opened: true},
			Firings: []usecase.ScheduleFiring{{Tick: next.Add(-24 * time.Hour), At: next.Add(-24 * time.Hour), Outcome: domain.ScheduleFired, Session: "s1", Opened: true}},
		}}}, nil
	})
	var got []string
	e.deps.PauseSchedule = pauseScheduleFn(func(ctx context.Context, app, name string, p bool) (usecase.PauseScheduleResult, error) {
		got = append(got, app+"/"+name)
		assert.Equal(t, "ana", domain.IdentityFrom(ctx).Subject, "the operator's write")
		if name == "nope" {
			return usecase.PauseScheduleResult{}, domain.New(usecase.CodeScheduleNotFound, "no such schedule")
		}
		paused = p
		return usecase.PauseScheduleResult{Settings: domain.ScheduleSettings{Spec: "0 7 * * 1-5", Paused: p}}, nil
	})
	read := e.token(t, "ana", domain.AudienceEmployee, domain.ScopeAdminRead)
	write := e.token(t, "ana", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/brief/schedules", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"app":"brief","schedules":[{"name":"morning","spec":"0 7 * * 1-5","partition":"acme","partition_source":"settings",
		"overlap":"skip","paused":false,"armed":true,"kind":"user_msg","next_run":"2026-10-12T07:00:00Z",
		"last_run":{"tick":"2026-10-11T07:00:00Z","at":"2026-10-11T07:00:00Z","outcome":"fired","session_id":"s1","opened":true},
		"firings":[{"tick":"2026-10-11T07:00:00Z","at":"2026-10-11T07:00:00Z","outcome":"fired","session_id":"s1","opened":true}]}]}`, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/ghost/schedules", nil, bearer(read))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/brief/schedules", nil, bearer(e.token(t, "ana", domain.AudienceEmployee)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "admin:read is required")

	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/morning/pause", nil, bearer(read))
	assert.Equal(t, http.StatusForbidden, rec.Code, "settings:write is required")
	assert.Empty(t, got)

	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/morning/pause", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"paused":true`)
	assert.Contains(t, rec.Body.String(), `"name":"morning"`)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/morning/resume", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"paused":false`)
	assert.Equal(t, []string{"brief/morning", "brief/morning"}, got)

	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/nope/pause", nil, bearer(write))
	env := decodeErr(t, rec, http.StatusNotFound)
	assert.Equal(t, usecase.CodeScheduleNotFound, env.Code)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/Bad%20Name/pause", nil, bearer(write))
	decodeErr(t, rec, http.StatusBadRequest)

	e.deps.ReadSchedules, e.deps.PauseSchedule = nil, nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/brief/schedules", nil, bearer(read))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

// A resume that lifted the schedules module's own hold while the overrides
// still pause the schedule says both: the module's hold is cleared and the
// overrides still pause it; a plain resume says neither.
func TestResumeAnswerSaysWhatItDidBeyondTheSettings(t *testing.T) {
	e := newEnv(t)
	e.deps.ReadSchedules = readSchedulesFn(func(_ context.Context, app string) (usecase.ReadSchedulesResult, error) {
		return usecase.ReadSchedulesResult{App: app, Schedules: []usecase.ScheduleView{{Name: "morning", Overlap: domain.ScheduleOverlapSkip, Paused: true, Kind: "user_msg"}}}, nil
	})
	res := usecase.PauseScheduleResult{ModuleResumed: true, PausedBySettings: true}
	e.deps.PauseSchedule = pauseScheduleFn(func(context.Context, string, string, bool) (usecase.PauseScheduleResult, error) { return res, nil })
	write := e.token(t, "ana", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/morning/resume", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, true, body["module_hold_cleared"])
	assert.Equal(t, "overrides", body["still_paused_by"])
	assert.Equal(t, true, body["paused"])

	res = usecase.PauseScheduleResult{}
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/brief/schedules/morning/resume", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body = decode(t, rec)
	assert.NotContains(t, body, "module_hold_cleared")
	assert.NotContains(t, body, "still_paused_by")
}
