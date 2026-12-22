// The mock source for the two Spend views: the environment's (views/spend) and
// an app's (view/spend), drawn from the same live mocks the Overviews read, so
// the money agrees with their Spend today cards.
//
// Each app's spend is an hourly series. Today's hours, from the operator's
// midnight to now, are the live view's own (the app Overview's spendToday.hourly
// for an app; for the environment, its hours split between rpg and support by
// rpg's hours); every hour before today is the mock's own: the app's shape of a
// day (support a working day, rpg an evening game) times a level for the day
// (weekends quieter for support and busier for rpg, the level a little lower
// each day back, and support dearer from r2's publish on), with a fixed jitter
// per hour. Nothing random reaches the history: the same hour is the same money
// at every read, so the windows only grow as the live mocks add to today.
//
// A window ends at the end of its current bucket (an hour for 24h, three for
// 72h, six for 7d, twelve for 14d, a day for 1m, counted from midnight) and its
// prior is the same number of buckets before it. The app's cuts split each
// bucket by shares (by actor; by model from the actors' models, tool money its
// own series; by revision, r1 handing over to r2 after its publish; by ingress;
// by partition; by quality component) with a fixed jitter per bucket. The
// limits are latest's revision as the Revisions mock pins it.
//
// The loaders read the live mocks (mock/app.ts liveApp, mock/env.ts liveEnv)
// with the wall clock; envSpendView and appSpendView are pure over the view
// they are given, so a test drives tickApp or tickEnv and reads the spend.
import { SESSION, ACTORS } from '../../story/pages/session-fixture';
import { liveApp } from './app';
import { liveEnv, rpgHourlyAtFixture } from './env';
import { revisionView } from './revisions';
import type { Lane } from '../../values/ActorName';
import type { AppOverviewView } from '../appViews';
import type { EnvHomeView } from '../envViews';
import type { KeyValue } from '../revisionsViews';
import {
  BUCKET_MS, SPEND_WINDOWS, WINDOW_MS,
  type AppSpendView, type BurnRate, type CapHit, type CapLine, type EnvSpendView, type SpendCut, type SpendCutRow,
  type SpendLimits, type SpendSeries, type SpendSession, type SpendWindow, type WindowTotal,
} from '../spendViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (t: number) => new Date(t).toISOString();

/** A fixed number in [0, 1) for a seed and an index: the history's jitter, the same at every read. */
export function unit(seed: number, n: number): number {
  let x = Math.imul((seed ^ Math.imul(n, 0x9e3779b1)) >>> 0, 0x85ebca6b) >>> 0;
  x = Math.imul(x ^ (x >>> 13), 0xc2b2ae35) >>> 0;
  x = (x ^ (x >>> 16)) >>> 0;
  return x / 4294967296;
}

