package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// Every read model of a session answers under one rule, the caller's read (domain.Caller.May): the
// creator's read grant, or the operator's sessions:read_all scope — read from
// the scopes the edge's authorizer granted, never from the audience string
// (model.md §4), so a dm audience holding it reads and an employee without
// it does not. Found
// live: an employee could read a session's ledger but was refused its
// session, costs, exchanges and memory ("no read grant on this session").
func TestEveryReadOfASessionIsUnderMayRead(t *testing.T) {
	ctx := context.Background()
	coord, arts := memory.NewCoordinationStore(), memory.NewArtifactStore()
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Manifest: json.RawMessage(manifestJSON), Params: []byte(`{}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  T0,
		Grants:     []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "dev"}, Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}}},
	}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	raw, err := json.Marshal(domain.Exchange{V: 1, At: T0, SessionID: "s1", AgentID: "root", Purpose: "generate", Request: json.RawMessage(`{"items":[]}`)})
	require.NoError(t, err)
	art, err := arts.Put(ctx, "s1", domain.ExchangeMIME, raw, "arbor.llm", T0)
	require.NoError(t, err)

	reads := map[string]func(context.Context) error{
		"GetSession": func(c context.Context) error {
			_, err := call0(c, coord, "s1", usecase.GetSession{Coord: coord}.Do)
			return err
		},
		"ReadCosts": func(c context.Context) error {
			_, err := call0(c, coord, "s1", usecase.ReadCosts{Coord: coord}.Do)
			return err
		},
		"GetExchange": func(c context.Context) error {
			_, err := call(c, coord, "s1", "", usecase.GetExchange{Artifacts: arts}.Do, usecase.GetExchangeQuery{Ref: art.Ref})
			return err
		},
		"ReadLedger": func(c context.Context) error {
			_, err := call(c, coord, "s1", "", usecase.ReadLedger{Coord: coord}.Do, usecase.ReadLedgerQuery{})
			return err
		},
	}
	who := map[string]struct {
		id   domain.Identity
		want bool
	}{
		"the creator": {domain.Identity{Subject: "dev", Audience: domain.AudienceCustomer}, true},
		"an employee": {domain.Identity{Subject: "richard", Audience: domain.AudienceEmployee, Scopes: employeeScopes}, true},
		"a service":   {domain.Identity{Subject: "svc-1", Audience: domain.AudienceService, Scopes: serviceScopes}, true},
		"a dm audience holding the operator scopes": {domain.Identity{Subject: "dana", Audience: "dm",
			Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}, true},
		"an employee without sessions:read_all": {domain.Identity{Subject: "eve", Audience: domain.AudienceEmployee,
			Scopes: []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeAdminRead}}, false},
		"a service without sessions:read_all": {domain.Identity{Subject: "svc-2", Audience: domain.AudienceService}, true}, // the platform's machinery may do everything
		"another customer":                    {domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}, false},
		"an anonymous caller":                 {domain.Anonymous(), false},
		"no identity at all":                  {domain.Identity{}, false},
	}
	// The journal's reads (the ledger, the model's exchanges, the costs by
	// actor) are under that rule and then a ledger reader's alone (an
	// operator's, the service's, a role granted ledger.read;
	// docs/2026-10-04-design-access.md §4 "Decided" 1): the creator, a reader who is
	// none of these, is refused them.
	journal := map[string]bool{"GetExchange": true, "ReadCosts": true, "ReadLedger": true}
	for read, do := range reads {
		for name, w := range who {
			err := do(domain.WithIdentity(ctx, w.id))
			if w.want && !(journal[read] && !domain.SessionCaller(w.id, domain.Session{}).ReadsLedger()) {
				assert.NoError(t, err, "%s as %s", read, name)
			} else if w.id.IsAnonymous() {
				// the session admits no anonymous callers: signing in is what
				// would change the answer (Caller.Refuse, model.md §4.1)
				assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%s as %s: %v", read, name, err)
			} else {
				assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%s as %s: %v", read, name, err)
			}
		}
	}
}
