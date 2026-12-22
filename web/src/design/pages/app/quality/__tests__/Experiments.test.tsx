// Experiments, the experiment and its Candidates and Cases as an operator meets
// them on the mock: the head, the list in its stages, the scorecard against the
// base, the confirmation band, the run's drawer and its cells, the verbs (each
// logging the route it would call), the light Run form; on the API, the refusal.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { AppExperiments } from '../Experiments';
import { AppExperiment } from '../Experiment';
import { AppExperimentCandidates, AppExperimentCases } from '../ExperimentChildren';
import { resetLiveQualityMock } from '../../../../data/mock/quality';
import { resetLiveAppMocks } from '../../../../data/mock/app';
import experiments from '../../../../data/api/__fixtures__/quality-experiments.json';

function renderAt(path: string, el: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>);
}

beforeEach(() => { resetLiveQualityMock(); resetLiveAppMocks(); });
afterEach(() => { vi.restoreAllMocks(); });

describe('Experiments', () => {
  it('the head, the totals, the three open ones newest first, each in its stage', async () => {
    renderAt('/apps/support/quality/experiments?source=mock', <AppExperiments name="support" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Experiments');
    expect(title.closest('header')!.querySelector('button')).toBeNull();
    const table = screen.getByRole('table', { name: 'Experiments' });
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map((r) => within(r).getAllByRole('link')[0]!.textContent)).toEqual([
      'Does naming the refund policy calm a dispute?', 'Do two-sentence replies keep customers as happy?', 'Does looking the order up before the first reply cut the handoffs?',
    ]);
    expect(within(rows[0]!).getByText('Awaiting a run')).toBeTruthy();
    expect(within(rows[1]!).getByText('Run to read')).toBeTruthy();
    expect(within(rows[2]!).getByText('Ready')).toBeTruthy();
    expect(within(rows[0]!).getByText(/c2 not run yet/)).toBeTruthy();
    // the steps explained on the page a newcomer meets them on; confirmation, never holdout
    expect(screen.getByText(/A probe answers one what-if on one conversation/)).toBeTruthy();
    expect(document.body.textContent).not.toMatch(/holdout/i);
    expect(screen.getByText(/arbor quality experiment add --app support --question/)).toBeTruthy();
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

  it('on the API source, reads the module\'s experiments view: the row, its stage and its latest verdict', async () => {
    stub({ [`/v1/admin/apps/${APP}/view/${MODULE}/${"experiments"}`]: experiments });
    renderAt(`/apps/${APP}/quality/experiments?source=api`, <AppExperiments name={APP} />);
    expect(await screen.findByRole('link', { name: 'Does a warmer front prompt answer better?' })).toBeTruthy();
    expect(screen.getByText('Run to read')).toBeTruthy();
    expect(screen.getByText(/better on 0 of 1 deciding evals/)).toBeTruthy();
  });
});

describe('the experiment', () => {
  it('the head: the question, its stage, the base; Run, Confirm, Promote the best, Abandon', async () => {
    renderAt('/apps/support/quality/experiments/shorter-replies?source=mock', <AppExperiment name="support" id="shorter-replies" />);
    const title = await screen.findByRole('heading', { level: 1, name: 'Do two-sentence replies keep customers as happy?' });
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('App · Quality · Experiment');
    const bar = screen.getAllByRole('group', { name: 'Experiment actions' }).at(-1)!;
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Run', 'Confirm', 'Promote c2', 'Abandon']);
  });

  it('the scorecard: the deciding evals × the base and the live candidates (the dropped one hidden), deltas, the lineage per eval', async () => {
    renderAt('/apps/support/quality/experiments/shorter-replies?source=mock', <AppExperiment name="support" id="shorter-replies" />);
    const sc = await screen.findByRole('table', { name: 'Run 3, on the 8 tuning cases' });
    const heads = within(sc).getAllByRole('columnheader').map((h) => h.textContent);
    expect(heads).toEqual(['Eval', 'r2base', 'c2', 'c3']);
    expect(within(sc).getByRole('link', { name: 'resolution' })).toBeTruthy();
    expect(within(sc).getByText('+0.07')).toBeTruthy();
    expect(screen.getByText(/Not confirmed yet\. 2 cases are held back/)).toBeTruthy();
    expect(screen.getByRole('img', { name: /^resolution by run: run 1 baseline/ })).toBeTruthy();
    expect(screen.getByRole('img', { name: /^first-reply by run/ })).toBeTruthy();
  });

  it('the run history opens the run\'s drawer: its ranking, then the grid; a cell opens its grades', async () => {
    renderAt('/apps/support/quality/experiments/shorter-replies?source=mock', <AppExperiment name="support" id="shorter-replies" />);
    fireEvent.click(await screen.findByRole('button', { name: /^Run 3: c2 best/ }));
    const drawer = await screen.findByRole('dialog', { name: 'Run 3' });
    const ranking = await within(drawer).findByRole('list', { name: 'Ranking by the objective' });
    expect(within(ranking).getAllByRole('listitem')[0]!.textContent).toMatch(/^1c2/);
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(/\/quality\/experiments\/shorter-replies\/runs\/3$/);
    const grid = within(drawer).getByRole('table', { name: 'Run 3: cases × arms' });
    const cell = within(grid).getAllByRole('button').find((b) => /under c2/.test(b.getAttribute('aria-label') ?? ''))!;
    fireEvent.click(cell);
    const cellDrawer = await screen.findByRole('dialog', { name: /^Case #\d+ under c2$/ });
    expect(await within(cellDrawer).findByText(/against the baseline r2/)).toBeTruthy();
    expect(within(cellDrawer).getByRole('radiogroup', { name: 'Left column' }) ?? within(cellDrawer).getByRole('group', { name: 'Left column' })).toBeTruthy();
  });

  it('Promote asks once, saying what it changes; yes logs its route', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/experiments/lookup-first?source=mock', <AppExperiment name="support" id="lookup-first" />);
    await screen.findByRole('heading', { level: 1 });
    expect(screen.getByText(/Confirmed: c2 held up on the confirmation cases/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Promote c2' }));
    const ask = screen.getByRole('group', { name: 'Confirm promote' });
    expect(within(ask).getByText(/its 2 keys go into support's draft/)).toBeTruthy();
    fireEvent.click(within(ask).getByRole('button', { name: 'Promote' }));
    expect(log).toHaveBeenCalledWith('[console] promote the candidate into the draft → quality.experiment.promote', { app: 'support', experiment: 'lookup-first', candidate: 'c2' });
    expect(screen.getByRole('table', { name: 'On the 2 confirmation cases' })).toBeTruthy();
  });

  it('Run is a light form: which candidates, which evals, its CLI line; Run logs its route', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/experiments/shorter-replies?source=mock', <AppExperiment name="support" id="shorter-replies" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Run' }));
    const form = await screen.findByRole('dialog', { name: 'Run' });
    fireEvent.click(within(form).getByRole('switch', { name: /c3/ }));
    expect(within(form).getByText(/arbor quality experiment run shorter-replies --app support --candidate c2$/)).toBeTruthy();
    fireEvent.click(within(form).getAllByRole('button', { name: 'Run' }).at(-1)!);
    expect(log).toHaveBeenCalledWith('[console] run the experiment → quality.experiment.run', { app: 'support', experiment: 'shorter-replies', candidates: ['c2'], evals: ['resolution', 'first-reply'] });
  });

  it('a candidate on the strip opens its diff; an unknown experiment is the view\'s not found', async () => {
    renderAt('/apps/support/quality/experiments/shorter-replies?source=mock', <AppExperiment name="support" id="shorter-replies" />);
    fireEvent.click(await screen.findByRole('button', { name: /^c3, 3 keys changed/ }));
    const drawer = await screen.findByRole('dialog', { name: 'c3 on r2' });
    expect(within(drawer).getByText('prompts.front.greeting')).toBeTruthy();
    vi.spyOn(console, 'error').mockImplementation(() => {});
    renderAt('/apps/support/quality/experiments/nope?source=mock', <AppExperiment name="support" id="nope" />);
    expect(within(await screen.findByRole('alert')).getByText(/not_found\.experiment/)).toBeTruthy();
  });
});

describe('Candidates and Cases', () => {
  it('every candidate, the dropped one greyed and shown, Drop and Restore logging their routes', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt('/apps/support/quality/experiments/shorter-replies/candidates?source=mock', <AppExperimentCandidates name="support" id="shorter-replies" />);
    const table = await screen.findByRole('table', { name: 'Every candidate' });
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map((r) => r.querySelector('th')!.textContent!.slice(0, 2))).toEqual(['c3', 'c2', 'c1']);
    expect(rows[2]!.getAttribute('data-dropped')).not.toBeNull();
    fireEvent.click(within(rows[2]!).getByRole('button', { name: 'Restore c1' }));
    expect(log).toHaveBeenCalledWith('[console] restore the candidate → quality.candidate.restore', { app: 'support', experiment: 'shorter-replies', candidate: 'c1' });
  });

  it('the cases with their role, the gather\'s new matches with Keep and Skip; a case opens its drawer', async () => {
    renderAt('/apps/support/quality/experiments/shorter-replies/cases?source=mock', <AppExperimentCases name="support" id="shorter-replies" />);
    const table = await screen.findByRole('table', { name: "The experiment's cases" });
    expect(within(table).getAllByRole('row').length).toBe(11);
    expect(within(table).getAllByText('confirmation').length).toBe(2);
    expect(within(screen.getByRole('list', { name: 'New matches' })).getAllByRole('button', { name: 'Keep' }).length).toBe(5);
    fireEvent.click(within(table).getAllByRole('button')[0]!);
    const drawer = await screen.findByRole('dialog', { name: 'Case #1' });
    expect(within(drawer).getByText(/^Case #1, from .+ kept by richard/)).toBeTruthy();
    expect(within(drawer).getByRole('list', { name: "The prefix's last steps and the original outcome" })).toBeTruthy();
  });
});
