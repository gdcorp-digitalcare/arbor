// The environment's Nodes as an operator meets it: on the mock, the page's head
// (its name, the intro with what to look for) with no verbs, the nodes by id
// with their columns (up a steady dot; a node's warning as a tag), the stores
// with their health unknown (no probe exists), model provider health (the
// nodes' circuits), the placements with the placer's rule in words, the
// activity in words with each node's name, the idle checks folded, a row's
// drawer by its ?peek=; on a fixture, a node gone quiet named
// first above the list and a store unreachable since; on the API source, the
// node's views/nodes.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import nodes from '../../../data/api/__fixtures__/views-nodes.json';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvNodes, EnvNodesBody, INTRO, booksWords, warningsOf, circuitsOf, eventWords, isIdlePoll, placementWords, reachWords, residentWords, slowReadsOf, troubleOf } from '../Nodes';
import { envNodesView, resetLiveEnvMock } from '../../../data/mock/env';
import { SESSION } from '../../../story/pages/session-fixture';
import type { EnvNodesView } from '../../../data/envViews';
import { formatBytes, formatDuration } from '../../../values/format';

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `/nodes${search}` });
  window.history.replaceState(null, '', `/nodes${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><EnvNodes /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: EnvNodesView, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/nodes${search}` });
  window.history.replaceState(null, '', `/nodes${search}`);
  return render(<Router hook={hook} searchHook={searchHook}><EnvNodesBody view={view} /></Router>);
}

const at = (secondsAgo: number) => new Date(SESSION.now.getTime() - secondsAgo * 1000).toISOString();

/**
 * The test-only fixture: local-2 gone quiet (heard 47 s ago), the artifact
 * store unreachable for four minutes, as the view and local-1 see it.
 */
function troubled(): EnvNodesView {
  const v = envNodesView();
  return {
    ...v,
    nodes: v.nodes.map((n) => {
      if (n.id === 'local-2') return { ...n, state: 'quiet', seen: at(47) };
      if (n.id === 'local-1') return { ...n, stores: n.stores.map((x) => (x.kind === 'artifact' ? { ...x, health: 'unreachable', since: at(240) } : x)) };
      return n;
    }),
    stores: v.stores.map((x) => (x.kind === 'artifact' ? { ...x, health: 'unreachable', since: at(240) } : x)),
  };
}

const rowOf = (id: string) => within(screen.getByRole('table', { name: 'Nodes' })).getByText(id).closest('tr')!;

