package domain_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The caller's rules (domain/caller.go; docs/2026-10-04-design-access.md §2, §4, §5
// "4a built"), as properties over random sessions, identities and grants.
// A caller is resolved the way the edge resolves a session route's
// (usecase.Callers.Session → domain.SessionCaller): a participant when its
// subject is a present participant of the session, with the grants the
// session pinned for its role (params.may).
//
// The rules, as the code documents them:
//
//   - Kind (KindOf): an anonymous identity (audience anonymous or none) is
//     never an operator or a service whatever its scopes; otherwise the
//     service audience is a service, sessions:read_all an operator; anyone
//     else a participant when present, else an outsider.
//   - May(a), the coarse question: an operator or a service always. Anyone
//     else: a module action (not one of the five session actions) only
//     when the caller is a present participant whose role's grants allow it
//     (GrantsAllow: the action, its module's wildcard, the plain action of
//     a narrowed one, or any narrowing of a plain one); a session action
//     only as Holds gives it: a participant reads, and a session grant
//     naming the action matches the caller (a role grant by the
//     participant's role; a subject or audience grant by the identity, one
//     scoped to an instanced definition only for a participant). Nothing
//     else is ever granted.
//   - ReadsLedger: operators and services, and a present participant whose
//     role's grants allow ledger.read; nobody else.
//   - Admits (the outbox floor): no listener sees an entry for none; an
//     operator or a service sees every other; anyone else an entry for all,
//     for its own participant id or for its own role, and nothing addressed
//     to another participant: not even a role granted ledger.read.
//   - ReadFilter: a ledger reader reads whole; anyone else reaches an
//     instanced root (and its subtree) only when it may post to or tail
//     it (Reaches), which a definition-scoped grant gives only for the
//     participant's own instance.
//   - MayAnswer: an approval or a client call by its addressee (or by anyone
//     when it names none), and an operator or a service; an external call
//     only by an operator or a service.

var (
	propRoles    = []string{"player", "gm", "scribe"}
	propSubjects = []string{"ana", "bo", "cy", "dee"}
	propGrants   = []string{
		"notes.read", "notes.write", "notes.*", "notes.write:sheet", "artifacts.read", "artifacts.read:sheet",
		"memory.*", "ledger.read", "ledger.*", "ledger.read:sheet", "ledger.write",
	}
	propModuleActions = []string{
		"notes.read", "notes.write", "notes.write:sheet", "notes.write:map", "artifacts.read", "artifacts.read:sheet",
		"artifacts.read:map", "artifacts.write", "memory.read", "dice.roll", "ledger.read", "ledger.write",
	}
	propSessionActions = []domain.Action{domain.ActionRead, domain.ActionPost, domain.ActionTail, domain.ActionTerminate, domain.ActionGrant}
)

type callerWorld struct {
	session domain.Session
	may     map[string][]string
	agents  []domain.Agent
	id      domain.Identity
}

func genIdentity(r *rand.Rand) domain.Identity {
	id := domain.Identity{
		Subject:  pick(r, append([]string{"zed", "creator", ""}, propSubjects...)),
		Audience: pick(r, []domain.Audience{"player", "customer", "staff", "employee", domain.AudienceService, domain.AudienceAnonymous, ""}),
	}
	for _, s := range []string{domain.ScopeSessionsReadAll, domain.ScopeSessionsRead, domain.ScopeAdminWrite, domain.ScopeAdminRead} {
		if r.IntN(4) == 0 {
			id.Scopes = append(id.Scopes, s)
		}
	}
	return id
}

