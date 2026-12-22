// view/topology's mappers (the Topology page and its drawer) against a
// body a real node sent (the design-kit node, 2026-11-09): seed-team's front
// and the two researchers it spawned, porto-climate and lisbon-climate.
import { describe, expect, it } from 'vitest';
import { sessionTopologyOf, topologyActorOf } from '../topology';
import type { WireSessionActorView } from '../journalWire';
import portoJson from '../__fixtures__/view-actor-porto.json';
import type { WireSessionTopology } from '../wire';
import teamJson from '../__fixtures__/session-topology-team.json';

const TEAM = teamJson as unknown as WireSessionTopology;

describe('view/topology on the page', () => {
  const v = sessionTopologyOf(TEAM);

  it('lists the actors in the view\'s order, each child naming its parent by name, lanes in order', () => {
    expect(v.actors.map((a) => [a.name, a.parent, a.lane])).toEqual([['front', undefined, 1], ['porto-climate', 'front', 2], ['lisbon-climate', 'front', 3]]);
  });

  it('reads an actor\'s spend, tokens and steps, words its state, and keeps what it says', () => {
    const porto = v.actors[1]!;
    const wire = TEAM.actors[1]!;
    expect(porto).toMatchObject({
      kind: 'agent', instanced: false, tone: 'neutral', state: 'Idle',
      own: wire.spend!.own_micros, inclusive: wire.spend!.inclusive_micros, calls: wire.spend!.calls,
      tokens: { input: wire.spend!.tokens_in, output: wire.spend!.tokens_out }, steps: wire.spend!.steps,
      says: { status: 'reported', summary: 'Get climate data for Porto in spring' },
      lastStep: wire.last!.session_step, lastAt: wire.last!.at,
      // the tail's sent count is the outbox; this capture predates the row's inbox count, so it is absent
      outbox: wire.traffic!.sent,
    });
    expect(porto.inbox).toBeUndefined();
    expect(porto.recent.map((r) => [r.step, r.head])).toEqual([[5, 'turn 1, step 2 (final)'], [4, 'turn 1, step 1']]);
    expect(porto.recent[1]).toMatchObject({ detail: 'consumed 1 message', cost: wire.recent![1]!.cost_micros });
  });

  it('keys an actor whose name repeats by its parent (market-day\'s `stock` lookups, one under each case): rows, parents, flows', () => {
    const [front, porto, lisbon] = [TEAM.actors[0]!, TEAM.actors[1]!, TEAM.actors[2]!];
    const stockA = { ...porto, id: 'k-a', name: 'stock', parent_id: porto.id };
    const stockB = { ...lisbon, id: 'k-b', name: 'stock', parent_id: lisbon.id };
    const probe = { ...lisbon, id: 'k-c', name: 'probe', parent_id: stockB.id };
    const w: WireSessionTopology = {
      ...TEAM, actors: [front, { ...porto, name: 'case-a' }, { ...lisbon, name: 'case-b' }, stockA, stockB, probe],
      flows: [{ from: probe.id, to: stockB.id, count: 1, per_minute: 0.1, kinds: { child_report: 1 } }],
    };
    const v2 = sessionTopologyOf(w);
    expect(v2.actors.map((x) => [x.name, x.parent])).toEqual([
      ['front', undefined], ['case-a', 'front'], ['case-b', 'front'], ['stock (case-a)', 'case-a'], ['stock (case-b)', 'case-b'], ['probe', 'stock (case-b)'],
    ]);
    expect(v2.flows[0]).toMatchObject({ from: 'probe', to: 'stock (case-b)' });
    // the definition, for the graph's groups
    expect(v2.actors[3]!.definition).toBe(porto.definition);
  });

  it('names the flows\' ends, the outside as null, and the entry by its actor', () => {
    expect(v.entry).toEqual({ actor: 'front', ingress: 'latest' });
    expect(v.flows[0]).toMatchObject({ from: null, to: 'front', count: 2, kinds: { boot: 1, user_msg: 1 } });
    expect(v.flows.find((f) => f.from === 'porto-climate')).toMatchObject({ to: 'front', kinds: { child_report: 1 } });
    expect(v.edges).toEqual([]);
  });

  it('keeps the session\'s money and steps for the totals and the Stand', () => {
    expect(v.spend).toEqual({ spent: TEAM.spend!.spent_micros, cap: TEAM.spend!.budget_micros });
    expect(v.steps).toEqual({ count: TEAM.steps!.count });
  });
});

describe('the topology\'s row of an actor for a ledger reader', () => {
  it('carries what waits in its inbox (the row the actor\'s view repeats, captured beside it)', () => {
    const row = (portoJson as unknown as WireSessionActorView).actor;
    expect(row.inbox).toEqual({ waiting: 0 });
    expect(topologyActorOf(row, new Map(), new Map()).inbox).toBe(0);
    // a row without it (a participant's, or this older capture's) has none
    expect(topologyActorOf(TEAM.actors[1]!, new Map(), new Map()).inbox).toBeUndefined();
  });
});
