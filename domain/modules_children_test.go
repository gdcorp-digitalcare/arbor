package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChildrenOfReadsStateChildren(t *testing.T) {
	_, ok := ChildrenOf(nil)
	assert.False(t, ok)
	_, ok = ChildrenOf(json.RawMessage(`{"n":1}`))
	assert.False(t, ok)
	_, ok = ChildrenOf(json.RawMessage(`{"arbor":{"children":{"reported":{}}}}`))
	assert.False(t, ok, "an empty reported set is no durable record")
	_, ok = ChildrenOf(json.RawMessage(`[1,2]`))
	assert.False(t, ok, "non-object state")

	cs, ok := ChildrenOf(json.RawMessage(`{"n":1,"arbor":{"children":{"reported":{"c1":5,"c2":7}}}}`))
	require.True(t, ok)
	assert.Equal(t, ChildrenState{Reported: map[string]int64{"c1": 5, "c2": 7}}, cs)
}

func TestWithChildrenSetsAndClears(t *testing.T) {
	set := WithChildren(json.RawMessage(`{"n":1}`), &ChildrenState{Reported: map[string]int64{"c1": 3}})
	assert.JSONEq(t, `{"n":1,"arbor":{"children":{"reported":{"c1":3}}}}`, string(set))
	assert.JSONEq(t, `{"n":1}`, string(WithChildren(set, nil)), "nil clears it")
	assert.JSONEq(t, `{"n":1}`, string(WithChildren(set, &ChildrenState{})), "an empty reported set clears it too")
	assert.JSONEq(t, `{"arbor":{"children":{"reported":{"c1":3}}}}`, string(WithChildren(nil, &ChildrenState{Reported: map[string]int64{"c1": 3}})), "nil state is {}")
	assert.JSONEq(t, `{}`, string(WithChildren(json.RawMessage(` null `), nil)))
}

func TestSubagentTemplateCloseOnReportStampsTheReportModule(t *testing.T) {
	cfg := SubagentsConfig{Templates: []SubagentTemplate{{Template: "researcher", CloseOnReport: true}, {Template: "writer"}}}
	assert.True(t, cfg.Templates[0].CloseOnReport)
	assert.False(t, cfg.Templates[1].CloseOnReport)

	rc, err := ReportOf(Agent{})
	require.NoError(t, err)
	assert.False(t, rc.CloseOnReport, "no report module: default false")

	rc, err = ReportOf(Agent{Modules: map[string]json.RawMessage{ModuleReport: json.RawMessage(`{"close_on_report":true}`)}})
	require.NoError(t, err)
	assert.True(t, rc.CloseOnReport)
}
