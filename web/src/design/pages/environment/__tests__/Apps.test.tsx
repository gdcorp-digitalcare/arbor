// The environment's Apps as an operator meets it: on the mock, the page's head
// (its name, the intro) with the one verb (Create app, the CLI's recipe and a
// paragraph for a coding agent), the
// list by name with its columns (the tally beside the name, never a reorder),
// a row's drawer by its ?peek=; the search only past ten apps; the empty state
// as the recipe; on the API source, the node's views/apps, the list and a drawer.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import apps from '../../../data/api/__fixtures__/views-apps.json';
import appsHeld from '../../../data/api/__fixtures__/views-apps-held.json';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvApps, EnvAppsBody, INTRO, NAMED, SEARCH_FROM, agentNoteOf, kindsOf, matching, namedOf, recipeOf, tallyWords } from '../Apps';
import { envAppsView, resetLiveEnvMock } from '../../../data/mock/env';
import type { EnvAppsRow, EnvAppsView } from '../../../data/envViews';

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `/apps${search}` });
  // useQueryState's set reads the window's query to merge into, so the window carries the same one
  window.history.replaceState(null, '', `/apps${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><EnvApps /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: EnvAppsView) {
  const { hook, searchHook } = memoryLocation({ path: '/apps' });
  window.history.replaceState(null, '', '/apps');
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><EnvAppsBody view={view} /></Router>
    </QueryClientProvider>,
  );
}

/** The list's rows, each its app's name. */
const names = () => within(screen.getByRole('table', { name: 'Apps' })).getAllByRole('row').slice(1)
  .map((r) => r.querySelector('td:nth-child(2) a')?.textContent).filter((t): t is string => t !== undefined);

const rowOf = (name: string) => screen.getByRole('link', { name }).closest('tr')!;

/** n apps, by name, from rpg's row (the search's fixture). */
function many(n: number): EnvAppsView {
  const v = envAppsView();
  const base = v.apps[0]!;
  const apps: EnvAppsRow[] = Array.from({ length: n }, (_, i) => ({ ...base, name: `app-${String(i + 1).padStart(2, '0')}`, summary: i === 6 ? 'Files the weekly invoices.' : base.summary }));
  return { ...v, apps };
}

describe('the environment Apps on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, the environment\'s health steady, the fact line, what an app is, the one verb', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Apps' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    // the health is the breadcrumb's first crumb's, not the title's
    expect(within(header).queryByText('Healthy')).toBeNull();
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(INTRO).toMatch(/project with the Arbor CLI/);
    expect(INTRO).toMatch(/revision/);
    expect(INTRO).toMatch(/ingresses/);
    expect(header.querySelector('p')!.textContent).toBe('2 apps·2 serving'.replace('·', ''));
    expect(within(header).getAllByRole('button').map((b) => b.textContent)).toEqual(['Create app']);
    // no aggregates: no cards, no totals row; two apps, so no search
    expect(screen.queryByRole('region', { name: 'Metrics' })).toBeNull();
    expect(screen.queryByRole('searchbox')).toBeNull();
  });

  it('the list: its columns, by name (trouble is a tally, never a reorder), a row\'s cells', async () => {
    renderAt('?source=mock');
    const table = await screen.findByRole('table', { name: 'Apps' });
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent))
      .toEqual(['State', 'App', 'Latest', 'Other ingresses', 'Roots', 'Sessions', 'Steps/s', 'Spend today', 'Errors']);
    // support needs me and still comes second
    expect(names()).toEqual(['rpg', 'support']);
    const support = rowOf('support');
    const cells = Array.from(support.querySelectorAll('td'));
    // serving is the healthy steady state: a steady dot, no pulse
    expect(within(cells[0]!).getByText('Serving').closest('[data-pulse]')).toBeNull();
    expect(within(cells[1]!).getByRole('link', { name: 'support' }).getAttribute('href')).toMatch(/\/apps\/support$/);
    expect(within(cells[1]!).getByText('1 call held · 1 stopped · 1 failed · 1 webhook failing')).toBeTruthy();
    expect(cells[1]!.querySelector('[data-mark="HazardTag"]')).not.toBeNull();
    expect(within(cells[1]!).getByText(/^Support answers a store's customers/)).toBeTruthy();
    expect(within(cells[2]!).getByText('latest → r2')).toBeTruthy();
    expect(within(cells[2]!).getByText(/^published/).textContent).toBe('published 3d ago');
    expect(within(cells[3]!).getByText('canary → r2 · partners → r2')).toBeTruthy();
    expect(within(cells[3]!).getAllByText(/^(http|a2a)$/).map((t) => t.textContent)).toEqual(['http', 'a2a']);
    expect(within(cells[4]!).getAllByRole('img').map((m) => m.getAttribute('aria-label'))).toEqual(['instanced agent', 'relay']);
    expect(cells[4]!.textContent).toContain('front');
    expect(cells[5]!.textContent).toMatch(/^12/);
    expect(cells[8]!.textContent).toBe('1.5%');
    // a quiet row: no tally, its only ingress named
    const rpg = rowOf('rpg');
    expect(rpg.querySelector('[data-mark="HazardTag"]')).toBeNull();
    expect(within(rpg).getByText('none: latest only')).toBeTruthy();
  });

  it('a row opens the app\'s drawer: its head, facts, figures, needs me with the way out of each, Open page', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Apps' });
    fireEvent.click(within(rowOf('support')).getByText('latest → r2'));
    // named by its title, the app's name (the kind is the eyebrow)
    const drawer = await screen.findByRole('dialog', { name: 'support' });
    expect(within(drawer).getByRole('heading', { name: 'support' })).toBeTruthy();
    expect(await within(drawer).findByText('Serving')).toBeTruthy();
    expect(drawer.querySelector('p + p')!.textContent).toMatch(/^ingress latest → r2.*release 0\.1\.0-dev\.1.*published 3d ago by richard.*3 ingresses http, a2a.*roots front, archivist/);
    const figures = within(drawer).getByRole('group', { name: 'Figures' });
    expect(figures.textContent).toContain('12');
    expect(figures.textContent).toContain('1.5%');
    const needs = within(drawer).getByRole('region', { name: 'Needs me' });
    expect(within(needs).getByText('1 call held · 1 stopped · 1 failed · 1 webhook failing')).toBeTruthy();
    // the sessions' items with their verbs, then the webhook with the way to its page
    expect(within(needs).getAllByRole('button').map((b) => b.textContent)).toEqual(['Unpark', 'Raise cap', 'Approve', 'Deny', 'Answer…', expect.stringMatching(/^Open step \d+$/), 'Open']);
    expect(within(needs).getByText('3 deliveries to billing-hook failed and were given up on (dead-lettered)')).toBeTruthy();
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(/\/apps\/support$/);
  });

  it('a quiet app\'s drawer: nothing waiting', async () => {
    renderAt('?source=mock&peek=app:rpg');
    const drawer = await screen.findByRole('dialog', { name: 'rpg' });
    expect(await within(drawer).findByText('nothing waiting')).toBeTruthy();
    expect(within(within(drawer).getByRole('region', { name: 'Needs me' })).getByText('nothing waiting')).toBeTruthy();
  });

  it('Create app opens the recipe: apps are made with the CLI in a project; a prompt for a coding agent first, then the commands with this environment filled in', async () => {
    // a clipboard, so each command has its copy control
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: vi.fn(async () => {}) }, configurable: true });
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Apps' });
    fireEvent.click(screen.getByRole('button', { name: 'Create app' }));
    const drawer = await screen.findByRole('dialog', { name: 'Create app' });
    expect(within(drawer).getByText(/^Arbor apps are not made in this console/)).toBeTruthy();
    // what init writes, as the CLI writes it
    for (const f of ['arbor.yaml', 'app.ts', 'package.json', 'prompts/', 'AGENTS.md']) expect(within(drawer).getAllByText(f).length).toBeGreaterThan(0);
    const codes = Array.from(drawer.querySelectorAll('code'), (c) => c.textContent);
    expect(codes).toEqual(['arbor init --name <app>', 'arbor dev watch', 'arbor deploy --env local']);
    // the prompt comes before the commands (owner review 2026-11-10: guidance offers a prompt before a command)
    const agent = within(drawer).getByRole('region', { name: 'Tell your coding agent' });
    const yourself = within(drawer).getByRole('region', { name: 'Or run the commands yourself' });
    expect(agent.compareDocumentPosition(yourself) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(agent).getByText(agentNoteOf('local'))).toBeTruthy();
    expect(agentNoteOf('local')).toMatch(/arbor docs get docs\/agent\.md/);
    expect(within(agent).getByRole('button', { name: 'Copy the prompt' })).toBeTruthy();
    expect(within(yourself).getAllByRole('button', { name: 'Copy' })).toHaveLength(3);
    Reflect.deleteProperty(navigator, 'clipboard');
  });
});

describe('the environment Apps, its states', () => {
  it('the search appears only past ten apps, by name and by the sheet\'s line', async () => {
    const { unmount } = renderView(many(SEARCH_FROM));
    expect(screen.queryByRole('searchbox')).toBeNull();
    unmount();
    renderView(many(SEARCH_FROM + 2));
    const box = screen.getByRole('searchbox', { name: 'Search apps' });
    expect(names()).toHaveLength(12);
    fireEvent.change(box, { target: { value: 'app-1' } });
    await waitFor(() => expect(names()).toEqual(['app-10', 'app-11', 'app-12']));
    fireEvent.change(box, { target: { value: 'INVOICES' } });
    await waitFor(() => expect(names()).toEqual(['app-07']));
    fireEvent.change(box, { target: { value: 'no such app' } });
    await waitFor(() => expect(screen.getByText('No apps match.')).toBeTruthy());
    fireEvent.click(screen.getByRole('button', { name: 'Clear the search' }));
    await waitFor(() => expect(names()).toHaveLength(12));
  });

  it('no apps: what an app is, and the recipe as the body', () => {
    renderView({ ...envAppsView(), apps: [] });
    expect(screen.queryByRole('table', { name: 'Apps' })).toBeNull();
    const empty = screen.getByRole('region', { name: 'No apps yet' });
    expect(within(empty).getByText(/^There is no app here yet/)).toBeTruthy();
    expect(within(empty).getByText(agentNoteOf('local'))).toBeTruthy();
    expect(Array.from(empty.querySelectorAll('code'), (c) => c.textContent)).toEqual(['arbor init --name <app>', 'arbor dev watch', 'arbor deploy --env local']);
  });

  it('a paused app says so', () => {
    const v = envAppsView();
    renderView({ ...v, apps: v.apps.map((a) => (a.name === 'rpg' ? { ...a, state: 'paused' } : a)) });
    expect(within(rowOf('rpg')).getByText('Paused')).toBeTruthy();
  });

  it('the words: the tally, the kinds, the search, the recipe', () => {
    expect(tallyWords({ held: 12, failed: 1, parked: 3, webhook: 2, schedule: 1 })).toEqual(['12 calls held', '3 stopped', '1 failed', '2 webhooks failing', '1 schedule failing']);
    expect(tallyWords({ held: 0, failed: 0, parked: 0, webhook: 0, schedule: 0 })).toEqual([]);
    const support = envAppsView().apps[1]!;
    expect(kindsOf(support)).toEqual(['http', 'a2a']);
    expect(matching(envAppsView().apps, '  TABLETOP ').map((r) => r.name)).toEqual(['rpg']);
    expect(matching(envAppsView().apps, '').map((r) => r.name)).toEqual(['rpg', 'support']);
    expect(recipeOf('staging', 'https://arbor.example').map((c) => c.command)).toEqual([
      'arbor init --name <app>', 'arbor env set --name staging --host https://arbor.example', 'arbor env login --env staging --code <invite>', 'arbor deploy --env staging',
    ]);
    expect(recipeOf('local').map((c) => c.command)).toEqual(['arbor init --name <app>', 'arbor dev watch', 'arbor deploy --env local']);
  });

  it('a complex app: its ingresses and roots past a few become a count, the whole list on its tooltip', () => {
    expect(namedOf(['a → r1', 'b → r2'], NAMED.ingresses, 'ingress', 'ingresses')).toEqual({ shown: 'a → r1 · b → r2', rest: 0 });
    expect(namedOf(['a → r1', 'b → r2', 'c → r3', 'd → r4'], NAMED.ingresses, 'ingress', 'ingresses')).toEqual({ shown: 'a → r1 · +3 more ingresses', rest: 3 });
    const v = envAppsView();
    const support = v.apps.find((a) => a.name === 'support')!;
    const big = {
      ...support,
      ingresses: [...support.ingresses, ...['eu', 'us', 'beta', 'partners-2'].map((n) => ({ name: n, kind: 'http' as const, public: true, revision: 'r2' }))],
      roots: [...support.roots, ...['billing', 'returns', 'escalation'].map((n) => ({ name: n, kind: 'agent' as const }))],
    };
    renderView({ ...v, apps: v.apps.map((a) => (a.name === 'support' ? big : a)) });
    const row = rowOf('support');
    expect(within(row).getAllByText(/\+\d+ more ingresses$/).length).toBeGreaterThan(0);
    expect(within(row).getByText(/^\+3 more$/)).toBeTruthy();
    // the roots named stay at the few
    expect(within(row).getAllByRole('img').length).toBeLessThanOrEqual(NAMED.roots);
  });
});

describe('the environment Apps on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  /** The node's views/apps: the list, or (with ?app=) the one app with its items. */
  function serve() {
    return vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(String(input), 'http://console.test');
      const body = url.searchParams.get('app') === 'seed-held-calls' ? appsHeld : apps;
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
  }

  it('reads the node\'s views/apps and draws the list on it, the environment named as the node names it', async () => {
    const fetchSpy = serve();
    renderAt('?source=api');
    const table = await screen.findByRole('table', { name: 'Apps' });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(table).getByRole('link', { name: 'care' })).toBeTruthy();
    expect(screen.getByRole('heading', { level: 1, name: 'Apps' })).toBeTruthy();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe('/v1/admin/views/apps');
    fireEvent.click(screen.getByRole('button', { name: 'Create app' }));
    const drawer = await screen.findByRole('dialog', { name: 'Create app' });
    expect(within(drawer).getByText('arbor deploy --env local')).toBeTruthy();
  });

  it('the drawer from the URL reads the one app with its items: the held refund', async () => {
    const fetchSpy = serve();
    renderAt('?source=api&peek=app:seed-held-calls');
    const drawer = await screen.findByRole('dialog', { name: 'seed-held-calls' });
    expect((await within(drawer).findAllByText(/refund/)).length).toBeGreaterThan(0);
    expect(fetchSpy.mock.calls.some(([u]) => new URL(String(u), 'http://console.test').searchParams.get('app') === 'seed-held-calls')).toBe(true);
  });

  it('the drawer lists an app\'s calls with no price and a kind it does not know, the unknown as a plain row without a way out', async () => {
    const body = JSON.parse(JSON.stringify(appsHeld));
    body.apps[0].items.outside = [
      { kind: 'unpriced', since: '2026-11-09T06:00:00Z', last_at: '2026-11-09T11:35:00Z', count: 5, app: 'seed-held-calls', models: [{ provider: 'local', model: 'qwen', count: 5 }] },
      { kind: 'disk_full', since: '2026-11-09T07:00:00Z', app: 'seed-held-calls' },
    ];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&peek=app:seed-held-calls');
    const drawer = await screen.findByRole('dialog', { name: 'seed-held-calls' });
    const priced = (await within(drawer).findByText(/the nodes counted 5 model calls with no price/)).closest('li')!;
    expect(priced.textContent).toMatch(/^No price/);
    expect(within(priced).getByRole('button', { name: 'Open' })).toBeTruthy();
    const unknown = within(drawer).getAllByText('disk_full')[0]!.closest('li')!;
    expect(within(unknown).queryByRole('button')).toBeNull();
    expect(unknown.textContent).toMatch(/since/);
  });

  it('a long node warning in an app\'s drawer is read whole, in an element that does not truncate', async () => {
    const LONG = 'the autovacuum is off on 5 tables (events, outbox, steps, ledger, claims): their dead rows are never reclaimed, so they grow and every read slows; turn it on for them, ALTER TABLE ... SET (autovacuum_enabled = true), and run VACUUM (ANALYZE) once now so the planner knows their sizes again after the';
    const body = JSON.parse(JSON.stringify(appsHeld));
    body.apps[0].items.outside = [{ kind: 'node', since: '2026-11-09T07:00:00Z', app: 'seed-held-calls', nodes: ['local-3'], code: 'store_never_analyzed', reason: LONG }];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&peek=app:seed-held-calls');
    const drawer = await screen.findByRole('dialog', { name: 'seed-held-calls' });
    const el = await within(drawer).findByText(`local-3: ${LONG}`);
    expect(el.className).not.toMatch(/truncate/);
    expect(el.closest('[class*="truncate"]')).toBeNull();
  });
});
