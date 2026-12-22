// The ledger's mock: the 36 steps as one story that agrees with the overview
// and the topology, and the live turn's steps appended as the overview ticks.
import { beforeEach, describe, expect, it } from 'vitest';
import { liveMock, resetLiveMocks, sessionOverviewView, tick } from '../mock/session';
import { afterOf, aroundOf, ledgerStep, ledgerViewOf, pageOf, resetLedgerMocks, sessionLedger, stepDetailOf, stepTraceOf, tickLedger, type Spec } from '../mock/ledger';
import { topologyViewOf } from '../mock/topology';
import { mergePages } from '../ledger';
import { SESSION } from '../../story/pages/session-fixture';

describe('the ledger mock at the fixture', () => {
  const v = ledgerViewOf(sessionOverviewView());

  it('holds the session\'s 36 steps in order, each actor\'s count the topology\'s', () => {
    expect(v.rows.map((r) => r.step)).toEqual(Array.from({ length: 36 }, (_, i) => i + 1));
    const topo = topologyViewOf(sessionOverviewView());
    for (const a of topo.actors) expect(v.rows.filter((r) => r.actor === a.name).length, a.name).toBe(a.steps);
  });

  it('the costs are the spend line\'s, summing to the session\'s spend', () => {
    expect(v.rows.reduce((t, r) => t + r.cost, 0)).toBe(SESSION.spent);
  });

  it('the times run forward, the held call at its since, now at the fixture\'s now', () => {
    const at = v.rows.map((r) => Date.parse(r.at));
    expect(at.every((t, i) => i === 0 || t >= at[i - 1]!)).toBe(true);
    expect(v.rows[19]!.at).toBe(SESSION.held.since.toISOString());
    expect(v.rows[35]!.at).toBe(SESSION.now.toISOString());
  });

  it('the held call at 20 and the failure at 32 are open marks; the others are not', () => {
    const open = v.rows.filter((r) => r.marks.some((m) => m.open)).map((r) => [r.step, r.kind]);
    expect(open).toEqual([[20, 'held'], [32, 'failed']]);
    expect(v.rows[19]!.call).toMatchObject({ tool: 'lookup_order', state: 'held' });
  });

  it('every consumed message from an actor names a step of that actor that sent its kind to the consumer', () => {
    for (const r of v.rows) {
      for (const c of r.consumed) {
        if (c.from === null) continue;
        const sender = v.rows.find((s) => s.step === c.fromStep);
        expect(sender?.actor, `step ${r.step}'s ${c.kind}`).toBe(c.from);
        expect(sender!.sent.some((m) => m.kind === c.kind && m.to === r.actor), `step ${r.step}'s ${c.kind}`).toBe(true);
        expect(sender!.step).toBeLessThan(r.step);
      }
    }
  });

  it('the lanes: archivist closes at 35; the children begin at their spawn steps', () => {
    expect(v.actors.map((a) => [a.name, a.from, a.closedAt])).toEqual([
      ['front', 0, undefined], ['triage', 2, undefined], ['lookup-order', 16, undefined], ['draft-reply', 26, undefined], ['archivist', 34, 35],
    ]);
  });

  it('turn steps number within the turn', () => {
    expect(v.rows.filter((r) => r.actor === 'lookup-order').map((r) => [r.epoch, r.turnStep])).toEqual([[1, 1], [1, 2], [1, 3]]);
    expect(v.rows.filter((r) => r.actor === 'front' && r.epoch === 5).map((r) => [r.step, r.turnStep, r.final])).toEqual([[34, 1, false], [35, 2, false], [36, 3, true]]);
  });

  it('step 20\'s commit: the held call with its arguments and no result, the state it set', () => {
    const d = stepDetailOf(v, 20)!;
    expect(d.call).toMatchObject({ tool: 'lookup_order', state: 'held', arguments: { order: 'A-20481' }, held: { reason: 'approval' } });
    expect(d.call!.result).toBeUndefined();
    expect(d.state.changed).toEqual([{ key: 'waiting', change: 'added', after: 'lookup_order' }]);
    expect(d.model).toBeUndefined();
  });

  it('a consumed message carries the payload its sender sent', () => {
    const d = stepDetailOf(v, 17)!;
    expect(d.consumed).toHaveLength(1);
    expect(d.consumed[0]).toMatchObject({ kind: 'lookup_request', from: 'front', fromStep: 16, payload: { order: 'A-20481' } });
  });

  it('each step\'s trace is its turn\'s: the root, a span a step, 3 to 6 spans under the step, the step\'s span named', () => {
    for (const r of v.rows) {
      const t = stepTraceOf(v, r.step)!;
      expect(t.spans[0]!.name).toBe('arbor.turn');
      expect(t.spans.find((s) => s.id === t.stepSpan)!.step).toBe(r.step);
      const under = t.spans.filter((s) => s.parent === t.stepSpan).length;
      expect(under, `step ${r.step}`).toBeGreaterThanOrEqual(3);
      expect(under, `step ${r.step}`).toBeLessThanOrEqual(6);
    }
    const t32 = stepTraceOf(v, 32)!;
    expect(t32.spans.find((s) => s.name === 'arbor.llm.generate')!.error).toBe('model returned no tool call');
  });
});

