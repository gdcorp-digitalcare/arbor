package usecase

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The in-node consistency checker (docs/2026-12-16-design-consistency-checker.md): a
// read-only sweep of the rows the node keeps, against each other, for the
// closed and archived sessions (they are immutable, so one read is a fixed
// point), and a residue check of what an erase or a purge said it removed.
// It reports; it changes nothing.

// The bounds of one call's budget: the rows it reads from the stores.
const (
	DefaultCheckBudget = 5000
	MaxCheckBudget     = 50000
	// MaxResidueSessions bounds the sessions one residue check names.
	MaxResidueSessions = 200000
	// DefaultCheckActorCap bounds the accumulators a cursor carries: the
	// cursor travels in a query string, so a session of many actors is
	// folded in rounds of this many (domain.CheckAcc.Round).
	DefaultCheckActorCap = 13
	// MaxCheckCursorBytes bounds an encoded cursor (it rides in a query
	// string, and an edge may refuse a long one); DefaultCheckActorCap is
	// the most actors whose worst realistic accumulators fit under it.
	MaxCheckCursorBytes = 4096
	// CheckCursorMarginPercent is how much of the bound the worst realistic
	// cursor at the default cap may use: the rest is room for ids and counters
	// longer than the worst case measured.
	CheckCursorMarginPercent = 90
	// CheckCursorTargetBytes is that share of the bound.
	CheckCursorTargetBytes = MaxCheckCursorBytes * CheckCursorMarginPercent / 100
	// DefaultStaleCap bounds the owed calls a sweep's stale phase examines.
	DefaultStaleCap = 5000
	// maxCheckRound and maxCheckStalePos are the ceilings a decoded cursor's
	// counters are held to (a session of a million actors at the smallest
	// cap, and a list far past the stale cap).
	maxCheckRound    = 1 << 20
	maxCheckStalePos = 1 << 24
	// checkCursorVersion is the cursor's shape: 3 is deflated (2 was JSON, 1
	// carried every actor's accumulator).
	checkCursorVersion = 3
	// maxCheckCursorInflated bounds what a cursor may inflate to.
	maxCheckCursorInflated = 64 << 10
	// StaleOwedAfter is how long an owed lifecycle call may have been
	// attempted and still be owed before the check calls it stale.
	StaleOwedAfter = time.Hour
)

// CodeCheckRunning is the refusal of a check while another runs on this node.
const CodeCheckRunning = "conflict.check_running"

// The selectable checks (CheckCmd.Checks); every one when none is named.
const (
	CheckNameOrphans   = "orphans"
	CheckNameStale     = "stale"
	CheckNameBlobs     = "blobs"
	CheckNamePositions = "positions"
	CheckNameCounters  = "counters"
)

// CheckKinds are the sessions a sweep covers (CheckCmd.Kind): "" is both.
const (
	CheckKindClosed   = "closed"
	CheckKindArchived = "archived"
)

// ModuleChecker is the node's resource modules as the checker reaches them
// (module.SessionChecker; the root adapts the registry, as for
// PartitionEraser): the names of those that check, in order, and one's page.
type ModuleChecker interface {
	Names() []string
	CheckRows(ctx context.Context, module string, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error)
}

// ConsistencyCheck is the checker. One runs at a time on a node
// (conflict.check_running): it changes nothing, so a second would only be
// load, and the budget bounds the load. A page is stateless over its cursor,
// so the lock is held per call, never per sweep.
type ConsistencyCheck struct {
	Coord interface {
		domain.Sessions
		domain.SnapshotReader
	}
	Blobs     domain.ArtifactStore // nil: no blob is looked for
	Archives  ArchiveReader        // nil: archived sessions are skipped
	Ephemeral interface {
		StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error)
		HashGetAll(ctx context.Context, key domain.Key, now time.Time) (map[string]string, error)
		Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error)
	} // nil: no key is looked for
	Modules ModuleChecker // nil: no module checks
	Clock   domain.Clock
	// ActorCap is the most actors' accumulators a cursor carries (0:
	// DefaultCheckActorCap); a session with more is folded in rounds.
	ActorCap int
	// StaleCap is the most owed calls one sweep examines (0:
	// DefaultStaleCap); the owed list is read again from its start each
	// call, so a sweep's reads grow with the square of what it examines.
	StaleCap int
	// MaxCursorBytes bounds the cursor a call answers (0: MaxCheckCursorBytes).
	MaxCursorBytes int

	mu sync.Mutex
}

