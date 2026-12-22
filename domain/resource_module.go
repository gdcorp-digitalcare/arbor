package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Resource modules (docs/2026-10-04-design-resource.md §1, §2): a resource holds state
// more than one writer can change, compiled into the node as a module. A
// bundle declares which modules its app uses (Manifest.Uses) and grants the
// actions they add to its participant roles (ParticipantRole.May); the
// session pins both (SessionParams.Uses, SessionParams.May). The module's
// own interface is the exported package module; what the kernel, the
// catalog and the edge share about modules is here.

// moduleNameRE is a module's name: an id like a role (lower-case, at most
// 32 bytes), and the first segment of every action it adds.
var moduleNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// moduleVerbRE is the part of an action after the module's name.
var moduleVerbRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// moduleQualifierRE is what may follow an action's verb after ":": the
// item the grant is narrowed to (an artifact kind, `artifacts.write:sheet`).
var moduleQualifierRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidModuleName reports a well-formed module name.
func ValidModuleName(s string) bool { return moduleNameRE.MatchString(s) }

// ValidModuleAction reports a well-formed action: "<module>.<verb>", such
// as "memory.read".
func ValidModuleAction(a string) bool {
	mod, verb, ok := strings.Cut(a, ".")
	return ok && ValidModuleName(mod) && moduleVerbRE.MatchString(verb)
}

// ValidModuleGrant reports a well-formed entry of a role's may: an action,
// an action narrowed to one item ("<module>.<verb>:<item>", such as
// "artifacts.write:sheet": what the item is is the module's), or
// "<module>.*", every action of one module.
func ValidModuleGrant(g string) bool {
	if mod, ok := strings.CutSuffix(g, ".*"); ok {
		return ValidModuleName(mod)
	}
	if action, item, ok := strings.Cut(g, ":"); ok {
		return ValidModuleAction(action) && moduleQualifierRE.MatchString(item)
	}
	return ValidModuleAction(g)
}

// QualifiedAction is action narrowed to item ("artifacts.read:sheet").
func QualifiedAction(action, item string) string { return action + ":" + item }

// ModuleOfAction is the module an action or grant names ("memory" for
// "memory.read" and "memory.*").
func ModuleOfAction(a string) string {
	mod, _, _ := strings.Cut(a, ".")
	return mod
}

// GrantsAllow reports whether grants (a role's may) allow action: the
// action itself, or its module's wildcard. An action narrowed to an item
// ("artifacts.read:sheet") is also allowed by its plain action; a plain
// action ("artifacts.read", what a route checks before it runs) is
// allowed by any narrowing of it as well, since the caller may do it on
// some item, and the module checks the item.
func GrantsAllow(grants []string, action string) bool {
	plain, _, narrowed := strings.Cut(action, ":")
	for _, g := range grants {
		switch {
		case g == action, strings.HasSuffix(g, ".*") && ModuleOfAction(g) == ModuleOfAction(action):
			return true
		case narrowed && g == plain:
			return true
		case !narrowed && strings.HasPrefix(g, action+":"):
			return true
		}
	}
	return false
}

// ModuleGrants is what a role may do across the app's modules: the role's
// declared may, keyed by role, for the roles that grant anything.
func (m Manifest) ModuleGrants() map[string][]string {
	out := map[string][]string{}
	for name, r := range m.Session.Roles {
		if len(r.May) > 0 {
			out[name] = append([]string(nil), r.May...)
		}
	}
	return out
}

