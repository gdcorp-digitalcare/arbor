//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-64: a watch's connection that went half-open (the peer gone, no FIN or
// RST) is noticed by the watch's own ping. The connection runs through an
// in-process proxy that can go silent; the ping's tick and its deadline are
// the test's. No duration is asserted: a hang guard only.

// pinged is a store on a pool through a silenceable proxy, its ping the
// test's, and the direct pool a notice is sent through.
func pinged(t *testing.T) (*postgres.CoordinationStore, *integtest.Proxy, *integtest.ManualPing, func(channel, payload string)) {
	t.Helper()
	direct := newPool(t)
	proxy := integtest.NewProxy(t, direct)
	m := integtest.NewManualPing()
	s, err := postgres.NewCoordinationStore(context.Background(), proxy.Via(t, direct), postgres.WithListenerPing(m.Ping()))
	require.NoError(t, err)
	notify := func(channel, payload string) {
		_, err := direct.Exec(context.Background(), `SELECT pg_notify($1, $2)`, channel, payload)
		require.NoError(t, err)
	}
	return s, proxy, m, notify
}

func closes[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	guard := time.After(30 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-guard:
			require.FailNow(t, what+" never closed")
		}
	}
}

func hears[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v, ok := <-ch:
		require.True(t, ok, "%s closed", what)
		return v
	case <-time.After(30 * time.Second):
		require.FailNow(t, what+" heard nothing")
	}
	panic("unreachable")
}

const (
	workPayload  = `{"agent_id":"a1","session_id":"s1","node_hint":"n1"}`
	evictPayload = `{"agent_id":"a1","new_epoch":7}`
)

func TestAWorkWatchThatHearsSurvivesThePings(t *testing.T) {
	s, _, m, notify := pinged(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	for range 4 {
		m.Tick(t)
	}
	notify("agent_work", workPayload)
	assert.Equal(t, domain.WorkNotice{AgentID: "a1", SessionID: "s1", NodeHint: "n1"}, hears(t, ch, "the work watch after four pings"))
}

func TestAnEvictWatchThatHearsSurvivesThePings(t *testing.T) {
	s, _, m, notify := pinged(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.WatchEvict(ctx)
	require.NoError(t, err)
	for range 4 {
		m.Tick(t)
	}
	notify("agent_evict", evictPayload)
	assert.Equal(t, domain.EvictNotice{AgentID: "a1", NewEpoch: 7}, hears(t, ch, "the evict watch after four pings"))
}

func TestASilentWorkWatchIsEndedByThePing(t *testing.T) {
	s, proxy, m, _ := pinged(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	proxy.Silence()
	m.Tick(t)
	select {
	case <-proxy.Swallowed(): // the ping went out and nothing answers it
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the ping never went out")
	}
	assert.NoError(t, ctx.Err(), "the caller's context is live")
	m.Late()
	closes(t, ch, "the silent work watch")
	assert.NoError(t, ctx.Err(), "and it closed under a live context")
}

func TestASilentEvictWatchIsEndedByThePing(t *testing.T) {
	s, proxy, m, _ := pinged(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.WatchEvict(ctx)
	require.NoError(t, err)
	proxy.Silence()
	m.Tick(t)
	select {
	case <-proxy.Swallowed():
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the ping never went out")
	}
	m.Late()
	closes(t, ch, "the silent evict watch")
	assert.NoError(t, ctx.Err())
}
