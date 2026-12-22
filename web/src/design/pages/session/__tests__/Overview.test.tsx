// The session's Overview as an operator meets it: on the mock, the head, the
// band of cards (the session's card and the three figures), what needs me and
// the mini topology; on the API source, the view's refusal as the error state;
// the answer drawer by its ?peek=.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import heldOverviewJson from '../../../data/api/__fixtures__/session-overview-held.json';
import marketOverview from '../../../data/api/__fixtures__/market-day-overview.json';
import { sessionOverviewOf } from '../../../data/api/session';
import type { WireSessionOverview } from '../../../data/api/wire';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

// Monaco needs workers and a canvas jsdom lacks: its chunk fails here as it would in a browser that cannot load it, and JsonInput keeps its plain editor.
vi.mock('../../../editor/MonacoJson', () => ({ default: () => { throw new Error('no Monaco in jsdom'); } }));
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { sessionWrites } from '../../../data/sessionWrites';
import { Overview, OverviewBody } from '../Overview';
import { resetLiveMocks, sessionOverviewView, withRetry } from '../../../data/mock/session';
import { SESSION } from '../../../story/pages/session-fixture';
import type { SessionOverviewView } from '../../../data/views';

// a source an earlier test stored would be written into the address (data/source.ts), over this file's memory location: each test starts with none
beforeEach(() => { try { window.localStorage.removeItem('arbor.source'); } catch { /* storage off */ } });

const heldOverview = heldOverviewJson as unknown as WireSessionOverview;

