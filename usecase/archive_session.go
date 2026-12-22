package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ArchiveSession archives a closed session (docs/2026-10-04-design-archive.md §3): its
// rows leave the kernel's tables for one archive file in the session's
// home in the blob store, and its row stays, archived, pointing at the
// file. An operator's action (POST /v1/admin/sessions/{id}/archive, `arbor
// admin session archive`) and the retention sweep's (archive_after).
//
// In order, so that a failure at any point leaves something a second call
// finishes:
//
//  1. the session must be closed (domain.CodeSessionOpen otherwise), and
//     the modules done with it (Drain: an outbound target still delivering
//     refuses, retryably, with nothing written);
//  2. it is read whole at one ledger position (Ledger.SessionSnapshot);
//  3. each module its app used exports what it keeps for the session
//     (Lifecycle.Export); a failure stops here;
//  4. the archive file is written to the session's home (content-addressed:
//     the same archive twice is one file);
//  5. its ephemeral keys are removed, and an archive file of an earlier
//     attempt is removed; a failure stops here, the session still closed,
//     so the next call (the retention sweep lists closed sessions) does it
//     all again;
//  6. the kernel archives the session (Sessions.ArchiveSession), refusing a
//     head a late write moved (conflict.archive_stale): the call starts
//     again from 2, a few times; the archive owes each module its
//     SessionDeleted in the same transaction (domain.LifecycleCall); a
//     session a purge removed since step 2 is not_found, and the file of
//     step 4 (which re-created its emptied home) is removed;
//  7. the owed calls are made, telling the modules the session's rows are
//     gone (Lifecycle.Deleted; a failure stays owed for the node's sweep),
//     and the keys are removed once more, best effort, for a delivery in
//     flight that re-created a stream after step 5 (a purge removes them
//     too, whatever the session's state).
//
// Nothing that can fail for good is left after the archive commits, so no
// archived session is left half finished. An archived session is no error:
// its archive record is returned (Archived false), and step 7 runs again
// with its keys and stray archive files removed (an operator's call
// reports a failure there).
type ArchiveSession struct {
	Coord interface {
		domain.Sessions
		domain.Ledger
	}
	Artifacts domain.ArtifactStore
	Codec     domain.ArchiveCodec
	Ephemeral interface {
		Del(context.Context, domain.Key) error
	} // nil: no keys to remove
	Lifecycle SessionLifecycle // nil: no module is asked or told
	Drain     SessionDrain     // nil: no module's work is waited for
	Clock     domain.Clock
}

// ArchiveSessionResult is the session's archive record, and whether this
// call archived it (false: it was archived already).
type ArchiveSessionResult struct {
	Archived bool
	Archive  domain.SessionArchive
}

// archiveAttempts bounds how many times one call reads the session again
// after a late write made its archive stale.
const archiveAttempts = 3

// Do archives the session, for c, the caller resolved against it (an
// operator at the route, the node's service in the retention sweep).
func (u ArchiveSession) Do(ctx context.Context, c domain.Caller, sessionID string) (ArchiveSessionResult, error) {
	return u.do(ctx, c, sessionID, false)
}

// Force archives the session as Do does, but a module still owed work for
// it (an outbound target with entries left) drops what it owes, recording
// the drop on its log, instead of refusing (SessionDrain with force): an
// operator's "drop what is left and go" (?force=true, --force). The
// retention sweep never forces.
func (u ArchiveSession) Force(ctx context.Context, c domain.Caller, sessionID string) (ArchiveSessionResult, error) {
	return u.do(ctx, c, sessionID, true)
}

