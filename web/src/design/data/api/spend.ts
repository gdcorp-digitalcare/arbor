// The API source for the Spend views: an app's view/spend (GET
// /v1/admin/apps/{app}/view/spend?window=&cut=&tz=) and the environment's
// views/spend (GET /v1/admin/views/spend?window=&tz=), both operators'
// routes, read through the operator's door (infra/api.ts) and mapped to the
// pages' shapes (envWire.ts → spendViews.ts). The node gives no lane: a
// series takes the kit's identity colour by its place in the chart, and the
// table's row the same key's.
import { api } from '../../../infra/api';
import type { Lane } from '../../values/ActorName';
import type {
  AppSpendRead, CapHit, CapLine, EnvSpendView, PinnedLimits, SpendChart, SpendCut, SpendWindow, WindowTotal,
} from '../spendViews';
import type { WireAppSpend, WireCap, WireEnvSpend, WireSpendChart, WireSpendRate, WireSpendStrip } from './envWire';
import { environmentName, handleOf, rev } from './words';

/** The operator's midnight: the zone this browser is in. */
function zone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

/** Each key's lane, by its place among the chart's series and then the table's rows: one of the kit's eight, cycled. */
export function lanesByKey(keys: readonly string[]): Map<string, Lane> {
  const out = new Map<string, Lane>();
  for (const k of keys) if (!out.has(k)) out.set(k, ((out.size % 8) + 1) as Lane);
  return out;
}

const stripOf = (s: readonly WireSpendStrip[]): WindowTotal[] => s.map((t) => ({ window: t.window, spent: t.spent_micros, prior: t.prior_micros }));

const rateOf = (r: WireSpendRate) => ({ perHour: r.per_hour_micros, monthToDate: r.month_to_date_micros, monthProjected: r.month_projected_micros, lastMonth: r.last_month_micros });

function chartOf(c: WireSpendChart, lanes: Map<string, Lane>): SpendChart {
  return {
    start: c.start,
    bucketMs: c.bucket_ms,
    series: c.series.map((x) => {
      const lane = lanes.get(x.key);
      return { key: x.key, label: x.label, ...(lane ? { lane } : {}), buckets: x.buckets, prior: x.prior };
    }),
  };
}

/** A pinned cap's lines, one a threshold, under the flat key that sets it (`app.caps`, `actor.<definition>.caps`). */
function capLinesOf(c: WireCap, key: string, actor?: string): CapLine[] {
  return c.thresholds.map((t) => ({ counter: c.counter, scope: c.scope, ...(actor ? { actor } : {}), at: t.at, action: t.action, key }));
}

/** What latest pins, as the node gives it: a setting latest leaves unset stays absent. */
export function limitsOf(l: WireAppSpend['limits']): PinnedLimits {
  const b = l.budget;
  const budget: PinnedLimits['budget'] = b ? {
    ...(b.session_micros !== undefined ? { sessionMicros: b.session_micros } : {}),
    ...(b.soft_pct !== undefined ? { softPct: b.soft_pct } : {}),
    ...(b.wrap_pct !== undefined ? { wrapPct: b.wrap_pct } : {}),
    ...(b.on_exhausted === 'finish' || b.on_exhausted === 'refuse' ? { onExhausted: b.on_exhausted } : {}),
  } : undefined;
  const st = l.steps;
  const steps = st ? { ...(st.cap !== undefined ? { cap: st.cap } : {}), ...(st.grace !== undefined ? { grace: st.grace } : {}) } : undefined;
  const caps = [
    ...l.caps.flatMap((c) => capLinesOf(c, 'app.caps')),
    ...Object.keys(l.actors).sort().flatMap((name) => l.actors[name]!.flatMap((c) => capLinesOf(c, `actor.${name}.caps`, name))),
  ];
  return {
    ...(l.revision ? { revision: rev(l.revision) } : {}),
    ...(budget ? { budget } : {}),
    ...(steps ? { steps } : {}),
    caps,
  };
}

/**
 * A cap line the window's sessions reached, under the key that sets it: an
 * actor's or a subtree's on its definition, the session's money line at the
 * pool on the budget's key, the steps line at the cap on the steps' key, any
 * other session cap on `app.caps`. The node tallies sessions, not firings,
 * and names the line by its limit (the hard line), not by its action.
 */