// CheckCmd is one call of the sweep.
type CheckCmd struct {
	App, Partition string
	Checks         []string // the names above; none: every one
	Kind           string   // closed, archived or "" for both
	Limit          int      // the budget in rows read (0: DefaultCheckBudget)
	After          string   // the cursor the last answer's Next gave
}

// CheckAnswer is a call's answer: what it found, what it did not look at,
// the rows it read, and Next, the cursor to continue from, absent when the
// sweep is done.
type CheckAnswer struct {
	Findings []domain.CheckFinding `json:"findings"`
	Skipped  []domain.CheckSkipped `json:"skipped"`
	Read     int                   `json:"read"`
	Next     string                `json:"next,omitempty"`
}

// checkCursor is the cursor's content (version 3): where the sweep stands,
// and for the session in hand the position, the head it was first read at
// and the accumulators.
type checkCursor struct {
	V       int                   `json:"v"`
	Phase   string                `json:"phase,omitempty"` // "" sessions, "modules", "stale"
	After   *domain.SessionCursor `json:"after,omitempty"`
	Session *checkSession         `json:"session,omitempty"`
	Mod     int                   `json:"mod,omitempty"`
	// StalePos is how many of the owed list the stale phase has read.
	StalePos int    `json:"stale_pos,omitempty"`
	ModPos   string `json:"mod_pos,omitempty"`
}

type checkSession struct {
	ID string    `json:"id"`
	At time.Time `json:"at,omitempty"` // its creation, the listing's cursor past it
	// App and Partition are the session's, for a finding made without its row
	// in hand (a cursor past the bound).
	App       string          `json:"app,omitempty"`
	Partition string          `json:"partition,omitempty"`
	Seen      bool            `json:"seen,omitempty"`
	Head      int64           `json:"head,omitempty"`
	Pos       int64           `json:"pos,omitempty"`
	Acc       domain.CheckAcc `json:"acc"`
}

const (
	phaseSessions = ""
	phaseModules  = "modules"
	phaseStale    = "stale"
)

func decodeCheckCursor(s string) (checkCursor, error) {
	if s == "" {
		return checkCursor{V: checkCursorVersion}, nil
	}
	bad := func(why string) error {
		return domain.Invalid("the cursor "+why, domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave"))
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) == 0 {
		return checkCursor{}, bad("does not decode")
	}
	// the version is the first byte, readable before anything is inflated
	if raw[0] != checkCursorVersion {
		return checkCursor{}, bad(fmt.Sprintf("is another version than this node's version %d", checkCursorVersion))
	}
	inflated, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(raw[1:])), maxCheckCursorInflated+1))
	if err != nil {
		return checkCursor{}, bad("does not decompress")
	}
	if len(inflated) > maxCheckCursorInflated {
		return checkCursor{}, bad("is larger than a cursor of this node can be")
	}
	var c checkCursor
	if err := json.Unmarshal(inflated, &c); err != nil {
		return checkCursor{}, bad("does not decode")
	}
	if c.V != checkCursorVersion {
		return checkCursor{}, bad(fmt.Sprintf("is version %d, and this node reads version %d", c.V, checkCursorVersion))
	}
	if c.Mod < 0 || c.StalePos < 0 || c.StalePos > maxCheckStalePos || (c.Phase != phaseSessions && c.Phase != phaseModules && c.Phase != phaseStale) {
		return checkCursor{}, bad("names a place this node does not have")
	}
	if cs := c.Session; cs != nil && (cs.Pos < 0 || cs.Head < 0 || cs.Acc.Round < 0 || cs.Acc.Round > maxCheckRound) {
		return checkCursor{}, bad("names a place this node does not have")
	}
	return c, nil
}

