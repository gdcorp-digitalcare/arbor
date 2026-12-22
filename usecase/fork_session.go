package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ForkSession forks a session at a ledger position (model.md §2.12): the
// origin's rows up to At are copied into a new session whose tools run in
// the mode the caller picks. The fork is running, or closed when every
// actor it copies had closed by At (domain.PlanFork); the result is the
// session as the store wrote it, so it says which. Only operators fork (the
// route table's declaration); the use case asks the caller it is given to
// read the origin. The fork's subject grants go to the forking subject.
//
// A plain fork is a development and evaluation feature: a node not in
// development mode (Dev, the node's --dev) refuses it with auth.forbidden,
// whatever the token says. A replay (Replay) is admitted on any node: its
// kind is domain.SessionReplay (the origin and the position are its
// ForkedFrom), so it is left out of the everyday session list and the
// stats, and is archived when it ends (the retention sweep,
// ApplyRetention).
//
// A fork may name a revision or a label of the origin's app (Revision,
// Label; at most one): it then runs that revision's definition, pinned
// through Pins as a session of that revision would be, admitted only when
// every actor it copies still has its definition there (forkCompatible:
// conflict.fork_incompatible otherwise). Who answers its calls is its
// table of intercepts (Intercepts, domain.CheckIntercepts against the
// definition it runs; model.md §2.12 "Intercepts"): with none, its model
// live and its tools from the origin's record; a model row recorded makes
// it a replay, which branches at the first request the record does not
// hold (strict ends the fork there).
//
// The use case allocates every id (the session's, one per origin agent, one
// per origin subscription) so a fork never collides with its origin or
// another fork, writes params.fork (domain.ForkParams) over the origin's
// params (or the revision's). Agent state is a snapshot, not journaled per
// step, so each agent starts from the origin's current state; its status is
// the one it had at At (parked when its last park event at or before At
// parked it; domain.PlanFork).
type ForkSession struct {
	Coord interface {
		domain.Sessions
		domain.Actors
		domain.Bindings
		domain.Ledger
	}
	Clock domain.Clock
	IDs   domain.IDGen
	Dev   bool
	// Lifecycle is told of the fork once it stands, so the resource
	// modules the session uses decide what the fork sees; nil tells no one.
	Lifecycle SessionLifecycle
	// Pins pins a revision for a fork onto one (CreateSession); nil: a
	// fork naming a revision or a label is unavailable.
	Pins ForkPinner
	// ModelAPIs lists the model APIs the node has a provider for: what an
	// overlaid model may name (nil, or empty: domain.BuiltinModelAPIs).
	ModelAPIs func() []string
	// Faults arms the fork's kernel rows (kernel:<fault>) with the node's
	// chaos decorator before the fork is written; nil (a node not --dev)
	// refuses a kernel row unavailable.intercept.
	Faults domain.KernelFaults
	// States reads the state documents the origin's steps name: each copied
	// actor starts from its state at the point (domain.StatesForFork), and a
	// document no home holds refuses the fork (not_found.state), never the
	// origin's current state in its place.
	States StateDocs
	// MaxBlobs is the most blobs a fork copies (0: MaxForkBlobs).
	MaxBlobs int
}

