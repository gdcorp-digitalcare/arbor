// The API source for a session's Topology. view/topology is on the node
// (GET /v1/apps/{app}/sessions/{id}/view/topology, docs/console-handoff.md "Console
// views of 2026-11-09" item 1), a session reader's route, read through
// @arbor/client as the overview is (api/session.ts). An actor's row is the
// tree's and the drawer's, and the actor's page's head (api/actor.ts reads
// the actor's own view).
import { operatorSession } from '../../../infra/client';
import type { SessionTopologyView, TopologyActor, TopologyStep } from '../topologyViews';
import type { WireActor, WireSessionTopology } from './wire';
import type { WireActorRow } from './journalWire';
import { actorKind, actorState, headFactsOf, lanesOf, ledgerReaderOnly, namesOf, principalOf, retryOf, saysOf } from './words';
import type { Lane } from '../../values/ActorName';

/** One of an actor's newest steps in the tail, in the drawer's words. */
function stepOf(r: NonNullable<WireActor['recent']>[number]): TopologyStep {
  return {
    step: r.session_step,
    at: r.at,
    head: `turn ${r.epoch}, step ${r.step}${r.final ? ' (final)' : ''}`,
    // the cost is its own column
    detail: r.consumed ? `consumed ${r.consumed} ${r.consumed === 1 ? 'message' : 'messages'}` : '',
    cost: r.cost_micros,
  };
}

/** An actor as the tree's row and the drawer read it. */
export function topologyActorOf(a: WireActorRow, lanes: Map<string, Lane>, names: Map<string, string>, people?: Map<string, string>): TopologyActor {
  const st = actorState(a);
  // the topology's and the actor's views carry no participants: a bound actor's participant is its id there
  const principal = principalOf(a.principal, people);
  const retry = retryOf(a.retry);
  const says = saysOf(a.says, names);
  const parent = a.parent_id ? names.get(a.parent_id) : undefined;
  return {
    // its key (keysOf): the name, or `stock (case-p8)` where the name repeats
    name: names.get(a.id) ?? a.name,
    ...(a.definition ? { definition: a.definition } : {}),
    lane: lanes.get(a.id) ?? 1,
    kind: actorKind(a.kind),
    instanced: a.instanced,
    ...(parent ? { parent } : {}),
    tone: st.tone,
    state: st.state,
    ...(st.doing ? { doing: st.doing } : {}),
    ...(a.needs ? { needs: a.needs } : {}),
    ...(retry ? { retry } : {}),
    ...(says ? { says } : {}),
    ...(principal ? { principal } : {}),
    own: a.spend?.own_micros ?? 0,
    inclusive: a.spend?.inclusive_micros ?? 0,
    calls: a.spend?.calls ?? 0,
    tokens: { input: a.spend?.tokens_in ?? 0, output: a.spend?.tokens_out ?? 0 },
    steps: a.spend?.steps ?? 0,
    // the inbox is what waits in it (a ledger reader's); the outbox is what it sent in the tail
    ...(a.inbox ? { inbox: a.inbox.waiting } : {}),
    ...(a.traffic ? { outbox: a.traffic.sent } : {}),
    ...(a.last ? { lastStep: a.last.session_step, lastAt: a.last.at } : {}),
    ...(a.last_turn_at ? { lastTurnAt: a.last_turn_at } : {}),
    recent: (a.recent ?? []).map(stepOf),
  };
}

export function sessionTopologyOf(w: WireSessionTopology): SessionTopologyView {
  if (!w.spend || !w.steps) throw ledgerReaderOnly('spend and steps');
  const lanes = lanesOf(w.actors);
  // every actor by its key (keysOf): its name, or `stock (case-p8)` where the name repeats
  const names = namesOf(w.actors);
  const end = (id: string) => (id === '' ? null : names.get(id) ?? id);
  return {
    asOf: w.as_of,
    head: headFactsOf(w.head, w.labels),
    labels: w.labels,
    spend: { spent: w.spend.spent_micros, ...(w.spend.budget_micros ? { cap: w.spend.budget_micros } : {}) },
    steps: { count: w.steps.count },
    actors: w.actors.map((a) => topologyActorOf(a, lanes, names)),
    edges: w.edges.map((e) => ({ kind: e.kind, from: names.get(e.from) ?? e.from, to: names.get(e.to) ?? e.to, via: e.via })),
    ...(w.entry ? { entry: { actor: names.get(w.entry.agent) ?? w.entry.agent, ingress: w.entry.ingress ?? '' } } : {}),
    flows: w.flows.map((f) => ({ from: end(f.from), to: end(f.to), count: f.count, perMinute: f.per_minute, kinds: f.kinds })),
  };
}

export async function sessionTopology(app: string, id: string): Promise<SessionTopologyView> {
  return sessionTopologyOf((await operatorSession(app, id).view('topology')) as WireSessionTopology);
}
