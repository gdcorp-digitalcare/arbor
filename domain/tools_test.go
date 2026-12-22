package domain_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestSelectorsMatchNamesPrefixesAndEverything(t *testing.T) {
	assert.True(t, domain.MatchSelector("dns.lookup", "dns.lookup"))
	assert.False(t, domain.MatchSelector("dns.lookup", "dns.lookup2"))
	assert.True(t, domain.MatchSelector("dns.*", "dns.lookup"))
	assert.False(t, domain.MatchSelector("dns.*", "dnsx.lookup"))
	assert.True(t, domain.MatchSelector("*", "anything"))
	assert.True(t, domain.MatchAnySelector([]string{"a", "b.*"}, "b.c"))
	for _, ok := range []string{"a", "a.*", "*", "a.b.*"} {
		assert.True(t, domain.ValidSelector(ok), ok)
	}
	for _, bad := range []string{"", "a b", "a*", "*.a", "a.*.b"} {
		assert.False(t, domain.ValidSelector(bad), bad)
	}
}

func TestToolsConfigDefaultsAndProgressiveThreshold(t *testing.T) {
	var c domain.ToolsConfig
	assert.Equal(t, 24, c.ThresholdOrDefault())
	assert.Equal(t, 32, c.MaxLoadedOrDefault())
	assert.False(t, c.Progressive(24), "at the threshold every tool is offered")
	assert.True(t, c.Progressive(25))
	c.Loading = domain.ToolLoadingAll
	assert.False(t, c.Progressive(500), "all disables progressive loading")
	c = domain.ToolsConfig{Threshold: 3, MaxLoaded: 2}
	assert.True(t, c.Progressive(4))
	assert.Equal(t, 2, c.MaxLoadedOrDefault())
}

func TestToolsStateRoundTripsBesideOtherState(t *testing.T) {
	state := domain.WithJoin(json.RawMessage(`{"n":1}`), &domain.JoinState{Children: []string{"c"}})
	_, ok := domain.ToolsOf(state)
	assert.False(t, ok)
	s := &domain.ToolsState{Loaded: []domain.LoadedTool{{Name: "dns.lookup", LastUsed: 3}, {Name: "dns.whois", LastUsed: 4}}}
	state = domain.WithTools(state, s)
	got, ok := domain.ToolsOf(state)
	require.True(t, ok)
	assert.Equal(t, *s, got)
	assert.Equal(t, []string{"dns.lookup", "dns.whois"}, got.Names())
	_, joined := domain.JoinOf(state)
	assert.True(t, joined, "the rest of the state is kept")
	assert.JSONEq(t, `{"n":1,"arbor":{"join":{"children":["c"],"deadline":"0001-01-01T00:00:00Z"}}}`, string(domain.WithTools(state, nil)))
	assert.JSONEq(t, `{"arbor":{"tools":{"loaded":[]}}}`, string(domain.WithTools(nil, &domain.ToolsState{})))
}

func TestManifestValidatesTheToolsModule(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{"app":"xyz","roots":["a"], "session": {"exposed": ["a"]},"agents":{"a":{"modules":{"tools":{"select":["dns.*"],"loading":"progressive","threshold":10,"core":["dns.lookup"]}}}}}`))
	require.NoError(t, err)
	_, err = domain.ParseManifest(json.RawMessage(`{"app":"xyz","roots":["a"], "session": {"exposed": ["a"]},"agents":{"a":{"modules":{"tools":{"select":["dns *"],"loading":"lazy","threshold":-1,"core":["a*"]}}}}}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	fields := map[string]bool{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = true
	}
	for _, f := range []string{"agents.a.modules.tools.select[0]", "agents.a.modules.tools.loading", "agents.a.modules.tools.threshold", "agents.a.modules.tools.core[0]"} {
		assert.True(t, fields[f], f)
	}
}

func TestLexicalToolSearchRanksNameOverDescription(t *testing.T) {
	cands := []domain.ToolInfo{
		{Name: "billing.refund", Description: "Refunds an invoice."},
		{Name: "dns.lookup", Description: "Looks up DNS records for a domain."},
		{Name: "dns.lookup_history", Description: "Past DNS records of a domain."},
		{Name: "domain.whois", Description: "Who registered a domain."},
		{Name: "lookup", Description: "Generic lookup."},
	}
	s := domain.LexicalToolSearch{}
	got, err := s.SearchTools(context.Background(), "dns.lookup", cands, 10)
	require.NoError(t, err)
	require.NotEmpty(t, got)
	assert.Equal(t, "dns.lookup", got[0].Name, "an exact name first")
	assert.Equal(t, "dns.lookup_history", got[1].Name, "then a name prefix")

	got, err = s.SearchTools(context.Background(), "domain records", cands, 10)
	require.NoError(t, err)
	names := []string{}
	for _, m := range got {
		names = append(names, m.Name)
	}
	assert.Equal(t, "domain.whois", names[0], "a token in the name beats tokens in the description")
	assert.NotContains(t, names, "billing.refund", "no overlap, no match")
	assert.NotContains(t, names, "lookup")

	got, err = s.SearchTools(context.Background(), "domain", cands, 1)
	require.NoError(t, err)
	assert.Len(t, got, 1, "limit")

	again, _ := s.SearchTools(context.Background(), "domain records", cands, 10)
	first, _ := s.SearchTools(context.Background(), "domain records", cands, 10)
	assert.Equal(t, first, again, "deterministic")
	none, _ := s.SearchTools(context.Background(), "  ", cands, 10)
	assert.Empty(t, none)
}

func TestSchemaHashIsShortAndStable(t *testing.T) {
	a := domain.SchemaHash(json.RawMessage(`{"type":"object"}`))
	assert.Len(t, a, 16)
	assert.Equal(t, a, domain.SchemaHash(json.RawMessage(`{"type":"object"}`)))
	assert.NotEqual(t, a, domain.SchemaHash(json.RawMessage(`{"type":"object","properties":{}}`)))
}

// Found by the soak rerun (2026-10-02): the SDK's spawn shadowed the loop's
// and bypassed its guards. The platform's capability tools are reserved: no
// bundle or registry tool may take their names (model.md §6).
func TestPlatformCapabilityToolNamesAreReserved(t *testing.T) {
	for _, n := range []string{"spawn", "send", "join", "close", "broadcast", "set_label", "set_status",
		"recall", "remember", "forget", "tool_search", "tool_load", "tool_unload",
		"supervisor.inspect", "supervisor.diagnosis", "supervisor.anything"} {
		assert.True(t, domain.ReservedToolName(n), n)
	}
	for _, n := range []string{"get_time", "echo", "wait", "lookup", "dns.lookup", "supervisors", "spawn_all", "supervisor"} {
		assert.False(t, domain.ReservedToolName(n), n)
	}
	assert.Contains(t, domain.ReservedToolNames(), "spawn")
	assert.Contains(t, domain.ReservedToolNames(), "supervisor.*")
}
