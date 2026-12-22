package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ConnectionsModule is the connections module's name: a bundle declares
// the connections it needs under uses.connections
// (docs/2026-11-10-design-connections.md §2).
const ConnectionsModule = "connections"

// CodeConnectionProvider is a provider refusing a connection's code
// exchange or refresh, or not answering: the edge answers it 502 (a bad
// gateway: the downstream's refusal, in its words), never the code.
const CodeConnectionProvider = "unavailable.connection_provider"

// ConnectionHolder is who holds a connection's authorization.
type ConnectionHolder string

const (
	// HolderParticipant is the person an actor acts for (its principal):
	// one authorization per participant, by subject. The default.
	HolderParticipant ConnectionHolder = "participant"
	// HolderApp is the app itself: one authorization, by an admin.
	HolderApp ConnectionHolder = "app"
	// HolderPartition is a tenant: one authorization per partition, by a
	// member of the declared role.
	HolderPartition ConnectionHolder = "partition"
)

// ConnectionHolders is a declaration's `as`: one holder or several in
// order (the first with a live token is used). Its JSON is a string or a
// list; it is written as a list.
type ConnectionHolders []ConnectionHolder

// UnmarshalJSON takes "app" or ["participant", "app"].
func (h *ConnectionHolders) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var one ConnectionHolder
		if err := json.Unmarshal(raw, &one); err != nil {
			return err
		}
		*h = ConnectionHolders{one}
		return nil
	}
	var many []ConnectionHolder
	if err := json.Unmarshal(raw, &many); err != nil {
		return err
	}
	if many == nil {
		many = ConnectionHolders{}
	}
	*h = many
	return nil
}

// ConnectionDecl is one declared connection (uses.connections.<name>):
// the recipe it authorizes through (Provider, a recipe's name), the scopes
// to ask for, who holds it, and for a partition's connection the role
// whose members authorize it.
type ConnectionDecl struct {
	Provider string            `json:"provider"`
	Scopes   []string          `json:"scopes,omitempty"`
	As       ConnectionHolders `json:"as,omitempty"`
	Role     string            `json:"role,omitempty"`
}

// Holders is the declaration's holders in order: participant when it
// names none.
func (d ConnectionDecl) Holders() []ConnectionHolder {
	if len(d.As) == 0 {
		return []ConnectionHolder{HolderParticipant}
	}
	return slices.Clone(d.As)
}

// HeldBy is whether h is one of the declaration's holders.
func (d ConnectionDecl) HeldBy(h ConnectionHolder) bool { return slices.Contains(d.Holders(), h) }

// ConnectionNamePattern is a declared connection's name: an http
// endpoint's or a schedule's shape.
const ConnectionNamePattern = `^[a-z][a-z0-9_-]{0,31}$`

var connectionNameRE = regexp.MustCompile(ConnectionNamePattern)

// ValidConnectionName reports whether name is a connection's name.
func ValidConnectionName(name string) bool { return connectionNameRE.MatchString(name) }

// ParseConnections is uses.connections decoded and checked on its own (the
// module's declaration): every name, provider, scope and holder, and a
// partition's role named. Null or absent is none. Details are placed under
// uses.connections.
func ParseConnections(raw json.RawMessage) (map[string]ConnectionDecl, error) {
	out, ds := parseConnections(raw)
	if len(ds) > 0 {
		return nil, Invalid("invalid uses.connections", ds...)
	}
	return out, nil
}

