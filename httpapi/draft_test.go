package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The draft on the wire (docs/2026-10-05-design-rollout.md §3.2), with the real use
// cases over the memory store: staged, read, reviewed, published as a
// revision, discarded; stale and blocked publishes refused with their
// codes; operators only.

func wireDrafts(e *env) {
	review := usecase.ReviewDraft{Coord: e.cat}
	e.deps.GetDraft = usecase.GetDraft{Coord: e.cat}
	e.deps.StageDraft = usecase.StageDraft{Coord: e.cat, Clock: e.clock}
	e.deps.ReviewDraft = review
	e.deps.PublishDraft = usecase.PublishDraft{Review: review, Clock: e.clock}
	e.deps.DiscardDraft = usecase.DiscardDraft{Coord: e.cat}
	e.deps.PatchDraft = usecase.PatchDraft{Coord: e.cat, Clock: e.clock}
}

func TestDraftOverTheWire(t *testing.T) {
	e := newEnv(t)
	build := wireReleases(t, e)
	wireDrafts(e)
	ops := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	ro := e.token(t, "ro", domain.AudienceEmployee, domain.ScopeAdminRead)
	files := `"entry":"app.ts","files":{"app.ts":"export default 1;"}`
	build(relV1, "js-1", `{`+files+`,"publish":true,"version":"1.0.0"}`) // 1.0.0, r1 (no settings), latest
	build(relV2, "js-2", `{`+files+`,"release":true,"version":"2.0.0"}`) // 2.0.0

	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft", nil, bearer(ro)), http.StatusNotFound)
	assert.Equal(t, "not_found.draft", env.Code)

	body := `{"base_settings":0,"base_revision":1,"release":"",
	  "settings":{"role":{"user":["employee"]},"var":{"GREETING":"hi"}},
	  "labels":{"stable":1},"ingresses":{"front":{"target":{"kind":"revision","revision":1},"public":true}},"note":"greet"}`
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", body, bearer(ro)), http.StatusForbidden)
	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", body, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var draft map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &draft))
	assert.Equal(t, "care", draft["app"])
	assert.Equal(t, "ops", draft["updated_by"])
	assert.Equal(t, map[string]any{"stable": 1.0}, draft["labels"])
	ingresses, _ := draft["ingresses"].(map[string]any)
	require.Contains(t, ingresses, "front")
	assert.Equal(t, map[string]any{"kind": "revision", "revision": 1.0}, ingresses["front"].(map[string]any)["target"])
	assert.Equal(t, "hi", draft["settings"].(map[string]any)["var"].(map[string]any)["GREETING"])
	for _, k := range []string{"base_settings", "base_revision", "release", "note", "updated_at", "staged"} {
		assert.Contains(t, draft, k)
	}
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// the draft as read goes back as the console stages it (its app, and
	// updated_by and updated_at, which the stage does not read); an app
	// other than the path's, or a field the draft does not have, is refused
	read := rec.Body.String()
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", read, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var other map[string]any
	require.NoError(t, json.Unmarshal([]byte(read), &other))
	other["app"] = "billing"
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", other, bearer(ops)), http.StatusBadRequest)
	assert.Equal(t, []string{"app"}, fields(env.Details))
	// (staged is the draft's now, its stamps the store's: a field it does
	// not have is another)
	other["app"], other["pending"] = "care", true
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", other, bearer(ops)), http.StatusBadRequest)
	assert.Contains(t, env.Reason, `"pending"`)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft/review", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var review struct {
		Changes []struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
			From any    `json:"from"`
			To   any    `json:"to"`
		} `json:"changes"`
		Blocks   []domain.Detail  `json:"blocks"`
		Warnings []domain.Detail  `json:"warnings"`
		Release  *json.RawMessage `json:"release"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &review))
	assert.Empty(t, review.Blocks)
	assert.NotNil(t, review.Warnings, "an empty list, not null")
	assert.Equal(t, "null", string(*nonNil(review.Release)), "the release does not change")
	kinds := map[string]bool{}
	for _, c := range review.Changes {
		kinds[c.Kind+":"+c.Path] = true
	}
	assert.True(t, kinds["configuration:var.GREETING"] && kinds["label:stable"] && kinds["ingress:front"], "%v", kinds)

	// to v2: TENANT is required and missing, so the review blocks and the
	// publish refuses it
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", `{"base_settings":0,"base_revision":1,"release":"2.0.0",
	  "settings":{"role":{"user":["employee"]},"var":{"GREETING":"hi"}}}`, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft/review", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var moved struct {
		Blocks  []domain.Detail `json:"blocks"`
		Release struct {
			From string `json:"from"`
			To   string `json:"to"`
			Diff struct {
				From  string `json:"from"`
				To    string `json:"to"`
				Empty bool   `json:"empty"`
				Vars  struct {
					Added []struct {
						Name string `json:"name"`
					} `json:"added"`
				} `json:"vars"`
			} `json:"diff"`
		} `json:"release"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &moved))
	assert.Equal(t, "1.0.0", moved.Release.From)
	assert.Equal(t, "2.0.0", moved.Release.To)
	assert.False(t, moved.Release.Diff.Empty)
	require.Len(t, moved.Release.Diff.Vars.Added, 1)
	assert.Equal(t, "TENANT", moved.Release.Diff.Vars.Added[0].Name)
	assert.Contains(t, fields(moved.Blocks), "var.TENANT")
	env = decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/draft/publish", nil, bearer(ops)), http.StatusBadRequest)
	assert.Equal(t, "req.invalid.draft", env.Code)
	assert.Contains(t, fields(env.Details), "var.TENANT")

	// fixed: published as r2 on v2
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", `{"base_settings":0,"base_revision":1,"release":"2.0.0",
	  "settings":{"role":{"user":["employee"]},"var":{"GREETING":"hi","TENANT":"t"}}}`, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/draft/publish", `{"note":""}`, bearer(ro)), http.StatusForbidden)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/draft/publish", `{"note":"tenants"}`, bearer(ops))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var pub struct {
		Revision struct {
			App             string `json:"app"`
			Number          int    `json:"number"`
			Release         string `json:"release"`
			SettingsVersion int    `json:"settings_version"`
			CreatedBy       string `json:"created_by"`
			Note            string `json:"note"`
		} `json:"revision"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &pub))
	assert.Equal(t, "tenants", pub.Revision.Note, "the publish note is the revision's")
	assert.Equal(t, 2, pub.Revision.Number)
	assert.Equal(t, "2.0.0", pub.Revision.Release)
	assert.Equal(t, 1, pub.Revision.SettingsVersion)
	assert.Equal(t, "ops", pub.Revision.CreatedBy)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft", nil, bearer(ro)), http.StatusNotFound)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions/2", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view struct {
		Revision struct {
			Note string `json:"note"`
		} `json:"revision"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Equal(t, "tenants", view.Revision.Note, "and the revision view's")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"note":"tenants"`, "and the revision list's")

	// stale: a draft on the old base
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", body, bearer(ops)), http.StatusConflict)
	assert.Equal(t, "conflict.draft_stale", env.Code)
	assert.False(t, env.Retryable)
	assert.Contains(t, fields(env.Details), "base_settings")
	assert.Contains(t, fields(env.Details), "base_revision")

	// discard
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", `{"base_settings":1,"base_revision":2,"settings":{"role":{"user":["employee"]}}}`, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	decodeErr(t, do(t, e.handler(), http.MethodDelete, "/v1/admin/apps/care/draft", nil, bearer(ro)), http.StatusForbidden)
	rec = do(t, e.handler(), http.MethodDelete, "/v1/admin/apps/care/draft", nil, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"app":"care","discarded":true}`, rec.Body.String())
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft/review", nil, bearer(ro)), http.StatusNotFound)

	// a shape error is 400 with the field
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", `{"settings":{},"labels":{"latest":2}}`, bearer(ops)), http.StatusBadRequest)
	assert.Contains(t, fields(env.Details), "labels.latest")
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/draft", nil), http.StatusUnauthorized)
}

// PATCH …/draft {overlay, note?} (docs/2026-10-23-design-overlay.md §6): flat keys
// merged into the draft, created (201) when the app has none, merged (200)
// into the one it has, answered as GET …/draft answers; the overlay must be
// an object of keys (req.invalid.params), the keys' own checks are the use
// case's; operators with settings:write only.
func TestDraftPatchOverTheWire(t *testing.T) {
	e := newEnv(t)
	build := wireReleases(t, e)
	wireDrafts(e)
	ops := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	ro := e.token(t, "ro", domain.AudienceEmployee, domain.ScopeAdminRead)
	files := `"entry":"app.ts","files":{"app.ts":"export default 1;"}`
	build(relV1, "js-1", `{`+files+`,"publish":true,"version":"1.0.0"}`) // 1.0.0, r1, latest

	path := "/v1/admin/apps/care/draft"
	first := `{"overlay":{"var.GREETING":"hi","role.user":["employee"]},"note":"greet"}`
	decodeErr(t, do(t, e.handler(), http.MethodPatch, path, first, bearer(ro)), http.StatusForbidden)
	decodeErr(t, do(t, e.handler(), http.MethodPatch, path, first), http.StatusUnauthorized)
	rec := do(t, e.handler(), http.MethodPatch, path, first, bearer(ops))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var draft map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &draft))
	assert.Equal(t, "care", draft["app"])
	assert.Equal(t, "ops", draft["updated_by"])
	assert.Equal(t, "greet", draft["note"])
	assert.Equal(t, 1.0, draft["base_revision"], "over the newest revision")
	assert.Equal(t, "hi", draft["settings"].(map[string]any)["var"].(map[string]any)["GREETING"])
	for _, k := range []string{"base_settings", "release", "labels", "ingresses", "updated_at"} {
		assert.Contains(t, draft, k, "the draft as GET …/draft answers it")
	}
	read := do(t, e.handler(), http.MethodGet, path, nil, bearer(ro))
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	assert.JSONEq(t, read.Body.String(), rec.Body.String(), "the answer is the draft as read")

	rec = do(t, e.handler(), http.MethodPatch, path, `{"overlay":{"var.GREETING":"hello"}}`, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &draft))
	assert.Equal(t, "hello", draft["settings"].(map[string]any)["var"].(map[string]any)["GREETING"], "merged")
	assert.Equal(t, []any{"employee"}, draft["settings"].(map[string]any)["role"].(map[string]any)["user"], "the rest kept")
	assert.Equal(t, "greet", draft["note"], "no note, none appended")

	rec = do(t, e.handler(), http.MethodGet, path+"/review", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"path":"var.GREETING"`, "the review lists the key")

	// the shape is the edge's: an object of keys, nothing else in the body
	for _, body := range []string{`{"overlay":["var.GREETING"]}`, `{"overlay":"var.GREETING=hi"}`, `{"overlay":null}`, `{}`} {
		env := decodeErr(t, do(t, e.handler(), http.MethodPatch, path, body, bearer(ops)), http.StatusBadRequest)
		assert.Equal(t, "req.invalid.params", env.Code, body)
		assert.Equal(t, []string{"overlay"}, fields(env.Details), body)
	}
	env := decodeErr(t, do(t, e.handler(), http.MethodPatch, path, `{"overlay":{"var.GREETING":"x"},"publish":true}`, bearer(ops)), http.StatusBadRequest)
	assert.Contains(t, env.Reason, `"publish"`)
	// the keys' checks are the use case's: a malformed key, a key the
	// release refuses
	env = decodeErr(t, do(t, e.handler(), http.MethodPatch, path, `{"overlay":{"var..x":"x"}}`, bearer(ops)), http.StatusBadRequest)
	assert.Equal(t, "req.invalid.params", env.Code)
	env = decodeErr(t, do(t, e.handler(), http.MethodPatch, path, `{"overlay":{"tool.nope.description":"x"}}`, bearer(ops)), http.StatusBadRequest)
	assert.Equal(t, "req.invalid.settings", env.Code)
	assert.Equal(t, []string{"tool.nope"}, fields(env.Details), "the tool the bundle lacks")
}

