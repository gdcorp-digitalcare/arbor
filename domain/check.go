package domain

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

// The consistency checker's vocabulary (docs/2026-12-16-design-consistency-checker.md):
// what a check says it found, and the pure checks of one session's rows.
// A check reads and reports; it changes nothing.

// The checks a finding names (CheckFinding.Check).
const (
	CheckOrphan   = "orphan"   // a module's row of a session, partition or app the kernel does not have
	CheckResidue  = "residue"  // something an erase or a purge answered it removed, still there
	CheckStale    = "stale"    // an owed lifecycle call attempted long ago and still owed
	CheckBlob     = "blob"     // a blob a row names, not in the blob store
	CheckPosition = "position" // a position a row names that no row holds, or rows out of order
	CheckCounter  = "counter"  // a counter that is not what the rows it counts add up to
)

// The severities of a finding: an error is a defect the node should never
// leave behind; a warning is a loss the node's own rules allow (a state
// blob whose put failed is lost and never the step).
const (
	CheckSeverityError = "error"
	CheckSeverityWarn  = "warn"
)

// CheckFinding is one thing a check found. Check is one of the Check…
// names; What a short code within it (position.order, counter.meter); Detail
// the sentence an operator reads. Session and Actor are set when the finding
// is about one.
type CheckFinding struct {
	Check     string `json:"check"`
	Severity  string `json:"severity"`
	App       string `json:"app,omitempty"`
	Partition string `json:"partition,omitempty"`
	Session   string `json:"session,omitempty"`
	Actor     string `json:"actor,omitempty"`
	What      string `json:"what"`
	Detail    string `json:"detail"`
}

// CheckSkipped is a session a sweep did not check, and why: live sessions
// (a finding means "fix me", a skip means "not looked at"), and a session
// whose head moved between two calls and so restarts.
type CheckSkipped struct {
	Session string `json:"session"`
	Reason  string `json:"reason"`
}

// CheckAcc is what a ledger read in pages carries from one page to the next
// (the checker's cursor holds it): the last position and session step seen,
// and per actor the final steps and the meter its steps add up to. A page's
// check needs nothing else, so a session of any size is checked in bounded
// reads.
type CheckAcc struct {
	LastPos  int64                    `json:"last_pos,omitempty"`
	LastStep int64                    `json:"last_step,omitempty"`
	Steps    int64                    `json:"steps,omitempty"`
	Actors   map[string]CheckActorAcc `json:"actors,omitempty"`
	// Round is which batch of at most Cap actors the ledger is being read
	// for (0 the first), and Total the meters of the actors of the rounds
	// before it. A session with more actors than Cap is read again from
	// its start, once a round, for the next batch (actors in id order): the
	// accumulators a cursor carries are bounded by Cap, and each actor is
	// folded exactly once. Positions and blobs are judged in round 0
	// alone, so nothing is reported twice.
	Round int   `json:"round,omitempty"`
	Total Meter `json:"total,omitempty"`
	// Cap is the most actors one round folds (0: all of them in one); the
	// caller sets it, and it is not carried.
	Cap int `json:"-"`
	// Again is set by CheckSnapshot when the last page ended a round and
	// another remains: the caller reads the ledger again from its start.
	Again bool `json:"-"`
}

// CheckActorAcc is one actor's part of a CheckAcc.
type CheckActorAcc struct {
	Final    int   `json:"final,omitempty"`
	LastStep int64 `json:"last_step,omitempty"`
	Meter    Meter `json:"meter,omitempty"`
}

// BlobProbe says whether the blob store holds a ref in the session's home.
type BlobProbe func(ctx context.Context, ref string) (bool, error)

// SnapshotOfArchive is the snapshot an archive's rows make: the one adapter
// the checker and the archive's round-trip test both read an archived
// session through.
func SnapshotOfArchive(a Archive) SessionSnapshot {
	q := SnapshotQuery{Ledger: true, Steps: true}
	return SessionSnapshot{
		Session:  a.Session,
		Agents:   a.Actors,
		Head:     a.Head,
		Entries:  a.Entries,
		Steps:    q.StepsOfRows(a.Entries),
		Outside:  a.Outside,
		Bindings: a.Bindings,
	}
}

