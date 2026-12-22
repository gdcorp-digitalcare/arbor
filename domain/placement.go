package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Placement (docs/2026-11-07-design-placement.md): the key that places a session and
// every row the kernel and the modules write for it. The placer chooses it
// from the app and the partition before the session's id is minted; the id
// carries it as a prefix (SessionID), so a request that names only a
// session routes with no lookup, and a store derives every row's
// placement from the session id the row names (PlacementOf). A partition's
// sessions share one placement, which keeps admission, the successor and
// partition memory inside one database.

// PlacementPattern is a placement's shape: lower-case, so the first dot of
// a session id splits it.
const PlacementPattern = `^[a-z0-9][a-z0-9_-]{0,63}$`

var placementRE = regexp.MustCompile(PlacementPattern)

// ValidPlacement reports whether p is a well-formed placement ("" is the
// default placement, and is not one).
func ValidPlacement(p string) bool { return placementRE.MatchString(p) }

// Placer is the deployment's placement function (arbor.WithPlacer), fixed
// from boot on: a pure function of the app and the partition ("" for
// none), never of the session (it does not exist yet; its id is minted
// from the answer) nor of the caller (a schedule's firing and a customer's
// post into one partition land in one place). Its answer is a placement
// (PlacementPattern) or "", the default placement.
type Placer func(app, partition string) string

// PlaceByApp is the default placer: the placement is the app's name, so
// every app is a tenant from the start and the key is readable. A name
// outside the pattern is folded into it: lower-cased, every other
// character a '-', a leading '-' or '_' dropped, cut to 64; a name with
// nothing left is the default placement "". Two names that fold alike
// share a placement, which costs nothing but their sharing a handle.
func PlaceByApp(app, _ string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(app) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	p := strings.TrimLeft(b.String(), "-_")
	if len(p) > 64 {
		p = p[:64]
	}
	return p
}

// PlacedID is an id placed at placement: "<placement>.<raw>", or raw
// alone for the default placement "". Every id the kernel mints for a
// session carries the session's placement this way: the session's own (the
// placer's answer), its actors' and its bindings' (PlacementOf of the
// session id), so every store method's arguments name a placement. A
// placement outside the pattern is the placer's bug (internal); raw must
// not be empty.
func PlacedID(placement, raw string) (string, error) {
	if raw == "" {
		return "", Internal("placed id", fmt.Errorf("an empty id"))
	}
	if placement == "" {
		return raw, nil
	}
	if !ValidPlacement(placement) {
		return "", Internal("placed id", fmt.Errorf("placement %q is not %s", placement, PlacementPattern))
	}
	return placement + "." + raw, nil
}

// PlacedIDs is ids minting every id at the placement of sessionID (an
// actor's, a binding's): the session's placement is already valid, so a
// minted id is "<placement>.<raw>" (raw alone for the default).
func PlacedIDs(ids IDGen, sessionID string) IDGen {
	return placedIDs{ids: ids, placement: PlacementOf(sessionID)}
}

type placedIDs struct {
	ids       IDGen
	placement string
}

func (p placedIDs) NewID() string {
	raw := p.ids.NewID()
	if p.placement == "" {
		return raw
	}
	return p.placement + "." + raw
}

// PlacementOf is the placement an id carries (a session's, an actor's, a
// binding's): the part before its
// first dot when that part is a placement, "" (the default placement)
// otherwise, an id with no dot among them. The stores derive the placement
// column of every row that names a session by the same rule
// (store/sqlite, store/postgres).
func PlacementOf(sessionID string) string {
	p, _, ok := strings.Cut(sessionID, ".")
	if !ok || !ValidPlacement(p) {
		return ""
	}
	return p
}

// Place is the placer's answer for (app, partition); a nil placer is the
// default, PlaceByApp.
func (p Placer) Place(app, partition string) string {
	if p == nil {
		return PlaceByApp(app, partition)
	}
	return p(app, partition)
}

// PlacedWith refuses a session id placed elsewhere than the session it
// must sit beside (req.invalid on field): a fork beside its origin
// (ForkCmd.NewID, From), a successor beside its predecessor (Session.ID,
// Predecessor). Both are written in one transaction with the other
// session's rows, so a store that routes by placement must find both in
// one handle. Every store checks it before it writes.
func PlacedWith(id, beside, field string) error {
	if PlacementOf(id) == PlacementOf(beside) {
		return nil
	}
	return Invalid("misplaced session", FieldDetail(field, "placement",
		fmt.Sprintf("%q is placed at %q, and must be placed with %q (%q)", id, PlacementOf(id), beside, PlacementOf(beside))))
}

// PlacedIn refuses an actor or a binding of session sessionID whose id is
// placed apart from it (req.invalid on its id): every row of a session
// sits in its session's placement, and a store that routes by placement
// reads the placement from the id it is handed. Every store checks what it
// is asked to write: a create's roots and bindings, an instance's, a
// commit's spawns and subscriptions, a fork's and an import's new ids.
func PlacedIn(sessionID string, agents []string, bindings []string) error {
	want := PlacementOf(sessionID)
	var details []Detail
	for _, id := range agents {
		if PlacementOf(id) != want {
			details = append(details, FieldDetail("agent", "placement", fmt.Sprintf("actor %q is placed at %q, and its session %q at %q", id, PlacementOf(id), sessionID, want)))
		}
	}
	for _, id := range bindings {
		if PlacementOf(id) != want {
			details = append(details, FieldDetail("binding", "placement", fmt.Sprintf("binding %q is placed at %q, and its session %q at %q", id, PlacementOf(id), sessionID, want)))
		}
	}
	if len(details) > 0 {
		return Invalid("misplaced rows", details...)
	}
	return nil
}

// RowsPlaced is PlacedIn of what a write names: the session (or, for a
// commit, the committing actor, which carries its session's placement),
// the actors and the bindings it writes.
func RowsPlaced(of string, agents []Agent, bindings []Binding) error {
	a := make([]string, 0, len(agents))
	for _, x := range agents {
		a = append(a, x.ID)
	}
	b := make([]string, 0, len(bindings))
	for _, x := range bindings {
		b = append(b, x.ID)
	}
	return PlacedIn(of, a, b)
}

// CommitPlaced is RowsPlaced of a commit: its spawns, their bindings and
// its subscriptions, beside the committing actor.
func CommitPlaced(c StepCommit) error {
	var agents []Agent
	var bindings []Binding
	for _, s := range c.Out.Send {
		if s.Spawn != nil {
			agents = append(agents, s.Spawn.Agent)
			bindings = append(bindings, s.Spawn.Bindings...)
		}
	}
	return RowsPlaced(c.AgentID, agents, append(bindings, c.Out.Subscribe...))
}

// RenamesPlaced is PlacedIn of a fork's or an import's new ids: every new
// actor and binding id placed with the new session.
func RenamesPlaced(newID string, agentIDs, bindingIDs map[string]string) error {
	a := make([]string, 0, len(agentIDs))
	for _, id := range agentIDs {
		a = append(a, id)
	}
	b := make([]string, 0, len(bindingIDs))
	for _, id := range bindingIDs {
		b = append(b, id)
	}
	sort.Strings(a)
	sort.Strings(b)
	return PlacedIn(newID, a, b)
}
