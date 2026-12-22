// An interrupted call as an operator meets it (docs/console-handoff.md "A call
// in flight at a crash"): on the mock's restart session, the runtime's question
// on the Overview's needs me, named for what it is with its prompt as the
// reason, and its three answers: Run again {approved: true}, Don't run
// {approved: false}, and It already ran…, which opens the drawer at its result
// and sends {result} with no approved.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { OverviewBody } from '../Overview';
import { MOCK_RESTART_SESSION, resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { sessionWrites } from '../../../data/sessionWrites';
import { forgetAnswered } from '../../../data/answered';
import type { SessionOverviewView } from '../../../data/views';

beforeEach(() => {
  try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  resetLiveMocks();
});
afterEach(() => vi.restoreAllMocks());

function renderView(view: SessionOverviewView, search = '') {
  const path = `/apps/${view.head.app}/sessions/${view.head.id}?source=mock${search}`;
  const { hook, searchHook } = memoryLocation({ path });
  // the query state reads the page's address to change it (console/query.ts)
  window.history.replaceState(null, '', path);
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><OverviewBody view={view} /></Router></QueryClientProvider>);
}

const rowOf = (call: string) => within(screen.getByRole('region', { name: 'Needs me' })).getByText(call).closest('li')!;

describe('an interrupted call', () => {
  it('only the restart session holds one: the sample session\'s needs me is as it was', () => {
    expect(sessionOverviewView().needsMe.some((n) => n.kind === 'held' && n.interrupted)).toBe(false);
    expect(sessionOverviewView(MOCK_RESTART_SESSION).needsMe.filter((n) => n.kind === 'held' && n.interrupted).map((n) => n.kind === 'held' && n.callId)).toEqual(['call_r3st4rt']);
  });

  it('is named for what it is, the runtime asking after a restart, with its prompt as the reason and three answers', () => {
    renderView(sessionOverviewView(MOCK_RESTART_SESSION));
    const row = rowOf('file_ticket');
    expect(within(row).getByText('Interrupted by a restart')).toBeTruthy();
    expect(within(row).queryByText('Held call')).toBeNull();
    expect(within(row).getByText('the runtime asks whether to run it again')).toBeTruthy();
    expect(within(row).getByText(/^file_ticket was in flight when the node restarted/)).toBeTruthy();
    expect(within(row).getAllByRole('button').map((b) => b.textContent)).toEqual(['Run again', 'Don\'t run', 'It already ran…']);
    // an ordinary approval beside it keeps its own words and verbs
    const plain = rowOf('lookup_order');
    expect(within(plain).getByText('Held call')).toBeTruthy();
    expect(within(plain).getAllByRole('button').map((b) => b.textContent)).toEqual(['Approve', 'Deny', 'Answer…']);
  });

  it('Run again approves it and Don\'t run denies it, as any approval', async () => {
    const answer = vi.spyOn(sessionWrites.mock, 'answer');
    renderView(sessionOverviewView(MOCK_RESTART_SESSION));
    fireEvent.click(within(rowOf('file_ticket')).getByRole('button', { name: 'Run again' }));
    await waitFor(() => expect(answer).toHaveBeenCalledTimes(1));
    expect(answer.mock.calls[0]!.slice(2, 4)).toEqual(['call_r3st4rt', { approved: true }]);
    // the accepted answer holds the row (data/answered.ts): the second verb is a second reader's, on a page of its own
    expect(within(rowOf('file_ticket')).queryByRole('button')).toBeNull();
    cleanup();
    forgetAnswered();
    renderView(sessionOverviewView(MOCK_RESTART_SESSION));
    fireEvent.click(within(rowOf('file_ticket')).getByRole('button', { name: 'Don\'t run' }));
    await waitFor(() => expect(answer).toHaveBeenCalledTimes(2));
    expect(answer.mock.calls[1]![3]).toEqual({ approved: false });
  });

  it('It already ran… opens the drawer at its result, and sends {result} with no approved', async () => {
    const answer = vi.spyOn(sessionWrites.mock, 'answer');
    const view = sessionOverviewView(MOCK_RESTART_SESSION);
    // the row's verb sets ?peek=result:<id>; the drawer opens at the result input
    renderView(view, '&peek=result:call_r3st4rt');
    const drawer = screen.getByRole('dialog', { name: 'Run file_ticket again?' });
    expect(within(drawer).getByText('Interrupted by a restart')).toBeTruthy();
    expect(within(within(drawer).getByRole('region', { name: 'Why it waits' })).getByText(/^file_ticket was in flight when the node restarted/)).toBeTruthy();
    const result = within(drawer).getByRole('textbox', { name: 'Its result' }) as HTMLTextAreaElement;
    expect(result.value).toBe('null');
    fireEvent.change(result, { target: { value: '{"filed": ' } });
    expect((within(drawer).getByRole('button', { name: 'Send its result' }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(result, { target: { value: '{"filed": true}' } });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Send its result' }));
    await waitFor(() => expect(answer).toHaveBeenCalledTimes(1));
    const sent = answer.mock.calls[0]![3];
    expect(sent).toEqual({ result: { filed: true } });
    expect('approved' in sent).toBe(false);
  });

  it('opened as a call, its drawer offers the three answers, the third revealing the result input', () => {
    renderView(sessionOverviewView(MOCK_RESTART_SESSION), '&peek=call:call_r3st4rt');
    const drawer = screen.getByRole('dialog', { name: 'Run file_ticket again?' });
    expect(within(drawer).queryByRole('textbox', { name: 'Its result' })).toBeNull();
    const foot = within(drawer).getByRole('group', { name: 'Answer actions' });
    expect(within(foot).getAllByRole('button').map((b) => b.textContent)).toEqual(['Run again', 'Don\'t run', 'It already ran: give its result']);
    expect(within(foot).getByRole('button', { name: 'Run again' }).className).toMatch(/primary/);
    fireEvent.click(within(foot).getByRole('button', { name: 'It already ran: give its result' }));
    expect(within(drawer).getByRole('textbox', { name: 'Its result' })).toBeTruthy();
    expect(within(foot).getAllByRole('button').map((b) => b.textContent)).toEqual(['Send its result', 'Back']);
  });

  it('the row\'s It already ran… opens the drawer at its result', () => {
    renderView(sessionOverviewView(MOCK_RESTART_SESSION));
    fireEvent.click(within(rowOf('file_ticket')).getByRole('button', { name: 'It already ran…' }));
    const drawer = screen.getByRole('dialog', { name: 'Run file_ticket again?' });
    expect(within(drawer).getByRole('textbox', { name: 'Its result' })).toBeTruthy();
  });
});
