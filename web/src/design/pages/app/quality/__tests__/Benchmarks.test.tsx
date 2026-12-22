// Benchmarks, the benchmark and Probes as an operator meets them on the mock:
// the heat map (revisions down, benchmarks across) with its bands in words and
// its not-run cell's Run; the benchmark's history by revision decomposed by
// eval; the probes with their two exits; on the API, the refusal.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { AppBenchmarks } from '../Benchmarks';
import { AppBenchmark } from '../Benchmark';
import { AppProbes } from '../Probes';
import { resetLiveQualityMock } from '../../../../data/mock/quality';
import { resetLiveAppMocks } from '../../../../data/mock/app';
import heatmap from '../../../../data/api/__fixtures__/quality-benchmarks.json';

function renderAt(path: string, el: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>);
}

beforeEach(() => { resetLiveQualityMock(); resetLiveAppMocks(); });
afterEach(() => { vi.restoreAllMocks(); });

describe('Benchmarks', () => {
  it('the head, the newest revision\'s profile, the heat map with the revisions down and the benchmarks across', async () => {
    renderAt('/apps/support/quality/benchmarks?source=mock', <AppBenchmarks name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Benchmarks');
    expect(title.closest('header')!.querySelector('button')).toBeNull();
    expect(screen.getByText(/the newest, serving latest and canary: 2 green · 1 yellow ·/)).toBeTruthy();
    const map = screen.getByRole('table', { name: 'Revisions × benchmarks' });
    expect(within(map).getAllByRole('columnheader').map((h) => h.querySelector('a')?.textContent ?? h.textContent)).toEqual(['Revision', 'order status', 'refunds', 'returns', 'handoff']);
    expect(Array.from(map.querySelectorAll('tbody th'), (t) => t.textContent!.slice(0, 2))).toEqual(['r2', 'r1']);
    // a red cell says so in words and carries the mark
    const red = screen.getByRole('button', { name: /^handoff on r2: 0\.6\d, red, under the acceptable line$/ });
    expect(red.querySelector('[data-tone="fail"] svg')).not.toBeNull();
    expect(screen.getByRole('button', { name: /^returns on r2: 0\.7\d, yellow, acceptable$/ })).toBeTruthy();
  });

  it('a not-run cell has its one verb; a scored cell opens the run that scored it', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/benchmarks?source=mock', <AppBenchmarks name="support" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Run refunds on r1' }));
    expect(log).toHaveBeenCalledWith('[console] run the benchmark → quality.benchmark.run', { app: 'support', benchmark: 'refunds', revisions: ['r1'] });
    fireEvent.click(screen.getByRole('button', { name: /^handoff on r2/ }));
    const drawer = await screen.findByRole('dialog', { name: 'handoff on r2' });
    expect(await within(drawer).findByRole('list', { name: 'Score per arm' })).toBeTruthy();
    expect(within(drawer).getByRole('table', { name: /cases × arms$/ })).toBeTruthy();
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

  it('on the API source, reads the module\'s heat map: a revision a row, the serving one marked, a scored cell its band', async () => {
    stub({ [`/v1/admin/apps/${APP}/view/${MODULE}/${"benchmarks"}`]: heatmap });
    renderAt(`/apps/${APP}/quality/benchmarks?source=api`, <AppBenchmarks name={APP} />);
    const map = await screen.findByRole('table', { name: 'Revisions × benchmarks' });
    expect(within(map).getByRole('button', { name: /care-basics on r2: 0\.75/ })).toBeTruthy();
    expect(within(map).getByRole('button', { name: 'Run care-basics on r1' })).toBeTruthy();
  });
});

