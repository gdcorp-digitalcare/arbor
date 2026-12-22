package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Import (model.md §2.13 "Import"): the inverse of archive. An archive file
// (Archive, package archive) becomes a new session on any node, with fresh
// ids, at the archive's head: a case's prefix (an archive written up to
// its point) becomes a forkable session on a node that never had the
// origin, and a transcript from outside, written in the archive's shape,
// becomes one too. The rows are the ones a fork at the head would copy
// (PlanImport plans them with PlanFork over the archive's rows: one id
// rule, one position rule), written by the store with the archive's bytes
// as the session's own (Sessions.ImportSession).

// LedgerEventImported is an imported session's first ledger row
// (ImportedPayload): where it came from, without claiming an origin
// session on this node.
const LedgerEventImported = "imported"

// ImportedPayload is an imported event's payload: the origin's build
// digest and the archive's head.
type ImportedPayload struct {
	Digest string `json:"digest"`
	Head   int64  `json:"head"`
}

// ModuleSessionImported is the lifecycle call an import owes each module
// its app uses (LifecycleCall.Export: what that module exported into the
// archive, From and At the archive's origin and head, Actors how the import
// renamed the actors).
const ModuleSessionImported = "session_imported"

// ParamImport is the params key only the import writes (ImportOf reads
// it); a caller's params may not set it.
const ParamImport = "import"

// ImportParams is params.import of an imported session: the origin's build
// digest, the archive's head, and At, the time of the archive's entry at
// its head (the origin's moment the import starts from). Revision and
// Label name the revision the import runs when it was named one; Overlay
// and Until are as a fork's; Replay says it is a replay.
type ImportParams struct {
	Digest string    `json:"digest"`
	Head   int64     `json:"head"`
	At     time.Time `json:"at,omitzero"`
	// OriginSession is the first origin's session id (ImportOriginOf): the
	// session whose ledger the import's rows were first written in, kept
	// through an import of an import. A fact for the reader; nothing filters
	// on it (the columns Session.OriginApp and OriginPartition do).
	OriginSession string  `json:"origin_session,omitempty"`
	Revision      int     `json:"revision,omitempty"`
	Label         string  `json:"label,omitempty"`
	Replay        bool    `json:"replay,omitempty"`
	Overlay       Overlay `json:"overlay,omitempty"`
	Until         *Until  `json:"until,omitempty"`
}

// ImportOrigin is where an import's rows first came from: the app and the
// partition they were written under and the session that wrote them.
type ImportOrigin struct {
	App, Partition, Session string
}

// ImportOriginOf is the first origin of an import of the session s (the one
// an archive holds): when s is itself an import, the origin it recorded
// (Session.OriginApp, OriginPartition and params.import's OriginSession), so
// an import of an import carries the first origin through and never the
// immediate one; else s's own app, partition and id. App and Partition are ""
// when s names no partition (a session outside any, a transcript from
// outside): such an import records none (PlanImport), and a partition's erase
// has no copies of it to find.
func ImportOriginOf(s Session) ImportOrigin {
	o := ImportOrigin{Session: s.ID}
	if p, ok := ImportOf(s.Params); ok && p.OriginSession != "" {
		o.Session = p.OriginSession
	}
	if s.OriginPartition != "" {
		o.App, o.Partition = s.OriginApp, s.OriginPartition
	} else if s.Partition != "" {
		o.App, o.Partition = s.App, s.Partition
	}
	return o
}

