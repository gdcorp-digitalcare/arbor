package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestValidateAgentName(t *testing.T) {
	for _, ok := range []string{"dns-ttl", "a", "r2_d2", "0x", strings.Repeat("a", 32)} {
		assert.NoError(t, domain.ValidateAgentName(ok), ok)
	}
	for _, bad := range []string{"", "-x", "_x", "DNS", "a b", "a.b", strings.Repeat("a", 33), "café"} {
		err := domain.ValidateAgentName(bad)
		require.Error(t, err, bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), bad)
	}
}

func TestDisplayNameFallsBackToTheTemplateThenAShortID(t *testing.T) {
	assert.Equal(t, "dns-ttl", domain.Agent{ID: "0193b0c4-aaaa-bbbb", Name: "dns-ttl", DefinitionURN: "care:researcher:1"}.DisplayName())
	assert.Equal(t, "researcher", domain.Agent{ID: "0193b0c4-aaaa-bbbb", DefinitionURN: "care:researcher:1"}.DisplayName())
	assert.Equal(t, "0193b0c4", domain.Agent{ID: "0193b0c4-aaaa-bbbb", DefinitionURN: "nonsense"}.DisplayName())
	assert.Equal(t, "k1", domain.Agent{ID: "k1"}.DisplayName())
}

func TestTemplateOfIsTheURNsAgentName(t *testing.T) {
	assert.Equal(t, "researcher", domain.Agent{DefinitionURN: "care:researcher:3"}.Template())
	assert.Equal(t, "", domain.Agent{DefinitionURN: "bad"}.Template())
}

// A child's name: the requested one, unique among the parent's children; or
// <template>-<n>, n counting this parent's children of that template
// (closed ones included), the new one among them.
func TestChildName(t *testing.T) {
	siblings := []domain.Agent{
		{ID: "k1", Name: "researcher-1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosed},
		{ID: "k2", Name: "dns-ttl", DefinitionURN: "care:researcher:1"},
		{ID: "k3", Name: "writer-1", DefinitionURN: "care:writer:1"},
	}
	got, err := domain.ChildName(siblings, "researcher", "")
	require.NoError(t, err)
	assert.Equal(t, "researcher-3", got, "two researchers before it, a closed one and a named one")

	got, err = domain.ChildName(siblings, "writer", "")
	require.NoError(t, err)
	assert.Equal(t, "writer-2", got)

	got, err = domain.ChildName(nil, "writer", "")
	require.NoError(t, err)
	assert.Equal(t, "writer-1", got)

	got, err = domain.ChildName(siblings, "researcher", "mx-records")
	require.NoError(t, err)
	assert.Equal(t, "mx-records", got)

	_, err = domain.ChildName(siblings, "researcher", "dns-ttl")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict"), err.Error())
	assert.Contains(t, err.Error(), "k2", "the refusal names the existing child")

	_, err = domain.ChildName(siblings, "researcher", "Bad Name")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))

	// a generated name never takes one a sibling was given by hand
	taken := []domain.Agent{{ID: "k9", Name: "writer-2", DefinitionURN: "care:researcher:1"}, {ID: "k8", DefinitionURN: "care:writer:1"}}
	got, err = domain.ChildName(taken, "writer", "")
	require.NoError(t, err)
	assert.Equal(t, "writer-3", got)
}

func TestTaskSummary(t *testing.T) {
	got, err := domain.TaskSummary("Explain TTL for a small shop", "Explain DNS TTL\nwith examples")
	require.NoError(t, err)
	assert.Equal(t, "Explain TTL for a small shop", got)

	got, err = domain.TaskSummary("", "  Explain DNS TTL  \nwith examples")
	require.NoError(t, err)
	assert.Equal(t, "Explain DNS TTL", got, "the task's first line")

	long := strings.Repeat("é", 130)
	got, err = domain.TaskSummary("", long)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("é", 120), got, "the first 120 characters, not bytes")

	_, err = domain.TaskSummary(long, "x")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))

	_, err = domain.TaskSummary("two\nlines", "x")
	require.Error(t, err, "a summary is one line")
}

func TestNewTaskStatus(t *testing.T) {
	at := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	got, err := domain.NewTaskStatus("  reading RFC 2308 ", domain.TaskStatusByAgent, at)
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatus{Text: "reading RFC 2308", At: at, By: domain.TaskStatusByAgent}, got)

	for _, bad := range []string{"", "  ", strings.Repeat("x", 121), "a\nb"} {
		_, err := domain.NewTaskStatus(bad, domain.TaskStatusByAgent, at)
		require.Error(t, err, bad)
		assert.True(t, domain.HasCode(err, "req.invalid"))
	}
	assert.True(t, domain.TaskStatus{}.IsZero())
	assert.Equal(t, domain.TaskStatus{Text: "closed", At: at, By: "platform"}, domain.PlatformTaskStatus(domain.TaskStatusClosed, at))
}
