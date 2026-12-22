// The environment's Settings as an operator meets it: on the mock, the head
// (the page's name, where the configuration came from in words, the intro, no
// verbs), the tabs (Model providers, Prices, Connections, Access, Secrets,
// Tunables, Modules; URL-addressable as ?tab=, keyboard-operable), each tab's
// intro, its counter naming what it counts, its rows and its change guide; the
// search across the tabs; a path under /settings opening its tab with its row
// marked; an open breaker on its model provider; on the API source, the node's
// views/settings.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import envSettings from '../../../data/api/__fixtures__/views-settings.json';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Route, Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvSettings, EnvSettingsBody, INTRO, TABS, bootWords, contentsOf, counterWords, countsOf, matcher, perMillion, tabOf, targetOf } from '../Settings';
import { envSettingsView } from '../../../data/mock/settings';
import { resetLiveEnvMock } from '../../../data/mock/env';
import type { EnvSettingsView } from '../../../data/settingsViews';

function renderAt(path: string, search: string) {
  const { hook, searchHook } = memoryLocation({ path: `${path}${search}` });
  window.history.replaceState(null, '', `${path}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}>
        <Route path="/:page"><EnvSettings /></Route>
        <Route path="/:page/*"><EnvSettings /></Route>
      </Router>
    </QueryClientProvider>,
  );
}

function renderView(view: EnvSettingsView, child?: string, search = '') {
  // the browser's location (jsdom's): useQueryState's set merges into the window's query, so a tab and a drawer both hold
  window.history.replaceState(null, '', `/settings${search}`);
  return render(<Router><EnvSettingsBody view={view} child={child} /></Router>);
}

const tab = (name: RegExp) => screen.getByRole('tab', { name });

/** Escape, and the drawer gone (its close is the history's back, which lands a moment later). */
async function escape() {
  fireEvent.keyDown(document, { key: 'Escape' });
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
}

/** Opens the tab's change guide, reads its commands, closes it. */
async function guide(title: string): Promise<string[]> {
  fireEvent.click(screen.getByRole('button', { name: 'How do I change this?' }));
  const dialog = screen.getByRole('dialog', { name: title });
  const lines = Array.from(dialog.querySelectorAll('code'), (c) => c.textContent ?? '');
  await escape();
  return lines;
}
const choose = (name: RegExp) => fireEvent.click(tab(name));

describe('the environment Settings on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, its health, where the configuration came from in words, the intro, no verbs', async () => {
    renderAt('/settings', '?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Settings' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    const facts = Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent);
    expect(facts).toHaveLength(4);
    expect(facts[0]).toMatch(/^started from \/etc\/arbor\/local\.settings\.yaml 4\s?d ago$/);
    expect(facts[1]).toMatch(/^last changed 5\s?h ago by richard: the tunable loop\.max_calls$/);
    // the node's public origin (views/settings source.public_url)
    expect(facts[2]).toBe('public URL https://arbor.example');
    expect(facts[3]).toBe('version 0.1.0-dev.1');
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    expect(header.querySelectorAll('button')).toHaveLength(0);
  });

  it('where the configuration came from, in words: a settings file, or flags and the environment alone', () => {
    const now = new Date('2026-11-10T12:00:00Z');
    expect(bootWords({ files: ['/etc/arbor/a.yaml'], bootedAt: '2026-11-10T10:00:00Z' }, now)).toBe('The nodes started 2h ago from the settings file /etc/arbor/a.yaml and their flags.');
    expect(bootWords({ files: [] }, now)).toBe('The nodes started from their command-line flags and environment variables, with no settings file.');
    renderView({ ...envSettingsView(), source: { files: [] } });
    expect(screen.getByText(/^started from its flags and environment variables \(no settings file\)/)).toBeTruthy();
  });

  it('the tabs: their order and names, each count, the hazard marks; the first chosen; the panel named by its tab', async () => {
    renderAt('/settings', '?source=mock');
    const list = await screen.findByRole('tablist', { name: 'Settings' });
    const tabs = within(list).getAllByRole('tab');
    expect(tabs.map((t) => t.firstChild!.textContent)).toEqual(['Model providers', 'Prices', 'Connections', 'Access', 'Secrets', 'Tunables', 'Modules']);
    expect(tabs.map((t) => t.getAttribute('aria-selected'))).toEqual(['true', 'false', 'false', 'false', 'false', 'false', 'false']);
    // roving tabindex: only the chosen tab is in the tab order
    expect(tabs.map((t) => t.getAttribute('tabindex'))).toEqual(['0', '-1', '-1', '-1', '-1', '-1', '-1']);
    const c = contentsOf(envSettingsView());
    expect(c.providers.count).toBe(4);
    expect(c.prices.hazard).toBe('1 model with no price');
    expect(c.access.hazard).toBe('1 invite lapsing within a day');
    expect(c.tunables.hazard).toBe('1 tunable not yet on every node');
    expect(c.modules.hazard).toBeUndefined();
    expect(within(tab(/^Prices/)).getByText('1 model with no price')).toBeTruthy();
    const panel = screen.getByRole('tabpanel');
    expect(panel.getAttribute('aria-labelledby')).toBe(tabs[0]!.id);
  });

  it('each tab: its intro, a counter that names what it counts, its rows, its change guide', async () => {
    renderView(envSettingsView());
    // Model providers: the tab's intro is the page's look, a note, no more than two sentences
    const intro = screen.getByRole('tabpanel').querySelector('[role="note"]')!;
    expect(intro.textContent).toMatch(/^A model provider is a service the nodes call to run models/);
    expect(intro.textContent!.split(/(?<=\.) /)).toHaveLength(2);
    expect(screen.getByText('4 model providers')).toBeTruthy();
    const providers = screen.getByRole('list', { name: 'Model providers' });
    expect(within(providers).getAllByRole('listitem')).toHaveLength(4);
    expect(within(providers).getByText('${CF_AIG_TOKEN}')).toBeTruthy();
    expect(within(providers).getByText('secret:anthropic-key')).toBeTruthy();
    expect(within(providers).queryByText('Calls failing')).toBeNull();
    // the lines that change it are in the change guide, not on the page
    expect(screen.queryByText('arbor admin provider refresh cf')).toBeNull();
    expect(await guide('Change the model providers')).toContain('arbor admin provider refresh cf');
    // the price sheet is its own tab, its explanation readable
    choose(/^Prices/);
    expect(screen.getByText(/dollars per million tokens/).className).not.toMatch(/tertiary|secondary/);
    expect(await guide('Change the prices')).toEqual(expect.arrayContaining(['arbor admin price get > prices.yaml', 'arbor admin price set prices.yaml']));
    expect(screen.getByText('8 models priced, 1 not')).toBeTruthy();
    expect(within(screen.getByRole('table', { name: 'Prices' })).getByText('nothing: unpriced')).toBeTruthy();
    // Access
    choose(/^Access/);
    expect(within(screen.getByRole('table', { name: 'Audiences' })).getAllByText('operator')).toHaveLength(2);
    expect(within(screen.getByRole('list', { name: 'Pending invites' })).getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByText(/^\d+ audiences · \d+ (person|people) · 2 invites$/)).toBeTruthy();
    // the scopes are a code list, never a row of badges
    expect(within(screen.getByRole('table', { name: 'Audiences' })).getAllByRole('list').length).toBeGreaterThan(0);
    const access = await guide('Change who may sign in');
    expect(access[0]).toMatch(/^--operator-audiences employee,service --audience-scopes partner=/);
    expect(access[1]).toBe('arbor admin identity invite --audience employee --name "<name>"');
    // Tunables: what a tunable is; the CLI lines that set and unset one
    choose(/^Tunables/);
    expect(screen.getByText(/^A tunable is a setting of the nodes themselves/)).toBeTruthy();
    expect(within(screen.getByRole('table', { name: 'Tunables' })).getByText(/local-1, local-2 still run 30s/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'How do I change this?' }));
    const tunables = screen.getByRole('dialog', { name: 'Set a tunable' });
    expect(within(tunables).getByText('arbor admin tunable set runtime.idle_hibernate 10m0s')).toBeTruthy();
    expect(within(tunables).getByText('arbor admin tunable unset runtime.idle_hibernate')).toBeTruthy();
    await escape();
    // Modules
    choose(/^Modules/);
    expect(screen.getByText(/^A resource module is a capability built into Arbor/)).toBeTruthy();
    expect(screen.getByText(`${envSettingsView().reference.modules.length} modules`)).toBeTruthy();
    expect(await guide('Change the modules')).toContain('--http-allow 10.20.0.0/16,orders.internal:8443');
  });

  it('the change guide: a secondary button beside the counter opens the drawer (in the URL), focus moves in, Escape closes it and focus returns', async () => {
    renderView(envSettingsView());
    const button = screen.getByRole('button', { name: 'How do I change this?' });
    button.focus();
    fireEvent.click(button);
    expect(window.location.search).toMatch(/peek=change%3Aproviders|peek=change:providers/);
    const dialog = screen.getByRole('dialog', { name: 'Change the model providers' });
    expect(dialog.contains(document.activeElement)).toBe(true);
    // one sentence on how it is changed, then the steps, each a sentence and its command to copy
    expect(within(dialog).getByText(/^A model provider is added or changed with the Arbor CLI/)).toBeTruthy();
    expect(within(dialog).getAllByRole('listitem')).toHaveLength(2);
    await escape();
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'How do I change this?' }));
  });

  it('the tabs changed in place (Connections, Secrets) have no change guide', () => {
    renderView(envSettingsView(), undefined, '?tab=connections');
    expect(screen.queryByRole('button', { name: 'How do I change this?' })).toBeNull();
    choose(/^Secrets/);
    expect(screen.queryByRole('button', { name: 'How do I change this?' })).toBeNull();
  });

  it('the tabs by keyboard: the arrow keys, Home and End move and choose; the choice is the URL\'s ?tab=', () => {
    renderView(envSettingsView());
    const first = tab(/^Model providers/);
    // the choice is the URL's ?tab= (the tab chosen is read back from the query)
    fireEvent.keyDown(first, { key: 'ArrowRight' });
    expect(tab(/^Prices/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Prices/), { key: 'End' });
    expect(tab(/^Modules/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Modules/), { key: 'ArrowRight' });
    expect(tab(/^Model providers/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Model providers/), { key: 'ArrowLeft' });
    expect(tab(/^Modules/).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(tab(/^Modules/), { key: 'Home' });
    expect(tab(/^Model providers/).getAttribute('aria-selected')).toBe('true');
    expect(tabOf('tunables', undefined)).toBe('tunables');
    expect(tabOf('nonsense', 'access')).toBe('access');
    expect(tabOf(null, undefined)).toBe('providers');
    expect(TABS).toEqual(['providers', 'prices', 'connections', 'access', 'secrets', 'tunables', 'modules']);
  });

  it('a ?tab= in the URL opens its tab', () => {
    renderView(envSettingsView(), undefined, '?tab=tunables');
    expect(tab(/^Tunables/).getAttribute('aria-selected')).toBe('true');
    expect(screen.getByRole('table', { name: 'Tunables' })).toBeTruthy();
  });

  it('the search works across the tabs: each tab says how many match, and a tab with none points at the ones with some', () => {
    renderView(envSettingsView());
    fireEvent.change(screen.getByRole('textbox', { name: 'Find a setting' }), { target: { value: 'anthropic' } });
    expect(within(screen.getByRole('list', { name: 'Model providers' })).getAllByRole('listitem')).toHaveLength(1);
    expect(screen.getByText('1 of 4 model providers')).toBeTruthy();
    expect(within(tab(/^Prices/)).getByText('3')).toBeTruthy();
    expect(within(tab(/^Access/)).getByText('0')).toBeTruthy();
    choose(/^Access/);
    expect(screen.getByText('Nothing here matches. Matches in')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Prices (3)' }));
    expect(tab(/^Prices/).getAttribute('aria-selected')).toBe('true');
    expect(within(screen.getByRole('table', { name: 'Prices' })).getAllByRole('row')).toHaveLength(4);
    const counts = countsOf(envSettingsView(), matcher('anthropic'));
    expect(counts).toMatchObject({ providers: 1, prices: 3, access: 0 });
    expect(counts.connections).toBeUndefined();
  });

  it('counters name what they count and match what is listed', () => {
    expect(counterWords(3, 3, 'model provider')).toBe('3 model providers');
    expect(counterWords(1, 1, 'module')).toBe('1 module');
    expect(counterWords(2, 5, 'person', 'people')).toBe('2 of 5 people');
  });

  it('a path under /settings opens its tab and marks its row: the attention\'s link to a model provider lands on it', () => {
    expect(targetOf('providers/anthropic')).toEqual({ tab: 'providers', row: 'anthropic' });
    expect(targetOf('reference')).toEqual({ tab: 'modules' });
    expect(targetOf('nowhere')).toEqual({});
    renderView(envSettingsView(), 'providers/anthropic');
    const marked = screen.getByRole('list', { name: 'Model providers' }).querySelectorAll('[data-mark]');
    expect(Array.from(marked, (m) => m.textContent!.slice(0, 9))).toEqual(['anthropic']);
  });

  it('an open breaker: its model provider says its calls are failing, and its tab carries the mark', () => {
    const v = envSettingsView();
    const open: EnvSettingsView = { ...v, providers: v.providers.map((p) => (p.name === 'anthropic' ? { ...p, breaker: { state: 'open', since: v.asOf } } : p)) };
    expect(contentsOf(open).providers.hazard).toBe('anthropic: calls failing (circuit open)');
    renderView(open);
    expect(within(screen.getByRole('list', { name: 'Model providers' })).getByText('Calls failing')).toBeTruthy();
    expect(within(tab(/^Model providers/)).getByText('anthropic: calls failing (circuit open)')).toBeTruthy();
  });

  it('helpers: the matcher and a price', () => {
    expect(matcher('')('x')).toBe(true);
    expect(matcher('ANTH key')('anthropic', 'secret:anthropic-key')).toBe(true);
    expect(matcher('anth zzz')('anthropic')).toBe(false);
    expect([perMillion(0), perMillion(0.1), perMillion(3), perMillion(2.25)]).toEqual(['free', '$0.10', '$3', '$2.25']);
  });
});

describe('the environment Settings on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s views/settings and draws the page on it: the boot file, the sections, the recipes on the environment\'s name', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(envSettings), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('/settings', '?source=api&tab=modules');
    expect(await screen.findByRole('tablist', { name: 'Settings' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByRole('heading', { level: 1, name: 'Settings' })).toBeTruthy();
    expect(screen.getByText('examples/settings/cloudflare-ai-gateway.yaml')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'How do I change this?' }));
    expect(within(screen.getByRole('dialog')).getByText('arbor settings schema --env local')).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    choose(/^Tunables/);
    expect(screen.getByRole('table', { name: 'Tunables' })).toBeTruthy();
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe('/v1/admin/views/settings');
  });
});
