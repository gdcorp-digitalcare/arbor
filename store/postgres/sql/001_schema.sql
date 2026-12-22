-- Arbor coordination schema. Tables mirror the entities in docs/model.md §2.
-- Idempotent: every statement is IF NOT EXISTS so the file can be re-applied.
-- It creates the schema fresh; it migrates no database an older build made.
-- No partitioning; archival is a nightly job, not a table strategy.
--
-- ledger_pos is the one ledger sequence. message.seq (arrival),
-- message.processed_pos (consumption) and outbox_event.pos (emission) are all
-- drawn from it, so a binding's position is one number over all three and
-- entries from any of them sort into a single order.

CREATE SEQUENCE IF NOT EXISTS ledger_pos;

-- Ids are compared byte by byte (COLLATE "C") wherever a read orders by
-- them, as Go and SQLite compare strings: the same order from every store,
-- whatever the database's locale. Every column that refers to an id has
-- its key's collation (agent.session_id, outbox_event.agent_id, ...): a
-- comparison of two columns of different collations has neither, and no
-- index of the one can serve a join with the other (docs/read-write.md
-- §4.6; integtest.CheckIDCollations holds it).
CREATE TABLE IF NOT EXISTS session (
    id              text        COLLATE "C" PRIMARY KEY,
    app             text        NOT NULL,
    -- the release (its semver version) of the pinned definition (domain.Definition)
    release_version text        NOT NULL DEFAULT '',
    status          text        NOT NULL CHECK (status IN ('running', 'closing', 'closed', 'archived')),
    grants          jsonb       NOT NULL DEFAULT '[]'::jsonb,
    labels          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    params          jsonb,
    created_at      timestamptz NOT NULL,
    closed_at       timestamptz,
    external_id     text,
    entry_agent     text        COLLATE "C",
    -- the pinned definition's build digest (the code) and tree (the
    -- release's manifest)
    build           text        NOT NULL DEFAULT '',
    manifest        jsonb,
    -- the meter (docs/2026-10-04-design-kernel.md §7): every agent's sums, {counter: n},
    -- added by every commit; the session's caps (scope session), [Cap]
    meter           jsonb       NOT NULL DEFAULT '{}'::jsonb,
    caps            jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- a fork's origin (model.md §20): {session, at}; NULL for every other session
    forked_from     jsonb,
    -- everyone who joined, present or left (model.md §4 "Participants"): [Participant]
    participants    jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- the revision (rN) the session pinned (model.md §6 "Builds, releases,
    -- revisions"); release_version is the revision's release (its version)
    revision        integer     NOT NULL DEFAULT 0,
    -- the app's partition the session is in (model.md §2 "The hierarchy"); ''
    -- for none. Set at creation, never changed, kept by a fork. Byte order, as
    -- the facets' partitions are ordered and cut (SessionTally.Partitions).
    partition       text        COLLATE "C" NOT NULL DEFAULT '',
    -- the partition's mode as the release declares it (domain.PartitionMode:
    -- many, one, once); '' with no partition. create_session applies it.
    partition_mode  text        NOT NULL DEFAULT '',
    -- an archived session's archive record (domain.SessionArchive: {ref,
    -- size, head, at}) and when it was archived; NULL for every other
    archive         jsonb,
    archived_at     timestamptz,
    -- the successor's link (domain.Session.Successor, .Predecessor; model.md
    -- §2.1 "The successor"): written by create_session of the successor
    -- (_successor_link_admits), never changed after, never copied by a fork
    successor       text        COLLATE "C" NOT NULL DEFAULT '',
    predecessor     text        COLLATE "C" NOT NULL DEFAULT '',
    -- the session's kind (domain.SessionKind; model.md §2.12 "Replays"): set
    -- by create_session or fork_session, never changed
    kind            text        NOT NULL DEFAULT 'live' CHECK (kind IN ('live', 'replay')),
    -- a fork's rekey-on-read (domain.ForkRekey, model.md §2.12 "Fork"): the
    -- ids its copied step entries and outbox payloads are read with ({old
    -- id: fork id}, composed through a fork of a fork), and its last copied
    -- position (a row at or before it is a copy; turn_step_read,
    -- outbox_read). NULL and 0 for every other session.
    fork_ids        jsonb,
    -- whether two keys of fork_ids can overlap in a text (_fork_rekey_overlaps,
    -- once at the fork's write): its copied rows are then re-keyed by the one
    -- pass (_fork_rekey), else by the sequential marks (_fork_rekey_seq)
    fork_rekey_one_pass boolean NOT NULL DEFAULT false,
    fork_end        bigint      NOT NULL DEFAULT 0,
    -- how far the session's clock is advanced past the node's
    -- (domain.Session.ClockOffset; advance_clock), in milliseconds
    clock_offset_ms bigint      NOT NULL DEFAULT 0,
    -- how the session ended (domain.Session.Outcome): the outcome event's
    -- payload, written by the write that closes it (_maybe_close_session);
    -- NULL while it is open and when the close wrote none
    outcome         jsonb,
    -- the partition an import's rows came from (domain.Session.OriginApp,
    -- .OriginPartition): written by import_session from the archive's session
    -- row, never changed; '' for every session not made by an import (and for
    -- an import of an archive with no partition). A fork of an import keeps it.
    origin_app      text        NOT NULL DEFAULT '',
    origin_partition text       COLLATE "C" NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(id, '.', 1) ELSE '' END) STORED
);
-- the caller's key is unique per app (§7.1); two concurrent creates resolve to one row here
CREATE UNIQUE INDEX IF NOT EXISTS session_external_id_idx ON session (app, external_id) WHERE external_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS session_app_status_idx ON session (app, status, kind);
-- the ended counts (TallySessions' second pass: closed and archived, grouped by
-- status and the outcome's status, bucketed by creation) as an index-only scan:
-- the outcome and the creation ride in the index, so the pass reads no heap
-- page of a vacuumed table (the outcome's status is read off the included
-- document: an expression index would still need the column). Partial, so a
-- live session's writes never touch it; the pass states its statuses as
-- literals, which proves the condition
CREATE INDEX IF NOT EXISTS session_app_ended_idx ON session (app, kind, status) INCLUDE (outcome, created_at) WHERE status IN ('closed', 'archived');
CREATE INDEX IF NOT EXISTS session_app_partition_idx ON session (app, partition);
-- the imports of a partition's archives (FindSessions by OriginApp and
-- OriginPartition: the partition's erase): partial, so a session no import made
-- never touches it; the listing states its condition (sessionWhere), which a
-- parameter alone does not prove to a generic plan
CREATE INDEX IF NOT EXISTS session_origin_idx ON session (origin_app, origin_partition) WHERE origin_partition <> '';
CREATE INDEX IF NOT EXISTS session_labels_idx ON session USING gin (labels);
-- the listing's order and its keyset cursor (SessionFilter.After)
CREATE INDEX IF NOT EXISTS session_listing_idx ON session (created_at DESC, id DESC);
-- an app's listing in its own order and its keyset (SessionFilter.After), the
-- oldest creation of an app (SessionTally.Since), and the counts' scan of it;
-- the kind is in the key because every listing names one (live unless asked
-- for replays), so the order is the index's, with nothing to filter out
CREATE INDEX IF NOT EXISTS session_app_created_idx ON session (app, kind, created_at DESC, id DESC);
-- an app's placements, one probe a placement (SessionTally.Placements: a loose
-- index scan)
CREATE INDEX IF NOT EXISTS session_app_placement_idx ON session (app, placement);
-- a subject's sessions (SessionFilter.Participant: mine=true, a caller's
-- standing in a partition): participants @> '[{"subject": …}]' uses it
CREATE INDEX IF NOT EXISTS session_participants_idx ON session USING gin (participants jsonb_path_ops);

