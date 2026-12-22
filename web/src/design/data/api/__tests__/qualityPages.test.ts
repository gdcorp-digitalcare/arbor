// The Quality pages' second wiring pass against bodies a real node sent (the
// design-kit node, 2026-11-09, app care): a session's quality, the evals
// matrix's cell, and the offline pages (the experiment, a run, a cell, the
// benchmark).
import { describe, expect, it } from 'vitest';
import { benchmarkViewOf, cellViewOf, evalGradesOf, experimentViewOf, linesOf, runViewOf, sessionQualityOf, ungradedOf, verdictOf } from '../quality';
import type { WireBenchmarkPage, WireCellGrades, WireCellPage, WireExperimentCases, WireExperimentReport, WireRunView, WireSessionQualityView } from '../qualityWire';
import sessionJson from '../__fixtures__/view-quality-session-care.json';
import cellGradesJson from '../__fixtures__/quality-cell-grades.json';
import experimentJson from '../__fixtures__/quality-experiment.json';
import experimentCasesJson from '../__fixtures__/quality-experiment-cases.json';
import runJson from '../__fixtures__/quality-run.json';
import runBenchJson from '../__fixtures__/quality-run-benchmark.json';
import cellJson from '../__fixtures__/quality-cell.json';
import benchmarkJson from '../__fixtures__/quality-benchmark.json';

const SESSION = sessionJson as unknown as WireSessionQualityView;
const CELL_GRADES = cellGradesJson as unknown as WireCellGrades;
const EXPERIMENT = experimentJson as unknown as WireExperimentReport;
const EXPERIMENT_CASES = experimentCasesJson as unknown as WireExperimentCases;
const RUN = runJson as unknown as WireRunView;
const RUN_BENCH = runBenchJson as unknown as WireRunView;
const CELL = cellJson as unknown as WireCellPage;
const BENCHMARK = benchmarkJson as unknown as WireBenchmarkPage;
const AS_OF = '2026-11-09T23:00:00Z';

