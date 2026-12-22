// The Quality mock: support's six evals (one per matcher condition) and four
// monitors over the grades since the first publish, summed the same way by
// every view so the hub, the matrix, an eval and a monitor agree; the tiers
// and the drift the cards are drawn against; and the whole of it ticking, a
// grade about every ten seconds, pure under its clock and random.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  baseGrades, composeEval, composeHub, composeMatrix, composeMonitor, composeMonitors, dayStart, evalViewAt, evalsMatrixView, liveQualityMock,
  meanOf, monitorViewAt, monitorsViewAt, qualityHub, qualityHubView, resetLiveQualityMock, revisionAt, seeded, tickQuality, tierOf,
} from '../mock/quality';
import { evalGradesLoaders } from '../quality';
import cellGrades from '../api/__fixtures__/quality-cell-grades.json';
import { SESSION } from '../../story/pages/session-fixture';

const NOW0 = SESSION.now.getTime();
const DAY = 86_400_000;
const sum = (xs: number[]) => xs.reduce((a, b) => a + b, 0);

describe('the Quality mock at the fixture\'s moment', () => {
  it('the history: grades from the first publish to the moment, newest first, the same on every call', () => {
    const a = baseGrades();
    expect(a.length).toBeGreaterThan(800);
    expect(a).toEqual(baseGrades());
    expect(a.map((g) => g.at)).toEqual([...a.map((g) => g.at)].sort().reverse());
    expect(Date.parse(a[0]!.at)).toBeLessThanOrEqual(NOW0);
    expect(Date.parse(a[a.length - 1]!.at)).toBeGreaterThanOrEqual(NOW0 - (12 * DAY + 5 * 3_600_000));
    expect(a.every((g) => g.scalar! >= 0 && g.scalar! <= 1)).toBe(true);
    // a failed check makes the grade 0
    expect(a.filter((g) => g.checks!.failed.length > 0).every((g) => g.scalar === 0)).toBe(true);
    // checks only cost nothing; a judge costs
    expect(a.filter((g) => g.eval === 'order-lookup').every((g) => g.cost === 0)).toBe(true);
    expect(a.filter((g) => g.eval === 'resolution').every((g) => g.cost > 0)).toBe(true);
  });

  it('a session pins the revision its ingress served when it opened: partners r1; latest r2 only after its move', () => {
    expect(revisionAt('partners', NOW0)).toBe('r1');
    expect(revisionAt('latest', NOW0)).toBe('r2');
    expect(revisionAt('latest', NOW0 - 4 * DAY)).toBe('r1');
    expect(revisionAt('canary', NOW0 - 4 * DAY)).toBe('r2');
  });

  it('the matrix: live revisions r2 (latest, canary) and r1 (partners); one eval per condition, in the card\'s tiers', () => {
    const v = evalsMatrixView();
    expect(v.revisions.map((r) => [r.revision, r.ingresses])).toEqual([['r2', ['latest', 'canary']], ['r1', ['partners']]]);
    expect(new Set(v.rows.map((r) => r.when!.kind))).toEqual(new Set(['actor_ran', 'tool_called', 'message_arrived', 'cap_fired', 'session_closed', 'and']));
    expect(v.rows.map((r) => [r.name, r.tier])).toEqual([
      ['resolution', 'failing'],
      ['budget-wrap', 'not_run'], ['refund-dispute', 'not_run'],
      ['first-reply', 'passing'], ['order-lookup', 'passing'], ['triage-handoff', 'passing'],
    ]);
    const res = v.rows[0]!;
    const r2 = res.cells.find((c) => c.revision === 'r2')!.cell!;
    expect(r2.mean).toBeLessThan(res.threshold);
    expect(r2.n).toBeGreaterThanOrEqual(res.readableN);
    // refund dispute's monitor was turned off: a few unreadable grades on r1, none on r2
    const rd = v.rows.find((r) => r.name === 'refund-dispute')!;
    expect(rd.cells[0]!.cell).toBeNull();
    expect(rd.cells[1]!.cell!.n).toBeLessThan(rd.readableN);
    // the budget wrap-up is run by no monitor at all
    expect(v.rows.find((r) => r.name === 'budget-wrap')!.cells.every((c) => c.cell === null)).toBe(true);
  });

  it('a window narrows the cells: 24h holds fewer grades than 7d, 30d every one', () => {
    const n = (w: '24h' | '7d' | '30d') => sum(evalsMatrixView('support', w).rows.flatMap((r) => r.cells.map((c) => c.cell?.n ?? 0)));
    expect(n('24h')).toBeLessThan(n('7d'));
    expect(n('7d')).toBeLessThan(n('30d'));
  });

  it('the tier: failing on a readable cell under the line; an unreadable one never fails; no monitor is not run', () => {
    expect(tierOf([{ mean: 0.5, n: 20 }], 0.8, 10, 1)).toBe('failing');
    expect(tierOf([{ mean: 0.5, n: 3 }], 0.8, 10, 1)).toBe('passing');
    expect(tierOf([null], 0.8, 10, 0)).toBe('not_run');
    expect(tierOf([{ mean: 0.5, n: 20 }], 0.8, 10, 0)).toBe('failing');
    expect(meanOf([])).toBeNull();
  });

  it('the hub: the events newest first; the counts agree with the matrix and the monitors', () => {
    const h = qualityHubView();
    expect(h.events.map((e) => e.since)).toEqual([...h.events.map((e) => e.since)].sort().reverse());
    expect(new Set(h.events.map((e) => e.component))).toEqual(new Set(['eval', 'monitor', 'experiment', 'benchmark', 'probe']));
    expect(h.events.find((e) => e.kind === 'failing')!.routes.open).toBe('/apps/support/quality/evals/resolution');
    expect(h.events.find((e) => e.kind === 'off')!.what).toContain('refund-dispute');
    expect(h.events.find((e) => e.kind === 'clipped')!.routes.open).toBe('/apps/support/quality/monitors/live-sample');
    const m = evalsMatrixView();
    expect(h.components.evals).toEqual({ count: 6, failing: 1, notRun: 2 });
    expect(m.rows.filter((r) => r.tier === 'failing').length).toBe(h.components.evals.failing);
    const mon = monitorsViewAt();
    expect(h.components.monitors.graded).toBe(sum(mon.monitors.map((x) => x.week.graded)));
    expect(h.spend.byComponent[0]).toMatchObject({ component: 'monitors', spent: mon.totals.spend });
  });

  it('the eval: its trend\'s days sum to its grades; the version tick where v3 began; who uses it', () => {
    const e = evalViewAt('triage-handoff');
    expect(e.eval).toMatchObject({ name: 'triage-handoff', version: 'v3', author: 'richard' });
    expect(e.trend.buckets).toBe(14);
    expect(e.trend.series.map((x) => x.revision)).toEqual(['r2', 'r1']);
    expect(e.trend.ticks).toEqual([{ bucket: 8, from: 'v2', to: 'v3' }, { bucket: 4, from: 'v1', to: 'v2' }]);
    const counted = sum(e.trend.series.flatMap((x) => x.points.map((p) => p?.n ?? 0)));
    const inSpan = baseGrades().filter((g) => g.eval === 'triage-handoff' && Date.parse(g.at) >= Date.parse(e.trend.start)).length;
    expect(counted).toBe(inSpan);
    expect(e.measures.map((m) => m.name)).toEqual(['sentiment']);
    expect(e.usedBy.monitors.map((m) => [m.name, m.on])).toEqual([['live-sample', true]]);
    expect(e.recent.length).toBe(12);
    expect(() => composeEval('support', baseGrades(), NOW0, 'nope')).toThrow(/no eval nope/);
  });

  it('the monitors: this week\'s numbers, the unrun evals; the monitor\'s days sum to its week', () => {
    const v = monitorsViewAt();
    expect(v.monitors.map((m) => [m.name, m.on])).toEqual([['live-sample', true], ['every-lookup', true], ['closing', true], ['partners-watch', false]]);
    expect(v.unmonitored).toEqual(['budget-wrap', 'refund-dispute']);
    const live = v.monitors[0]!;
    expect(live.week.clipped).toBeGreaterThan(0);
    expect(live.week.matched).toBeGreaterThan(live.week.graded * 5);
    const one = monitorViewAt('live-sample');
    expect(one.days.length).toBe(13);
    // the last seven days are the week (to the hour: the week starts mid-day)
    expect(new Date(one.days[one.days.length - 1]!.day).getDate()).toBe(SESSION.now.getDate());
    expect(one.due.length).toBe(live.week.due);
    expect(one.due.map((d) => d.dueAt)).toEqual([...one.due.map((d) => d.dueAt)].sort());
    expect(one.perEval.map((p) => p.eval)).toEqual(['triage-handoff', 'first-reply']);
    expect(monitorViewAt('every-lookup').due).toEqual([]);
    expect(() => composeMonitor('support', baseGrades(), NOW0, 'nope')).toThrow(/no monitor nope/);
  });

  it('a day is counted in days, not 24-hour spans, across a clock change', () => {
    // Nov 1 2026 is a 25-hour day where the clocks go back
    const nov3 = new Date(2026, 10, 3, 12).getTime();
    expect(new Date(dayStart(nov3, 3)).getDate()).toBe(31);
    expect(new Date(dayStart(nov3, 3)).getHours()).toBe(0);
  });
});

