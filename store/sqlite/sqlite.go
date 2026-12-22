// Package sqlite is the local profile's CoordinationStore (model.md §16): the
// in-memory store's coordination logic over SQLite tables, one process per
// file, one writer behind a mutex, WAL. It passes the same contract suite as
// the memory and Postgres stores, and its run needs no external service, so
// it runs in the unit suite.
//
// Every method is one transaction. Rows are read into the domain's structs,
// the memory store's logic runs over them, and what changed is written back;
// sessions are small and one process owns the file, so the simplicity is
// worth more than clever SQL. Work and evict notices are in-process channels,
// delivered after the transaction commits.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // the pure-Go driver

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

// Store is the SQLite domain.CoordinationStore.
type Store struct {
	db   *sql.DB
	path string     // the file opened; ":memory:" for an in-process database
	lock *os.File   // the node's lock beside the file (Open; lockFile), nil for OpenBeside
	mu   sync.Mutex // one writer; reads are serialized too, which the local profile can afford
	// betweenSnapshotReads runs inside SessionSnapshot (a test's hook).
	betweenSnapshotReads func()
	// calls is what run records of every call, under its own lock
	// (contention.go): read by Contention without waiting on mu.
	calls calls

	// optimizeRuns counts the runs of PRAGMA optimize (optimize.go); the
	// open's run is the first one.
	optimizeRuns atomic.Int64
	// ledgerFetched counts the rows ledgerSince read from its four
	// sources, before it merged and cut them: what a page costs (the tests'
	// proxy for it, docs/tasks.md K-81)
	ledgerFetched atomic.Int64
	openOptimize  OptimizeRun // the open's run, kept for the root to record

	watchMu       sync.Mutex
	nextWatcher   int
	workWatchers  map[int]*domain.NoticeMailbox // a mailbox that never drops (K-57); the evict watch keeps its buffer
	evictWatchers map[int]chan domain.EvictNotice
}

var _ domain.CoordinationStore = (*Store)(nil)

const watchBuffer = 256

// Open opens (creating if needed) the database at path and applies the
// schema. ":memory:" is an in-process database that lives as long as the
// Store, which is what tests use. The options say how the store measures
// its calls (WithClock, WithLongWait; contention.go); none measures no
// duration.
func Open(path string, opts ...Option) (*Store, error) {
	s, err := open(path, opts)
	if err != nil {
		return nil, err
	}
	// One process per file: any lease on the file at open was held by a
	// process that is gone, so the agents are claimable at once and their
	// unfinished turns resume without waiting the TTL out. The epochs still
	// fence anything that dead process might somehow still write.
	if _, err := s.db.Exec(`UPDATE agent SET lease_holder = '', lease_expires_at = NULL WHERE lease_holder <> ''`); err != nil {
		_ = s.db.Close()
		return nil, fail(context.Background(), "sqlite: release stale leases", err)
	}
	if path != ":memory:" {
		// the node's lock: what an offline command beside the file
		// (arbor admin clone) asks before it reads (Running)
		s.lock = lockFile(path)
	}
	// statistics at the node's open (optimize.go), never at an admin
	// command's open beside a live node (OpenBeside), which writes nothing
	s.optimizeOpen()
	return s, nil
}

// OpenBeside opens the file the way an admin command does beside a node
// that may be running on it (`arbor admin bootstrap`): the schema is
// applied, and no lease is touched, since the node holding them is alive.
func OpenBeside(path string, opts ...Option) (*Store, error) { return open(path, opts) }

func open(path string, opts []Option) (*Store, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	dsn := path
	if path == ":memory:" {
		// one shared in-memory database for the one connection
		dsn = "file::memory:?cache=shared"
	}
	dsn += sep(dsn) + "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fail(context.Background(), "open sqlite", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, path: path, workWatchers: map[int]*domain.NoticeMailbox{}, evictWatchers: map[int]chan domain.EvictNotice{}}
	s.calls.clock, s.calls.floor = o.clock, o.longWait
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// statistics for a database never analyzed, before the store is shared,
	// so no call is waiting behind it
	return s, nil
}

func sep(dsn string) string {
	if strings.Contains(dsn, "?") {
		return "&"
	}
	return "?"
}

// Close closes the database and gives the node's lock back.
func (s *Store) Close() error {
	s.watchMu.Lock()
	for id, mb := range s.workWatchers { // a work watch ends with its store
		delete(s.workWatchers, id)
		mb.Close()
	}
	s.watchMu.Unlock()
	err := s.db.Close()
	unlockFile(s.lock)
	s.lock = nil
	return err
}