describe('view/quality on a session', () => {
  const v = sessionQualityOf(SESSION);

  it('draws the session\'s head beside the module\'s body', () => {
    expect(v.asOf).toBe(SESSION.as_of);
    expect(v.head).toMatchObject({ id: SESSION.head.id, app: 'care', revision: 'r3', ingress: 'latest', state: 'idle', kind: 'live' });
    expect(v.head.label).toBeUndefined();
    expect(v.labels).toEqual([{ key: 'arbor.ingress', value: 'latest' }]);
    expect(v.steps).toEqual({ count: 6 });
    expect(v.app).toBe('care');
    expect(v.evals).toEqual(['closes-cleanly', 'helpful-reply', 'polite-first']);
  });

  it('the grades newest first, each with its eval\'s line, the judge\'s reasoning and the session\'s revision', () => {
    expect(v.grades.map((g) => g.scalar)).toEqual([1, 0]);
    const [newest, oldest] = v.grades;
    expect(newest).toMatchObject({ eval: 'helpful-reply', version: 'v1', threshold: 0.7, monitor: 'live', revision: 'r3', cost: 322, measures: [{ name: 'tone', value: 1 }] });
    expect(newest!.at > oldest!.at).toBe(true);
    expect(oldest!.reasoning).toBe(SESSION.quality.grades[0]!.reason);
    expect(newest!.slice).toEqual({ from: 1782, to: 1788 });
    expect(newest!.checks).toBeUndefined();
    expect(new Set(v.grades.map((g) => g.id)).size).toBe(2);
  });

  it('the matches not graded and due, so the silence reads as policy', () => {
    expect(v.ungraded).toHaveLength(2);
    expect(v.ungraded[0]).toEqual({ eval: 'helpful-reply', slice: { from: 1751, to: 1754 }, monitor: 'nextday', reason: 'due', dueAt: '2026-11-11T00:59:32.653768Z' });
    expect(ungradedOf({ ...SESSION.quality.due[0]!, status: 'graded' })).toBeUndefined();
    expect(ungradedOf({ ...SESSION.quality.due[0]!, status: 'clipped', due_at: undefined })).toMatchObject({ reason: 'clipped' });
  });

  it('nothing tried from it: no probes, no cases, no holders', () => {
    expect(v.probes).toEqual([]);
    expect(v.cases).toEqual([]);
    expect(v.holders).toEqual([]);
  });

  it('a case kept from it: its number within its owner, its owner, its slice, the runs that replayed it with their numbers', () => {
    const w: WireSessionQualityView = { ...SESSION, quality: { ...SESSION.quality, cases: [{ case: 'k1', number: 3, name: 'late refund', slice: { from: 4, to: 9, fork: 3 }, benchmark: 'care-basics', runs: [{ id: 'run-1', number: 1 }, { id: 'run-2', number: 2 }] }] } };
    const c = sessionQualityOf(w).cases[0]!;
    expect(c).toMatchObject({ id: 'k1', number: 3, name: 'late refund', owner: { kind: 'benchmark', id: 'care-basics', name: 'care-basics' }, slice: { from: 4, to: 9 }, runs: [{ id: 'run-1', number: 1 }, { id: 'run-2', number: 2 }] });
    expect(c.replays).toBeUndefined();
    expect(sessionQualityOf(w).holders).toEqual([{ kind: 'benchmark', id: 'care-basics', name: 'care-basics' }]);
  });

  it('a live session is no replay; a replay session names its run, owner, case and arm', () => {
    expect(SESSION.quality.replay).toBeUndefined();
    expect(v.replay).toBeUndefined();
    const replay = { run: 'f0d2', run_number: 2, owner: { kind: 'experiment' as const, id: 'ad79' }, case: '2545', case_number: 1, arm: 'c1', repeat: '2' };
    expect(sessionQualityOf({ ...SESSION, quality: { ...SESSION.quality, replay } }).replay)
      .toEqual({ run: 'f0d2', runNumber: 2, owner: { kind: 'experiment', id: 'ad79' }, case: '2545', caseNumber: 1, arm: 'c1', repeat: '2' });
    const { case_number: _, repeat: __, ...gone } = replay;
    expect(sessionQualityOf({ ...SESSION, quality: { ...SESSION.quality, replay: gone } }).replay).toEqual({ run: 'f0d2', runNumber: 2, owner: { kind: 'experiment', id: 'ad79' }, case: '2545', arm: 'c1' });
  });
});

describe('view/quality/evals/{eval}/grades: the matrix\'s cell', () => {
  const v = evalGradesOf(CELL_GRADES);

  it('the cell\'s mean over its count against the eval\'s line, on the revision and window the page names', () => {
    expect(v).toMatchObject({ asOf: CELL_GRADES.as_of, eval: 'helpful-reply', revision: 'r3', window: '7d', cell: { mean: 0.5, n: 2 }, threshold: 0.7, readableN: 3 });
    expect(v.next).toBeUndefined();
    expect(evalGradesOf({ ...CELL_GRADES, cell: { mean: 0, n: 0 }, items: [] }).cell).toBeNull();
  });

  it('the grades newest first, each with its checks counted and the monitor that asked', () => {
    expect(v.grades.map((g) => g.scalar)).toEqual([1, 0]);
    expect(v.grades[0]).toMatchObject({ eval: 'helpful-reply', version: 'v1', revision: 'r3', monitor: 'live', cost: 322, slice: { from: 1782, to: 1788 }, checks: { passed: 0, failed: [] } });
    expect(v.grades[0]!.id).toBe(CELL_GRADES.items[0]!.key);
    expect(v.grades[0]!.partial).toBeUndefined();
  });

  it('keeps the paging cursor', () => {
    expect(evalGradesOf({ ...CELL_GRADES, items: CELL_GRADES.items.slice(0, 1), next: 'abc' }).next).toBe('abc');
  });
});