const MOCK_ONLY = {
  /** Support's day by the hour (micro-dollars): to 16:00 the app mock's today, then an evening that tails off. */
  supportDay: [900, 600, 400, 300, 300, 700, 2100, 5400, 9800, 14200, 16900, 18300, 15600, 17400, 19800, 21300, 18800, 14500, 9800, 6400, 4200, 2900, 1900, 1200],
  /** Rpg's: a few daytime turns, an evening game. */
  rpgDay: [1200, 800, 0, 0, 0, 0, 0, 0, 0, 300, 400, 200, 0, 600, 900, 700, 350, 900, 1800, 2600, 3100, 2800, 2200, 1600],
  /** How much quieter each day back is (the app grew), and the weekend's level. */
  growth: 0.006,
  weekend: { support: 0.55, rpg: 1.6 } as Record<string, number>,
  /** Support's r2 made a session dearer (triage's longer prompt and medium reasoning). */
  r2Dearer: 1.12,
  seeds: { support: 11, rpg: 23 } as Record<string, number>,
  lanes: { support: 2, rpg: 3 } as Record<string, Lane>,
  /** The share of an app's money that went to tools (model_micros against tool_micros). */
  toolShare: { support: 0.06, rpg: 0 } as Record<string, number>,
  /** Each actor's model role and share of the model money, before and from r2. */
  actors: {
    front: { model: 'fast', before: 0.40, after: 0.36 },
    triage: { model: 'smart', before: 0.30, after: 0.36 },
    'lookup-order': { model: 'fast', before: 0.14, after: 0.13 },
    'draft-reply': { model: 'smart', before: 0.12, after: 0.11 },
    archivist: { model: 'fast', before: 0.04, after: 0.04 },
  } as Record<string, { model: 'fast' | 'smart'; before: number; after: number }>,
  /** The models behind the roles (the Revisions mock's model.fast and model.smart), their provider and prices per 1k tokens in and out. */
  models: {
    fast: { provider: 'cf', model: 'qwen3-30b', lane: 4 as Lane, in: 100, out: 300 },
    smart: { provider: 'cf', model: 'claude-sonnet-5', lane: 7 as Lane, in: 3000, out: 15000 },
  },
  /** Rpg's models, as shares of its money. */
  rpgModels: [
    { provider: 'cf', model: 'qwen3-30b', share: 0.65 },
    { provider: 'anthropic', model: 'claude-sonnet-5', share: 0.35 },
  ],
  /** Output tokens per input token, and input tokens per call. */
  outPerIn: 0.18,
  inPerCall: 2600,
  ingresses: [['latest', 0.84, 2], ['partners', 0.11, 7], ['canary', 0.05, 3]] as [string, number, Lane][],
  partitions: [['store-east', 0.58, 4], ['store-west', 0.42, 3]] as [string, number, Lane][],
  quality: [['live traffic', 0.905, 1], ['monitors', 0.045, 2], ['experiment runs', 0.03, 3], ['benchmark runs', 0.011, 7], ['confirmations', 0.006, 4], ['probes', 0.003, 8]] as [string, number, Lane][],
  tools: [['lookup_order', 0.62, 25], ['issue_refund', 0.31, 60], ['transfer_to_human', 0.07, 5]] as [string, number, number][],
  /** Calls rpg makes a day that no price sheet prices (a model the sheet lacks). */
  unpricedPerDay: 1.5,
  /** A session's mean cost, and the median's and the p95's share of it, before and from r2. */
  session: { mean: 9500, median: [0.40, 0.44], p95: [3.0, 3.3] },
  /** A turn's mean cost, before and from r2. */
  turn: [350, 385],
  /** How many past sessions the costly list draws from, over sixty days. */
  closed: 60,
  labels: ['refund-request', 'order-tracking', 'address-change', 'warranty-claim', 'late-delivery', 'damaged-item', 'gift-card', 'returns-desk', 'vip-escalation', 'billing-dispute', 'size-exchange', 'missing-parcel'],
};

const ACTOR_LANE: Record<string, Lane> = Object.fromEntries(ACTORS.map((a) => [a.name, a.lane]));

/* Time: the operator's midnight, the hours, the buckets. */

const midnightOf = (t: number) => { const d = new Date(t); d.setHours(0, 0, 0, 0); return d.getTime(); };
const hourStartOf = (t: number) => t - (t % HOUR + HOUR) % HOUR;

/** One hour of an app's money: today's from the live hours, before today the mock's own. */
function hourOf(app: string, t: number, today: { midnight: number; hourly: readonly number[] }, r2At: number): number {
  if (t >= today.midnight) return today.hourly[Math.round((t - today.midnight) / HOUR)] ?? 0;
  const d = new Date(t);
  const day = (app === 'rpg' ? MOCK_ONLY.rpgDay : MOCK_ONLY.supportDay)[d.getHours()]!;
  const daysAgo = Math.floor((today.midnight - t) / DAY) + 1;
  const weekend = d.getDay() === 0 || d.getDay() === 6 ? MOCK_ONLY.weekend[app] ?? 1 : 1;
  const dearer = app === 'support' && t >= r2At ? MOCK_ONLY.r2Dearer : 1;
  const jitter = 0.8 + 0.4 * unit(MOCK_ONLY.seeds[app] ?? 1, Math.floor(t / HOUR));
  return Math.round(day * weekend * dearer * (1 - MOCK_ONLY.growth * daysAgo) * jitter);
}

