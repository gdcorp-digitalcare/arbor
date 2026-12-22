package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Resource modules in the catalog and at the edge (docs/2026-10-04-design-resource.md
// §1, §2): a publish checks every module a bundle declares against the
// node's (domain.ModuleCatalog), a session pins what the modules accepted
// and what the roles may do, and a module route's caller and scope are
// resolved here, never by the module.

// acceptUses is the declarations the node's modules accept for m, as a
// session pins them: none when m declares none; every one unknown when the
// node has no modules (modules nil).
func acceptUses(modules domain.ModuleCatalog, m domain.Manifest) (map[string]json.RawMessage, error) {
	if len(m.Uses) == 0 {
		return nil, nil
	}
	if _, ok := m.Uses[domain.OutboundModule]; ok {
		// the outbound target is the environment's (docs/2026-10-04-design-resource.md
		// §5): a bundle naming its own receiver would push its outbox past
		// the operator
		return nil, domain.Invalid("a bundle does not declare the outbound module",
			domain.FieldDetail("uses."+domain.OutboundModule, "environment_only", "an outbound target is the environment's: an ingress pushes to it (ingresses.<name>.outbound)"))
	}
	if modules == nil {
		var details []domain.Detail
		for _, name := range m.UsedModules() {
			details = append(details, domain.FieldDetail("uses."+name, "unknown_module", fmt.Sprintf("this node has no module %q (it offers: none)", name)))
		}
		return nil, domain.Invalid("the bundle declares modules this node does not accept", details...)
	}
	return modules.Accept(m.Uses)
}

// pinUses adds the modules' accepted declarations and the roles' grants to
// a session's params (SessionParams.Uses, SessionParams.May).
func pinUses(modules domain.ModuleCatalog, m domain.Manifest, params json.RawMessage) (json.RawMessage, error) {
	uses, err := acceptUses(modules, m)
	if err != nil {
		return nil, err
	}
	grants := m.ModuleGrants()
	if len(uses) == 0 && len(grants) == 0 {
		return params, nil
	}
	fields := map[string]json.RawMessage{}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, domain.Internal("decode session params", err)
		}
	}
	if len(uses) > 0 {
		raw, err := json.Marshal(uses)
		if err != nil {
			return nil, domain.Internal("encode session uses", err)
		}
		fields["uses"] = raw
	}
	if len(grants) > 0 {
		raw, err := json.Marshal(grants)
		if err != nil {
			return nil, domain.Internal("encode session grants", err)
		}
		fields["may"] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// pinOutbound adds the outbound target of the ingress the session opens
// through, following the root it talks to (root, by the singleton roots'
// actor ids: rootIDs), to a session's params as the outbound module's
// declaration (uses.outbound, domain.PinOutbound): pinned like any
// module's, so the kernel owes the module the session's lifecycle calls.
// Params unchanged when the ingress has no target; a node without the
// module refuses the session (unavailable.capability).
func pinOutbound(modules domain.ModuleCatalog, ingress string, t *domain.OutboundTarget, root string, rootIDs map[string]string, params json.RawMessage) (json.RawMessage, error) {
	d := domain.PinOutbound(ingress, t, root, rootIDs)
	if d == nil {
		return params, nil
	}
	if modules == nil {
		return nil, domain.New(catalog.CodeCapabilityAbsent, "the ingress pushes the session's stream outside, and this node has no outbound module").WithRetryable(false)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, domain.Internal("encode the outbound targets", err)
	}
	accepted, err := modules.Accept(map[string]json.RawMessage{domain.OutboundModule: raw})
	if err != nil {
		return nil, err
	}
	return addUses(params, map[string]json.RawMessage{domain.OutboundModule: accepted[domain.OutboundModule]})
}

// SessionOpening is told of a session about to be written, so the
// resource modules that keep something from a session's start (the
// outbound module's cursors, module.SessionOpener) have it before anything
// the session writes. An error fails the creation.
type SessionOpening interface {
	Opening(ctx context.Context, s domain.Session) error
}

// SessionFollowing asks the resource modules no bundle declares that keep
// something per live session all the same (module.SessionFollower: the
// quality module's monitors) whether they follow a session about to be
// written: the declarations to pin under its uses, by module (none: the
// session pins nothing more). An error fails the creation.
type SessionFollowing interface {
	Following(ctx context.Context, s domain.Session) (map[string]json.RawMessage, error)
}

// addUses is params with each declaration of uses pinned under its
// module's name (SessionParams.Uses), as the modules gave them.
func addUses(params json.RawMessage, more map[string]json.RawMessage) (json.RawMessage, error) {
	if len(more) == 0 {
		return params, nil
	}
	fields := map[string]json.RawMessage{}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &fields); err != nil {
			return nil, domain.Internal("decode session params", err)
		}
	}
	uses := map[string]json.RawMessage{}
	if raw, ok := fields["uses"]; ok {
		if err := json.Unmarshal(raw, &uses); err != nil {
			return nil, domain.Internal("decode session uses", err)
		}
	}
	for name, decl := range more {
		uses[name] = decl
	}
	var err error
	if fields["uses"], err = json.Marshal(uses); err != nil {
		return nil, domain.Internal("encode session uses", err)
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// SessionLifecycle is told of a session's lifecycle as the kernel sees it
// happen, so the resource modules its app uses hear it
// (docs/2026-10-04-design-resource.md §1 "To the kernel"): each makes the calls the
// kernel's store owes the modules for the session (domain.LifecycleCall,
// written with the change itself, so none is lost if the node dies before
// it is told). Closed may be told of a session that has not closed; none
// ever fails the operation it is told of: a module's error is logged,
// recorded on the session and made again on the next sweep.
type SessionLifecycle interface {
	Closed(ctx context.Context, sessionID string)
	// Forked is told how the fork named the actors it copied (origin id
	// → fork id).
	Forked(ctx context.Context, from, to domain.Session, at int64, actors map[string]string)
	// Imported is told of a session written from an archive once it
	// stands: the calls it owes carry each module's export.
	Imported(ctx context.Context, s domain.Session)
	// Deleted is told of a session the kernel has deleted (its row as it
	// was), after the delete stood.
	Deleted(ctx context.Context, s domain.Session)
	// Export is what each module the session's app uses keeps for it, by
	// module name (Module.SessionExport), for its archive; a module's
	// failure is the call's (the archive stops and is tried again).
	Export(ctx context.Context, s domain.Session) ([]domain.ModuleExport, error)
}

// SessionPurging is the lifecycle a purge prefers when it has it: Deleted
// that answers what each module said to the purge-only call
// (domain.ModuleSessionPurged), for PurgeSessionResult.Modules.
type SessionPurging interface {
	Purged(ctx context.Context, s domain.Session) []domain.ModuleOutcome
}

// SessionDrain says whether the modules' work for a session that goes on
// after its close (the outbound module's deliveries) is done: an archive
// and a purge ask before they remove anything, and a refusal (retryable)
// stops them with nothing removed (module.SessionDrainer). With force (an
// operator's forced archive or purge) a module that can drop what it owes
// drops it, on its log, and is done (module.SessionDropper).
type SessionDrain interface {
	Drained(ctx context.Context, s domain.Session, force bool) error
}

// AppModule is one module an app's latest release uses, as the app read
// lists it: the declaration and the module's views.
type AppModule struct {
	Name     string
	Declared json.RawMessage
	Views    []domain.ModuleView
	Actions  []domain.ModuleActionInfo
	// Known is false for a module the node does not offer (published on
	// another node): listed, with no views.
	Known bool
}

// ModuleInfos is what the node says of its modules: their actions and
// views, by name.
type ModuleInfos interface {
	Infos() []domain.ModuleInfo
}

// appModules is the modules m uses, by name, with what the node says of
// each.
func appModules(infos ModuleInfos, m domain.Manifest) []AppModule {
	by := map[string]domain.ModuleInfo{}
	if infos != nil {
		for _, i := range infos.Infos() {
			by[i.Name] = i
		}
	}
	out := []AppModule{}
	names := m.UsedModules()
	sort.Strings(names)
	for _, name := range names {
		am := AppModule{Name: name, Declared: m.Uses[name], Views: []domain.ModuleView{}, Actions: []domain.ModuleActionInfo{}}
		if len(am.Declared) == 0 {
			am.Declared = json.RawMessage(`null`)
		}
		if i, ok := by[name]; ok {
			am.Known, am.Views, am.Actions = true, i.Views, i.Actions
		}
		out = append(out, am)
	}
	return out
}
