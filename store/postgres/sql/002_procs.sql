-- Arbor coordination procedures. These own every invariant in docs/model.md
-- §3 and mirror internal/memory/coordination.go statement for statement; the
-- contract suite in internal/domain/coordtest holds both to the same behavior.
--
-- THE LOCK ORDER (K-88). Every locker of the kernel's rows takes them in one
-- order, so no two can wait on each other:
--   1. the session row (FOR NO KEY UPDATE; FOR UPDATE where it says why);
--   2. agent rows, FOR NO KEY UPDATE: many of them only under the session's
--      row (the lockers of one session serialize on it, so their order among
--      themselves is free); a locker that does not hold the session's row
--      (claim_agent, release_lease, renew_leases, claim_due_agents) holds at
--      most one agent row at a time: renew_leases COMMITs after each row,
--      claim_due_agents skips what is locked and waits on nothing;
--   3. ledger_blob rows last, in sha order (_blob_put holds FOR KEY SHARE to
--      the end, _remove_rows locks its candidates FOR UPDATE): a transaction
--      puts at most one blob, or puts all of its blobs last, once each, in
--      sha order. commit_step names its blobs by _blob_sha in its rows and
--      puts them at its end, the closing session's outcome included
--      (_maybe_close_session, p_defer); import_session the same; the reads
--      that need a body (the binder, the successor call, the session's
--      outcome) come after the puts. A writer that copies blob refs without
--      _blob_put (fork_session today, under separate review) must hold the
--      source session's row while it reads them.
-- A statement that writes the rows of another session than the one whose row
-- it holds would break this; none does (the address rule, the bindings and
-- the bounces are all within one session). A new locker names its place here.
--
-- Conventions
--   * Every time-dependent function takes p_now and never calls now().
--   * Failures are RAISE EXCEPTION (SQLSTATE P0001) whose message begins with
--     the domain error code, e.g. 'conflict.stale_epoch: ...'. The Go layer
--     maps the prefix to a domain.Error.
--   * Notices go through pg_notify inside the function so they reach
--     listeners only when the transaction commits, and never on rollback.
--     agent_work payload : {agent_id, session_id, node_hint, seq}
--     agent_evict payload: {agent_id, new_epoch}
--     seq is a nonce (the message seq that caused the notice) so two notices for the same
--     agent in one transaction are distinct payloads (Postgres collapses
--     identical payloads per transaction).
--   * jsonb parameters that describe rows use the column names of the target
--     table so jsonb_populate_record does the mapping. JSON null means SQL NULL,
--     and NULL on a column the in-memory implementation defaults (deliver_at,
--     created_at, status, modules) falls back the same way here.
--   * Ledger positions come from the ledger_pos sequence only: message seqs at
--     insert, processed positions and outbox positions inside commit_step, in
--     that order within a commit.
--   * Every procedure that allocates a position for a session's row takes
--     that session's row first (FOR NO KEY UPDATE, or FOR UPDATE where it
--     says why), before nextval: the writes of one session serialize, so
--     its positions commit in the order they were allocated and a reader
--     following the ledger by position never passes a row that commits
--     later below it. A procedure that writes in several sessions (sweep)
--     takes their rows in id order.
--   * Agent and session rows are locked FOR NO KEY UPDATE, never FOR UPDATE:
--     no procedure changes their id, and FOR UPDATE conflicts with the FOR
--     KEY SHARE that every foreign key check takes on the referenced row (a
--     child's commit checks agent.parent_id, a message checks to_agent). A
--     parent's and a child's commit_step deadlocked on exactly that (40P01).
--   * Every plpgsql procedure that reads or writes a table runs with
--     sequential scans off: SET enable_seqscan = off in its header, which
--     holds for the call and so for everything it runs (the functions it
--     calls, the SQL functions planned or inlined in its statements, the
--     foreign-key checks its writes fire). A connection keeps the plan it
--     made of a procedure's statement, and a plan made while the tables are
--     a page each is sequential scans, kept while the tables grow until an
--     ANALYZE or a VACUUM of one of them replans it (docs/read-write.md
--     §4.6, *A plan made young and kept*). With the setting the planner
--     takes an index wherever one serves the statement, whatever the sizes
--     it plans for. It is a penalty on a sequential scan's cost, not a
--     prohibition: a statement no index serves still scans, and which
--     index and which join order stay the planner's choice by cost. A
--     SQL-language function does not carry it (PostgreSQL 17 plans its
--     statements again in each transaction that runs it, or inlines it
--     into the calling statement's plan, so it keeps no plan of its own),
--     nor does a function that reads no table; a statement the store sends
--     from Go is not under it. The rule is held by
--     TestEveryProcedureThatReadsATableRunsWithSequentialScansOff.
--   * Functions prefixed with an underscore are internal helpers.
--   * The file creates the procedures fresh (CREATE OR REPLACE, re-applied
--     unchanged); it drops nothing an older build made.

-- ---------------------------------------------------------------------------
-- helpers
-- ---------------------------------------------------------------------------

-- _fork_rekey replaces every whole-token occurrence of a key of p_ids in
-- p_text with its value, as domain.RekeyIDs: a token is bounded by characters
-- outside [A-Za-z0-9_-], so 'a-1' is not rewritten inside 'a-12'. One pass,
-- left to right, as RekeyIDs: the keys are one alternation, longest first
-- (of two that match at one place the longer wins), and one regexp_replace
-- marks every match, the key between chr(1) and chr(2); each marked key is
-- then replaced by its value with replace(), which matches no token, so a
-- value is never read again: a new id that holds an old one as a token (a
-- fork of a fork's <id>~f1~f2 holds <id>) is written once. A text that holds
-- chr(1) itself (never a jsonb's text, which escapes it) is split at the
-- matches and joined back instead.
CREATE OR REPLACE FUNCTION _fork_rekey(p_text text, p_ids jsonb)
RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    v_alt   text;
    v_pat   text;
    v_out   text;
    v_k     text;
    v_v     text;
    v_hits  text[];
BEGIN
    IF p_text IS NULL OR p_ids IS NULL THEN
        RETURN p_text;
    END IF;
    SELECT string_agg(regexp_replace(key, '([.^$*+?()\[\]{}|\\])', '\\\1', 'g'), '|' ORDER BY length(key) DESC, key)
      INTO v_alt FROM jsonb_each_text(p_ids) WHERE key <> '';
    IF v_alt IS NULL THEN
        RETURN p_text;
    END IF;
    v_pat := '(?<![A-Za-z0-9_-])(' || v_alt || ')(?![A-Za-z0-9_-])';
    IF strpos(p_text, chr(1)) = 0 THEN
        v_out := regexp_replace(p_text, v_pat, chr(1) || '\1' || chr(2), 'g');
        IF v_out = p_text THEN
            RETURN p_text;
        END IF;
        FOR v_k, v_v IN SELECT key, value FROM jsonb_each_text(p_ids) WHERE key <> '' LOOP
            v_out := replace(v_out, chr(1) || v_k || chr(2), v_v);
        END LOOP;
        RETURN v_out;
    END IF;
    SELECT array_agg(m[1] ORDER BY n) INTO v_hits
      FROM regexp_matches(p_text, v_pat, 'g') WITH ORDINALITY AS t(m, n);
    IF v_hits IS NULL THEN
        RETURN p_text;
    END IF;
    RETURN (SELECT string_agg(p.part || COALESCE(p_ids ->> h.hit, ''), '' ORDER BY p.n)
              FROM unnest(regexp_split_to_array(p_text, v_pat)) WITH ORDINALITY AS p(part, n)
              LEFT JOIN unnest(v_hits) WITH ORDINALITY AS h(hit, n) ON h.n = p.n);
END;
$$;

-- _fork_rekey_seq is _fork_rekey for a map whose keys never overlap in a
-- text (_fork_rekey_overlaps false: what a fork records as
-- session.fork_rekey_one_pass), at about the cost of one regexp_replace a
-- key: each key, longest first, is replaced by a mark holding no token
-- character (chr(1), the key's index spelt in chr(3) to chr(31), chr(2)), so
-- no later key matches inside one, and then each mark by its key's value
-- with replace(), which matches no token: a value is never read again. With
-- no two keys overlapping, every match the sequential marks make is the one
-- the left-to-right pass makes. A text holding chr(1) or chr(2) itself
-- (never a jsonb's, but a text column's may) is re-keyed by the one pass.
CREATE OR REPLACE FUNCTION _fork_rekey_seq(p_text text, p_ids jsonb)
RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    v_k    text;
    v_v    text;
    v_i    int := 0;
    v_mark text;
    v_out  text := p_text;
    v_n    int;
BEGIN
    IF p_text IS NULL OR p_ids IS NULL THEN
        RETURN p_text;
    END IF;
    IF strpos(p_text, chr(1)) > 0 OR strpos(p_text, chr(2)) > 0 THEN
        RETURN _fork_rekey(p_text, p_ids);
    END IF;
    FOR v_k IN SELECT key FROM jsonb_each_text(p_ids) WHERE key <> '' ORDER BY length(key) DESC, key LOOP
        v_i := v_i + 1;
        v_mark := '';
        v_n := v_i;
        WHILE v_n > 0 LOOP
            v_mark := chr(3 + v_n % 29) || v_mark;
            v_n := v_n / 29;
        END LOOP;
        v_out := regexp_replace(v_out,
            '(?<![A-Za-z0-9_-])' || regexp_replace(v_k, '([.^$*+?()\[\]{}|\\])', '\\\1', 'g') || '(?![A-Za-z0-9_-])',
            chr(1) || v_mark || chr(2), 'g');
    END LOOP;
    IF v_out = p_text THEN
        RETURN p_text;
    END IF;
    v_i := 0;
    FOR v_k, v_v IN SELECT key, value FROM jsonb_each_text(p_ids) WHERE key <> '' ORDER BY length(key) DESC, key LOOP
        v_i := v_i + 1;
        v_mark := '';
        v_n := v_i;
        WHILE v_n > 0 LOOP
            v_mark := chr(3 + v_n % 29) || v_mark;
            v_n := v_n / 29;
        END LOOP;
        v_out := replace(v_out, chr(1) || v_mark || chr(2), v_v);
    END LOOP;
    RETURN v_out;
END;
$$;

-- _fork_rekey_overlaps says two keys of p_ids can overlap in a text: a part
-- of one key from a token's start (past its first) begins another key, the
-- other running on past where the first ends ('z~a' and 'a~b' in 'z~a~b'),
-- where the left-to-right pass and the sequential marks (_fork_rekey_seq)
-- would match differently. Computed once, at a fork's write.
CREATE OR REPLACE FUNCTION _fork_rekey_overlaps(p_ids jsonb)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT EXISTS (
        SELECT 1
          FROM jsonb_object_keys(coalesce(p_ids, '{}'::jsonb)) a(k),
               generate_series(2, length(a.k)) p,
               jsonb_object_keys(coalesce(p_ids, '{}'::jsonb)) b(k)
         WHERE a.k <> '' AND b.k <> ''
           AND substr(a.k, p - 1, 1) !~ '[A-Za-z0-9_-]' AND substr(a.k, p, 1) ~ '[A-Za-z0-9_-]'
           AND length(b.k) > length(a.k) - p + 1
           AND left(b.k, length(a.k) - p + 1) = substr(a.k, p)
           AND substr(b.k, length(a.k) - p + 2, 1) !~ '[A-Za-z0-9_-]');
$$;

CREATE OR REPLACE FUNCTION _fork_rekey_json(p jsonb, p_ids jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN p IS NULL THEN NULL ELSE _fork_rekey(p::text, p_ids)::jsonb END;
$$;

-- _fork_rekey_pat is the pattern _fork_rekey builds for p_ids (the keys one
-- alternation, longest first, each a whole token), NULL for no key.
-- A fork builds it once per map (fork_session), where a note's own call
-- would build it again for every note.
CREATE OR REPLACE FUNCTION _fork_rekey_pat(p_ids jsonb)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT '(?<![A-Za-z0-9_-])(' || string_agg(regexp_replace(key, '([.^$*+?()\[\]{}|\\])', '\\\1', 'g'), '|' ORDER BY length(key) DESC, key)
           || ')(?![A-Za-z0-9_-])'
      FROM jsonb_each_text(coalesce(p_ids, '{}'::jsonb)) WHERE key <> '';
$$;

-- _fork_rekey_pre is _fork_rekey(p_text, p_ids) with its pattern (p_pat,
-- _fork_rekey_pat(p_ids)) given: one pass marks every match, the keys marked
-- are read back off the marks (a short pattern, not the alternation again),
-- and only they are replaced by their values, so a note that names one id
-- pays for one, not for every key of the map. A text holding chr(1) or
-- chr(2) (never a jsonb's) is re-keyed by _fork_rekey.
CREATE OR REPLACE FUNCTION _fork_rekey_pre(p_text text, p_ids jsonb, p_pat text)
RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    v_out text;
    v_hit text;
BEGIN
    IF p_text IS NULL OR p_pat IS NULL THEN
        RETURN p_text;
    END IF;
    IF strpos(p_text, chr(1)) > 0 OR strpos(p_text, chr(2)) > 0 THEN
        RETURN _fork_rekey(p_text, p_ids);
    END IF;
    v_out := regexp_replace(p_text, p_pat, chr(1) || '\1' || chr(2), 'g');
    IF v_out = p_text THEN
        RETURN p_text;
    END IF;
    FOR v_hit IN SELECT DISTINCT m[1] FROM regexp_matches(v_out, chr(1) || '([^' || chr(2) || ']*)' || chr(2), 'g') m LOOP
        v_out := replace(v_out, chr(1) || v_hit || chr(2), p_ids ->> v_hit);
    END LOOP;
    RETURN v_out;
END;
$$;

-- _fork_rekey_ids is a JSON array of ids with each id re-keyed as the
-- entries' copy re-keys a text (_fork_rekey, whole tokens, p_pat being
-- _fork_rekey_pat(p_ids)), and the array sorted again bytewise, a null
-- last (domain.RekeyActivityNote). An element is read as text
-- (jsonb_array_elements_text): a string is re-keyed, a number or a boolean
-- becomes its text as a string, null stays null.
CREATE OR REPLACE FUNCTION _fork_rekey_ids(p_list jsonb, p_ids jsonb, p_pat text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN jsonb_typeof(p_list) = 'array'
                THEN (SELECT coalesce(jsonb_agg(o.v ORDER BY o.v COLLATE "C"), '[]'::jsonb)
                        FROM (SELECT _fork_rekey_pre(w.id, p_ids, p_pat) AS v FROM jsonb_array_elements_text(p_list) w(id)) o)
                ELSE p_list END;
$$;

-- _fork_rekey_activity_note is a step's note with, for an arbor.activity
-- note, the ids it names (owed children, held and pending calls) re-keyed by
-- p_ids (p_pat being _fork_rekey_pat(p_ids); domain.RekeyActivityNote): the
-- three lists only, every other field of the body kept as written, a field
-- of those names that is not a list kept; any other note is as it was.
CREATE OR REPLACE FUNCTION _fork_rekey_activity_note(p_note jsonb, p_ids jsonb, p_pat text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN p_note ->> 'type' = 'arbor.activity' AND jsonb_typeof(p_note -> 'body') = 'object'
                THEN jsonb_set(p_note, '{body}', (p_note -> 'body') ||
                         coalesce((SELECT jsonb_object_agg(k, _fork_rekey_ids(p_note #> ARRAY['body', k], p_ids, p_pat))
                                     FROM unnest(ARRAY['owed', 'held', 'pending']) k
                                    WHERE jsonb_typeof(p_note #> ARRAY['body', k]) = 'array'), '{}'::jsonb))
                ELSE p_note END;
$$;

CREATE OR REPLACE FUNCTION _fork_rekey_activity_note(p_note jsonb, p_ids jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT _fork_rekey_activity_note(p_note, p_ids, _fork_rekey_pat(p_ids));
$$;

-- _fork_rekey_note is a step's note with the ids it names re-keyed as a fork
-- re-keys the entries (domain.RekeyNotes): a loop note ("loop.*") and an
-- arbor.closed note (the actors a terminate closed) whole by
-- p_ids, an arbor.bound note whole by p_ids and p_bids (the binding ids; a
-- binding id wins over an agent id of the same key, wherever the text is in
-- the body), an arbor.activity note's lists (_fork_rekey_activity_note).
-- p_pat and p_bpat are _fork_rekey_pat of p_ids and of p_ids || p_bids, built
-- once by the fork. Any other note, arbor.state's included
-- (_fork_rekey_state_note), is as it was. A body is a jsonb, which holds "<",
-- ">", "&", U+2028 and U+2029 as themselves: domain.RekeyNotes reads the
-- escapes encoding/json writes for them (memory, SQLite) as the same.
CREATE OR REPLACE FUNCTION _fork_rekey_note(p_note jsonb, p_ids jsonb, p_pat text, p_bids jsonb, p_bpat text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN p_note ->> 'type' = 'arbor.activity' THEN _fork_rekey_activity_note(p_note, p_ids, p_pat)
        WHEN p_note ->> 'type' = 'arbor.bound' AND p_note -> 'body' IS NOT NULL
            THEN jsonb_set(p_note, '{body}', _fork_rekey_pre((p_note -> 'body')::text, coalesce(p_ids, '{}'::jsonb) || coalesce(p_bids, '{}'::jsonb), p_bpat)::jsonb)
        WHEN (left(p_note ->> 'type', 5) = 'loop.' OR p_note ->> 'type' = 'arbor.closed') AND p_note -> 'body' IS NOT NULL
            THEN jsonb_set(p_note, '{body}', _fork_rekey_pre((p_note -> 'body')::text, p_ids, p_pat)::jsonb)
        ELSE p_note END;
$$;

CREATE OR REPLACE FUNCTION _fork_rekey_note(p_note jsonb, p_ids jsonb, p_bids jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT _fork_rekey_note(p_note, p_ids, _fork_rekey_pat(p_ids), p_bids,
                            _fork_rekey_pat(coalesce(p_ids, '{}'::jsonb) || coalesce(p_bids, '{}'::jsonb)));
$$;

-- _fork_rekey_state_note is a step's note with, for an arbor.state note, the
-- hashes it names (sha256, and before when it has one) renamed by p_hashes
-- (old hash to the hash of the document re-keyed to the fork's ids,
-- domain.RekeyStateNote); a hash absent from it, a NULL or an empty p_hashes,
-- a note with no sha256 (missing or empty: no state change), and any other
-- note, are as they were.
CREATE OR REPLACE FUNCTION _fork_rekey_state_note(p_note jsonb, p_hashes jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN p_hashes IS NOT NULL AND p_note ->> 'type' = 'arbor.state' AND jsonb_typeof(p_note -> 'body') = 'object'
                     AND coalesce(p_note #>> ARRAY['body', 'sha256'], '') <> ''
                THEN jsonb_set(p_note, '{body}', (p_note -> 'body') ||
                         coalesce((SELECT jsonb_object_agg(k, to_jsonb(coalesce(p_hashes ->> (p_note #>> ARRAY['body', k]), p_note #>> ARRAY['body', k])))
                                     FROM unnest(ARRAY['sha256', 'before']) k
                                    WHERE jsonb_typeof(p_note #> ARRAY['body', k]) = 'string'), '{}'::jsonb))
                ELSE p_note END;
$$;

-- _blob_put stores p once in ledger_blob (model.md §2.12 "Fork") and is
-- its ref, the SHA-256 of its stored bytes in hex, the bytes as given; NULL
-- for none. A blob already stored is not written again, but locked FOR KEY
-- SHARE until the caller commits: a removal (_remove_rows) locks the blobs
-- it may delete FOR UPDATE before it looks for rows naming them, so it
-- either waits for this transaction and sees its row, or deletes the blob
-- first, and the loop stores it again. Sequential scans are off for it, as
-- for every procedure here that reads a table (the conventions above): its
-- lookup of the blob by sha is a seek however small ledger_blob was when
-- the connection planned it.
CREATE OR REPLACE FUNCTION _blob_put(p text)
RETURNS text LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_sha text;
BEGIN
    IF p IS NULL THEN
        RETURN NULL;
    END IF;
    v_sha := encode(sha256(convert_to(p, 'UTF8')), 'hex');
    LOOP
        INSERT INTO ledger_blob (sha, body) VALUES (v_sha, p) ON CONFLICT (sha) DO NOTHING;
        IF FOUND THEN
            RETURN v_sha;
        END IF;
        PERFORM 1 FROM ledger_blob b WHERE b.sha = v_sha FOR KEY SHARE;
        IF FOUND THEN
            RETURN v_sha;
        END IF;
    END LOOP;
END;
$$;

-- _blob_put of a jsonb the kernel built or an outbox payload: its text.
CREATE OR REPLACE FUNCTION _blob_put(p jsonb)
RETURNS text LANGUAGE sql AS $$
    SELECT _blob_put(p::text);
$$;

-- _blob_sha is the key _blob_put stores p under (NULL for none).
CREATE OR REPLACE FUNCTION _blob_sha(p text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT encode(sha256(convert_to(p, 'UTF8')), 'hex');
$$;

-- turn_step_read and outbox_read are the steps and outbox rows as every
-- read sees them: the bytes joined from ledger_blob, and a fork's copies
-- (at or before its fork_end) re-keyed with its fork_ids (domain.ForkRekey):
-- a fork shares its origin's bytes, written with the origin's actor ids.
-- Each row's blob is read by its key in a lateral subquery with a LIMIT, which
-- the planner neither flattens into a join nor reorders: for each row, a
-- lookup of ledger_blob by its key with the row's reference as the scan's own
-- condition. A plain LEFT JOIN left the planner an unparameterized walk of the
-- key's index with the reference as a join filter, once for each row, when it
-- made its plan over a ledger_blob of a few rows and a connection kept that
-- plan through an outage of distinct bodies (docs/tasks.md K-25,
-- docs/read-write.md §4.6, *A plan made young and kept*). The columns are
-- the rows' as they were before the bytes moved.
CREATE OR REPLACE VIEW turn_step_read AS
    SELECT t.agent_id, t.epoch, t.step,
           CASE WHEN t.pos <= s.fork_end THEN (CASE WHEN s.fork_rekey_one_pass THEN _fork_rekey(b.body, s.fork_ids) ELSE _fork_rekey_seq(b.body, s.fork_ids) END) ELSE b.body END AS entries,
           t.processed, t.final, t.committed_at, t.pos, t.meter, t.notes, t.session_step, t.projection
      FROM turn_step t
      LEFT JOIN LATERAL (SELECT lb.body FROM ledger_blob lb WHERE lb.sha = t.entries_ref LIMIT 1) b ON true
      -- the row's own session (docs/bugs.md K-83), not its agent's row to find it
      LEFT JOIN session s ON s.id = t.session_id;

CREATE OR REPLACE VIEW outbox_read AS
    SELECT o.pos, o.agent_id, o.epoch, o.idx, o.kind,
           (CASE WHEN o.pos <= s.fork_end THEN (CASE WHEN s.fork_rekey_one_pass THEN _fork_rekey(b.body, s.fork_ids) ELSE _fork_rekey_seq(b.body, s.fork_ids) END) ELSE b.body END)::jsonb AS payload,
           o.trace_context, o.created_at, o.pumped_at, o.for_whom, o.speaker, o.uncarried, o.session_id
      FROM outbox_event o
      LEFT JOIN LATERAL (SELECT lb.body FROM ledger_blob lb WHERE lb.sha = o.payload_ref LIMIT 1) b ON true
      -- the row's own session (docs/bugs.md K-83), not its agent's row to find it
      LEFT JOIN session s ON s.id = o.session_id;

CREATE OR REPLACE FUNCTION _notify_work(p_agent text, p_session text, p_hint text, p_seq bigint)
RETURNS void LANGUAGE sql AS $$
    SELECT pg_notify('agent_work', json_build_object(
        'agent_id', p_agent, 'session_id', p_session,
        'node_hint', coalesce(p_hint, ''), 'seq', p_seq)::text);
$$;

CREATE OR REPLACE FUNCTION _notify_evict(p_agent text, p_epoch bigint)
RETURNS void LANGUAGE sql AS $$
    SELECT pg_notify('agent_evict', json_build_object('agent_id', p_agent, 'new_epoch', p_epoch)::text);
$$;

CREATE OR REPLACE FUNCTION _valid_transition(p_from text, p_to text)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    -- domain.ValidAgentTransition
    SELECT (p_from, p_to) IN (('initializing', 'running'), ('initializing', 'parked'), ('running', 'parked'),
                              ('running', 'closing'), ('parked', 'closing'), ('parked', 'running'), ('closing', 'closed'));
$$;

-- _ledger_pos is the last allocated ledger position (0 before any): what a
-- StartNow binding begins at, and the binder's lower bound read at the
-- start of an operation (_deliver).
CREATE OR REPLACE FUNCTION _ledger_pos()
RETURNS bigint LANGUAGE sql AS $$
    SELECT coalesce(pg_sequence_last_value('ledger_pos'::regclass), 0);
$$;

-- session_head is a session's ledger head (domain.SessionSnapshot.Head):
-- the highest position any row of it holds, an actor's close included; 0
-- for none. It is the session's newest write end: every write records the
-- highest position it gave the session in write_end, in its own transaction
-- (_end_write, _end_write_since, or the procedure itself: insert_message,
-- commit_step, fork_session, import_session), so the head is one backward
-- probe of write_end's key, whatever the session's length, its actors or the
-- tables' statistics (SessionSnapshot reads it on every page of a paged
-- ledger read). The suite's every case checks it against every row's head
-- (store/postgres/session_head_test.go).
CREATE OR REPLACE FUNCTION session_head(p_session text)
RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT coalesce((SELECT w.pos FROM write_end w WHERE w.session_id = p_session ORDER BY w.pos DESC LIMIT 1), 0);
$$;

-- _end_write records the end of the write the calling procedure made in
-- session p_session (domain.LedgerEntry.ForkPoint): the highest position it
-- allocated, which is the last nextval of this connection. One row, in the
-- write's own transaction. The caller calls it only when it allocated a
-- position (else currval is an earlier transaction's).
CREATE OR REPLACE FUNCTION _end_write(p_session text)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO write_end (session_id, pos) VALUES (p_session, currval('ledger_pos'));
$$;

-- _end_write_since is _end_write for a write that may allocate nothing and
-- writes messages and outbox rows alone (a session's terminate, a sweep's
-- in each session it writes in): its end is the session's highest such
-- position past p_after, read once the session's row was taken, so every
-- position past it is the write's own; none, no end.
CREATE OR REPLACE FUNCTION _end_write_since(p_session text, p_after bigint)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO write_end (session_id, pos)
    SELECT p_session, x.pos FROM (SELECT greatest(
        (SELECT max(m.seq) FROM message m WHERE m.session_id = p_session AND m.seq > p_after),
        (SELECT max(o.pos) FROM outbox_event o JOIN agent a ON a.id = o.agent_id
          WHERE a.session_id = p_session AND o.pos > p_after)) AS pos) x
     WHERE x.pos IS NOT NULL;
$$;

-- _jsonb_array returns p as is when it is a JSON array and [] otherwise
-- (SQL NULL, JSON null), so array parameters can be looped without a guard.
CREATE OR REPLACE FUNCTION _jsonb_array(p jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN jsonb_typeof(p) = 'array' THEN p ELSE '[]'::jsonb END;
$$;

-- _path_depth counts the segments of a materialized path.
CREATE OR REPLACE FUNCTION _path_depth(p_path text)
RETURNS integer LANGUAGE sql IMMUTABLE AS $$
    SELECT length(p_path) - length(replace(p_path, '/', ''));
$$;

-- _like_prefix builds the LIKE pattern matching strict descendants of a
-- path, escaping the pattern characters an id could carry.
CREATE OR REPLACE FUNCTION _like_prefix(p_path text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT replace(replace(replace(p_path, '\', '\\'), '%', '\%'), '_', '\_') || '/%';
$$;

-- _unfinished reports whether the agent's newest committed step, whichever
-- epoch committed it, is not final: a turn left open (a crash, however many
-- claims ago, or a cap's stop) that is due work by itself unless parked.
CREATE OR REPLACE FUNCTION _unfinished(p_agent text)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT coalesce((SELECT NOT t.final FROM turn_step t WHERE t.agent_id = p_agent
                      ORDER BY t.epoch DESC, t.step DESC LIMIT 1), false);
$$;

-- _open_turn_waits is domain.OpenTurnWaits: the agent's newest step (a key
-- probe of turn_step, never a walk) is not final, the agent has failed
-- before (p_failed above 0: the first retry is at once) and the step's
-- commit time plus the backoff, 5 s doubling to 60 s (domain.OpenTurnBackoff),
-- is after p_now (at the not-before itself it does not wait); a terminate or
-- an unpark due claims during the wait, as it does a park. The schedule is
-- stated here a second time (5 * 2^(n-1), at most 60): the contract cases
-- TheBackoffDoublesFromFiveSecondsAndCapsAtASixtieth,
-- ClaimDuePassesOverAnOpenTurnUntilItsNotBefore and
-- ClaimAgentRefusesAnOpenTurnUntilItsNotBefore (domain/coordtest/backoff.go)
-- keep it equal to domain.OpenTurnBackoff on every store.
CREATE OR REPLACE FUNCTION _open_turn_waits(p_agent text, p_failed integer, p_now timestamptz)
RETURNS boolean LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
DECLARE
    v_final boolean;
    v_at    timestamptz;
BEGIN
    IF p_failed <= 0 THEN
        RETURN false;
    END IF;
    SELECT t.final, t.committed_at INTO v_final, v_at FROM turn_step t
     WHERE t.agent_id = p_agent ORDER BY t.epoch DESC, t.step DESC LIMIT 1;
    IF NOT FOUND OR v_final THEN
        RETURN false;
    END IF;
    IF p_now >= v_at + make_interval(secs => least(5 * power(2, least(p_failed, 10) - 1), 60)) THEN
        RETURN false;
    END IF;
    RETURN NOT EXISTS (SELECT 1 FROM message t
                        WHERE t.to_agent = p_agent AND t.kind IN ('terminate', 'unpark')
                          AND t.processed_at IS NULL AND t.deliver_at <= p_now);
END;
$$;

-- _insert_agent stores a row described by p_a, defaulting the columns the
-- in-memory store defaults (status -> initializing) plus created_at. The
-- path is always the store's (p_path); a caller-supplied value is ignored.
CREATE OR REPLACE FUNCTION _insert_agent(p_a agent, p_default_created timestamptz, p_path text)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    INSERT INTO agent (id, session_id, parent_id, path, definition_urn, modules, status, state, epoch,
                       lease_holder, lease_expires_at, last_turn_at, turn_count, failed_turns,
                       max_lifetime_at, created_at, closed_at, idle_secs, granted, caps,
                       name, state_release, instance_key, projection, initial_projection, principal_kind, principal_participant)
    VALUES (p_a.id, p_a.session_id, nullif(p_a.parent_id, ''), p_path, p_a.definition_urn,
            coalesce(p_a.modules, '{}'::jsonb), coalesce(nullif(p_a.status, ''), 'initializing'),
            p_a.state, coalesce(p_a.epoch, 0),
            nullif(p_a.lease_holder, ''),
            CASE WHEN nullif(p_a.lease_holder, '') IS NULL THEN NULL ELSE p_a.lease_expires_at END,
            p_a.last_turn_at, coalesce(p_a.turn_count, 0), coalesce(p_a.failed_turns, 0),
            p_a.max_lifetime_at, coalesce(p_a.created_at, p_default_created), p_a.closed_at,
            coalesce(p_a.idle_secs, 0), coalesce(p_a.granted, '[]'::jsonb), coalesce(p_a.caps, '[]'::jsonb),
            coalesce(p_a.name, ''), coalesce(p_a.state_release, ''), coalesce(p_a.instance_key, ''),
            p_a.projection, p_a.projection, coalesce(p_a.principal_kind, ''), coalesce(p_a.principal_participant, ''));
END;
$$;

-- _meter_plus is domain.Meter.Plus: two meters ({counter: n}) added, the
-- zero entries dropped.
CREATE OR REPLACE FUNCTION _meter_plus(p_a jsonb, p_b jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT coalesce(jsonb_object_agg(k, v), '{}'::jsonb)
      FROM (SELECT e.key AS k, sum((e.value #>> '{}')::bigint) AS v
              FROM (SELECT * FROM jsonb_each(coalesce(p_a, '{}'::jsonb))
                    UNION ALL SELECT * FROM jsonb_each(coalesce(p_b, '{}'::jsonb))) e
             GROUP BY e.key) x
     WHERE v <> 0;
$$;

-- _cap_crossings is domain.Crossings: p_scopes are the scopes a commit
-- evaluates, in the kernel's order ([{scope, actor, spent, caps}]: the
-- agent's actor caps over its own meter, its subtree, each ancestor's
-- subtree nearest first, the session), p_added what it adds. reached is
-- every threshold the sum crosses (before < at <= after), stops every stop
-- threshold the sum reaches while the commit adds to its counter; both as
-- cap_reached bodies, in scope, cap, threshold order.
CREATE OR REPLACE FUNCTION _cap_crossings(p_scopes jsonb, p_added jsonb, OUT reached jsonb, OUT stops jsonb)
LANGUAGE sql IMMUTABLE AS $$
    WITH t AS (
        SELECT so, co, tho, sc ->> 'scope' AS scope, coalesce(sc ->> 'actor', '') AS actor, c ->> 'counter' AS counter,
               (th ->> 'at')::bigint AS at_, th ->> 'action' AS action,
               coalesce((sc -> 'spent' ->> (c ->> 'counter'))::bigint, 0) AS before,
               coalesce((p_added ->> (c ->> 'counter'))::bigint, 0) AS added
          FROM jsonb_array_elements(p_scopes) WITH ORDINALITY AS s(sc, so),
               jsonb_array_elements(_jsonb_array(sc -> 'caps')) WITH ORDINALITY AS cc(c, co),
               jsonb_array_elements(_jsonb_array(c -> 'thresholds')) WITH ORDINALITY AS tt(th, tho)
         WHERE c ->> 'scope' = sc ->> 'scope'
    ), r AS (
        SELECT t.*, jsonb_strip_nulls(jsonb_build_object('counter', counter, 'scope', scope, 'actor', nullif(actor, ''),
                                                         'at', at_, 'spent', before + added, 'action', action)) AS body
          FROM t
    )
    SELECT coalesce((SELECT jsonb_agg(r.body ORDER BY r.so, r.co, r.tho) FROM r WHERE r.before < r.at_ AND r.before + r.added >= r.at_), '[]'::jsonb),
           coalesce((SELECT jsonb_agg(r.body ORDER BY r.so, r.co, r.tho) FROM r WHERE r.action = 'stop' AND r.added > 0 AND r.before + r.added >= r.at_), '[]'::jsonb);
$$;

-- _path_ancestors are the ids above an agent on its path, nearest first.
CREATE OR REPLACE FUNCTION _path_ancestors(p_path text)
RETURNS text[] LANGUAGE sql IMMUTABLE AS $$
    SELECT coalesce(array_agg(seg ORDER BY ord DESC), '{}')
      FROM unnest(string_to_array(trim(leading '/' from p_path), '/')) WITH ORDINALITY u(seg, ord)
     WHERE ord < cardinality(string_to_array(trim(leading '/' from p_path), '/')) AND seg <> '';
$$;

-- set_caps is CoordinationStore.SetCaps: the caps of one agent of the
-- session, or the session's own (p_agent ''); validated by the caller. The
-- session row is locked as a commit locks it, so a commit evaluates the
-- caps before or after, never half.
CREATE OR REPLACE FUNCTION set_caps(p_session text, p_agent text, p_caps jsonb)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    PERFORM 1 FROM session s WHERE s.id = p_session FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF (SELECT s.status FROM session s WHERE s.id = p_session) = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    IF coalesce(p_agent, '') = '' THEN
        UPDATE session s SET caps = _jsonb_array(p_caps) WHERE s.id = p_session;
        RETURN;
    END IF;
    UPDATE agent x SET caps = _jsonb_array(p_caps) WHERE x.id = p_agent AND x.session_id = p_session;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
END;
$$;

-- _holds is domain.Holds, the address rule (docs/2026-10-04-design-kernel.md §4,
-- §7.3b): p_from may send to p_to iff they share a session and p_to is
-- p_from itself, its parent or a child, or p_from holds its address by a
-- grant (agent.granted: its id, or @root:<definition> when p_to is a root
-- of that definition, a peer edge), a shared peer group (two children of
-- one parent holding the same @peers:<group>), or @session (the supervisor's
-- reach).
CREATE OR REPLACE FUNCTION _holds(p_from agent, p_to agent)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT p_to.id IS NOT NULL AND p_from.id IS NOT NULL AND p_to.session_id = p_from.session_id
       AND (p_to.id = p_from.id OR p_to.id = p_from.parent_id OR p_to.parent_id = p_from.id
            OR p_from.granted ? p_to.id OR p_from.granted ? '@session'
            OR (coalesce(p_to.parent_id, '') = '' AND p_from.granted ? ('@root:' || split_part(p_to.definition_urn, ':', 2)))
            OR (coalesce(p_to.parent_id, '') = coalesce(p_from.parent_id, '')
                AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(p_from.granted) g
                             WHERE g LIKE '@peers:%' AND p_to.granted ? g)))
$$;

-- _ends_session is domain.Agent.EndsSession: p_a is a root holding
-- @end-session, which its session's open grants when its definition
-- declares that it ends its own session (model.md §7.5).
CREATE OR REPLACE FUNCTION _ends_session(p_a agent)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT p_a.parent_id IS NULL AND coalesce(p_a.granted ? '@end-session', false)
$$;

-- _may_address is the address rule for a message inserted outside a step:
-- an agent's (from_agent set) must go to an address it holds (_holds); a
-- client's (no sender) is judged by grants, not here.
CREATE OR REPLACE FUNCTION _may_address(p_from text, p_to text)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT p_from IS NULL OR p_from = '' OR NOT EXISTS (SELECT 1 FROM agent f WHERE f.id = p_from) OR EXISTS (
        SELECT 1 FROM agent f, agent t WHERE f.id = p_from AND t.id = p_to AND _holds(f, t))
$$;

-- _insert_message assigns the next ledger position as seq and stores a copy;
-- NULL deliver_at and created_at default to p_now (or to each other when
-- p_now is NULL).
CREATE OR REPLACE FUNCTION _insert_message(p_m message, p_now timestamptz)
RETURNS message LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_row message;
BEGIN
    INSERT INTO message (message_id, session_id, to_agent, from_agent, kind, payload, deliver_at,
                         trace_context, created_at, speaker)
    VALUES (p_m.message_id, p_m.session_id, p_m.to_agent, nullif(p_m.from_agent, ''), p_m.kind, p_m.payload,
            coalesce(p_m.deliver_at, p_now, p_m.created_at), coalesce(p_m.trace_context, ''),
            coalesce(p_m.created_at, p_now, p_m.deliver_at),
            CASE WHEN jsonb_typeof(p_m.speaker) = 'null' THEN NULL ELSE p_m.speaker END)
    RETURNING * INTO v_row;
    RETURN v_row;
END;
$$;

-- _definition_name is an agent's definition from its urn (domain.DefinitionName):
-- app:name:version's name, '' when the urn is malformed.
CREATE OR REPLACE FUNCTION _definition_name(p_urn text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN coalesce(p_urn, '') ~ '^[^:]+:[^:]+:([A-Za-z0-9.+][A-Za-z0-9.+-]*)?$' THEN split_part(p_urn, ':', 2) ELSE '' END;
$$;

-- _bounces says a message comes back to its sender when its addressee will
-- not take it (domain.Bounces): one actor's to another; never a bounce, a
-- terminate, a wake or an unpark, a spawn's first message (known by its
-- place, its id 'spawn:<child>', domain.SpawnMessageID, whatever its kind),
-- a message to oneself, a binding's delivery, or a post from outside.
CREATE OR REPLACE FUNCTION _bounces(p_m message)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT coalesce(p_m.from_agent, '') <> '' AND p_m.from_agent <> p_m.to_agent AND p_m.via IS NULL
       AND left(p_m.message_id, 6) <> 'spawn:'
       AND p_m.kind NOT IN ('undeliverable', 'terminate', 'wake', 'unpark');
$$;

-- _undeliverable is a bounce's payload (domain.UndeliverablePayload): why,
-- who did not take it, and the message's id, kind and payload.
CREATE OR REPLACE FUNCTION _undeliverable(p_reason text, p_to agent, p_id text, p_kind text, p_payload jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT jsonb_build_object('reason', p_reason,
                              'to', jsonb_build_object('id', p_to.id, 'definition', _definition_name(p_to.definition_urn)),
                              'id', p_id, 'kind', p_kind, 'payload', coalesce(p_payload, 'null'::jsonb));
$$;

-- _bounce writes the bounce of p_m, which p_to did not take for p_reason
-- (domain.BouncesTo, domain.BounceOf): to its sender while that sender is
-- an actor of its session that is not closed, from p_to, due now, with the
-- message's speaker and trace; and the sender's work.
CREATE OR REPLACE FUNCTION _bounce(p_m message, p_to agent, p_reason text, p_now timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s   agent;
    v_seq bigint;
BEGIN
    IF NOT _bounces(p_m) THEN
        RETURN;
    END IF;
    SELECT x.* INTO v_s FROM agent x WHERE x.id = p_m.from_agent;
    IF NOT FOUND OR v_s.session_id <> p_m.session_id OR v_s.status = 'closed' THEN
        RETURN;
    END IF;
    v_seq := nextval('ledger_pos');
    INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context, created_at, speaker)
    VALUES (v_seq, 'undeliverable:' || p_m.message_id, p_m.session_id, v_s.id, p_to.id, 'undeliverable',
            _undeliverable(p_reason, p_to, p_m.message_id, p_m.kind, p_m.payload),
            p_now, coalesce(p_m.trace_context, ''), p_now, p_m.speaker);
    PERFORM _notify_work(v_s.id, v_s.session_id, v_s.lease_holder, v_seq);
END;
$$;

-- _session_successor_call owes the successor's open when a root ended the
-- session naming one (domain.SuccessorCallOf): never for a fork or a session
-- continued. It reads the outcome event's payload, so every blob the
-- closing transaction names must be put before it runs.
CREATE OR REPLACE FUNCTION _session_successor_call(p_session text)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s session;
BEGIN
    SELECT * INTO v_s FROM session x WHERE x.id = p_session;
    IF v_s.forked_from IS NULL AND v_s.successor = '' THEN
        -- K-71: EXECUTE so this statement is planned for its values on each call (a plan kept from a
        -- young table read it all); the text is a constant and every value goes through USING.
        EXECUTE 'INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name, successor)
        SELECT $1, $2, $3, $4, '''', ''session_successor'',
               jsonb_strip_nulls(jsonb_build_object(''params'', e.payload -> ''successor'' -> ''params'', ''labels'', e.payload -> ''successor'' -> ''labels''))
          FROM outbox_read e JOIN agent a ON a.id = e.agent_id
         WHERE a.session_id = $5 AND e.kind = ''outcome'' AND jsonb_typeof(e.payload -> ''successor'') = ''object''
         ORDER BY e.pos LIMIT 1'
          USING v_s.id, v_s.app, v_s.partition, v_s.revision, p_session;
    END IF;
END;
$$;

-- _maybe_close_session closes the session once no agent in it is alive.
-- A session closes with its last agent; the close records the outcome event
-- (§7.5a) unless a hook staged one: the entry root's first terminate reason
-- says why it ended (later ones repeat the cause), and an entry root closed
-- without one was killed. The outcome's agent_id is the session's
-- entry_agent, which always has an agent row: the open sets it only to a
-- root written in the same call ('' for an instanced root, whose row comes
-- later; usecase.CreateSession), a fork and an import carry it with their
-- agents, and an agent row is deleted only with its session. So the insert
-- never breaks the outbox's foreign key, where the memory and SQLite stores,
-- finding no row for the entry, would fall back to the first root.
--
-- It returns NULL when the session did not close, else the body of the
-- outcome blob a deferred close (p_defer, commit_step's) has named by its sha
-- and not put ('' when there is none): the caller puts it with its other
-- blobs, in sha order, then runs _session_successor_call and _keep_outcome
-- (both read blobs). Not deferred, it puts the blob itself, as one put is
-- the transaction's only one (kill_subtree, terminate_session).
CREATE OR REPLACE FUNCTION _maybe_close_session(p_session text, p_now timestamptz, p_defer boolean DEFAULT false)
RETURNS text LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_entry  text;
    v_epoch  bigint;
    v_reason text;
    v_s      session;
    v_has    boolean;
    v_body   text;
BEGIN
    UPDATE session s
       SET status = 'closed', closed_at = p_now
     WHERE s.id = p_session
       AND s.status <> 'closed'
       AND NOT EXISTS (SELECT 1 FROM agent x WHERE x.session_id = p_session AND x.status <> 'closed')
    RETURNING * INTO v_s;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    -- the close owes each module the app uses its session_closed
    PERFORM _owe_lifecycle(v_s, 'session_closed', NULL);
    -- and, when a root ended it naming a successor, the successor's open
    -- (_session_successor_call); a deferred close does it after its blobs
    -- are put (the call reads the outcome event's payload by its blob)
    IF NOT p_defer THEN
        PERFORM _session_successor_call(p_session);
    END IF;
    -- K-71: EXECUTE so this statement is planned for its values on each call (a plan kept from a
    -- young table read it all); the text is a constant and every value goes through USING.
    EXECUTE 'SELECT EXISTS (SELECT 1 FROM outbox_event e JOIN agent a ON a.id = e.agent_id
                WHERE a.session_id = $1 AND e.kind = ''outcome'')'
       INTO v_has USING p_session;
    IF v_has THEN
        IF NOT p_defer THEN
            PERFORM _keep_outcome(p_session);
        END IF;
        RETURN '';
    END IF;
    SELECT coalesce(s.entry_agent, (SELECT a.id FROM agent a WHERE a.session_id = p_session AND a.parent_id IS NULL
                                     ORDER BY a.created_at, a.id LIMIT 1))
      INTO v_entry FROM session s WHERE s.id = p_session;
    IF v_entry IS NULL THEN
        RETURN '';
    END IF;
    SELECT a.epoch INTO v_epoch FROM agent a WHERE a.id = v_entry;
    SELECT m.payload ->> 'reason' INTO v_reason
      FROM message m WHERE m.to_agent = v_entry AND m.kind = 'terminate' ORDER BY m.seq ASC LIMIT 1;
    v_reason := coalesce(nullif(v_reason, ''), 'crashed');
    v_body := jsonb_build_object(
                'status', CASE v_reason
                              WHEN 'resolved' THEN 'succeeded'
                              WHEN 'transferred' THEN 'succeeded'
                              WHEN 'terminated' THEN 'succeeded'
                              WHEN 'closed_by_client' THEN 'cancelled'
                              WHEN 'idle' THEN 'closed'
                              WHEN 'max_lifetime' THEN 'closed'
                              ELSE 'failed' END,
                'end_reason', v_reason)::text;
    -- a deferred close names the blob and hands its body back: the caller
    -- puts it with its other blobs, in sha order (K-88)
    INSERT INTO outbox_event (agent_id, session_id, epoch, idx, pos, kind, payload_ref, trace_context, created_at, pumped_at, prev_pos)
    VALUES (v_entry, p_session, coalesce(v_epoch, 0), 0, nextval('ledger_pos'), 'outcome',
            CASE WHEN p_defer THEN _blob_sha(v_body) ELSE _blob_put(v_body) END,
            '', p_now, NULL, (SELECT r.out_pos FROM agent r WHERE r.id = v_entry));
    -- the outcome has an audience (for_whom ''): the entry actor's last row
    UPDATE agent r SET out_pos = currval('ledger_pos') WHERE r.id = v_entry;
    IF p_defer THEN
        RETURN v_body;
    END IF;
    PERFORM _keep_outcome(p_session);
    RETURN '';
END;
$$;

-- _keep_outcome writes the outcome of the session's last outcome event (a
-- hook's, a fork's copy or the close's own) on its row (domain.Session.
-- Outcome), in the write that closes it. No event, no outcome.
CREATE OR REPLACE FUNCTION _keep_outcome(p_session text)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    UPDATE session x
       SET outcome = (SELECT CASE WHEN coalesce(e.payload ->> 'status', '') <> '' THEN e.payload END
                        FROM outbox_read e JOIN agent a ON a.id = e.agent_id
                       WHERE a.session_id = p_session AND e.kind = 'outcome'
                       ORDER BY e.pos DESC LIMIT 1)
     WHERE x.id = p_session;
END;
$$;

-- _transition applies a status change and its side effects. The caller has
-- already validated the transition.
-- p_reason is why the agent closes (terminated | closed_by_client | max_lifetime | idle);
-- it rides on the terminate message and is the end_reason later.
-- p_pos is where a root's close is when the closing write has a row of its
-- own (commit_step: the closing step); a close records its position
-- (domain.Agent.ClosedPos): a child's child_event row, else p_pos, else the
-- next position, taken for itself.
-- p_defer is commit_step's: a move to closed that closes the session defers
-- the outcome blob (_maybe_close_session); the return is that call's (NULL
-- for any other move).
CREATE OR REPLACE FUNCTION _transition(p_agent text, p_to text, p_now timestamptz, p_reason text DEFAULT 'terminated', p_pos bigint DEFAULT 0, p_defer boolean DEFAULT false)
RETURNS text LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    ag       agent;
    v_seq    bigint;
    v_pos    bigint;
    v_unread message[];
    v_m      message;
    v_ret    text;
BEGIN
    UPDATE agent SET status = p_to WHERE id = p_agent RETURNING * INTO ag;
    IF p_to = 'closing' THEN
        -- one terminate message; the next claim runs onTerminate
        v_seq := nextval('ledger_pos');
        INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at,
                             trace_context, created_at)
        VALUES (v_seq, 'terminate-' || ag.id || '-' || v_seq, ag.session_id, ag.id, ag.id, 'terminate',
                jsonb_build_object('reason', coalesce(p_reason, 'terminated')), p_now, '', p_now);
        PERFORM _notify_work(ag.id, ag.session_id, ag.lease_holder, v_seq);
    ELSIF p_to = 'closed' THEN
        v_pos := CASE WHEN ag.parent_id IS NULL AND coalesce(p_pos, 0) > 0 THEN p_pos ELSE nextval('ledger_pos') END;
        UPDATE agent SET lease_holder = NULL, lease_expires_at = NULL, closed_at = p_now, closed_pos = v_pos
         WHERE id = p_agent;
        SELECT coalesce(array_agg(m ORDER BY m.seq), '{}') INTO v_unread
          FROM message m WHERE m.to_agent = ag.id AND m.processed_at IS NULL;
        -- inbox arriving during closing is ledger-only: mark everything processed
        -- (no processed position: nothing consumed these, so nothing taps them)
        UPDATE message SET processed_at = p_now, processed_epoch = ag.epoch
         WHERE to_agent = ag.id AND processed_at IS NULL;
        -- the child publishes its close in the same write (§7.3a): its
        -- spawn binding delivers it to the parent (domain.ChildEventPayload)
        IF ag.parent_id IS NOT NULL THEN
            INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at)
            VALUES (v_pos, ag.session_id, ag.id, ag.epoch, 'child_event',
                    jsonb_strip_nulls(jsonb_build_object('child', ag.id, 'template', ag.definition_urn, 'event', 'closed', 'status', 'closed',
                                                         'spent_micros', nullif(coalesce((ag.subtree ->> 'cost_micros')::bigint, 0), 0))),
                    p_now);
        END IF;
        -- what another actor sent it and it never read goes back to its
        -- sender (domain.Bounces), after the close's own row, in the order
        -- received
        FOREACH v_m IN ARRAY v_unread LOOP
            PERFORM _bounce(v_m, ag, 'closed', p_now);
        END LOOP;
        v_ret := _maybe_close_session(ag.session_id, p_now, p_defer);
    END IF;
    RETURN v_ret;
END;
$$;

-- _subtree enumerates an agent and its descendants, parents before children.
-- The children of each actor are read by a probe of agent_parent_idx for
-- that actor alone (the lateral subquery, with OFFSET 0 so that it is not
-- pulled up into the join): the plain join was planned as a hash join over
-- a bitmap of every row that has a parent, whatever the actor's subtree,
-- and an own close now walks one on every commit that moves an actor to
-- closing (docs/tasks.md K-5; plans/ownclose_plan_test.go).
CREATE OR REPLACE FUNCTION _subtree(p_root text)
RETURNS SETOF text LANGUAGE sql STABLE AS $$
    WITH RECURSIVE t AS (
        SELECT a.id, a.created_at, 0 AS depth FROM agent a WHERE a.id = p_root
        UNION ALL
        SELECT c.id, c.created_at, t.depth + 1
          FROM t, LATERAL (SELECT k.id, k.created_at FROM agent k WHERE k.parent_id = t.id OFFSET 0) c
    )
    SELECT t.id FROM t ORDER BY t.depth, t.created_at, t.id;
$$;

-- _terminate_subtree marks every live agent under p_root closing; the caller
-- has verified p_root exists. It returns the ids it closed, in the order it
-- closed them (parents before children, level by level, oldest first).
CREATE OR REPLACE FUNCTION _terminate_subtree(p_root text, p_now timestamptz, p_reason text)
RETURNS text[] LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id     text;
    v_status text;
    v_ids    text[] := '{}';
BEGIN
    FOR v_id IN SELECT * FROM _subtree(p_root) LOOP
        SELECT x.status INTO v_status FROM agent x WHERE x.id = v_id FOR NO KEY UPDATE;
        IF v_status IN ('initializing', 'running', 'parked') THEN
            PERFORM _transition(v_id, 'closing', p_now, p_reason);
            v_ids := v_ids || v_id;
        END IF;
    END LOOP;
    RETURN v_ids;
END;
$$;

-- ---- bindings (docs/2026-10-04-design-kernel.md §5) ------------------------------------
-- A binding watches an outbox, matches by type, and pushes each match to a
-- target. The rules are domain.MatchBinding; the binder (_deliver) runs at
-- the end of every procedure that writes entries, set-based.

-- _binding_depth is domain.MatchBinding's source rule: how deep under what
-- p_b watches the actor p_src is (0 = the watched actor itself), or NULL
-- when p_b does not watch it. p_src is NULL for a session fact. An actor
-- target never hears its own entries; a stream hears a descendant only
-- when it is exposed (its row carries the http module).
CREATE OR REPLACE FUNCTION _binding_depth(p_b binding, p_src agent)
RETURNS integer LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN p_b.source_kind = 'session' THEN CASE WHEN p_src.id IS NULL THEN 0 END
        WHEN p_src.id IS NULL OR p_src.session_id <> p_b.session_id OR p_src.id = nullif(p_b.target_actor, '') THEN NULL
        ELSE (SELECT CASE WHEN d > 0 AND (NOT p_b.descendants OR (p_b.target_stream <> '' AND NOT (p_src.modules ? 'http')))
                          THEN NULL ELSE d END
                FROM (SELECT CASE p_b.source_kind
                        WHEN 'actor' THEN cardinality(x.s) - array_position(x.s, p_b.source_actor)
                        WHEN 'definition' THEN (SELECT cardinality(x.s) - 1 FROM agent r
                                                 WHERE r.id = x.s[1] AND r.parent_id IS NULL
                                                   AND split_part(r.definition_urn, ':', 2) = p_b.source_definition)
                        WHEN 'forest' THEN CASE WHEN x.s[1] <> p_b.source_actor THEN cardinality(x.s) - 1 END
                      END AS d
                        FROM (SELECT string_to_array(trim(both '/' from p_src.path), '/') AS s) x) y)
    END;
$$;

-- _binding_types is domain.MatchBinding's type rule
-- (domain.BindingTypeMatches): an entry matches the binding's types, every
-- type when it names none; a heard entry also matches 'heard:<kind>' for
-- the kind of the message it heard (its body's type).
CREATE OR REPLACE FUNCTION _binding_types(p_b binding, p_entry text, p_type text, p_body jsonb)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT cardinality(p_b.types) = 0 OR p_type = ANY (p_b.types)
        OR (p_type = 'heard' AND jsonb_typeof(p_body) = 'object' AND coalesce(p_body ->> 'type', '') <> ''
            AND ('heard:' || (p_body ->> 'type')) = ANY (p_b.types));
$$;

-- _binding_roles is domain.MatchBinding's role rule (domain.FactRoleMatches):
-- a binding that names roles delivers only an entry whose body's role is
-- one of them (a session source's participant facts); one that names none,
-- every entry.
CREATE OR REPLACE FUNCTION _binding_roles(p_b binding, p_body jsonb)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT cardinality(p_b.source_roles) = 0
        OR (jsonb_typeof(p_body) = 'object' AND coalesce(p_body ->> 'role', '') = ANY (p_b.source_roles));
$$;

-- _deliver is the binder: every entry of p_session past position p_after
-- (an outbox row, an event row) is matched
-- against the session's actor-target bindings (p_only: that one binding)
-- and delivered as one inbox message per (binding, entry), id
-- 'bind:<binding>:<pos>' (domain.DeliveryMessage), skipping an entry at or
-- below the binding's start, a closed target, and a pair already
-- delivered. The insert is one ordered insert-select: the matches sorted by
-- entry position then binding id feed nextval in that order. Each
-- binding's position moves to the highest entry it delivered (in id order,
-- so two commits lock bindings alike), and each target gets one work
-- notice. p_after is _ledger_pos() read before the operation allocated
-- anything: the range may hold another transaction's committed entries,
-- which the unique delivery id makes harmless; an uncommitted one is
-- invisible here and its own transaction delivers it.
-- The entries are read once (MATERIALIZED: the matching below is driven from
-- the bindings, which would otherwise evaluate them once per binding and
-- read the session's actors each time: docs/tasks.md K-61).
CREATE OR REPLACE FUNCTION _deliver(p_session text, p_after bigint, p_node text, p_only text DEFAULT NULL)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_done jsonb;
    v_b    jsonb;
BEGIN
    WITH e AS MATERIALIZED (
        SELECT o.pos, o.agent_id AS source, 'outbox'::text AS entry, o.kind AS type, o.payload AS body,
               o.trace_context AS trace, o.created_at AS at, o.speaker
          FROM outbox_read o JOIN agent a ON a.id = o.agent_id
         WHERE a.session_id = p_session AND o.pos > p_after
        UNION ALL
        SELECT v.pos, nullif(v.agent_id, ''), 'event', v.kind, v.payload, '', v.created_at, NULL::jsonb
          FROM ledger_event v
         WHERE v.session_id = p_session AND v.pos > p_after
    ), q AS (
        SELECT b.id AS binding, b.made, b.target_actor, e.*, src.definition_urn AS source_urn,
               _binding_depth(b, src) AS depth
          FROM e
          JOIN binding b ON b.session_id = p_session AND b.target_actor <> '' AND (p_only IS NULL OR b.id = p_only)
                        AND e.pos > b.start_pos AND _binding_types(b, e.entry, e.type, e.body) AND _binding_roles(b, e.body)
          JOIN agent t ON t.id = b.target_actor AND t.status <> 'closed'
          LEFT JOIN agent src ON src.id = e.source
    ), ins AS (
        INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at,
                             trace_context, created_at, via, speaker)
        SELECT nextval('ledger_pos'), 'bind:' || r.binding || ':' || r.pos, p_session, r.target_actor, r.source, r.type,
               coalesce(r.body, 'null'::jsonb), r.at, coalesce(r.trace, ''), r.at,
               jsonb_strip_nulls(jsonb_build_object('binding', r.binding, 'made', r.made, 'entry', r.entry, 'pos', r.pos,
                                                    'depth', nullif(r.depth, 0), 'source_urn', nullif(r.source_urn, ''))),
               r.speaker
          FROM (SELECT q.* FROM q
                 WHERE q.depth IS NOT NULL
                   AND NOT EXISTS (SELECT 1 FROM message x WHERE x.message_id = 'bind:' || q.binding || ':' || q.pos AND x.via IS NOT NULL)
                 ORDER BY q.pos, q.binding) r
        ON CONFLICT (message_id) WHERE via IS NOT NULL DO NOTHING
        RETURNING seq, to_agent, via ->> 'binding' AS binding, (via ->> 'pos')::bigint AS pos
    )
    SELECT jsonb_build_object(
               'bindings', coalesce((SELECT jsonb_agg(jsonb_build_object('id', i.binding, 'pos', i.pos) ORDER BY i.binding)
                                       FROM (SELECT ins.binding, max(ins.pos) AS pos FROM ins GROUP BY ins.binding) i), '[]'::jsonb),
               'targets', coalesce((SELECT jsonb_agg(jsonb_build_object('id', t.to_agent, 'seq', t.seq) ORDER BY t.to_agent)
                                      FROM (SELECT ins.to_agent, min(ins.seq) AS seq FROM ins GROUP BY ins.to_agent) t), '[]'::jsonb))
      INTO v_done;
    FOR v_b IN SELECT value FROM jsonb_array_elements(v_done -> 'bindings') LOOP
        UPDATE binding x SET position = greatest(x.position, (v_b ->> 'pos')::bigint) WHERE x.id = v_b ->> 'id';
    END LOOP;
    FOR v_b IN SELECT value FROM jsonb_array_elements(v_done -> 'targets') LOOP
        PERFORM _notify_work(v_b ->> 'id', p_session, p_node, (v_b ->> 'seq')::bigint);
    END LOOP;
END;
$$;

-- _insert_binding stores the binding p_e (domain.Binding as bindingJSON) in
-- p_session: a StartNow one begins at the current ledger position; one
-- that begins at 0 with an actor target is handed the history at once.
-- created_pos (domain.Binding.Created) is the last position this write
-- drew (currval: the sequence is every session's, so its last value may be
-- another session's, past this write's own end, and a fork at the end would
-- drop the binding); p_drew is whether the write drew one before the call
-- (else currval is an earlier transaction's), and 0 when it did not.
CREATE OR REPLACE FUNCTION _insert_binding(p_e jsonb, p_session text, p_node text, p_drew boolean)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_start bigint;
BEGIN
    v_start := CASE WHEN coalesce((p_e ->> 'start_now')::boolean, false) THEN _ledger_pos()
                    ELSE coalesce((p_e ->> 'position')::bigint, 0) END;
    INSERT INTO binding (id, session_id, source_kind, source_actor, source_definition, descendants, source_roles, types,
                         target_actor, target_stream, made, position, start_pos, created_pos)
    VALUES (p_e ->> 'id', p_session, p_e ->> 'source_kind', coalesce(p_e ->> 'source_actor', ''),
            coalesce(p_e ->> 'source_definition', ''), coalesce((p_e ->> 'descendants')::boolean, false),
            coalesce((SELECT array_agg(t) FROM jsonb_array_elements_text(_jsonb_array(p_e -> 'source_roles')) t), '{}'),
            coalesce((SELECT array_agg(t) FROM jsonb_array_elements_text(_jsonb_array(p_e -> 'types')) t), '{}'),
            coalesce(p_e ->> 'target_actor', ''), coalesce(p_e ->> 'target_stream', ''), coalesce(p_e ->> 'made', ''),
            v_start, v_start, CASE WHEN p_drew THEN currval('ledger_pos') ELSE 0 END);
    IF v_start = 0 AND coalesce(p_e ->> 'target_actor', '') <> '' THEN
        PERFORM _deliver(p_session, 0, p_node, p_e ->> 'id');
    END IF;
END;
$$;

-- _stream_binding is the binding a root's definition makes to its stream
-- (domain.StreamBinding), as _insert_binding reads one.
CREATE OR REPLACE FUNCTION _stream_binding(p_root text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT jsonb_build_object('id', p_root || ':stream', 'source_kind', 'actor', 'source_actor', p_root, 'descendants', true,
                              'target_stream', p_root, 'made', 'definition', 'start_now', true);
$$;

-- _check_bindings refuses bindings no store could keep: an id taken or
-- repeated (conflict.duplicate); an actor target, stream or actor/forest
-- source that is neither in p_known nor an agent of p_session
-- (not_found.agent). Their shape the caller validated (domain.Binding.Validate).
CREATE OR REPLACE FUNCTION _check_bindings(p_bindings jsonb, p_session text, p_known text[])
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_dup text;
BEGIN
    -- each element probes binding by its key: a scalar subquery per element,
    -- which no plan can make a hash of the whole table (an EXISTS here was
    -- planned as a hashed subplan over every binding of the database, on
    -- every commit that makes one: docs/tasks.md K-19)
    SELECT t.id INTO v_dup
      FROM (SELECT e ->> 'id' AS id FROM jsonb_array_elements(_jsonb_array(p_bindings)) e) t
     WHERE (SELECT true FROM binding x WHERE x.id = t.id LIMIT 1) IS NOT NULL
        OR (SELECT count(*) FROM jsonb_array_elements(_jsonb_array(p_bindings)) f WHERE f ->> 'id' = t.id) > 1
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: binding "%" already exists', v_dup;
    END IF;
    SELECT r INTO v_dup
      FROM jsonb_array_elements(_jsonb_array(p_bindings)) e,
           LATERAL (SELECT coalesce(e ->> 'target_actor', '') || coalesce(e ->> 'target_stream', '')
                    UNION ALL
                    SELECT coalesce(e ->> 'source_actor', '') WHERE e ->> 'source_kind' IN ('actor', 'forest')) refs(r)
     WHERE NOT r = ANY (coalesce(p_known, '{}'))
       AND NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = r AND x.session_id = p_session)
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', v_dup;
    END IF;
END;
$$;

-- list_bindings is a session's bindings, by id.
CREATE OR REPLACE FUNCTION list_bindings(p_session text)
RETURNS SETOF binding LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM session x WHERE x.id = p_session) THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    RETURN QUERY SELECT b.* FROM binding b WHERE b.session_id = p_session ORDER BY b.id;
END;
$$;

-- _stream_binding_of is the stream binding that carries an outbox row of
-- agent p_src of kind p_kind with body p_body: the lowest id of its
-- session's stream bindings that matches (domain.MatchBinding), NULL for
-- none.
CREATE OR REPLACE FUNCTION _stream_binding_of(p_src agent, p_kind text, p_body jsonb)
RETURNS text LANGUAGE sql STABLE AS $$
    SELECT b.id FROM binding b
     WHERE b.session_id = p_src.session_id AND b.target_stream <> ''
       AND _binding_types(b, 'outbox', p_kind, p_body) AND _binding_depth(b, p_src) IS NOT NULL
     ORDER BY b.id LIMIT 1;
$$;

-- _stream_prev_search is _stream_prev's search, the only way to a stream's
-- previous row when a stream binding of the session names types (below).
--
-- _stream_prev_search: the position of stream binding p_b's row before p_pos
-- (domain.StreamEntry.Prev): the stream's previous row, delivered or not,
-- whoever it is addressed to; 0 for none. Each agent the binding can carry
-- is searched backward from p_pos, a chunk of its rows at a time by the
-- (agent_id, pos) index (outbox_pos_idx, the rows alone, their bodies
-- read only when a binding's types need one), down to the best row found
-- so far; the binding test (_stream_binding_of's, written out) is run on each row in turn
-- and the search of an agent stops at its first row the binding carries,
-- so it is never run on rows below it. stream_backlog calls it once per
-- stream and page, never once per row.
CREATE OR REPLACE FUNCTION _stream_prev_search(p_b binding, p_pos bigint)
RETURNS bigint LANGUAGE plpgsql STABLE
SET enable_seqscan = off
-- no bitmap scan: with no statistics (a table never analyzed) the planner
-- chose a Bitmap Heap Scan of the actor's rows over outbox_pos_idx's range,
-- reading them all (docs/tasks.md K-26, docs/read-write.md §4.6)
SET enable_bitmapscan = off
AS $$
DECLARE
    v_best   bigint := 0;
    v_agent  agent;
    v_before bigint;
    v_row    record;
    v_rows   integer;
    -- a row's body matters to the binding test only when a stream binding
    -- of the session names types (a heard entry's kind); otherwise the
    -- search reads no body at all
    v_bodies boolean := EXISTS (SELECT 1 FROM binding b WHERE b.session_id = p_b.session_id AND b.target_stream <> ''
                                                        AND cardinality(b.types) > 0);
BEGIN
    FOR v_agent IN SELECT pa.* FROM agent pa
                    WHERE pa.session_id = p_b.session_id AND _binding_depth(p_b, pa) IS NOT NULL
                    ORDER BY pa.id LOOP
        v_before := p_pos;
        <<agent_rows>>
        LOOP
            v_rows := 0;
            -- the actor and its positions as row comparisons, which only
            -- outbox_pos_idx (agent_id, pos) can serve: in the plan a
            -- connection keeps, written plainly, a range of positions looks
            -- narrower than one actor's rows, and the plan walks the
            -- outbox's key backward from the page through every session's
            -- rows written since the stream's previous row
            -- (docs/read-write.md §4.6)
            FOR v_row IN SELECT o.pos, o.kind FROM outbox_event o
                          WHERE o.agent_id = v_agent.id
                            AND (o.agent_id, o.pos) < (v_agent.id, v_before)
                            AND (o.agent_id, o.pos) > (v_agent.id, v_best)
                            AND o.for_whom <> '@none'
                          ORDER BY o.pos DESC LIMIT 64 LOOP
                v_rows := v_rows + 1;
                v_before := v_row.pos;
                -- _stream_binding_of written out, so plpgsql keeps its plan
                -- (a SQL function called from here is planned again each call);
                -- coordtest's StreamPrevWhereTwoBindingsShareAnActor fails this
                -- copy if it and the read's test disagree
                IF (SELECT b.id FROM binding b
                     WHERE b.session_id = v_agent.session_id AND b.target_stream <> ''
                       AND _binding_types(b, 'outbox', v_row.kind,
                                          CASE WHEN v_bodies THEN (SELECT r.payload FROM outbox_read r WHERE r.pos = v_row.pos) END)
                       AND _binding_depth(b, v_agent) IS NOT NULL
                     ORDER BY b.id LIMIT 1) = p_b.id THEN
                    v_best := v_row.pos;
                    EXIT agent_rows;
                END IF;
            END LOOP;
            EXIT agent_rows WHEN v_rows < 64;
        END LOOP;
    END LOOP;
    RETURN v_best;
END;
$$;

-- _stream_prev is the position of stream binding p_b's row before p_pos
-- (domain.StreamEntry.Prev): the stream's previous row, delivered or not,
-- whoever it is addressed to; 0 for none. When no stream binding of the
-- session names types, the binding a row is on is the lowest id of the
-- session's stream bindings that carries its actor (_binding_depth), so
-- the stream's rows are the rows with an audience of the actors whose
-- lowest such binding p_b is, and its row before p_pos is the greatest, over
-- those actors, of each one's last row with an audience before p_pos: the
-- prev_pos of its first row at or after p_pos (one row, sought by
-- outbox_pos_idx, the bound a row comparison), or its out_pos when it has
-- none there. Both were written with the rows (docs/read-write.md 4.6).
-- When a stream binding names types, which binding a row is on depends on
-- its kind and body, and the search (_stream_prev_search) runs.
CREATE OR REPLACE FUNCTION _stream_prev(p_b binding, p_pos bigint)
RETURNS bigint LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
DECLARE
    v_best  bigint := 0;
    v_agent agent;
BEGIN
    IF EXISTS (SELECT 1 FROM binding b WHERE b.session_id = p_b.session_id AND b.target_stream <> '' AND cardinality(b.types) > 0) THEN
        RETURN _stream_prev_search(p_b, p_pos);
    END IF;
    FOR v_agent IN SELECT pa.* FROM agent pa
                    WHERE pa.session_id = p_b.session_id AND _binding_depth(p_b, pa) IS NOT NULL
                    ORDER BY pa.id LOOP
        CONTINUE WHEN (SELECT b.id FROM binding b
                        WHERE b.session_id = v_agent.session_id AND b.target_stream <> '' AND _binding_depth(b, v_agent) IS NOT NULL
                        ORDER BY b.id LIMIT 1) IS DISTINCT FROM p_b.id;
        v_best := greatest(v_best, coalesce(
            -- the actor's first row at or after the page's edge: the next row
            -- of outbox_pos_idx's order from (actor, position), kept only
            -- when it is the actor's. Written with the actor as an equality
            -- the planner walked outbox_event_pkey for it, a filter on the
            -- actor, through every other session's rows to the end of the
            -- table for an actor with none (docs/read-write.md 4.6)
            (SELECT t.prev_pos FROM (SELECT o.agent_id, o.prev_pos FROM outbox_event o
                                      WHERE (o.agent_id, o.pos) >= (v_agent.id, p_pos)
                                      ORDER BY o.agent_id, o.pos LIMIT 1) t
              WHERE t.agent_id = v_agent.id),
            v_agent.out_pos));
    END LOOP;
    RETURN v_best;
END;
$$;

-- stream_backlog is a stream's rows (domain.CoordinationStore.StreamBacklog),
-- in position order: not For none, of a source a stream binding of its
-- session matches (the lowest id when several do); of one session
-- (p_session, '' for every one) and one stream (p_stream, '' for every
-- one), after p_after, created before p_older_than (NULL: any age), at
-- most p_limit (0: all); not yet pumped unless p_delivered. Each row
-- carries prev, its stream's previous row, computed for the page in one
-- pass: per stream binding in the page, its rows from the page's first to
-- its last (the page's own, already matched, and those in that range the
-- read's filters left out, matched here), and the row before the first
-- (_stream_prev, once), each row's prev the one before it (lag). Each step
-- is MATERIALIZED, so the planner never runs the chain again for each row
-- of the page. The statement is _stream_backlog_general's; the sweeper's
-- read (every session, the backlog) is _stream_backlog_undelivered's (its
-- page made by a loop over the position index, the rest this statement), one
-- session's backlog (the pump's read) _stream_backlog_session's, and one
-- session's rows delivered or not (a tail's heal)
-- _stream_backlog_stream's. The general statement is reached only by
-- every session's rows delivered or not, which no caller reads; the
-- comparison tests hold the three to it.
CREATE OR REPLACE FUNCTION _stream_backlog_general(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                                   p_older_than timestamptz, p_limit integer, p_skip text[] DEFAULT '{}')
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    -- plpgsql, so the plan is kept for the session's later calls (a SQL
    -- function this size is planned again on every call)
    RETURN QUERY
    WITH page AS MATERIALIZED (
        SELECT g.bound, g.id AS bid, a.session_id AS sid, g.target_stream AS tstream, o.pos AS rpos, o.kind AS rkind,
               o.payload AS rpayload, o.for_whom AS rfor, o.trace_context AS rtrace, o.created_at AS rat
          FROM outbox_read o
          JOIN agent a ON a.id = o.agent_id
          CROSS JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                               WHERE b.session_id = a.session_id AND b.target_stream <> ''
                                 AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, a) IS NOT NULL
                               ORDER BY b.id LIMIT 1) g
         WHERE (p_delivered OR (o.pumped_at IS NULL AND NOT o.uncarried)) AND o.for_whom <> '@none'
           AND (p_session = '' OR a.session_id = p_session)
           AND (p_stream = '' OR g.target_stream = p_stream)
           AND o.pos > p_after
           AND NOT (g.id = ANY(p_skip))
           AND (p_older_than IS NULL OR o.created_at < p_older_than)
         ORDER BY o.pos
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END
    ),
    bounds AS MATERIALIZED (
        SELECT pg.bid, (array_agg(pg.bound))[1] AS bound, min(pg.rpos) AS lo, max(pg.rpos) AS hi
          FROM page pg GROUP BY pg.bid
    ),
    -- the stream's rows in a page's range that the page does not hold (the
    -- read's filters left them out: delivered ones, older ones); few or
    -- none for the pump's read
    others AS MATERIALIZED (
        SELECT x.bid, pa AS src, p.pos AS opos, p.kind AS okind, p.payload AS opayload
          FROM bounds x
          JOIN agent pa ON pa.session_id = (x.bound).session_id AND _binding_depth(x.bound, pa) IS NOT NULL
          -- each actor's rows in the range, in a lateral its ORDER BY keeps
          -- from being flattened into the join, so the range and the actor
          -- are both the read's index condition on outbox_pos_idx (agent_id,
          -- pos), parameterized by the bounds and the actor: written as a
          -- join (plainly or as row comparisons), the plan a connection keeps
          -- seeks the actor's whole outbox and tests the range as a join
          -- filter (docs/read-write.md §4.6)
          CROSS JOIN LATERAL (SELECT r.pos, r.kind, r.payload FROM outbox_read r
                               WHERE r.agent_id = pa.id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none'
                               ORDER BY r.pos) p
         WHERE NOT EXISTS (SELECT 1 FROM page q WHERE q.rpos = p.pos)
    ),
    chain AS MATERIALIZED (
        SELECT r.bid, r.cpos, lag(r.cpos) OVER (PARTITION BY r.bid ORDER BY r.cpos) AS cprev
          FROM (SELECT pg.bid, pg.rpos AS cpos FROM page pg
                UNION ALL
                SELECT o.bid, o.opos
                  FROM others o
                  CROSS JOIN LATERAL (SELECT b.id FROM binding b
                                       WHERE b.session_id = (o.src).session_id AND b.target_stream <> ''
                                         AND _binding_types(b, 'outbox', o.okind, o.opayload) AND _binding_depth(b, o.src) IS NOT NULL
                                       ORDER BY b.id LIMIT 1) gb
                 WHERE gb.id = o.bid
                UNION ALL
                SELECT x.bid, _stream_prev(x.bound, x.lo) FROM bounds x) r
    )
    SELECT pg.bid, pg.sid, pg.tstream, pg.rpos, pg.rkind, pg.rpayload, pg.rfor, pg.rtrace, pg.rat, coalesce(c.cprev, 0)
      FROM page pg
      JOIN chain c ON c.bid = pg.bid AND c.cpos = pg.rpos
     ORDER BY pg.rpos;
END;
$$;

-- _stream_backlog_undelivered_chunk is the sweeper's next rows: the
-- outbox's rows not yet delivered and not for no one after position
-- p_after, created before p_older_than (NULL: any age), at most p_rows, in
-- position order, the outbox's own columns alone. Its plan reads
-- outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND for_whom <>
-- '@none' AND NOT uncarried in order and stops at p_rows. That this is the only plan it has
-- is argued, not proven: sorting is off for it (enable_sort), which removes
-- every plan that reads the rows in another order and sorts them; the one
-- other plan that keeps position order is a walk of the outbox's key,
-- which reads the delivered rows too and has never been seen the cheaper.
-- The guard is the probe (TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize,
-- store/postgres/plans/sweep_plan_test.go), which must be run whenever this
-- statement, an index of the outbox or a table the sweeper's read joins
-- changes (docs/read-write.md §4.6, *The sweeper's read, a loop*). The
-- age is a filter on the rows the index gives; the limit p_rows is the
-- caller's, a chunk, never the backlog.
CREATE OR REPLACE FUNCTION _stream_backlog_undelivered_chunk(p_after bigint, p_older_than timestamptz, p_rows integer)
RETURNS SETOF outbox_event
LANGUAGE plpgsql STABLE ROWS 500
SET enable_sort = off
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
    SELECT o.* FROM outbox_event o
     WHERE o.pumped_at IS NULL AND o.for_whom <> '@none' AND NOT o.uncarried AND o.pos > p_after
       AND (p_older_than IS NULL OR o.created_at < p_older_than)
     ORDER BY o.pos
     LIMIT p_rows;
END;
$$;

-- _stream_backlog_undelivered is _stream_backlog_general for every session
-- and the backlog (p_session '', p_delivered false), the sweeper's read,
-- and only for it. Its page is not one statement's choice by cost: it is a
-- loop over outbox_unpumped_pos_idx in position order, a chunk at a time
-- (_stream_backlog_undelivered_chunk, whose only plan reads that index in
-- order), each row matched as the general statement matches it (the lowest
-- id of its session's stream bindings that carries it, then the stream
-- named, if one is) in one statement over the chunk alone, which joins
-- its agent, its session and its blob (the payload as outbox_read makes
-- it) and never reads the outbox, until the page holds p_limit rows or
-- the index has none left. A chunk asks for what the page still lacks (at
-- most 500; 500 at a time with no limit), so the index rows the loop reads
-- are the page's and those the matching dropped before the page's last
-- row, never the backlog behind it, and no plan can sort the backlog: a statement of
-- one plan that kept a sequential scan of agent and a hash join read and
-- sorted every row not yet delivered (docs/read-write.md §4.6, *The
-- sweeper's kept plan and the agent table's size*). The rest of the read
-- (bounds, others, chain) is the general statement's, over the page the
-- loop made. With no limit (p_limit 0) the loop reads the whole backlog
-- into its arrays, held in memory for the call: the sweeper always asks
-- for 500 (runtime/pump.go, pumpBatch), and the one caller of every
-- session's backlog with no limit is a test harness's failure dump
-- (arbortest/waitdump.go, dumpBacklog). That the two return the same
-- rows for the same arguments is tested
-- (TestTheSweepersStatementReturnsWhatTheGeneralOneDoes,
-- store/postgres/plans/sweep_plan_test.go), and its plans whatever the size of
-- the tables it reads when a connection plans it
-- (TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize). Its
-- statements run their generic plan from the first call (plan_cache_mode,
-- the plan a connection keeps): the last statement's arguments are the page's
-- arrays, whose lengths a plan made for its arguments sees, so the plan
-- cache would never settle on a generic plan and would plan that
-- statement again on every call (about 0.3 ms of a 1 ms read in the quiet
-- shape, docs/read-write.md §4.6).
CREATE OR REPLACE FUNCTION _stream_backlog_undelivered(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                                       p_older_than timestamptz, p_limit integer, p_skip text[] DEFAULT '{}')
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE
SET plan_cache_mode = force_generic_plan
SET enable_seqscan = off
AS $$
DECLARE
    v_after   bigint := p_after;
    -- the cursor a chunk began at, and the last position it returned
    v_from    bigint;
    v_last    bigint;
    v_want    integer;
    v_read    integer;
    v_n       integer := 0;
    v_row     record;
    -- the page, a row at a time: the binding that carries it and its columns
    v_bound   binding[] := '{}';
    v_bid     text[] := '{}';
    v_sid     text[] := '{}';
    v_stream  text[] := '{}';
    v_pos     bigint[] := '{}';
    v_kind    text[] := '{}';
    v_body    jsonb[] := '{}';
    v_for     text[] := '{}';
    v_trace   text[] := '{}';
    v_at      timestamptz[] := '{}';
BEGIN
    LOOP
        v_want := CASE WHEN p_limit > 0 THEN least(500, p_limit - v_n) ELSE 500 END;
        v_read := 0;
        v_from := v_after;
        -- the chunk's rows in position order, each with its agent's
        -- session, its payload (outbox_read's, from the row's blob and its
        -- session's fork) and the binding that carries it, none when no
        -- stream binding of its session does: a statement over the chunk
        -- alone, which never reads the outbox; its joins of agent, session
        -- and ledger_blob are the planner's choice by cost, over at most
        -- 500 rows (docs/read-write.md §4.6)
        FOR v_row IN
            SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id AS sid, p.payload,
                   g.bound, g.id AS bid, g.target_stream
              FROM _stream_backlog_undelivered_chunk(v_after, p_older_than, v_want) c
              JOIN agent a ON a.id = c.agent_id
              LEFT JOIN session s ON s.id = a.session_id
              LEFT JOIN ledger_blob lb ON lb.sha = c.payload_ref
              CROSS JOIN LATERAL (SELECT (CASE WHEN c.pos <= s.fork_end THEN (CASE WHEN s.fork_rekey_one_pass THEN _fork_rekey(lb.body, s.fork_ids) ELSE _fork_rekey_seq(lb.body, s.fork_ids) END) ELSE lb.body END)::jsonb
                                         AS payload) p
              LEFT JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                                  WHERE b.session_id = a.session_id AND b.target_stream <> ''
                                    AND _binding_types(b, 'outbox', c.kind, p.payload) AND _binding_depth(b, a) IS NOT NULL
                                  ORDER BY b.id LIMIT 1) g ON true
             ORDER BY c.pos
        LOOP
            v_read := v_read + 1;
            v_last := v_row.pos;
            v_after := v_row.pos;
            CONTINUE WHEN v_row.bid IS NULL OR (p_stream <> '' AND v_row.target_stream <> p_stream) OR v_row.bid = ANY(p_skip);
            v_n := v_n + 1;
            v_bound := array_append(v_bound, v_row.bound);
            v_bid := array_append(v_bid, v_row.bid);
            v_sid := array_append(v_sid, v_row.sid);
            v_stream := array_append(v_stream, v_row.target_stream);
            v_pos := array_append(v_pos, v_row.pos);
            v_kind := array_append(v_kind, v_row.kind);
            v_body := array_append(v_body, v_row.payload);
            v_for := array_append(v_for, v_row.for_whom);
            v_trace := array_append(v_trace, v_row.trace_context);
            v_at := array_append(v_at, v_row.created_at);
        END LOOP;
        -- a chunk that returned rows moved the cursor to its last row; a
        -- cursor left behind would read the same chunk again for ever, a
        -- sweeper's connection spinning inside this procedure, so it is an
        -- error, never a loop
        IF v_read > 0 AND (v_after <= v_from OR v_after < v_last) THEN
            RAISE EXCEPTION 'internal.store: the sweeper''s read did not move its cursor past position % (the chunk''s last position %)',
                v_after, v_last;
        END IF;
        -- the index has no row left, or the page is full: a chunk never
        -- asks for more rows than the page lacks
        EXIT WHEN v_read < v_want OR (p_limit > 0 AND v_n >= p_limit);
    END LOOP;
    RETURN QUERY
    WITH page AS MATERIALIZED (
        SELECT u.n, u.bid, u.sid, u.tstream, u.rpos, u.rkind, u.rpayload, u.rfor, u.rtrace, u.rat
          FROM unnest(v_bid, v_sid, v_stream, v_pos, v_kind, v_body, v_for, v_trace, v_at) WITH ORDINALITY
               AS u(bid, sid, tstream, rpos, rkind, rpayload, rfor, rtrace, rat, n)
    ),
    bounds AS MATERIALIZED (
        SELECT x.bid, v_bound[x.n] AS bound, x.lo, x.hi
          FROM (SELECT pg.bid, min(pg.n) AS n, min(pg.rpos) AS lo, max(pg.rpos) AS hi FROM page pg GROUP BY pg.bid) x
    ),
    -- the stream's rows in a page's range that the page does not hold (the
    -- read's filters left them out: delivered ones, older ones); few or
    -- none for the pump's read
    others AS MATERIALIZED (
        SELECT x.bid, pa AS src, p.pos AS opos, p.kind AS okind, p.payload AS opayload
          FROM bounds x
          JOIN agent pa ON pa.session_id = (x.bound).session_id AND _binding_depth(x.bound, pa) IS NOT NULL
          -- each actor's rows in the range, in a lateral its ORDER BY keeps
          -- from being flattened into the join, so the range and the actor
          -- are both the read's index condition on outbox_pos_idx (agent_id,
          -- pos), parameterized by the bounds and the actor: written as a
          -- join (plainly or as row comparisons), the plan a connection keeps
          -- seeks the actor's whole outbox and tests the range as a join
          -- filter (docs/read-write.md §4.6)
          CROSS JOIN LATERAL (SELECT r.pos, r.kind, r.payload FROM outbox_read r
                               WHERE r.agent_id = pa.id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none'
                               ORDER BY r.pos) p
         WHERE NOT EXISTS (SELECT 1 FROM page q WHERE q.rpos = p.pos)
    ),
    chain AS MATERIALIZED (
        SELECT r.bid, r.cpos, lag(r.cpos) OVER (PARTITION BY r.bid ORDER BY r.cpos) AS cprev
          FROM (SELECT pg.bid, pg.rpos AS cpos FROM page pg
                UNION ALL
                SELECT o.bid, o.opos
                  FROM others o
                  CROSS JOIN LATERAL (SELECT b.id FROM binding b
                                       WHERE b.session_id = (o.src).session_id AND b.target_stream <> ''
                                         AND _binding_types(b, 'outbox', o.okind, o.opayload) AND _binding_depth(b, o.src) IS NOT NULL
                                       ORDER BY b.id LIMIT 1) gb
                 WHERE gb.id = o.bid
                UNION ALL
                SELECT x.bid, _stream_prev(x.bound, x.lo) FROM bounds x) r
    )
    SELECT pg.bid, pg.sid, pg.tstream, pg.rpos, pg.rkind, pg.rpayload, pg.rfor, pg.rtrace, pg.rat, coalesce(c.cprev, 0)
      FROM page pg
      JOIN chain c ON c.bid = pg.bid AND c.cpos = pg.rpos
     ORDER BY pg.rpos;
END;
$$;

-- _stream_backlog_session is _stream_backlog_general for one session's
-- backlog (p_session named, p_delivered false): the pump's read after
-- every commit that wrote for the outside (runtime/pump.go), the outbound
-- module's and the session's streams' reads, and only for them. The same
-- statement but for how the page finds its rows: driven from the
-- session's actors (agent_session_idx), those a stream binding of the
-- session can carry, each actor's rows not yet delivered sought by
-- position, its test of a row not yet delivered written as the literal
-- o.pumped_at IS NULL and its session as a.session_id = p_session, so the
-- plan a connection keeps, which is generic, seeks
-- outbox_unpumped_agent_pos_idx (agent_id, pos) and reads no delivered row
-- and no other session's. Each actor gives at most p_limit rows, in
-- position order, and the page is the lowest p_limit of them, so it is
-- the general statement's page. A stream named (p_stream) stays a filter:
-- it tests the binding a row matched, which no index holds, and no caller
-- of this case names one. The rest (bounds, others, chain) is the general
-- statement's. That the two return the same rows for the same arguments
-- is tested (TestThePumpsStatementReturnsWhatTheGeneralOneDoes,
-- store/postgres/plans/pump_plan_test.go); its kept plan,
-- TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows (docs/read-write.md
-- §4.6).
CREATE OR REPLACE FUNCTION _stream_backlog_session(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                                   p_older_than timestamptz, p_limit integer, p_skip text[] DEFAULT '{}')
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
    WITH page AS MATERIALIZED (
        SELECT r.bound, r.bid, r.sid, r.tstream, r.rpos, r.rkind, r.rpayload, r.rfor, r.rtrace, r.rat
          FROM agent a
          CROSS JOIN LATERAL (
              SELECT g.bound, g.id AS bid, a.session_id AS sid, g.target_stream AS tstream, o.pos AS rpos, o.kind AS rkind,
                     o.payload AS rpayload, o.for_whom AS rfor, o.trace_context AS rtrace, o.created_at AS rat
                FROM outbox_read o
                CROSS JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                                     WHERE b.session_id = a.session_id AND b.target_stream <> ''
                                       AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, a) IS NOT NULL
                                     ORDER BY b.id LIMIT 1) g
               WHERE o.agent_id = a.id AND o.pumped_at IS NULL AND o.for_whom <> '@none' AND NOT o.uncarried
                 AND (p_stream = '' OR g.target_stream = p_stream)
                 AND o.pos > p_after
                 AND NOT (g.id = ANY(p_skip))
                 AND (p_older_than IS NULL OR o.created_at < p_older_than)
               ORDER BY o.pos
               LIMIT CASE WHEN p_limit > 0 THEN p_limit END) r
         WHERE a.session_id = p_session
           AND EXISTS (SELECT 1 FROM binding c WHERE c.session_id = p_session AND c.target_stream <> ''
                                                 AND _binding_depth(c, a) IS NOT NULL)
         ORDER BY r.rpos
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END
    ),
    bounds AS MATERIALIZED (
        SELECT pg.bid, (array_agg(pg.bound))[1] AS bound, min(pg.rpos) AS lo, max(pg.rpos) AS hi
          FROM page pg GROUP BY pg.bid
    ),
    -- the stream's rows in a page's range that the page does not hold (the
    -- read's filters left them out: delivered ones, older ones); few or
    -- none for the pump's read
    others AS MATERIALIZED (
        SELECT x.bid, pa AS src, p.pos AS opos, p.kind AS okind, p.payload AS opayload
          FROM bounds x
          JOIN agent pa ON pa.session_id = (x.bound).session_id AND _binding_depth(x.bound, pa) IS NOT NULL
          -- each actor's rows in the range, in a lateral its ORDER BY keeps
          -- from being flattened into the join, so the range and the actor
          -- are both the read's index condition on outbox_pos_idx (agent_id,
          -- pos), parameterized by the bounds and the actor: written as a
          -- join (plainly or as row comparisons), the plan a connection keeps
          -- seeks the actor's whole outbox and tests the range as a join
          -- filter (docs/read-write.md §4.6)
          CROSS JOIN LATERAL (SELECT r.pos, r.kind, r.payload FROM outbox_read r
                               WHERE r.agent_id = pa.id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none'
                               ORDER BY r.pos) p
         WHERE NOT EXISTS (SELECT 1 FROM page q WHERE q.rpos = p.pos)
    ),
    chain AS MATERIALIZED (
        SELECT r.bid, r.cpos, lag(r.cpos) OVER (PARTITION BY r.bid ORDER BY r.cpos) AS cprev
          FROM (SELECT pg.bid, pg.rpos AS cpos FROM page pg
                UNION ALL
                SELECT o.bid, o.opos
                  FROM others o
                  CROSS JOIN LATERAL (SELECT b.id FROM binding b
                                       WHERE b.session_id = (o.src).session_id AND b.target_stream <> ''
                                         AND _binding_types(b, 'outbox', o.okind, o.opayload) AND _binding_depth(b, o.src) IS NOT NULL
                                       ORDER BY b.id LIMIT 1) gb
                 WHERE gb.id = o.bid
                UNION ALL
                SELECT x.bid, _stream_prev(x.bound, x.lo) FROM bounds x) r
    )
    SELECT pg.bid, pg.sid, pg.tstream, pg.rpos, pg.rkind, pg.rpayload, pg.rfor, pg.rtrace, pg.rat, coalesce(c.cprev, 0)
      FROM page pg
      JOIN chain c ON c.bid = pg.bid AND c.cpos = pg.rpos
     ORDER BY pg.rpos;
END;
$$;

-- _stream_page_of is _stream_backlog_stream's page before its cut (K-69):
-- the session's actors a stream binding of the session for p_stream (or,
-- with none named, any stream binding of it) can carry, and for each, at
-- most p_limit of its rows after p_after on that stream, in position order.
-- Each actor's rows are read a chunk at a time (the page's size), the
-- chunk once: its rows through outbox_read gathered into an array by one
-- statement, its actor and cursor parameters and a row comparison that
-- only outbox_pos_idx (agent_id, pos) can serve, as _stream_prev_search
-- reads them; the chunk's own last row is the next chunk's cursor, so no
-- read of the keys alone goes before it. The chunk's rows are then matched
-- to their bindings in one statement, set-based. In one statement over
-- every actor, a planner after ANALYZE walked outbox_event_pkey and
-- filtered the actor's whole history (K-69: 99,900 rows removed for a page
-- 100 behind at 100,000 rows). A row is the stream's when the binding that
-- matches it (the lowest id) is that stream's, as before.
CREATE OR REPLACE FUNCTION _stream_page_of(p_session text, p_stream text, p_after bigint, p_older_than timestamptz, p_limit integer,
                                           p_skip text[] DEFAULT '{}')
RETURNS TABLE (bound binding, bid text, sid text, tstream text, rpos bigint, rkind text, rpayload jsonb,
               rfor text, rtrace text, rat timestamptz)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
SET enable_bitmapscan = off
AS $$
DECLARE
    v_actor agent;
    v_from  bigint;
    v_rows  outbox_read[];
    v_cnt   integer;
    v_got   integer;
    v_n     integer;
    v_chunk integer := CASE WHEN p_limit > 0 THEN p_limit ELSE 500 END;
BEGIN
    FOR v_actor IN SELECT x.* FROM agent x
                    WHERE x.session_id = p_session
                      AND EXISTS (SELECT 1 FROM binding c WHERE c.session_id = p_session AND c.target_stream <> ''
                                                            AND (p_stream = '' OR c.target_stream = p_stream)
                                                            AND _binding_depth(c, x) IS NOT NULL)
                    ORDER BY x.id LOOP
        v_from := p_after;
        v_n := 0;
        LOOP
            -- the chunk: the actor's next rows, read once
            SELECT array_agg(k ORDER BY k.pos) INTO v_rows
              FROM (SELECT r.* FROM outbox_read r
                     WHERE r.agent_id = v_actor.id AND (r.agent_id, r.pos) > (v_actor.id, v_from) AND r.for_whom <> '@none'
                     ORDER BY r.pos LIMIT v_chunk) k;
            v_cnt := coalesce(cardinality(v_rows), 0);
            EXIT WHEN v_cnt = 0;
            -- the chunk's rows on the stream, set-based: each matched to its
            -- binding (the lowest id) as before
            RETURN QUERY
            SELECT g.bnd, g.id, p_session, g.target_stream, o.pos, o.kind, o.payload, o.for_whom, o.trace_context, o.created_at
              FROM unnest(v_rows) o
             CROSS JOIN LATERAL (SELECT b AS bnd, b.id, b.target_stream FROM binding b
                                  WHERE b.session_id = p_session AND b.target_stream <> ''
                                    AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, v_actor) IS NOT NULL
                                  ORDER BY b.id LIMIT 1) g
             WHERE (p_stream = '' OR g.target_stream = p_stream)
               AND NOT (g.id = ANY(p_skip))
               AND (p_older_than IS NULL OR o.created_at < p_older_than)
             ORDER BY o.pos
             LIMIT CASE WHEN p_limit > 0 THEN p_limit - v_n END;
            GET DIAGNOSTICS v_got = ROW_COUNT;
            v_n := v_n + v_got;
            EXIT WHEN (p_limit > 0 AND v_n >= p_limit) OR v_cnt < v_chunk;
            v_from := v_rows[v_cnt].pos;
        END LOOP;
    END LOOP;
END;
$$;

-- _stream_backlog_stream is _stream_backlog_general for one session's
-- rows delivered or not (p_session named, p_delivered true): a tail's
-- heal (usecase/tail.go, healPage: the SSE tail's and the A2A stream's,
-- always naming a stream), and only for it. The same statement but for
-- how the page finds its rows, as _stream_backlog_session's: driven from
-- the session's actors (agent_session_idx) that a stream binding of the
-- session for the named stream (or, with no stream named, any stream
-- binding of the session) can carry, each actor's rows after p_after
-- sought in position order by outbox_pos_idx (agent_id, pos), its session
-- written as a.session_id = p_session and no test of a row's delivery,
-- so the plan a connection keeps, which is generic, reads no other
-- session's row and no row of an actor the stream cannot carry, and never
-- walks the outbox's key from the cursor through every session's rows
-- written since. Each actor gives at most p_limit rows, in position
-- order, and the page is the lowest p_limit of them, so it is the general
-- statement's page: a row is on the named stream only when the binding
-- that matched it (the lowest id) is that stream's, so an actor no
-- binding of that stream can carry has none of its rows. The stream's
-- test of the matched binding stays a filter, on the rows of the actors
-- it can carry. The cursor is a row comparison, so no plan walks the
-- outbox's key from it. The rest (bounds, others, chain) is the general
-- statement's, but that the chain carries the page's rows whole, so the
-- read is no join of the two. That the two return the same rows for the same arguments
-- is tested (TestTheHealsStatementReturnsWhatTheGeneralOneDoes,
-- store/postgres/plans/pump_plan_test.go); its plans,
-- TestTheHealsReadSeeksOnlyTheStreamsActorsRows (docs/read-write.md
-- §4.6).
CREATE OR REPLACE FUNCTION _stream_backlog_stream(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                                   p_older_than timestamptz, p_limit integer, p_skip text[] DEFAULT '{}')
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
-- no bitmap scan, as _stream_prev_search's (K-27): with no statistics the
-- page read an actor's rows by a Bitmap Heap Scan (docs/read-write.md §4.6)
SET enable_bitmapscan = off
AS $$
BEGIN
    RETURN QUERY
    WITH page AS MATERIALIZED (
        -- each actor's rows read by its own statement, in position order
        -- (_stream_page_of, K-69), and the page the lowest p_limit of them
        SELECT q.bound, q.bid, q.sid, q.tstream, q.rpos, q.rkind, q.rpayload, q.rfor, q.rtrace, q.rat
          FROM _stream_page_of(p_session, p_stream, p_after, p_older_than, p_limit, p_skip) q
         ORDER BY q.rpos
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END
    ),
    bounds AS MATERIALIZED (
        SELECT pg.bid, (array_agg(pg.bound))[1] AS bound, min(pg.rpos) AS lo, max(pg.rpos) AS hi
          FROM page pg GROUP BY pg.bid
    ),
    -- the stream's rows in a page's range that the page does not hold (the
    -- read's filters left them out: delivered ones, older ones); few or
    -- none for the pump's read
    others AS MATERIALIZED (
        SELECT x.bid, w.pa AS src, p.pos AS opos, p.kind AS okind, p.payload AS opayload
          FROM bounds x
          -- the bound's actors, by agent_session_idx for its session: in a
          -- lateral OFFSET 0 keeps from being flattened into a join, since
          -- the page comes from a function (_stream_page_of, K-69) the
          -- planner estimates at a thousand rows, and the bounds then at a
          -- hundred, so a plain join was hashed over every agent row
          -- (2,022 of 2,022, the survey's young and fresh plans) for the
          -- one bound there is
          CROSS JOIN LATERAL (SELECT pa FROM agent pa
                               WHERE pa.session_id = (x.bound).session_id AND _binding_depth(x.bound, pa) IS NOT NULL
                               OFFSET 0) w
          -- each actor's rows in the range, in a lateral its ORDER BY keeps
          -- from being flattened into the join, so the range and the actor
          -- are both the read's index condition on outbox_pos_idx (agent_id,
          -- pos), parameterized by the bounds and the actor: written as a
          -- join (plainly or as row comparisons), the plan a connection keeps
          -- seeks the actor's whole outbox and tests the range as a join
          -- filter (docs/read-write.md §4.6)
          CROSS JOIN LATERAL (SELECT r.pos, r.kind, r.payload FROM outbox_read r
                               WHERE r.agent_id = (w.pa).id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none'
                               ORDER BY r.pos) p
         WHERE NOT EXISTS (SELECT 1 FROM page q WHERE q.rpos = p.pos)
    ),
    -- the chain carries the page's rows whole, so the read is the chain's
    -- page rows and no join back to the page: the page is estimated at a
    -- row or so (its limit a parameter), and the join was planned as a
    -- nested loop over the chain for each of the page's rows
    -- (docs/read-write.md §4.6)
    chain AS MATERIALIZED (
        SELECT r.bid, r.cpos, r.mine, r.sid, r.tstream, r.rkind, r.rpayload, r.rfor, r.rtrace, r.rat,
               lag(r.cpos) OVER (PARTITION BY r.bid ORDER BY r.cpos) AS cprev
          FROM (SELECT pg.bid, pg.rpos AS cpos, true AS mine, pg.sid, pg.tstream, pg.rkind, pg.rpayload, pg.rfor, pg.rtrace, pg.rat
                  FROM page pg
                UNION ALL
                SELECT o.bid, o.opos, false, NULL, NULL, NULL, NULL, NULL, NULL, NULL
                  FROM others o
                  CROSS JOIN LATERAL (SELECT b.id FROM binding b
                                       WHERE b.session_id = (o.src).session_id AND b.target_stream <> ''
                                         AND _binding_types(b, 'outbox', o.okind, o.opayload) AND _binding_depth(b, o.src) IS NOT NULL
                                       ORDER BY b.id LIMIT 1) gb
                 WHERE gb.id = o.bid
                UNION ALL
                SELECT x.bid, _stream_prev(x.bound, x.lo), false, NULL, NULL, NULL, NULL, NULL, NULL, NULL FROM bounds x) r
    )
    SELECT c.bid, c.sid, c.tstream, c.cpos, c.rkind, c.rpayload, c.rfor, c.rtrace, c.rat, coalesce(c.cprev, 0)
      FROM chain c
     WHERE c.mine
     ORDER BY c.cpos;
END;
$$;

-- stream_backlog only chooses among four statements that return the same
-- rows for the same arguments (domain.Bindings.StreamBacklog). Each is its
-- own plpgsql function, so each keeps its own plan on a connection:
--
--   every session, the backlog          _stream_backlog_undelivered
--     the sweeper's read (runtime/pump.go); a loop over
--     outbox_unpumped_pos_idx in position order, a chunk at a time
--     (_stream_backlog_undelivered_chunk, its one plan), not a statement's
--     choice by cost;
--     TestTheSweepersReadSeeksOnlyTheUndeliveredRows,
--     TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize,
--     TestTheSweepersStatementReturnsWhatTheGeneralOneDoes and
--     ...AcrossChunks
--   one session, the backlog            _stream_backlog_session
--     the pump's read after a commit; seeks outbox_unpumped_agent_pos_idx;
--     TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows,
--     TestThePumpsStatementReturnsWhatTheGeneralOneDoes
--   one session, delivered rows too     _stream_backlog_stream
--     a tail's heal (usecase/tail.go); seeks outbox_pos_idx;
--     TestTheHealsReadSeeksOnlyTheStreamsActorsRows,
--     TestTheHealsStatementReturnsWhatTheGeneralOneDoes
--   every session, delivered rows too   _stream_backlog_general
--     the reference the other three are held equal to by those tests. No
--     caller in the product asks for this combination; its plan is not
--     asserted and it walks the outbox. The memory and SQLite stores
--     answer the same combination, so it is answered here and not refused.
--
-- A change to one statement is made to all that share the part changed,
-- and the comparison tests are what say they still agree.
CREATE OR REPLACE FUNCTION stream_backlog(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                          p_older_than timestamptz, p_limit integer, p_skip text[] DEFAULT '{}')
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE AS $$
BEGIN
    IF p_session = '' AND NOT p_delivered THEN
        RETURN QUERY SELECT * FROM _stream_backlog_undelivered(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit, p_skip);
        RETURN;
    END IF;
    IF p_session <> '' AND NOT p_delivered THEN
        RETURN QUERY SELECT * FROM _stream_backlog_session(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit, p_skip);
        RETURN;
    END IF;
    IF p_session <> '' AND p_delivered THEN
        RETURN QUERY SELECT * FROM _stream_backlog_stream(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit, p_skip);
        RETURN;
    END IF;
    RETURN QUERY SELECT * FROM _stream_backlog_general(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit, p_skip);
END;
$$;

-- outside_since is a session's exchange with the outside past p_after
-- (domain.CoordinationStore.OutsideSince, the outbox read), in position
-- order, at most p_limit (0: all): the outbox rows a stream binding of the
-- session carries (pumped or not, never For none; the lowest binding id
-- when several match), the user_msg and client_event rows posted to its
-- actors from outside (no from_agent, no binding's delivery), and its
-- participant facts (session-wide events of those kinds).
CREATE OR REPLACE FUNCTION outside_since(p_session text, p_after bigint, p_limit integer)
RETURNS TABLE (pos bigint, entry text, agent text, kind text, payload jsonb, for_whom text, created_at timestamptz, speaker jsonb, message_id text)
LANGUAGE plpgsql STABLE
-- K-23: its kept plan was red on the held connection alone (the survey, youngPlanRed), and its
-- call path is not a turn's, so a plan made for the call's values costs no commit.
SET plan_cache_mode = force_custom_plan
SET enable_seqscan = off
-- a page is the first rows of an index in position order: with no statistics a
-- bitmap scan and a top-N sort look as cheap as the ordered scan and read every row
SET enable_bitmapscan = off
SET enable_sort = off
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM session x WHERE x.id = p_session) THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    RETURN QUERY
    SELECT u.pos, u.entry, u.agent, u.kind, u.payload, u.for_whom, u.created_at, u.speaker, u.message_id FROM (
        (SELECT o.pos, 'emitted'::text AS entry, o.agent_id AS agent, o.kind, o.payload, o.for_whom, o.created_at, NULL::jsonb AS speaker, NULL::text AS message_id
          FROM outbox_read o
          JOIN agent a ON a.id = o.agent_id
          CROSS JOIN LATERAL (SELECT b.target_stream FROM binding b
                               WHERE b.session_id = a.session_id AND b.target_stream <> ''
                                 AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, a) IS NOT NULL
                               ORDER BY b.id LIMIT 1) g
         WHERE o.session_id = p_session AND o.pos > p_after AND o.for_whom <> '@none'
         ORDER BY o.pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        UNION ALL
        (SELECT m.seq, 'posted'::text, m.to_agent, m.kind, m.payload, ''::text, m.created_at, m.speaker, m.message_id
          FROM message m
         WHERE m.session_id = p_session AND m.seq > p_after AND coalesce(m.from_agent, '') = ''
           AND m.via IS NULL AND m.kind IN ('user_msg', 'client_event')
         ORDER BY m.seq LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        UNION ALL
        (SELECT e.pos, 'fact'::text, ''::text, e.kind, e.payload, ''::text, e.created_at, NULL::jsonb, NULL::text
          FROM ledger_event e
         WHERE e.session_id = p_session AND e.pos > p_after AND e.agent_id = ''
           AND e.kind IN ('participant_joined', 'participant_left', 'participant_identified')
         ORDER BY e.pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
    ) u
    -- the order is by position alone, and that is total: a session's message
    -- seq, outbox pos and ledger_event pos are all drawn from the one ledger_pos
    -- sequence (every writer, the commit's and the fork's and the import's
    -- carried positions included, which keep a session's distinct positions), so
    -- no two branches hold one position; and the reader's cursor is a position
    -- (p_after), so a tie could not be paged whatever the order (the coordtest
    -- case OutsidePositionsAreUniqueAcrossKinds asserts it)
    ORDER BY u.pos
    LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
END;
$$;

-- mark_delivered records that stream binding p_binding appended the entry
-- at p_pos: the row is pumped (once), the position moves when higher.
CREATE OR REPLACE FUNCTION mark_delivered(p_binding text, p_pos bigint, p_now timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    UPDATE binding x SET position = greatest(x.position, p_pos) WHERE x.id = p_binding;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.binding: binding "%" not found', p_binding;
    END IF;
    UPDATE outbox_event o SET pumped_at = p_now WHERE o.pos = p_pos AND o.pumped_at IS NULL;
END;
$$;

-- ---------------------------------------------------------------------------
-- sessions and messages
-- ---------------------------------------------------------------------------

-- _partition_admits applies the partition's mode (domain.PartitionRefusal,
-- model.md §2.1) to a session about to be created: under one, a running
-- session of the app's partition refuses it (conflict.partition_running);
-- under once, a running one refuses it as running and any other as closed
-- (conflict.partition_closed); the newest is named, in the error's DETAIL
-- as the JSON details mapErr reads. Forks neither count nor are refused
-- (fork_session never calls it). The transaction-scoped advisory lock on
-- the app's partition serializes the opens of one partition: a second
-- open waits for the first to commit, and its read (a statement of its
-- own, so a new snapshot under READ COMMITTED) sees the first's row.
CREATE OR REPLACE FUNCTION _partition_admits(p_s session)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_mode text := coalesce(nullif(p_s.partition_mode, ''), 'many');
    v_id   text;
    v_code text;
    v_why  text;
BEGIN
    -- a replay is kept out of the live pool: never refused, never counts
    IF coalesce(p_s.partition, '') = '' OR v_mode NOT IN ('one', 'once') OR p_s.kind = 'replay' THEN
        RETURN;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('arbor.session.partition/' || p_s.app || '/' || p_s.partition, 0));
    -- the successor (§2.1): its predecessor never counts, and a session that
    -- handed on (successor set) counts neither as running nor as ended
    SELECT x.id INTO v_id FROM session x
     WHERE x.app = p_s.app AND x.partition = p_s.partition AND x.forked_from IS NULL AND x.kind = 'live' AND x.status = 'running' AND x.id <> p_s.id
       AND x.id <> coalesce(p_s.predecessor, '') AND x.successor = ''
     ORDER BY x.created_at DESC, x.id COLLATE "C" DESC LIMIT 1;
    IF v_id IS NOT NULL THEN
        v_code := 'running';
        v_why := format('conflict.partition_running: partition "%s" of app "%s" has a running session, %s: post to the partition, or to the session', p_s.partition, p_s.app, v_id);
    ELSE
        -- an ended session that owes its successor's open holds the partition
        -- for it (conflict.partition_continuing, retryable)
        SELECT x.id INTO v_id FROM session x
         WHERE x.app = p_s.app AND x.partition = p_s.partition AND x.forked_from IS NULL AND x.kind = 'live' AND x.id <> p_s.id
           AND x.id <> coalesce(p_s.predecessor, '') AND x.successor = ''
           AND EXISTS (SELECT 1 FROM lifecycle_call c WHERE c.session_id = x.id AND c.call_name = 'session_successor')
         ORDER BY x.created_at DESC, x.id COLLATE "C" DESC LIMIT 1;
        IF v_id IS NOT NULL THEN
            v_code := 'continuing';
            v_why := format('conflict.partition_continuing: partition "%s" of app "%s" is continuing: session %s ended naming a successor, which is opening: post to the partition', p_s.partition, p_s.app, v_id);
        ELSIF v_mode = 'once' THEN
            SELECT x.id INTO v_id FROM session x
             WHERE x.app = p_s.app AND x.partition = p_s.partition AND x.forked_from IS NULL AND x.kind = 'live' AND x.id <> p_s.id
               AND x.id <> coalesce(p_s.predecessor, '') AND x.successor = ''
             ORDER BY x.created_at DESC, x.id COLLATE "C" DESC LIMIT 1;
            IF v_id IS NOT NULL THEN
                v_code := 'closed';
                v_why := format('conflict.partition_closed: partition "%s" of app "%s" runs once, and its session %s has ended', p_s.partition, p_s.app, v_id);
            END IF;
        END IF;
    END IF;
    IF v_id IS NOT NULL THEN
        RAISE EXCEPTION USING MESSAGE = v_why,
            DETAIL = jsonb_build_array(jsonb_build_object('field', 'session_id', 'code', v_code, 'value', v_id,
                'message', CASE v_code WHEN 'running' THEN 'the partition''s running session'
                                       WHEN 'continuing' THEN 'the session the successor continues'
                                       ELSE 'the partition''s one session' END))::text;
    END IF;
END;
$$;

-- _partition_not_erasing refuses a session whose partition an erase has
-- marked (Sessions.MarkPartitionErasing) and whose own created_at the mark
-- has not ended (conflict.partition_erasing, naming the partition). The
-- shared advisory lock on the partition's erasing key is taken first, held
-- to the open's commit: mark_partition_erasing takes it exclusively, so it
-- waits for every open in flight to commit (the erase's listing then sees
-- them) and an open that starts after it reads the mark in a statement of
-- its own, a new snapshot under READ COMMITTED. The mark is read by its
-- primary key.
CREATE OR REPLACE FUNCTION _partition_not_erasing(p_s session)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_until timestamptz;
BEGIN
    IF coalesce(p_s.partition, '') = '' THEN
        RETURN;
    END IF;
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('arbor.session.erasing/' || p_s.app || '/' || p_s.partition, 0));
    SELECT e.until INTO v_until FROM partition_erasing e WHERE e.app = p_s.app AND e.partition = p_s.partition;
    IF FOUND AND p_s.created_at < v_until THEN
        RAISE EXCEPTION USING MESSAGE = format('conflict.partition_erasing: partition "%s" of app "%s" is being erased until %s: open again once the erase is done', p_s.partition, p_s.app, to_char(v_until AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')),
            DETAIL = jsonb_build_array(jsonb_build_object('field', 'partition', 'code', 'erasing', 'value', p_s.partition,
                'message', 'the partition being erased'))::text;
    END IF;
END;
$$;

-- mark_partition_erasing is Sessions.MarkPartitionErasing: the partition's
-- mark set (the later until of the two when one stands), or deleted when
-- p_until is NULL. The exclusive advisory lock on the erasing key waits for
-- the opens in flight (see _partition_not_erasing) and is held to commit.
CREATE OR REPLACE FUNCTION mark_partition_erasing(p_app text, p_partition text, p_until timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('arbor.session.erasing/' || p_app || '/' || p_partition, 0));
    IF p_until IS NULL THEN
        DELETE FROM partition_erasing WHERE app = p_app AND partition = p_partition;
    ELSE
        INSERT INTO partition_erasing (app, partition, until) VALUES (p_app, p_partition, p_until)
        ON CONFLICT (app, partition) DO UPDATE SET until = greatest(partition_erasing.until, excluded.until);
    END IF;
END;
$$;

-- _successor_link_admits applies domain.SuccessorLinkRefusal to a session
-- created as p_s.predecessor's successor (model.md §2.1 "The successor"):
-- the predecessor's row is locked, so two successors of one session
-- serialize and the second sees the first's link
-- (conflict.successor_exists, naming it); it must be the same app's, in
-- the same partition, not a fork, and ended (req.invalid.successor).
CREATE OR REPLACE FUNCTION _successor_link_admits(p_s session)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_p   session;
    v_why text;
BEGIN
    SELECT * INTO v_p FROM session x WHERE x.id = p_s.predecessor FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_s.predecessor;
    END IF;
    IF v_p.successor <> '' THEN
        RAISE EXCEPTION USING MESSAGE = format('conflict.successor_exists: session %s already continues as %s', v_p.id, v_p.successor),
            DETAIL = jsonb_build_array(jsonb_build_object('field', 'successor', 'code', 'exists', 'message', 'the session that continues it', 'value', v_p.successor))::text;
    END IF;
    v_why := CASE WHEN v_p.app <> p_s.app THEN 'it is another app''s'
                  WHEN v_p.partition <> coalesce(p_s.partition, '') THEN 'it is in another partition'
                  WHEN v_p.forked_from IS NOT NULL THEN 'it is a fork'
                  WHEN v_p.status NOT IN ('closed', 'archived') THEN 'it has not ended' END;
    IF v_why IS NOT NULL THEN
        RAISE EXCEPTION USING MESSAGE = format('req.invalid.successor: session %s cannot continue %s: %s', p_s.id, v_p.id, v_why),
            DETAIL = jsonb_build_array(jsonb_build_object('field', 'predecessor', 'code', 'refused', 'message', v_why, 'value', v_p.id))::text;
    END IF;
END;
$$;

-- create_session is atomic: session, root rows (path '/{id}'), boot messages,
-- one work notice per boot, the creator's participant_joined, each root's
-- stream binding, then p_bindings (after the join, so a StartNow binding
-- does not hear it), or nothing. A binding's actor target and source must be
-- roots of this call (not_found.agent); a taken id is conflict.duplicate.
--   p_bindings: [bindingJSON] (domain.Binding, validated by the caller)
CREATE OR REPLACE FUNCTION create_session(p_session jsonb, p_roots jsonb, p_boots jsonb, p_bindings jsonb)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s   session;
    v_e   jsonb;
    v_a   agent;
    v_m   message;
    v_dup text;
    v_drew boolean;
BEGIN
    v_s := jsonb_populate_record(NULL::session, p_session);
    IF EXISTS (SELECT 1 FROM session x WHERE x.id = v_s.id) THEN
        RAISE EXCEPTION 'conflict.duplicate: session "%" already exists', v_s.id;
    END IF;
    IF nullif(v_s.external_id, '') IS NOT NULL
       AND EXISTS (SELECT 1 FROM session x WHERE x.app = v_s.app AND x.external_id = v_s.external_id) THEN
        RAISE EXCEPTION 'conflict.duplicate: session with external_id "%" already exists in app "%"', v_s.external_id, v_s.app;
    END IF;
    SELECT e ->> 'id' INTO v_dup
      FROM jsonb_array_elements(_jsonb_array(p_roots)) e
     WHERE EXISTS (SELECT 1 FROM agent x WHERE x.id = e ->> 'id')
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: agent "%" already exists', v_dup;
    END IF;
    -- the bindings name roots of this call only: the session is new
    PERFORM _check_bindings(p_bindings, '', coalesce((SELECT array_agg(r ->> 'id') FROM jsonb_array_elements(_jsonb_array(p_roots)) r), '{}'));
    -- a successor continues its predecessor (§2.1 "The successor"): judged
    -- before the partition, which its predecessor's hold admits it to
    IF coalesce(v_s.predecessor, '') <> '' THEN
        PERFORM _successor_link_admits(v_s);
    END IF;
    PERFORM _partition_not_erasing(v_s);
    PERFORM _partition_admits(v_s);

    INSERT INTO session (id, app, release_version, revision, status, grants, labels, params, created_at, closed_at, external_id, entry_agent, caps, participants, partition, partition_mode, build, manifest, predecessor, kind)
    VALUES (v_s.id, v_s.app, coalesce(v_s.release_version, ''), coalesce(v_s.revision, 0), coalesce(nullif(v_s.status, ''), 'running'),
            coalesce(v_s.grants, '[]'::jsonb), coalesce(v_s.labels, '{}'::jsonb), v_s.params,
            v_s.created_at, v_s.closed_at, nullif(v_s.external_id, ''), nullif(v_s.entry_agent, ''), _jsonb_array(v_s.caps),
            coalesce(v_s.participants, '[]'::jsonb), coalesce(v_s.partition, ''), coalesce(v_s.partition_mode, ''), coalesce(v_s.build, ''), v_s.manifest,
            coalesce(v_s.predecessor, ''), coalesce(nullif(v_s.kind, ''), 'live'));
    IF coalesce(v_s.predecessor, '') <> '' THEN
        -- the link, both ways, and the owed open acknowledged in this write
        UPDATE session x SET successor = v_s.id WHERE x.id = v_s.predecessor;
        DELETE FROM lifecycle_call c WHERE c.session_id = v_s.predecessor AND c.call_name = 'session_successor';
    END IF;
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_roots)) LOOP
        v_a := jsonb_populate_record(NULL::agent, v_e);
        PERFORM _insert_agent(v_a, v_s.created_at, '/' || v_a.id);
    END LOOP;
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_boots)) LOOP
        v_m := _insert_message(jsonb_populate_record(NULL::message, v_e), NULL);
        PERFORM _notify_work(v_m.to_agent, v_m.session_id, NULL, v_m.seq);
    END LOOP;
    FOR v_e IN SELECT value FROM jsonb_array_elements(coalesce(v_s.participants, '[]'::jsonb)) LOOP
        INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
        VALUES (v_s.id, '', 0, 'participant_joined', _participant_event(v_e), (v_e ->> 'joined_at')::timestamptz);
    END LOOP;
    -- the write drew a position when it has a boot or a participant's join
    -- (the write's end is recorded below on the same condition)
    v_drew := jsonb_array_length(_jsonb_array(p_boots)) + jsonb_array_length(coalesce(v_s.participants, '[]'::jsonb)) > 0;
    -- an exposed root's stream (it carries the http module); an internal
    -- root has none (docs/2026-11-06-design-exposure.md D3)
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_roots)) LOOP
        IF coalesce(v_e -> 'modules', '{}'::jsonb) ? 'http' THEN
            PERFORM _insert_binding(_stream_binding(v_e ->> 'id'), v_s.id, NULL, v_drew);
        END IF;
    END LOOP;
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_bindings)) LOOP
        PERFORM _insert_binding(v_e, v_s.id, NULL, v_drew);
    END LOOP;
    -- its rows are its boots and its participants' joins
    IF v_drew THEN
        PERFORM _end_write(v_s.id);
    END IF;
END;
$$;

-- ensure_root_instance finds or creates the open row of an instanced root
-- for (session, definition, key) (model.md §4 "Route modes";
-- domain.CoordinationStore.EnsureRootInstance). The session row is locked,
-- so concurrent ensures of one key serialize and create one row;
-- agent_open_instance_idx backs it. p_agent is the row to create (its name
-- "<definition>[<key>]"), p_boot its boot message, p_bindings the bindings
-- its definition makes for it (its stream binding is made here). Returns
-- the row and whether it was created; a found row writes nothing. The
-- instance_opened event goes through the binder like any entry.
CREATE OR REPLACE FUNCTION ensure_root_instance(p_agent jsonb, p_definition text, p_boot jsonb, p_bindings jsonb, p_now timestamptz)
RETURNS TABLE (created boolean, agent_row agent) LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_a    agent;
    v_s    session;
    v_cur  agent;
    v_prev text;
    v_m    message;
    v_e    jsonb;
    v_dup  text;
    v_after bigint := _ledger_pos();
BEGIN
    v_a := jsonb_populate_record(NULL::agent, p_agent);
    v_a.parent_id := NULL; -- an instance is a root whatever parent the caller's row names
    SELECT * INTO v_s FROM session WHERE id = v_a.session_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', v_a.session_id;
    END IF;
    IF v_s.status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', v_s.id;
    END IF;
    IF v_s.status <> 'running' THEN
        RAISE EXCEPTION 'conflict.session_closing: session % is %; no instance opens in it', v_s.id, v_s.status;
    END IF;
    SELECT * INTO v_cur FROM agent x
     WHERE x.session_id = v_a.session_id AND x.parent_id IS NULL AND x.instance_key = v_a.instance_key
       AND split_part(x.definition_urn, ':', 2) = p_definition AND x.status NOT IN ('closing', 'closed')
     ORDER BY x.created_at, x.id LIMIT 1;
    IF FOUND THEN
        RETURN QUERY SELECT false, v_cur;
        RETURN;
    END IF;
    SELECT x.id INTO v_prev FROM agent x
     WHERE x.session_id = v_a.session_id AND x.parent_id IS NULL AND x.instance_key = v_a.instance_key
       AND split_part(x.definition_urn, ':', 2) = p_definition
     ORDER BY x.created_at DESC, x.id DESC LIMIT 1;
    -- every root closing or closed: the session is ending, and a root opened
    -- now is one nothing terminates (defect pass P7, domain.ErrSessionEnding)
    IF EXISTS (SELECT 1 FROM agent x WHERE x.session_id = v_a.session_id AND x.parent_id IS NULL)
       AND NOT EXISTS (SELECT 1 FROM agent x WHERE x.session_id = v_a.session_id AND x.parent_id IS NULL
                         AND x.status NOT IN ('closing', 'closed')) THEN
        RAISE EXCEPTION 'conflict.session_closing: session % is ending: every root is closing; no instance opens in it', v_a.session_id;
    END IF;
    IF EXISTS (SELECT 1 FROM agent x WHERE x.id = v_a.id) THEN
        RAISE EXCEPTION 'conflict.duplicate: agent "%" already exists', v_a.id;
    END IF;
    PERFORM _check_bindings(p_bindings, v_a.session_id, ARRAY[v_a.id]);

    PERFORM _insert_agent(v_a, p_now, '/' || v_a.id);
    v_m := _insert_message(jsonb_populate_record(NULL::message, p_boot), NULL);
    PERFORM _notify_work(v_m.to_agent, v_m.session_id, NULL, v_m.seq);
    IF coalesce(v_a.modules, '{}'::jsonb) ? 'http' THEN
        PERFORM _insert_binding(_stream_binding(v_a.id), v_a.session_id, NULL, true);
    END IF;
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_bindings)) LOOP
        PERFORM _insert_binding(v_e, v_a.session_id, NULL, true);
    END LOOP;
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (v_a.session_id, v_a.id, 0, 'instance_opened',
            jsonb_strip_nulls(jsonb_build_object('agent_id', v_a.id, 'definition', p_definition,
                                                 'key', v_a.instance_key, 'previous', v_prev)), p_now);
    PERFORM _deliver(v_a.session_id, v_after, NULL);
    PERFORM _end_write(v_a.session_id);
    SELECT * INTO v_cur FROM agent x WHERE x.id = v_a.id;
    RETURN QUERY SELECT true, v_cur;
END;
$$;

-- ---- participants (model.md §4 "Participants") ------------------------------
-- The rules are domain.PlanJoin, PlanLeave and PlanIdentify; each proc locks
-- the session row, so concurrent joins at a role's max resolve to one, and
-- writes its ledger event (session-wide, agent_id '') in the same transaction.

-- _participant_event is a participant ledger event's payload
-- (domain.ParticipantEventPayload).
CREATE OR REPLACE FUNCTION _participant_event(p jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'participant', p -> 'id', 'role', p -> 'role',
        'subject', nullif(p ->> 'subject', ''), 'audience', nullif(p ->> 'audience', ''), 'name', nullif(p ->> 'name', '')));
$$;

-- join_participant adds p_participant (a domain.Participant without id) with
-- the next id; p_max <= 0 is no cardinality limit. Returns the participant.
CREATE OR REPLACE FUNCTION join_participant(p_session text, p_participant jsonb, p_max integer)
RETURNS jsonb LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s    session;
    v_dup  text;
    v_next integer;
    v_p    jsonb;
    v_after bigint;
BEGIN
    SELECT * INTO v_s FROM session WHERE id = p_session FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_s.status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    IF v_s.status <> 'running' THEN
        RAISE EXCEPTION 'conflict.session_closing: session % is %; no one joins it', p_session, v_s.status;
    END IF;
    SELECT e ->> 'id' INTO v_dup FROM jsonb_array_elements(v_s.participants) e
     WHERE e ->> 'subject' = p_participant ->> 'subject' AND e ->> 'left_at' IS NULL LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.participant_present: that identity is already a participant of the session (%)', v_dup;
    END IF;
    IF p_max > 0 AND (SELECT count(*) FROM jsonb_array_elements(v_s.participants) e
                       WHERE e ->> 'role' = p_participant ->> 'role' AND e ->> 'left_at' IS NULL) >= p_max THEN
        RAISE EXCEPTION 'conflict.participants_full: role "%" is full (% present)', p_participant ->> 'role', p_max;
    END IF;
    SELECT coalesce(max(substring(e ->> 'id' from 2)::integer), 0) + 1 INTO v_next
      FROM jsonb_array_elements(v_s.participants) e WHERE e ->> 'id' ~ '^p[0-9]+$';
    v_p := (p_participant - 'left_at') || jsonb_build_object('id', 'p' || v_next);
    UPDATE session SET participants = participants || jsonb_build_array(v_p) WHERE id = p_session;
    v_after := _ledger_pos();
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (p_session, '', 0, 'participant_joined', _participant_event(v_p), (v_p ->> 'joined_at')::timestamptz);
    PERFORM _deliver(p_session, v_after, NULL);
    PERFORM _end_write(p_session);
    RETURN v_p;
END;
$$;

-- leave_participant marks a participant left at p_now; one that already
-- left is returned as it is, with no second event.
CREATE OR REPLACE FUNCTION leave_participant(p_session text, p_participant text, p_now timestamptz)
RETURNS jsonb LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s   session;
    v_p   jsonb;
    v_idx bigint;
    v_after bigint;
BEGIN
    SELECT * INTO v_s FROM session WHERE id = p_session FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_s.status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    SELECT t.e, t.ord INTO v_p, v_idx FROM jsonb_array_elements(v_s.participants) WITH ORDINALITY AS t(e, ord)
     WHERE t.e ->> 'id' = p_participant;
    IF v_p IS NULL THEN
        RAISE EXCEPTION 'not_found.participant: participant "%" not found', p_participant;
    END IF;
    IF v_p ->> 'left_at' IS NOT NULL THEN
        RETURN v_p;
    END IF;
    v_p := v_p || jsonb_build_object('left_at', p_now);
    UPDATE session SET participants = jsonb_set(participants, ARRAY[(v_idx - 1)::text], v_p) WHERE id = p_session;
    v_after := _ledger_pos();
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (p_session, '', 0, 'participant_left', _participant_event(v_p), p_now);
    PERFORM _deliver(p_session, v_after, NULL);
    PERFORM _end_write(p_session);
    RETURN v_p;
END;
$$;

-- _with_scopes is participant p holding p_scopes: the key gone for none
-- (domain.Participant.Scopes omitempty), the array otherwise.
CREATE OR REPLACE FUNCTION _with_scopes(p jsonb, p_scopes jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN jsonb_array_length(coalesce(p_scopes, '[]'::jsonb)) = 0 THEN p - 'scopes'
                ELSE p || jsonb_build_object('scopes', p_scopes) END;
$$;

-- identify_participant gives an anonymous participant a subject, audience
-- and scopes (the creator signing in), keeping its id and role; for the
-- subject it already has, it refreshes the scopes when they differ (the row
-- alone, no event: domain.PlanIdentify). p_scopes is a JSON array, sorted
-- and without repeats (the caller normalizes); [] is none, kept as no key.
CREATE OR REPLACE FUNCTION identify_participant(p_session text, p_participant text, p_subject text, p_audience text, p_scopes jsonb, p_now timestamptz)
RETURNS jsonb LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s   session;
    v_p   jsonb;
    v_idx bigint;
    v_dup text;
    v_after bigint;
BEGIN
    SELECT * INTO v_s FROM session WHERE id = p_session FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_s.status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    SELECT t.e, t.ord INTO v_p, v_idx FROM jsonb_array_elements(v_s.participants) WITH ORDINALITY AS t(e, ord)
     WHERE t.e ->> 'id' = p_participant;
    IF v_p IS NULL OR v_p ->> 'left_at' IS NOT NULL THEN
        RAISE EXCEPTION 'not_found.participant: participant "%" not found', p_participant;
    END IF;
    IF v_p ->> 'subject' = p_subject THEN
        IF coalesce(v_p -> 'scopes', '[]'::jsonb) = p_scopes THEN
            RETURN v_p;
        END IF;
        v_p := _with_scopes(v_p, p_scopes);
        UPDATE session SET participants = jsonb_set(participants, ARRAY[(v_idx - 1)::text], v_p) WHERE id = p_session;
        RETURN v_p;
    END IF;
    IF coalesce(v_p ->> 'audience', '') <> 'anonymous' THEN
        RAISE EXCEPTION 'conflict.session_principal: participant % is already identified as another subject', p_participant;
    END IF;
    SELECT e ->> 'id' INTO v_dup FROM jsonb_array_elements(v_s.participants) e
     WHERE e ->> 'subject' = p_subject AND e ->> 'left_at' IS NULL LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.participant_present: that identity is already another participant of the session (%)', v_dup;
    END IF;
    v_p := _with_scopes(v_p || jsonb_build_object('subject', p_subject, 'audience', p_audience), p_scopes);
    UPDATE session SET participants = jsonb_set(participants, ARRAY[(v_idx - 1)::text], v_p) WHERE id = p_session;
    v_after := _ledger_pos();
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (p_session, '', 0, 'participant_identified', _participant_event(v_p), p_now);
    PERFORM _deliver(p_session, v_after, NULL);
    PERFORM _end_write(p_session);
    RETURN v_p;
END;
$$;

-- list_agents returns a session's agents in creation order.
CREATE OR REPLACE FUNCTION list_agents(p_session text)
RETURNS SETOF agent LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM session x WHERE x.id = p_session) THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    RETURN QUERY SELECT a.* FROM agent a WHERE a.session_id = p_session ORDER BY a.created_at, a.id;
END;
$$;

-- list_agents_of is list_agents over many sessions (SessionSnapshot of many
-- ids): the agents of the sessions named, in creation order, whichever
-- session they belong to; a session that does not exist has none, no error
-- (the caller read the sessions first). Sequential scans are off, as in
-- list_agents, so the plan seeks agent_session_idx at any table size.
CREATE OR REPLACE FUNCTION list_agents_of(p_sessions text[])
RETURNS SETOF agent LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY SELECT a.* FROM agent a WHERE a.session_id = ANY(p_sessions) ORDER BY a.created_at, a.id;
END;
$$;

-- list_bindings_of is list_bindings over many sessions, by id, as
-- list_agents_of is list_agents.
CREATE OR REPLACE FUNCTION list_bindings_of(p_sessions text[])
RETURNS SETOF binding LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY SELECT b.* FROM binding b WHERE b.session_id = ANY(p_sessions) ORDER BY b.id;
END;
$$;

-- append_events writes ledger events outside any step (an operator's edit
-- of working memory or the blackboard), each at the next position, in order.
-- p_events: [{agent_id, kind, payload}]; agent_id '' is session-wide.
CREATE OR REPLACE FUNCTION append_events(p_session text, p_events jsonb, p_now timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_e jsonb;
    v_after bigint := _ledger_pos();
BEGIN
    -- the session row first, as a commit takes it: an entry written beside
    -- a commit that makes a binding waits for it, so one of the two binders
    -- sees both the entry and the binding
    PERFORM 1 FROM session x WHERE x.id = p_session FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF (SELECT x.status FROM session x WHERE x.id = p_session) = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    v_after := _ledger_pos();
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_events)) LOOP
        IF coalesce(v_e ->> 'agent_id', '') <> '' AND NOT EXISTS (
            SELECT 1 FROM agent a WHERE a.id = v_e ->> 'agent_id' AND a.session_id = p_session) THEN
            RAISE EXCEPTION 'not_found.agent: agent "%" not found', v_e ->> 'agent_id';
        END IF;
    END LOOP;
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_events)) LOOP
        INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
        VALUES (p_session, coalesce(v_e ->> 'agent_id', ''), 0, v_e ->> 'kind', v_e -> 'payload', p_now);
    END LOOP;
    PERFORM _deliver(p_session, v_after, NULL);
    IF jsonb_array_length(_jsonb_array(p_events)) > 0 THEN
        PERFORM _end_write(p_session);
    END IF;
END;
$$;

-- insert_message assigns seq and notifies iff the message is due at p_now.
-- It answers (seq, stored): stored is true when this call inserted the row,
-- false when the message's id was already held in its session (then seq is the
-- held message's and nothing is notified). The id is read under the session's
-- lock, so of concurrent inserts of one id exactly one is stored.
-- (A change of the return type: CREATE OR REPLACE refuses it on a database
-- that holds the old function; an old database is deleted, not migrated.)
CREATE OR REPLACE FUNCTION insert_message(p_msg jsonb, p_now timestamptz)
RETURNS TABLE (seq bigint, stored boolean) LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_m message;
    v_seq bigint;
BEGIN
    v_m := jsonb_populate_record(NULL::message, p_msg);
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = v_m.to_agent)
       AND EXISTS (SELECT 1 FROM session s WHERE s.id = v_m.session_id AND s.status = 'archived') THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', v_m.session_id;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = v_m.to_agent) THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', v_m.to_agent;
    END IF;
    -- the session row first: its positions commit in order
    PERFORM 1 FROM session s WHERE s.id = (SELECT x.session_id FROM agent x WHERE x.id = v_m.to_agent) FOR NO KEY UPDATE;
    -- idempotent on the message's id within its session: a post made again
    -- under the same id answers the stored one (read under the session's lock)
    SELECT x.seq INTO v_seq FROM message x WHERE x.session_id = v_m.session_id AND x.message_id = v_m.message_id LIMIT 1;
    IF v_seq IS NOT NULL THEN
        RETURN QUERY SELECT v_seq, false;
        RETURN;
    END IF;
    -- the insert's precondition (Message.IfLedgerHead, docs/held-calls.md H5):
    -- after the id probe, so a repeat is answered as it was. The head is read
    -- under the session row lock taken above, the one commit_step takes
    -- before it moves ledger_head, so no commit lands between the read and
    -- the insert. The key is in the document only; _insert_message stores no
    -- such column.
    IF p_msg ? 'if_ledger_head' AND jsonb_typeof(p_msg -> 'if_ledger_head') = 'number'
       AND (SELECT x.ledger_head FROM agent x WHERE x.id = v_m.to_agent) <> (p_msg ->> 'if_ledger_head')::bigint THEN
        RAISE EXCEPTION 'conflict.actor_moved: agent "%" committed a step since it was read; read it again', v_m.to_agent
              USING DETAIL = jsonb_build_array(jsonb_build_object('field', 'agent', 'code', 'moved',
                  'message', 'the actor''s ledger head is not the one the insert was made on', 'value', v_m.to_agent))::text;
    END IF;
    -- a closed actor is never claimed again: stored, the message would never
    -- be consumed. Read under the session's lock, so the commit that closes
    -- it has either landed or waits behind this insert.
    IF (SELECT x.status FROM agent x WHERE x.id = v_m.to_agent) = 'closed' THEN
        RAISE EXCEPTION 'conflict.agent_closed: agent "%" is closed', v_m.to_agent;
    END IF;
    -- nor is a closing one's: its close would consume it unread (defect pass
    -- P6, domain.ErrAgentClosing)
    IF (SELECT x.status FROM agent x WHERE x.id = v_m.to_agent) = 'closing' THEN
        RAISE EXCEPTION 'conflict.agent_closed: agent "%" is closing', v_m.to_agent
              USING DETAIL = jsonb_build_array(jsonb_build_object('field', 'agent', 'code', 'closing',
                  'message', 'the actor is closing: its close takes nothing more', 'value', v_m.to_agent))::text;
    END IF;
    IF NOT _may_address(v_m.from_agent, v_m.to_agent) THEN
        RAISE EXCEPTION 'conflict.not_addressable: agent % may not address %: it holds no such address (its own, its parent''s, a child''s, or one granted to it)', v_m.from_agent, v_m.to_agent;
    END IF;
    -- domain.MaxInbox: the client door refuses a flooded inbox, retryably
    IF (SELECT count(*) FROM message x WHERE x.to_agent = v_m.to_agent AND x.processed_at IS NULL) >= 1000 THEN
        RAISE EXCEPTION 'conflict.inbox_full: agent % holds 1000 unprocessed messages; try again once it has caught up', v_m.to_agent;
    END IF;
    v_m := _insert_message(v_m, p_now);
    -- a post is a write of one row: its end
    INSERT INTO write_end (session_id, pos) VALUES (v_m.session_id, v_m.seq);
    IF v_m.deliver_at <= p_now THEN
        PERFORM _notify_work(v_m.to_agent, v_m.session_id, NULL, v_m.seq);
    END IF;
    RETURN QUERY SELECT v_m.seq, true;
END;
$$;

-- due_messages is the inbox at p_now: unprocessed, deliverable, by seq.
CREATE OR REPLACE FUNCTION due_messages(p_agent text, p_now timestamptz)
RETURNS SETOF message LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = p_agent) THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
    RETURN QUERY
        SELECT m.* FROM message m
         WHERE m.to_agent = p_agent AND m.processed_at IS NULL AND m.deliver_at <= p_now
         ORDER BY m.seq;
END;
$$;

-- message_by_id is Inbox.MessageByID: the session's message stored under the
-- id, consumed or not; no row when there is none (one probe of message_id_idx);
-- of two rows under one id, the one stored first, the lowest seq.
CREATE OR REPLACE FUNCTION message_by_id(p_session text, p_id text)
RETURNS SETOF message LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
        SELECT m.* FROM message m WHERE m.session_id = p_session AND m.message_id = p_id ORDER BY m.seq LIMIT 1;
END;
$$;

-- advance_clock is Sessions.AdvanceClock: the session's messages due
-- later than p_now moved earlier by p_by_ms in one statement, its offset
-- grown, a clock_advanced fact, and a work notice for each message that
-- became due. The session's row is taken first, as a commit takes it, then
-- its messages': a claim or a commit is wholly before or after it. No due
-- read or index changes: what moves is the stored due.
CREATE OR REPLACE FUNCTION advance_clock(p_session text, p_by_ms bigint, p_now timestamptz)
RETURNS TABLE (offset_ms bigint, due integer) LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_status text;
    v_offset bigint;
    v_due integer := 0;
    v_after bigint;
    v_m record;
BEGIN
    SELECT x.status, x.clock_offset_ms INTO v_status, v_offset FROM session x WHERE x.id = p_session FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    FOR v_m IN
        UPDATE message m SET deliver_at = m.deliver_at - make_interval(secs => p_by_ms / 1000.0)
         WHERE m.session_id = p_session AND m.processed_at IS NULL AND m.deliver_at > p_now
        RETURNING m.seq, m.to_agent, m.deliver_at
    LOOP
        IF v_m.deliver_at <= p_now THEN
            v_due := v_due + 1;
            PERFORM _notify_work(v_m.to_agent, p_session, NULL, v_m.seq);
        END IF;
    END LOOP;
    v_offset := v_offset + p_by_ms;
    UPDATE session x SET clock_offset_ms = v_offset WHERE x.id = p_session;
    v_after := _ledger_pos();
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (p_session, '', 0, 'clock_advanced', jsonb_build_object('by_ms', p_by_ms, 'offset_ms', v_offset, 'due', v_due), p_now);
    PERFORM _deliver(p_session, v_after, NULL);
    PERFORM _end_write(p_session);
    RETURN QUERY SELECT v_offset, v_due;
END;
$$;

-- ---------------------------------------------------------------------------
-- claims and leases
-- ---------------------------------------------------------------------------

-- claim_agent wins iff the agent is not closed and its lease is free, expired
-- (expiry exactly at p_now counts as expired), or held by p_node itself. A win
-- bumps the epoch and (re)issues the lease. Taking a lease another node still
-- holds emits an evict notice for that node.
CREATE OR REPLACE FUNCTION claim_agent(p_agent text, p_node text, p_ttl interval, p_now timestamptz)
RETURNS TABLE (claimed boolean, evicted_from text, agent_row agent) LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    ag        agent;
    v_evicted text;
BEGIN
    SELECT x.* INTO ag FROM agent x WHERE x.id = p_agent FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
    IF ag.status = 'closed'
       OR (ag.lease_holder IS NOT NULL AND ag.lease_expires_at > p_now AND ag.lease_holder <> p_node)
       -- a parked agent (domain.ParkHolds) is claimed only to close or to
       -- come back: a terminate or an unpark due, never its unfinished turn
       OR (ag.status = 'parked'
           AND NOT EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = ag.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
       -- an open turn waits its backoff (domain.OpenTurnBackoff)
       OR _open_turn_waits(ag.id, ag.failed_turns, p_now) THEN
        RETURN QUERY SELECT false, NULL::text, ag;
        RETURN;
    END IF;
    IF ag.lease_holder IS NOT NULL AND ag.lease_holder <> p_node THEN
        v_evicted := ag.lease_holder;
    END IF;
    -- A claim that resumes an unfinished turn counts a crash toward
    -- lifetime.maxRetries, unless the agent is parked: then a cap's stop cut
    -- the turn, the kernel's hold, not a crash.
    UPDATE agent x
       SET epoch = x.epoch + 1, lease_holder = p_node, lease_expires_at = p_now + p_ttl,
           failed_turns = x.failed_turns + CASE WHEN x.status <> 'parked' AND _unfinished(x.id) THEN 1 ELSE 0 END
     WHERE x.id = p_agent
    RETURNING x.* INTO ag;
    IF v_evicted IS NOT NULL THEN
        PERFORM _notify_evict(ag.id, ag.epoch);
    END IF;
    RETURN QUERY SELECT true, v_evicted, ag;
END;
$$;

-- claim_due_agents claims up to p_limit (0 = unlimited) claimable agents that
-- have a due message or an unfinished turn (the newest step, whichever epoch
-- committed it, not final). Order is domain.ClaimDueOrder: unfinished turns
-- first, then by the oldest due message (none due: 0), then by id, bytewise;
-- rows another transaction is claiming right now are skipped. A parked agent is passed over unless it is to close
-- or to come back, whatever its turn. The candidates are the agents with a
-- due message and the agents with an open turn (agent_open_turn), each read
-- by its key: never every agent (docs/tasks.md K-30). The candidates are an
-- array first, so the agents are read by agent_pkey for exactly those ids:
-- joined to them, a plan with no statistics read agent whole.
CREATE OR REPLACE FUNCTION claim_due_agents(p_node text, p_ttl interval, p_limit integer, p_now timestamptz)
RETURNS TABLE (claimed boolean, evicted_from text, agent_row agent) LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id   text;
    v_cand text[];
BEGIN
    v_cand := ARRAY(
        SELECT m.to_agent FROM message m WHERE m.processed_at IS NULL AND m.deliver_at <= p_now
        UNION
        SELECT o.agent_id FROM agent_open_turn o);
    FOR v_id IN
        WITH due AS (
            SELECT m.to_agent, min(m.seq) AS oldest
              FROM message m
             WHERE m.to_agent = ANY (v_cand) AND m.processed_at IS NULL AND m.deliver_at <= p_now
             GROUP BY m.to_agent
        )
        SELECT a.id
          FROM agent a
          LEFT JOIN due ON due.to_agent = a.id
          LEFT JOIN agent_open_turn u ON u.agent_id = a.id
         WHERE a.id = ANY (v_cand)
           AND a.status <> 'closed'
           AND (a.lease_holder IS NULL OR a.lease_expires_at <= p_now)
           AND (due.oldest IS NOT NULL OR u.agent_id IS NOT NULL)
           -- a parked agent (domain.ParkHolds) is claimed only to close or
           -- to come back: a terminate or an unpark due, never its
           -- unfinished turn (model.md §7.2, §2.7)
           AND (a.status <> 'parked'
                OR EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = a.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
           -- an open turn waits its backoff (domain.OpenTurnBackoff): the
           -- newest step of each open-turn candidate, by its key
           AND (u.agent_id IS NULL OR NOT _open_turn_waits(a.id, a.failed_turns, p_now))
         ORDER BY (u.agent_id IS NOT NULL) DESC, coalesce(due.oldest, 0), a.id COLLATE "C"
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END
         FOR NO KEY UPDATE OF a SKIP LOCKED
    LOOP
        RETURN QUERY
            SELECT c.claimed, c.evicted_from, c.agent_row
              FROM claim_agent(v_id, p_node, p_ttl, p_now) c
             WHERE c.claimed;
    END LOOP;
END;
$$;

-- resume_steps returns the unfinished turn a new claimant at p_epoch resumes:
-- every step committed before p_epoch since the agent's newest final step,
-- across however many epochs the turn took, oldest first; none when the
-- newest step is final. A plpgsql function with the setting since K-25's
-- remainder: as a SQL function it was inlined into the claim's Go statement
-- and kept that statement's young plan.
CREATE OR REPLACE FUNCTION resume_steps(p_agent text, p_epoch bigint)
RETURNS SETOF turn_step_read LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
    WITH last_final AS (
        SELECT f.epoch, f.step FROM turn_step f
         WHERE f.agent_id = p_agent AND f.epoch < p_epoch AND f.final
         ORDER BY f.epoch DESC, f.step DESC LIMIT 1
    )
    SELECT t.*
      FROM turn_step_read t
     WHERE t.agent_id = p_agent AND t.epoch < p_epoch
       AND (NOT EXISTS (SELECT 1 FROM last_final)
            OR (t.epoch, t.step) > (SELECT l.epoch, l.step FROM last_final l))
     ORDER BY t.epoch, t.step;
END;
$$;

-- renew_leases extends the leases p_node still holds and returns those ids in
-- input order (the INOUT p_out; the input is p_agents); the difference from
-- the input is the caller's zombie list.
--
-- A PROCEDURE, one agent row at a time, each row COMMITted before the next
-- is touched (K-88): the renewal holds no agent row while it waits for
-- another, so it is never one side of a deadlock with a locker that takes
-- rows under a session's row in any order (a commit's ancestors, a
-- subtree walk, a send's recipients). A call that fails or is cancelled
-- after k rows has renewed k rows and returns nothing: the caller counts
-- the round as failed (the safe side), and each row means the same as
-- before, renewed on its own. It has no SET clause (a procedure with one
-- cannot COMMIT): the index scan the SET gave the other procedures is asked
-- for with set_config, local to the row's transaction, before each update.
-- It must be CALLed outside a transaction block (SQLSTATE 2D000 otherwise).
CREATE OR REPLACE PROCEDURE renew_leases(p_node text, p_agents text[], p_ttl interval, p_now timestamptz,
                                         INOUT p_out text[] DEFAULT '{}')
LANGUAGE plpgsql
AS $$
DECLARE
    v_id text;
BEGIN
    p_out := '{}';
    FOREACH v_id IN ARRAY coalesce(p_agents, '{}'::text[]) LOOP
        PERFORM set_config('enable_seqscan', 'off', true);
        UPDATE agent x SET lease_expires_at = p_now + p_ttl
         WHERE x.id = v_id AND x.status <> 'closed'
           -- the same test as lease_holder = p_node, written so that it does not
           -- imply agent_lease_idx's predicate: the planner, seeing that index
           -- nearly empty, read it whole for each row (a plan kept from then
           -- reads every leased agent a row); the row is sought by its key
           AND p_node IS NOT NULL AND x.lease_holder IS NOT DISTINCT FROM p_node;
        IF FOUND THEN
            p_out := p_out || v_id;
        END IF;
        COMMIT;
    END LOOP;
END;
$$;

-- release_lease drops the lease without bumping the epoch; a stale epoch is
-- rejected so a zombie cannot release a lease it lost.
CREATE OR REPLACE FUNCTION release_lease(p_agent text, p_epoch bigint)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_epoch bigint;
BEGIN
    SELECT x.epoch INTO v_epoch FROM agent x WHERE x.id = p_agent FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
    IF v_epoch <> p_epoch THEN
        RAISE EXCEPTION 'conflict.stale_epoch: epoch % is stale; current is %', p_epoch, v_epoch;
    END IF;
    UPDATE agent x SET lease_holder = NULL, lease_expires_at = NULL WHERE x.id = p_agent;
END;
$$;

-- ---------------------------------------------------------------------------
-- commit
-- ---------------------------------------------------------------------------

-- _agent_row is the row a spawn send inserts, as _insert_agent stores one:
-- the columns the in-memory store defaults (status -> initializing,
-- created_at), the store's path. A rowtype, so a spawn's children go in
-- with one INSERT ... SELECT.
CREATE OR REPLACE FUNCTION _agent_row(p_a agent, p_default_created timestamptz, p_path text)
RETURNS agent LANGUAGE plpgsql STABLE AS $$
DECLARE
    v agent;
BEGIN
    v := p_a;
    v.parent_id := nullif(p_a.parent_id, '');
    v.path := p_path;
    v.modules := coalesce(p_a.modules, '{}'::jsonb);
    v.status := coalesce(nullif(p_a.status, ''), 'initializing');
    v.epoch := coalesce(p_a.epoch, 0);
    v.lease_holder := nullif(p_a.lease_holder, '');
    v.lease_expires_at := CASE WHEN v.lease_holder IS NULL THEN NULL ELSE p_a.lease_expires_at END;
    v.turn_count := coalesce(p_a.turn_count, 0);
    v.failed_turns := coalesce(p_a.failed_turns, 0);
    v.created_at := coalesce(p_a.created_at, p_default_created);
    v.meter := '{}'::jsonb;
    v.subtree := '{}'::jsonb;
    v.caps := _jsonb_array(p_a.caps);
    v.idle_secs := coalesce(p_a.idle_secs, 0);
    v.granted := coalesce(p_a.granted, '[]'::jsonb);
    v.name := coalesce(p_a.name, '');
    v.initial_projection := p_a.projection;
    v.state_release := coalesce(p_a.state_release, '');
    v.instance_key := coalesce(p_a.instance_key, '');
    v.principal_kind := coalesce(p_a.principal_kind, '');
    v.principal_participant := coalesce(p_a.principal_participant, '');
    v.ledger_head := 0;
    v.closed_pos := 0;
    v.final_epoch := 0;
    v.spawned_session_step := 0;
    v.last_session_step := 0;
    RETURN v;
END;
$$;

-- _terminate_by closes the actor a commit just sent a terminate (§7.6):
-- that message (at p_seq) is its terminate, so it gets none of its own; its
-- live descendants close as _terminate_subtree closes them, with rows of
-- the store's own. It returns the ids it closed, the target first (domain.NoteClosed).
CREATE OR REPLACE FUNCTION _terminate_by(p_target text, p_seq bigint, p_now timestamptz)
RETURNS text[] LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id     text;
    v_status text;
    v_a      agent;
    v_ids    text[] := '{}';
BEGIN
    FOR v_id IN SELECT * FROM _subtree(p_target) LOOP
        SELECT x.status INTO v_status FROM agent x WHERE x.id = v_id FOR NO KEY UPDATE;
        IF v_status IN ('initializing', 'running', 'parked') THEN
            IF v_id = p_target THEN
                UPDATE agent x SET status = 'closing' WHERE x.id = v_id RETURNING * INTO v_a;
                PERFORM _notify_work(v_a.id, v_a.session_id, v_a.lease_holder, p_seq);
            ELSE
                PERFORM _transition(v_id, 'closing', p_now, 'terminated');
            END IF;
            v_ids := v_ids || v_id;
        END IF;
    END LOOP;
    RETURN v_ids;
END;
$$;

-- commit_step applies one step atomically iff the epoch still matches
-- (domain.StepCommit). Checks run in the same order as the in-memory store:
-- existence, closed, epoch, turn already final, step order, status
-- transition, tree depth (p_max_depth, domain.MaxTreeDepth), duplicate
-- spawn, the bindings (a taken id; an actor they name that is neither an
-- agent of the session nor a spawn of this commit), a subscription's
-- target (the agent itself) and source (one it holds, domain.CheckSubscribe),
-- then the address rule
-- (domain.CheckSends, _holds): every actor addressee held (a child this
-- commit spawns included), every outbox the agent's own or, for the holder
-- of @session, a root's of its session, every grant held.
--
-- What it withdraws (p_withdraw, message ids; domain.CheckWithdrawal):
-- every message of the session by one of those ids is one the agent sent
-- itself, or the commit is refused (conflict.not_withdrawable); one
-- consumed or withdrawn already, and an id the session does not know, are
-- nothing to withdraw.
--
-- Then, set-based: the consumed messages (each takes the next ledger
-- position and actor index, in p_consumed order), the step row, the
-- withdrawn messages (each the next position and index, in p_withdraw
-- order: processed_* set, withdrawn true), the state
-- and the meter, and the sends in order, each taking the next position
-- and index (a spawn two: its spawn event, then the child's boot): the
-- children in one INSERT, their spawn events and the published facts in
-- one, the messages (boots included) in one, the outbox rows in one, the
-- actor index in one. Then grants to existing addressees, work notices,
-- the kernel's close of each child a terminate went to (and of its
-- descendants), labels, turn accounting on done, task status, the status
-- transition, then the binder over everything the commit wrote (_deliver,
-- one set-based insert-select), and last the bindings the commit makes
-- (after every spawn row, so a sibling reference resolves): each spawn's
-- binding to the parent and the child's own, then the step's subscriptions.
--   p_sends: [{to, type, body, at, id, trace, for, grant: [address],
--              spawn: {agent: agent row json}}]
--            in order; id and at are filled by the caller (domain.SendMessage)
--   p_spawn_bindings: [bindingJSON] the spawns' (domain.SpawnBinding, the
--            children's own), each with start_now as given
--   p_subscribe: [bindingJSON] the step's subscriptions (domain.Step.Subscribe)
--   p_labels:  {key: value} session label upserts, validated by the behavior;
--              NULL or {} writes nothing (no second update of the session's
--              row, which the meter already updated)
--   p_meter:   {counter: n} what the step adds (domain.Step.Meter); the kernel
--              adds steps: 1 and sums it on the agent (meter, subtree), every
--              ancestor (subtree) and the session (meter), evaluates their caps
--              (_cap_crossings) and writes what they reach after the step's
--              own sends: a cap_reached fact each, and for a stop that holds
--              the agent, the park (domain.HoldSends). Every commit locks the
--              session row first: the sums are exact, and a commit that
--              reaches a parent's row never meets a parent's commit that
--              reaches its row in the other order.
-- The step's notes ride with its row (p_notes), the actor's projection
-- with its state (p_projection; NULL = unchanged).
CREATE OR REPLACE FUNCTION commit_step(
    p_agent text, p_epoch bigint, p_step integer, p_node text,
    p_recorded text, p_notes jsonb, p_consumed bigint[], p_withdraw text[],
    p_state text, p_status text, p_projection jsonb,
    p_sends jsonb, p_labels jsonb, p_meter jsonb,
    p_spawn_bindings jsonb, p_subscribe jsonb,
    p_done boolean, p_max_depth integer, p_now timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    ag           agent;
    v_ses        session;
    v_tell       text;
    v_cap        jsonb;
    v_added      jsonb := _meter_plus(p_meter, '{"steps": 1}'::jsonb);
    v_anc        text[];
    v_scopes     jsonb;
    v_reached    jsonb;
    v_stops      jsonb;
    v_last_step  integer;
    v_last_final boolean;
    v_sends      jsonb := _jsonb_array(p_sends);
    v_spawned    text[];
    v_rows       jsonb;            -- the rows the sends write, in order, with their positions and indexes
    v_term       jsonb[];          -- the rows that terminate a child (or, for @session, anyone)
    v_dup        text;
    v_id         text;
    v_e          jsonb;
    v_step_pos   bigint;
    v_sstep      bigint;           -- the step's number among its session's: the session meter's steps after this commit's own
    v_after      bigint := _ledger_pos(); -- the binder's lower bound: read before anything is allocated
    v_head       bigint;           -- the agent's own ledger head, moved by every row it owns
    v_consumed   bigint[];         -- the messages it consumes, each once, in the order named
    v_withdrawn  bigint[];         -- the messages it withdraws, in the order named
    v_poss       bigint[];         -- their positions, in the same order
    v_n          integer;
    v_body       text;
    v_closed     text;             -- _transition's: NULL, or the session closed (the outcome blob's body, or '')
    v_ended      text[] := '{}';   -- the actors this commit closes by a terminate (domain.NoteClosed)
BEGIN
    -- the session row first, then the agent's: commits of one session
    -- serialize on the session's sums
    SELECT s.* INTO v_ses FROM session s WHERE s.id = (SELECT x.session_id FROM agent x WHERE x.id = p_agent) FOR NO KEY UPDATE;
    SELECT x.* INTO ag FROM agent x WHERE x.id = p_agent FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
    IF ag.status = 'closed' THEN
        RAISE EXCEPTION 'conflict.agent_closed: agent "%" is closed', ag.id;
    END IF;
    IF ag.epoch <> p_epoch THEN
        RAISE EXCEPTION 'conflict.stale_epoch: epoch % is stale; current is %', p_epoch, ag.epoch;
    END IF;
    -- no claim behind the commit: epoch 0, or a released claim (no lease holder);
    -- a lapsed lease that names its holder is the runtime's to judge
    IF ag.lease_holder IS NULL THEN
        RAISE EXCEPTION 'conflict.stale_epoch: epoch % has no claim behind it', p_epoch;
    END IF;
    SELECT t.step, t.final INTO v_last_step, v_last_final
      FROM turn_step t WHERE t.agent_id = p_agent AND t.epoch = p_epoch
     ORDER BY t.step DESC LIMIT 1;
    IF NOT FOUND THEN
        v_last_step := 0;
        v_last_final := false;
    END IF;
    IF v_last_final THEN
        RAISE EXCEPTION 'conflict.turn_final: turn already committed its final step';
    END IF;
    IF p_step <> v_last_step + 1 THEN
        RAISE EXCEPTION 'conflict.step_order: expected step %, got %', v_last_step + 1, p_step;
    END IF;
    -- a stop's cut (domain.CheckNotCut): a parked agent whose epoch has
    -- committed a step was parked by a stop in this epoch (every other park
    -- is a final step), and nothing more of the epoch is written
    IF ag.status = 'parked' AND p_step > 1 THEN
        RAISE EXCEPTION 'conflict.cap_stopped: agent "%" is held by a cap''s stop: the epoch''s commit that parked it was the turn''s last', ag.id;
    END IF;
    -- a park, a start or an unpark that lands on an agent a terminate
    -- already moved to closing leaves it closing: the terminate wins and
    -- its close turn still runs (domain.TerminateOvertakes)
    IF p_status IN ('parked', 'running') AND ag.status = 'closing' THEN
        p_status := NULL;
    END IF;
    IF p_status IS NOT NULL AND p_status <> '' AND p_status <> ag.status
       AND NOT _valid_transition(ag.status, p_status) THEN
        RAISE EXCEPTION 'conflict.invalid_transition: % -> %', ag.status, p_status;
    END IF;
    -- an end (domain.ExpandEndSession): a terminate to @end-session becomes,
    -- in place, a terminate to every other live root of the session and
    -- each of the sender's live children, over the rows as this transaction
    -- reads them, in creation order, each target once
    IF EXISTS (SELECT 1 FROM jsonb_array_elements(v_sends) e WHERE e ->> 'to' = '@end-session') THEN
        IF NOT _ends_session(ag) THEN
            RAISE EXCEPTION 'conflict.not_addressable: agent % may not address @end-session: it holds no such address (its own, its parent''s, a child''s, or one granted to it)', p_agent;
        END IF;
        SELECT coalesce(jsonb_agg(u.s ORDER BY u.o, u.k), '[]'::jsonb) INTO v_sends FROM (
            SELECT e AS s, o, 0::bigint AS k
              FROM jsonb_array_elements(v_sends) WITH ORDINALITY y(e, o)
             WHERE e ->> 'to' <> '@end-session'
            UNION ALL
            SELECT e || jsonb_build_object('to', t.id, 'id', format('%s:%s:%s:%s/%s', p_agent, p_epoch, p_step, o - 1, t.id),
                                           'body', coalesce(nullif(e -> 'body', 'null'::jsonb), '{"reason":"terminated"}'::jsonb)),
                   o, t.n
              FROM jsonb_array_elements(v_sends) WITH ORDINALITY y(e, o),
                   LATERAL (SELECT x.id, row_number() OVER (ORDER BY x.created_at, x.id COLLATE "C") AS n
                              FROM agent x
                             WHERE x.session_id = ag.session_id AND x.id <> ag.id
                               AND x.status NOT IN ('closing', 'closed')
                               AND (x.parent_id IS NULL OR x.parent_id = ag.id)
                               AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(v_sends) d
                                                WHERE d ->> 'to' = x.id AND d ->> 'type' = 'terminate'
                                                  AND jsonb_typeof(d -> 'spawn') IS DISTINCT FROM 'object')) t
             WHERE e ->> 'to' = '@end-session'
        ) u;
    END IF;
    SELECT coalesce(array_agg(e ->> 'to'), '{}') INTO v_spawned
      FROM jsonb_array_elements(v_sends) e WHERE jsonb_typeof(e -> 'spawn') = 'object';
    IF cardinality(v_spawned) > 0 AND _path_depth(ag.path) + 1 > p_max_depth THEN
        RAISE EXCEPTION 'conflict.tree_depth: the forest is as deep as it may go: a child under % exceeds depth %', ag.path, p_max_depth;
    END IF;
    SELECT x.id INTO v_dup FROM agent x WHERE x.id = ANY (v_spawned) LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: agent "%" already exists', v_dup;
    END IF;
    PERFORM _check_bindings(_jsonb_array(p_spawn_bindings), ag.session_id, v_spawned);
    -- a subscription binds the agent itself (req.invalid otherwise) to a
    -- source it holds: an actor's address (a child this step spawns
    -- included, as for a send), or @session for any other kind
    SELECT e ->> 'id' INTO v_dup
      FROM jsonb_array_elements(_jsonb_array(p_subscribe)) e
     WHERE coalesce(e ->> 'target_actor', '') <> p_agent
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'req.invalid.params: binding %: a behavior subscribes itself', v_dup;
    END IF;
    SELECT coalesce(e ->> 'source_actor', e ->> 'source_kind') INTO v_dup
      FROM jsonb_array_elements(_jsonb_array(p_subscribe)) e
     WHERE CASE WHEN e ->> 'source_kind' = 'actor'
                THEN NOT (e ->> 'source_actor') = ANY (v_spawned)
                     AND NOT EXISTS (SELECT 1 FROM agent t WHERE t.id = e ->> 'source_actor' AND _holds(ag, t))
                ELSE NOT ag.granted ? '@session' END
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_addressable: agent % may not bind %: it holds no such address', p_agent, v_dup;
    END IF;
    PERFORM _check_bindings(_jsonb_array(p_spawn_bindings) || _jsonb_array(p_subscribe), ag.session_id, v_spawned);
    -- the address rule: every actor addressee held (a child spawned here is),
    -- or, for a terminate from a root that ends its session (@end-session,
    -- domain.AddressEndSession), any actor of its session
    SELECT e ->> 'to' INTO v_dup
      FROM jsonb_array_elements(v_sends) e
     WHERE (e ->> 'to') NOT LIKE '@%' AND jsonb_typeof(e -> 'spawn') IS DISTINCT FROM 'object'
       AND NOT (e ->> 'to') = ANY (v_spawned)
       AND NOT EXISTS (SELECT 1 FROM agent t WHERE t.id = e ->> 'to'
                          AND (_holds(ag, t)
                               OR (e ->> 'type' = 'terminate' AND _ends_session(ag) AND t.session_id = ag.session_id)))
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_addressable: agent % may not address %: it holds no such address (its own, its parent''s, a child''s, or one granted to it)', p_agent, v_dup;
    END IF;
    -- an outbox: its own, or a root's of its session for the holder of @session (the supervisor, §7.8)
    SELECT substr(e ->> 'to', 10) INTO v_dup
      FROM jsonb_array_elements(v_sends) e
     WHERE (e ->> 'to') LIKE '@outside:%' AND substr(e ->> 'to', 10) <> p_agent
       AND NOT (ag.granted ? '@session' AND EXISTS (SELECT 1 FROM agent x
                                                     WHERE x.id = substr(e ->> 'to', 10) AND x.session_id = ag.session_id
                                                       AND x.parent_id IS NULL))
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_addressable: agent % may not write the outbox of %: only its own, or a root''s for the session''s supervisor', p_agent, v_dup;
    END IF;
    -- every grant held: an actor's address as above, a peer group by its
    -- holder or by a parent to its child, @session by its holder
    SELECT g || ' to ' || (e ->> 'to') INTO v_dup
      FROM jsonb_array_elements(v_sends) e, jsonb_array_elements_text(_jsonb_array(e -> 'grant')) g
     WHERE NOT coalesce(CASE
             WHEN g = '@session' THEN ag.granted ? '@session'
             WHEN g LIKE '@peers:%' THEN ag.granted ? g OR jsonb_typeof(e -> 'spawn') IS NOT DISTINCT FROM 'object'
                                         OR EXISTS (SELECT 1 FROM agent r WHERE r.id = e ->> 'to' AND r.parent_id = p_agent)
             WHEN g LIKE '@%' THEN false
             ELSE g = ANY (v_spawned) OR EXISTS (SELECT 1 FROM agent t WHERE t.id = g AND _holds(ag, t))
           END, false)
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_addressable: agent % may not grant %: it does not hold it', p_agent, v_dup;
    END IF;
    -- what it consumes: its own inbox's, due, not yet consumed
    -- (domain.NotConsumable), the first in the order named that is not, as
    -- every store names it. The messages named are read one at a time by
    -- their key and never joined: the lookup is a LATERAL subquery on the
    -- element (so only a nested loop can join it: a hash or merge join needs
    -- both sides apart from each other) with OFFSET 0 (so the planner neither
    -- pulls it up into a plain join, where the choice of a hash or merge join
    -- over the whole of message_pkey would be back, nor pushes the outer
    -- tests into it, where to_agent and processed_at IS NULL would offer
    -- message_inbox_idx, the actor's whole inbox), its one test the key, so
    -- its one plan is a probe of message_pkey a message (the other ways in
    -- read a whole index or the heap for one row, and are costed so).
    -- The same holds for the withdraw check; the two updates below are keyed
    -- by their arrays.
    -- Until 2026-11-14 it was a join, which a connection that planned it
    -- while message was a few pages kept as a hash join over the whole of
    -- message_pkey: every row of message read on every commit
    -- (docs/read-write.md §4.6, *A commit's reads of the messages it names*;
    -- TestACommitReadsTheMessagesItNamesAndNoMore).
    SELECT u.seq::text || ': ' || CASE WHEN k.seq IS NULL OR k.to_agent <> p_agent THEN 'it is not in its inbox'
                                      WHEN k.processed_at IS NOT NULL THEN 'it is consumed already'
                                      ELSE 'it is not due until ' || k.deliver_at::text END
      INTO v_dup
      FROM unnest(coalesce(p_consumed, '{}'::bigint[])) WITH ORDINALITY AS u(seq, ord)
      LEFT JOIN LATERAL (SELECT m.seq, m.to_agent, m.processed_at, m.deliver_at FROM message m WHERE m.seq = u.seq OFFSET 0) k ON true
     WHERE k.seq IS NULL OR k.to_agent <> p_agent OR k.processed_at IS NOT NULL OR k.deliver_at > p_now
     ORDER BY u.ord
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_consumable: agent % may not consume message %', p_agent, v_dup;
    END IF;
    -- what it withdraws: its own messages to itself (domain.CheckWithdrawal),
    -- the first id in the order named with a message that is not, and of an
    -- id's messages the first by seq, as every store names it; each id's
    -- messages read by message_id_idx (session_id, message_id), one id at a
    -- time, as above
    SELECT k.message_id || ': ' || CASE WHEN k.from_agent IS DISTINCT FROM p_agent THEN 'it did not send it'
                                        ELSE 'it is addressed to ' || k.to_agent || ', not to itself' END
      INTO v_dup
      FROM unnest(coalesce(p_withdraw, '{}'::text[])) WITH ORDINALITY AS u(id, ord)
      JOIN LATERAL (SELECT m.seq, m.message_id, m.from_agent, m.to_agent FROM message m
                     WHERE m.session_id = ag.session_id AND m.message_id = u.id OFFSET 0) k ON true
     WHERE k.from_agent IS DISTINCT FROM p_agent OR k.to_agent <> p_agent
     ORDER BY u.ord, k.seq
     LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.not_withdrawable: agent % may not withdraw message %', p_agent, v_dup;
    END IF;

    -- The meter (domain.Crossings, domain.HoldSends): the scopes before this
    -- commit, what it reaches, and what that writes after the step's sends;
    -- a stop holds an agent that is running or initializing (parked).
    v_anc := _path_ancestors(ag.path);
    -- a commit whose scopes hold no cap reaches nothing: the scopes are not
    -- built and the crossings not evaluated (K-60 item 7); the ancestors'
    -- caps are read by their keys, as their rows are below
    IF jsonb_array_length(_jsonb_array(ag.caps)) > 0 OR jsonb_array_length(_jsonb_array(v_ses.caps)) > 0
       OR EXISTS (SELECT 1 FROM agent x WHERE x.id = ANY (v_anc) AND jsonb_typeof(x.caps) = 'array' AND x.caps <> '[]'::jsonb) THEN
        v_scopes := jsonb_build_array(
                        jsonb_build_object('scope', 'actor', 'actor', ag.id, 'spent', ag.meter, 'caps', ag.caps),
                        jsonb_build_object('scope', 'subtree', 'actor', ag.id, 'spent', ag.subtree, 'caps', ag.caps))
                 || coalesce((SELECT jsonb_agg(jsonb_build_object('scope', 'subtree', 'actor', x.id, 'spent', x.subtree, 'caps', x.caps)
                                               ORDER BY array_position(v_anc, x.id))
                                FROM agent x WHERE x.id = ANY (v_anc)), '[]'::jsonb)
                 || jsonb_build_array(jsonb_build_object('scope', 'session', 'actor', '', 'spent', v_ses.meter, 'caps', v_ses.caps));
        SELECT c.reached, c.stops INTO v_reached, v_stops FROM _cap_crossings(v_scopes, v_added) c;
        -- a tell is also sent to the session's entry root while it is live,
        -- right after its fact, with the id a send of the step's would take
        v_tell := (SELECT x.id FROM agent x WHERE x.id = v_ses.entry_agent AND x.status IN ('initializing', 'running', 'parked'));
        v_cap := coalesce((SELECT jsonb_agg(u.s ORDER BY u.o, u.k) FROM (
                     SELECT jsonb_build_object('to', '@none', 'type', 'cap_reached', 'body', r, 'trace', '', 'grant', '[]'::jsonb) AS s, o, 0 AS k
                       FROM jsonb_array_elements(v_reached) WITH ORDINALITY x(r, o)
                     UNION ALL
                     SELECT jsonb_build_object('to', v_tell, 'type', 'cap_reached', 'body', r, 'trace', '', 'grant', '[]'::jsonb), o, 1
                       FROM jsonb_array_elements(v_reached) WITH ORDINALITY x(r, o)
                      WHERE r ->> 'action' = 'tell' AND v_tell IS NOT NULL) u), '[]'::jsonb);
        v_sends := v_sends || coalesce((SELECT jsonb_agg(CASE WHEN c ->> 'to' = '@none' THEN c
                                                              ELSE c || jsonb_build_object('id', format('%s:%s:%s:%s', p_agent, p_epoch, p_step, jsonb_array_length(v_sends) + o - 1)) END
                                                         ORDER BY o)
                                          FROM jsonb_array_elements(v_cap) WITH ORDINALITY y(c, o)), '[]'::jsonb);
        IF jsonb_array_length(v_stops) > 0 AND coalesce(nullif(p_status, ''), ag.status) IN ('running', 'initializing') THEN
            v_sends := v_sends
                    || coalesce((SELECT jsonb_agg(jsonb_build_object('to', '@none', 'type', 'cap_reached', 'body', r, 'trace', '', 'grant', '[]'::jsonb) ORDER BY o)
                                   FROM jsonb_array_elements(v_stops) WITH ORDINALITY x(r, o)
                                  WHERE NOT v_reached @> jsonb_build_array(r)), '[]'::jsonb)
                    || jsonb_build_array(jsonb_build_object('to', '@none', 'type', 'park', 'trace', '', 'grant', '[]'::jsonb,
                           'body', jsonb_build_object('reason', 'cap_reached', 'step', p_step,
                                                      'error', format('the %s cap on %s was reached', v_stops -> 0 ->> 'scope', v_stops -> 0 ->> 'counter'))));
            p_status := 'parked';
        END IF;
    END IF;

    -- All checks passed: apply. Every row the agent owns takes the next
    -- index of its own ledger (actor_ledger) with its position, in the order
    -- received (what it consumed), recorded (the step), sent (what it sent,
    -- in the order of its sends), so positions and indexes agree. What the
    -- kernel then does on its own (a terminate's cascade) takes none. The
    -- head is read under the row lock taken above and written back below:
    -- one read-modify-write, fenced by the epoch check, undone with
    -- everything else if any later statement raises.
    v_head := ag.ledger_head;
    -- what it consumes, each message named once (a seq named twice is
    -- consumed once, at its first place), in the order named, a position
    -- each, taken before the update so the update joins nothing: its one
    -- test is seq = ANY (p_consumed), which message_pkey serves and no other
    -- index can (seq is the first column of the key alone; the partial
    -- indexes' predicates are not implied), and seq is the key of the whole
    -- table, so no other session's row is reached. The check above proved
    -- each message is the agent's, due and not yet consumed, and nothing
    -- between it and here writes them: every writer of a message row's
    -- to_agent, deliver_at or processed_at takes the agent's row first
    -- (_transition), or the session's (advance_clock, and _remove_rows' FOR
    -- UPDATE callers), both held by this commit since its start, and the
    -- other writers only insert new rows (docs/read-write.md §4.6, *A
    -- commit's reads of the messages it names*). The count is asserted all
    -- the same. array_position below makes the update quadratic in the
    -- messages a step consumes: an inbox holds at most domain.MaxInbox
    -- (1,000) unconsumed messages, so at most a million comparisons.
    -- (none named, as on most commits: nothing to run)
    IF coalesce(cardinality(p_consumed), 0) > 0 THEN
        SELECT coalesce(array_agg(c.seq ORDER BY c.ord), '{}') INTO v_consumed
          FROM (SELECT DISTINCT ON (u.seq) u.seq, u.ord
                  FROM unnest(coalesce(p_consumed, '{}'::bigint[])) WITH ORDINALITY AS u(seq, ord)
                 ORDER BY u.seq, u.ord) c;
        v_poss := ARRAY(SELECT nextval('ledger_pos') FROM generate_series(1, cardinality(v_consumed)) g ORDER BY g);
        UPDATE message m SET processed_at = p_now, processed_epoch = p_epoch, processed_pos = v_poss[array_position(v_consumed, m.seq)]
         WHERE m.seq = ANY (p_consumed);
        GET DIAGNOSTICS v_n = ROW_COUNT;
        IF v_n <> cardinality(v_consumed) THEN
            RAISE EXCEPTION 'internal.store: commit_step consumed % of the % messages it checked', v_n, cardinality(v_consumed);
        END IF;
        INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
        SELECT p_agent, v_head + x.o, x.pos, 'processed', p_epoch, p_step FROM unnest(v_poss) WITH ORDINALITY AS x(pos, o);
        v_head := v_head + cardinality(v_poss);
    END IF;

    v_step_pos := nextval('ledger_pos');
    -- the session row is held since the commit's start, so no other commit of
    -- the session moves its counter: the number is unique and dense
    v_sstep := coalesce((v_ses.meter ->> 'steps')::bigint, 0) + 1;
    v_head := v_head + 1;
    INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step) VALUES (p_agent, v_head, v_step_pos, 'step', p_epoch, p_step);
    -- the withdrawals, after the step's own row: each pending message the
    -- agent sent itself by one of the ids, in the order named, once. Found
    -- as the check finds them, one id at a time by message_id_idx
    -- (session_id, message_id: the session in the key, so another session's
    -- messages of the same id are never read), the tests outside the lookup
    -- (inside it, to_agent = p_agent AND processed_at IS NULL would offer
    -- message_inbox_idx, the actor's inbox, and from_agent = p_agent
    -- message_from_idx, all it ever sent); then a position each and one
    -- update by seq = ANY, as what it consumes.
    IF coalesce(cardinality(p_withdraw), 0) > 0 THEN
        SELECT coalesce(array_agg(w.seq ORDER BY w.ord, w.seq), '{}') INTO v_withdrawn
          FROM (SELECT k.seq, min(u.ord) AS ord
                  FROM unnest(coalesce(p_withdraw, '{}'::text[])) WITH ORDINALITY AS u(id, ord)
                  JOIN LATERAL (SELECT m.seq, m.from_agent, m.to_agent, m.processed_at FROM message m
                                 WHERE m.session_id = ag.session_id AND m.message_id = u.id OFFSET 0) k
                    ON k.from_agent = p_agent AND k.to_agent = p_agent AND k.processed_at IS NULL
                 GROUP BY k.seq) w;
        v_poss := ARRAY(SELECT nextval('ledger_pos') FROM generate_series(1, cardinality(v_withdrawn)) g ORDER BY g);
        UPDATE message m SET processed_at = p_now, processed_epoch = p_epoch, processed_pos = v_poss[array_position(v_withdrawn, m.seq)], withdrawn = true
         WHERE m.seq = ANY (v_withdrawn);
        GET DIAGNOSTICS v_n = ROW_COUNT;
        IF v_n <> cardinality(v_withdrawn) THEN
            RAISE EXCEPTION 'internal.store: commit_step withdrew % of the % messages it found', v_n, cardinality(v_withdrawn);
        END IF;
        INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
        SELECT p_agent, v_head + x.o, x.pos, 'withdrawn', p_epoch, p_step FROM unnest(v_poss) WITH ORDINALITY AS x(pos, o);
        v_head := v_head + cardinality(v_poss);
    END IF;
    UPDATE agent x SET state = coalesce(p_state, x.state), projection = coalesce(p_projection, x.projection)
     WHERE x.id = p_agent;
    -- the rows below name their blobs by sha (_blob_sha); the blobs are put
    -- at the commit's end, all of them, in sha order (K-88, see there)
    INSERT INTO turn_step (agent_id, session_id, epoch, step, entries_ref, processed, final, committed_at, meter, pos, notes, session_step, projection)
    VALUES (p_agent, ag.session_id, p_epoch, p_step, _blob_sha(p_recorded), coalesce(p_consumed, '{}'::bigint[]),
            p_done, p_now, v_added, v_step_pos, coalesce(p_notes, '[]'::jsonb), v_sstep, p_projection);
    -- the step is the agent's newest (the epoch is the agent's, fenced
    -- above): its turn is open until a final step (agent_open_turn)
    IF p_done THEN
        DELETE FROM agent_open_turn o WHERE o.agent_id = p_agent;
    ELSE
        INSERT INTO agent_open_turn (agent_id) VALUES (p_agent) ON CONFLICT DO NOTHING;
    END IF;
    -- the sums: the agent's own and its subtree, each ancestor's subtree,
    -- the session's
    UPDATE agent x SET meter = _meter_plus(x.meter, v_added), subtree = _meter_plus(x.subtree, v_added), last_session_step = v_sstep WHERE x.id = p_agent;
    UPDATE agent x SET subtree = _meter_plus(x.subtree, v_added) WHERE x.id = ANY (v_anc);
    UPDATE session s SET meter = _meter_plus(s.meter, v_added) WHERE s.id = ag.session_id;

    -- the sends' rows, in order: a position each (a spawn two: its event,
    -- then the boot), then the agent's next indexes in position order. A
    -- message to an actor closed at this commit is not stored for it: a
    -- bounce in its place (domain.Bounces, the send's bounce flag), a row
    -- of the kernel's that takes no index, or nothing at all; so is one to
    -- an actor closing at this commit (defect pass P6).
    WITH s AS (
        SELECT e, o FROM jsonb_array_elements(v_sends) WITH ORDINALITY AS x(e, o)
    ), r AS (
        SELECT e, o, 1 AS sub,
               CASE WHEN jsonb_typeof(e -> 'spawn') = 'object' THEN 'spawn'
                    WHEN e ->> 'to' = '@none' THEN 'event'
                    WHEN e ->> 'to' LIKE '@outside%' THEN 'outbox'
                    WHEN EXISTS (SELECT 1 FROM agent t WHERE t.id = e ->> 'to' AND t.status IN ('closed', 'closing'))
                         THEN CASE WHEN coalesce((e ->> 'bounce')::boolean, false) THEN 'bounce' ELSE 'dropped' END
                    ELSE 'message' END AS what
          FROM s
        UNION ALL
        SELECT e, o, 2, 'boot' FROM s WHERE jsonb_typeof(e -> 'spawn') = 'object'
    ), p AS (
        SELECT q.e, q.o, q.what, nextval('ledger_pos') AS pos FROM (SELECT * FROM r WHERE r.what <> 'dropped' ORDER BY r.o, r.sub) q
    )
    SELECT coalesce(jsonb_agg(jsonb_build_object('e', p.e, 'o', p.o, 'what', p.what, 'pos', p.pos,
                                                 'idx', CASE WHEN p.what = 'bounce' THEN NULL ELSE v_head + p.n END) ORDER BY p.pos), '[]'::jsonb)
      INTO v_rows
      FROM (SELECT p.*, row_number() OVER (PARTITION BY p.what = 'bounce' ORDER BY p.pos) AS n FROM p) p;
    v_head := v_head + (SELECT count(*) FROM jsonb_array_elements(v_rows) x WHERE x ->> 'what' <> 'bounce');

    -- the children, then their spawn events and the published facts, the
    -- messages (boots included), the outbox entries, the actor index
    -- (by name: placement is generated from session_id)
    INSERT INTO agent (id, session_id, parent_id, path, definition_urn, modules, status, state, epoch, lease_holder, lease_expires_at, last_turn_at, turn_count, failed_turns, max_lifetime_at, created_at, closed_at, idle_secs, granted, meter, subtree, caps, state_release, name, instance_key, ledger_head, projection, initial_projection, closed_pos, final_epoch, principal_kind, principal_participant, spawned_session_step, last_session_step)
    SELECT n.id, n.session_id, n.parent_id, n.path, n.definition_urn, n.modules, n.status, n.state, n.epoch, n.lease_holder, n.lease_expires_at, n.last_turn_at, n.turn_count, n.failed_turns, n.max_lifetime_at, n.created_at, n.closed_at, n.idle_secs, n.granted, n.meter, n.subtree, n.caps, n.state_release, n.name, n.instance_key, n.ledger_head, n.projection, n.initial_projection, n.closed_pos, n.final_epoch, n.principal_kind, n.principal_participant, v_sstep, 0 FROM jsonb_array_elements(v_rows) x,
           LATERAL _agent_row(jsonb_populate_record(NULL::agent, (x -> 'e' -> 'spawn' -> 'agent') || jsonb_build_object(
                                  'id', x -> 'e' ->> 'to', 'session_id', ag.session_id, 'parent_id', p_agent,
                                  'granted', _jsonb_array(x -> 'e' -> 'grant'))),
                              p_now, ag.path || '/' || (x -> 'e' ->> 'to')) n
     WHERE x ->> 'what' = 'spawn'
     ORDER BY (x ->> 'pos')::bigint;
    INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at)
    SELECT (x ->> 'pos')::bigint, ag.session_id, p_agent, p_epoch,
           CASE x ->> 'what' WHEN 'spawn' THEN 'spawn' ELSE x -> 'e' ->> 'type' END,
           CASE x ->> 'what'
               WHEN 'spawn' THEN (SELECT jsonb_build_object('child', c.id, 'definition', c.definition_urn, 'caps', c.caps, 'granted', c.granted)
                                    FROM agent c WHERE c.id = x -> 'e' ->> 'to')
               ELSE x -> 'e' -> 'body' END,
           p_now
      FROM jsonb_array_elements(v_rows) x
     WHERE x ->> 'what' IN ('spawn', 'event')
     ORDER BY (x ->> 'pos')::bigint;
    INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context, created_at, speaker)
    SELECT (x ->> 'pos')::bigint, x -> 'e' ->> 'id', ag.session_id, x -> 'e' ->> 'to', p_agent, x -> 'e' ->> 'type',
           x -> 'e' -> 'body', coalesce((x -> 'e' ->> 'at')::timestamptz, p_now), coalesce(x -> 'e' ->> 'trace', ''), p_now,
           x -> 'e' -> 'speaker'
      FROM jsonb_array_elements(v_rows) x
     WHERE x ->> 'what' IN ('message', 'boot')
     ORDER BY (x ->> 'pos')::bigint;
    -- the bounces: to the sender, from the closed addressee, due now
    -- (domain.BounceOf)
    INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context, created_at, speaker)
    SELECT (x ->> 'pos')::bigint, 'undeliverable:' || (x -> 'e' ->> 'id'), ag.session_id, p_agent, t.id, 'undeliverable',
           _undeliverable('closed', t, x -> 'e' ->> 'id', x -> 'e' ->> 'type', x -> 'e' -> 'body'),
           p_now, coalesce(x -> 'e' ->> 'trace', ''), p_now, x -> 'e' -> 'speaker'
      FROM jsonb_array_elements(v_rows) x
      JOIN agent t ON t.id = x -> 'e' ->> 'to'
     WHERE x ->> 'what' = 'bounce'
     ORDER BY (x ->> 'pos')::bigint;
    -- each row's prev_pos: the actor's previous row with an audience, the
    -- commit's own rows before it first, else the actor's out_pos (read
    -- from the row this commit holds for the committer, from the row for
    -- another actor's outbox, which no other commit of the session moves
    -- at the same time: commits of one session serialize on its row, locked
    -- above). The actor's out_pos moves in the same commit (below).
    WITH ins AS (
    INSERT INTO outbox_event (agent_id, session_id, epoch, idx, pos, kind, payload_ref, trace_context, created_at, pumped_at, for_whom, speaker, prev_pos)
    SELECT w.agent_id, ag.session_id,
           CASE WHEN w.agent_id = p_agent THEN p_epoch ELSE (SELECT r.epoch FROM agent r WHERE r.id = w.agent_id) END,
           0, (x ->> 'pos')::bigint, x -> 'e' ->> 'type', _blob_sha((x -> 'e' -> 'body')::text),
           coalesce(x -> 'e' ->> 'trace', ''), p_now, NULL, coalesce(x -> 'e' ->> 'for', ''), x -> 'e' -> 'speaker',
           coalesce(max(CASE WHEN coalesce(x -> 'e' ->> 'for', '') <> '@none' THEN (x ->> 'pos')::bigint END)
                        OVER (PARTITION BY w.agent_id ORDER BY (x ->> 'pos')::bigint ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),
                    CASE WHEN w.agent_id = p_agent THEN ag.out_pos ELSE (SELECT r.out_pos FROM agent r WHERE r.id = w.agent_id) END)
      FROM jsonb_array_elements(v_rows) x,
           LATERAL (SELECT CASE WHEN x -> 'e' ->> 'to' = '@outside' THEN p_agent ELSE substr(x -> 'e' ->> 'to', 10) END AS agent_id) w
     WHERE x ->> 'what' = 'outbox'
     ORDER BY (x ->> 'pos')::bigint
    RETURNING agent_id, pos, for_whom
    )
    -- another actor's last row with an audience (a row written for it,
    -- @outside:<actor>); the committer's goes on the head's update below
    UPDATE agent r SET out_pos = greatest(r.out_pos, m.p)
      FROM (SELECT i.agent_id, max(i.pos) AS p FROM ins i WHERE i.for_whom <> '@none' AND i.agent_id <> p_agent GROUP BY i.agent_id) m
     WHERE r.id = m.agent_id;
    INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
    SELECT p_agent, (x ->> 'idx')::bigint, (x ->> 'pos')::bigint,
           CASE x ->> 'what' WHEN 'spawn' THEN 'event' WHEN 'boot' THEN 'message' ELSE x ->> 'what' END, p_epoch, p_step
      FROM jsonb_array_elements(v_rows) x
     WHERE x ->> 'what' <> 'bounce';
    UPDATE agent x SET ledger_head = v_head,
           out_pos = greatest(x.out_pos, coalesce((SELECT max((y ->> 'pos')::bigint) FROM jsonb_array_elements(v_rows) y
                                                    WHERE y ->> 'what' = 'outbox' AND coalesce(y -> 'e' ->> 'for', '') <> '@none'
                                                      AND (y -> 'e' ->> 'to' = '@outside' OR substr(y -> 'e' ->> 'to', 10) = p_agent)), 0))
     WHERE x.id = p_agent;
    -- grants to an existing addressee join its set (a spawn's are its first)
    FOR v_e IN SELECT x FROM jsonb_array_elements(v_rows) x
                WHERE x ->> 'what' = 'message' AND jsonb_array_length(_jsonb_array(x -> 'e' -> 'grant')) > 0
                ORDER BY (x ->> 'pos')::bigint LOOP
        -- in the order sent, each once
        UPDATE agent t
           SET granted = t.granted || coalesce((SELECT jsonb_agg(to_jsonb(x.g) ORDER BY x.o)
                                                  FROM (SELECT g, min(o) AS o FROM jsonb_array_elements_text(v_e -> 'e' -> 'grant') WITH ORDINALITY AS y(g, o)
                                                         WHERE NOT t.granted ? g GROUP BY g) x), '[]'::jsonb)
         WHERE t.id = v_e -> 'e' ->> 'to';
    END LOOP;
    -- a terminate to a child (or, from the holder of @session or a root
    -- that ends its session, to anyone of the session) closes it and its
    -- subtree (§7.6, domain.MayTerminate), below, in the order sent: one
    -- to an actor already closing or closed was not stored (no row, no
    -- position), and its live descendants close all the same
    SELECT coalesce(array_agg(x ORDER BY (x ->> 'o')::bigint), '{}') INTO v_term
      FROM (SELECT x FROM jsonb_array_elements(v_rows) x WHERE x ->> 'what' = 'message'
            UNION ALL
            SELECT jsonb_build_object('e', s.e, 'o', s.o, 'what', 'dropped')
              FROM jsonb_array_elements(v_sends) WITH ORDINALITY AS s(e, o)
              JOIN agent d ON d.id = s.e ->> 'to' AND d.status IN ('closed', 'closing')
             WHERE jsonb_typeof(s.e -> 'spawn') IS DISTINCT FROM 'object') q(x)
      JOIN agent t ON t.id = x -> 'e' ->> 'to'
     WHERE x -> 'e' ->> 'type' = 'terminate' AND t.id <> p_agent
       AND (t.parent_id = p_agent
            OR (t.session_id = ag.session_id AND (ag.granted ? '@session' OR _ends_session(ag))));
    -- the work: each new child, each message due now (a terminated child
    -- hears of its close below)
    PERFORM _notify_work(x -> 'e' ->> 'to', ag.session_id, p_node, (x ->> 'pos')::bigint)
       FROM jsonb_array_elements(v_rows) x
      WHERE (x ->> 'what' = 'boot' OR (x ->> 'what' = 'message' AND coalesce((x -> 'e' ->> 'at')::timestamptz, p_now) <= p_now))
        AND NOT x = ANY (v_term)
      ORDER BY (x ->> 'pos')::bigint;
    PERFORM _notify_work(p_agent, ag.session_id, p_node, (x ->> 'pos')::bigint)
       FROM jsonb_array_elements(v_rows) x
      WHERE x ->> 'what' = 'bounce'
      ORDER BY (x ->> 'pos')::bigint;
    -- the terminates: the message was the agent's; the close is the kernel's
    -- (_terminate_by leaves an actor that is not live as it is, so a
    -- target not stored for keeps its status and gets no notice)
    FOREACH v_e IN ARRAY v_term LOOP
        v_ended := v_ended || _terminate_by(v_e -> 'e' ->> 'to', (v_e ->> 'pos')::bigint, p_now);
    END LOOP;
    -- a closing agent's spawns are born closing: the terminate closing it
    -- reaches them too (a turn the terminate overtook may still spawn)
    IF ag.status = 'closing' THEN
        FOR v_e IN SELECT to_jsonb(u.id) FROM unnest(v_spawned) WITH ORDINALITY AS u(id, o)
                     JOIN agent c ON c.id = u.id
                    WHERE c.status = 'initializing' ORDER BY u.o LOOP
            PERFORM _transition(v_e #>> '{}', 'closing', p_now, 'terminated');
            v_ended := v_ended || (v_e #>> '{}');
        END LOOP;
    END IF;
    IF p_labels IS NOT NULL AND jsonb_typeof(p_labels) = 'object' AND p_labels <> '{}'::jsonb THEN
        UPDATE session s SET labels = s.labels || p_labels WHERE s.id = ag.session_id;
    END IF;
    IF p_done THEN
        -- state_release: the release that last wrote the state (model.md §6)
        UPDATE agent x SET turn_count = x.turn_count + 1, failed_turns = 0, last_turn_at = p_now, final_epoch = p_epoch,
                           state_release = (SELECT s.release_version FROM session s WHERE s.id = x.session_id)
         WHERE x.id = p_agent;
    END IF;
    IF p_status IS NOT NULL AND p_status <> '' THEN
        SELECT x.status INTO v_dup FROM agent x WHERE x.id = p_agent;
        IF p_status <> v_dup THEN
            IF p_status = 'closing' AND EXISTS (SELECT 1 FROM jsonb_array_elements(_jsonb_array(p_sends)) e
                                                 WHERE e ->> 'to' = p_agent AND e ->> 'type' = 'terminate'
                                                   AND jsonb_typeof(e -> 'spawn') IS DISTINCT FROM 'object') THEN
                -- its own terminate, sent with this step, is the one its final
                -- turn reads: the kernel adds none (domain.TerminatesItself)
                UPDATE agent x SET status = 'closing' WHERE x.id = p_agent;
            ELSE
                -- a root's closing step is where it closes (domain.Agent.ClosedPos)
                v_closed := _transition(p_agent, p_status, p_now, 'terminated', v_step_pos, true);
            END IF;
            -- an actor's own close ends its live descendants in this commit,
            -- after its own transition, as a terminate does (the walk reads
            -- the children by agent_parent_idx, each locked under the
            -- session's row this commit holds)
            IF p_status = 'closing' THEN
                v_ended := v_ended || _terminate_subtree(p_agent, p_now, 'terminated');
            END IF;
        END IF;
    END IF;
    -- the step says what it closed, last among its notes (domain.NoteClosed)
    IF cardinality(v_ended) > 0 THEN
        UPDATE turn_step SET notes = notes || jsonb_build_array(jsonb_build_object('type', 'arbor.closed', 'body', to_jsonb(v_ended)))
         WHERE (agent_id, epoch, step) = (p_agent, p_epoch, p_step);
    END IF;
    -- Every blob the commit names, put now, once each, in sha order (K-88):
    -- the step's recorded entries, each outbox body, and the outcome of the
    -- session this commit closed (named by its sha in _maybe_close_session,
    -- p_defer). _blob_put holds FOR KEY SHARE on a blob to the end, and
    -- _remove_rows (an archive's) locks its candidates FOR UPDATE in sha
    -- order, so a transaction that held one blob and then wanted a lower one
    -- met it in the other. This is the commit's only place that puts a blob
    -- and the last that takes a lock on one; no row of the commit names a
    -- blob that is not put here, on the one exit that does not raise (a raise
    -- rolls everything back). Every sha the rows name goes through _blob_put,
    -- new or existing: the lock it takes is what an archive running since the
    -- rows were written waits on, and a blob it deleted is put again. The
    -- reads that need the bodies (the binder, the successor call, the
    -- session's outcome) run after it.
    FOR v_body IN
        SELECT d.body FROM (
            SELECT p_recorded AS body
            UNION
            -- the outbox rows' bodies, by the insert's own rule and expression
            SELECT (x -> 'e' -> 'body')::text
              FROM jsonb_array_elements(v_rows) x
             WHERE x ->> 'what' = 'outbox'
            UNION
            SELECT nullif(v_closed, '')) d
         WHERE d.body IS NOT NULL
         ORDER BY _blob_sha(d.body)
    LOOP
        PERFORM _blob_put(v_body);
    END LOOP;
    IF v_closed IS NOT NULL THEN
        -- this commit closed the session: what reads its outcome's blob
        PERFORM _session_successor_call(ag.session_id);
        PERFORM _keep_outcome(ag.session_id);
    END IF;
    -- the binder, over everything this commit wrote; then the bindings it
    -- makes (a StartNow one starts after it)
    PERFORM _deliver(ag.session_id, v_after, p_node);
    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_spawn_bindings) || _jsonb_array(p_subscribe)) LOOP
        PERFORM _insert_binding(v_e, ag.session_id, p_node, true);
    END LOOP;
    -- the commit's end: its last position (it drew one for its step at least)
    INSERT INTO write_end (session_id, pos) VALUES (ag.session_id, currval('ledger_pos'));
END;
$$;

-- load_steps is the journal of one turn, in step order.
CREATE OR REPLACE FUNCTION load_steps(p_agent text, p_epoch bigint)
RETURNS SETOF turn_step_read LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = p_agent) THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_agent;
    END IF;
    RETURN QUERY
        SELECT t.* FROM turn_step_read t WHERE t.agent_id = p_agent AND t.epoch = p_epoch ORDER BY t.step;
END;
$$;

-- ---------------------------------------------------------------------------
-- teardown
-- ---------------------------------------------------------------------------

-- terminate_subtree marks the subtree closing top-down, one terminate message
-- per live agent. Idempotent; returns how many agents changed.
CREATE OR REPLACE FUNCTION terminate_subtree(p_root text, p_now timestamptz)
RETURNS integer LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_after bigint := _ledger_pos();
    v_n     integer;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = p_root) THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_root;
    END IF;
    -- the session row first: its positions commit in order
    PERFORM 1 FROM session x WHERE x.id = (SELECT a.session_id FROM agent a WHERE a.id = p_root) FOR NO KEY UPDATE;
    v_after := _ledger_pos();
    v_n := cardinality(_terminate_subtree(p_root, p_now, 'terminated'));
    PERFORM _deliver((SELECT x.session_id FROM agent x WHERE x.id = p_root), v_after, NULL);
    IF v_n > 0 THEN
        PERFORM _end_write((SELECT x.session_id FROM agent x WHERE x.id = p_root));
    END IF;
    RETURN v_n;
END;
$$;

-- terminate_session moves the session to closing and terminates every root's
-- subtree; the session closes when its last agent does (or right away when
-- none is alive).
CREATE OR REPLACE FUNCTION terminate_session(p_session text, p_now timestamptz)
RETURNS integer LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_status text;
    v_id     text;
    v_n      integer := 0;
    v_after  bigint := _ledger_pos();
BEGIN
    SELECT s.status INTO v_status FROM session s WHERE s.id = p_session FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    v_after := _ledger_pos();
    IF v_status = 'running' THEN
        UPDATE session s SET status = 'closing' WHERE s.id = p_session;
    END IF;
    FOR v_id IN
        SELECT x.id FROM agent x WHERE x.session_id = p_session AND x.parent_id IS NULL
         ORDER BY x.created_at, x.id
    LOOP
        v_n := v_n + cardinality(_terminate_subtree(v_id, p_now, 'closed_by_client'));
    END LOOP;
    PERFORM _maybe_close_session(p_session, p_now);
    PERFORM _deliver(p_session, v_after, NULL);
    PERFORM _end_write_since(p_session, v_after);
    RETURN v_n;
END;
$$;

-- delete_session removes a closed session and every row it owns, set-based,
-- in one transaction (docs/2026-10-04-design-catalog.md 5e): what a fork recorded of
-- its rows' origin positions, the actors' own ledgers, steps and outbox
-- entries, the inbox messages, the kernel facts, the bindings, the actors and
-- the session (its participants are its row's). Nothing of another session:
-- a fork's rows, and its forked_from naming this one, stay as they are. A
-- session that is not closed is refused (conflict.session_open); none at all
-- is false, so a second call is a no-op.
CREATE OR REPLACE FUNCTION delete_session(p_session text)
RETURNS boolean LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_status text;
    v_s      session;
BEGIN
    SELECT s.status INTO v_status FROM session s WHERE s.id = p_session FOR UPDATE;
    IF NOT FOUND THEN
        RETURN false;
    END IF;
    IF v_status NOT IN ('closed', 'archived') THEN
        RAISE EXCEPTION 'conflict.session_open: session "%" is %, not closed: terminate it first, then delete it once it has closed', p_session, v_status;
    END IF;
    PERFORM _remove_rows(p_session);
    DELETE FROM session s WHERE s.id = p_session RETURNING * INTO v_s;
    PERFORM _owe_lifecycle(v_s, 'session_deleted', NULL);
    -- the purge-only call: one row, module '' (every module that implements
    -- the face hears it, whatever the app uses), never superseded
    INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name)
    VALUES (v_s.id, v_s.app, v_s.partition, v_s.revision, '', 'session_purged');
    RETURN true;
END;
$$;

-- archive_session is CoordinationStore.ArchiveSession (docs/2026-10-04-design-archive.md
-- §3 step 5): the session must be closed (conflict.session_open) and its
-- ledger head still p_head, where its archive was read (conflict.archive_stale:
-- a late write moved it); every row it owns but its own goes (_remove_rows)
-- and its row becomes archived with p_record. An archived session with the
-- same ref is a no-op; with another, conflict.session_archived.
CREATE OR REPLACE FUNCTION archive_session(p_session text, p_record jsonb, p_head bigint, p_at timestamptz)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_s    session;
    v_head bigint;
BEGIN
    SELECT * INTO v_s FROM session s WHERE s.id = p_session FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_session;
    END IF;
    IF v_s.status = 'archived' THEN
        IF v_s.archive ->> 'ref' = p_record ->> 'ref' THEN
            RETURN;
        END IF;
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_session;
    END IF;
    IF v_s.status <> 'closed' THEN
        RAISE EXCEPTION 'conflict.session_open: session "%" is %, not closed: terminate it first, then archive it once it has closed', p_session, v_s.status;
    END IF;
    v_head := session_head(p_session);
    IF v_head <> p_head THEN
        RAISE EXCEPTION 'conflict.archive_stale: session "%" moved since its archive was read (read at %, now at %): read it again', p_session, p_head, v_head;
    END IF;
    PERFORM _remove_rows(p_session);
    UPDATE session s SET status = 'archived', archive = p_record, archived_at = p_at WHERE s.id = p_session;
    -- the modules' rows for it go too: each owes its session_deleted
    PERFORM _owe_lifecycle(v_s, 'session_deleted', NULL);
END;
$$;

-- _remove_rows removes every row session p_session owns but its own, set-based:
-- what a fork recorded of its rows' origin positions, the actors' own
-- ledgers, steps and outbox entries, the inbox messages, the kernel facts,
-- the bindings and the actors.
CREATE OR REPLACE FUNCTION _remove_rows(p_session text)
RETURNS void LANGUAGE plpgsql
-- K-23: its kept plan was red on the held connection alone (the survey, youngPlanRed), and its
-- call path is not a turn's, so a plan made for the call's values costs no commit.
SET plan_cache_mode = force_custom_plan
SET enable_seqscan = off
AS $$
DECLARE
    v_refs text[];
BEGIN
    -- the blobs the departing steps and outbox rows name (the garbage rule
    -- below is bounded to them)
    SELECT coalesce(array_agg(DISTINCT r.ref), '{}') INTO v_refs FROM (
        SELECT ts.entries_ref AS ref FROM turn_step ts JOIN agent a ON a.id = ts.agent_id
         WHERE a.session_id = p_session AND ts.entries_ref IS NOT NULL
        UNION ALL SELECT ob.payload_ref FROM outbox_event ob JOIN agent a ON a.id = ob.agent_id
         WHERE a.session_id = p_session AND ob.payload_ref IS NOT NULL) r;
    DELETE FROM ledger_origin o WHERE o.pos IN (
        SELECT m.seq FROM message m WHERE m.session_id = p_session
        UNION ALL SELECT m.processed_pos FROM message m WHERE m.session_id = p_session AND m.processed_pos > 0
        UNION ALL SELECT e.pos FROM ledger_event e WHERE e.session_id = p_session
        UNION ALL SELECT ob.pos FROM outbox_event ob JOIN agent a ON a.id = ob.agent_id WHERE a.session_id = p_session
        UNION ALL SELECT ts.pos FROM turn_step ts JOIN agent a ON a.id = ts.agent_id WHERE a.session_id = p_session);
    DELETE FROM actor_ledger l USING agent a WHERE a.id = l.agent_id AND a.session_id = p_session;
    DELETE FROM turn_step ts USING agent a WHERE a.id = ts.agent_id AND a.session_id = p_session;
    DELETE FROM agent_open_turn o USING agent a WHERE a.id = o.agent_id AND a.session_id = p_session;
    DELETE FROM outbox_event ob USING agent a WHERE a.id = ob.agent_id AND a.session_id = p_session;
    DELETE FROM message m WHERE m.session_id = p_session;
    DELETE FROM ledger_event e WHERE e.session_id = p_session;
    DELETE FROM binding b WHERE b.session_id = p_session;
    DELETE FROM agent a WHERE a.session_id = p_session;
    DELETE FROM write_end w WHERE w.session_id = p_session;
    -- every one of them no remaining row names goes (a fork's, or another
    -- session's with the same bytes, keeps it). The candidates are locked
    -- first, in sha order (two removals never deadlock on them): a commit
    -- that named one (_blob_put's FOR KEY SHARE) has committed by the time
    -- the next statement looks, and is seen; one that comes later waits,
    -- finds the blob gone, and stores it again.
    IF cardinality(v_refs) > 0 THEN
        PERFORM 1 FROM ledger_blob b WHERE b.sha = ANY (v_refs) ORDER BY b.sha FOR UPDATE;
        DELETE FROM ledger_blob b
         WHERE b.sha = ANY (v_refs)
           AND NOT EXISTS (SELECT 1 FROM turn_step t WHERE t.entries_ref = b.sha)
           AND NOT EXISTS (SELECT 1 FROM outbox_event o WHERE o.payload_ref = b.sha);
    END IF;
END;
$$;

-- kill_subtree is the hard path: no final turn. Every live agent in the
-- subtree is closed at once with a bumped epoch (fencing any in-flight turn)
-- and an evict notice.
CREATE OR REPLACE FUNCTION kill_subtree(p_root text, p_now timestamptz)
RETURNS integer LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id    text;
    v_epoch bigint;
    v_n     integer := 0;
    v_after bigint := _ledger_pos();
BEGIN
    IF NOT EXISTS (SELECT 1 FROM agent x WHERE x.id = p_root) THEN
        RAISE EXCEPTION 'not_found.agent: agent "%" not found', p_root;
    END IF;
    -- the session row first, as a commit takes it (append_events says why):
    -- a kill writes entries (the closed children's child_event, the outcome)
    PERFORM 1 FROM session x WHERE x.id = (SELECT a.session_id FROM agent a WHERE a.id = p_root) FOR NO KEY UPDATE;
    v_after := _ledger_pos();
    FOR v_id IN SELECT * FROM _subtree(p_root) LOOP
        UPDATE agent x SET epoch = x.epoch + 1
         WHERE x.id = v_id AND x.status <> 'closed'
        RETURNING x.epoch INTO v_epoch;
        IF FOUND THEN
            PERFORM _transition(v_id, 'closed', p_now);
            PERFORM _notify_evict(v_id, v_epoch);
            v_n := v_n + 1;
        END IF;
    END LOOP;
    PERFORM _deliver((SELECT x.session_id FROM agent x WHERE x.id = p_root), v_after, NULL);
    IF v_n > 0 THEN
        PERFORM _end_write((SELECT x.session_id FROM agent x WHERE x.id = p_root));
    END IF;
    RETURN v_n;
END;
$$;

-- sweep terminates the subtree of every live agent past max_lifetime_at.
CREATE OR REPLACE FUNCTION sweep(p_now timestamptz)
RETURNS integer LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id     text;
    v_reason text;
    v_n     integer := 0;
    v_after bigint := _ledger_pos();
    v_ses   text[] := '{}';
BEGIN
    -- the rows of every session it may write in first, in id order (two
    -- sweeps take them alike): their positions commit in order
    -- (two reads of the live actors, those past their lifetime, by
    -- agent_live_lifetime_idx, and those idle past their limit, which
    -- nothing indexes: written as one test with an OR the planner read every
    -- live actor for both, docs/read-write.md 4.6)
    PERFORM 1 FROM session s
     WHERE s.id IN (SELECT x.session_id FROM agent x
                     WHERE x.status IN ('initializing', 'running', 'parked')
                       AND x.max_lifetime_at <= p_now
                    UNION
                    SELECT x.session_id FROM agent x
                     WHERE x.status IN ('initializing', 'running', 'parked')
                       AND x.idle_secs > 0 AND coalesce(x.last_turn_at, x.created_at) + make_interval(secs => x.idle_secs) <= p_now)
     ORDER BY s.id
       FOR NO KEY UPDATE;
    v_after := _ledger_pos();
    -- one walk, oldest first (as every store): past its lifetime, else
    -- idle for lifetime.idle, counted from the last turn or creation; an
    -- actor an earlier subtree closed is passed over
    FOR v_id, v_reason IN
        SELECT x.id, CASE WHEN x.max_lifetime_at <= p_now THEN 'max_lifetime' ELSE 'idle' END
          FROM (SELECT y.id, y.created_at, y.max_lifetime_at FROM agent y
                 WHERE y.status IN ('initializing', 'running', 'parked')
                   AND y.max_lifetime_at <= p_now
                UNION ALL
                SELECT y.id, y.created_at, y.max_lifetime_at FROM agent y
                 WHERE y.status IN ('initializing', 'running', 'parked')
                   AND y.max_lifetime_at > p_now
                   AND y.idle_secs > 0 AND coalesce(y.last_turn_at, y.created_at) + make_interval(secs => y.idle_secs) <= p_now) x
         ORDER BY x.created_at, x.id
    LOOP
        IF (SELECT x.status FROM agent x WHERE x.id = v_id) IN ('initializing', 'running', 'parked') THEN
            -- held already, unless it became due after the rows were taken
            PERFORM 1 FROM session s WHERE s.id = (SELECT x.session_id FROM agent x WHERE x.id = v_id) FOR NO KEY UPDATE;
            v_n := v_n + cardinality(_terminate_subtree(v_id, p_now, v_reason));
            v_ses := v_ses || (SELECT x.session_id FROM agent x WHERE x.id = v_id);
        END IF;
    END LOOP;
    PERFORM _deliver(x, v_after, NULL) FROM (SELECT DISTINCT unnest(v_ses) AS x ORDER BY 1) d;
    -- each session's write ends at its last row: a sweep writes messages
    -- alone (terminates and their deliveries), every one of them past
    -- v_after, read once the rows were taken (a session whose row the walk
    -- takes later may hold another write's rows past v_after, committed
    -- before it was taken, but the sweep's own rows there come after them)
    PERFORM _end_write_since(x, v_after) FROM (SELECT DISTINCT unnest(v_ses) AS x) d;
    RETURN v_n;
END;
$$;

-- ---------------------------------------------------------------------------
-- operator views (read-only; these may use now() since they enforce nothing)
-- ---------------------------------------------------------------------------

CREATE OR REPLACE VIEW v_session_forest AS
    WITH RECURSIVE t AS (
        SELECT a.id, a.session_id, a.parent_id, a.definition_urn, a.status, a.epoch,
               a.lease_holder, 0 AS depth, ARRAY[a.id] AS path
          FROM agent a WHERE a.parent_id IS NULL
        UNION ALL
        SELECT c.id, c.session_id, c.parent_id, c.definition_urn, c.status, c.epoch,
               c.lease_holder, t.depth + 1, t.path || c.id
          FROM agent c JOIN t ON c.parent_id = t.id
    )
    SELECT s.id AS session_id, s.app, s.release_version, s.status AS session_status,
           t.id AS agent_id, t.parent_id, t.depth, t.path, t.definition_urn,
           t.status AS agent_status, t.epoch, t.lease_holder
      FROM session s JOIN t ON t.session_id = s.id
     ORDER BY s.id, t.path;

CREATE OR REPLACE VIEW v_due_work AS
    SELECT a.id AS agent_id, a.session_id, a.status, a.lease_holder, a.lease_expires_at,
           count(*) AS due_count, min(m.seq) AS oldest_seq, min(m.deliver_at) AS oldest_deliver_at,
           (a.lease_holder IS NULL OR a.lease_expires_at <= now()) AS claimable
      FROM agent a JOIN message m ON m.to_agent = a.id
     WHERE m.processed_at IS NULL AND m.deliver_at <= now() AND a.status <> 'closed'
     GROUP BY a.id
     ORDER BY min(m.seq);

CREATE OR REPLACE VIEW v_residency AS
    SELECT a.id AS agent_id, a.session_id, a.status, a.epoch, a.lease_holder, a.lease_expires_at,
           CASE WHEN a.lease_holder IS NOT NULL AND a.lease_expires_at > now() THEN 'resident'
                ELSE 'hibernated' END AS residency,
           a.turn_count, a.failed_turns, a.last_turn_at
      FROM agent a
     WHERE a.status <> 'closed';

-- v_conversation_flow is the session ledger in position order: one row per
-- message arrival (at seq), per consumption or withdrawal (at processed_pos)
-- and per outbox event (at pos).
CREATE OR REPLACE VIEW v_conversation_flow AS
    SELECT m.seq AS pos, m.session_id, 'message'::text AS entry, m.kind,
           m.from_agent, f.definition_urn AS from_definition,
           m.to_agent, t.definition_urn AS to_definition,
           m.seq, m.deliver_at, m.created_at AS at, m.processed_epoch AS epoch, m.trace_context
      FROM message m
      JOIN agent t ON t.id = m.to_agent
      LEFT JOIN agent f ON f.id = m.from_agent
    UNION ALL
    SELECT m.processed_pos, m.session_id, CASE WHEN m.withdrawn THEN 'withdrawn' ELSE 'processed' END::text, m.kind,
           m.from_agent, f.definition_urn,
           m.to_agent, t.definition_urn,
           m.seq, m.deliver_at, m.processed_at, m.processed_epoch, m.trace_context
      FROM message m
      JOIN agent t ON t.id = m.to_agent
      LEFT JOIN agent f ON f.id = m.from_agent
     WHERE m.processed_pos > 0
    UNION ALL
    SELECT e.pos, a.session_id, 'outbox'::text, e.kind,
           e.agent_id, a.definition_urn,
           NULL::text, NULL::text,
           NULL::bigint, NULL::timestamptz, e.created_at, e.epoch, e.trace_context
      FROM outbox_event e
      JOIN agent a ON a.id = e.agent_id
    UNION ALL
    SELECT ev.pos, ev.session_id, 'event'::text, ev.kind,
           ev.agent_id, a.definition_urn,
           NULL::text, NULL::text,
           NULL::bigint, NULL::timestamptz, ev.created_at, ev.epoch, ''::text
      FROM ledger_event ev
      LEFT JOIN agent a ON a.id = ev.agent_id
     ORDER BY pos;

-- ledger_since_rows, ledger_since_steps and actor_ledger_page are the ledger
-- reads LedgerSince and ActorLedger sent from Go as plain statements, which
-- the setting below did not reach: on a plan kept through an outage of
-- distinct bodies they scanned ledger_blob (and, in LedgerSince's, outbox_event)
-- once a row (372 to 421 ms for 500 rows at about 25,000 blobs; docs/tasks.md
-- K-25, docs/read-write.md §4.6). LedgerSince calls the first two in one
-- repeatable-read transaction, so its rows and steps are one moment, and
-- merges them by position in Go. A limit of 0 or less is every row; the actor
-- ledger's bound reads from p_from forward (idx >= p_from) or, backward, up to
-- it (idx <= p_from; 0 or less is the head). Three statements, one for each
-- shape: a bound written (p_from <= 0 OR idx <= p_from), or as a CASE on the
-- argument, is an index condition in a plan made for a value and a filter or
-- a wide range in the kept and the generic one, and the backward read from
-- the head with no bound at all is the cheapest plan on a first call with
-- no statistics (measured, docs/read-write.md §4.6).
CREATE OR REPLACE FUNCTION ledger_since_rows(p_session text, p_after bigint, p_limit integer)
RETURNS TABLE (pos bigint, entry text, kind text, from_agent text, to_agent text, seq bigint, payload jsonb, at timestamptz,
               epoch bigint, trace_context text, origin_pos bigint, fork_end boolean, speaker jsonb, deliver_at timestamptz,
               created_at timestamptz, for_whom text, uncarried boolean)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
#variable_conflict use_column
BEGIN
    -- each source's first p_limit rows past the head, read in position order
    -- by an index that begins with the session (message_session_idx,
    -- message_session_processed_idx, outbox_session_pos_idx,
    -- ledger_event_session_idx), then merged and cut: a page costs about four
    -- times its limit, whatever the session's length or width (docs/bugs.md
    -- K-83; the union view read every row past the head and sorted them).
    -- Positions are one sequence, so no two rows tie.
    RETURN QUERY
		SELECT v.pos, v.entry, v.kind, v.from_agent, v.to_agent, v.seq,
		       CASE WHEN v.entry = 'outbox' THEN ob.payload ELSE v.payload END, v.at, v.epoch, v.trace_context,
		       coalesce((SELECT lo.origin_pos FROM ledger_origin lo WHERE lo.pos = v.pos), 0),
		       coalesce((SELECT true FROM write_end we WHERE we.session_id = p_session AND we.pos = v.pos), false),
		       v.speaker, v.deliver_at, v.created_at, v.for_whom, v.uncarried
		  FROM (
		       (SELECT m.seq AS pos, 'message'::text AS entry, m.kind, coalesce(m.from_agent, '') AS from_agent, m.to_agent, m.seq,
		               coalesce(m.payload, '{}'::jsonb) AS payload, m.created_at AS at, coalesce(m.processed_epoch, 0) AS epoch, m.trace_context,
		               m.speaker, m.deliver_at, m.created_at, ''::text AS for_whom, false AS uncarried
		          FROM message m WHERE m.session_id = p_session AND m.seq > p_after
		         ORDER BY m.seq LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
		       UNION ALL
		       (SELECT m.processed_pos, CASE WHEN m.withdrawn THEN 'withdrawn' ELSE 'processed' END::text, m.kind, coalesce(m.from_agent, ''), m.to_agent, m.seq,
		               coalesce(m.payload, '{}'::jsonb), m.processed_at, coalesce(m.processed_epoch, 0), m.trace_context,
		               NULL::jsonb, NULL::timestamptz, m.created_at, ''::text, false
		          FROM message m WHERE m.session_id = p_session AND m.processed_pos > p_after AND m.processed_pos > 0
		         ORDER BY m.processed_pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
		       UNION ALL
		       (SELECT e.pos, 'outbox'::text, e.kind, e.agent_id, ''::text, 0::bigint,
		               NULL::jsonb, e.created_at, e.epoch, e.trace_context,
		               e.speaker, NULL::timestamptz, NULL::timestamptz, e.for_whom, e.uncarried
		          FROM outbox_event e WHERE e.session_id = p_session AND e.pos > p_after
		         ORDER BY e.pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
		       UNION ALL
		       (SELECT ev.pos, 'event'::text, ev.kind, ev.agent_id, ''::text, 0::bigint,
		               coalesce(ev.payload, '{}'::jsonb), ev.created_at, ev.epoch, ''::text,
		               NULL::jsonb, NULL::timestamptz, NULL::timestamptz, ''::text, false
		          FROM ledger_event ev WHERE ev.session_id = p_session AND ev.pos > p_after
		         ORDER BY ev.pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
		       ORDER BY 1 LIMIT CASE WHEN p_limit > 0 THEN p_limit END
		  ) v
		  -- an outbox row's payload, as every read sees it (outbox_read: the
		  -- blob joined, a fork's copy re-keyed), for the page's rows alone
		  -- (each row's origin and fork end above: a scalar probe of each one's
		  -- key a row; a join, or an EXISTS, which the planner may hash, read
		  -- the session's every write end, K-83)
		  LEFT JOIN LATERAL (SELECT r.payload FROM outbox_read r WHERE v.entry = 'outbox' AND r.pos = v.pos OFFSET 0) ob ON true
		 ORDER BY v.pos;
END;
$$;

CREATE OR REPLACE FUNCTION ledger_since_steps(p_session text, p_after bigint, p_limit integer)
RETURNS TABLE (agent_id text, epoch bigint, step integer, entries text, processed bigint[], final boolean, committed_at timestamptz,
               meter jsonb, pos bigint, notes jsonb, session_step bigint, projection jsonb, origin_pos bigint, fork_end boolean)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
-- no bitmap scan: the page is read from turn_step_session_pos_idx (session_id,
-- pos), in position order and to the limit, and the planner is kept off the
-- other index that begins with the session, turn_step_session_step_idx
-- (session_id, session_step), and off a bitmap scan of either followed by a
-- sort of the session whole. Left to its costs the first call took one: a
-- bitmap scan of turn_step_session_pos_idx, sorted, with no statistics, and of
-- turn_step_session_step_idx, sorted, after ANALYZE (the plans, with and
-- without this SET: TestTheStepPageStaysOnThePositionIndexWithAndWithoutStatistics).
-- K-71's EXECUTE of a constant text does not cure it: that plans a statement for
-- its values on each call, and this was the first call's own custom plan.
SET enable_bitmapscan = off
AS $$
#variable_conflict use_column
BEGIN
    -- the session's first p_limit steps past the head, by
    -- turn_step_session_pos_idx, then each read as every read sees it
    -- (turn_step_read) by its key (docs/bugs.md K-83)
    RETURN QUERY
		SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.meter, t.pos, t.notes, t.session_step, t.projection,
		       CASE WHEN t.pos > 0 THEN coalesce((SELECT lo.origin_pos FROM ledger_origin lo WHERE lo.pos = t.pos), 0) ELSE 0 END,
		       coalesce((SELECT true FROM write_end we WHERE we.session_id = p_session AND we.pos = t.pos), false)
		  FROM (SELECT x.agent_id, x.epoch, x.step FROM turn_step x WHERE x.session_id = p_session AND x.pos > p_after
		         ORDER BY x.pos LIMIT CASE WHEN p_limit > 0 THEN p_limit END) k
		  CROSS JOIN LATERAL (SELECT r.* FROM turn_step_read r WHERE r.agent_id = k.agent_id AND r.epoch = k.epoch AND r.step = k.step OFFSET 0) t
		 ORDER BY t.pos;
END;
$$;

CREATE OR REPLACE FUNCTION actor_ledger_page(p_agent text, p_session text, p_from bigint, p_limit integer, p_backward boolean)
RETURNS TABLE (idx bigint, entry text, pos bigint, epoch bigint, step integer, kind text, body text, from_agent text, to_agent text,
               seq bigint, at timestamptz, processed bigint[], meter jsonb, final boolean, notes jsonb, session_step bigint)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
-- no bitmap scan, as the pump's (K-26, K-27): the page is read first, from the
-- actor's own rows by its key, and with no statistics, or statistics that
-- predate the actor, the planner took a Bitmap Heap Scan of all of them to sort
-- (K-76); the index read backward or forward stops at the page
SET enable_bitmapscan = off
AS $$
#variable_conflict use_column
BEGIN
    IF p_backward AND p_from > 0 THEN
        RETURN QUERY
        WITH l AS MATERIALIZED (
            SELECT a.agent_id, a.idx, a.pos, a.entry, a.epoch, a.step FROM actor_ledger a
             WHERE a.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent g WHERE g.id = p_agent AND g.session_id = p_session)
               AND a.idx <= p_from
             ORDER BY a.idx DESC
             LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN LATERAL (SELECT x.kind, x.payload, x.agent_id, x.created_at FROM outbox_read x WHERE l.entry = 'outbox' AND x.pos = l.pos OFFSET 0) o ON true
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        ORDER BY l.idx DESC;
    ELSIF p_backward THEN
        RETURN QUERY
        WITH l AS MATERIALIZED (
            SELECT a.agent_id, a.idx, a.pos, a.entry, a.epoch, a.step FROM actor_ledger a
             WHERE a.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent g WHERE g.id = p_agent AND g.session_id = p_session)
             ORDER BY a.idx DESC
             LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN LATERAL (SELECT x.kind, x.payload, x.agent_id, x.created_at FROM outbox_read x WHERE l.entry = 'outbox' AND x.pos = l.pos OFFSET 0) o ON true
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        ORDER BY l.idx DESC;
    ELSE
        RETURN QUERY
        WITH l AS MATERIALIZED (
            SELECT a.agent_id, a.idx, a.pos, a.entry, a.epoch, a.step FROM actor_ledger a
             WHERE a.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent g WHERE g.id = p_agent AND g.session_id = p_session)
               AND a.idx >= p_from
             ORDER BY a.idx
             LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN LATERAL (SELECT x.kind, x.payload, x.agent_id, x.created_at FROM outbox_read x WHERE l.entry = 'outbox' AND x.pos = l.pos OFFSET 0) o ON true
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        ORDER BY l.idx;
    END IF;
END;
$$;

-- session_steps is the session snapshot's read of a session's steps, by
-- position: those committed after p_since (NULL: any time), at most p_limit
-- (0 or less: every one), the newest p_limit when there are more, still in
-- position order. It was a statement sent from Go, the fourth reader
-- K-25's red test found on a plan kept through an outage (ledger_blob by a
-- sequential scan a row: 103,698 rows read for 63 returned). SessionSnapshot
-- calls it inside its own repeatable-read transaction, so it reads the
-- snapshot the rest of the read does.
CREATE OR REPLACE FUNCTION session_steps(p_session text, p_since timestamptz, p_limit integer)
RETURNS SETOF turn_step_read LANGUAGE plpgsql STABLE
-- K-23: its kept plan was red on the held connection alone (the survey, youngPlanRed), and its
-- call path is not a turn's, so a plan made for the call's values costs no commit.
SET plan_cache_mode = force_custom_plan
SET enable_seqscan = off
AS $$
BEGIN
    -- the chosen steps are read as turn_step_read reads them (the view's
    -- columns, its re-key of a fork's entries), with the session pinned to
    -- p_session: joined to the view, the session was not, and a young plan
    -- hashed every session row (404 of 404, the survey's analyzed young
    -- plans) for the one all the steps are of
    -- the newest p_limit steps are chosen by their keys first, ordered by
    -- "pos + 0" so the planner cannot walk turn_step_pos_idx backward from the
    -- end of the table looking for this session's rows (it read 2,102 rows of
    -- turn_step for a session of 6 in the plan test); the step's blob is read
    -- for the chosen ones alone, and they are returned in position order
    IF p_since IS NULL THEN
        RETURN QUERY
        WITH k AS MATERIALIZED (
            SELECT t.agent_id, t.epoch, t.step
              FROM turn_step t JOIN agent a ON a.id = t.agent_id
             WHERE a.session_id = p_session
             ORDER BY t.pos + 0 DESC
             LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        SELECT t.agent_id, t.epoch, t.step,
               CASE WHEN t.pos <= s.fork_end THEN (CASE WHEN s.fork_rekey_one_pass THEN _fork_rekey(b.body, s.fork_ids) ELSE _fork_rekey_seq(b.body, s.fork_ids) END) ELSE b.body END,
               t.processed, t.final, t.committed_at, t.pos, t.meter, t.notes, t.session_step, t.projection
          FROM k JOIN turn_step t ON t.agent_id = k.agent_id AND t.epoch = k.epoch AND t.step = k.step
          LEFT JOIN LATERAL (SELECT lb.body FROM ledger_blob lb WHERE lb.sha = t.entries_ref LIMIT 1) b ON true
          LEFT JOIN session s ON s.id = p_session
         ORDER BY t.pos;
    ELSE
        RETURN QUERY
        WITH k AS MATERIALIZED (
            SELECT t.agent_id, t.epoch, t.step
              FROM turn_step t JOIN agent a ON a.id = t.agent_id
             WHERE a.session_id = p_session AND t.committed_at > p_since
             ORDER BY t.pos + 0 DESC
             LIMIT CASE WHEN p_limit > 0 THEN p_limit END)
        SELECT t.agent_id, t.epoch, t.step,
               CASE WHEN t.pos <= s.fork_end THEN (CASE WHEN s.fork_rekey_one_pass THEN _fork_rekey(b.body, s.fork_ids) ELSE _fork_rekey_seq(b.body, s.fork_ids) END) ELSE b.body END,
               t.processed, t.final, t.committed_at, t.pos, t.meter, t.notes, t.session_step, t.projection
          FROM k JOIN turn_step t ON t.agent_id = k.agent_id AND t.epoch = k.epoch AND t.step = k.step
          LEFT JOIN LATERAL (SELECT lb.body FROM ledger_blob lb WHERE lb.sha = t.entries_ref LIMIT 1) b ON true
          LEFT JOIN session s ON s.id = p_session
         ORDER BY t.pos;
    END IF;
END;
$$;

-- v_bindings is the board of bindings: who watches what, for whom, and how
-- far each has delivered.
CREATE OR REPLACE VIEW v_bindings AS
    SELECT b.session_id, b.id AS binding_id, b.made, b.source_kind, b.source_actor, b.source_definition, b.descendants,
           b.types, b.target_actor, b.target_stream, b.position, b.start_pos, b.created_pos, b.source_roles
      FROM binding b
     ORDER BY b.session_id, b.id;

-- ---------------------------------------------------------------------------
-- fork and replay (model.md §20; development and evaluation only)
-- ---------------------------------------------------------------------------

-- fork_session copies session p_from's ledger up to p_at (inclusive) into a
-- new session p_new, as domain.PlanFork (read its comment for the rule).
-- p_at must end a write of the origin (write_end), else req.invalid.params
-- with the nearest write ends before and after it in the DETAIL
-- ({"before": n, "after": n}, 0 for none): a write is copied whole or not
-- at all. The fork is running, or closed when every actor it copies is
-- closed as of p_at (domain.ForkBornClosed); a fork event is written on the
-- origin. Every id is the caller's: p_agents maps origin agent id -> fork
-- agent id (every copied agent), p_bindings origin binding id -> fork
-- binding id (every copied binding, domain.ForkBindingCopied, but a root's
-- stream binding and a child's spawn binding, whose ids follow from the
-- agents'), p_states optionally origin agent id -> starting state; p_params
-- NULL keeps the origin's; p_by replaces every subject grant; p_kind
-- 'replay' forks as a replay (a fork of a replay is one whatever p_kind says);
-- p_caps are session caps added after the origin's (an until's stop).
-- p_state_hashes maps a state document's hash to the hash of the document
-- re-keyed to the fork's ids (domain.ForkCmd.StateHashes): the arbor.state
-- notes of the copied steps are renamed by it.
-- Nothing is delivered: a copied delivery names the fork's binding and entry.
CREATE OR REPLACE FUNCTION fork_session(p_from text, p_at bigint, p_new text, p_agents jsonb, p_bindings jsonb,
                                        p_states jsonb, p_params jsonb, p_by text, p_now timestamptz,
                                        p_definition jsonb, p_kind text, p_as_of timestamptz, p_caps jsonb,
                                        p_state_hashes jsonb)
RETURNS SETOF session LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_origin  session;
    v_ids     jsonb;
    v_missing text;
    v_forked  bigint;
    v_event   bigint;
    v_mark    bigint;
    v_old     bigint;
    v_held    boolean;
    v_a       agent;
    v_final   boolean;
    v_term    boolean;
    v_parked  boolean;
    v_epoch   bigint;
    v_fepoch  bigint;
    v_turns   integer;
    v_spent   jsonb;
    v_subtree jsonb;
    v_status  text;
    v_closed  text[] := '{}';
    v_bids    jsonb;
    v_idpat   text;
    v_bpat    text;
    v_rekey   jsonb;
    v_through bigint;
BEGIN
    -- the origin's row first: the fork event takes a position in it
    SELECT * INTO v_origin FROM session WHERE id = p_from FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found.session: session "%" not found', p_from;
    END IF;
    IF v_origin.status = 'archived' THEN
        RAISE EXCEPTION 'conflict.session_archived: session "%" is archived: it takes no more writes', p_from;
    END IF;

    IF EXISTS (SELECT 1 FROM session x WHERE x.id = p_new) THEN
        RAISE EXCEPTION 'conflict.duplicate: session "%" already exists', p_new;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM write_end w WHERE w.session_id = p_from AND w.pos = p_at) THEN
        RAISE EXCEPTION 'req.invalid.params: position % is not the end of a write of session %: a fork is taken only between writes', p_at, p_from
              USING DETAIL = jsonb_build_object(
                  'before', coalesce((SELECT max(w.pos) FROM write_end w WHERE w.session_id = p_from AND w.pos < p_at), 0),
                  'after', coalesce((SELECT min(w.pos) FROM write_end w WHERE w.session_id = p_from AND w.pos > p_at), 0))::text;
    END IF;

    -- the copied agents: the roots, and every child spawned at or before p_at
    SELECT string_agg(a.id, ', ') INTO v_missing
      FROM agent a
     WHERE a.session_id = p_from
       AND ((a.parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM ledger_event e WHERE e.session_id = p_from AND e.kind = 'instance_opened'
                                                    AND e.pos > p_at AND e.payload ->> 'agent_id' = a.id))
            OR EXISTS (SELECT 1 FROM ledger_event e WHERE e.session_id = p_from AND e.kind = 'spawn'
                                              AND e.pos <= p_at AND e.payload ->> 'child' = a.id))
       AND coalesce(p_agents ->> a.id, '') = '';
    IF v_missing IS NOT NULL THEN
        RAISE EXCEPTION 'req.invalid.params: an id for every copied agent is required: no new id for %', v_missing;
    END IF;
    -- K-70: EXECUTE so this statement is planned for its values on each call (a plan kept from a
    -- young table read it all); the text is a constant and every value goes through USING.
    EXECUTE 'SELECT coalesce(jsonb_object_agg(a.id, $1 ->> a.id), ''{}''::jsonb)
      FROM agent a
     WHERE a.session_id = $2
       AND ((a.parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM ledger_event e WHERE e.session_id = $2 AND e.kind = ''instance_opened''
                                                    AND e.pos > $3 AND e.payload ->> ''agent_id'' = a.id))
            OR EXISTS (SELECT 1 FROM ledger_event e WHERE e.session_id = $2 AND e.kind = ''spawn''
                                              AND e.pos <= $3 AND e.payload ->> ''child'' = a.id))'
       INTO v_ids USING p_agents, p_from, p_at;
    -- the copied bindings (domain.ForkBindingCopied) and their fork ids
    SELECT coalesce(jsonb_object_agg(b.id, coalesce(nullif(p_bindings ->> b.id, ''),
               CASE WHEN b.id = b.target_stream || ':stream' THEN (v_ids ->> b.target_stream) || ':stream'
                    WHEN b.made = 'spawn' AND b.id = b.source_actor || ':spawn' THEN (v_ids ->> b.source_actor) || ':spawn'
                    ELSE '' END)), '{}'::jsonb)
      INTO v_bids
      FROM binding b
     WHERE b.session_id = p_from AND b.created_pos <= p_at AND v_ids ? (b.target_actor || b.target_stream)
       AND (b.source_kind NOT IN ('actor', 'forest') OR v_ids ? b.source_actor);
    SELECT string_agg(key, ', ' ORDER BY key) INTO v_missing FROM jsonb_each_text(v_bids) WHERE value = '';
    IF v_missing IS NOT NULL THEN
        RAISE EXCEPTION 'req.invalid.params: an id for every copied binding is required: no new id for %', v_missing;
    END IF;
    -- the notes' re-key patterns, built once (_fork_rekey_pat)
    v_idpat := _fork_rekey_pat(v_ids);
    v_bpat := _fork_rekey_pat(v_ids || v_bids);
    SELECT x.id INTO v_missing FROM agent x
     WHERE x.id IN (SELECT value FROM jsonb_each_text(v_ids)) LIMIT 1;
    IF v_missing IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: agent "%" already exists', v_missing;
    END IF;
    SELECT x.id INTO v_missing FROM binding x
     WHERE x.id IN (SELECT value FROM jsonb_each_text(v_bids)) LIMIT 1;
    IF v_missing IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: binding "%" already exists', v_missing;
    END IF;

    -- positions: the forked event first, then every origin position at or
    -- before p_at, in origin order: every row's (held), and every close (a
    -- killed root's holds no row, and maps like the rest)
    CREATE TEMP TABLE IF NOT EXISTS _fork_pos (old_pos bigint PRIMARY KEY, new_pos bigint NOT NULL, held boolean NOT NULL) ON COMMIT DROP;
    DELETE FROM _fork_pos;
    v_forked := nextval('ledger_pos');
    -- K-70: EXECUTE so this statement is planned for its values on each call (a plan kept from a
    -- young table read it all); the text is a constant and every value goes through USING.
    FOR v_old, v_held IN EXECUTE
        'SELECT p, bool_or(h) FROM (
            SELECT m.seq AS p, true AS h FROM message m WHERE m.session_id = $1
            UNION ALL SELECT m.processed_pos, true FROM message m WHERE m.session_id = $1
            UNION ALL SELECT t.pos, true FROM turn_step t WHERE t.session_id = $1
            UNION ALL SELECT o.pos, true FROM outbox_event o WHERE o.session_id = $1
            UNION ALL SELECT e.pos, true FROM ledger_event e WHERE e.session_id = $1
            UNION ALL SELECT a.closed_pos, false FROM agent a WHERE a.session_id = $1
        ) s WHERE p > 0 AND p <= $2 GROUP BY p ORDER BY p'
        USING p_from, p_at
    LOOP
        INSERT INTO _fork_pos (old_pos, new_pos, held) VALUES (v_old, nextval('ledger_pos'), v_held);
    END LOOP;

    -- the copied step entries and outbox payloads are the origin's blobs,
    -- shared, read re-keyed (domain.ForkRekey): with the fork's ids and, when
    -- the origin is a fork, its own map's keys mapped through them
    -- (domain.ComposeForkIDs), through the last fork position
    v_rekey := v_ids || coalesce((SELECT jsonb_object_agg(x.k, coalesce(v_ids ->> x.v, x.v))
                                    FROM jsonb_each_text(v_origin.fork_ids) x(k, v)), '{}'::jsonb);
    v_through := coalesce((SELECT max(f.new_pos) FROM _fork_pos f), v_forked);

    -- the session: its sums are the copied steps' (the meter carries the
    -- history it carries, not what came after), its caps the origin's
    SELECT coalesce(jsonb_object_agg(k, v), '{}'::jsonb) INTO v_spent
      FROM (SELECT e.key AS k, sum((e.value #>> '{}')::bigint) AS v
              FROM turn_step t, jsonb_each(t.meter) e
             WHERE t.session_id = p_from AND v_ids ? t.agent_id AND t.pos <= p_at
             GROUP BY e.key) x
     WHERE v <> 0;
    INSERT INTO session (id, app, release_version, revision, status, grants, labels, params, created_at, closed_at, meter,
                         external_id, entry_agent, caps, forked_from, partition, partition_mode, build, manifest,
                         fork_ids, fork_end, kind, fork_rekey_one_pass, origin_app, origin_partition)
    VALUES (p_new, v_origin.app, coalesce(p_definition ->> 'release', v_origin.release_version),
            coalesce((p_definition ->> 'revision')::int, v_origin.revision), 'running',
            (SELECT coalesce(jsonb_agg(
                 (CASE WHEN g -> 'principal' ->> 'kind' = 'subject' THEN jsonb_set(g, '{principal,value}', to_jsonb(p_by)) ELSE g END)
                 || (CASE WHEN coalesce(g ->> 'agent_id', '') <> '' AND v_ids ? (g ->> 'agent_id')
                          THEN jsonb_build_object('agent_id', v_ids ->> (g ->> 'agent_id')) ELSE '{}'::jsonb END)
                 ORDER BY ord), '[]'::jsonb)
               FROM jsonb_array_elements(coalesce(v_origin.grants, '[]'::jsonb)) WITH ORDINALITY x(g, ord)),
            coalesce(v_origin.labels, '{}'::jsonb), coalesce(p_params, v_origin.params), p_now, NULL, v_spent,
            NULL, coalesce(v_ids ->> v_origin.entry_agent, v_origin.entry_agent),
            -- the origin's caps, then the ones the fork adds (domain.ForkCmd.Caps)
            coalesce(v_origin.caps, '[]'::jsonb) || coalesce(p_caps, '[]'::jsonb),
            jsonb_build_object('session', p_from, 'at', p_at)
              || CASE WHEN p_as_of IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('as_of', p_as_of) END, v_origin.partition, v_origin.partition_mode,
            coalesce(p_definition ->> 'build', v_origin.build),
            CASE WHEN p_definition ? 'manifest' AND jsonb_typeof(p_definition -> 'manifest') <> 'null'
                 THEN p_definition -> 'manifest' ELSE v_origin.manifest END,
            CASE WHEN v_rekey = '{}'::jsonb THEN NULL ELSE v_rekey END,
            CASE WHEN v_rekey = '{}'::jsonb THEN 0 ELSE v_through END,
            -- a fork of a replay is a replay (domain.PlanFork)
            CASE WHEN p_kind = 'replay' OR v_origin.kind = 'replay' THEN 'replay' ELSE 'live' END,
            _fork_rekey_overlaps(v_rekey),
            -- a fork of an import keeps the import's origin (domain.PlanFork)
            v_origin.origin_app, v_origin.origin_partition);

    -- agents, parents first
    FOR v_a IN SELECT a.* FROM agent a WHERE a.session_id = p_from AND v_ids ? a.id
                ORDER BY _path_depth(a.path), a.created_at, a.id LOOP
        v_term := EXISTS (SELECT 1 FROM message m WHERE m.to_agent = v_a.id AND m.kind = 'terminate' AND m.seq <= p_at);
        -- parked as of p_at: its last park or unpark event at or before it
        -- is a park that parked it (no retry wake staged; domain.Park.Final),
        -- as domain.PlanFork
        v_parked := coalesce((SELECT e.kind = 'park' AND coalesce(e.payload ->> 'retry_at', '') = ''
                                FROM ledger_event e
                               WHERE e.session_id = p_from AND e.agent_id = v_a.id AND e.kind IN ('park', 'unpark') AND e.pos <= p_at
                               ORDER BY e.pos DESC LIMIT 1), false);
        SELECT coalesce(max(t.epoch), 0), count(*) FILTER (WHERE t.final), bool_or(t.final), coalesce(max(t.epoch) FILTER (WHERE t.final), 0)
          INTO v_epoch, v_turns, v_final, v_fepoch
          FROM turn_step t WHERE t.agent_id = v_a.id AND t.pos <= p_at;
        -- its own sums and its subtree's: the copied steps' of it, and of
        -- it and its copied descendants
        SELECT coalesce(jsonb_object_agg(k, v), '{}'::jsonb) INTO v_spent
          FROM (SELECT e.key AS k, sum((e.value #>> '{}')::bigint) AS v
                  FROM turn_step t, jsonb_each(t.meter) e
                 WHERE t.agent_id = v_a.id AND t.pos <= p_at
                 GROUP BY e.key) x
         WHERE v <> 0;
        SELECT coalesce(jsonb_object_agg(k, v), '{}'::jsonb) INTO v_subtree
          FROM (SELECT e.key AS k, sum((e.value #>> '{}')::bigint) AS v
                  FROM agent d JOIN turn_step t ON t.agent_id = d.id, jsonb_each(t.meter) e
                 WHERE d.session_id = p_from AND v_ids ? d.id AND (d.id = v_a.id OR starts_with(d.path, v_a.path || '/')) AND t.pos <= p_at
                 GROUP BY e.key) x
         WHERE v <> 0;
        v_status := CASE
            -- closed as of p_at: its close is at or before it (domain.PlanFork)
            WHEN v_a.closed_pos > 0 AND v_a.closed_pos <= p_at THEN 'closed'
            WHEN v_a.status IN ('closing', 'closed') AND v_term THEN 'closing'
            WHEN v_parked THEN 'parked'
            WHEN coalesce(v_final, false) THEN 'running'
            ELSE 'initializing' END;
        IF v_status = 'closed' THEN
            v_closed := v_closed || v_a.id;
        END IF;
        INSERT INTO agent (id, session_id, parent_id, path, definition_urn, modules, status, state, epoch,
                           lease_holder, lease_expires_at, last_turn_at, turn_count, failed_turns,
                           max_lifetime_at, created_at, closed_at, meter, subtree, idle_secs, granted, caps,
                           name, state_release, instance_key, projection, initial_projection, closed_pos, final_epoch, principal_kind, principal_participant,
                           spawned_session_step, last_session_step)
        -- ledger_head is set below, once the copied index rows are in
        VALUES (v_ids ->> v_a.id, p_new, CASE WHEN v_a.parent_id IS NULL THEN NULL ELSE coalesce(v_ids ->> v_a.parent_id, v_a.parent_id) END,
                (SELECT string_agg(coalesce(v_ids ->> seg, seg), '/' ORDER BY ord)
                   FROM unnest(string_to_array(v_a.path, '/')) WITH ORDINALITY u(seg, ord)),
                v_a.definition_urn, _fork_rekey_json(v_a.modules, v_ids), v_status,
                _fork_rekey(CASE WHEN p_states ? v_a.id THEN p_states ->> v_a.id ELSE v_a.state END, v_ids), v_epoch,
                NULL, NULL, p_now, v_turns, 0,
                p_now + (v_a.max_lifetime_at - v_a.created_at), v_a.created_at,
                CASE WHEN v_status = 'closed' THEN v_a.closed_at ELSE NULL END, v_spent, v_subtree, v_a.idle_secs,
                -- the grants, rekeyed: an actor's address to its copy, dropped when it is not copied
                (SELECT coalesce(jsonb_agg(CASE WHEN g LIKE '@%' THEN g ELSE v_ids ->> g END ORDER BY ord), '[]'::jsonb)
                   FROM jsonb_array_elements_text(v_a.granted) WITH ORDINALITY x(g, ord) WHERE g LIKE '@%' OR v_ids ? g),
                v_a.caps,
                v_a.name, v_a.state_release, v_a.instance_key,
                -- the projection as of p_at: its newest step's, else the one it was created with
                _fork_rekey_json(coalesce((SELECT t.projection FROM turn_step t WHERE t.agent_id = v_a.id AND t.pos <= p_at
                                              AND t.projection IS NOT NULL ORDER BY t.pos DESC LIMIT 1), v_a.initial_projection), v_ids),
                _fork_rekey_json(v_a.initial_projection, v_ids),
                -- its close, at the fork's position for it
                CASE WHEN v_status = 'closed' THEN (SELECT f.new_pos FROM _fork_pos f WHERE f.old_pos = v_a.closed_pos) ELSE 0 END,
                v_fepoch, v_a.principal_kind, v_a.principal_participant,
                v_a.spawned_session_step,
                coalesce((SELECT max(t.session_step) FROM turn_step t WHERE t.agent_id = v_a.id AND t.pos <= p_at), 0));
    END LOOP;

    -- messages at or before p_at; consumed (or withdrawn) when consumed (or
    -- withdrawn) at or before it (a commit's consumptions and its step are
    -- one write), or drained by a close the fork keeps; a delivery's entry
    -- precedes it
    INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context,
                         created_at, processed_at, processed_epoch, processed_pos, via, speaker, withdrawn)
    SELECT fp.new_pos,
           CASE WHEN m.via IS NULL THEN _fork_rekey(m.message_id, v_ids)
                ELSE 'bind:' || coalesce(v_bids ->> (m.via ->> 'binding'), '') || ':' || vp.new_pos
                     || CASE WHEN v_bids ? (m.via ->> 'binding') THEN '' ELSE ':' || fp.new_pos END END,
           p_new, v_ids ->> m.to_agent,
           CASE WHEN m.from_agent IS NOT NULL AND v_ids ? m.from_agent THEN v_ids ->> m.from_agent ELSE m.from_agent END,
           m.kind, _fork_rekey_json(m.payload, v_ids), m.deliver_at, m.trace_context, m.created_at,
           CASE WHEN c.consumed OR c.drained THEN m.processed_at END,
           CASE WHEN c.consumed OR c.drained THEN m.processed_epoch ELSE 0 END,
           CASE WHEN c.consumed THEN pp.new_pos ELSE 0 END,
           CASE WHEN m.via IS NULL THEN NULL
                ELSE m.via || jsonb_build_object('binding', coalesce(v_bids ->> (m.via ->> 'binding'), ''), 'pos', vp.new_pos) END,
           m.speaker,
           c.consumed AND m.withdrawn
      FROM message m
      JOIN _fork_pos fp ON fp.old_pos = m.seq
      LEFT JOIN _fork_pos pp ON pp.old_pos = m.processed_pos AND m.processed_pos > 0
      LEFT JOIN _fork_pos vp ON vp.old_pos = (m.via ->> 'pos')::bigint
      CROSS JOIN LATERAL (SELECT
           (m.processed_at IS NOT NULL AND m.processed_pos > 0 AND m.processed_pos <= p_at) AS consumed,
           (m.processed_at IS NOT NULL AND m.processed_pos = 0 AND m.to_agent = ANY (v_closed)) AS drained) c
     WHERE m.session_id = p_from AND m.seq <= p_at AND v_ids ? m.to_agent
     ORDER BY m.seq;

    -- steps, outbox (history: marked pumped), events; a step's entries and
    -- an outbox row's payload are the origin's blob, by reference
    INSERT INTO turn_step (agent_id, session_id, epoch, step, entries_ref, processed, final, committed_at, meter, pos, notes, session_step, projection)
    SELECT v_ids ->> t.agent_id, p_new, t.epoch, t.step, t.entries_ref,
           coalesce((SELECT array_agg(f.new_pos ORDER BY u.ord)
                       FROM unnest(t.processed) WITH ORDINALITY u(seq, ord) JOIN _fork_pos f ON f.old_pos = u.seq), '{}'),
           t.final, t.committed_at, t.meter, sp.new_pos,
           -- the notes that name ids a fork renames (the loop's, whose call ids hold
           -- their actor's; the bound note's bindings; the activity note's children
           -- that owe a report and held and pending calls) are re-keyed as the
           -- entries are (domain.RekeyNotes), the other notes as they are
           coalesce((SELECT jsonb_agg(_fork_rekey_state_note(_fork_rekey_note(x.n, v_ids, v_idpat, v_bids, v_bpat), p_state_hashes) ORDER BY x.ord)
                       FROM jsonb_array_elements(t.notes) WITH ORDINALITY x(n, ord)), t.notes),
           t.session_step, _fork_rekey_json(t.projection, v_ids)
      FROM turn_step t
      JOIN _fork_pos sp ON sp.old_pos = t.pos
     -- the origin's session named, so the copy seeks turn_step_session_pos_idx
     -- and reads the origin's steps, not the table's
     WHERE t.session_id = p_from AND v_ids ? t.agent_id AND t.pos <= p_at;
    -- a copied actor whose newest copied step is not final has its turn open
    INSERT INTO agent_open_turn (agent_id)
    SELECT a.id FROM agent a WHERE a.session_id = p_new AND _unfinished(a.id);
    -- the copies' prev_pos computed over the copied rows, each actor's in
    -- the order of the new positions; and the actors' last row with an
    -- audience (out_pos) by a seek of each new actor's last row
    INSERT INTO outbox_event (agent_id, session_id, epoch, idx, pos, kind, payload_ref, trace_context, created_at, pumped_at, for_whom, uncarried, speaker, prev_pos)
    SELECT v_ids ->> o.agent_id, p_new, o.epoch, 0, fp.new_pos, o.kind, o.payload_ref, o.trace_context, o.created_at, p_now, o.for_whom, o.uncarried, o.speaker,
           coalesce(max(CASE WHEN o.for_whom <> '@none' THEN fp.new_pos END)
                        OVER (PARTITION BY o.agent_id ORDER BY fp.new_pos ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0)
      FROM outbox_event o JOIN _fork_pos fp ON fp.old_pos = o.pos
     -- the origin's session named: the copy seeks outbox_session_pos_idx
     WHERE o.session_id = p_from AND v_ids ? o.agent_id AND o.pos <= p_at
     ORDER BY fp.new_pos;
    -- each new actor's last row with an audience (out_pos), from its last
    -- row of any kind: the row before (actor, the greatest position) in
    -- outbox_pos_idx's order, one row, kept only when it is the actor's; its
    -- position when it has an audience, else its prev_pos (every row's is
    -- the actor's last row with an audience before it), 0 for no row. No
    -- filter on the audience: a walk under one went on, for an actor with
    -- no such row, into lower actor ids, other sessions' rows (an aggregate
    -- over a join of the session's agents was planned young as a read of
    -- the outbox, a red cell of the survey)
    UPDATE agent x SET out_pos = coalesce((SELECT CASE WHEN t.for_whom <> '@none' THEN t.pos ELSE t.prev_pos END
                                             FROM (SELECT o.agent_id, o.pos, o.for_whom, o.prev_pos FROM outbox_event o
                                                    WHERE (o.agent_id, o.pos) <= (x.id, 9223372036854775807)
                                                    ORDER BY o.agent_id DESC, o.pos DESC LIMIT 1) t
                                            WHERE t.agent_id = x.id), 0)
     WHERE x.session_id = p_new;
    INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (v_forked, p_new, '', 0, 'forked', jsonb_build_object('from', p_from, 'at', p_at), p_now);
    INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at)
    SELECT fp.new_pos, p_new, CASE WHEN v_ids ? e.agent_id THEN v_ids ->> e.agent_id ELSE e.agent_id END,
           e.epoch, e.kind, _fork_rekey_json(e.payload, v_ids), e.created_at
      FROM ledger_event e JOIN _fork_pos fp ON fp.old_pos = e.pos
     WHERE e.session_id = p_from AND e.pos <= p_at;

    -- bindings, each delivered through the last fork position at or before
    -- min(its position, p_at) (a binding goes on delivering after p_at),
    -- else the forked event
    INSERT INTO binding (id, session_id, source_kind, source_actor, source_definition, descendants, source_roles, types,
                         target_actor, target_stream, made, position, start_pos, created_pos)
    SELECT v_bids ->> b.id, p_new, b.source_kind, coalesce(v_ids ->> b.source_actor, b.source_actor), b.source_definition,
           b.descendants, b.source_roles, b.types, coalesce(v_ids ->> b.target_actor, b.target_actor),
           coalesce(v_ids ->> b.target_stream, b.target_stream), b.made, mp.pos, mp.pos, mc.pos
      FROM binding b
      CROSS JOIN LATERAL (SELECT coalesce((SELECT f.new_pos FROM _fork_pos f WHERE f.old_pos <= least(b.position, p_at)
                                            ORDER BY f.old_pos DESC LIMIT 1), v_forked) AS pos) mp
      CROSS JOIN LATERAL (SELECT coalesce((SELECT f.new_pos FROM _fork_pos f WHERE f.old_pos <= b.created_pos
                                            ORDER BY f.old_pos DESC LIMIT 1), v_forked) AS pos) mc
     WHERE b.session_id = p_from AND v_bids ? b.id;

    -- each copied row keeps its actor index (domain.PlanFork); each fork
    -- agent's head is the newest it kept
    INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
    SELECT v_ids ->> l.agent_id, l.idx, fp.new_pos, l.entry, l.epoch, l.step
      FROM agent oa
      JOIN actor_ledger l ON l.agent_id = oa.id
      JOIN _fork_pos fp ON fp.old_pos = l.pos
     -- the origin's actors by their session (agent_session_idx), each one's
     -- own ledger by its key: the copy reads the origin's rows, not the table's
     WHERE oa.session_id = p_from AND v_ids ? oa.id AND l.pos <= p_at;
    -- each copy's newest index, one probe of its own ledger's key (an actor with
    -- no row keeps 0)
    UPDATE agent a SET ledger_head = coalesce((SELECT l.idx FROM actor_ledger l WHERE l.agent_id = a.id ORDER BY l.idx DESC LIMIT 1), a.ledger_head)
     WHERE a.session_id = p_new;

    -- an origin for every copied row (a close that holds none has none);
    -- the origin's writes up to p_at are the fork's, the last its own
    INSERT INTO ledger_origin (pos, origin_pos)
    SELECT f.new_pos, f.old_pos FROM _fork_pos f WHERE f.held;
    INSERT INTO write_end (session_id, pos)
    SELECT p_new, f.new_pos FROM write_end w JOIN _fork_pos f ON f.old_pos = w.pos
     WHERE w.session_id = p_from AND w.pos <= p_at;
    -- the origin's record of the fork, a write of its own
    INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
    VALUES (p_from, '', 0, 'fork', jsonb_build_object('fork', p_new, 'at', p_at), p_now)
    RETURNING pos INTO v_event;
    INSERT INTO write_end (session_id, pos) VALUES (p_from, v_event);
    -- the fork owes each module the app uses its session_forked, with how it
    -- renamed the actors it copied
    PERFORM _owe_lifecycle(s, 'session_forked', v_ids) FROM session s WHERE s.id = p_new;
    -- born in the state its actors put it in (domain.ForkBornClosed): when
    -- it has an actor and every one is closed as of p_at, nothing would
    -- ever close it, so it closes now, as a session does with its last
    -- actor: closed_at the fork's time, the close's calls after the fork's.
    -- Its outcome is a copied row: the origin wrote it in the write that
    -- closed its last actor, at or before p_at. A fork with no actor row (a
    -- session of instanced roots none of which has opened) stays running,
    -- as its origin does.
    IF EXISTS (SELECT 1 FROM agent a WHERE a.session_id = p_new) THEN
        v_mark := currval('ledger_pos');
        PERFORM _maybe_close_session(p_new, p_now);
        -- a close that writes the outcome anew (none was copied) gives the
        -- fork a position past the ends copied above: the end of that write,
        -- so session_head, which is the newest end, holds it
        IF currval('ledger_pos') <> v_mark THEN
            INSERT INTO write_end (session_id, pos) VALUES (p_new, currval('ledger_pos'));
        END IF;
    END IF;

    PERFORM _notify_work(a.id, p_new, NULL, v_forked) FROM agent a WHERE a.session_id = p_new AND a.status <> 'closed';
    RETURN QUERY SELECT * FROM session WHERE id = p_new;
END;
$$;

-- import_session writes a session from an archive (model.md §2.13
-- "Import"; domain.Sessions.ImportSession), in one transaction: the rows
-- domain.PlanImport planned in Go at positions drawn from ledger_pos (each
-- argument a JSON array with its table's column names; p_session one
-- object), a step's entries and an outbox row's payload stored as the
-- session's own blobs (_blob_put), and the owed calls p_calls (the
-- import's, each carrying its module's export, then a born-closed
-- session's close's). A session, agent or binding id that exists is
-- conflict.duplicate and nothing is written. Every live agent is noticed.
CREATE OR REPLACE FUNCTION import_session(p_session jsonb, p_agents jsonb, p_messages jsonb, p_steps jsonb, p_outbox jsonb,
                                          p_events jsonb, p_bindings jsonb, p_index jsonb, p_ends jsonb, p_calls jsonb)
RETURNS SETOF session LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_id    text := p_session ->> 'id';
    v_dup   text;
    v_e     jsonb;
    v_first bigint;
    v_body  text;
BEGIN
    IF EXISTS (SELECT 1 FROM session x WHERE x.id = v_id) THEN
        RAISE EXCEPTION 'conflict.duplicate: session "%" already exists', v_id;
    END IF;
    SELECT e ->> 'id' INTO v_dup FROM jsonb_array_elements(_jsonb_array(p_agents)) e
     WHERE EXISTS (SELECT 1 FROM agent x WHERE x.id = e ->> 'id') LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: agent "%" already exists', v_dup;
    END IF;
    SELECT e ->> 'id' INTO v_dup FROM jsonb_array_elements(_jsonb_array(p_bindings)) e
     WHERE EXISTS (SELECT 1 FROM binding x WHERE x.id = e ->> 'id') LIMIT 1;
    IF v_dup IS NOT NULL THEN
        RAISE EXCEPTION 'conflict.duplicate: binding "%" already exists', v_dup;
    END IF;

    INSERT INTO session (id, app, release_version, revision, status, grants, labels, params, created_at, closed_at, meter,
                         external_id, entry_agent, caps, forked_from, partition, partition_mode, build, manifest, kind, outcome,
                         origin_app, origin_partition)
    VALUES (v_id, p_session ->> 'app', coalesce(p_session ->> 'release_version', ''), coalesce((p_session ->> 'revision')::int, 0),
            p_session ->> 'status', coalesce(p_session -> 'grants', '[]'::jsonb), coalesce(p_session -> 'labels', '{}'::jsonb),
            CASE WHEN jsonb_typeof(p_session -> 'params') = 'null' THEN NULL ELSE p_session -> 'params' END,
            (p_session ->> 'created_at')::timestamptz, (p_session ->> 'closed_at')::timestamptz,
            coalesce(p_session -> 'meter', '{}'::jsonb), NULL, nullif(p_session ->> 'entry_agent', ''),
            coalesce(p_session -> 'caps', '[]'::jsonb), NULL, '', '', coalesce(p_session ->> 'build', ''),
            CASE WHEN jsonb_typeof(p_session -> 'manifest') = 'null' THEN NULL ELSE p_session -> 'manifest' END,
            coalesce(nullif(p_session ->> 'kind', ''), 'live'),
            CASE WHEN jsonb_typeof(p_session -> 'outcome') = 'object' THEN p_session -> 'outcome' END,
            coalesce(p_session ->> 'origin_app', ''), coalesce(p_session ->> 'origin_partition', ''));

    -- agents, parents first (the plan's order)
    INSERT INTO agent (id, session_id, parent_id, path, definition_urn, modules, status, state, epoch,
                       lease_holder, lease_expires_at, last_turn_at, turn_count, failed_turns,
                       max_lifetime_at, created_at, closed_at, meter, subtree, idle_secs, granted, caps,
                       name, state_release, instance_key, ledger_head, projection, initial_projection, closed_pos, final_epoch, principal_kind, principal_participant,
                       spawned_session_step, last_session_step)
    SELECT r.id, r.session_id, r.parent_id, r.path, r.definition_urn, coalesce(r.modules, '{}'::jsonb), r.status,
           r.state, r.epoch,
           NULL, NULL, r.last_turn_at, r.turn_count, r.failed_turns,
           r.max_lifetime_at, r.created_at, r.closed_at, coalesce(r.meter, '{}'::jsonb), coalesce(r.subtree, '{}'::jsonb),
           r.idle_secs, coalesce(r.granted, '[]'::jsonb), coalesce(r.caps, '[]'::jsonb),
           coalesce(r.name, ''), coalesce(r.state_release, ''), coalesce(r.instance_key, ''), r.ledger_head,
           CASE WHEN jsonb_typeof(r.projection) = 'null' THEN NULL ELSE r.projection END,
           CASE WHEN jsonb_typeof(r.initial_projection) = 'null' THEN NULL ELSE r.initial_projection END, r.closed_pos, coalesce(r.final_epoch, 0),
           coalesce(r.principal_kind, ''), coalesce(r.principal_participant, ''),
           coalesce(r.spawned_session_step, 0), coalesce(r.last_session_step, 0)
      FROM jsonb_array_elements(_jsonb_array(p_agents)) WITH ORDINALITY x(e, ord)
     CROSS JOIN LATERAL jsonb_populate_record(NULL::agent, x.e) r
     ORDER BY x.ord;

    INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context,
                         created_at, processed_at, processed_epoch, processed_pos, via, speaker, withdrawn)
    SELECT r.seq, r.message_id, r.session_id, r.to_agent, r.from_agent, r.kind,
           x.e -> 'payload', r.deliver_at, coalesce(r.trace_context, ''),
           r.created_at, r.processed_at, coalesce(r.processed_epoch, 0), coalesce(r.processed_pos, 0),
           CASE WHEN jsonb_typeof(r.via) = 'null' THEN NULL ELSE r.via END,
           CASE WHEN jsonb_typeof(r.speaker) = 'null' THEN NULL ELSE r.speaker END,
           coalesce(r.withdrawn, false)
      FROM jsonb_array_elements(_jsonb_array(p_messages)) x(e)
     CROSS JOIN LATERAL jsonb_populate_record(NULL::message, x.e) r
     ORDER BY r.seq;

    FOR v_e IN SELECT value FROM jsonb_array_elements(_jsonb_array(p_steps)) LOOP
        INSERT INTO turn_step (agent_id, session_id, epoch, step, entries_ref, processed, final, committed_at, meter, pos, notes, session_step, projection)
        VALUES (v_e ->> 'agent_id', v_id, (v_e ->> 'epoch')::bigint, (v_e ->> 'step')::int,
                _blob_sha(v_e ->> 'entries'),
                coalesce((SELECT array_agg(x::bigint ORDER BY o) FROM jsonb_array_elements_text(v_e -> 'processed') WITH ORDINALITY u(x, o)), '{}'),
                coalesce((v_e ->> 'final')::boolean, false), (v_e ->> 'committed_at')::timestamptz,
                coalesce(v_e -> 'meter', '{}'::jsonb), (v_e ->> 'pos')::bigint, coalesce(v_e -> 'notes', '[]'::jsonb), (v_e ->> 'session_step')::bigint,
                CASE WHEN jsonb_typeof(v_e -> 'projection') = 'null' THEN NULL ELSE v_e -> 'projection' END);
    END LOOP;
    -- an imported actor whose newest step is not final has its turn open
    INSERT INTO agent_open_turn (agent_id)
    SELECT a.id FROM agent a WHERE a.session_id = v_id AND _unfinished(a.id);
    -- each row's prev_pos computed over the imported rows, each actor's in
    -- position order (every imported actor is new: no other row of it); then
    -- each actor's last row with an audience (out_pos) from its last row, as
    -- the fork's
    INSERT INTO outbox_event (pos, agent_id, session_id, epoch, idx, kind, payload_ref, trace_context, created_at, pumped_at, for_whom, uncarried, speaker, prev_pos)
    SELECT x.pos, x.agent_id, v_id, x.epoch, x.idx, x.kind, _blob_sha(x.payload::text), x.trace_context, x.created_at, x.pumped_at, x.for_whom, x.uncarried, x.speaker,
           coalesce(max(CASE WHEN x.for_whom <> '@none' THEN x.pos END)
                        OVER (PARTITION BY x.agent_id ORDER BY x.pos ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0)
      FROM (SELECT (v ->> 'pos')::bigint AS pos, v ->> 'agent_id' AS agent_id, (v ->> 'epoch')::bigint AS epoch,
                   coalesce((v ->> 'idx')::int, 0) AS idx, v ->> 'kind' AS kind,
                   v -> 'payload' AS payload,
                   coalesce(v ->> 'trace_context', '') AS trace_context, (v ->> 'created_at')::timestamptz AS created_at,
                   (v ->> 'pumped_at')::timestamptz AS pumped_at, coalesce(v ->> 'for_whom', '') AS for_whom, coalesce((v ->> 'uncarried')::boolean, false) AS uncarried,
                   CASE WHEN jsonb_typeof(v -> 'speaker') = 'null' THEN NULL ELSE v -> 'speaker' END AS speaker
              FROM jsonb_array_elements(_jsonb_array(p_outbox)) v) x
     ORDER BY x.pos;
    UPDATE agent x SET out_pos = coalesce((SELECT CASE WHEN t.for_whom <> '@none' THEN t.pos ELSE t.prev_pos END
                                             FROM (SELECT o.agent_id, o.pos, o.for_whom, o.prev_pos FROM outbox_event o
                                                    WHERE (o.agent_id, o.pos) <= (x.id, 9223372036854775807)
                                                    ORDER BY o.agent_id DESC, o.pos DESC LIMIT 1) t
                                            WHERE t.agent_id = x.id), 0)
     WHERE x.session_id = v_id;
    INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at)
    SELECT (e ->> 'pos')::bigint, v_id, coalesce(e ->> 'agent_id', ''), coalesce((e ->> 'epoch')::bigint, 0), e ->> 'kind',
           CASE WHEN jsonb_typeof(e -> 'payload') = 'null' THEN NULL ELSE e -> 'payload' END, (e ->> 'created_at')::timestamptz
      FROM jsonb_array_elements(_jsonb_array(p_events)) e;
    INSERT INTO binding (id, session_id, source_kind, source_actor, source_definition, descendants, source_roles, types,
                         target_actor, target_stream, made, position, start_pos, created_pos)
    SELECT e ->> 'id', v_id, e ->> 'source_kind', coalesce(e ->> 'source_actor', ''), coalesce(e ->> 'source_definition', ''),
           coalesce((e ->> 'descendants')::boolean, false),
           coalesce((SELECT array_agg(t) FROM jsonb_array_elements_text(_jsonb_array(e -> 'source_roles')) t), '{}'),
           coalesce((SELECT array_agg(t) FROM jsonb_array_elements_text(_jsonb_array(e -> 'types')) t), '{}'),
           coalesce(e ->> 'target_actor', ''), coalesce(e ->> 'target_stream', ''), coalesce(e ->> 'made', ''),
           (e ->> 'position')::bigint, (e ->> 'position')::bigint, coalesce((e ->> 'created')::bigint, 0)
      FROM jsonb_array_elements(_jsonb_array(p_bindings)) e;
    INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
    SELECT e ->> 'agent_id', (e ->> 'idx')::bigint, (e ->> 'pos')::bigint, e ->> 'entry', (e ->> 'epoch')::bigint, (e ->> 'step')::int
      FROM jsonb_array_elements(_jsonb_array(p_index)) e;
    INSERT INTO write_end (session_id, pos)
    SELECT v_id, x::bigint FROM jsonb_array_elements_text(_jsonb_array(p_ends)) x;
    INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, export)
    SELECT e ->> 'session_id', e ->> 'app', coalesce(e ->> 'partition', ''), coalesce((e ->> 'revision')::int, 0), e ->> 'module_name',
           e ->> 'call_name', coalesce(e ->> 'from_session', ''), coalesce((e ->> 'at_pos')::bigint, 0),
           CASE WHEN jsonb_typeof(e -> 'actors') = 'object' THEN e -> 'actors' END,
           -- the export travels as text, so its bytes are kept
           CASE WHEN jsonb_typeof(e -> 'export') = 'string' THEN (e ->> 'export')::json END
      FROM jsonb_array_elements(_jsonb_array(p_calls)) WITH ORDINALITY x(e, ord)
     ORDER BY x.ord;

    -- the blobs the steps and the outbox rows name, put last, once each, in
    -- sha order (K-88: see _remove_rows, and commit_step's end); no row of the
    -- import is read back by its blob
    FOR v_body IN
        SELECT d.body FROM (
            SELECT e ->> 'entries' AS body FROM jsonb_array_elements(_jsonb_array(p_steps)) e
            UNION
            SELECT (v -> 'payload')::text
              FROM jsonb_array_elements(_jsonb_array(p_outbox)) v) d
         WHERE d.body IS NOT NULL
         ORDER BY _blob_sha(d.body)
    LOOP
        PERFORM _blob_put(v_body);
    END LOOP;

    v_first := (SELECT min(f.pos) FROM write_end f WHERE f.session_id = v_id);
    PERFORM _notify_work(a.id, v_id, NULL, coalesce(v_first, 0)) FROM agent a WHERE a.session_id = v_id AND a.status <> 'closed';
    RETURN QUERY SELECT * FROM session WHERE id = v_id;
END;
$$;

-- ---- the lifecycle calls owed to the resource modules -----------------------

-- _owe_lifecycle writes the calls a lifecycle change of session p_s owes
-- (domain.LifecycleCallsOf): one row per module its pinned params' uses
-- name, in name order, carrying the session as it is (app, partition,
-- revision) and, for a fork, its origin, position and actor renames
-- (p_actors). A session_deleted call first removes the session's other
-- owed calls: it supersedes them. Params whose uses is not an object owe
-- nothing.
CREATE OR REPLACE FUNCTION _owe_lifecycle(p_s session, p_call text, p_actors jsonb)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_module text;
BEGIN
    IF p_s.id IS NULL OR jsonb_typeof(p_s.params) IS DISTINCT FROM 'object'
       OR jsonb_typeof(p_s.params -> 'uses') IS DISTINCT FROM 'object'
       OR p_s.params -> 'uses' = '{}'::jsonb THEN
        RETURN;
    END IF;
    IF p_call = 'session_deleted' THEN
        -- the successor's open outlives the rows (its opener finds the
        -- session archived, and links, or purged, and gives up)
        DELETE FROM lifecycle_call c WHERE c.session_id = p_s.id AND c.call_name NOT IN ('session_successor', 'session_purged');
    END IF;
    FOR v_module IN SELECT k FROM jsonb_object_keys(p_s.params -> 'uses') k ORDER BY k COLLATE "C" LOOP
        INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, as_of)
        VALUES (p_s.id, p_s.app, p_s.partition, p_s.revision, v_module, p_call,
                CASE WHEN p_call = 'session_forked' THEN coalesce(p_s.forked_from ->> 'session', '') ELSE '' END,
                CASE WHEN p_call = 'session_forked' THEN coalesce((p_s.forked_from ->> 'at')::bigint, 0) ELSE 0 END,
                CASE WHEN p_call = 'session_forked' THEN coalesce(p_actors, '{}'::jsonb) ELSE NULL END,
                CASE WHEN p_call = 'session_forked' THEN (p_s.forked_from ->> 'as_of')::timestamptz ELSE NULL END);
    END LOOP;
END;
$$;

-- owed_lifecycle_calls is Sessions.OwedLifecycleCalls: the owed calls of
-- one session ('' every one), never attempted first (by id), then by their
-- last attempt, oldest first (then by id), at most p_limit (<= 0: all).
-- One statement a shape, as stream_backlog's (docs/read-write.md §4.6,
-- docs/tasks.md K-31): written as one statement, (p_session = '' OR
-- c.session_id = p_session) is a test the plan a connection keeps (the
-- generic one) cannot seek an index with, and it read the whole table
-- (2.9 ms at 100,000 owed rows, on a session's close). The two statements
-- return the same rows in the same order: one session's (_owed_calls_of,
-- seeking lifecycle_call_session_idx) and every session's (_owed_calls_all).
-- plpgsql, so each keeps its plan under the setting (a SQL function's would
-- be the caller's).
CREATE OR REPLACE FUNCTION _owed_calls_of(p_session text, p_limit integer)
RETURNS SETOF lifecycle_call LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
    SELECT * FROM lifecycle_call c
     WHERE c.session_id = p_session
     ORDER BY c.attempted_at NULLS FIRST, c.id
     LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
END;
$$;

CREATE OR REPLACE FUNCTION _owed_calls_all(p_limit integer)
RETURNS SETOF lifecycle_call LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
    SELECT * FROM lifecycle_call c
     ORDER BY c.attempted_at NULLS FIRST, c.id
     LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
END;
$$;

CREATE OR REPLACE FUNCTION owed_lifecycle_calls(p_session text, p_limit integer)
RETURNS SETOF lifecycle_call LANGUAGE plpgsql STABLE AS $$
BEGIN
    IF p_session = '' THEN
        RETURN QUERY SELECT * FROM _owed_calls_all(p_limit);
        RETURN;
    END IF;
    RETURN QUERY SELECT * FROM _owed_calls_of(p_session, p_limit);
END;
$$;

-- defer_lifecycle_call is Sessions.DeferLifecycleCall: the call's last
-- attempt is p_at, and it stays owed. A call owed no more, or not of
-- p_session, is a no-op.
CREATE OR REPLACE FUNCTION defer_lifecycle_call(p_session text, p_id bigint, p_at timestamptz)
RETURNS void LANGUAGE sql AS $$
    UPDATE lifecycle_call c SET attempted_at = p_at WHERE c.id = p_id AND c.session_id = p_session;
$$;

-- ack_lifecycle_call is Sessions.AckLifecycleCall: the call is owed no
-- more. A call owed no more, or not of p_session, is a no-op.
CREATE OR REPLACE FUNCTION ack_lifecycle_call(p_session text, p_id bigint)
RETURNS void LANGUAGE sql AS $$
    DELETE FROM lifecycle_call c WHERE c.id = p_id AND c.session_id = p_session;
$$;
