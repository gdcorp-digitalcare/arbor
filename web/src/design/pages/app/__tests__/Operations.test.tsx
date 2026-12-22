// The app's Operations as an operator meets it: on the mock, the head, needs me across sessions, the band (the live
// sessions beside the five cards) and the ways out; an empty app quiet; on the API source, the page on a body a real
// node sent. These are the operational assertions the Overview's own test held before the Overview became the page that
// introduces the app (Overview.test.tsx) and links here.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import labels from '../../../data/api/__fixtures__/app-overview-seed-labels.json';
import { render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppOperations, AppOperationsBody, quietOf, sessionsInOrder } from '../Operations';
import { EMPTY_APP, appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import { SESSION } from '../../../story/pages/session-fixture';
import type { AppOverviewView } from '../../../data/appViews';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

function renderAt(search: string, name = 'support') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${name}/operations${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppOperations name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppOverviewView, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.name}/operations${search}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOperationsBody view={view} /></Router></QueryClientProvider>);
}

describe('the app Operations on the mock', () => {
  beforeEach(() => resetLiveAppMocks());

  it('the band: the sessions beside the metrics, in the card\'s priority and sizes', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Status' });
    const metrics = within(band).getByRole('region', { name: 'Metrics' });
    expect(within(band).getAllByRole('region').map((p) => p.getAttribute('aria-label')))
      .toEqual(['Sessions', 'Metrics', 'Spend today', 'Live sessions', 'Needs me count', 'Error rate', 'Steps per second']);
    expect(Array.from(metrics.querySelectorAll('[data-cols]'), (c) => `${c.getAttribute('data-cols')}x${c.getAttribute('data-rows')}`))
      .toEqual(['2x2', '1x1', '1x1', '1x1', '1x1']);
    const spend = within(metrics).getByRole('region', { name: 'Spend today' });
    expect(spend.querySelector('[class*="figure-xl"]')).not.toBeNull();
    expect(within(spend).getByText('$0.1536')).toBeTruthy();
    expect(within(spend).getByText('yesterday $0.1620 by now')).toBeTruthy();
    // the hours as bars, one an hour so far, the hour now filling marked
    const chart = within(spend).getByRole('img', { name: /spend by the hour, 17 hours so far/ });
    expect(chart.querySelectorAll('rect')).toHaveLength(17);
    expect(chart.querySelectorAll('rect[data-now]')).toHaveLength(1);
    const live = within(metrics).getByRole('region', { name: 'Live sessions' });
    expect(within(live).getByText('12')).toBeTruthy();
    expect(within(live).getByText('23 opened today')).toBeTruthy();
    const needs = within(metrics).getByRole('region', { name: 'Needs me count' });
    // warn when anything waits: the count in the hazard's ink, the oldest named
    expect(within(needs).getByText('3').className).toMatch(/warnInk/);
    expect(within(needs).getByText(/^oldest: parked in billing-dispute, 58m ago$/)).toBeTruthy();
    expect(within(metrics).getByRole('region', { name: 'Error rate' }).textContent).toContain('1.5%');
    expect(within(metrics).getByRole('region', { name: 'Steps per second' }).textContent).toContain('1.8');
  });

  it('the sessions: seven rows, the ones waiting first, each its state, a link to its Overview, its id, people, spent, when; +N to Sessions', async () => {
    renderAt('?source=mock');
    const card = await screen.findByRole('region', { name: 'Sessions' });
    // a figure appears once: the count is the Live sessions card's, not the list's head
    expect(within(card).getByRole('heading', { level: 2, name: 'Sessions' }).nextElementSibling).toBeNull();
    const rows = within(card).getAllByRole('listitem');
    expect(rows).toHaveLength(7);
    expect(rows.map((r) => r.querySelector('a')!.textContent)).toEqual(['support-main', 'billing-dispute', 'refund-request', 'order-tracking', 'address-change', 'warranty-claim', 'returns-desk']);
    const main = rows[0]!;
    expect(within(main).getByText('Waiting')).toBeTruthy();
    expect(main.querySelector('a')!.getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}$`));
    expect(within(main).getByText('0ee431f0')).toBeTruthy();
    // the id tag is a mark here, not a copy control
    expect(main.querySelector('button')).toBeNull();
    expect(within(main).getByTitle('15 participants')).toBeTruthy();
    expect(within(main).getByText('$0.0023')).toBeTruthy();
    expect(within(rows[1]!).getByText('Parked')).toBeTruthy();
    expect(within(rows[2]!).getByText('Running')).toBeTruthy();
    const more = within(card).getByRole('link', { name: '5 more live sessions, in Sessions' });
    expect(more.getAttribute('href')).toMatch(/\/apps\/support\/sessions$/);
    expect(more.textContent).toBe('+5 more');
  });

  it('the sessions\' order: waiting first, each group in the view\'s order', () => {
    const rows = appOverviewView().sessions.rows;
    const reversed = [...rows].reverse();
    const ordered = sessionsInOrder(reversed);
    expect(ordered.slice(0, 2).map((r) => r.label)).toEqual(['billing-dispute', 'support-main']);
    expect(ordered.slice(2).map((r) => r.label)).toEqual(reversed.filter((r) => r.waiting === 0).map((r) => r.label));
  });

  it('needs me: on its surface, across sessions, one anatomy per kind, each naming its session and actor', async () => {
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    expect(needs.hasAttribute('data-waiting')).toBe(true);
    // the count is the card's; the heading says across how many sessions
    expect(within(needs).getByText('in 2 sessions')).toBeTruthy();
    const items = within(needs).getAllByRole('listitem');
    const anatomy = items.map((li) => {
      const [icon, kind, what, verbs] = Array.from(li.children);
      return {
        icon: Array.from(icon!.querySelector('svg')!.classList).find((c) => c.startsWith('tabler-icon-') && c !== 'tabler-icon'),
        kind: kind!.textContent,
        session: within(what as HTMLElement).getAllByRole('link')[0]!.textContent,
        verbs: Array.from(verbs!.querySelectorAll('button'), (b) => b.textContent),
      };
    });
    expect(anatomy).toEqual([
      { icon: 'tabler-icon-player-pause', kind: 'Parked', session: 'billing-dispute', verbs: ['Unpark', 'Raise cap'] },
      { icon: 'tabler-icon-hand-stop', kind: 'Held call', session: 'support-main', verbs: ['Approve', 'Deny', 'Answer…'] },
      { icon: 'tabler-icon-alert-triangle', kind: 'Failed', session: 'support-main', verbs: ['Open step 32'] },
    ]);
    expect(within(items[1]!).getByText('lookup-order')).toBeTruthy();
    expect(within(items[1]!).getByRole('link', { name: 'support-main' }).getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}$`));
    // Approve on the first held call is the page's one primary
    expect(within(items[1]!).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
    // above the band: what waits on a person comes first on this page
    const band = screen.getByRole('region', { name: 'Status' });
    expect(needs.compareDocumentPosition(band) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('needs me: a held call reads as on the session\'s Overview, its prompt a line, who it is asked of, its deadline at the end', () => {
    renderView(appOverviewView());
    const held = within(screen.getByRole('region', { name: 'Needs me' })).getByText('lookup_order').closest('li')!;
    const [, prompt, meta] = Array.from(held.children[2]!.children) as HTMLElement[];
    expect(prompt!.textContent).toBe('Order A-20481 is past its delivery date; may I ask the carrier for a trace?');
    expect(meta!.textContent).toMatch(/asked of the operators/);
    expect(meta!.lastElementChild!.textContent).toMatch(/^expires in \dm$/);
  });

  it('needs me with nothing waiting is not drawn (owner review 2026-11-10); the card\'s count plain', () => {
    renderView({ ...appOverviewView(), needsMe: [] });
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    const card = within(screen.getByRole('region', { name: 'Metrics' })).getByRole('region', { name: 'Needs me count' });
    expect(within(card).getByText('0').className).not.toMatch(/warnInk/);
  });

  it('an empty app is quiet: no band of zeros, no needs me, one line', () => {
    const view = appOverviewView(EMPTY_APP);
    expect(quietOf(view)).toBe(true);
    expect(quietOf(appOverviewView())).toBe(false);
    renderView(view);
    expect(screen.queryByRole('region', { name: 'Status' })).toBeNull();
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    expect(screen.getByText('No sessions today, so nothing spent.')).toBeTruthy();
  });

  it('the head: the eyebrow, the title Operations, the app\'s name and its steady state', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Operations' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App');
    const header = title.closest('header')!;
    expect(header.textContent).toContain('support');
    expect(within(header).getByText('Serving').closest('[data-pulse]')).toBeNull();
  });

  it('the ways out: the recent deployments, then the Revisions line', async () => {
    renderAt('?source=mock');
    const deploys = await screen.findByRole('region', { name: 'Recent deployments' });
    expect(within(deploys).getByRole('link', { name: 'Deployments' }).getAttribute('href')).toMatch(/\/apps\/support\/deployments$/);
    expect(within(deploys).getAllByRole('listitem')).toHaveLength(4);
    const revisions = screen.getByRole('link', { name: 'the draft has 3 changes' });
    expect(revisions.getAttribute('href')).toMatch(/\/apps\/support\/revisions$/);
    expect(revisions.parentElement!.textContent).toBe('Revisions the draft has 3 changes, staged by richard 2h ago');
  });
});

describe('the app Operations on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/overview and draws the page on it: the parked session, the label move', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(labels), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'seed-labels');
    expect((await screen.findAllByText(/cap reached: the session cap on steps was reached/)).length).toBeGreaterThan(0);
    expect(screen.queryByRole('alert')).toBeNull();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'seed-labels'}/view/overview`);
  });
});
