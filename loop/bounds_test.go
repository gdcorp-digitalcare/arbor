package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The loop declines a spawn that would exceed the forest's depth before the
// store has to refuse the commit.
func TestSpawnDeclinesPastTheTreeDepth(t *testing.T) {
	h := newHarness(t)
	h.agent.Path = "/" + strings.Repeat("x/", domain.MaxTreeDepth-1) + "a1" // depth MaxTreeDepth
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"go deeper"}`)}}, {text: "no"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, spawnsOf(res.Send))
	require.GreaterOrEqual(t, len(h.journaled()), 3)
	assert.Contains(t, h.journaled()[2].OutputText(), "as deep as it may go")
}
