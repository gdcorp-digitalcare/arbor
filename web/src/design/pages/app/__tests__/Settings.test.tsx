// The app's Settings as an operator meets it: on the mock, the app's head, the
// plain line and the drift line first, the card's five groups in its order (the
// keys as the Revision page's tree, a drifted key with what r2 pinned), the
// capabilities granted, the schedules with Pause (logged, the row flips);
// Change… as a deep-linked drawer with the whole document and the put; a
// refused capability in the bad ink; on the API source, the node's view/settings.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppSettings, AppSettingsBody, documentOf, driftLine, grantWords, groupOf, putLine, refusedLine, scheduleRoute, treeOf } from '../Settings';
import { appSettingsView, resetLiveSettingsMock } from '../../../data/mock/settings';
import type { AppSettingsView } from '../../../data/settingsViews';
import careSettings from '../../../data/api/__fixtures__/view-settings-care.json';

const BASE = '/apps/support/settings';

function renderAt(search: string) {
  const { hook, searchHook } = memoryLocation({ path: `${BASE}${search}` });
  window.history.replaceState(null, '', `${BASE}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppSettings name="support" /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: AppSettingsView, search = '') {
  const { hook, searchHook, history } = memoryLocation({ path: `${BASE}${search}`, record: true });
  window.history.replaceState(null, '', `${BASE}${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const r = render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><AppSettingsBody view={view} /></Router></QueryClientProvider>);
  return { ...r, history };
}

const group = (name: string) => document.querySelector(`[data-group="${name}"]`) as HTMLElement;

describe('the app Settings on the mock', () => {
  beforeEach(() => {
    resetLiveSettingsMock();
    try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  });
  afterEach(() => vi.restoreAllMocks());

  it('the head: the eyebrow, the name and its state, the fact line; the plain line; the drift line and the refused tally', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.closest('div')!.firstElementChild!.textContent).toBe('App · Settings');
    expect(within(header).getByText('Serving')).toBeTruthy();
    expect(header.textContent).toContain('ingress latest → r2');
    expect(header.textContent).toContain('20 keys, version 7');
    expect(header.querySelector('button')).toBeNull();
    // what the page is, in the kit's intro
    expect(within(header).getByRole('note').textContent).toMatch(/^What local supplies support whatever revision runs: .*A change here is live and makes no revision/);
    const drift = screen.getByRole('status');
    expect(drift.textContent).toContain('2 keys changed since r2 was published; the next publish pins them');
    expect(drift.textContent).toContain('all 4 declared modules granted');
  });

  it('the groups: the card\'s five in its order; Models as a tree with the drifted key and what r2 pinned', () => {
    renderView(appSettingsView());
    expect(Array.from(document.querySelectorAll('[data-group]'), (g) => g.getAttribute('data-group'))).toEqual(['models', 'endpoints', 'capabilities', 'schedules', 'policy']);
    const models = group('models');
    expect(within(models).getByText('7 keys')).toBeTruthy();
    expect(within(models).getByText('1 changed since r2')).toBeTruthy();
    const drifted = models.querySelector('[data-drift]')!;
    expect(within(drifted as HTMLElement).getByRole('button', { name: 'model.smart.provider' })).toBeTruthy();
    expect(drifted.textContent).toContain('anthropic');
    expect(drifted.textContent).toContain('r2 pinned cf');
    // Endpoints start under http: the group's title says it
    expect(within(group('endpoints')).queryByText('http')).toBeNull();
    expect(within(group('endpoints')).getByText('${CARRIER_TOKEN}')).toBeTruthy();
    expect(within(group('policy')).getByText(/store-east/)).toBeTruthy();
  });

  it('a key\'s chevron opens its facts: the value, r2\'s, who set it', () => {
    renderView(appSettingsView());
    fireEvent.click(screen.getByRole('button', { name: 'http.carrier.url' }));
    const detail = document.getElementById('key-http.carrier.url')!;
    expect(detail.textContent).toContain('"https://track.example/v2"');
    expect(detail.textContent).toContain('"https://track.example/v1"');
    expect(detail.textContent).toContain("an operator's put");
  });

  it('capabilities: declared by the release, granted; arbor:node granted and unused', () => {
    renderView(appSettingsView());
    const caps = within(screen.getByRole('list', { name: 'Capabilities' })).getAllByRole('listitem');
    expect(caps.map((c) => c.querySelector('[class*="capName"]')!.firstElementChild!.textContent)).toEqual(['arbor:http', 'artifacts', 'memory', 'schedules', 'arbor:node']);
    expect(caps[0]!.textContent).toContain('hosts orders.example, track.example');
    expect(caps[4]!.textContent).toContain('not declared: unused');
  });

  it('Change… opens the drawer by ?peek=: the whole document as a file, the put, never the settings set', () => {
    const { history } = renderView(appSettingsView());
    fireEvent.click(screen.getByRole('button', { name: 'Change model.smart.provider' }));
    expect(history.join(' ')).toMatch(/peek=change%3Amodel\.smart\.provider/);
  });

  it('the drawer itself, deep-linked', () => {
    renderView(appSettingsView(), '?peek=change%3Amodel.smart.provider');
    const dialog = screen.getByRole('dialog', { name: 'Change model.smart.provider' });
    // a prompt for a coding agent first, the put it runs disclosed under it, then the recipe
    const prompt = within(dialog).getByRole('group', { name: 'Ask your coding agent' });
    expect(prompt.querySelector('p')!.textContent).toMatch(/^In the Arbor app support, change model\.smart\.provider in what the local environment supplies it, live/);
    expect(prompt.querySelector('details code')!.textContent).toBe('arbor settings replace support.environment.json --kind environment --env local');
    expect(within(dialog).getAllByText('arbor settings replace support.environment.json --kind environment --env local')).toHaveLength(2);
    expect(dialog.textContent).toContain('no revision is made');
    expect(dialog.textContent).toContain('support.environment.json');
  });

  it('Pause logs its route and the row reads paused; Resume undoes it', () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(appSettingsView());
    const list = screen.getByRole('list', { name: 'Schedules' });
    const digest = within(list).getAllByRole('listitem')[0]!;
    fireEvent.click(within(digest).getByRole('button', { name: 'Pause' }));
    expect(info).toHaveBeenCalledWith('[console] pause the schedule → POST /v1/admin/apps/support/schedules/daily-digest/pause', { app: 'support', name: 'daily-digest' });
    expect(digest.hasAttribute('data-paused')).toBe(true);
    expect(digest.textContent).toContain('paused (asked)');
    fireEvent.click(within(digest).getByRole('button', { name: 'Resume' }));
    expect(info).toHaveBeenLastCalledWith('[console] resume the schedule → POST /v1/admin/apps/support/schedules/daily-digest/resume', { app: 'support', name: 'daily-digest' });
    expect(digest.hasAttribute('data-paused')).toBe(false);
    const stale = within(list).getAllByRole('listitem')[1]!;
    expect(stale.textContent).toMatch(/failed its last \d+ ticks/);
  });

  it('a refused capability: the tally in the bad ink and the row says sessions cannot open', () => {
    const v = appSettingsView();
    const refused: AppSettingsView = { ...v, capabilities: v.capabilities!.map((c) => (c.module === 'arbor:http' ? { ...c, granted: false } : c)) };
    renderView(refused);
    expect(screen.getByRole('status').textContent).toContain('1 declared module refused: sessions cannot open');
    const row = screen.getByRole('list', { name: 'Capabilities' }).querySelector('[data-refused]')!;
    expect(row.textContent).toContain('refused');
    expect(row.textContent).toContain('sessions cannot open');
  });

  it('helpers', () => {
    const v = appSettingsView();
    expect(['model.fast.model', 'app.model.provider', 'actor.triage.model.reasoning', 'http.orders.url', 'capability.arbor:http.hosts', 'schedule.x.spec', 'app.tools.mock'].map(groupOf))
      .toEqual(['models', 'models', 'models', 'endpoints', 'capabilities', 'schedules', 'policy']);
    expect(driftLine({ ...v, keys: v.keys.map((k) => ({ ...k, pinned: k.value })) })).toBe('Every key is as r2 pinned it');
    expect(driftLine({ ...v, keys: v.keys.slice(0, 1).map((k) => ({ ...k, pinned: 'x' })) })).toBe('1 key changed since r2 was published; the next publish pins it');
    expect(refusedLine([])).toBe('all 0 declared modules granted');
    expect(grantWords({ module: 'memory', kind: 'resource', declared: true, granted: true })).toBe('no capability key: granted');
    expect(scheduleRoute('POST /v1/admin/apps/{app}/schedules/{name}/pause', 'support', 'a b')).toBe('POST /v1/admin/apps/support/schedules/a%20b/pause');
    expect(putLine('support', 'local')).toBe('arbor settings replace support.environment.json --kind environment --env local');
    const doc = JSON.parse(documentOf(v)) as Record<string, unknown>;
    expect(doc.name).toBe('support');
    expect(doc['http.orders.credential']).toBe('secret:orders-token');
    expect(Object.keys(doc)).toHaveLength(v.keys.length + 1);
    const { items } = treeOf(v.keys.filter((k) => k.key.startsWith('http.')));
    expect(items.map((i) => i.label)).toEqual(['orders', 'carrier']);
  });
});

