package usecase

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The state print of a view's cursor (docs/2026-11-13-design-activity-assembler.md §8,
// decision 9): newer.state says what the view was overlaid with beside the
// ledger, so a forward read that names it learns whether a read-time
// overlay moved with no ledger row (a lease that lapsed, a held call, a
// park, a pending retry, a grade). It is opaque to the page: two halves,
// the book's print (bookPrint, the assembly's inputs beside the rows; its
// first 16 hex) and the grades' (their count and newest time; 8 hex), so
// the node tells which half moved and resends only what that half touches.

const (
	stateOverlayLen = 16
	stateGradesLen  = 8
)

// viewState is the cursor's print of a view served from a book of print
// (bookPrint's digest) with grades.
func viewState(print string, grades []LedgerGrade) string {
	if len(print) > stateOverlayLen {
		print = print[:stateOverlayLen]
	}
	return print + gradesPrint(grades)
}

// gradesPrint is the grades' half: the last link of their chain
// (gradesChain).
func gradesPrint(grades []LedgerGrade) string {
	chain := gradesChain(grades)
	return chain[len(chain)-1]
}

// gradesChain is the grades' prints link by link: the grades in the order
// they were made (At, then ID), each link a digest of the one before and
// the grade whole (its JSON, but the steps a page reads it at), the first (no grade) the digest of a count
// of 0 and the zero time. A print a page sent that is one of these links
// says the grades since are only added ones (gradesOnlyAdded); a grade
// removed (the quality module's DeleteEval takes an eval's grades with it)
// or replaced (PutGrade on its key) leaves the page's print on no link.
func gradesChain(grades []LedgerGrade) []string {
	sorted := append([]LedgerGrade(nil), grades...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].At.Equal(sorted[j].At) {
			return sorted[i].At.Before(sorted[j].At)
		}
		return sorted[i].ID < sorted[j].ID
	})
	sum := sha256.Sum256([]byte("0 " + time.Time{}.UTC().Format(time.RFC3339Nano)))
	out := make([]string, 0, len(sorted)+1)
	out = append(out, hex.EncodeToString(sum[:])[:stateGradesLen])
	for _, g := range sorted {
		g.FromStep, g.ToStep = 0, 0 // a page's, not the grade's
		raw, _ := json.Marshal(g)
		sum = sha256.Sum256(append(append(sum[:0:0], sum[:]...), raw...))
		out = append(out, hex.EncodeToString(sum[:])[:stateGradesLen])
	}
	return out
}

// gradesOnlyAdded says the grades' half a page sent (the grades as its
// page holds them) is a link of the chain of grades now: every grade it
// was served is still there as it was, and the rest were added since.
func gradesOnlyAdded(sent string, grades []LedgerGrade) bool {
	if len(sent) != stateOverlayLen+stateGradesLen {
		return false
	}
	half := sent[stateOverlayLen:]
	for _, link := range gradesChain(grades) {
		if link == half {
			return true
		}
	}
	return false
}

// stateMoved is what moved between the print a caller sent and the one
// the read serves: the overlay (the book's half) and the grades. A print
// that is absent or not one the node made moved both: a caller that holds
// no print cannot know its overlay is current, so it is sent what the
// overlay touches.
//
// removed says the grades moved by more than additions (a grade removed or
// replaced: gradesOnlyAdded false), so the page may hold a judged act in
// an activity that has none now: every activity is sent again.
type stateMoved struct{ overlay, grades, removed bool }

func movedSince(sent, now string) stateMoved {
	if len(sent) != stateOverlayLen+stateGradesLen || len(now) != len(sent) {
		return stateMoved{overlay: true, grades: true}
	}
	return stateMoved{overlay: sent[:stateOverlayLen] != now[:stateOverlayLen], grades: sent[stateOverlayLen:] != now[stateOverlayLen:]}
}

// movedFor is what moved for view/activity's forward read from the print
// sent, served now with grades: movedSince's, and removed when the grades
// moved by more than additions.
func movedFor(sent, now string, grades []LedgerGrade) stateMoved {
	m := movedSince(sent, now)
	m.removed = m.grades && sent != "" && !gradesOnlyAdded(sent, grades)
	return m
}

// viewCursor checks a view's state and at_least against its cursor: state
// goes with after alone (it names the overlay a forward read's page holds);
// at_least is a ledger position.
func viewCursor(after *int64, state string, atLeast *int64) error {
	if state != "" && after == nil {
		return domain.Invalid("state is the print of a forward read's cursor: send it with after", domain.FieldDetail("state", "requires", "after"))
	}
	if atLeast != nil && *atLeast < 0 {
		return domain.Invalid("at_least is a ledger position", domain.FieldDetail("at_least", "range", "0.."))
	}
	return nil
}

// seenTo is the head a view's cursor names: the last row in hand, but
// never past the session's head as its read saw it (GetSessionResult.Head,
// the snapshot the actors' state is as of). The ledger is read after the
// session, so its rows may run past that head, and a row there may already
// have moved what the state read before it does not show (a held call's
// result while the state still holds it); a cursor at the state's head
// sends those rows again at the next read, with the state they belong to.
func (r sessionRead) seenTo(all []domain.LedgerEntry) int64 {
	h := headOf(all, 0)
	if r.get.Head > 0 && r.get.Head < h {
		return r.get.Head
	}
	return h
}

