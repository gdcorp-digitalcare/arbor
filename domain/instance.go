package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Route modes (model.md §4 "Route modes: how a front door picks the root
// instance"). A root definition declares how many rows of it a session
// holds: one (singleton, the default: created with the session, every
// admitted participant talks to it), or one per key, created on demand
// when someone first addresses it (EnsureRootInstance): per participant,
// per role, or per the value of a declared label.

// InstanceMode is a root definition's manifest `instance`: "" or
// "singleton", "participant", "role", or "label:<key>".
type InstanceMode string

const (
	InstanceSingleton   InstanceMode = "singleton"
	InstanceParticipant InstanceMode = "participant"
	InstanceRole        InstanceMode = "role"
	// InstanceKeyed is one row per key chosen when the instance is opened
	// (usecase.Roots.OpenInstance: the caller names the key, or the node
	// mints one), never derived from the caller: an actor per ticket, per
	// order, per task. Every participant the root's gate admits reaches
	// each of its instances.
	InstanceKeyed InstanceMode = "key"
	// InstanceLabelPrefix opens a label-keyed mode: "label:<key>".
	InstanceLabelPrefix = "label:"
)

// LedgerEventInstanceOpened records an instanced root's row created on
// demand (InstanceOpenedPayload), written by the store with the row.
const LedgerEventInstanceOpened = "instance_opened"

// InstanceOpenedPayload is an instance_opened event's payload. Previous is
// the closed instance of the same key the new one replaces, when there was
// one (a closed instance is never reused).
type InstanceOpenedPayload struct {
	AgentID    string `json:"agent_id"`
	Definition string `json:"definition"`
	Key        string `json:"key"`
	Previous   string `json:"previous,omitempty"`
}

// Normal is the mode with the default spelled out: "" is singleton.
func (m InstanceMode) Normal() InstanceMode {
	if m == "" {
		return InstanceSingleton
	}
	return m
}

// Instanced reports a mode that keys rows (anything but singleton).
func (m InstanceMode) Instanced() bool { return m.Normal() != InstanceSingleton }

// Label is the label a "label:<key>" mode keys on, else "".
func (m InstanceMode) Label() string {
	if s := string(m); strings.HasPrefix(s, InstanceLabelPrefix) {
		return s[len(InstanceLabelPrefix):]
	}
	return ""
}

// Valid reports a well-formed mode.
func (m InstanceMode) Valid() bool {
	switch m.Normal() {
	case InstanceSingleton, InstanceParticipant, InstanceRole, InstanceKeyed:
		return true
	}
	return m.Label() != ""
}

// Kind is the mode's key kind as the wire shows it: singleton,
// participant, role, label or key.
func (m InstanceMode) Kind() string {
	if m.Label() != "" {
		return "label"
	}
	return string(m.Normal())
}

// InstanceMode is the definition's declared mode, normalized.
func (d AgentDef) InstanceMode() InstanceMode { return InstanceMode(d.Instance).Normal() }

// InstanceName is the name an instanced root's row carries:
// "<definition>[<key>]" (assist[p2]).
func InstanceName(definition, key string) string { return definition + "[" + key + "]" }

// AllInstances is the key that names every open instance of a root in a
// send's to: "<definition>[*]" (model.md §2.1 "Peer edges").
const AllInstances = "*"

// ParseRootName reads a root's name as a send names it: "<definition>"
// (key "") or "<definition>[<key>]" (InstanceName's form; the key may be
// AllInstances). ok is false for anything else: an empty part, a stray
// bracket.
func ParseRootName(name string) (definition, key string, ok bool) {
	open := strings.IndexByte(name, '[')
	if open < 0 {
		if name == "" || strings.ContainsRune(name, ']') {
			return "", "", false
		}
		return name, "", true
	}
	definition, key = name[:open], strings.TrimSuffix(name[open+1:], "]")
	if definition == "" || key == "" || !strings.HasSuffix(name, "]") || strings.ContainsAny(key, "[]") {
		return "", "", false
	}
	return definition, key, true
}

// OpenInstances is the open (not closing, not closed) instances of the
// instanced root definition among a session's rows, in creation order.
func OpenInstances(rows []Agent, definition string) []Agent {
	var out []Agent
	for _, a := range rows {
		if a.ParentID == "" && a.InstanceKey != "" && a.Template() == definition && a.Status != AgentClosing && a.Status != AgentClosed {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(x, y Agent) int { return x.CreatedAt.Compare(y.CreatedAt) })
	return out
}

// ResolveRootName is the rows a send's to names when it is a root's name
// of the manifest (model.md §2.1 "Peer edges"), over the session's rows:
// a singleton's name is its row; "<definition>[<key>]" of an instanced
// root is its open instance of that key, none open refused
// (CodeNotAddressable: a send never makes an instance, which is made on a
// caller's first address); "<definition>[*]" is every open instance, in
// creation order, none an empty list and no error. named is false when to
// is no such name (an id, "parent", a child's name, an instanced root's
// bare name): it is taken as given. Whether from holds the rows is Holds's
// question, and the commit's.
func ResolveRootName(m Manifest, from Agent, rows []Agent, to string) (ids []string, named bool, err error) {
	def, key, ok := ParseRootName(to)
	if !ok || !contains(m.Roots, def) || (key != "") != m.IsInstanced(def) {
		return nil, false, nil
	}
	ids, err = resolveRoot(from, rows, to, def, key)
	return ids, true, err
}

// ResolveHeldRootName is ResolveRootName over the root definitions from
// holds by a peer edge (its RootAddress grants) instead of a manifest: what
// a reader with the session's rows and no bundle (the agent loop's send
// tool) resolves. A bare name is a singleton's row; a keyed one an
// instance's or every instance's. A name of a definition from does not hold
// is not named, and taken as given.
func ResolveHeldRootName(from Agent, rows []Agent, to string) (ids []string, named bool, err error) {
	def, key, ok := ParseRootName(to)
	if !ok || !slices.Contains(from.Granted, RootAddress(def)) {
		return nil, false, nil
	}
	ids, err = resolveRoot(from, rows, to, def, key)
	return ids, true, err
}

// HeldRootNames is how from names the roots its peer edges reach, in grant
// order, over the session's rows: a singleton's name, or for a definition
// with no singleton row (an instanced root) "<definition>[<key>]" and
// "<definition>[*]".
func HeldRootNames(from Agent, rows []Agent) []string {
	var out []string
	for _, g := range from.Granted {
		def, ok := g.RootDefinition()
		if !ok {
			continue
		}
		single := false
		for _, a := range rows {
			if a.ParentID == "" && a.InstanceKey == "" && a.Template() == def && a.ID != from.ID {
				single = true
				break
			}
		}
		if single {
			out = append(out, def)
		} else {
			out = append(out, InstanceName(def, "<key>"), InstanceName(def, AllInstances))
		}
	}
	return out
}

// resolveRoot is the rows of root def a send to "to" names: key "" the
// singleton's, AllInstances every open instance's, else the open
// instance of that key.
func resolveRoot(from Agent, rows []Agent, to, def, key string) ([]string, error) {
	if key == "" {
		for _, a := range rows {
			if a.ParentID == "" && a.InstanceKey == "" && a.Template() == def {
				return []string{a.ID}, nil
			}
		}
		return nil, NotAddressable(from.ID, Address(to))
	}
	ids := []string{}
	for _, a := range OpenInstances(rows, def) {
		if key == AllInstances || a.InstanceKey == key {
			ids = append(ids, a.ID)
		}
	}
	if key != AllInstances && len(ids) == 0 {
		return nil, Conflict(CodeNotAddressable, fmt.Sprintf("agent %s may not address %s: %s has no open instance of key %q, and a send never opens one", from.ID, to, def, key)).WithRetryable(false)
	}
	return ids, nil
}

// IsInstanced reports whether the named agent is an instanced root.
func (m Manifest) IsInstanced(name string) bool {
	def, ok := m.Agents[name]
	return ok && contains(m.Roots, name) && def.InstanceMode().Instanced()
}

// SingletonRoots is the roots a session creates rows for at creation, in
// manifest order.
func (m Manifest) SingletonRoots() []string {
	var out []string
	for _, r := range m.Roots {
		if !m.IsInstanced(r) {
			out = append(out, r)
		}
	}
	return out
}

// InstancedRoots is the roots whose rows are made on demand, in manifest
// order.
func (m Manifest) InstancedRoots() []string {
	var out []string
	for _, r := range m.Roots {
		if m.IsInstanced(r) {
			out = append(out, r)
		}
	}
	return out
}

// CodeInstanceKey refuses addressing an instanced root whose key cannot be
// resolved for the caller (a label-keyed root whose label is unset).
const CodeInstanceKey = "req.invalid.instance_key"

// InstanceKeyMatches reports whether an instanced row keyed key belongs to
// participant p under mode: its id (participant), its role (role); a
// label-keyed or a key-keyed row is shared by everyone the definition
// admits.
func InstanceKeyMatches(mode InstanceMode, key string, p Participant) bool {
	switch mode.Normal() {
	case InstanceParticipant:
		return key == p.ID
	case InstanceRole:
		return key == p.Role
	}
	return true
}

// instanceDetails validates the agents' instance modes: well formed, on a
// root only, a label mode naming a declared label, and never the entry
// (the entry is the row a session is opened to talk to: it exists at
// creation).
func instanceDetails(m Manifest, names []string) []Detail {
	var details []Detail
	for _, n := range names {
		def := m.Agents[n]
		if def.Instance == "" {
			continue
		}
		field := "agents." + n + ".instance"
		mode := InstanceMode(def.Instance)
		if !mode.Valid() {
			details = append(details, FieldDetail(field, "enum", `instance must be "singleton", "participant", "role", "label:<key>" or "key"`))
			continue
		}
		if !mode.Instanced() {
			continue
		}
		if !contains(m.Roots, n) {
			details = append(details, FieldDetail(field, "not_root", fmt.Sprintf("agent %q is not a root; only a root has instances", n)))
			continue
		}
		if l := mode.Label(); l != "" {
			if _, ok := m.Labels[l]; !ok {
				details = append(details, FieldDetail(field, "unknown_label", fmt.Sprintf("instance keys on label %q, which the bundle does not declare", l)))
			}
		}
	}
	return details
}

// MaxInstanceKeyLen bounds a key a caller chooses for an instance of a
// key-keyed root (InstanceKeyed).
const MaxInstanceKeyLen = 128

// CheckInstanceKey checks a key chosen for an instance of a key-keyed root:
// non-empty, at most MaxInstanceKeyLen bytes, and none of the characters a
// root's name gives a meaning ('[', ']', AllInstances) or whitespace, so
// "<definition>[<key>]" names it (req.invalid.instance_key, field key).
func CheckInstanceKey(key string) error {
	bad := key == "" || len(key) > MaxInstanceKeyLen || key == AllInstances || strings.ContainsAny(key, "[]*") ||
		strings.IndexFunc(key, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0
	if !bad {
		return nil
	}
	return New(CodeInstanceKey, fmt.Sprintf("instance key %q is not one: 1 to %d characters, no whitespace and none of [ ] *", key, MaxInstanceKeyLen)).
		WithDetails(FieldDetail("key", "format", "1 to 128 characters, no whitespace and none of [ ] *")).WithRetryable(false)
}
