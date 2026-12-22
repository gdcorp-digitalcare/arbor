// The viewer's own answer holds the row until the node's views drop the call
// (data/answered.ts): after an accepted answer the re-read still lists the
// call as a need, and its row says `Answered, waiting for the agent` in place
// of its verbs, on the session's Overview, the actor's bar and the app's
// Operations, and in the answer drawer's foot. A need the node serves with
// `state: 'answered'` says the same and is not counted as waiting.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { OverviewBody } from '../Overview';
import { ActorBody } from '../Actor';
import { AppOperationsBody } from '../../app/Operations';
import { MOCK_RESTART_SESSION, resetLiveMocks, sessionOverviewView } from '../../../data/mock/session';
import { appOverviewView, resetLiveAppMocks } from '../../../data/mock/app';
import { ledgerViewOf, resetLedgerMocks } from '../../../data/mock/ledger';
import { actorViewOf } from '../../../data/mock/topology';
import { ANSWERED_WORDS, isAnswered, noteAnswered } from '../../../data/answered';
import { needOf } from '../../../data/api/words';
import type { WireNeed } from '../../../data/api/wire';
import type { AppOverviewView } from '../../../data/appViews';
import type { NeedsMeItem, SessionOverviewView } from '../../../data/views';
import type { SessionActorView } from '../../../data/topologyViews';

beforeEach(() => {
  try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ }
  resetLiveMocks(); resetLiveAppMocks(); resetLedgerMocks();
});
afterEach(() => vi.restoreAllMocks());

type Held = Extract<NeedsMeItem, { kind: 'held' }>;
const heldOf = (items: readonly NeedsMeItem[]) => items.filter((n): n is Held => n.kind === 'held');

function at(path: string, ui: React.ReactElement) {
  const { hook, searchHook } = memoryLocation({ path });
  window.history.replaceState(null, '', path);
  const qc = new QueryClient();
  const tree = (el: React.ReactElement) => <QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{el}</Router></QueryClientProvider>;
  const r = render(tree(ui));
  return { ...r, again: (el: React.ReactElement) => r.rerender(tree(el)) };
}
const sessionAt = (v: SessionOverviewView, search = '') => `/apps/${v.head.app}/sessions/${v.head.id}?source=mock${search}`;
const rowOf = (call: string) => within(screen.getByRole('region', { name: 'Needs me' })).getByText(call).closest('li')!;
const buttons = (row: HTMLElement) => within(row).queryAllByRole('button').map((b) => b.textContent);

