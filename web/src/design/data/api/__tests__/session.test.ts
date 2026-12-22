// The session Overview's mapper against bodies a real node sent (the
// design-kit node, 2026-11-09): a refund held for the operators' approval on
// seed-held-calls, and seed-supervisor's front parked after three crashes. The
// held body is brought to the fixed wire by hand (2026-11-10: the need's
// session_step, the staging step and its call_waiting row marked held,
// `actors[].held` always present).
import { describe, expect, it } from 'vitest';
import { sessionOverviewOf } from '../session';
import { headFactsOf } from '../words';
import type { WireSessionOverview } from '../wire';
import held from '../__fixtures__/session-overview-held.json';
import supervisor from '../__fixtures__/session-overview-supervisor.json';

const HELD = held as unknown as WireSessionOverview;
const SUPERVISOR = supervisor as unknown as WireSessionOverview;

describe('view/overview on the page', () => {
  const v = sessionOverviewOf(HELD);

  it('heads the session as the node does: its id with no label (no external id), r2, its state word, its age', () => {
    expect(v.head).toMatchObject({
      id: HELD.head.id, app: 'seed-held-calls', release: HELD.head.release, revision: 'r2', ingress: 'latest',
      placement: 'seed-held-calls', opened: HELD.head.created_at, elapsed: HELD.head.elapsed_ms, state: 'waiting', kind: 'live', outcome: null,
    });
    expect(v.head.label).toBeUndefined();
    expect(v.head.partition).toBeUndefined();
    expect(v.head.lastActivity).toBe(HELD.head.last_activity_at);
    // its clock runs on the node's: no offset
    expect(v.head.clockOffset).toBeUndefined();
  });

  it('a session whose clock was advanced carries how far (head.clock_offset_ms), on the overview and every child page\'s head', () => {
    const w = { ...HELD, head: { ...HELD.head, clock_offset_ms: 86_400_000 } };
    expect(sessionOverviewOf(w).head.clockOffset).toBe(86_400_000);
    expect(headFactsOf(w.head).clockOffset).toBe(86_400_000);
  });

  it('keeps the money in micro-dollars and reads the cap lines as the page\'s caps (wrap_up → wrapUp)', () => {
    expect(v.spend).toMatchObject({ spent: HELD.spend!.spent_micros, cap: HELD.spend!.budget_micros, series: HELD.spend!.series, mode: 'normal', onExhausted: 'finish' });
    expect(v.spend.caps).toEqual([{ kind: 'money', limit: 100000, used: HELD.spend!.spent_micros, soft: 80000, wrapUp: 95000 }]);
  });

  it('names the turn by the kernel\'s epoch, the actor by name', () => {
    expect(v.steps).toEqual({ count: HELD.steps!.count, turn: { actor: 'front', number: HELD.steps!.turn!.epoch, step: HELD.steps!.turn!.step } });
  });

  it('maps the held call: tool → call, arguments → args, requested_at → since, the addressee in words, its lane from the actors, the id of its holder for the answer', () => {
    const n = v.needsMe[0]!;
    if (n.kind !== 'held') throw new Error('not held');
    const w = HELD.needs_me[0]!;
    expect(n).toEqual({
      kind: 'held', actor: 'front', agent: w.agent, lane: 1, callId: w.call_id, call: 'refund', args: { order: '8', amount: 250 }, reason: 'approval',
      since: w.requested_at, mayAnswer: true, expiresAt: w.expires_at, prompt: 'a refund of $250 is over $100', to: 'the operators',
      routes: { answer: 'call.answer' }, step: 3,
    });
  });

  it('reads a held call\'s step from its session_step (the turn\'s step is another field), and the head\'s environment from env', () => {
    const w = { ...HELD, head: { ...HELD.head, env: 'local' }, needs_me: [{ ...HELD.needs_me[0]!, session_step: 4, step: 1 }] };
    const o = sessionOverviewOf(w);
    expect(o.needsMe[0]).toMatchObject({ kind: 'held', step: 4 });
    expect(o.head.environment).toBe('local');
    // the node fills it since the fix pass: the step whose notes staged the hold
    expect(v.needsMe[0]).toMatchObject({ kind: 'held', step: 3 });
  });

  it('marks the staging step and its call_waiting row held in the tail', () => {
    expect(v.recentActivity.filter((r) => r.held).map((r) => [r.pos, r.head])).toEqual([[440, 'sent out call waiting'], [438, expect.stringMatching(/^turn 2, step 2/)]]);
    expect(v.recentActivity.filter((r) => r.held).map((r) => r.step)).toEqual([undefined, 3]);
  });

  it('seats the participant by role, judges active from the last activity, and leaves out what the view does not carry', () => {
    expect(v.participants).toEqual([{
      identity: 'customer-dk', audience: 'customer', seat: 'customer', joinedAt: HELD.participants[0]!.joined_at,
      lastActiveAt: HELD.participants[0]!.last_active_at, active: Date.parse(HELD.as_of) - Date.parse(HELD.participants[0]!.last_active_at!) < 15 * 60_000,
    }]);
    expect(v.gradedBy).toBeUndefined();
    expect(v.memory).toBeUndefined();
    expect(v.documents).toBeUndefined();
  });

  it('words the actor and the tail from their structure', () => {
    expect(v.miniTopology).toEqual([expect.objectContaining({ name: 'front', lane: 1, tone: 'warn', state: 'Waiting on a human', kind: 'agent', own: HELD.actors[0]!.spend!.own_micros, inclusive: HELD.actors[0]!.spend!.inclusive_micros, instanced: false, lastStep: HELD.actors[0]!.last!.session_step })]);
    const step = v.recentActivity.find((r) => r.step !== undefined)!;
    expect(step).toMatchObject({ actor: 'front', head: expect.stringMatching(/^turn \d+, step \d+/) });
    const outbox = v.recentActivity.find((r) => r.head.startsWith('sent out'))!;
    expect(outbox).toMatchObject({ head: 'sent out call waiting', actor: 'front' });
    expect(outbox.step).toBeUndefined();
    const fromOutside = v.recentActivity.find((r) => r.detail.startsWith('from outside'))!;
    expect(fromOutside).toMatchObject({ head: 'user msg', detail: 'from outside to front', actor: 'front' });
  });
});

