package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// fakeLogs answers QueryLogs from a fixed list and records the query.
type fakeLogs struct {
	lines []domain.LogLine
	got   domain.LogQuery
}

func (f *fakeLogs) QueryLogs(_ context.Context, q domain.LogQuery) ([]domain.LogLine, error) {
	f.got = q
	if q.After == "bad" {
		return nil, domain.Invalid("bad cursor", domain.FieldDetail("after", "format", "cursor"))
	}
	var out []domain.LogLine
	for _, l := range f.lines {
		if l.ID > q.After {
			out = append(out, l)
		}
	}
	return out, nil
}

func TestReadLogs(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  at,
		Grants:     []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "alice"}, Actions: []domain.Action{domain.ActionRead}}},
	}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	logs := &fakeLogs{lines: []domain.LogLine{
		{ID: "1", At: at, Level: domain.LogInfo, Msg: "one", AgentID: "root", Source: "script"},
		{ID: "2", At: at, Level: domain.LogWarn, Msg: "two", AgentID: "root", Source: "loop"},
	}}
	uc := usecase.ReadLogs{Logs: logs}
	// The agents' logs are the journal (model.md §4 "What a participant
	// reads"): alice holds the read grant and is refused; an operator reads.
	_, err := call(domain.WithIdentity(ctx, domain.Identity{Subject: "alice", Audience: domain.AudienceCustomer}), coord, "s1", "", uc.Do, domain.LogQuery{SessionID: "s1"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a reader who is no operator: %v", err)
	alice := as(employee)

	_, err = call(domain.WithIdentity(ctx, domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}), coord, "s1", "", uc.Do, domain.LogQuery{SessionID: "s1"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	_, err = call(alice, coord, "nope", "", uc.Do, domain.LogQuery{SessionID: "nope"})
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)

	res, err := call(alice, coord, "s1", "", uc.Do, domain.LogQuery{SessionID: "s1", AgentID: "root", MinLevel: "info", Limit: 50})
	require.NoError(t, err)
	require.Len(t, res.Logs, 2)
	assert.Equal(t, "2", res.Next, "next is the last line's cursor")
	assert.Equal(t, domain.LogQuery{SessionID: "s1", AgentID: "root", MinLevel: "info", Limit: 50}, logs.got)

	res, err = call(alice, coord, "s1", "", uc.Do, domain.LogQuery{SessionID: "s1", After: "2"})
	require.NoError(t, err)
	assert.Empty(t, res.Logs)
	assert.Equal(t, "2", res.Next, "nothing new: next stays where the reader was")

	for _, q := range []domain.LogQuery{
		{SessionID: "s1", MinLevel: "verbose"},
		{SessionID: "s1", Limit: -1},
		{SessionID: "s1", Limit: domain.MaxLogLimit + 1},
		{SessionID: "s1", After: "bad"},
	} {
		_, err := call(alice, coord, "s1", "", uc.Do, q)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%+v: %v", q, err)
	}

	_, err = call(alice, coord, "s1", "", usecase.ReadLogs{}.Do, domain.LogQuery{SessionID: "s1"})
	assert.True(t, domain.HasCode(err, "unavailable"), "a node without the in-memory log store: %v", err)
}

// Route modes (model.md §4): a participant reads no log line, of its own
// instance or another's (they are the journal, §4 "What a participant
// reads"); an operator reads every instance's.
func TestReadLogsHidesAnotherInstance(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent
	at := r.clock.Now()
	table := r.res.Roots["table"]
	fake := &fakeLogs{lines: []domain.LogLine{
		{ID: "1", At: at, Level: domain.LogInfo, Msg: "table", AgentID: table, Source: "script"},
		{ID: "2", At: at, Level: domain.LogInfo, Msg: "mine", AgentID: mine.ID, Source: "script"},
		{ID: "3", At: at, Level: domain.LogInfo, Msg: "theirs", AgentID: theirs.ID, Source: "script"},
	}}
	uc := usecase.ReadLogs{Logs: fake}

	_, err := call(as(customer), r.coord, r.sid, "", uc.Do, domain.LogQuery{SessionID: r.sid})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "the session's lines: %v", err)
	_, err = call(as(customer), r.coord, r.sid, "", uc.Do, domain.LogQuery{SessionID: r.sid, AgentID: mine.ID})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "its own instance's: %v", err)
	_, err = call(as(customer), r.coord, r.sid, "", uc.Do, domain.LogQuery{SessionID: r.sid, AgentID: theirs.ID})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "?agent= naming another instance: %v", err)

	op, err := call(as(employee), r.coord, r.sid, "", uc.Do, domain.LogQuery{SessionID: r.sid})
	require.NoError(t, err)
	assert.Len(t, op.Logs, 3, "an operator (sessions:read_all) reads any instance's logs")
}
