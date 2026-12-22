// The session's Chat as an operator meets it: on the mock, the session's head
// (the eyebrow naming the page, Add a tile its one verb), the board (one
// conversation tile per exposed root by default, the tile set the URL's), a
// conversation tile's transcript (the participants' messages and the root's
// replies, quiet lines, each to its step), the composer (Join as a role on a
// development node, the door's refusal said, Post through roots.post), an
// actor tile's two columns, the add drawer, an item's drawer, the new-items
// pill; on the API source, the node's view/chat drawn.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import heldChatJson from '../../../data/api/__fixtures__/view-chat-held.json';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { Chat, ChatBody } from '../Chat';
import { joinAudience, parseTiles, payloadLine, serializeTiles, tileWords } from '../ChatWords';
import { liveMock, resetLiveMocks, sessionOverviewView, tick } from '../../../data/mock/session';
import { ledgerViewOf, resetLedgerMocks, tickLedger, type Spec } from '../../../data/mock/ledger';
import { chatViewOf, resetChatMocks, tickChat } from '../../../data/mock/chat';
import { SESSION } from '../../../story/pages/session-fixture';
import type { SessionChatView } from '../../../data/chatViews';
import { forgetActing } from '../../../console/identity';
import { getActingToken } from '../../../../infra/token';

const qc = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
function wrap(path: string, child: React.ReactNode, client = qc()) {
  if (`${window.location.pathname}${window.location.search}` !== path) window.history.replaceState(null, '', path);
  return (
    <QueryClientProvider client={client}>
      <Router>{child}</Router>
    </QueryClientProvider>
  );
}

const path = (search = '') => `/apps/${SESSION.app}/sessions/${SESSION.id}/chat${search}`;
const view = () => { const o = sessionOverviewView(); return chatViewOf(ledgerViewOf(o), o); };
const renderView = (v: SessionChatView, search = '') => render(wrap(path(search), <ChatBody view={v} />));
const board = () => screen.getByRole('region', { name: 'Board' });
const tiles = () => within(board()).queryAllByRole('region').filter((r) => r.hasAttribute('data-tile'));
const tileNames = () => tiles().map((t) => t.getAttribute('aria-label'));

describe('the board in the URL', () => {
  const v = view();
  it('absent is one conversation tile per exposed root; tokens name roots and actors; the rest are dropped', () => {
    expect(parseTiles(null, v)).toEqual([{ kind: 'root', name: 'front' }]);
    expect(parseTiles('root:front,actor:triage,inbox:nobody,root:triage,outbox:archivist', v)).toEqual([
      { kind: 'root', name: 'front' }, { kind: 'actor', name: 'triage' }, { kind: 'outbox', name: 'archivist' },
    ]);
    expect(parseTiles('none', v)).toEqual([]);
  });
  it('the default leaves the key out; an empty board is none', () => {
    expect(serializeTiles([{ kind: 'root', name: 'front' }], v)).toBeNull();
    expect(serializeTiles([], v)).toBe('none');
    expect(serializeTiles([{ kind: 'inbox', name: 'triage' }], v)).toBe('inbox:triage');
  });
  it('words', () => {
    expect(tileWords({ kind: 'outbox', name: 'triage' })).toBe('outbox of triage');
    expect(payloadLine({ request: 'support', from: 'front' })).toBe('request: "support", from: "front"');
  });
});

