package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Contract drift (docs/2026-10-10-design-application.md §9): a client bound to an
// app's contract names its hash on open; when the build the session runs
// has another, the session still opens and the result carries a
// contract_drift warning naming the contract served. Never a refusal.
func TestCreateSession_ContractDriftIsAWarning(t *testing.T) {
	e := newEnv(t)
	p := e.publishCare(t)
	b, err := e.cat.GetBuild(context.Background(), "care", p.Hash)
	require.NoError(t, err)
	require.NotEmpty(t, b.Contract, "the build use case records the contract")

	// none named: nothing to compare
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)

	// the contract served: no warning
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Contract: b.Contract})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)

	// another: the session opens, with the warning
	drift := []usecase.Warning{{
		Code:    usecase.WarningContractDrift,
		Reason:  "the client was built against another contract than the one this session runs; regenerate it from the app's package",
		Details: []domain.Detail{{Field: "contract", Code: "served", Message: "the contract this session runs", Value: b.Contract}},
	}}
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Contract: "stale-hash"})
	require.NoError(t, err)
	assert.NotEmpty(t, res.Session.ID, "a warning, never a refusal")
	assert.Equal(t, drift, res.Warnings)

	// the session a key names already is judged the same way
	first, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", ExternalID: "k-1"})
	require.NoError(t, err)
	assert.Empty(t, first.Warnings)
	again, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", ExternalID: "k-1", Contract: "stale-hash"})
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, drift, again.Warnings)
}
