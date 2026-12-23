package postgres

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ImportSession implements domain.CoordinationStore through import_session:
// the plan is domain.PlanImport's, made here over positions drawn from
// ledger_pos first (a plan is made once to count them, then again over
// them: a sequence is not transactional, so a refused import leaves only a
// gap), and the procedure writes its rows in one transaction, refusing an
// id that exists.
func (s *CoordinationStore) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	n := int64(0)
	if _, err := domain.PlanImport(cmd, now, func() int64 { n++; return n }); err != nil {
		return domain.Session{}, err
	}
	var out domain.Session
	err := s.retry(ctx, "import session", func() error {
		var positions []int64
		if err := s.pool.QueryRow(ctx, `SELECT coalesce(array_agg(p), '{}') FROM (SELECT nextval('ledger_pos') AS p FROM generate_series(1, $1::bigint)) x`, n).Scan(&positions); err != nil {
			return mapErr(ctx, err)
		}
		sort.Slice(positions, func(i, j int) bool { return positions[i] < positions[j] })
		i := 0
		plan, err := domain.PlanImport(cmd, now, func() int64 { p := positions[i]; i++; return p })
		if err != nil {
			return err
		}
		calls := domain.ImportCallsOf(plan.Session, cmd, domain.ImportRenames(cmd, plan.Agents))
		if plan.Session.Status == domain.SessionClosed {
			calls = append(calls, domain.LifecycleCallsOf(plan.Session, domain.ModuleSessionClosed, nil)...)
		}
		rows, err := importRows(plan, calls)
		if err != nil {
			return err
		}
		out, err = scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM import_session($1::jsonb, $2::jsonb, $3::jsonb, $4::jsonb, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, $9::jsonb, $10::jsonb)`,
			rows.session, rows.agents, rows.messages, rows.steps, rows.outbox, rows.events, rows.bindings, rows.index, rows.ends, rows.calls))
		return mapErr(ctx, err)
	})
	if err != nil {
		return domain.Session{}, err
	}
	return out, nil
}

// importArgs is a plan's rows as import_session reads them, one JSON
// array (or object) per table, with the tables' column names.
type importArgs struct {
	session, agents, messages, steps, outbox, events, bindings, index, ends, calls string
}

func importRows(plan domain.ForkPlan, calls []domain.LifecycleCall) (importArgs, error) {
	ses := plan.Session
	var a importArgs
	a.session = mustJSON(map[string]any{
		"id": ses.ID, "app": ses.App, "release_version": ses.Release, "revision": ses.Revision, "status": string(ses.Status),
		"grants": orNoGrants(ses.Grants), "labels": orNoLabels(ses.Labels), "params": rawOrNull(ses.Params), "created_at": usec(ses.CreatedAt.UTC()),
		"closed_at": utcp(ses.ClosedAt), "meter": orNoMeter(ses.Meter), "entry_agent": ses.EntryAgent, "caps": orNoCaps(ses.Caps),
		"build": ses.Build, "manifest": rawOrNull(ses.Manifest), "kind": string(ses.Kind.OrLive()),
		"outcome": ses.Outcome, "origin_app": ses.OriginApp, "origin_partition": ses.OriginPartition,
	})
	agents := make([]map[string]any, 0, len(plan.Agents))
	for _, ag := range plan.Agents {
		agents = append(agents, map[string]any{
			"id": ag.ID, "session_id": ag.SessionID, "parent_id": nullable(ag.ParentID), "path": ag.Path, "definition_urn": ag.DefinitionURN,
			"modules": orNoModules(ag.Modules), "status": string(ag.Status), "state": opaqueArg(ag.State), "epoch": ag.Epoch,
			"last_turn_at": utcp(ag.LastTurnAt), "turn_count": ag.TurnCount, "failed_turns": ag.FailedTurns,
			"max_lifetime_at": usec(ag.MaxLifetimeAt.UTC()), "created_at": usec(ag.CreatedAt.UTC()), "closed_at": utcp(ag.ClosedAt),
			"meter": orNoMeter(ag.Meter), "subtree": orNoMeter(ag.Subtree), "idle_secs": int64(ag.Idle.D() / time.Second),
			"granted": orNoAddresses(ag.Granted), "caps": orNoCaps(ag.Caps), "name": ag.Name, "state_release": ag.StateRelease,
			"instance_key": ag.InstanceKey, "ledger_head": ag.LedgerHead, "projection": rawOrNull(ag.Projection), "initial_projection": rawOrNull(ag.InitialProjection), "closed_pos": ag.ClosedPos,
			"final_epoch": ag.FinalEpoch, "spawned_session_step": ag.SpawnedSessionStep, "last_session_step": ag.LastSessionStep, "principal_kind": string(ag.Principal.Kind), "principal_participant": ag.Principal.Participant,
		})
	}
	a.agents = mustJSON(agents)
	msgs := make([]map[string]any, 0, len(plan.Messages))
	for _, m := range plan.Messages {
		var via any
		if m.Via != nil {
			via = m.Via
		}
		row := map[string]any{
			"seq": m.Seq, "message_id": m.ID, "session_id": m.SessionID, "to_agent": m.ToAgent, "from_agent": nullable(m.FromAgent),
			"kind": string(m.Kind), "deliver_at": usec(m.DeliverAt.UTC()), "trace_context": m.TraceContext,
			"created_at": usec(m.CreatedAt.UTC()), "processed_at": utcp(m.ProcessedAt), "processed_epoch": m.ProcessedEpoch,
			"processed_pos": m.ProcessedPos, "via": via, "speaker": m.Speaker, "withdrawn": m.Withdrawn,
		}
		withPayload(row, m.Payload)
		msgs = append(msgs, row)
	}
	a.messages = mustJSON(msgs)
	steps := make([]map[string]any, 0, len(plan.Steps))
	for _, st := range plan.Steps {
		processed := st.Processed
		if processed == nil {
			processed = []int64{}
		}
		notes := st.Notes
		if notes == nil {
			notes = []domain.Note{}
		}
		steps = append(steps, map[string]any{
			"agent_id": st.AgentID, "epoch": st.Epoch, "step": st.Step, "pos": st.Pos, "session_step": st.SessionStep, "entries": opaqueArg(st.Entries),
			"processed": processed, "final": st.Final, "committed_at": usec(st.CommittedAt.UTC()), "meter": orNoMeter(st.Meter), "notes": notes, "projection": rawOrNull(st.Projection),
		})
	}
	a.steps = mustJSON(steps)
	outbox := make([]map[string]any, 0, len(plan.Outbox))
	idx := map[int64]int64{} // an outbox row's index in its agent's own ledger
	for _, r := range plan.Index {
		if r.Entry == "outbox" {
			idx[r.Pos] = r.Index
		}
	}
	for _, e := range plan.Outbox {
		row := map[string]any{
			"pos": e.Pos, "agent_id": e.AgentID, "epoch": e.Epoch, "idx": idx[e.Pos], "kind": e.Kind,
			"trace_context": e.TraceContext, "created_at": usec(e.CreatedAt.UTC()), "pumped_at": utcp(e.PumpedAt), "for_whom": string(e.For), "uncarried": e.Uncarried,
			"speaker": e.Speaker,
		}
		withPayload(row, e.Payload)
		outbox = append(outbox, row)
	}
	a.outbox = mustJSON(outbox)
	events := make([]map[string]any, 0, len(plan.Events))
	for _, ev := range plan.Events {
		events = append(events, map[string]any{"pos": ev.Pos, "agent_id": ev.AgentID, "epoch": ev.Epoch, "kind": ev.Kind,
			"payload": rawOrNull(ev.Payload), "created_at": usec(ev.At.UTC())})
	}
	a.events = mustJSON(events)
	binds := make([]map[string]any, 0, len(plan.Bindings))
	for _, b := range plan.Bindings {
		if err := b.Validate(); err != nil {
			return a, err
		}
		types := b.Types
		if types == nil {
			types = []string{}
		}
		binds = append(binds, map[string]any{"id": b.ID, "source_kind": string(b.Source.Kind), "source_actor": b.Source.Actor,
			"source_definition": b.Source.Definition, "descendants": b.Source.Descendants,
			"source_roles": append([]string{}, b.Source.Roles...), "types": types,
			"target_actor": b.Target.Actor, "target_stream": b.Target.Stream, "made": string(b.Made), "position": b.Position, "created": b.Created})
	}
	a.bindings = mustJSON(binds)
	index := make([]map[string]any, 0, len(plan.Index))
	for _, r := range plan.Index {
		index = append(index, map[string]any{"agent_id": r.AgentID, "idx": r.Index, "pos": r.Pos, "entry": r.Entry, "epoch": r.Epoch, "step": r.Step})
	}
	a.index = mustJSON(index)
	ends := plan.WriteEnds
	if ends == nil {
		ends = []int64{}
	}
	a.ends = mustJSON(ends)
	cs := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		var actors, export any
		if c.Actors != nil {
			actors = c.Actors
		}
		if len(c.Export) > 0 {
			export = string(c.Export) // as text: the procedure keeps its bytes (json, not jsonb)
		}
		cs = append(cs, map[string]any{"session_id": c.Session, "app": c.App, "partition": c.Partition, "revision": c.Revision,
			"module_name": c.Module, "call_name": c.Call, "from_session": c.From, "at_pos": c.At, "actors": actors, "export": export})
	}
	a.calls = mustJSON(cs)
	return a, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func orNoGrants(g []domain.Grant) []domain.Grant {
	if g == nil {
		return []domain.Grant{}
	}
	return g
}

func orNoLabels(l map[string]string) map[string]string {
	if l == nil {
		return map[string]string{}
	}
	return l
}

func orNoMeter(m domain.Meter) domain.Meter {
	if m == nil {
		return domain.Meter{}
	}
	return m
}

func orNoModules(m map[string]json.RawMessage) map[string]json.RawMessage {
	if m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

// withPayload sets row's payload to raw, and leaves the key out for a row
// with no bytes: import_session keeps a payload of JSON null as the null body
// it is (memory and SQLite keep one) and stores none for an absent key.
func withPayload(row map[string]any, raw json.RawMessage) {
	if len(raw) > 0 {
		row["payload"] = raw
	}
}