/** A window's frame: its buckets' starts, ending at the end of the bucket now falls in. */
function frameOf(window: SpendWindow, now: number): { start: number; bucket: number; n: number; end: number } {
  const bucket = BUCKET_MS[window];
  const midnight = midnightOf(now);
  const end = midnight + Math.max(1, Math.ceil((now - midnight + 1) / bucket)) * bucket;
  const n = WINDOW_MS[window] / bucket;
  return { start: end - n * bucket, bucket, n, end };
}

/** An app's money per bucket over a frame and over the span before it. */
function bucketsOf(app: string, f: { start: number; bucket: number; n: number }, today: { midnight: number; hourly: readonly number[] }, r2At: number) {
  const sum = (from: number) => {
    const out: number[] = [];
    for (let i = 0; i < f.n; i++) {
      let v = 0;
      for (let t = from + i * f.bucket; t < from + (i + 1) * f.bucket; t += HOUR) v += hourOf(app, t, today, r2At);
      out.push(v);
    }
    return out;
  };
  return { buckets: sum(f.start), prior: sum(f.start - f.n * f.bucket) };
}

const total = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);

/** The five windows' totals for a set of apps. */
function stripOf(apps: string[], now: number, todays: Record<string, { midnight: number; hourly: readonly number[] }>, r2At: number): WindowTotal[] {
  return SPEND_WINDOWS.map((w) => {
    const f = frameOf(w, now);
    let spent = 0;
    let prior = 0;
    for (const a of apps) {
      const b = bucketsOf(a, f, todays[a]!, r2At);
      spent += total(b.buckets);
      prior += total(b.prior);
    }
    return { window: w, spent, prior };
  });
}

/** The rate now and the month at it, for a set of apps. */
function rateOf(apps: string[], now: number, todays: Record<string, { midnight: number; hourly: readonly number[] }>, r2At: number): BurnRate {
  const sumHours = (from: number, to: number) => {
    let v = 0;
    for (let t = from; t < to; t += HOUR) for (const a of apps) v += hourOf(a, t, todays[a]!, r2At);
    return v;
  };
  const hour = hourStartOf(now);
  const d = new Date(now);
  const monthStart = new Date(d.getFullYear(), d.getMonth(), 1).getTime();
  const lastMonthStart = new Date(d.getFullYear(), d.getMonth() - 1, 1).getTime();
  const nextMonthStart = new Date(d.getFullYear(), d.getMonth() + 1, 1).getTime();
  const midnight = midnightOf(now);
  const perHour = Math.round(sumHours(hour - 3 * HOUR, hour) / 3);
  const monthToDate = sumHours(monthStart, hour + HOUR);
  const daily = sumHours(midnight - 7 * DAY, midnight) / 7;
  return {
    perHour,
    monthToDate,
    monthProjected: Math.round(monthToDate + daily * ((nextMonthStart - now) / DAY)),
    lastMonth: sumHours(lastMonthStart, monthStart),
  };
}

/** Rpg's and support's hours today out of the environment's: rpg's from its hours at the fixture, its live spend since in its last hour; support the rest. */
export function todayByApp(home: EnvHomeView): Record<string, number[]> {
  const all = home.spendToday.hourly;
  const base = rpgHourlyAtFixture();
  const rpgToday = home.apps.find((a) => a.name === 'rpg')?.spentToday ?? total(base);
  const rpg = all.map((v, i) => Math.min(v, base[i] ?? 0));
  const last = all.length - 1;
  rpg[last] = Math.max(0, Math.min(all[last]!, rpgToday - total(rpg.slice(0, last))));
  return { rpg, support: all.map((v, i) => v - rpg[i]!) };
}

