package coding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/workspace/engine/gitws"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// What a purge erases of a workspace (docs/bugs.md, "a purge leaves a coding
// workspace's branch..."). SessionDeleted, made at an archive, removes the
// tree, the state and the rows and leaves the branch on purpose: an
// archived session may be forked or read, and the branch keeps the last
// commit reachable. Only SessionPurged may take the branch, its snapshot
// refs and the objects only they reached out of the mirror (or the refs out
// of the person's clone), and by then the rows are gone.
//
// So SessionDeleted writes, before it removes the rows, one small record of
// what the purge will need: for each workspace the repository (the mirror or
// the local clone), the tree and the branch. It is a file in the coding home
// (purge/<digest of the session>.json), not a row: the module's tables are
// the node's schema and this fact lives exactly as long as the mirror it
// names, which is under the same home and the same node (a node that shares
// a fleet refuses a workspace). The record is the one robust way to name the
// branches: gitws lists no refs, a listing by the session's short id prefix
// could meet another session's branch (ShortID keeps eight characters), and
// a person's clone under --coding-roots is not one the node can enumerate.
//
// Only a branch the module named itself (BranchOf) is recorded: a workspace
// spawned onto a branch of the person's own ({branch}) leaves that branch,
// which was never the session's to erase.
//
// A workspace on a host (remotePlace) keeps no mirror on this node (its row's
// Mirror is empty): its branch lives in the host's repository and on the
// remote it was pushed to, which Arbor neither owns nor deletes from, so the
// purge has nothing here to erase and records nothing.

// The record keeps ids, paths and names and nothing else: no path of a tree,
// no content, no credential. The archive's record has the keys session and
// refs (actor, mirror, branch, head); a purge adds purged_at when it starts
// and, on each ref, removed_at when its refs were removed.
//
// A purge of a coding session is complete only when its record is gone. The
// first prune of a mirror keeps the objects younger than the grace (a writer
// of the same mirror makes objects before it points a ref at them), so the
// record stays owed, with the time the refs were removed, until a prune
// after the grace has run and succeeded (SweepPurges, at the module's start
// and on its prune tick, by the injected clock). That prune is
// RemoveWorkspaceRefs asked again for the branch: it finds no ref and runs
// git gc --prune=<grace>, the engine's one prune. A person's clone is not
// pruned by the engine's design, so its record is gone once its refs are.

// purgeRef is what one workspace left in a repository.
type purgeRef struct {
	Actor     string    `json:"actor"`
	Mirror    string    `json:"mirror"`
	Branch    string    `json:"branch"`
	Head      string    `json:"head"`
	RemovedAt time.Time `json:"removed_at,omitzero"`
}

type purgeRecord struct {
	Session  string     `json:"session"`
	PurgedAt time.Time  `json:"purged_at,omitzero"`
	Refs     []purgeRef `json:"refs"`
}

// DefaultPurgeGrace is how young an unreachable object a purge's prune
// keeps (Deps.PurgeGrace): a writer in the same mirror makes objects before
// it points a ref at them.
const DefaultPurgeGrace = gitws.DefaultPruneGrace

// PurgeRecordTicks is how many prune ticks past the grace an owed record may
// stay before the checker reports it: the grace is the earliest the sweep
// may finish it, and a few ticks let a busy or briefly failing node catch up.
const PurgeRecordTicks = 6

func (m *Module) purgeGrace() time.Duration {
	if m.d.PurgeGrace > 0 {
		return m.d.PurgeGrace
	}
	return DefaultPurgeGrace
}

// PurgeRecordBound is how old an owed purge record may be, from the time its
// refs were removed, before the checker reports it as residue.
func (m *Module) PurgeRecordBound() time.Duration {
	return m.purgeGrace() + PurgeRecordTicks*m.d.PruneEvery
}

// PurgeRecordPath is where the session's purge record is ("" on a node with
// no git).
func (m *Module) PurgeRecordPath(session string) string {
	g := m.d.Git
	if g == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(g.Home(), "purge", hex.EncodeToString(sum[:12])+".json")
}

func (m *Module) readPurge(session string) (purgeRecord, error) {
	return readPurgeFile(m.PurgeRecordPath(session), session)
}

func readPurgeFile(p, session string) (purgeRecord, error) {
	if p == "" {
		return purgeRecord{Session: session}, nil
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return purgeRecord{Session: session}, nil
	}
	if err != nil {
		return purgeRecord{}, domain.Internal("coding: read the purge record", err)
	}
	var r purgeRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return purgeRecord{}, domain.Internal("coding: the purge record is not readable", err)
	}
	return r, nil
}

