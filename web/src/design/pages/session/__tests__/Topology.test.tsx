// The session's Topology as an operator meets it: on the mock, the session's
// head (as the Overview's: the eyebrow naming the page, facts, labels, no
// action bar; the page's cyanotype plate at its right), the tally, the graph (a node opens the row's
// drawer), the tree as a table in its reading order with its totals, the
// edges; a row's drawer by its ?peek=; on the API source, the tree a real
// node's view/topology gives.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import teamJson from '../../../data/api/__fixtures__/session-topology-team.json';
import marketEarlier from '../../../data/api/__fixtures__/market-day-topology.json';
import marketLater from '../../../data/api/__fixtures__/market-day-topology-later.json';
import { sessionTopologyOf } from '../../../data/api/topology';
import type { WireSessionTopology } from '../../../data/api/wire';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { Topology, TopologyBody } from '../Topology';
import { tallyLine } from '../tree';
import { liveMock, resetLiveMocks, sessionOverviewView, tick, withRetry } from '../../../data/mock/session';
import { topologyViewOf } from '../../../data/mock/topology';
import { SESSION } from '../../../story/pages/session-fixture';
import type { SessionTopologyView } from '../../../data/topologyViews';

const team = teamJson as unknown as WireSessionTopology;
const stubNode = (body: unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));