// encode is the cursor as the caller gets it: the version byte, then the
// JSON deflated, in base64url.
func (c checkCursor) encode() string {
	raw, _ := json.Marshal(c)
	var buf bytes.Buffer
	buf.WriteByte(checkCursorVersion)
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	_, _ = w.Write(raw)
	_ = w.Close()
	return base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

type checkRun struct {
	budget   int
	read     int
	findings []domain.CheckFinding
	skipped  []domain.CheckSkipped
	want     map[string]bool
}

func (r *checkRun) left() int { return r.budget - r.read }

// unreadable handles an error from one session's own data: a retryable one
// (the store could not be reached) fails the call, so a retry resumes at the
// same cursor; any other is the session's defect, a finding of the check's
// kind, and the sweep moves on to the next session.
func (r *checkRun) unreadable(s domain.Session, check, what string, err error) error {
	if domain.IsRetryable(err) {
		return err
	}
	r.findings = append(r.findings, domain.CheckFinding{Check: check, Severity: domain.CheckSeverityError, App: s.App, Partition: s.Partition, Session: s.ID,
		What: what, Detail: fmt.Sprintf("the session's data could not be read: %v", err)})
	return nil
}

// keep adds the findings whose check was asked for.
func (r *checkRun) keep(fs []domain.CheckFinding) {
	for _, f := range fs {
		name := ""
		switch f.Check {
		case domain.CheckBlob:
			name = CheckNameBlobs
		case domain.CheckPosition:
			name = CheckNamePositions
		case domain.CheckCounter:
			name = CheckNameCounters
		default:
			r.findings = append(r.findings, f)
			continue
		}
		if r.want[name] {
			r.findings = append(r.findings, f)
		}
	}
}

// Do runs one call of the sweep.
func (u *ConsistencyCheck) Do(ctx context.Context, cmd CheckCmd) (CheckAnswer, error) {
	run, cur, err := u.begin(cmd)
	if err != nil {
		return CheckAnswer{}, err
	}
	if !u.mu.TryLock() {
		return CheckAnswer{}, domain.Conflict(CodeCheckRunning, "a consistency check is running on this node; ask again when it ends")
	}
	defer u.mu.Unlock()

	for run.left() > 0 {
		var done bool
		switch cur.Phase {
		case phaseSessions:
			if !(run.want[CheckNameBlobs] || run.want[CheckNamePositions] || run.want[CheckNameCounters]) {
				done = true
			} else if done, err = u.sweepSessions(ctx, cmd, &cur, run); err != nil {
				return CheckAnswer{}, err
			}
			if done {
				cur.Phase = phaseModules
			}
		case phaseModules:
			if !run.want[CheckNameOrphans] || u.Modules == nil {
				cur.Phase = phaseStale
				continue
			}
			if done, err = u.sweepModules(ctx, cmd, &cur, run); err != nil {
				return CheckAnswer{}, err
			}
			if done {
				cur.Phase = phaseStale
			}
		default:
			if !run.want[CheckNameStale] {
				return run.answer(""), nil
			}
			if done, err = u.stale(ctx, cmd, &cur, run); err != nil {
				return CheckAnswer{}, err
			}
			if done {
				return run.answer(""), nil
			}
		}
	}
	next := cur.encode()
	bound := u.MaxCursorBytes
	if bound <= 0 {
		bound = MaxCheckCursorBytes
	}
	if len(next) > bound && cur.Session != nil {
		// the session in hand carries more than a cursor may: it is said, and
		// the sweep goes on past it
		cs := cur.Session
		run.findings = append(run.findings, domain.CheckFinding{Check: domain.CheckPosition, Severity: domain.CheckSeverityWarn, App: cs.App, Partition: cs.Partition, Session: cs.ID,
			What: "position.cursor_oversize", Detail: fmt.Sprintf("the cursor to continue checking the session is %d bytes, past the bound of %d: the rest of the session was not checked", len(next), bound)})
		run.skipped = append(run.skipped, domain.CheckSkipped{Session: cs.ID, Reason: fmt.Sprintf("its cursor is past %d bytes: skipped from here", bound)})
		cur.After = &domain.SessionCursor{CreatedAt: cs.At, ID: cs.ID}
		cur.Session = nil
		next = cur.encode()
	}
	return run.answer(next), nil
}

func (r *checkRun) answer(next string) CheckAnswer {
	out := CheckAnswer{Findings: r.findings, Skipped: r.skipped, Read: r.read, Next: next}
	if out.Findings == nil {
		out.Findings = []domain.CheckFinding{}
	}
	if out.Skipped == nil {
		out.Skipped = []domain.CheckSkipped{}
	}
	return out
}

func (u *ConsistencyCheck) begin(cmd CheckCmd) (*checkRun, checkCursor, error) {
	if cmd.Limit < 0 || cmd.Limit > MaxCheckBudget {
		return nil, checkCursor{}, domain.Invalid(fmt.Sprintf("a check reads at most %d rows a call", MaxCheckBudget), domain.FieldDetail("limit", "range", fmt.Sprintf("1 to %d", MaxCheckBudget)))
	}
	if cmd.Kind != "" && cmd.Kind != CheckKindClosed && cmd.Kind != CheckKindArchived {
		return nil, checkCursor{}, domain.Invalid("kind is closed or archived", domain.FieldDetail("kind", "invalid", "closed or archived; live sessions are listed as skipped"))
	}
	all := []string{CheckNameOrphans, CheckNameStale, CheckNameBlobs, CheckNamePositions, CheckNameCounters}
	want := map[string]bool{}
	for _, n := range cmd.Checks {
		if !slices.Contains(all, n) {
			return nil, checkCursor{}, domain.Invalid("no such check "+n, domain.FieldDetail("check", "invalid", strings.Join(all, ", ")))
		}
		want[n] = true
	}
	if len(want) == 0 {
		for _, n := range all {
			want[n] = true
		}
	}
	cur, err := decodeCheckCursor(cmd.After)
	if err != nil {
		return nil, cur, err
	}
	budget := cmd.Limit
	if budget == 0 {
		budget = DefaultCheckBudget
	}
	return &checkRun{budget: budget, want: want}, cur, nil
}

// checkHost is the kernel facts a module may ask.
type checkHost struct{ coord domain.Sessions }

func (h checkHost) OwesLifecycleCalls(ctx context.Context, id string) (bool, error) {
	calls, err := h.coord.OwedLifecycleCalls(ctx, id, 1)
	return len(calls) > 0, err
}

func (h checkHost) SessionExists(ctx context.Context, id string) (bool, error) {
	_, err := h.coord.GetSession(ctx, id)
	if domain.HasCode(err, "not_found") {
		return false, nil
	}
	return err == nil, err
}

func (u *ConsistencyCheck) sweepModules(ctx context.Context, cmd CheckCmd, cur *checkCursor, run *checkRun) (bool, error) {
	names := u.Modules.Names()
	for cur.Mod < len(names) {
		if run.left() <= 0 {
			return false, nil
		}
		name := names[cur.Mod]
		page, err := u.Modules.CheckRows(ctx, name, checkHost{u.Coord}, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, After: cur.ModPos, Budget: run.left()})
		if err != nil {
			if domain.IsRetryable(err) {
				return false, err // the cursor the caller holds resumes at this module
			}
			run.findings = append(run.findings, domain.CheckFinding{Check: domain.CheckOrphan, Severity: domain.CheckSeverityError,
				What: "orphan.module_failed", Detail: fmt.Sprintf("module %s could not be checked: %v", name, err)})
			cur.Mod, cur.ModPos = cur.Mod+1, ""
			continue
		}
		run.read += page.Read
		run.findings = append(run.findings, scoped(cmd, page.Findings)...)
		run.skipped = append(run.skipped, page.Skipped...)
		if page.Next == "" {
			cur.Mod, cur.ModPos = cur.Mod+1, ""
		} else {
			cur.ModPos = page.Next
		}
	}
	return true, nil
}

