// The environment's Spend as an operator meets it: on the mock, the head (the
// page's name, the intro, no verbs, no figure), the strip of five windows (the
// window's choice) and the burn rate, the chart by app with its ghost and its
// window switch, the tables by app and by model provider and model; on
// the API source, the node's views/spend.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import envSpend from '../../../data/api/__fixtures__/views-spend.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { EnvSpend, EnvSpendBody, INTRO, windowOf } from '../Spend';
import { envHomeView, resetLiveEnvMock } from '../../../data/mock/env';
import { envSpendView } from '../../../data/mock/spend';
import { formatMoney } from '../../../values/format';
import type { SpendWindow } from '../../../data/spendViews';

function renderAt(search: string) {
  const loc = memoryLocation({ path: `/spend${search}`, record: true });
  // useQueryState builds the next query from the window's
  window.history.replaceState(null, '', `/spend${search}`);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const out = render(
    <QueryClientProvider client={qc}>
      <Router hook={loc.hook} searchHook={loc.searchHook}><EnvSpend /></Router>
    </QueryClientProvider>,
  );
  return { ...out, history: loc.history! };
}

function renderView(window: SpendWindow) {
  const chosen: SpendWindow[] = [];
  const loc = memoryLocation({ path: '/spend' });
  const out = render(<Router hook={loc.hook} searchHook={loc.searchHook}><EnvSpendBody view={envSpendView(envHomeView(), window)} onWindow={(w) => chosen.push(w)} /></Router>);
  return { ...out, chosen };
}

