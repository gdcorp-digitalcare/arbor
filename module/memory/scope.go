package memory

import (
	"fmt"
	"regexp"
	"strings"
)

// Across is how far a note reaches: this session, every session of the
// app in the session's partition, or every session of the app.
type Across string

const (
	AcrossSession   Across = "session"
	AcrossPartition Across = "partition"
	AcrossApp       Across = "app"
)

// Among is who of those sessions' actors sees a note: the writer
// (actor), every instance of the writer's definition (definition), the
// writer's spawn group (subtree: its parent and the parent's children; a
// root's group is itself and its own children), every actor (all), or a
// group the declaration names.
type Among string

const (
	AmongActor      Among = "actor"
	AmongDefinition Among = "definition"
	AmongSubtree    Among = "subtree"
	AmongAll        Among = "all"
)

// Group is the declared group this among names, "" for the four fixed
// values.
func (a Among) Group() string {
	switch a {
	case AmongActor, AmongDefinition, AmongSubtree, AmongAll, "":
		return ""
	}
	return string(a)
}

// groupNameRE is a group's name: like a role's.
var groupNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ValidGroupName reports a well-formed group name that is none of the
// fixed among values.
func ValidGroupName(s string) bool {
	if Among(s).Group() == "" {
		return false
	}
	return groupNameRE.MatchString(s)
}

// Scope is a note's two axes. Its string form is "<across>/<among>".
type Scope struct {
	Across Across `json:"across"`
	Among  Among  `json:"among"`
}

// WorkingMemory is an agent's private working memory: this session, this
// actor. Every key the declaration does not name is written here unless
// the writer says otherwise (and the declaration allows it).
var WorkingMemory = Scope{AcrossSession, AmongActor}

// String is "<across>/<among>".
func (s Scope) String() string { return string(s.Across) + "/" + string(s.Among) }

// OrDefault fills an unset axis: across session, among all.
func (s Scope) OrDefault() Scope {
	if s.Across == "" {
		s.Across = AcrossSession
	}
	if s.Among == "" {
		s.Among = AmongAll
	}
	return s
}

// Check reports why a (defaulted) scope is impossible, or nil: across is
// one of three; among is fixed or a well-formed group name; actor and
// subtree name actors of one session, so they cross none.
func (s Scope) Check() error {
	switch s.Across {
	case AcrossSession, AcrossPartition, AcrossApp:
	default:
		return fmt.Errorf("across %q: want session, partition or app", s.Across)
	}
	switch s.Among {
	case AmongAll, AmongDefinition:
	case AmongActor, AmongSubtree:
		if s.Across != AcrossSession {
			return fmt.Errorf("among %q names actors of one session; it crosses no %s", s.Among, s.Across)
		}
	default:
		if !ValidGroupName(string(s.Among)) {
			return fmt.Errorf("among %q: want actor, definition, subtree, all or a group's name", s.Among)
		}
	}
	return nil
}

// ParseScope reads "<across>/<among>", "<across>" (among all) or "" (the
// zero scope: unset). The result is not defaulted.
func ParseScope(s string) (Scope, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Scope{}, nil
	}
	across, among, _ := strings.Cut(s, "/")
	sc := Scope{Across: Across(across), Among: Among(among)}
	if err := sc.OrDefault().Check(); err != nil {
		return Scope{}, err
	}
	return sc, nil
}

// rank orders scopes widest first: across app, partition, session; within,
// all, a group, definition, subtree, actor.
func rank(s Scope) (int, int) {
	a := map[Across]int{AcrossApp: 0, AcrossPartition: 1, AcrossSession: 2}[s.Across]
	switch s.Among {
	case AmongAll:
		return a, 0
	case AmongDefinition:
		return a, 2
	case AmongSubtree:
		return a, 3
	case AmongActor:
		return a, 4
	}
	return a, 1
}

// Wider orders scopes widest first, then by among.
func Wider(x, y Scope) bool {
	xa, xb := rank(x)
	ya, yb := rank(y)
	if xa != ya {
		return xa < ya
	}
	if xb != yb {
		return xb < yb
	}
	return x.Among < y.Among
}

// Audience is who sees a note of scope s, in words for a model.
func Audience(s Scope) string {
	where := map[Across]string{AcrossSession: "this session", AcrossPartition: "every session of this partition", AcrossApp: "every session of this app"}[s.Across]
	switch s.Among {
	case AmongActor:
		return "only you"
	case AmongSubtree:
		return "your parent and siblings"
	case AmongDefinition:
		return "every instance of your definition in " + where
	case AmongAll:
		if s.Across == AcrossSession {
			return "every agent of this session"
		}
		return where
	}
	return "the " + string(s.Among) + " agents of " + where
}
