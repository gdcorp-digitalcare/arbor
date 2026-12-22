package catalog

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Ingress is an app's named, addressable binding to the outside world
// (docs/2026-10-23-design-ingress.md §3.2): which revision a new session gets (its
// target: a label, a fixed revision, or a split across either), the
// protocol a session is reached through (its kind, docs/2026-11-06-design-exposure.md
// D5), where the outbound push goes, and whether any caller may open
// through it or only an operator or a service. An ingress exposes the app:
// which of its roots the outside reaches is the session declaration's
// (domain.Manifest.ExposedRoots). It lives beside the revisions, is moved
// through the draft, and every move is logged (IngressLog). The kernel
// never sees it.
//
// Every app has the system's ingress, latest (LatestIngress): written by
// the store with the app's first revision, never deleted, always following
// the label latest, of kind http and pushing nothing; an operator may make
// it private.
type Ingress struct {
	App  string `json:"app"`
	Name string `json:"name"` // IngressNamePattern: a path segment and a label value
	// Target is which revision a new session gets.
	Target IngressTarget `json:"target"`
	// Kind is the protocol a session is reached through
	// (IngressKinds): http, the API as it stands, or a2a; ""
	// is http. An app has one ingress per protocol.
	Kind string `json:"kind"`
	// Outbound pushes the stream of the root a session opened through
	// this ingress talks to (its entry root), to a receiver outside
	// (docs/2026-10-04-design-resource.md §5): a webhook, at least once, idempotent
	// on the entry. Nil: clients read the stream, nothing is pushed. Its
	// credential and any credential-looking header are references
	// ("secret:<ref>", "${NAME}"), never literals: every operator reads
	// an ingress.
	Outbound *domain.OutboundTarget `json:"outbound,omitempty"`
	// Public: any caller the role map admits may open through it; else
	// only an operator or a service.
	Public    bool      `json:"public"`
	Note      string    `json:"note,omitempty"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// IngressTarget is what an ingress points at, one kind with only that
// kind's fields: a label (new sessions get what it names when they open;
// "" is latest), a fixed revision, or a split whose weights sum to 100 over
// revisions and labels.
type IngressTarget struct {
	Kind     string         `json:"kind"`
	Label    string         `json:"label,omitempty"`
	Revision int            `json:"revision,omitempty"`
	Split    []IngressShare `json:"split,omitempty"`
}

// IngressShare is one side of a split: a revision or a label, and its
// weight (1 to 100; the shares sum to 100).
type IngressShare struct {
	Revision int    `json:"revision,omitempty"`
	Label    string `json:"label,omitempty"`
	Weight   int    `json:"weight"`
}

// IngressRef is a revision or a label a target can yield (Targets).
type IngressRef struct {
	Revision int    `json:"revision,omitempty"`
	Label    string `json:"label,omitempty"`
}

func (r IngressRef) String() string {
	if r.Label != "" {
		return r.Label
	}
	return RevisionName(r.Revision)
}

// IngressMove is one row of an ingress's log: what it was before a write
// and after it (nil: absent, so a creation has no Before and a deletion no
// After), who made it and when. Seq counts from 1 per (app, name).
type IngressMove struct {
	App    string    `json:"app"`
	Name   string    `json:"name"`
	Seq    int       `json:"seq"`
	Before *Ingress  `json:"before"`
	After  *Ingress  `json:"after"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
}

// The target kinds.
const (
	IngressLabel    = "label"
	IngressRevision = "revision"
	IngressSplit    = "split"
)

// IngressLatest is the system's ingress every app has.
const IngressLatest = "latest"

// The ingress kinds built: http, the API as it stands, and a2a, an
// Agent2Agent entrance at each exposed root (docs/2026-11-07-design-a2a.md); sms and
// email are named, not built.
const (
	IngressHTTP = "http"
	IngressA2A  = "a2a"
)

// IngressKinds is the closed list of the kinds an ingress may be: add a
// kind here when its protocol is built.
func IngressKinds() []string { return []string{IngressHTTP, IngressA2A} }

