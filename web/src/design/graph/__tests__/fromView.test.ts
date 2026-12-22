// view/topology as the graph the Topology page draws: an actor a node, a
// child under its parent, the ingress fronting the entry, the peer binding
// and the subscription as edges, the flows on them; and the shape, which the
// live overlay does not change.
import { describe, expect, it } from 'vitest';
import { graphOf, shapeOf } from '../fromView';
import { OUTSIDE_ID } from '../graph';
import { layout } from '../layout';
import { liveMock, sessionOverviewView, tick } from '../../data/mock/session';
import { topologyViewOf } from '../../data/mock/topology';
import { SESSION } from '../../story/pages/session-fixture';

const view = topologyViewOf(sessionOverviewView());
const g = graphOf(view);
const node = (id: string) => g.nodes.find((n) => n.id === id)!;
const edge = (id: string) => g.edges.find((e) => e.id === id)!;

describe('graphOf', () => {
  it('makes a node per actor, roots and children, and the ingress', () => {
    expect(g.nodes.map((n) => [n.id, n.kind])).toEqual([
      ['front', 'root'], ['triage', 'actor'], ['lookup-order', 'actor'], ['draft-reply', 'actor'], ['archivist', 'root'], ['*gw0', 'gateway'],
    ]);
    expect(node('front').entry).toBe(true);
    // the subscriber is an observer: the layout's right rail
    expect(node('archivist').observer).toBe(true);
    expect(node('*gw0').label).toBe('ingress latest');
    expect(g.live).toBe(true);
  });

  it('carries the view\'s facts for the box: kind, instanced, lane, state, needs and spend', () => {
    expect(node('front').actor).toMatchObject({ kind: 'agent', instanced: true, lane: 1, tone: 'live', state: 'Running', doing: 'turn 5', own: 1200, inclusive: 2300, steps: 23 });
    expect(node('lookup-order').actor).toMatchObject({ kind: 'actor', tone: 'warn', needs: 'held' });
    expect(node('draft-reply').actor).toMatchObject({ tone: 'bad', needs: 'failed' });
    expect(node('front').live).toMatchObject({ state: 'running', active: 1, spentMicros: 2300 });
    expect(node('archivist').live).toMatchObject({ state: 'closed', active: 0 });
    expect(node('*gw0').actor).toBeUndefined();
  });

  it('draws the parent edges as spawns, the subscription as taps, the peer binding as binds, the ingress as fronts', () => {
    expect(g.edges.map((e) => [e.kind, e.from, e.to])).toEqual(expect.arrayContaining([
      ['spawns', 'front', 'triage'], ['spawns', 'front', 'lookup-order'], ['spawns', 'front', 'draft-reply'],
      ['taps', 'archivist', 'front'], ['binds', 'front', 'archivist'], ['fronts', '*gw0', 'front'],
    ]));
    expect(edge('taps:archivist>front').label).toBe('outbox');
    expect(edge('binds:front>archivist').label).toBe('@root:archivist');
    // a child edge is active while the child is running or waiting
    expect(edge('spawns:front>lookup-order').active).toBe(true);
    expect(edge('spawns:front>triage').active).toBe(false);
  });

  it('lays the flows on the edges: the outside\'s on the ingress, a pair\'s on its edge, siblings on a flow edge of their own', () => {
    expect(view.flows.find((f) => f.from === null)).toMatchObject({ to: 'front', count: 6 });
    // in 6 and out 9 on the ingress
    expect(edge('fronts:*gw0>front').flow).toMatchObject({ count: 15 });
    expect(edge('fronts:*gw0>front').flow!.kinds.map((k) => [k.from, k.to, k.kind])).toEqual([[OUTSIDE_ID, 'front', 'user_message'], ['front', OUTSIDE_ID, 'reply']]);
    expect(edge('spawns:front>triage').flow).toMatchObject({ count: 5 });
    // triage handed lookup-order a request: nothing declared connects them
    expect(g.edges.find((e) => e.kind === 'flow')).toMatchObject({ from: 'triage', to: 'lookup-order', flow: { count: 1 } });
    for (const e of g.edges.filter((x) => x.flow)) expect(e.flow!.perMinute).toBeGreaterThan(0);
  });

  it('lays out with no box on another', () => {
    const l = layout(g);
    expect(l.nodes.size).toBe(g.nodes.length);
    expect(l.edges).toHaveLength(g.edges.length);
  });

  it('a live tick changes the overlay, not the shape: the layout holds', () => {
    const rnd = () => 0.5;
    const grown = graphOf(topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 20_000, rnd).view));
    expect(shapeOf(grown)).toBe(shapeOf(g));
    expect(grown.nodes.find((n) => n.id === 'front')!.actor!.steps).toBeGreaterThan(node('front').actor!.steps);
    expect(grown.edges.find((e) => e.kind === 'fronts')!.flow!.count).toBeGreaterThan(edge('fronts:*gw0>front').flow!.count);
  });

  it('a new actor changes the shape', () => {
    const more = graphOf({ ...view, actors: [...view.actors, { ...view.actors[1]!, name: 'second-triage' }] });
    expect(shapeOf(more)).not.toBe(shapeOf(g));
  });

  it('carries what the agent says and a retry for the box, the read\'s time for the retry\'s clock, and keeps the shape', () => {
    expect(g.asOf).toBe(view.asOf);
    expect(node('front').actor!.says).toBe('checking with the carrier for A-20481');
    expect(node('front').actor!.doing).toBe('turn 5');
    const rnd = () => 0.99;
    const retrying = graphOf(topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 9_000, rnd).view));
    const triage = retrying.nodes.find((n) => n.id === 'triage')!;
    expect(triage.actor!.retry).toMatchObject({ attempt: 1, of: 5, exhausted: false });
    expect(triage.live!.state).toBe('retrying');
    expect(shapeOf(retrying)).toBe(shapeOf(g));
  });
});
