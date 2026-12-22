package domain

import (
	"context"
	"encoding/json"
)

// Definition is the pinned definition (docs/core-model.md "The forest, and
// where its definition comes from"; docs/2026-10-04-design-catalog.md §2): the kernel's
// only view of an app. The catalog produces it at session creation and the
// session carries it for life; the kernel, the runtime and the loop read
// this and nothing else about the app.
//
//   - App, Release, Revision and Partition: which app, which release (a semver version)
//     of it and which revision (rN: the release and a settings snapshot),
//     and the app's partition this session is in ("" for none). The kernel
//     stamps the app, the revision and the partition on every row.
//   - PartitionMode: the release's partition mode (Manifest.PartitionModeOf;
//     "" with no partition), pinned so the store applies it at creation
//     (PartitionRefusal) without reading the manifest or the catalog.
//   - Build: the build's digest, the reference to the code. The handler
//     runtime resolves a behavior from it (CodeSource); a build is immutable
//     and content-addressed, so a node caches it.
//   - Manifest: the tree as the release declares it: the roots and their
//     kinds, the instanced roots and their instance rules, every definition
//     (agent or actor) with its modules (wake policy, lifetime, wiretap,
//     subagents, tools), the participant roles, the bindings a definition
//     makes (resolved at creation from the roots' wiretap modules and the
//     roles they admit).
//   - Params: what the settings decided and the session pins (SessionParams:
//     vars, inputs, the model configuration as resolved per definition,
//     lifetimes, imports, guardrails, budget, supervisor, loop, prompts, the
//     roles' admission, the modules used with their accepted declarations
//     and what each role may do across them). A fork adds its mark (fork).
//
// The grants a session holds and its caps are the session row's own
// (Session.Grants, Session.Caps, Agent.Caps): resolved from the definition
// at creation and changed by the kernel's operations after.
type Definition struct {
	App       string
	Release   string
	Revision  int
	Partition string
	// PartitionMode is the partition's mode as the release declares it
	// (many, one, once); "" when the session has no partition.
	PartitionMode PartitionMode
	Build         string
	Manifest      json.RawMessage
	Params        json.RawMessage
}

// withParams is the definition with other params (a fork's, which add its
// mark): the manifest is shared, never written through.
func (d Definition) withParams(p json.RawMessage) Definition {
	d.Params = p
	return d
}

// ManifestOf parses the session's pinned manifest: the tree it runs.
// not_found.definition when the session carries none (a session made by a
// test or a store fixture without one).
func ManifestOf(s Session) (Manifest, error) {
	if len(s.Manifest) == 0 {
		return Manifest{}, NotFound("definition", s.ID)
	}
	return ParseManifest(s.Manifest)
}

// Code is a build as the engine runs it: the manifest and the artifact under
// their digest (BundleHash), and the source map back to the sources when
// the build has one.
type Code struct {
	App       string
	Digest    string
	Manifest  json.RawMessage
	Artifact  []byte
	SourceMap []byte
}

// CodeSource resolves a pinned build's code by digest: the one read of the
// catalog the engine makes while a session runs (the catalog implements it,
// catalog.CodeOf). not_found.build when the app has no such build.
type CodeSource interface {
	Code(ctx context.Context, app, digest string) (Code, error)
}
