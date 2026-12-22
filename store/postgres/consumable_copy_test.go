//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// The four parts of commit_step that read message by what a step names,
// as main had them before 2026-11-14 (origin/main be83f5ec) (asBuilt…) and as they are now
// (remade…), for the measures that run main's procedure beside the
// store's: consumableAsBuilt makes the copy. Copied from main's
// store/postgres/sql/002_procs.sql and from the file now; the copy
// fails at once if the store's text no longer holds a remade part.

const (
	asBuiltDecl = `    v_id         text;
    v_seq        bigint;
    v_n          integer;
    v_e          jsonb;
    v_step_pos   bigint;
    v_after      bigint := _ledger_pos(); -- the binder's lower bound: read before anything is allocated
    v_head       bigint;           -- the agent's own ledger head, moved by every row it owns
`
	remadeDecl = `    v_id         text;
    v_e          jsonb;
    v_step_pos   bigint;
    v_after      bigint := _ledger_pos(); -- the binder's lower bound: read before anything is allocated
    v_head       bigint;           -- the agent's own ledger head, moved by every row it owns
    v_consumed   bigint[];         -- the messages it consumes, each once, in the order named
    v_withdrawn  bigint[];         -- the messages it withdraws, in the order named
    v_poss       bigint[];         -- their positions, in the same order
    v_n          integer;
`
	asBuiltCheck = `    -- what it consumes: its own inbox's, due, not yet consumed (domain.NotConsumable)
    SELECT u.seq::text || ': ' || CASE WHEN m.seq IS NULL OR m.to_agent <> p_agent THEN 'it is not in its inbox'
                                      WHEN m.processed_at IS NOT NULL THEN 'it is consumed already'
                                      ELSE 'it is not due until ' || m.deliver_at::text END
      INTO v_dup
      FROM unnest(coalesce(p_consumed, '{}'::bigint[])) AS u(seq)
      LEFT JOIN message m ON m.seq = u.seq
     WHERE m.seq IS NULL OR m.to_agent <> p_agent OR m.processed_at IS NOT NULL OR m.deliver_at > p_now
     LIMIT 1;
`
	remadeCheck = `    -- what it consumes: its own inbox's, due, not yet consumed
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
`
	asBuiltWithdrawCheck = `    -- what it withdraws: its own messages to itself (domain.CheckWithdrawal)
    SELECT m.message_id || ': ' || CASE WHEN m.from_agent IS DISTINCT FROM p_agent THEN 'it did not send it'
                                        ELSE 'it is addressed to ' || m.to_agent || ', not to itself' END
      INTO v_dup
      FROM unnest(coalesce(p_withdraw, '{}'::text[])) AS u(id)
      JOIN message m ON m.session_id = ag.session_id AND m.message_id = u.id
     WHERE m.from_agent IS DISTINCT FROM p_agent OR m.to_agent <> p_agent
     LIMIT 1;
`
	remadeWithdrawCheck = `    -- what it withdraws: its own messages to itself (domain.CheckWithdrawal),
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
`
	asBuiltConsume = `    v_head := ag.ledger_head;
    WITH c AS (
        SELECT DISTINCT ON (u.seq) u.seq, u.ord
          FROM unnest(coalesce(p_consumed, '{}'::bigint[])) WITH ORDINALITY AS u(seq, ord)
          JOIN message m ON m.seq = u.seq AND m.to_agent = p_agent AND m.processed_at IS NULL
         ORDER BY u.seq, u.ord
    ), a AS (
        SELECT o.seq, nextval('ledger_pos') AS pos FROM (SELECT * FROM c ORDER BY c.ord) o
    ), u AS (
        UPDATE message m SET processed_at = p_now, processed_epoch = p_epoch, processed_pos = a.pos
          FROM a WHERE m.seq = a.seq
        RETURNING m.kind, a.pos
    ), l AS (
        INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
        SELECT p_agent, v_head + row_number() OVER (ORDER BY u.pos), u.pos, 'processed', p_epoch, p_step FROM u
    )
    SELECT count(*) INTO v_n FROM u;
    v_head := v_head + v_n;
`
	remadeConsume = `    v_head := ag.ledger_head;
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
    -- the same.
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
`
	asBuiltWithdraw = `    -- the withdrawals, after the step's own row: each pending message the
    -- agent sent itself by one of the ids, in the order named, once
    WITH w AS (
        SELECT m.seq, min(u.ord) AS ord
          FROM unnest(coalesce(p_withdraw, '{}'::text[])) WITH ORDINALITY AS u(id, ord)
          JOIN message m ON m.session_id = ag.session_id AND m.message_id = u.id
                        AND m.from_agent = p_agent AND m.to_agent = p_agent AND m.processed_at IS NULL
         GROUP BY m.seq
    ), a AS (
        SELECT o.seq, nextval('ledger_pos') AS pos FROM (SELECT * FROM w ORDER BY w.ord, w.seq) o
    ), u AS (
        UPDATE message m SET processed_at = p_now, processed_epoch = p_epoch, processed_pos = a.pos, withdrawn = true
          FROM a WHERE m.seq = a.seq
        RETURNING a.pos
    ), l AS (
        INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step)
        SELECT p_agent, v_head + row_number() OVER (ORDER BY u.pos), u.pos, 'withdrawn', p_epoch, p_step FROM u
    )
    SELECT count(*) INTO v_n FROM u;
    v_head := v_head + v_n;
`
	remadeWithdraw = `    -- the withdrawals, after the step's own row: each pending message the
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
`
)

// consumableCopy makes, in schema, a copy of the store's commit_step with
// each remade part replaced by parts' (remade… to its replacement, ""
// for none), reached by a connection whose search path puts schema first.
func consumableCopy(schema string, parts map[string]string) func(t *testing.T, pool *pgxpool.Pool) {
	return func(t *testing.T, pool *pgxpool.Pool) {
		t.Helper()
		ctx := context.Background()
		_, err := pool.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema)
		require.NoError(t, err)
		var def string
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef('public.commit_step'::regproc)`).Scan(&def))
		def = strings.Replace(def, "FUNCTION public.commit_step(", "FUNCTION "+schema+".commit_step(", 1)
		require.Contains(t, def, "FUNCTION "+schema+".commit_step(")
		for _, from := range sortedKeys(parts) {
			require.Equal(t, 1, strings.Count(def, from), "the store's commit_step holds the part once: %.80s", from)
			def = strings.Replace(def, from, parts[from], 1)
		}
		_, err = pool.Exec(ctx, def)
		require.NoError(t, err)
	}
}

// consumableAsBuilt is the copy of commit_step as main had it before
// 2026-11-14: the four parts as they were, and their declarations.
func consumableAsBuilt(schema string) func(t *testing.T, pool *pgxpool.Pool) {
	return consumableCopy(schema, map[string]string{remadeDecl: asBuiltDecl, remadeCheck: asBuiltCheck, remadeWithdrawCheck: asBuiltWithdrawCheck,
		remadeConsume: asBuiltConsume, remadeWithdraw: asBuiltWithdraw})
}