describe('the session Overview', () => {
  it('after an accepted answer the re-read still lists the call: its row stays, says the words and has no buttons', async () => {
    const v = sessionOverviewView(MOCK_RESTART_SESSION);
    at(sessionAt(v), <OverviewBody view={v} />);
    expect(buttons(rowOf('lookup_order'))).toEqual(['Approve', 'Deny', 'Answer…']);
    fireEvent.click(within(rowOf('lookup_order')).getByRole('button', { name: 'Approve' }));
    expect((await within(rowOf('lookup_order')).findByRole('status')).textContent).toBe(ANSWERED_WORDS);
    expect(buttons(rowOf('lookup_order'))).toEqual([]);
    // the other call is another's row, unaffected
    expect(buttons(rowOf('file_ticket'))).toEqual(['Run again', 'Don\'t run', 'It already ran…']);
    expect(isAnswered(v.head.app, v.head.id, heldOf(v.needsMe)[0]!.callId)).toBe(true);
  });

  it('the page\'s one primary moves on to the next call still waiting', async () => {
    const v = sessionOverviewView();
    const two: SessionOverviewView = { ...v, needsMe: [heldOf(v.needsMe)[0]!, { ...heldOf(v.needsMe)[0]!, callId: 'call_second', call: 'second_tool' }] };
    at(sessionAt(v), <OverviewBody view={two} />);
    fireEvent.click(within(rowOf('lookup_order')).getByRole('button', { name: 'Approve' }));
    await within(rowOf('lookup_order')).findByRole('status');
    expect(within(rowOf('second_tool')).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
  });

  it('a later read that no longer lists the call drops the row and clears the memory; a call listed again is live again', async () => {
    const v = sessionOverviewView(MOCK_RESTART_SESSION);
    const page = at(sessionAt(v), <OverviewBody view={v} />);
    const id = heldOf(v.needsMe).find((h) => h.call === 'lookup_order')!.callId;
    fireEvent.click(within(rowOf('lookup_order')).getByRole('button', { name: 'Approve' }));
    await within(rowOf('lookup_order')).findByRole('status');
    const after = { ...v, needsMe: v.needsMe.filter((n) => !(n.kind === 'held' && n.callId === id)) };
    page.again(<OverviewBody view={after} />);
    await waitFor(() => expect(isAnswered(v.head.app, v.head.id, id)).toBe(false));
    expect(within(screen.getByRole('region', { name: 'Needs me' })).queryByText('lookup_order')).toBeNull();
    page.again(<OverviewBody view={v} />);
    expect(buttons(rowOf('lookup_order'))).toEqual(['Approve', 'Deny', 'Answer…']);
  });

  it('a call another person answered is unaffected until the node says so', () => {
    const v = sessionOverviewView();
    noteAnswered(v.head.app, 'another-session', 'call_7f3a20');
    at(sessionAt(v), <OverviewBody view={v} />);
    expect(buttons(rowOf('lookup_order'))).toEqual(['Approve', 'Deny', 'Answer…']);
  });

  it('what was remembered of another session is dropped when the page is on this one', async () => {
    const v = sessionOverviewView();
    noteAnswered(v.head.app, 'another-session', 'call_x');
    at(sessionAt(v), <OverviewBody view={v} />);
    await waitFor(() => expect(isAnswered(v.head.app, 'another-session', 'call_x')).toBe(false));
  });

  it('`state: "answered"` served says the words, offers no verbs and is not counted as waiting', () => {
    const v = sessionOverviewView();
    const held = heldOf(v.needsMe)[0]!;
    const served: SessionOverviewView = { ...v, needsMe: [{ ...held, state: 'answered' }, { ...held, callId: 'call_second', call: 'second_tool' }] };
    at(sessionAt(v), <OverviewBody view={served} />);
    expect(within(rowOf('lookup_order')).getByRole('status').textContent).toBe(ANSWERED_WORDS);
    expect(buttons(rowOf('lookup_order'))).toEqual([]);
    expect(buttons(rowOf('second_tool'))).toEqual(['Approve', 'Deny', 'Answer…']);
    expect(screen.getByText('1 waiting')).toBeTruthy();
    expect(within(rowOf('second_tool')).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
  });

  it('the answer drawer\'s foot says the words in place of its verbs once the call was answered, and the drawer still closes on an accepted answer', async () => {
    const v = sessionOverviewView();
    const id = heldOf(v.needsMe)[0]!.callId;
    at(sessionAt(v, `&peek=call:${id}`), <OverviewBody view={v} />);
    const drawer = screen.getByRole('dialog', { name: 'Answer lookup_order' });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Answer lookup_order' })).toBeNull());
    expect(isAnswered(v.head.app, v.head.id, id)).toBe(true);
    // opened again: the foot has the words, no verbs
    at(sessionAt(v, `&peek=call:${id}`), <OverviewBody view={v} />);
    const again = screen.getAllByRole('dialog', { name: 'Answer lookup_order' }).at(-1)!;
    expect(within(again).getByText(ANSWERED_WORDS)).toBeTruthy();
    expect(within(again).queryByRole('button', { name: 'Approve' })).toBeNull();
    expect(within(again).queryByRole('button', { name: 'Deny' })).toBeNull();
  });
});

describe('the actor\'s bar', () => {
  const viewOf = (): SessionActorView => {
    const o = sessionOverviewView();
    return actorViewOf(o, ledgerViewOf(o), 'lookup-order')!;
  };
  it('says the words in place of the verbs after an accepted answer; the needs list keeps the call', async () => {
    const view = viewOf();
    const { container } = at(`/apps/${view.head.app}/sessions/${view.head.id}/topology/actors/lookup-order?source=mock`, <ActorBody view={view} />);
    const bar = () => within(container.ownerDocument.body).getByRole('group', { name: 'Actor actions' });
    fireEvent.click(within(bar()).getByRole('button', { name: 'Approve' }));
    expect((await within(bar()).findByRole('status')).textContent).toBe(ANSWERED_WORDS);
    expect(within(bar()).queryAllByRole('button')).toEqual([]);
    expect(within(screen.getByRole('region', { name: 'Needs me' })).getByText('lookup_order')).toBeTruthy();
  });
  it('`state: "answered"` served: the words, and not counted as waiting', () => {
    const view = viewOf();
    const served = { ...view, needs: view.needs!.map((n) => (n.kind === 'held' ? { ...n, state: 'answered' as const } : n)) };
    at(`/apps/${view.head.app}/sessions/${view.head.id}/topology/actors/lookup-order?source=mock`, <ActorBody view={served} />);
    expect(within(screen.getByRole('group', { name: 'Actor actions' })).getByText(ANSWERED_WORDS)).toBeTruthy();
    expect(screen.getByText('0 waiting')).toBeTruthy();
  });
});

describe('the app\'s Operations', () => {
  const heldRow = (v: AppOverviewView) => {
    const item = heldOf(v.needsMe)[0]!;
    return within(screen.getByRole('region', { name: 'Needs me' })).getByText(item.call).closest('li')!;
  };
  it('after an accepted answer the row says the words and has no buttons; a read that drops the call clears it', async () => {
    const v = appOverviewView();
    const item = heldOf(v.needsMe)[0] as Held & { session: { id: string } };
    const page = at(`/apps/${v.head.name}?source=mock`, <AppOperationsBody view={v} />);
    fireEvent.click(within(heldRow(v)).getByRole('button', { name: 'Approve' }));
    expect((await within(heldRow(v)).findByRole('status')).textContent).toBe(ANSWERED_WORDS);
    expect(buttons(heldRow(v))).toEqual([]);
    expect(isAnswered(v.head.name, item.session.id, item.callId)).toBe(true);
    page.again(<AppOperationsBody view={{ ...v, needsMe: v.needsMe.filter((n) => n !== item) }} />);
    await waitFor(() => expect(isAnswered(v.head.name, item.session.id, item.callId)).toBe(false));
  });
  it('`state: "answered"` served: the words, no verbs', () => {
    const v = appOverviewView();
    const served = { ...v, needsMe: v.needsMe.map((n) => (n.kind === 'held' ? { ...n, state: 'answered' as const } : n)) };
    at(`/apps/${v.head.name}?source=mock`, <AppOperationsBody view={served} />);
    expect(buttons(heldRow(v))).toEqual([]);
    expect(within(heldRow(v)).getByText(ANSWERED_WORDS)).toBeTruthy();
  });
});

describe('the wire\'s state', () => {
  const wire = (state?: 'waiting' | 'answered'): WireNeed => ({ kind: 'held', agent: 'a1', actor: 'triage', call_id: 'c1', tool: 'refund', reason: 'approval', may_answer: true, routes: {}, ...(state ? { state } : {}) });
  it('is mapped through, and absent is waiting', () => {
    expect((needOf(wire('answered')) as Held).state).toBe('answered');
    expect((needOf(wire('waiting')) as Held).state).toBe('waiting');
    expect((needOf(wire()) as Held).state).toBeUndefined();
  });
});