describe('the environment Nodes on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, the environment\'s health, the fact line in words, the intro, no verbs', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Nodes' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    // the health is the breadcrumb's first crumb's, not the title's
    expect(within(header).queryByText('Healthy')).toBeNull();
    expect(Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent)).toEqual(['version 0.1.0-dev.1', '3 nodes', 'up 4d 2h']);
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(INTRO).toMatch(/^A node is one running Arbor process/);
    // the intro hides nothing, so it has no control: the head has no button
    expect(header.querySelectorAll('button')).toHaveLength(0);
    // every node heard: no trouble line
    expect(screen.queryByRole('status')).toBeNull();
  });

  it('the list: its columns, by id, a node\'s cells, the dev secret as a tag', async () => {
    renderAt('?source=mock');
    const table = await screen.findByRole('table', { name: 'Nodes' });
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent))
      .toEqual(['State', 'Node', 'Heard', 'Actors on it', 'Steps/s', 'CPU', 'Memory', 'Storage', 'Up', 'Placements', 'Stores']);
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map((r) => r.querySelector('td:nth-child(2) button')?.textContent)).toEqual(['local-1', 'local-2', 'local-3']);
    const one = Array.from(rowOf('local-1').querySelectorAll('td'));
    // up is the healthy steady state: a steady dot
    expect(within(one[0]!).getByText('Up').closest('[data-pulse]')).toBeNull();
    expect(within(one[1]!).getByText('0.1.0-dev.1')).toBeTruthy();
    expect(one[2]!.textContent).toMatch(/ago$/);
    expect(within(one[3]!).getByText('1 running · 11 idle · 1 waiting')).toBeTruthy();
    expect(within(one[3]!).getByText('8 sessions on it now')).toBeTruthy();
    expect(one[5]!.textContent).toMatch(/^\d+%$/);
    expect(one[7]!.textContent).toBe('db —blobs 1.7 GB');
    expect(one[8]!.textContent).toBe('4d 2h');
    expect(one[9]!.textContent).toBe('store-east, store-west');
    expect(one[10]!.textContent).toBe('unknown');
    // the dev secret is local-3's, and only local-3's
    expect(within(rowOf('local-3')).getByText('dev secret')).toBeTruthy();
    expect(screen.getAllByText('dev secret')).toHaveLength(1);
  });

  it('below: the stores unknown, the placements in words, the activity tagged by node', async () => {
    renderAt('?source=mock');
    const stores = await screen.findByRole('table', { name: 'Stores' });
    expect(screen.getByText('no probe reaches the stores yet, so their health is unknown')).toBeTruthy();
    const rows = within(stores).getAllByRole('row').slice(1);
    expect(rows.map((r) => Array.from(r.querySelectorAll('td'), (c) => c.textContent).slice(0, 4))).toEqual([
      ['coordination', 'postgres', 'postgres://[redacted]@db.local:5432/arbor', 'Unknown'],
      ['ephemeral', 'redis', 'redis://[redacted]@cache.local:6379/0', 'Unknown'],
      ['artifact', 'fs', 'file:///var/lib/arbor/blobs', 'Unknown'],
    ]);
    const placements = screen.getByRole('table', { name: 'Placements' });
    expect(within(placements).getAllByRole('row').slice(1).map((r) => Array.from(r.querySelectorAll('td'), (c) => c.textContent))).toEqual([
      ['store-east', 'coordination · postgres', '12', "the deployment's own placer: the sessions of support"],
      ['store-west', 'coordination · postgres', '2', "the deployment's own placer: the sessions of rpg"],
    ]);
    const activity = screen.getByRole('region', { name: 'Activity' });
    const first = activity.querySelector('li')!;
    expect(first.textContent).toMatch(/local-1delivered messagessupport · 2 messages$/);
    // the node's name in plain text, never a tag; the runtime's kind on the row's title
    expect(first.querySelector('[class*="tag"]')).toBeNull();
    expect(first.getAttribute('title')).toBe('pump on local-1');
  });

  it('model provider health: the nodes\' circuits by model, or a line saying calls go through', () => {
    const v = envNodesView();
    const { unmount } = renderView({ ...v, nodes: v.nodes.map((n) => ({ ...n, circuits: [] })) });
    const quiet = screen.getByRole('region', { name: 'Model provider health' });
    expect(within(quiet).getByText(/no node has stopped calls to a model/)).toBeTruthy();
    expect(within(quiet).getByRole('link', { name: 'Settings, Model providers' }).getAttribute('href')).toMatch(/\/settings\?tab=providers$/);
    unmount();
    const since = at(30);
    const open = { ...v, nodes: v.nodes.map((n, i) => ({ ...n, circuits: i < 2 ? [{ key: 'e1|claude-sonnet-5', model: 'claude-sonnet-5', state: 'open', since }] : [] })) };
    expect(circuitsOf(open)).toEqual([{ key: 'e1|claude-sonnet-5', model: 'claude-sonnet-5', state: 'open', since, nodes: ['local-1', 'local-2'] }]);
    renderView(open);
    const list = screen.getByRole('list', { name: 'Models with calls stopped' });
    const row = within(list).getByRole('listitem');
    expect(row.textContent).toMatch(/^claude-sonnet-5stopped for a while \(circuit open\)on local-1, local-2 · since 30s ago$/);
    // a change now, the exception: it pulses
    expect(within(row).getByText('claude-sonnet-5').closest('[data-pulse]')).not.toBeNull();
  });

  it('activity: the idle checks fold into a count, shown on request', () => {
    const v = envNodesView();
    const idle = { at: at(1), node: 'local-2', kind: 'poll' as const, fields: { idle_ticks: '40' } };
    expect(isIdlePoll(idle)).toBe(true);
    expect(eventWords(idle)).toBe('nothing to do, 40 checks');
    renderView({ ...v, events: [idle, ...v.events] });
    const activity = screen.getByRole('region', { name: 'Activity' });
    expect(within(activity).queryByText('nothing to do, 40 checks')).toBeNull();
    fireEvent.click(within(activity).getByRole('button', { name: 'Show 1 idle check' }));
    expect(within(activity).getByText('nothing to do, 40 checks')).toBeTruthy();
    expect(within(activity).getByRole('button', { name: 'Hide the idle checks' })).toBeTruthy();
  });

  it('a row opens the node\'s drawer: details, the warning\'s reason, figures, reflections, stores, its events; no Open page', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Nodes' });
    fireEvent.click(within(rowOf('local-3')).getByText('2 idle'));
    // named by its title, the node's id (the kind is the eyebrow)
    const drawer = await screen.findByRole('dialog', { name: 'local-3' });
    expect(within(drawer).getByRole('heading', { name: 'local-3' })).toBeTruthy();
    expect(drawer.querySelector('p')!.textContent).toMatch(/^version 0\.1\.0-dev\.1.*commit 5de5f75.*on env.*host arbor-3\.local.*up 2h 10m/);
    const warnings = within(drawer).getByRole('region', { name: 'Warnings' });
    expect(within(warnings).getByText(/local-3 signs tokens with the development secret/)).toBeTruthy();
    expect(within(drawer).getByRole('group', { name: 'Figures' }).textContent).toContain('store-west');
    const reflections = within(drawer).getByRole('region', { name: 'Its last reports' });
    expect(within(reflections).getAllByRole('img').map((i) => i.getAttribute('aria-label'))).toEqual([
      expect.stringMatching(/^CPU over its last 12 reports, from \d+% to \d+%$/),
      expect.stringMatching(/^Memory over its last 12 reports, from .+ to .+$/),
    ]);
    expect(within(within(drawer).getByRole('region', { name: 'Stores it reaches' })).getAllByText('Unknown')).toHaveLength(3);
    const events = within(drawer).getByRole('region', { name: 'Its events' });
    expect(Array.from(events.querySelectorAll('li'), (l) => l.getAttribute('data-kind'))).toEqual(['turn_final', 'turn_start']);
    expect(within(drawer).queryByRole('link', { name: 'Open page' })).toBeNull();
  });
});