/** When support's r2 was published, from its Overview. */
const r2AtOf = (overview: { head: { live?: { publishedAt: string } } }) => Date.parse(overview.head.live!.publishedAt);

/** The environment's spend over the chosen window, from its home view (the live hours). */
export function envSpendView(home: EnvHomeView, window: SpendWindow, r2At: number = SESSION.now.getTime() - 3 * DAY - 2 * HOUR): EnvSpendView {
  const now = Date.parse(home.asOf);
  const midnight = midnightOf(now);
  const hours = todayByApp(home);
  const names = home.apps.map((a) => a.name);
  const todays = Object.fromEntries(names.map((a) => [a, { midnight, hourly: hours[a] ?? [] }]));
  const f = frameOf(window, now);
  const per = Object.fromEntries(names.map((a) => [a, bucketsOf(a, f, todays[a]!, r2At)]));
  const series: SpendSeries[] = names.map((a) => ({ key: a, label: a, lane: MOCK_ONLY.lanes[a], buckets: per[a]!.buckets, prior: per[a]!.prior }));
  const apps = names.map((a) => ({ name: a, lane: MOCK_ONLY.lanes[a], spent: total(per[a]!.buckets), prior: total(per[a]!.prior) }));
  // by provider and model: support's model money by its actors' models, rpg's by its shares; tools are no provider's
  const models = new Map<string, { provider: string; model: string; spent: number; prior: number }>();
  const add = (provider: string, model: string, spent: number, prior: number) => {
    const k = `${provider} · ${model}`;
    const m = models.get(k) ?? { provider, model, spent: 0, prior: 0 };
    models.set(k, { ...m, spent: m.spent + spent, prior: m.prior + prior });
  };
  for (const a of names) {
    const s = apps.find((x) => x.name === a)!;
    if (a === 'rpg') {
      for (const m of MOCK_ONLY.rpgModels) add(m.provider, m.model, Math.round(s.spent * m.share), Math.round(s.prior * m.share));
      continue;
    }
    const modelShare = 1 - (MOCK_ONLY.toolShare[a] ?? 0);
    for (const role of ['fast', 'smart'] as const) {
      const share = Object.values(MOCK_ONLY.actors).filter((x) => x.model === role).reduce((t, x) => t + (x.before + x.after) / 2, 0);
      const m = MOCK_ONLY.models[role];
      add(m.provider, m.model, Math.round(s.spent * modelShare * share), Math.round(s.prior * modelShare * share));
    }
  }
  return {
    asOf: home.asOf,
    head: { name: home.head.name },
    window,
    strip: stripOf(names, now, todays, r2At),
    rate: rateOf(names, now, todays, r2At),
    unpriced: Math.round((WINDOW_MS[window] / DAY) * MOCK_ONLY.unpricedPerDay),
    chart: { start: iso(f.start), bucketMs: f.bucket, series },
    apps,
    models: [...models.values()].sort((a, b) => b.spent - a.spent),
  };
}

/* The app's cuts. */

/** One entity of a cut: its key, label, lane, and its share of a bucket at a time. */
interface Part { key: string; label: string; lane?: Lane; share: (t: number) => number }