describe('view/quality/experiments/{id}: the experiment', () => {
  const v = experimentViewOf('care', EXPERIMENT, EXPERIMENT_CASES, AS_OF);
  const run = EXPERIMENT.runs[0]!.run;

  it('the head: the question, the base, its stage from the status and the latest run, who opened it, the spend over its runs', () => {
    expect(v.experiment).toMatchObject({ id: EXPERIMENT.experiment.id, question: 'Does a warmer front prompt answer better?', base: 'r2', stage: 'to_read', by: 'richard', current: { id: 'c1', keys: 1 }, live: 1, dropped: 0, spend: 6604 });
    expect(v.experiment.latest).toEqual({ run, number: 1, at: EXPERIMENT.latest!.at, best: 'c1', delta: -0.25, better: 0, of: 1 });
    expect(v.experiment.confirmed).toBeUndefined();
    expect(v.confirmation).toBeUndefined();
  });

  it('leaves out what the report does not carry: the note, the gather, the objective\'s weights and cost term, the eval lines, the cases and their counts', () => {
    expect(v.experiment.note).toBeUndefined();
    expect(v.experiment.gather).toBeUndefined();
    expect(v.experiment.costWeight).toBeUndefined();
    expect(v.experiment.decides).toEqual([{ eval: 'helpful-reply' }]);
    expect(v.experiment.cases).toEqual({});
    expect(v.cases).toBeUndefined();
    expect(v.matches).toEqual([]);
  });

  it('the scorecard: the deciding evals × the base and the live candidates, deltas, measures, cost per arm', () => {
    expect(v.scorecard).toEqual({
      run: 1,
      rows: [{ eval: 'helpful-reply', cells: [
        { arm: 'base', cell: { mean: 1, n: 4 }, measures: [{ name: 'tone', cell: { mean: 1, n: 4 } }] },
        { arm: 'c1', cell: { mean: 0.75, n: 4 }, delta: -0.25, measures: [{ name: 'tone', cell: { mean: 0.75, n: 4 } }] },
      ] }],
      cost: [{ arm: 'base', cost: 3957 }, { arm: 'c1', cost: 2647 }],
    });
  });

  it('a dropped candidate is hidden from the scorecard and counted', () => {
    const w: WireExperimentReport = { ...EXPERIMENT, candidates: EXPERIMENT.candidates.map((c) => ({ ...c, status: 'dropped' as const })) };
    const d = experimentViewOf('care', w, undefined, AS_OF);
    expect(d.scorecard!.rows[0]!.cells.map((c) => c.arm)).toEqual(['base']);
    expect(d.experiment.dropped).toBe(1);
    expect(d.experiment.current).toBeUndefined();
    expect(d.experiment.stage).toBe('awaiting_run');
  });

  it('the runs numbered in order, their arms the base and the candidates that name them, the lineage per run', () => {
    expect(v.runs).toEqual([{
      id: run, number: 1, owner: { kind: 'experiment', id: EXPERIMENT.experiment.id, name: 'Does a warmer front prompt answer better?' }, kind: 'run', arms: ['base', 'c1'],
      at: EXPERIMENT.runs[0]!.created_at, by: 'richard', status: 'done', cost: 6604,
      evalVersions: [{ eval: 'closes-cleanly', version: 'v1' }, { eval: 'helpful-reply', version: 'v1' }, { eval: 'polite-first', version: 'v1' }], versionsChanged: false,
      verdict: { best: 'c1', delta: -0.25, better: 0, of: 1 },
    }]);
    expect(v.runs[0]!.progress).toBeUndefined();
    expect(v.candidates).toEqual([{ id: 'c1', status: 'run', at: EXPERIMENT.candidates[0]!.created_at, by: 'richard', note: 'warmer, with a next step', changes: [{ key: 'var.FRONT_PROMPT', to: EXPERIMENT.candidates[0]!.overlay['var.FRONT_PROMPT'] }], runs: [1], best: -0.25 }]);
    expect(v.lineage).toEqual([{ eval: 'helpful-reply', points: [{ run: 1, baseline: 1, best: 0.75, candidate: 'c1' }] }]);
  });

  it('a gather in words\' parts, its window in days, its new matches by session and position', () => {
    const w: WireExperimentReport = { ...EXPERIMENT, new_matches: 2, experiment: { ...EXPERIMENT.experiment, gather: { eval: 'helpful-reply', window: '720h0m0s' as unknown as number, revision: 2, labels: { tier: 'gold' } }, objective: { evals: [{ eval: 'helpful-reply', weight: 0.7 }], cost_weight: 0.1 } } };
    const g = experimentViewOf('care', w, { ...EXPERIMENT_CASES, matches: [{ session: 'care.s1', from: 40 }], gather_last_run: '2026-11-09T20:00:00Z' }, AS_OF);
    expect(g.experiment.gather).toEqual({ eval: 'helpful-reply', bounds: { days: 30, revisions: ['r2'], labels: [{ key: 'tier', value: 'gold' }] }, lastAt: '2026-11-09T20:00:00Z', newSince: 2 });
    expect(g.experiment.decides).toEqual([{ eval: 'helpful-reply', weight: 0.7 }]);
    expect(g.experiment.costWeight).toBe(0.1);
    expect(g.matches).toEqual([{ id: 'care.s1@40', session: { id: 'care.s1', label: 'care.s1' }, slice: { from: 40 } }]);
  });

  it('no verdict without a candidate arm', () => {
    expect(verdictOf({ ...EXPERIMENT.latest!, arms: EXPERIMENT.latest!.arms.filter((a) => !a.candidate) }, ['helpful-reply'])).toBeUndefined();
  });
});