describe('the environment Nodes in trouble (a fixture)', () => {
  it('a quiet node is named first above the list, which keeps its order; an unreachable store says since when', () => {
    renderView(troubled());
    expect(screen.getByRole('status').textContent).toBe('local-2 stopped reporting: last heard 47s ago');
    const rows = within(screen.getByRole('table', { name: 'Nodes' })).getAllByRole('row').slice(1);
    expect(rows.map((r) => r.querySelector('td:nth-child(2) button')?.textContent)).toEqual(['local-1', 'local-2', 'local-3']);
    // the exception pulses; its runtime word on the cell's title
    expect(within(rowOf('local-2')).getByText('Not reporting').closest('[data-pulse]')).not.toBeNull();
    expect(rowOf('local-2').querySelector('td')!.getAttribute('title')).toMatch(/^quiet/);
    expect(rowOf('local-1').querySelector('td:last-child')!.textContent).toBe('artifact unreachable since 4m ago');
    const artifact = within(screen.getByRole('table', { name: 'Stores' })).getAllByRole('row').find((r) => r.getAttribute('data-health') === 'unreachable')!;
    expect(within(artifact).getByText('Unreachable')).toBeTruthy();
    expect(within(artifact).getByText(/^since/).textContent).toBe('since 4m ago');
    // the note is for all unknown only
    expect(screen.queryByText(/no probe reaches the stores yet/)).toBeNull();
  });

  it('a node not reporting keeps its last report, and its counts say so, never "now" (cast 4: node-a killed mid-turn)', () => {
    const v = envNodesView();
    const dead = { ...v, nodes: v.nodes.map((n) => (n.id === 'local-2' ? { ...n, state: 'stale' as const, seen: at(360), residents: { turn: 1, idle: 0, held: 0 }, sessions: 1, placements: ['bookshop-team'] } : n)) };
    renderView(dead);
    const cells = Array.from(rowOf('local-2').querySelectorAll('td'));
    // nor is it up, nor does it hold its placements now: it ran to its last report, and its placements were last reported
    const node = dead.nodes.find((n) => n.id === 'local-2')!;
    expect(cells[8]!.textContent).toBe('—');
    expect(cells[8]!.getAttribute('title')).toMatch(/^ran .+ to its last report$/);
    expect(cells[8]!.getAttribute('title')).toBe(`ran ${formatDuration(Date.parse(node.seen) - Date.parse(node.startedAt))} to its last report`);
    expect(cells[9]!.textContent).toBe('last reported bookshop-team');
    for (const i of [4, 5, 6]) expect(cells[i]!.getAttribute('title')).toBe('as of its last report');
    expect(within(cells[3]!).getByText('last reported 1 running')).toBeTruthy();
    expect(within(cells[3]!).getByText('1 session when last reported')).toBeTruthy();
    expect(cells[3]!.textContent).not.toMatch(/now/);
    // a node that reports still says now
    expect(within(rowOf('local-1')).getByText('8 sessions on it now')).toBeTruthy();
    cleanup();
    renderView(dead, '?peek=node:local-2');
    expect(screen.getByText('Sessions on it, last reported')).toBeTruthy();
    expect(screen.queryByText('Sessions on it now')).toBeNull();
    expect(screen.getByText('at its last report')).toBeTruthy();
    expect(screen.getByText(/^ran .+ to its last report$/)).toBeTruthy();
    expect(screen.getByRole('dialog').textContent).not.toMatch(/\bup \d/);
  });

  it('?peek= of a node no longer heard says so', () => {
    renderView(envNodesView(), '?peek=node:local-9');
    expect(screen.getByText('No node local-9 heard in local.')).toBeTruthy();
  });

  it('the words: trouble, reach, residents, placements, events', () => {
    const v = envNodesView();
    const lost = { ...v, nodes: v.nodes.map((n) => (n.id === 'local-3' ? { ...n, state: 'lost' as const, seen: at(120) } : n.id === 'local-1' ? { ...n, leasesLost: 2 } : n)) };
    expect(troubleOf(lost).map((t) => t.words)).toEqual([
      'local-3 is lost: another node took over its work, last heard 2m ago',
      'local-1 lost 2 leases in the last hour',
    ]);
    expect(reachWords([{ kind: 'coordination', health: 'ok' }], v.asOf)).toEqual({ tone: 'ok', words: 'ok' });
    expect(reachWords([{ kind: 'coordination', health: 'ok' }, { kind: 'artifact', health: 'unknown' }], v.asOf)).toEqual({ tone: 'tertiary', words: 'unknown' });
    expect(reachWords([{ kind: 'ephemeral', health: 'unreachable' }], v.asOf)).toEqual({ tone: 'bad', words: 'ephemeral unreachable' });
    expect(residentWords({ turn: 0, idle: 0, held: 0 })).toBe('none');
    expect(placementWords({ placer: 'by-app', apps: ['support'] })).toBe('by app: the sessions of support');
    expect(placementWords({ placer: 'custom', apps: [] })).toBe("the deployment's own placer: no sessions yet");
    expect(eventWords({ at: v.asOf, node: 'local-1', kind: 'sweep', fields: { swept: '3' } })).toBe('3 swept');
    // every kind the runtime writes, in words (domain.NodeEvent's kinds and fields)
    const e = (kind: Parameters<typeof eventWords>[0]['kind'], fields: Record<string, string>) => eventWords({ at: v.asOf, node: 'n1', kind, fields });
    expect(e('poll', { due: '3', claimed: '2', held: '1', skipped: '0' })).toBe('3 messages due · 2 taken · 1 kept waiting');
    expect(e('claim', { 'agent.id': 'front', due: '1' })).toBe('front · 1 message due');
    expect(e('held', { 'agent.id': 'front', reason: 'policy' })).toBe('front · its wake policy waits (policy)');
    expect(e('turn_final', { 'bundle.app': 'care', 'agent.id': 'front', steps: '4', exit: 'cap_reached' })).toBe('care › front · 4 steps · ended: cap reached');
    expect(e('hibernate', { 'agent.id': 'front', idle_for: '5m0s' })).toBe('front · idle 5m0s');
    // lease_lost says why (its cause), a lapsed one the margin it gave the resident up at
    expect(e('lease_lost', { 'agent.id': 'front', 'turn.epoch': '2', cause: 'not_kept' })).toBe('front · another node took its lease');
    expect(eventWords({ at: '2026-11-12T09:00:20Z', node: 'n1', kind: 'lease_lost', fields: { 'agent.id': 'a4', cause: 'lapsed', judged: '2026-11-12T09:00:20Z', lease_end: '2026-11-12T09:00:30Z' } }))
      .toBe('a4 · renewals failed, so the node gave it up before its lease ran out · 10s before its lease\'s end');
    expect(e('evicted', { 'agent.id': 'front', reason: 'newer_epoch' })).toBe('front · another node runs it now');
    expect(e('sweep', { terminated: '2', repumped: '1' })).toBe('2 ended · 1 message sent again');
    expect(e('pump', { events: '3' })).toBe('3 messages');
    expect(e('node_start', {})).toBe('');
    // the tails' and the pump's, the store's queue and the watches (docs/console-handoff.md, 2026-11-12 and 13)
    const tail = { 'session.id': 's1', 'agent.id': 's1-front', cursor: '2-0' };
    expect(e('tail_healed', { ...tail, count: '2', cause: 'hole' })).toBe('s1-front · its stream had missed entries · 2 entries sent from the store · from 2-0');
    expect(e('tail_healed', { ...tail, count: '1', cause: 'behind' })).toBe('s1-front · it was behind its stream · 1 entry sent from the store · from 2-0');
    expect(e('tail_healed', { ...tail, count: '0', cause: 'empty' })).toBe('s1-front · its stream was empty or expired · nothing to send: it was up to date · from 2-0');
    expect(e('tail_gap', { ...tail, cursor: '6-0', stream_first: '9-0' }))
      .toBe('s1-front · the store no longer holds what it missed (the session was archived or purged): it was told of the gap · 6-0 to 9-0');
    expect(e('pump_failed', { 'session.id': 's1', 'agent.id': 's1-front', position: '41', stage: 'append', code: 'unavailable', count: '3', first: v.asOf, last: v.asOf }))
      .toBe('s1-front · appending a message to its stream failed · unavailable · at 41 · the sweep sends it again · 3 times');
    expect(e('pump_failed', { 'agent.id': 's1-front', position: '41', stage: 'mark', code: 'internal', count: '1' })).toBe('s1-front · marking a message delivered failed · internal · at 41 · the sweep sends it again');
    expect(e('store_wait', { method: 'CommitStep', waited: '312ms', holder: 'SessionSnapshot', held: '40ms', count: '3' }))
      .toBe('CommitStep waited 312ms · behind SessionSnapshot, which had held it 40ms · 3 times');
    expect(e('store_wait', { method: 'CommitStep', waited: '260ms' })).toBe('CommitStep waited 260ms');
    expect(e('watch_lost', { watch: 'work' })).toBe('the work watch ended: reopening it');
    expect(e('watch_restored', { watch: 'evict', attempts: '1' })).toBe('the eviction watch · after 1 attempt');
    // a kind with no words: its fields as the node sent them, each its name and value
    expect(e('teleport', { 'agent.id': 'a1', distance: '3' })).toBe('agent.id a1 · distance 3');
  });

  it('an event of a kind with no words is listed by its own name in the mono, with its fields', () => {
    const v = envNodesView();
    renderView({ ...v, events: [{ at: at(1), node: 'local-1', kind: 'teleport', fields: { 'agent.id': 'a1', distance: '3' } }] });
    const row = screen.getByRole('region', { name: 'Activity' }).querySelector('li')!;
    expect(row.getAttribute('data-kind')).toBe('teleport');
    const kind = within(row).getByText('teleport');
    expect(kind.className).toMatch(/mono/);
    expect(within(row).getByText('agent.id a1 · distance 3')).toBeTruthy();
  });

  it('the stream backlog, once for the fleet with whose sweep and when; none, no section', () => {
    const v = envNodesView();
    const { unmount } = renderView(v);
    const section = screen.getByRole('region', { name: 'Stream backlog' });
    expect(within(section).getByText(/^3 messages in 2 sessions · the oldest from 3m ago · as local-1's sweep read it/)).toBeTruthy();
    const rows = within(within(section).getByRole('table', { name: 'Stream backlog' })).getAllByRole('row').slice(1);
    expect(rows.map((r) => r.querySelector('td')!.textContent)).toEqual([SESSION.id, '7a1e93c2-51b0-4d8e-a2f6-0c9d8e7b6a51']);
    unmount();
    const { backlog: _gone, ...none } = v;
    renderView(none);
    expect(screen.queryByRole('region', { name: 'Stream backlog' })).toBeNull();
    expect(screen.queryByText(/0 messages/)).toBeNull();
  });

  it('a node\'s drawer counts its open follows where the node keeps them', () => {
    const v = envNodesView();
    renderView(v, '?peek=node:local-1');
    const figures = within(screen.getByRole('dialog', { name: 'local-1' })).getByRole('group', { name: 'Figures' });
    expect(figures.textContent).toContain('Follows open');
    expect(figures.textContent).toContain('2 outbox · 1 ledger · 3 tails');
  });
});

describe('the environment Nodes on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s views/nodes and draws the page on it: the node with its dev-secret warning, the stores, the placements', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(nodes), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api');
    const table = await screen.findByRole('table', { name: 'Nodes' });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(table).getByText(nodes.nodes[0]!.id)).toBeTruthy();
    expect(screen.getByRole('table', { name: 'Placements' })).toBeTruthy();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe('/v1/admin/views/nodes');
    // one read: the backlog and the follows are on the view
    expect(fetchSpy.mock.calls).toHaveLength(1);
    // a Mac node reads no current resident set: its Memory is the peak, marked
    const memory = within(table).getAllByRole('row')[1]!.querySelectorAll('td')[6]!;
    expect(memory.textContent).toBe(`${formatBytes(nodes.nodes[0]!.process.max_rss_bytes!)} peak`);
  });
});

