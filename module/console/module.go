// Package console is the console module (docs/2026-10-07-design-drafter.md §4.1): an
// app's configuration, prompts, revisions, stats and draft as tools for an
// agent, so an agent can draft an app's changes the way an operator does in
// the console. A bundle declares it with `uses: { console: {} }`.
//
// It keeps nothing: no store, no lifecycle work, no routes, no views, no
// actions of its own. What it reaches is seven narrow interfaces the root
// wires to the node's use cases (Sheets, Drafts, Prompts, Revisions,
// Stats, Sources: an app's code as builds, §7.3, and Providers: the
// fleet's model providers, docs/2026-10-08-design-providers.md §4), each over JSON,
// each called with a context carrying the call's identity
// (module.CallInfo.Identity, the identity the turn runs as), so the use
// cases decide access as they do at the HTTP edge: the agent can do what
// the person it runs as can do, and no more.
//
// stage is the one write to an app's configuration, and it writes the
// draft only; write_sources writes a build and release tags one as code.
// There is no publish here, in a tool, a method, a route or an interface:
// a person reviews the draft and publishes it.
package console

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Name is the module's name: the key a bundle declares it under.
const Name = "console"

// Deps is what the module reaches. A nil interface answers its tools with
// unavailable.console.
type Deps struct {
	Sheets    Sheets
	Drafts    Drafts
	Prompts   Prompts
	Revisions Revisions
	Stats     Stats
	Sources   Sources
	Providers Providers
}

// Module is the console module.
type Module struct {
	d Deps
}

// New is the module over its deps.
func New(d Deps) *Module { return &Module{d: d} }

// Name is "console".
func (m *Module) Name() string { return Name }

// Declare accepts an empty declaration only (`console: {}`, or none):
// the module has nothing to configure.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	trimmed := bytes.TrimSpace(decl)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, domain.Invalid("the console module takes an empty declaration",
			domain.FieldDetail("uses.console", "format.object", "declare it as console: {}"))
	}
	if len(obj) > 0 {
		var details []domain.Detail
		for _, k := range sortedKeys(obj) {
			details = append(details, domain.FieldDetail("uses.console."+k, "unknown", "the console module has nothing to configure; declare it as console: {}"))
		}
		return nil, domain.Invalid("the console module takes an empty declaration", details...)
	}
	return json.RawMessage(`{}`), nil
}

// SessionClosed keeps nothing per session: a no-op.
func (m *Module) SessionClosed(context.Context, module.SessionRef) error { return nil }

// SessionDeleted keeps nothing per session: a no-op.
func (m *Module) SessionDeleted(context.Context, module.SessionRef) error { return nil }

// SessionForked keeps nothing per session: a no-op.
func (m *Module) SessionForked(context.Context, module.SessionRef, module.SessionRef, int64, time.Time) error {
	return nil
}

// SessionExport is the empty object: the module keeps nothing.
func (m *Module) SessionExport(context.Context, module.SessionRef) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// For is the module as one actor sees it: the same tools and methods for
// every actor, and window text for an actor whose state names the app it
// is writing (context.go).
func (m *Module) For(a module.ActorScope, _ module.Declared) module.Capability {
	return capability{m: m, scope: a}
}

// Routes is none.
func (m *Module) Routes() []module.Route { return nil }

// Actions is none: access is the identity's scopes.
func (m *Module) Actions() []module.Action { return nil }

// Views is none.
// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View { return nil }

// capability is the module as one actor sees it: its tools, its one
// method, and its window text.
type capability struct {
	m     *Module
	scope module.ActorScope
}

// Methods is what a bundle's code may call: review, the review tool's read
// (ctx.use('console').call('review', {app})), as the call's identity.
func (k capability) Methods() map[string]module.Method {
	return map[string]module.Method{ToolReview: k.m.review}
}