// Path is the database file the store opened (":memory:" for an
// in-process one); its WAL is Path()+"-wal". The node's storage gauge
// measures them (telemetry.MetricNodeStorage).
func (s *Store) Path() string { return s.path }

// DB is the node's database handle, for a resource module's own tables
// beside the kernel's (its own migration, its own transactions). The
// handle has one connection: a module never holds a transaction open while
// it waits on anything else.
func (s *Store) DB() *sql.DB { return s.db }

// migrate creates the schema if it is absent; every statement is
// idempotent, so applying it to a file this build made changes nothing.
func (s *Store) migrate() error {
	for _, stmt := range strings.Split(placementColumns(schema), ";\n") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := s.db.Exec(stmt); err != nil {
			return fail(context.Background(), "sqlite schema", fmt.Errorf("%w\n%s", err, stmt))
		}
	}
	return nil
}

// Schema is the kernel's table DDL as migrate runs it (PLACEMENT_OF
// expanded). The root compares it with the live database at open
// (schema_check.go) so a node refuses a file an older build made.
func Schema() string { return placementColumns(schema) }

// placementOf is a PLACEMENT_OF(<column>) in a schema: the placement a
// session id carries, domain.PlacementOf's rule in SQL (the part before the
// first dot when it is a placement, ” otherwise).
var placementOf = regexp.MustCompile(`PLACEMENT_OF\(([a-z_]+)\)`)

// placementColumns expands every PLACEMENT_OF(<column>) of a schema into
// the expression of the placement column derived from that column: a
// generated column on every table whose rows name a session
// (docs/2026-11-07-design-placement.md §6). The modules' stores spell the same
// expression out in their own schemas (module/*/store/sqlite).
func placementColumns(schema string) string {
	return placementOf.ReplaceAllString(schema, `CASE WHEN instr($1, '.') BETWEEN 2 AND 65 AND substr($1, 1, 1) GLOB '[a-z0-9]' `+
		`AND NOT substr($1, 1, instr($1, '.') - 1) GLOB '*[^a-z0-9_-]*' THEN substr($1, 1, instr($1, '.') - 1) ELSE '' END`)
}

// Times are unix nanoseconds (0 = the zero time); JSON is text; a nullable
// time is NULL. The catalog's and the directory's tables are their own
// stores' (catalog/store/sqlite, directory/store/sqlite).
// outboxReadSelect and outboxReadJoins are the view outbox_read's
// definition, the outbox's rows as every read sees them, up to its table
// and after it: one definition for the view and for the sweeper's read
// (streamBacklogQuery), which reads the same rows with the table's index
// named (INDEXED BY needs a table, not a view).
const (
	outboxReadSelect = `SELECT o.pos, o.agent_id, o.epoch, o.kind, b.body AS payload, o.trace_context, o.created_at, o.pumped_at, o.for_whom, o.speaker, o.uncarried,
       CASE WHEN o.pos <= s.fork_end THEN s.fork_ids END AS rekey
  FROM outbox_event o`
	outboxReadJoins = `
  LEFT JOIN ledger_blob b ON b.sha = o.payload_ref
  LEFT JOIN session s ON s.id = o.session_id`
)

