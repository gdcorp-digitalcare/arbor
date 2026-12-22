// The live mock, driven with a given clock and random: events at 2.5 to 6 s,
// each 1 to 3 steps and 20 to 120 micro-dollars (never past the cap), the
// spend line one point longer an event, the tail keeping its length, the read's
// time and the elapsed at now; needs me, participants and errors untouched.
import { describe, expect, it } from 'vitest';
import { liveMock, sessionOverview, resetLiveMocks, tick, withRetry } from '../mock/session';
import { SESSION } from '../../story/pages/session-fixture';

/** A seeded random, so a run is the same each time. */
function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

describe('the live mock', () => {
  it('before its first event is due a read is the fixture, moved to now', () => {
    const rnd = seeded(1);
    const m0 = liveMock(SESSION.id, 1_000_000, rnd);
    const m1 = tick(m0, 1_002_000, rnd);
    expect(m1.view.steps.count).toBe(m0.view.steps.count);
    expect(Date.parse(m1.view.asOf) - Date.parse(m0.view.asOf)).toBe(2000);
    expect(m1.view.head.elapsed - m0.view.head.elapsed).toBe(2000);
  });

  it('a minute brings 10 to 24 events, each 1 to 3 steps and 20 to 120 of spend, a point and a row each', () => {
    const rnd = seeded(7);
    const m0 = liveMock(SESSION.id, 0, rnd);
    const m1 = tick(m0, 60_000, rnd);
    const events = m1.view.spend.series.length - m0.view.spend.series.length;
    expect(events).toBeGreaterThanOrEqual(10);
    expect(events).toBeLessThanOrEqual(24);
    const steps = m1.view.steps.count - m0.view.steps.count;
    expect(steps).toBeGreaterThanOrEqual(events);
    expect(steps).toBeLessThanOrEqual(events * 3);
    const spent = m1.view.spend.spent - m0.view.spend.spent;
    expect(spent).toBeGreaterThanOrEqual(events * 20);
    expect(spent).toBeLessThanOrEqual(events * 120);
    // the series ends at the spend, and grows one a step of the clock's events
    expect(m1.view.spend.series.at(-1)).toBe(m1.view.spend.spent);
    // the tail keeps its length, the newest last, at front's step
    expect(m1.view.recentActivity).toHaveLength(m0.view.recentActivity.length);
    const newest = m1.view.recentActivity.at(-1)!;
    expect(newest).toMatchObject({ actor: 'front', step: m1.view.steps.count });
    expect(m1.view.head.lastActivity).toBe(newest.at);
    // front carries the spend and the last step
    const front0 = m0.view.miniTopology.find((n) => n.name === 'front')!;
    const front1 = m1.view.miniTopology.find((n) => n.name === 'front')!;
    expect(front1.own - front0.own).toBe(spent);
    expect(front1.lastStep).toBe(m1.view.steps.count);
    // what does not move
    expect(m1.view.needsMe).toEqual(m0.view.needsMe);
    expect(m1.view.participants).toEqual(m0.view.participants);
    expect(m1.view.errors).toBe(1);
  });

  it('the spend never passes the cap', () => {
    const rnd = seeded(3);
    const m = tick(liveMock(SESSION.id, 0, rnd), 6 * 60 * 60_000, rnd);
    expect(m.view.spend.cap).toBeDefined();
    expect(m.view.spend.spent).toBe(m.view.spend.cap);
    expect(m.view.spend.series.every((v, i, a) => v <= m.view.spend.cap! && (i === 0 || v >= a[i - 1]!))).toBe(true);
  });

  it('the same clock and random give the same session', () => {
    const run = () => tick(liveMock(SESSION.id, 0, seeded(9)), 30_000, seeded(9)).view;
    expect(run()).toEqual(run());
  });

  it('the fixture\'s new facts: live and open, the held call\'s prompt, recipient and deadline, the caps and the mode, what each agent says', () => {
    const v = liveMock(SESSION.id, 0, seeded(1)).view;
    expect(v.head).toMatchObject({ kind: 'live', outcome: null });
    expect(v.head.replayOf).toBeUndefined();
    const held = v.needsMe.find((n) => n.kind === 'held')!;
    expect(held).toMatchObject({ to: 'the operators', prompt: expect.stringMatching(/A-20481/) });
    expect(held.kind === 'held' && Date.parse(held.expiresAt!) - Date.parse(v.asOf)).toBe(250_000);
    expect(v.spend).toMatchObject({ mode: 'normal', onExhausted: 'finish' });
    expect(v.spend.caps).toEqual([
      { kind: 'money', limit: 100_000, used: 2300, soft: 70_000, wrapUp: 90_000 },
      { kind: 'steps', limit: 500, used: 36 },
      { kind: 'subtree', scope: 'lookup-order', limit: 20_000, used: 300 },
    ]);
    expect(Object.fromEntries(v.miniTopology.map((n) => [n.name, n.says?.status]))).toEqual({
      front: 'checking with the carrier for A-20481', triage: 'classified the request as order-status', 'lookup-order': 'waiting for approval to trace A-20481',
      'draft-reply': 'could not draft: the model made no tool call', archivist: 'nothing to archive yet',
    });
    expect(v.miniTopology.find((n) => n.name === 'front')!.says).toMatchObject({ phase: 'answering', waitingOn: ['lookup-order'], refused: { count: 2, last: 'employee' } });
    expect(v.miniTopology.some((n) => n.retry)).toBe(false);
  });

  it('front\'s status line follows its turn; the caps\' use follows the spend and the steps', () => {
    const rnd = seeded(7);
    const m0 = liveMock(SESSION.id, 0, rnd);
    const m1 = tick(m0, 30_000, rnd);
    const front = m1.view.miniTopology.find((n) => n.name === 'front')!;
    expect(front.says?.status).not.toBe(m0.view.miniTopology.find((n) => n.name === 'front')!.says?.status);
    expect(front.says).toMatchObject({ phase: 'answering', summary: 'answers the customer and hands the work out' });
    const [money, steps] = m1.view.spend.caps;
    expect(money!.used).toBe(m1.view.spend.spent);
    expect(steps!.used).toBe(m1.view.steps.count);
    expect(steps!.used).toBeGreaterThan(36);
  });

  it('the mode moves to conserve past the soft line (70 %), wrap_up past 90 %, exhausted at the cap', () => {
    const at = (spent: number) => {
      const m = liveMock(SESSION.id, 0, seeded(1));
      return tick({ ...m, view: { ...m.view, spend: { ...m.view.spend, spent } } }, 1000, seeded(1)).view.spend.mode;
    };
    expect([at(69_999), at(70_000), at(89_999), at(90_000), at(100_000)]).toEqual(['normal', 'conserve', 'conserve', 'wrap_up', 'exhausted']);
    const rnd = seeded(3);
    expect(tick(liveMock(SESSION.id, 0, rnd), 6 * 60 * 60_000, rnd).view.spend.mode).toBe('exhausted');
  });

  it('triage runs a retry cycle on the mock\'s clock: quiet, attempts 1 to 3 twelve seconds apart, then clear, every 44 s', () => {
    const rnd = () => 0.99;
    const m0 = liveMock(SESSION.id, 0, rnd);
    const triageAt = (t: number) => tick(m0, t, rnd).view.miniTopology.find((n) => n.name === 'triage')!;
    expect(triageAt(4_000).retry).toBeUndefined();
    expect(triageAt(4_000)).toMatchObject({ tone: 'ok', state: 'Done' });
    const first = triageAt(8_000);
    expect(first).toMatchObject({ tone: 'warn', state: 'Running', retry: { attempt: 1, of: 5, exhausted: false } });
    const view8 = tick(m0, 8_000, rnd).view;
    expect(Date.parse(first.retry!.at!) - Date.parse(view8.asOf)).toBe(12_000);
    expect(triageAt(21_000).retry).toMatchObject({ attempt: 2 });
    expect(triageAt(43_000).retry).toMatchObject({ attempt: 3 });
    expect(triageAt(45_000).retry).toBeUndefined();
    expect(triageAt(52_000).retry).toMatchObject({ attempt: 1 });
    // a pending retry is no one's to answer: needs me does not move
    expect(tick(m0, 21_000, rnd).view.needsMe).toEqual(m0.view.needsMe);
  });

  it('a spent retry parks the actor and joins needs me as a failed item at its last step; clearing it restores the actor', () => {
    const v = liveMock(SESSION.id, 0, seeded(1)).view;
    const spent = withRetry(v, 'triage', { at: v.asOf, attempt: 5, of: 5, exhausted: true, reason: 'the model is unavailable' });
    expect(spent.miniTopology.find((n) => n.name === 'triage')).toMatchObject({ tone: 'bad', state: 'Parked', retry: { exhausted: true } });
    expect(spent.needsMe.at(-1)).toEqual({ kind: 'failed', actor: 'triage', lane: 2, step: 33, reason: 'retries exhausted: the model is unavailable', at: v.asOf });
    expect(spent.errors).toBe(2);
    const cleared = withRetry(spent, 'triage', undefined);
    expect(cleared.needsMe).toEqual(v.needsMe);
    expect(cleared.miniTopology.find((n) => n.name === 'triage')).toEqual(v.miniTopology.find((n) => n.name === 'triage'));
  });

  it('a held call past its deadline is held again for ten minutes', () => {
    const rnd = () => 0.99;
    const m0 = liveMock(SESSION.id, 0, rnd);
    const later = tick(m0, 251_000, rnd).view;
    const held = later.needsMe.find((n) => n.kind === 'held')!;
    expect(held.kind === 'held' && Date.parse(held.expiresAt!) - Date.parse(later.asOf)).toBe(600_000);
  });

  it('the loader keeps one live session an id, stepped on at each read', async () => {
    resetLiveMocks();
    const rnd = seeded(5);
    const a = await sessionOverview('s-1', 0, rnd);
    const b = await sessionOverview('s-1', 20_000, rnd);
    expect(b.steps.count).toBeGreaterThan(a.steps.count);
    const other = await sessionOverview('s-2', 20_000, rnd);
    expect(other.steps.count).toBe(a.steps.count);
    resetLiveMocks();
  });
});
