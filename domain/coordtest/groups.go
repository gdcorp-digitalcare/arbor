package coordtest

import (
	"maps"
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// A Group is one interface's contract scenarios, keyed by scenario name and
// run on a value of S: the interface under test, and what its scenarios
// set up and observe with. A kernel scenario reaches its subject through
// the kernel's other interfaces (a session is created, an actor claimed, a
// step committed, its effect read), so the kernel's groups take more than
// their own interface; the catalog's and the directory's take only theirs.
type Group[S any] struct {
	Interface string
	Scenarios map[string]func(*testing.T, S)
}

// Run runs every scenario of the group on a fresh value from f, each as the
// subtest <interface>/<scenario>.
func (g Group[S]) Run(t *testing.T, f func(*testing.T) S) {
	t.Helper()
	g.RunSkipping(t, f, nil)
}

// RunSkipping is Run but for the scenarios in skip, each by its subtest name
// (<interface>/<scenario>) with the reason the store's own tests give for
// running it elsewhere: the subtest is skipped with that reason. A name no
// scenario has fails, so a renamed scenario cannot be skipped by a stale
// entry.
func (g Group[S]) RunSkipping(t *testing.T, f func(*testing.T) S, skip map[string]string) {
	t.Helper()
	for name := range skip {
		if iface, scenario, ok := strings.Cut(name, "/"); ok && iface == g.Interface {
			if _, ok := g.Scenarios[scenario]; !ok {
				t.Fatalf("coordtest: no scenario %q to skip", name)
			}
		}
	}
	for name, fn := range g.Scenarios {
		full := g.Interface + "/" + name
		t.Run(full, func(t *testing.T) {
			if reason, ok := skip[full]; ok {
				t.Skip(reason)
			}
			fn(t, f(t))
		})
	}
}

// SessionsStore is what the Sessions group runs on: the kernel's eight. A
// session scenario creates its forest (Sessions), runs turns in it (Actors,
// Inbox, Claims, Steps), and reads what a fork copied (Bindings, Ledger)
// or who took part (Participants).
type SessionsStore interface {
	domain.Sessions
	domain.Actors
	domain.Participants
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// ActorsStore is what the Actors group runs on: Actors, and the session,
// the turns (Inbox, Claims, Steps), the bindings a row opened on demand
// carries (Bindings) and the ledger facts (Ledger) its scenarios set up and
// observe with.
type ActorsStore interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// ParticipantsStore is what the Participants group runs on: Participants,
// the session they join (Sessions), and their facts on the ledger (Ledger).
type ParticipantsStore interface {
	domain.Sessions
	domain.Participants
	domain.Ledger
}

// InboxStore is what the Inbox group runs on: Inbox, and the session and
// turns (Actors, Claims, Steps) that fill and drain it, and the ledger
// (Ledger) a refused insert leaves untouched.
type InboxStore interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Claims
	domain.Steps
	domain.Ledger
	domain.Bindings // a fork copies the bindings the Inbox group's fork case reads past
}

// BindingsStore is what the Bindings group runs on: the kernel's eight. A
// binding delivers what a commit, a close or a participant writes, and
// most of its scenarios observe it in the target's inbox, not through
// Bindings itself.
type BindingsStore interface {
	domain.Sessions
	domain.Actors
	domain.Participants
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// ClaimsStore is what the Claims group runs on: Claims, and the session,
// actors, inbox and commits a claim wins, renews and resumes, and the
// ledger it reads the turn it resumes from.
type ClaimsStore interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Claims
	domain.Steps
	domain.Ledger
}

// StepsStore is what the Steps group runs on: Steps, and the claim that
// fences a commit (Claims), the rows it changes (Sessions, Actors, Inbox),
// and the entries it writes (Bindings, Ledger).
type StepsStore interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// LedgerStore is what the Ledger group runs on: Ledger, and the sessions,
// turns and forks (Bindings) whose entries it reads.
type LedgerStore interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// turner is what a fixture that runs a turn uses: a session, its actors,
// an inbox, a claim and a commit.
type turner interface {
	domain.Sessions
	domain.Actors
	domain.Inbox
	domain.Claims
	domain.Steps
}

// forker is what the fork fixture uses: a turner, and the bindings and
// ledger a fork copies.
type forker interface {
	turner
	domain.Bindings
	domain.Ledger
}

// merge is the union of scenario maps; a name in two of them is a bug in
// the suite.
func merge[S any](ms ...map[string]func(*testing.T, S)) map[string]func(*testing.T, S) {
	out := map[string]func(*testing.T, S){}
	for _, m := range ms {
		for k := range m {
			if _, dup := out[k]; dup {
				panic("coordtest: scenario " + k + " is in two maps")
			}
		}
		maps.Copy(out, m)
	}
	return out
}
