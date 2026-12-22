// The Quality mock's offline half: experiments, benchmarks and probes, and a
// session's Quality, built once from the live history. Each case is kept from a
// real grade of that history; a run's arms are the owner's (an experiment's
// base and candidates, a benchmark's revision); every number is a mean of
// replay grades; the hub's counts and events about them agree with the pages.
import { describe, expect, it, vi } from 'vitest';
import {
  bandOf, baseGrades, benchmarkViewAt, benchmarksViewAt, cellViewAt, composeExperiment, experimentViewAt, experimentsViewAt, probesViewAt, qualityHubView,
  runViewAt, sessionQualityViewAt,
} from '../mock/quality';
import {
  benchmarkLoaders, cellLoaders, experimentLoaders, runLoaders,
} from '../quality';
import { SESSION } from '../../story/pages/session-fixture';

const NOW0 = SESSION.now.getTime();

describe('experiments', () => {
  it('three open, one at each stage the hub names, newest first', () => {
    const v = experimentsViewAt();
    expect(v.experiments.map((x) => [x.id, x.stage])).toEqual([['refund-wording', 'awaiting_run'], ['shorter-replies', 'to_read'], ['lookup-first', 'ready']]);
    expect(v.totals).toEqual({ open: 3, awaitingRun: 1, ready: 1, concluded: 0 });
    const h = qualityHubView();
    expect(h.components.experiments).toEqual({ open: 3, awaitingRun: 1, ready: 1 });
    expect(h.events.filter((e) => e.component === 'experiment').map((e) => e.routes.open)).toEqual(['/apps/support/quality/experiments/shorter-replies', '/apps/support/quality/experiments/lookup-first']);
  });

  it('every one has a dropped candidate; the awaiting one\'s newest candidate never ran', () => {
    for (const x of experimentsViewAt().experiments) expect(x.dropped).toBe(1);
    const rw = experimentViewAt('refund-wording');
    expect(rw.candidates.map((c) => [c.id, c.status])).toEqual([['c2', 'proposed'], ['c1', 'dropped']]);
    expect(rw.scorecard?.rows[0]!.cells.map((c) => c.arm)).toEqual(['r1']);
  });

  it('a case is a real grade\'s slice: its session, its revision, the grade that found it', () => {
    const grades = baseGrades();
    const x = experimentViewAt('shorter-replies');
    const cases = x.cases!;
    expect(cases.length).toBe(10);
    expect(cases.filter((c) => c.role === 'confirmation').length).toBe(2);
    for (const c of cases) {
      expect(c.foundBy.kind).toBe('grade');
      const g = grades.find((k) => c.foundBy.kind === 'grade' && k.id === c.foundBy.grade)!;
      expect(g.session).toEqual(c.session);
      expect(g.eval).toBe('resolution');
      expect(c.session.id).not.toBe(SESSION.id);
    }
  });

  it('the scorecard: the latest run\'s deciding evals × live arms, deltas against the base; the lineage per run', () => {
    const x = experimentViewAt('shorter-replies');
    const sc = x.scorecard!;
    expect(sc.run).toBe(3);
    expect(sc.rows.map((r) => r.eval)).toEqual(['resolution', 'first-reply']);
    expect(sc.rows[0]!.cells.map((c) => c.arm)).toEqual(['r2', 'c2', 'c3']);
    expect(sc.rows[0]!.cells[0]!.delta).toBeUndefined();
    const res = sc.rows[0]!.cells;
    expect(res[1]!.delta).toBeCloseTo(res[1]!.cell!.mean - res[0]!.cell!.mean, 1);
    expect(x.confirmation).toBeUndefined();
    expect(x.lineage.map((l) => l.points.map((p) => p.run))).toEqual([[1, 2, 3], [1, 2, 3]]);
    expect(x.experiment.latest).toMatchObject({ number: 3, best: 'c2', better: 2, of: 2 });
  });

  it('confirmed: the confirmation band apart, green; the Confirm is its own run', () => {
    const x = experimentViewAt('lookup-first');
    expect(x.confirmation).toMatchObject({ green: true });
    expect(x.experiment.confirmed?.green).toBe(true);
    expect(x.runs[0]).toMatchObject({ kind: 'confirm', arms: ['r2', 'c2'] });
    expect(() => composeExperiment('support', NOW0, 'nope')).toThrow(/no experiment nope/);
  });

  it('a run: the grid of its cases × arms, the footer ranked by the objective; a cell its replay\'s grades', () => {
    const r = runViewAt('run_shorter-replies_3');
    expect(r.cells.length).toBe(r.cases.length * r.run.arms.length);
    expect(r.footer.kind).toBe('ranking');
    if (r.footer.kind === 'ranking') expect(r.footer.arms.find((a) => a.rank === 1)!.arm).toBe('c2');
    expect(r.fired.fired).toBeLessThanOrEqual(r.fired.of);
    const c = cellViewAt('run_shorter-replies_3', r.cases[0]!.id, 'c2');
    expect(c.baseline).toBe('r2');
    expect(c.columns.arm.some((l) => l.window)).toBe(true);
    expect(c.grades.every((g) => g.scalar !== null && g.scalar >= 0 && g.scalar <= 1)).toBe(true);
  });
});