const schema = `
CREATE TABLE IF NOT EXISTS session_subject (
    subject TEXT NOT NULL, session_id TEXT NOT NULL,
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED,
    PRIMARY KEY (subject, session_id)
);
CREATE TABLE IF NOT EXISTS session (
    id TEXT PRIMARY KEY, external_id TEXT NOT NULL DEFAULT '', entry_agent TEXT NOT NULL DEFAULT '',
    app TEXT NOT NULL, release_version TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
    grants TEXT NOT NULL DEFAULT '[]', labels TEXT NOT NULL DEFAULT '{}', params TEXT,
    meter TEXT NOT NULL DEFAULT '{}', caps TEXT NOT NULL DEFAULT '[]',
    created_at INTEGER NOT NULL DEFAULT 0, closed_at INTEGER, forked_from TEXT,
    participants TEXT NOT NULL DEFAULT '[]', revision INTEGER NOT NULL DEFAULT 0,
    partition TEXT NOT NULL DEFAULT '', partition_mode TEXT NOT NULL DEFAULT '', build TEXT NOT NULL DEFAULT '', manifest TEXT,
    archive TEXT, archived_at INTEGER,
    -- the successor's link (domain.Session.Successor, .Predecessor; model.md
    -- §2.1 "The successor"): written by the create of the successor
    successor TEXT NOT NULL DEFAULT '', predecessor TEXT NOT NULL DEFAULT '',
    -- the session's kind (domain.SessionKind; model.md §2.12 "Replays"): set
    -- at creation or fork, never changed
    kind TEXT NOT NULL DEFAULT 'live' CHECK (kind IN ('live', 'replay')),
    -- a fork's rekey-on-read (domain.ForkRekey): the ids its copied step
    -- entries and outbox payloads are read with ({old id: fork id}), and its
    -- last copied position (a row at or before it is a copy); NULL and 0
    -- for every other session
    fork_ids TEXT, fork_end INTEGER NOT NULL DEFAULT 0,
    -- how far the session's clock is advanced past the node's
    -- (domain.Session.ClockOffset, Sessions.AdvanceClock), in milliseconds
    clock_offset_ms INTEGER NOT NULL DEFAULT 0,
    -- how the session ended (domain.Session.Outcome): the outcome event's
    -- payload, written by the write that closes it; NULL while it is open
    -- and when the close wrote none
    outcome TEXT,
    -- the partition an import's rows came from (domain.Session.OriginApp,
    -- .OriginPartition): written by the import from the archive's session
    -- row, never changed; '' for every session not made by an import (and
    -- for an import of an archive with no partition)
    origin_app TEXT NOT NULL DEFAULT '', origin_partition TEXT NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(id)) STORED
);
CREATE UNIQUE INDEX IF NOT EXISTS session_external_id_idx ON session (app, external_id) WHERE external_id <> '';
CREATE INDEX IF NOT EXISTS session_app_status_idx ON session (app, status, kind);
-- the imports of a partition's archives (FindSessions by OriginApp and
-- OriginPartition: the partition's erase): partial, so a session no import made
-- never touches it; the listing states its condition (sessionWhere), which a
-- bound value alone does not prove
CREATE INDEX IF NOT EXISTS session_origin_idx ON session (origin_app, origin_partition) WHERE origin_partition <> '';
-- the ended counts (TallySessions' second pass: closed and archived, grouped by
-- status and the outcome's status, bucketed by creation) as a covering scan:
-- partial, so a live session's writes never touch it; the pass states its
-- statuses as literals, which proves the condition
CREATE INDEX IF NOT EXISTS session_app_ended_idx ON session (app, kind, status, outcome, created_at) WHERE status IN ('closed', 'archived');
-- an app's partitions (model.md §2): FindSessions by partition and ListPartitions
-- a partition's sessions in the listing's order (K-78): the equalities and the
-- whole ORDER BY of a page of one partition (FindSessions), so a planner with
-- no statistics has no reason to walk the app's rows by session_app_created_idx;
-- its (app, partition) prefix serves the partitions facet and the tally
CREATE INDEX IF NOT EXISTS session_app_partition_created_idx ON session (app, partition, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS session_listing_idx ON session (created_at DESC, id DESC);
-- an app's listing in its own order and its keyset (SessionFilter.After), and
-- the oldest creation of an app (SessionTally.Since)
CREATE INDEX IF NOT EXISTS session_app_created_idx ON session (app, created_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS agent (
    id TEXT PRIMARY KEY, session_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '', path TEXT NOT NULL,
    definition_urn TEXT NOT NULL, modules TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL,
    state TEXT, epoch INTEGER NOT NULL DEFAULT 0, lease_holder TEXT NOT NULL DEFAULT '', lease_expires_at INTEGER,
    last_turn_at INTEGER, turn_count INTEGER NOT NULL DEFAULT 0, failed_turns INTEGER NOT NULL DEFAULT 0,
    meter TEXT NOT NULL DEFAULT '{}', subtree TEXT NOT NULL DEFAULT '{}', caps TEXT NOT NULL DEFAULT '[]',
    idle_nanos INTEGER NOT NULL DEFAULT 0, granted TEXT NOT NULL DEFAULT '[]',
    name TEXT NOT NULL DEFAULT '',
    max_lifetime_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL DEFAULT 0, closed_at INTEGER,
    state_release TEXT NOT NULL DEFAULT '', instance_key TEXT NOT NULL DEFAULT '',
    ledger_head INTEGER NOT NULL DEFAULT 0, projection TEXT NULL,
    -- the projection it was created with (domain.Agent.InitialProjection), never changed
    initial_projection TEXT NULL, closed_pos INTEGER NOT NULL DEFAULT 0,
    final_epoch INTEGER NOT NULL DEFAULT 0,
    -- the session step (turn_step.session_step) of the commit that spawned the
    -- actor (0: a root, or made outside a step) and of its newest committed
    -- step (0 before its first), written by those commits on rows they hold
    spawned_session_step INTEGER NOT NULL DEFAULT 0, last_session_step INTEGER NOT NULL DEFAULT 0,
    -- who the actor acts for (domain.Agent.Principal): its kind and, for a
    -- participant, the participant's id; set at creation, never changed
    principal_kind TEXT NOT NULL DEFAULT '', principal_participant TEXT NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED
);
CREATE INDEX IF NOT EXISTS agent_session_idx ON agent (session_id, created_at, id);
CREATE INDEX IF NOT EXISTS agent_parent_idx ON agent (parent_id);
-- one open row per instanced root and key (model.md §4 "Route modes")
CREATE UNIQUE INDEX IF NOT EXISTS agent_open_instance_idx ON agent (session_id, name)
    WHERE instance_key <> '' AND status NOT IN ('closing', 'closed');
CREATE TABLE IF NOT EXISTS message (
    seq INTEGER PRIMARY KEY, message_id TEXT NOT NULL, session_id TEXT NOT NULL, to_agent TEXT NOT NULL,
    from_agent TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL, payload TEXT, deliver_at INTEGER NOT NULL,
    trace_context TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
    processed_at INTEGER, processed_epoch INTEGER NOT NULL DEFAULT 0, processed_pos INTEGER NOT NULL DEFAULT 0,
    via TEXT,
    -- who spoke (domain.Message.Speaker: {participant, role}), the
    -- platform's; NULL for nobody in particular
    speaker TEXT,
    -- 1 when its sender withdrew it (domain.Step.Withdraw): processed_* are
    -- the withdrawing commit's, and the ledger reads the row at
    -- processed_pos as withdrawn, not processed
    withdrawn INTEGER NOT NULL DEFAULT 0,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED
);
CREATE INDEX IF NOT EXISTS message_to_idx ON message (to_agent, processed_at, deliver_at);
CREATE INDEX IF NOT EXISTS message_session_idx ON message (session_id, seq);
-- the messages not yet consumed by when they are due: the poll's due agents
-- without a walk of every message (docs/tasks.md K-30)
CREATE INDEX IF NOT EXISTS message_pending_idx ON message (deliver_at, to_agent) WHERE processed_at IS NULL;
-- the messages a session consumed past a position, by session: the ledger's
-- read past a head seeks them apart from the session's messages by seq (the
-- two halves of an OR, which would read all of the session's rows); partial
-- on the consumed, so a message is written to it when it is consumed and not
-- before (docs/bugs.md K-79)
CREATE INDEX IF NOT EXISTS message_session_pos_idx ON message (session_id, processed_pos) WHERE processed_pos > 0;
CREATE INDEX IF NOT EXISTS message_id_idx ON message (session_id, message_id);
CREATE INDEX IF NOT EXISTS message_processed_pos_idx ON message (to_agent, processed_pos) WHERE processed_pos > 0;
-- one message per (binding, entry): a delivery's id is domain.DeliveryID
CREATE UNIQUE INDEX IF NOT EXISTS message_delivery_idx ON message (session_id, message_id) WHERE via IS NOT NULL;
-- the ledger's heavy bytes, stored once per content (model.md §2.12 "Fork"):
-- a step's entries and an outbox row's payload, keyed by the SHA-256 of the
-- bytes as written (domain.BlobRef), inserted (OR IGNORE) in the transaction
-- of the row that names it, and removed with the last row that does (a
-- purge's or an archive's removeRows). A fork copies the rows, not the
-- bytes. Message, event, notes, meter and the actors' state and modules stay
-- inline: small, or per actor and changed in place, and the inbox read must
-- not join.
CREATE TABLE IF NOT EXISTS ledger_blob (
    sha TEXT PRIMARY KEY, body TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS turn_step (
    agent_id TEXT NOT NULL, epoch INTEGER NOT NULL, step INTEGER NOT NULL, pos INTEGER NOT NULL DEFAULT 0,
    -- the step's number among its session's steps, 1-based and dense: the
    -- session meter's steps after the commit's own count, written under the
    -- session the commit holds; a fork copies it with the row
    session_step INTEGER NOT NULL,
    -- its agent's session, written from the agent's row by every insert
    -- (stepInsert; TestEveryInsertOfAStepOrAnOutboxRowNamesItsSession), so a
    -- session's steps are one seek (docs/bugs.md K-82)
    session_id TEXT NOT NULL,
    -- the step's entries: a ledger_blob (NULL for none)
    entries_ref TEXT, processed TEXT NOT NULL DEFAULT '[]', meter TEXT,
    final INTEGER NOT NULL DEFAULT 0, committed_at INTEGER NOT NULL,
    notes TEXT NOT NULL DEFAULT '[]',
    -- the projection the step returned (domain.TurnStep.Projection); NULL for none
    projection TEXT NULL,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(agent_id)) STORED,
    PRIMARY KEY (agent_id, epoch, step)
);
CREATE INDEX IF NOT EXISTS turn_step_pos_idx ON turn_step (pos);
-- a session's steps in position order: the ledger page's read of the first
-- limit steps past a head (docs/bugs.md K-81, K-82), the head, the steps'
-- read, the fork's copy and the removal of a session's rows
CREATE INDEX IF NOT EXISTS turn_step_session_pos_idx ON turn_step (session_id, pos);
-- a session's steps by their number: the position of the step a reader names
-- by its session step (one seek)
CREATE INDEX IF NOT EXISTS turn_step_session_step_idx ON turn_step (session_id, session_step);
-- the garbage rule's probe: does a remaining row name the blob
CREATE INDEX IF NOT EXISTS turn_step_entries_ref_idx ON turn_step (entries_ref) WHERE entries_ref IS NOT NULL;
-- the agents with an open turn: their newest step, in any epoch, is not
-- final; kept by every writer of turn_step in its transaction (CommitStep,
-- writePlan, removeRows), read by ClaimDue so a poll reads these few agents
-- and not every agent (docs/tasks.md K-30)
CREATE TABLE IF NOT EXISTS agent_open_turn (
    agent_id TEXT PRIMARY KEY,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(agent_id)) STORED
);
CREATE TABLE IF NOT EXISTS outbox_event (
    pos INTEGER PRIMARY KEY, agent_id TEXT NOT NULL, epoch INTEGER NOT NULL,
    -- its agent's session, written from the agent's row by every insert
    -- (outboxInsert), so a session's rows are one seek (docs/bugs.md K-82)
    session_id TEXT NOT NULL,
    -- the entry's payload: a ledger_blob (NULL for none)
    kind TEXT NOT NULL, payload_ref TEXT, trace_context TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, pumped_at INTEGER,
    for_whom TEXT NOT NULL DEFAULT '',
    -- no stream binding of its session can carry the row (domain.OutboxEvent.Uncarried):
    -- the sweeper's read never reads it again; the partial indexes below exclude it
    uncarried INTEGER NOT NULL DEFAULT 0,
    -- the emitting turn's speaker (domain.OutboxEvent.Speaker), what a
    -- binding's delivery of the row carries; NULL for none
    speaker TEXT,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(agent_id)) STORED
);
CREATE INDEX IF NOT EXISTS outbox_payload_ref_idx ON outbox_event (payload_ref) WHERE payload_ref IS NOT NULL;
-- the rows a stream may carry (never one for no one), by actor and
-- position: the backward search for a row's prev (StreamBacklog), a seek
-- per actor of the stream, and a heal's read of a stream after a position
CREATE INDEX IF NOT EXISTS outbox_agent_pos_idx ON outbox_event (agent_id, pos) WHERE for_whom <> '@none';
-- a session's rows in position order: the ledger's read past a head
-- (LedgerSince) and the head, one seek a session whatever its width
-- (docs/bugs.md K-79, K-82)
CREATE INDEX IF NOT EXISTS outbox_session_pos_idx ON outbox_event (session_id, pos);
-- the rows a stream has yet to be given, by actor and position: the pump's
-- backlog read of a session (StreamBacklog without Delivered) seeks them,
-- whatever the session has already delivered
CREATE INDEX IF NOT EXISTS outbox_unpumped_agent_pos_idx ON outbox_event (agent_id, pos) WHERE pumped_at IS NULL AND for_whom <> '@none' AND NOT uncarried;
-- the same rows by position alone: the sweeper's read of every session's
-- backlog (StreamBacklog with no session) seeks them in position order and
-- stops at its limit. Two partial indexes over the same rows on purpose:
-- served from the one above, that read must read and sort the whole
-- backlog, bodies included, every tick under the store's mutex; after an
-- outage of the stream store, 50,000 rows undelivered and deliverable, the
-- statement took 132 to 180 ms against 1.4 to 1.8 ms by position, and the
-- store's read 197 to 254 ms and 73 MiB against about 48 ms and 1.5 MiB
-- (docs/read-write.md §4.6, the outage shape). Do not merge them.
CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none' AND NOT uncarried;
-- the rows as every read sees them: the bytes joined, and rekey the fork's
-- ids when the row is a fork's copy (at or before its fork_end), which the
-- reader applies (domain.ForkRekey); NULL for a row read as stored
CREATE VIEW IF NOT EXISTS turn_step_read AS
SELECT t.agent_id, t.epoch, t.step, t.pos, t.session_step, b.body AS entries, t.processed, t.meter, t.final, t.committed_at, t.notes, t.projection,
       CASE WHEN t.pos <= s.fork_end THEN s.fork_ids END AS rekey, t.session_id
  FROM turn_step t
  LEFT JOIN ledger_blob b ON b.sha = t.entries_ref
  LEFT JOIN session s ON s.id = t.session_id;
CREATE VIEW IF NOT EXISTS outbox_read AS
` + outboxReadSelect + outboxReadJoins + `;
CREATE TABLE IF NOT EXISTS ledger_event (
    pos INTEGER PRIMARY KEY, session_id TEXT NOT NULL, agent_id TEXT NOT NULL, epoch INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL, payload TEXT, created_at INTEGER NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED
);
CREATE INDEX IF NOT EXISTS ledger_event_session_idx ON ledger_event (session_id, pos);
-- an agent's newest event of a kind (its newest state_snapshot) is one probe
CREATE INDEX IF NOT EXISTS ledger_event_kind_idx ON ledger_event (session_id, kind, agent_id, pos);
-- a binding (domain.Binding): an outbox watched, by type, pushed to an
-- actor's inbox or a stream, delivered through position
CREATE TABLE IF NOT EXISTS binding (
    id TEXT PRIMARY KEY, session_id TEXT NOT NULL,
    source_kind TEXT NOT NULL, source_actor TEXT NOT NULL DEFAULT '', source_definition TEXT NOT NULL DEFAULT '',
    descendants INTEGER NOT NULL DEFAULT 0, source_roles TEXT NOT NULL DEFAULT '[]', types TEXT NOT NULL DEFAULT '[]',
    target_actor TEXT NOT NULL DEFAULT '', target_stream TEXT NOT NULL DEFAULT '', made TEXT NOT NULL DEFAULT '',
    position INTEGER NOT NULL DEFAULT 0,
    -- the ledger position it was made at (domain.Binding.Created)
    created_pos INTEGER NOT NULL DEFAULT 0,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED
);
CREATE INDEX IF NOT EXISTS binding_session_idx ON binding (session_id, id);
CREATE TABLE IF NOT EXISTS ledger_origin (pos INTEGER PRIMARY KEY, origin_pos INTEGER NOT NULL);
-- the end of every write of a session (domain.LedgerEntry.ForkPoint): the
-- highest position one transaction gave the session, written in it; a
-- fork is taken only at one
CREATE TABLE IF NOT EXISTS write_end (
    session_id TEXT NOT NULL, pos INTEGER NOT NULL,
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED,
    PRIMARY KEY (session_id, pos)
) WITHOUT ROWID;
-- each agent's own ledger (domain.ActorIndexRow): the index its step gave
-- an owned row, and where the row is (its position and which row it is:
-- processed, step, message, outbox or event); the key makes a read from any
-- index, either way, a seek
CREATE TABLE IF NOT EXISTS actor_ledger (
    agent_id TEXT NOT NULL, idx INTEGER NOT NULL, pos INTEGER NOT NULL, entry TEXT NOT NULL,
    epoch INTEGER NOT NULL, step INTEGER NOT NULL,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(agent_id)) STORED,
    PRIMARY KEY (agent_id, idx)
);
-- the lifecycle calls owed to the resource modules (domain.LifecycleCall):
-- written with the change that owes them, removed by their acknowledgment;
-- they outlive the session's rows. AUTOINCREMENT: an id is never reused, so
-- a late acknowledgment never removes a newer row
CREATE TABLE IF NOT EXISTS lifecycle_call (
    id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, app TEXT NOT NULL,
    partition TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 0,
    module_name TEXT NOT NULL, call_name TEXT NOT NULL,
    from_session TEXT NOT NULL DEFAULT '', at_pos INTEGER NOT NULL DEFAULT 0, actors TEXT,
    as_of INTEGER NOT NULL DEFAULT 0,
    -- a session_successor row's request (domain.SuccessorSpec)
    successor TEXT,
    -- a session_imported row's module export (domain.LifecycleCall.Export)
    export TEXT,
    -- its last failed attempt (domain.LifecycleCall.AttemptedAt, unix ns,
    -- NULL = never): the owed list puts it behind the calls never attempted
    attempted_at INTEGER,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement TEXT GENERATED ALWAYS AS (PLACEMENT_OF(session_id)) STORED
);
CREATE INDEX IF NOT EXISTS lifecycle_call_session_idx ON lifecycle_call (session_id, id);
-- the partitions an erase has marked (Sessions.MarkPartitionErasing): its
-- own table, one row per {app, partition}, until the instant (unix ns) the
-- mark ends; CreateSession reads it by the key, in its own transaction
CREATE TABLE IF NOT EXISTS partition_erasing (
    app TEXT NOT NULL, partition TEXT NOT NULL, until INTEGER NOT NULL,
    PRIMARY KEY (app, partition)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS ledger_pos (id INTEGER PRIMARY KEY CHECK (id = 1), pos INTEGER NOT NULL);
INSERT OR IGNORE INTO ledger_pos (id, pos) VALUES (1, 0);
`