// IngressKindAdmits is the admission of an ingress kind over the manifest
// of a revision it would route to (docs/2026-11-07-design-a2a.md §2.3): the details of
// the refusal under field, none when the kind admits the app. The
// composition root hands the use cases one function for every kind (the
// edge's protocols are not the catalog's to know; the schedules module is
// handed its poster the same way); nil admits everything, as the http kind
// always does.
type IngressKindAdmits func(kind string, m domain.Manifest, field string) []domain.Detail

// Admission is admits' refusal of in over m, nil when it admits it (or
// admits is nil, or in is of the http kind).
func (admits IngressKindAdmits) Admission(in Ingress, m domain.Manifest, field string) []domain.Detail {
	kind := in.Normalized().Kind
	if admits == nil || kind == IngressHTTP {
		return nil
	}
	return admits(kind, m, field)
}

// CodeIngressKind refuses a route of one protocol through an ingress of
// another (an http open through an a2a ingress, an Agent2Agent call
// through an http one): one entrance speaks one protocol. Not retryable.
const CodeIngressKind = "conflict.ingress_kind"

// IngressKindRefusal is the refusal of a route of kind want through in.
func IngressKindRefusal(in Ingress, want string) error {
	have := in.Normalized().Kind
	if have == want {
		return nil
	}
	return domain.Conflict(CodeIngressKind, fmt.Sprintf("ingress %q of %q speaks %s, not %s: call it through its own protocol's routes", in.Name, in.App, have, want)).
		WithDetails(domain.Detail{Field: "ingress", Code: "kind", Message: "the ingress's kind", Value: have}).WithRetryable(false)
}

// IngressNamePattern bounds an ingress's name: it is a path segment on the
// wire and a session label's value.
const IngressNamePattern = domain.IngressNamePattern

var ingressNamePattern = regexp.MustCompile(IngressNamePattern)

// The ingress's error codes.
const (
	// CodeInvalidIngress: a malformed ingress, one detail per field.
	CodeInvalidIngress = "req.invalid.ingress"
	// CodeIngressSystem: a write the system's ingress refuses (deleting
	// latest, or moving it off the label latest, off http, or giving it an
	// outbound target). Not retryable.
	CodeIngressSystem = "conflict.ingress_system"
)

// IngressNotFound is the error for an ingress the app does not have.
func IngressNotFound(app, name string) error { return domain.NotFound("ingress", app+"/"+name) }

// LatestIngress is the system's ingress of app as the store first writes
// it: following the label latest, of kind http, public.
func LatestIngress(app, by string, at time.Time) Ingress {
	return Ingress{App: app, Name: IngressLatest, Target: IngressTarget{Kind: IngressLabel, Label: LabelLatest},
		Kind: IngressHTTP, Public: true, UpdatedBy: by, UpdatedAt: at}
}

// Normalized is the ingress with its defaults written in, as the store
// keeps it: a label target's label (latest), the kind (http), the note
// trimmed. Its slices and its outbound target are its own.
func (in Ingress) Normalized() Ingress {
	out := in
	if out.Target.Kind == IngressLabel && out.Target.Label == "" {
		out.Target.Label = LabelLatest
	}
	if out.Kind == "" {
		out.Kind = IngressHTTP
	}
	out.Target.Split = slices.Clone(in.Target.Split)
	if in.Outbound != nil {
		t := in.Outbound.Clone()
		out.Outbound = &t
	}
	out.Note = strings.TrimSpace(in.Note)
	return out
}

// SameAs reports whether two ingresses say the same thing (their
// normalized app, name, target, kind, outbound target, public and note),
// whoever wrote them when: a put of the same thing is no move.
func (in Ingress) SameAs(other Ingress) bool {
	a, b := in.Normalized(), other.Normalized()
	a.UpdatedBy, a.UpdatedAt, b.UpdatedBy, b.UpdatedAt = "", time.Time{}, "", time.Time{}
	if len(a.Target.Split) == 0 {
		a.Target.Split = nil
	}
	if len(b.Target.Split) == 0 {
		b.Target.Split = nil
	}
	return reflect.DeepEqual(a, b)
}

