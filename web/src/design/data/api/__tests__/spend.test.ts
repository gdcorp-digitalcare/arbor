// The Spend views' mappers against bodies a real node sent (the design-kit
// node, 2026-11-09, `--env-name local`): care's view/spend over a day by
// actor and over a week by model, and the environment's views/spend over a day;
// brought to the fixed wire by hand (2026-11-10: `quality.beside_micros` and
// `beside_prior_micros`; a model's `api` where `provider` was the API, no
// provider record, as the node sends it now).
import { describe, expect, it } from 'vitest';
import { appSpendOf, capHitOf, envSpendOf, lanesByKey, limitsOf } from '../spend';
import type { WireAppSpend, WireEnvSpend } from '../envWire';
import careJson from '../__fixtures__/view-spend-care.json';
import careModelJson from '../__fixtures__/view-spend-care-model.json';
import envJson from '../__fixtures__/views-spend.json';

const CARE = careJson as unknown as WireAppSpend;
const CARE_MODEL = careModelJson as unknown as WireAppSpend;
const ENV = envJson as unknown as WireEnvSpend;

describe("an app's view/spend on the page", () => {
  const v = appSpendOf(CARE);

  it('heads the page with the app and the environment the node names', () => {
    expect(v.head).toEqual({ name: 'care', environment: 'local' });
    expect([v.window, v.cut]).toEqual(['24h', 'actor']);
  });

  it('keeps the money in micro-dollars: the strip of five windows, the rate, the unit economics', () => {
    expect(v.strip.map((t) => t.window)).toEqual(['24h', '72h', '7d', '14d', '1m']);
    expect(v.strip[0]).toEqual({ window: '24h', spent: CARE.strip[0]!.spent_micros, prior: CARE.strip[0]!.prior_micros });
    expect(v.rate).toEqual({ perHour: CARE.rate.per_hour_micros, monthToDate: CARE.rate.month_to_date_micros, monthProjected: CARE.rate.month_projected_micros, lastMonth: CARE.rate.last_month_micros });
    expect(v.unit.median).toEqual(CARE.unit.median_micros);
    expect(v.unit.sessions.value).toBe(7);
    expect(v.unpriced).toBe(2);
    expect(v.split).toEqual({ model: CARE.split.model_micros, tool: CARE.split.tool_micros });
  });

  it('gives each series a lane by its place, and the cut\'s row the same key\'s', () => {
    expect(v.chart.series.map((x) => [x.key, x.lane])).toEqual([['front', 1], ['researcher', 2], ['observer', 3], ['supervisor', 4]]);
    expect(v.chart.bucketMs).toBe(3_600_000);
    expect(v.rows.find((r) => r.key === 'front')).toMatchObject({ lane: 1, spent: 2201, tokensIn: 16048, tokensOut: 4125, calls: 11 });
    expect(lanesByKey(['a', 'b', 'a', 'c', 'd', 'e', 'f', 'g', 'h', 'i']).get('i')).toBe(1);
  });

  it('keeps the quality components and the tools as the node lists them; the quality spend beside the total, never in it', () => {
    expect(v.quality.components.map((c) => c.name)).toEqual(['monitors', 'experiment_runs', 'holdout_runs', 'benchmark_runs', 'probes', 'on_demand']);
    expect(v.quality).toMatchObject({ spent: 19749, prior: CARE.quality.beside_prior_micros, beside: true });
    // larger than the day's total: the module's own sessions, which the total leaves out
    expect(v.quality.spent).toBeGreaterThan(v.strip[0]!.spent);
    expect(v.tools).toEqual([{ name: 'recall', calls: 1, spent: 0 }, { name: 'spawn', calls: 1, spent: 0 }]);
  });

  it('writes a costly session\'s revision as the pages do, and names it by its id when it has no external id', () => {
    expect(v.top[0]).toMatchObject({ id: CARE.top[0]!.id, revision: 'r2', actors: 4, steps: 20, spent: 913, capped: false, live: false });
    expect(v.top[0]!.label).toBeUndefined();
    expect(v.top[0]!.perStep).toEqual(CARE.top[0]!.per_step_micros);
  });

  it('reads the limits latest pins and leaves the unset ones absent, never the defaults filled in', () => {
    expect(v.limits).toEqual({ revision: 'r3', budget: { sessionMicros: 500_000 }, caps: [] });
    expect(v.limits.steps).toBeUndefined();
    expect(v.capHits).toEqual({ lines: [], sessions: 0 });
    expect(v.truncated).toBeUndefined();
  });

  it('a week by model: the model\'s id as key and label', () => {
    const m = appSpendOf(CARE_MODEL);
    expect([m.window, m.cut]).toEqual(['7d', 'model']);
    expect(m.rows.map((r) => [r.key, r.lane])).toEqual([['@cf/qwen/qwen3-30b-a3b-fp8', 1]]);
  });
});

