package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// streamsSession is a session whose exposed root committed two replies:
// the first appended to its stream and marked, the second still in the
// backlog. It returns the stores and the replies' positions.
func streamsSession(t *testing.T, t0 time.Time) (*memory.CoordinationStore, *memory.EphemeralStore, int64, int64) {
	t.Helper()
	ctx := context.Background()
	coord, eph := memory.NewCoordinationStore(), memory.NewEphemeralStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "s1-a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/chat"}`)}, CreatedAt: t0}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	c, ok, err := coord.ClaimAgent(ctx, "s1-a1", "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	reply := func(text string) domain.Send {
		return domain.OutboxSend(domain.OutboxEvent{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(`{"text":"` + text + `"}`)})
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: "s1-a1", Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{reply("one"), reply("two")}, Done: true}}, t0.Add(time.Second)))
	backlog, err := coord.StreamBacklog(ctx, domain.StreamQuery{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, backlog, 2)
	first := backlog[0]
	id := domain.StreamEntryID(first.Pos)
	_, err = eph.AppendStream(ctx, domain.OutboxStreamKey("s1", "s1-a1"), &id, domain.StreamFields(first), domain.AppendOpts{MaxLen: 1000, TTL: time.Hour}, t0.Add(2*time.Second))
	require.NoError(t, err)
	require.NoError(t, coord.MarkDelivered(ctx, first.Binding, first.Pos, t0.Add(2*time.Second)))
	return coord, eph, first.Pos, backlog[1].Pos
}

// The per-stream read sets each stream-bound actor's stream (its first and
// last ids, length, expiry) beside what the ledger holds for it (the
// position delivered through, the backlog, the highest position), says
// when the stream is behind its ledger, and lists the session's follows.
func TestReadSessionStreamsSetsTheStreamBesideItsLedger(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	coord, eph, delivered, waiting := streamsSession(t, t0)
	follow := domain.Follow{Kind: domain.FollowTail, Session: "s1", Actor: "s1-a1", Cursor: domain.StreamEntryID(delivered).String(), OpenedAt: t0, Reads: 2}
	u := usecase.ReadSessionStreams{Coord: coord, Ephemeral: eph, Clock: memory.NewClock(t0.Add(time.Minute)),
		Followers: func(session string) []domain.Follow {
			if session == "s1" {
				return []domain.Follow{follow}
			}
			return nil
		}}
	res, err := u.Do(context.Background(), at("s1"))
	require.NoError(t, err)
	first := domain.StreamEntryID(delivered).String()
	assert.Equal(t, usecase.ReadSessionStreamsResult{
		Session: "s1", At: t0.Add(time.Minute),
		Streams: []usecase.SessionStream{{
			Actor: "s1-a1", Binding: domain.StreamBindingID("s1-a1"),
			Stream:   usecase.StreamWindow{Length: 1, First: first, Last: first, ExpiresAt: t0.Add(2*time.Second + time.Hour)},
			Position: delivered, Delivered: delivered,
			Backlog: usecase.StreamBacklogOf{Rows: 1, OldestAt: t0.Add(time.Second), Highest: waiting},
			Highest: waiting, Behind: true,
		}},
		Followers: []domain.Follow{follow},
	}, res)

	_, err = u.Do(context.Background(), domain.AppCaller(employee, "demo"))
	assert.True(t, domain.HasCode(err, domain.CodeInternal), "a caller resolved against no session: %v", err)
}

// A stream that holds less than its binding delivered (expired, or lost
// with a restart of the memory ephemeral store) is behind its ledger with
// no backlog: nothing will pump the delivered rows again.
func TestReadSessionStreamsSaysAStreamLostWhatItWasGiven(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	coord, _, delivered, waiting := streamsSession(t, t0)
	ctx := context.Background()
	require.NoError(t, coord.MarkDelivered(ctx, domain.StreamBindingID("s1-a1"), waiting, t0.Add(3*time.Second)))
	u := usecase.ReadSessionStreams{Coord: coord, Ephemeral: memory.NewEphemeralStore(), Clock: memory.NewClock(t0)}
	res, err := u.Of(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, res.Streams, 1)
	st := res.Streams[0]
	assert.Equal(t, usecase.StreamWindow{}, st.Stream, "the stream is gone")
	assert.Equal(t, waiting, st.Delivered)
	assert.Equal(t, waiting, st.Position)
	assert.Equal(t, usecase.StreamBacklogOf{}, st.Backlog)
	assert.Equal(t, waiting, st.Highest)
	assert.True(t, st.Behind)
	assert.Equal(t, []domain.Follow{}, res.Followers, "no registry: none listed")
	assert.Greater(t, waiting, delivered)
}

// A binding that has appended nothing starts at the ledger's position when
// it was made: that is no row of its own, so a stream with nothing to give
// is not behind.
func TestReadSessionStreamsOfAStreamThatHadNothingToGive(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "demo", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "s1-a1", SessionID: "s1", DefinitionURN: "demo:root:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/chat"}`)}, CreatedAt: t0}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	_, _, err := coord.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: "s1-a1", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"hi"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)
	require.NoError(t, coord.MarkDelivered(ctx, domain.StreamBindingID("s1-a1"), 1, t0), "the binding's position at the post, as a StartNow binding made later would hold")
	res, err := usecase.ReadSessionStreams{Coord: coord, Ephemeral: memory.NewEphemeralStore(), Clock: memory.NewClock(t0)}.Of(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, res.Streams, 1)
	st := res.Streams[0]
	assert.Equal(t, int64(1), st.Position)
	assert.Zero(t, st.Delivered, "the row there is a post, not one of the stream's")
	assert.Zero(t, st.Highest)
	assert.False(t, st.Behind)
}

// The expiry is a read of its own: when it alone fails, the stream reads
// as before with its expiry not known (absent), never a failed read.
func TestReadSessionStreamsWithTheExpiryNotKnown(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	coord, eph, delivered, _ := streamsSession(t, t0)
	eph.FailNext("StreamExpiry", nil)
	res, err := usecase.ReadSessionStreams{Coord: coord, Ephemeral: eph, Clock: memory.NewClock(t0.Add(time.Minute))}.Of(context.Background(), "s1")
	require.NoError(t, err)
	require.Len(t, res.Streams, 1)
	first := domain.StreamEntryID(delivered).String()
	assert.Equal(t, usecase.StreamWindow{Length: 1, First: first, Last: first}, res.Streams[0].Stream)
}
