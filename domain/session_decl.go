package domain

import (
	"encoding/json"
	"fmt"
	"slices"
)

// SessionDecl is how the app's sessions are made (docs/2026-11-06-design-exposure.md
// D2): one declaration per app, bundle({ session: { roles, partition,
// exposed } }). Roles is the participant roles and their seats (max,
// principal, join, may); Partition the declared input whose value is a
// session's partition, its mode and where its value comes from; Exposed the
// roots the outside may reach (D3), each with the platform signals its
// clients are shown. A root not listed is internal: nothing that comes
// through an ingress posts to it or reads its outbox.
type SessionDecl struct {
	// Roles is the app's roles (model.md §4 "Participants"), keyed by role
	// name; absent: the implicit role "user" (ParticipantRoles).
	Roles map[string]ParticipantRole `json:"roles,omitempty"`
	// Partition is the session's partition (model.md §2 "The hierarchy");
	// nil: the app has none.
	Partition *PartitionDecl `json:"partition,omitempty"`
	// Exposed is the roots the outside may reach, in declared order; at
	// least one (an app nobody can reach is refused).
	Exposed []ExposedRoot `json:"exposed,omitempty"`
}

// PartitionDecl is the app's partition: By names the declared string input
// whose value is a session's partition (declaring it makes the input
// required); Mode is how the partition's sessions run ("" is many); From is
// where an open's value comes from ("" is the input).
type PartitionDecl struct {
	By   string          `json:"by"`
	Mode PartitionMode   `json:"mode,omitempty"`
	From PartitionSource `json:"from,omitempty"`
}

// ExposedRoot is one root the outside may reach (SessionDecl.Exposed): the
// root by its definition name, and which of the model's platform signals
// its clients are shown (fallback notices, retractions, tool progress; nil
// takes the defaults, EventExposure). The signals come out of one actor's
// outbox, so the setting is the exposed root's: the outbox's settings, the
// counterpart of the gate on its inbox.
//
// Annotations is an opaque dictionary for an edge that needs tuning the
// core should not understand (an Agent2Agent card's skills or provider):
// keys namespaced <consumer>.<key> (AnnotationKeyPattern), values any JSON,
// all of them within MaxAnnotationsBytes. The kernel stores it with the
// manifest and never reads it; it is not part of the contract.
type ExposedRoot struct {
	Root        string                     `json:"root"`
	Events      *EventExposure             `json:"events,omitempty"`
	Annotations map[string]json.RawMessage `json:"annotations,omitempty"`
}

// UnmarshalJSON accepts the shorthand of a bare root name ("desk") for
// {"root": "desk"}.
func (e *ExposedRoot) UnmarshalJSON(raw []byte) error {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		*e = ExposedRoot{Root: name}
		return nil
	}
	type plain ExposedRoot
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	*e = ExposedRoot(p)
	return nil
}

// ExposedRoots is the names of the roots the session declaration exposes,
// in declared order.
func (m Manifest) ExposedRoots() []string {
	out := make([]string, 0, len(m.Session.Exposed))
	for _, e := range m.Session.Exposed {
		out = append(out, e.Root)
	}
	return out
}

// Exposure is the exposed entry of the root named, if the declaration
// exposes it.
func (m Manifest) Exposure(root string) (ExposedRoot, bool) {
	for _, e := range m.Session.Exposed {
		if e.Root == root {
			return e, true
		}
	}
	return ExposedRoot{}, false
}

// IsExposedRoot says the session declaration exposes the root named.
func (m Manifest) IsExposedRoot(root string) bool {
	_, ok := m.Exposure(root)
	return ok
}

// PartitionInput is the declared input whose value is a session's
// partition, "" when the app has none.
func (m Manifest) PartitionInput() string {
	if m.Session.Partition == nil {
		return ""
	}
	return m.Session.Partition.By
}

// PartitionFrom is where an open takes the partition's value from (the
// input when the declaration says nothing, or the app has no partition).
func (m Manifest) PartitionFrom() PartitionSource {
	if m.Session.Partition == nil {
		return ""
	}
	return m.Session.Partition.From
}

// exposedDetails validates the session declaration's exposed list: at
// least one entry, each a root of the bundle, none twice.
func exposedDetails(m Manifest) []Detail {
	if len(m.Session.Exposed) == 0 {
		return []Detail{FieldDetail("session.exposed", "required", "an app exposes at least one root (bundle({ session: { exposed } })): an app nobody can reach is no app")}
	}
	var details []Detail
	seen := map[string]bool{}
	for i, e := range m.Session.Exposed {
		f := fmt.Sprintf("session.exposed[%d]", i)
		switch {
		case e.Root == "":
			details = append(details, FieldDetail(f+".root", "required", "an exposed entry names a root"))
		case !slices.Contains(m.Roots, e.Root):
			details = append(details, FieldDetail(f+".root", "not_root", fmt.Sprintf("%q is exposed, but it is not a root of the bundle", e.Root)))
		case seen[e.Root]:
			details = append(details, FieldDetail(f+".root", "duplicate", fmt.Sprintf("%q is exposed twice", e.Root)))
		}
		seen[e.Root] = true
		details = append(details, annotationsDetails(f, e.Annotations)...)
	}
	return details
}

// ExposureAdmits is who the root named admits from the outside: the union,
// in its gate's order, of the role map's admits of every role the root
// admits (Manifest.AdmittedRoles). Never nil.
func (s AppSettings) ExposureAdmits(m Manifest, root string) []Admit {
	out := []Admit{}
	for _, r := range m.AdmittedRoles(root) {
		for _, a := range s.Roles[r] {
			if !slices.ContainsFunc(out, a.Equal) {
				out = append(out, a)
			}
		}
	}
	return out
}

// ExposureOf is the http module an exposed root carries (IsExposed): the
// identities its gate's roles admit (ExposureAdmits) and its entry's
// signals. ok is false for an internal root.
func (s AppSettings) ExposureOf(m Manifest, root string) (HTTPConfig, bool) {
	e, ok := m.Exposure(root)
	if !ok {
		return HTTPConfig{}, false
	}
	return HTTPConfig{Admits: s.ExposureAdmits(m, root), Events: e.Events}, true
}
