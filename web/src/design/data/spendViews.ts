// The two Spend views, as docs/2026-11-08-design-console-views.md §3 (views/spend, the
// environment's) and §4 (view/spend, an app's) name them, under §1's
// conventions: cost in micro-dollars, instants as ISO strings, a windowed number
// with its prior equal span (7d brings days 8 to 14), a mean with its count.
// The cards are docs/2026-11-07-design-console-pages.md §3.3 (the bill-reading page: by app, by
// provider and model, the projection) and §3.7.6 (the tuning page: by actor,
// model, revision, ingress, partition and quality component; unit economics;
// the cap tally; the costly sessions). The two divide by granularity: the
// environment's never names an actor, a revision or a session; the app's never
// names another app or a provider as such.
//
// Added by the pages (each marked "Added"): the window is a query parameter
// (the strip carries all five, the chart and the tables the chosen one), the
// chart's buckets, a lane per series (the identity colour the kit already gives
// an actor), the spend no price sheet could price, the model and tool money
// split, the tools table, and the app's limits as its latest revision pins
// them, for the caps block that sends a change to Revisions.
import type { Lane } from '../values/ActorName';
import type { Iso } from './views';

/** The five windows (docs/2026-11-08-design-console-views.md §1); each brings its prior equal span. */
export type SpendWindow = '24h' | '72h' | '7d' | '14d' | '1m';
export const SPEND_WINDOWS: readonly SpendWindow[] = ['24h', '72h', '7d', '14d', '1m'];

/** A window's length. 1m is thirty days. */
export const WINDOW_MS: Record<SpendWindow, number> = {
  '24h': 24 * 3_600_000,
  '72h': 72 * 3_600_000,
  '7d': 7 * 86_400_000,
  '14d': 14 * 86_400_000,
  '1m': 30 * 86_400_000,
};

/** Added: how wide one bucket of the chart is in each window, so every window draws 24 to 30 points. */
export const BUCKET_MS: Record<SpendWindow, number> = {
  '24h': 3_600_000,
  '72h': 3 * 3_600_000,
  '7d': 6 * 3_600_000,
  '14d': 12 * 3_600_000,
  '1m': 86_400_000,
};

/** Spent in a window, and in the equal span before it. */
export interface WindowTotal {
  window: SpendWindow;
  spent: number;
  prior: number;
}

/** The rate now and the month at that rate. */
export interface BurnRate {
  /** Spent per hour over the last three whole hours. */
  perHour: number;
  /** This calendar month so far. */
  monthToDate: number;
  /** The month projected: so far, plus the last seven days' daily mean for each day left. */
  monthProjected: number;
  /** Last calendar month, whole. */
  lastMonth: number;
}

/**
 * Added: one line of the chart. `buckets` are the window's, oldest first, the
 * last still filling; `prior` the same buckets of the span before, for the
 * ghost. A series past the fourth folds into `other` (no lane).
 */
export interface SpendSeries {
  key: string;
  label: string;
  /** The kit's identity colour (--lane-N): an actor's own, an app's or a model's fixed one. None: the folded rest. */
  lane?: Lane;
  buckets: number[];
  prior: number[];
}

/** Added: the chart's frame: where its first bucket starts and how wide each is. */
export interface SpendChart {
  /** The first bucket's start. */
  start: Iso;
  bucketMs: number;
  series: SpendSeries[];
}

/** views/spend (docs/2026-11-08-design-console-views.md §3; the card, docs/2026-11-07-design-console-pages.md §3.3). */
export interface EnvSpendView {
  asOf: Iso;
  head: { name: string };
  /** The chosen window, which the chart and the tables are over. */
  window: SpendWindow;
  /** The totals strip: the five windows, each with its prior. */
  strip: WindowTotal[];
  rate: BurnRate;
  /** Added: calls in the window no price sheet could price (arbor.llm.unpriced): the figures understate while any. */
  unpriced: number;
  /** Spend over time by app, a series each. */
  chart: SpendChart;
  /** By app over the window (the chart's numbers, with the change), the catalog's order. */
  apps: EnvSpendApp[];
  /** By provider and model over the window: what we paid each provider. */
  models: EnvSpendModel[];
  /** The scan stopped short: the figures cover fewer sessions than the span held. */
  truncated?: boolean;
}

export interface EnvSpendApp {
  name: string;
  lane?: Lane;
  spent: number;
  prior: number;
}

export interface EnvSpendModel {
  /** None: no provider claims the model (a test double, an unpriced name). */
  provider?: string;
  model: string;
  spent: number;
  prior: number;
}

/** The cuts of the app's chart (docs/2026-11-07-design-console-pages.md §3.7.6), actor first. */
export type SpendCut = 'actor' | 'model' | 'revision' | 'ingress' | 'partition' | 'quality';
export const SPEND_CUTS: readonly SpendCut[] = ['actor', 'model', 'revision', 'ingress', 'partition', 'quality'];

