// The kit's copy of the graph model's helpers and the layered layout, with the
// retired console's tests (features/topology/topology.test.ts) moved alongside: the
// helpers as they were, the layout's on graphs built by hand (the old tests
// built them from a manifest through buildGraph, which stayed behind).
import { describe, expect, it } from 'vitest';
import { FOREST_ID, attachFlows, durationMs, fmtPerMinute, gatewayId, tapLabel, wakeCaption, type EdgeKind, type NodeKind, type TopoEdge, type TopoGraph, type TopoNode } from '../graph';
import { layout, overlaps } from '../layout';

const node = (id: string, kind: NodeKind, extra: Partial<TopoNode> = {}): TopoNode => ({
  id, kind, label: id, root: kind === 'root' || kind === 'supervisor', entry: false, observer: false, modules: [], notes: [], ...extra,
});
const edge = (kind: EdgeKind, from: string, to: string): TopoEdge => ({ id: `${kind}:${from}>${to}`, kind, from, to, badges: [] });
const graph = (nodes: TopoNode[], edges: TopoEdge[], groups: TopoGraph['groups'] = []): TopoGraph => ({ app: 't', nodes, edges, groups, imports: [], live: false });

describe('helpers', () => {
  it('reads durations', () => {
    expect(durationMs('300ms')).toBe(300);
    expect(durationMs('1m30s')).toBe(90_000);
    expect(durationMs(250)).toBe(250);
    expect(durationMs('soon')).toBeNaN();
  });
  it('captions a custom wake', () => {
    expect(wakeCaption({ on: ['user_message'], batch: { count: 10, within: '10s' }, onNewMessage: 'interrupt' })).toBe('wake on user_message · batch 10/10s · interrupt');
    expect(wakeCaption({ policy: 'join' })).toBe('wake join');
    expect(wakeCaption(undefined)).toBeUndefined();
  });
  it('labels a tap that names no kinds as the defaults, and honors legacy kinds', () => {
    expect(tapLabel({ source: 'a' })).toBe('defaults');
    expect(tapLabel({ source: 'a', kinds: ['reply'] })).toBe('out:reply');
  });
  it('writes messages a minute, a trickle as <0.1', () => {
    expect(fmtPerMinute(2.5)).toBe('2.5/min');
    expect(fmtPerMinute(14.2)).toBe('14/min');
    expect(fmtPerMinute(0.04)).toBe('<0.1/min');
  });
  it('lays flows on the edges: the outside\'s on the gateway, a pair\'s on its declared edge either way, else a flow edge', () => {
    const nodes = [node('a', 'root', { entry: true }), node('b', 'actor'), node('c', 'actor'), node(gatewayId(0), 'gateway')];
    const edges = [edge('fronts', gatewayId(0), 'a'), edge('spawns', 'a', 'b'), edge('spawns', 'a', 'c')];
    attachFlows(nodes, edges, [
      { from: '*outside', to: 'a', count: 3, perMinute: 1, kinds: { user_message: 3 } },
      { from: 'b', to: 'a', count: 2, perMinute: 0.5, kinds: { report: 2 } },
      { from: 'b', to: 'c', count: 1, perMinute: 0.2, kinds: { ask: 1 } },
    ]);
    expect(edges.find((e) => e.kind === 'fronts')!.flow).toMatchObject({ count: 3, perMinute: 1 });
    expect(edges.find((e) => e.id === 'spawns:a>b')!.flow).toMatchObject({ count: 2, perMinute: 0.5 });
    expect(edges.find((e) => e.kind === 'flow')).toMatchObject({ from: 'b', to: 'c', flow: { count: 1 } });
  });
});

