package module_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
)

// Serve asks the partition claim (domain.Identity.StandsIn) of the place a
// route lands in: the resolved scope's partition, or at the app scope the
// partition the request names, whoever the caller is.
func TestServeHoldsThePartitionClaim(t *testing.T) {
	c := moduletest.NewCounter()
	rt, vals, ok := module.Match(c, http.MethodGet, "/items")
	require.True(t, ok)
	op := func(partition string) domain.Caller {
		return domain.Caller{Identity: domain.Identity{Subject: "op", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}, Partition: partition}, Kind: domain.CallerOperator}
	}
	serve := func(target string, scope domain.ModuleScope, caller domain.Caller) error {
		return module.Serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil), rt, vals, module.Request{Scope: scope, Caller: caller})
	}

	for name, tc := range map[string]struct {
		target string
		scope  domain.ModuleScope
		ok     bool
	}{
		"its partition":                  {"/items", domain.ModuleScope{App: "a", Partition: "acme"}, true},
		"a session in its partition":     {"/items", domain.ModuleScope{App: "a", Partition: "acme", Session: "s1"}, true},
		"the app, naming its partition":  {"/items?partition=acme", domain.ModuleScope{App: "a"}, true},
		"another partition":              {"/items", domain.ModuleScope{App: "a", Partition: "globex"}, false},
		"a session in another partition": {"/items", domain.ModuleScope{App: "a", Partition: "globex", Session: "s2"}, false},
		"a session in no partition":      {"/items", domain.ModuleScope{App: "a", Session: "s3"}, false},
		"the app, naming another":        {"/items?partition=globex", domain.ModuleScope{App: "a"}, false},
		"the app, naming no partition":   {"/items", domain.ModuleScope{App: "a"}, false},
	} {
		err := serve(tc.target, tc.scope, op("acme"))
		if tc.ok {
			assert.NoError(t, err, name)
		} else {
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%s: %v", name, err)
		}
		assert.NoError(t, serve(tc.target, tc.scope, op("")), "no claim, as before: %s", name)
	}
}