func (u ArchiveSession) do(ctx context.Context, c domain.Caller, sessionID string, force bool) (ArchiveSessionResult, error) {
	if sessionID == "" {
		return ArchiveSessionResult{}, domain.Invalid("a session id is required", domain.FieldDetail("session", "required", "the session to archive"))
	}
	if c.Session == nil {
		// the edge resolves no session caller for a session it cannot
		// find: that is the answer
		if _, err := u.Coord.GetSession(ctx, sessionID); err != nil {
			return ArchiveSessionResult{}, err
		}
	}
	if _, err := callerOn(c, sessionID); err != nil {
		return ArchiveSessionResult{}, err
	}
	if u.Artifacts == nil || u.Codec == nil {
		return ArchiveSessionResult{}, domain.New("unavailable.archive", "this node has no blob store to archive sessions to")
	}
	var err error
	for attempt := 0; attempt < archiveAttempts; attempt++ {
		var res ArchiveSessionResult
		var snap domain.SessionSnapshot
		res, snap, err = u.attempt(ctx, sessionID, force)
		if domain.HasCode(err, domain.CodeArchiveStale) {
			continue
		}
		if err != nil {
			return ArchiveSessionResult{}, err
		}
		return res, u.finish(ctx, snap, res.Archive)
	}
	return ArchiveSessionResult{}, err
}

// attempt is steps 1 to 5: the session as it was read (its row as the
// archive holds it) and its archive record.
func (u ArchiveSession) attempt(ctx context.Context, sessionID string, force bool) (ArchiveSessionResult, domain.SessionSnapshot, error) {
	snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Ledger: true, Outside: true, Bindings: true})
	if err != nil {
		return ArchiveSessionResult{}, snap, err
	}
	s := snap.Session
	if s.Status == domain.SessionArchived && s.Archive != nil {
		return ArchiveSessionResult{Archive: *s.Archive}, snap, nil
	}
	if s.Status != domain.SessionClosed {
		return ArchiveSessionResult{}, snap, domain.SessionOpen(s.ID, s.Status)
	}
	if u.Drain != nil {
		if err := u.Drain.Drained(ctx, s, force); err != nil {
			return ArchiveSessionResult{}, snap, err
		}
	}
	a, err := archiveOf(ctx, u.Coord, u.Lifecycle, StateDocs{Artifacts: u.Artifacts}, snap)
	if err != nil {
		return ArchiveSessionResult{}, snap, err
	}
	var buf bytes.Buffer
	if err := u.Codec.Encode(&buf, a); err != nil {
		return ArchiveSessionResult{}, snap, domain.Internal("write the archive of "+s.ID, err)
	}
	now := u.Clock.Now()
	file, err := u.Artifacts.Put(ctx, s.ID, domain.ArchiveMime, buf.Bytes(), "arbor", now)
	if err != nil {
		return ArchiveSessionResult{}, snap, err
	}
	rec := domain.SessionArchive{Ref: file.Ref, Size: file.Bytes, Head: snap.Head, At: now.UTC(), Outcome: endedOf(a.Entries)}
	if err := u.sweep(ctx, s.ID, snap.Agents, rec); err != nil {
		return ArchiveSessionResult{}, snap, err
	}
	if err := u.Coord.ArchiveSession(ctx, s.ID, rec); err != nil {
		if domain.HasCode(err, "not_found") {
			// a purge landed after the read: the file just written
			// re-created the home the purge emptied, and no later pass
			// lists a session that is gone, so the archive removes it
			if _, derr := u.Artifacts.Delete(ctx, s.ID, rec.Ref); derr != nil {
				return ArchiveSessionResult{}, snap, fmt.Errorf("session %s was purged while it was archived, and its archive file is left (purge it again to remove it): %w", s.ID, derr)
			}
		}
		return ArchiveSessionResult{}, snap, err
	}
	return ArchiveSessionResult{Archived: true, Archive: rec}, snap, nil
}

