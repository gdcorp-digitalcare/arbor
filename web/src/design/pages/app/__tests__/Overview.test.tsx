// The app's Overview as an operator meets it: the introduction band (the name, its state, the fact line, the app's own
// summary, its one verb), the operations bar under it and its link to Operations, the README with Requirements,
// Configuration and Prompts under it, and the facts at the right (Participants, Actors, Sessions, Recent deployments),
// each section's help in a drawer; Open a session by its ?peek=; on the API source, the page on a body a real node
// sent. How the app is running (needs me, live sessions, spend) is Operations.test.tsx.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import labels from '../../../data/api/__fixtures__/app-overview-seed-labels.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router, useSearch } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppOverview, AppOverviewBody, INTRO } from '../Overview';
import { actorLine } from '../aboutParts';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import type { AppOverviewView } from '../../../data/appViews';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

function renderAt(search: string, name = 'support') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${name}${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppOverview name={name} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppOverviewView, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.name}${search}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={view} /></Router></QueryClientProvider>);
}

/** The address's query string, drawn so a test can read what a click wrote into it. */
function Search() { return <output aria-label="address query">{useSearch()}</output>; }

/** A section by its head's name. */
const part = (name: string | RegExp) => screen.getByRole('group', { name });

describe('the app Overview on the mock', () => {
  beforeEach(() => resetLiveAppMocks());

  it('the introduction: the name and its steady state, the fact line in words, the app\'s own summary, its one verb, no money', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    const title = within(band).getByRole('heading', { level: 1, name: 'support' });
    // serving is the healthy steady state: a steady dot, no pulse
    expect(within(band).getByText('Serving').closest('[data-pulse]')).toBeNull();
    // an app is named, not numbered: no id tag in the title row
    expect(title.closest('span[class*="title"]')!.querySelector('button')).toBeNull();
    const line = band.querySelector('p')!;
    expect(Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent))
      .toEqual(['environment local', 'ingress latest → r2', 'published 3d ago by richard', '2 revisions', '3 releases', expect.stringMatching(/^since [A-Z][a-z]{2} \d+$/)]);
    expect(line.querySelector('[class*="mono"]')).toBeNull();
    // the card's one verb; Deploy, Publish and Pause are not here
    expect(within(band).getAllByRole('button').map((b) => b.textContent)).toEqual(['Open a session']);
    // what the app is: the summary the node serves (head.summary: here the README's first sentence), not generic copy
    expect(within(band).getByText('Support answers a store\'s customers about their orders: where a parcel is, a refund, a changed address.')).toBeTruthy();
    expect(band.textContent).not.toContain('$0.');
  });

  it('with no summary served the band says the generic sentence', () => {
    const view = appOverviewView();
    const { summary: _s, ...head } = view.head;
    renderView({ ...view, head });
    expect(within(screen.getByRole('region', { name: 'Introduction' })).getByText(INTRO)).toBeTruthy();
  });

  it('the bar sits under the band: needs you with the oldest named, spend today with its hours, sessions, steps and errors, and its link to Operations', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    const bar = screen.getByRole('link', { name: 'Operations' });
    expect(band.compareDocumentPosition(bar) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(bar.getAttribute('href')).toMatch(/\/apps\/support\/operations$/);
    const text = bar.textContent!;
    expect(text).toContain('3 need you');
    expect(text).toContain('oldest: parked in billing-dispute, 58m ago');
    expect(within(bar).getByText('Spend today')).toBeTruthy();
    expect(text).toContain('$0.1536');
    // only spend has a graph: the view serves no series for sessions or steps
    const graphs = within(bar).getAllByRole('img');
    expect(graphs).toHaveLength(1);
    expect(graphs[0]!.getAttribute('aria-labelledby')).toBeTruthy();
    expect(graphs[0]!.querySelector('title')!.textContent).toBe('spend by the hour today');
    expect(graphs[0]!.querySelectorAll('rect')).toHaveLength(17);
    expect(graphs[0]!.querySelectorAll('rect[data-now]')).toHaveLength(1);
    expect(text).toContain('12 live · 23 opened today');
    expect(text).toMatch(/1\.8\/s · 1\.5% errors/);
    expect(text).toContain('Operations →');
  });

  it('the bar with nothing waiting says so and names no oldest', () => {
    renderView({ ...appOverviewView(), needsMe: [] });
    const bar = screen.getByRole('link', { name: 'Operations' });
    expect(bar.textContent).toContain('Nothing needs you');
    expect(bar.textContent).not.toContain('oldest');
  });

  it('the README opens the left column, its headings under the page\'s, the intro\'s sentence not said twice; Requirements, Configuration and Prompts follow it', async () => {
    renderAt('?source=mock');
    await screen.findByRole('region', { name: 'Introduction' });
    // "Sheet" was jargon: nothing visible says it, and the sheet's own title is not shown
    expect(screen.queryByText(/\bsheet\b/i)).toBeNull();
    expect(screen.queryByText(/Capability sheet/)).toBeNull();
    const left = part('Requirements').parentElement!;
    expect(within(left).getByRole('heading', { level: 3, name: 'Support' })).toBeTruthy();
    expect(within(left).getByText('front', { selector: 'strong' })).toBeTruthy();
    expect(within(left).getByRole('columnheader', { name: 'Who approves' })).toBeTruthy();
    expect(within(left).getByRole('link', { name: 'the support runbook' }).getAttribute('rel')).toBe('noopener noreferrer');
    expect(within(left).queryByText(/^Support answers a store/)).toBeNull();
    expect(within(left).getByText('A person approves anything that changes an order.')).toBeTruthy();
    // the setup sections in plain words, in order, after the README
    const heads = within(left).getAllByRole('group').map((g) => within(g).getByRole('heading').textContent);
    expect(heads).toEqual(['Requirements', 'Configuration', 'Prompts']);
    const readme = within(left).getByRole('heading', { level: 3, name: 'Support' });
    expect(readme.compareDocumentPosition(part('Requirements')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('Requirements is titled in plain words, not the sheet\'s Needs, and says what the bundle needs', () => {
    renderView(appOverviewView());
    expect(screen.queryByRole('heading', { name: 'Needs' })).toBeNull();
    expect(screen.queryByRole('heading', { name: 'What it needs' })).toBeNull();
    expect(within(part('Requirements')).getByText(/Nothing to provide/)).toBeTruthy();
  });

  it('Configuration and Prompts are tables: a setting and its value, a prompt and its source', () => {
    renderView(appOverviewView());
    const config = within(part('Configuration')).getByRole('table');
    expect(within(config).getAllByRole('columnheader').map((c) => c.textContent)).toEqual(['Setting', 'Value']);
    const rows = within(config).getAllByRole('row').slice(1).map((r) => Array.from(r.children, (c) => c.textContent));
    expect(rows[0]).toEqual(['role.customer', 'the role customer is held by customer']);
    expect(rows.map((r) => r[0])).toEqual(['role.customer', 'app.budget.session_micros', 'everything else']);
    const prompts = within(part('Prompts')).getByRole('table');
    expect(within(prompts).getAllByRole('columnheader').map((c) => c.textContent)).toEqual(['Prompt', 'Source']);
    expect(within(prompts).getByRole('row', { name: /triage\.instructions/ }).textContent).toBe('triage.instructionsfrom the store, version 3');
  });

  it('Participants: a table of the roles and their access, each row a role and its words', () => {
    renderView(appOverviewView());
    const table = within(part('Participants')).getByRole('table');
    expect(within(table).getAllByRole('columnheader').map((c) => c.textContent)).toEqual(['Participant', 'Access']);
    const rows = within(table).getAllByRole('row').slice(1).map((r) => r.firstElementChild!.textContent);
    expect(rows).toEqual(['customer', 'employee', 'exposed front']);
    expect(within(table).getByText(/principal · at most 1 · self join/)).toBeTruthy();
  });

  it('Actors: a table, the type shown in words beside its mark, the description over the line saying where it sits', () => {
    renderView(appOverviewView());
    const group = screen.getByRole('group', { name: /^Actors/ });
    expect(within(group).getByRole('heading', { level: 3 }).textContent).toBe('Actors 5');
    const table = within(group).getByRole('table');
    expect(within(table).getAllByRole('columnheader').map((c) => c.textContent)).toEqual(['Actor', 'Type', 'Role']);
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map((r) => r.children[0]!.textContent)).toEqual(['front', 'archivist', 'triage', 'lookup-order', 'draft-reply']);
    // the type is a word, never the mark alone
    const types = rows.map((r) => r.children[1]!.textContent);
    expect(types.every((t) => t !== '' && /[a-z]/.test(t!))).toBe(true);
    expect(types[0]).toMatch(/agent/i);
    expect(types[1]).toMatch(/relay/i);
    expect(types[3]).toMatch(/actor/i);
    for (const r of rows) expect(r.children[1]!.querySelector('svg')).not.toBeNull();
    // a definition's declared description, then where it sits and whom it may send to
    expect(rows[0]!.children[2]!.textContent).toBe('Talks to the customer and hands the order\'s work to triage.exposed root · may send to archivist');
    expect(rows[1]!.children[2]!.textContent).toBe('exposed root');
    // every actor is a row: there is no "Show all"
    expect(screen.queryByRole('button', { name: /Show all/ })).toBeNull();
  });

  it('Sessions: key and value, each key with a muted line saying what the key is', () => {
    renderView(appOverviewView());
    const group = part('Sessions');
    expect(within(group).queryByRole('table')).toBeNull();
    const terms = Array.from(group.querySelectorAll('dt'), (t) => t.textContent);
    expect(terms).toEqual(['partition', 'budget']);
    const values = Array.from(group.querySelectorAll('dd'));
    expect(values[0]!.textContent).toBe('none: the app is not partitionedHow the app divides its sessions, for example a set per tenant.');
    expect(values[1]!.textContent).toBe('a session may spend $0.10The most one session may spend before it parks.');
    // the line is muted, the value is not
    expect(values[1]!.lastElementChild!.className).toMatch(/tertiary/);
  });

  it('Recent deployments: ingress, revision, by and when, the newest first, with the way to Deployments', () => {
    renderView(appOverviewView());
    const group = part('Recent deployments');
    expect(within(group).getByRole('link', { name: 'Deployments' }).getAttribute('href')).toMatch(/\/apps\/support\/deployments$/);
    const table = within(group).getByRole('table');
    expect(within(table).getAllByRole('columnheader').map((c) => c.textContent)).toEqual(['Ingress', 'Revision', 'By', 'When']);
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows).toHaveLength(4);
    // a row is an ingress, its revision, who, when: the release is not on the Overview
    expect(rows[0]!.children).toHaveLength(4);
    expect(within(rows[0]!).getAllByRole('link').length).toBeGreaterThanOrEqual(2);
    expect(table.textContent).not.toMatch(/release/);
  });

  it('the columns: the README\'s on the left, the facts on the right, in that order', () => {
    renderView(appOverviewView());
    expect(part('Requirements').compareDocumentPosition(part('Participants')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const facts = part('Participants').parentElement!;
    expect(Array.from(facts.children, (c) => c.getAttribute('aria-labelledby'))).toEqual(
      ['ov-part-participants', 'ov-part-actors', 'ov-part-sessions', 'ov-part-deployments']);
  });

  it('no release line: the release and revision the sheet reads are not on the Overview', () => {
    renderView(appOverviewView());
    expect(screen.queryByRole('link', { name: '0.1.0-dev.1' })).toBeNull();
    expect(screen.queryByText('Release')).toBeNull();
  });

  it('an app\'s markup is text, never HTML; an app with nothing published says so', () => {
    const view = appOverviewView();
    const markdown = '# Capability sheet: x\n\n## About\n\nHello <img src=x onerror=alert(1)> **there**\n\nMore <script>alert(1)</script> text.\n';
    const { container, unmount } = renderView({ ...view, head: { ...view.head, summary: 'Hello <img src=x onerror=alert(1)> there' }, sheet: { markdown, release: '1' } });
    expect(Array.from(container.querySelectorAll('img, script'))).toEqual([]);
    expect(within(screen.getByRole('region', { name: 'Introduction' })).getByText(/<img src=x onerror=alert\(1\)>/)).toBeTruthy();
    expect(screen.getByText(/<script>alert\(1\)<\/script>/)).toBeTruthy();
    unmount();
    renderView({ ...view, sheet: undefined });
    expect(screen.getByText('Nothing is published yet, so there is nothing to describe.')).toBeTruthy();
  });

  it('a sheet the node could not read draws no columns, but the band and the bar stay', () => {
    renderView({ ...appOverviewView(), sheetUnread: true });
    expect(screen.getByRole('region', { name: 'Introduction' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Operations' })).toBeTruthy();
    expect(screen.queryByRole('group')).toBeNull();
  });

  it('an actor\'s line drops the kind its mark shows', () => {
    expect(actorLine({ label: 'front', text: 'agent · exposed root', cells: [{ key: 'kind', value: 'agent' }] })).toBe('exposed root');
    expect(actorLine({ label: 'x', text: 'template', cells: [] })).toBe('template');
  });

  it('a section\'s help button opens its reference in a drawer by ?help=, and closing it clears the key', () => {
    const { hook, searchHook } = memoryLocation({ path: '/apps/support?source=mock' });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOverviewBody view={appOverviewView()} /><Search /></Router></QueryClientProvider>);
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(within(screen.getByRole('group', { name: /^Actors/ })).getByRole('button', { name: 'About Actors' }));
    const drawer = screen.getByRole('dialog', { name: 'Actors' });
    expect(within(drawer).getByText(/An actor is the app's basic unit/)).toBeTruthy();
    expect(within(drawer).getByText('instanced')).toBeTruthy();
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('help')).toBe('actors');
    fireEvent.click(within(drawer).getByRole('button', { name: /close/i }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(new URLSearchParams(screen.getByLabelText('address query').textContent!).get('help')).toBeNull();
  });

  it('?help= in the address opens that topic', () => {
    renderView(appOverviewView(), '?help=deployments');
    expect(screen.getByRole('dialog', { name: 'Recent deployments' })).toBeTruthy();
  });

  it('?help=nothing opens no drawer', () => {
    renderView(appOverviewView(), '?help=nothing');
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('?peek=open opens the Open a session form: an ingress and a root, then the verb logs its route', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(appOverviewView(), '?peek=open');
    const drawer = screen.getByRole('dialog', { name: 'Open a session in support' });
    const ingress = within(drawer).getByRole('radiogroup', { name: 'Ingress' });
    expect(within(ingress).getAllByRole('radio').map((r) => r.textContent)).toEqual(['latest', 'canary', 'partners']);
    expect(within(ingress).getByRole('radio', { name: 'latest' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.click(within(ingress).getByRole('radio', { name: 'partners' }));
    expect(within(drawer).getByText('a2a · private · → r2')).toBeTruthy();
    fireEvent.click(within(drawer).getByRole('button', { name: 'Open session' }));
    expect(info).toHaveBeenCalledWith('[console] open a session → sessions.open', { app: 'support', ingress: 'partners', root: 'front' });
    info.mockRestore();
  });

  it('any name renders the mock app under it', async () => {
    renderAt('?source=mock', 'cairn');
    expect(await screen.findByRole('heading', { level: 1, name: 'cairn' })).toBeTruthy();
  });
});

describe('the app Overview on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/overview and draws the page on it: the README\'s first sentence the intro, the actors a table', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(labels), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', 'seed-labels');
    const band = await screen.findByRole('region', { name: 'Introduction' });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(within(band).getByText('The first agent, and a label.')).toBeTruthy();
    expect(within(screen.getByRole('group', { name: /^Actors/ })).getByRole('table')).toBeTruthy();
    expect(screen.queryByText(/Capability sheet/)).toBeNull();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'seed-labels'}/view/overview`);
  });
});