describe('view/quality/runs/{run}: the run', () => {
  it('an experiment\'s run: the head in the drawer\'s words, the grid of its cases × arms, the footer ranked by the objective', () => {
    const v = runViewOf(RUN, AS_OF);
    expect(v.run).toMatchObject({ id: RUN.head.id, owner: { kind: 'experiment', id: RUN.head.owner.id }, kind: 'run', arms: ['base', 'c1'], by: 'richard', status: 'done', progress: { done: 4, of: 4 }, cost: 6604 });
    expect(v.run.evalVersions).toEqual([{ eval: 'closes-cleanly', version: 'v1' }, { eval: 'helpful-reply', version: 'v1' }, { eval: 'polite-first', version: 'v1' }]);
    expect(v.run.number).toBeUndefined();
    expect(v.run.scores).toBeUndefined();
    expect(v.cases).toEqual(RUN.cases.map((id) => ({ id })));
    expect(v.cells).toHaveLength(4);
    expect(v.cells[3]).toEqual({ case: RUN.cases[1], arm: 'c1', grades: [{ eval: 'helpful-reply', scalar: 1 }, { eval: 'helpful-reply', scalar: 0 }], didNotFire: [], cost: 1714 });
    expect(v.footer).toEqual({ kind: 'ranking', arms: [{ arm: 'base', score: 1, delta: 0, cost: 3957, rank: 1 }, { arm: 'c1', score: 0.75, delta: -0.25, cost: 2647, rank: 2 }] });
    expect(v.fired).toEqual({ fired: 4, of: 4 });
  });

  it('a benchmark\'s run: the score per revision in its band, an arm with no grade unscored, a failed replay with its reason', () => {
    const v = runViewOf(RUN_BENCH, AS_OF);
    expect(v.run).toMatchObject({ owner: { kind: 'benchmark', id: 'care-basics', name: 'care-basics' }, arms: ['r1', 'r2'], scores: [{ arm: 'r2', score: 0.75 }] });
    expect(v.footer).toEqual({ kind: 'scores', bands: { good: 0.8, acceptable: 0.6 }, arms: [{ arm: 'r1', cost: 0 }, { arm: 'r2', score: 0.75, band: 'acceptable', cost: 4404 }] });
    expect(v.cells[0]!.failed).toEqual({ reason: RUN_BENCH.cells[0]!.end_reason });
    expect(v.cells.filter((c) => c.failed)).toHaveLength(2);
    expect(v.fired).toEqual({ fired: 2, of: 2 });
  });
});