/** A number over the window and the prior span. */
export interface Change {
  value: number;
  prior: number;
}

/** One row of the cut's table: its spend with the change, and the causes beside it. */
export interface SpendCutRow {
  key: string;
  label: string;
  lane?: Lane;
  spent: number;
  prior: number;
  tokensIn: number;
  tokensOut: number;
  calls: number;
}

/** A cap line as the revision pins it: on a counter, over a scope, at a sum, with an action (domain.Cap, domain.Threshold). */
export interface CapLine {
  counter: string;
  scope: 'actor' | 'subtree' | 'session';
  /** For an actor's cap: the definition it is on (`actor.<name>.caps`). */
  actor?: string;
  at: number;
  action: 'notify' | 'tell' | 'refuse' | 'stop';
  /** The flat key that sets it, for the draft's ?key=. */
  key: string;
}

/**
 * Added: the app's limits as latest's revision pins them (app.budget, app.caps,
 * app.steps, actor.*.caps): revisioned keys with no environment home, so they
 * are changed through a draft, never the app's Settings (2026-11-09-proposal-console-model.md §3.9).
 */
export interface SpendLimits {
  revision: string;
  budget: { sessionMicros: number; softPct: number; wrapPct: number; onExhausted: 'finish' | 'refuse' };
  steps: { cap: number; grace: number };
  caps: CapLine[];
}

/**
 * The limits as the node serves them (view/spend's `limits`): what latest
 * pins, and only that. A budget or steps setting latest leaves unset is
 * absent (the node applies its defaults: no pool, conserve at 80%, wrap up
 * at 95%, finish; no steps cap), never filled in here. SpendLimits (the
 * mock's, every part present) is one of these.
 */
export interface PinnedLimits {
  /** None: the app has no latest revision. */
  revision?: string;
  budget?: { sessionMicros?: number; softPct?: number; wrapPct?: number; onExhausted?: 'finish' | 'refuse' };
  steps?: { cap?: number; grace?: number };
  caps: CapLine[];
}

/** How often one cap line was reached in the window (the node: by how many sessions). */
export interface CapHit {
  /** The line, as the limits name it, by its key and counter. */
  key: string;
  counter: string;
  /** The line's action; the node's tally names none (it tallies the line's limit, the hard line). */
  action?: CapLine['action'];
  at: number;
  count: number;
}

/** One of the costly sessions. */
export interface SpendSession {
  id: string;
  /** Its `name` label, as the sessions list names a session; none: the page writes its id. */
  label?: string;
  revision: string;
  actors: number;
  steps: number;
  spent: number;
  /** Ended or parked by a cap in the window. */
  capped: boolean;
  /** Still running. */
  live: boolean;
  /** Its cost per step, in up to 24 groups of steps, oldest first: one costly turn against a long grind. */
  perStep: number[];
}

/** view/spend for an app (docs/2026-11-08-design-console-views.md §4; the card, docs/2026-11-07-design-console-pages.md §3.7.6). */
export interface AppSpendView {
  asOf: Iso;
  head: { name: string; environment: string };
  window: SpendWindow;
  /** The cut the chart and the first table are by. */
  cut: SpendCut;
  strip: WindowTotal[];
  rate: BurnRate;
  /** Unit economics over the window: per session (median and p95, over `sessions` ended), per turn. */
  unit: { median: Change; p95: Change; perTurn: Change; sessions: Change; turns: Change };
  /** What the quality components (monitors, experiment runs, confirmations, benchmark runs, probes) cost in the window: in the total, marked. */
  quality: { spent: number; prior: number; components: { name: string; spent: number }[] };
  /** Cap hits in the window, by line, and how many sessions a cap parked or ended. */
  capHits: { lines: CapHit[]; sessions: number };
  /** Added: the limits the caps block reads in words. */
  limits: PinnedLimits;
  /** Added: the window's money that went to models and to tools (model_micros, tool_micros). */
  split: { model: number; tool: number };
  /** Added: calls in the window no price sheet could price. */
  unpriced: number;
  chart: SpendChart;
  /** The cut's rows over the window, largest first (the table, not the chart, folds nothing). */
  rows: SpendCutRow[];
  /** Added: tool calls and their cost over the window, largest first. */
  tools: { name: string; calls: number; spent: number }[];
  /** The ten costliest sessions in the window. */
  top: SpendSession[];
  /** The scan stopped short: the figures cover fewer sessions than the span held. */
  truncated?: boolean;
}

/*
 * What the page reads: the view above as either source gives it. The node's
 * app view/spend (docs/console-handoff.md "Console views, the fix pass" row
 * 6) puts the quality module's spend beside the total, never in it (its
 * sessions are the module's own, which a live listing leaves out), and says
 * so with `beside`; a share of it is then beside / (total + beside). The
 * mock's is in the total.
 */
export interface AppSpendRead extends Omit<AppSpendView, 'quality'> {
  quality: AppSpendView['quality'] & { beside?: boolean };
}