func genWorld(r *rand.Rand) callerWorld {
	w := callerWorld{may: map[string][]string{}}
	for _, role := range propRoles {
		if r.IntN(3) == 0 {
			continue
		}
		for range r.IntN(4) {
			w.may[role] = append(w.may[role], pick(r, propGrants))
		}
	}
	params, _ := json.Marshal(map[string]any{"may": w.may})
	s := domain.Session{ID: "s1", EntryAgent: "front", Definition: domain.Definition{App: "tale", Params: params}}
	left := time.Unix(100, 0)
	subjects := slices.Clone(propSubjects)
	r.Shuffle(len(subjects), func(i, j int) { subjects[i], subjects[j] = subjects[j], subjects[i] })
	for i := range r.IntN(len(subjects) + 1) {
		p := domain.Participant{ID: fmt.Sprintf("p%d", i+1), Role: pick(r, propRoles), Subject: subjects[i], Audience: "player"}
		if r.IntN(4) == 0 {
			p.LeftAt = &left
		}
		s.Participants = append(s.Participants, p)
	}

	// the forest: the entry root, instanced desks keyed by participant and
	// tables keyed by role, each with a child; the front is exposed, the
	// desks are (they carry the http module the open stamps) and a table
	// now and then is internal
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	w.agents = []domain.Agent{{ID: "front", DefinitionURN: "tale:front:1", Path: "/front", Modules: exposed}}
	for i := range 1 + r.IntN(4) {
		key := fmt.Sprintf("p%d", 1+r.IntN(5))
		desk := domain.Agent{ID: fmt.Sprintf("d%d", i), DefinitionURN: "tale:desk:1", InstanceKey: key, Path: fmt.Sprintf("/d%d", i), Modules: exposed}
		w.agents = append(w.agents, desk,
			domain.Agent{ID: fmt.Sprintf("d%dc", i), ParentID: desk.ID, DefinitionURN: "tale:clerk:1", Path: desk.Path + fmt.Sprintf("/d%dc", i)})
	}
	for i := range r.IntN(3) {
		table := domain.Agent{ID: fmt.Sprintf("t%d", i), DefinitionURN: "tale:table:1", InstanceKey: pick(r, propRoles), Path: fmt.Sprintf("/t%d", i)}
		if r.IntN(3) > 0 {
			table.Modules = exposed
		}
		w.agents = append(w.agents, table)
	}

	for range r.IntN(6) {
		g := domain.Grant{}
		switch r.IntN(3) {
		case 0:
			g.Principal = domain.Principal{Kind: domain.PrincipalRole, Value: pick(r, propRoles)}
		case 1:
			g.Principal = domain.Principal{Kind: domain.PrincipalSubject, Value: pick(r, append([]string{"creator", "zed"}, propSubjects...))}
		default:
			g.Principal = domain.Principal{Kind: domain.PrincipalAudience, Value: pick(r, []string{"player", "customer", "staff"})}
		}
		for _, a := range propSessionActions {
			if r.IntN(3) == 0 {
				g.Actions = append(g.Actions, a)
			}
		}
		switch r.IntN(4) {
		case 0: // session-wide
		case 1:
			g.AgentID = pick(r, w.agents).ID
		case 2:
			g.Definition, g.Instance = "desk", domain.InstanceParticipant
		default:
			g.Definition, g.Instance = "table", domain.InstanceRole
		}
		s.Grants = append(s.Grants, g)
	}
	w.session = s
	w.id = genIdentity(r)
	return w
}

// oracle: the rules above, written from the documentation.

func oracleKind(id domain.Identity, present bool) domain.CallerKind {
	anonymous := id.Audience == domain.AudienceAnonymous || id.Audience == ""
	switch {
	case !anonymous && id.Audience == domain.AudienceService:
		return domain.CallerService
	case !anonymous && slices.Contains(id.Scopes, domain.ScopeSessionsReadAll):
		return domain.CallerOperator
	case present:
		return domain.CallerParticipant
	}
	return domain.CallerOutsider
}

// oracleAllows is GrantsAllow from its documentation.
func oracleAllows(grants []string, action string) bool {
	plain, item, narrowed := strings.Cut(action, ":")
	mod, _, _ := strings.Cut(action, ".")
	for _, g := range grants {
		gmod, _, _ := strings.Cut(g, ".")
		switch {
		case g == action:
			return true
		case strings.HasSuffix(g, ".*") && gmod == mod:
			return true
		case narrowed && item != "" && g == plain:
			return true
		case !narrowed && strings.HasPrefix(g, action+":"):
			return true
		}
	}
	return false
}

func identityMatches(p domain.Principal, id domain.Identity) bool {
	switch p.Kind {
	case domain.PrincipalSubject:
		return id.Subject == p.Value
	case domain.PrincipalAudience:
		return string(id.Audience) == p.Value
	}
	return false
}