CREATE TABLE IF NOT EXISTS agent (
    id               text        COLLATE "C" PRIMARY KEY,
    session_id       text        COLLATE "C" NOT NULL REFERENCES session (id),
    parent_id        text        COLLATE "C" REFERENCES agent (id),
    -- materialized root-to-self path: '/{root}' for roots, parent.path || '/' || id
    -- for children. Set by the store; a subtree is a prefix scan on it.
    path             text        NOT NULL,
    definition_urn   text        NOT NULL,
    modules          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    -- parked is a status (model.md §2, §7.2)
    status           text        NOT NULL CONSTRAINT agent_status_check CHECK (status IN ('initializing', 'running', 'parked', 'closing', 'closed')),
    -- the behavior's bytes, opaque to the kernel and kept as given (text,
    -- not jsonb, which would rewrite them: model.md §2.4)
    state            text,
    epoch            bigint      NOT NULL DEFAULT 0,
    lease_holder     text,
    lease_expires_at timestamptz,
    last_turn_at     timestamptz,
    turn_count       integer     NOT NULL DEFAULT 0,
    failed_turns     integer     NOT NULL DEFAULT 0,
    max_lifetime_at  timestamptz NOT NULL,
    created_at       timestamptz NOT NULL,
    closed_at        timestamptz,
    idle_secs        bigint      NOT NULL DEFAULT 0,
    -- the addresses granted to the agent (domain.Holds, docs/2026-10-04-design-kernel.md
    -- §4): a JSON array of strings; its own, its parent's and its
    -- children's are structural and never stored
    granted          jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- the meter (docs/2026-10-04-design-kernel.md §7): the agent's own sums and its
    -- subtree's (itself and its descendants), {counter: n}, added by every
    -- commit (a descendant's rolls up in its own transaction); its actor and
    -- subtree caps, [Cap]
    meter            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    subtree          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    caps             jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- the release (its version) that last wrote the agent's state, stamped at every final
    -- commit from the session's release_version (model.md §6); '' = never.
    state_release    text        NOT NULL DEFAULT '',
    -- names (model.md §7.3a)
    name             text        NOT NULL DEFAULT '',
    -- an instanced root's key (model.md §4 "Route modes"): one open row per
    -- (session, definition, key), the definition and key both in the name
    -- "<definition>[<key>]"; '' for every other agent.
    instance_key     text        NOT NULL DEFAULT '',
    -- the index of the newest entry of the agent's own ledger (actor_ledger;
    -- 0 = none): commit_step allocates from it and moves it, under the row lock
    -- and the epoch fence
    ledger_head      bigint      NOT NULL DEFAULT 0,
    -- the position of the actor's last outbox row with an audience (for_whom
    -- <> '@none'; 0 = none), written in the commit that writes the row:
    -- the next such row's prev_pos (docs/read-write.md 4.6, prev written
    -- with the row). Postgres alone; nothing outside a store reads it.
    out_pos          bigint      NOT NULL DEFAULT 0,
    -- what the actor shows of itself (docs/core-model.md "What a step
    -- commits"): opaque JSON its behavior returns, written with the step that
    -- returned it (commit_step's p_projection; NULL leaves it); NULL = none
    projection       jsonb,
    -- the projection it was created with (domain.Agent.InitialProjection),
    -- set with the row and never changed: a fork shows the projection as of
    -- its point, this when no step by then returned one
    initial_projection jsonb,
    -- the session-ledger position at which it closed (domain.Agent.ClosedPos;
    -- 0 while alive): a child's child_event row, a root's closing step, or a
    -- position of its own (a root killed); a fork reads it closed as of p_at
    -- exactly when 0 < closed_pos <= p_at
    closed_pos       bigint      NOT NULL DEFAULT 0,
    -- the epoch of its newest final step (domain.Agent.FinalEpoch; 0 = none),
    -- written by commit_step with that step: a claim above it is a turn open
    -- (domain.Receiving)
    final_epoch      bigint      NOT NULL DEFAULT 0,
    -- the session step (turn_step.session_step) of the commit that spawned the
    -- actor (0: a root, or made outside a step) and of its newest committed
    -- step (0 before its first), written by those commits on rows they hold
    spawned_session_step bigint  NOT NULL DEFAULT 0,
    last_session_step    bigint  NOT NULL DEFAULT 0,
    -- who the actor acts for (domain.Agent.Principal): its kind and, for a
    -- participant, the participant's id; set at creation, never changed
    principal_kind        text   NOT NULL DEFAULT '',
    principal_participant text   NOT NULL DEFAULT '',
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED,
    CHECK ((lease_holder IS NULL) = (lease_expires_at IS NULL)),
    -- what a step's and an outbox row's foreign key names, so the session
    -- each copies is its agent's by the database (docs/bugs.md K-83); the
    -- session first, so a read of an agent by its id keeps agent_pkey
    CONSTRAINT agent_session_id_key UNIQUE (session_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_open_instance_idx ON agent (session_id, name)
    WHERE instance_key <> '' AND status NOT IN ('closing', 'closed');
CREATE INDEX IF NOT EXISTS agent_session_idx ON agent (session_id, created_at, id);
CREATE INDEX IF NOT EXISTS agent_parent_idx ON agent (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_path_idx ON agent (path text_pattern_ops);
CREATE INDEX IF NOT EXISTS agent_lease_idx ON agent (lease_expires_at) WHERE lease_holder IS NOT NULL;
-- the sweep's live agents (domain.AgentStatus.Live)
CREATE INDEX IF NOT EXISTS agent_live_lifetime_idx ON agent (max_lifetime_at) WHERE status IN ('initializing', 'running', 'parked');

CREATE TABLE IF NOT EXISTS message (
    seq             bigint      PRIMARY KEY DEFAULT nextval('ledger_pos'),
    message_id      text        NOT NULL,
    session_id      text        COLLATE "C" NOT NULL REFERENCES session (id),
    to_agent        text        COLLATE "C" NOT NULL REFERENCES agent (id),
    from_agent      text        COLLATE "C",
    kind            text        NOT NULL,
    payload         jsonb,
    deliver_at      timestamptz NOT NULL,
    trace_context   text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL,
    processed_at    timestamptz,
    processed_epoch bigint      NOT NULL DEFAULT 0,
    -- ledger position allocated by the step commit that consumed the message;
    -- 0 while unprocessed (and for inboxes drained by a close, which no one taps)
    processed_pos   bigint      NOT NULL DEFAULT 0,
    -- a delivered message names its binding and entry; its id is one per
    -- (binding, entry) (domain.DeliveryID), so a repeat is a no-op
    via             jsonb,
    -- who spoke (domain.Message.Speaker: {participant, role}), the
    -- platform's; NULL for nobody in particular
    speaker         jsonb,
    -- true when its sender withdrew it (domain.Step.Withdraw): processed_*
    -- are the withdrawing commit's, and the ledger reads the row at
    -- processed_pos as withdrawn, not processed
    withdrawn       boolean     NOT NULL DEFAULT false,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED
);

CREATE INDEX IF NOT EXISTS message_inbox_idx ON message (to_agent, deliver_at) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS message_session_idx ON message (session_id, seq);
-- a post is idempotent on its id within its session (insert_message)
CREATE INDEX IF NOT EXISTS message_id_idx ON message (session_id, message_id);
CREATE INDEX IF NOT EXISTS message_processed_pos_idx ON message (to_agent, processed_pos) WHERE processed_pos > 0;
-- a session's consumptions and withdrawals in position order: the ledger
-- page's (ledger_since_rows, docs/bugs.md K-83)
CREATE INDEX IF NOT EXISTS message_session_processed_idx ON message (session_id, processed_pos) WHERE processed_pos > 0;
CREATE INDEX IF NOT EXISTS message_from_idx ON message (from_agent, seq) WHERE from_agent IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS message_delivery_idx ON message (message_id) WHERE via IS NOT NULL;
-- the terminates an actor heard, by arrival: the reason a session ended is its
-- entry root's first (_maybe_close_session), and a fork asks whether an actor
-- heard one (fork_session). A message's kind never changes, so a row stays in
-- the index until it is deleted with its session.
CREATE INDEX IF NOT EXISTS message_terminate_idx ON message (to_agent, seq) WHERE kind = 'terminate';

-- ledger_blob is the ledger's heavy bytes, stored once per content
-- (model.md §2.12 "Fork"): a step's entries (turn_step.entries_ref) and an
-- outbox row's payload (outbox_event.payload_ref), the behavior's bytes,
-- opaque to the kernel and what a fork would otherwise copy in bulk. The key
-- is the SHA-256 of the stored bytes in hex; a row is
-- inserted (_blob_put, ON CONFLICT DO NOTHING) in the transaction of the
-- row that names it and removed with the last row that does (_remove_rows,
-- bounded to the departing session's refs). A fork copies the rows, not the
-- bytes, and reads its copies re-keyed (session.fork_ids). message.payload,
-- ledger_event.payload, turn_step.notes and meter, and agent.state and
-- modules stay inline: small, or per actor and changed in place, and the
-- inbox read (the hottest) must not join.
-- The body is text, the bytes as given: a step's entries are the
-- behavior's (model.md §2.4), which jsonb would rewrite (key order, a
-- duplicate key, a number's spelling); an outbox payload reads as jsonb
-- (outbox_read).
CREATE TABLE IF NOT EXISTS ledger_blob (
    sha  text  COLLATE "C" PRIMARY KEY,
    body text  NOT NULL
);

CREATE TABLE IF NOT EXISTS turn_step (
    agent_id     text        COLLATE "C" NOT NULL,
    -- its agent's session, kept so by the foreign key below: a session's
    -- steps are one seek (docs/bugs.md K-83)
    session_id   text        COLLATE "C" NOT NULL,
    epoch        bigint      NOT NULL,
    step         integer     NOT NULL,
    -- the step's entries: a ledger_blob, NULL for none (read through turn_step_read)
    entries_ref  text        COLLATE "C",
    processed    bigint[]    NOT NULL DEFAULT '{}',
    final        boolean     NOT NULL DEFAULT false,
    committed_at timestamptz NOT NULL,
    -- ledger position allocated by commit_step from the same sequence as
    -- every other ledger row: after the messages it consumed and before
    -- whatever it caused (a spawn, a message, an outbox event, a platform
    -- event), the order of the agent's own index (actor_ledger)
    pos          bigint      NOT NULL DEFAULT 0,
    -- the step's number among its session's steps, 1-based and dense: the
    -- session meter's steps after the commit's own count, written by
    -- commit_step under the session row it holds; a fork copies it with the row
    session_step bigint      NOT NULL,
    -- what the step added to the counters (Step.Meter and steps)
    meter        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    -- the behavior's typed records of the step (Step.Notes: [{type, body}]),
    -- beside its entries; the kernel stores and returns them and reads neither
    notes        jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- the projection the step returned (Step.Projection, commit_step's
    -- p_projection); NULL when it returned none
    projection   jsonb,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement    text        COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN agent_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(agent_id, '.', 1) ELSE '' END) STORED,
    PRIMARY KEY (agent_id, epoch, step),
    FOREIGN KEY (agent_id, session_id) REFERENCES agent (id, session_id)
);
CREATE INDEX IF NOT EXISTS turn_step_pos_idx ON turn_step (pos);
-- a session's steps in position order: the ledger page's (ledger_since_steps)
CREATE INDEX IF NOT EXISTS turn_step_session_pos_idx ON turn_step (session_id, pos);
-- a session's steps by their number: the position of the step a reader names
-- by its session step (one seek)
CREATE INDEX IF NOT EXISTS turn_step_session_step_idx ON turn_step (session_id, session_step);
-- the garbage rule's probe: does a remaining step name the blob
CREATE INDEX IF NOT EXISTS turn_step_entries_ref_idx ON turn_step (entries_ref) WHERE entries_ref IS NOT NULL;
-- an actor's newest step at or before a position that returned a projection
-- (fork_session's projection as of its point): one backward seek
CREATE INDEX IF NOT EXISTS turn_step_projection_idx ON turn_step (agent_id, pos) WHERE projection IS NOT NULL;

-- The agents with an open turn: their newest step, in any epoch, is not
-- final (_unfinished's fact, stored). Every writer of turn_step keeps it in
-- its own transaction (commit_step, fork_session, import_session,
-- _remove_rows), and nothing else writes it: the poll (claim_due_agents)
-- reads these few agents and not every agent (docs/tasks.md K-30). A side
-- table and not a column of agent, so a commit that opens or closes a turn
-- leaves the agent row's update in place.
CREATE TABLE IF NOT EXISTS agent_open_turn (
    agent_id  text COLLATE "C" PRIMARY KEY REFERENCES agent (id),
    -- the placement its agent's id carries (domain.PlacementOf)
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN agent_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(agent_id, '.', 1) ELSE '' END) STORED
);

-- Typed platform decisions (spawn, cap_reached, guardrail_block, park,
-- context_compacted, model_failure) at their ledger positions (§2, §10.3).
CREATE TABLE IF NOT EXISTS ledger_event (
    pos        bigint      PRIMARY KEY DEFAULT nextval('ledger_pos'),
    session_id text        COLLATE "C" NOT NULL REFERENCES session (id),
    agent_id   text        COLLATE "C" NOT NULL,
    epoch      bigint      NOT NULL DEFAULT 0,
    kind       text        NOT NULL,
    payload    jsonb,
    created_at timestamptz NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED
);
CREATE INDEX IF NOT EXISTS ledger_event_session_idx ON ledger_event (session_id, pos);
-- an agent's newest event of a kind is one index probe, however long the session
CREATE INDEX IF NOT EXISTS ledger_event_kind_idx ON ledger_event (session_id, kind, agent_id, pos);

-- An outbox entry, keyed by its position (a stream's stream id is
-- {pos}-0); idx is its index in the agent's own ledger (actor_ledger), 0 for
-- a row the store wrote on its own. for_whom is its audience
-- (domain.EntryFor: '' every participant, 'participant:<id>', 'role:<role>',
-- '@none').
CREATE TABLE IF NOT EXISTS outbox_event (
    pos           bigint      PRIMARY KEY,
    agent_id      text        COLLATE "C" NOT NULL,
    -- its agent's session, kept so by the foreign key below: a session's
    -- rows are one seek (docs/bugs.md K-83)
    session_id    text        COLLATE "C" NOT NULL,
    epoch         bigint      NOT NULL,
    idx           integer     NOT NULL DEFAULT 0,
    kind          text        NOT NULL,
    -- the entry's payload: a ledger_blob, NULL for none (read through outbox_read)
    payload_ref   text        COLLATE "C",
    trace_context text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL,
    pumped_at     timestamptz,
    for_whom      text        NOT NULL DEFAULT '',
    -- no stream binding of its session can carry the row (domain.OutboxEvent.Uncarried):
    -- the sweeper's read never reads it again; the partial indexes below exclude it
    uncarried     boolean     NOT NULL DEFAULT false,
    -- the emitting turn's speaker (domain.OutboxEvent.Speaker), what a
    -- binding's delivery of the row carries; NULL for none
    speaker       jsonb,
    -- the position of the actor's previous row with an audience (0 = none),
    -- written with the row by the commit that writes it (commit_step, the
    -- close's outcome, fork_session, import_session): a stream's previous
    -- row is the greatest of its actors' (_stream_prev); a typed stream
    -- binding still searches. Postgres alone; nothing outside a store reads it.
    prev_pos      bigint      NOT NULL DEFAULT 0,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement     text        COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN agent_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(agent_id, '.', 1) ELSE '' END) STORED,
    FOREIGN KEY (agent_id, session_id) REFERENCES agent (id, session_id)
);

-- the rows a stream has yet to be given, by position: the sweeper's read of
-- every session's backlog (stream_backlog's statement for it, a loop over
-- this index in chunks) reads them in position order and stops at its
-- limit, never reading a delivered row. No index of those rows by creation
-- time: no read used outbox_unpumped_idx (created_at) WHERE pumped_at IS
-- NULL once the sweeper's read was a loop, so it went (2026-11-13,
-- docs/read-write.md §4.6)
CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none' AND NOT uncarried;
-- the same rows by actor and position: the pump's read of one session
-- (stream_backlog's statement for it, _stream_backlog_session) seeks each of
-- the session's actors' rows a stream has yet to be given, never reading a
-- delivered row or another session's. Two partial indexes over the same
-- rows on purpose, not a duplicate: by position alone the pump's read
-- would walk every session's backlog to find one session's, and by actor
-- alone the sweeper's read would sort the whole backlog (docs/read-write.md
-- §4.6)
CREATE INDEX IF NOT EXISTS outbox_unpumped_agent_pos_idx ON outbox_event (agent_id, pos) WHERE pumped_at IS NULL AND for_whom <> '@none' AND NOT uncarried;
CREATE INDEX IF NOT EXISTS outbox_pos_idx ON outbox_event (agent_id, pos);
-- a session's rows in position order: the ledger page's (ledger_since_rows)
CREATE INDEX IF NOT EXISTS outbox_session_pos_idx ON outbox_event (session_id, pos);
CREATE INDEX IF NOT EXISTS outbox_payload_ref_idx ON outbox_event (payload_ref) WHERE payload_ref IS NOT NULL;

-- A binding watches an outbox (one actor, an actor and its descendants,
-- every instance of a root definition, every other root of the session, or
-- the session's own facts), matches by type, and pushes each match to an
-- actor's inbox (one message per (binding, entry), message.via names it) or
-- to a stream (the stream clients read; outbox_event.pumped_at records the
-- append). position is what it delivered through; start_pos is where it
-- began (an entry at or below it is never delivered): a creation-time value
-- that concurrent commits never move, unlike position.
CREATE TABLE IF NOT EXISTS binding (
    id                text    COLLATE "C" PRIMARY KEY,
    session_id        text    COLLATE "C" NOT NULL REFERENCES session (id),
    source_kind       text    NOT NULL,
    source_actor      text    COLLATE "C" NOT NULL DEFAULT '',
    source_definition text    NOT NULL DEFAULT '',
    descendants       boolean NOT NULL DEFAULT false,
    source_roles      text[]  NOT NULL DEFAULT '{}',
    types             text[]  NOT NULL DEFAULT '{}',
    target_actor      text    COLLATE "C" NOT NULL DEFAULT '',
    target_stream     text    COLLATE "C" NOT NULL DEFAULT '',
    made              text    NOT NULL DEFAULT '',
    position          bigint  NOT NULL DEFAULT 0,
    start_pos         bigint  NOT NULL DEFAULT 0,
    -- the ledger position it was made at (domain.Binding.Created): a fork
    -- copies only a binding made at or before its point
    created_pos       bigint  NOT NULL DEFAULT 0,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED
);
CREATE INDEX IF NOT EXISTS binding_session_idx ON binding (session_id, id);

-- ledger_origin maps a forked row's position to the position it had in the
-- origin's ledger (model.md §20); positions are global, so one table serves
-- every fork.
CREATE TABLE IF NOT EXISTS ledger_origin (
    pos        bigint PRIMARY KEY,
    origin_pos bigint NOT NULL
);

-- write_end is the end of every write of a session (domain.LedgerEntry.
-- ForkPoint): the highest position one transaction gave the session,
-- written in that transaction (_end_write, or the procedure itself). A
-- fork is taken only at one (fork_session). The key is the ledger read's
-- probe and the fork's check.
CREATE TABLE IF NOT EXISTS write_end (
    session_id text   COLLATE "C" NOT NULL,
    pos        bigint NOT NULL,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED,
    PRIMARY KEY (session_id, pos)
);

-- actor_ledger is each agent's own ledger (docs/2026-10-04-design-kernel.md §2,
-- domain.ActorIndexRow): the index its step gave each row it owns (a
-- consumption, its step, a withdrawal, what it sent), and where that row
-- is: its position and which row it is (processed | step | withdrawn |
-- message | outbox | event). The key
-- makes a read from any index, either way, a seek; the body is the row's
-- own, joined by position.
CREATE TABLE IF NOT EXISTS actor_ledger (
    agent_id text    COLLATE "C" NOT NULL,
    idx      bigint  NOT NULL,
    pos      bigint  NOT NULL,
    entry    text    NOT NULL CHECK (entry IN ('processed', 'step', 'withdrawn', 'message', 'outbox', 'event')),
    epoch    bigint  NOT NULL,
    step     integer NOT NULL,
    -- the placement its agent's id carries (domain.PlacementOf)
    placement    text        COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN agent_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(agent_id, '.', 1) ELSE '' END) STORED,
    PRIMARY KEY (agent_id, idx)
);

-- The partitions an erase has marked (Sessions.MarkPartitionErasing): its
-- own table, one row per {app, partition}, until the instant the mark ends.
-- create_session reads it by the primary key, in the transaction that writes
-- the session; it holds nothing of a session.
CREATE TABLE IF NOT EXISTS partition_erasing (
    app       text        NOT NULL,
    partition text        COLLATE "C" NOT NULL,
    until     timestamptz NOT NULL,
    PRIMARY KEY (app, partition)
);

-- lifecycle_call is the lifecycle calls owed to the resource modules
-- (domain.LifecycleCall, docs/2026-10-04-design-resource.md §1): one row per module the
-- session's app uses, written in the transaction of the change that owes it
-- (the close, a fork, an import, an archive, a purge), removed by its acknowledgment.
-- A row carries what the call needs without the session's other rows, so
-- it outlives them (a purge's). The id orders them (oldest first) and is
-- never reused.
CREATE TABLE IF NOT EXISTS lifecycle_call (
    id           bigserial PRIMARY KEY,
    session_id   text    COLLATE "C" NOT NULL,
    app          text    NOT NULL,
    partition    text    COLLATE "C" NOT NULL DEFAULT '',
    revision     integer NOT NULL DEFAULT 0,
    module_name  text    COLLATE "C" NOT NULL,
    call_name    text    NOT NULL CHECK (call_name IN ('session_closed', 'session_forked', 'session_imported', 'session_deleted', 'session_purged', 'session_successor')),
    -- a fork's origin, the position it was forked at, and how it renamed the
    -- actors it copied ({origin id: fork id}); NULL actors for any other call
    from_session text    COLLATE "C" NOT NULL DEFAULT '',
    at_pos       bigint  NOT NULL DEFAULT 0,
    actors       jsonb,
    -- a fork's position's time (domain.ForkOrigin.AsOf): NULL for none
    as_of        timestamptz,
    -- a session_successor row's request (domain.SuccessorSpec; module_name
    -- '': the kernel's call, the successor's open); NULL for any other call
    successor    jsonb,
    -- a session_imported row's module export (domain.LifecycleCall.Export),
    -- as the module wrote it (json, not jsonb: its bytes are kept); NULL
    -- for any other call
    export       json,
    -- its last failed attempt (domain.LifecycleCall.AttemptedAt,
    -- defer_lifecycle_call); NULL = never: the owed list puts the calls never
    -- attempted first, then by this, oldest first
    attempted_at timestamptz,
    -- the session's placement (domain.PlacementOf), derived from its id
    placement text COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN session_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(session_id, '.', 1) ELSE '' END) STORED
);
CREATE INDEX IF NOT EXISTS lifecycle_call_session_idx ON lifecycle_call (session_id, id);