describe('the ledger mock, live', () => {
  beforeEach(() => { resetLiveMocks(); resetLedgerMocks(); });

  it('appends the overview\'s new steps at front\'s turn, the new spend shared between them, the last at its tail row', () => {
    const rnd = () => 0.5;
    const m0 = liveMock(SESSION.id, 0, rnd);
    const before = tickLedger(undefined, m0.view);
    const m1 = tick(m0, 20_000, rnd);
    const store = new Map<number, Spec>();
    const after = tickLedger(before, m1.view, store);
    expect(after.rows.slice(0, 36)).toEqual(before.rows);
    const added = after.rows.slice(36);
    expect(added.map((r) => r.step)).toEqual(Array.from({ length: m1.view.steps.count - 36 }, (_, i) => 37 + i));
    expect(added.every((r) => r.actor === 'front')).toBe(true);
    expect(after.rows.reduce((t, r) => t + r.cost, 0)).toBe(m1.view.spend.spent);
    const last = m1.view.recentActivity[m1.view.recentActivity.length - 1]!;
    expect(added[added.length - 1]).toMatchObject({ step: last.step, at: last.at, final: true, epoch: m1.view.steps.turn!.number });
    // each live turn's steps: the first consumes, the last replies
    for (const e of new Set(added.map((r) => r.epoch))) {
      const turn = added.filter((r) => r.epoch === e);
      expect(turn[0]!.consumed.length, `turn ${e}`).toBe(1);
      expect(turn[turn.length - 1]!.sent[0]?.to, `turn ${e}`).toBeNull();
    }
    // the store keeps their specs for the step reads
    expect(stepDetailOf(after, added[0]!.step, store)?.consumed[0]?.kind).toBe('user_msg');
  });

  it('is pure: the same overview reads the same ledger, and an unchanged read adds nothing', () => {
    const v = sessionOverviewView();
    expect(tickLedger(undefined, v)).toEqual(tickLedger(undefined, v));
    const once = tickLedger(undefined, v);
    expect(tickLedger(once, v).rows).toEqual(once.rows);
  });

  it('the loaders read the overview\'s live mock; a step past the ledger is not found', async () => {
    const v = await sessionLedger(SESSION.id, 0, () => 0.5);
    expect(v.rows).toHaveLength(36);
    await expect(ledgerStep(SESSION.id, 999, 0, () => 0.5)).rejects.toMatchObject({ code: 'not_found.step' });
  });
});

