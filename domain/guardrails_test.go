package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestGuardrailRulesFirstMatchDecides(t *testing.T) {
	c := domain.GuardrailsConfig{Rules: []domain.GuardrailRule{
		{Match: "dns.lookup", Action: domain.GuardAllow},
		{Match: "dns.*", Action: domain.GuardBlock, Reason: "no dns"},
	}}
	r, ok := c.Rule("dns.lookup")
	require.True(t, ok)
	assert.Equal(t, domain.GuardAllow, r.Action)
	r, ok = c.Rule("dns.whois")
	require.True(t, ok)
	assert.Equal(t, domain.GuardBlock, r.Action)
	_, ok = c.Rule("billing.refund")
	assert.False(t, ok)
}

func TestGuardrailCapsFallBackToStar(t *testing.T) {
	c := domain.GuardrailsConfig{PerTurnCap: map[string]int{"search": 2, "*": 5}}
	n, ok := c.Cap("search")
	assert.True(t, ok)
	assert.Equal(t, 2, n)
	n, ok = c.Cap("other")
	assert.True(t, ok)
	assert.Equal(t, 5, n)
	_, ok = domain.GuardrailsConfig{}.Cap("x")
	assert.False(t, ok)
}

// Settings carry the guardrails; a malformed policy is req.invalid at PUT
// with a detail per field, app-wide and per agent.
func TestSettingsValidateGuardrails(t *testing.T) {
	good := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Actors:          map[string]domain.ActorTuning{"front": {Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "x", Action: "halt", Reason: "never"}}}}},
		AppWideSettings: domain.AppWideSettings{Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "dns.*", Action: "warn"}}, PerTurnCap: map[string]int{"*": 3}, MaxRepeatCalls: 2, PinSignatures: true}}}
	require.NoError(t, domain.ValidateSettingsShape(good))

	bad := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Actors:          map[string]domain.ActorTuning{"front": {Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "x", Action: "stop"}}}}},
		AppWideSettings: domain.AppWideSettings{Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "dns.*", Action: "deny"}, {Action: "block"}, {Match: "a b", Action: ""}}, PerTurnCap: map[string]int{"x": -1}, MaxRepeatCalls: -2}}}
	err := domain.ValidateSettingsShape(bad)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, "enum", fields["app.guardrails.rules[0].action"])
	assert.Equal(t, "required", fields["app.guardrails.rules[1].match"])
	assert.Equal(t, "format.selector", fields["app.guardrails.rules[2].match"])
	assert.Equal(t, "required", fields["app.guardrails.rules[2].action"])
	assert.Equal(t, "range", fields["app.guardrails.per_turn_cap.x"])
	assert.Equal(t, "range", fields["app.guardrails.max_repeat_calls"])
	assert.Equal(t, "enum", fields["actor.front.guardrails.rules[0].action"])
	assert.True(t, domain.HasCode(domain.ValidateGuardrails("g", domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "a", Action: "nope"}}}), "req.invalid"))
}

// The loop-cycle guard (model.md §6): on by default with period 4 and 3
// repeats; settings may tune or turn it off, within bounds.
func TestCycleGuardDefaultsAndBounds(t *testing.T) {
	assert.Equal(t, domain.CycleGuard{MaxPeriod: 4, Repeats: 3}, domain.GuardrailsConfig{}.CycleGuard())
	assert.Equal(t, domain.CycleGuard{NoStubs: true, MaxPeriod: 2, Repeats: 3}, domain.GuardrailsConfig{Cycles: &domain.CycleGuard{NoStubs: true, MaxPeriod: 2}}.CycleGuard())
	require.NoError(t, domain.ValidateGuardrails("g", domain.GuardrailsConfig{Cycles: &domain.CycleGuard{MaxPeriod: 8, Repeats: 2}}))
	err := domain.ValidateGuardrails("g", domain.GuardrailsConfig{Cycles: &domain.CycleGuard{MaxPeriod: 9, Repeats: 1}})
	require.Error(t, err)
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{"g.cycles.max_period": "range", "g.cycles.repeats": "range"}, fields)
}