// ---- transactions ---------------------------------------------------------

// tx is one method's transaction: the statements, and the notices to fan
// out once it commits.
type tx struct {
	*sql.Tx
	notices []domain.WorkNotice
	evicts  []domain.EvictNotice
	// fetched is the store's count of the ledger read's rows
	fetched *atomic.Int64
	// writing is the write's highest position in each session it
	// allocated one for (nextPos)
	writing map[string]int64
}

// run executes f in one transaction under the store's mutex and delivers
// the notices f staged when it commits. A domain error from f rolls back
// and is returned as is; any other failure is mapped by fail. method is the
// name of the domain method the caller implements: run records the call
// under it (contention.go), by three readings of the store's clock taken
// around what it already did, and changes nothing of it:
//
//   - the wait for the mutex: from just before s.mu.Lock() to just after it;
//   - the wait for the connection: from just after s.mu.Lock() to just after
//     BeginTx returns (the context check between is a read of a field); a
//     call that ends before BeginTx waited for none;
//   - the work: from just after BeginTx returns to just before s.mu.Unlock(),
//     so the statements, the commit or rollback and the fan-out of the
//     notices are in it.
//
// The three add up to the call's whole span under the store.
func (s *Store) run(ctx context.Context, method string, f func(t *tx) error) error {
	k := s.calls.waiting(method)
	s.mu.Lock()
	s.calls.acquired(&k)
	defer func() {
		s.calls.releasing(&k)
		s.mu.Unlock()
	}()
	// A caller that gave up is told the store is unavailable, as the
	// Postgres store tells it (coordtest CancelledContextChangesNothing),
	// not that the store failed.
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("store unavailable: the caller's context is done", err)
	}
	raw, err := s.db.BeginTx(ctx, nil)
	s.calls.begun(&k)
	if err != nil {
		return fail(ctx, "sqlite begin", err)
	}
	t := &tx{Tx: raw, fetched: &s.ledgerFetched}
	err = f(t)
	if err == nil {
		err = t.endWrites()
	}
	if err != nil {
		_ = raw.Rollback()
		return fail(ctx, "sqlite", err)
	}
	if err := raw.Commit(); err != nil {
		return fail(ctx, "sqlite commit", err)
	}
	for _, n := range t.notices {
		s.notifyWork(n)
	}
	for _, n := range t.evicts {
		s.notifyEvict(n)
	}
	return nil
}