describe('Chat on the mock', () => {
  beforeEach(() => {
    resetLiveMocks();
    resetLedgerMocks();
    resetChatMocks();
    forgetActing();
    try { window.localStorage.clear(); } catch { /* storage off */ }
  });
  afterEach(() => forgetActing());

  it('the head is the session\'s: the eyebrow naming the page, its one verb Add a tile', async () => {
    render(wrap(path('?source=mock'), <Chat app={SESSION.app} id={SESSION.id} />));
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Chat');
    const bar = within(header).getByRole('group', { name: 'Board actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Add a tile']);
  });

  it('the default board: front\'s conversation, its participants with presence, then the add slot', () => {
    renderView(view());
    expect(tileNames()).toEqual(['front · root conversation']);
    const tile = tiles()[0]!;
    expect(within(tile).getByRole('img', { name: /15 participants, 2 active/ })).toBeTruthy();
    expect(within(board()).getByRole('button', { name: /Add a tile/ })).toBeTruthy();
  });

  it('a conversation tile: Ana\'s messages and front\'s replies, the held call and the refusal as quiet lines, each to its step', () => {
    renderView(view());
    const list = within(tiles()[0]!).getByRole('list', { name: "front's conversation" });
    const said = list.querySelector<HTMLElement>('[data-item="s4:in0"]')!;
    expect(within(said).getByText('Ana')).toBeTruthy();
    expect(within(said).getByText('customer')).toBeTruthy();
    expect(within(said).getByText(/my order from Tuesday/)).toBeTruthy();
    expect(within(said).getByRole('link', { name: 'step 4' }).getAttribute('href')).toMatch(/\/ledger\?step=4$/);
    expect(list.querySelector('[data-item="s4:out0"]')!.textContent).toMatch(/Sorry to hear that, Ana/);
    const held = list.querySelector<HTMLElement>('[data-what="held"]')!;
    expect(held.textContent).toMatch(/waiting on approval: lookup-order asked to call lookup_order/);
    expect(list.querySelector('[data-what="refused"]')!.textContent).toMatch(/Tim \(employee\) was turned away: front refuses employee at its door/);
    expect(list.querySelector('[data-what="joined"]')!.textContent).toMatch(/Ana joined as customer/);
    expect(within(list.querySelector<HTMLElement>('[data-item="s9:in0"]')!).getByText('receipt-A-20481.pdf')).toBeTruthy();
  });

  it('the composer on a development node: who it posts as and the door\'s refusal said before typing; Join as a role acts as it and joins; Post goes through roots.post', async () => {
    const info = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(view());
    const tile = tiles()[0]!;
    // the operator (the mock's employee) is refused at front's door, and the foot says so before anyone types
    expect(await within(tile).findByText('front refuses employee at its door: a post as local will bounce.')).toBeTruthy();
    expect(within(tile).getAllByRole('button', { name: /^Join front as / }).map((b) => b.textContent)).toEqual(['customer', 'employee']);
    fireEvent.click(within(tile).getByRole('button', { name: 'Join front as customer' }));
    // the node mints the role's identity (dev-customer, as domain.DevSubjectOf makes it), the console acts as it, and it joins
    await waitFor(() => expect(info).toHaveBeenCalledWith('[console] mock → participants.join', { app: SESSION.app, session: SESSION.id, role: 'customer', entered: 'self', subject: 'dev-customer', audience: 'customer' }));
    expect(await within(tile).findByText('posts as customer · customer')).toBeTruthy();
    expect(getActingToken()).toBe(''); // the mock mints nothing: no token is held
    const box = within(tile).getByRole('textbox', { name: 'Message to front' });
    fireEvent.change(box, { target: { value: 'Where is it now?' } });
    fireEvent.click(within(tile).getByRole('button', { name: 'Post' }));
    await waitFor(() => expect(info).toHaveBeenCalledWith('[console] mock → roots.post', { app: SESSION.app, session: SESSION.id, root: 'front', text: 'Where is it now?' }));
    await waitFor(() => expect((box as HTMLInputElement).value).toBe(''));
    info.mockRestore();
  });

  it('outside dev mode the foot says who posts and that the operator watches', () => {
    const v = { ...view(), dev: { on: false, actAs: [] } };
    renderView(v);
    const tile = tiles()[0]!;
    expect(within(tile).queryByRole('textbox')).toBeNull();
    expect(within(tile).getByText('Customers post here; you watch (front refuses employee at its door).')).toBeTruthy();
  });

  it('an actor tile: its inbox and outbox in two columns', () => {
    renderView(view(), '?tiles=actor:triage');
    expect(tileNames()).toEqual(['triage · inbox and outbox of triage']);
    const tile = tiles()[0]!;
    const inbox = within(tile).getByRole('list', { name: "triage's inbox" });
    expect(Array.from(inbox.querySelectorAll('[data-item]')).map((li) => li.getAttribute('data-item'))).toEqual(['s3:in0', 's7:in0', 's33:in0']);
    expect(inbox.textContent).toMatch(/request: "order not arrived"/);
    const outbox = within(tile).getByRole('list', { name: "triage's outbox" });
    expect(outbox.textContent).toMatch(/called classify_intent/);
    expect(outbox.textContent).toMatch(/child_report/);
  });

  it('tiles are removed and arranged, the URL keeping the board', () => {
    renderView(view(), '?tiles=root:front,inbox:triage,outbox:front');
    expect(tileNames()).toEqual(['front · root conversation', 'triage · inbox of triage', 'front · outbox of front']);
    fireEvent.click(within(tiles()[2]!).getByRole('button', { name: 'Move earlier' }));
    expect(new URLSearchParams(window.location.search).get('tiles')).toBe('root:front,outbox:front,inbox:triage');
    expect(tileNames()[1]).toBe('front · outbox of front');
    fireEvent.click(within(tiles()[0]!).getByRole('button', { name: 'Remove tile' }));
    expect(tileNames()).toEqual(['front · outbox of front', 'triage · inbox of triage']);
    fireEvent.click(within(tiles()[0]!).getByRole('button', { name: 'Remove tile' }));
    fireEvent.click(within(tiles()[0]!).getByRole('button', { name: 'Remove tile' }));
    expect(new URLSearchParams(window.location.search).get('tiles')).toBe('none');
    expect(within(board()).getByRole('button', { name: /The board is empty/ })).toBeTruthy();
  });

  it('Add a tile: a drawer to pick an actor and which side, or a root and the role', () => {
    renderView(view());
    fireEvent.click(within(board()).getByRole('button', { name: /Add a tile/ }));
    const drawer = screen.getByRole('dialog', { name: 'Add a tile' });
    fireEvent.click(within(drawer).getByRole('radio', { name: 'An actor' }));
    fireEvent.click(within(drawer).getByRole('radio', { name: 'Outbox' }));
    fireEvent.click(within(within(drawer).getByRole('list', { name: 'Actors' })).getByRole('button', { name: /lookup-order/ }));
    // the pick is a choice; the foot's Add tile adds it
    fireEvent.click(within(drawer.querySelector('footer')!).getByRole('button', { name: 'Add tile' }));
    expect(new URLSearchParams(window.location.search).get('tiles')).toBe('root:front,outbox:lookup-order');
    expect(screen.queryByRole('dialog', { name: 'Add a tile' })).toBeNull();
    expect(tileNames()[1]).toBe('lookup-order · outbox of lookup-order');
  });

  it('an item opens its drawer: who, to whom, the step, the payload read-only', () => {
    renderView(view(), '?peek=item:s7:in0');
    const drawer = screen.getByRole('dialog', { name: 'handoff message' });
    expect(within(drawer).getByRole('link', { name: 'Open step 7' }).getAttribute('href')).toMatch(/\/ledger\?step=7$/);
    const payload = within(drawer).getByRole('textbox', { name: 'Payload' }) as HTMLTextAreaElement;
    expect(payload.readOnly).toBe(true);
    expect(payload.value).toMatch(/"customer": "Ana"/);
  });

  it('new messages while scrolled up raise the tile\'s pill; at the end they follow', () => {
    const rnd = () => 0.5;
    const m0 = liveMock(SESSION.id, 0, rnd);
    const store = new Map<number, Spec>();
    const l0 = tickLedger(undefined, m0.view, store);
    const v0 = tickChat(undefined, l0, m0.view, store);
    const r = renderView(v0);
    const box = tiles()[0]!.querySelector<HTMLElement>('[data-scroll]')!;
    Object.defineProperty(box, 'scrollHeight', { configurable: true, value: 2000 });
    Object.defineProperty(box, 'clientHeight', { configurable: true, value: 400 });
    box.scrollTop = 200;
    fireEvent.scroll(box);
    const m1 = tick(m0, 20_000, rnd);
    const v1 = tickChat(v0, tickLedger(l0, m1.view, store), m1.view, store);
    const added = v1.conversations[0]!.items.length - v0.conversations[0]!.items.length;
    expect(added).toBeGreaterThan(0);
    r.rerender(wrap(path(), <ChatBody view={v1} />));
    const pill = within(tiles()[0]!).getByRole('button', { name: `${added} new` });
    fireEvent.click(pill);
    expect(box.scrollTop).toBe(2000);
    expect(within(tiles()[0]!).queryByRole('button', { name: /new$/ })).toBeNull();
  });
});

