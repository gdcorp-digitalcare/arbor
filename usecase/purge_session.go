package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PurgeSession removes a closed or archived session and what it owns
// everywhere (docs/2026-10-04-design-archive.md §4 "Purge"): an operator's action (the
// route table says so; DELETE /v1/admin/sessions/{id}, `arbor admin session
// purge`) and the retention sweep's (ApplyRetention, purge_after). A closed
// session may be purged without archiving it first.
//
// In order, so that a failure leaves something a second call finishes:
//
//  1. the session must be closed or archived (domain.CodeSessionOpen
//     otherwise: terminate it first), and the modules done with it (Drain:
//     an outbound target still delivering refuses, retryably, with nothing
//     removed);
//  2. what the session cost is recorded (Spend: the catalog's spend
//     record, which outlives the purge, and which no later sweep can
//     record once the row is gone); a failure stops here, retryably, with
//     nothing of the session removed;
//  3. the session's keys in the ephemeral store are removed (every
//     well-known key of the session and its agents, domain.SessionKeys; an
//     archived session's actors are its archive file's, Codec, and an
//     archive the blob store no longer holds names none but the session's
//     own keys), whatever its state; a failure stops here,
//     with nothing of the session removed (they are removed once more
//     after step 4, best effort, for a delivery in flight that re-created
//     a stream in between);
//  4. the kernel removes its rows and its row in one transaction
//     (Sessions.DeleteSession), owing every module the session's app used
//     its SessionDeleted in the same transaction (domain.LifecycleCall);
//  5. the owed calls are made (Lifecycle.Deleted, with the purge-only
//     session_purged to every module that implements module.SessionPurger,
//     the answers in Modules: a module's failure is
//     logged and the call stays owed, made again on the node's sweep,
//     never this call's; a node that stops here loses nothing);
//  6. its spans and log records leave the node's trace store (Traces: the
//     fleet's shared store, and the node's own memory). Telemetry has no
//     owed-work row to retry it from, so a failure fails nothing: the
//     answer says so (TracesError), and a second call, which finds no
//     session, erases them again;
//  7. its home in the blob store goes (exchanges, large tool results,
//     uploads, the artifacts module's content, the archive file). A
//     failure here is returned; the session is already gone, and a second
//     call, which finds no session, removes the blobs again.
//
// A session that does not exist is no error: Purged is false, and steps 6
// and 7 still run (a purge that stopped there is finished by the next
// call).
type PurgeSession struct {
	Coord interface {
		domain.Sessions
		domain.Actors
	}
	Artifacts domain.ArtifactStore // nil: no blobs to remove
	Ephemeral interface {
		Del(context.Context, domain.Key) error
	} // nil: no keys to remove
	Lifecycle SessionLifecycle // nil tells no one
	// Forget drops what a read keeps of the session (the activity books,
	// ActivityBooks.Forget); nil keeps nothing to drop
	Forget func(sessionID string)
	// Codec reads an archived session's archive file, for the actors whose
	// keys go; nil: an archived session's actors' keys are not named.
	Codec domain.ArchiveCodec
	// Drain says whether the modules are done with the session; nil waits
	// for nothing.
	Drain SessionDrain
	// Spend records the session's spend before its rows go (idempotent on
	// the session); nil records nothing.
	Spend SpendRecorder
	// Traces erases the session's spans and records from the node's trace
	// store once its rows are gone; nil erases none.
	Traces TraceEraser
}

// TraceEraser removes a session's spans and log records, and its agents',
// from a trace store (telemetry.TraceWriter's EraseSession): what a purge
// calls after the kernel's rows are gone.
type TraceEraser interface {
	EraseSession(ctx context.Context, sessionID string, agentIDs []string) error
}

// SpendRecorder records an ended session's spend into the catalog's spend
// record (catalog.Spend), idempotent on the session id: what a purge
// writes before it deletes, so what the session cost survives it.
type SpendRecorder interface {
	RecordSpend(ctx context.Context, s domain.Session) error
}

// PurgeSessionResult says what went: whether the kernel removed a session
// (false when there was none), how many blobs left the blob store, how
// many ephemeral keys were removed (whether or not they existed), and
// whether the trace store erased the session's spans and records (false
// when the node has none to erase from, or the erase failed: TracesError
// says why, and a second purge erases them).
type PurgeSessionResult struct {
	Purged       bool
	Blobs        int
	Keys         int
	TracesErased bool
	TracesError  string
	// KeysError, when set, says which of the session's per-actor keys were
	// not removed and why (the purge went on: the session is gone).
	KeysError string
	// Actors are the ids of the actors whose per-actor keys the purge removed
	// (domain.SessionKeys of them): what a residue check looks for. Empty
	// when the session was already gone, or its actors could not be named
	// (KeysError says so).
	Actors []string
	// Modules is what each module that keeps data for a purged session
	// (module.SessionPurger) answered the purge-only call, by name: the
	// ones that failed stay owed and are told again by the node's sweep.
	// A lifecycle that cannot say (the owed calls unreadable, or one that
	// reports none) is one failed outcome of the lifecycle itself, owed and
	// not confirmed; empty when the node has no lifecycle.
	Modules []domain.ModuleOutcome
}