function partsOf(cut: SpendCut, r2At: number): Part[] {
  const after = (t: number) => t >= r2At;
  const actorShare = (name: string, t: number) => { const a = MOCK_ONLY.actors[name]!; return after(t) ? a.after : a.before; };
  const modelShare = 1 - (MOCK_ONLY.toolShare.support ?? 0);
  switch (cut) {
    case 'actor':
      return Object.keys(MOCK_ONLY.actors).map((name) => ({ key: name, label: name, lane: ACTOR_LANE[name], share: (t) => actorShare(name, t) }));
    case 'model':
      return [
        ...(['fast', 'smart'] as const).map((role) => {
          const m = MOCK_ONLY.models[role];
          return {
            key: m.model, label: `${m.model}`, lane: m.lane,
            share: (t: number) => modelShare *Object.entries(MOCK_ONLY.actors).filter(([, a]) => a.model === role).reduce((s, [n]) => s + actorShare(n, t), 0),
          };
        }),
        { key: 'tools', label: 'tools', lane: 8 as Lane, share: () => MOCK_ONLY.toolShare.support ?? 0 },
      ];
    case 'revision': {
      const handed = (t: number) => (t < r2At ? 0 : 1 - Math.exp(-(t - r2At) / (6 * HOUR)));
      return [
        { key: 'r1', label: 'r1', lane: 1, share: (t) => 1 - handed(t) },
        { key: 'r2', label: 'r2', lane: 2, share: (t) => handed(t) },
      ];
    }
    case 'ingress':
      return MOCK_ONLY.ingresses.map(([k, s, lane]) => ({ key: k, label: k, lane, share: () => s }));
    case 'partition':
      return MOCK_ONLY.partitions.map(([k, s, lane]) => ({ key: k, label: k, lane, share: () => s }));
    case 'quality':
      return MOCK_ONLY.quality.map(([k, s, lane]) => ({ key: k, label: k, lane, share: () => s }));
  }
}

/** A bucket's split by the parts, jittered by a fixed amount per bucket and part, summing to the bucket. */
function splitBucket(v: number, t: number, parts: Part[], seed: number): number[] {
  const w = parts.map((p, i) => p.share(t) * (0.9 + 0.2 * unit(seed + i, Math.floor(t / HOUR))));
  const sum = total(w) || 1;
  const out = w.map((x) => Math.round((v * x) / sum));
  // the rounding's remainder on the largest, so the parts sum to the bucket
  const big = out.indexOf(Math.max(...out));
  if (big >= 0) out[big] = out[big]! + v - total(out);
  return out;
}

/** The parts' buckets over the window and its prior. */
function cutSeries(cut: SpendCut, f: { start: number; bucket: number; n: number }, b: { buckets: number[]; prior: number[] }, r2At: number): SpendSeries[] {
  const parts = partsOf(cut, r2At);
  const seed = 101 + SPEND_CUT_SEED[cut];
  const split = (xs: number[], from: number) => xs.map((v, i) => splitBucket(v, from + (i + 0.5) * f.bucket, parts, seed));
  const now = split(b.buckets, f.start);
  const before = split(b.prior, f.start - f.n * f.bucket);
  return parts.map((p, j) => ({ key: p.key, label: p.label, ...(p.lane ? { lane: p.lane } : {}), buckets: now.map((r) => r[j]!), prior: before.map((r) => r[j]!) }));
}

const SPEND_CUT_SEED: Record<SpendCut, number> = { actor: 0, model: 10, revision: 20, ingress: 30, partition: 40, quality: 50 };

/** At most four lines and the rest as one: a ninth hue is never generated (the chart's rule). Largest first. */
export function foldSeries(series: SpendSeries[], keep = 4): SpendSeries[] {
  const sorted = [...series].sort((a, b) => total(b.buckets) - total(a.buckets));
  if (sorted.length <= keep + 1) return sorted;
  const rest = sorted.slice(keep);
  const add = (pick: (s: SpendSeries) => number[]) => pick(rest[0]!).map((_, i) => total(rest.map((s) => pick(s)[i]!)));
  return [...sorted.slice(0, keep), { key: 'other', label: `${rest.length} others`, buckets: add((s) => s.buckets), prior: add((s) => s.prior) }];
}

/** Tokens and calls behind a sum of model money at a price (per 1k in, per 1k out). */
function causes(modelMoney: number, price: { in: number; out: number }) {
  const tokensIn = Math.round((modelMoney * 1000) / (price.in + MOCK_ONLY.outPerIn * price.out));
  return { tokensIn, tokensOut: Math.round(tokensIn * MOCK_ONLY.outPerIn), calls: Math.round(tokensIn / MOCK_ONLY.inPerCall) };
}

