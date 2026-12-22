package stress

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Archiving under the race (docs/2026-10-04-design-archive.md §3, §4): the concurrent
// mode makes a few more sessions for an archiver to end while the nodes,
// the clients and a racer keep writing them: commits, posts, joins,
// appended facts and forks. The archiver terminates a session, reads it
// whole (the archive file is what that read holds) and archives it at the
// head it read, retrying on conflict.archive_stale; sometimes it writes a
// fact itself between the read and the archive (a module's failed
// lifecycle call), and sometimes it purges, an archived session or a
// closed one. What must hold whatever the interleaving:
//
//   - ArchiveHoldsEveryWrite: every write the workers saw succeed on a
//     session that was archived is in what its archive holds. A write
//     after the read either made the archive stale (and it was read
//     again) or was refused (conflict.session_archived, not_found once
//     purged), never accepted and dropped.
//   - ArchiveIsWhatAFollowerRead: what the follower read of an archived
//     session, page by page, is a prefix of what its archive holds.
//   - ArchivedLeavesOnlyItsRow: once every session but the archived ones
//     is purged, no kernel table but the session's own holds a row; the
//     archived sessions' agents read not_found, and an archived session
//     reads its archive record with the head it was archived at.
//   - PurgeLeavesNothing: the teardown's DeleteLeavesNoRow, which now also
//     covers the sessions purged mid-race.

// endSessions is how many sessions, beside the MaxOpenSessions the
// workers share, the archiver ends.
const endSessions = 2

// maxForks bounds the forks the racers take in one run: each is a live
// session the nodes then work too.
const maxForks = 4

// endState is how far the archiver took a session; it only moves forward.
type endState int

const (
	endLive     endState = iota
	endEnding            // terminate issued: refusals are expected from here on
	endArchived          // ArchiveSession succeeded
	endPurged            // a purge issued: not_found is expected from here on
)

// archived is one successful archive: its record and what the archive
// file holds (the ledger the archiver read at rec.Head).
type archived struct {
	rec     domain.SessionArchive
	entries []domain.LedgerEntry
	stale   int // attempts refused as stale before it succeeded
}

// ends is the world's record of the sessions it ends: how far each got,
// what each archive holds, and every write the workers saw succeed.
type ends struct {
	mu       sync.Mutex
	ids      []string // the sessions the archiver ends
	state    map[string]endState
	archives map[string]*archived
	writes   map[string][]string        // session → write keys (writeKey)
	known    map[string]map[string]bool // session → every agent id ever read of it
	forks    int
}

func newEnds() *ends {
	return &ends{state: map[string]endState{}, archives: map[string]*archived{}, writes: map[string][]string{}, known: map[string]map[string]bool{}}
}

func (e *ends) set(sid string, s endState) {
	e.mu.Lock()
	if s > e.state[sid] {
		e.state[sid] = s
	}
	e.mu.Unlock()
}

func (e *ends) of(sid string) endState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state[sid]
}

// wrote records a write that succeeded on sid.
func (e *ends) wrote(sid, key string) {
	e.mu.Lock()
	e.writes[sid] = append(e.writes[sid], key)
	e.mu.Unlock()
}

// saw remembers agents read of sid, so writes to them go on after the
// session's reads answer empty.
func (e *ends) saw(sid string, agents []domain.Agent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.known[sid] == nil {
		e.known[sid] = map[string]bool{}
	}
	for _, a := range agents {
		e.known[sid][a.ID] = true
	}
}