// oracleCovers is a grant on one agent (the zero agent: the session).
func oracleCovers(g domain.Grant, action domain.Action, agent domain.Agent, p *domain.Participant) bool {
	switch {
	case g.Definition != "":
		if agent.ID == "" || agent.InstanceKey == "" || agent.Template() != g.Definition || p == nil {
			return false
		}
		switch g.Instance {
		case domain.InstanceParticipant:
			if agent.InstanceKey != p.ID {
				return false
			}
		case domain.InstanceRole:
			if agent.InstanceKey != p.Role {
				return false
			}
		}
	case g.AgentID != "" && g.AgentID != agent.ID:
		return false
	}
	return slices.Contains(g.Actions, action)
}

func oracleReaches(w callerWorld, kind domain.CallerKind, p *domain.Participant, action domain.Action, agent domain.Agent) bool {
	if kind == domain.CallerService || (kind == domain.CallerOperator && action == domain.ActionRead) {
		return true
	}
	if p != nil && action == domain.ActionRead {
		return true
	}
	for _, g := range w.session.Grants {
		if g.Principal.Kind == domain.PrincipalRole {
			if p != nil && g.Principal.Value == p.Role && oracleCovers(g, action, agent, p) {
				return true
			}
			continue
		}
		if identityMatches(g.Principal, w.id) && oracleCovers(g, action, agent, p) {
			return true
		}
	}
	return false
}

func oracleMay(w callerWorld, kind domain.CallerKind, p *domain.Participant, grants []string, action domain.Action) bool {
	if kind == domain.CallerOperator || kind == domain.CallerService {
		return true
	}
	if !slices.Contains(propSessionActions, action) {
		return p != nil && oracleAllows(grants, string(action))
	}
	if p != nil && action == domain.ActionRead {
		return true
	}
	for _, g := range w.session.Grants {
		if !slices.Contains(g.Actions, action) {
			continue
		}
		if g.Principal.Kind == domain.PrincipalRole {
			if p != nil && g.Principal.Value == p.Role {
				return true
			}
			continue
		}
		if identityMatches(g.Principal, w.id) && (g.Definition == "" || p != nil) {
			return true
		}
	}
	return false
}

// grantedByName reports whether any session grant could give the caller
// anything at all: a role grant for its role, or a grant naming its
// identity.
func grantedByName(w callerWorld, p *domain.Participant) bool {
	for _, g := range w.session.Grants {
		if g.Principal.Kind == domain.PrincipalRole {
			if p != nil && g.Principal.Value == p.Role && len(g.Actions) > 0 {
				return true
			}
			continue
		}
		if identityMatches(g.Principal, w.id) && len(g.Actions) > 0 {
			return true
		}
	}
	return false
}

func dumpWorld(w callerWorld) string {
	s, _ := json.Marshal(struct {
		Identity     domain.Identity
		May          map[string][]string
		Participants []domain.Participant
		Grants       []domain.Grant
		Agents       []string
	}{w.id, w.may, w.session.Participants, w.session.Grants, func() []string {
		var out []string
		for _, a := range w.agents {
			out = append(out, a.Path+"="+a.InstanceKey)
		}
		return out
	}()})
	return string(s)
}