/** The cut's rows, with tokens and calls: an actor's and a model's at its model's price; any other cut's at the app's blend. */
function rowsOf(cut: SpendCut, series: SpendSeries[], blend: { tokensIn: number; tokensOut: number; calls: number; money: number }): SpendCutRow[] {
  const toolShare = MOCK_ONLY.toolShare.support ?? 0;
  return series.map((s) => {
    const spent = total(s.buckets);
    const prior = total(s.prior);
    let c = { tokensIn: 0, tokensOut: 0, calls: 0 };
    if (cut === 'actor') c = causes(spent * (1 - toolShare), MOCK_ONLY.models[MOCK_ONLY.actors[s.key]!.model]);
    else if (cut === 'model') {
      const m = Object.values(MOCK_ONLY.models).find((x) => x.model === s.key);
      c = m ? causes(spent, m) : { tokensIn: 0, tokensOut: 0, calls: 0 };
    } else if (blend.money > 0) {
      const k = (spent * (1 - toolShare)) / blend.money;
      c = { tokensIn: Math.round(blend.tokensIn * k), tokensOut: Math.round(blend.tokensOut * k), calls: Math.round(blend.calls * k) };
    }
    return { key: s.key, label: s.label, ...(s.lane ? { lane: s.lane } : {}), spent, prior, ...c };
  }).sort((a, b) => b.spent - a.spent);
}

/* The app's limits, cap hits and sessions. */

const num = (v: KeyValue | undefined, d: number) => (typeof v === 'number' ? v : d);

/** Latest's limits as the Revisions mock pins them (app.budget.*, app.steps.*, app.caps, actor.*.caps). */
export function limitsOf(name: string, revision: string): SpendLimits {
  const keys = new Map((revisionView(name, revision)?.keys ?? []).map((k) => [k.key, k.effective]));
  const caps: CapLine[] = [];
  const read = (key: string, actor?: string) => {
    const v = keys.get(key);
    if (!Array.isArray(v)) return;
    for (const c of v) {
      if (!c || typeof c !== 'object' || Array.isArray(c)) continue;
      const th = Array.isArray(c.thresholds) ? c.thresholds : [];
      for (const t of th) {
        if (!t || typeof t !== 'object' || Array.isArray(t)) continue;
        caps.push({
          counter: String(c.counter), scope: String(c.scope) as CapLine['scope'], ...(actor ? { actor } : {}),
          at: num(t.at, 0), action: String(t.action) as CapLine['action'], key,
        });
      }
    }
  };
  read('app.caps');
  for (const k of keys.keys()) {
    const m = /^actor\.([^.]+)\.caps$/.exec(k);
    if (m) read(k, m[1]);
  }
  const ex = keys.get('app.budget.on_exhausted');
  return {
    revision,
    budget: {
      sessionMicros: num(keys.get('app.budget.session_micros'), 0),
      softPct: num(keys.get('app.budget.soft_pct'), 80),
      wrapPct: num(keys.get('app.budget.wrap_pct'), 95),
      onExhausted: ex === 'refuse' ? 'refuse' : 'finish',
    },
    steps: { cap: num(keys.get('app.steps.cap'), 0), grace: num(keys.get('app.steps.grace'), 0) },
    caps,
  };
}

/** A session's cost per step in up to 24 groups: a spike (one costly turn) or a grind, by its seed. */
function perStepOf(seed: number, spent: number, steps: number): number[] {
  const n = Math.max(2, Math.min(24, steps));
  const spike = unit(seed, 1) < 0.4;
  const at = Math.floor(unit(seed, 2) * n);
  const w = Array.from({ length: n }, (_, i) => (spike ? (i === at ? 8 : 0.6 + 0.4 * unit(seed, 10 + i)) : 0.7 + 0.6 * unit(seed, 10 + i)));
  const sum = total(w);
  const per = steps / n;
  return w.map((x) => Math.round((spent * x) / sum / per));
}

