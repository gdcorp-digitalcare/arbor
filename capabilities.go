package arbor

import (
	"github.com/loaapp/arbor/domain"
)

// offeredCapabilities is what GET /v1/capabilities answers (model.md §4
// "Capabilities are advertised"): each feature this node is wired for and
// the coarse scope that uses it, then the entries WithCapability added, and the auth
// chain with the tiers it amounts to.
func offeredCapabilities(cfg Config, deps Deps, chain []string, users, engine bool, audiences []domain.Audience) domain.Capabilities {
	var f []domain.Capability
	add := func(name, scope string) { f = append(f, domain.Capability{Name: name, Scope: scope}) }
	if users {
		add(domain.CapabilityUsers, domain.ScopeAdminRead)
	}
	if cfg.Dev {
		add(domain.CapabilityDev, domain.ScopeSessionsWrite)
		add(domain.CapabilityFork, domain.ScopeSessionsReadAll)
	}
	add(domain.CapabilityPrompts, domain.ScopeAdminRead) // every coordination store keeps prompts
	add(domain.CapabilityMetrics, domain.ScopeAdminRead)
	add(domain.CapabilityParticipants, domain.ScopeSessionsRead)
	if cfg.Exchanges != "off" {
		add(domain.CapabilityExchanges, domain.ScopeSessionsRead)
	}
	if engine {
		add(domain.CapabilitySupervisor, domain.ScopeAdminRead) // the script engine runs supervisor()
	}
	add(domain.CapabilitySeed, domain.ScopeBundlesPublish)
	f = append(f, deps.Capabilities...)
	return domain.Capabilities{
		Features: f,
		Auth: domain.AuthCapabilities{Chain: append([]string{}, chain...), Tiers: authTiers(chain),
			Audiences: append([]domain.Audience{}, audiences...)},
	}
}

// audiencesOf is the audiences an authorizer names (auth.ScopeTable: the
// configured operator and mapped audiences), for GET /v1/capabilities to
// offer forms as suggestions; none for an authorizer that cannot say.
func audiencesOf(a any) []domain.Audience {
	if n, ok := a.(interface{ Audiences() []domain.Audience }); ok {
		return n.Audiences()
	}
	return nil
}