// UsedModules is the module names the bundle declares, sorted.
func (m Manifest) UsedModules() []string {
	out := make([]string, 0, len(m.Uses))
	for k := range m.Uses {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// usesDetails validates the uses section and the roles' grants as shapes:
// module names are ids, a declaration is a JSON value, a grant is an
// action or a module's wildcard. Whether the node has the module, and
// whether it accepts the declaration, is the publish's question
// (ModuleCatalog); whether a granted action's module is declared is the
// linter's (a warning).
func usesDetails(m Manifest) []Detail {
	var details []Detail
	for _, name := range m.UsedModules() {
		field := "uses." + name
		if !ValidModuleName(name) {
			details = append(details, FieldDetail(field, "format.module", "a module name is lower-case letters, digits and _, starting with a letter, at most 32 bytes"))
		}
		if raw := m.Uses[name]; len(raw) > 0 && !json.Valid(raw) {
			details = append(details, FieldDetail(field, "format.json", "the declaration is not JSON"))
		}
	}
	for _, role := range sortedRoleNames(m.Session.Roles) {
		for i, g := range m.Session.Roles[role].May {
			if !ValidModuleGrant(g) {
				details = append(details, FieldDetail(fmt.Sprintf("session.roles.%s.may[%d]", role, i), "format.action",
					fmt.Sprintf("%q is not an action (\"<module>.<verb>\") or a module's wildcard (\"<module>.*\")", g)))
			} else if strings.HasPrefix(g, string(ActionLedgerRead)+":") {
				details = append(details, FieldDetail(fmt.Sprintf("session.roles.%s.may[%d]", role, i), "format.action",
					fmt.Sprintf("role %q is granted %q: ledger.read takes no narrowing (it reads the whole ledger or nothing)", role, g)))
			}
		}
	}
	return details
}

// ModuleCatalog is the node's modules as the catalog sees them when a
// bundle is published and a session pins its definition: each declaration
// checked by the module it names. Accept returns the declarations the
// modules accepted, as each will pin them, keyed by module; an unknown
// module or a refused declaration is req.invalid with a field detail
// under uses.<module>.
type ModuleCatalog interface {
	Accept(uses map[string]json.RawMessage) (map[string]json.RawMessage, error)
}

// ModuleScope is where a module request or call lands (Scope).
type ModuleScope = Scope

// Module route needs (ModuleRoute.Needs): what scope a route resolves
// before its handler runs.
const (
	ModuleNeedsApp       = "app"       // the app alone: operators and the service audience
	ModuleNeedsPartition = "partition" // ?partition=: a participant by their standing in it
	ModuleNeedsSession   = "session"   // ?session=: a present participant of it
	// ModuleNeedsAny is whichever scope the request names: the session
	// when ?session= is given, else the partition when ?partition= is,
	// else the app.
	ModuleNeedsAny = "any"
	// ModuleNeedsOperator is the app alone for a module that is the
	// operator's rather than the app's (the quality module): always on, so
	// the app need not declare it (no declaration is resolved), and with
	// no participant, so only an operator or the service audience holds
	// its actions.
	ModuleNeedsOperator = "operator"
)

// ModuleAccess is a resolved module request: the scope, the caller, and
// the declaration the app pinned for the module.
type ModuleAccess struct {
	Module   string
	Scope    ModuleScope
	Caller   Caller
	Declared json.RawMessage
}

// ModuleInfo is one module a node offers, as GET /v1/capabilities lists it
// and an app's read lists the ones it uses: the actions it adds and the
// views the console shows for it.
type ModuleInfo struct {
	Name    string             `json:"name"`
	Actions []ModuleActionInfo `json:"actions"`
	Views   []ModuleView       `json:"views"`
}

// ModuleActionInfo is one action a module adds.
type ModuleActionInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Module view kinds (ModuleView.Kind).
const (
	// ModuleViewList is a generic table: Route is a GET route of the
	// module answering {items: [...]}, each item an object; Columns names
	// the fields shown (empty: every key of the first item).
	ModuleViewList = "list"
	// ModuleViewComponent names a component the console was built with.
	ModuleViewComponent = "component"
)

// ModuleView is what the console shows for a module: a name, a title, a
// kind, and for a list the module route it reads (a path below the
// module's mount, "/items") with the columns to show.
type ModuleView struct {
	Name    string   `json:"name"`
	Title   string   `json:"title,omitempty"`
	Kind    string   `json:"kind"`
	Route   string   `json:"route,omitempty"`
	Columns []string `json:"columns,omitempty"`
}

// ModuleLifecycle names the lifecycle calls (docs/2026-10-04-design-resource.md §1)
// as a record of a failed one says them.
const (
	ModuleSessionClosed = "session_closed"
	// ModuleSessionDeleted fires at an archive and at a purge: the session's
	// rows left the kernel's tables. ModuleSessionPurged is the purge-only
	// call, for a module to drop everything it keeps for the session (an
	// archive may still want that data).
	ModuleSessionDeleted = "session_deleted"
	ModuleSessionPurged  = "session_purged"
	ModuleSessionExport  = "session_export"
	ModuleSessionForked  = "session_forked"
)

// ModuleOutcome is what one module answered a lifecycle call that reaches
// modules the session never declared (ModuleSessionPurged): its name, whether
// it succeeded and, when not, why. A failed call stays owed and is made again.
// Kept names the deliberate copies of the purged session's content the
// module keeps after a successful purge (nil when it keeps none).
type ModuleOutcome struct {
	Module string      `json:"module"`
	OK     bool        `json:"ok"`
	Error  string      `json:"error,omitempty"`
	Kept   *PurgedKept `json:"kept,omitempty"`
}

// LifecycleOutcomeModule names the lifecycle itself in a ModuleOutcome
// when it could not say what the modules answered a purge-only call (the
// owed calls could not be read, or the node's lifecycle does not report
// them): the call is owed, not confirmed.
const LifecycleOutcomeModule = "lifecycle"

// PurgedKept is what a module keeps of a purged session by design (the
// quality module's cases, each holding a copy of a prefix of it): what they
// are, how many and their ids, so an operator who purged to remove content
// sees that copies remain and where, and how each is removed.
type PurgedKept struct {
	What   string   `json:"what"`
	Count  int      `json:"count"`
	IDs    []string `json:"ids"`
	Remove string   `json:"remove"`
}

// LedgerEventModuleFailed records on a session's ledger that a module's
// lifecycle call for it failed (ModuleFailure): the session operation
// stood, and the call is owed again.
const LedgerEventModuleFailed = "module_failed"

// ModuleFailure is the payload of a module_failed event.
type ModuleFailure struct {
	Module string `json:"module"`
	Call   string `json:"call"` // ModuleSessionClosed, ...
	Error  string `json:"error"`
	From   string `json:"from,omitempty"` // a fork's origin
	At     int64  `json:"at,omitempty"`   // a fork's position
}
