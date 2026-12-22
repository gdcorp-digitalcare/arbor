package domain

// Capabilities are what a node offers (model.md §4 "Capabilities are
// advertised"): each feature is listed only when this node offers it, with
// the coarse scope a caller needs to use it ("" = anyone). The UI builds its
// navigation from them joined with GET /v1/me.
type Capabilities struct {
	Features []Capability
	Auth     AuthCapabilities
	// Modules is the resource modules the node offers
	// (docs/2026-10-04-design-resource.md §1), by name: what a bundle may declare.
	Modules []ModuleInfo
}

// Capability is one offered feature.
type Capability struct {
	Name  string
	Scope string
}

// AuthCapabilities is how the node authenticates: the authenticator chain in
// the order it runs, the auth tiers that chain amounts to, the audiences
// its authorizer names, and the outside issuer it trusts, if any.
type AuthCapabilities struct {
	Chain []string
	Tiers []string
	// Audiences are the audiences the deployment's authorizer names (its
	// operator and mapped audiences, anonymous aside): suggestions for a
	// form, never a closed set (any well-formed audience is accepted).
	Audiences []Audience
	// Issuer is the outside issuer's URL (--identity-issuer,
	// docs/2026-11-11-design-identity.md §4), "" when the node trusts none: no keys
	// and no tenant id beyond what the URL holds.
	Issuer string
	// SignIn is the page a person signs in at, the issuer file's sign_in:
	// published for a client to send a person to, never followed by the
	// node; "" when the deployment offers none.
	SignIn string
}

// Names of the core capabilities.
const (
	CapabilityUsers        = "users"        // managed identities (tier 2)
	CapabilityDev          = "dev"          // development mode: memory and note edits
	CapabilityFork         = "fork"         // forking a session (development mode)
	CapabilityPrompts      = "prompts"      // store prompts
	CapabilityMetrics      = "metrics"      // the node's instruments
	CapabilityParticipants = "participants" // session participants
	CapabilityExchanges    = "exchanges"    // recorded model calls
	CapabilitySupervisor   = "supervisor"   // the supervisor agent
	CapabilitySeed         = "seed"         // the seed apps can be published here
)

// Auth tiers (model.md §4 "the four auth tiers").
const (
	AuthTierNone       = "none"       // loopback trust: the operator of the machine
	AuthTierLocal      = "local"      // managed identities as invites (the users authenticator)
	AuthTierEnterprise = "enterprise" // an outside OIDC issuer (--identity-issuer)
	AuthTierCustom     = "custom"     // an authenticator added in code (WithAuthenticator)
)
