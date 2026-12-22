// Package tooltest is the conformance suite every tool source passes: the
// static source, the MCP source, and any other alike.
package tooltest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tools"
)

// Fixture is what a source under test must offer, under one namespace:
//
//	<ns>.echo   read-only; returns its arguments as its result
//	<ns>.fail   returns an error for any arguments
//	<ns>.write  neither read-only nor idempotent (a mutative tool)
//
// and nothing named <ns>.absent.
type Fixture struct {
	Source    tools.Source
	Namespace string
}

// Factory builds a fresh fixture for one scenario.
type Factory func(t *testing.T) Fixture

// Run runs the suite.
func Run(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Fixture){
		"ExactSelector":          testExact,
		"PrefixSelector":         testPrefix,
		"NoSelectorNoTool":       testNone,
		"UnknownSelectorIsQuiet": testUnknown,
		"EchoRoundTripsJSON":     testEcho,
		"FailureIsAnError":       testFail,
		"AnnotationsCarry":       testAnnotations,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

var agent = domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1"}

func names(ts []domain.LoopTool) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

func find(t *testing.T, ts []domain.LoopTool, name string) domain.LoopTool {
	t.Helper()
	for _, x := range ts {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("tool %q not offered; have %v", name, names(ts))
	return domain.LoopTool{}
}

func testExact(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".echo"})
	require.NoError(t, err)
	assert.Equal(t, []string{f.Namespace + ".echo"}, names(ts))
	tool := ts[0]
	assert.NotEmpty(t, tool.Parameters, "a JSON Schema for the model")
	var schema map[string]any
	require.NoError(t, json.Unmarshal(tool.Parameters, &schema))
	assert.Equal(t, "object", schema["type"])
	assert.NotNil(t, tool.Call)
}

func testPrefix(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".*"})
	require.NoError(t, err)
	assert.Subset(t, names(ts), []string{f.Namespace + ".echo", f.Namespace + ".fail", f.Namespace + ".write"}, "a source may offer more under the prefix")
	for _, x := range ts {
		assert.True(t, strings.HasPrefix(x.Name, f.Namespace+"."), x.Name)
		assert.NotEmpty(t, x.Parameters, x.Name)
	}
}

func testNone(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, nil)
	require.NoError(t, err)
	assert.Empty(t, ts, "nothing selected, nothing offered")
}

func testUnknown(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".absent", "other.*"})
	require.NoError(t, err, "a selector nothing matches is not an error")
	assert.Empty(t, ts)
}

func testEcho(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".echo"})
	require.NoError(t, err)
	echo := find(t, ts, f.Namespace+".echo")
	out, err := echo.Call(context.Background(), domain.NewToolCallRecorder("call-echo"), json.RawMessage(`{"text":"ping","n":7}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"ping","n":7}`, string(out))
}

func testFail(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".fail"})
	require.NoError(t, err)
	fail := find(t, ts, f.Namespace+".fail")
	_, err = fail.Call(context.Background(), domain.NewToolCallRecorder("call-fail"), json.RawMessage(`{}`))
	require.Error(t, err, "a tool's failure is an error the loop turns into a result the model sees")
}

func testAnnotations(t *testing.T, f Fixture) {
	ts, err := f.Source.Tools(context.Background(), agent, []string{f.Namespace + ".*"})
	require.NoError(t, err)
	assert.True(t, find(t, ts, f.Namespace+".echo").Annotations.ReadOnly, "echo is read-only")
	write := find(t, ts, f.Namespace+".write").Annotations
	assert.False(t, write.ReadOnly)
	assert.False(t, write.Idempotent)
}