const BOOKS = { held: 12, bytes: 48_230_400, evictions: 3, oversized: 0, budget: 268_435_456 };
const withNode = (id: string, change: Partial<EnvNodesView['nodes'][number]>): EnvNodesView => {
  const v = envNodesView();
  return { ...v, nodes: v.nodes.map((n) => (n.id === id ? { ...n, ...change } : n)) };
};
const drawerOf = async (v: EnvNodesView, id: string) => { renderView(v, `?peek=node:${id}`); return screen.findByRole('dialog', { name: id }); };

describe('the node\'s held session views (books)', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the words: held, then the size of the budget in the page\'s byte formatter', () => {
    expect(booksWords(BOOKS)).toBe(`12 · ${formatBytes(48_230_400)} of ${formatBytes(268_435_456)}`);
  });

  it('the drawer\'s figures say Session views held with the value and what was evicted since the node started', async () => {
    const drawer = await drawerOf(withNode('local-1', { books: BOOKS }), 'local-1');
    const fig = within(within(drawer).getByRole('group', { name: 'Figures' })).getByText('Session views held').parentElement!;
    expect(fig.textContent).toContain(booksWords(BOOKS));
    expect(fig.textContent).toContain('3 evicted since the node started');
  });

  it('shows no warning while nothing is oversized', async () => {
    const drawer = await drawerOf(withNode('local-1', { books: BOOKS }), 'local-1');
    expect(within(drawer).queryByText(/too large to keep/)).toBeNull();
    expect(warningsOf({ warnings: [], books: BOOKS })).toEqual([]);
  });

  it('a node with oversized views warns in the warnings\' own tag and section, in the drawer and on its row', async () => {
    const v = withNode('local-1', { books: { ...BOOKS, oversized: 1 } });
    const drawer = await drawerOf(v, 'local-1');
    const warnings = within(drawer).getByRole('region', { name: 'Warnings' });
    expect(within(warnings).getByText('local-1 1 session too large to keep: assembled again on every read')).toBeTruthy();
    expect(within(warnings).getByText('views too large')).toBeTruthy();
    expect(warningsOf({ warnings: [], books: { ...BOOKS, oversized: 2 } })[0]!.reason).toBe('2 sessions too large to keep: assembled again on every read');
  });

  it('a node that says nothing of its views shows nothing: no figure, no warning', async () => {
    const v = envNodesView();
    const bare = { ...v, nodes: v.nodes.map(({ books: _b, ...n }) => n) };
    const drawer = await drawerOf(bare, 'local-1');
    expect(within(drawer).queryByText('Session views held')).toBeNull();
    expect(within(drawer).queryByText(/too large to keep/)).toBeNull();
  });
});