describe('the ledger mock serves around_step and after by the node\'s rules', () => {
  const v = ledgerViewOf(sessionOverviewView());
  const total = v.rows.length;

  it('around: a page holding the step near its middle, with both cursors; full from step 1 near the start, the newest page near the end', () => {
    const mid = aroundOf(v, 18, 10);
    expect(mid.rows.map((r) => r.step)).toEqual([13, 14, 15, 16, 17, 18, 19, 20, 21, 22]);
    expect(mid.older).toEqual({ beforeStep: 13 });
    expect(mid.newer).toEqual({ after: v.rows.find((r) => r.step === 22)!.pos, more: true });
    const start = aroundOf(v, 2, 10);
    expect(start.rows.map((r) => r.step)).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]);
    expect(start.older).toBeUndefined();
    const end = aroundOf(v, total - 1, 10);
    expect(end.rows.map((r) => r.step)).toEqual(pageOf(v, undefined, 10).rows.map((r) => r.step));
    expect(end.newer?.more).toBe(false);
  });

  it('around: a step below 1 or past the count is not_found.step', () => {
    expect(() => aroundOf(v, 0)).toThrowError(expect.objectContaining({ code: 'not_found.step' }));
    expect(() => aroundOf(v, total + 1)).toThrowError(expect.objectContaining({ code: 'not_found.step' }));
  });

  it('after: the steps past the position, oldest first, `newer` always there; `more` while steps lie past the page', () => {
    const at = v.rows.find((r) => r.step === 10)!.pos;
    const page = afterOf(v, at, 5);
    expect(page.rows.filter((r) => r.pos > at).map((r) => r.step)).toEqual([11, 12, 13, 14, 15]);
    expect(page.newer).toEqual({ after: v.rows.find((r) => r.step === 15)!.pos, more: true });
    const head = v.rows[total - 1]!.pos;
    const none = afterOf(v, head);
    expect(none.rows).toEqual([]);
    expect(none.newer).toEqual({ after: head, more: false });
  });
});

describe('mergePages with an around page', () => {
  const v = ledgerViewOf(sessionOverviewView());
  const newest = pageOf(v, undefined, 5);
  const first = newest.rows[0]!.step;

  it('holds the newest page back until the loaded steps reach it: no gap is drawn as contiguous', () => {
    const around = aroundOf(v, 5, 6);
    const m = mergePages(newest, { around });
    expect(m.rows.map((r) => r.step)).toEqual(around.rows.map((r) => r.step));
    expect(m.newer).toEqual(around.newer);
    // the forward read arrives at it: the newest joins, no cursor is left
    const later = afterOf(v, around.newer!.after, 100);
    const joined = mergePages(newest, { around, later: [later] });
    expect(joined.rows.map((r) => r.step)).toEqual(v.rows.filter((r) => r.step >= around.rows[0]!.step).map((r) => r.step));
    expect(joined.newer).toBeUndefined();
    expect(first).toBeGreaterThan(around.rows[around.rows.length - 1]!.step + 1);
  });

  it('a row sent again replaces the one held by its position, not duplicated; one that did not change stays the same object; a turn is replaced by its turn', () => {
    const around = aroundOf(v, 5, 6);
    const held = around.rows[2]!;
    const seen = new Map();
    const before = mergePages(newest, { around }, seen);
    const same = before.rows.find((r) => r.step === held.step)!;
    const changed = { ...held, summary: 'answered since' };
    const turn = around.turns?.[0];
    const later: typeof around = {
      ...around, rows: [{ ...around.rows[0]! }, changed],
      newer: { after: around.newer!.after, more: true },
      ...(turn ? { turns: [{ ...turn, steps: turn.steps + 1 }] } : {}),
    };
    const m = mergePages(newest, { around, later: [later] }, seen);
    expect(m.rows.filter((r) => r.pos === held.pos)).toHaveLength(1);
    expect(m.rows.find((r) => r.step === held.step)!.summary).toBe('answered since');
    expect(m.rows.find((r) => r.step === around.rows[0]!.step)).toBe(before.rows.find((r) => r.step === around.rows[0]!.step));
    expect(same).not.toBe(m.rows.find((r) => r.step === held.step));
    if (turn) expect(m.turns!.filter((t) => t.actor === turn.actor && t.epoch === turn.epoch)).toEqual([{ ...turn, steps: turn.steps + 1 }]);
  });
});