func (e *ends) knownAgents(sid string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.known[sid]))
	for id := range e.known[sid] {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Write keys: what a successful write left in the session's ledger.
func keyStep(agent string, epoch int64, step int) string {
	return fmt.Sprintf("step %s e%d s%d", agent, epoch, step)
}
func keyMessage(seq int64) string     { return fmt.Sprintf("message %d", seq) }
func keyFact(marker string) string    { return "fact " + marker }
func keyJoined(subject string) string { return "joined " + subject }
func keyFork(fork string) string      { return "fork " + fork }

// holds says whether the ledger rows hold the write key names.
func holds(rows []domain.LedgerEntry, key string) bool {
	kind, arg, _ := strings.Cut(key, " ")
	for _, e := range rows {
		switch kind {
		case "step":
			if e.Entry == domain.EntryStep && e.Step != nil && keyStep(e.Step.AgentID, e.Step.Epoch, e.Step.Step) == key {
				return true
			}
		case "message":
			if e.Entry == "message" && fmt.Sprint(e.Seq) == arg {
				return true
			}
		case "fact":
			if e.Entry == domain.EntryEvent && strings.Contains(string(e.Payload), `"`+arg+`"`) {
				return true
			}
		case "joined":
			if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventParticipantJoined && strings.Contains(string(e.Payload), `"`+arg+`"`) {
				return true
			}
		case "fork":
			if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventFork && strings.Contains(string(e.Payload), `"`+arg+`"`) {
				return true
			}
		}
	}
	return false
}

// tolerated says whether err is a refusal a write to sid may meet now
// that the archiver has begun ending it (a conflict once it is closing,
// closed or archived; not_found once its rows went).
func (w *world) tolerated(sid string, err error) bool {
	if w.ends.of(sid) == endLive {
		return false
	}
	if domain.HasCode(err, "conflict.session_archived") {
		w.archivedRefusals.Add(1)
	}
	return domain.HasCode(err, "conflict") || domain.HasCode(err, "not_found")
}

// appendFact appends one fact naming a fresh marker, as a client or a
// module's failed lifecycle call would, and records it when it lands.
func (w *world) appendFact(ctx context.Context, r *rand.Rand, sid, agent string) error {
	marker := w.id("fact")
	ev := domain.LedgerEvent{AgentID: agent, Kind: pickOf(r, "note", "report"), Payload: raw(`{"op":%q}`, marker)}
	err := w.s.AppendEvents(ctx, sid, []domain.LedgerEvent{ev}, w.clk.now(r))
	if err == nil {
		w.ends.wrote(sid, keyFact(marker))
	}
	return err
}

// fork forks sid at a write's end of its ledger as the racer read it (an
// archived one reads empty: then at 1, which it must refuse). A fork that
// lands is a session of the world from then on.
func (w *world) fork(ctx context.Context, r *rand.Rand, sid string) error {
	w.ends.mu.Lock()
	if w.ends.forks >= maxForks {
		w.ends.mu.Unlock()
		return nil
	}
	w.ends.forks++
	w.ends.mu.Unlock()
	cmd := domain.ForkCmd{From: sid, At: 1, NewID: w.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
	if l, err := w.s.LedgerSince(ctx, sid, 0, 0); err == nil {
		var ends []int64
		for _, e := range l {
			if e.ForkPoint {
				ends = append(ends, e.Pos)
			}
		}
		if len(ends) > 0 {
			cmd.At = ends[r.Intn(len(ends))]
		}
	}
	for _, id := range w.ends.knownAgents(sid) {
		cmd.AgentIDs[id] = id + "~" + cmd.NewID
	}
	if bs, err := w.s.ListBindings(ctx, sid); err == nil {
		for _, b := range bs {
			cmd.BindingIDs[b.ID] = b.ID + "~" + cmd.NewID
		}
	}
	_, err := w.s.ForkSession(ctx, cmd, w.clk.now(r))
	if err != nil {
		w.ends.mu.Lock()
		w.ends.forks--
		w.ends.mu.Unlock()
		// an agent spawned after the read is one the fork does not name
		if domain.HasCode(err, "req.invalid") {
			return nil
		}
		return err
	}
	w.ends.wrote(sid, keyFork(cmd.NewID))
	w.addSession(cmd.NewID)
	return nil
}

// race is one write to sid by the racer: a fact, a post to an actor it
// knows of, a participant joining, a fork.
func (w *world) race(ctx context.Context, r *rand.Rand, sid string) {
	agents := w.ends.knownAgents(sid)
	if live, err := w.s.ListAgents(ctx, sid); err == nil {
		w.ends.saw(sid, live)
		agents = w.ends.knownAgents(sid)
	}
	agent := ""
	if len(agents) > 0 {
		agent = agents[r.Intn(len(agents))]
	}
	now := w.clk.now(r)
	var err error
	what := ""
	switch x := r.Intn(100); {
	case x < 50:
		what = "fact"
		on := ""
		if r.Intn(2) == 0 {
			on = agent
		}
		err = w.appendFact(ctx, r, sid, on)
	case x < 75 && agent != "":
		what = "post"
		var seq int64
		seq, _, err = w.s.InsertMessage(ctx, domain.Message{ID: w.id("m"), SessionID: sid, ToAgent: agent, Kind: domain.KindUserMsg, Payload: raw(`{"t":%d}`, r.Intn(1e6)), DeliverAt: now, CreatedAt: now}, now)
		if err == nil {
			w.ends.wrote(sid, keyMessage(seq))
		}
	case x < 88:
		what = "join"
		subject := w.id("u")
		_, err = w.s.JoinParticipant(ctx, sid, domain.Participant{Role: "player", Subject: subject, Audience: domain.AudienceCustomer, JoinedAt: now}, 0)
		if err == nil {
			w.ends.wrote(sid, keyJoined(subject))
		}
	default:
		what = "fork"
		err = w.fork(ctx, r, sid)
	}
	if err != nil && !w.tolerated(sid, err) && !domain.HasCode(err, "conflict.store_retry") && !domain.HasCode(err, "unavailable") &&
		!(what == "post" && domain.HasCode(err, "conflict")) && !(what == "join" && domain.HasCode(err, "conflict")) {
		w.fail("racer's %s on %s: %v", what, sid, err)
	}
}

// racer writes the sessions the archiver ends, the whole run.
func (w *world) racer(ctx context.Context, r *rand.Rand, ops int) {
	for i := 0; i < ops; i++ {
		w.race(ctx, r, w.ends.ids[r.Intn(len(w.ends.ids))])
	}
}

// archiver ends its sessions one after the other while everyone else
// writes them: a while of racing, then terminate, archive (or purge).
func (w *world) archiver(ctx context.Context, r *rand.Rand, ops int) {
	for _, sid := range w.ends.ids {
		for i := 0; i < ops/(2*len(w.ends.ids)); i++ {
			w.race(ctx, r, sid)
		}
		w.ends.set(sid, endEnding)
		if _, err := w.s.TerminateSession(ctx, sid, w.clk.now(r)); err != nil && !domain.HasCode(err, "conflict.store_retry") {
			w.fail("terminate %s: %v", sid, err)
			continue
		}
		w.end(ctx, r, sid)
	}
}

// end takes a terminated session to archived (and sometimes purged), or
// to purged: an attempt refused as open waits for the nodes to close its
// actors (killed after a while), one refused as stale reads again.
func (w *world) end(ctx context.Context, r *rand.Rand, sid string) {
	// the first session the archiver ends is archived and kept, a late
	// write between its read and its first archive (refused stale, read
	// again); the second is purged, as a closed session or once archived
	// (coverage: each of the checks has its case in every run)
	first := sid == w.ends.ids[0]
	purgeOnly := !first && r.Intn(2) == 0
	stale, open := 0, 0
	var left []string // the agents not closed at the last kill
	var status domain.SessionStatus
	for attempt := 0; attempt < 400; attempt++ {
		w.race(ctx, r, sid)
		if attempt > 0 && attempt%30 == 0 {
			// the nodes have not closed it: kill what is left
			agents, err := w.s.ListAgents(ctx, sid)
			if err != nil {
				w.fail("list %s: %v", sid, err)
				return
			}
			left = left[:0]
			for _, a := range agents {
				if a.Status != domain.AgentClosed {
					left = append(left, fmt.Sprintf("%s(%s parent=%q)", a.ID, a.Status, a.ParentID))
				}
			}
			for _, a := range agents {
				if a.Status != domain.AgentClosed {
					if _, err := w.s.KillSubtree(ctx, a.ID, w.clk.now(r)); err != nil && !domain.HasCode(err, "conflict.store_retry") {
						w.fail("kill %s: %v", a.ID, err)
					}
				}
			}
		}
		snap, err := domain.SessionSnapshotOf(ctx, w.s, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true})
		if err != nil {
			if !domain.HasCode(err, "conflict.store_retry") && !domain.HasCode(err, "unavailable") {
				w.fail("read %s to archive it: %v", sid, err)
				return
			}
			continue
		}
		w.ends.saw(sid, snap.Agents)
		status = snap.Session.Status
		if snap.Session.Status != domain.SessionClosed {
			open++
			continue
		}
		if purgeOnly {
			w.purge(ctx, r, sid)
			return
		}
		if (first && stale == 0) || r.Intn(3) == 0 {
			// a module's failed lifecycle call lands between the read and the archive
			if err := w.appendFact(ctx, r, sid, ""); err != nil && !domain.HasCode(err, "conflict.store_retry") {
				w.fail("late fact on %s: %v", sid, err)
			}
		}
		rec := domain.SessionArchive{Ref: w.id("art_"), Size: 1, Head: snap.Head, At: w.clk.now(r)}
		begin := w.log.begin()
		err = w.s.ArchiveSession(ctx, sid, rec)
		w.log.add(call{Kind: "archive", At: rec.At, Begin: begin, OK: err == nil, Code: code(err)})
		switch {
		case err == nil:
			w.ends.mu.Lock()
			w.ends.archives[sid] = &archived{rec: rec, entries: snap.Entries, stale: stale}
			w.ends.mu.Unlock()
			w.ends.set(sid, endArchived)
			if !first {
				for i := 0; i < 5; i++ {
					w.race(ctx, r, sid) // writes to an archived session: refused
				}
				w.purge(ctx, r, sid)
			}
			return
		case domain.HasCode(err, domain.CodeArchiveStale):
			stale++
		case domain.HasCode(err, "conflict.store_retry"), domain.HasCode(err, "unavailable"):
		default:
			w.fail("archive %s at %d: %v", sid, rec.Head, err)
			return
		}
	}
	w.fail("%s: no archive in 400 attempts (%d refused as stale, %d read while open, last status %s; not closed at the last kill: %v)", sid, stale, open, status, left)
}

func (w *world) purge(ctx context.Context, r *rand.Rand, sid string) {
	w.ends.set(sid, endPurged)
	for {
		begin := w.log.begin()
		ok, err := w.s.DeleteSession(ctx, sid)
		w.log.add(call{Kind: "purge", At: w.clk.now(r), Begin: begin, OK: err == nil && ok, Code: code(err)})
		switch {
		case err == nil && ok:
			return
		case domain.HasCode(err, "conflict.store_retry"), domain.HasCode(err, "unavailable"):
			continue
		default:
			w.fail("purge %s: %v %v", sid, ok, err)
			return
		}
	}
}

// archiveChecks are ArchiveHoldsEveryWrite and the archived session's own
// row, at quiescence.
func (w *world) archiveChecks(ctx context.Context) []string {
	var out []string
	for _, sid := range w.ends.ids {
		a := w.ends.archives[sid]
		if a == nil {
			continue
		}
		for _, e := range a.entries {
			if e.Pos > a.rec.Head {
				out = append(out, fmt.Sprintf("ArchiveHoldsEveryWrite: %s: the archive at head %d holds row %d", sid, a.rec.Head, e.Pos))
			}
		}
		for _, k := range w.ends.writes[sid] {
			if !holds(a.entries, k) {
				out = append(out, fmt.Sprintf("ArchiveHoldsEveryWrite: %s: the %s succeeded, but the archive at head %d does not hold it (%d stale attempts before it): accepted and dropped",
					sid, k, a.rec.Head, a.stale))
			}
		}
		if w.ends.of(sid) == endPurged {
			continue
		}
		ses, err := w.s.GetSession(ctx, sid)
		switch {
		case err != nil:
			out = append(out, fmt.Sprintf("ArchivedLeavesOnlyItsRow: archived %s reads %v", sid, err))
		case ses.Status != domain.SessionArchived || ses.Archive == nil || ses.Archive.Head != a.rec.Head || ses.Archive.Ref != a.rec.Ref:
			out = append(out, fmt.Sprintf("ArchivedLeavesOnlyItsRow: %s was archived at %d (%s) but reads %s %+v", sid, a.rec.Head, a.rec.Ref, ses.Status, ses.Archive))
		}
	}
	return out
}

// ownTables are the tables (or the memory store's collections) that hold
// an archived session's own row: everything else is gone with its rows.
var ownTables = map[string]bool{"session": true, "sessions": true, "session_subject": true}

// archivedRows is ArchivedLeavesOnlyItsRow over the store's tables, once
// every session but the archived ones is purged.
func archivedRows(rows map[string]int, archived int) []string {
	var out []string
	tables := make([]string, 0, len(rows))
	for t := range rows {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	for _, t := range tables {
		if n := rows[t]; n > 0 && !ownTables[t] {
			out = append(out, fmt.Sprintf("ArchivedLeavesOnlyItsRow: with every session purged but %d archived, %s keeps %d rows", archived, t, n))
		}
	}
	return out
}
