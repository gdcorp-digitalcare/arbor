// The Quality API mappers against bodies a real node sent (the design-kit
// node, 2026-11-09, app care): three evals (helpful-reply judged, readable at
// 3; closes-cleanly free; polite-first run by no monitor that is on), three
// monitors (live on match, nextday 24h after, greeting off), a benchmark run
// on r1 and r2, an experiment with c1 run once, a probe.
import { describe, expect, it } from 'vitest';
import {
  benchmarksViewOf, changeLine, checkOf, durationMs, evalViewOf, evalsMatrixOf, experimentsViewOf, matcherOf, monitorViewOf, monitorsViewOf,
  probesViewOf, qualityHubOf, stageOf, windowOf,
} from '../quality';
import type { WireEvalPage, WireEvalsMatrix, WireExperimentRows, WireHeatmap, WireHub, WireMonitorPage, WireMonitors, WireProbes } from '../qualityWire';
import hubJson from '../__fixtures__/quality-hub.json';
import evalsJson from '../__fixtures__/quality-evals.json';
import evalJson from '../__fixtures__/quality-eval.json';
import monitorsJson from '../__fixtures__/quality-monitors.json';
import monitorJson from '../__fixtures__/quality-monitor.json';
import experimentsJson from '../__fixtures__/quality-experiments.json';
import benchmarksJson from '../__fixtures__/quality-benchmarks.json';
import probesJson from '../__fixtures__/quality-probes.json';

const HUB = hubJson as unknown as WireHub;
const EVALS = evalsJson as unknown as WireEvalsMatrix;
const EVAL = evalJson as unknown as WireEvalPage;
const MONITORS = monitorsJson as unknown as WireMonitors;
const MONITOR = monitorJson as unknown as WireMonitorPage;
const EXPERIMENTS = experimentsJson as unknown as WireExperimentRows;
const HEAT = benchmarksJson as unknown as WireHeatmap;
const PROBES = probesJson as unknown as WireProbes;
const AS_OF = '2026-11-09T23:00:00Z';

describe('the words the views share', () => {
  it('reads a Go duration, and the wire\'s window names as the page\'s', () => {
    expect(durationMs('24h0m0s')).toBe(86_400_000);
    expect(durationMs('1h30m0s')).toBe(5_400_000);
    expect(durationMs('1.5s')).toBe(1500);
    expect(durationMs(undefined)).toBe(0);
    expect([windowOf('24h'), windowOf('72h'), windowOf('7d'), windowOf('14d'), windowOf('1m')]).toEqual(['24h', '7d', '7d', '30d', '30d']);
  });

  it('a matcher\'s structure as the page\'s; a check as its own label', () => {
    expect(matcherOf({ when: { and: [{ actor_ran: { definition: 'front' } }, { not: { tool_called: { name: 'refund' } } }] }, once: true, window: { extend: 'steps', steps: 3 }, context: { turns: 2 } }))
      .toEqual({ when: { kind: 'and', of: [{ kind: 'actor_ran', actor: 'front' }, { kind: 'not', of: { kind: 'tool_called', tool: 'refund' } }] }, window: { kind: 'steps', n: 3 }, context: { kind: 'last_turns', n: 2 }, once: true });
    expect(matcherOf({ when: { session_closed: {} } })).toMatchObject({ window: { kind: 'natural' }, context: { kind: 'before' }, once: false });
    expect(checkOf({ slot: 'sent', kind: 'reply', match: '/refund/' })).toEqual({ kind: 'named', says: 'sent reply matching /refund/' });
    expect(checkOf({ slot: 'recorded', name: 'refunds the order' })).toEqual({ kind: 'named', says: 'refunds the order' });
    expect(changeLine(false, ['matcher', 'threshold'])).toBe('changed the matcher and the threshold');
  });
});

describe('view/quality on the hub', () => {
  const v = qualityHubOf('care', HUB);

  it('keeps the module\'s sentences, newest first, each with its tone and the page that owns it', () => {
    expect(v.asOf).toBe(HUB.window.until);
    expect(v.events.map((e) => [e.component, e.kind, e.tone])).toEqual([['experiment', 'run_done', 'note'], ['eval', 'below_threshold', 'bad'], ['monitor', 'off_with_dependents', 'warn']]);
    expect(v.events[1]).toMatchObject({ what: HUB.events[1]!.text, since: HUB.events[1]!.at, routes: { open: '/apps/care/quality/evals/helpful-reply' }, action: 'Open the eval' });
  });

  it('maps the counts as they are; what the hub does not carry is absent, not invented', () => {
    expect(v.new).toBe(false);
    expect(v.components).toEqual({
      evals: { count: 3, failing: 1 },
      monitors: { on: 2, graded: HUB.counts.monitors.graded_week, clipped: 0 },
      experiments: { open: 1, awaitingRun: 0, ready: 0 },
      benchmarks: { revision: 'r2', green: 0, yellow: 1, red: 0, notRun: 0, running: 0 },
      probes: { recent: 1 },
    });
    expect(v.grades).toBeUndefined();
    expect(v.spend.today).toBeUndefined();
    // the environment the view names (`env`, on every quality view since the fix pass), never the console's host
    expect(v.head).toEqual({ name: 'care', environment: 'local' });
    expect(qualityHubOf('care', { ...HUB, env: 'staging' }).head.environment).toBe('staging');
  });

  it('spend by component in micro-dollars, the holdout runs as the confirmations', () => {
    expect(v.spend.byComponent.map((x) => x.component)).toEqual(['monitors', 'experiment_runs', 'confirmations', 'benchmark_runs', 'probes', 'on_demand']);
    expect(v.spend.byComponent[0]).toEqual({ component: 'monitors', spent: HUB.spend[0]!.micros, prior: HUB.spend[0]!.prior_micros });
  });
});