describe('a long node warning is read whole', () => {
  const LONG = 'the autovacuum is off on 5 tables (events, outbox, steps, ledger, claims): their dead rows are never reclaimed, so they grow and every read slows; turn it on for them, ALTER TABLE ... SET (autovacuum_enabled = true), and run VACUUM (ANALYZE) once now so the planner knows their sizes again after the';
  const longOne = () => withNode('local-1', { warnings: [{ code: 'store_autovacuum_off', reason: LONG }] });

  it('the drawer wraps it: the whole reason, in no truncating element', async () => {
    const drawer = await drawerOf(longOne(), 'local-1');
    const el = within(drawer).getByText(`local-1 ${LONG}`);
    expect(el.textContent).toBe(`local-1 ${LONG}`);
    expect(el.className).not.toMatch(/truncate/);
    expect(el.closest('[class*="truncate"]')).toBeNull();
  });

  it('the row\'s tag shows it whole in its tooltip, whose bubble wraps (it does not hold the label to one line)', () => {
    vi.useFakeTimers();
    try {
      renderView(longOne());
      const tag = within(rowOf('local-1')).getByText('store autovacuum off');
      act(() => { fireEvent.focus(tag.closest('span[class*="anchor"]')!); });
      const tip = screen.getByRole('tooltip');
      expect(tip.textContent).toBe(LONG);
      expect(tip.querySelector('[class*="truncate"]')).toBeNull();
    } finally { vi.useRealTimers(); }
  });

  const REF = { openWrite: 0, olderHead: 0, broken: 0, filtered: 0, grades: 0, oversized: 0 };

  it('Slow reads: the sum, and the non-zero causes in words, largest first', async () => {
    const books = { ...BOOKS, reference: { ...REF, grades: 41, oversized: 3, broken: 7, filtered: 0 } };
    expect(slowReadsOf(books)).toEqual({ total: 51, causes: 'graded sessions: 41, a fold that failed: 7, sessions too large to keep: 3' });
    const drawer = await drawerOf(withNode('local-1', { books }), 'local-1');
    const fig = within(within(drawer).getByRole('group', { name: 'Figures' })).getByText('Slow reads').parentElement!;
    expect(fig.textContent).toContain('51');
    expect(fig.textContent).toContain('graded sessions: 41, a fold that failed: 7, sessions too large to keep: 3');
    expect(drawer.querySelector('[title="Reads of Ledger and Activity the node assembled whole, since it started."]')).not.toBeNull();
    expect(within(drawer).queryByText('views rebuilt')).toBeNull();
  });

  it('Slow reads is hidden at zero and when the node says nothing', async () => {
    expect(slowReadsOf({ ...BOOKS, reference: REF })).toBeUndefined();
    expect(slowReadsOf(BOOKS)).toBeUndefined();
    const drawer = await drawerOf(withNode('local-1', { books: { ...BOOKS, reference: REF } }), 'local-1');
    expect(within(drawer).queryByText('Slow reads')).toBeNull();
  });

  it('warns "views rebuilt" only for a restart or a rebuild, listing the non-zero parts', async () => {
    const books = { ...BOOKS, restarts: 2, rebuilds: { late: 0, inconsistent: 3 }, reference: REF };
    expect(warningsOf({ warnings: [], books })[0]).toEqual({ code: 'views_rebuilt', reason: 'folded 5 session views again from the first row since it started (2 restarted, 3 inconsistent); this should be zero' });
    expect(warningsOf({ warnings: [], books: { ...BOOKS, restarts: 1 } })[0]!.reason).toBe('folded 1 session view again from the first row since it started (1 restarted); this should be zero');
    const drawer = await drawerOf(withNode('local-1', { books }), 'local-1');
    const warnings = within(drawer).getByRole('region', { name: 'Warnings' });
    expect(within(warnings).getByText('views rebuilt')).toBeTruthy();
    expect(within(warnings).getByText('local-1 folded 5 session views again from the first row since it started (2 restarted, 3 inconsistent); this should be zero')).toBeTruthy();
  });

  it('no warning for zeros, for slow-read causes alone, or for parts the node does not say', () => {
    expect(warningsOf({ warnings: [], books: { ...BOOKS, restarts: 0, rebuilds: { late: 0, inconsistent: 0 }, reference: { ...REF, broken: 4, openWrite: 2 } } })).toEqual([]);
    expect(warningsOf({ warnings: [], books: BOOKS })).toEqual([]);
  });
});