// writePurge writes the record atomically and durably.
func (m *Module) writePurge(rec purgeRecord) error {
	p := m.PurgeRecordPath(rec.Session)
	if p == "" {
		return nil
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.Internal("coding: encode the purge record", err)
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return domain.Internal("coding: make the purge record's directory", err)
	}
	fail := func(err error) error { return domain.Internal("coding: write the purge record", err) }
	f, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return fail(err)
	}
	tmp := f.Name()
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(tmp)
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fail(err)
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return fail(err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fail(err)
	}
	return nil
}

// notePurge adds the branches of ws to the session's record (a repeat adds
// nothing, and a later call with no rows leaves the record as it was).
func (m *Module) notePurge(session string, ws []Workspace) error {
	if m.PurgeRecordPath(session) == "" {
		return nil
	}
	m.purgeMu.Lock()
	defer m.purgeMu.Unlock()
	rec, err := m.readPurge(session)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, r := range rec.Refs {
		have[r.Actor] = true
	}
	changed := false
	for _, w := range ws {
		branch := w.Branch
		if branch == "" && w.State == StateForked && w.Head != "" {
			// a fork never opened has no branch on its row, but
			// SessionForkedAs made it at the fork
			branch = BranchOf(w.Session, w.Name)
		}
		if w.Mirror == "" || branch == "" || branch != BranchOf(w.Session, w.Name) || have[w.Actor] {
			continue
		}
		rec.Refs = append(rec.Refs, purgeRef{Actor: w.Actor, Mirror: w.Mirror, Branch: branch, Head: w.Head})
		have[w.Actor] = true
		changed = true
	}
	if !changed {
		return nil
	}
	sort.Slice(rec.Refs, func(i, j int) bool { return rec.Refs[i].Actor < rec.Refs[j].Actor })
	return m.writePurge(rec)
}

// Lock scope. purgeMu orders the record files' reads and writes (read,
// rewrite, delete) and is never held across git: an archive's notePurge
// waits only for a record's I/O. purgeRun serializes the purgers
// (SessionPurged and SweepPurges), which may run git for a long prune, and
// is taken by no archive. A purger reads the record, drops purgeMu, runs
// git, and merges its outcomes into a fresh read under purgeMu.

// SessionPurged erases what the session's workspaces left in their
// repositories: the branch, what a checkout saved of it and its snapshot
// refs, and, in a mirror, the remote-tracking ref a fetch of the pushed branch
// left (the remote's own branch is not the node's to erase) and the objects
// older than the grace that only they reached (gitws RemoveWorkspaceRefs; in
// a person's clone the refs alone, its remote-tracking refs being theirs).
// It is owed and retried until it succeeds, and a repeat finds nothing to do.
// The record stays, owed, until the prune after the grace (SweepPurges). A
// purge told of a session whose rows still exist and whose record was never
// written notes its branches from the rows first, so it erases them.
// purgeMirror is what SessionPurged does for a workspace's branch in the mirror:
// it notes the branches from the rows if no record exists, then erases them.
func (m *Module) purgeMirror(ctx context.Context, s module.SessionRef) error {
	if m.d.Git == nil {
		return nil
	}
	// a sweep's gc may run for long: the purge call does not wait behind it,
	// it stays owed and is told again
	if !m.purgeRun.TryLock() {
		return domain.Unavailable("a prune of this node's mirrors is running; the purge is retried", nil)
	}
	defer m.purgeRun.Unlock()
	rec, err := m.loadPurge(s.ID)
	if err != nil {
		return err
	}
	if len(rec.Refs) == 0 {
		ws, err := m.rowsOf(ctx, s.ID)
		if err != nil {
			return err
		}
		if err := m.notePurge(s.ID, ws); err != nil {
			return err
		}
		if rec, err = m.loadPurge(s.ID); err != nil {
			return err
		}
	}
	if len(rec.Refs) == 0 {
		return nil
	}
	if rec.PurgedAt.IsZero() {
		// durable before any removal: from here the sweep owes the purge
		rec.PurgedAt = m.d.Clock.Now()
		if err := m.updatePurge(rec.Session, func(r *purgeRecord) bool {
			if !r.PurgedAt.IsZero() {
				return false
			}
			r.PurgedAt = rec.PurgedAt
			return true
		}); err != nil {
			return err
		}
	}
	return m.runPurge(ctx, rec)
}

// loadPurge reads the session's record under purgeMu.
func (m *Module) loadPurge(session string) (purgeRecord, error) {
	m.purgeMu.Lock()
	defer m.purgeMu.Unlock()
	return m.readPurge(session)
}

// updatePurge reads the session's record, lets change edit it (true: write
// it back), all under purgeMu and never across git.
func (m *Module) updatePurge(session string, change func(*purgeRecord) bool) error {
	m.purgeMu.Lock()
	defer m.purgeMu.Unlock()
	rec, err := m.readPurge(session)
	if err != nil {
		return err
	}
	if change(&rec) {
		return m.writePurge(rec)
	}
	return nil
}