// archiveOf is the archive of the session snap read (its row, actors,
// bindings, ledger and exchange with the outside, at its head), with each
// actor's own ledger through the head (an actor's rows at or below the
// head never change, so a read after the snapshot reads them as it would
// have) and each module's export (Lifecycle.Export; nil: none).
func archiveOf(ctx context.Context, l domain.Ledger, lifecycle SessionLifecycle, states StateDocs, snap domain.SessionSnapshot) (domain.Archive, error) {
	s := snap.Session
	a := domain.Archive{Session: s, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := l.ActorLedger(ctx, s.ID, ag.ID, 0, 0, false)
		if err != nil {
			return domain.Archive{}, err
		}
		for _, r := range domain.IndexRowsOf(ag.ID, own) {
			if r.Pos <= snap.Head {
				a.Index = append(a.Index, r)
			}
		}
	}
	if lifecycle != nil {
		var err error
		if a.Modules, err = lifecycle.Export(ctx, s); err != nil {
			return domain.Archive{}, err
		}
	}
	// the state documents its steps name, as its home keeps them; one it
	// does not keep is left out
	for _, h := range domain.StateHashesOf(a.Entries) {
		doc, ok, err := states.Read(ctx, s, h)
		if err != nil {
			return domain.Archive{}, err
		}
		if ok {
			a.States = append(a.States, domain.StateDoc{SHA256: h, Document: doc})
		}
	}
	return a, nil
}

// endedOf is the outcome a ledger's close wrote (domain.OutcomeOf), nil
// for none: what the archive record keeps of how the session ended.
func endedOf(rows []domain.LedgerEntry) *domain.Outcome {
	if o, ok := domain.OutcomeOf(rows); ok {
		return &o
	}
	return nil
}

// sweep is step 5: the session's ephemeral keys go, then any archive file
// of the session but rec's (an earlier attempt's, which no row points to).
func (u ArchiveSession) sweep(ctx context.Context, sessionID string, agents []domain.Agent, rec domain.SessionArchive) error {
	if _, err := removeKeys(ctx, u.Ephemeral, sessionID, agents); err != nil {
		return err
	}
	files, err := u.Artifacts.List(ctx, sessionID)
	if err != nil {
		return err
	}
	for _, f := range files {
		if f.Mime == domain.ArchiveMime && f.Ref != rec.Ref {
			if _, err := u.Artifacts.Delete(ctx, sessionID, f.Ref); err != nil {
				return err
			}
		}
	}
	return nil
}

// finish is step 7, after the archive stands: the owed calls are made (a
// module's failure stays owed, the node's sweep's, never this call's) and
// the keys go once more. For a session this call archived that is best
// effort (step 5 removed them before the archive stood); for one archived
// before this call read it, step 5 runs here, its failure the call's, with
// the actors' ids from the archive (an archived session's snapshot has
// none).
func (u ArchiveSession) finish(ctx context.Context, snap domain.SessionSnapshot, rec domain.SessionArchive) error {
	s, agents := snap.Session, snap.Agents
	if s.Status == domain.SessionArchived {
		arc, err := (Archives{Artifacts: u.Artifacts, Codec: u.Codec}).Read(ctx, s)
		if err != nil {
			return err
		}
		if u.Lifecycle != nil {
			u.Lifecycle.Deleted(ctx, s)
		}
		return u.sweep(ctx, s.ID, arc.Actors, rec)
	}
	if u.Lifecycle != nil {
		u.Lifecycle.Deleted(ctx, s)
	}
	_, _ = removeKeys(ctx, u.Ephemeral, s.ID, agents)
	return nil
}

// Archives reads an archived session's archive file back (the ledger and
// outbox reads of an archived session are served from it).
type Archives struct {
	Artifacts domain.ArtifactStore
	Codec     domain.ArchiveCodec
}

// ArchiveReader is what reads an archived session's archive (Archives).
type ArchiveReader interface {
	Read(ctx context.Context, s domain.Session) (domain.Archive, error)
}

// Read is session s's archive, decoded whole.
func (a Archives) Read(ctx context.Context, s domain.Session) (domain.Archive, error) {
	if s.Archive == nil {
		return domain.Archive{}, domain.NotFound("archive", s.ID)
	}
	if a.Artifacts == nil || a.Codec == nil {
		return domain.Archive{}, domain.New("unavailable.archive", "this node has no blob store to read archives from")
	}
	_, data, err := a.Artifacts.Get(ctx, s.ID, s.Archive.Ref)
	if err != nil {
		return domain.Archive{}, err
	}
	arc, err := a.Codec.Decode(bytes.NewReader(data))
	if err != nil {
		return domain.Archive{}, readArchiveError(s.ID, err)
	}
	return arc, nil
}

