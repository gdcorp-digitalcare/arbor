package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// interceptManifest is a definition with two model roles, an agent whose
// lookup tool declares an output schema, and one without.
func interceptManifest() domain.Manifest {
	return domain.Manifest{
		Models: map[string]domain.ModelRole{"fast": {}, "smart": {Default: "fast"}},
		Agents: map[string]domain.AgentDef{
			"desk":  {Model: "smart", ToolOutput: map[string]json.RawMessage{"lookup": json.RawMessage(`{"type":"object"}`)}},
			"clerk": {Model: "fast"},
		},
	}
}

func raws(vs ...string) []json.RawMessage {
	out := make([]json.RawMessage, len(vs))
	for i, v := range vs {
		out[i] = json.RawMessage(v)
	}
	return out
}

// Every cutpoint the table names parses; anything else is refused with a
// field detail on the entry.
func TestParseCutpoint(t *testing.T) {
	for _, c := range []struct {
		in   string
		want domain.Cutpoint
	}{
		{"model", domain.Cutpoint{Kind: domain.CutModel}},
		{"model:fast", domain.Cutpoint{Kind: domain.CutModel, Name: "fast"}},
		{"tool", domain.Cutpoint{Kind: domain.CutTool}},
		{"tool:lookup", domain.Cutpoint{Kind: domain.CutTool, Name: "lookup"}},
		{"tool:crm.lookup", domain.Cutpoint{Kind: domain.CutTool, Name: "crm.lookup"}},
		{"module:memory.recall", domain.Cutpoint{Kind: domain.CutModule, Name: "memory", Method: "recall"}},
		{"http:api.example.com", domain.Cutpoint{Kind: domain.CutHTTP, Name: "api.example.com"}},
		{"http:*.example.com", domain.Cutpoint{Kind: domain.CutHTTP, Name: "*.example.com"}},
		{"kernel:commit", domain.Cutpoint{Kind: domain.CutKernel, Name: "commit"}},
	} {
		got, err := domain.ParseCutpoint(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
		assert.Equal(t, c.in, got.String())
	}
	for _, bad := range []string{"", "models", "model:", "model:Fast!", "tool:", "module:memory", "module:.recall", "module:memory.", "http:", "http:a b", "kernel:", "kernel:disk", "wire:x"} {
		_, err := domain.ParseCutpoint(bad)
		assert.Error(t, err, bad)
	}
}

func checkIntercepts(t *testing.T, fork bool, is ...domain.Intercept) error {
	t.Helper()
	return domain.CheckIntercepts(is, interceptManifest(), fork, false)
}

// detailFields is the fields an invalid table's error names.
func interceptFields(t *testing.T, err error) map[string]string {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidIntercepts), "code %s", domain.CodeOf(err))
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}

// A table each of whose rows a cutpoint admits passes; each mode's own
// fields are refused on another mode, and the needs of a mode (a fork, an
// output schema) are checked against the definition.
func TestCheckIntercepts(t *testing.T) {
	ok := []domain.Intercept{
		{Cutpoint: "model", Mode: "recorded", Tolerate: []string{"instructions", "tools"}, Strict: true},
		{Cutpoint: "model:fast", Mode: "stub", Values: raws(`"hello"`, `{"text":"hi","calls":[{"name":"lookup","arguments":{"q":1}}]}`)},
		{Cutpoint: "tool", Mode: "live"},
		{Cutpoint: "tool:lookup", Mode: "fuzz", Invalid: true},
		{Cutpoint: "tool:ship", Mode: "fault", Fault: &domain.Fault{Kind: "timeout"}, After: 2, Every: 3},
		{Cutpoint: "module:memory.recall", Mode: "stub", Values: raws(`[]`)},
		{Cutpoint: "http:api.example.com", Mode: "fault", Fault: &domain.Fault{Kind: "refused"}},
		{Cutpoint: "http:*.example.org", Mode: "stub", Values: raws(`{"status":404,"json":{"error":"none"}}`)},
	}
	if err := checkIntercepts(t, true, ok...); err != nil {
		t.Fatalf("%v %+v", err, domain.As(err).Details)
	}
	require.NoError(t, checkIntercepts(t, false, domain.Intercept{Cutpoint: "tool:lookup", Mode: "generate"}))
	require.NoError(t, checkIntercepts(t, false), "an empty table")

	fields := interceptFields(t, checkIntercepts(t, false,
		domain.Intercept{Cutpoint: "model", Mode: "recorded"},                                      // 0: needs a fork
		domain.Intercept{Cutpoint: "model:fast", Mode: "generate"},                                 // 1: not a model's
		domain.Intercept{Cutpoint: "tool:spawn", Mode: "stub", Values: raws(`1`)},                  // 2: a platform tool
		domain.Intercept{Cutpoint: "tool:ship", Mode: "generate"},                                  // 3: no output schema
		domain.Intercept{Cutpoint: "tool:lookup", Mode: "stub"},                                    // 4: a stub with no value
		domain.Intercept{Cutpoint: "model:slow", Mode: "live"},                                     // 5: no such role
		domain.Intercept{Cutpoint: "tool:find", Mode: "live", Strict: true},                        // 6: strict on live
		domain.Intercept{Cutpoint: "http:api.example.com", Mode: "fuzz"},                           // 7: http has no schema
		domain.Intercept{Cutpoint: "tool:x", Mode: "fault", Fault: &domain.Fault{Kind: "refused"}}, // 8: not a tool's fault
		domain.Intercept{Cutpoint: "tool:y", Mode: "stub", Values: raws(`1`), After: 2},            // 9: after on a stub
		domain.Intercept{Cutpoint: "tool:z", Mode: "yolo"},                                         // 10
		domain.Intercept{Cutpoint: "tool:z", Mode: "live"},                                         // 11: the same cutpoint twice
		domain.Intercept{Cutpoint: "module:memory.recall", Mode: "recorded"},                       // 12: not built
		domain.Intercept{Cutpoint: "model:smart", Mode: "stub", Values: raws(`7`)},                 // 13: no model reply
	))
	assert.Equal(t, map[string]string{
		"intercepts[0].mode":      "requires_fork",
		"intercepts[1].mode":      "enum",
		"intercepts[2].cutpoint":  "reserved",
		"intercepts[3].mode":      "requires_output",
		"intercepts[4].values":    "required",
		"intercepts[5].cutpoint":  "unknown_role",
		"intercepts[6].strict":    "requires",
		"intercepts[7].mode":      "enum",
		"intercepts[8].fault":     "enum",
		"intercepts[9].after":     "requires",
		"intercepts[10].mode":     "enum",
		"intercepts[11].cutpoint": "duplicate",
		"intercepts[12].mode":     "enum",
		"intercepts[13].values":   "format",
	}, fields)
	// a tolerated part is one a request has
	fields = interceptFields(t, checkIntercepts(t, true, domain.Intercept{Cutpoint: "model", Mode: "recorded", Tolerate: []string{"items"}}))
	assert.Equal(t, map[string]string{"intercepts[0].tolerate": "enum"}, fields)
}

