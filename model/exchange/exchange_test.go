package exchange_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/exchange"
	"github.com/loaapp/arbor/store/memory"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
)

func sample() domain.Exchange {
	return domain.Exchange{V: domain.ExchangeVersion, At: t0, SessionID: "s1", AgentID: "s1-a1", DefinitionURN: "demo:root:1",
		Epoch: 2, Step: 3, Call: 1, Purpose: "generate", Served: &domain.Served{Provider: "chat", Model: "m"},
		Request:  json.RawMessage(`{"instructions":"be brief","items":[]}`),
		Response: json.RawMessage(`{"text":"hi"}`), Usage: &domain.Usage{Input: 3, Output: 1}, LatencyMS: 12}
}

func TestArtifactSinkStoresTheRecordAndSetsItsRef(t *testing.T) {
	arts := memory.NewArtifactStore()
	sink := exchange.NewArtifactSink(arts, memory.NewClock(t0))
	x := sample()
	require.NoError(t, sink.Record(ctx, &x))
	require.NotEmpty(t, x.Ref)

	art, data, err := arts.Get(ctx, "s1", x.Ref)
	require.NoError(t, err)
	assert.Equal(t, domain.ExchangeMIME, art.Mime)
	assert.Equal(t, exchange.CreatedBy, art.CreatedBy)
	assert.Equal(t, t0, art.CreatedAt)

	back, err := domain.DecodeExchange(art, data)
	require.NoError(t, err)
	assert.Equal(t, x.Ref, back.Ref, "the ref is the artifact's")
	assert.Equal(t, "generate", back.Purpose)
	assert.JSONEq(t, string(x.Request), string(back.Request))
	assert.Equal(t, x.Usage, back.Usage)
	assert.NotContains(t, string(data), `"ref"`, "the stored bytes carry no ref: the ref is their address")
}

func TestArtifactSinkRefusesAnExchangeWithoutSession(t *testing.T) {
	sink := exchange.NewArtifactSink(memory.NewArtifactStore(), memory.NewClock(t0))
	x := sample()
	x.SessionID = ""
	err := sink.Record(ctx, &x)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Empty(t, x.Ref)
}

func TestDecodeRefusesAnotherArtifact(t *testing.T) {
	_, err := domain.DecodeExchange(domain.Artifact{Ref: "art_1", Mime: "application/json"}, []byte(`{}`))
	assert.True(t, domain.HasCode(err, "not_found.exchange"), "%v", err)
}

type sinkFn func(context.Context, *domain.Exchange) error

func (f sinkFn) Record(ctx context.Context, x *domain.Exchange) error { return f(ctx, x) }

func TestTeeHandsLaterSinksTheRef(t *testing.T) {
	arts := memory.NewArtifactStore()
	var seen string
	copySink := sinkFn(func(_ context.Context, x *domain.Exchange) error { seen = x.Ref; return nil })
	x := sample()
	require.NoError(t, exchange.Tee(exchange.NewArtifactSink(arts, memory.NewClock(t0)), nil, copySink).Record(ctx, &x))
	assert.NotEmpty(t, x.Ref)
	assert.Equal(t, x.Ref, seen, "a copy sink sees the record's ref")
}

func TestTeeTriesEverySinkAndJoinsErrors(t *testing.T) {
	first, second := errors.New("record failed"), errors.New("copy failed")
	var calls int
	failing := func(err error) domain.ExchangeSink {
		return sinkFn(func(context.Context, *domain.Exchange) error { calls++; return err })
	}
	x := sample()
	err := exchange.Tee(failing(first), failing(nil), failing(second)).Record(ctx, &x)
	assert.Equal(t, 3, calls, "a failing sink never stops the others")
	assert.ErrorIs(t, err, first)
	assert.ErrorIs(t, err, second)
}

func TestTeeOfNothing(t *testing.T) {
	assert.Nil(t, exchange.Tee())
	assert.Nil(t, exchange.Tee(nil, nil))
	one := exchange.NewArtifactSink(memory.NewArtifactStore(), memory.NewClock(t0))
	assert.Same(t, one, exchange.Tee(one).(*exchange.ArtifactSink), "one sink needs no fan-out")
}

func TestReaderReadsASessionsExchangesOldestFirst(t *testing.T) {
	arts := memory.NewArtifactStore()
	sink := exchange.NewArtifactSink(arts, memory.NewClock(t0))
	late, early, other := sample(), sample(), sample()
	late.At, late.Call = t0.Add(time.Minute), 1
	early.Epoch, early.Call = 2, 2
	other.SessionID = "s2"
	for _, x := range []*domain.Exchange{&late, &early, &other} {
		require.NoError(t, sink.Record(ctx, x))
	}
	_, err := arts.Put(ctx, "s1", "text/plain", []byte("not an exchange"), "u", t0)
	require.NoError(t, err)

	got, err := exchange.NewReader(arts).SessionExchanges(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, got, 2, "the session's exchanges, nothing else")
	assert.Equal(t, []string{early.Ref, late.Ref}, []string{got[0].Ref, got[1].Ref})
	none, err := exchange.NewReader(arts).SessionExchanges(ctx, "nobody")
	require.NoError(t, err)
	assert.Empty(t, none)
}