// CheckSnapshot checks the positions, the counters and the state blobs of
// one session's rows (checks 4 to 6): snap's Entries are one page of the
// ledger, in position order, read in one snapshot with the session, its
// actors and its head; acc is what the pages before it left (the zero value
// for the first) and is updated; last says the page ends the ledger, which
// is when the counters are judged. has reads the blob store; an error from
// it is the check's, never a finding.
func CheckSnapshot(ctx context.Context, snap SessionSnapshot, acc *CheckAcc, last bool, has BlobProbe) ([]CheckFinding, error) {
	id := snap.Session.ID
	var out []CheckFinding
	acc.Again = false
	first := acc.Round == 0
	ids := make([]string, 0, len(snap.Agents))
	for _, a := range snap.Agents {
		ids = append(ids, a.ID)
	}
	slices.Sort(ids)
	rounds, lo, hi := 1, 0, len(ids)
	if acc.Cap > 0 {
		rounds = max(1, (len(ids)+acc.Cap-1)/acc.Cap)
		lo = min(acc.Round*acc.Cap, len(ids))
		hi = min(lo+acc.Cap, len(ids))
	}
	mine := map[string]bool{}
	for _, id := range ids[lo:hi] {
		mine[id] = true
	}
	add := func(check, sev, actor, what, format string, args ...any) {
		if !first && (check == CheckPosition || check == CheckBlob) {
			return // judged in round 0
		}
		out = append(out, CheckFinding{Check: check, Severity: sev, App: snap.Session.App, Partition: snap.Session.Partition,
			Session: id, Actor: actor, What: what, Detail: fmt.Sprintf(format, args...)})
	}
	if acc.Actors == nil {
		acc.Actors = map[string]CheckActorAcc{}
	}
	seen := map[string]bool{}
	for _, e := range snap.Entries {
		switch {
		case e.Pos <= acc.LastPos:
			add(CheckPosition, CheckSeverityError, "", "position.order", "the row at %d follows one at %d: positions must increase", e.Pos, acc.LastPos)
		case e.Pos > snap.Head:
			add(CheckPosition, CheckSeverityError, "", "position.past_head", "the row at %d is past the session's head %d", e.Pos, snap.Head)
		}
		if e.Pos > acc.LastPos {
			acc.LastPos = e.Pos
		}
		if e.Entry != EntryStep || e.Step == nil {
			continue
		}
		st := e.Step
		if st.SessionStep != acc.LastStep+1 {
			add(CheckPosition, CheckSeverityError, st.AgentID, "position.session_step", "the step at %d is session step %d after %d: the numbers are dense", e.Pos, st.SessionStep, acc.LastStep)
		}
		acc.LastStep = st.SessionStep
		acc.Steps++
		for _, p := range st.Processed {
			if p <= 0 || p >= e.Pos {
				add(CheckPosition, CheckSeverityError, st.AgentID, "position.consumed", "the step at %d consumed %d, which is no row before it", e.Pos, p)
			}
		}
		// the state documents are every actor's, judged in round 0
		if ch, ok := StateChangeOf(st.Notes); ok && has != nil && first {
			for _, h := range []string{ch.Before, ch.SHA256} {
				ref := StateRef(h)
				if h == "" || seen[ref] {
					continue
				}
				seen[ref] = true
				ok, err := has(ctx, ref)
				if err != nil {
					return out, err
				}
				if !ok {
					add(CheckBlob, CheckSeverityWarn, st.AgentID, "blob.state", "the state document %s the step at %d names is not in the blob store", ref, e.Pos)
				}
			}
		}
		if !mine[st.AgentID] {
			continue
		}
		a := acc.Actors[st.AgentID]
		if st.Final {
			a.Final++
		}
		a.LastStep = st.SessionStep
		a.Meter = a.Meter.Plus(st.Meter)
		acc.Actors[st.AgentID] = a
	}
	if !last {
		return out, nil
	}
	// the actors of this round are judged; their own checks are not gated
	// by the round (position.closed is an actor's, judged with its counters)
	always := func(check, sev, actor, what, format string, args ...any) {
		out = append(out, CheckFinding{Check: check, Severity: sev, App: snap.Session.App, Partition: snap.Session.Partition,
			Session: id, Actor: actor, What: what, Detail: fmt.Sprintf(format, args...)})
	}
	total := Meter{}.Plus(acc.Total)
	for _, a := range snap.Agents {
		if !mine[a.ID] {
			continue
		}
		got := acc.Actors[a.ID]
		total = total.Plus(got.Meter)
		if a.TurnCount != got.Final {
			always(CheckCounter, CheckSeverityError, a.ID, "counter.turns", "the actor counts %d turns and its steps end %d", a.TurnCount, got.Final)
		}
		if !maps.Equal(a.Meter.Clone(), got.Meter.Clone()) {
			always(CheckCounter, CheckSeverityError, a.ID, "counter.meter", "the actor's meter is %v and its steps add up to %v", a.Meter.Clone(), got.Meter.Clone())
		}
		if a.LastSessionStep != got.LastStep {
			always(CheckCounter, CheckSeverityError, a.ID, "counter.last_step", "the actor's last session step is %d and its newest step is %d", a.LastSessionStep, got.LastStep)
		}
		if a.ClosedPos > snap.Head {
			always(CheckPosition, CheckSeverityError, a.ID, "position.closed", "the actor closed at %d, past the session's head %d", a.ClosedPos, snap.Head)
		}
	}
	if acc.Round+1 < rounds {
		// another batch of actors: the ledger is read again from its start
		acc.Round++
		acc.Total = total
		acc.LastPos, acc.LastStep, acc.Steps = 0, 0, 0
		acc.Actors = map[string]CheckActorAcc{}
		acc.Again = true
		return out, nil
	}
	if !maps.Equal(snap.Session.Meter.Clone(), total.Clone()) {
		always(CheckCounter, CheckSeverityError, "", "counter.session_meter", "the session's meter is %v and its actors' steps add up to %v", snap.Session.Meter.Clone(), total.Clone())
	}
	for _, b := range snap.Bindings {
		if b.Position > snap.Head {
			always(CheckPosition, CheckSeverityError, "", "position.binding", "binding %s has delivered through %d, past the session's head %d", b.ID, b.Position, snap.Head)
		}
	}
	return out, nil
}