func TestPropTheCallersRules(t *testing.T) {
	seed, n := propSeed(t, 0x63616c6c6572), propN(t, 1500)
	var outsiders, ledgerReaders, hiddenOwn int
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		w := genWorld(r)
		c := domain.SessionCaller(w.id, w.session)
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d case %d: %s\n  world: %s", seed, i, fmt.Sprintf(format, args...), dumpWorld(w))
		}

		// resolution: the participant is the present one with the subject
		var p *domain.Participant
		for _, q := range w.session.Participants {
			if q.LeftAt == nil && q.Subject == w.id.Subject && w.id.Subject != "" {
				q := q
				p = &q
				break
			}
		}
		if (c.Participant == nil) != (p == nil) || (p != nil && !reflect.DeepEqual(*c.Participant, *p)) {
			fail("resolved participant %+v, want %+v", c.Participant, p)
		}
		var grants []string
		if p != nil {
			grants = w.may[p.Role]
		}
		kind := oracleKind(w.id, p != nil)
		if c.Kind != kind || domain.KindOf(w.id, p != nil) != kind {
			fail("kind %q, want %q", c.Kind, kind)
		}
		privileged := kind == domain.CallerOperator || kind == domain.CallerService
		if c.Privileged() != privileged {
			fail("privileged %v, want %v", c.Privileged(), privileged)
		}

		// May: never beyond the declared grants, unless privileged
		for _, a := range propModuleActions {
			if got, want := c.May(domain.Action(a)), oracleMay(w, kind, p, grants, domain.Action(a)); got != want {
				fail("May(%s) = %v, want %v (grants %v)", a, got, want, grants)
			}
		}
		for _, a := range propSessionActions {
			if got, want := c.May(a), oracleMay(w, kind, p, grants, a); got != want {
				fail("May(%s) = %v, want %v", a, got, want)
			}
		}

		// ReadsLedger iff privileged or a participant granted ledger.read
		readsLedger := privileged || (p != nil && oracleAllows(grants, string(domain.ActionLedgerRead)))
		if c.ReadsLedger() != readsLedger {
			fail("ReadsLedger = %v, want %v", c.ReadsLedger(), readsLedger)
		}
		if readsLedger && !privileged {
			ledgerReaders++
		}

		// an outsider: no module action, no ledger, and with no grant that
		// names it, nothing at all
		if kind == domain.CallerOutsider {
			outsiders++
			if c.ReadsLedger() {
				fail("an outsider reads the ledger")
			}
			for _, a := range propModuleActions {
				if c.May(domain.Action(a)) {
					fail("an outsider may %s", a)
				}
			}
			if !grantedByName(w, nil) {
				for _, a := range propSessionActions {
					if c.May(a) || c.MayOnSession(a) {
						fail("an outsider no grant names may %s", a)
					}
					for _, ag := range w.agents {
						if c.Reaches(a, ag) {
							fail("an outsider no grant names reaches %s with %s", ag.ID, a)
						}
					}
				}
			}
		}

		// Reaches, on the session and on every agent
		for _, a := range propSessionActions {
			for _, ag := range append([]domain.Agent{{}}, w.agents...) {
				if got, want := c.Reaches(a, ag), oracleReaches(w, kind, p, a, ag); got != want {
					fail("Reaches(%s, %q) = %v, want %v", a, ag.ID, got, want)
				}
			}
		}

		// Admits: never another participant's whisper
		for _, f := range []domain.EntryFor{domain.ForAll, domain.ForNone, domain.ForParticipant("p1"), domain.ForParticipant("p2"),
			domain.ForParticipant("p3"), domain.ForRole("player"), domain.ForRole("gm"), domain.ForRole("scribe")} {
			got := c.Admits(f)
			var want bool
			switch {
			case f == domain.ForNone:
				want = false
			case f == domain.ForAll || privileged:
				want = true
			case p == nil:
				want = false
			default:
				want = f == domain.ForParticipant(p.ID) || f == domain.ForRole(p.Role)
			}
			if got != want {
				fail("Admits(%q) = %v, want %v", f, got, want)
			}
			if got && !privileged && f != domain.ForAll && (p == nil || (f != domain.ForParticipant(p.ID) && f != domain.ForRole(p.Role))) {
				fail("a non-operator is admitted to %q, addressed to someone else", f)
			}
		}

		// ReadFilter
		rf := c.ReadFilter(w.agents)
		if rf.Whole() != readsLedger {
			fail("ReadFilter whole = %v, want %v", rf.Whole(), readsLedger)
		}
		hidden := map[string]bool{}
		for _, ag := range w.agents {
			// a root, an instance or a singleton, whose gate does not admit
			// the caller (post or tail on it) is not read (this held for an
			// instanced root alone before the read followed the gate)
			if ag.ParentID == "" && !readsLedger &&
				!oracleReaches(w, kind, p, domain.ActionPost, ag) && !oracleReaches(w, kind, p, domain.ActionTail, ag) {
				hidden[ag.ID] = true
			}
			if ag.ParentID == "" && !readsLedger && !domain.IsExposed(ag) {
				hidden[ag.ID] = true // an internal root is not the outside's to see
			}
		}
		for _, ag := range w.agents {
			want := !hidden[ag.ID] && !hidden[ag.ParentID]
			if rf.Reaches(ag.ID) != want {
				fail("ReadFilter reaches %s = %v, want %v", ag.ID, rf.Reaches(ag.ID), want)
			}
			// another participant's desk: never through its definition's
			// grant; only a grant that names the row, or the session as a
			// whole, opens it
			if !readsLedger && ag.Template() == "desk" && rf.Reaches(ag.ID) && (p == nil || ag.InstanceKey != p.ID) {
				opened := false
				for _, g := range w.session.Grants {
					if g.Definition != "" || (g.AgentID != "" && g.AgentID != ag.ID) {
						continue
					}
					if !slices.Contains(g.Actions, domain.ActionPost) && !slices.Contains(g.Actions, domain.ActionTail) {
						continue
					}
					if (g.Principal.Kind == domain.PrincipalRole && p != nil && g.Principal.Value == p.Role) || identityMatches(g.Principal, w.id) {
						opened = true
					}
				}
				if !opened && kind != domain.CallerService {
					fail("reads %s, the desk of %s, with no grant naming it", ag.ID, ag.InstanceKey)
				}
			}
			if p != nil && ag.Template() == "desk" && ag.InstanceKey == p.ID && !rf.Reaches(ag.ID) {
				hiddenOwn++ // its own desk with no grant for it: hidden, which is fine
			}
		}
		for _, ag := range rf.Forest(w.agents) {
			if !rf.Reaches(ag.ID) {
				fail("Forest returned %s, which the filter does not reach", ag.ID)
			}
			if !readsLedger && (ag.Meter != nil || ag.Subtree != nil || ag.Caps != nil) {
				fail("Forest gave a participant %s's meter or caps", ag.ID)
			}
		}
		if seen := rf.Session(w.session); !readsLedger && (seen.Params != nil || seen.Grants != nil || seen.Meter != nil || seen.Caps != nil) {
			fail("a participant reads the session's definition, grants or spend")
		}

		// MayAnswer, and what the filter shows of a call
		for _, reason := range []domain.HoldReason{domain.HoldApproval, domain.HoldClient, domain.HoldExternal} {
			for _, to := range []*domain.CallAddressee{nil, {Participant: "p1"}, {Participant: "p2"}, {Role: "gm"}, {Role: "player"}, {Operators: true}} {
				hc := domain.HeldCall{CallID: "c", Tool: "roll", Reason: reason, To: to, Arguments: json.RawMessage(`{"secret":"x"}`), Correlation: "job"}
				addressed := to != nil && p != nil && ((to.Participant != "" && to.Participant == p.ID) || (to.Role != "" && to.Role == p.Role))
				want := privileged
				if reason != domain.HoldExternal {
					want = want || to == nil || addressed
				}
				if got := c.MayAnswer(hc); got != want {
					fail("MayAnswer(%s to %+v) = %v, want %v", reason, to, got, want)
				}
				ag := domain.Agent{ID: "front", State: domain.WithHeld(json.RawMessage(`{}`), &domain.HoldState{Calls: []domain.HeldCall{hc}})}
				seen := rf.Agent(ag)
				hs, _ := domain.HeldOf(seen.State)
				if len(hs.Calls) != 1 {
					fail("the filter lost the waiting call")
				}
				if !want && !readsLedger && (hs.Calls[0].Arguments != nil || hs.Calls[0].Correlation != "") {
					fail("a caller who may not answer %s to %+v reads its arguments", reason, to)
				}
			}
		}
	}
	t.Logf("seed %d: %d callers; %d outsiders, %d participants reading the ledger by grant, %d participants without a grant on their own desk",
		seed, n, outsiders, ledgerReaders, hiddenOwn)
	if outsiders == 0 || ledgerReaders == 0 {
		t.Fatalf("the generator never made an outsider or a ledger-reading participant")
	}
}

// ledger.read takes no narrowing (there is no module to check an item), and
// GrantsAllow would let a narrowed grant open the whole ledger: publish
// refuses one, naming the role and the grant.
func TestPropANarrowedLedgerGrantIsRefusedAtPublish(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{
		"app": "abc", "roots": ["r"], "session": {"roles": {"player": {"max": 1, "principal": true, "may": ["ledger.read:sheet"]}}, "exposed": ["r"]}, "agents": {"r": {"modules": {}}}
	}`))
	if err == nil {
		t.Fatal("a narrowed ledger grant was accepted")
	}
	if !domain.HasCode(err, "req.invalid") {
		t.Fatalf("code: %v", err)
	}
	ds := domain.As(err).Details
	if len(ds) != 1 {
		t.Fatalf("details: %+v", ds)
	}
	if ds[0].Field != "session.roles.player.may[0]" {
		t.Fatalf("field %q", ds[0].Field)
	}
	if !strings.Contains(ds[0].Message, "ledger.read:sheet") || !strings.Contains(ds[0].Message, "player") {
		t.Fatalf("message %q", ds[0].Message)
	}
}