describe('view/quality/evals on the matrix', () => {
  const v = evalsMatrixOf('care', EVALS);

  it('rows in their tiers, by name; a revision written r2; a cell with no grade is null', () => {
    expect(v.window).toBe('7d');
    expect(v.revisions).toEqual([{ revision: 'r2', ingresses: ['latest'] }]);
    expect(v.rows.map((r) => [r.name, r.tier])).toEqual([['helpful-reply', 'failing'], ['polite-first', 'not_run'], ['closes-cleanly', 'passing']]);
    const helpful = v.rows[0]!;
    expect(helpful).toMatchObject({ version: 'v1', threshold: 0.7, readableN: 3, monitors: 2, experiment: {} });
    expect(helpful.cells[0]!.cell).toEqual({ mean: EVALS.rows[1]!.cells[0]!.grade.mean, n: 12 });
    expect(helpful.costPerGrade).toBe(Math.round(8786 / 12));
    expect(v.rows[1]!.cells[0]!.cell).toBeNull();
    // the row carries no matcher: the condition's words are absent
    expect(helpful.when).toBeUndefined();
  });
});

describe('view/quality/evals/{eval} on the eval', () => {
  const v = evalViewOf('care', EVAL);

  it('the eval as written: its matcher, its judge (the shipped grader), its line', () => {
    expect(v.eval).toMatchObject({ name: 'helpful-reply', version: 'v1', author: 'richard', note: EVAL.eval.note });
    expect(v.eval.definition).toMatchObject({ matcher: { when: { kind: 'actor_ran', actor: 'front' }, window: { kind: 'natural' } }, checks: [], judge: { agent: 'arbor-quality:grader', grade: 'score', scores: ['score'] }, threshold: 0.7, readableN: 3 });
    expect(v.eval.definition.judge!.model).toBeUndefined();
  });

  it('the trend: a bucket a day over the window, the grades in today\'s, a series per live revision; the measures the same way', () => {
    expect(v.trend.bucketMs).toBe(86_400_000);
    expect(v.trend.series).toHaveLength(1);
    const s = v.trend.series[0]!;
    expect(s.revision).toBe('r2');
    expect(s.points.at(-1)).toEqual({ mean: EVAL.trend[0]!.grade.mean, n: 12 });
    expect(s.points.filter(Boolean)).toHaveLength(1);
    expect(v.measures.map((m) => m.name)).toEqual(['tone']);
    expect(v.live).toEqual([{ revision: 'r2', cell: { mean: EVAL.trend[0]!.grade.mean, n: 12 } }]);
  });

  it('who uses it, the week\'s spend, the versions and the recent grades of every source', () => {
    expect(v.usedBy.monitors.map((m) => [m.name, m.on, m.trigger])).toEqual([['live', true, { kind: 'on_match' }], ['nextday', true, { kind: 'after', ms: 86_400_000 }]]);
    expect(v.usedBy.experiments).toEqual([{ id: EVAL.experiments[0]!.id, question: 'Does a warmer front prompt answer better?' }]);
    expect(v.usedBy.benchmarks).toEqual([{ id: 'care-basics', name: 'care-basics' }]);
    expect(v.spend).toMatchObject({ week: EVAL.week.micros, prior: 0 });
    expect(v.versions).toEqual([{ version: 'v1', at: EVAL.versions[0]!.at, by: 'richard', change: 'first version' }]);
    expect(v.recent).toHaveLength(EVAL.recent.items.length);
    const g = v.recent[0]!;
    expect(g).toMatchObject({ id: EVAL.recent.items[0]!.key, eval: 'helpful-reply', revision: 'r2', scalar: 0, measures: [{ name: 'tone', value: 0 }], cost: 921 });
    expect(g.session).toEqual({ id: EVAL.recent.items[0]!.session, label: EVAL.recent.items[0]!.session });
    // a run's grade names no monitor
    expect(g.monitor).toBeUndefined();
    expect(g.checks).toBeUndefined();
  });
});