// scoped is a module's findings as a run scoped by --app and --partition
// sees them: a finding that names another app or partition is left out, and
// one that names none cannot be judged against the scope, so it stays as a
// warning that says so. An unscoped run keeps every finding as it came.
func scoped(cmd CheckCmd, fs []domain.CheckFinding) []domain.CheckFinding {
	if cmd.App == "" && cmd.Partition == "" {
		return fs
	}
	var out []domain.CheckFinding
	for _, f := range fs {
		if (f.App != "" && cmd.App != "" && f.App != cmd.App) || (f.Partition != "" && cmd.Partition != "" && f.Partition != cmd.Partition) {
			continue
		}
		if (cmd.App != "" && f.App == "") && f.Severity == domain.CheckSeverityError {
			f.Severity = domain.CheckSeverityWarn
			f.Detail += " (the row names no app, so it is not judged against --app " + cmd.App + ")"
		}
		out = append(out, f)
	}
	return out
}

// stale reports the owed lifecycle calls attempted longer ago than
// StaleOwedAfter and still owed: a call that keeps failing. The owed list is
// the kernel's own order (never attempted first, then by last attempt) and
// has no page of its own, so the phase keeps in its cursor how many it has
// read (StalePos) and reads that many again plus what the budget allows, at
// least one more. Every row it reads, the ones read again included, counts
// against the call's budget, so a long list ends a call with a cursor, and
// a call may read more than its budget by the rows before its place: the
// answer's read says what it read. The phase is done when a read comes back
// short. Since a sweep's reads grow with the square of the list, it examines
// at most StaleCap calls (DefaultStaleCap), and says in skipped when the
// list was longer. The list changes between calls (a call acknowledged
// moves the rest up), so a call may be missed by one sweep and is found by
// the next.
func (u *ConsistencyCheck) stale(ctx context.Context, cmd CheckCmd, cur *checkCursor, run *checkRun) (bool, error) {
	stop := u.StaleCap
	if stop <= 0 {
		stop = DefaultStaleCap
	}
	// one row past the cap tells a list of exactly that length from a longer one
	limit := min(stop+1, cur.StalePos+max(1, run.left()))
	calls, err := u.Coord.OwedLifecycleCalls(ctx, "", limit)
	if err != nil {
		return false, err
	}
	run.read += len(calls)
	over := len(calls) > stop
	if over {
		calls = calls[:stop]
	}
	if cur.StalePos > len(calls) {
		cur.StalePos = len(calls) // the list shrank under the cursor
	}
	fresh := calls[cur.StalePos:]
	cur.StalePos = len(calls)
	now := u.Clock.Now()
	for _, c := range fresh {
		if (cmd.App != "" && c.App != cmd.App) || (cmd.Partition != "" && c.Partition != cmd.Partition) {
			continue
		}
		if c.AttemptedAt == nil || now.Sub(*c.AttemptedAt) <= StaleOwedAfter {
			continue
		}
		run.findings = append(run.findings, domain.CheckFinding{Check: domain.CheckStale, Severity: domain.CheckSeverityError,
			App: c.App, Partition: c.Partition, Session: c.Session, What: "stale.owed_call",
			Detail: fmt.Sprintf("the %s call to module %q of session %s was last attempted %s ago and is still owed", c.Call, c.Module, c.Session, now.Sub(*c.AttemptedAt).Round(time.Second))})
	}
	if over {
		run.skipped = append(run.skipped, domain.CheckSkipped{Reason: fmt.Sprintf("the owed calls past the first %d were not examined (the cap of one sweep); the never-attempted calls sort first, so those not examined are the most recently attempted", stop)})
		return true, nil
	}
	return len(calls) < limit, nil
}

