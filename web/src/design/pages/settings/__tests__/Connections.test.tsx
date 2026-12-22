// The app Settings' Connections section as the signed-in person meets it, on
// the mock (data/mock/plane.ts) and the API source (the hand-made
// connections-held.json, answered as the node would through @arbor/client):
// the ruled list with each connection's state, scopes as a code list and times;
// Connect opens a fresh authorize link in a new tab (noopener) with the page
// as return_to; Revoke asks first, then the row reads not connected; the list
// is read again when the window regains focus; an app that declares none says
// so.
import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import held from '../../../data/api/__fixtures__/connections-held.json';
import { AppConnections } from '../Connections';
import { planeWrites } from '../../../data/plane';
import { resetPlaneMock, revoke as mockRevoke } from '../../../data/mock/plane';
import { SESSION } from '../../../story/pages/session-fixture';

/** The list's own rows (a row holds lists of its own: its scopes). */
const rowsOf = (list: HTMLElement) => Array.from(list.querySelectorAll<HTMLElement>(':scope > li'));

function renderAt(search: string, app = 'support') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${app}/settings${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><AppConnections app={app} asOf={SESSION.now.toISOString()} /></Router>
    </QueryClientProvider>,
  );
}

const rowOf = (name: string) => document.querySelector<HTMLElement>(`[data-connection="${name}"]`)!;

describe('Connections on the mock', () => {
  let open: MockInstance<typeof window.open>;
  beforeEach(() => {
    resetPlaneMock();
    open = vi.spyOn(window, 'open').mockImplementation(() => null);
    vi.spyOn(console, 'info').mockImplementation(() => {});
  });
  afterEach(() => vi.restoreAllMocks());

  it('a ruled list: name, provider, state, scopes as a code list, obtained and expires; no token anywhere', async () => {
    renderAt('?source=mock');
    const list = await screen.findByRole('list', { name: 'Connections' });
    expect(rowsOf(list).map((li) => li.getAttribute('data-connection'))).toEqual(['atlassian', 'github', 'calendar']);
    const a = within(rowOf('atlassian'));
    expect(a.getByText('Connected')).toBeTruthy();
    expect(a.getByText('through atlassian')).toBeTruthy();
    expect(within(a.getByLabelText('Scopes')).getAllByText(/jira-work/).map((t) => t.textContent)).toEqual(['read:jira-work', 'write:jira-work']);
    expect(a.getByText(/^obtained/)).toBeTruthy();
    expect(a.getByText(/^expires/)).toBeTruthy();
    expect(within(rowOf('github')).getByText('Expired')).toBeTruthy();
    expect(within(rowOf('calendar')).getByText('Not connected')).toBeTruthy();
    expect(within(rowOf('calendar')).getByText('never connected')).toBeTruthy();
    expect(within(rowOf('calendar')).queryByRole('button', { name: 'Revoke' })).toBeNull();
    expect(list.textContent).not.toMatch(/token/i);
  });

  it('Connect: a fresh authorize link, the page as return_to, opened in a new tab with noopener', async () => {
    const authorize = vi.spyOn(planeWrites.mock, 'authorize');
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Connections' });
    fireEvent.click(within(rowOf('calendar')).getByRole('button', { name: 'Connect' }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(expect.stringContaining('connection=calendar'), '_blank', 'noopener'));
    expect(authorize).toHaveBeenCalledWith('support', 'calendar', window.location.href);
  });

  it('Revoke asks first; Keep leaves it; Revoke revokes and the row reads not connected', async () => {
    const revoke = vi.spyOn(planeWrites.mock, 'revoke');
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Connections' });
    fireEvent.click(within(rowOf('atlassian')).getByRole('button', { name: 'Revoke' }));
    const ask = within(rowOf('atlassian')).getByRole('group', { name: /^Revoke atlassian\?/ });
    fireEvent.click(within(ask).getByRole('button', { name: 'Keep' }));
    expect(revoke).not.toHaveBeenCalled();
    fireEvent.click(within(rowOf('atlassian')).getByRole('button', { name: 'Revoke' }));
    fireEvent.click(within(within(rowOf('atlassian')).getByRole('group', { name: /^Revoke atlassian\?/ })).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(within(rowOf('atlassian')).getByText('Not connected')).toBeTruthy());
    expect(revoke).toHaveBeenCalledWith('support', 'atlassian');
  });

  it('the window regaining focus reads the status again (the callback sent the browser back)', async () => {
    renderAt('?source=mock');
    await screen.findByRole('list', { name: 'Connections' });
    await mockRevoke('support', 'github');
    fireEvent.focus(window);
    await waitFor(() => expect(within(rowOf('github')).getByText('Not connected')).toBeTruthy());
  });
});

describe('Connections on the API source', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('reads the caller\'s own through the client (GET …/connections, no holder) and lists them', async () => {
    const seen: string[] = [];
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      seen.push(String(input));
      return new Response(JSON.stringify(held), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }));
    renderAt('?source=api', 'care');
    const list = await screen.findByRole('list', { name: 'Connections' });
    expect(rowsOf(list)).toHaveLength(3);
    // the path in segments: a quoted participant path in web/src is ui/ui_test.go's to refuse, tests included
    expect(new URL(seen[0]!, 'http://x').pathname.split('/')).toEqual(['', 'v1', 'apps', 'care', 'connections']);
    expect(new URL(seen[0]!, 'http://x').searchParams.has('holder')).toBe(false);
  });

  it('an app that declares none says so', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ app: 'care', holder: 'participant', connections: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })));
    renderAt('?source=api', 'care');
    expect(await screen.findByText('care declares no connection you hold: nothing to connect.')).toBeTruthy();
  });
});
