// An actor's page as an operator meets it: on the mock, the session's head
// (the eyebrow `Session · Actor`, the actor's verbs in its bar), the actor's
// title row, the cards, needs me for a held and a parked actor, the State
// blocks, the recent steps in the Ledger's words, the state document behind
// its disclosure; the answer drawer by ?peek=call:; on the API source, the
// actor's view a real node sent; and the Topology's drawer still reading the actor's parts.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import porto from '../../../data/api/__fixtures__/view-actor-porto.json';
import marketStock from '../../../data/api/__fixtures__/market-day-actor-stock.json';
import { sessionActorOf } from '../../../data/api/actor';
import type { WireSessionActorView } from '../../../data/api/journalWire';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { Actor, ActorBody } from '../Actor';
import { TopologyBody } from '../Topology';
import { liveMock, resetLiveMocks, sessionOverviewView, tick } from '../../../data/mock/session';
import { ledgerViewOf, resetLedgerMocks, tickLedger } from '../../../data/mock/ledger';
import { actorViewOf, topologyViewOf } from '../../../data/mock/topology';
import { SESSION } from '../../../story/pages/session-fixture';

import type { SessionActorRead, SessionActorView } from '../../../data/topologyViews';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

const overview = () => sessionOverviewView();
const viewOf = (name: string) => actorViewOf(overview(), ledgerViewOf(overview()), name)!;

/** lookup-order parked on its cap: the held call gone, a park in its place. */
function parked(): SessionActorView {
  const v = viewOf('lookup-order');
  return {
    ...v,
    actor: { ...v.actor, tone: 'warn', state: 'Parked', needs: 'park' },
    needs: [{ kind: 'park', actor: 'lookup-order', lane: v.actor.lane, reason: 'cap reached: its subtree\'s $0.0200', since: v.asOf, routes: { unpark: 'agent.unpark', caps: 'caps.set' } }],
  };
}

function renderView(view: SessionActorView | SessionActorRead, search = '') {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.app}/sessions/${view.head.id}/topology/actors/${view.actor.name}${search}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><ActorBody view={view} /></Router></QueryClientProvider>);
}

function renderAt(name: string, search: string) {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${SESSION.app}/sessions/${SESSION.id}/topology/actors/${name}${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><Actor app={SESSION.app} id={SESSION.id} name={name} /></Router>
    </QueryClientProvider>,
  );
}

