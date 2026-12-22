package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

type purgeSessionFn func(context.Context, string) (usecase.PurgeSessionResult, error)

func (f purgeSessionFn) Do(ctx context.Context, _ domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	return f(ctx, id)
}

// Force is Do with the id marked forced ("!" ahead), so a test tells them apart.
func (f purgeSessionFn) Force(ctx context.Context, _ domain.Caller, id string) (usecase.PurgeSessionResult, error) {
	return f(ctx, "!"+id)
}

type archiveSessionFn func(context.Context, string) (usecase.ArchiveSessionResult, error)

func (f archiveSessionFn) Do(ctx context.Context, _ domain.Caller, id string) (usecase.ArchiveSessionResult, error) {
	return f(ctx, id)
}

// Force is Do with the id marked forced ("!" ahead).
func (f archiveSessionFn) Force(ctx context.Context, _ domain.Caller, id string) (usecase.ArchiveSessionResult, error) {
	return f(ctx, "!"+id)
}

// ?force=true on the archive and the purge routes forces them (the use
// cases' Force: a module still owed work drops it); anything but a boolean
// is req.invalid.params; without it they are not forced.
func TestArchiveAndPurgeTakeForce(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	var purged, archived []string
	e.deps.PurgeSession = purgeSessionFn(func(_ context.Context, id string) (usecase.PurgeSessionResult, error) {
		purged = append(purged, id)
		return usecase.PurgeSessionResult{Purged: true}, nil
	})
	e.deps.ArchiveSession = archiveSessionFn(func(_ context.Context, id string) (usecase.ArchiveSessionResult, error) {
		archived = append(archived, id)
		return usecase.ArchiveSessionResult{Archived: true}, nil
	})
	for _, q := range []string{"", "?force=true", "?force=false"} {
		rec := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1"+q, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/s1/archive"+q, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	assert.Equal(t, []string{"s1", "!s1", "s1"}, purged)
	assert.Equal(t, []string{"s1", "!s1", "s1"}, archived)
	rec := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1?force=yes", nil, bearer(tok))
	assert.Equal(t, "req.invalid.params", decodeErr(t, rec, http.StatusBadRequest).Code)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/s1/archive?force=yes", nil, bearer(tok))
	assert.Equal(t, "req.invalid.params", decodeErr(t, rec, http.StatusBadRequest).Code)
}

type archiveFileFn func(context.Context, string, int64) (domain.SessionArchive, []byte, error)

func (f archiveFileFn) Do(ctx context.Context, _ domain.Caller, id string, head int64) (domain.SessionArchive, []byte, error) {
	return f(ctx, id, head)
}

// recordingCallers notes how the route table resolved the caller.
type recordingCallers struct {
	httpapi.Callers
	sessions, apps []string
}

func (c *recordingCallers) Session(ctx context.Context, id string) (domain.Caller, error) {
	c.sessions = append(c.sessions, id)
	return c.Callers.Session(ctx, id)
}

func (c *recordingCallers) App(ctx context.Context, app string) (domain.Caller, error) {
	c.apps = append(c.apps, app)
	return c.Callers.App(ctx, app)
}

// The purge route names a session, so its caller is resolved against that
// session (and so its app), as every other session route's is, not against
// App("").
func TestPurgeSessionResolvesTheCallerForTheSession(t *testing.T) {
	e := newEnv(t)
	rec := &recordingCallers{Callers: e.deps.Callers}
	e.deps.Callers = rec
	e.deps.PurgeSession = purgeSessionFn(func(context.Context, string) (usecase.PurgeSessionResult, error) {
		return usecase.PurgeSessionResult{Purged: true}, nil
	})
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	resp := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	assert.Equal(t, []string{"s1"}, rec.sessions)
	assert.Empty(t, rec.apps, "never App(\"\")")
}

// DELETE /v1/admin/sessions/{id} is an operator's (admin:write): 200 with
// what went, 409 for a session neither closed nor archived, 403 without the
// scope, 503 on a node that wires no purge. (DELETE /v1/apps/{app}/sessions/{id} is
// terminate.)
func TestPurgeSessionRoute(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1", nil, bearer(tok))
	assert.Equal(t, "unavailable.purge", decodeErr(t, rec, http.StatusServiceUnavailable).Code)

	var got string
	e.deps.PurgeSession = purgeSessionFn(func(_ context.Context, id string) (usecase.PurgeSessionResult, error) {
		got = id
		if id == "open" {
			return usecase.PurgeSessionResult{}, domain.SessionOpen(id, domain.SessionRunning)
		}
		return usecase.PurgeSessionResult{Purged: true, Blobs: 2, Keys: 9, TracesErased: true}, nil
	})
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "s1", got)
	assert.Equal(t, map[string]any{"session_id": "s1", "purged": true, "blobs": float64(2), "keys": float64(9), "traces_erased": true}, decode(t, rec))

	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/open", nil, bearer(tok))
	assert.Equal(t, domain.CodeSessionOpen, decodeErr(t, rec, http.StatusConflict).Code)

	reader := e.token(t, "ops-ro", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s1", nil, bearer(reader))
	decodeErr(t, rec, http.StatusForbidden)
}

// POST /v1/admin/sessions/{id}/archive is an operator's (admin:write): 200
// with the archive record, 409 for a session not closed or a stale
// archive, 503 unwired; GET of the same path (admin:read) streams the file
// as an attachment, 404 for a session not archived.
func TestArchiveRoutes(t *testing.T) {
	e := newEnv(t)
	writer := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	reader := e.token(t, "ops-ro", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/s1/archive", nil, bearer(writer))
	assert.Equal(t, "unavailable.archive", decodeErr(t, rec, http.StatusServiceUnavailable).Code)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/archive", nil, bearer(reader))
	assert.Equal(t, "unavailable.archive", decodeErr(t, rec, http.StatusServiceUnavailable).Code)

	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	record := domain.SessionArchive{Ref: "art_x", Size: 4, Head: 42, At: at}
	e.deps.ArchiveSession = archiveSessionFn(func(_ context.Context, id string) (usecase.ArchiveSessionResult, error) {
		switch id {
		case "open":
			return usecase.ArchiveSessionResult{}, domain.SessionOpen(id, domain.SessionRunning)
		case "stale":
			return usecase.ArchiveSessionResult{}, domain.ArchiveStale(id, 1, 2)
		}
		return usecase.ArchiveSessionResult{Archived: true, Archive: record}, nil
	})
	var heads []int64
	e.deps.ArchiveFile = archiveFileFn(func(_ context.Context, id string, head int64) (domain.SessionArchive, []byte, error) {
		heads = append(heads, head)
		if id != "s1" {
			return domain.SessionArchive{}, nil, domain.NotFound("archive", id)
		}
		return record, []byte("gzip"), nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/s1/archive", nil, bearer(writer))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]any{"session_id": "s1", "archived": true,
		"archive": map[string]any{"ref": "art_x", "size": float64(4), "head": float64(42), "at": "2026-10-05T12:00:00Z"}}, decode(t, rec))
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/open/archive", nil, bearer(writer))
	assert.Equal(t, domain.CodeSessionOpen, decodeErr(t, rec, http.StatusConflict).Code)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/stale/archive", nil, bearer(writer))
	assert.Equal(t, domain.CodeArchiveStale, decodeErr(t, rec, http.StatusConflict).Code)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/sessions/s1/archive", nil, bearer(reader))
	decodeErr(t, rec, http.StatusForbidden)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/archive", nil, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "gzip", rec.Body.String())
	assert.Equal(t, domain.ArchiveMime, rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Header().Get("Content-Disposition"), "attachment")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s2/archive", nil, bearer(reader))
	assert.Equal(t, "not_found.archive", decodeErr(t, rec, http.StatusNotFound).Code)
	// ?head= cuts the file at a position: the prefix an import reads
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/archive?head=7", nil, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []int64{0, 0, 7}, heads, "no head is the session's own; ?head= is passed on")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sessions/s1/archive?head=x", nil, bearer(reader))
	assert.True(t, domain.HasCode(domain.New(decodeErr(t, rec, http.StatusBadRequest).Code, ""), "req.invalid"))
}

// The purge's answer carries keys_error when the session's per-actor keys
// were not removed (and only then), beside traces_error.
func TestPurgeRouteServesKeysError(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	e.deps.PurgeSession = purgeSessionFn(func(_ context.Context, id string) (usecase.PurgeSessionResult, error) {
		if id == "s-left" {
			return usecase.PurgeSessionResult{Purged: true, Keys: 1, KeysError: "s-left's per-actor keys are not removed"}, nil
		}
		return usecase.PurgeSessionResult{Purged: true}, nil
	})
	rec := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s-left", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "s-left's per-actor keys are not removed", decode(t, rec)["keys_error"])
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s-ok", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, decode(t, rec), "keys_error")
}

// The purge's answer names the actors whose per-actor keys it removed, so
// `arbor admin check residue --actor` can look for them; absent when none.
func TestPurgeRouteServesTheActorsItRemovedKeysOf(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	e.deps.PurgeSession = purgeSessionFn(func(_ context.Context, id string) (usecase.PurgeSessionResult, error) {
		if id == "s-one" {
			return usecase.PurgeSessionResult{Purged: true, Keys: 5, Actors: []string{"a1", "a2"}}, nil
		}
		return usecase.PurgeSessionResult{}, nil
	})
	rec := do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s-one", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{"a1", "a2"}, decode(t, rec)["actors"])
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/sessions/s-none", nil, bearer(tok))
	assert.NotContains(t, decode(t, rec), "actors")
}