describe('a parked session on the page', () => {
  const v = sessionOverviewOf(SUPERVISOR);

  it('is parked, with the park\'s reason in words and both its routes', () => {
    expect(v.head.state).toBe('parked');
    expect(v.needsMe).toEqual([{
      // its id beside its name, which a link from across sessions takes (keys.test.ts)
      kind: 'park', actor: 'front', agent: SUPERVISOR.needs_me[0]!.agent, lane: 3, reason: 'max retries: crashed 3 times; no retries left (lifetime.max_retries = 3)',
      since: SUPERVISOR.needs_me[0]!.at, routes: { unpark: 'agent.unpark', caps: 'caps.set' },
    }]);
    expect(v.errors).toBe(3);
  });

  it('marks the crashes bad and words them with their turn', () => {
    // the crash's event (marked failed) beside its platform message of the same kind (unmarked)
    const crashes = v.recentActivity.filter((r) => r.head === 'turn crashed' && r.bad);
    expect(crashes).toHaveLength(3);
    expect(crashes.every((c) => /^in turn \d+$/.test(c.detail))).toBe(true);
    expect(v.miniTopology.find((n) => n.name === 'front')).toMatchObject({ tone: 'warn', state: 'Parked' });
  });

  it('refuses a body without the spend and steps: they are a ledger reader\'s, and the page needs them', () => {
    const { spend: _s, steps: _t, ...participantView } = SUPERVISOR;
    expect(() => sessionOverviewOf(participantView as WireSessionOverview)).toThrow(/ledger reader/);
  });
});