function renderAt(search: string, id = SESSION.id, app = SESSION.app) {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${app}/sessions/${id}${search}` });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Router hook={hook} searchHook={searchHook}><Overview app={app} id={id} /></Router>
    </QueryClientProvider>,
  );
}

function renderView(view: SessionOverviewView) {
  const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.app}/sessions/${view.head.id}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><OverviewBody view={view} /></Router></QueryClientProvider>);
}


describe('Overview on the mock', () => {
  // the mock is live; each test reads it afresh, before its first event is due
  beforeEach(() => resetLiveMocks());

  it('renders the head: the label, the state, the fact line in words and the labels, and no figures', async () => {
    const { container } = renderAt('?source=mock');
    const title = await screen.findByRole('heading', { level: 1, name: 'support-main' });
    const header = title.closest('header')!;
    const head = within(header);
    expect(head.getByText('Running')).toBeTruthy();
    // the eyebrow names the kind above the name, and the id tag copies the whole id
    expect(title.parentElement!.previousElementSibling!.textContent).toBe('Session');
    expect(head.getByText('0ee431f0')).toBeTruthy();
    // each ref after its word, so nothing is a guess (the middots between the parts are the stylesheet's)
    const line = header.querySelector('p')!;
    expect(Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent))
      .toEqual(['support', 'revision r2', 'release 0.1.0-dev.1', 'ingress latest', 'partition default (many)', 'placed store-east', 'open 1m25s']);
    // the refs are links to their entities in the sentence's face, medium (values/EntityRef.tsx), the elapsed a plain fact; never the mono
    const refs = Array.from(line.querySelectorAll('a[data-weight="medium"]'), (v) => v.textContent);
    expect(refs).toEqual(['r2', '0.1.0-dev.1', 'latest', 'default', 'store-east']);
    expect(Array.from(line.querySelectorAll('a'), (a) => a.getAttribute('href')!.replace(/^.*\/ui/, ''))).toEqual(['/apps/support', '/apps/support/revisions/r2', '/apps/support/revisions/releases/0.1.0-dev.1', '/apps/support/deployments?ingress=latest', '/apps/support/sessions?partition=default', '/nodes?placement=store-east']);
    expect(Array.from(line.querySelectorAll('[class*="weight-medium"]'), (v) => v.textContent)).toEqual(['1m25s']);
    expect(line.querySelector('[class*="mono"]')).toBeNull();
    expect(container.querySelector('[class*="mono"]'), 'the mono class is visible to the check (the held call is mono)').not.toBeNull();
    // the title row is the name, the id and the state; Terminate is in the action bar under the labels
    const bar = head.getByRole('group', { name: 'Session actions' });
    expect(within(bar).getByRole('button', { name: 'Terminate' })).toBeTruthy();
    expect(title.parentElement!.querySelector('button')).toBeNull();
    // the accent: the Overview's own cyanotype plate (owner review 2026-11-10, in place of the Stand), decorative, never a link
    const plate = header.querySelector('[data-plate]')!;
    expect(plate.getAttribute('data-plate')).toBe('lygodium-volubile');
    expect(plate.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(plate.closest('a')).toBeNull();
    expect(head.queryByRole('img')).toBeNull();
    // a label tag: the name with its colon, then the value alone
    const labels = head.getByLabelText('Labels');
    const channel = Array.from(labels.children).find((t) => t.textContent?.startsWith('channel'))!;
    expect(Array.from(channel.children, (c) => c.textContent)).toEqual(['channel:', 'web']);
    expect(labels.textContent).toContain('order-status');
    expect(header.textContent).not.toContain('$0.0023');
    expect(header.textContent).not.toContain('waiting');
    expect(container.querySelector('aside')).toBeNull();
  });

  it('a live session\'s head has no replay tag and no ending line', () => {
    renderView(sessionOverviewView());
    const header = screen.getByRole('heading', { level: 1 }).closest('header')!;
    expect(header.textContent).not.toMatch(/replay/);
    expect(header.querySelectorAll('p')).toHaveLength(1);
  });

  it('a closed session (a second fixture, built here): its outcome is the state word in its tone, its summary quiet under the fact line', () => {
    const open = sessionOverviewView();
    const closed: SessionOverviewView = {
      ...open,
      head: { ...open.head, state: 'closed', outcome: { status: 'succeeded', reason: 'resolved', summary: 'Ana has her trace number and a delivery date.' } },
      needsMe: [],
    };
    const { unmount } = renderView(closed);
    let header = screen.getByRole('heading', { level: 1 }).closest('header')!;
    const state = within(header).getByText('Succeeded');
    expect(state.className).toMatch(/\bok\b|_ok_/);
    expect(within(header).queryByText('Closed')).toBeNull();
    const ending = within(header).getByText('Ana has her trace number and a delivery date.');
    expect(ending.className).toMatch(/tone-tertiary/);
    // under the fact line
    expect(header.querySelector('p')!.compareDocumentPosition(ending) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(header.textContent).toContain('was open');
    unmount();
    // no summary: the end reason in words; a failure in the bad tone
    renderView({ ...closed, head: { ...closed.head, outcome: { status: 'failed', reason: 'max_lifetime' } } });
    header = screen.getByRole('heading', { level: 1 }).closest('header')!;
    expect(within(header).getByText('Failed').className).toMatch(/bad/);
    expect(within(header).getByText('ended: max lifetime')).toBeTruthy();
  });

  it('a replay: a quiet tag after the state, and the fact line opens with the session it replays, a link to its step', () => {
    const v = sessionOverviewView('9a1b2c3d-0000-4000-8000-000000000000');
    renderView({ ...v, head: { ...v.head, kind: 'replay', replayOf: { session: SESSION.id, step: 20 } } });
    const title = screen.getByRole('heading', { level: 1 });
    const header = title.closest('header')!;
    const row = title.parentElement!;
    const tag = within(row).getByText('replay:').parentElement!;
    expect(tag.textContent).toBe('replay:of 0ee431f0@20');
    expect(row.lastElementChild).toBe(tag);
    const line = header.querySelector('p')!;
    const parts = Array.from(line.querySelectorAll(':scope > span > span > span'), (p) => p.textContent);
    expect(parts[0]).toBe('replay of 0ee431f0');
    expect(parts[1]).toBe('support');
    expect(within(line).getByRole('link', { name: '0ee431f0' }).getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}/ledger\\?step=20$`));
  });

  it('the band: the participants beside the metrics grid, spent of cap first, then steps and errors', async () => {
    renderAt('?source=mock');
    const band = await screen.findByRole('region', { name: 'Status' });
    const panels = within(band).getAllByRole('region');
    expect(panels.map((p) => p.getAttribute('aria-label'))).toEqual(['Participants', 'Metrics', 'Spent of cap', 'Steps', 'Errors']);
    const metrics = within(band).getByRole('region', { name: 'Metrics' });
    expect(within(metrics).getAllByRole('region').map((p) => p.getAttribute('aria-label'))).toEqual(['Spent of cap', 'Steps', 'Errors']);
    // the cards' sizes in the CardGrid: cost 2 × 2, steps and errors 1 × 1
    expect(Array.from(metrics.querySelectorAll('[data-cols]'), (c) => `${c.getAttribute('data-cols')}x${c.getAttribute('data-rows')}`)).toEqual(['2x2', '1x1', '1x1']);
    // cost is the exaggerated one: the xl figure
    expect(within(metrics).getByRole('region', { name: 'Spent of cap' }).querySelector('[class*="figure-xl"]')).not.toBeNull();
    const spent = within(band).getByRole('region', { name: 'Spent of cap' });
    expect(within(spent).getByText('$0.0023')).toBeTruthy();
    // the nearest cap by share used: 36 of 500 steps is nearer than $0.0023 of $0.1000 (spend.caps), so the money cap is the tooltip's
    expect(within(spent).getByText('of 500 steps').getAttribute('data-cap')).toBe('steps');
    // the mode is normal: no foot line
    expect(spent.textContent).not.toMatch(/conserving|wrapping up|exhausted/);
    expect(within(spent).getByRole('img', { name: /spend so far/ })).toBeTruthy();
    const steps = within(band).getByRole('region', { name: 'Steps' });
    expect(within(steps).getByText('36')).toBeTruthy();
    expect(within(steps).getByText('turn 5')).toBeTruthy();
    expect(within(steps).getByText(/^front at step 36 · last activity/).textContent).toBe('front at step 36 · last activity now');
    const errors = within(band).getByRole('region', { name: 'Errors' });
    expect(within(errors).getByText('1')).toBeTruthy();
    expect(within(errors).getByText('in the window')).toBeTruthy();
    expect(within(errors).getByRole('link', { name: 'graded by 2 evals' }).getAttribute('href')).toMatch(/\/quality$/);
    // elapsed, partition and placement are the fact line's, not the band's
    expect(within(band).queryByText('Elapsed')).toBeNull();
    expect(band.textContent).not.toContain('store-east');
  });

  it('the participants: the title and the count of all, then the seven most recently active, a row each on one line', async () => {
    renderAt('?source=mock');
    const card = await screen.findByRole('region', { name: 'Participants' });
    expect(within(card).getByRole('heading', { level: 2, name: 'Participants' }).nextElementSibling!.textContent).toBe('15');
    const rows = within(card).getAllByRole('listitem');
    expect(rows.map((r) => r.querySelector('[class*="weight-medium"]')!.textContent)).toEqual(['Richard', 'Tim', 'Preeti', 'James', 'Tanya', 'Ana', 'Marco']);
    const richard = rows[0]!;
    // the mark (its ring the presence, the state a word for assistive technology), the name, the audience quiet, → the seat, the time
    expect(within(richard).getByText('active')).toBeTruthy();
    expect(richard.querySelector('[data-presence]')!.textContent).toBe('R');
    // no status dot and no lane dot: the avatar is the row's one presence mark
    expect(richard.querySelectorAll('[data-presence]')).toHaveLength(1);
    expect(richard.querySelector('[class*="dot"]')).toBeNull();
    // the audience is a quiet word after the name, not a tag
    const audience = within(richard).getByText('customer');
    expect(audience.className).toMatch(/size-xs/);
    expect(audience.className).toMatch(/tone-tertiary/);
    expect(audience.closest('[class*="tag"]')).toBeNull();
    expect(within(richard).getByText('→')).toBeTruthy();
    // the seat's kind before its name: front is an instanced agent
    expect(within(richard).getByRole('img', { name: 'instanced agent' })).toBeTruthy();
    expect(within(richard).getByText('front')).toBeTruthy();
    expect(within(rows[1]!).getByRole('img', { name: 'agent' })).toBeTruthy();
    expect(within(richard).getByText('10m ago')).toBeTruthy();
    expect(within(rows[1]!).getByText('idle')).toBeTruthy();
    expect(within(rows[1]!).getByText('triage')).toBeTruthy();
  });

  it('the participants: the order is by last activity, not by the view\'s; the rest are a stack and +N, a link to Chat', () => {
    const view = sessionOverviewView();
    renderView({ ...view, participants: [...view.participants].reverse() });
    const card = screen.getByRole('region', { name: 'Participants' });
    expect(within(card).getAllByRole('listitem').map((r) => r.querySelector('[class*="weight-medium"]')!.textContent)).toEqual(['Richard', 'Tim', 'Preeti', 'James', 'Tanya', 'Ana', 'Marco']);
    const crowd = within(card).getByRole('link', { name: '8 more participants, in Chat' });
    expect(crowd.getAttribute('href')).toMatch(/\/chat$/);
    expect(within(crowd).getByText('+8')).toBeTruthy();
    // the stack draws the next five marks with their initials, by recency
    expect(Array.from(crowd.querySelectorAll('[aria-hidden="true"]'), (m) => m.textContent)).toEqual(['S', 'K', 'L', 'O', 'G']);
  });

  it('the participants: the mark is active while active and idle when not; five or fewer, no crowd line', () => {
    const view = sessionOverviewView();
    const few = view.participants.slice(0, 2).map((p, i) => ({ ...p, active: i === 0 }));
    renderView({ ...view, participants: few });
    const card = screen.getByRole('region', { name: 'Participants' });
    const [on, off] = within(card).getAllByRole('listitem');
    expect(on!.querySelector('[data-presence]')!.getAttribute('data-presence')).toBe('active');
    expect(off!.querySelector('[data-presence]')!.getAttribute('data-presence')).toBe('idle');
    expect(within(card).queryByRole('link')).toBeNull();
  });

  it('the participants: the operator\'s own row says "you" after the name; with no one, "no one has joined"', () => {
    const view = sessionOverviewView();
    const { unmount } = renderView({ ...view, participants: [{ ...view.participants[0]!, you: true }] });
    const row = within(screen.getByRole('region', { name: 'Participants' })).getByRole('listitem');
    const name = within(row).getByText('Richard');
    expect(name.nextElementSibling!.textContent).toBe('you');
    unmount();
    renderView({ ...view, participants: [] });
    const card = screen.getByRole('region', { name: 'Participants' });
    expect(within(card).getByText('no one has joined')).toBeTruthy();
    expect(within(card).queryByRole('list')).toBeNull();
  });

  it('needs me: on its surface with the held call and the failure while anything waits', async () => {
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    expect(needs.hasAttribute('data-waiting')).toBe(true);
    expect(within(needs).getByText('2 waiting')).toBeTruthy();
    expect(within(needs).getByText('lookup_order')).toBeTruthy();
    expect(within(needs).getByText(/step 20/)).toBeTruthy();
    expect(within(needs).getByRole('button', { name: 'Approve' })).toBeTruthy();
    expect(within(needs).getByRole('button', { name: 'Deny' })).toBeTruthy();
    expect(within(needs).getByText('model returned no tool call')).toBeTruthy();
    expect(within(needs).getByText(/at step 32/)).toBeTruthy();
    // a failure's verb is a button like the others, not a bare link
    expect(within(needs).getByRole('button', { name: 'Open step 32' })).toBeTruthy();
    // the only links are the refs (the actors, to their pages)
    expect(within(needs).getAllByRole('link').every((a) => a.getAttribute('data-kind') === 'actor')).toBe(true);
    // under the band
    const band = screen.getByRole('region', { name: 'Status' });
    expect(band.compareDocumentPosition(needs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('needs me: one anatomy for every kind, its icon, its word, what it is and its verbs', () => {
    const view = sessionOverviewView();
    const park: SessionOverviewView['needsMe'][number] = {
      kind: 'park', actor: 'triage', lane: 2, reason: 'cap exhausted', since: view.asOf,
      routes: { unpark: 'agent.unpark', caps: 'caps.set' },
    };
    renderView({ ...view, needsMe: [...view.needsMe, park] });
    const items = within(screen.getByRole('region', { name: 'Needs me' })).getAllByRole('listitem');
    // the icon (Tabler's own class names the symbol), the kind as a word, what, the verbs
    const anatomy = items.map((li) => {
      const [icon, kind, what, verbs] = Array.from(li.children);
      return {
        icon: Array.from(icon!.querySelector('svg')!.classList).find((c) => c.startsWith('tabler-icon-') && c !== 'tabler-icon'),
        kind: kind!.textContent,
        what: what!.children.length,
        verbs: Array.from(verbs!.querySelectorAll('button'), (b) => b.textContent),
      };
    });
    expect(anatomy).toEqual([
      // the held call's prompt is a line of its own between its subject and its meta
      { icon: 'tabler-icon-hand-stop', kind: 'Held call', what: 3, verbs: ['Approve', 'Deny', 'Answer…'] },
      { icon: 'tabler-icon-alert-triangle', kind: 'Failed', what: 2, verbs: ['Open step 32'] },
      { icon: 'tabler-icon-player-pause', kind: 'Parked', what: 2, verbs: ['Unpark', 'Raise cap'] },
    ]);
  });

  it('a held call\'s row: its prompt the second line in place of its arguments, who it is asked of, its deadline at the meta line\'s end', () => {
    renderView(sessionOverviewView());
    const needs = screen.getByRole('region', { name: 'Needs me' });
    const held = within(needs).getAllByRole('listitem')[0]!;
    const [first, prompt, meta] = Array.from(held.children[2]!.children) as HTMLElement[];
    expect(first!.textContent).toBe('lookup_orderheld for approval');
    expect(prompt!.textContent).toBe('Order A-20481 is past its delivery date; may I ask the carrier for a trace?');
    // the arguments leave the row for the drawer
    expect(held.textContent).not.toContain('order: A-20481');
    expect(meta!.textContent).toMatch(/step 20 · 25s ago · asked of the operators/);
    // the deadline is the meta line's last part, in the warn ink under ten minutes
    const deadline = meta!.lastElementChild!;
    expect(deadline.textContent).toBe('expires in 4m');
    expect(deadline.querySelector('time')!.hasAttribute('data-soon')).toBe(true);
    expect(deadline.querySelector('[class*="tone-warn"]')).not.toBeNull();
  });

  it('a held call with time to spare: the deadline quiet; with no prompt, the arguments stay on the meta line; past it, "expired"', () => {
    const view = sessionOverviewView();
    const heldOf = (v: SessionOverviewView) => v.needsMe.find((n) => n.kind === 'held')!;
    const at = (ms: number) => new Date(Date.parse(view.asOf) + ms).toISOString();
    const { unmount } = renderView({ ...view, needsMe: [{ ...heldOf(view), expiresAt: at(45 * 60_000), prompt: undefined } as SessionOverviewView['needsMe'][number]] });
    let row = within(screen.getByRole('region', { name: 'Needs me' })).getByRole('listitem');
    const deadline = within(row).getByText('expires in 45m');
    expect(deadline.className).toMatch(/tone-tertiary/);
    expect(deadline.closest('time')!.hasAttribute('data-soon')).toBe(false);
    expect(row.textContent).toContain('order: A-20481');
    unmount();
    renderView({ ...view, needsMe: [{ ...heldOf(view), expiresAt: at(-120_000) } as SessionOverviewView['needsMe'][number]] });
    row = within(screen.getByRole('region', { name: 'Needs me' })).getByRole('listitem');
    expect(within(row).getByText('expired 2m ago')).toBeTruthy();
  });

  it('the spend card: the money cap where it is the nearest; the mode\'s foot line when not normal, in its state\'s ink', () => {
    const view = sessionOverviewView();
    const money = view.spend.caps[0]!;
    const spendWith = (spent: number, mode: SessionOverviewView['spend']['mode'], onExhausted = 'finish') => ({
      ...view, spend: { ...view.spend, spent, mode, onExhausted, caps: [{ ...money, used: spent }, view.spend.caps[1]!] },
    });
    const card = () => screen.getByRole('region', { name: 'Spent of cap' });
    const { unmount } = renderView(spendWith(75_000, 'conserve'));
    expect(within(card()).getByText('of $0.1000')).toBeTruthy();
    const foot = within(card()).getByText('conserving · wraps up at $0.0900');
    expect(foot.className).toMatch(/tone-warn/);
    unmount();
    const r2 = renderView(spendWith(92_000, 'wrap_up'));
    expect(within(card()).getByText('wrapping up · exhausted at $0.1000').className).toMatch(/tone-warn/);
    r2.unmount();
    const r3 = renderView(spendWith(100_000, 'exhausted', 'refuse'));
    expect(within(card()).getByText('exhausted · new messages are refused').className).toMatch(/tone-bad/);
    r3.unmount();
    renderView(spendWith(100_000, 'exhausted'));
    expect(within(card()).getByText('exhausted · a new message gets one last reply')).toBeTruthy();
  });

  it('the spend card: a nearer steps cap names itself, the money cap in its tooltip', () => {
    renderView(sessionOverviewView());
    const sub = within(screen.getByRole('region', { name: 'Spent of cap' })).getByText('of 500 steps');
    fireEvent.focus(sub);
    expect(screen.getByRole('tooltip').textContent).toBe('$0.0023 of $0.1000');
  });

  it('the mini topology: the agent\'s own status line quiet under its state; a retry as its state', () => {
    const view = withRetry(sessionOverviewView(), 'triage', { at: new Date(Date.parse(sessionOverviewView().asOf) + 12_000).toISOString(), attempt: 2, of: 5, exhausted: false, reason: 'the provider answered 503' });
    renderView(view);
    const topo = screen.getByRole('region', { name: 'Topology' });
    const front = within(topo).getByRole('link', { name: 'front' }).closest('li')!;
    const said = within(front).getByText('checking with the carrier for A-20481');
    expect(said.className).toMatch(/tone-tertiary/);
    const triage = within(topo).getByRole('link', { name: 'triage' }).closest('li')!;
    expect(triage.querySelector('[data-retry="pending"]')!.textContent).toBe('Retrying 2 of 5 · in 12s');
    expect(triage.querySelector('svg.tabler-icon-player-pause')).toBeTruthy();
  });

  it('needs me: a spent retry is a failed item with Open step', () => {
    const base = sessionOverviewView();
    renderView(withRetry(base, 'triage', { at: base.asOf, attempt: 5, of: 5, exhausted: true, reason: 'the provider answered 503' }));
    const needs = screen.getByRole('region', { name: 'Needs me' });
    expect(within(needs).getByText('3 waiting')).toBeTruthy();
    const item = within(needs).getByText('retries exhausted: the provider answered 503').closest('li')!;
    expect(within(item).getByText('Failed')).toBeTruthy();
    expect(within(item).getByRole('button', { name: 'Open step 33' })).toBeTruthy();
    const triage = within(screen.getByRole('region', { name: 'Topology' })).getByRole('link', { name: 'triage' }).closest('li')!;
    expect(triage.querySelector('[data-retry="exhausted"]')!.textContent).toBe('Retries exhausted');
  });

  it('recent activity marks a held event with the held call\'s own symbol', async () => {
    renderAt('?source=mock');
    const activity = await screen.findByRole('region', { name: 'Recent activity' });
    expect(activity.querySelector('svg.tabler-icon-hand-stop')).toBeTruthy();
  });

  it('needs me with nothing waiting is not drawn: no heading, no "nothing waiting" (owner review 2026-11-10)', () => {
    renderView({ ...sessionOverviewView(), needsMe: [] });
    expect(screen.queryByRole('region', { name: 'Needs me' })).toBeNull();
    expect(screen.queryByText('nothing waiting')).toBeNull();
  });

  it('the section headings: needs me, topology and recent activity', async () => {
    renderAt('?source=mock');
    await screen.findByRole('region', { name: 'Needs me' });
    for (const name of ['Needs me', 'Topology', 'Recent activity']) expect(screen.getByRole('heading', { level: 2, name })).toBeTruthy();
  });

  it('the mini topology: every actor, each a link to its page under Topology', async () => {
    renderAt('?source=mock');
    const topo = await screen.findByRole('region', { name: 'Topology' });
    for (const name of ['front', 'triage', 'lookup-order', 'draft-reply', 'archivist']) {
      const link = within(topo).getByRole('link', { name });
      expect(link.getAttribute('href')).toMatch(new RegExp(`/apps/${SESSION.app}/sessions/${SESSION.id}/topology/actors/${name}$`));
    }
    expect(within(topo).getByText(/5 actors · 1 running/)).toBeTruthy();
    // each row carries its kind mark before the name, the same as a participant's seat
    expect(within(topo).getAllByRole('img').map((m) => m.getAttribute('aria-label'))).toEqual(['instanced agent', 'agent', 'actor', 'agent', 'relay']);
  });

  it('any id renders the fixture session under it', async () => {
    renderAt('?source=mock', 'abcdef12-0000-0000-0000-000000000000');
    expect(await screen.findByRole('heading', { level: 1, name: 'support-main' })).toBeTruthy();
    expect(screen.getByText('abcdef12')).toBeTruthy();
  });

  it('?peek=call:<id> opens the answer drawer with the call and Open step; an approval is answered with a note, Approve or Deny', async () => {
    renderAt('?source=mock&peek=call:call_7f3a20');
    const drawer = await screen.findByRole('dialog', { name: 'Answer lookup_order' });
    expect(within(drawer).getByRole('link', { name: 'Open step 20' })).toBeTruthy();
    // who it is asked of and its deadline beside the call; its prompt above the arguments
    expect(within(drawer).getByText(/asked of the operators/)).toBeTruthy();
    expect(within(drawer).getByText('expires in 4m')).toBeTruthy();
    const prompt = within(drawer).getByText('Order A-20481 is past its delivery date; may I ask the carrier for a trace?');
    const args = within(drawer).getByRole('textbox', { name: 'Arguments' });
    expect(prompt.compareDocumentPosition(args) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // Monaco does not load in jsdom: the JSON inputs are their plain fallbacks
    expect((within(drawer).getByRole('textbox', { name: 'Arguments' }) as HTMLTextAreaElement).value).toContain('A-20481');
    // an approval waits for yes or no (domain.CheckCallAnswer refuses a result): a note, Approve the primary, Deny
    expect(within(drawer).queryByRole('textbox', { name: 'The answer' })).toBeNull();
    expect(within(drawer).getByRole('textbox', { name: 'Note' })).toBeTruthy();
    expect(within(drawer).getByRole('button', { name: 'Approve' }).className).toMatch(/primary/);
    expect(within(drawer).getByRole('button', { name: 'Deny' })).toBeTruthy();
  });

  it('a client call\'s drawer takes its result, checked as it is typed', () => {
    const v = sessionOverviewView();
    const view = { ...v, needsMe: v.needsMe.map((n) => (n.kind === 'held' ? { ...n, reason: 'client' as const } : n)) };
    const { hook, searchHook } = memoryLocation({ path: `/apps/${view.head.app}/sessions/${view.head.id}?peek=call:call_7f3a20` });
    render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><OverviewBody view={view} /></Router></QueryClientProvider>);
    const drawer = screen.getByRole('dialog', { name: 'Answer lookup_order' });
    const answer = within(drawer).getByRole('textbox', { name: 'The answer' }) as HTMLTextAreaElement;
    expect(answer.value).toContain('"order": "A-20481"');
    expect((within(drawer).getByRole('button', { name: 'Send answer' }) as HTMLButtonElement).disabled).toBe(false);
    fireEvent.change(answer, { target: { value: '{"order": ' } });
    expect((within(drawer).getByRole('button', { name: 'Send answer' }) as HTMLButtonElement).disabled).toBe(true);
    expect(within(drawer).getByRole('alert').textContent).toMatch(/^Line 1:/);
    // its row: Answer… the primary and Decline, never Approve or Deny
    const needs = screen.getByRole('region', { name: 'Needs me' });
    expect(within(needs).queryByRole('button', { name: 'Approve' })).toBeNull();
    expect(within(needs).getByRole('button', { name: 'Answer…' }).className).toMatch(/primary/);
    expect(within(needs).getByRole('button', { name: 'Decline' })).toBeTruthy();
  });
});

describe('Overview on the API source', () => {
  afterEach(() => vi.restoreAllMocks());

  it('reads the node\'s view/overview and draws the page on it: the held refund, its prompt, its addressee', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(heldOverview), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderAt('?source=api', heldOverview.head.id, heldOverview.head.app);
    expect((await screen.findAllByText('refund')).length).toBeGreaterThan(0);
    expect(screen.getByText('a refund of $250 is over $100')).toBeTruthy();
    expect(screen.getAllByText(/asked of the operators/).length).toBeGreaterThan(0);
    // the node names the step that staged the hold since the fix pass
    expect(screen.getAllByText(/^step 3 · /).length).toBeGreaterThan(0);
    expect(screen.queryByRole('alert')).toBeNull();
  });
});

describe('the Overview\'s refs', () => {
  it('the failed and parked rows\' actors are EntityRefs to their pages, as the held row\'s is; so are the mini topology\'s names', () => {
    const v = sessionOverviewView();
    renderView({ ...v, needsMe: [...v.needsMe, { kind: 'park', actor: 'triage', lane: 2, reason: 'cap reached', since: v.asOf, routes: { unpark: 'agent.unpark', caps: 'caps.set' } }] });
    const needs = screen.getByRole('region', { name: /Needs me/ });
    const refs = Array.from(needs.querySelectorAll('a[data-kind="actor"]'), (a) => [a.textContent, a.getAttribute('href')!.replace(/^.*\/topology\/actors\//, '')]);
    expect(refs).toEqual([['lookup-order', 'lookup-order'], ['draft-reply', 'draft-reply'], ['triage', 'triage']]);
    const topology = screen.getByRole('region', { name: 'Topology' });
    expect(topology.querySelectorAll('a[data-kind="actor"]').length).toBe(v.miniTopology.length);
  });
});

describe('a second answer to a call no longer waiting', () => {
  const refuse = (code: string, reason = 'no approval is waiting on that call') => vi.spyOn(sessionWrites.mock, 'answer').mockRejectedValue(Object.assign(new Error(reason), { code, reason }));
  it('the row says the node\'s own sentence (who answered), in a note and not a failure', async () => {
    const answer = refuse('conflict.no_pending_approval', 'you already answered lookup_order; your first answer stands');
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    fireEvent.click(within(needs).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(answer).toHaveBeenCalled());
    const note = await within(needs).findByRole('status');
    expect(note.textContent).toBe('you already answered lookup_order; your first answer stands');
    expect(within(needs).queryByRole('alert')).toBeNull();
    expect(needs.textContent).not.toMatch(/was not answered/);
  });
  it('the console\'s own sentence only when the node gave no reason', async () => {
    refuse('conflict.no_pending_call', '');
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    fireEvent.click(within(needs).getByRole('button', { name: 'Approve' }));
    expect((await within(needs).findByRole('status')).textContent).toBe('lookup_order was already answered, or is no longer waiting.');
  });
  it('the drawer closes and the node\'s sentence is what the refusal said, not the console\'s', async () => {
    const answer = refuse('conflict.no_pending_call', 'already answered by ana');
    renderAt('?source=mock&peek=call:call_7f3a20');
    const drawer = await screen.findByRole('dialog', { name: 'Answer lookup_order' });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(answer).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Answer lookup_order' })).toBeNull());
    expect(screen.queryByText('lookup_order was already answered, or is no longer waiting.')).toBeNull();
  });
  it('another refusal is still a failure with its reason', async () => {
    refuse('conflict.stale_epoch');
    renderAt('?source=mock');
    const needs = await screen.findByRole('region', { name: 'Needs me' });
    fireEvent.click(within(needs).getByRole('button', { name: 'Approve' }));
    expect((await within(needs).findByRole('alert')).textContent).toBe('lookup_order was not answered: no approval is waiting on that call');
  });
  it('the drawer closes as a taken answer does, for an approval', async () => {
    refuse('conflict.no_pending_call');
    renderAt('?source=mock&peek=call:call_7f3a20');
    const drawer = await screen.findByRole('dialog', { name: 'Answer lookup_order' });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Answer lookup_order' })).toBeNull());
  });
  it('the drawer keeps another refusal open with the node\'s reason', async () => {
    refuse('conflict.stale_epoch');
    renderAt('?source=mock&peek=call:call_7f3a20');
    const drawer = await screen.findByRole('dialog', { name: 'Answer lookup_order' });
    fireEvent.click(within(drawer).getByRole('button', { name: 'Approve' }));
    expect(await within(drawer).findByText('The node did not take the answer: no approval is waiting on that call')).toBeTruthy();
  });
});

describe('an actor whose steps are older than the view\'s tail (market-day\'s inventory, 10 steps)', () => {
  it('its row in the topology says when its last turn ran, never "no steps"', () => {
    const v = sessionOverviewOf(marketOverview as unknown as WireSessionOverview);
    const inv = v.miniTopology.find((n) => n.name === 'inventory')!;
    expect(inv.lastStep).toBeUndefined();
    expect(inv.lastTurnAt).toBeTruthy();
    const { container } = renderView(v);
    const row = [...container.querySelectorAll('li, tr')].find((el) => el.textContent?.startsWith('inventory') || el.querySelector('a')?.textContent === 'inventory') as HTMLElement;
    expect(row.textContent).toMatch(/last turn/);
    expect(row.textContent).not.toMatch(/no steps/);
  });
});