describe('Chat on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/chat and draws the board on it: the root\'s tile, the customer\'s messages, its participant', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(heldChatJson), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    render(wrap(path('?source=api'), <Chat app={SESSION.app} id={SESSION.id} />));
    await screen.findByRole('region', { name: 'Board' });
    expect(tiles().map((t) => t.getAttribute('data-tile'))).toEqual(['root']);
    expect(screen.getByText('Please refund order 8, it was $250')).toBeTruthy();
    expect(screen.getByRole('img', { name: '1 participants, 1 active' })).toBeTruthy();
    expect(screen.queryByText('Following')).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('the held call is the call_waiting row, said as the hold in the actor\'s stream', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(heldChatJson), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    render(wrap(path('?source=api&tiles=outbox:front'), <Chat app={SESSION.app} id={SESSION.id} />));
    const outbox = await screen.findByRole('list', { name: "front's outbox" });
    const held = outbox.querySelector<HTMLElement>('[data-what="held"]')!;
    expect(held.textContent).toMatch(/waiting on approval: front asked to call refund/);
    expect(screen.queryByRole('alert')).toBeNull();
  });
});

describe('Join as', () => {
  it('mints the first audience a development token can carry: never a reserved one, never an admit with attributes', () => {
    // as a live node serves a role open to anonymous callers
    expect(joinAudience(['anonymous', 'customer', 'service'])).toBe('customer');
    expect(joinAudience(['employee'])).toBe('employee');
    expect(joinAudience(['tier is gold', 'customer'])).toBe('customer');
    expect(joinAudience(['anonymous', 'service', 'authenticated'])).toBeUndefined();
  });
});