// ForkSessionCmd is one fork.
type ForkSessionCmd struct {
	// At is the end of a write of the session (LedgerEntry.ForkPoint),
	// inclusive. 0 is admitted for a replay (a model row recorded): the
	// end of the session's first write, its creation.
	At int64
	// Revision or Label (at most one) names the revision of the origin's
	// app the fork runs; neither: the origin's.
	Revision int
	Label    string
	// Replay forks as a replay: admitted outside development mode.
	Replay bool
	// Intercepts is the fork's table (domain.Intercept: a cutpoint and
	// the mode that answers it), recorded as params.intercepts; none: the
	// model live, the tools recorded. Seed seeds its randomness
	// (params.seed: fuzz and the sandbox's Math.random repeat under it);
	// Scenario steers its generated answers (params.scenario).
	Intercepts []domain.Intercept
	Seed       *int64
	Scenario   string
	// Overlay is put over the document of the revision the fork runs (the
	// named one, or the origin's own: its pointers keep the origin's
	// pins, OverOrigin) and the fork pins what that resolves to
	// (CreateSession.PinFork; model.md §2.12 "An overlay"); empty: none.
	Overlay domain.Overlay
	// Resolutions is prompt pointers resolved before the fork (an evals
	// run's): pinned as given, never read again.
	Resolutions domain.PromptResolutions
	// Until bounds how far past At the fork may go: a session stop on
	// steps at the steps the fork carries plus Until.Steps, written with
	// the fork (domain.ForkCmd.Caps; "An until"); zero: none.
	Until domain.Until
}

// ForkSessionResult is the fork and its agents: origin agent id → fork
// agent id, for the agents the fork copied.
type ForkSessionResult struct {
	Session domain.Session
	Agents  map[string]string
}

// forkDevOnly is why a fork is refused outside development mode.
const forkDevOnly = "forking is a development and evaluation feature (--dev)"