// readArchiveError is the refusal of a stored archive the codec could not
// read: a file of another version of the format than this node reads is
// conflict.archive_outdated (an older Arbor wrote it; the session is
// purged), anything else internal.
func readArchiveError(sessionID string, err error) error {
	var ve *domain.ArchiveVersionError
	if errors.As(err, &ve) {
		return domain.ArchiveOutdated(sessionID, ve.Found, ve.Reads).WithCause(err)
	}
	return domain.Internal("read the archive of "+sessionID, err)
}

// fromArchive is the snapshot q would have read of the session before it
// was archived, from its archive: its row as it is now (archived, with its
// record), its actors as they ended, and each part paged as the stores page
// it. An archived session has no pending wake and no live actor.
func fromArchive(row domain.Session, a domain.Archive, q domain.SnapshotQuery) domain.SessionSnapshot {
	out := domain.SessionSnapshot{Session: row, Agents: a.Actors, Head: a.Head}
	if q.Ledger {
		out.Entries = pageAfter(a.Entries, q.AfterPos, q.Limit, func(e domain.LedgerEntry) int64 { return e.Pos })
	}
	switch {
	case q.Steps && q.Ledger:
		out.Steps = q.StepsOfRows(out.Entries) // the steps of the rows read, as the stores take them
	case q.Steps:
		out.Steps = q.StepsOfRows(a.Entries) // every step, by position (the archive's rows are in position order)
	}
	if len(q.EventKinds) > 0 {
		for _, e := range a.Entries {
			if e.Entry == domain.EntryEvent && contains(q.EventKinds, e.Kind) {
				out.Events = append(out.Events, e)
			}
		}
	}
	if q.Outside {
		out.Outside = pageAfter(a.Outside, q.OutsideAfter, q.OutsideLimit, func(o domain.OutsideEntry) int64 { return o.Pos })
	}
	if q.Bindings {
		out.Bindings = a.Bindings
	}
	return out
}

