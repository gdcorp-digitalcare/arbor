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

type checkFake struct {
	did      []usecase.CheckCmd
	residues []usecase.ResidueCmd
	answer   usecase.CheckAnswer
	err      error
}

func (f *checkFake) Do(_ context.Context, cmd usecase.CheckCmd) (usecase.CheckAnswer, error) {
	f.did = append(f.did, cmd)
	return f.answer, f.err
}

func (f *checkFake) DoResidue(_ context.Context, cmd usecase.ResidueCmd) (usecase.CheckAnswer, error) {
	f.residues = append(f.residues, cmd)
	return f.answer, f.err
}

// GET /v1/admin/check: the consistency sweep, an operator's read
// (admin:read); the query is shape only, the use case decides the rest.
func TestCheckRoute(t *testing.T) {
	e := newEnv(t)
	fake := &checkFake{answer: usecase.CheckAnswer{
		Findings: []domain.CheckFinding{{Check: domain.CheckCounter, Severity: domain.CheckSeverityError, Session: "s1", What: "counter.turns", Detail: "d"}},
		Skipped:  []domain.CheckSkipped{{Session: "s2", Reason: "live"}}, Read: 7, Next: "abc"}}
	e.deps.ConsistencyCheck = fake
	h := e.handler()
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, h, http.MethodGet, "/v1/admin/check?app=care&partition=acme&check=orphans,stale&kind=closed&limit=50&after=cur", nil, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decode(t, rec)
	assert.Equal(t, "abc", got["next"])
	assert.Equal(t, float64(7), got["read"])
	assert.Equal(t, []any{map[string]any{"session": "s2", "reason": "live"}}, got["skipped"])
	assert.Equal(t, "counter.turns", got["findings"].([]any)[0].(map[string]any)["what"])
	assert.Equal(t, []usecase.CheckCmd{{App: "care", Partition: "acme", Checks: []string{"orphans", "stale"}, Kind: "closed", Limit: 50, After: "cur"}}, fake.did)

	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/check?limit=abc", nil, bearer(reader)), http.StatusBadRequest)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/check", nil), http.StatusUnauthorized)
	customer := e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/check", nil, bearer(customer)), http.StatusForbidden)

	fake.err = domain.Conflict(usecase.CodeCheckRunning, "running")
	env := decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/check", nil, bearer(reader)), http.StatusConflict)
	assert.Equal(t, usecase.CodeCheckRunning, env.Code)
	assert.True(t, env.Retryable)

	e.deps.ConsistencyCheck = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/check", nil, bearer(reader))
	assert.Equal(t, "unavailable.check", decodeErr(t, rec, http.StatusServiceUnavailable).Code)
}

// POST /v1/admin/check/residue reads only: it is admin:read's, a POST since
// the ids of an erase are too many for a query.
func TestCheckResidueRouteIsAReadAndTakesAnErasesAnswer(t *testing.T) {
	e := newEnv(t)
	fake := &checkFake{answer: usecase.CheckAnswer{Findings: []domain.CheckFinding{}, Skipped: []domain.CheckSkipped{}}}
	e.deps.ConsistencyCheck = fake
	h := e.handler()
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)

	body := map[string]any{"app": "care", "partition": "acme", "sessions": []string{"s1", "s2"}, "imported_sessions": []string{"i1"}, "actors": []string{"a1"}}
	rec := do(t, h, http.MethodPost, "/v1/admin/check/residue", body, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []usecase.ResidueCmd{{App: "care", Partition: "acme", Sessions: []string{"s1", "s2", "i1"}, Actors: []string{"a1"}}}, fake.residues,
		"the imports an erase purged are sessions too")

	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/check/residue", map[string]any{"nonsense": 1}, bearer(reader)), http.StatusBadRequest)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/check/residue", body), http.StatusUnauthorized)
}