// SweepPurges (which waits for the purgers' lock, a background tick that may
// queue behind a purge call) takes each owed purge as far as it can: a purge whose refs a
// failure left is made again, and a record whose refs were removed more than
// the grace ago has its mirror pruned and is deleted. An archived session
// whose purge has not begun is left alone.
func (m *Module) SweepPurges(ctx context.Context) error {
	g := m.d.Git
	if g == nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(g.Home(), "purge"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return domain.Internal("coding: list the purge records", err)
	}
	m.purgeRun.Lock()
	defer m.purgeRun.Unlock()
	var first error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		m.purgeMu.Lock()
		rec, err := readPurgeFile(filepath.Join(g.Home(), "purge", e.Name()), "")
		m.purgeMu.Unlock()
		if err == nil && (rec.PurgedAt.IsZero() || rec.Session == "") {
			continue
		}
		if err == nil {
			err = m.runPurge(ctx, rec)
		}
		if err != nil {
			m.d.Logger.WarnContext(ctx, "coding: an owed purge could not be completed", slog.String("file", e.Name()), slog.Any("error", err))
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// runPurge does what rec still owes, with purgeRun held and purgeMu not
// (git runs here, and may prune for long). A ref whose branch is removed is
// marked, and dropped once the prune after the grace has run; the outcomes
// are merged into a fresh read of the record under purgeMu.
func (m *Module) runPurge(ctx context.Context, rec purgeRecord) error {
	g := m.d.Git
	now := m.d.Clock.Now()
	grace := m.purgeGrace()
	done := map[string]bool{}         // actor: nothing left to do
	removed := map[string]time.Time{} // actor: refs removed at
	var failure error
	for _, r := range rec.Refs {
		if failure != nil {
			break
		}
		if !r.RemovedAt.IsZero() && now.Sub(r.RemovedAt) < grace {
			continue
		}
		if _, err := os.Stat(r.Mirror); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// not knowing is not absence: the record stays owed
			failure = domain.Internal("coding: the purged workspace's repository could not be read", err)
			continue
		} else if err != nil {
			// the repository is gone (an operator removed it): nothing of
			// the session's is left in it
			m.d.Logger.InfoContext(ctx, "coding: a purged workspace's repository is gone, nothing to erase",
				slog.String("session", rec.Session), slog.String("workspace", r.Actor), slog.String("branch", r.Branch))
			done[r.Actor] = true
			continue
		}
		if m.d.BeforePrune != nil {
			m.d.BeforePrune(ctx, r.Mirror)
		}
		out, err := g.RemoveWorkspaceRefs(ctx, r.Mirror, r.Branch, gitws.PruneOptions{Grace: grace})
		if err != nil {
			failure = err
			continue
		}
		m.d.Logger.InfoContext(ctx, "coding: a purged workspace's branch and snapshots were erased",
			slog.String("session", rec.Session), slog.String("workspace", r.Actor), slog.String("branch", r.Branch),
			slog.Int("refs", len(out.Refs)), slog.Bool("pruned", out.Pruned), slog.Int("objects", out.Objects),
			slog.Bool("again_after_grace", !r.RemovedAt.IsZero()), slog.Duration("took", out.Took.Round(time.Millisecond)))
		if out.Pruned && r.RemovedAt.IsZero() {
			removed[r.Actor] = now
		} else {
			// pruned again after the grace, or a clone with nothing to prune
			done[r.Actor] = true
		}
	}
	m.purgeMu.Lock()
	defer m.purgeMu.Unlock()
	cur, err := m.readPurge(rec.Session)
	if err != nil {
		return err
	}
	var left []purgeRef
	for _, r := range cur.Refs {
		if done[r.Actor] {
			continue
		}
		if at, ok := removed[r.Actor]; ok {
			r.RemovedAt = at
		}
		left = append(left, r)
	}
	cur.Refs = left
	if len(left) == 0 {
		if err := os.Remove(m.PurgeRecordPath(rec.Session)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return domain.Internal("coding: remove the purge record", err)
		}
		return failure
	}
	if err := m.writePurge(cur); err != nil {
		return err
	}
	return failure
}

// purgeLeft says how an owed record stands for the checker: "" when the
// session has none or it is within its bound.
func (m *Module) purgeLeft(session string) (string, error) {
	rec, err := m.readPurge(session)
	if err != nil || rec.PurgedAt.IsZero() || len(rec.Refs) == 0 {
		return "", err
	}
	since := rec.PurgedAt
	for _, r := range rec.Refs {
		if !r.RemovedAt.IsZero() && r.RemovedAt.After(since) {
			since = r.RemovedAt
		}
	}
	if m.d.Clock.Now().Sub(since) <= m.PurgeRecordBound() {
		return "", nil
	}
	return fmt.Sprintf("an owed purge record of %d branch(es) since %s", len(rec.Refs), since.UTC().Format(time.RFC3339)), nil
}