// sweepSessions checks the sessions in the listing's order (newest first)
// from the cursor, and says whether it reached the end.
func (u *ConsistencyCheck) sweepSessions(ctx context.Context, cmd CheckCmd, cur *checkCursor, run *checkRun) (bool, error) {
	for run.left() > 0 {
		if cur.Session != nil {
			s, err := u.Coord.GetSession(ctx, cur.Session.ID)
			if domain.HasCode(err, "not_found") {
				cur.Session = nil // purged since: nothing is left to check
				continue
			}
			if err != nil {
				if err := run.unreadable(domain.Session{ID: cur.Session.ID}, domain.CheckPosition, "position.unreadable", err); err != nil {
					return false, err
				}
				cur.After = &domain.SessionCursor{CreatedAt: cur.Session.At, ID: cur.Session.ID}
				cur.Session = nil
				continue
			}
			done, err := u.checkSession(ctx, s, cur, run)
			if err != nil {
				return false, err
			}
			if !done {
				return false, nil
			}
			cur.After = &domain.SessionCursor{CreatedAt: s.CreatedAt, ID: s.ID}
			cur.Session = nil
			continue
		}
		limit := min(run.left(), 25)
		f := domain.SessionFilter{App: cmd.App, Partition: cmd.Partition, Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, After: cur.After, Limit: limit}
		page, err := u.Coord.FindSessions(ctx, f)
		if err != nil {
			return false, err
		}
		run.read += len(page)
		for i, s := range page {
			switch {
			case slices.Contains(domain.LiveSessionStatuses(), s.Status):
				run.skipped = append(run.skipped, domain.CheckSkipped{Session: s.ID, Reason: "live"})
			case cmd.Kind == CheckKindClosed && s.Status != domain.SessionClosed, cmd.Kind == CheckKindArchived && s.Status != domain.SessionArchived:
			default:
				cur.Session = &checkSession{ID: s.ID, At: s.CreatedAt, App: s.App, Partition: s.Partition}
			}
			if cur.Session != nil {
				break
			}
			cur.After = &domain.SessionCursor{CreatedAt: s.CreatedAt, ID: s.ID}
			_ = i
		}
		if cur.Session == nil && len(page) < limit {
			return true, nil
		}
	}
	return false, nil
}

