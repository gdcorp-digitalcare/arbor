package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A root ends its session naming a successor (docs/model.md §2.1 "The
// successor"): the outcome carries the next session's inputs and labels.
func TestEndSessionOutcome_Successor(t *testing.T) {
	o, err := domain.EndSessionOutcome([]byte(`{"summary": "chapter one", "successor": {"params": {"level": 2}, "labels": {"chapter": "2"}}}`))
	require.NoError(t, err)
	require.NotNil(t, o.Successor)
	assert.JSONEq(t, `{"level": 2}`, string(o.Successor.Params))
	assert.Equal(t, map[string]string{"chapter": "2"}, o.Successor.Labels)

	o, err = domain.EndSessionOutcome([]byte(`{"successor": {}}`))
	require.NoError(t, err)
	require.NotNil(t, o.Successor, "an empty successor is a successor with the defaults")

	o, err = domain.EndSessionOutcome([]byte(`{"summary": "done"}`))
	require.NoError(t, err)
	assert.Nil(t, o.Successor, "no successor named, none")

	for name, raw := range map[string]string{
		"params not an object": `{"successor": {"params": [1]}}`,
		"labels not strings":   `{"successor": {"labels": {"chapter": 2}}}`,
		"successor not object": `{"successor": "next"}`,
	} {
		_, err := domain.EndSessionOutcome([]byte(raw))
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
}

// The mode decides whether a successor may be named: once forbids it (one
// session ever), many and one allow it, and so does a session with no
// partition (a linked new session).
func TestSuccessorAllowed(t *testing.T) {
	ses := func(partition string, mode domain.PartitionMode) domain.Session {
		return domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Partition: partition, PartitionMode: mode}}
	}
	assert.NoError(t, domain.SuccessorAllowed(ses("acme", domain.PartitionMany)))
	assert.NoError(t, domain.SuccessorAllowed(ses("acme", domain.PartitionOne)))
	assert.NoError(t, domain.SuccessorAllowed(ses("", "")))
	err := domain.SuccessorAllowed(ses("acme", domain.PartitionOnce))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSuccessor), "%v", err)
}

// The close owes the successor's open (a lifecycle row the node makes) when
// the outcome names one: not for a fork, not when none is named, not twice.
func TestSuccessorCallOf(t *testing.T) {
	s := domain.Session{ID: "p", Definition: domain.Definition{App: "care", Partition: "acme", Revision: 3, PartitionMode: domain.PartitionOne}}
	c, ok := domain.SuccessorCallOf(s, json.RawMessage(`{"status": "succeeded", "end_reason": "resolved", "successor": {"params": {"level": 2}}}`))
	require.True(t, ok)
	assert.Equal(t, domain.LifecycleCall{Session: "p", App: "care", Partition: "acme", Revision: 3, Call: domain.KernelSessionSuccessor,
		Successor: json.RawMessage(`{"params":{"level":2}}`)}, c)

	_, ok = domain.SuccessorCallOf(s, json.RawMessage(`{"status": "succeeded"}`))
	assert.False(t, ok, "no successor named")
	_, ok = domain.SuccessorCallOf(s, nil)
	assert.False(t, ok, "no outcome")

	fork := s
	fork.ForkedFrom = &domain.ForkOrigin{Session: "o", At: 3}
	_, ok = domain.SuccessorCallOf(fork, json.RawMessage(`{"successor": {}}`))
	assert.False(t, ok, "a fork opens no successor")

	linked := s
	linked.Successor = "s2"
	_, ok = domain.SuccessorCallOf(linked, json.RawMessage(`{"successor": {}}`))
	assert.False(t, ok, "already continued")
}