describe('view/quality/runs/{run}/{case}/{arm}: the cell', () => {
  const v = cellViewOf(CELL, AS_OF);

  it('the cell: the run and its owner, the case row, the arm against its baseline, the first difference, the cost as the grid counts it', () => {
    expect(v.run).toEqual({ id: CELL.head.id, owner: { kind: 'experiment', id: CELL.head.owner.id, name: CELL.head.owner.id } });
    expect(v.case).toEqual({ id: CELL.case.id, name: 'address change', owner: v.run.owner, role: 'tuning', regression: false, session: { id: CELL.case.session, label: CELL.case.session }, at: CELL.case.created_at, by: 'richard' });
    expect(v.case.number).toBeUndefined();
    expect(v.case.foundBy).toBeUndefined();
    expect([v.arm, v.baseline, v.divergence]).toEqual(['c1', 'base', 0]);
    expect(v.cost).toBe(149 + 378 + 406);
    expect(v.didNotFire).toBeUndefined();
  });

  it('the grades with their checks counted and the judge\'s reasoning; no line, which the cell does not carry', () => {
    expect(v.grades).toHaveLength(2);
    expect(v.grades[0]).toEqual({ eval: 'helpful-reply', version: 'v1', scalar: 1, measures: [{ name: 'tone', value: 1 }], checks: { passed: 0, failed: [] }, reasoning: CELL.grades[0]!.judge!.reason, cost: 378 });
    expect(v.grades[0]!.threshold).toBeUndefined();
  });

  it('the readings: the original\'s kept steps, a gone replay\'s transcript read a line a step with the judged part marked', () => {
    expect(v.columns.original.map((l) => [l.step, l.who])).toEqual(CELL.transcripts.original!.steps.map((st) => [st.pos, st.actor]));
    expect(v.columns.original[0]!.text).toBe(CELL.transcripts.original!.steps[0]!.summary!.trim());
    expect(v.columns.arm.length).toBeGreaterThan(3);
    expect(v.columns.arm[0]).toMatchObject({ step: 1271, who: 'supervisor', window: false });
    expect(v.columns.arm.some((l) => l.window)).toBe(true);
    expect(v.columns.baseline.length).toBeGreaterThan(0);
    expect(linesOf(null)).toEqual([]);
  });
});

describe('view/quality/benchmarks/{name}: the benchmark', () => {
  const v = benchmarkViewOf('care', BENCHMARK, AS_OF);
  const run = BENCHMARK.runs[0]!.id;

  it('the benchmark: its note, its bands, its case count, who set it; the evals its history names, without their lines', () => {
    expect(v.benchmark).toEqual({ id: 'care-basics', name: 'care-basics', bands: { good: 0.8, acceptable: 0.6 }, cases: 2, note: 'The everyday questions: an address change, a refund.', everyRevision: false, by: 'richard', at: BENCHMARK.benchmark.updated_at });
    expect(v.evals).toEqual([{ eval: 'helpful-reply' }]);
  });

  it('the history newest first: a scored revision in its band, one run and not scored left without a score, no serving mark', () => {
    expect(v.history).toEqual([
      { revision: 'r2', score: 0.75, band: 'acceptable', perEval: [{ eval: 'helpful-reply', cell: { mean: 0.75, n: 4 } }], cost: 4404, run },
      { revision: 'r1', perEval: [{ eval: 'helpful-reply', cell: null }], cost: 0, run },
    ]);
    expect(v.history[0]!.serving).toBeUndefined();
  });

  it('the cases as rows: name, session, who kept them, their role; no number, slice or provenance', () => {
    expect(v.cases[0]).toEqual({ id: BENCHMARK.cases[0]!.id, name: 'address change', owner: { kind: 'benchmark', id: 'care-basics', name: 'care-basics' }, role: 'tuning', regression: false, session: { id: BENCHMARK.cases[0]!.session, label: BENCHMARK.cases[0]!.session }, at: BENCHMARK.cases[0]!.created_at, by: 'richard' });
  });

  it('the runs numbered in order, each with its arms, its progress and its score per revision', () => {
    expect(v.runs).toEqual([{ id: run, number: 1, owner: { kind: 'benchmark', id: 'care-basics', name: 'care-basics' }, kind: 'run', arms: ['r1', 'r2'], at: BENCHMARK.runs[0]!.created_at, by: 'richard', status: 'done', progress: { done: 4, of: 4 }, cost: 4404, scores: [{ arm: 'r2', score: 0.75 }] }]);
    expect(v.runs[0]!.evalVersions).toBeUndefined();
  });
});
