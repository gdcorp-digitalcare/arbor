package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type eraseFn func(context.Context, usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error)

func (f eraseFn) Do(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
	return f(ctx, cmd)
}

// POST /v1/admin/apps/{app}/partitions/{key}/erase (F5): an operator's
// erase of a partition whole, admin:write's; the answer names the sessions
// purged; a running session's refusal is the use case's 409.
func TestErasePartitionRoute(t *testing.T) {
	e := newEnv(t)
	var got []usecase.ErasePartitionCmd
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		got = append(got, cmd)
		if cmd.Partition == "busy" {
			return usecase.ErasePartitionResult{}, domain.Conflict(usecase.CodePartitionRunning, "a session runs").WithDetails(domain.Detail{Field: "sessions", Value: "s9", Message: "s9 is running"})
		}
		assert.Equal(t, "ops", domain.IdentityFrom(ctx).Subject, "the use case runs as the caller")
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1", "s2"}, Blobs: 3, Complete: true}, nil
	})
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, h, http.MethodPost, "/v1/admin/apps/care/partitions/acme%2F1/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]any{"app": "care", "partition": "acme/1", "sessions": []any{"s1", "s2"}, "blobs": float64(3), "complete": true}, decode(t, rec))
	assert.Equal(t, []usecase.ErasePartitionCmd{{App: "care", Partition: "acme/1"}}, got)

	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/apps/care/partitions/busy/erase", nil, bearer(admin)), http.StatusConflict)
	assert.Equal(t, usecase.CodePartitionRunning, env.Code)
	assert.Equal(t, "s9", env.Details[0].Value)

	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(reader)), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil), http.StatusUnauthorized)

	e.deps.ErasePartition = nil
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	assert.Equal(t, "unavailable.partitions", decodeErr(t, rec, http.StatusServiceUnavailable).Code)
}

// The erase's answer says what the secret plane destroyed.
func TestErasePartitionRouteSaysWhatTheSecretPlaneDestroyed(t *testing.T) {
	e := newEnv(t)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{}, Blobs: 0,
			Secrets: &domain.ScopeErased{Scope: domain.PartitionScope(cmd.App, cmd.Partition), Secrets: 1, KeyDestroyed: true}}, nil
	})
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]any{"scope": "app/care/partition/acme", "secrets": float64(1), "key_destroyed": true}, decode(t, rec)["secrets"])
}

type eraseParticipantFn func(context.Context, usecase.EraseParticipantCmd) (usecase.EraseParticipantResult, error)

func (f eraseParticipantFn) Do(ctx context.Context, cmd usecase.EraseParticipantCmd) (usecase.EraseParticipantResult, error) {
	return f(ctx, cmd)
}

// DELETE /v1/admin/apps/{app}/participants/{subject}/data: a person's
// data erased, admin:write's; the answer says what the secret plane
// destroyed.
func TestEraseParticipantRoute(t *testing.T) {
	e := newEnv(t)
	var got []usecase.EraseParticipantCmd
	e.deps.EraseParticipant = eraseParticipantFn(func(ctx context.Context, cmd usecase.EraseParticipantCmd) (usecase.EraseParticipantResult, error) {
		got = append(got, cmd)
		return usecase.EraseParticipantResult{App: cmd.App, Subject: cmd.Subject,
			Secrets: domain.ScopeErased{Scope: domain.ParticipantScope(cmd.App, cmd.Subject), Secrets: 2, KeyDestroyed: true}}, nil
	})
	h := e.handler()
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, h, http.MethodDelete, "/v1/admin/apps/care/participants/okta%7Cu%2F1/data", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]any{"app": "care", "subject": "okta|u/1",
		"secrets": map[string]any{"scope": "app/care/participant/okta|u/1", "secrets": float64(2), "key_destroyed": true}}, decode(t, rec))
	assert.Equal(t, []usecase.EraseParticipantCmd{{App: "care", Subject: "okta|u/1"}}, got)
	decodeErr(t, do(t, h, http.MethodDelete, "/v1/admin/apps/care/participants/u/data", nil, bearer(reader)), http.StatusForbidden)

	e.deps.EraseParticipant = nil
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/apps/care/participants/u/data", nil, bearer(admin))
	assert.Equal(t, "unavailable.participants", decodeErr(t, rec, http.StatusServiceUnavailable).Code)
}

// The erase's answer lists the sessions whose per-actor keys stay as
// keys_kept (absent when none).
func TestErasePartitionRouteServesKeysKept(t *testing.T) {
	e := newEnv(t)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1", "s2"}, KeysKept: []string{"s2"}}, nil
	})
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{"s2"}, decode(t, rec)["keys_kept"])
}

// The erase's answer names the imports of the partition's archives it purged
// as imported_sessions, apart from sessions (absent when none).
func TestErasePartitionRouteServesImportedSessions(t *testing.T) {
	e := newEnv(t)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1"}, ImportedSessions: []string{"i1", "i2"}}, nil
	})
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, []any{"s1"}, body["sessions"])
	assert.Equal(t, []any{"i1", "i2"}, body["imported_sessions"])

	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1"}}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, decode(t, rec), "imported_sessions", "absent when none")
}

// The erase's answer names a module's failed purge call per session as
// module_failures (absent when none).
func TestErasePartitionRouteServesModuleFailures(t *testing.T) {
	e := newEnv(t)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1"}, ModuleFailures: []usecase.ErasedModuleFailure{{Session: "s1", Module: "quality", Error: "down"}}}, nil
	})
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{map[string]any{"session": "s1", "module": "quality", "error": "down"}}, decode(t, rec)["module_failures"])
}

// A refused erase's envelope carries the schedules it paused as details
// (usecase.ErasePartition adds one per schedule): the route drops the result,
// so the error is what the operator reads.
func TestErasePartitionRouteCarriesThePausedSchedulesOfARefusal(t *testing.T) {
	e := newEnv(t)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition}, domain.Conflict(usecase.CodePartitionRunning, "a session runs").WithDetails(
			domain.Detail{Field: "sessions", Code: "running", Value: "s9", Message: "session s9 is running: terminate it first"},
			domain.Detail{Field: "schedules_paused", Code: "paused", Value: "nightly", Message: "schedule nightly of care is paused: arbor schedule resume nightly --app care"})
	})
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin)), http.StatusConflict)
	assert.Equal(t, usecase.CodePartitionRunning, env.Code)
	require.Len(t, env.Details, 2)
	assert.Equal(t, "schedules_paused", env.Details[1].Field)
	assert.Equal(t, "nightly", env.Details[1].Value)
}

// complete is always in the answer, false when a purge call did not succeed
// (module_failures names it): a clean success and a warning are told apart.
func TestErasePartitionRouteServesComplete(t *testing.T) {
	e := newEnv(t)
	admin := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1"}, Complete: true}, nil
	})
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, true, decode(t, rec)["complete"])

	e.deps.ErasePartition = eraseFn(func(ctx context.Context, cmd usecase.ErasePartitionCmd) (usecase.ErasePartitionResult, error) {
		return usecase.ErasePartitionResult{App: cmd.App, Partition: cmd.Partition, Sessions: []string{"s1"},
			ModuleFailures: []usecase.ErasedModuleFailure{{Session: "s1", Module: "lifecycle", Error: "owed, not confirmed"}}}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/partitions/acme/erase", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, "the body is still the answer: %s", rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, false, body["complete"], "present, and false")
	assert.NotEmpty(t, body["module_failures"])
}
