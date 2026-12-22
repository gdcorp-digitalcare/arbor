// Repeated siblings folded into groups (group.ts), on a graph shaped like cli's market day: a desk that spawned
// eight cases and eight carts, each case a `stock` and a `shipping` lookup, and roots that bind each other.
import { describe, expect, it } from 'vitest';
import type { NodeActor, TopoEdge, TopoGraph, TopoNode } from '../graph';
import { collapseRepeats } from '../group';
import { layout, overlaps, WRAP_AT } from '../layout';

const actor = (definition: string, extra: Partial<NodeActor> = {}): NodeActor => ({ kind: 'agent', instanced: false, lane: 1, tone: 'neutral', state: 'Closed', own: 0, inclusive: 100, steps: 2, definition, ...extra });
const node = (id: string, label: string, definition: string, extra: Partial<TopoNode> = {}, a: Partial<NodeActor> = {}): TopoNode => ({
  id, kind: 'actor', label, root: false, entry: false, observer: false, modules: [], notes: [], actor: actor(definition, a), ...extra,
});
const root = (id: string, extra: Partial<TopoNode> = {}): TopoNode => node(id, id, id, { kind: 'root', root: true, ...extra }, { state: 'Idle' });
const spawn = (from: string, to: string): TopoEdge => ({ id: `spawns:${from}>${to}`, kind: 'spawns', from, to, badges: [] });

/** The market day: `live` names cases still running. */
function market(live: string[] = []): TopoGraph {
  const nodes: TopoNode[] = [root('desk', { entry: true, binds: ['audit'] }), root('audit')];
  const edges: TopoEdge[] = [{ id: 'binds:desk>audit', kind: 'binds', from: 'desk', to: 'audit', badges: [] }];
  for (let i = 1; i <= 8; i++) {
    const tone = live.includes(`case-p${i}`) ? { tone: 'live' as const, state: 'Running' } : {};
    nodes.push(node(`case-p${i}`, `case-p${i}`, 'case', { binds: ['audit'] }, tone), node(`cart-p${i}`, `cart-p${i}`, 'cart'));
    nodes.push(node(`s${i}`, 'stock', 'lookup'), node(`h${i}`, 'shipping', 'lookup'));
    edges.push(spawn('desk', `case-p${i}`), spawn('desk', `cart-p${i}`), spawn(`case-p${i}`, `s${i}`), spawn(`case-p${i}`, `h${i}`));
    edges.push({ id: `binds:case-p${i}>audit`, kind: 'binds', from: `case-p${i}`, to: 'audit', badges: [] });
    edges.push({ id: `flow:case-p${i}|cart-p${i}`, kind: 'flow', from: `case-p${i}`, to: `cart-p${i}`, badges: [], flow: { count: 2, perMinute: 0.5, kinds: [{ from: `case-p${i}`, to: `cart-p${i}`, kind: 'add', count: 2 }] } });
  }
  return { app: 'market-day', nodes, edges, groups: [], imports: [], live: true };
}