// CheckHost is what a module may ask of the kernel while it checks the rows
// it keeps, read only (the root builds it over the stores): a module imports
// domain and module alone and cannot ask for itself.
type CheckHost interface {
	// SessionExists says whether the kernel has a row for the session
	// (running, closed or archived; not a purged one).
	SessionExists(ctx context.Context, id string) (bool, error)
	// OwesLifecycleCalls says whether a module's lifecycle call for the
	// session is still owed: a purge or an open that is mid-way, whose
	// leftovers are the retry's to clear, not a defect yet.
	OwesLifecycleCalls(ctx context.Context, id string) (bool, error)
}

// CheckRowsQuery is what a node asks a module to check (module.SessionChecker).
// What is "orphans" (the module's rows of sessions the kernel does not have,
// a page past After) or "residue" (the sessions Residue names, which an erase
// or a purge said it removed). Budget (> 0) bounds the rows a call reads.
type CheckRowsQuery struct {
	What    string
	After   string // the module's own opaque cursor; "" starts
	Budget  int
	Residue *CheckResidueSet
}

// The checks a module is asked for (CheckRowsQuery.What).
const (
	CheckRowsOrphans = "orphans"
	CheckRowsResidue = "residue"
)

// CheckResidueSet is what an erase or a purge answered it removed: the app and
// partition the sessions were of, and their ids.
type CheckResidueSet struct {
	App       string
	Partition string
	Sessions  []string
}

// CheckRowsPage is a module's answer: its findings, the cursor to continue
// from ("" when it is done), how many rows it read, for the budget, and
// what it left unchecked.
type CheckRowsPage struct {
	Findings []CheckFinding
	Next     string
	Read     int
	// Skipped says what the module did not look at, and why.
	Skipped []CheckSkipped
}
