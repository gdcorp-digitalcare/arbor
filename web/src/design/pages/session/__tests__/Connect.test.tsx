// A connection's hold where the session pages show a waiting call, on the
// mock (its connect session: data/mock/session.ts MOCK_CONNECT_SESSION):
// the Overview's needs-me row says what it waits on and offers Connect
// ‹name› and Decline in place of Approve and Deny; Connect opens the hold's
// link in a new tab with noopener; a link older than ten minutes is renewed
// through the authorize first; no link, no Connect; the held call's drawer
// offers the same verbs in its foot; the actor's page and the Chat's held
// line carry them too.
import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { OverviewBody } from '../Overview';
import { ActorBody } from '../Actor';
import { MOCK_CONNECT_SESSION, resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { sessionActor } from '../../../data/mock/topology';
import { resetChatMocks, sessionChat } from '../../../data/mock/chat';
import { resetLedgerMocks } from '../../../data/mock/ledger';
import { quietWords } from '../ChatWords';
import { planeWrites } from '../../../data/plane';
import { sessionWrites } from '../../../data/sessionWrites';
import { ConnectVerbs } from '../Connect';
import type { NeedsMeItem, SessionOverviewView } from '../../../data/views';

function renderAt(node: React.ReactNode, path: string) {
  const { hook, searchHook } = memoryLocation({ path });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}>{node}</Router></QueryClientProvider>);
}

const renderView = (view: SessionOverviewView, search = '') => renderAt(<OverviewBody view={view} />, `/apps/${view.head.app}/sessions/${view.head.id}${search}`);

type Held = Extract<NeedsMeItem, { kind: 'held' }>;
const holdIn = (v: SessionOverviewView) => v.needsMe.find((n): n is Held => n.kind === 'held' && !!n.connection)!;

