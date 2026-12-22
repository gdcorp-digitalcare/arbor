package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func retryManifest(agent string) json.RawMessage {
	return json.RawMessage(`{"app": "care", "roots": ["a"], "session": {"exposed": ["a"]}, "agents": {"a": ` + agent + `}}`)
}

// A tool's retry is declared beside the tool and recorded on its agent's
// definition (tool_retry, by tool name): attempts, backoff and a deadline.
func TestParseManifest_ToolRetry(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_retry": {
	  "lookup": {"attempts": 3, "backoff": {"initial": "500ms", "max": "4s", "factor": 3}, "deadline": "20s"},
	  "fetch": {"attempts": 2}
	}}`))
	require.NoError(t, err)
	got := m.Agents["a"].ToolRetry
	assert.Equal(t, domain.ToolRetry{Attempts: 3, Backoff: domain.ToolBackoff{Initial: domain.Duration(500 * time.Millisecond), Max: domain.Duration(4 * time.Second), Factor: 3},
		Deadline: domain.Duration(20 * time.Second)}, got["lookup"])
	assert.Equal(t, 2, got["fetch"].Attempts)
}

func TestParseManifest_ToolRetryRefusesWhatCannotRun(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"modules": {}, "tool_retry": {
	  "a": {"attempts": 1},
	  "b": {"attempts": 11},
	  "c": {"attempts": 2, "backoff": {"initial": "-1s"}},
	  "d": {"attempts": 2, "backoff": {"initial": "10s", "max": "2s"}},
	  "e": {"attempts": 2, "backoff": {"max": "2h"}},
	  "f": {"attempts": 2, "backoff": {"factor": 0.5}},
	  "g": {"attempts": 2, "deadline": "1h"},
	  "h": {"attempts": 2, "deadline": "-1s"},
	  "bad name": {"attempts": 2}
	}}`))
	assert.Equal(t, map[string]string{
		"agents.a.tool_retry.a.attempts":        "range",
		"agents.a.tool_retry.b.attempts":        "range",
		"agents.a.tool_retry.c.backoff.initial": "range",
		"agents.a.tool_retry.d.backoff.max":     "range",
		"agents.a.tool_retry.e.backoff.max":     "range",
		"agents.a.tool_retry.f.backoff.factor":  "range",
		"agents.a.tool_retry.g.deadline":        "range",
		"agents.a.tool_retry.h.deadline":        "range",
		"agents.a.tool_retry.bad name":          "format.tool_name",
	}, detailCodes(t, err))
}

// An actor has no loop, so it has no tools to retry.
func TestParseManifest_ActorHasNoToolRetry(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"kind": "actor", "modules": {}, "tool_retry": {"x": {"attempts": 2}}}`))
	assert.Equal(t, map[string]string{"agents.a.tool_retry": "not_applicable"}, detailCodes(t, err))
}

// Unset fields take the defaults; the waits grow by the factor to the max.
func TestToolRetryDefaultsAndBackoff(t *testing.T) {
	r := domain.ToolRetry{Attempts: 5}.WithDefaults()
	assert.Equal(t, domain.ToolRetry{Attempts: 5, Backoff: domain.ToolBackoff{Initial: domain.Duration(domain.DefaultToolBackoffInitial),
		Max: domain.Duration(domain.DefaultToolBackoffMax), Factor: domain.DefaultToolBackoffFactor}, Deadline: domain.Duration(domain.DefaultToolRetryDeadline)}, r)

	r = domain.ToolRetry{Attempts: 6, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Second), Max: domain.Duration(5 * time.Second), Factor: 2}}.WithDefaults()
	var waits []time.Duration
	for n := 2; n <= 6; n++ {
		waits = append(waits, r.BackoffBefore(n))
	}
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}, waits)
	assert.Zero(t, r.BackoffBefore(1), "the first attempt does not wait")

	r = domain.ToolRetry{Attempts: 2, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Minute)}}.WithDefaults()
	assert.Equal(t, domain.Duration(time.Minute), r.Backoff.Max, "a max below the initial wait it was not given rises to it")
}

// The attempts ride on the call's result item (ItemMeta.Attempts) and the
// ledger view's call (CallsOf) reads them from there.
func TestCallsOfCarriesTheAttempts(t *testing.T) {
	at := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	attempts := []domain.ToolAttempt{
		{N: 1, At: at, DurationMS: 120, Code: "unavailable.http_timeout", Reason: "the call did not finish within its timeout", Retryable: true},
		{N: 2, At: at.Add(time.Second), DurationMS: 80},
	}
	res := domain.FunctionResult("c1", "fetch", `{"ok":true}`)
	cost := domain.Unpriced()
	res.Arbor = &domain.ItemMeta{Cost: &cost, Attempts: attempts}
	entries, err := json.Marshal([]domain.Item{res})
	require.NoError(t, err)
	calls := domain.CallsOf(entries)
	require.Len(t, calls, 1)
	assert.Equal(t, attempts, calls[0].Attempts)

	var round []domain.Item
	require.NoError(t, json.Unmarshal(entries, &round))
	assert.Equal(t, attempts, round[0].Arbor.Attempts, "the journal keeps them")
}
