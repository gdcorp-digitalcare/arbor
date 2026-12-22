// view/topology on the mock: the overview's five actors with the same states,
// spends and last steps, the facts only the tree carries, the edges, and the
// live mock's growth carried to front; the API source on a body a real node sent.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import teamJson from '../api/__fixtures__/session-topology-team.json';
import type { WireSessionTopology } from '../api/wire';

const team = teamJson as unknown as WireSessionTopology;
const stubNode = (body: unknown) => vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }));
import { liveMock, resetLiveMocks, sessionOverviewView, tick } from '../mock/session';
import { actorViewOf, sessionActor, sessionTopology, topologyViewOf } from '../mock/topology';
import { ledgerViewOf, resetLedgerMocks, tickLedger } from '../mock/ledger';
import { sessionTopology as apiTopology } from '../api/topology';
import { sessionActor as apiActor } from '../api/actor';
import portoJson from '../api/__fixtures__/view-actor-porto.json';
import { envelopeOf } from '../errors';
import { SESSION } from '../../story/pages/session-fixture';

describe('the mock topology', () => {
  const overview = sessionOverviewView();
  const view = topologyViewOf(overview);

  it('is the overview\'s session: its head, spend and steps', () => {
    // the head the session's head draws on every page: the overview's, less the breadcrumb's environment and the last activity
    const { environment: _e, lastActivity: _l, ...facts } = overview.head;
    expect(view.head).toEqual(facts);
    expect(view.head).toMatchObject({ id: SESSION.id, label: 'support-main', state: 'running', app: 'support', ingress: 'latest' });
    expect(view.labels).toEqual(overview.labels);
    expect(view.spend).toEqual({ spent: SESSION.spent, cap: SESSION.cap });
    expect(view.steps.count).toBe(36);
    expect(view.asOf).toBe(overview.asOf);
  });

  it('the same five actors as the overview\'s tree, with the same states, spends, kinds and last steps', () => {
    expect(view.actors.map((a) => [a.name, a.parent, a.tone, a.state, a.own, a.inclusive, a.kind, a.instanced, a.lastStep])).toEqual(
      overview.miniTopology.map((n) => [n.name, n.parent, n.tone, n.state, n.own, n.inclusive, n.kind, n.instanced, n.lastStep]),
    );
  });

  it('the steps per actor sum to the session\'s; the needs from the overview\'s; what each is doing', () => {
    expect(view.actors.reduce((t, a) => t + a.steps, 0)).toBe(36);
    expect(view.actors.map((a) => a.needs ?? null)).toEqual([null, null, 'held', 'failed', null]);
    expect(Object.fromEntries(view.actors.map((a) => [a.name, a.doing ?? null]))).toEqual({
      front: 'turn 5', triage: null, 'lookup-order': 'lookup_order, held for approval', 'draft-reply': 'model returned no tool call', archivist: null,
    });
  });

  it('each actor\'s recent steps: at most five, newest first, its last step first, each with a cost', () => {
    for (const a of view.actors) {
      expect(a.recent.length).toBeLessThanOrEqual(5);
      expect(a.recent.map((s) => s.step)).toEqual([...a.recent.map((s) => s.step)].sort((x, y) => y - x));
      if (a.lastStep !== undefined) expect(a.recent[0]?.step).toBe(a.lastStep);
      for (const s of a.recent) expect(s.cost).toBeGreaterThanOrEqual(0);
    }
    expect(view.actors.find((a) => a.name === 'front')!.recent.map((s) => s.step)).toEqual([36, 34, 31, 26, 16]);
    expect(view.actors.find((a) => a.name === 'lookup-order')!.recent[0]).toMatchObject({ step: 20, held: true });
    expect(view.actors.find((a) => a.name === 'draft-reply')!.recent).toEqual([expect.objectContaining({ step: 32, bad: true })]);
    expect(view.actors.find((a) => a.name === 'archivist')!.recent).toEqual([]);
  });

  it('the edges beyond the tree: front\'s peer binding to archivist, archivist\'s subscription to front', () => {
    expect(view.edges).toEqual([
      { kind: 'peer', from: 'front', to: 'archivist', via: '@root:archivist' },
      { kind: 'subscription', from: 'archivist', to: 'front', via: 'outbox' },
    ]);
  });

  it('the entry and the flows the graph reads: each actor\'s sent messages its outbox, a minute over the session\'s age', () => {
    expect(view.entry).toEqual({ actor: 'front', ingress: 'latest' });
    for (const a of view.actors) {
      const sent = view.flows.filter((f) => f.from === a.name).reduce((t, f) => t + f.count, 0);
      expect(sent, `${a.name}'s outbox`).toBe(a.outbox);
    }
    const minutes = overview.head.elapsed / 60_000;
    for (const f of view.flows) {
      expect(f.count).toBe(Object.values(f.kinds).reduce((t, n) => t + n, 0));
      expect(f.perMinute).toBeCloseTo(f.count / minutes, 1);
    }
  });

  it('carries each actor\'s words and retry from the overview\'s tree', () => {
    expect(view.actors.map((a) => a.says)).toEqual(overview.miniTopology.map((n) => n.says));
    expect(view.actors.every((a) => a.retry === undefined)).toBe(true);
    const rnd = () => 0.99;
    const retrying = topologyViewOf(tick(liveMock(SESSION.id, 0, rnd), 9_000, rnd).view);
    expect(retrying.actors.find((a) => a.name === 'triage')).toMatchObject({ tone: 'warn', retry: { attempt: 1, of: 5 } });
    expect(retrying.head).toMatchObject({ kind: 'live', outcome: null });
  });

  it('live: the steps the session takes are its turn actor\'s, in its count and its recent steps', () => {
    const rnd = () => 0.5;
    const m = tick(liveMock(SESSION.id, 0, rnd), 20_000, rnd);
    const grown = topologyViewOf(m.view);
    const front = grown.actors.find((a) => a.name === 'front')!;
    expect(grown.steps.count).toBeGreaterThan(36);
    expect(front.steps).toBe(23 + (grown.steps.count - 36));
    expect(front.recent[0]!.step).toBe(grown.steps.count);
    expect(front.lastStep).toBe(grown.steps.count);
    expect(grown.actors.reduce((t, a) => t + a.steps, 0)).toBe(grown.steps.count);
  });
});