// Do runs the use case.
func (u ForkSession) Do(ctx context.Context, c domain.Caller, cmd ForkSessionCmd) (ForkSessionResult, error) {
	if !u.Dev && !cmd.Replay {
		return ForkSessionResult{}, domain.New(domain.CodeForbidden, forkDevOnly)
	}
	id := c.Identity
	var details []domain.Detail
	replay := domain.Intercepts(cmd.Intercepts).Replays()
	if cmd.At < 0 || cmd.At == 0 && !replay {
		details = append(details, domain.FieldDetail("at", "range.min", "a ledger position (> 0) is required"))
	}
	if cmd.Revision < 0 {
		details = append(details, domain.FieldDetail("revision", "range", "a revision is a positive integer"))
	}
	if cmd.Revision > 0 && cmd.Label != "" {
		details = append(details, domain.FieldDetail("label", "exclusive", "name a revision or a label, not both"))
	}
	if d := labelDetail(cmd.Label); d != nil {
		details = append(details, *d)
	}
	details = append(details, cmd.Until.Details()...)
	if len(details) > 0 {
		return ForkSessionResult{}, domain.Invalid("invalid fork", details...)
	}
	origin, err := callerSession(c)
	if err != nil {
		return ForkSessionResult{}, err
	}
	if !c.ReadsLedger() {
		return ForkSessionResult{}, c.Refuse("forking reads the session whole: an operator's")
	}
	// At must end a write of the origin; the store refuses any other
	// position in the fork's own transaction, with the nearest write ends
	// (domain.ErrForkPosition)
	if cmd.At == 0 {
		// a replay from the start: the end of the session's first write
		if cmd.At, err = firstWriteEnd(ctx, u.Coord, origin.ID); err != nil {
			return ForkSessionResult{}, err
		}
	}
	agents, err := u.Coord.ListAgents(ctx, origin.ID)
	if err != nil {
		return ForkSessionResult{}, err
	}
	// a fork is placed with its origin (domain.PlacedWith): its copy is
	// written beside the origin's rows
	newID, err := domain.PlacedID(domain.PlacementOf(origin.ID), u.IDs.NewID())
	if err != nil {
		return ForkSessionResult{}, err
	}
	fc := domain.ForkCmd{From: origin.ID, At: cmd.At, NewID: newID, AgentIDs: map[string]string{},
		BindingIDs: map[string]string{}, States: map[string]json.RawMessage{}, By: id.Subject}
	if fc.By == "" {
		fc.By = string(id.Audience)
	}
	for _, a := range agents {
		fc.AgentIDs[a.ID] = domain.PlacedIDs(u.IDs, newID).NewID()
	}
	binds, err := u.Coord.ListBindings(ctx, origin.ID)
	if err != nil {
		return ForkSessionResult{}, err
	}
	for _, b := range binds {
		fc.BindingIDs[b.ID] = domain.PlacedIDs(u.IDs, newID).NewID()
	}
	// which actors the fork copies is known from the origin (the roots and
	// every child spawned at or before At, domain.ForkCopies), read before
	// the write: once the store's fork stands nothing else is read, so a
	// fork that exists is never reported as failed and a retry never forks
	// again
	spawnRows, err := u.Coord.LedgerEvents(ctx, origin.ID, []string{domain.LedgerEventSpawn, domain.LedgerEventInstanceOpened}, 0, 0)
	if err != nil {
		return ForkSessionResult{}, err
	}
	spawns := make(map[string]int64, len(spawnRows))
	for _, e := range spawnRows {
		if child := domain.CreatedAgent(string(e.Kind), e.Payload); child != "" {
			spawns[child] = e.Pos
		}
	}
	copied := domain.ForkCopies(agents, spawns, cmd.At)
	// each copied actor starts from its state at the point, read from its
	// own ledger and the origin's home (domain.StatesForFork), before the
	// write as everything else the fork reads
	if fc.States, err = domain.StatesForFork(ctx, u.Coord, origin.ID, copiedAgents(agents, copied), cmd.At, func(h string) (json.RawMessage, bool, error) {
		return u.States.Read(ctx, origin, h)
	}); err != nil {
		return ForkSessionResult{}, err
	}
	// what the origin's rows up to the point name (the blobs the fork will own,
	// the steps it carries), in the one read of the ledger the fork makes
	scan, err := ScanFork(ctx, u.Coord, origin.ID, cmd.At)
	if err != nil {
		return ForkSessionResult{}, err
	}
	scan.AddStates(fc.States)
	mark := domain.ForkParams{From: origin.ID, At: cmd.At, Label: cmd.Label, Replay: cmd.Replay}
	base, manifest := origin.Params, origin.Manifest
	if cmd.Revision > 0 || cmd.Label != "" || !cmd.Overlay.Empty() {
		if u.Pins == nil {
			return ForkSessionResult{}, domain.New("unavailable.fork_revision", "this node does not fork onto a revision")
		}
		pin, err := pinFork(ctx, u.Pins, origin, ForkPinCmd{Revision: cmd.Revision, Label: cmd.Label, ForkID: fc.NewID,
			Overlay: cmd.Overlay, Resolutions: cmd.Resolutions})
		if err != nil {
			return ForkSessionResult{}, err
		}
		if err := forkCompatible(origin, pin.Definition, agents, copied); err != nil {
			return ForkSessionResult{}, err
		}
		def := pin.Definition
		fc.Definition, base, manifest = &def, def.Params, def.Manifest
		if cmd.Revision > 0 || cmd.Label != "" {
			mark.Revision = pin.Revision // a fork onto a revision; an overlay alone stays on the origin's
		}
	}
	var m domain.Manifest
	if len(cmd.Intercepts) > 0 && len(manifest) > 0 {
		if m, err = domain.ParseManifest(manifest); err != nil {
			return ForkSessionResult{}, err
		}
	}
	// the table is checked against the definition the fork runs
	if err := domain.CheckIntercepts(cmd.Intercepts, m, true, u.Faults != nil); err != nil {
		return ForkSessionResult{}, err
	}
	// the overlay went into the pin (PinFork); the mark records it
	if !cmd.Overlay.Empty() {
		mark.Overlay = cmd.Overlay
	}
	if cmd.Until.Set() {
		// the stop is at the steps the fork carries (its meter: the
		// origin's committed through At, domain.PlanFork) plus N
		fc.Caps = []domain.Cap{cmd.Until.Cap(scan.Steps)}
		until := cmd.Until
		mark.Until = &until
	}
	if fc.Params, err = forkParams(base, mark); err != nil {
		return ForkSessionResult{}, err
	}
	// the fork's own table, seed and scenario, never its origin's
	if fc.Params, err = interceptParams(fc.Params, cmd.Intercepts, cmd.Seed, cmd.Scenario); err != nil {
		return ForkSessionResult{}, err
	}
	// the modules copy what they held as of the position: the time of the
	// origin's ledger entry there (a position that is no entry is the
	// store's refusal, below)
	if at, err := u.Coord.LedgerSince(ctx, origin.ID, cmd.At-1, 1); err != nil {
		return ForkSessionResult{}, err
	} else if len(at) == 1 && at[0].Pos == cmd.At {
		fc.AsOf = at[0].At
	}
	if cmd.Replay {
		fc.Kind = domain.SessionReplay
	}
	// the notes of the steps it copies name the state documents re-keyed to
	// its ids: the fork writes those itself (ownForkBlobs), under their new
	// hashes, and never copies the origin's
	rekeyed, err := u.rekeyStateDocs(ctx, origin, fc, agents, copied, scan)
	if err != nil {
		return ForkSessionResult{}, err
	}
	fc.StateHashes = rekeyed.hashes()
	// the fork owns the bytes its copied steps name: written into its home
	// before its rows, so a failure leaves no fork (the home is removed, and
	// no row was written); see ownForkBlobs
	if err := u.ownForkBlobs(ctx, origin.ID, fc, scan, rekeyed); err != nil {
		return ForkSessionResult{}, err
	}
	disarm := armKernel(u.Faults, fc.NewID, cmd.Intercepts)
	ses, err := u.Coord.ForkSession(ctx, fc, u.Clock.Now())
	if err != nil {
		// the store may have applied the fork and lost the reply (a COMMIT sent,
		// the connection dropped), or still have the call in flight: the fork's
		// bytes go only with a fork the store certainly did not write
		if stands, row := u.forkStands(ctx, fc.NewID, origin.ID); stands && !domain.HasCode(err, domain.CodeDuplicate) {
			ses = row
		} else {
			disarm()
			if forkRefused(err) {
				u.dropForkBlobs(ctx, fc.NewID)
			}
			return ForkSessionResult{}, err
		}
	}
	res := ForkSessionResult{Session: ses, Agents: map[string]string{}}
	for old, n := range fc.AgentIDs {
		if copied[old] {
			res.Agents[old] = n
		}
	}
	if u.Lifecycle != nil {
		// one telling: the host makes every call the fork's session owes,
		// so a fork born closed has its close's made with its fork's (both
		// were owed in the fork's write), and a fork call that fails is not
		// made again before the sweep
		u.Lifecycle.Forked(ctx, origin, ses, cmd.At, res.Agents)
	}
	return res, nil
}

