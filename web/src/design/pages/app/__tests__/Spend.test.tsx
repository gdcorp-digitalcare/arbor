// An app's Spend as an operator meets it: on the mock, the head, the strip, the
// tuning cards (a session, a turn, quality, the cap tally), the chart by the cut
// with its two switches, the cut's table with its causes, the tools, the limits
// in words with their links to the revision's tree and the draft, the costly
// sessions with the capped marked; on the API source, the node's view/spend.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import careSpend from '../../../data/api/__fixtures__/view-spend-care.json';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppSpend, AppSpendBody, capWords, cutOf, limitsLine } from '../Spend';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import { appSpendView, limitsOf } from '../../../data/mock/spend';
import { formatMoney, formatPercent } from '../../../values/format';
import type { SpendCut, SpendWindow } from '../../../data/spendViews';

function renderAt(search: string) {
  const path = `/apps/support/spend${search}`;
  const loc = memoryLocation({ path, record: true });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const out = render(
    <QueryClientProvider client={qc}>
      <Router hook={loc.hook} searchHook={loc.searchHook}><AppSpend name="support" /></Router>
    </QueryClientProvider>,
  );
  return { ...out, history: loc.history! };
}

function renderView(window: SpendWindow, cut: SpendCut) {
  const asked: string[] = [];
  const loc = memoryLocation({ path: '/apps/support/spend' });
  const view = appSpendView(appOverviewView('support'), window, cut);
  const out = render(
    <Router hook={loc.hook} searchHook={loc.searchHook}>
      <AppSpendBody view={view} onWindow={(w) => asked.push(`window:${w}`)} onCut={(c) => asked.push(`cut:${c}`)} />
    </Router>,
  );
  return { ...out, asked, view };
}