describe('view/quality/monitors and a monitor', () => {
  it('the list: each policy in the page\'s words, the week\'s tally, the evals no monitor runs', () => {
    const v = monitorsViewOf('care', MONITORS, AS_OF);
    expect(v.monitors.map((m) => [m.name, m.on])).toEqual([['greeting', false], ['live', true], ['nextday', true]]);
    const nextday = v.monitors[2]!;
    expect(nextday).toMatchObject({ evals: ['helpful-reply'], sample: { rate: 0.5, ceilingPerHour: 20 }, trigger: { kind: 'after', ms: 86_400_000 }, filter: { ingresses: [] } });
    expect(v.totals.due).toBe(MONITORS.items.reduce((a, x) => a + x.due_now, 0));
    expect(v.totals.prior).toBeUndefined();
    expect(v.unmonitored).toEqual(['polite-first']);
  });

  it('the monitor: the days, its evals\' means, its grades with their eval read from the key', () => {
    const v = monitorViewOf('care', MONITOR, AS_OF);
    expect(v.days).toHaveLength(MONITOR.days.length);
    expect(v.days.at(-1)).toMatchObject({ matched: 9, graded: 9, spend: 5617 });
    expect(v.monitor.week.graded).toBe(9);
    expect(v.perEval).toEqual([{ eval: 'helpful-reply', cell: { mean: 0.5, n: 8 } }, { eval: 'closes-cleanly', cell: { mean: 1, n: 1 } }]);
    expect(v.due).toEqual([]);
    expect(new Set(v.recent.map((g) => g.eval))).toEqual(new Set(['helpful-reply', 'closes-cleanly']));
    expect(v.recent.every((g) => g.monitor === 'live')).toBe(true);
  });
});

describe('the offline lists', () => {
  it('view/quality/experiments: the stage read from the status, the current candidate and its latest run', () => {
    const v = experimentsViewOf('care', EXPERIMENTS, AS_OF);
    expect(v.totals).toEqual({ open: 1, awaitingRun: 0, ready: 0, concluded: 0 });
    expect(v.experiments[0]).toMatchObject({ base: 'r2', stage: 'to_read', current: { id: 'c1', keys: 1 }, cases: { total: 2 }, latest: { best: 'c1', delta: -0.25, better: 0, of: 1 }, spend: 6604 });
    expect(v.experiments[0]!.by).toBeUndefined();
    expect(stageOf({ ...EXPERIMENTS.items[0]!, confirmed: true })).toBe('ready');
    expect(stageOf({ ...EXPERIMENTS.items[0]!, current: { name: 'c2', status: 'proposed', keys: [] } })).toBe('awaiting_run');
  });

  it('view/quality/benchmarks: the revisions newest first, the serving one the latest label\'s, a poor band red', () => {
    const v = benchmarksViewOf('care', HEAT, AS_OF);
    expect(v.revisions).toEqual([{ revision: 'r2', serving: ['latest'] }, { revision: 'r1', serving: [] }]);
    expect(v.cells[0]).toEqual({ benchmark: 'care-basics', revision: 'r2', state: 'done', score: 0.75, band: 'acceptable', run: HEAT.rows[0]!.cells[0]!.run });
    expect(v.cells[1]!.score).toBeUndefined();
    expect(benchmarksViewOf('care', { ...HEAT, rows: [{ ...HEAT.rows[0]!, cells: [{ revision: 2, state: 'done', score: { mean: 0.3, n: 2 }, band: 'poor' }] }] }, AS_OF).cells[0]!.band).toBe('below');
  });

  it('view/quality/probes: the change as lines, the fork point a ledger position, nothing kept', () => {
    const v = probesViewOf('care', PROBES, AS_OF);
    expect(v.probes[0]).toMatchObject({ by: 'richard', status: 'done', revision: 'r2', position: 675, kept: null, changes: [{ key: 'var.FRONT_PROMPT', to: PROBES.items[0]!.overlay!['var.FRONT_PROMPT'] }] });
    expect(v.probes[0]!.step).toBeUndefined();
    expect(v.owners).toBeUndefined();
  });
});

describe('the environment every Quality page names', () => {
  it('is the view\'s own `env`, on every list and page the module serves', () => {
    const at = '2026-11-10T00:00:00Z';
    const heads = [
      evalsMatrixOf('care', EVALS).head, evalViewOf('care', EVAL).head, monitorsViewOf('care', MONITORS, at).head, monitorViewOf('care', MONITOR, at).head,
      experimentsViewOf('care', EXPERIMENTS, at).head, benchmarksViewOf('care', HEAT, at).head, probesViewOf('care', PROBES, at).head,
    ];
    expect(heads.map((h) => h.environment)).toEqual(Array(7).fill('local'));
  });
});