// Do purges the session, for c, the caller resolved against it (an
// operator at the route, the node's service in the retention sweep); a
// session already gone has no caller to resolve against it, and c is then
// the caller's own (the edge's App("")): only the blobs are swept.
func (u PurgeSession) Do(ctx context.Context, c domain.Caller, sessionID string) (PurgeSessionResult, error) {
	return u.do(ctx, c, sessionID, false)
}

// Force purges the session as Do does, but a module still owed work for it
// (an outbound target with entries left) drops what it owes, recording the
// drop on its log, instead of refusing (SessionDrain with force): an
// operator's "drop what is left and go" (?force=true, --force).
func (u PurgeSession) Force(ctx context.Context, c domain.Caller, sessionID string) (PurgeSessionResult, error) {
	return u.do(ctx, c, sessionID, true)
}

func (u PurgeSession) do(ctx context.Context, c domain.Caller, sessionID string, force bool) (PurgeSessionResult, error) {
	if sessionID == "" {
		return PurgeSessionResult{}, domain.Invalid("a session id is required", domain.FieldDetail("session", "required", "the session to purge"))
	}
	var res PurgeSessionResult
	s, err := u.Coord.GetSession(ctx, sessionID)
	if domain.HasCode(err, "not_found") {
		u.forget(sessionID)
		u.traces(ctx, &res, sessionID, nil)
		res.Blobs, err = u.blobs(ctx, sessionID)
		return res, err
	}
	if err != nil {
		return res, err
	}
	if _, err := callerOn(c, sessionID); err != nil {
		return res, err
	}
	if s.Status != domain.SessionClosed && s.Status != domain.SessionArchived {
		return res, domain.SessionOpen(s.ID, s.Status)
	}
	if u.Drain != nil {
		if err := u.Drain.Drained(ctx, s, force); err != nil {
			return res, err
		}
	}
	if u.Spend != nil {
		if err := u.Spend.RecordSpend(ctx, s); err != nil {
			return res, domain.Unavailable(fmt.Sprintf("session %s is not purged: its spend is not recorded (purge it again)", s.ID), err)
		}
	}
	agents, keysErr, err := u.actors(ctx, s)
	if err != nil {
		return res, err
	}
	res.KeysError = keysErr
	for _, a := range agents {
		res.Actors = append(res.Actors, a.ID)
	}
	if res.Keys, err = removeKeys(ctx, u.Ephemeral, s.ID, agents); err != nil {
		return res, err
	}
	res.Purged, err = u.Coord.DeleteSession(ctx, s.ID)
	if err != nil {
		return res, err
	}
	u.forget(s.ID)
	if res.Purged && agents != nil {
		// A delivery of the session's last outbox entries that was in
		// flight when the keys went (the pump read its backlog, then
		// appended) re-created a stream the first pass had just removed.
		// Remove the keys once more, now that no row of the session is
		// left to deliver from. Best effort: the first pass is the one
		// that must succeed, a retry can no longer name the actors, and a
		// stream left by a delivery that lands later still expires with
		// its TTL (Config.StreamTTL, an hour by default).
		_, _ = removeKeys(ctx, u.Ephemeral, s.ID, agents)
	}
	if res.Purged && u.Lifecycle != nil {
		if p, ok := u.Lifecycle.(SessionPurging); ok {
			res.Modules = p.Purged(ctx, s)
		} else {
			u.Lifecycle.Deleted(ctx, s)
			// this lifecycle cannot say what the modules answered the
			// purge-only call: it is owed and not confirmed, never nothing
			res.Modules = []domain.ModuleOutcome{{Module: domain.LifecycleOutcomeModule, Error: "the purge-only call is owed, not confirmed: this node's lifecycle does not report what the modules answered"}}
		}
	}
	u.traces(ctx, &res, s.ID, agents)
	res.Blobs, err = u.blobs(ctx, s.ID)
	return res, err
}

func (u PurgeSession) forget(sessionID string) {
	if u.Forget != nil {
		u.Forget(sessionID)
	}
}