/** A uuid-shaped id from a seed. */
const idOf = (seed: number) => {
  const h = (n: number) => Math.floor(unit(seed, n) * 4294967296).toString(16).padStart(8, '0');
  const s = `${h(1)}${h(2)}${h(3)}${h(4)}`;
  return `${s.slice(0, 8)}-${s.slice(8, 12)}-4${s.slice(13, 16)}-8${s.slice(17, 20)}-${s.slice(20, 32)}`;
};

/** The sessions that ended over the last sixty days, each with when, what it cost, whether a cap ended it. */
function closedSessions(now: number, r2At: number, cap: number): (SpendSession & { at: number })[] {
  return Array.from({ length: MOCK_ONLY.closed }, (_, i) => {
    const seed = 500 + i;
    const at = now - (i + 0.3 + 0.6 * unit(seed, 3)) * (60 * DAY / MOCK_ONLY.closed);
    const raw = Math.round(7000 * Math.exp(2.7 * unit(seed, 4)));
    const spent = cap > 0 ? Math.min(cap, raw) : raw;
    const steps = Math.max(6, Math.round(spent / (60 + 90 * unit(seed, 5))));
    return {
      id: idOf(seed), label: MOCK_ONLY.labels[i % MOCK_ONLY.labels.length]!, revision: at >= r2At ? 'r2' : 'r1',
      actors: 2 + Math.floor(unit(seed, 6) * 5), steps, spent, capped: cap > 0 && raw >= cap, live: false, at,
      perStep: perStepOf(seed, spent, steps),
    };
  });
}

/** The ten costliest sessions active in the window: the live ones from the Overview, the ended ones from the history. */
function topOf(overview: AppOverviewView, now: number, from: number, r2At: number, limits: SpendLimits): SpendSession[] {
  const live: SpendSession[] = overview.sessions.rows.filter((r) => Date.parse(r.lastActivity) >= from).map((r, i) => {
    const steps = Math.max(3, Math.round(r.spent / 80));
    return {
      id: r.id, label: r.label!, revision: overview.head.live!.revision, actors: r.participants + 2, steps, spent: r.spent,
      capped: r.state === 'parked' && limits.budget.sessionMicros > 0 && r.spent >= limits.budget.sessionMicros, live: true,
      perStep: perStepOf(900 + i, r.spent, steps),
    };
  });
  const ended = closedSessions(now, r2At, limits.budget.sessionMicros).filter((s) => s.at >= from).map((s): SpendSession => {
    const { at, ...rest } = s;
    void at;
    return rest;
  });
  return [...live, ...ended].sort((a, b) => b.spent - a.spent).slice(0, 10);
}