describe('layout', () => {
  const assertNoOverlap = (l: ReturnType<typeof layout>) => {
    const ns = [...l.nodes.values()];
    for (let i = 0; i < ns.length; i++) {
      for (let j = i + 1; j < ns.length; j++) {
        expect(overlaps(ns[i]!, ns[j]!), `${ns[i]!.node.id} overlaps ${ns[j]!.node.id}`).toBe(false);
      }
    }
  };

  // A care-like app: the entry `front` spawns researchers and analysts into a
  // peer group, `observer` taps front, the supervisor taps the whole forest, and a
  // gateway fronts `front`.
  const care = graph(
    [
      node('front', 'root', { entry: true, wake: 'wake chat', notes: [{ key: 'tone', scope: 'shared' }] }),
      node('observer', 'root', { observer: true }),
      node('supervisor', 'supervisor', { observer: true, supervisorMode: 'heal' }),
      node('researcher', 'template'),
      node('analyst', 'template'),
      node(FOREST_ID, 'forest', { root: false }),
      node(gatewayId(0), 'gateway', { root: false }),
    ],
    [
      edge('spawns', 'front', 'researcher'), edge('spawns', 'front', 'analyst'), edge('spawns', 'analyst', 'researcher'),
      edge('taps', 'observer', 'front'), edge('taps', 'supervisor', FOREST_ID), edge('fronts', gatewayId(0), 'front'),
    ],
    [{ id: 'peers:front:lab', label: 'lab', parent: 'front', members: ['researcher', 'analyst'] }],
  );

  it('places the care app without overlaps, in its rows', () => {
    const l = layout(care);
    const at = (id: string) => l.nodes.get(id)!;
    assertNoOverlap(l);
    expect(l.nodes.size).toBe(care.nodes.length);
    // gateway above the entry, the entry above what it spawns
    expect(at('*gw0').y + at('*gw0').h).toBeLessThan(at('front').y);
    expect(at('front').y + at('front').h).toBeLessThan(at('researcher').y);
    expect(at('front').y + at('front').h).toBeLessThan(at('analyst').y);
    // the gateway sits over the root it fronts
    expect(at('*gw0').x + at('*gw0').w / 2).toBeCloseTo(at('front').x + at('front').w / 2);
    // the front is centered over its children's span
    const kids = [at('researcher'), at('analyst')];
    const span = (Math.min(...kids.map((k) => k.x)) + Math.max(...kids.map((k) => k.x + k.w))) / 2;
    expect(at('front').x + at('front').w / 2).toBeCloseTo(span);
    // observers in a right rail, the observer aligned to its source's row
    expect(at('observer').x).toBeGreaterThan(Math.max(at('front').x + at('front').w, at('analyst').x + at('analyst').w));
    expect(at('observer').y).toBe(at('front').y);
    expect(at('supervisor').x).toBe(at('observer').x);
    // the forest at the bottom of everything
    const others = [...l.nodes.values()].filter((p) => p.node.id !== FOREST_ID);
    expect(at(FOREST_ID).y).toBeGreaterThan(Math.max(...others.map((p) => p.y + p.h)) - 1);
    // every edge was routed; a peer group brackets its members
    expect(l.edges).toHaveLength(care.edges.length);
    for (const e of l.edges) expect(e.path).toMatch(/^M[\d.-]+,[\d.-]+ C/);
    const grp = l.groups[0]!;
    for (const m of kids) expect(grp.x <= m.x && grp.y <= m.y && grp.x + grp.w >= m.x + m.w && grp.y + grp.h >= m.y + m.h).toBe(true);
  });

  it('keeps parents above children and nothing overlapping on a wide forest', () => {
    const spawns: [string, string][] = [
      ['a', 'a1'], ['a', 'a2'], ['a', 'a3'], ['a', 'shared'], ['b', 'b1'], ['b', 'shared'], ['watch', 'w1'],
      ['a1', 'a11'], ['a1', 'a12'], ['a1', 'a13'], ['a1', 'a14'], ['a2', 'a21'], ['shared', 'a1'], ['b1', 'b11'], ['b1', 'b12'], ['a12', 'a12'],
    ];
    const templates = ['a1', 'a2', 'a3', 'shared', 'b1', 'a11', 'a12', 'a13', 'a14', 'a21', 'b11', 'b12', 'w1', 'orphan1', 'orphan2'];
    const g = graph(
      [
        node('b', 'root', { entry: true }), node('a', 'root'), node('c', 'root'), node('watch', 'root', { observer: true }),
        ...templates.map((t) => node(t, 'template')),
        node(gatewayId(0), 'gateway', { root: false }), node(gatewayId(1), 'gateway', { root: false }), node(gatewayId(2), 'gateway', { root: false }), node(gatewayId(3), 'gateway', { root: false }),
      ],
      [
        ...spawns.map(([f, t]) => edge('spawns', f, t)),
        edge('taps', 'watch', 'a1'),
        edge('fronts', gatewayId(0), 'b'), edge('fronts', gatewayId(1), 'a'), edge('fronts', gatewayId(2), 'b'),
      ],
    );
    const l = layout(g);
    expect(l.nodes.size).toBe(g.nodes.length);
    assertNoOverlap(l);
    for (const [parent, child] of [['a', 'a1'], ['a1', 'a11'], ['a', 'shared'], ['b', 'b1'], ['b1', 'b12'], ['a2', 'a21'], ['watch', 'w1']]) {
      expect(l.nodes.get(child!)!.y, `${parent} above ${child}`).toBeGreaterThan(l.nodes.get(parent!)!.y + l.nodes.get(parent!)!.h);
    }
    // the shared template is placed once (under a, first reached)
    expect(l.nodes.get('shared')!.y).toBe(l.nodes.get('a1')!.y);
    // the entry is in the middle of the main roots
    const xs = ['a', 'b', 'c'].map((r) => l.nodes.get(r)!.x).sort((p, q) => p - q);
    expect(l.nodes.get('b')!.x).toBe(xs[1]);
    // gateways all in the top row
    const gws = [...l.nodes.values()].filter((p) => p.node.kind === 'gateway');
    expect(new Set(gws.map((p) => p.y)).size).toBe(1);
    expect(Math.min(...[...l.nodes.values()].filter((p) => p.node.kind !== 'gateway').map((p) => p.y))).toBeGreaterThan(gws[0]!.y + gws[0]!.h);
  });

  it('lays out an empty graph as nothing', () => {
    const l = layout(graph([], []));
    expect(l.nodes.size).toBe(0);
    expect(l.edges).toEqual([]);
  });

  it('bends two edges between one pair apart, whichever way each runs (the kit\'s fix)', () => {
    const g = graph(
      [node('a', 'root', { entry: true }), node('b', 'root', { observer: true })],
      [edge('binds', 'a', 'b'), edge('taps', 'b', 'a')],
    );
    const l = layout(g);
    const mids = l.edges.map((e) => e.labelY);
    // the two labels sit on either side of the chord, not on top of each other
    expect(Math.abs(mids[0]! - mids[1]!)).toBeGreaterThan(15);
  });
});