export function capHitOf(h: WireAppSpend['cap_hits']['lines'][number], l: WireAppSpend['limits']): CapHit {
  const key = h.actor ? `actor.${h.actor}.caps`
    : h.kind === 'money' && l.budget?.session_micros === h.limit ? 'app.budget.session_micros'
      : h.kind === 'steps' && l.steps?.cap === h.limit ? 'app.steps.cap'
        : 'app.caps';
  return { key, counter: h.counter, at: h.limit, count: h.sessions };
}

export function appSpendOf(w: WireAppSpend): AppSpendRead {
  const lanes = lanesByKey([...w.chart.series.map((x) => x.key), ...w.rows.map((r) => r.key)]);
  const u = w.unit;
  return {
    asOf: w.as_of,
    head: { name: w.head.name, environment: w.head.env || environmentName() },
    window: w.window,
    cut: w.cut,
    strip: stripOf(w.strip),
    rate: rateOf(w.rate),
    unit: { median: u.median_micros, p95: u.p95_micros, perTurn: u.per_turn_micros, sessions: u.sessions, turns: u.turns },
    // the quality module spends in sessions of its own, which the total (the live sessions') leaves out: beside it, never in it
    quality: { spent: w.quality.beside_micros, prior: w.quality.beside_prior_micros, components: w.quality.components.map((c) => ({ name: c.name, spent: c.spent_micros })), beside: true },
    capHits: { lines: w.cap_hits.lines.map((h) => capHitOf(h, w.limits)), sessions: w.cap_hits.sessions },
    limits: limitsOf(w.limits),
    split: { model: w.split.model_micros, tool: w.split.tool_micros },
    unpriced: w.unpriced,
    chart: chartOf(w.chart, lanes),
    rows: w.rows.map((r) => {
      const lane = lanes.get(r.key);
      return { key: r.key, label: r.label, ...(lane ? { lane } : {}), spent: r.spent_micros, prior: r.prior_micros, tokensIn: r.tokens_in, tokensOut: r.tokens_out, calls: r.calls };
    }),
    tools: w.tools.map((t) => ({ name: t.name, calls: t.calls, spent: t.spent_micros })),
    top: w.top.map((t) => ({
      id: t.id,
      ...(handleOf(t.labels) ? { label: handleOf(t.labels)! } : {}),
      revision: rev(t.revision),
      actors: t.actors,
      steps: t.steps,
      spent: t.spent_micros,
      capped: t.capped,
      live: t.live,
      perStep: t.per_step_micros,
    })),
    ...(w.truncated ? { truncated: true } : {}),
  };
}

export function envSpendOf(w: WireEnvSpend): EnvSpendView {
  const lanes = lanesByKey([...w.chart.series.map((x) => x.key), ...w.apps.map((a) => a.name)]);
  return {
    asOf: w.as_of,
    head: { name: w.env || environmentName() },
    window: w.window,
    strip: stripOf(w.strip),
    rate: rateOf(w.rate),
    unpriced: w.unpriced,
    chart: chartOf(w.chart, lanes),
    apps: w.apps.map((a) => {
      const lane = lanes.get(a.name);
      return { name: a.name, ...(lane ? { lane } : {}), spent: a.spent_micros, prior: a.prior_micros };
    }),
    // a model no provider claims (a test double, an unpriced name) has none: the page writes it alone
    models: w.models.map((m) => ({ ...(m.provider ? { provider: m.provider } : {}), model: m.model, spent: m.spent_micros, prior: m.prior_micros })),
    ...(w.truncated ? { truncated: true } : {}),
  };
}

export async function envSpend(window: SpendWindow): Promise<EnvSpendView> {
  return envSpendOf(await api<WireEnvSpend>(`/v1/admin/views/spend?window=${encodeURIComponent(window)}&tz=${encodeURIComponent(zone())}`));
}

export async function appSpend(name: string, window: SpendWindow, cut: SpendCut): Promise<AppSpendRead> {
  return appSpendOf(await api<WireAppSpend>(`/v1/admin/apps/${encodeURIComponent(name)}/view/spend?window=${encodeURIComponent(window)}&cut=${encodeURIComponent(cut)}&tz=${encodeURIComponent(zone())}`));
}
