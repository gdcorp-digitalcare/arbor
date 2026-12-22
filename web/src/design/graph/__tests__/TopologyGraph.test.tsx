// The graph as an operator meets it: a box per node with its kind mark, name
// and state; a hover card per node and per edge; a click on an actor (not the
// ingress) handed to the caller, by the pointer or the keyboard; the view's
// three buttons; a live re-render that keeps every box where it was.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { TopologyGraph } from '../TopologyGraph';
import { graphOf } from '../fromView';
import { collapseRepeats } from '../group';
import type { TopoEdge, TopoGraph, TopoNode } from '../graph';
import { liveMock, sessionOverviewView, tick } from '../../data/mock/session';
import { topologyViewOf } from '../../data/mock/topology';
import { SESSION } from '../../story/pages/session-fixture';

const graph = () => graphOf(topologyViewOf(sessionOverviewView()));
const box = (c: HTMLElement, id: string) => c.querySelector(`[data-node="${id}"]`) as SVGGElement;

describe('TopologyGraph', () => {
  it('draws a box per node: the kind mark, the name and the state; the ingress by its name', () => {
    const { container } = render(<TopologyGraph graph={graph()} label="the topology" />);
    expect(screen.getByRole('group', { name: 'the topology' })).toBeTruthy();
    const front = box(container, 'front');
    expect(within(front as unknown as HTMLElement).getByRole('img', { name: 'instanced agent' })).toBeTruthy();
    expect(within(front as unknown as HTMLElement).getByText('front')).toBeTruthy();
    expect(within(front as unknown as HTMLElement).getByText('Running')).toBeTruthy();
    expect(front.textContent).toMatch(/\$0\.0023 · \d+(\.\d)?\/min/);
    // a waiting and a failed actor carry their tone (their box's edge)
    expect(box(container, 'lookup-order').getAttribute('data-tone')).toBe('warn');
    expect(box(container, 'draft-reply').getAttribute('data-tone')).toBe('bad');
    expect(box(container, '*gw0').textContent).toBe('ingresslatest');
    // an edge a path with its arrow; the flow edge in its kind
    expect(container.querySelectorAll('[data-edge]')).toHaveLength(graph().edges.length);
    expect(container.querySelector('[data-edge][data-kind="flow"]')).toBeTruthy();
  });

  it('a node\'s hover card: its name, kind, state, spend, steps and messages a minute; its neighbours stay, the rest dims', () => {
    const { container } = render(<TopologyGraph graph={graph()} label="the topology" />);
    fireEvent.mouseEnter(box(container, 'lookup-order'));
    const card = screen.getByRole('tooltip');
    expect(within(card).getByText('lookup-order')).toBeTruthy();
    expect(within(card).getByText('actor')).toBeTruthy();
    expect(within(card).getByText('Waiting on approval')).toBeTruthy();
    expect(within(card).getByText('lookup_order, held for approval')).toBeTruthy();
    expect(within(card).getByText('$0.0003 own · $0.0003 inclusive')).toBeTruthy();
    expect(within(card).getByText(/^3 · \d+(\.\d)?\/min$/)).toBeTruthy();
    expect(within(card).getByText('front')).toBeTruthy();
    // front (its parent) and triage (it messaged it) stay; archivist dims
    expect(box(container, 'front').hasAttribute('data-dim')).toBe(false);
    expect(box(container, 'triage').hasAttribute('data-dim')).toBe(false);
    expect(box(container, 'archivist').hasAttribute('data-dim')).toBe(true);
    fireEvent.mouseLeave(box(container, 'lookup-order'));
    expect(screen.queryByRole('tooltip')).toBeNull();
  });

  it('an edge\'s hover card: its kind, its ends, what it is and its messages by kind', () => {
    const { container } = render(<TopologyGraph graph={graph()} label="the topology" />);
    fireEvent.mouseEnter(container.querySelector('[data-edge="fronts:*gw0>front"]')!);
    const card = screen.getByRole('tooltip');
    expect(within(card).getByText('ingress')).toBeTruthy();
    expect(within(card).getByText('ingress latest → front')).toBeTruthy();
    expect(within(card).getByText(/^15 messages · /)).toBeTruthy();
    expect(within(card).getByText('user_message')).toBeTruthy();
    expect(within(card).getByText('reply')).toBeTruthy();
  });

  it('a click on an actor is the caller\'s, by the pointer or the keyboard; the ingress is not clickable', () => {
    const onNodeClick = vi.fn();
    const { container } = render(<TopologyGraph graph={graph()} label="the topology" onNodeClick={onNodeClick} />);
    fireEvent.click(box(container, 'triage'));
    expect(onNodeClick).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'triage' }));
    fireEvent.keyDown(screen.getByRole('button', { name: /^archivist, relay, Closed/ }), { key: 'Enter' });
    expect(onNodeClick).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'archivist' }));
    fireEvent.click(box(container, '*gw0'));
    expect(onNodeClick).toHaveBeenCalledTimes(2);
    expect(box(container, '*gw0').getAttribute('role')).toBe('img');
  });

  it('the view\'s buttons: zoom in, zoom out and fit, and no export', () => {
    render(<TopologyGraph graph={graph()} label="the topology" />);
    expect(screen.getAllByRole('button').filter((b) => b.tagName === 'BUTTON').map((b) => b.getAttribute('aria-label'))).toEqual(['Zoom in', 'Zoom out', 'Fit']);
    const g = () => screen.getByRole('group', { name: 'the topology' }).querySelector(':scope > g')!.getAttribute('transform');
    const before = g();
    fireEvent.click(screen.getByRole('button', { name: 'Zoom in' }));
    expect(g()).not.toBe(before);
  });

  it('live: a tick redraws the overlay in place, every box where it was', () => {
    const rnd = () => 0.5;
    const { container, rerender } = render(<TopologyGraph graph={graph()} label="the topology" />);
    const places = () => Array.from(container.querySelectorAll('[data-node] > rect'), (r) => `${r.getAttribute('x')},${r.getAttribute('y')}`);
    const before = places();
    const spendBefore = box(container, 'front').textContent;
    const grown = graphOf(topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 20_000, rnd).view));
    rerender(<TopologyGraph graph={grown} label="the topology" />);
    expect(places()).toEqual(before);
    expect(box(container, 'front').textContent).not.toBe(spendBefore);
  });

  it('a group: one box for repeated siblings, its states and sums; a click opens it, the frame\'s head folds it back; peers on a stub line', () => {
    const n = (id: string, def: string, extra: Partial<TopoNode> = {}): TopoNode => ({
      id, kind: 'actor', label: id, root: false, entry: false, observer: false, modules: [], notes: [],
      actor: { kind: 'agent', instanced: false, lane: 1, tone: 'neutral', state: 'Closed', own: 0, inclusive: 1500, steps: 3, definition: def }, ...extra,
    });
    const nodes = [n('desk', 'desk', { kind: 'root', root: true, entry: true, binds: ['audit', 'orders', 'queue'] }), n('audit', 'audit', { kind: 'root', root: true })];
    const edges: TopoEdge[] = [{ id: 'binds:desk>audit', kind: 'binds', from: 'desk', to: 'audit', badges: [] }];
    for (let i = 1; i <= 4; i++) { nodes.push(n(`case-${i}`, 'case')); edges.push({ id: `spawns:desk>case-${i}`, kind: 'spawns', from: 'desk', to: `case-${i}`, badges: [] }); }
    const base: TopoGraph = { app: 't', nodes, edges, groups: [], imports: [], live: true };
    const onToggleGroup = vi.fn();
    const { container, rerender } = render(<TopologyGraph graph={collapseRepeats(base)} label="the topology" onToggleGroup={onToggleGroup} />);
    const group = box(container, 'group:desk>case');
    expect(group.getAttribute('data-kind')).toBe('group');
    expect(group.textContent).toBe('case × 44 closed$0.0060 · 12 steps');
    fireEvent.click(group);
    expect(onToggleGroup).toHaveBeenLastCalledWith('desk>case');
    fireEvent.keyDown(screen.getByRole('button', { name: 'case × 4, 4 closed; show them' }), { key: 'Enter' });
    expect(onToggleGroup).toHaveBeenCalledTimes(2);
    // the peers it binds on a line of its own; the binding's line drawn only while it is hot
    expect(box(container, 'desk').textContent).toContain('binds audit, orders +1');
    const bind = container.querySelector('[data-edge="binds:desk>audit"]')!;
    expect(bind.hasAttribute('data-hot')).toBe(false);
    fireEvent.mouseEnter(box(container, 'desk'));
    expect(bind.hasAttribute('data-hot')).toBe(true);
    fireEvent.mouseLeave(box(container, 'desk'));
    // opened: the members drawn, framed, and the frame's head folds them back
    rerender(<TopologyGraph graph={collapseRepeats(base, new Set(['desk>case']))} label="the topology" onToggleGroup={onToggleGroup} />);
    expect(box(container, 'case-1')).toBeTruthy();
    expect(container.querySelector('[data-group="desk>case"]')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Hide case × 4' }));
    expect(onToggleGroup).toHaveBeenLastCalledWith('desk>case');
  });

  it('says so where there are no nodes', () => {
    render(<TopologyGraph graph={{ app: 'e', nodes: [], edges: [], groups: [], imports: [], live: false }} label="the topology" empty="no actors yet" />);
    expect(screen.getByText('no actors yet')).toBeTruthy();
    expect(screen.queryByRole('button')).toBeNull();
  });
});
