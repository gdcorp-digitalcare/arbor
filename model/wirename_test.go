package model_test

import (
	"iter"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The rule every provider holds tool names to: OpenAI's pattern, with
// Anthropic's length limit.
var providerRule = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func TestWireNameEncodesForProviders(t *testing.T) {
	for _, tc := range []struct{ arbor, wire string }{
		{"lookup", "lookup"},
		{"get_time", "get_time"},
		{"web-search", "web-search"},
		{"supervisor.inspect", "supervisor__inspect"},
		{"github.list.issues", "github__list__issues"},
		{"x.count", "x__count"},
		{"a b", "a_20b"},
		{"a/b:c", "a_2fb_3ac"},
		{"é", "_c3_a9"},
	} {
		got := model.WireName(tc.arbor)
		assert.Equal(t, tc.wire, got, tc.arbor)
		assert.Regexp(t, providerRule, got, tc.arbor)
		assert.Equal(t, tc.arbor, model.ArborName(got), "%s round trips", tc.arbor)
	}
}

func TestWireNameTruncatesLongNamesWithAHash(t *testing.T) {
	long := "server." + strings.Repeat("tool", 20)
	other := "server." + strings.Repeat("tool", 19) + "toot"
	w1, w2 := model.WireName(long), model.WireName(other)
	assert.Len(t, w1, 64)
	assert.Regexp(t, providerRule, w1)
	assert.NotEqual(t, w1, w2, "names that share a 64-char prefix stay apart")
	assert.Equal(t, w1, model.WireName(long), "deterministic")
	assert.True(t, strings.HasPrefix(w1, "server__tooltool"))

	exact := strings.Repeat("a", 64)
	assert.Equal(t, exact, model.WireName(exact), "64 chars fit")

	names, err := model.NewWireNames("test", []model.Tool{{Name: long}})
	require.NoError(t, err)
	assert.Equal(t, long, names.Arbor(w1), "the table decodes what the string cannot")
}

func TestWireNamesDecodeThroughTheTable(t *testing.T) {
	// "a__b" is its own wire name; "a.b" encodes to it too.
	names, err := model.NewWireNames("test", []model.Tool{{Name: "x.count"}, {Name: "my__tool"}, {Name: "lookup"}})
	require.NoError(t, err)
	assert.Equal(t, "x__count", names.Wire("x.count"))
	assert.Equal(t, "x.count", names.Arbor("x__count"))
	assert.Equal(t, "my__tool", names.Arbor("my__tool"), "an original double underscore is not a dot")
	assert.Equal(t, "lookup", names.Arbor("lookup"))
	assert.Equal(t, "made_up", names.Arbor("made_up"), "a name nothing offered is kept as the model said it")
}

func TestWireNameCollisionIsAnInvalidRequest(t *testing.T) {
	_, err := model.NewWireNames("responses", []model.Tool{{Name: "a.b"}, {Name: "lookup"}, {Name: "a__b"}})
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Contains(t, err.Error(), `"a.b"`)
	assert.Contains(t, err.Error(), `"a__b"`)
	assert.Contains(t, err.Error(), "a__b")

	_, err = model.NewWireNames("responses", []model.Tool{{Name: "a.b"}, {Name: "a.b"}})
	assert.NoError(t, err, "the same name twice is not a collision of two names")
}

func TestWireNamedMapsTheRequestAndTheResponse(t *testing.T) {
	req := model.Request{
		Model: "m",
		Tools: []model.Tool{{Name: "supervisor.inspect"}, {Name: "lookup"}},
		Items: []domain.Item{
			domain.UserText("hi"),
			domain.FunctionCall("c1", "supervisor.inspect", `{}`),
			domain.FunctionResult("c1", "supervisor.inspect", "ok"),
		},
	}
	var sent model.Request
	inner := func(r model.Request) iter.Seq2[model.Event, error] {
		sent = r
		return func(yield func(model.Event, error) bool) {
			if !yield(model.Event{Type: model.EventStarted}, nil) {
				return
			}
			yield(model.Event{Type: model.EventDone, Response: &model.Response{Output: []domain.Item{
				domain.AssistantText("checking"),
				domain.FunctionCall("c2", "supervisor__inspect", `{"id":"x"}`),
				domain.FunctionCall("c3", "lookup", `{}`),
			}}}, nil)
		}
	}
	_, resp, err := model.Collect(model.WireNamed("test", req, inner))
	require.NoError(t, err)

	assert.Equal(t, "supervisor__inspect", sent.Tools[0].Name, "the provider sees the wire name")
	assert.Equal(t, "lookup", sent.Tools[1].Name)
	assert.Equal(t, "supervisor__inspect", sent.Items[1].Name, "a call in history goes out under the wire name")
	assert.Equal(t, "supervisor__inspect", sent.Items[2].Name, "and so does its result")

	assert.Equal(t, "supervisor.inspect", req.Tools[0].Name, "the caller's request is untouched")
	assert.Equal(t, "supervisor.inspect", req.Items[1].Name)
	assert.Equal(t, "supervisor.inspect", req.Items[2].Name)

	calls := resp.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "supervisor.inspect", calls[0].Name, "a returned call carries the Arbor name")
	assert.Equal(t, "lookup", calls[1].Name)
}

func TestWireNamedRefusesACollisionBeforeCalling(t *testing.T) {
	called := false
	inner := func(model.Request) iter.Seq2[model.Event, error] {
		called = true
		return func(func(model.Event, error) bool) {}
	}
	req := model.Request{Model: "m", Items: []domain.Item{domain.UserText("hi")}, Tools: []model.Tool{{Name: "a.b"}, {Name: "a__b"}}}
	_, _, err := model.Collect(model.WireNamed("test", req, inner))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.False(t, called, "a request that cannot be named on the wire is never sent")
}