// traces erases the session's spans and records (u.Traces nil: none), a
// failure reported in res, never returned.
func (u PurgeSession) traces(ctx context.Context, res *PurgeSessionResult, sessionID string, agents []domain.Agent) {
	if u.Traces == nil {
		return
	}
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	if err := u.Traces.EraseSession(ctx, sessionID, ids); err != nil {
		res.TracesError = fmt.Sprintf("session %s's spans and log records are not erased from the trace store (purge it again to erase them): %v", sessionID, err)
		return
	}
	res.TracesErased = true
}

// actors is the session's actors, whose keys go: the kernel's rows of a
// closed session; an archived session's from its archive file. When the
// node reads no archives, or the file is gone, the actors cannot be named
// and the purge goes on, saying which keys stay (the second result). A file of another
// version than this node reads (conflict.archive_outdated, which tells the
// operator to purge the session) is not decoded: the ids of its actors are
// read from it by archive.ActorIDs, which any version answers, so their
// keys go all the same. A file that cannot even be read so does not stop
// the purge, which the operator was told to run: the second result says
// which keys stay and why.
func (u PurgeSession) actors(ctx context.Context, s domain.Session) ([]domain.Agent, string, error) {
	if s.Status != domain.SessionArchived {
		agents, err := u.Coord.ListAgents(ctx, s.ID)
		return agents, "", err
	}
	if s.Archive == nil {
		// an archived session with no archive record: no store sets one
		// without the other (ArchiveSession writes both), so none is met
		return nil, "", nil
	}
	if u.Artifacts == nil || u.Codec == nil {
		return nil, keysStay(s.ID, "this node reads no archives (it has no blob store or no archive codec), so the session's actors cannot be named"), nil
	}
	arc, err := (Archives{Artifacts: u.Artifacts, Codec: u.Codec}).Read(ctx, s)
	if domain.HasCode(err, "not_found") {
		return nil, keysStay(s.ID, "the archive file is gone, so the session's actors cannot be named"), nil
	}
	if domain.HasCode(err, domain.CodeArchiveOutdated) {
		_, data, gerr := u.Artifacts.Get(ctx, s.ID, s.Archive.Ref)
		if gerr != nil {
			return nil, "", gerr
		}
		ids, ierr := u.Codec.ActorIDs(bytes.NewReader(data))
		if ierr != nil {
			return nil, keysStay(s.ID, fmt.Sprintf("its archive is of another version and its actors cannot be read from it (%v)", ierr)), nil
		}
		agents := make([]domain.Agent, 0, len(ids))
		for _, id := range ids {
			agents = append(agents, domain.Agent{ID: id})
		}
		return agents, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return arc.Actors, "", nil
}

// keysStay is the answer (PurgeSessionResult.KeysError) of a purge that went
// on without naming the session's actors: which keys stay and for how long.
// The outbox and delta streams expire (Config.StreamTTL, runtime/pump.go,
// runtime/turn.go); the context cache and the scratch hash are written with
// an expiry only when the agent has a lifetime left or the behavior gives
// one (loop/history.go writeContextCache, script/vm.go scratch.set), so they
// can stay.
func keysStay(sessionID, why string) string {
	return fmt.Sprintf("session %s's per-actor keys are not removed: %s; the outbox and delta streams expire an hour after their last write (Config.StreamTTL), but the context cache (context:<actor>) and the scratch hash (kv:<actor>) can have no expiry and stay until removed", sessionID, why)
}

func (u PurgeSession) blobs(ctx context.Context, sessionID string) (int, error) {
	if u.Artifacts == nil {
		return 0, nil
	}
	n, err := u.Artifacts.DeleteSession(ctx, sessionID)
	if err != nil {
		return n, fmt.Errorf("session %s is purged but its blobs are not (purge it again to remove them): %w", sessionID, err)
	}
	return n, nil
}

// removeKeys removes a session's well-known ephemeral keys (e nil: none).
func removeKeys(ctx context.Context, e interface {
	Del(context.Context, domain.Key) error
}, sessionID string, agents []domain.Agent) (int, error) {
	if e == nil {
		return 0, nil
	}
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	n := 0
	for _, k := range domain.SessionKeys(sessionID, ids) {
		if err := e.Del(ctx, k); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RetentionBatch bounds how many sessions of one app one ApplyRetention
// pass archives, and how many it purges; the next pass takes the rest.
const RetentionBatch = 100

// ApplyRetention is the node's sweep of each app's retention
// (domain.RetentionSettings): every session of an app with
// retention.archive_after set, closed longer ago than that, is archived
// (ArchiveSession); every archived session of an app with
// retention.purge_after set, archived longer ago than that, is purged
// (PurgeSession), a replay's archive with the rest. A closed replay is
// archived at once, whatever the app keeps (model.md §2.12 "Replays").
// Settings are read live, every pass. One app's or one
// session's failure does not stop the others; the errors are returned
// together, and the next pass tries again.
type ApplyRetention struct {
	Catalog interface {
		ListReleases(ctx context.Context, app string) ([]catalog.Release, error)
		GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error)
	}
	Coord   domain.Sessions
	Archive ArchiveSession
	Purge   PurgeSession
	Clock   domain.Clock
}

// retentionCaller is the sweep's caller at session s: the identity it runs
// as (the node's service), resolved against the session row it found.
func retentionCaller(ctx context.Context, s domain.Session) domain.Caller {
	c := domain.SessionCaller(domain.IdentityFrom(ctx), s)
	c.AnonymousOK = domain.ParamsOf(s).Anonymous
	return c
}

// RetentionResult is one pass: the sessions archived and purged, by app,
// and the purged sessions whose purge left something behind, by app: those
// whose per-actor keys stay (PurgeSessionResult.KeysError: nothing a second
// purge does removes them) and those whose spans and records the trace
// store did not erase (PurgeSessionResult.TracesError: the session is gone,
// so no later pass purges it again).
type RetentionResult struct {
	Archived   map[string]int
	Purged     map[string]int
	KeysKept   map[string][]string
	TracesKept map[string][]string
}

// Do runs one pass.
func (u ApplyRetention) Do(ctx context.Context) (RetentionResult, error) {
	res := RetentionResult{Archived: map[string]int{}, Purged: map[string]int{}, KeysKept: map[string][]string{}, TracesKept: map[string][]string{}}
	releases, err := u.Catalog.ListReleases(ctx, "")
	if err != nil {
		return res, err
	}
	seen := map[string]bool{}
	var apps []string
	for _, r := range releases {
		if !seen[r.App] {
			seen[r.App] = true
			apps = append(apps, r.App)
		}
	}
	sort.Strings(apps)
	now := u.Clock.Now()
	var errs []error
	for _, app := range apps {
		// a replay is archived when it ends (model.md §2.12 "Replays"),
		// whatever the app keeps of its own sessions
		replays, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionClosed, Kind: domain.SessionReplay, Limit: RetentionBatch})
		if err != nil {
			errs = append(errs, fmt.Errorf("retention of %s: %w", app, err))
		}
		for _, s := range replays {
			a, err := u.Archive.Do(ctx, retentionCaller(ctx, s), s.ID)
			if err != nil {
				errs = append(errs, fmt.Errorf("retention of %s: archive replay %s: %w", app, s.ID, err))
				continue
			}
			if a.Archived {
				res.Archived[app]++
			}
		}
		settings, err := u.Catalog.GetAppSettings(ctx, app)
		if domain.HasCode(err, "not_found") {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("retention of %s: %w", app, err))
			continue
		}
		if keep, ok := settings.ArchiveAfterFor(); ok {
			old, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionClosed, ClosedBefore: now.Add(-keep), Limit: RetentionBatch})
			if err != nil {
				errs = append(errs, fmt.Errorf("retention of %s: %w", app, err))
			}
			for _, s := range old {
				a, err := u.Archive.Do(ctx, retentionCaller(ctx, s), s.ID)
				if err != nil {
					errs = append(errs, fmt.Errorf("retention of %s: archive %s: %w", app, s.ID, err))
					continue
				}
				if a.Archived {
					res.Archived[app]++
				}
			}
		}
		if keep, ok := settings.PurgeAfterFor(); ok {
			old, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionArchived, ArchivedBefore: now.Add(-keep), Kind: domain.SessionKindAny, Limit: RetentionBatch})
			if err != nil {
				errs = append(errs, fmt.Errorf("retention of %s: %w", app, err))
			}
			for _, s := range old {
				p, err := u.Purge.Do(ctx, retentionCaller(ctx, s), s.ID)
				if err != nil {
					errs = append(errs, fmt.Errorf("retention of %s: purge %s: %w", app, s.ID, err))
					continue
				}
				if p.Purged {
					res.Purged[app]++
				}
				// the session is gone, so no later pass purges it again: what its
				// purge left is told here, as an erase of a partition tells it
				if p.KeysError != "" {
					res.KeysKept[app] = append(res.KeysKept[app], s.ID)
				}
				if p.TracesError != "" {
					res.TracesKept[app] = append(res.TracesKept[app], s.ID)
				}
			}
		}
	}
	return res, errors.Join(errs...)
}