describe('the mock actor', () => {
  const overview = sessionOverviewView();
  const ledger = ledgerViewOf(overview);
  const of = (name: string) => actorViewOf(overview, ledger, name)!;

  it('is the tree\'s row with the session\'s head, and none for a name the session lacks', () => {
    const v = of('lookup-order');
    expect(v.actor).toEqual(topologyViewOf(overview).actors.find((a) => a.name === 'lookup-order'));
    expect(v.head).toEqual(topologyViewOf(overview).head);
    expect(v).toMatchObject({ id: 'd862e5db-7e4f-4a3b-b1c0-2f8d6e4a9c33', definition: 'urn:arbor:support:r2:lookup-order', spawned: { step: 16 } });
    expect(actorViewOf(overview, ledger, 'nobody')).toBeUndefined();
  });

  it('its own ledger: every step\'s cost, the held and failed as the core\'s marks, its last twenty steps as the ledger\'s rows', () => {
    expect(of('lookup-order').ledger!.rows.map((r) => r.step)).toEqual([17, 18, 20]);
    expect(of('lookup-order').ledger!.marks).toEqual([{ at: 3, tone: 'warn' }]);
    expect(of('draft-reply').ledger!.marks).toEqual([{ at: 1, tone: 'bad' }]);
    const front = of('front');
    expect(front.ledger!.costs).toHaveLength(23);
    expect(front.ledger!.rows).toHaveLength(20);
    expect(front.ledger!.rows[19]!.step).toBe(36);
    expect(front.ledger!.rows.every((r) => r.actor === 'front')).toBe(true);
  });

  it('its spend series ends at its own spend; its caps are its own, the session\'s money cap beside them', () => {
    const v = of('lookup-order');
    expect(v.spend.series![v.spend.series!.length - 1]).toBe(v.actor.own);
    expect(v.spend.caps).toEqual([expect.objectContaining({ kind: 'subtree', scope: 'lookup-order', limit: 20_000 })]);
    expect(v.spend.session).toMatchObject({ kind: 'money', limit: SESSION.cap });
    expect(of('front').spend.caps).toEqual([]);
  });

  it('needs me: the held call it holds, whole; the failure on draft-reply; nothing on front', () => {
    expect(of('lookup-order').needs).toEqual([expect.objectContaining({ kind: 'held', call: 'lookup_order', prompt: expect.stringMatching(/carrier/) })]);
    expect(of('draft-reply').needs).toEqual([expect.objectContaining({ kind: 'failed', step: 32 })]);
    expect(of('front').needs).toEqual([]);
  });

  it('its inbox (the tree\'s count, due and scheduled told apart, the refused roles), its outbox (sent by kind, a pending timer)', () => {
    const front = of('front');
    expect(front.inbox!.waiting).toHaveLength(front.actor.inbox!);
    expect(front.inbox!.waiting[0]).toMatchObject({ kind: 'user_msg', from: null, speaker: 'Ana' });
    expect(front.inbox!.waiting[0]!.dueAt).toBeUndefined();
    expect(of('draft-reply').inbox!.waiting[0]!.dueAt! > overview.asOf).toBe(true);
    expect(front.inbox!.refuses).toEqual(['employee']);
    expect(front.inbox!.refused).toEqual([{ role: 'employee', count: 2, lastAt: ledger.rows.find((r) => r.step === 23)!.at }]);
    expect(Object.values(front.outbox!.byKind).reduce((t, n) => t + n, 0)).toBe(front.outbox!.sent);
    expect(front.outbox!.pending).toEqual([expect.objectContaining({ kind: 'wake', to: 'front' })]);
  });

  it('its bindings: the parent and what it hears, the children, the edges that touch it, the others named', () => {
    expect(of('lookup-order').bindings).toEqual({ parent: { name: 'front', report: ['child_report', 'status'] }, children: [], edges: [] });
    const front = of('front');
    expect(front.bindings.children).toEqual(['triage', 'lookup-order', 'draft-reply']);
    expect(front.bindings.edges.map((e) => e.kind)).toEqual(['peer', 'subscription']);
    expect(front.others.map((o) => o.name)).toEqual(['triage', 'lookup-order', 'draft-reply', 'archivist']);
  });

  it('its claim: open on the live turn\'s actor, the last turn\'s elsewhere; its lifetime, memory and last state', () => {
    expect(of('front').claim).toMatchObject({ node: 'east-1', epoch: 5, open: true });
    expect(of('lookup-order').claim).toMatchObject({ epoch: 1, open: false, since: ledger.rows.find((r) => r.step === 17)!.at });
    expect(of('lookup-order').lifetime).toMatchObject({ retryWakes: 5, idleMs: 15 * 60_000 });
    expect(of('triage').memory!.map((m) => m.key)).toEqual(['customer_intent', 'order_note']);
    expect(of('lookup-order').state).toEqual({ step: 20, release: '0.1.0-dev.1', doc: { order: 'A-20481', turn: 1, customer: 'c_1042', waiting: 'lookup_order' } });
    expect(of('archivist').state!.doc).toEqual({});
  });

  it('live: front\'s new steps join its rows and its series, the twenty kept', () => {
    const rnd = () => 0.5;
    const m = tick(liveMock(SESSION.id, 0, rnd), 20_000, rnd);
    const grown = actorViewOf(m.view, tickLedger(undefined, m.view), 'front')!;
    expect(grown.ledger!.rows[grown.ledger!.rows.length - 1]!.step).toBe(m.view.steps.count);
    expect(grown.ledger!.rows).toHaveLength(20);
    expect(grown.ledger!.costs).toHaveLength(grown.actor.steps);
    expect(grown.spend.series![grown.spend.series!.length - 1]).toBe(grown.actor.own);
  });
});

