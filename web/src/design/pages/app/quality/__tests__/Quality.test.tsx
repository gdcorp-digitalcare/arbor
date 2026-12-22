// The Quality hub, the Evals matrix and the eval as an operator meets them on
// the mock: the head, the attention list in its order with one link each, the
// figures, the five parts with their explanations; the matrix in its tiers, a
// cell's words and its drawer of grades; the eval in plain words, who uses it,
// its trend and its grades into the Ledger; on the API source, the refusal.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { AppQuality, AppQualityBody } from '../Quality';
import { AppEvals, cellWords } from '../Evals';
import { AppEval } from '../Eval';
import { qualityHubView, resetLiveQualityMock } from '../../../../data/mock/quality';
import { resetLiveAppMocks } from '../../../../data/mock/app';
import hub from '../../../../data/api/__fixtures__/quality-hub.json';

function renderAt(path: string, el: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>);
}

beforeEach(() => { resetLiveQualityMock(); resetLiveAppMocks(); });

describe('the Quality hub', () => {
  it('the head: the eyebrow, the app and its state, the fact line; no verbs', async () => {
    renderAt('/apps/support/quality?source=mock', <AppQuality name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality');
    expect(Array.from(header.querySelectorAll('p > span > span > span'), (p) => p.textContent))
      .toEqual(['environment local', 'ingress latest → r2', '6 evals', '3 monitors on']);
    expect(header.querySelector('button')).toBeNull();
  });

  it('the attention list: every component, newest first, each one link into its page', async () => {
    renderAt('/apps/support/quality?source=mock', <AppQuality name="support" />);
    const list = await screen.findByRole('list', { name: 'Quality events' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows.length).toBe(qualityHubView().events.length);
    expect(rows[0]!.textContent).toMatch(/^Probe/);
    const failing = rows.find((r) => r.textContent!.includes('resolution is at'))!;
    expect(failing.getAttribute('data-tone')).toBe('bad');
    expect(within(failing).getByRole('link', { name: 'Open the eval' }).getAttribute('href')).toMatch(/\/apps\/support\/quality\/evals\/resolution$/);
    expect(screen.getByText('4 problems · 3 to read')).toBeTruthy();
  });

  it('the figures and the five parts, in the card\'s order, each explained', async () => {
    renderAt('/apps/support/quality?source=mock', <AppQuality name="support" />);
    const figures = await screen.findByRole('region', { name: 'Figures' });
    expect(within(figures).getByText('Mean grade this week')).toBeTruthy();
    expect(within(figures).getByRole('list', { name: 'By component' }).children.length).toBe(5);
    const parts = screen.getByRole('heading', { name: 'The five parts' }).parentElement!;
    const links = within(parts).getAllByRole('link');
    expect(links.map((a) => a.textContent)).toEqual(['Evals', 'Monitors', 'Experiments', 'Benchmarks', 'Probes']);
    expect(links[2]!.getAttribute('href')).toMatch(/\/quality\/experiments$/);
    expect(within(parts).getByText(/An eval is a question asked of a conversation/)).toBeTruthy();
    expect(within(parts).getByText('1 failing on a live revision · 2 run by no monitor')).toBeTruthy();
  });

  it('nothing to attend to is a sentence; new is the explanation and the first recipe', () => {
    const v = qualityHubView();
    const { hook, searchHook } = memoryLocation({ path: '/apps/support/quality' });
    const { unmount } = render(<Router hook={hook} searchHook={searchHook}><AppQualityBody view={{ ...v, events: [] }} /></Router>);
    expect(screen.getByText(/Nothing in quality needs you/)).toBeTruthy();
    unmount();
    render(<Router hook={hook} searchHook={searchHook}><AppQualityBody view={{ ...v, new: true }} /></Router>);
    expect(screen.queryByRole('list', { name: 'Quality events' })).toBeNull();
    expect(screen.getByText(/arbor quality eval set <name> --app support --matcher/)).toBeTruthy();
  });

  // the node's view, as a real node sent it (data/api/__fixtures__), answered by a stubbed fetch
  const APP = 'care';
  const MODULE = 'quality';
  const stub = (routes: Record<string, unknown>) => vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = new URL(String(input), 'http://console.test').pathname;
    return path in routes
      ? new Response(JSON.stringify(routes[path]), { status: 200, headers: { 'Content-Type': 'application/json' } })
      : new Response(JSON.stringify({ code: 'not_found.route', reason: path }), { status: 404 });
  });
  afterEach(() => vi.restoreAllMocks());

  it('on the API source, reads the module\'s hub view and draws its events, counts and spend', async () => {
    const spy = stub({ [`/v1/admin/apps/${APP}/view/${MODULE}`]: hub });
    renderAt(`/apps/${APP}/quality?source=api`, <AppQuality name={APP} />);
    const events = await screen.findByRole('list', { name: 'Quality events' });
    expect(within(events).getByText(/Eval helpful-reply is below its threshold on r2/)).toBeTruthy();
    expect(within(events).getByRole('link', { name: 'Open the eval' }).getAttribute('href')).toMatch(/\/apps\/care\/quality\/evals\/helpful-reply$/);
    expect(screen.getByRole('list', { name: 'By component' }).textContent).toMatch(/On demand/);
    expect(spy.mock.calls.map(([u]) => new URL(String(u), 'http://console.test').pathname)).toEqual([`/v1/admin/apps/${APP}/view/${MODULE}`]);
  });
});

