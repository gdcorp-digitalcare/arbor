// The app's Sessions as an operator meets it: on the mock, the app's head with
// no action bar, the filter column (the search over label, id and external id,
// the states with their counts, needs me, replays hidden until asked, the
// choices; at 768 and under a disclosure, ?filters=shown), the strip of when
// the listed sessions opened, the list newest first with its columns (the
// session's name alone in its cell, its id a column of its own), More at its
// foot, a row's drawer by its ?peek=; on the API source, the node's
// view/sessions drawn.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import care from '../../../data/api/__fixtures__/view-app-sessions-care.json';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppSessions, NO_FILTERS, queryOf, retentionWords, rowState } from '../Sessions';
import { resetLiveAppMocks } from '../../../data/mock/app';
import { appSessionsView, resetLiveSessionsMocks } from '../../../data/mock/sessions';
import { SESSIONS_STATES, type SessionsQuery, type SessionsView } from '../../../data/sessionsViews';
import { SESSION } from '../../../story/pages/session-fixture';

function renderAt(search: string, name = 'support') {
  const { hook, searchHook, history } = memoryLocation({ path: `/apps/${name}/sessions${search}`, record: true });
  lastHistory = history;
  // useQueryState's set reads the window's query to merge into, so the window carries the same one (the source stays when a drawer opens)
  window.history.replaceState(null, '', `/apps/${name}/sessions${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppSessions name={name} /></Router>
    </QueryClientProvider>,
  );
}

/** The memory location's history of the last render: where a row's click went. */
let lastHistory: string[] = [];

/** The list's body rows (not the foot), each row's session label. */
const labels = () => within(screen.getByRole('table', { name: 'Sessions' })).getAllByRole('row').slice(1)
  .map((r) => r.querySelector('td:nth-child(2) a')?.textContent).filter((t): t is string => t !== undefined);

const rowOf = (label: string) => screen.getAllByRole('link', { name: label })[0]!.closest('tr')!;

describe('the app Sessions on the mock', () => {
  beforeEach(() => { resetLiveAppMocks(); resetLiveSessionsMocks(); });

  it('the head: the eyebrow, the name and its state, the fact line with the retention, no action bar', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Sessions');
    expect(within(header).getByText('Serving')).toBeTruthy();
    expect(Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent))
      .toEqual(['environment local', 'ingress latest → r2', 'closed sessions archived after 7 days', 'never purged', expect.stringMatching(/^since [A-Z][a-z]{2} \d+$/)]);
    // the card names no page verb
    expect(header.querySelector('button')).toBeNull();
    expect(screen.queryByRole('group', { name: 'App actions' })).toBeNull();
    // no vitals block: the counts are the chips'
    expect(screen.queryByRole('region', { name: 'Metrics' })).toBeNull();
  });

  it('the list: its columns, newest first, a row its state, label, id, external id, people, ingress and root, revision, spent, steps, times', async () => {
    renderAt('?source=mock');
    const table = await screen.findByRole('table', { name: 'Sessions' });
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent))
      .toEqual(['State', 'Session', 'Id', 'External id', 'Partition', 'Participants', 'Ingress · root', 'Revision', 'Spent', 'Steps', 'Opened', 'Last activity', 'Peek']);
    const ls = labels();
    expect(ls).toHaveLength(25);
    expect(ls[0]).toBe('support-main');
    const main = rowOf('support-main');
    const cells = Array.from(main.querySelectorAll('td'));
    expect(within(cells[0]!).getByText('Waiting')).toBeTruthy();
    // the needs-me mark before the state
    expect(within(cells[0]!).getByText('2 waiting on a human')).toBeTruthy();
    expect(cells[0]!.querySelector('svg.tabler-icon-hand-stop')).not.toBeNull();
    // the session's cell is its name and nothing else
    expect(cells[1]!.textContent).toBe('support-main');
    // the id is a column of its own, plain mono, not a copy control (the drawer copies it)
    expect(cells[2]!.textContent).toBe('0ee431f0');
    expect(cells[2]!.querySelector('[class*="mono"]')).not.toBeNull();
    expect(cells[2]!.querySelector('button')).toBeNull();
    expect(cells[3]!.textContent).toBe('TCK-48213');
    expect(cells[3]!.querySelector('[class*="mono"]')).not.toBeNull();
    expect(cells[4]!.textContent).toBe('default');
    expect(within(cells[5]!).getByTitle('15 participants').querySelectorAll('[aria-hidden="true"]').length).toBeGreaterThanOrEqual(3);
    expect(cells[6]!.textContent).toBe('latestfront');
    expect(cells[7]!.textContent).toBe('r2');
    expect(cells[8]!.textContent).toBe('$0.0023');
    expect(cells[9]!.textContent).toBe('36');
    // no placement column with one placement; the peek control at the row's end
    expect(cells).toHaveLength(13);
    expect(within(cells[12]!).getByRole('button', { name: 'Peek at support-main' })).toBeTruthy();
    // a closed session's state is its outcome's
    expect(within(rowOf('billing-question')).getByText('Failed')).toBeTruthy();
    expect(within(rowOf('parcel-lost')).getByText('Succeeded')).toBeTruthy();
  });

  it('no chip sits in the session name\'s cell, replays shown or not: the replay mark is a Kind column of its own', async () => {
    renderAt('?source=mock');
    const table = await screen.findByRole('table', { name: 'Sessions' });
    // a chip is the kit's Tag or IdTag (both draw a `tag` class)
    const nameCells = () => within(table).getAllByRole('row').slice(1).map((r) => r.querySelector('td:nth-child(2)')).filter((c): c is HTMLTableCellElement => c?.querySelector('a') != null);
    expect(nameCells()).toHaveLength(25);
    for (const c of nameCells()) expect(c.querySelector('[class*="tag"]'), c.textContent ?? '').toBeNull();
    fireEvent.click(screen.getByRole('switch', { name: 'Show replays' }));
    await waitFor(() => expect(within(table).getByRole('columnheader', { name: 'Kind' })).toBeTruthy());
    await waitFor(() => expect(within(table).getAllByText('replay')).toHaveLength(2));
    for (const c of nameCells()) expect(c.querySelector('[class*="tag"]'), c.textContent ?? '').toBeNull();
    for (const t of within(table).getAllByText('replay')) expect(t.closest('td')!.querySelector('a')).toBeNull();
  });

  it('the states in the column: each with its count; choosing one narrows the list, archived only when asked, greyed', async () => {
    renderAt('?source=mock');
    const column = await screen.findByRole('complementary', { name: 'Filters' });
    const chips = within(column).getByRole('group', { name: 'States' });
    expect(within(chips).getAllByRole('button').map((b) => b.textContent))
      .toEqual(['Running4', 'Waiting1', 'Parked1', 'Idle6', 'Closed21', 'Archived6']);
    // none chosen: every state but archived
    expect(within(screen.getByRole('table', { name: 'Sessions' })).getAllByRole('row').some((r) => r.hasAttribute('data-archived'))).toBe(false);
    fireEvent.click(within(chips).getByRole('button', { name: /^Waiting/ }));
    expect(within(chips).getByRole('button', { name: /^Waiting/ }).getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => expect(labels()).toEqual(['support-main']));
    fireEvent.click(within(chips).getByRole('button', { name: /^Parked/ }));
    await waitFor(() => expect(labels()).toEqual(['support-main', 'billing-dispute']));
    fireEvent.click(within(chips).getByRole('button', { name: /^Waiting/ }));
    fireEvent.click(within(chips).getByRole('button', { name: /^Parked/ }));
    fireEvent.click(within(chips).getByRole('button', { name: /^Archived/ }));
    await waitFor(() => expect(labels()).toHaveLength(6));
    const table = screen.getByRole('table', { name: 'Sessions' });
    expect(within(table).getAllByRole('row').slice(1).filter((r) => r.hasAttribute('data-archived'))).toHaveLength(6);
  });

  it('needs me only: the sessions with something waiting', async () => {
    renderAt('?source=mock');
    const sw = await screen.findByRole('switch', { name: /Needs me only/ });
    expect(sw.closest('label')!.textContent).toBe('Needs me only 2');
    fireEvent.click(sw);
    await waitFor(() => expect(labels()).toEqual(['support-main', 'billing-dispute']));
  });

  it('replays: hidden by default, shown by the switch with a replay tag', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Sessions' });
    expect(screen.queryByText('replay')).toBeNull();
    expect(screen.getByText(/25 of 33/)).toBeTruthy();
    fireEvent.click(screen.getByRole('switch', { name: 'Show replays' }));
    await waitFor(() => expect(screen.getAllByText('replay')).toHaveLength(2));
    const replay = screen.getAllByText('replay')[0]!.closest('tr')!;
    expect(replay.hasAttribute('data-replay')).toBe(true);
    expect(within(replay).getAllByRole('link')[0]!.textContent).toBe('support-main');
    expect(screen.getByText(/25 of 35/)).toBeTruthy();
  });

  it('the search matches a label, an id\'s start and the caller\'s external id', async () => {
    renderAt('?source=mock');
    const box = await screen.findByRole('searchbox', { name: 'Search sessions' });
    fireEvent.change(box, { target: { value: 'TCK-48151' } });
    await waitFor(() => expect(labels()).toEqual(['vip-escalation']));
    fireEvent.change(box, { target: { value: '0ee431' } });
    await waitFor(() => expect(labels()).toEqual(['support-main']));
    fireEvent.change(box, { target: { value: 'carrier:' } });
    await waitFor(() => expect(labels()).toEqual(['late-delivery', 'late-delivery', 'late-delivery']));
    fireEvent.change(box, { target: { value: 'no such thing' } });
    await waitFor(() => expect(screen.getByText('No sessions match.')).toBeTruthy());
    // the empty list's own Clear
    fireEvent.click(within(screen.getByRole('table', { name: 'Sessions' })).getByRole('button', { name: 'Clear the filters' }));
    await waitFor(() => expect(labels()).toHaveLength(25));
    expect((box as HTMLInputElement).value).toBe('');
    // the column's Clear, there while any filter is set
    const column = screen.getByRole('complementary', { name: 'Filters' });
    expect(within(column).queryByRole('button', { name: 'Clear the filters' })).toBeNull();
    fireEvent.change(box, { target: { value: '0ee431' } });
    await waitFor(() => expect(labels()).toEqual(['support-main']));
    fireEvent.click(within(column).getByRole('button', { name: 'Clear the filters' }));
    await waitFor(() => expect(labels()).toHaveLength(25));
  });

  it('the choices: ingress, revision, partition, opened; an outcome only while an ended state is chosen', async () => {
    renderAt('?source=mock');
    const ingress = await screen.findByRole('radiogroup', { name: 'Ingress' });
    expect(within(ingress).getAllByRole('radio').map((r) => r.textContent)).toEqual(['All', 'latest', 'canary', 'partners']);
    expect(within(screen.getByRole('radiogroup', { name: 'Revision' })).getAllByRole('radio').map((r) => r.textContent)).toEqual(['All', 'r1', 'r2']);
    expect(within(screen.getByRole('radiogroup', { name: 'Partition' })).getAllByRole('radio').map((r) => r.textContent)).toEqual(['All', 'acme', 'default', 'northwind']);
    expect(screen.queryByRole('radiogroup', { name: 'Outcome' })).toBeNull();
    fireEvent.click(within(ingress).getByRole('radio', { name: 'canary' }));
    await waitFor(() => expect(labels()).toEqual(['warranty-claim', 'billing-question', 'address-change']));
    fireEvent.click(within(ingress).getByRole('radio', { name: 'All' }));
    fireEvent.click(within(screen.getByRole('group', { name: 'States' })).getByRole('button', { name: /^Closed/ }));
    const outcome = await screen.findByRole('radiogroup', { name: 'Outcome' });
    fireEvent.click(within(outcome).getByRole('radio', { name: 'Failed' }));
    await waitFor(() => expect(labels()).toEqual(['billing-question', 'damaged-item']));
  });

  it('paging: 25 of 33 and More, then every row once and no More', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Sessions' });
    expect(screen.getByText('25 of 33')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'More' }));
    await waitFor(() => expect(screen.getByText('33 of 33')).toBeTruthy());
    expect(labels()).toHaveLength(33);
    const ids = within(screen.getByRole('table', { name: 'Sessions' })).getAllByRole('row').slice(1).map((r) => r.querySelector('a')?.getAttribute('href')).filter(Boolean);
    expect(new Set(ids).size).toBe(33);
    expect(screen.queryByRole('button', { name: 'More' })).toBeNull();
  });

  it('a row\'s default action opens the session\'s page: its label is the link, a click on the row goes there too', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Sessions' });
    const link = screen.getAllByRole('link', { name: 'support-main' })[0]!;
    expect(link.getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}$`));
    const before = lastHistory.length;
    fireEvent.click(within(rowOf('support-main')).getByText('$0.0023'));
    await waitFor(() => expect(lastHistory.length).toBe(before + 1));
    expect(lastHistory[lastHistory.length - 1]).toMatch(new RegExp(`^/apps/${SESSION.app}/sessions/${SESSION.id}(\\?|$)`));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('the peek at a row\'s end opens the session\'s drawer: its head, figures, needs me with its verbs, Open page', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Sessions' });
    fireEvent.click(screen.getByRole('button', { name: 'Peek at support-main' }));
    // the drawer is named by its title, the session's label (the kind is the eyebrow)
    const drawer = await screen.findByRole('dialog', { name: 'support-main' });
    expect(within(drawer).getByText('Session')).toBeTruthy();
    // the id tag (a copy control where there is a clipboard; jsdom has none)
    expect(within(drawer).getByText('0ee431f0')).toBeTruthy();
    expect(within(drawer).getByText('Waiting')).toBeTruthy();
    expect(drawer.querySelector('p')!.textContent).toMatch(/^external id TCK-48213.*revision r2.*ingress latest → front.*partition default.*placed store-east/);
    const figures = within(drawer).getByRole('group', { name: 'Figures' });
    expect(figures.textContent).toContain('$0.0023');
    expect(figures.textContent).toContain('of $0.1000');
    const needs = within(drawer).getByRole('region', { name: 'Needs me' });
    expect(within(needs).getByText('2 waiting')).toBeTruthy();
    const verbs = within(needs).getAllByRole('button').map((b) => b.textContent);
    expect(verbs).toEqual(['Approve', 'Deny', 'Answer…', 'Open step 32']);
    expect(within(needs).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
    const open = within(drawer).getByRole('link', { name: 'Open page' });
    expect(open.getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}$`));
  });

  it('a closed session\'s drawer says how it ended; with nothing waiting, no needs me', async () => {
    renderAt('?source=mock');
    await screen.findByRole('table', { name: 'Sessions' });
    fireEvent.click(screen.getByRole('button', { name: 'Peek at parcel-lost' }));
    const drawer = await screen.findByRole('dialog', { name: 'parcel-lost' });
    expect(await within(drawer).findByText('Succeeded')).toBeTruthy();
    expect(within(drawer).getByText(/^Trace opened with the carrier/)).toBeTruthy();
    expect(within(drawer).getByText(/^was open/)).toBeTruthy();
    expect(within(drawer).queryByRole('region', { name: 'Needs me' })).toBeNull();
  });

  it('the column\'s groups in order; at 768 and under its disclosure, Filters · n, opened by ?filters=shown', async () => {
    renderAt('?source=mock');
    const column = await screen.findByRole('complementary', { name: 'Filters' });
    const box = within(column).getByRole('searchbox', { name: 'Search sessions' });
    expect(within(column).getAllByRole('switch')).toHaveLength(2);
    expect(within(column).getAllByRole('radiogroup').map((g) => g.getAttribute('aria-label'))).toEqual(['Ingress', 'Revision', 'Partition', 'Opened']);
    const disclose = within(column).getByRole('button', { name: 'Filters' });
    const groups = document.getElementById(disclose.getAttribute('aria-controls')!)!;
    expect(groups.contains(box)).toBe(true);
    expect(disclose.getAttribute('aria-expanded')).toBe('false');
    expect(groups.hasAttribute('data-shown')).toBe(false);
    fireEvent.click(disclose);
    await waitFor(() => expect(disclose.getAttribute('aria-expanded')).toBe('true'));
    // (aria-expanded is read from the query, ?filters=shown, so the open column is linkable; the next test loads it)
    expect(groups.hasAttribute('data-shown')).toBe(true);
    // how many filters are set: a state, needs me and a choice
    fireEvent.click(within(within(column).getByRole('group', { name: 'States' })).getByRole('button', { name: /^Waiting/ }));
    fireEvent.click(within(column).getByRole('switch', { name: /Needs me only/ }));
    fireEvent.click(within(within(column).getByRole('radiogroup', { name: 'Revision' })).getByRole('radio', { name: 'r2' }));
    await waitFor(() => expect(disclose.textContent).toBe('Filters · 3'));
  });

  it('?filters=shown opens the collapsed column on load', async () => {
    renderAt('?source=mock&filters=shown');
    const column = await screen.findByRole('complementary', { name: 'Filters' });
    expect(within(column).getByRole('button', { name: 'Filters' }).getAttribute('aria-expanded')).toBe('true');
    expect(document.getElementById('sessions-filters')!.hasAttribute('data-shown')).toBe(true);
  });

  it('a choice is a radio group the arrow keys move', async () => {
    renderAt('?source=mock');
    const revision = await screen.findByRole('radiogroup', { name: 'Revision' });
    expect(within(revision).getByRole('radio', { name: 'All' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.keyDown(within(revision).getByRole('radio', { name: 'All' }), { key: 'ArrowDown' });
    await waitFor(() => expect(within(revision).getByRole('radio', { name: 'r1' }).getAttribute('aria-checked')).toBe('true'));
    expect(document.activeElement).toBe(within(revision).getByRole('radio', { name: 'r1' }));
  });

  it('the words: a row\'s state, the retention, the query the filters ask for', () => {
    expect(rowState({ state: 'closed', outcome: { status: 'cancelled' } })).toEqual({ tone: 'warn', word: 'Cancelled' });
    expect(rowState({ state: 'archived', outcome: null })).toEqual({ tone: 'neutral', word: 'Archived' });
    expect(rowState({ state: 'waiting', outcome: null }).word).toBe('Waiting');
    expect(retentionWords({ archiveAfterDays: 1, purgeAfterDays: 30 })).toEqual(['closed sessions archived after 1 day', 'purged 30 days after']);
    expect(queryOf(NO_FILTERS)).toEqual({});
    // an outcome is asked only while an ended state is chosen
    expect(queryOf({ ...NO_FILTERS, outcome: 'failed' })).toEqual({});
    expect(queryOf({ ...NO_FILTERS, states: ['closed'], outcome: 'failed', text: '  TCK ' })).toEqual({ states: ['closed'], outcome: 'failed', text: 'TCK' });
  });
});

/** The strip's states, the State filter's order. */
const STRIP_ORDER = ['Running', 'Waiting', 'Parked', 'Idle', 'Closed', 'Archived'];

describe('the Sessions strip on the mock', () => {
  beforeEach(() => { resetLiveAppMocks(); resetLiveSessionsMocks(); });

  const legend = (strip: HTMLElement) => within(within(strip).getByRole('list', { name: 'Legend' })).getAllByRole('listitem').map((i) => i.querySelector('[class*="status"]')?.textContent ?? i.textContent);
  const bars = (strip: HTMLElement) => within(strip).getAllByRole('img');
  const counted = (strip: HTMLElement) => bars(strip).reduce((a, b) => a + Number(/: (?:incomplete, )?(\d+) opened/.exec(b.getAttribute('aria-label')!)![1]), 0);

  it('over the list: the whole match, counted by the view\'s buckets whatever the page holds, each bar named by its bucket and its count by state', async () => {
    renderAt('?source=mock');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    // the 25 listed of 33 is the list's; the strip counts every match, the archived ones too
    const view = appSessionsView();
    const all = SESSIONS_STATES.reduce((a, st) => a + view.counts[st], 0);
    expect(within(strip).getByText(`Opened · ${all} sessions`)).toBeTruthy();
    expect(counted(strip)).toBe(all - view.opened!.older);
    // the strip sits over the table, beside the column
    expect(strip.compareDocumentPosition(screen.getByRole('table', { name: 'Sessions' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const named = bars(strip).map((b) => b.getAttribute('aria-label')!);
    expect(named.length).toBeGreaterThan(0);
    for (const n of named) expect(n).toMatch(/^[A-Z][a-z]{2} \d+, \d+:\d{2} [AP]M – .+: \d+ opened, \d+ [A-Z][a-z]+(, \d+ [A-Z][a-z]+)*$/);
    for (const b of bars(strip)) expect(b.querySelector('title')!.textContent).toBe(b.getAttribute('aria-label'));
    expect(within(strip).queryByText(/opened earlier/)).toBeNull();
  });

  it('the legend lists the states the buckets carry, in the State filter\'s order', async () => {
    renderAt('?source=mock');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    const words = legend(strip);
    expect(words.length).toBeGreaterThan(1);
    expect(words).toEqual(STRIP_ORDER.filter((w) => words.includes(w)));
  });

  it('follows every filter but the state: a state chosen narrows the list and leaves the strip, the search narrows both', async () => {
    renderAt('?source=mock');
    const column = await screen.findByRole('complementary', { name: 'Filters' });
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    const before = counted(strip);
    fireEvent.click(within(within(column).getByRole('group', { name: 'States' })).getByRole('button', { name: /^Waiting/ }));
    await waitFor(() => expect(labels()).toEqual(['support-main']));
    expect(counted(screen.getByRole('region', { name: 'Sessions by when they opened' }))).toBe(before);
    fireEvent.click(within(within(column).getByRole('group', { name: 'States' })).getByRole('button', { name: /^Waiting/ }));
    fireEvent.change(within(column).getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'carrier:' } });
    await waitFor(() => expect(labels()).toHaveLength(3));
    const narrowed = screen.getByRole('region', { name: 'Sessions by when they opened' });
    expect(counted(narrowed)).toBe(3);
    expect(within(narrowed).getByText('Opened · 3 sessions')).toBeTruthy();
  });

  it('never follows the paging: More leaves the strip as it was', async () => {
    renderAt('?source=mock');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    const before = bars(strip).map((b) => b.getAttribute('aria-label'));
    fireEvent.click(screen.getByRole('button', { name: 'More' }));
    await waitFor(() => expect(labels().length).toBeGreaterThan(25));
    expect(bars(screen.getByRole('region', { name: 'Sessions by when they opened' })).map((b) => b.getAttribute('aria-label'))).toEqual(before);
  });

  it('the axis: the range\'s start, the quarter ticks that say something new, and now', async () => {
    renderAt('?source=mock');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    const ticks = Array.from(strip.lastElementChild!.children, (c) => c.textContent);
    expect(ticks.length).toBeGreaterThanOrEqual(3);
    expect(ticks.length).toBeLessThanOrEqual(5);
    expect(ticks[ticks.length - 1]).toBe('now');
    for (const t of ticks.slice(0, -1)) expect(t).toMatch(/^\d+[smhd] ago$/);
    for (let i = 1; i < ticks.length; i++) expect(ticks[i]).not.toBe(ticks[i - 1]);
  });
});

describe('the mock\'s opened, in the node\'s shape', () => {
  const view = (q: SessionsQuery = {}) => appSessionsView('support', q);
  const sum = (v: SessionsView) => v.opened!.buckets.reduce((a, b) => a + SESSIONS_STATES.reduce((x, st) => x + b.counts[st], 0), 0) + v.opened!.older;

  it('the named windows have the node\'s fixed steps, every bucket present, and the buckets plus older are the chips\' total', () => {
    for (const [w, step] of [['24h', 1800], ['7d', 14_400], ['30d', 86_400]] as const) {
      const v = view({ openedWithin: w });
      expect(v.opened!.stepSeconds).toBe(step);
      expect(sum(v)).toBe(SESSIONS_STATES.reduce((a, st) => a + v.counts[st], 0));
      const at = v.opened!.buckets.map((b) => Date.parse(b.at));
      at.slice(1).forEach((t, i) => expect(t - at[i]!).toBe(step * 1000));
    }
  });

  it('with no window: at most 49 buckets, the six states each, older present, and the range ends at asOf', () => {
    const v = view();
    expect(v.opened!.buckets.length).toBeLessThanOrEqual(49);
    expect(v.opened!.to).toBe(v.asOf);
    expect(v.opened!.older).toBe(0);
    expect(Object.keys(v.opened!.buckets[0]!.counts).sort()).toEqual([...SESSIONS_STATES].sort());
    expect(sum(v)).toBe(SESSIONS_STATES.reduce((a, st) => a + v.counts[st], 0));
  });

  it('is absent on a read by id', () => {
    expect(view({ id: SESSION.id }).opened).toBeUndefined();
  });
});

describe('the app Sessions on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/sessions and draws the list on it: each session named by its id, the environment the view names', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(care), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'care');
    expect(await screen.findByRole('heading', { level: 1, name: 'care' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(labels()).toHaveLength(care.rows.length);
    expect(labels()[0]).toBe(care.rows[0]!.id.slice('care.'.length, 'care.'.length + 8));
    expect(screen.getByText('local')).toBeTruthy();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'care'}/view/sessions`);
  });

  const serve = (body: unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));

  it('draws the strip from the served opened and nothing derived from the rows', async () => {
    const served = Object.values(import.meta.glob<{ default: Record<string, unknown> }>('../../../../../../testdata/views/view.sessions.operator.json', { eager: true }))[0]!.default;
    serve(served);
    renderAt('?source=api', 'care');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    const o = served.opened as { buckets: { counts: Record<string, number> }[]; older: number };
    const n = o.buckets.reduce((a, b) => a + Object.values(b.counts).reduce((x, y) => x + y, 0), 0) + o.older;
    expect(within(strip).getByText(`Opened · ${n} ${n === 1 ? 'session' : 'sessions'}`)).toBeTruthy();
  });

  it('draws the older sessions in words and the buckets before complete_from as incomplete', async () => {
    const at = (m: number) => new Date(Date.parse(care.as_of) - (3 - m) * 3_600_000).toISOString();
    const z = { running: 0, idle: 0, waiting: 0, parked: 0, closed: 0, archived: 0 };
    serve({
      ...care, truncated: true,
      opened: { from: at(0), to: care.as_of, step_seconds: 3600, older: 12, complete_from: at(2),
        buckets: [0, 1, 2, 3].map((m) => ({ at: at(m), counts: { ...z, idle: m === 3 ? 2 : 0, closed: m === 0 ? 1 : 0 } })) },
    });
    renderAt('?source=api', 'care');
    const strip = await screen.findByRole('region', { name: 'Sessions by when they opened' });
    expect(within(strip).getByText('12 opened earlier')).toBeTruthy();
    expect(within(strip).getAllByRole('img').map((b) => b.getAttribute('data-incomplete'))).toEqual(['true', 'true', null]);
  });

  it('draws no strip when the view has no opened (a read by id)', async () => {
    const { opened: _o, ...byId } = { ...care, opened: undefined };
    serve(byId);
    renderAt('?source=api', 'care');
    await screen.findByRole('heading', { level: 1, name: 'care' });
    expect(screen.queryByRole('region', { name: 'Sessions by when they opened' })).toBeNull();
  });
});