describe('the topology loaders', () => {
  beforeEach(() => resetLiveMocks());

  it('the mock answers any id as the same session under it', async () => {
    const v = await sessionTopology('1234', 0, () => 0.5);
    expect(v.head.id).toBe('1234');
    expect(v.actors).toHaveLength(5);
  });

  it('the API source reads the node\'s view/topology through the client (a body a real node sent)', async () => {
    const fetchSpy = stubNode(team);
    const v = await apiTopology(team.head.app, team.head.id);
    // a participant route, through the client: never named here (ui/ui_test.go)
    expect(new URL(String(fetchSpy.mock.calls[0]![0]), 'http://console.test').pathname.endsWith(`apps/${team.head.app}/sessions/${team.head.id}/view/topology`)).toBe(true);
    expect(v.actors.map((a) => a.name)).toEqual(['front', 'porto-climate', 'lisbon-climate']);
    vi.restoreAllMocks();
  });

  it('the mock answers an actor by name, and not_found.actor for a name it lacks; the API source reads the actor\'s view alone', async () => {
    resetLedgerMocks();
    const v = await sessionActor('1234', 'lookup-order', 0, () => 0.5);
    expect(v.head.id).toBe('1234');
    expect(v.actor.name).toBe('lookup-order');
    expect(envelopeOf(await sessionActor('1234', 'nobody', 0, () => 0.5).catch((e: unknown) => e)).code).toBe('not_found.actor');
    const id = portoJson.head.id;
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const path = new URL(String(input instanceof Request ? input.url : input), 'http://console.test').pathname;
      const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
      if (path.endsWith('/view/topology/actors/porto-climate')) return json(portoJson);
      return json({ code: 'not_found.actor', reason: 'no actor nobody', details: [], retryable: false }, 404);
    });
    const porto = await apiActor(portoJson.head.app, id, 'porto-climate');
    expect(porto.actor.parent).toBe('front');
    expect(porto.bindings.parent).toMatchObject({ name: 'front' });
    // participant routes, through the client: never named here (ui/ui_test.go)
    // one read: the actor's view names the others itself
    expect(fetchSpy.mock.calls.map(([input]) => new URL(String(input instanceof Request ? input.url : input), 'http://console.test').pathname.replace(/^.*\/view\//, ''))).toEqual(['topology/actors/porto-climate']);
    expect(envelopeOf(await apiActor(portoJson.head.app, id, 'nobody').catch((e: unknown) => e)).code).toBe('not_found.actor');
    vi.restoreAllMocks();
  });
});