// checkSession checks one closed or archived session, a page of its ledger
// at a time, and says whether it finished.
func (u *ConsistencyCheck) checkSession(ctx context.Context, s domain.Session, cur *checkCursor, run *checkRun) (bool, error) {
	cs := cur.Session
	mark := len(run.findings)
	probeFailed := false
	if s.Status == domain.SessionArchived {
		return true, u.checkArchive(ctx, s, run)
	}
	for run.left() > 0 {
		limit := run.left()
		snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{s.ID}, Ledger: true, Bindings: true, AfterPos: cs.Pos, Limit: limit})
		if domain.HasCode(err, "not_found") {
			run.findings = run.findings[:mark]
			return true, nil // purged since
		}
		if err != nil {
			run.findings = run.findings[:mark]
			return true, run.unreadable(s, domain.CheckPosition, "position.unreadable", err)
		}
		if snap.Session.Status == domain.SessionArchived {
			run.findings = run.findings[:mark]
			return true, u.checkArchive(ctx, snap.Session, run)
		}
		if cs.Seen && snap.Head != cs.Head {
			run.findings = run.findings[:mark]
			run.skipped = append(run.skipped, domain.CheckSkipped{Session: s.ID, Reason: "restarted: head moved"})
			*cs = checkSession{ID: s.ID, At: cs.At, App: cs.App, Partition: cs.Partition}
			continue
		}
		cs.Seen, cs.Head = true, snap.Head
		cs.Acc.Cap = u.ActorCap
		if cs.Acc.Cap <= 0 {
			cs.Acc.Cap = DefaultCheckActorCap
		}
		last := len(snap.Entries) < limit
		probes := 0
		var has domain.BlobProbe
		if u.Blobs != nil {
			has = func(ctx context.Context, ref string) (bool, error) {
				if probeFailed {
					return true, nil // said once for the session in this call
				}
				probes++
				ok, err := u.hasState(ctx, snap.Session, ref)
				if err != nil {
					// a probe that fails for good is not judged, and said once
					if err := run.unreadable(snap.Session, domain.CheckBlob, "blob.unreadable", err); err != nil {
						return false, err
					}
					probeFailed = true
					return true, nil
				}
				return ok, nil
			}
		}
		fs, err := domain.CheckSnapshot(ctx, snap, &cs.Acc, last, has)
		if err != nil {
			return false, err
		}
		run.keep(fs)
		run.read += 1 + len(snap.Agents) + len(snap.Entries) + len(snap.Bindings) + probes
		if last && cs.Acc.Again {
			// more actors than the cap: the ledger is read again from its start
			if cs.Acc.Round == 1 {
				run.skipped = append(run.skipped, domain.CheckSkipped{Session: s.ID, Reason: fmt.Sprintf("%d actors, past the cap of %d the cursor carries: its ledger is read again for each batch", len(snap.Agents), cs.Acc.Cap)})
			}
			cs.Pos = 0
			continue
		}
		if last {
			return true, nil
		}
		cs.Pos = snap.Entries[len(snap.Entries)-1].Pos
	}
	return false, nil
}

// hasState is whether the state document ref of session s is in the blob
// store, as StateDocs reads it: its own home alone, a fork owning the
// documents its copied steps name (ForkSession copies them, F-5).
func (u *ConsistencyCheck) hasState(ctx context.Context, s domain.Session, ref string) (bool, error) {
	return u.hasBlob(ctx, s.ID, ref)
}

// hasBlob is whether the session's home holds ref; a miss is read once more
// before it is believed (the blob store is read at another instant than the
// rows that name the ref).
func (u *ConsistencyCheck) hasBlob(ctx context.Context, session, ref string) (bool, error) {
	for range 2 {
		_, err := u.Blobs.Stat(ctx, session, ref)
		if err == nil {
			return true, nil
		}
		if !domain.HasCode(err, "not_found") {
			return false, err
		}
	}
	return false, nil
}