// generate and fuzz need an output schema the definition declares for the
// tool, whatever else the row says; a cutpoint that does not parse is the
// table's error on that row, not a failure of the whole check.
func TestCheckInterceptsNeedsAnOutputAndAParsedCutpoint(t *testing.T) {
	fields := interceptFields(t, checkIntercepts(t, true,
		domain.Intercept{Cutpoint: "tool:ship", Mode: "fuzz"},                        // 0: no output schema
		domain.Intercept{Cutpoint: "tool:ship", Mode: "fuzz", Invalid: true},         // 1: nor for an invalid draw (and a duplicate)
		domain.Intercept{Cutpoint: "tool", Mode: "generate"},                         // 2: every tool: no one schema
		domain.Intercept{Cutpoint: "wire:x", Mode: "live"},                           // 3: not a cutpoint
		domain.Intercept{Cutpoint: "module:memory", Mode: "stub", Values: raws(`1`)}, // 4: no method
	))
	assert.Equal(t, "requires_output", fields["intercepts[0].mode"])
	assert.Contains(t, fields, "intercepts[1].cutpoint", "the same cutpoint twice")
	assert.Equal(t, "requires_output", fields["intercepts[2].mode"])
	assert.Contains(t, fields, "intercepts[3].cutpoint")
	assert.Contains(t, fields, "intercepts[4].cutpoint")
	require.NoError(t, checkIntercepts(t, true, domain.Intercept{Cutpoint: "tool:lookup", Mode: "fuzz", Invalid: true}), "lookup declares one")
}

// The kernel's cutpoints are a --dev node's (docs/2026-10-21-design-eval.md §10): a
// node that arms no kernel faults refuses a known one, saying where it is
// answered, never silently ignoring it; a node that arms them admits it,
// on the fault mode only, with its schedule.
func TestCheckInterceptsKernelIsADevNodes(t *testing.T) {
	for _, f := range []string{"commit", "lease", "ephemeral", "artifact"} {
		row := domain.Intercept{Cutpoint: "kernel:" + f, Mode: "fault", After: 2, Every: 3}
		err := checkIntercepts(t, true, row)
		require.Error(t, err)
		assert.Equal(t, domain.CodeInterceptUnavailable, domain.CodeOf(err))
		assert.Contains(t, domain.As(err).Reason, "--dev")
		assert.NoError(t, domain.CheckIntercepts([]domain.Intercept{row}, interceptManifest(), false, true), f)
	}
	fields := interceptFields(t, domain.CheckIntercepts([]domain.Intercept{{Cutpoint: "kernel:commit", Mode: "stub", Values: raws(`1`)}}, interceptManifest(), true, true))
	assert.Contains(t, fields, "intercepts[0].mode", "a kernel cutpoint takes a fault only")
	fields = interceptFields(t, domain.CheckIntercepts([]domain.Intercept{{Cutpoint: "kernel:lease", Mode: "fault", Fault: &domain.Fault{Kind: "timeout"}}}, interceptManifest(), true, true))
	assert.Contains(t, fields, "intercepts[0].fault")
}