// fail maps what a call made under ctx failed with, by the class storeerr's
// classifier gives it (sqliteerr.Classify), so a store that cannot be
// reached answers as every store does (coordtest RunDown): a domain error
// is returned as is; a closed database, an unusable connection, a done
// context or an I/O error underneath is unavailable and retryable; SQLite's
// own answer (a constraint, a busy or locked database: this store has one
// connection, its mutex and busy_timeout, and retries neither) and anything
// else (a Scan, a wrong number of arguments) is internal, under op, as it
// always was.
func fail(ctx context.Context, op string, err error) error {
	if domain.As(err) != nil {
		return err
	}
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("store unavailable: "+op, err)
	}
	return domain.Internal(op, err)
}

func (t *tx) notifyWork(n domain.WorkNotice)   { t.notices = append(t.notices, n) }
func (t *tx) notifyEvict(n domain.EvictNotice) { t.evicts = append(t.evicts, n) }

// nextPos allocates the next ledger position, for a row of session (or an
// actor's close in it). The transaction's highest position in each session
// is the end of its write there (endWrites).
func (t *tx) nextPos(session string) (int64, error) {
	var pos int64
	if err := t.QueryRow(`UPDATE ledger_pos SET pos = pos + 1 WHERE id = 1 RETURNING pos`).Scan(&pos); err != nil {
		return 0, err
	}
	if t.writing == nil {
		t.writing = map[string]int64{}
	}
	t.writing[session] = pos
	return pos, nil
}