// checkArchive checks an archived session through its archive file: the file
// is there, and the rows it holds are consistent (the same checks, over
// domain.SnapshotOfArchive). The file is read whole, so it is counted
// whole and a very large archive may pass the budget in one call.
func (u *ConsistencyCheck) checkArchive(ctx context.Context, s domain.Session, run *checkRun) error {
	if u.Archives == nil || s.Archive == nil {
		run.skipped = append(run.skipped, domain.CheckSkipped{Session: s.ID, Reason: "archived, and this node reads no archives"})
		return nil
	}
	finding := func(sev, what, format string, args ...any) {
		run.keep([]domain.CheckFinding{{Check: domain.CheckBlob, Severity: sev, App: s.App, Partition: s.Partition, Session: s.ID, What: what, Detail: fmt.Sprintf(format, args...)}})
	}
	arc, err := u.Archives.Read(ctx, s)
	switch {
	case domain.HasCode(err, "not_found"):
		run.read++
		finding(domain.CheckSeverityError, "blob.archive", "the archive file %s of the archived session is not in the blob store", s.Archive.Ref)
		return nil
	case domain.HasCode(err, domain.CodeArchiveOutdated):
		run.read++
		run.skipped = append(run.skipped, domain.CheckSkipped{Session: s.ID, Reason: "its archive is of another version of the format"})
		return nil
	case err != nil:
		run.read++
		return run.unreadable(s, domain.CheckBlob, "blob.archive_unreadable", err)
	}
	snap := domain.SnapshotOfArchive(arc)
	run.read += 1 + len(snap.Agents) + len(snap.Entries)
	if arc.Head != s.Archive.Head {
		run.keep([]domain.CheckFinding{{Check: domain.CheckPosition, Severity: domain.CheckSeverityError, App: s.App, Partition: s.Partition, Session: s.ID,
			What: "position.archive_head", Detail: fmt.Sprintf("the session row says its archive was read at head %d and the file says %d", s.Archive.Head, arc.Head)}})
	}
	fs, err := domain.CheckSnapshot(ctx, snap, &domain.CheckAcc{}, true, nil)
	if err != nil {
		return err
	}
	run.keep(fs)
	return nil
}

// ResidueCmd is what an erase or a purge answered it removed. Limit and After
// page the check over Sessions (the caller sends the whole list every call):
// After is the cursor the last answer's Next gave.
type ResidueCmd struct {
	App, Partition string
	Sessions       []string // sessions purged, and a partition's imports erased with it
	Actors         []string // the actors of a purge (PurgeSessionResult.Actors); none for an erase
	Limit          int      // the budget in rows read (0: DefaultCheckBudget)
	After          string
}

// residueCursor is where a paged residue check stands: the index of the next
// session in the list it was made over, whose length it keeps so a cursor of
// another list is refused.
type residueCursor struct {
	V int `json:"v"`
	N int `json:"n"`
	// H is a short hash of the sessions' ids: another list of the same
	// length is refused too.
	H string `json:"h"`
	I int    `json:"i"`
}