describe('the app Spend on the mock', () => {
  beforeEach(() => resetLiveAppMocks());

  it('the head: the eyebrow, the app\'s name, the fact line; no verbs in it', async () => {
    renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Spend');
    const parts = Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent);
    expect(parts.slice(0, 2)).toEqual(['environment local', 'limits from r2']);
    expect(parts[2]).toMatch(/^this month so far \$/);
    expect(header.querySelector('button')).toBeNull();
  });

  it('the head draws no figure (owner review 2026-11-10): the Tank left it, the strip sits right under it', () => {
    const { container } = renderView('7d', 'actor');
    expect(within(container.querySelector('header')!).queryByRole('img')).toBeNull();
  });

  it('the strip and the tuning cards: the five windows and the rate; a session\'s median and p95, a turn, quality, the cap tally', () => {
    const { view } = renderView('7d', 'actor');
    expect(within(screen.getByRole('region', { name: 'Totals' })).getAllByRole('region').map((r) => r.getAttribute('aria-label')))
      .toEqual(['Spend over 1 d', 'Spend over 72 h', 'Spend over 7 d', 'Spend over 14 d', 'Spend over 1 m', 'Burn rate']);
    const tuning = screen.getByRole('region', { name: 'Tuning' });
    expect(within(tuning).getAllByRole('region').map((r) => r.getAttribute('aria-label'))).toEqual(['Per session', 'Per turn', 'Quality spend', 'Cap tally']);
    const session = within(tuning).getByRole('region', { name: 'Per session' });
    expect(session.textContent).toContain(`${formatMoney(view.unit.median.value)}median`);
    expect(session.textContent).toContain(`${formatMoney(view.unit.p95.value)}p95`);
    expect(session.textContent).toContain(`over ${view.unit.sessions.value} sessions ended`);
    expect(within(tuning).getByRole('region', { name: 'Quality spend' }).textContent).toContain(formatMoney(view.quality.spent));
    const cap = within(tuning).getByRole('region', { name: 'Cap tally' });
    expect(within(cap).getByText('1').className).toMatch(/warnInk/);
    expect(within(cap).getByRole('link').getAttribute('href')).toBe('#spend-limits');
  });

  it('the chart by actor: a line and a ghost per actor, named at their ends; the money to models and to tools under it', () => {
    const { view } = renderView('7d', 'actor');
    const fig = screen.getByRole('figure', { name: 'spend by actor over the last 7 d' });
    const svg = within(fig).getByRole('img', { name: /spend by actor, 5 lines/ });
    expect(svg.querySelectorAll('path[data-lane]')).toHaveLength(10);
    expect(Array.from(svg.querySelectorAll('text'), (t) => t.textContent)).toEqual(expect.arrayContaining(['front', 'triage', 'lookup-order', 'draft-reply', 'archivist']));
    expect(screen.getByText(`${formatMoney(view.split.model)} to models`)).toBeTruthy();
    expect(screen.getByText(`${formatMoney(view.split.tool)} to tools`)).toBeTruthy();
  });

  it('the switches ask for the cut and the window; the query picks the cut, actor when none', () => {
    const { asked } = renderView('7d', 'actor');
    fireEvent.click(within(screen.getAllByRole('radiogroup', { name: 'Cut' })[0]!).getByRole('radio', { name: 'revision' }));
    fireEvent.click(within(screen.getAllByRole('radiogroup', { name: 'Window' })[0]!).getByRole('radio', { name: '1 d' }));
    expect(asked).toEqual(['cut:revision', 'window:24h']);
    expect(cutOf(null)).toBe('actor');
    expect(cutOf('quality')).toBe('quality');
    expect(cutOf('tool')).toBe('actor');
  });

  it('the page reads the cut from the query and writes it back; the quality cut folds past four lines', async () => {
    const { history } = renderAt('?source=mock&cut=quality');
    const fig = await screen.findByRole('figure', { name: 'spend by quality over the last 7 d' });
    expect(within(fig).getByRole('img', { name: /5 lines/ })).toBeTruthy();
    expect(within(within(fig).getByRole('list', { name: 'Legend' })).getByText('2 others')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'By quality component' })).toBeTruthy();
    fireEvent.click(within(screen.getAllByRole('radiogroup', { name: 'Cut' })[0]!).getByRole('radio', { name: 'model' }));
    expect(await screen.findByRole('figure', { name: 'spend by model over the last 7 d' })).toBeTruthy();
    expect(history.at(-1)).toMatch(/cut=model/);
  });

  it('the cut\'s table: each row its spend, share, change and causes, largest first', () => {
    const { view } = renderView('7d', 'model');
    const table = screen.getByRole('list', { name: 'Spend by model' });
    const rows = within(table).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('data-key'))).toEqual(view.rows.map((r) => r.key));
    expect(rows.map((r) => r.getAttribute('data-key'))).toEqual(['qwen3-30b', 'claude-sonnet-5', 'tools']);
    const first = view.rows[0]!;
    expect(within(rows[0]!).getByText(formatMoney(first.spent))).toBeTruthy();
    expect(rows[0]!.textContent).toMatch(/\d(\.\d)?[kM] \/ \d/);
    // tools carry no tokens
    expect(within(rows[2]!).getAllByText('—')).toHaveLength(3);
  });

  it('the tools: calls and spend', () => {
    renderView('7d', 'actor');
    const tools = screen.getByRole('list', { name: 'Spend by tool' });
    expect(within(tools).getAllByRole('listitem').map((r) => r.textContent?.split('$')[0])).toEqual(['lookup_order', 'issue_refund', 'transfer_to_human']);
  });

  it('the limits in words, as latest\'s revision pins them: the tree\'s link and each line\'s Change… to the draft', () => {
    renderView('7d', 'actor');
    const block = screen.getByRole('heading', { name: 'Limits' }).closest('section')!;
    expect(within(block).getByText('session cap $0.1000 · conserve at 80% · wrap up at 95% · on exhausted: finish · steps cap 2 000')).toBeTruthy();
    expect(within(block).getByRole('link', { name: "r2's tree" }).getAttribute('href')).toMatch(/\/apps\/support\/revisions\/r2\?key=app\.budget\.session_micros$/);
    const list = within(block).getByRole('list', { name: 'Limits in words' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows.map((r) => r.getAttribute('data-key'))).toEqual([
      'app.budget.session_micros', 'app.budget.soft_pct', 'app.budget.wrap_pct', 'app.budget.on_exhausted', 'app.steps.cap',
      'app.caps', 'app.caps', 'app.caps', 'actor.triage.caps',
    ]);
    expect(rows[1]!.textContent).toContain('it conserves from 80% ($0.0800)');
    expect(within(rows[5]!).getByText("a session's cost: notify at $0.0800")).toBeTruthy();
    expect(within(rows[0]!).getByRole('link', { name: 'Change app.budget.session_micros in the draft' }).getAttribute('href'))
      .toMatch(/\/apps\/support\/revisions\/draft\?key=app\.budget\.session_micros$/);
    expect(within(rows[8]!).getByRole('link').getAttribute('href')).toMatch(/draft\?key=actor\.triage\.caps$/);
    // never the app's Settings
    expect(block.querySelector('a[href*="/settings"]')).toBeNull();
  });

  it('a cap line and the budget in words', () => {
    const l = limitsOf('support', 'r2');
    expect(l.caps.map(capWords)).toEqual([
      "a session's cost: notify at $0.0800",
      "a session's cost: stop at $0.1000",
      "a root's subtree's tokens in: tell the actor at 400k",
      "triage's steps: notify at 400",
    ]);
    expect(limitsLine({ ...l, budget: { ...l.budget, sessionMicros: 0, onExhausted: 'refuse' }, steps: { cap: 0, grace: 0 } }))
      .toBe('no session cap · conserve at 80% · wrap up at 95% · on exhausted: refuse · no steps cap');
  });

  it('the costly sessions: ten at most, dearest first, each to its session, the capped marked', () => {
    const { view } = renderView('7d', 'actor');
    const list = screen.getByRole('list', { name: 'Costly sessions' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows).toHaveLength(view.top.length);
    expect(rows.length).toBeLessThanOrEqual(10);
    const first = rows[0]!;
    expect(first.getAttribute('data-capped')).toBe('true');
    expect(within(first).getByText('capped')).toBeTruthy();
    expect(within(first).getByRole('link', { name: 'billing-dispute' }).getAttribute('href')).toMatch(/\/sessions\/3f8d2b11-/);
    expect(within(first).getByRole('img', { name: /cost per step/ })).toBeTruthy();
    expect(rows.slice(1).every((r) => r.getAttribute('data-capped') === null)).toBe(true);
  });
});

