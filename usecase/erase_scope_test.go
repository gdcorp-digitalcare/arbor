package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// erasedScopes is the secret plane as the erase reaches it.
type erasedScopes struct {
	calls []domain.ScopeKey
	fail  error
}

func (e *erasedScopes) Erase(_ context.Context, scope domain.ScopeKey) (domain.ScopeErased, error) {
	e.calls = append(e.calls, scope)
	if e.fail != nil {
		return domain.ScopeErased{}, e.fail
	}
	return domain.ScopeErased{Scope: scope, Secrets: 2, KeyDestroyed: true}, nil
}

// Erase by partition ends with the secret plane: the partition's secrets
// go and its key is destroyed (erase is key destruction), last, after the
// sessions and the modules; the result says what it destroyed.
func TestErasePartitionDestroysThePartitionsKey(t *testing.T) {
	e := newEraseEnv(t)
	scopes := &erasedScopes{}
	e.erase.Secrets = scopes
	e.seed(t, "s1", "care", "acme", domain.SessionClosed)
	res, err := e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []domain.ScopeKey{domain.PartitionScope("care", "acme")}, scopes.calls)
	assert.Equal(t, &domain.ScopeErased{Scope: domain.PartitionScope("care", "acme"), Secrets: 2, KeyDestroyed: true}, res.Secrets)

	scopes.fail = errors.New("the store is down")
	_, err = e.erase.Do(as(service), usecase.ErasePartitionCmd{App: "care", Partition: "acme"})
	require.Error(t, err, "a failure to destroy the key is the erase's: erase again to finish")
}

// A participant's data erased: their scope of the secret plane, their
// connections' tokens among it, and their key.
func TestEraseParticipantDestroysTheirKey(t *testing.T) {
	scopes := &erasedScopes{}
	u := usecase.EraseParticipant{Secrets: scopes}
	res, err := u.Do(as(service), usecase.EraseParticipantCmd{App: "care", Subject: "okta|u/1"})
	require.NoError(t, err)
	assert.Equal(t, usecase.EraseParticipantResult{App: "care", Subject: "okta|u/1",
		Secrets: domain.ScopeErased{Scope: domain.ParticipantScope("care", "okta|u/1"), Secrets: 2, KeyDestroyed: true}}, res)

	for name, cmd := range map[string]usecase.EraseParticipantCmd{
		"no app":     {Subject: "u"},
		"no subject": {App: "care"},
		"a bad one":  {App: "care", Subject: "a\x00b"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := u.Do(as(service), cmd)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		})
	}
	bound := service
	bound.Partition = "globex"
	_, err = u.Do(as(bound), usecase.EraseParticipantCmd{App: "care", Subject: "u"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a token bound to a partition does not erase a person app-wide: %v", err)
	_, err = usecase.EraseParticipant{}.Do(as(service), usecase.EraseParticipantCmd{App: "care", Subject: "u"})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
}