describe('the app Settings on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/settings and draws the page on it: the environment\'s name, the keys by their setter, the put recipe on --env', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(careSettings), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api');
    expect(await screen.findByText('Every key is as r3 pinned it')).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(document.querySelectorAll('[data-group]').length).toBeGreaterThan(0);
    expect(screen.getAllByText('arbor-node').length).toBeGreaterThan(0);
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname).toBe(`/v1/admin/apps/${'support'}/view/settings`);
    fireEvent.click(screen.getByRole('button', { name: 'Change app.model.model' }));
    expect((await screen.findAllByText('arbor settings replace care.environment.json --kind environment --env local')).length).toBeGreaterThan(0);
  });

  it('an app with no environment document says so in the fact line, with no version or last put', async () => {
    const { document: _, ...bare } = careSettings;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(bare), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api');
    expect(await screen.findByText('no environment document yet')).toBeTruthy();
    expect(screen.queryByText(/last put/)).toBeNull();
  });
});

describe('the Settings\' refs', () => {
  it('a schedule row\'s ingress is an EntityRef to Deployments with ?ingress=', () => {
    const v = appSettingsView();
    renderView(v);
    const row = within(screen.getByRole('list', { name: 'Schedules' })).getAllByRole('listitem')[0]!;
    const ref = row.querySelector('a[data-kind="ingress"]')!;
    expect(ref.textContent).toBe(v.schedules[0]!.ingress);
    expect(ref.getAttribute('href')).toMatch(new RegExp(`/deployments\\?ingress=${v.schedules[0]!.ingress}$`));
  });
});