// A table's kernel rows are the ones the node's chaos decorator arms.
func TestInterceptsKernelRows(t *testing.T) {
	is := domain.Intercepts{{Cutpoint: "tool:lookup", Mode: "fault"}, {Cutpoint: "kernel:commit", Mode: "fault", Every: 2}, {Cutpoint: "kernel:artifact", Mode: "fault"}}
	assert.Equal(t, domain.Intercepts{is[1], is[2]}, is.Kernel())
	assert.Empty(t, domain.Intercepts{{Cutpoint: "model", Mode: "live"}}.Kernel())
	assert.Equal(t, domain.Fault{Kind: "error"}, is[1].FaultOf(), "a kernel fault's default is the store's error")
}

// The table resolves a call to its row: a named row over the cutpoint's
// every-call row, a host by the http host patterns.
func TestInterceptsFind(t *testing.T) {
	is := domain.Intercepts{
		{Cutpoint: "model", Mode: "recorded"},
		{Cutpoint: "model:fast", Mode: "live"},
		{Cutpoint: "tool", Mode: "live"},
		{Cutpoint: "tool:lookup", Mode: "stub", Values: raws(`1`)},
		{Cutpoint: "module:memory.recall", Mode: "stub", Values: raws(`[]`)},
		{Cutpoint: "http:*.example.com", Mode: "fault"},
	}
	m, ok := is.Model("fast")
	require.True(t, ok)
	assert.Equal(t, "live", m.Mode)
	m, _ = is.Model("smart")
	assert.Equal(t, "recorded", m.Mode)
	m, _ = is.Model("")
	assert.Equal(t, "recorded", m.Mode)
	tl, _ := is.Tool("lookup")
	assert.Equal(t, "stub", tl.Mode)
	tl, _ = is.Tool("other")
	assert.Equal(t, "live", tl.Mode)
	_, ok = is.Module("memory", "remember")
	assert.False(t, ok)
	_, ok = is.Module("memory", "recall")
	assert.True(t, ok)
	_, ok = is.HTTP("api.example.com")
	assert.True(t, ok)
	_, ok = is.HTTP("example.net")
	assert.False(t, ok)
	_, ok = domain.Intercepts{}.Tool("lookup")
	assert.False(t, ok)
}

// A stub serves its values in order, the last repeated; a fault applies
// from its after-th call, to every every-th, or to every call.
func TestInterceptStubAndFaultSchedule(t *testing.T) {
	s := domain.Intercept{Mode: "stub", Values: raws(`1`, `2`)}
	assert.Equal(t, "1", string(s.Value(1)))
	assert.Equal(t, "2", string(s.Value(2)))
	assert.Equal(t, "2", string(s.Value(9)))
	var hits []int
	for k := 1; k <= 8; k++ {
		if (domain.Intercept{Mode: "fault", After: 3, Every: 2}).Faults(k) {
			hits = append(hits, k)
		}
	}
	assert.Equal(t, []int{4, 6, 8}, hits)
	assert.True(t, domain.Intercept{Mode: "fault"}.Faults(1))
	assert.False(t, domain.Intercept{Mode: "fault", After: 2}.Faults(1))
	assert.Equal(t, domain.Fault{Kind: "error"}, domain.Intercept{Cutpoint: "tool:x", Mode: "fault"}.FaultOf())
	assert.Equal(t, domain.Fault{Kind: "unavailable", Retryable: true}, domain.Intercept{Cutpoint: "module:m.x", Mode: "fault"}.FaultOf())
}

// The session's table, seed and scenario are read from its params.
func TestInterceptsOfParams(t *testing.T) {
	p := json.RawMessage(`{"intercepts":[{"cutpoint":"tool:lookup","mode":"stub","values":[1]}],"seed":42,"scenario":"the order shipped late"}`)
	is := domain.InterceptsOf(p)
	require.Len(t, is, 1)
	assert.Equal(t, "tool:lookup", is[0].Cutpoint)
	seed, ok := domain.SeedOf(p)
	require.True(t, ok)
	assert.Equal(t, int64(42), seed)
	assert.Equal(t, "the order shipped late", domain.ScenarioOf(p))
	_, ok = domain.SeedOf(json.RawMessage(`{}`))
	assert.False(t, ok)
	assert.Empty(t, domain.InterceptsOf(nil))
}

// A seeded source keyed by the seed and its parts draws the same under the
// same seed and parts, and otherwise apart.
func TestSeededFor(t *testing.T) {
	draw := func(r domain.Random) []int {
		out := make([]int, 6)
		for i := range out {
			out[i] = r.Intn(1000)
		}
		return out
	}
	a := draw(domain.SeededFor(7, "desk", "1"))
	assert.Equal(t, a, draw(domain.SeededFor(7, "desk", "1")))
	assert.NotEqual(t, a, draw(domain.SeededFor(8, "desk", "1")))
	assert.NotEqual(t, a, draw(domain.SeededFor(7, "desk", "2")))
	assert.NotEqual(t, draw(domain.SeededFor(7, "ab", "c")), draw(domain.SeededFor(7, "a", "bc")), "parts are separated")
}