describe('benchmarks', () => {
  it('four benchmarks × r2, r1; handoff under its acceptable band on r2; refunds never run on r1', () => {
    const v = benchmarksViewAt();
    expect(v.benchmarks.map((b) => b.id)).toEqual(['order-status', 'refunds', 'returns', 'handoff']);
    expect(v.revisions.map((r) => r.revision)).toEqual(['r2', 'r1']);
    const cell = (b: string, r: string) => v.cells.find((c) => c.benchmark === b && c.revision === r)!;
    expect(cell('handoff', 'r2').band).toBe('below');
    expect(cell('handoff', 'r1').band).toBe('acceptable');
    expect(cell('returns', 'r2').band).toBe('acceptable');
    expect(cell('refunds', 'r1').state).toBe('not_run');
    const h = qualityHubView().components.benchmarks;
    expect(h).toMatchObject({ revision: 'r2', green: 2, yellow: 1, red: 1 });
  });

  it('a score is the mean of every grade of its run; the band its two lines', () => {
    const b = benchmarkViewAt('handoff');
    const r2 = b.history[0]!;
    const run = runViewAt(r2.run!);
    const all = run.cells.flatMap((c) => c.grades.map((g) => g.scalar!));
    expect(r2.score).toBeCloseTo(all.reduce((a, v) => a + v, 0) / all.length, 6);
    expect(run.footer.kind).toBe('scores');
    expect(bandOf(0.85, { good: 0.85, acceptable: 0.7 })).toBe('good');
    expect(bandOf(0.7, { good: 0.85, acceptable: 0.7 })).toBe('acceptable');
    expect(bandOf(0.69, { good: 0.85, acceptable: 0.7 })).toBe('below');
    // one case copied from an experiment's
    expect(b.cases.some((c) => c.copiedFrom?.id === 'lookup-first')).toBe(true);
  });
});

describe('probes and the session', () => {
  it('three probes, newest first; the newest of support-main at step 20, kept as a case into order status', () => {
    const p = probesViewAt().probes;
    expect(p.length).toBe(3);
    expect(p.map((x) => x.at)).toEqual([...p.map((x) => x.at)].sort().reverse());
    expect(p[0]).toMatchObject({ session: { id: SESSION.id, label: 'support-main' }, step: 20, kept: { kind: 'case', owner: { id: 'order-status' } } });
    expect(p[2]!.kept).toMatchObject({ kind: 'experiment', id: 'refund-wording' });
    expect(benchmarkViewAt('order-status').cases.some((c) => c.foundBy?.kind === 'probe' && c.session?.id === SESSION.id)).toBe(true);
  });

  it('support-main\'s Quality: its one grade, what matched and was not graded, the probe, the case and its holder', () => {
    const v = sessionQualityViewAt();
    expect(v.head.id).toBe(SESSION.id);
    expect(v.grades.map((g) => [g.eval, g.slice.from, g.slice.to])).toEqual([['order-lookup', 20, 22]]);
    expect(v.ungraded.map((u) => u.reason).sort()).toEqual(['due', 'sampled_out', 'sampled_out']);
    expect(v.probes.map((x) => x.id)).toEqual(['p_0b41']);
    expect(v.holders.map((h) => h.id)).toEqual(['order-status']);
    // no random grade lands on the 85-second-old session
    expect(baseGrades().filter((g) => g.session.id === SESSION.id).length).toBe(1);
  });

  it('the API source reads each offline page from the module\'s view (the mappers are api/quality.ts\'s)', async () => {
    const seen: string[] = [];
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      seen.push(new URL(String(input), 'http://console.test').pathname);
      return new Response(JSON.stringify({ code: 'not_found.route', reason: 'stubbed' }), { status: 404 });
    });
    for (const l of [experimentLoaders('care', 'x'), runLoaders('care', 'r'), cellLoaders('care', 'r', 'c', 'a'), benchmarkLoaders('care', 'b')]) {
      await expect(l.api()).rejects.toMatchObject({ code: 'not_found.route' });
    }
    spy.mockRestore();
    expect(seen.map((p0) => p0.slice(p0.indexOf('/view/') + '/view/'.length))).toEqual(['quality/experiments/x', 'quality/experiments/x/cases', 'quality/runs/r', 'quality/runs/r/c/a', 'quality/benchmarks/b']);
  });
});
