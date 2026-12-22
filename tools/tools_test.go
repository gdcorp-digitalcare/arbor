package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/tools/tooltest"
)

func fixture(ns string) tools.Static {
	schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	return tools.Static{
		{Name: ns + ".echo", Description: "echoes", Parameters: schema, Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				return args, nil
			}},
		{Name: ns + ".fail", Description: "fails", Parameters: schema,
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				return nil, errors.New("nope")
			}},
		{Name: ns + ".write", Description: "writes", Parameters: schema,
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				return json.RawMessage(`"ok"`), nil
			}},
	}
}

func TestStaticConformance(t *testing.T) {
	tooltest.Run(t, func(*testing.T) tooltest.Fixture { return tooltest.Fixture{Source: fixture("test"), Namespace: "test"} })
}

func TestMatch(t *testing.T) {
	assert.True(t, tools.Match("dns.lookup", "dns.lookup"))
	assert.False(t, tools.Match("dns.lookup", "dns.lookups"))
	assert.True(t, tools.Match("dns.*", "dns.lookup"))
	assert.True(t, tools.Match("dns.*", "dns.a.b"))
	assert.False(t, tools.Match("dns.*", "dnsx.lookup"))
	assert.False(t, tools.Match("dns.*", "dns"))
	assert.True(t, tools.Match("*", "anything"))
	assert.True(t, tools.Selected([]string{"a.*", "b"}, "b"))
	assert.False(t, tools.Selected(nil, "b"))
}

// The registry layers sources: every source answers the selectors, a later
// source's tool of the same name replaces an earlier one's, and the
// registry conforms like any source.
func TestRegistryLayersSources(t *testing.T) {
	tooltest.Run(t, func(*testing.T) tooltest.Fixture {
		return tooltest.Fixture{Source: tools.NewRegistry(fixture("test"), fixture("extra")), Namespace: "test"}
	})
	override := tools.Static{{Name: "test.echo", Description: "the company's echo", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`"company"`), nil
		}}}
	r := tools.NewRegistry(fixture("test"))
	r.Add(override)
	ts, err := r.Tools(context.Background(), domain.Agent{}, []string{"test.*"})
	require.NoError(t, err)
	var echo domain.LoopTool
	n := 0
	for _, x := range ts {
		if x.Name == "test.echo" {
			echo, n = x, n+1
		}
	}
	assert.Equal(t, 1, n, "one echo")
	assert.Equal(t, "the company's echo", echo.Description, "the later source wins")
	out, err := echo.Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, `"company"`, string(out))
	assert.Len(t, ts, 3)
}

// The default searcher is the seam WithToolSearcher replaces.
func TestLexicalIsASearcher(t *testing.T) {
	var s tools.Searcher = tools.Lexical{}
	got, err := s.SearchTools(context.Background(), "echo", []domain.ToolInfo{{Name: "test.echo", Description: "echoes"}, {Name: "test.write", Description: "writes"}}, 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "test.echo", got[0].Name)
}