func TestDraftRoutesUnavailableWhenUnwired(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/admin/apps/care/draft", ""},
		{http.MethodPut, "/v1/admin/apps/care/draft", `{}`},
		{http.MethodDelete, "/v1/admin/apps/care/draft", ""},
		{http.MethodPatch, "/v1/admin/apps/care/draft", `{"overlay":{"var.A":"b"}}`},
		{http.MethodGet, "/v1/admin/apps/care/draft/review", ""},
		{http.MethodPost, "/v1/admin/apps/care/draft/publish", ""},
	} {
		var body any
		if c.body != "" {
			body = c.body
		}
		env := decodeErr(t, do(t, e.handler(), c.method, c.path, body, bearer(tok)), http.StatusServiceUnavailable)
		assert.Equal(t, "unavailable.drafts", env.Code, c.method+" "+c.path)
	}
}

func fields(ds []domain.Detail) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Field)
	}
	return out
}

func nonNil(raw *json.RawMessage) *json.RawMessage {
	if raw == nil {
		null := json.RawMessage("null")
		return &null
	}
	return raw
}

// POST …/draft/publish reads the Idempotency-Key: under it a repeat whose
// draft is gone answers the revision the key minted (201 again, the same
// view); the same key with another note is conflict.idempotency_key; a
// header that is no key is req.invalid.params.
func TestDraftPublishReadsTheIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	build := wireReleases(t, e)
	wireDrafts(e)
	ops := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	files := `"entry":"app.ts","files":{"app.ts":"export default 1;"}`
	build(relV1, "js-1", `{`+files+`,"publish":true,"version":"1.0.0"}`)
	rec := do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/draft", `{"base_settings":0,"base_revision":1,
	  "settings":{"role":{"user":["employee"]},"var":{"GREETING":"hi"}}}`, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	publish := func(note, key string) *httptest.ResponseRecorder {
		return do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/draft/publish", `{"note":"`+note+`"}`, bearer(ops), header("Idempotency-Key", key))
	}
	first := publish("go", "k-1")
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	again := publish("go", "k-1")
	require.Equal(t, http.StatusCreated, again.Code, again.Body.String())
	assert.JSONEq(t, first.Body.String(), again.Body.String(), "the repeat answers the first publish's revision")
	decodeErr(t, publish("other", "k-1"), http.StatusConflict)
	env := decodeErr(t, publish("go", "bad key\x7f"), http.StatusBadRequest)
	assert.Equal(t, "req.invalid.params", env.Code)
	// no key: the draft is gone
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/draft/publish", `{"note":"go"}`, bearer(ops)), http.StatusNotFound)
}