describe('the caps on the page', () => {
  const limits: WireAppSpend['limits'] = {
    revision: 4,
    budget: { session_micros: 100_000, soft_pct: 70, on_exhausted: 'refuse' },
    steps: { cap: 2000 },
    caps: [{ counter: 'cost_micros', scope: 'session', thresholds: [{ at: 80_000, action: 'notify' }, { at: 100_000, action: 'stop' }] }],
    actors: { triage: [{ counter: 'steps', scope: 'actor', thresholds: [{ at: 400, action: 'notify' }] }] },
  };

  it('a line a threshold, under the flat key that sets it', () => {
    const l = limitsOf(limits);
    expect(l).toMatchObject({ revision: 'r4', budget: { sessionMicros: 100_000, softPct: 70, onExhausted: 'refuse' }, steps: { cap: 2000 } });
    expect(l.budget!.wrapPct).toBeUndefined();
    expect(l.caps).toEqual([
      { counter: 'cost_micros', scope: 'session', at: 80_000, action: 'notify', key: 'app.caps' },
      { counter: 'cost_micros', scope: 'session', at: 100_000, action: 'stop', key: 'app.caps' },
      { counter: 'steps', scope: 'actor', actor: 'triage', at: 400, action: 'notify', key: 'actor.triage.caps' },
    ]);
  });

  it('a line reached, under its key, counted in sessions, with no action the node does not name', () => {
    expect(capHitOf({ kind: 'money', counter: 'cost_micros', limit: 100_000, sessions: 3 }, limits)).toEqual({ key: 'app.budget.session_micros', counter: 'cost_micros', at: 100_000, count: 3 });
    expect(capHitOf({ kind: 'money', counter: 'cost_micros', limit: 90_000, sessions: 1 }, limits).key).toBe('app.caps');
    expect(capHitOf({ kind: 'steps', counter: 'steps', limit: 2000, sessions: 2 }, limits).key).toBe('app.steps.cap');
    expect(capHitOf({ kind: 'actor', counter: 'steps', actor: 'triage', limit: 400, sessions: 1 }, limits)).toEqual({ key: 'actor.triage.caps', counter: 'steps', at: 400, count: 1 });
  });
});

describe("the environment's views/spend on the page", () => {
  const v = envSpendOf(ENV);

  it('heads the page with the environment the node names, over the chosen window', () => {
    expect(v.head).toEqual({ name: 'local' });
    expect(v.window).toBe('24h');
    expect(v.strip.map((t) => t.window)).toEqual(['24h', '72h', '7d', '14d', '1m']);
    expect(v.unpriced).toBe(44);
    expect(v.truncated).toBeUndefined();
  });

  it('keeps the apps in the node\'s order, each with the lane of its series', () => {
    expect(v.apps.map((a) => a.name)).toEqual(ENV.apps.map((a) => a.name));
    expect(v.apps[0]).toEqual({ name: 'seed-team', lane: 1, spent: 3410, prior: 0 });
    expect(v.chart.series.map((x) => x.lane)).toEqual([1, 2, 3, 4, 5, 6, 7]);
  });

  it('names a model\'s provider by the record its config named, never by the API that served it', () => {
    // the node's config says everything itself here: no record, only the API
    expect(ENV.models[0]).toMatchObject({ api: 'chat' });
    expect(v.models).toEqual([{ model: '@cf/qwen/qwen3-30b-a3b-fp8', spent: 10893, prior: 0 }]);
    const recorded = envSpendOf({ ...ENV, models: [{ provider: 'workers-ai', api: 'chat', model: '@cf/qwen/qwen3-30b-a3b-fp8', spent_micros: 5, prior_micros: 0 }] });
    expect(recorded.models).toEqual([{ provider: 'workers-ai', model: '@cf/qwen/qwen3-30b-a3b-fp8', spent: 5, prior: 0 }]);
  });
});