/** An app's spend over the chosen window by the chosen cut, from its Overview view (the live hours). */
export function appSpendView(overview: AppOverviewView, window: SpendWindow, cut: SpendCut): AppSpendView {
  const name = overview.head.name;
  const now = Date.parse(overview.asOf);
  const r2At = r2AtOf(overview);
  const midnight = midnightOf(now);
  const todays = { support: { midnight, hourly: overview.spendToday.hourly } };
  const f = frameOf(window, now);
  const b = bucketsOf('support', f, todays.support, r2At);
  const spent = total(b.buckets);
  const prior = total(b.prior);
  const toolShare = MOCK_ONLY.toolShare.support ?? 0;
  // the app's tokens and calls: its model rows', summed
  const modelRows = rowsOf('model', cutSeries('model', f, b, r2At), { tokensIn: 0, tokensOut: 0, calls: 0, money: 0 });
  const blend = {
    tokensIn: total(modelRows.map((r) => r.tokensIn)), tokensOut: total(modelRows.map((r) => r.tokensOut)), calls: total(modelRows.map((r) => r.calls)),
    money: spent * (1 - toolShare),
  };
  const series = cutSeries(cut, f, b, r2At);
  const quality = rowsOf('quality', cutSeries('quality', f, b, r2At), blend);
  const qualityParts = quality.filter((r) => r.key !== 'live traffic');
  const limits = limitsOf(name, overview.head.live!.revision);
  const top = topOf(overview, now, f.start, r2At, limits);
  // unit economics: sessions ended at the mean, the median and p95 as shares of it, dearer from r2
  const sessions = { value: Math.max(1, Math.round(spent / MOCK_ONLY.session.mean)), prior: Math.max(1, Math.round(prior / MOCK_ONLY.session.mean)) };
  const afterShare = Math.min(1, Math.max(0, (now - r2At) / (now - f.start)));
  const priorAfter = Math.min(1, Math.max(0, (f.start - r2At) / (f.start - (f.start - f.n * f.bucket))));
  const at = (pair: number[], share: number) => pair[0]! + (pair[1]! - pair[0]!) * share;
  const turns = { value: Math.max(1, Math.round(spent / at(MOCK_ONLY.turn, afterShare))), prior: Math.max(1, Math.round(prior / at(MOCK_ONLY.turn, priorAfter))) };
  const mean = { value: spent / sessions.value, prior: prior / sessions.prior };
  const capped = top.filter((s) => s.capped).length;
  const capHits: CapHit[] = limits.caps.map((c, i) => {
    const per = c.action === 'stop' ? 0 : c.counter === 'steps' ? 0.01 : 0.02;
    const count = c.action === 'stop' && c.counter === 'cost_micros' ? capped : Math.round(sessions.value * per * (0.6 + 0.8 * unit(70 + i, Math.floor(f.start / DAY))));
    return { key: c.key, counter: c.counter, action: c.action, at: c.at, count };
  });
  const tools = MOCK_ONLY.tools.map(([tool, share, each]) => {
    const money = Math.round(spent * toolShare * share);
    return { name: tool, spent: money, calls: Math.round(money / each) };
  });
  return {
    asOf: overview.asOf,
    head: { name, environment: overview.head.environment },
    window,
    cut,
    strip: stripOf(['support'], now, todays, r2At),
    rate: rateOf(['support'], now, todays, r2At),
    unit: {
      median: { value: Math.round(mean.value * at(MOCK_ONLY.session.median, afterShare)), prior: Math.round(mean.prior * at(MOCK_ONLY.session.median, priorAfter)) },
      p95: { value: Math.round(mean.value * at(MOCK_ONLY.session.p95, afterShare)), prior: Math.round(mean.prior * at(MOCK_ONLY.session.p95, priorAfter)) },
      perTurn: { value: Math.round(spent / turns.value), prior: Math.round(prior / turns.prior) },
      sessions,
      turns,
    },
    quality: { spent: total(qualityParts.map((r) => r.spent)), prior: total(qualityParts.map((r) => r.prior)), components: qualityParts.map((r) => ({ name: r.label, spent: r.spent })) },
    capHits: { lines: capHits, sessions: capped },
    limits,
    split: { model: Math.round(spent * (1 - toolShare)), tool: spent - Math.round(spent * (1 - toolShare)) },
    unpriced: 0,
    chart: { start: iso(f.start), bucketMs: f.bucket, series: foldSeries(series) },
    rows: rowsOf(cut, series, blend),
    tools,
    top,
  };
}

/* The loaders: the live mocks, stepped on to now, then the view. */

export async function envSpend(window: SpendWindow, now: number = Date.now(), rnd: () => number = Math.random): Promise<EnvSpendView> {
  return envSpendView(liveEnv(now, rnd).home, window);
}

export async function appSpend(name: string, window: SpendWindow, cut: SpendCut, now: number = Date.now(), rnd: () => number = Math.random): Promise<AppSpendView> {
  return appSpendView(liveApp(name, now, rnd).view, window, cut);
}