// residueListHash is the first 16 hex characters of the sha256 of the ids
// joined with newlines.
func residueListHash(ids []string) string {
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

func decodeResidueCursor(s string, ids []string) (residueCursor, error) {
	n, h := len(ids), residueListHash(ids)
	if s == "" {
		return residueCursor{V: 1, N: n, H: h}, nil
	}
	bad := func(why string) error {
		return domain.Invalid("the cursor "+why, domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave, with the same sessions"))
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return residueCursor{}, bad("does not decode")
	}
	var c residueCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.V != 1 {
		return residueCursor{}, bad("does not decode, or is another version")
	}
	if c.N != n || c.H != h || c.I < 0 || c.I > n {
		return residueCursor{}, bad("was made over another list of sessions")
	}
	return c, nil
}

// DoResidue looks, for each session the answer names, for what is left of
// it: the session's row, its blobs, its session-level keys (and its actors'
// per-actor keys when the answer named them), its owed calls but the
// purge-only one, and what each module keeps. Nothing is stored node side
// (the answer is the only record of what was removed): a call looks at the
// sessions from its cursor while its budget lasts (at least one) and answers
// the cursor of the rest, so an erase of any size is checked page by page and
// the lock is held for one page.
func (u *ConsistencyCheck) DoResidue(ctx context.Context, cmd ResidueCmd) (CheckAnswer, error) {
	if len(cmd.Sessions) > MaxResidueSessions {
		return CheckAnswer{}, domain.Invalid(fmt.Sprintf("a residue check names at most %d sessions", MaxResidueSessions), domain.FieldDetail("sessions", "range", fmt.Sprintf("at most %d", MaxResidueSessions)))
	}
	if cmd.Limit < 0 || cmd.Limit > MaxCheckBudget {
		return CheckAnswer{}, domain.Invalid(fmt.Sprintf("a check reads at most %d rows a call", MaxCheckBudget), domain.FieldDetail("limit", "range", fmt.Sprintf("1 to %d", MaxCheckBudget)))
	}
	cur, err := decodeResidueCursor(cmd.After, cmd.Sessions)
	if err != nil {
		return CheckAnswer{}, err
	}
	if !u.mu.TryLock() {
		return CheckAnswer{}, domain.Conflict(CodeCheckRunning, "a consistency check is running on this node; ask again when it ends")
	}
	defer u.mu.Unlock()

	budget := cmd.Limit
	if budget == 0 {
		budget = DefaultCheckBudget
	}
	run := &checkRun{budget: budget, want: map[string]bool{}}
	add := func(session, what, format string, args ...any) {
		run.findings = append(run.findings, domain.CheckFinding{Check: domain.CheckResidue, Severity: domain.CheckSeverityError, App: cmd.App,
			Partition: cmd.Partition, Session: session, What: what, Detail: fmt.Sprintf(format, args...)})
	}
	now := u.Clock.Now()
	start := cur.I
	for cur.I < len(cmd.Sessions) && (run.left() > 0 || cur.I == start) {
		id := cmd.Sessions[cur.I]
		cur.I++
		run.read++
		if _, err := u.Coord.GetSession(ctx, id); err == nil {
			add(id, "residue.session", "the session's row is still there")
		} else if !domain.HasCode(err, "not_found") {
			return CheckAnswer{}, err
		}
		if u.Blobs != nil {
			arts, err := u.Blobs.List(ctx, id)
			if err != nil {
				return CheckAnswer{}, err
			}
			run.read += len(arts)
			if len(arts) > 0 {
				add(id, "residue.blob", "%d blobs are still in the session's home (first: %s)", len(arts), arts[0].Ref)
			}
		}
		owed, err := u.Coord.OwedLifecycleCalls(ctx, id, 0)
		if err != nil {
			return CheckAnswer{}, err
		}
		run.read += len(owed)
		for _, c := range owed {
			if c.Call != domain.ModuleSessionPurged {
				add(id, "residue.owed", "the %s call to module %q is still owed", c.Call, c.Module)
			}
		}
		if u.Ephemeral != nil {
			for _, k := range domain.SessionKeys(id, cmd.Actors) {
				run.read++
				if present, err := u.keyPresent(ctx, k, now); err != nil {
					return CheckAnswer{}, err
				} else if present {
					add(id, "residue.key", "the ephemeral key %s is still there", k.Name)
				}
			}
		}
	}
	if start == 0 && len(cmd.Actors) == 0 && len(cmd.Sessions) > 0 {
		run.skipped = append(run.skipped, domain.CheckSkipped{Reason: "the per-actor ephemeral keys were not checked: the answer names no actors (an erase does not; they expire, and its keys_kept reports a failed delete)"})
	}
	if u.Modules != nil && cur.I > start {
		res := &domain.CheckResidueSet{App: cmd.App, Partition: cmd.Partition, Sessions: cmd.Sessions[start:cur.I]}
		for _, name := range u.Modules.Names() {
			page, err := u.Modules.CheckRows(ctx, name, checkHost{u.Coord}, domain.CheckRowsQuery{What: domain.CheckRowsResidue, Budget: len(res.Sessions) + 1, Residue: res})
			if err != nil {
				if domain.IsRetryable(err) {
					return CheckAnswer{}, err
				}
				run.findings = append(run.findings, domain.CheckFinding{Check: domain.CheckResidue, Severity: domain.CheckSeverityError, App: cmd.App, Partition: cmd.Partition,
					What: "residue.module_failed", Detail: fmt.Sprintf("module %s could not be checked: %v", name, err)})
				continue
			}
			run.read += page.Read
			run.findings = append(run.findings, page.Findings...)
			run.skipped = append(run.skipped, page.Skipped...)
		}
	}
	next := ""
	if cur.I < len(cmd.Sessions) {
		raw, _ := json.Marshal(cur)
		next = base64.RawURLEncoding.EncodeToString(raw)
	}
	return run.answer(next), nil
}

// keyPresent says whether a well-known key of the ephemeral store holds
// anything: a stream (outbox, deltas, events) with an entry, a cache value,
// a scratch hash with a field.
func (u *ConsistencyCheck) keyPresent(ctx context.Context, k domain.Key, now time.Time) (bool, error) {
	switch {
	case strings.HasPrefix(k.Name, "context:"):
		_, ok, err := u.Ephemeral.Get(ctx, k, now)
		return ok, err
	case strings.HasPrefix(k.Name, "kv:"):
		m, err := u.Ephemeral.HashGetAll(ctx, k, now)
		return len(m) > 0, err
	default:
		info, err := u.Ephemeral.StreamInfo(ctx, k, now)
		return info.Length > 0, err
	}
}