// endWrites records the end of the transaction's write in every session it
// allocated a position for (domain.LedgerEntry.ForkPoint): one row each,
// in the write's own transaction.
func (t *tx) endWrites() error {
	for session, end := range t.writing {
		if err := t.writeEnd(session, end); err != nil {
			return err
		}
	}
	return nil
}

// writeEnd records one write's end.
func (t *tx) writeEnd(session string, end int64) error {
	_, err := t.Exec(`INSERT INTO write_end (session_id, pos) VALUES (?, ?)`, session, end)
	return err
}

// pos is the current ledger position.
func (t *tx) pos() (int64, error) {
	var pos int64
	err := t.QueryRow(`SELECT pos FROM ledger_pos WHERE id = 1`).Scan(&pos)
	return pos, err
}

// ---- codecs ---------------------------------------------------------------

func ns(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromNS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func nsp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ns(*t)
}

func fromNSP(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := fromNS(n.Int64)
	return &t
}

func jsonText(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// putBlob stores raw once (ledger_blob) and is its ref, NULL for none.
func (t *tx) putBlob(raw json.RawMessage) (any, error) {
	ref := domain.BlobRef(raw)
	if ref == "" {
		return nil, nil
	}
	if _, err := t.Exec(`INSERT OR IGNORE INTO ledger_blob (sha, body) VALUES (?, ?)`, ref, string(raw)); err != nil {
		return nil, err
	}
	return ref, nil
}

// rekeyed is a row's bytes as the read returns them: re-keyed with the
// fork's ids when rekey (the view's column) names them, the row being a
// fork's copy; as stored otherwise.
func rekeyed(raw json.RawMessage, rekey sql.NullString) (json.RawMessage, error) {
	if !rekey.Valid || rekey.String == "" || len(raw) == 0 {
		return raw, nil
	}
	var ids map[string]string
	if err := json.Unmarshal([]byte(rekey.String), &ids); err != nil {
		return nil, fmt.Errorf("decode fork_ids: %w", err)
	}
	return domain.RekeyJSON(raw, ids), nil
}

func rawOf(s sql.NullString) json.RawMessage {
	if !s.Valid || s.String == "" {
		return nil
	}
	return json.RawMessage(s.String)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("sqlite: marshal %T: %v", v, err)) // plain data only
	}
	return string(b)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var errNoRows = sql.ErrNoRows

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// ---- watches --------------------------------------------------------------