// The store links a successor to its predecessor in the transaction that
// creates it: the predecessor must be the same app's, in the same
// partition, ended, not a fork, and not continued already.
func TestSuccessorLinkRefusal(t *testing.T) {
	pred := domain.Session{ID: "p", Definition: domain.Definition{App: "care", Partition: "acme", PartitionMode: domain.PartitionOne}, Status: domain.SessionClosed}
	succ := domain.Session{ID: "s", Predecessor: "p", Definition: domain.Definition{App: "care", Partition: "acme", PartitionMode: domain.PartitionOne}, Status: domain.SessionRunning}
	assert.NoError(t, domain.SuccessorLinkRefusal(succ, &pred))
	archived := pred
	archived.Status = domain.SessionArchived
	assert.NoError(t, domain.SuccessorLinkRefusal(succ, &archived))

	err := domain.SuccessorLinkRefusal(succ, nil)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)

	continued := pred
	continued.Successor = "s0"
	err = domain.SuccessorLinkRefusal(succ, &continued)
	require.True(t, domain.HasCode(err, domain.CodeSuccessorExists), "%v", err)
	assert.Equal(t, "s0", domain.As(err).Details[0].Value, "the conflict names the successor")
	assert.False(t, domain.As(err).Retryable)

	for name, mut := range map[string]func(p *domain.Session){
		"another app":       func(p *domain.Session) { p.App = "rpg" },
		"another partition": func(p *domain.Session) { p.Partition = "globex" },
		"running":           func(p *domain.Session) { p.Status = domain.SessionRunning },
		"closing":           func(p *domain.Session) { p.Status = domain.SessionClosing },
		"a fork":            func(p *domain.Session) { p.ForkedFrom = &domain.ForkOrigin{Session: "o"} },
	} {
		p := pred
		mut(&p)
		err := domain.SuccessorLinkRefusal(succ, &p)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidSuccessor), "%s: %v", name, err)
	}
}

// A partition whose session ended naming a successor is held for it until
// it opens (docs/model.md §2.1): under one and once nothing else opens
// there (conflict.partition_continuing, naming the predecessor), the
// successor does, and a session that handed on does not count.
func TestPartitionRefusal_Successor(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 10, 11, 12, m, 0, 0, time.UTC) }
	ses := func(id string, mode domain.PartitionMode, status domain.SessionStatus, m int) domain.Session {
		return domain.Session{ID: id, Definition: domain.Definition{App: "care", Partition: "acme", PartitionMode: mode}, Status: status, CreatedAt: at(m)}
	}
	pred := ses("p", domain.PartitionOne, domain.SessionClosed, 1)

	t.Run("a continuing partition refuses another open", func(t *testing.T) {
		err := domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9), []domain.Session{pred}, []string{"p"})
		require.True(t, domain.HasCode(err, domain.CodePartitionContinuing), "%v", err)
		assert.True(t, domain.As(err).Retryable, "the successor is about to open: retrying reaches it")
		assert.Equal(t, "p", domain.PartitionSessionOf(err))
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionMany, domain.SessionRunning, 9), []domain.Session{pred}, []string{"p"}),
			"many refuses nothing")
	})
	t.Run("the successor opens in its predecessor's place", func(t *testing.T) {
		s := ses("s", domain.PartitionOne, domain.SessionRunning, 9)
		s.Predecessor = "p"
		assert.NoError(t, domain.PartitionRefusal(s, []domain.Session{pred}, []string{"p"}))
		closing := ses("p", domain.PartitionOne, domain.SessionRunning, 1)
		assert.NoError(t, domain.PartitionRefusal(s, []domain.Session{closing}, nil), "its predecessor never counts")
		other := ses("o", domain.PartitionOne, domain.SessionRunning, 2)
		err := domain.PartitionRefusal(s, []domain.Session{pred, other}, []string{"p"})
		assert.True(t, domain.HasCode(err, domain.CodePartitionRunning), "another running session still refuses it: %v", err)
	})
	t.Run("once admits the successor of a chain", func(t *testing.T) {
		first := ses("p0", domain.PartitionOnce, domain.SessionClosed, 0)
		first.Successor = "p"
		p := ses("p", domain.PartitionOnce, domain.SessionClosed, 1)
		p.Predecessor = "p0"
		s := ses("s", domain.PartitionOnce, domain.SessionRunning, 9)
		s.Predecessor = "p"
		assert.NoError(t, domain.PartitionRefusal(s, []domain.Session{first, p}, []string{"p"}))
		err := domain.PartitionRefusal(ses("new", domain.PartitionOnce, domain.SessionRunning, 9), []domain.Session{first, p}, nil)
		require.True(t, domain.HasCode(err, domain.CodePartitionClosed), "%v", err)
		assert.Equal(t, "p", domain.PartitionSessionOf(err), "the chain's end is the session once names")
	})
	t.Run("a session that handed on does not count", func(t *testing.T) {
		running := ses("p", domain.PartitionOne, domain.SessionRunning, 1)
		running.Successor = "s"
		succ := ses("s", domain.PartitionOne, domain.SessionRunning, 2)
		succ.Predecessor = "p"
		err := domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9), []domain.Session{running, succ}, nil)
		require.True(t, domain.HasCode(err, domain.CodePartitionRunning))
		assert.Equal(t, "s", domain.PartitionSessionOf(err), "the successor is the partition's running session")
	})
}
