package domain

// Coarse scopes checked at the edge. They classify what a caller may attempt;
// grants on the session decide what they may actually touch (see
// domain.Caller). Use cases never look at these.
//
// There is no notional split between an "app creator" and a "bundle
// creator" (owner, 2026-10-02, docs/tasks.md §3): bundles:publish and
// settings:write are the same coarse role seen from two angles — building
// and publishing code vs. configuring an app's settings and the fleet — and
// admin:write is their union plus admin:read, for a caller who holds both
// (model.md §6 "Three layers, three audiences" roles table). The edge
// checks "scope X or admin:write" in one place (httpapi's scopeAllowed).
const (
	ScopeSessionsCreate = "sessions:create"
	ScopeSessionsRead   = "sessions:read"
	ScopeSessionsWrite  = "sessions:write"
	// ScopeSessionsReadAll reads any session without a read grant on it:
	// the operator's view (domain.CallerOperator). The authorizer grants
	// it to a deployment's operator audiences (--operator-audiences,
	// default employee,service); never to anonymous.
	ScopeSessionsReadAll = "sessions:read_all"
	ScopeAdminRead       = "admin:read"
	ScopeAdminWrite      = "admin:write"
	ScopeBundlesPublish  = "bundles:publish" // build with publish:true, move/remove a label
	ScopeSettingsWrite   = "settings:write"  // put an app's settings, fleet config, app notes
	// ScopeIdentitiesWrite mints invites and revokes and reissues managed
	// identities, and nothing else: a scope narrower than admin:write (which
	// implies it) for a service that signs people up. Its holder hands out
	// only the scopes it holds itself (MayHandOut).
	ScopeIdentitiesWrite = "identities:write"
	// ScopePackagesRead pulls the node's npm packages (the registry at
	// /npm/, docs/2026-10-10-design-application.md §8): every audience holds it by
	// default except anonymous.
	ScopePackagesRead = "packages:read"
)

// Field names of stream entries shared by the outbox pump and the SSE edge.
// An outbox entry carries the event kind, its payload as JSON, and the
// producer's trace context; a delta entry carries a text fragment and the
// epoch of the turn that streamed it, so a reader can tell where one
// reply's text ends and the next begins.
const (
	StreamFieldKind         = "kind"
	StreamFieldPayload      = "payload"
	StreamFieldTraceContext = "trace_context"
	StreamFieldText         = "text"
	StreamFieldEpoch        = "epoch"
)

// OutboxFields renders an outbox event as stream fields, the inverse of what
// the SSE edge reads.
func OutboxFields(e OutboxEvent) map[string]string {
	f := map[string]string{StreamFieldKind: e.Kind, StreamFieldPayload: string(e.Payload)}
	if e.TraceContext != "" {
		f[StreamFieldTraceContext] = e.TraceContext
	}
	return f
}

// CoarseScopes is every coarse scope the edge checks.
func CoarseScopes() []string {
	return []string{ScopeSessionsCreate, ScopeSessionsRead, ScopeSessionsWrite, ScopeSessionsReadAll, ScopeAdminRead, ScopeAdminWrite, ScopeBundlesPublish, ScopeSettingsWrite,
		ScopePackagesRead, ScopeIdentitiesWrite}
}