describe('collapseRepeats', () => {
  it('folds a parent\'s siblings of one definition into a group, and their children by the name they share', () => {
    const g = collapseRepeats(market());
    expect(g.nodes.map((n) => n.label)).toEqual(['desk', 'audit', 'case × 8', 'cart × 8', 'stock × 8', 'shipping × 8']);
    const cases = g.nodes.find((n) => n.label === 'case × 8')!;
    expect(cases).toMatchObject({ id: 'group:desk>case', kind: 'group', binds: ['audit'] });
    expect(cases.group).toMatchObject({ key: 'desk>case', name: 'case', definition: 'case', states: [['closed', 8]], inclusive: 800, steps: 16 });
    expect(cases.group!.members).toEqual(['case-p1', 'case-p2', 'case-p3', 'case-p4', 'case-p5', 'case-p6', 'case-p7', 'case-p8']);
    expect(g.nodes.find((n) => n.label === 'stock × 8')!.group).toMatchObject({ key: 'desk>case>lookup:stock', name: 'stock', definition: 'lookup' });
  });

  it('follows the edges to their groups: one spawn edge a pair, one binding, the flows summed', () => {
    const g = collapseRepeats(market());
    expect(g.edges.filter((e) => e.kind === 'spawns').map((e) => `${e.from}>${e.to}`)).toEqual([
      'desk>group:desk>case', 'desk>group:desk>cart', 'group:desk>case>group:desk>case>lookup:stock', 'group:desk>case>group:desk>case>lookup:shipping',
    ]);
    expect(g.edges.filter((e) => e.kind === 'binds').map((e) => `${e.from}>${e.to}`)).toEqual(['desk>audit', 'group:desk>case>audit']);
    const flow = g.edges.find((e) => e.kind === 'flow')!;
    expect(flow).toMatchObject({ from: 'group:desk>case', to: 'group:desk>cart', flow: { count: 16, perMinute: 4 } });
    // the flow's kinds name the groups, not the members gone from the drawing
    expect(new Set(flow.flow!.kinds.map((k) => `${k.from}>${k.to}`))).toEqual(new Set(['group:desk>case>group:desk>cart']));
  });

  it('never folds in a member that needs a look: a running case stays its own box beside its group', () => {
    const g = collapseRepeats(market(['case-p3']));
    expect(g.nodes.find((n) => n.id === 'case-p3')).toBeTruthy();
    expect(g.nodes.find((n) => n.label === 'case × 7')!.group!.members).not.toContain('case-p3');
    // its lookups are its own, under it, too few to fold
    expect(g.edges.filter((e) => e.kind === 'spawns' && e.from === 'case-p3').map((e) => e.to)).toEqual(['s3', 'h3']);
  });

  it('leaves fewer than three alone, and an opened group drawn whole, framed, its members side by side', () => {
    const two = market();
    two.nodes = two.nodes.filter((n) => !/^(case|cart)-p[3-8]$|^[sh][3-8]$/.test(n.id));
    two.edges = two.edges.filter((e) => two.nodes.some((n) => n.id === e.from) && two.nodes.some((n) => n.id === e.to));
    expect(collapseRepeats(two)).toBe(two);

    const g = collapseRepeats(market(), new Set(['desk>case']));
    expect(g.nodes.filter((n) => n.id.startsWith('case-p'))).toHaveLength(8);
    expect(g.groups).toEqual([{ id: 'desk>case', label: 'case × 8', parent: 'desk', members: ['case-p1', 'case-p2', 'case-p3', 'case-p4', 'case-p5', 'case-p6', 'case-p7', 'case-p8'] }]);
    // each case's two lookups are too few to fold; the carts still fold
    expect(g.nodes.map((n) => n.label)).toContain('cart × 8');
    expect(g.nodes.filter((n) => n.label === 'stock')).toHaveLength(8);
    const kids = g.edges.filter((e) => e.kind === 'spawns' && e.from === 'desk').map((e) => e.to);
    expect(kids.slice(0, 8)).toEqual(g.groups[0]!.members);
  });
});

describe('the layout of a crowd', () => {
  it(`wraps more than ${WRAP_AT} children into rows of four, each spawn a trunk, a bus and a drop, nothing overlapping`, () => {
    const g = collapseRepeats(market(), new Set(['desk>case']));
    const l = layout(g);
    const ys = new Set(g.groups[0]!.members.map((m) => l.nodes.get(m)!.y));
    expect(ys.size).toBe(2);
    const desk = l.nodes.get('desk')!;
    for (const m of g.groups[0]!.members) {
      const e = l.edges.find((x) => x.edge.from === 'desk' && x.edge.to === m)!;
      // down from the desk's middle, along, and down to the case
      expect(e.path).toMatch(new RegExp(`^M${desk.x + desk.w / 2},${desk.y + desk.h} V[\\d.]+ H[\\d.]+ V[\\d.]+$`));
    }
    const ns = [...l.nodes.values()];
    for (let i = 0; i < ns.length; i++) for (let j = i + 1; j < ns.length; j++) expect(overlaps(ns[i]!, ns[j]!), `${ns[i]!.node.id} overlaps ${ns[j]!.node.id}`).toBe(false);
    // the frame holds the cases and their lookups, and not the carts' group
    const frame = l.groups[0]!;
    const inside = (id: string) => { const p = l.nodes.get(id)!; return frame.x <= p.x && frame.y <= p.y && frame.x + frame.w >= p.x + p.w && frame.y + frame.h >= p.y + p.h; };
    expect(['case-p1', 'case-p8', 's1', 'h8'].every(inside)).toBe(true);
    expect(inside('group:desk>cart')).toBe(false);
  });

  it('puts more than three roots with nothing under them in a grid right of the trees, not one wide row', () => {
    const g = collapseRepeats(market());
    for (const r of ['staffroom', 'clock', 'inventory', 'queue', 'scribe', 'orders']) g.nodes.push(root(r));
    const l = layout(g);
    const leaves = ['audit', 'staffroom', 'clock', 'inventory', 'queue', 'scribe', 'orders'].map((r) => l.nodes.get(r)!);
    expect(new Set(leaves.map((p) => p.y)).size).toBe(2);
    expect(Math.min(...leaves.map((p) => p.x))).toBeGreaterThan(l.nodes.get('group:desk>cart')!.x);
    // the drawing is wider than tall by less than eight roots in a row would make it
    expect(l.width).toBeLessThan(8 * 196 + 7 * 28 + 2 * 24);
  });
});