// armKernel arms a replay's kernel rows for the session about to be
// written (domain.KernelFaults: before its write, so its first step is
// under them) and returns what disarms them should the write fail; nothing
// with no decorator or no kernel row.
func armKernel(f domain.KernelFaults, sessionID string, table []domain.Intercept) func() {
	rows := domain.Intercepts(table).Kernel()
	if f == nil || len(rows) == 0 {
		return func() {}
	}
	f.Arm(sessionID, rows)
	return func() { f.Disarm(sessionID) }
}

// forkParams is the origin's params with params.fork set; params that are
// not an object start from {}.
func forkParams(origin json.RawMessage, fork domain.ForkParams) (json.RawMessage, error) {
	return withParam(origin, forkParamsKey, fork)
}

// withParam is params with key set to v; params that are not an object
// start from {}.
func withParam(params json.RawMessage, key string, v any) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(params) > 0 && json.Unmarshal(params, &obj) != nil {
		obj = map[string]json.RawMessage{}
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	obj[key] = raw
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// interceptParams is params with the session's table, seed and scenario
// set (params.intercepts, params.seed, params.scenario), and each removed
// when it is not given: a fork's params start from its origin's, whose
// table is not the fork's.
func interceptParams(params json.RawMessage, is []domain.Intercept, seed *int64, scenario string) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(params) > 0 && json.Unmarshal(params, &obj) != nil || obj == nil {
		obj = map[string]json.RawMessage{}
	}
	for k, v := range map[string]any{domain.ParamIntercepts: is, domain.ParamSeed: seed, domain.ParamScenario: scenario} {
		delete(obj, k)
		switch x := v.(type) {
		case []domain.Intercept:
			if len(x) == 0 {
				continue
			}
		case *int64:
			if x == nil {
				continue
			}
		case string:
			if x == "" {
				continue
			}
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, domain.Internal("encode session params", err)
		}
		obj[k] = raw
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// firstWriteEnd is the end of a session's first write (its creation): the
// first ledger row that ends a write.
func firstWriteEnd(ctx context.Context, l domain.Ledger, sessionID string) (int64, error) {
	var after int64
	for {
		rows, err := l.LedgerSince(ctx, sessionID, after, 200)
		if err != nil {
			return 0, err
		}
		for _, e := range rows {
			if e.ForkPoint {
				return e.Pos, nil
			}
		}
		if len(rows) < 200 {
			return 0, domain.Invalid("the session has no write to fork at", domain.FieldDetail("at", "range.min", "the session's ledger has no fork point"))
		}
		after = rows[len(rows)-1].Pos
	}
}

// labelDetail checks a fork's label name, when one is given.
func labelDetail(label string) *domain.Detail {
	if label == "" {
		return nil
	}
	return catalog.LabelDetail("label", label)
}

// forkParamsKey is the params key only ForkSession writes (domain.ForkOf
// reads it); CreateSession refuses it from a caller.
const forkParamsKey = "fork"

// ownForkBlobs is the fork's copy step (F-5): every state document and
// artifact the copied rows name goes into the fork's home, one write per
// blob (WriteForkBlobs; rekeyed is the documents the fork writes under a hash
// of its own: the state documents its re-keying changed, rekeyStateDocs). A fork that would carry more than MaxBlobs is
// refused first (limit.fork_blobs), with nothing written. A failure is
// returned as the store gave it and the home is removed once every copy has
// stopped: no ForkSession has been made yet, so no fork row can come of it.
// A node with no blob store has none to copy.
func (u ForkSession) ownForkBlobs(ctx context.Context, originID string, fc domain.ForkCmd, scan *ForkScan, rekeyed ForkRekeyed) error {
	if u.States.Artifacts == nil {
		return nil
	}
	max := u.MaxBlobs
	if max <= 0 {
		max = MaxForkBlobs
	}
	if len(scan.Refs) > max {
		return domain.New("limit.fork_blobs", fmt.Sprintf("this fork would copy %d blobs (its steps name them) and a fork copies at most %d: fork earlier in the session, or import a prefix", len(scan.Refs), max))
	}
	if _, err := WriteForkBlobs(ctx, u.States.Artifacts, originID, fc.NewID, scan.Refs, rekeyed, u.Clock); err != nil {
		u.dropForkBlobs(ctx, fc.NewID)
		return err
	}
	return nil
}

// forkStands says whether a fork whose write returned an error was written
// all the same (the reply was lost): its session row exists and is a fork of
// the origin. Past a cancelled context. A fork that stands is a success: its
// row is the write's answer and its bytes stay. A read that fails says
// nothing, and is not a fork that stands.
func (u ForkSession) forkStands(ctx context.Context, forkID, originID string) (bool, domain.Session) {
	row, err := u.Coord.GetSession(context.WithoutCancel(ctx), forkID)
	if err != nil || row.ForkedFrom == nil || row.ForkedFrom.Session != originID {
		return false, domain.Session{}
	}
	return true, row
}

// forkRefused says whether the store's error on the fork's write is one with
// which it certainly wrote nothing: a refusal of the request or of the state
// it found (req.invalid, not_found, conflict, auth.forbidden; the store's own
// mapping: a procedure's raised code, a foreign key, a rolled-back
// transaction as conflict.store_retry), so the bytes the fork was made with
// may go. Not an error whose outcome is unknown (unavailable, internal, a
// done context: the write may be in flight on the server and commit after),
// and not a duplicate, which names a session that exists and whose home it
// may be.
func forkRefused(err error) bool {
	if domain.HasCode(err, domain.CodeDuplicate) {
		return false
	}
	for _, class := range []string{"req.invalid", "not_found", "conflict", "auth.forbidden"} {
		if domain.HasCode(err, class) {
			return true
		}
	}
	return false
}

// dropForkBlobs removes a fork's home, best effort and past a done context:
// the fork's id is its own, so nothing else lives there. It is called only
// when no fork can stand: before any ForkSession was made (a copy failed), or
// after the store refused it with an error that certainly wrote nothing
// (forkRefused). A home left behind (the node stopped, the store down) has no
// row naming it, and nothing sweeps it today: the checker's residue check
// looks at sessions it is told of, and the artifact store lists no homes.
func (u ForkSession) dropForkBlobs(ctx context.Context, forkID string) {
	if u.States.Artifacts != nil {
		_, _ = u.States.Artifacts.DeleteSession(context.WithoutCancel(ctx), forkID)
	}
}

// hashes is ForkCmd.StateHashes: each origin hash to the hash of the
// document that replaces it.
func (r ForkRekeyed) hashes() map[string]string {
	if len(r) == 0 {
		return nil
	}
	out := make(map[string]string, len(r))
	for old, n := range r {
		out[old] = n.NewHash
	}
	return out
}

// rekeyStateDocs reads each state document the copied steps' notes name
// (scan.StateHashesOf, from the one read of the origin's ledger), re-keys it
// by the fork's agent ids as the actors' own states are (domain.PlanFork)
// and returns each document it changes under its new hash. A document no
// home holds is left out (its note keeps the origin's hash), as is a node
// that keeps no documents.
func (u ForkSession) rekeyStateDocs(ctx context.Context, origin domain.Session, fc domain.ForkCmd, agents []domain.Agent, copied map[string]bool, scan *ForkScan) (ForkRekeyed, error) {
	if u.States.Artifacts == nil {
		return nil, nil
	}
	ids := map[string]string{}
	for _, a := range agents {
		if copied[a.ID] {
			ids[a.ID] = fc.AgentIDs[a.ID]
		}
	}
	hashes := scan.StateHashesOf(copied)
	// the documents are read ForkCopyWorkers at a time (as WriteForkBlobs
	// writes them): the first error cancels the rest, and the call returns
	// after every worker has stopped
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		first error
		out   ForkRekeyed
		wg    sync.WaitGroup
	)
	jobs := make(chan string)
	for range ForkCopyWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range jobs {
				if rctx.Err() != nil {
					continue
				}
				doc, ok, err := u.States.Read(rctx, origin, h)
				mu.Lock()
				switch {
				case err != nil:
					if first == nil {
						first = err
						cancel()
					}
				case ok:
					re := domain.StateDocument(domain.RekeyJSON(doc, ids))
					if nh := domain.StateHash(re); nh != h {
						if out == nil {
							out = ForkRekeyed{}
						}
						out[h] = ForkRekey{NewHash: nh, Doc: re}
					}
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, h := range hashes {
		select {
		case jobs <- h:
		case <-rctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, domain.Unavailable("the fork's state documents were not all read: the call was canceled", err)
	}
	return out, nil
}

// copiedAgents is the agents of the origin the fork copies.
func copiedAgents(agents []domain.Agent, copied map[string]bool) []domain.Agent {
	var out []domain.Agent
	for _, a := range agents {
		if copied[a.ID] {
			out = append(out, a)
		}
	}
	return out
}
