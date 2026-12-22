// The environment's Overview as an operator meets it: on the mock, the head (the
// page's name, no verbs, no figure, the intro), the band (the apps beside the
// five cards, what waits in an app's sessions rolled up on its row), needs me
// at the environment's level only (what fails outside every app, one anatomy),
// the nodes and the recent changes; on the API source, the node's views drawn,
// or its refusal of the caller as the sign-in state (its Sign in opens the
// console's sign-in drawer, console/SignIn.tsx).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvOverview, EnvOverviewBody, INTRO, appsInOrder, envNeedsOf, needsOf, needsYouWords, nodeSessionsWords } from '../Overview';
import { driftAndUnpricedItems, envAttentionView, envHomeView, resetLiveEnvMock } from '../../../data/mock/env';
import { SESSION } from '../../../story/pages/session-fixture';
import type { AttentionItem, EnvAttentionView, EnvHomeView } from '../../../data/envViews';
import home from '../../../data/api/__fixtures__/views-home.json';
import attention from '../../../data/api/__fixtures__/views-attention.json';

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `/${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><EnvOverview /></Router>
    </QueryClientProvider>,
  );
}

function renderView(home: EnvHomeView, attention: EnvAttentionView) {
  const loc = memoryLocation({ path: '/', record: true });
  const out = render(<Router hook={loc.hook} searchHook={loc.searchHook}><EnvOverviewBody home={home} attention={attention} /></Router>);
  return { ...out, history: loc.history! };
}

const at = (minutesAgo: number) => new Date(SESSION.now.getTime() - minutesAgo * 60_000).toISOString();

/** One of each kind outside sessions, for the anatomy. */
const EVERY_KIND: AttentionItem[] = [
  { kind: 'store', what: 'the ephemeral store (redis) does not answer', since: at(300), routes: { open: '/nodes' } },
  { kind: 'node', what: 'local-3 signs tokens with the dev secret', since: at(130), routes: { open: '/nodes' } },
  { kind: 'webhook', app: 'support', what: '3 deliveries dead-lettered to billing-hook', since: at(47), count: 3, routes: { open: '/apps/support/deployments' } },
  { kind: 'schedule', app: 'rpg', what: 'nightly-recap failed its last 4 ticks', since: at(20), count: 4, routes: { open: '/apps/rpg/settings' } },
  { kind: 'provider', what: "anthropic's circuit is open: its calls fail over or wait", since: at(1), routes: { open: '/settings/providers/anthropic' } },
];

describe('the environment Overview on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name (not the environment\'s), no health word (the breadcrumb\'s first crumb says it), the fact line in words, the intro, no action bar, no figure', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Environment' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Overview');
    expect(within(header).queryByText('Healthy')).toBeNull();
    const line = header.querySelector('p')!;
    expect(Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent))
      .toEqual(['version 0.1.0-dev.1', '2 apps', '3 nodes', 'stores postgres, redis, fs', 'up 4d 2h']);
    expect(line.querySelector('[class*="mono"]')).toBeNull();
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(within(header).queryByText(/What to look for/)).toBeNull();
    // the hub has no verbs: no bar, and the intro hides nothing, so no button at all
    expect(within(header).queryByRole('group')).toBeNull();
    expect(header.querySelectorAll('button')).toHaveLength(0);
    // no head figure: the Stand moved out of the head
    expect(within(header).queryByRole('img')).toBeNull();
  });

  it('the band: the apps beside the metrics, in the card\'s priority and sizes', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Status' });
    const metrics = within(band).getByRole('region', { name: 'Metrics' });
    expect(within(band).getAllByRole('region').map((p) => p.getAttribute('aria-label')))
      .toEqual(['Apps', 'Metrics', 'Spend today', 'Live sessions', 'Needs me count', 'Error rate', 'Steps per second']);
    expect(Array.from(metrics.querySelectorAll('[data-cols]'), (c) => `${c.getAttribute('data-cols')}x${c.getAttribute('data-rows')}`))
      .toEqual(['2x2', '1x1', '1x1', '1x1', '1x1']);
    const spend = within(metrics).getByRole('region', { name: 'Spend today' });
    expect(within(spend).getByText('$0.1590')).toBeTruthy();
    expect(within(spend).getByText('yesterday $0.1710 by now')).toBeTruthy();
    const chart = within(spend).getByRole('img', { name: /spend by the hour across apps, 17 hours so far/ });
    expect(chart.querySelectorAll('rect')).toHaveLength(17);
    expect(within(within(metrics).getByRole('region', { name: 'Live sessions' })).getByText('14')).toBeTruthy();
    // the sessions' three and the two outside them; the oldest is the node's warning
    const needs = within(metrics).getByRole('region', { name: 'Needs me count' });
    expect(within(needs).getByText('5').className).toMatch(/warnInk/);
    expect(within(needs).getByText(/^oldest: node, 2h ago$/)).toBeTruthy();
    expect(within(metrics).getByRole('region', { name: 'Error rate' }).textContent).toContain('1.3%');
    expect(within(metrics).getByRole('region', { name: 'Steps per second' }).textContent).toContain('3.2');
  });

  it('the apps: a row each, the ones that need me first, the name to its Overview, needs me in the hazard\'s ink only when any', async () => {
    renderAt('?source=mock');
    const card = await screen.findByRole('region', { name: 'Apps' });
    expect(within(card).getByRole('link', { name: 'All apps' }).getAttribute('href')).toMatch(/\/apps$/);
    const rows = within(card).getAllByRole('listitem');
    // the view's order is by name (rpg, support); support needs me (3 in sessions and its webhook), so it leads
    expect(rows.map((r) => r.querySelector('a')!.textContent)).toEqual(['support', 'rpg']);
    const support = rows[0]!;
    expect(support.querySelector('a')!.getAttribute('href')).toMatch(/\/apps\/support$/);
    expect(within(support).getByText('Serving').closest('[data-pulse]')).toBeNull();
    expect(within(support).getByText('12 live')).toBeTruthy();
    // what waits in its sessions rolls up on the row, a link to its sessions filtered to those; its webhook beside it
    const needs = within(support).getByText('2 need you');
    expect(needs.className).toMatch(/warn/);
    expect(needs.closest('a')!.getAttribute('href')).toMatch(/\/apps\/support\/sessions\?needs=me$/);
    expect(within(support).getByText('1 webhook failing').closest('a')!.getAttribute('href')).toMatch(/\/apps\/support\/deployments$/);
    expect(support.querySelector('[class*=aingress]')!.textContent).toBe('latest → r2');
    expect(within(support).getByRole('link', { name: 'r2' }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/r2$/);
    expect(within(support).getByRole('link', { name: 'latest' }).getAttribute('href')).toMatch(/\/apps\/support\/deployments\?ingress=latest$/);
    expect(within(rows[1]!).queryByText(/need/)).toBeNull();
    expect(rows[1]!.querySelector('[class*=aingress]')!.textContent).toBe('latest → r31');
  });

  it('the apps in the band: at most seven, needs me first, then +N more to Apps', () => {
    const v = envHomeView();
    const base = v.apps[0]!;
    const apps = Array.from({ length: 10 }, (_, i) => ({ ...base, name: `app-${i}`, needsMe: i === 9 ? 2 : 0 }));
    renderView({ ...v, apps }, { asOf: v.asOf, items: [] });
    const card = screen.getByRole('region', { name: 'Apps' });
    const rows = within(card).getAllByRole('listitem');
    expect(rows).toHaveLength(7);
    expect(rows[0]!.querySelector('a')!.textContent).toBe('app-9');
    const more = within(card).getByRole('link', { name: '3 more apps, in Apps' });
    expect(more.textContent).toBe('+3 more');
    expect(more.getAttribute('href')).toMatch(/\/apps$/);
  });

  it('the apps in the band: seven or fewer, no more line', () => {
    const v = envHomeView();
    const apps = Array.from({ length: 7 }, (_, i) => ({ ...v.apps[0]!, name: `app-${i}` }));
    renderView({ ...v, apps }, { asOf: v.asOf, items: [] });
    const card = screen.getByRole('region', { name: 'Apps' });
    expect(within(card).getAllByRole('listitem')).toHaveLength(7);
    expect(within(card).queryByText(/more$/)).toBeNull();
  });

  it('the apps\' order: an app whose only trouble is outside sessions still leads', () => {
    const v = envHomeView();
    const schedule = EVERY_KIND.find((i) => i.kind === 'schedule')!;
    const quiet = v.apps.map((a) => ({ ...a, needsMe: 0, needsMeSessions: 0 }));
    expect(appsInOrder(quiet, [schedule]).map((a) => [a.row.name, a.needs, a.inSessions, a.outside.length])).toEqual([['rpg', 1, 0, 1], ['support', 0, 0, 0]]);
    expect(appsInOrder(quiet, []).map((a) => a.row.name)).toEqual(['rpg', 'support']);
    expect([needsYouWords(1), needsYouWords(3)]).toEqual(['1 needs you', '3 need you']);
  });

  it('needs me: only the environment\'s own (what names no app), oldest first, one anatomy; the apps\' needs counted, not listed', async () => {
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    expect(needs.hasAttribute('data-waiting')).toBe(true);
    // the node's warning is the environment's; the sessions' three and support's webhook are support's, on its row
    expect(within(needs).getByText('1 in the environment')).toBeTruthy();
    expect(within(needs).getByText('4 more in apps: on their rows above')).toBeTruthy();
    const items = within(needs).getAllByRole('listitem');
    const anatomy = items.map((li) => {
      const [icon, kind, , verbs] = Array.from(li.children);
      return {
        icon: Array.from(icon!.querySelector('svg')!.classList).find((c) => c.startsWith('tabler-icon-') && c !== 'tabler-icon'),
        kind: kind!.textContent,
        verbs: Array.from(verbs!.querySelectorAll('button'), (b) => b.textContent),
      };
    });
    expect(anatomy).toEqual([{ icon: 'tabler-icon-server', kind: 'Node', verbs: ['Open'] }]);
    expect(within(items[0]!).getByText(/the environment/)).toBeTruthy();
    // no session's item is listed here, however many there are
    expect(within(needs).queryByText('Held call')).toBeNull();
    expect(within(needs).queryByRole('button', { name: 'Answer…' })).toBeNull();
    // the hub has no primary: every action is a way out
    expect(Array.from(needs.querySelectorAll('button')).some((b) => /primary/.test(b.className))).toBe(false);
    const band = screen.getByRole('region', { name: 'Status' });
    expect(band.compareDocumentPosition(needs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('every kind at the environment\'s level has its icon and word, a model provider and a store in the bad ink, Open to the page that owns it; an app\'s kinds are its row\'s', () => {
    const home = { ...envHomeView(), needsMe: [] };
    const { history } = renderView(home, { asOf: home.asOf, items: EVERY_KIND });
    const items = within(screen.getByRole('region', { name: 'Needs me' })).getAllByRole('listitem');
    expect(items.map((li) => [
      Array.from(li.querySelector('svg')!.classList).find((c) => c.startsWith('tabler-icon-') && c !== 'tabler-icon'),
      li.children[1]!.textContent,
      /bad/.test(li.className),
    ])).toEqual([
      ['tabler-icon-database', 'Store', true],
      ['tabler-icon-server', 'Node', false],
      ['tabler-icon-plug-connected-x', 'Model provider', true],
    ]);
    expect(within(screen.getByRole('region', { name: 'Needs me' })).getByText('3 in the environment')).toBeTruthy();
    expect(within(screen.getByRole('region', { name: 'Needs me' })).getByText('2 more in apps: on their rows above')).toBeTruthy();
    const opens = ['/nodes', '/nodes', '/settings/providers/anthropic'];
    items.forEach((li, i) => {
      fireEvent.click(within(li).getByRole('button', { name: 'Open' }));
      expect(history.at(-1)).toBe(opens[i]);
    });
    // the webhook and the schedule are on their apps' rows
    const apps = screen.getByRole('region', { name: 'Apps' });
    expect(within(apps).getByText('1 webhook failing')).toBeTruthy();
    expect(within(apps).getByText('1 schedule failing')).toBeTruthy();
  });

  it('the filter: the environment\'s own items are those that name no app, oldest first', () => {
    expect(envNeedsOf({ asOf: SESSION.now.toISOString(), items: EVERY_KIND }).map((i) => i.kind)).toEqual(['store', 'node', 'provider']);
    expect(envNeedsOf(envAttentionView()).every((i) => !i.app)).toBe(true);
  });

  it('needs me with nothing waiting anywhere is not drawn (owner review 2026-11-10); the card\'s count plain', () => {
    const home = { ...envHomeView(), needsMe: [], apps: envHomeView().apps.map((a) => ({ ...a, needsMe: 0 })) };
    renderView(home, { asOf: home.asOf, items: [] });
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    expect(screen.queryByText('nothing in the environment')).toBeNull();
    const card = within(screen.getByRole('region', { name: 'Metrics' })).getByRole('region', { name: 'Needs me count' });
    expect(within(card).getByText('0').className).not.toMatch(/warnInk/);
  });

  it('needsOf merges the two views oldest first', () => {
    const merged = needsOf(envHomeView(), envAttentionView());
    expect(merged.map((n) => n.from)).toEqual(['attention', 'session', 'attention', 'session', 'session']);
    expect([...merged].sort((a, b) => a.since.localeCompare(b.since))).toEqual(merged);
  });

  it('a degraded environment is said by the breadcrumb, not twice in the head', () => {
    const home = envHomeView();
    renderView({ ...home, head: { ...home.head, health: 'degraded' } }, envAttentionView());
    expect(within(screen.getByRole('banner')).queryByText('Degraded')).toBeNull();
  });

  it('a node that stopped reporting pulses (the exception); an up node is steady', () => {
    const home = envHomeView();
    renderView({ ...home, nodes: home.nodes.map((n, i) => (i === 1 ? { ...n, state: 'stale' as const } : n)) }, envAttentionView());
    const nodes = within(screen.getByRole('region', { name: 'Nodes' })).getAllByRole('listitem');
    expect(within(nodes[0]!).getByText('Up').closest('[data-pulse]')).toBeNull();
    expect(within(nodes[1]!).getByText('Not reporting').closest('[data-pulse]')).not.toBeNull();
  });

  it('the lists: the nodes to Nodes, then the recent changes across apps, each to its app\'s Deployments', async () => {
    renderAt('?source=mock');
    await screen.findByRole('region', { name: 'Needs me' });
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Apps', 'Needs me', 'Nodes', 'Recent']);
    const nodes = screen.getByRole('region', { name: 'Nodes' });
    expect(within(nodes).getByRole('link', { name: 'Nodes' }).getAttribute('href')).toMatch(/\/nodes$/);
    const rows = within(nodes).getAllByRole('listitem');
    expect(rows.map((r) => r.firstElementChild!.textContent)).toEqual(['local-1', 'local-2', 'local-3']);
    expect(within(rows[0]!).getByText('Up')).toBeTruthy();
    expect(within(rows[0]!).getByText('8 sessions on it now')).toBeTruthy();
    expect(nodeSessionsWords(1)).toBe('1 session on it now');
    expect(nodeSessionsWords(1, false)).toBe('1 session when last reported');
    expect(within(rows[0]!).getByText('0.1.0-dev.1')).toBeTruthy();
    const recent = screen.getByRole('region', { name: 'Recent' });
    const changes = within(recent).getAllByRole('listitem');
    expect(changes).toHaveLength(5);
    expect(changes.map((c) => c.querySelector('a')!.textContent)).toEqual(['rpg', 'rpg', 'support', 'support', 'support']);
    expect(changes[2]!.querySelector('a')!.getAttribute('href')).toMatch(/\/apps\/support\/deployments$/);
    expect(within(changes[1]!).getByText(/published/).textContent).toBe('published r31');
    expect(within(changes[1]!).getByRole('link', { name: 'r31' }).getAttribute('href')).toMatch(/\/revisions\/r31$/);
  });
});

describe('the environment Overview on the API source', () => {
  // the node's two views, as a real node sent them (data/api/__fixtures__), answered by a stubbed fetch
  const answer = (routes: Record<string, () => Response>) => vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = new URL(String(input), 'http://console.test').pathname;
    const r = routes[path];
    return r ? r() : new Response(JSON.stringify({ code: 'not_found.route', reason: path }), { status: 404 });
  });
  const json = (body: unknown, status = 200) => () => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  afterEach(() => vi.restoreAllMocks());

  it('reads views/home and views/attention from the node and draws the page on them', async () => {
    const fetchSpy = answer({ '/v1/admin/views/home': json(home), '/v1/admin/views/attention': json(attention) });
    renderAt('?source=api');
    expect((await screen.findAllByText('seed-held-calls')).length).toBeGreaterThan(0);
    expect(screen.getByText(/managed identities are on with the development token secret/)).toBeTruthy();
    const paths = fetchSpy.mock.calls.map(([u]) => new URL(String(u), 'http://console.test').pathname);
    expect(paths).toEqual(expect.arrayContaining(['/v1/admin/views/home', '/v1/admin/views/attention']));
  });

  it('a node that refuses the caller is the sign-in state, its button opening the sign-in drawer', async () => {
    answer({
      '/v1/admin/views/home': json({ code: 'auth.unauthenticated', reason: 'no credentials' }, 401),
      '/v1/admin/views/attention': json({ code: 'auth.unauthenticated', reason: 'no credentials' }, 401),
    });
    renderAt('?source=api');
    const alert = await screen.findByRole('alert');
    expect(within(alert).getByText(/auth\.unauthenticated/)).toBeTruthy();
    // the node will not say who this is (its me refused), so the console's own sign-in is offered once that is known
    expect(await within(alert).findByText('This browser holds no token. Sign in with a token to read it.')).toBeTruthy();
    expect(within(alert).queryByText(/arbor\.token/)).toBeNull();
    expect(within(alert).getByRole('button', { name: 'Sign in' }).getAttribute('aria-haspopup')).toBe('dialog');
    expect(within(alert).queryByRole('link')).toBeNull();
    expect(screen.queryByRole('region', { name: 'Status' })).toBeNull();
  });
});

describe('the environment Overview on the attention kinds the node adds', () => {
  beforeEach(() => resetLiveEnvMock());

  it('lists a drifting tunable and calls with no price in Needs me, each to the page that owns it, and an unknown kind as a plain row with its name and no way out', () => {
    const unknown: AttentionItem = { kind: 'disk_full', what: 'disk_full', since: at(10), routes: { open: '' } };
    const a = envAttentionView();
    renderView(envHomeView(), { ...a, items: [...a.items, ...driftAndUnpricedItems(), unknown] });
    const needs = screen.getByRole('region', { name: 'Needs me' });
    const rows = within(needs).getAllByRole('listitem');
    const row = (word: string) => rows.find((li) => li.textContent!.startsWith(word))!;
    expect(row('Tunable').textContent).toContain('runtime.lease_ttl is set to 45s by ops, but local-2 runs 30s');
    expect(within(row('Tunable')).getByRole('button', { name: 'Open' })).toBeTruthy();
    expect(row('No price').textContent).toContain('the nodes counted 5 model calls with no price');
    expect(row('No price').textContent).toMatch(/since/);
    expect(within(row('disk_full')).queryByRole('button')).toBeNull();
    expect(row('disk_full').textContent).toMatch(/since/);
  });
});

describe('a long node warning in the environment\'s attention list is read whole', () => {
  it('the item\'s sentence is whole in the document, in an element that does not truncate', () => {
    const LONG = 'the autovacuum is off on 5 tables (events, outbox, steps, ledger, claims): their dead rows are never reclaimed, so they grow and every read slows; turn it on for them, ALTER TABLE ... SET (autovacuum_enabled = true), and run VACUUM (ANALYZE) once now so the planner knows their sizes again after the';
    const home = { ...envHomeView(), needsMe: [] };
    renderView(home, { asOf: home.asOf, items: [{ kind: 'node', what: `local-3: ${LONG}`, since: at(5), routes: { open: '/nodes' } }] });
    const el = screen.getByText(`local-3: ${LONG}`);
    expect(el.className).not.toMatch(/truncate/);
    expect(el.closest('[class*="truncate"]')).toBeNull();
  });
});