function renderAt(search: string, id = SESSION.id, app = SESSION.app) {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${app}/sessions/${id}/topology${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><Topology app={app} id={id} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: SessionTopologyView, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.app}/sessions/${view.head.id}/topology${search}` });
  return render(<Router hook={hook} searchHook={searchHook}><TopologyBody view={view} /></Router>);
}

const view = () => topologyViewOf(sessionOverviewView());

describe('Topology on the mock', () => {
  beforeEach(() => resetLiveMocks());

  it('the head is the session\'s, as on the Overview: the eyebrow naming the page, the name, the id tag, the state, the fact line, the labels; no action bar', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Topology');
    expect(within(header).getByText('0ee431f0')).toBeTruthy();
    expect(within(header).getByText('Running')).toBeTruthy();
    // the fact line, from this view's own head (no second view read)
    const line = header.querySelector('p')!;
    expect(Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent))
      .toEqual(['support', 'revision r2', 'release 0.1.0-dev.1', 'ingress latest', 'partition default (many)', 'placed store-east', 'open 1m25s']);
    expect(within(header).getByLabelText('Labels').textContent).toMatch(/channel:web/);
    // no action bar: the page has no verbs of its own yet, and the lifecycle verbs are the Overview's; the head ends at the tags
    expect(within(header).queryByRole('group', { name: 'Session actions' })).toBeNull();
    expect(within(header).queryByRole('button', { name: 'Terminate' })).toBeNull();
    // the head's accent is the Topology's own plate (a branching Chordaria), decorative and never a link
    const plate = header.querySelector('[data-plate]')!;
    expect(plate.getAttribute('data-plate')).toBe('chordaria-flagelliformis');
    expect(plate.closest('a')).toBeNull();
  });

  it('no title row: the tally a quiet line directly above the graph, in the Overview\'s words, the roots after the actors', async () => {
    renderAt('?source=mock');
    const block = await screen.findByRole('region', { name: 'Topology' });
    expect(screen.queryByRole('heading', { level: 2, name: 'Topology' })).toBeNull();
    const tally = block.firstElementChild!;
    expect(tally.textContent).toBe('5 actors · 2 roots · 1 running · 1 done · 1 waiting · 1 failed · 1 closed');
    expect(tally.className).toMatch(/tertiary/);
    expect(tally.nextElementSibling!.querySelector('[role="group"]')).toBeTruthy();
  });

  it('the tally tells idle, closing and closed apart, though they share a tone (cli\'s market day: 40 counted closed with 8 idle)', () => {
    const n = (state: string, parent?: string) => ({ tone: 'neutral' as const, state, parent });
    expect(tallyLine([n('Idle'), n('Idle', 'a'), n('Closing', 'a'), n('Closed', 'a'), { tone: 'live', state: 'Running', parent: 'a' }], { roots: true }))
      .toBe('5 actors · 1 root · 2 idle · 1 closing · 1 closed · 1 running');
  });

  it('repeated siblings draw as one group in the graph, the tree still listing each; ?open= draws them, each by its key', () => {
    const v = view();
    const root = v.actors.find((a) => a.parent === undefined)!;
    const kid = v.actors.find((a) => a.parent === root.name)!;
    // four lookups named `stock`, each under its own case: keyed by its parent (keysOf)
    const cases = [1, 2, 3, 4].map((i) => ({ ...kid, name: `case-${i}`, definition: 'case', tone: 'neutral' as const, state: 'Closed', needs: undefined, retry: undefined, parent: root.name }));
    const stocks = [1, 2, 3, 4].map((i) => ({ ...kid, name: `stock (case-${i})`, definition: 'lookup', tone: 'neutral' as const, state: 'Closed', needs: undefined, retry: undefined, parent: `case-${i}` }));
    const crowd = { ...v, actors: [...v.actors, ...cases, ...stocks] };
    const { container, unmount } = renderView(crowd);
    expect(container.querySelector(`[data-node="group:${root.name}>case"]`)!.textContent).toMatch(/^case × 4/);
    expect(container.querySelector(`[data-node="group:${root.name}>case>lookup:stock"]`)!.textContent).toMatch(/^stock × 4/);
    expect([...container.querySelectorAll('[data-actor^="stock"]')].map((r) => r.getAttribute('data-actor'))).toEqual(['stock (case-1)', 'stock (case-2)', 'stock (case-3)', 'stock (case-4)']);
    unmount();
    const opened = renderView(crowd, `?open=${encodeURIComponent(`${root.name}>case`)}`);
    expect(opened.container.querySelector('[data-node="stock (case-3)"]')).toBeTruthy();
    expect(opened.container.querySelector('[data-group]')).toBeTruthy();
  });

  it('the dominant: the graph, and no card row (the tally and the totals say it)', async () => {
    renderAt('?source=mock');
    const block = await screen.findByRole('region', { name: 'Topology' });
    const graph = within(block).getByRole('group', { name: "support-main's actors and the edges between them" });
    expect(Array.from(graph.querySelectorAll('[data-node]'), (n) => n.getAttribute('data-node'))).toEqual(['front', 'triage', 'lookup-order', 'draft-reply', 'archivist', '*gw0']);
    expect(screen.queryByRole('region', { name: 'Actors at a glance' })).toBeNull();
  });

  it('the tree\'s foot: the session\'s totals, own and steps and boxes summed, the session\'s spend of its cap, its last step', () => {
    const v = view();
    renderView(v);
    const tree = screen.getByRole('region', { name: 'The tree' });
    const rows = tree.querySelectorAll('ul > li');
    const foot = rows[rows.length - 1] as HTMLElement;
    expect(foot.getAttribute('data-totals')).not.toBeNull();
    expect(foot.getAttribute('aria-label')).toBe('Session totals');
    const cells = Array.from(foot.children).slice(0, 8).map((c) => c.textContent);
    expect(cells).toEqual(['Session', '', '$0.0023', '$0.0023 of $0.1000', '36', '2', '19', expect.stringMatching(/^step 36 · /)]);
    // the cap after the spend, in the tertiary ink
    expect(within(foot.children[3] as HTMLElement).getByText(/of \$0\.1000/).className).toMatch(/tertiary/);
    // own is the rows' sum, not the session's spend
    expect(v.actors.reduce((t, a) => t + a.own, 0)).toBe(2300);
  });

  it('the tree: every actor in reading order, its kind, its name a link to its page, state, spend, steps, inbox and outbox, last step', async () => {
    renderAt('?source=mock');
    const tree = await screen.findByRole('region', { name: 'The tree' });
    const rows = Array.from(tree.querySelectorAll('li[data-actor]'));
    expect(rows.map((r) => r.getAttribute('data-actor'))).toEqual(['front', 'triage', 'lookup-order', 'draft-reply', 'archivist']);
    expect(rows.map((r) => within(r as HTMLElement).getAllByRole('img')[0]!.getAttribute('aria-label'))).toEqual(['instanced agent', 'agent', 'actor', 'agent', 'relay']);
    for (const r of rows) {
      const name = r.getAttribute('data-actor')!;
      expect(within(r as HTMLElement).getByRole('link', { name }).getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}/topology/actors/${name}$`));
    }
    // the children carry the branch; the roots do not
    expect(rows.map((r) => r.querySelector('[data-depth]') !== null)).toEqual([false, true, true, true, false]);
    const front = within(rows[0] as HTMLElement);
    expect(front.getByText('Running')).toBeTruthy();
    // the state cell's second line is what the agent says it is doing, in place of the kernel's `turn 5`
    expect(front.getByText('checking with the carrier for A-20481').className).toMatch(/tone-tertiary/);
    expect(front.queryByText('turn 5')).toBeNull();
    expect(front.getByText('$0.0012')).toBeTruthy();
    expect(front.getByText('$0.0023')).toBeTruthy();
    expect(front.getByText('23')).toBeTruthy();
    expect(front.getByText('14')).toBeTruthy();
    expect(front.getByText(/^step 36/)).toBeTruthy();
    expect(within(rows[4] as HTMLElement).getByText('no steps')).toBeTruthy();
  });

  it('the held and the failed rows carry the needs-me mark in their state cell; the others none', () => {
    renderView(view());
    const tree = screen.getByRole('region', { name: 'The tree' });
    const marks = Array.from(tree.querySelectorAll('li[data-actor]'), (r) => r.querySelector('[data-needs]')?.getAttribute('data-needs') ?? null);
    expect(marks).toEqual([null, null, 'held', 'failed', null]);
    const held = tree.querySelector('li[data-actor="lookup-order"] [data-needs]')!;
    expect(held.querySelector('svg.tabler-icon-hand-stop')).toBeTruthy();
    expect(tree.querySelector('li[data-actor="draft-reply"] [data-needs] svg.tabler-icon-alert-triangle')).toBeTruthy();
  });

  it('the edges beyond the tree: the peer binding and the subscription, a line each', () => {
    renderView(view());
    const edges = screen.getByRole('region', { name: 'Edges' });
    expect(within(edges).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'front→archivistpeer binding@root:archivist',
      'archivist→frontsubscribes tooutbox',
    ]);
  });

  it('there are no verbs on the page: the graph\'s zoom and fit are the view\'s, its nodes open drawers', async () => {
    renderAt('?source=mock');
    await screen.findByRole('region', { name: 'The tree' });
    // nothing but the id tag's copy control, where the clipboard exists, and the graph's view controls
    const buttons = screen.queryAllByRole('button').filter((b) => b.tagName === 'BUTTON').map((b) => b.getAttribute('aria-label') ?? b.textContent);
    expect(buttons.filter((n) => !n?.startsWith('Copy '))).toEqual(['Zoom in', 'Zoom out', 'Fit']);
  });

  it('a graph node opens the same drawer as its row', () => {
    renderView(view());
    fireEvent.click(screen.getByRole('button', { name: /^draft-reply, agent, Failed/ }));
    const drawer = screen.getByRole('dialog', { name: 'draft-reply' });
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(/\/topology\/actors\/draft-reply$/);
  });

  it('?peek=actor:<name> opens the actor\'s drawer: its kind and name, state, spend, steps, boxes, last five steps and Open page', () => {
    renderView(view(), '?peek=actor:front');
    const drawer = screen.getByRole('dialog', { name: 'front' });
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(new RegExp(`/topology/actors/front$`));
    expect(within(drawer).getByRole('img', { name: 'instanced agent' })).toBeTruthy();
    expect(within(drawer).getByText('Running')).toBeTruthy();
    expect(within(drawer).getByText('1 waiting')).toBeTruthy();
    expect(within(drawer).getByText('14 sent')).toBeTruthy();
    expect(within(drawer).getByText('12,000 in · 1,800 out')).toBeTruthy();
    const steps = within(drawer).getAllByRole('listitem');
    expect(steps.map((li) => li.querySelector('[data-step]')!.getAttribute('data-step'))).toEqual(['36', '34', '31', '26', '16']);
    expect(within(steps[0]!).getByRole('link', { name: 'step 36' }).getAttribute('href')).toMatch(/\/ledger\?step=36$/);
    // the drawer's only verb is Open page (and its close)
    expect(within(drawer).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Close']);
  });

  it('a row\'s click opens its drawer; a click on its name is the link\'s', () => {
    renderView(view());
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="lookup-order"]') as HTMLElement;
    fireEvent.click(within(row).getByText('Waiting on approval'));
    const drawer = screen.getByRole('dialog', { name: 'lookup-order' });
    expect(within(drawer).getByText('lookup_order, held for approval')).toBeTruthy();
    expect(within(drawer).getAllByRole('listitem').map((li) => li.querySelector('[data-step]')!.getAttribute('data-step'))).toEqual(['20', '18', '17']);
  });

  it('an actor that says nothing keeps the kernel\'s line under its state', () => {
    const v = view();
    renderView({ ...v, actors: v.actors.map((a) => (a.name === 'front' ? { ...a, says: undefined } : a)) });
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="front"]') as HTMLElement;
    expect(within(row).getByText('turn 5')).toBeTruthy();
  });

  it('a pending retry is the state cell: the pause in warn, its attempt, the time to it; the graph\'s box and hover card say the same', () => {
    const rnd = () => 0.99;
    const v = topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 9_000, rnd).view);
    const { container } = renderView(v);
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="triage"]') as HTMLElement;
    const retry = row.querySelector('[data-retry="pending"]')!;
    expect(retry.textContent).toBe('Retrying 1 of 5 · in 11s');
    expect(retry.querySelector('svg.tabler-icon-player-pause')).toBeTruthy();
    expect(retry.getAttribute('title')).toMatch(/503/);
    // its own line stays under it
    expect(within(row).getByText('classified the request as order-status')).toBeTruthy();
    const box = container.querySelector('[data-node="triage"]')!;
    expect(box.querySelector('[data-retry="pending"]')!.textContent).toBe('Retrying 1 of 5 · in 11s');
    fireEvent.mouseEnter(box);
    const card = screen.getByRole('tooltip');
    expect(within(card).getByText('Retrying 1 of 5 · in 11s')).toBeTruthy();
    expect(within(card).getByText(/503/)).toBeTruthy();
  });

  it('spent retries: "Retries exhausted" with the warning in bad, and the row\'s needs-me mark a failure', () => {
    const base = sessionOverviewView();
    const v = topologyViewOf(withRetry(base, 'triage', { at: base.asOf, attempt: 5, of: 5, exhausted: true, reason: 'the provider answered 503' }));
    renderView(v);
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="triage"]') as HTMLElement;
    const retry = row.querySelector('[data-retry="exhausted"]')!;
    expect(retry.textContent).toBe('Retries exhausted');
    expect(retry.querySelector('svg.tabler-icon-alert-triangle')).toBeTruthy();
    expect(row.querySelector('[data-needs="failed"]')).not.toBeNull();
  });

  it('the drawer\'s Says block: the status line, then the task, the phase, what it waits on and what its inbox refused', () => {
    renderView(view(), '?peek=actor:front');
    const drawer = screen.getByRole('dialog', { name: 'front' });
    const says = within(drawer).getByRole('region', { name: 'Says' });
    expect(within(says).getByText('checking with the carrier for A-20481')).toBeTruthy();
    const facts = Array.from(says.querySelectorAll('dl > div'), (d) => [d.querySelector('dt')!.textContent, d.querySelector('dd')!.textContent]);
    expect(facts).toEqual([
      ['Task', 'answers the customer and hands the work out'],
      ['Phase', 'answering'],
      ['Waiting on', 'lookup-order'],
      ['Refused', '2 messages, the last from employee'],
    ]);
    // under the state, above the facts
    expect(says.compareDocumentPosition(within(drawer).getByText('Spend').closest('dl')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('a drawer with a retry: the retry as its state and its cause under it', () => {
    const rnd = () => 0.99;
    renderView(topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 9_000, rnd).view), '?peek=actor:triage');
    const drawer = screen.getByRole('dialog', { name: 'triage' });
    expect(drawer.querySelector('[data-retry="pending"]')!.textContent).toBe('Retrying 1 of 5 · in 11s');
    expect(within(drawer).getByText('the model is unavailable: the provider answered 503')).toBeTruthy();
  });

  it('the head on a child page draws the outcome and the replay as the Overview does', () => {
    const v = view();
    renderView({ ...v, head: { ...v.head, state: 'closed', kind: 'replay', replayOf: { session: '7c1d0a2b-0000-4000-8000-000000000000', step: 12 }, outcome: { status: 'cancelled', reason: 'terminated' } } });
    const header = screen.getByRole('heading', { level: 1 }).closest('header')!;
    expect(within(header).getByText('Cancelled')).toBeTruthy();
    expect(within(header).getByText('ended: terminated')).toBeTruthy();
    expect(within(header).getByText('replay:').parentElement!.textContent).toBe('replay:of 7c1d0a2b@12');
  });

  it('a row opens its drawer from the keyboard', () => {
    renderView(view());
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="triage"]') as HTMLElement;
    fireEvent.keyDown(row, { key: 'Enter' });
    expect(screen.getByRole('dialog', { name: 'triage' })).toBeTruthy();
  });
});