describe('the actor\'s page on the mock', () => {
  beforeEach(() => { resetLiveMocks(); resetLedgerMocks(); });
  afterEach(() => vi.restoreAllMocks());

  it('the head is the session\'s, its eyebrow `Session · Actor`, its bar the held call\'s verbs, Approve the primary; nothing destructive', async () => {
    renderAt('lookup-order', '?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const header = title.closest('header')!;
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session · Actor');
    const bar = within(header).getByRole('group', { name: 'Actor actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Approve', 'Deny', 'Answer…']);
    expect(within(bar).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
    expect(within(header).queryByRole('button', { name: 'Terminate' })).toBeNull();
  });

  it('the head\'s accent is the actor page\'s own cyanotype plate, decorative: hidden, no image of its own, never a link', () => {
    const { container } = renderView(viewOf('lookup-order'));
    const header = container.querySelector('header')!;
    const plate = header.querySelector('[data-plate]')!;
    expect(plate.getAttribute('data-plate')).toBe('punctaria-plantaginea');
    expect(plate.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(plate.querySelector('img')).toBeNull();
    expect(plate.closest('a')).toBeNull();
    expect(within(header).queryByRole('img')).toBeNull();
  });

  it('Deny answers the held call through call.answer ({approved: false}; the mock logs the route)', async () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(viewOf('lookup-order'));
    fireEvent.click(screen.getByRole('button', { name: 'Deny' }));
    await waitFor(() => expect(log).toHaveBeenCalledWith('[console] mock → call.answer', { app: SESSION.app, session: SESSION.id, call_id: 'call_7f3a20', approved: false }));
  });

  it('the title row: its kind, its name with its lane, its state and needs-me mark, what it says, its address', () => {
    renderView(viewOf('lookup-order'));
    const row = screen.getByRole('region', { name: 'The actor' });
    expect(within(row).getByRole('heading', { level: 2 }).textContent).toBe('lookup-order');
    expect(within(row).getByRole('img', { name: 'actor' })).toBeTruthy();
    expect(within(row).getByText('Waiting on approval')).toBeTruthy();
    expect(row.querySelector('[data-needs="held"]')).not.toBeNull();
    expect(within(row).getByText('waiting for approval to trace A-20481')).toBeTruthy();
    expect(within(row).getByText('d862e5db')).toBeTruthy();
    expect(within(row).getByText('urn:arbor:support:r2:lookup-order')).toBeTruthy();
    expect(within(row).getByRole('link', { name: 'front' }).getAttribute('href')).toMatch(/\/topology\/actors\/front$/);
  });

  it('the cards: spent of its own cap with its series, steps with its core, inbox, outbox, tokens, calls', () => {
    renderView(viewOf('front'));
    const grid = screen.getByRole('region', { name: 'Figures' });
    const names = Array.from(grid.querySelectorAll('[aria-label]'), (e) => e.getAttribute('aria-label')).filter((l) => ['Spent of cap', 'Steps', 'Inbox', 'Outbox', 'Tokens', 'Calls'].includes(l!));
    expect(names).toEqual(['Spent of cap', 'Steps', 'Inbox', 'Outbox', 'Tokens', 'Calls']);
    const spent = within(grid).getByRole('region', { name: 'Spent of cap' });
    expect(spent.textContent).toMatch(/\$0\.0012.*of the session's \$0\.1000/);
    expect(spent.textContent).toMatch(/\$0\.0023 with its children/);
    expect(within(spent).getByRole('img', { name: 'its spend over its 23 steps' })).toBeTruthy();
    expect(within(grid).getByRole('img', { name: '23 steps' })).toBeTruthy();
    expect(within(grid).getByRole('region', { name: 'Inbox' }).textContent).toMatch(/1waiting.*user_msg 1 · refuses employee/);
    expect(within(grid).getByRole('region', { name: 'Outbox' }).textContent).toMatch(/14sent.*1 pending/);
    expect(within(grid).getByRole('region', { name: 'Tokens' }).textContent).toMatch(/12\s000in1\s800 out/);
    // a subtree cap: the inclusive spend read against it
    renderView(viewOf('lookup-order'));
    expect(screen.getAllByRole('region', { name: 'Spent of cap' })[1]!.textContent).toMatch(/of its subtree's \$0\.0200/);
  });

  it('needs me for a held actor: the call, its prompt, its step, who is asked, its deadline; no verbs in the row', () => {
    renderView(viewOf('lookup-order'));
    const needs = screen.getByRole('region', { name: 'Needs me' });
    const item = within(needs).getAllByRole('listitem');
    expect(item).toHaveLength(1);
    expect(item[0]!.getAttribute('data-kind')).toBe('held');
    expect(within(item[0]!).getByText('lookup_order')).toBeTruthy();
    expect(within(item[0]!).getByText(/may I ask the carrier/)).toBeTruthy();
    expect(item[0]!.textContent).toMatch(/asked of the operators/);
    expect(item[0]!.querySelector('time[data-soon]')).not.toBeNull();
    expect(within(needs).queryAllByRole('button')).toEqual([]);
  });

  it('needs me for a parked actor: the park\'s reason, and Unpark and Raise cap in the bar', () => {
    const log = vi.spyOn(console, 'info').mockImplementation(() => {});
    renderView(parked());
    const needs = screen.getByRole('region', { name: 'Needs me' });
    expect(within(needs).getByText('Parked')).toBeTruthy();
    expect(within(needs).getByText(/cap reached/)).toBeTruthy();
    const bar = screen.getByRole('group', { name: 'Actor actions' });
    expect(within(bar).getAllByRole('button').map((b) => b.textContent)).toEqual(['Unpark', 'Raise cap']);
    fireEvent.click(within(bar).getByRole('button', { name: 'Unpark' }));
    expect(log).toHaveBeenCalledWith('[console] unpark → agent.unpark', expect.objectContaining({ actor: 'lookup-order' }));
  });

  it('nothing waiting: no needs-me block and no bar', () => {
    renderView(viewOf('triage'));
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    expect(screen.queryByRole('group', { name: 'Actor actions' })).toBeNull();
  });

  it('?peek=call:<id> opens the Overview\'s answer drawer for the call it holds; Answer… opens it', () => {
    renderView(viewOf('lookup-order'), '?peek=call:call_7f3a20');
    const drawer = screen.getByRole('dialog', { name: 'Answer lookup_order' });
    // an approval: Approve and Deny with a note, not a result
    expect(within(drawer).getByRole('button', { name: 'Approve' })).toBeTruthy();
    expect(within(drawer).getByRole('textbox', { name: 'Note' })).toBeTruthy();
  });

  it('the State blocks: says, history, budget, lifetime, claim, bindings, inbox, outbox, memory', () => {
    renderView(viewOf('front'));
    const state = screen.getByRole('region', { name: 'State' });
    const blocks = Array.from(state.querySelectorAll('h3'), (h) => h.textContent);
    expect(blocks).toEqual(['Says', 'History', 'Budget', 'Lifetime', 'Claim', 'Bindings', 'Inbox', 'Outbox', 'Memory']);
    const facts = (name: string) => Object.fromEntries(Array.from(within(state).getByRole('region', { name }).querySelectorAll('dl > div'), (d) => [d.querySelector('dt')!.textContent, d.querySelector('dd')!.textContent]));
    // the status line is the title row's, so Says keeps the rest
    expect(facts('Says')).toEqual({ Task: 'answers the customer and hands the work out', Phase: 'answering', 'Waiting on': 'lookup-order', Refused: '2 messages, the last from employee' });
    expect(facts('Budget')).toMatchObject({ Mode: 'normal', 'Its own': 'no cap of its own', Session: '$0.0023 of $0.1000 · conserve at $0.0700 · wrap up at $0.0900' });
    expect(facts('Lifetime')).toMatchObject({ 'Wakes on': 'each message, one at a time', 'Retry wakes': '5 on a provider outage', Ends: 'no hard end' });
    expect(facts('Claim')).toMatchObject({ Node: 'east-1 · holds it now', Turn: 'turn 5' });
    expect(facts('Bindings')).toMatchObject({ Parent: 'none; a root', Children: 'triagelookup-orderdraft-reply' });
    const edges = within(state).getByRole('list', { name: 'Edges' });
    expect(Array.from(edges.querySelectorAll('li'), (li) => li.textContent)).toEqual(['front→archivistpeer binding@root:archivist', 'archivist→frontsubscribes tooutbox']);
    const inbox = within(state).getByRole('region', { name: 'Inbox' });
    expect(within(inbox).getByRole('list', { name: 'Waiting' }).textContent).toMatch(/user_msgfrom Ana/);
    expect(facts('Inbox')).toMatchObject({ Refuses: 'employee at the door' });
    expect(within(state).getByRole('list', { name: 'Pending' }).textContent).toMatch(/wake.*to itself.*pending, wakes in 10m/);
  });

  it('a scheduled message reads as scheduled, with its due time; memory lists its notes with their steps', () => {
    renderView(viewOf('draft-reply'));
    expect(screen.getByRole('list', { name: 'Waiting' }).textContent).toMatch(/wake.*scheduled, due in 5m/);
    renderView(viewOf('triage'));
    const memory = screen.getAllByRole('region', { name: 'Memory' })[1]!;
    expect(within(memory).getByText('Ana wants email updates on A-20481')).toBeTruthy();
    expect(within(memory).getByRole('link', { name: 'step 33' }).getAttribute('href')).toMatch(/\/ledger\?step=33$/);
  });

  it('recent steps: its last twenty, newest first, in the Ledger\'s words, each to its step', () => {
    renderView(viewOf('front'));
    const recent = screen.getByRole('region', { name: 'Recent steps' });
    const rows = within(recent).getAllByRole('listitem').filter((li) => li.hasAttribute('data-step'));
    expect(rows).toHaveLength(20);
    expect(rows[0]!.getAttribute('data-step')).toBe('36');
    expect(rows[19]!.getAttribute('data-step')).toBe('6');
    expect(within(rows[0]!).getByRole('link', { name: 'step 36' }).getAttribute('href')).toMatch(/\/ledger\?step=36$/);
    expect(rows[0]!.textContent).toMatch(/repliedconsumed child_report from triage · replied/);
    const step23 = rows.find((r) => r.getAttribute('data-step') === '23')!;
    expect(within(step23).getByRole('img', { name: /^refusal:/ })).toBeTruthy();
    expect(within(recent).getByRole('link', { name: 'the last 20 of 23; all in the Ledger' }).getAttribute('href')).toMatch(/\/ledger\?actor=front$/);
  });

  it('the held step reads as held, its mark in the row', () => {
    renderView(viewOf('lookup-order'));
    const row = screen.getByRole('region', { name: 'Recent steps' }).querySelector('[data-step="20"]')!;
    expect(row.textContent).toMatch(/heldcalled lookup_order \(held\)/);
    expect(row.querySelector('[data-mark="held"]')).not.toBeNull();
  });

  it('the state document: behind a disclosure, read-only, mounted when opened', () => {
    renderView(viewOf('lookup-order'));
    const doc = screen.getByText('State document').closest('details')!;
    expect(doc.open).toBe(false);
    expect(doc.textContent).toMatch(/at step 20 · written by release 0\.1\.0-dev\.1/);
    expect(within(doc).queryByRole('textbox')).toBeNull();
    doc.open = true;
    fireEvent(doc, new Event('toggle'));
    const box = within(doc).getByRole('textbox') as HTMLTextAreaElement;
    expect(JSON.parse(box.value)).toEqual({ order: 'A-20481', turn: 1, customer: 'c_1042', waiting: 'lookup_order' });
    expect(box.readOnly).toBe(true);
  });

  it('a pending retry is its state, its cause under the line', () => {
    const rnd = () => 0.99;
    const m = tick(liveMock(SESSION.id, 0, rnd), 9_000, rnd);
    renderView(actorViewOf(m.view, tickLedger(undefined, m.view), 'triage')!);
    const row = screen.getByRole('region', { name: 'The actor' });
    expect(row.querySelector('[data-retry="pending"]')!.textContent).toBe('Retrying 1 of 5 · in 11s');
    expect(within(row).getByText('the model is unavailable: the provider answered 503')).toBeTruthy();
  });
});

describe('the actor\'s page on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the actor\'s view, one read: what it says, its parent, its claim and lifetime, its recent steps, who it talked with; no memory it did not read', async () => {
    const paths: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      paths.push(new URL(String(input instanceof Request ? input.url : input), 'http://console.test').pathname);
      return new Response(JSON.stringify(porto), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    renderAt('porto-climate', '?source=api');
    expect(await screen.findByText('Find average spring climate conditions for Porto')).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    const recent = screen.getByRole('region', { name: 'Recent steps' });
    expect(recent.querySelectorAll('[data-step]').length).toBe(2);
    expect(screen.getByRole('region', { name: 'Claim' })).toBeTruthy();
    expect(screen.getByText('retried, up to 3 times')).toBeTruthy();
    expect(screen.queryByRole('region', { name: 'Memory' })).toBeNull();
    // the parts are laid out by the inline row's gap, not by spaces
    expect(screen.getByLabelText('Correspondents').textContent).toBe('sent tofront2·heard fromfront1');
    expect(within(screen.getByLabelText('Correspondents')).getAllByRole('link', { name: 'front' })).toHaveLength(2);
    expect(paths.every((p) => p.endsWith('/view/topology/actors/porto-climate'))).toBe(true);
  });
});

describe('the Topology\'s drawer reads the actor\'s parts', () => {
  it('still opens on ?peek=actor:<name> with its above-the-fold and Open page to the actor\'s page', () => {
    const v = topologyViewOf(overview());
    const { hook, searchHook } = memoryLocation({ path: `/apps/${v.head.app}/sessions/${v.head.id}/topology?peek=actor:lookup-order` });
    render(<Router hook={hook} searchHook={searchHook}><TopologyBody view={v} /></Router>);
    const drawer = screen.getByRole('dialog', { name: 'lookup-order' });
    expect(within(drawer).getByRole('link', { name: 'Open page' }).getAttribute('href')).toMatch(/\/topology\/actors\/lookup-order$/);
    expect(within(drawer).getByRole('region', { name: 'Says' })).toBeTruthy();
    expect(drawer.querySelector('[data-needs="held"]')).not.toBeNull();
  });
});

describe('the actor\'s refs', () => {
  beforeEach(() => { resetLiveMocks(); resetLedgerMocks(); });

  it('the claim\'s node is an EntityRef to Nodes with ?node=', async () => {
    renderAt('lookup-order', '?source=mock');
    await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const ref = document.querySelector('a[data-kind="node"]')!;
    expect(ref.getAttribute('href')).toMatch(new RegExp(`/nodes\\?node=${ref.textContent}$`));
  });
});

describe('an actor whose steps are older than the view\'s tail (market-day\'s stock, 9 steps)', () => {
  it('says when its last turn ran, never "no steps yet"', () => {
    const v = sessionActorOf(marketStock as unknown as WireSessionActorView);
    expect(v.actor.lastStep).toBeUndefined();
    renderView(v);
    const steps = screen.getByRole('region', { name: 'Steps' });
    expect(steps.textContent).not.toMatch(/no steps/);
    expect(steps.textContent).toMatch(/last turn/);
  });
});