describe('a connection hold on the session pages (mock)', () => {
  let open: MockInstance<typeof window.open>;
  beforeEach(() => {
    resetLiveMocks();
    open = vi.spyOn(window, 'open').mockImplementation(() => null);
  });
  afterEach(() => vi.restoreAllMocks());

  it('only the connect session holds one: the fixture\'s session keeps its needs me', () => {
    expect(sessionOverviewView().needsMe.some((n) => n.kind === 'held' && n.connection)).toBe(false);
    expect(holdIn(sessionOverviewView(MOCK_CONNECT_SESSION))).toMatchObject({ connection: 'atlassian', reason: 'client', prompt: 'connect atlassian' });
  });

  it('the needs-me row: what it waits on, Connect atlassian and Decline, no Approve', () => {
    renderView(sessionOverviewView(MOCK_CONNECT_SESSION));
    const row = screen.getByText('jira_search').closest('li')!;
    expect(within(row).getByText('waiting for a person to connect atlassian')).toBeTruthy();
    expect(within(row).getByRole('button', { name: 'Connect atlassian' })).toBeTruthy();
    expect(within(row).getByRole('button', { name: 'Decline' })).toBeTruthy();
    expect(within(row).queryByRole('button', { name: 'Approve' })).toBeNull();
    expect(within(row).queryByRole('button', { name: 'Answer…' })).toBeNull();
  });

  it('Connect opens the hold\'s link in a new tab, noopener, and answers nothing', () => {
    const v = sessionOverviewView(MOCK_CONNECT_SESSION);
    const authorize = vi.spyOn(planeWrites.mock, 'authorize');
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(v);
    fireEvent.click(screen.getByRole('button', { name: 'Connect atlassian' }));
    expect(open).toHaveBeenCalledWith(holdIn(v).url, '_blank', 'noopener');
    expect(authorize).not.toHaveBeenCalled();
    expect(info).not.toHaveBeenCalled();
  });

  it('a link older than ten minutes: a fresh one from the authorize first, return_to the page, then open', async () => {
    const v = sessionOverviewView(MOCK_CONNECT_SESSION);
    const stale: SessionOverviewView = { ...v, asOf: new Date(Date.parse(holdIn(v).since) + 11 * 60_000).toISOString() };
    const authorize = vi.spyOn(planeWrites.mock, 'authorize').mockResolvedValue({ url: 'https://auth.example/fresh', expiresAt: stale.asOf });
    renderView(stale);
    fireEvent.click(screen.getByRole('button', { name: 'Connect atlassian' }));
    await waitFor(() => expect(open).toHaveBeenCalledWith('https://auth.example/fresh', '_blank', 'noopener'));
    expect(authorize).toHaveBeenCalledWith(v.head.app, 'atlassian', window.location.href, { session: v.head.id });
  });

  it('the authorize refused: its reason under the verbs, nothing opened', async () => {
    const v = sessionOverviewView(MOCK_CONNECT_SESSION);
    const stale: SessionOverviewView = { ...v, asOf: new Date(Date.parse(holdIn(v).since) + 11 * 60_000).toISOString() };
    vi.spyOn(planeWrites.mock, 'authorize').mockRejectedValue(new Error('this node has no public URL'));
    renderView(stale);
    fireEvent.click(screen.getByRole('button', { name: 'Connect atlassian' }));
    expect((await screen.findByRole('alert')).textContent).toBe('this node has no public URL');
    expect(open).not.toHaveBeenCalled();
  });

  it('Decline fails the call through the answer route with its reason', async () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(sessionOverviewView(MOCK_CONNECT_SESSION));
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }));
    await waitFor(() => expect(info).toHaveBeenCalledWith('[console] mock → call.answer', expect.objectContaining({ call_id: 'call_c0nn3c', error: 'declined: atlassian was not connected' })));
  });

  it('no link on the hold (the reader may not answer): no Connect, who may', () => {
    const v = sessionOverviewView(MOCK_CONNECT_SESSION);
    const { url: _u, ...hold } = holdIn(v);
    renderView({ ...v, needsMe: v.needsMe.map((n) => (n.kind === 'held' && n.connection ? { ...hold, mayAnswer: false } : n)) });
    expect(screen.queryByRole('button', { name: 'Connect atlassian' })).toBeNull();
    expect(screen.getByText('waiting on participant Ana to connect')).toBeTruthy();
  });

  it('the held call\'s drawer: Connect in the foot, nothing to type', () => {
    const v = sessionOverviewView(MOCK_CONNECT_SESSION);
    renderView(v, `?peek=call:${holdIn(v).callId}`);
    const dialog = screen.getByRole('dialog', { name: 'Connect atlassian' });
    const foot = within(dialog).getByRole('group', { name: 'Connection actions' });
    expect(within(foot).getByRole('button', { name: 'Connect atlassian' })).toBeTruthy();
    expect(within(dialog).queryByRole('button', { name: 'Send answer' })).toBeNull();
  });

  it('the actor\'s page: Connect on its needs-me row, no Approve in its bar', async () => {
    const view = await sessionActor(MOCK_CONNECT_SESSION, 'triage');
    renderAt(<ActorBody view={view} />, `/apps/support/sessions/${MOCK_CONNECT_SESSION}/actors/triage`);
    const needs = screen.getByRole('region', { name: 'Needs me' });
    expect(within(needs).getByRole('button', { name: 'Connect atlassian' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull();
  });

  it('the Chat: the hold is a held line in each root\'s conversation, in its words, with its link', async () => {
    resetChatMocks();
    resetLedgerMocks();
    const v = await sessionChat(MOCK_CONNECT_SESSION);
    for (const c of v.conversations) {
      const line = c.items.find((i) => i.what === 'held' && i.hold)!;
      expect(line.hold).toMatchObject({ connection: 'atlassian', callId: 'call_c0nn3c' });
      expect(line.hold!.url).toBeTruthy();
      expect(quietWords(line)).toBe('waiting to connect atlassian: triage asked to call jira_search');
    }
  });

  it('ConnectVerbs alone: nothing without a link', () => {
    const { container } = renderAt(<ConnectVerbs app="support" session="s" now={new Date().toISOString()} hold={{ connection: 'atlassian' }} />, '/');
    expect(container.textContent).toBe('');
  });
});

describe('a connection hold declined twice (mock)', () => {
  afterEach(() => vi.restoreAllMocks());
  it('a call no longer waiting: the node\'s own sentence, not "Not declined"', async () => {
    resetLiveMocks();
    vi.spyOn(sessionWrites.mock, 'answer').mockRejectedValue(Object.assign(new Error('refused'), { code: 'conflict.no_pending_call', reason: 'already answered by ana' }));
    renderView(sessionOverviewView(MOCK_CONNECT_SESSION));
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }));
    expect((await screen.findByRole('status')).textContent).toBe('already answered by ana');
    expect(screen.queryByRole('alert')).toBeNull();
  });
  it('the console\'s sentence only when the node gave no reason', async () => {
    resetLiveMocks();
    vi.spyOn(sessionWrites.mock, 'answer').mockRejectedValue(Object.assign(new Error(''), { code: 'conflict.no_pending_call', reason: '' }));
    renderView(sessionOverviewView(MOCK_CONNECT_SESSION));
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }));
    expect((await screen.findByRole('status')).textContent).toBe('atlassian was already answered, or is no longer waiting.');
  });
  it('another refusal is still "Not declined" with its reason', async () => {
    resetLiveMocks();
    vi.spyOn(sessionWrites.mock, 'answer').mockRejectedValue(Object.assign(new Error('refused'), { code: 'auth.forbidden', reason: 'not yours' }));
    renderView(sessionOverviewView(MOCK_CONNECT_SESSION));
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }));
    expect((await screen.findByRole('alert')).textContent).toBe('Not declined: not yours');
  });
});