// pageAfter is the rows of xs (in position order) past after, at most limit
// (0: every one).
func pageAfter[T any](xs []T, after int64, limit int, pos func(T) int64) []T {
	var out []T
	for _, x := range xs {
		if pos(x) > after {
			out = append(out, x)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	return out
}

// snapshotOf reads q, from the archive when the session is archived; admit
// judges the caller against the session's row before an archive is read.
func snapshotOf(ctx context.Context, l domain.Ledger, archives ArchiveReader, q domain.SnapshotQuery, admit func(domain.Session) error) (domain.SessionSnapshot, error) {
	snap, err := domain.SessionSnapshotOf(ctx, l, q)
	if err != nil || snap.Session.Status != domain.SessionArchived {
		return snap, err
	}
	if err := admit(snap.Session); err != nil {
		return domain.SessionSnapshot{}, err
	}
	if archives == nil {
		return domain.SessionSnapshot{}, domain.New("unavailable.archive", "this node reads no archives")
	}
	a, err := archives.Read(ctx, snap.Session)
	if err != nil {
		return domain.SessionSnapshot{}, err
	}
	return fromArchive(snap.Session, a, q), nil
}

// sessionActors is the session's actors: the kernel's rows, or, when the
// session is archived, the actors as they ended, read from its archive
// file (slower than a live read; the same decoder the ledger read uses).
func sessionActors(ctx context.Context, coord domain.Actors, archives ArchiveReader, s domain.Session) ([]domain.Agent, error) {
	if s.Status != domain.SessionArchived {
		return coord.ListAgents(ctx, s.ID)
	}
	if archives == nil {
		return nil, domain.New("unavailable.archive", "this node reads no archives")
	}
	a, err := archives.Read(ctx, s)
	if err != nil {
		return nil, err
	}
	return a.Actors, nil
}

// ArchiveFile is a session's archive file: an operator's download. An
// archived session's is its file as it is in the blob store; any other
// session's (running or closed) is written now, from the session read
// whole at one position as the archive reads it (ArchiveSession's steps 2
// and 3), and stored nowhere. A head cuts it at that position
// (domain.Archive.Prefix): a case's prefix, which an import makes a
// forkable session of on any node; the head must end a write of the
// session (req.invalid.params with the nearest otherwise). The record
// returned is the file's: its content address (Ref, the SHA-256 of the
// bytes for a file written now), size, head and time.
type ArchiveFile struct {
	Coord interface {
		domain.Sessions
		domain.Ledger
	}
	Artifacts domain.ArtifactStore
	Codec     domain.ArchiveCodec
	Lifecycle SessionLifecycle // nil: no module is asked for its export
	Clock     domain.Clock
}

// Do reads (or writes) the file of sessionID up to head (0: its head), for
// c, the caller resolved against the session: the file is the ledger whole,
// so only a caller who reads the ledger has it (Caller.ReadsLedger).
func (u ArchiveFile) Do(ctx context.Context, c domain.Caller, sessionID string, head int64) (domain.SessionArchive, []byte, error) {
	if head < 0 {
		return domain.SessionArchive{}, nil, domain.Invalid("head is a ledger position", domain.FieldDetail("head", "range.min", "a position (> 0), or 0 for the session's head"))
	}
	s, err := u.Coord.GetSession(ctx, sessionID)
	if err != nil {
		return domain.SessionArchive{}, nil, err
	}
	if _, err := callerOn(c, sessionID); err != nil {
		return domain.SessionArchive{}, nil, err
	}
	if !c.ReadsLedger() {
		return domain.SessionArchive{}, nil, c.Refuse("a session's archive file is its ledger whole: a ledger reader's")
	}
	if u.Artifacts == nil && s.Status == domain.SessionArchived || u.Codec == nil {
		return domain.SessionArchive{}, nil, domain.New("unavailable.archive", "this node has no blob store to read archives from")
	}
	if s.Status == domain.SessionArchived && s.Archive != nil {
		_, data, err := u.Artifacts.Get(ctx, s.ID, s.Archive.Ref)
		if err != nil {
			return domain.SessionArchive{}, nil, err
		}
		if head == 0 || head == s.Archive.Head {
			return *s.Archive, data, nil
		}
		a, err := u.Codec.Decode(bytes.NewReader(data))
		if err != nil {
			return domain.SessionArchive{}, nil, readArchiveError(s.ID, err)
		}
		return u.cut(a, head)
	}
	snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Ledger: true, Outside: true, Bindings: true})
	if err != nil {
		return domain.SessionArchive{}, nil, err
	}
	if snap.Head == 0 {
		return domain.SessionArchive{}, nil, domain.NotFound("archive", sessionID)
	}
	a, err := archiveOf(ctx, u.Coord, u.Lifecycle, StateDocs{Artifacts: u.Artifacts}, snap)
	if err != nil {
		return domain.SessionArchive{}, nil, err
	}
	return u.cut(a, head)
}

// cut is a's file up to head, with its record.
func (u ArchiveFile) cut(a domain.Archive, head int64) (domain.SessionArchive, []byte, error) {
	a, err := a.Prefix(head)
	if err != nil {
		return domain.SessionArchive{}, nil, err
	}
	var buf bytes.Buffer
	if err := u.Codec.Encode(&buf, a); err != nil {
		return domain.SessionArchive{}, nil, domain.Internal("write the archive of "+a.Session.ID, err)
	}
	rec := domain.SessionArchive{Ref: domain.BlobRef(buf.Bytes()), Size: int64(buf.Len()), Head: a.Head, Outcome: endedOf(a.Entries)}
	if u.Clock != nil {
		rec.At = u.Clock.Now().UTC()
	}
	return rec, buf.Bytes(), nil
}