describe('Topology on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/topology and draws the tree on it: front and its two researchers', async () => {
    stubNode(team);
    renderAt('?source=api', team.head.id, team.head.app);
    expect((await screen.findAllByText('porto-climate')).length).toBeGreaterThan(0);
    expect(screen.getAllByText('lisbon-climate').length).toBeGreaterThan(0);
    expect(screen.queryByRole('alert')).toBeNull();
  });
});

describe('the Topology\'s refs', () => {
  it('a row\'s actor name is an EntityRef to the actor\'s page', () => {
    renderView(view());
    const row = screen.getByRole('region', { name: 'The tree' }).querySelector('li[data-actor="lookup-order"]') as HTMLElement;
    const ref = row.querySelector('a[data-kind="actor"]')!;
    expect(ref.textContent).toBe('lookup-order');
    expect(ref.getAttribute('href')).toMatch(/\/topology\/actors\/lookup-order$/);
  });
});

describe('the last step and the outbox on market-day (devops\'s run, read twice: at 21:44 and at 22:12)', () => {
  const rowOf = (c: HTMLElement, name: string) => c.querySelector(`[data-actor="${name}"]`) as HTMLElement;

  it('while desk\'s steps are in the tail: its last step and when, its outbox counted', () => {
    const v = sessionTopologyOf(marketEarlier as unknown as WireSessionTopology);
    expect(v.actors.find((a) => a.name === 'desk')).toMatchObject({ steps: 159, lastStep: 780, outbox: 0 });
    const { container } = renderView(v);
    expect(rowOf(container, 'desk').textContent).toMatch(/step 780 · /);
  });

  it('once the clock\'s ticks fill the tail: when its last turn ran, never "no steps", and an outbox not counted (cli, 2026-11-21)', () => {
    const v = sessionTopologyOf(marketLater as unknown as WireSessionTopology);
    const desk = v.actors.find((a) => a.name === 'desk')!;
    // the node names a step and the traffic within its tail alone; the last turn from the whole ledger
    expect(desk).toMatchObject({ steps: 159, lastTurnAt: '2026-11-22T05:18:47.183297Z' });
    expect(desk.lastStep).toBeUndefined();
    expect(desk.outbox).toBeUndefined();
    const { container } = renderView(v);
    const row = rowOf(container, 'desk');
    expect(row.textContent).not.toMatch(/no steps/);
    expect(row.textContent).toMatch(/last turn/);
    expect(row.querySelector('[title^="not counted"]')!.textContent).toBe('—');
    expect(row.textContent).toMatch(/out —/);
    // an actor with steps in the tail still says its step
    expect(rowOf(container, 'clock').textContent).toMatch(/step \d+ · /);
  });
});
