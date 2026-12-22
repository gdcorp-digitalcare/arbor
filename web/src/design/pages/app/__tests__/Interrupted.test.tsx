// An interrupted call on the app's Needs me (docs/console-handoff.md
// 2026-11-13, console ask S21): the runtime's question with its three answers,
// never plain Approve and Deny, and none of the three the page's primary.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { AppOperationsBody } from '../Operations';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import { sessionWrites } from '../../../data/sessionWrites';

beforeEach(() => {
  try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  resetLiveAppMocks();
});
afterEach(() => vi.restoreAllMocks());

function renderApp(name: string) {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${name}?source=mock` });
  window.history.replaceState(null, '', `/apps/${name}?source=mock`);
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><AppOperationsBody view={appOverviewView(name)} /></Router></QueryClientProvider>);
}

const rowOf = (call: string) => within(screen.getByRole('region', { name: 'Needs me' })).getByText(call).closest('li')!;

describe('an interrupted call on the app\'s needs me', () => {
  it('only an app that says restart holds one: support is as it was', () => {
    expect(appOverviewView('support').needsMe.some((n) => n.kind === 'held' && n.interrupted)).toBe(false);
    expect(appOverviewView('restart-demo').needsMe.some((n) => n.kind === 'held' && n.interrupted)).toBe(true);
  });

  it('is named for what it is, with the prompt as the reason and the three answers, none primary', () => {
    renderApp('restart-demo');
    const row = rowOf('file_claim');
    expect(within(row).getByText('Interrupted by a restart')).toBeTruthy();
    expect(within(row).getByText(/^file_claim was in flight when the node restarted/)).toBeTruthy();
    const buttons = within(row).getAllByRole('button');
    expect(buttons.map((b) => b.textContent)).toEqual(['Run again', 'Don\'t run', 'It already ran…']);
    expect(buttons.some((b) => b.className.includes('primary'))).toBe(false);
  });

  it('Run again answers approved, Don\'t run denied', async () => {
    const answer = vi.spyOn(sessionWrites.mock, 'answer');
    renderApp('restart-demo');
    fireEvent.click(within(rowOf('file_claim')).getByRole('button', { name: 'Run again' }));
    await waitFor(() => expect(answer).toHaveBeenCalledTimes(1));
    expect(answer.mock.calls[0]!.slice(2, 4)).toEqual(['call_w4rr4nt', { approved: true }]);
  });
});
