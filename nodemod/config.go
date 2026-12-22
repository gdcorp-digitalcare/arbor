// Package nodemod is arbor:node, the host module that gives actor code
// Arbor's own API (docs/2026-10-11-design-node.md): stats, sessions and their
// ledgers, settings, prompts, revisions, labels, drafts, apps and nodes,
// called in process through the use cases, never over HTTP. Its import is
// not its grant: the environment states a policy (the coarse scopes it acts
// with, the apps it acts on), the session pins it, and the module acts as
// that app's service identity with those scopes only. Every call is a
// recorded host call (script.HostCalls), as arbor:http's are: a resumed
// turn gets the recorded answer back without calling the use case again.
//
// It imports domain, script, usecase, catalog and telemetry; the root
// wires Node over the node's use cases (node_module.go), shaping each answer
// as the API does (httpapi's views), so the console and actor code read one
// shape.
package nodemod

import (
	"context"
	"encoding/json"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Name is the module's specifier.
const Name = domain.NodeModule

// Defaults.
const (
	// InlineBytes is the largest answer a record carries inline; a larger
	// one (a long ledger read) is an artifact of the session, read back on
	// replay.
	InlineBytes = 16 << 10
	// MaxInFlightPerActivation is one activation's bound on calls in
	// flight (as arbor:http's); waiting is latency, not an error.
	MaxInFlightPerActivation = 8
	// ResultMIME is the media type of an answer stored as an artifact.
	ResultMIME = "application/vnd.arbor.node-result+json"
)

// Node is what the module calls: the node's use cases, each answer shaped
// as its route answers it (JSON-ready). The identity in ctx is the
// module's (domain.NodeIdentity); session reads resolve their caller from
// it. Tests hand the module a fake of the part they use.
type Node interface {
	// SessionApp is the app of a session, for the policy's apps check
	// before a session call runs (not_found.session when there is none).
	SessionApp(ctx context.Context, sessionID string) (string, error)
	// Capabilities is an app's effective capabilities setting: a draft
	// may not change it (an app's policy is its operator's).
	Capabilities(ctx context.Context, app string) (map[string]domain.CapabilityPolicy, error)

	Stats(ctx context.Context, q usecase.StatsQuery) (any, error)
	FindSessions(ctx context.Context, f domain.SessionFilter) (any, error)
	GetSession(ctx context.Context, sessionID string) (any, error)
	SessionCosts(ctx context.Context, sessionID string) (any, error)
	SessionLedger(ctx context.Context, sessionID string, q usecase.ReadLedgerQuery) (any, error)
	TerminateSession(ctx context.Context, sessionID string) (any, error)

	// GetSettings reads an app's effective settings (kind "effective") or
	// one of its documents, credentials redacted.
	GetSettings(ctx context.Context, app, kind string) (any, error)
	// PutSettings merges a patch into one of an app's documents (RFC
	// 7386), stores it, and publishes a revision unless told not to.
	PutSettings(ctx context.Context, cmd SettingsPut) (any, error)

	ListPrompts(ctx context.Context, app string) (any, error)
	GetPrompt(ctx context.Context, app, id string) (any, error)
	PutPrompt(ctx context.Context, cmd usecase.PutPromptCmd) (any, error)
	TagPrompt(ctx context.Context, cmd usecase.TagPromptCmd) (any, error)

	PublishRevision(ctx context.Context, cmd usecase.PublishRevisionCmd) (any, error)
	ListRevisions(ctx context.Context, app string) (any, error)
	ListReleases(ctx context.Context, app string) (any, error)
	PutLabel(ctx context.Context, cmd usecase.PutLabelCmd) (any, error)
	ListLabels(ctx context.Context, app string) (any, error)

	GetDraft(ctx context.Context, app string) (any, error)
	// StageDraft stages draft (the API's PUT …/draft body) for app.
	StageDraft(ctx context.Context, app string, draft json.RawMessage) (any, error)
	ReviewDraft(ctx context.Context, app string) (any, error)
	PublishDraft(ctx context.Context, cmd usecase.PublishDraftCmd) (any, error)
	DiscardDraft(ctx context.Context, app string) (any, error)

	ListApps(ctx context.Context) (any, error)
	ListNodes(ctx context.Context) (any, error)
	Sheet(ctx context.Context, app string) (any, error)
}

// SettingsPut is node.settings.put: the patch merged into the kind's
// document, then a revision published from the current release unless
// Publish is false.
type SettingsPut struct {
	App     string
	Kind    catalog.SettingsKind
	Patch   json.RawMessage
	Publish bool
	Note    string
}

// Config is the node's side of the module.
type Config struct {
	// Node is the use cases; nil refuses every call (unavailable), as in a
	// build, which runs no session.
	Node Node
	// Artifacts keeps an answer too large to inline; nil inlines every
	// answer.
	Artifacts domain.ArtifactStore
	// Tracer starts each call's span (arbor.node.call); nil is a no-op.
	Tracer trace.Tracer
}

// Module is arbor:node over a Config.
type Module struct{ cfg Config }

// New makes the module.
func New(cfg Config) *Module {
	if cfg.Tracer == nil {
		cfg.Tracer = noop.NewTracerProvider().Tracer("arbor.node")
	}
	return &Module{cfg: cfg}
}

// Method is one call of the surface: the coarse scope it needs (the route's
// own, Route naming it in httpapi's table) and whether it changes an app's
// structure (refused on the importing app: an app may tune itself, only
// another app may change its structure, docs/scenarios/README.md pattern
// 8).
type Method struct {
	Scope      string
	Route      string
	Structural bool
}

// Methods is the surface, by method name: what each call needs.
func Methods() map[string]Method {
	return map[string]Method{
		"stats":              {Scope: domain.ScopeAdminRead, Route: "stats.app"},
		"sessions.find":      {Scope: domain.ScopeAdminRead, Route: "sessions.find"},
		"sessions.get":       {Scope: domain.ScopeSessionsRead, Route: "sessions.get"},
		"sessions.costs":     {Scope: domain.ScopeSessionsRead, Route: "costs.read"},
		"sessions.ledger":    {Scope: domain.ScopeSessionsRead, Route: "ledger.read"},
		"sessions.terminate": {Scope: domain.ScopeSessionsWrite, Route: "sessions.terminate"},
		"settings.get":       {Scope: domain.ScopeAdminRead, Route: "settings.get"},
		// a settings put publishes its revision under settings:write, as a
		// draft's publish does (draft.publish)
		"settings.put":      {Scope: domain.ScopeSettingsWrite, Route: "settings.put_overrides"},
		"prompts.list":      {Scope: domain.ScopeAdminRead, Route: "prompts.list"},
		"prompts.get":       {Scope: domain.ScopeAdminRead, Route: "prompts.get"},
		"prompts.put":       {Scope: domain.ScopeSettingsWrite, Route: "prompts.put"},
		"prompts.tag":       {Scope: domain.ScopeSettingsWrite, Route: "prompts.tag"},
		"revisions.publish": {Scope: domain.ScopeBundlesPublish, Route: "revisions.publish"},
		"revisions.list":    {Scope: domain.ScopeAdminRead, Route: "revisions.list"},
		"releases.list":     {Scope: domain.ScopeAdminRead, Route: "releases.list"},
		// a label names a revision, its code with it: moving one is a
		// structural change (a rollback swaps the code)
		"labels.set":     {Scope: domain.ScopeBundlesPublish, Route: "labels.put", Structural: true},
		"labels.list":    {Scope: domain.ScopeAdminRead, Route: "labels.list"},
		"drafts.get":     {Scope: domain.ScopeAdminRead, Route: "draft.get"},
		"drafts.stage":   {Scope: domain.ScopeSettingsWrite, Route: "draft.stage", Structural: true},
		"drafts.review":  {Scope: domain.ScopeAdminRead, Route: "draft.review"},
		"drafts.publish": {Scope: domain.ScopeSettingsWrite, Route: "draft.publish", Structural: true},
		"drafts.discard": {Scope: domain.ScopeSettingsWrite, Route: "draft.discard", Structural: true},
		"apps.list":      {Scope: domain.ScopeAdminRead, Route: "apps.list"},
		"nodes.list":     {Scope: domain.ScopeAdminRead, Route: "nodes.list"},
		"sheet":          {Scope: domain.ScopeAdminRead, Route: "sheet.get"},
	}
}