// IsSystem reports whether this is the system's ingress, latest.
func (in Ingress) IsSystem() bool { return in.Name == IngressLatest }

// Validate checks the ingress: its shape (req.invalid.ingress, Details),
// then the system's rules for latest (conflict.ingress_system,
// SystemDetails). It does not check that a revision or a label exists (the
// publish's checks do, against the revisions).
func (in Ingress) Validate() error {
	if details := in.Details(""); len(details) > 0 {
		return domain.New(CodeInvalidIngress, fmt.Sprintf("invalid ingress %q", in.Name)).WithDetails(details...).WithRetryable(false)
	}
	if details := in.SystemDetails(""); len(details) > 0 {
		return domain.Conflict(CodeIngressSystem, "latest is the system's ingress: it follows the label latest, is of kind http and pushes nothing").
			WithDetails(details...).WithRetryable(false)
	}
	return nil
}

// Details is the shape check's details, each field prefixed with prefix
// (e.g. "ingresses.prod."), so a draft can splat them onto its form: a
// name matching IngressNamePattern; one target kind with only that kind's
// fields, a split's shares each naming a revision or a label (not both)
// with weights of 1 to 100 summing to 100; a kind of IngressKinds; an
// outbound target well formed, its credential and its credential-looking
// headers references.
func (in Ingress) Details(prefix string) []domain.Detail {
	var out []domain.Detail
	add := func(field, code, msg string) { out = append(out, domain.FieldDetail(prefix+field, code, msg)) }
	label := func(field, s string) {
		if d := LabelDetail(prefix+field, s); d != nil {
			out = append(out, *d)
		}
	}
	switch {
	case in.Name == "":
		add("name", "required", "an ingress has a name")
	case !ingressNamePattern.MatchString(in.Name):
		add("name", "pattern", fmt.Sprintf("%q: an ingress's name is 1 to 32 of [a-z0-9_-]", in.Name))
	}
	t := in.Target
	switch t.Kind {
	case IngressLabel:
		if t.Label != "" {
			label("target.label", t.Label)
		}
		if t.Revision != 0 {
			add("target.revision", "kind", "a label target names a label, not a revision")
		}
		if len(t.Split) > 0 {
			add("target.split", "kind", "a label target has no split")
		}
	case IngressRevision:
		if t.Revision <= 0 {
			add("target.revision", "required", "a revision target names a revision (a positive number)")
		}
		if t.Label != "" {
			add("target.label", "kind", "a revision target names a revision, not a label")
		}
		if len(t.Split) > 0 {
			add("target.split", "kind", "a revision target has no split")
		}
	case IngressSplit:
		if t.Label != "" {
			add("target.label", "kind", "a split names its shares, not a label")
		}
		if t.Revision != 0 {
			add("target.revision", "kind", "a split names its shares, not a revision")
		}
		if len(t.Split) == 0 {
			add("target.split", "required", "a split has at least one share")
		}
		sum := 0
		for i, s := range t.Split {
			at := fmt.Sprintf("target.split[%d].", i)
			switch {
			case s.Revision != 0 && s.Label != "":
				add(at+"label", "one_of", "a share names a revision or a label, not both")
			case s.Revision < 0:
				add(at+"revision", "range", "a revision is a positive number")
			case s.Revision == 0 && s.Label == "":
				add(at+"revision", "required", "a share names a revision or a label")
			case s.Label != "":
				label(at+"label", s.Label)
			}
			if s.Weight < 1 || s.Weight > 100 {
				add(at+"weight", "range", "a weight is 1 to 100")
			}
			sum += s.Weight
		}
		if len(t.Split) > 0 && sum != 100 {
			add("target.split", "sum", fmt.Sprintf("the weights sum to %d, not 100", sum))
		}
	case "":
		add("target.kind", "required", "a target is label, revision or split")
	default:
		add("target.kind", "enum", fmt.Sprintf("%q: a target is label, revision or split", t.Kind))
	}
	if in.Kind != "" && !slices.Contains(IngressKinds(), in.Kind) {
		add("kind", "enum", fmt.Sprintf("%q: an ingress's kind is one of %s", in.Kind, strings.Join(IngressKinds(), ", ")))
	}
	if t := in.Outbound; t != nil {
		for _, d := range domain.OutboundTargetDetails("outbound", *t) {
			d.Field = prefix + d.Field
			out = append(out, d)
		}
		if t.Credential != "" && !domain.IsSecretRef(t.Credential) {
			add("outbound.credential", "literal", `an ingress's credential is a reference ("secret:<ref>" or "${NAME}"), never a literal: every operator reads an ingress`)
		}
		for _, k := range sortedKeys(t.Headers) {
			if domain.LooksLikeCredentialHeader(k) && !domain.IsSecretRef(t.Headers[k]) {
				add("outbound.headers."+k, "literal", fmt.Sprintf(`header %s carries a credential: give it as a reference ("secret:<ref>" or "${NAME}"), never a literal`, k))
			}
		}
	}
	return out
}