func parseConnections(raw json.RawMessage) (map[string]ConnectionDecl, []Detail) {
	const at = "uses." + ConnectionsModule
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return map[string]ConnectionDecl{}, nil
	}
	var byName map[string]json.RawMessage
	if err := json.Unmarshal(t, &byName); err != nil || t[0] != '{' {
		return nil, []Detail{FieldDetail(at, "format.object", "uses.connections is { <name>: { provider, scopes?, as?, role? } }")}
	}
	out := make(map[string]ConnectionDecl, len(byName))
	var ds []Detail
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		f := at + "." + name
		if !ValidConnectionName(name) {
			ds = append(ds, FieldDetail(f, "format", "a connection's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
			continue
		}
		var d ConnectionDecl
		dec := json.NewDecoder(bytes.NewReader(byName[name]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			ds = append(ds, FieldDetail(f, "format.json", "a connection is { provider, scopes?, as?, role? }: "+err.Error()))
			continue
		}
		switch {
		case strings.TrimSpace(d.Provider) == "":
			ds = append(ds, FieldDetail(f+".provider", "required", "a connection names the recipe it authorizes through (atlassian, github, google, microsoft, or the environment's own)"))
		case !ValidRecipeName(d.Provider):
			ds = append(ds, FieldDetail(f+".provider", "format", "a recipe's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
		}
		seen := map[string]bool{}
		for i, s := range d.Scopes {
			sf := fmt.Sprintf("%s.scopes[%d]", f, i)
			switch {
			case !ValidOAuthScope(s):
				ds = append(ds, FieldDetail(sf, "format", "a scope is printable, with no space or quote"))
			case seen[s]:
				ds = append(ds, FieldDetail(sf, "duplicate", fmt.Sprintf("scope %q is asked for twice", s)))
			}
			seen[s] = true
		}
		if d.As != nil && len(d.As) == 0 {
			ds = append(ds, FieldDetail(f+".as", "required", "as names a holder: participant, app or partition, or a list of them"))
		}
		held := map[ConnectionHolder]bool{}
		for _, h := range d.As {
			switch h {
			case HolderParticipant, HolderApp, HolderPartition:
			default:
				ds = append(ds, FieldDetail(f+".as", "enum", fmt.Sprintf("as is participant, app or partition, not %q", h)))
				continue
			}
			if held[h] {
				ds = append(ds, FieldDetail(f+".as", "duplicate", fmt.Sprintf("holder %q is listed twice", h)))
			}
			held[h] = true
		}
		switch {
		case held[HolderPartition] && d.Role == "":
			ds = append(ds, FieldDetail(f+".role", "required", "a partition's connection names the role whose members authorize it"))
		case d.Role != "" && !held[HolderPartition]:
			ds = append(ds, FieldDetail(f+".role", "unused", "role is for a partition's connection (as: 'partition')"))
		case d.Role != "" && !ValidRoleName(d.Role):
			ds = append(ds, FieldDetail(f+".role", "format", "a role's name"))
		}
		out[name] = d
	}
	return out, ds
}

// Connections is the manifest's declared connections (uses.connections),
// by name; empty when it declares none. An error is a declaration
// ParseManifest would refuse.
func (m Manifest) Connections() (map[string]ConnectionDecl, error) {
	return ParseConnections(m.Uses[ConnectionsModule])
}

// connectionDeclDetails is the declaration checked against the rest of the
// manifest: a partition's role is a declared role, and the app is
// partitioned.
func connectionDeclDetails(m Manifest) []Detail {
	decls, ds := parseConnections(m.Uses[ConnectionsModule])
	if len(ds) > 0 {
		return ds
	}
	// an endpoint's auth names a connection the bundle declares
	for _, name := range sortedKeys(m.HTTP) {
		a := m.HTTP[name].Auth
		if a == nil || a.Connection == "" || !ValidConnectionName(a.Connection) {
			continue
		}
		if _, ok := decls[a.Connection]; !ok {
			ds = append(ds, FieldDetail("http."+name+".auth.connection", "unknown_connection",
				fmt.Sprintf("endpoint %s names connection %q, which the bundle does not declare (uses.connections)", name, a.Connection)))
		}
	}
	roles := m.ParticipantRoles()
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range decls {
			if !yield(k) {
				return
			}
		}
	}) {
		d, f := decls[name], "uses."+ConnectionsModule+"."+name
		if !d.HeldBy(HolderPartition) {
			continue
		}
		if m.PartitionInput() == "" {
			ds = append(ds, FieldDetail(f+".as", "no_partition", "a partition's connection needs a partitioned app: declare session.partition"))
		}
		if _, ok := roles[d.Role]; !ok {
			ds = append(ds, FieldDetail(f+".role", "unknown_role", fmt.Sprintf("role %q is not one of the bundle's roles", d.Role)))
		}
	}
	return ds
}