describe('the benchmark', () => {
  it('what it measures and why, its bands; the history by revision, each eval\'s mean against its own line', async () => {
    renderAt('/apps/support/quality/benchmarks/handoff?source=mock', <AppBenchmark name="support" id="handoff" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'handoff' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Benchmark');
    expect(screen.getByText('Red on r2')).toBeTruthy();
    expect(screen.getByText(/^“Conversations that must reach a person/)).toBeTruthy();
    expect(screen.getByText(/1 copied from the “Does looking the order up/)).toBeTruthy();
    const history = screen.getByRole('table', { name: 'The history by revision' });
    expect(within(history).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Revision', 'Score', 'triage-handoffline 0.80', 'first-replyline 0.75', 'Cost', 'Run']);
    expect(screen.getByRole('img', { name: /^score by revision: r1 0\.7\d, r2 0\.6\d$/ })).toBeTruthy();
    expect(screen.getByText(/arbor quality benchmark set handoff --app support --good 0\.85 --acceptable 0\.70/)).toBeTruthy();
  });

  it('Run picks the revisions; a case opens its drawer with its one-choice verbs', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/benchmarks/refunds?source=mock', <AppBenchmark name="support" id="refunds" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Run' }));
    const form = await screen.findByRole('dialog', { name: 'Run refunds' });
    // the revision not yet scored is picked by default
    expect((within(form).getByRole('switch', { name: 'r1 · not run' }) as HTMLInputElement).getAttribute('aria-checked') ?? (within(form).getByRole('switch', { name: 'r1 · not run' }) as HTMLInputElement).checked.toString()).toMatch(/true/);
    fireEvent.click(within(form).getAllByRole('button', { name: 'Run' }).at(-1)!);
    expect(log).toHaveBeenCalledWith('[console] run the benchmark → quality.benchmark.run', { app: 'support', benchmark: 'refunds', revisions: ['r1'] });
    const cases = screen.getByRole('table', { name: "The benchmark's cases" });
    fireEvent.click(within(cases).getAllByRole('button')[0]!);
    const drawer = await screen.findByRole('dialog', { name: 'Case #1' });
    expect(within(drawer).getByRole('button', { name: 'Mark as regression check' })).toBeTruthy();
  });
});

describe('Probes', () => {
  it('the probes newest first, each its change, outcome, grades, cost and what was kept', async () => {
    renderAt('/apps/support/quality/probes?source=mock', <AppProbes name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Probes');
    const list = screen.getByRole('list', { name: 'Probes' });
    const rows = Array.from(list.children);
    expect(rows.length).toBe(3);
    expect(within(rows[0] as HTMLElement).getByRole('link', { name: 'support-main at step 20' }).getAttribute('href')).toMatch(/\/sessions\/0ee431f0-[^/]+\/ledger\?step=20$/);
    expect(within(rows[0] as HTMLElement).getByText('kept as a case of the order status benchmark')).toBeTruthy();
    expect(within(rows[2] as HTMLElement).getByText(/^formalized as/)).toBeTruthy();
    // only the probe nothing was kept from offers the exits
    expect(within(rows[0] as HTMLElement).queryByRole('button', { name: 'Keep as case' })).toBeNull();
    expect(within(rows[1] as HTMLElement).getByRole('button', { name: 'Keep as case' })).toBeTruthy();
  });

  it('Keep as case picks the owner; Formalize asks once; each logs its route', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/probes?source=mock', <AppProbes name="support" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Keep as case' }));
    const form = await screen.findByRole('dialog', { name: 'Keep p_07c2 as a case' });
    fireEvent.click(within(form).getByRole('button', { name: /handoff$/ }));
    fireEvent.click(within(form).getByRole('button', { name: 'Keep' }));
    expect(log).toHaveBeenCalledWith('[console] keep the probe as a case → quality.probe.keep', { app: 'support', probe: 'p_07c2', owner: 'benchmark:handoff' });
    fireEvent.click(screen.getByRole('button', { name: 'Formalize' }));
    const ask = screen.getByRole('group', { name: 'Confirm formalize' });
    fireEvent.click(within(ask).getByRole('button', { name: 'Formalize' }));
    expect(log).toHaveBeenCalledWith('[console] formalize the probe into an experiment → quality.probe.formalize', { app: 'support', probe: 'p_07c2' });
  });
});

describe('the Probes\' refs', () => {
  beforeEach(() => { resetLiveQualityMock(); resetLiveAppMocks(); });

  it('the revision a probe ran on is an EntityRef to the revision', async () => {
    renderAt('/apps/support/quality/probes?source=mock', <AppProbes name="support" />);
    const list = await screen.findByRole('list', { name: 'Probes' });
    const ref = list.querySelector('li a[data-kind="revision"]')!;
    expect(ref.parentElement!.textContent).toMatch(new RegExp(` on ${ref.textContent}$`));
    expect(ref.getAttribute('href')).toMatch(new RegExp(`/apps/support/revisions/${ref.textContent}$`));
  });
});