// atLeastOf is the position a query names (0: none).
func atLeastOf(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// overlaidRows is the indexes in b.rows, below before, of the rows whose
// served fields read current state (decision 9's point 4): a row naming a
// call the ledger has not resolved (its open, its state held, the held
// mark the read adds), a row naming a call held now, and a row with a park
// or failed mark (open while its actor is parked). A call with a result is
// never held again, so a row naming only resolved calls reads no state.
// Names are left out: an actor's is fixed at its spawn, and a speaker's
// arrives with the participant's join row.
func (b *activityBook) overlaidRows(r sessionRead, before int) []int {
	pick := map[int]bool{}
	add := func(is []int) {
		for _, i := range is {
			if i < before {
				pick[i] = true
			}
		}
	}
	add(b.unresolved)
	add(b.parked)
	for _, a := range r.get.Agents {
		for _, h := range domain.Shown(a).Held {
			add(b.callRows(h.CallID))
		}
	}
	return pickedIndexes(pick)
}

func pickedIndexes(pick map[int]bool) []int {
	out := make([]int, 0, len(pick))
	for i := range pick {
		out = append(out, i)
	}
	sort.Ints(out)
	return out
}

// newestTurns is each actor's newest turn by epoch, of those with a step,
// and its newest whose first step's row is at or before after (the newest
// the page read at after held): the turns of an actor whose outcome reads
// current state (running while its actor receives at that epoch; an
// actor's epoch is never below one its ledger names), now and at the
// cursor.
func (b *activityBook) newestTurns(after int64) map[turnKey]bool {
	out := make(map[turnKey]bool, 2*b.agentCount())
	b.eachAgent(func(_ string, ks []turnKey) {
		// an actor's turns begin in the order of their epochs (a claim's
		// epoch is past every one before it), so its newest is its last,
		// and its newest at after the last whose first step is at or
		// before it. That rests on the kernel's epoch fence: "the fencing
		// token bumped on every claim; a commit from an older epoch is
		// refused" (docs/model.md §1, Glossary, Epoch; §2.3: ClaimAgent
		// bumps the epoch), held by the contract cases in
		// domain/coordtest/suite.go: ClaimAgent (testClaimAgent: a
		// re-claim by the holder takes epoch 2 after 1),
		// ClaimAgentStealsExpiredLease (testClaimSteal: a steal takes 2)
		// and CommitStepFencesStaleEpoch (testCommitFence: the stealer's
		// epoch greater, the old one's commit refused). A claim after a
		// release, the common path, by ClaimAgentAfterAReleaseTakesAHigherEpoch,
		// ClaimDueAfterAReleaseTakesAHigherEpoch and
		// AClaimAfterAHibernateAndAWakeTakesAHigherEpoch
		// (domain/coordtest/epochafterrelease.go, K-3)
		out[ks[len(ks)-1]] = true
		if i := sort.Search(len(ks), func(i int) bool { return b.stepPos(b.turn(ks[i]).steps[0]) > after }); i > 0 {
			out[ks[i-1]] = true
		}
	})
	return out
}

// stepPos is the position of a session step's row (b.rows is in position
// order, its steps rising with it); past the last, past every position.
func (b *activityBook) stepPos(step int64) int64 {
	if i := b.stepIndex(step); i >= 0 {
		return b.rows[i].Pos
	}
	return math.MaxInt64
}

// stepIndex is the index in b.rows of a session step's row (-1: none).
func (b *activityBook) stepIndex(step int64) int {
	i := sort.Search(len(b.rows), func(i int) bool { return b.rows[i].SessionStep >= step })
	if i == len(b.rows) || b.rows[i].SessionStep != step {
		return -1
	}
	return i
}

// overlaidActivities is the activities whose served fields read current
// state, by what moved, at a read forward from after: for the overlay,
// each actor's last activity now and its newest at after (settle's last:
// running, parked, failed, a retry's Retrying, as the page was served it),
// the activities holding each actor's newest turn now and at after (a
// turn's running), every activity with a need now, and every activity a
// row naming an unresolved call is a step of (a need the previous state
// had); for the grades, every activity holding a judged act (a grade
// arriving makes its act there), and every activity when a grade the page
// held was removed or replaced (moved.removed: the activity that held its
// act is not known, and the page swaps each in whole).
func (b *activityBook) overlaidActivities(r sessionRead, moved stateMoved, after int64) map[string]bool {
	out := map[string]bool{}
	if moved.overlay {
		turns := b.newestTurns(after)
		steps := map[string]map[int64]bool{}
		for _, i := range b.overlaidRows(r, len(b.rows)) {
			row := b.rows[i]
			if l, ok := b.linkOf(row.SessionStep); ok {
				out[l.ID] = true // the act that tells the step
			}
			if steps[row.Agent] == nil {
				steps[row.Agent] = map[int64]bool{}
			}
			steps[row.Agent][row.SessionStep] = true
		}
		last, then := map[string]*activityB{}, map[string]*activityB{}
		for _, ab := range b.activities().Each() {
			last[ab.a.Actor] = ab
			if ab.firstPos <= after {
				then[ab.a.Actor] = ab
			}
			if ab.a.Needs != nil {
				out[ab.a.ID] = true
			}
			for _, t := range ab.turns {
				if turns[turnKey{ab.a.Actor, t.Epoch}] {
					out[ab.a.ID] = true
				}
			}
			for n := range steps[ab.a.Actor] {
				if _, ok := ab.stepTurn[n]; ok {
					out[ab.a.ID] = true
				}
			}
		}
		for _, ab := range last {
			out[ab.a.ID] = true
		}
		for _, ab := range then {
			out[ab.a.ID] = true
		}
	}
	if moved.removed {
		for _, ab := range b.activities().Each() {
			out[ab.a.ID] = true
		}
		return out
	}
	if moved.grades {
		for _, ab := range b.activities().Each() {
			for _, act := range ab.acts {
				if act.Kind == ActJudged {
					out[ab.a.ID] = true
					break
				}
			}
		}
	}
	return out
}
