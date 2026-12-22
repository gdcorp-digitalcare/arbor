// The Spend mock: the environment's and the app's views drawn from the live
// Overview mocks, so today's money is theirs; the history fixed; every cut
// summing to the window; the limits latest's; the windows growing as the live
// mocks tick, and only by what they add.
import { describe, expect, it } from 'vitest';
import { appSpendView, envSpendView, foldSeries, limitsOf, todayByApp, unit } from '../mock/spend';
import { appOverviewView, liveAppMock, tickApp } from '../mock/app';
import { envHomeView, liveEnvMock, tickEnv } from '../mock/env';
import { SPEND_CUTS, SPEND_WINDOWS, type SpendSeries } from '../spendViews';

function seeded(seed: number) {
  let s = seed >>> 0;
  return () => { s = (Math.imul(s, 1664525) + 1013904223) >>> 0; return s / 4294967296; };
}

const sum = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);
const seriesTotal = (ss: SpendSeries[]) => sum(ss.map((s) => sum(s.buckets)));

describe('the environment Spend mock', () => {
  it('today\'s hours are the home view\'s, split by app: the last hours of the 24h chart are each app\'s spend today', () => {
    const home = envHomeView();
    const by = todayByApp(home);
    expect(sum(by.rpg!) + sum(by.support!)).toBe(home.spendToday.spent);
    for (const a of home.apps) expect(sum(by[a.name]!)).toBe(a.spentToday);
    const v = envSpendView(home, '24h');
    expect(v.chart.bucketMs).toBe(3_600_000);
    const today = home.spendToday.hourly.length;
    for (const s of v.chart.series) {
      expect(s.buckets).toHaveLength(24);
      expect(sum(s.buckets.slice(24 - today))).toBe(home.apps.find((a) => a.name === s.key)!.spentToday);
    }
    // the chart ends at the end of the hour now falls in
    expect(Date.parse(v.chart.start) + 24 * 3_600_000).toBe(new Date(2026, 10, 7, 17).getTime());
  });

  it('the strip holds the five windows, each the sum of its chart, with its prior; the tables agree with the chart', () => {
    const home = envHomeView();
    for (const w of SPEND_WINDOWS) {
      const v = envSpendView(home, w);
      const strip = v.strip.find((x) => x.window === w)!;
      expect(strip.spent).toBe(seriesTotal(v.chart.series));
      expect(strip.prior).toBe(sum(v.chart.series.map((s) => sum(s.prior))));
      expect(sum(v.apps.map((a) => a.spent))).toBe(strip.spent);
      // every bucket of the chart and of its ghost
      for (const s of v.chart.series) expect(s.prior).toHaveLength(s.buckets.length);
      // the providers are paid the model money: support's less its tools, rpg's whole
      expect(sum(v.models.map((m) => m.spent))).toBeLessThanOrEqual(strip.spent);
      expect(sum(v.models.map((m) => m.spent))).toBeGreaterThan(strip.spent * 0.9);
    }
    expect(envSpendView(home, '7d').strip.map((x) => x.window)).toEqual(['24h', '72h', '7d', '14d', '1m']);
  });

  it('the burn rate: per hour now, the month so far, projected, and last month whole', () => {
    const r = envSpendView(envHomeView(), '24h').rate;
    expect(r.perHour).toBeGreaterThan(0);
    expect(r.monthProjected).toBeGreaterThan(r.monthToDate);
    expect(r.lastMonth).toBeGreaterThan(r.monthToDate);
  });

  it('a minute of the live environment grows each window by what it added today, and nothing else moves', () => {
    const rnd = seeded(4);
    const m0 = liveEnvMock(0, rnd);
    const m1 = tickEnv(m0, 60_000, rnd);
    const added = m1.home.spendToday.spent - m0.home.spendToday.spent;
    expect(added).toBeGreaterThan(0);
    const a = envSpendView(m0.home, '7d');
    const b = envSpendView(m1.home, '7d');
    expect(b.strip.map((x) => x.spent - (a.strip.find((y) => y.window === x.window)!.spent))).toEqual([added, added, added, added, added]);
    expect(b.strip.map((x) => x.prior)).toEqual(a.strip.map((x) => x.prior));
    expect(b.asOf).toBe(m1.home.asOf);
  });

  it('the same view gives the same spend', () => {
    expect(envSpendView(envHomeView(), '1m')).toEqual(envSpendView(envHomeView(), '1m'));
  });
});