// ImportOf reads a session's params: ok when the session was imported.
func ImportOf(params json.RawMessage) (ImportParams, bool) {
	var p struct {
		Import json.RawMessage `json:"import"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return ImportParams{}, false
	}
	if raw := strings.TrimSpace(string(p.Import)); raw == "" || raw == "null" {
		return ImportParams{}, false
	}
	var out ImportParams
	if json.Unmarshal(p.Import, &out) != nil {
		return ImportParams{}, true
	}
	return out, true
}

// ImportCmd is one Sessions.ImportSession. The caller (the use case)
// allocates every id, so the store mints none: NewID for the session, one
// new id per archived agent and per archived binding (the kernel's own, a
// root's stream binding and a child's spawn binding, follow from the
// agents' ids when absent).
type ImportCmd struct {
	// Archive is the session as its archive file holds it, read at its
	// head (Archive.Head): the import starts there.
	Archive    Archive
	NewID      string
	AgentIDs   map[string]string
	BindingIDs map[string]string
	// App is the app the import is a session of; "" keeps the archive's.
	App string
	// Definition, when set, is the pinned definition the import runs
	// instead of the archive's (a revision named, as a fork's onto one):
	// its release, revision, build and manifest; the app is App and the
	// params are Params. nil runs the archive's pin.
	Definition *Definition
	// Params is the session's params; nil keeps the archive's.
	Params json.RawMessage
	// Kind is the session's kind: live or replay ("" live), never the
	// archive's.
	Kind SessionKind
	// Labels are put over the archive's labels.
	Labels map[string]string
	// Caps are session caps added after the archive's (an until's stop).
	Caps []Cap
	// By is the subject importing: every subject principal of the
	// archive's grants is replaced by it.
	By string
	// StateHashes is ForkCmd.StateHashes for the import: the archive's hash
	// of each state document its renaming changes to the hash of the
	// document re-keyed to the new ids, which the notes of the steps then
	// name. nil or empty changes no note.
	StateHashes map[string]string `json:",omitempty"`
}

// Validate checks the command's shape; the store checks it against its
// rows.
func (c ImportCmd) Validate() error {
	var details []Detail
	if c.NewID == "" {
		details = append(details, FieldDetail("new_id", "required", "the session's id is required"))
	}
	if c.By == "" {
		details = append(details, FieldDetail("by", "required", "the importing subject is required"))
	}
	if _, err := ParseSessionKind(string(c.Kind)); err != nil {
		details = append(details, FieldDetail("kind", "enum", string(c.Kind)))
	}
	if c.Archive.Head <= 0 {
		details = append(details, FieldDetail("archive.head", "range.min", "an archive is read at a ledger position (> 0)"))
	}
	if c.App == "" && c.Archive.Session.App == "" {
		details = append(details, FieldDetail("app", "required", "the archive names no app: name the one it is a session of"))
	}
	if err := ValidateCaps(c.Caps, true, "caps"); err != nil {
		details = append(details, As(err).Details...)
	}
	if len(details) > 0 {
		return Invalid("invalid import", details...)
	}
	return CheckArchiveSteps(c.Archive)
}

// CheckArchiveSteps holds an archive's step numbers to the format's rules
// (req.invalid.archive, the reason naming the step). A file that carries no
// number at all (a transcript from outside, written in the archive's shape)
// is fine: the import derives them (ForkSourceOf). A file that carries some
// and not all is refused, naming the first step without one. When every
// step carries one, the steps up to the head, in position order, are
// numbered 1..k (TurnStep.SessionStep), and k is no more than the session's
// counter (equal to it for a whole archive, less for a prefix). Only in a
// whole archive is each actor's LastSessionStep the number of its newest
// step (0 with none) and a child's SpawnedSessionStep the number of a step
// of its parent: a prefix keeps the actor rows of the whole file it was cut
// from, and the import recomputes them from the steps it copies (PlanFork),
// so holding them to the prefix's steps would refuse valid prefix files.
func CheckArchiveSteps(a Archive) error {
	var steps []LedgerEntry
	for _, e := range a.Entries {
		if e.Entry == EntryStep && e.Step != nil && e.Pos <= a.Head {
			steps = append(steps, e)
		}
	}
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Pos < steps[j].Pos })
	badField := func(e LedgerEntry, name, field, why string) error {
		st := e.Step
		agent := st.AgentID
		if agent == "" {
			agent = e.FromAgent
		}
		return New(CodeInvalidArchive, fmt.Sprintf("the archive's step at position %d (%s, epoch %d, step %d) %s", e.Pos, agent, st.Epoch, st.Step, why)).
			WithDetails(FieldDetail(fmt.Sprintf("entries[%d].step.%s", e.Pos, name), field, why))
	}
	bad := func(e LedgerEntry, field, why string) error { return badField(e, "session_step", field, why) }
	numbered := 0
	for _, e := range steps {
		if e.Step.SessionStep != 0 {
			numbered++
		}
	}
	// each step row counts the kernel's step once, as every row a store
	// wrote does, since the import's counter is the sum of the rows' meters
	// (PlanFork): a row that says otherwise would part the counter from the
	// numbers. A file with no numbers may leave it out (the import adds it).
	for _, e := range steps {
		if n := e.Step.Meter.Get(CounterSteps); n != 1 && (numbered > 0 || n != 0) {
			return badField(e, "meter.steps", "range", fmt.Sprintf("counts %d steps in its meter, a step counts exactly 1", n))
		}
	}
	if numbered == 0 {
		return nil
	}
	byNumber := map[int64]string{}
	newest := map[string]int64{}
	for i, e := range steps {
		want := int64(i + 1)
		if e.Step.SessionStep == 0 {
			return bad(e, "required", fmt.Sprintf("carries no session step, though other steps of the file do (the %dth step of the session is numbered %d)", i+1, want))
		}
		if e.Step.SessionStep != want {
			return bad(e, "sequence", fmt.Sprintf("is numbered %d, the %dth step of the session is numbered %d", e.Step.SessionStep, i+1, want))
		}
		agent := e.Step.AgentID
		if agent == "" {
			agent = e.FromAgent
		}
		byNumber[want], newest[agent] = agent, want
	}
	counter := a.Session.Meter.Get(CounterSteps)
	if int64(len(steps)) > counter {
		return New(CodeInvalidArchive, fmt.Sprintf("the archive holds %d steps and its session counts %d", len(steps), counter)).
			WithDetails(FieldDetail("session.meter.steps", "range.max", "the steps of the ledger are at most the session's counter"))
	}
	if int64(len(steps)) < counter {
		return nil
	}
	for _, ag := range a.Actors {
		if ag.LastSessionStep != newest[ag.ID] {
			return New(CodeInvalidArchive, fmt.Sprintf("actor %s's newest step is numbered %d in its row and %d in the ledger", ag.ID, ag.LastSessionStep, newest[ag.ID])).
				WithDetails(FieldDetail("actors."+ag.ID+".last_session_step", "mismatch", "the number of the actor's newest step (0 with none)"))
		}
		if ag.ParentID != "" && byNumber[ag.SpawnedSessionStep] != ag.ParentID {
			return New(CodeInvalidArchive, fmt.Sprintf("actor %s says step %d of the session spawned it, which is no step of its parent %s", ag.ID, ag.SpawnedSessionStep, ag.ParentID)).
				WithDetails(FieldDetail("actors."+ag.ID+".spawned_session_step", "mismatch", "the number of a step of the actor's parent"))
		}
	}
	return nil
}

// importOrigin is the origin id a plan names when the archive's session
// row has none (a transcript from outside).
const importOrigin = "archive"

// ForkSourceOf is an archive's rows as a fork reads its origin's
// (ForkSource): the messages and their consumptions, the steps, the
// outbox rows (each with the audience its exchange with the outside
// says, else no participant's: an entry no stream carried), the events,
// the actors and bindings as they ended, each actor's own ledger (the
// archive's index, or one derived from the entries when the file holds
// none: DeriveActorIndex), and the write ends (the entries marked
// fork_point, and the head, which ends the last write). What an archive
// does not keep reads as its default: a message with no due time
// (LedgerEntry.DeliverAt) is due at its arrival, a message a binding
// delivered reads as one something sent, and a message with no
// consumption to an actor closed by then reads as its close's drained
// inbox.
func ForkSourceOf(a Archive) ForkSource {
	src := ForkSource{Session: a.Session, Agents: append([]Agent(nil), a.Actors...), Bindings: append([]Binding(nil), a.Bindings...)}
	if src.Session.ID == "" {
		src.Session.ID = importOrigin
	}
	forOf := map[int64]EntryFor{}
	for _, o := range a.Outside {
		if o.Entry == OutsideEmitted {
			forOf[o.Pos] = o.For
		}
	}
	closed := map[string]Agent{}
	for _, ag := range a.Actors {
		if ag.ClosedPos > 0 {
			closed[ag.ID] = ag
		}
	}
	byPos := map[int64]int{} // a message's index in src.Messages by its seq
	// the head ends the last write when no row lies past it (a whole
	// archive's: its last write may be a close that holds no row); else it
	// must be a row that ends one
	ends := map[int64]bool{}
	past := false
	for _, e := range a.Entries {
		past = past || e.Pos > a.Head
	}
	if !past {
		ends[a.Head] = true
	}
	for _, e := range a.Entries {
		if e.Pos > a.Head {
			continue
		}
		if e.ForkPoint {
			ends[e.Pos] = true
		}
		switch e.Entry {
		case "message":
			byPos[e.Pos] = len(src.Messages)
			due := e.At
			if e.DeliverAt != nil {
				due = *e.DeliverAt
			}
			src.Messages = append(src.Messages, Message{Seq: e.Pos, ID: fmt.Sprintf("%s:m%d", src.Session.ID, e.Pos),
				SessionID: src.Session.ID, ToAgent: e.ToAgent, FromAgent: e.FromAgent, Kind: MessageKind(e.Kind),
				Payload: e.Payload, DeliverAt: due, TraceContext: e.TraceContext, CreatedAt: e.At, Speaker: CloneSpeaker(e.Speaker)})
		case "processed", EntryWithdrawn:
			if i, ok := byPos[e.Seq]; ok {
				at := e.At
				src.Messages[i].ProcessedAt, src.Messages[i].ProcessedEpoch, src.Messages[i].ProcessedPos = &at, e.Epoch, e.Pos
				src.Messages[i].Withdrawn = e.Entry == EntryWithdrawn
			}
		case "outbox":
			// the row's own audience (archive format 16), else the outside's rows
			// say. An empty For is the "everyone" zero value, so a row addressed
			// to everyone that no stream carried reads as no outside row: it
			// imports as ForNone and is hidden from journal readers (F-14 limit)
			f := e.For
			if f == "" {
				var ok bool
				if f, ok = forOf[e.Pos]; !ok {
					f = ForNone
				}
			}
			src.Outbox = append(src.Outbox, OutboxEvent{AgentID: e.FromAgent, Epoch: e.Epoch, Pos: e.Pos, For: f, Kind: e.Kind,
				Payload: e.Payload, TraceContext: e.TraceContext, CreatedAt: e.At, Speaker: CloneSpeaker(e.Speaker), Uncarried: e.Uncarried})
		case EntryEvent:
			src.Events = append(src.Events, ForkEventRow{Pos: e.Pos, AgentID: e.FromAgent, Epoch: e.Epoch, Kind: e.Kind, Payload: e.Payload, At: e.At})
		case EntryStep:
			if e.Step != nil {
				st := *e.Step
				if st.Pos == 0 {
					st.Pos = e.Pos
				}
				if st.AgentID == "" {
					st.AgentID = e.FromAgent
				}
				src.Steps = append(src.Steps, st)
			}
		}
	}
	// an inbox drained at its actor's close: a message to a closed actor,
	// before its close, never consumed
	for i, m := range src.Messages {
		if ag, ok := closed[m.ToAgent]; ok && m.ProcessedAt == nil && m.Seq <= ag.ClosedPos && ag.ClosedPos <= a.Head {
			at := m.CreatedAt
			if ag.ClosedAt != nil {
				at = *ag.ClosedAt
			}
			src.Messages[i].ProcessedAt = &at
		}
	}
	deriveStepNumbers(&src, a)
	if len(a.Index) > 0 {
		src.Index = append([]ActorIndexRow(nil), a.Index...)
	} else {
		src.Index = DeriveActorIndex(a.Entries, a.Head)
	}
	for p := range ends {
		src.WriteEnds = append(src.WriteEnds, p)
	}
	sort.Slice(src.WriteEnds, func(i, j int) bool { return src.WriteEnds[i] < src.WriteEnds[j] })
	return src
}

// deriveStepNumbers numbers the steps of a file that carries no number (a
// transcript from outside): 1..k in position order, each step row counting
// the kernel's step (CounterSteps) as every row a store wrote does, and a
// child's SpawnedSessionStep the number of the newest step of its parent
// before the child's spawn event (a step's row opens its commit, and the
// commit's events follow it). A
// file whose steps carry numbers is left as it is. It changes copies: the
// archive's own rows are not touched.
func deriveStepNumbers(src *ForkSource, a Archive) {
	for _, st := range src.Steps {
		if st.SessionStep != 0 {
			return
		}
	}
	sort.SliceStable(src.Steps, func(i, j int) bool { return src.Steps[i].Pos < src.Steps[j].Pos })
	for i := range src.Steps {
		src.Steps[i].SessionStep = int64(i + 1)
		if src.Steps[i].Meter.Get(CounterSteps) == 0 {
			src.Steps[i].Meter = src.Steps[i].Meter.Plus(Meter{CounterSteps: 1})
		}
	}
	spawnPos := map[string]int64{}
	for _, e := range a.Entries {
		// a spawn only: an instanced root has no parent, so no step spawned it
		if e.Pos <= a.Head && e.Entry == EntryEvent && e.Kind == LedgerEventSpawn {
			if child := SpawnedChild(e.Payload); child != "" {
				spawnPos[child] = e.Pos
			}
		}
	}
	for i, ag := range src.Agents {
		pos, ok := spawnPos[ag.ID]
		if ag.ParentID == "" || !ok {
			continue
		}
		for _, st := range src.Steps {
			if st.AgentID == ag.ParentID && st.Pos < pos {
				src.Agents[i].SpawnedSessionStep = st.SessionStep // the newest: a step's row opens its commit
			}
		}
	}
}

// IndexRowsOf is agentID's own ledger as a store keeps its index
// (ActorIndexRow), from the entries ActorLedger reads: what an archive
// holds of it.
func IndexRowsOf(agentID string, own []ActorEntry) []ActorIndexRow {
	out := make([]ActorIndexRow, 0, len(own))
	for _, e := range own {
		out = append(out, ActorIndexRow{AgentID: agentID, Index: e.Index, Pos: e.Pos, Entry: e.Entry, Epoch: e.Epoch, Step: e.Step})
	}
	return out
}

// DeriveActorIndex is each actor's own ledger (ActorIndexRow) as the
// kernel would have indexed the entries up to head (ledger.go): for each
// step, in position order, the consumptions it names, the step, then
// what its actor wrote after it in the same write (its messages, outbox
// entries and events up to the next write end; a message that repeats an
// outbox entry or a fact of the same write is a binding's delivery, which
// no one's index holds). For an archive that holds no index (a transcript
// from outside): a best reading of the rows, since an archive the node
// wrote carries the kernel's own.
func DeriveActorIndex(entries []LedgerEntry, head int64) []ActorIndexRow {
	var rows []LedgerEntry
	for _, e := range entries {
		if e.Pos <= head {
			rows = append(rows, e)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Pos < rows[j].Pos })
	processed := map[int64]LedgerEntry{} // consumption rows by the seq they consume
	for _, e := range rows {
		if e.Entry == "processed" {
			processed[e.Seq] = e
		}
	}
	heads := map[string]int64{}
	var out []ActorIndexRow
	add := func(agent string, e LedgerEntry, st *TurnStep) {
		heads[agent]++
		r := ActorIndexRow{AgentID: agent, Index: heads[agent], Pos: e.Pos, Entry: e.Entry, Epoch: e.Epoch}
		if st != nil {
			r.Epoch, r.Step = st.Epoch, st.Step
		}
		out = append(out, r)
	}
	for i, e := range rows {
		if e.Entry != EntryStep || e.Step == nil {
			continue
		}
		st := e.Step
		agent := st.AgentID
		if agent == "" {
			agent = e.FromAgent
		}
		for _, seq := range st.Processed {
			if p, ok := processed[seq]; ok {
				add(agent, p, st)
			}
		}
		add(agent, e, st)
		// what it sent; a message that repeats one of its outbox entries or
		// facts (the same type and body) is a binding's delivery of it,
		// which the kernel writes after the sends and indexes for no one
		sent := map[string]bool{}
		for _, s := range rows[i+1:] {
			if s.Entry == EntryStep {
				break
			}
			if s.FromAgent == agent {
				key := s.Kind + "\x00" + string(s.Payload)
				switch {
				case s.Entry == EntryEvent && MessageKind(s.Kind) == KindChildEvent:
					// the kernel's row of a child's close after its closing
					// step (the transition's), indexed for no one, and so is
					// its spawn binding's delivery (defect pass P8)
					sent[key] = true
				case s.Entry == EntryWithdrawn:
					add(agent, s, st)
				case s.Entry == "outbox" || s.Entry == EntryEvent:
					sent[key] = true
					add(agent, s, st)
				case s.Entry == "message" && MessageKind(s.Kind) == KindUndeliverable:
					// a bounce its close wrote, the kernel's, indexed for
					// no one (BounceOf)
				case s.Entry == "message" && !sent[key]:
					add(agent, s, st)
				}
			}
			if s.ForkPoint {
				break
			}
		}
	}
	return out
}

// PlanImport plans an import: the rows a fork of the archive's session at
// its head would write (PlanFork over ForkSourceOf), as a session of its
// own. The plan differs from a fork's in what makes it an import: its
// session has no ForkedFrom (there is no origin on this node), no
// partition (the archive's partition is its node's, and the import records
// it as its origin instead, Session.OriginApp and OriginPartition: the first
// origin's, ImportOriginOf), no rekey-on-read and
// no origin positions (the store writes the plan's bytes, re-keyed, as
// the session's own blobs), the kind cmd names, cmd.Labels over the
// archive's, and an imported event (ImportedPayload) as its first row in
// place of the forked one; there is no origin event. alloc returns the
// next ledger position.
func PlanImport(cmd ImportCmd, now time.Time, alloc func() int64) (ForkPlan, error) {
	if err := cmd.Validate(); err != nil {
		return ForkPlan{}, err
	}
	// the archive's rows (memory and SQLite keep nanoseconds) are cut to the
	// microsecond as they are made the import's
	cmd.Archive = MicroRows(cmd.Archive)
	src := ForkSourceOf(cmd.Archive)
	if cmd.App != "" {
		src.Session.App = cmd.App
	}
	src.Session.Partition, src.Session.PartitionMode = "", ""
	fc := ForkCmd{From: src.Session.ID, At: cmd.Archive.Head, NewID: cmd.NewID, AgentIDs: cmd.AgentIDs, BindingIDs: cmd.BindingIDs,
		Params: cmd.Params, Definition: cmd.Definition, Kind: cmd.Kind, Caps: cmd.Caps, By: cmd.By, StateHashes: cmd.StateHashes}
	plan, err := PlanFork(src, fc, now, alloc)
	if err != nil {
		return ForkPlan{}, err
	}
	digest := cmd.Archive.Session.Build
	payload, _ := json.Marshal(ImportedPayload{Digest: digest, Head: cmd.Archive.Head})
	plan.Events[0].Kind, plan.Events[0].Payload = LedgerEventImported, payload
	plan.Session.ForkedFrom = nil
	plan.Session.Kind = cmd.Kind.OrLive()
	plan.Session.Partition, plan.Session.PartitionMode = "", ""
	origin := ImportOriginOf(cmd.Archive.Session)
	plan.Session.OriginApp, plan.Session.OriginPartition = origin.App, origin.Partition
	if len(cmd.Labels) > 0 {
		if plan.Session.Labels == nil {
			plan.Session.Labels = map[string]string{}
		}
		for k, v := range cmd.Labels {
			plan.Session.Labels[k] = v
		}
	}
	plan.OriginPos, plan.OriginEvent, plan.Rekey = nil, ForkEventRow{}, ForkRekey{}
	return plan, nil
}

// ImportRenames is how an import renamed the actors it wrote (archived id
// → new id): cmd.AgentIDs narrowed to the plan's agents.
func ImportRenames(cmd ImportCmd, agents []Agent) map[string]string {
	return ForkRenames(ForkCmd{AgentIDs: cmd.AgentIDs}, agents)
}

// ImportCallsOf is the calls an import owes (LifecycleCallsOf with
// ModuleSessionImported): one per module the imported session's app uses,
// each carrying what that module exported into the archive (nil when it
// exported nothing), the archive's origin and head, and the renames.
func ImportCallsOf(s Session, cmd ImportCmd, actors map[string]string) []LifecycleCall {
	exports := map[string]json.RawMessage{}
	for _, m := range cmd.Archive.Modules {
		exports[m.Module] = m.Data
	}
	calls := LifecycleCallsOf(s, ModuleSessionImported, actors)
	for i := range calls {
		calls[i].From, calls[i].At = cmd.Archive.Session.ID, cmd.Archive.Head
		calls[i].Export = append(json.RawMessage(nil), exports[calls[i].Module]...)
		if len(calls[i].Export) == 0 {
			calls[i].Export = nil
		}
	}
	return calls
}

// Prefix is the archive up to head, as an archive read at head would hold
// it: its rows at or before head (the entries, the exchange with the
// outside, the index), its actors as they are but for their state, which is
// each one's state at head (StatesAt, from the archive's documents; a
// document it lacks refuses, ErrStateNotKept), and its bindings as they are
// (a fork at head reads which of them it copies, and their status then,
// from the rows) but for their cursors, each no later than head (a fork
// reads a cursor past its point as at it, PlanFork's mapCursor; kept live,
// the bytes of a prefix of one point would move with the delivery after
// it, and a prefix is named by its bytes),
// its module exports as they are, and each actor's projection as of head
// (ProjectionAsOf). head must end a write of the session (an
// entry marked fork_point, or the archive's own head), else
// ErrForkPosition with the nearest; 0 is the whole archive.
func (a Archive) Prefix(head int64) (Archive, error) {
	if head == 0 || head == a.Head {
		return a, nil
	}
	ends := []int64{}
	for _, e := range a.Entries {
		if e.ForkPoint {
			ends = append(ends, e.Pos)
		}
	}
	ends = append(ends, a.Head)
	sort.Slice(ends, func(i, j int) bool { return ends[i] < ends[j] })
	if head < 0 || head > a.Head || !IsForkPoint(ends, head) {
		before, after := NearestForkPoints(ends, head)
		return Archive{}, ErrForkPosition(a.Session.ID, head, before, after)
	}
	out := a
	out.Head = head
	if a.Bindings != nil {
		out.Bindings = make([]Binding, len(a.Bindings))
		for i, b := range a.Bindings {
			b.Position = min(b.Position, head)
			out.Bindings[i] = b
		}
	}
	// each actor's state as it was at head (StatesAt), from the archive's
	// own documents: never the state it reached later, which an import of
	// the prefix (a case's replay) would start from
	if states := StatesAt(a.Entries, head); len(states) > 0 {
		docs := make(map[string]json.RawMessage, len(a.States))
		for _, d := range a.States {
			docs[d.SHA256] = d.Document
		}
		out.Actors = make([]Agent, len(a.Actors))
		for i, ag := range a.Actors {
			if st, ok := states[ag.ID]; ok {
				if err := st.Check(ag.ID, ag.State); err != nil {
					return Archive{}, err
				}
				doc, err := stateDocAt(ag.ID, st, ag.State, func(h string) (json.RawMessage, bool, error) {
					d, ok := docs[h]
					return d, ok, nil
				})
				if err != nil {
					return Archive{}, err
				}
				ag.State = doc
			}
			out.Actors[i] = ag
		}
	}
	// each actor's projection as it was at head (ProjectionAsOf)
	var steps []TurnStep
	for _, e := range a.Entries {
		if e.Step != nil && e.Pos <= head {
			steps = append(steps, *e.Step)
		}
	}
	out.Actors = append([]Agent(nil), out.Actors...)
	if out.Actors == nil {
		out.Actors = append([]Agent(nil), a.Actors...)
	}
	for i := range out.Actors {
		out.Actors[i].Projection = ProjectionAsOf(out.Actors[i].ID, out.Actors[i].InitialProjection, steps, head)
	}
	out.Entries, out.Outside, out.Index = nil, nil, nil
	for _, e := range a.Entries {
		if e.Pos <= head {
			out.Entries = append(out.Entries, e)
		}
	}
	for _, o := range a.Outside {
		if o.Pos <= head {
			out.Outside = append(out.Outside, o)
		}
	}
	for _, r := range a.Index {
		if r.Pos <= head {
			out.Index = append(out.Index, r)
		}
	}
	// the state documents the kept steps name
	named := map[string]bool{}
	for _, h := range StateHashesOf(out.Entries) {
		named[h] = true
	}
	out.States = nil
	for _, d := range a.States {
		if named[d.SHA256] {
			out.States = append(out.States, d)
		}
	}
	return out, nil
}