describe('the Evals matrix', () => {
  it('the live revisions as columns, the evals in their tiers, a row\'s condition in words', async () => {
    renderAt('/apps/support/quality/evals?source=mock', <AppEvals name="support" />);
    const table = await screen.findByRole('table', { name: 'Live revisions × evals' });
    const heads = within(table).getAllByRole('columnheader').map((h) => h.textContent);
    expect(heads).toEqual(['Eval', 'r2latest and canary', 'r1partners', 'Per grade', 'This week']);
    const groups = table.querySelectorAll('tbody');
    expect(Array.from(groups, (g) => g.getAttribute('data-tier'))).toEqual(['failing', 'not_run', 'passing']);
    expect(Array.from(table.querySelectorAll('tbody th[scope="row"] a'), (a) => a.textContent)).toEqual(['resolution', 'budget-wrap', 'refund-dispute', 'first-reply', 'order-lookup', 'triage-handoff']);
    expect(within(table).getByText('when lookup_order is called')).toBeTruthy();
    expect(within(table).getByText('when topic is set to refund-dispute and issue_refund is not called, once a session')).toBeTruthy();
    expect(screen.getByText(/2 evals are run by no monitor \(budget-wrap and refund-dispute\)/)).toBeTruthy();
  });

  it('a cell says itself in words; too few is grey with its count; under the line carries the mark; it opens its grades', async () => {
    renderAt('/apps/support/quality/evals?source=mock', <AppEvals name="support" />);
    const failing = await screen.findByRole('button', { name: /^resolution, r2 \(latest and canary\): 0\.\d\d over \d+ grades, under the line of 0\.80$/ });
    expect(failing.querySelector('[data-tone="fail"] svg')).not.toBeNull();
    const unread = screen.getByRole('button', { name: /^refund-dispute, r1 \(partners\): \d grades?, too few to read \(it needs 10\)$/ });
    expect(unread.querySelector('[data-tone="unread"]')!.textContent).toMatch(/^n=\d$/);
    expect((screen.getByRole('button', { name: /^budget-wrap, r2 .*no grades/ }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(failing);
    const drawer = await screen.findByRole('dialog', { name: 'resolution on r2' });
    const grades = await within(drawer).findByRole('table', { name: 'resolution grades on r2' });
    const first = within(grades).getAllByRole('row')[1]!;
    expect(within(first).getAllByRole('link')[0]!.getAttribute('href')).toMatch(/\/sessions\/[^/]+\/ledger\?step=\d+$/);
    expect(within(drawer).getByRole('link', { name: 'Open the eval' }).getAttribute('href')).toMatch(/\/quality\/evals\/resolution$/);
  });

  it('the window is a view: 24h reads its own cells', async () => {
    renderAt('/apps/support/quality/evals?source=mock&window=24h', <AppEvals name="support" />);
    const seg = await screen.findByRole('radiogroup', { name: 'Window' }).catch(() => screen.findByRole('group', { name: 'Window' }));
    expect(within(seg).getByText('24h')).toBeTruthy();
    expect(screen.getByText(/over the last 24 hours/)).toBeTruthy();
  });

  it('cellWords: no grade, unreadable, a mean', () => {
    const row = { threshold: 0.8, readableN: 10 };
    const rev = { revision: 'r2', ingresses: ['latest'] };
    expect(cellWords(row, rev, null, '7d')).toBe('r2 (latest): no grades in the last 7 days');
    expect(cellWords(row, rev, { mean: 0.5, n: 1 }, '7d')).toBe('r2 (latest): 1 grade, too few to read (it needs 10)');
    expect(cellWords(row, rev, { mean: 0.91, n: 30 }, '24h')).toBe('r2 (latest): 0.91 over 30 grades, passing of 0.80');
  });
});

describe('the eval', () => {
  it('the head, the matcher line, the plain words and the author\'s why', async () => {
    renderAt('/apps/support/quality/evals/triage-handoff?source=mock', <AppEval name="support" ev="triage-handoff" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'triage-handoff' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Eval');
    expect(title.closest('header')!.querySelector('button')).toBeNull();
    expect(screen.getByText(/^when triage runs · window: its turn/)).toBeTruthy();
    const words = screen.getByRole('heading', { name: 'In plain words' }).parentElement!;
    expect(within(words).getByText(/^Judge: the “handoff quality” rubric/)).toBeTruthy();
    expect(within(words).getByText(/Why, in its author’s words/)).toBeTruthy();
  });

  it('who uses it, the trend with its version ticks, the definition read-only, grades into the Ledger, the recipes', async () => {
    renderAt('/apps/support/quality/evals/triage-handoff?source=mock', <AppEval name="support" ev="triage-handoff" />);
    const used = await screen.findByText('Who uses it');
    const block = used.parentElement!;
    expect(within(block).getByRole('link', { name: 'live-sample' }).getAttribute('href')).toMatch(/\/quality\/monitors\/live-sample$/);
    expect(within(block).getByText('1 in 10, up to 3 an hour, 24h after the match, or at close')).toBeTruthy();
    expect(screen.getByRole('img', { name: /grade by day, 2 revisions, 2 version changes/ })).toBeTruthy();
    expect(screen.getByText('v2 → v3')).toBeTruthy();
    const def = screen.getByRole('textbox', { name: 'The definition, as the CLI wrote it' }) as HTMLTextAreaElement;
    expect(def.readOnly).toBe(true);
    expect(JSON.parse(def.value).matcher.when).toEqual({ kind: 'actor_ran', actor: 'triage' });
    const grades = screen.getByRole('table', { name: "triage-handoff's recent grades" });
    expect(within(grades).getAllByRole('row').length).toBe(13);
    expect(screen.getByText(/arbor quality eval set triage-handoff --app support --rubric 'handoff quality' --score quality/)).toBeTruthy();
  });

  it('an eval no monitor runs says so, and draws nothing', async () => {
    renderAt('/apps/support/quality/evals/budget-wrap?source=mock', <AppEval name="support" ev="budget-wrap" />);
    expect(await screen.findByText(/^No monitor runs it: nothing grades/)).toBeTruthy();
    expect(screen.getByText(/^No grades yet: a monitor has to run this eval/)).toBeTruthy();
  });

  it('an unknown eval is the view\'s not found', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    renderAt('/apps/support/quality/evals/nope?source=mock', <AppEval name="support" ev="nope" />);
    const alert = await screen.findByRole('alert');
    expect(within(alert).getByText(/not_found\.eval/)).toBeTruthy();
  });
});