describe('the app Spend mock', () => {
  it('today\'s hours are the Overview\'s', () => {
    const o = appOverviewView('support');
    const v = appSpendView(o, '24h', 'actor');
    const today = o.spendToday.hourly.length;
    const hours = v.chart.series[0]!.buckets.map((_, i) => sum(v.chart.series.map((s) => s.buckets[i]!)));
    expect(hours.slice(24 - today)).toEqual(o.spendToday.hourly);
    expect(v.strip[0]).toMatchObject({ window: '24h', spent: sum(hours) });
  });

  it('every cut sums to the window, in its table and in its chart; the chart folds past four lines', () => {
    const o = appOverviewView('support');
    for (const w of SPEND_WINDOWS) {
      for (const cut of SPEND_CUTS) {
        const v = appSpendView(o, w, cut);
        const strip = v.strip.find((x) => x.window === w)!;
        expect(sum(v.rows.map((r) => r.spent)), `${w} ${cut}`).toBe(strip.spent);
        expect(sum(v.rows.map((r) => r.prior)), `${w} ${cut}`).toBe(strip.prior);
        expect(seriesTotal(v.chart.series), `${w} ${cut}`).toBe(strip.spent);
        expect(v.chart.series.length).toBeLessThanOrEqual(5);
        // largest first
        expect([...v.rows].sort((a, b) => b.spent - a.spent)).toEqual(v.rows);
      }
    }
    expect(appSpendView(o, '7d', 'actor').rows.map((r) => [r.key, r.lane])).toEqual(expect.arrayContaining([['front', 1], ['triage', 2], ['archivist', 5]]));
    expect(appSpendView(o, '7d', 'quality').chart.series.at(-1)).toMatchObject({ key: 'other', label: '2 others' });
    expect(appSpendView(o, '7d', 'quality').chart.series.at(-1)!.lane).toBeUndefined();
  });

  it('r2 hands over from r1 after its publish, and the money moves with it', () => {
    const o = appOverviewView('support');
    const day = appSpendView(o, '24h', 'revision');
    expect(day.rows[0]!.key).toBe('r2');
    const month = appSpendView(o, '1m', 'revision');
    expect(month.rows[0]!.key).toBe('r1');
    expect(month.rows.find((r) => r.key === 'r2')!.spent).toBeGreaterThan(0);
  });

  it('the limits are latest\'s revision\'s keys', () => {
    const l = limitsOf('support', 'r2');
    expect(l).toMatchObject({ revision: 'r2', budget: { sessionMicros: 100_000, softPct: 80, wrapPct: 95, onExhausted: 'finish' }, steps: { cap: 2000, grace: 200 } });
    expect(l.caps).toEqual([
      { counter: 'cost_micros', scope: 'session', at: 80_000, action: 'notify', key: 'app.caps' },
      { counter: 'cost_micros', scope: 'session', at: 100_000, action: 'stop', key: 'app.caps' },
      { counter: 'tokens_in', scope: 'subtree', at: 400_000, action: 'tell', key: 'app.caps' },
      { counter: 'steps', scope: 'actor', actor: 'triage', at: 400, action: 'notify', key: 'actor.triage.caps' },
    ]);
  });

  it('the costly sessions: ten at most, dearest first, the cap\'s marked, the live ones the Overview\'s', () => {
    const o = appOverviewView('support');
    const v = appSpendView(o, '7d', 'actor');
    expect(v.top.length).toBeLessThanOrEqual(10);
    expect([...v.top].sort((a, b) => b.spent - a.spent)).toEqual(v.top);
    const parked = v.top.find((s) => s.label === 'billing-dispute' && s.live)!;
    expect(parked).toMatchObject({ capped: true, spent: 100_000 });
    expect(v.top.every((s) => s.spent <= 100_000)).toBe(true);
    expect(v.capHits.sessions).toBe(v.top.filter((s) => s.capped).length);
    expect(v.top.every((s) => s.perStep.length >= 2 && s.perStep.length <= 24)).toBe(true);
    // the day's are fewer than the month's
    expect(appSpendView(o, '1m', 'actor').top.filter((s) => s.capped).length).toBeGreaterThanOrEqual(appSpendView(o, '24h', 'actor').top.filter((s) => s.capped).length);
  });

  it('unit economics, quality and the split are over the window', () => {
    const v = appSpendView(appOverviewView('support'), '7d', 'actor');
    expect(v.unit.p95.value).toBeGreaterThan(v.unit.median.value);
    expect(v.unit.perTurn.value).toBeGreaterThan(0);
    expect(v.quality.components.map((c) => c.name)).toEqual(['monitors', 'experiment runs', 'benchmark runs', 'confirmations', 'probes']);
    expect(v.quality.spent).toBe(sum(v.quality.components.map((c) => c.spent)));
    expect(v.split.model + v.split.tool).toBe(v.strip.find((x) => x.window === '7d')!.spent);
    expect(sum(v.tools.map((t) => t.spent))).toBeLessThanOrEqual(v.split.tool);
  });

  it('a minute of the live app grows each window by what the Overview added', () => {
    const rnd = seeded(8);
    const m0 = liveAppMock('support', 0, rnd);
    const m1 = tickApp(m0, 60_000, rnd);
    const added = m1.view.spendToday.spent - m0.view.spendToday.spent;
    expect(added).toBeGreaterThan(0);
    const a = appSpendView(m0.view, '14d', 'model');
    const b = appSpendView(m1.view, '14d', 'model');
    expect(b.strip.map((x, i) => x.spent - a.strip[i]!.spent)).toEqual([added, added, added, added, added]);
    expect(sum(b.rows.map((r) => r.spent)) - sum(a.rows.map((r) => r.spent))).toBe(added);
  });

  it('the fixed jitter is in [0, 1)', () => {
    for (let n = 0; n < 5000; n++) {
      const u = unit(11, n * 7919);
      expect(u).toBeGreaterThanOrEqual(0);
      expect(u).toBeLessThan(1);
    }
  });

  it('folding keeps four and sums the rest', () => {
    const s = (key: string, v: number): SpendSeries => ({ key, label: key, buckets: [v, v], prior: [1, 1] });
    const f = foldSeries([s('a', 1), s('b', 5), s('c', 3), s('d', 4), s('e', 2), s('f', 1)]);
    expect(f.map((x) => x.key)).toEqual(['b', 'd', 'c', 'e', 'other']);
    expect(f[4]).toMatchObject({ buckets: [2, 2], prior: [2, 2], label: '2 others' });
    expect(foldSeries([s('a', 1), s('b', 2), s('c', 3), s('d', 4), s('e', 5)]).map((x) => x.key)).toEqual(['e', 'd', 'c', 'b', 'a']);
  });
});