describe('the Quality mock, ticking', () => {
  beforeEach(() => resetLiveQualityMock());

  it('a grade about every ten seconds, from a monitor that is on, on the revision its ingress serves now', () => {
    const rnd = seeded(4);
    const m0 = liveQualityMock(0, rnd);
    const m1 = tickQuality(m0, 60_000, rnd);
    const added = m1.grades.length - m0.grades.length;
    expect(added).toBeGreaterThanOrEqual(4);
    expect(added).toBeLessThanOrEqual(8);
    expect(m1.asOf - m0.asOf).toBe(60_000);
    const fresh = m1.grades.slice(0, added);
    expect(fresh.every((g) => g.monitor !== 'partners-watch')).toBe(true);
    expect(fresh.every((g) => Date.parse(g.at) > NOW0)).toBe(true);
    expect(new Set(fresh.map((g) => g.id)).size).toBe(added);
    // the views see them: the hub's week grows by as many
    const before = composeHub('support', m0.grades, m0.asOf).grades!.week.n;
    expect(composeHub('support', m1.grades, m1.asOf).grades!.week.n).toBeGreaterThanOrEqual(before + added - 3);
    expect(composeMonitors('support', m1.grades, m1.asOf).monitors.some((x) => x.lastGraded === fresh[0]!.at)).toBe(true);
    expect(composeMatrix('support', m1.grades, m1.asOf, '24h').asOf).toBe(new Date(m1.asOf).toISOString());
  });

  it('pure: the same clock and random give the same grades', () => {
    const run = () => { const r = seeded(9); return tickQuality(liveQualityMock(0, r), 120_000, r); };
    expect(run()).toEqual(run());
  });

  it('the loader steps the one live mock on at each read', async () => {
    const rnd = seeded(5);
    const a = await qualityHub('support', 0, rnd);
    const b = await qualityHub('support', 90_000, rnd);
    expect(Date.parse(b.asOf) - Date.parse(a.asOf)).toBe(90_000);
  });

  it('the API source reads a cell\'s grades from the module\'s cell view, the revision by its number, the month as 1m', async () => {
    const seen: string[] = [];
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      seen.push(String(input));
      return new Response(JSON.stringify(cellGrades), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    const v = await evalGradesLoaders('care', 'helpful-reply', 'r3', '30d').api();
    spy.mockRestore();
    expect(seen.map((u) => new URL(u, 'http://console.test')).map((u) => `${u.pathname}?${u.searchParams.toString()}`))
      .toEqual([`/v1/admin/apps/${'care'}/view/${'quality'}/${'evals/helpful-reply/grades'}?revision=3&window=1m&limit=50`]);
    expect(v.cell).toEqual({ mean: 0.5, n: 2 });
  });
});