// reachable refuses a watch on a database that cannot be reached (closed),
// as the other stores refuse one (coordtest RunDown): a node started on it
// fails its start rather than poll a dead store. A done context is not
// asked here: a watch under one is granted and ends at once, as on the
// memory store.
func (s *Store) reachable(ctx context.Context) error {
	if err := s.db.PingContext(context.WithoutCancel(ctx)); err != nil {
		return fail(context.WithoutCancel(ctx), "sqlite watch", err)
	}
	return nil
}

func (s *Store) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	if err := s.reachable(ctx); err != nil {
		return nil, err
	}
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	mb := domain.NewNoticeMailbox()
	id := s.nextWatcher
	s.nextWatcher++
	s.workWatchers[id] = mb
	// The mailbox's pump is this watch's one goroutine: it ends with ctx or
	// with the store's Close, and takes the watch out of the map as it goes.
	go func() {
		mb.Pump(ctx)
		s.watchMu.Lock()
		if s.workWatchers[id] == mb {
			delete(s.workWatchers, id)
		}
		s.watchMu.Unlock()
	}()
	return mb.Chan(), nil
}

func (s *Store) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	if err := s.reachable(ctx); err != nil {
		return nil, err
	}
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	ch := make(chan domain.EvictNotice, watchBuffer)
	id := s.nextWatcher
	s.nextWatcher++
	s.evictWatchers[id] = ch
	go func() {
		<-ctx.Done()
		s.watchMu.Lock()
		delete(s.evictWatchers, id)
		s.watchMu.Unlock()
		close(ch)
	}()
	return ch, nil
}

// notifyWork fans out without blocking and never drops: each watch's
// mailbox keeps the notices it has not handed over, merging those for one
// actor and hint (domain.NoticeMailbox, K-57).
func (s *Store) notifyWork(n domain.WorkNotice) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	for _, mb := range s.workWatchers {
		mb.Put(n)
	}
}

func (s *Store) notifyEvict(n domain.EvictNotice) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	for _, ch := range s.evictWatchers {
		select {
		case ch <- n:
		default:
		}
	}
}
