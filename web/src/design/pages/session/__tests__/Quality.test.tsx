// The session's Quality as an operator meets it on the mock (support-main):
// the session's head with the card's three verbs, the verdict line, the grade
// and its reasoning, the matches not graded with their reasons, the probe and
// the case kept from it; Grade now's one choice; on the API, a real node's view.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import type { ReactNode } from 'react';
import { SessionQuality, verdictLine } from '../Quality';
import { resetLiveQualityMock, sessionQualityViewAt } from '../../../data/mock/quality';
import { resetLiveMocks } from '../../../data/mock/session';
import { SESSION } from '../../../story/pages/session-fixture';
import careSession from '../../../data/api/__fixtures__/view-quality-session-care.json';

const PATH = `/apps/${SESSION.app}/sessions/${SESSION.id}/quality`;

function renderAt(path: string, el: ReactNode) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>);
}

beforeEach(() => { resetLiveQualityMock(); resetLiveMocks(); });
afterEach(() => { vi.restoreAllMocks(); });

describe('the session\'s Quality', () => {
  it('the session\'s head, Session · Quality, with Grade now, Try a change here and Keep as case', async () => {
    renderAt(`${PATH}?source=mock`, <SessionQuality app={SESSION.app} id={SESSION.id} />);
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    expect(title.closest('header')!.textContent).toContain('Session · Quality');
    const bar = screen.getByRole('group', { name: 'Quality actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Grade now', 'Try a change here', 'Keep as case']);
  });

  it('the verdict, the grade with its window into the Ledger, the matches not graded and why', async () => {
    renderAt(`${PATH}?source=mock`, <SessionQuality app={SESSION.app} id={SESSION.id} />);
    expect(await screen.findByText('3 evals fired · 1 graded: 1 passing, 0 under the line · 2 sampled out · 1 due')).toBeTruthy();
    const grades = screen.getByRole('list', { name: 'Grades on this session' });
    expect(within(grades).getByRole('link', { name: 'steps 20–22' }).getAttribute('href')).toMatch(/\/ledger\?step=20$/);
    const not = screen.getByRole('list', { name: 'Fired, not graded' });
    expect(within(not).getAllByRole('listitem').length).toBe(3);
    expect(within(not).getByText(/^graded/)).toBeTruthy();
    fireEvent.click(within(grades).getByRole('button', { name: /^order-lookup: 1\.00/ }));
    const drawer = await screen.findByRole('dialog', { name: 'order-lookup on steps 20–22' });
    expect(within(drawer).getByText(/^No judge: 2 checks passed/)).toBeTruthy();
  });

  it('what has been tried from here: the probe, the case kept from it and its holder', async () => {
    renderAt(`${PATH}?source=mock`, <SessionQuality app={SESSION.app} id={SESSION.id} />);
    expect(await screen.findByText('lookup_order with the order number in the prompt answered in one call.')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'the order status benchmark' }).getAttribute('href')).toMatch(/\/quality\/benchmarks\/order-status$/);
    expect(screen.getByText('Not replayed yet: its owner’s next run will.')).toBeTruthy();
  });

  it('Grade now is one choice, the eval; it logs its route', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderAt(`${PATH}?source=mock`, <SessionQuality app={SESSION.app} id={SESSION.id} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Grade now' }));
    const form = await screen.findByRole('dialog', { name: 'Grade now' });
    fireEvent.click(within(form).getByRole('button', { name: 'resolution' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Grade' }));
    expect(log).toHaveBeenCalledWith('[console] grade now → quality.grade', { app: 'support', session: SESSION.id, eval: 'resolution' });
  });

  it('verdictLine counts the evals once each', () => {
    const v = sessionQualityViewAt();
    expect(verdictLine({ ...v, ungraded: [] })).toBe('1 eval fired · 1 graded: 1 passing, 0 under the line');
  });

  it('on the API source, reads the session\'s view/quality: its grades newest first, the due matches, nothing tried', async () => {
    const id = careSession.head.id;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const path = new URL(String(input), 'http://console.test').pathname;
      return path === `/v1/apps/${encodeURIComponent(careSession.head.app)}/sessions/${encodeURIComponent(id)}/view/quality`
        ? new Response(JSON.stringify(careSession), { status: 200, headers: { 'Content-Type': 'application/json' } })
        : new Response(JSON.stringify({ code: 'not_found.route', reason: path }), { status: 404 });
    });
    renderAt(`/apps/${careSession.head.app}/sessions/${id}/quality?source=api`, <SessionQuality app={careSession.head.app} id={id} />);
    const grades = await screen.findByRole('list', { name: 'Grades on this session' });
    expect(within(grades).getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByText('1 eval fired · 2 graded: 1 passing, 1 under the line · 2 due')).toBeTruthy();
    expect(within(screen.getByRole('list', { name: 'Fired, not graded' })).getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByText(/None yet: Try a change here starts one/)).toBeTruthy();
    expect(screen.queryByLabelText('What this session replays')).toBeNull();
  });

  it('on the API source, a case kept from it names its number and its runs\' numbers; a replay session says what it replays', async () => {
    const id = careSession.head.id;
    const body = {
      ...careSession,
      quality: {
        ...careSession.quality,
        cases: [{ case: 'k1', number: 3, name: 'late refund', benchmark: 'care-basics', runs: [{ id: 'run-a', number: 1 }, { id: 'run-b', number: 2 }] }],
        replay: { run: 'run-b', run_number: 2, owner: { kind: 'benchmark', id: 'care-basics' }, case: 'k1', case_number: 3, arm: 'baseline' },
      },
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt(`/apps/${careSession.head.app}/sessions/${id}/quality?source=api`, <SessionQuality app={careSession.head.app} id={id} />);
    const replay = await screen.findByLabelText('What this session replays');
    expect(replay.textContent).toBe('A replay: run 2 of the care-basics benchmark, case #3, under baseline.');
    expect(within(replay).getByRole('link', { name: 'run 2' }).getAttribute('href')).toMatch(/benchmarks\/care-basics\/runs\/2$/);
    expect(screen.getByText(/^Case #3 of/)).toBeTruthy();
    expect(screen.getByRole('link', { name: 'run 1' }).getAttribute('href')).toMatch(/benchmarks\/care-basics\/runs\/1$/);
  });
});
