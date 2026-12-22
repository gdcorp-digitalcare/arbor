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

// The prompts routes over the real use cases and the in-memory store:
// admin:read lists, reads and counts usage; settings:write (or admin:write)
// puts versions and moves tags.
func TestPromptsRoutes(t *testing.T) {
	e := newEnv(t)
	e.deps.ListPrompts = usecase.ListPrompts{Prompts: e.cat}
	e.deps.GetPrompt = usecase.GetPrompt{Prompts: e.cat}
	e.deps.PutPrompt = usecase.PutPrompt{Prompts: e.cat, Clock: e.clock}
	e.deps.TagPrompt = usecase.TagPrompt{Prompts: e.cat}
	e.deps.PromptUsage = usecase.PromptUsage{Sessions: e.coord}
	read := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeAdminRead)
	write := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSettingsWrite)
	admin := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeAdminWrite)
	h := e.handler()
	at := e.clock.Now().UTC().Format(time.RFC3339Nano)

	rec := do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"prompts":[]}`, rec.Body.String(), "an empty list is a list")

	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro", map[string]string{"text": "You are the DM."}, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"version":1,"reused":false}`, rec.Body.String())
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro", map[string]string{"text": "You are the DM."}, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"version":1,"reused":true}`, rec.Body.String(), "admin:write is every admin scope")
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro", map[string]string{"text": "You are the dungeon master."}, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"version":2,"reused":false}`, rec.Body.String())

	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro/tags/stable", map[string]int{"version": 1}, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"id":"dm_intro","latest":2,"tags":{"latest":2,"stable":1},"updated_at":"`+at+`"}`, rec.Body.String())

	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"prompts":[{"id":"dm_intro","latest":2,"tags":{"latest":2,"stable":1},"updated_at":"`+at+`"}]}`, rec.Body.String())

	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts/dm_intro", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"id":"dm_intro","latest":2,"tags":{"latest":2,"stable":1},"updated_at":"`+at+`","versions":[
		{"version":2,"text":"You are the dungeon master.","by":"operator:alice","created_at":"`+at+`"},
		{"version":1,"text":"You are the DM.","by":"operator:alice","created_at":"`+at+`"}]}`, rec.Body.String())

	rec = do(t, h, http.MethodDelete, "/v1/admin/apps/care/prompts/dm_intro/tags/stable", nil, bearer(write))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"id":"dm_intro","latest":2,"tags":{"latest":2},"updated_at":"`+at+`"}`, rec.Body.String())

	require.NoError(t, e.coord.CreateSession(context.Background(), domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{"prompts":{"store:dm_intro":{"version":2,"from":"store:dm_intro","text":"x"}}}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  e.clock.Now(),
	}, nil, nil, nil))
	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts/dm_intro/usage", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"sessions":{"2":1}}`, rec.Body.String())

	// errors
	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts/nope", nil, bearer(read))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Equal(t, domain.CodePromptNotFound, decode(t, rec)["code"])
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro/tags/latest", map[string]int{"version": 1}, bearer(write))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro/tags/stable", map[string]any{}, bearer(write))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "version is required: %s", rec.Body.String())
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/Bad", map[string]string{"text": "x"}, bearer(write))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = do(t, h, http.MethodPut, "/v1/admin/apps/care/prompts/dm_intro", map[string]string{"text": "x"}, bearer(read))
	assert.Equal(t, http.StatusForbidden, rec.Code, "settings:write is required")
	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/prompts", nil, bearer(e.token(t, "alice", domain.AudienceEmployee)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "admin:read is required")

	e.deps.ListPrompts, e.deps.GetPrompt, e.deps.PutPrompt, e.deps.TagPrompt, e.deps.PromptUsage = nil, nil, nil, nil, nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/prompts", nil, bearer(read))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}