describe('the environment Spend on the mock', () => {
  beforeEach(() => resetLiveEnvMock());

  it('the head: the page\'s name, the fact line, the intro; no verbs, no figure', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'Spend' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Environment');
    expect(within(header).getByRole('note').textContent).toBe(INTRO);
    // the Tank left the head (owner review 2026-11-10): the strip sits right under it
    expect(within(header).queryByRole('img')).toBeNull();
    const parts = Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent);
    expect(parts[0]).toBe('2 apps');
    expect(parts[1]).toMatch(/^this month so far \$\d/);
    expect(parts[2]).toMatch(/^last month \$\d/);
    // no verbs, and the intro hides nothing: no button
    expect(header.querySelectorAll('button')).toHaveLength(0);
  });

  it('the strip is the window\'s choice: each card a button, the chosen pressed and selected, another asks for its window', () => {
    const { chosen } = renderView('7d');
    const strip = screen.getByRole('region', { name: 'Totals' });
    const week = within(strip).getByRole('button', { name: /^7 d: .*shown below$/ });
    expect(week.getAttribute('aria-pressed')).toBe('true');
    expect(week.className).toMatch(/chosen/);
    const day = within(strip).getByRole('button', { name: /^1 d: .*show it below$/ });
    expect(day.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(day);
    expect(chosen).toEqual(['24h']);
  });

  it('the by-app table is as wide as its columns, the share a fixed run (no void between a name and its money)', () => {
    renderView('7d');
    const table = screen.getByRole('list', { name: 'Spend by app' });
    expect(table.className).toMatch(/tApps/);
  });

  it('the strip: the five windows with money, change and the prior, the chosen marked; the burn rate and the projection', () => {
    renderView('7d');
    const v = envSpendView(envHomeView(), '7d');
    const strip = screen.getByRole('region', { name: 'Totals' });
    expect(within(strip).getAllByRole('region').map((r) => r.getAttribute('aria-label')))
      .toEqual(['Spend over 1 d', 'Spend over 72 h', 'Spend over 7 d', 'Spend over 14 d', 'Spend over 1 m', 'Burn rate']);
    expect(Array.from(strip.querySelectorAll('[data-cols]'), (c) => c.getAttribute('data-cols'))).toEqual(['1', '1', '1', '1', '1', '2']);
    // at a phone's width: the chosen window and the rate
    expect(within(screen.getByRole('region', { name: "Totals at a phone's width" })).getAllByRole('region').map((r) => r.getAttribute('aria-label'))).toEqual(['Spend over 7 d', 'Burn rate']);
    const week = within(strip).getByRole('region', { name: 'Spend over 7 d' });
    const t = v.strip.find((x) => x.window === '7d')!;
    expect(within(week).getByText(formatMoney(t.spent))).toBeTruthy();
    expect(within(week).getByText(`on ${formatMoney(t.prior)}`)).toBeTruthy();
    expect(week.querySelector('[aria-current]')).not.toBeNull();
    expect(within(strip).getByRole('region', { name: 'Spend over 1 d' }).querySelector('[aria-current]')).toBeNull();
    const rate = within(strip).getByRole('region', { name: 'Burn rate' });
    expect(rate.textContent).toContain(`${formatMoney(v.rate.perHour)}an hour now`);
    expect(rate.textContent).toContain(`month projected${formatMoney(v.rate.monthProjected)}`);
    expect(rate.textContent).toContain(`last month ${formatMoney(v.rate.lastMonth)}`);
  });

  it('the chart: a line and a ghost per app, the legend naming each with its money, each app to its Spend; the unpriced calls said', () => {
    renderView('7d');
    const fig = screen.getByRole('figure', { name: 'spend by app over the last 7 d' });
    const svg = within(fig).getByRole('img', { name: /spend by app, 2 lines, 28 6-hour spans/ });
    expect(svg.querySelectorAll('path[data-lane]')).toHaveLength(4);
    const legend = within(fig).getByRole('list', { name: 'Legend' });
    expect(within(legend).getByRole('link', { name: 'support' }).getAttribute('href')).toMatch(/\/apps\/support\/spend$/);
    expect(within(legend).getByText('the 7 d before')).toBeTruthy();
    // direct labels at the lines' ends
    expect(Array.from(svg.querySelectorAll('text'), (t) => t.textContent)).toEqual(expect.arrayContaining(['support', 'rpg']));
    expect(screen.getByText(/calls? unpriced/)).toBeTruthy();
  });

  it('hover and the arrow keys move the readout over a bucket; Escape clears it', () => {
    renderView('24h');
    const canvas = screen.getByRole('group', { name: /the chart; arrow keys/ });
    fireEvent.keyDown(canvas, { key: 'ArrowLeft' });
    expect(screen.getByText(/\(filling\)$/)).toBeTruthy();
    fireEvent.keyDown(canvas, { key: 'ArrowLeft' });
    expect(screen.queryByText(/\(filling\)$/)).toBeNull();
    expect(screen.getAllByText(/^was \$/)).toHaveLength(2);
    fireEvent.keyDown(canvas, { key: 'Escape' });
    expect(screen.queryAllByText(/^was \$/)).toHaveLength(0);
  });

  it('the window switch asks for the window; the query picks it, 7 d when none', async () => {
    const { chosen } = renderView('7d');
    const sw = screen.getAllByRole('radiogroup', { name: 'Window' })[0]!;
    fireEvent.click(within(sw).getByRole('radio', { name: '1 m' }));
    expect(chosen).toEqual(['1m']);
    expect(windowOf(null)).toBe('7d');
    expect(windowOf('14d')).toBe('14d');
    expect(windowOf('3y')).toBe('7d');
  });

  it('the page reads the window from the query and writes it back', async () => {
    const { history } = renderAt('?source=mock&window=24h');
    const fig = await screen.findByRole('figure', { name: 'spend by app over the last 1 d' });
    expect(within(fig).getByRole('img', { name: /24 hours/ })).toBeTruthy();
    fireEvent.click(within(screen.getAllByRole('radiogroup', { name: 'Window' })[0]!).getByRole('radio', { name: '14 d' }));
    expect(await screen.findByRole('figure', { name: 'spend by app over the last 14 d' })).toBeTruthy();
    expect(history.at(-1)).toMatch(/window=14d/);
  });

  it('by app: spend, share, change, the prior and the trend, each app to its Spend; by provider and model with the tools\' rest', () => {
    renderView('7d');
    const v = envSpendView(envHomeView(), '7d');
    const apps = screen.getByRole('list', { name: 'Spend by app' });
    // the head row is hidden from assistive technology, so the rows are the apps
    const rows = within(apps).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('data-app'))).toEqual(['support', 'rpg']);
    const support = v.apps.find((a) => a.name === 'support')!;
    expect(within(rows[0]!).getByRole('link', { name: 'support' }).getAttribute('href')).toMatch(/\/apps\/support\/spend$/);
    expect(within(rows[0]!).getByText(formatMoney(support.spent))).toBeTruthy();
    expect(within(rows[0]!).getByRole('img', { name: /of the environment's spend/ })).toBeTruthy();
    expect(within(rows[0]!).getByRole('img', { name: "support's spend over the window" })).toBeTruthy();
    const models = screen.getByRole('list', { name: 'Spend by model provider and model' });
    expect(within(models).getAllByRole('listitem').map((r) => r.textContent?.split('$')[0])).toEqual(['cf·qwen3-30b', 'cf·claude-sonnet-5', 'anthropic·claude-sonnet-5']);
    expect(screen.getByText(/on tool calls, which no model provider is paid for/)).toBeTruthy();
  });
});

describe('the environment Spend on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s views/spend and draws the page on it: the environment\'s name, the apps, the models', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(envSpend), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&window=24h');
    expect(await screen.findByRole('heading', { level: 1, name: 'Spend' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    const models = screen.getByRole('list', { name: 'Spend by model provider and model' });
    expect(within(models).getByText('@cf/qwen/qwen3-30b-a3b-fp8')).toBeTruthy();
    // the API that served it is no provider: with no record, the model stands alone
    expect(within(models).queryByText('chat')).toBeNull();
    const url = new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test');
    expect(url.pathname).toBe('/v1/admin/views/spend');
    expect(url.searchParams.get('window')).toBe('24h');
  });
});