// SystemDetails is the system's rules for latest, prefixed as Details:
// latest follows the label latest, is of kind http and pushes nothing (an
// operator may change only whether it is public and its note). Nothing for
// any other ingress.
func (in Ingress) SystemDetails(prefix string) []domain.Detail {
	if !in.IsSystem() {
		return nil
	}
	var out []domain.Detail
	n := in.Normalized()
	if n.Target.Kind != IngressLabel || n.Target.Label != LabelLatest {
		out = append(out, domain.FieldDetail(prefix+"target", "reserved", "latest follows the label latest; add an ingress of your own to target anything else"))
	}
	if n.Kind != IngressHTTP {
		out = append(out, domain.FieldDetail(prefix+"kind", "reserved", "latest is the http ingress; add an ingress of your own for another protocol"))
	}
	if n.Outbound != nil {
		out = append(out, domain.FieldDetail(prefix+"outbound", "reserved", "latest pushes nothing; add an ingress of your own with an outbound target"))
	}
	return out
}

// Targets is the revisions and labels the target can yield, in the
// target's order, once each (a label target with no label is latest). The
// caller resolves the labels, reads the revisions, and passes the ones it
// may open on to Pick.
func (in Ingress) Targets() []IngressRef {
	t := in.Normalized().Target
	switch t.Kind {
	case IngressLabel:
		return []IngressRef{{Label: t.Label}}
	case IngressRevision:
		return []IngressRef{{Revision: t.Revision}}
	case IngressSplit:
		var out []IngressRef
		for _, s := range t.Split {
			r := IngressRef{Revision: s.Revision, Label: s.Label}
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
		return out
	}
	return nil
}

// Pick is the revision a new session gets through this ingress for a
// caller whose cohort draw is in [0, 100) (docs/2026-10-23-design-ingress.md §3.4):
// labels resolves a label to its revision number (a label it lacks yields
// nothing), and eligible is the revisions the caller may open on. Only
// the target's members that resolve to an eligible
// revision count, their weights renormalized over them: a label or a
// revision target is its revision when that is eligible; a split draws
// the share whose cumulative weight first exceeds draw scaled to the
// eligible shares' sum. Deterministic given the draw. ok is false when no
// member of the target is eligible.
func (in Ingress) Pick(draw int, labels map[string]int, eligible []Revision) (Revision, bool) {
	resolve := func(r IngressRef) (Revision, bool) {
		n := r.Revision
		if r.Label != "" {
			var ok bool
			if n, ok = labels[r.Label]; !ok {
				return Revision{}, false
			}
		}
		for _, rev := range eligible {
			if rev.Number == n {
				return rev, true
			}
		}
		return Revision{}, false
	}
	t := in.Normalized().Target
	if t.Kind != IngressSplit {
		refs := in.Targets()
		if len(refs) == 0 {
			return Revision{}, false
		}
		return resolve(refs[0])
	}
	type share struct {
		rev    Revision
		weight int
	}
	var shares []share
	total := 0
	for _, s := range t.Split {
		if rev, ok := resolve(IngressRef{Revision: s.Revision, Label: s.Label}); ok && s.Weight > 0 {
			shares = append(shares, share{rev, s.Weight})
			total += s.Weight
		}
	}
	if len(shares) == 0 {
		return Revision{}, false
	}
	scaled := min(max(draw, 0), 99) * total / 100
	cum := 0
	for _, s := range shares {
		cum += s.weight
		if scaled < cum {
			return s.rev, true
		}
	}
	return shares[len(shares)-1].rev, true
}

// Ingresses are an app's ingresses and their log. Every method is atomic
// on its own; a done context is refused as unavailable.
//
//   - PutIngress validates in (Validate: req.invalid.ingress, or
//     conflict.ingress_system for latest) and creates or replaces the
//     ingress (in.App, in.Name) as in.Normalized(), stored as given
//     otherwise (UpdatedBy, UpdatedAt). A put that changes what the
//     ingress says (SameAs) appends one log row (Before: the stored one or
//     nil; By, At: in's UpdatedBy and UpdatedAt); a put of the same thing
//     writes nothing. It does not check that what the target names exists.
//   - GetIngress is not_found.ingress.
//   - ListIngresses is ordered by app then name; an empty app means every
//     app; an app with none is an empty list.
//   - DeleteIngress removes one and reports whether it was set, appending
//     a log row (After nil) when it was. latest is refused
//     (conflict.ingress_system), set or not.
//   - IngressLog is the ingress's log, oldest first (Seq 1, 2, …); it
//     outlives a deletion; an ingress never written has an empty one.
//
// latest is the store's own: every write that mints an app's revision
// (Revisions.CreateRevision, Publishing's three operations) writes
// LatestIngress(app, the revision's CreatedBy, its CreatedAt) in the same
// operation when the app has no latest, with its log row.
type Ingresses interface {
	PutIngress(ctx context.Context, in Ingress) error
	GetIngress(ctx context.Context, app, name string) (Ingress, error)
	ListIngresses(ctx context.Context, app string) ([]Ingress, error)
	DeleteIngress(ctx context.Context, app, name, by string, at time.Time) (bool, error)
	IngressLog(ctx context.Context, app, name string) ([]IngressMove, error)
}

// CheckIngressDelete is DeleteIngress's refusal of latest.
func CheckIngressDelete(app, name string) error {
	if name != IngressLatest {
		return nil
	}
	return domain.Conflict(CodeIngressSystem, fmt.Sprintf("latest is the system's ingress of %q and cannot be deleted; make it private instead", app)).
		WithDetails(domain.FieldDetail("name", "reserved", "latest cannot be deleted")).WithRetryable(false)
}

// IngressWrite is one write of an ingress decided on the stored one: the
// row to store (After; nil deletes) and its log row (Move; the store
// assigns its Seq, one past the ingress's last).
type IngressWrite struct {
	After *Ingress
	Move  IngressMove
}

// PlanIngressPut decides a PutIngress of in over stored (nil: absent):
// nothing when it says the same thing (ok false), else the row and its log
// row. in must be valid.
func PlanIngressPut(stored *Ingress, in Ingress) (IngressWrite, bool) {
	n := in.Normalized()
	if stored != nil && stored.SameAs(n) {
		return IngressWrite{}, false
	}
	var before *Ingress
	if stored != nil {
		b := stored.Normalized()
		before = &b
	}
	after := n
	return IngressWrite{After: &n, Move: IngressMove{App: n.App, Name: n.Name, Before: before, After: &after, By: n.UpdatedBy, At: n.UpdatedAt}}, true
}

// PlanIngressDelete is the write deleting stored, with its log row.
func PlanIngressDelete(stored Ingress, by string, at time.Time) IngressWrite {
	b := stored.Normalized()
	return IngressWrite{Move: IngressMove{App: b.App, Name: b.Name, Before: &b, By: by, At: at}}
}

// LatestIngressWrite is the write of app's latest ingress that minting its
// first revision makes (by and at: the revision's CreatedBy and CreatedAt).
func LatestIngressWrite(app, by string, at time.Time) IngressWrite {
	w, _ := PlanIngressPut(nil, LatestIngress(app, by, at))
	return w
}