describe('the app Spend on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/spend and draws the page on it: the environment\'s name, latest\'s limits, a session by its id', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(careSpend), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&window=24h');
    expect(await screen.findByRole('heading', { level: 1, name: 'care' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByText('session cap $0.5000 · conserve at the default · wrap up at the default · on exhausted: the default · no steps cap')).toBeTruthy();
    const costly = screen.getByRole('list', { name: 'Costly sessions' });
    expect(within(costly).getByRole('link', { name: careSpend.top[0]!.id })).toBeTruthy();
    const url = new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test');
    expect(url.pathname).toBe(`/v1/admin/apps/${'support'}/view/spend`);
    expect([url.searchParams.get('window'), url.searchParams.get('cut')]).toEqual(['24h', 'actor']);
  });

  it('the quality spend is beside the total, its share of the two together (the node\'s, not the mock\'s in-it)', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(careSpend), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api&window=24h');
    const card = await screen.findByRole('region', { name: 'Quality spend' });
    const total = careSpend.strip.find((t) => t.window === '24h')!.spent_micros;
    const beside = careSpend.quality.beside_micros;
    expect(card.textContent).toContain(formatMoney(beside));
    expect(card.textContent).toContain(`${formatPercent(beside / (total + beside))} of 1 d with it, beside the total`);
    expect(card.textContent).not.toMatch(/in it/);
  });
});
