package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A program names a tool under `tools` by the dots of its name, or, where
// that cannot nest, by its whole name.
func TestProgramToolPaths(t *testing.T) {
	got := domain.ProgramToolPaths([]string{"billing.lookup", "billing.refund", "a", "a.b", "lookup-order", "get_time", "x.9y"})
	assert.Equal(t, map[string][]string{
		"billing.lookup": {"billing", "lookup"},
		"billing.refund": {"billing", "refund"},
		"a":              {"a"},
		"a.b":            {"a.b"}, // a tool `a` beside it: tools['a.b']
		"lookup-order":   {"lookup-order"},
		"get_time":       {"get_time"},
		"x.9y":           {"x.9y"}, // a part that is no identifier
	}, got)
}

// The run module's limits are checked at build.
func TestParseManifest_RunLimits(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {"run": {"max_calls": 20, "timeout": "30s"}}}`))
	assert.NoError(t, err)
	cfg, ok, err := domain.RunOf(domain.Agent{Modules: m.Agents["a"].Modules})
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, 20, cfg.MaxCalls)
	assert.Equal(t, domain.RunConfig{MaxCalls: domain.DefaultRunMaxCalls, Timeout: domain.Duration(domain.DefaultRunTimeout)}, domain.RunConfig{}.WithDefaults())

	_, err = domain.ParseManifest(retryManifest(`{"modules": {"run": {"max_calls": 501, "timeout": "11m"}}}`))
	assert.Equal(t, map[string]string{"agents.a.modules.run.max_calls": "range", "agents.a.modules.run.timeout": "range"}, detailCodes(t, err))

	_, err = domain.ParseManifest(retryManifest(`{"kind": "actor", "modules": {"run": {}}}`))
	assert.Equal(t, map[string]string{"agents.a.modules.run": "not_applicable"}, detailCodes(t, err))
}

func TestRunIsAReservedToolName(t *testing.T) {
	assert.True(t, domain.ReservedToolName(domain.RunToolName))
}
