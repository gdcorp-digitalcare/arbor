package sqlite

import (
	"github.com/loaapp/arbor/domain"
)

// BetweenSnapshotReads sets f, run in SessionSnapshot between its read of
// the ledger and its reads of the rest, for a test that starts a write
// there (coordtest SessionSnapshotIsOneRead). The store's one lock is held
// while f runs, so the write waits for the read and f's done channel is not
// waited on.
func (s *Store) BetweenSnapshotReads(f func() <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.betweenSnapshotReads = func() { _ = f() }
}

// ExternalIDTakenQuery is CreateSession's read of an external id already
// taken in the app, for a test that reads its plan.
const ExternalIDTakenQuery = externalIDTakenQuery

// PartitionErasingQuery is CreateSession's read of the partition's erasing
// mark, for a test that reads its plan.
const PartitionErasingQuery = partitionErasingQuery

// ActorLedgerQuery is ActorLedger's statement and its arguments, for a test
// that reads its plan.
var ActorLedgerQuery = actorLedgerQuery

// StreamBacklogQuery, StreamActorQuery and StreamPrevQuery are
// StreamBacklog's statements (its read of every session's rows, its read
// of one actor's, and one step of its backward search for a row's prev)
// and their arguments, for a test that reads their plans.
var (
	StreamBacklogQuery = streamBacklogQuery
	StreamActorQuery   = streamActorQuery
	StreamPrevQuery    = streamPrevQuery
)

// StepsQuery is the snapshot's statement for every step of a session, or
// of a window of time, and its arguments, and
// StepRowsQuery the ledger read's statement of its step rows (whose steps
// are a ledger page's), for a test that reads their plans.
var StepsQuery = stepsQuery

const StepRowsQuery = stepRowsQuery

// SweepQuery is one of the lifetime sweep's two statements and its
// arguments; SweepQueries is the pair (the actors past their lifetime, the
// actors idle past their limit and not past their lifetime) at now, for a
// test that reads their rows and plans.
type SweepQuery = sweepQuery

var SweepQueries = sweepQueries

// WorkMailboxes are the mailboxes of the work watches open now, for a test
// that waits on a pump's end (domain.NoticeMailbox.Done).
func (s *Store) WorkMailboxes() []*domain.NoticeMailbox {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	var out []*domain.NoticeMailbox
	for _, mb := range s.workWatchers {
		out = append(out, mb)
	}
	return out
}

// DueCandidatesQuery is the poll's read of its candidate agents (K-30), for
// a test that reads its plan; its one argument is the poll's now.
const DueCandidatesQuery = `SELECT id FROM agent WHERE ` + dueCandidatesWhere

// OwedLifecycleQuery is OwedLifecycleCalls' statement for a session ("" for
// every one) and its arguments, for a test that reads its plan.
var OwedLifecycleQuery = owedLifecycleQuery

// SessionStatement is one statement of the session listing as the store
// sends it, for a test that reads its plan.
type SessionStatement struct {
	Name string
	SQL  string
	Args []any
}

// SessionStatements is the statements FindSessions sends for f ("page") and
// TallySessions for f and tq, by the parts tq asks for.
func SessionStatements(f domain.SessionFilter, tq domain.TallyQuery) []SessionStatement {
	var out []SessionStatement
	add := func(name string, text string, args []any) { out = append(out, SessionStatement{name, text, args}) }
	text, args := findSQL(f)
	add("page", text, args)
	if tq.Counts || tq.Step > 0 {
		for _, live := range tallyPasses(f) {
			text, args = tallySQL(f, tq, live)
			add(map[bool]string{true: "live", false: "ended"}[live], text, args)
		}
	}
	if tq.Oldest && !tq.Counts {
		text, args = oldestSQL(f)
		add("oldest", text, args)
	}
	if tq.Step > 0 {
		text, args = olderSQL(f, tq)
		add("older", text, args)
	}
	if tq.ByRevision {
		text, args = revisionsSQL(f)
		add("revisions", text, args)
	}
	if tq.Facets {
		text, args = partitionsSQL(f)
		add("partitions", text, args)
		text, args = placementsSQL(f)
		add("placements", text, args)
		text, args = sinceSQL(f)
		add("since", text, args)
	}
	return out
}

// OutsideSinceQuery is OutsideSince's read (arguments: the session, the
// position), for a test that reads its plan.
const OutsideSinceQuery = outsideSinceQuery

// OptimizeRuns is how many runs of PRAGMA optimize the store has made, the
// open's among them.
func (s *Store) OptimizeRuns() int64 { return s.optimizeRuns.Load() }

// LedgerMessagesQuery, LedgerOutboxQuery and LedgerEventsQuery are the
// ledger read's statements of its message, outbox and event rows, for a test
// that reads their plans (the arguments are the test's, in the statement's
// order).
var (
	LedgerMessagesQuery = messagesQuery(ledgerMessagesWhere)
	LedgerOutboxQuery   = outboxQuery(ledgerOutboxWhere)
)

const LedgerEventsQuery = eventRowsQuery

// The limited ledger read's statements (docs/tasks.md K-81), and the rows it
// has fetched from its four sources.
var (
	LedgerMessagesLimitedQuery = messagesQuery(ledgerMessagesLimitedWhere)
	LedgerOutboxLimitedQuery   = outboxQuery(ledgerOutboxLimitedWhere)
)

const (
	LedgerEventsLimitedQuery = ledgerEventsLimitedQuery
	LedgerStepsLimitedQuery  = ledgerStepsLimitedQuery
)

func (s *Store) LedgerFetched() int64 { return s.ledgerFetched.Load() }

// HeadQuery is the head read's statement (docs/tasks.md K-81).
const HeadQuery = headQuery

// EventsOfQuery is the snapshot's EventKinds read for these sessions and kinds.
func EventsOfQuery(ids, kinds []string) (string, []any) { return eventsOfQuery(ids, kinds) }
