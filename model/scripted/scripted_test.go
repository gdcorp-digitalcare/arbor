package scripted_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

// A responder that calls a tool first and answers once the result is in:
// the sequence "call spawn, then on the next request answer" is decided
// from the request, not from a global order.
func TestRespondsPerRequestWithCallsThenText(t *testing.T) {
	p := scripted.New("scripted", func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "lookup") {
			return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{"q": scripted.LastUserText(req)}})
		}
		return scripted.Text("found it")
	})
	assert.Equal(t, "scripted", p.Name())
	assert.True(t, p.Capabilities().Tools)

	first := model.Request{Model: "m", Items: []domain.Item{domain.UserText("books?")}, Tools: []model.Tool{{Name: "lookup"}}}
	_, resp, err := model.Collect(p.Generate(context.Background(), first))
	require.NoError(t, err)
	calls := resp.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "lookup", calls[0].Name)
	assert.JSONEq(t, `{"q":"books?"}`, calls[0].Arguments)
	assert.NotEmpty(t, calls[0].CallID)
	assert.Equal(t, "m", resp.Model)
	assert.Equal(t, model.FinishStop, resp.Finish)
	assert.Positive(t, resp.Usage.Input, "usage is estimated from the request")

	second := first
	second.Stream = true
	second.Items = append(append([]domain.Item(nil), first.Items...), calls[0], domain.FunctionResult(calls[0].CallID, "lookup", "a book"))
	assert.True(t, scripted.CalledSinceUser(second, "lookup"))
	deltas, resp, err := model.Collect(p.Generate(context.Background(), second))
	require.NoError(t, err)
	assert.Equal(t, "found it", resp.Text())
	assert.Equal(t, "found it", deltas[0]+deltas[1], "a streamed request gets the text as deltas")
	assert.Empty(t, resp.Calls())

	got := p.Requests()
	require.Len(t, got, 2)
	assert.Equal(t, "books?", scripted.LastUserText(got[1]))
	assert.Equal(t, domain.ItemFunctionCallResult, scripted.Last(got[1]).Kind())
}

func TestCallIDsAreUniqueAcrossRequests(t *testing.T) {
	p := scripted.New("scripted", func(model.Request) scripted.Reply {
		return scripted.Calls(scripted.Call{Name: "a"}, scripted.Call{Name: "b", Args: `{"x":1}`})
	})
	seen := map[string]bool{}
	for range 3 {
		_, resp, err := model.Collect(p.Generate(context.Background(), model.Request{}))
		require.NoError(t, err)
		for _, c := range resp.Calls() {
			assert.False(t, seen[c.CallID], c.CallID)
			seen[c.CallID] = true
		}
		assert.Equal(t, "{}", resp.Calls()[0].Arguments, "no args is an empty object")
	}
}

func TestErrorsAndDefaults(t *testing.T) {
	boom := errors.New("boom")
	p := scripted.New("scripted", func(model.Request) scripted.Reply { return scripted.Reply{Err: boom} })
	_, _, err := model.Collect(p.Generate(context.Background(), model.Request{}))
	assert.ErrorIs(t, err, boom)

	p.SetResponder(func(model.Request) scripted.Reply { return scripted.Calls(scripted.Call{Name: "a", Args: "not json"}) })
	_, _, err = model.Collect(p.Generate(context.Background(), model.Request{}))
	assert.Error(t, err, "a script with bad arguments fails the call, never sends them")

	p.SetResponder(nil)
	_, resp, err := model.Collect(p.Generate(context.Background(), model.Request{}))
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Text())
	assert.Len(t, p.Requests(), 3)
	assert.True(t, scripted.Offers(model.Request{Tools: []model.Tool{{Name: "x"}}}, "x"))
}

// A responder that holds one request until another is answered orders the
// calls it makes: a call is numbered when it is answered, not when its
// request arrived, so a test that waits inside its responder for a fact
// gets the same ids on every run however the requests raced in.
func TestCallIDsFollowTheOrderRequestsAreAnswered(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	p := scripted.New("scripted", func(req model.Request) scripted.Reply {
		if scripted.LastUserText(req) == "early" {
			close(entered)
			<-release
		}
		return scripted.Calls(scripted.Call{Name: scripted.LastUserText(req)})
	})
	ask := func(text string) *model.Response {
		_, resp, err := model.Collect(p.Generate(context.Background(), model.Request{Model: "m", Items: []domain.Item{domain.UserText(text)}}))
		require.NoError(t, err)
		return resp
	}
	early := make(chan *model.Response, 1)
	go func() { early <- ask("early") }()
	<-entered
	late := ask("late")
	close(release)
	held := <-early

	assert.Equal(t, "call-1-1", late.Calls()[0].CallID, "the request answered first is numbered first")
	assert.Equal(t, "call-2-1", held.Calls()[0].CallID, "the held request is numbered when it is answered")
	assert.Equal(t, "scripted-1", late.ID)
	assert.Equal(t, "scripted-2", held.ID)
	assert.Equal(t, "early", scripted.LastUserText(p.Requests()[0]), "requests are still kept in arrival order")
}

// A fixed latency (a load test's stand-in for a real model's) holds every
// answer that long, and a call whose context ends meanwhile ends with it
// at once, its request still seen.
func TestLatencyHoldsTheAnswerAndYieldsToTheContext(t *testing.T) {
	p := scripted.New("scripted", nil)
	p.SetLatency(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := model.Collect(p.Generate(ctx, model.Request{}))
	assert.ErrorIs(t, err, context.Canceled, "a cancelled call does not wait out the latency")
	assert.Len(t, p.Requests(), 1)
	assert.Equal(t, time.Hour, p.Latency())

	p.SetLatency(0)
	_, resp, err := model.Collect(p.Generate(context.Background(), model.Request{}))
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Text(), "no latency answers at once")
}
