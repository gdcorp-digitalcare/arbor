package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestManifestPartitionMode(t *testing.T) {
	m := partitionManifest(t, "campaign")
	assert.Equal(t, domain.PartitionMany, m.PartitionModeOf(), "the default is many")
	parse := func(partition string) (domain.Manifest, error) {
		return domain.ParseManifest(json.RawMessage(`{"app": "rpg", "roots": ["table"], "agents": {"table": {"modules": {}}},
			"inputs": {"campaign": "string", "level": "integer"}, "session": {"partition": ` + partition + `, "exposed": ["table"]}}`))
	}
	for _, mode := range []string{"many", "one", "once"} {
		m, err := parse(`{"by": "campaign", "mode": "` + mode + `"}`)
		require.NoError(t, err)
		assert.Equal(t, domain.PartitionMode(mode), m.PartitionModeOf())
	}
	assert.Equal(t, domain.PartitionMode(""), partitionManifest(t, "").PartitionModeOf(), "no partition, no mode")

	_, err := parse(`{"by": "campaign", "mode": "singleton"}`)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
	assert.True(t, hasDetail(err, "session.partition.mode", "enum"), "%v", domain.As(err).Details)
}

func TestPartitionRefusal(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 10, 11, 12, m, 0, 0, time.UTC) }
	ses := func(id string, mode domain.PartitionMode, status domain.SessionStatus, m int) domain.Session {
		return domain.Session{ID: id, Definition: domain.Definition{App: "care", Partition: "acme", PartitionMode: mode}, Status: status, CreatedAt: at(m)}
	}
	fork := func(s domain.Session) domain.Session {
		s.ForkedFrom = &domain.ForkOrigin{Session: "origin", At: 3}
		return s
	}
	refusal := func(err error, code, id string) {
		t.Helper()
		require.Error(t, err)
		e := domain.As(err)
		assert.Equal(t, code, e.Code)
		assert.False(t, e.Retryable, "the conflict is the partition's state: retrying changes nothing")
		require.Len(t, e.Details, 1)
		assert.Equal(t, "session_id", e.Details[0].Field)
		assert.Equal(t, id, e.Details[0].Value)
	}

	t.Run("many admits anything", func(t *testing.T) {
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionMany, domain.SessionRunning, 9),
			[]domain.Session{ses("a", domain.PartitionMany, domain.SessionRunning, 1)}, nil))
		assert.NoError(t, domain.PartitionRefusal(ses("new", "", domain.SessionRunning, 9),
			[]domain.Session{ses("a", domain.PartitionOne, domain.SessionRunning, 1)}, nil), "an unset mode is many")
	})
	t.Run("no partition is never refused", func(t *testing.T) {
		s := ses("new", domain.PartitionOnce, domain.SessionRunning, 9)
		s.Partition = ""
		assert.NoError(t, domain.PartitionRefusal(s, []domain.Session{ses("a", domain.PartitionOnce, domain.SessionClosed, 1)}, nil))
	})
	t.Run("one: a running session refuses, naming the newest running", func(t *testing.T) {
		others := []domain.Session{ses("a", domain.PartitionOne, domain.SessionRunning, 1), ses("b", domain.PartitionMany, domain.SessionRunning, 2),
			ses("c", domain.PartitionOne, domain.SessionClosed, 3)}
		refusal(domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9), others, nil), domain.CodePartitionRunning, "b")
	})
	t.Run("one: closing and closed do not count", func(t *testing.T) {
		others := []domain.Session{ses("a", domain.PartitionOne, domain.SessionClosing, 1), ses("b", domain.PartitionOne, domain.SessionClosed, 2),
			ses("c", domain.PartitionOne, domain.SessionArchived, 3)}
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9), others, nil))
	})
	t.Run("once: running refuses as running, anything else as closed", func(t *testing.T) {
		refusal(domain.PartitionRefusal(ses("new", domain.PartitionOnce, domain.SessionRunning, 9),
			[]domain.Session{ses("a", domain.PartitionOnce, domain.SessionRunning, 1)}, nil), domain.CodePartitionRunning, "a")
		for _, st := range []domain.SessionStatus{domain.SessionClosing, domain.SessionClosed, domain.SessionArchived} {
			refusal(domain.PartitionRefusal(ses("new", domain.PartitionOnce, domain.SessionRunning, 9),
				[]domain.Session{ses("a", domain.PartitionOnce, st, 1), ses("b", domain.PartitionMany, st, 2)}, nil), domain.CodePartitionClosed, "b")
		}
	})
	t.Run("forks neither count nor are refused", func(t *testing.T) {
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9),
			[]domain.Session{fork(ses("a", domain.PartitionOne, domain.SessionRunning, 1))}, nil))
		assert.NoError(t, domain.PartitionRefusal(fork(ses("new", domain.PartitionOnce, domain.SessionRunning, 9)),
			[]domain.Session{ses("a", domain.PartitionOnce, domain.SessionClosed, 1)}, nil))
	})
	t.Run("another app or partition is not this one", func(t *testing.T) {
		other := ses("a", domain.PartitionOne, domain.SessionRunning, 1)
		other.App = "rpg"
		elsewhere := ses("b", domain.PartitionOne, domain.SessionRunning, 1)
		elsewhere.Partition = "globex"
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9), []domain.Session{other, elsewhere}, nil))
	})
	t.Run("the session itself is not another", func(t *testing.T) {
		assert.NoError(t, domain.PartitionRefusal(ses("new", domain.PartitionOne, domain.SessionRunning, 9),
			[]domain.Session{ses("new", domain.PartitionOne, domain.SessionRunning, 9)}, nil))
	})
}
