// An app's Quality views (docs/2026-11-08-design-console-views.md §4.1; the cards,
// docs/2026-11-07-design-console-pages.md §3.7.5 from Monitors on; the model,
// docs/2026-11-08-design-eval-v2.md §2–§4), under §1's conventions: instants as ISO
// strings, money in micro-dollars, a mean always with its count ({mean, n}),
// lists in their natural order with trouble as a count or a mark beside them,
// and the plain-words sources as structure: an eval's matcher, judgements and
// grade rule, a monitor's policy. The page writes the sentence (pages/app/
// quality/words.ts), so it can never drift from what runs.
//
// The views here are the first half of the section: the hub (view/quality),
// the Evals matrix (view/quality/evals), the eval (view/quality/evals/{eval}),
// Monitors (view/quality/monitors) and the monitor (view/quality/monitors/{id}).
// What the cards ask beyond §4.1's rows is marked "added" below, each with its
// line in 2026-11-08-design-console-views.md §4.1.
import type { AppState } from './appViews';
import type { Iso, SessionHeadFacts } from './views';

/* The words every Quality view shares. */

/** A mean and the count it is over (§1: never a mean alone); the page greys a mean under the eval's readable count. */
export interface MeanN {
  /** 0..1, every grade's one scale. */
  mean: number;
  n: number;
}

/** The section's five components, in the card's order. */
export type QualityComponent = 'eval' | 'monitor' | 'experiment' | 'benchmark' | 'probe';
export const QUALITY_COMPONENTS: readonly QualityComponent[] = ['eval', 'monitor', 'experiment', 'benchmark', 'probe'];

/** The head every Quality page draws: the app's (the Sessions page's head without the retention). */
export interface QualityHead {
  name: string;
  environment: string;
  /** The app's state; absent where the page's one view does not carry it (the node's quality views). */
  state?: AppState;
  /** The default ingress and the revision it resolves to: the fact line's `ingress latest → r2`; absent as the state is. */
  live?: { ingress: string; revision: string };
}

/* An eval's structure (docs/2026-11-08-design-eval-v2.md §4): the matcher, the judgements, the grade rule. */

/**
 * The matcher's *when*: the closed vocabulary over what the ledger records,
 * compound with and, or, not.
 */
export type When =
  | { kind: 'actor_ran'; actor: string }
  | { kind: 'tool_called'; tool: string }
  | { kind: 'message_arrived'; message: string; root: string }
  | { kind: 'cap_fired'; cap?: string }
  | { kind: 'session_closed' }
  | { kind: 'label_set'; key: string; value?: string }
  | { kind: 'and'; of: When[] }
  | { kind: 'or'; of: When[] }
  | { kind: 'not'; of: When };

/** The window: the part judged. Natural is the condition's own slice (the turn, the call, the whole session). */
export type JudgedWindow =
  | { kind: 'natural' }
  | { kind: 'subtree' }
  | { kind: 'steps'; n: number }
  | { kind: 'to_close' };

/** The context: what the judge reads around the window. Before is the whole ledger up to the window's end. */
export type JudgeContext =
  | { kind: 'before' }
  | { kind: 'last_turns'; n: number }
  | { kind: 'actor_only' };

export interface Matcher {
  when: When;
  window: JudgedWindow;
  context: JudgeContext;
  /** Only the first match in a session is graded. */
  once: boolean;
}

/** A check: a deterministic assertion over the four slots a step commits, read in the window. Free. */
export type Check =
  | { kind: 'tool_args'; tool: string; arg: string; is: string }
  | { kind: 'state'; key: string; is: string }
  | { kind: 'outbox'; says: string }
  | { kind: 'cost'; underMicros: number }
  /** A check as the module writes it (its slot and fields), read as its own label: `sent reply matching /refund/`. */
  | { kind: 'named'; says: string };

/** The eval's one judge, at most: an agent with a rubric, answering named scores; `grade` names the one that is the grade, the rest are measures. */
export interface Judge {
  /** The agent definition that judges (`arbor-evals:rubric`, or one in the app's bundle). */
  agent: string;
  rubric: string;
  /** The model it runs on; absent where the view does not say (the judge's app's settings decide it). */
  model?: string;
  scores: string[];
  grade: string;
}

/** The grade rule: the one there is (checks gate, the judge scores; no judge, 1). */
export type GradeRule = { kind: 'checks_gate_judge_scores' };

export interface EvalDefinition {
  matcher: Matcher;
  checks: Check[];
  judge?: Judge;
  rule: GradeRule;
  /** A mean at or above it passes. */
  threshold: number;
  /** A mean over fewer grades is not read (grey, never coloured). */
  readableN: number;
}

/** One eval's verdict on one slice of one ledger. */
export interface Grade {
  id: string;
  eval: string;
  /** The eval's version it was graded by. */
  version: string;
  at: Iso;
  /** The label is the session's external id; the id itself where the view gives the id alone. */
  session: { id: string; label: string };
  revision: string;
  /** The slice judged, as session-wide steps (the Ledger's numbers). */
  slice: { from: number; to: number };
  /** 0..1; null when it could not be taken (the judge could not answer). */
  scalar: number | null;
  /** The judge's other named scores. */
  measures: { name: string; value: number }[];
  /** The checks: how many passed, and the names of any that failed (a failed check makes the grade 0); absent where the view does not list them. */
  checks?: { passed: number; failed: string[] };
  /** Micro-dollars: the judge's call (checks cost nothing). */
  cost: number;
  /** The monitor that asked for it; absent for another source (on demand, a run, a probe). */
  monitor?: string;
  /** Added: graded before the window's end was reached (a scope to the session's close under an earlier trigger): the grade says so. */
  partial?: boolean;
}

/* A monitor's policy (docs/2026-11-08-design-eval-v2.md §3, §4 "When a monitor grades"). */

/** When a match is graded: on the match, a duration after it, when the session has been quiet that long, or at close. */
export type Trigger =
  | { kind: 'on_match' }
  | { kind: 'after'; ms: number }
  | { kind: 'quiet'; ms: number }
  | { kind: 'at_close' };

export interface MonitorFilter {
  /** The ingresses whose sessions it watches; empty is every ingress. */
  ingresses: string[];
  /** Revisions it is limited to; absent is any. */
  revisions?: string[];
  partition?: string;
  labels?: { key: string; value: string }[];
}

export interface Monitor {
  name: string;
  on: boolean;
  /** Added: when it was last turned on or off, and by whom (the On/Off verb's history line); absent where the view does not say. */
  toggled?: { at: Iso; by: string };
  filter: MonitorFilter;
  /** The share of matches graded (0..1) and the most it grades in an hour. */
  sample: { rate: number; ceilingPerHour: number };
  evals: string[];
  trigger: Trigger;
}

/** A monitor's numbers over a span: what matched, what was graded, what the ceiling cut, what waits, what it cost. */
export interface MonitorCounts {
  matched: number;
  graded: number;
  /** Matched and sampled but not graded because the ceiling was hit. */
  clipped: number;
  /** Matched, waiting on the trigger. */
  due: number;
  spend: number;
}

/* view/quality: the hub. */

/** One thing in the section that needs a person, in one sentence, with the page that owns it. */
export interface QualityEvent {
  component: QualityComponent;
  /** What kind of trouble or news: `failing`, `clipped`, `off`, `run_finished`, `ready`, `red`, `probe_finished`. */
  kind: string;
  /** bad: something is wrong; warn: something may be; note: news to read. */
  tone: 'bad' | 'warn' | 'note';
  what: string;
  since: Iso;
  /** The console page that owns it (`/apps/support/quality/evals/resolution`), and the link's words. */
  routes: { open: string };
  action: string;
}

export interface QualityHubView {
  asOf: Iso;
  head: QualityHead;
  /** No eval yet: the page is the explanation and the recipe for the first. */
  new: boolean;
  /** The quality events (handed), newest first, never by severity. */
  events: QualityEvent[];
  components: {
    evals: { count: number; failing: number; notRun?: number };
    monitors: { on: number; off?: number; graded: number; clipped: number };
    experiments: { open: number; awaitingRun: number; ready: number };
    benchmarks: { revision: string; green: number; yellow: number; red: number; notRun: number; running?: number };
    probes: { recent: number; running?: number };
  };
  /** Added: every live grade this week against last week's (the hub's first figure), and how many; absent where the view does not carry it. */
  grades?: { week: MeanN; prior: MeanN };
  /** Quality spend by component over the week, each with the week before; and today's, all components (absent where the view does not carry it). */
  spend: { today?: number; byComponent: { component: 'monitors' | 'experiment_runs' | 'confirmations' | 'benchmark_runs' | 'probes' | 'on_demand'; spent: number; prior: number }[] };
}

/* view/quality/evals: the matrix. */

export type QualityWindow = '24h' | '7d' | '30d';
export const QUALITY_WINDOWS: readonly QualityWindow[] = ['24h', '7d', '30d'];

/** A revision some active ingress targets now: a column. */
export interface LiveRevision {
  revision: string;
  release?: string;
  /** The ingresses that target it. */
  ingresses: string[];
}

/** Failing: under its threshold on a live revision with a readable count. Not run: no monitor that is on runs it. Passing: the rest. */
export type EvalTier = 'failing' | 'not_run' | 'passing';
export const EVAL_TIERS: readonly EvalTier[] = ['failing', 'not_run', 'passing'];

export interface EvalRow {
  name: string;
  version: string;
  /** The matcher's when, and once (the row's trigger words); absent where the view's row does not carry the matcher. */
  when?: When;
  once?: boolean;
  threshold: number;
  readableN: number;
  /** Whether a judge grades it (so a grade costs a call); absent where the view does not say (then read from the cost). */
  judged?: boolean;
  tier: EvalTier;
  /** One per live revision, in the columns' order; null: no grade in the window. */
  cells: { revision: string; cell: MeanN | null }[];
  /** Added: what a grade costs on average, and the week's spend on it. */
  costPerGrade: number;
  spendWeek: number;
  /** How many monitors that are on run it. */
  monitors: number;
  /** An open experiment that decides by it (or gathers by it); its id and question absent where the view gives the mark alone. */
  experiment?: { id?: string; question?: string };
}

export interface EvalsMatrixView {
  asOf: Iso;
  head: QualityHead;
  window: QualityWindow;
  revisions: LiveRevision[];
  /** In their tiers (failing, not run, passing), by name within a tier: the card's order, which a row leaves only when its tier changes. */
  rows: EvalRow[];
}

/** Added (the cell's drawer, `view/quality/evals/{eval}/grades?revision=&window=`): the grades behind one cell, newest first. */
export interface EvalGradesView {
  asOf: Iso;
  eval: string;
  revision: string;
  window: QualityWindow;
  cell: MeanN | null;
  threshold: number;
  readableN: number;
  /** The newest, up to a page. */
  grades: Grade[];
  /** The cursor of the next page (older grades); absent on the last. */
  next?: string;
}

/* view/quality/evals/{eval}: the eval. */

/** A series of daily {mean, n} per live revision (null: no grade that day), and a lane for its line. */
export interface TrendSeries {
  revision: string;
  /** The identity colour the kit gives it (--lane-N), fixed per revision. */
  lane: number;
  points: (MeanN | null)[];
}

export interface Trend {
  /** The first bucket's start (the operator's midnight). */
  start: Iso;
  bucketMs: number;
  buckets: number;
  series: TrendSeries[];
}

export interface EvalView {
  asOf: Iso;
  head: QualityHead;
  eval: {
    name: string;
    version: string;
    /** Added: who wrote the current version, and when. */
    author?: string;
    at: Iso;
    /** The author's note: what it tests and why (absent: none written). */
    note?: string;
    definition: EvalDefinition;
  };
  /** The versions newest first, each change in a line. */
  versions: { version: string; at: Iso; by?: string; change: string }[];
  /** This week's {mean, n} per live revision (the matrix row). */
  live: { revision: string; cell: MeanN | null }[];
  /** The grade by day over the trend's span, one line per live revision, with the version changes as ticks (bucket index). */
  trend: Trend & { ticks: { bucket: number; from: string; to: string }[] };
  /** Each measure the same way. */
  measures: { name: string; trend: Trend }[];
  spend: { week: number; prior: number; perGrade: number };
  usedBy: {
    monitors: { name: string; on: boolean; sample: Monitor['sample']; trigger: Trigger }[];
    experiments: { id: string; question: string }[];
    /** Added: the benchmarks whose cases it fires on. */
    benchmarks: { id: string; name: string }[];
  };
  /** The newest grades, up to a page. */
  recent: Grade[];
}

/* view/quality/monitors and view/quality/monitors/{id}. */

export interface MonitorRow extends Monitor {
  /** This week's numbers. */
  week: MonitorCounts;
  /** Added: the days this week the ceiling cut anything (absent where the view, the list's, has the week's total alone). */
  clippedDays?: number;
  /** Added: today's spend, and the newest grade it took (absent as clippedDays is). */
  spendToday?: number;
  lastGraded?: Iso;
}

export interface MonitorsView {
  asOf: Iso;
  head: QualityHead;
  /** The week's totals, and last week's spend for its change (absent where the view does not carry it). */
  totals: { spend: number; prior?: number; graded: number; due: number };
  /** The evals no monitor that is on runs (handed): the matrix's not-run tier. */
  unmonitored: string[];
  monitors: MonitorRow[];
}

/** Why a match waits: the trigger's clock (after: since the match; quiet: since the session's last step). */
export type DueReason = { kind: 'after'; since: Iso } | { kind: 'quiet'; since: Iso } | { kind: 'at_close' };

export interface DueItem {
  session: { id: string; label?: string };
  eval: string;
  /** Absent for at close: it waits on the session, not a clock. */
  dueAt?: Iso;
  reason: DueReason;
}

export interface MonitorDay extends MonitorCounts {
  /** The day's start (the operator's midnight). */
  day: Iso;
}

export interface MonitorView {
  asOf: Iso;
  head: QualityHead;
  monitor: MonitorRow;
  /** Per day, oldest first, since the monitor began (up to 30). */
  days: MonitorDay[];
  /** Per eval it runs: this week's {mean, n} over its grades, with the eval's threshold and readable count. */
  perEval: { eval: string; cell: MeanN | null; threshold?: number; readableN?: number }[];
  /** The due list (handed), soonest first. */
  due: DueItem[];
  /** Its newest grades. */
  recent: Grade[];
}

/*
 * The second half (docs/2026-11-07-design-console-pages.md §3.7.5 from Experiments on, §3.8.7):
 * the offline work. A case is a kept slice owned by one experiment or one
 * benchmark; a run executes its owner's cases under arms (an experiment's base
 * and candidates; a benchmark's revisions), a replay per case × arm, graded by
 * every eval that fires; a probe is the owner-less run of one case under one
 * change. Every number here is a mean of replay grades with its count.
 */

/** One eval's grade on one replay (or a probe's), as a run's cell or a probe's row shows it: the scalar against the eval's line. */
export interface ReplayGrade {
  eval: string;
  /** The eval's version it was graded by. */
  version: string;
  scalar: number;
  threshold: number;
  measures: { name: string; value: number }[];
  checks: { passed: number; failed: string[] };
  /** Added: the judge's reasoning in a sentence (the cell's evidence; none for checks only). */
  reasoning?: string;
  cost: number;
}

/** Where a case came from: the live grade that found it, the probe it was kept from; and the owner it was copied from, if it was. */
export type CaseSource =
  | { kind: 'grade'; grade: string; eval: string; scalar: number }
  | { kind: 'probe'; probe: string };

/** The owner of cases and runs. */
export type QualityOwner = { kind: 'experiment'; id: string; name: string } | { kind: 'benchmark'; id: string; name: string };

/** A line of a case's transcript, for the eye: a step, who, what (the window marked). */
export interface CaseLine {
  step: number;
  who: string;
  text: string;
  /** Inside the window: the part the evals judge. */
  window: boolean;
}

export interface QualityCase {
  id: string;
  /** Its number within its owner (`#12`). */
  number: number;
  owner: QualityOwner;
  /** tuning: replayed on every run; confirmation: held back, graded only by Confirm. */
  role: 'tuning' | 'confirmation';
  /** Kept as a regression check for a fixed bug (a benchmark's). */
  regression: boolean;
  session: { id: string; label: string };
  /** The origin session's revision. */
  revision: string;
  /** The slice judged, as session-wide steps (the fork point is its start). */
  slice: { from: number; to: number };
  /** When it was kept, and by whom. */
  at: Iso;
  by: string;
  foundBy: CaseSource;
  /** Added: the owner it was copied from (a case kept into a second owner is a copy). */
  copiedFrom?: QualityOwner;
  /** The slice in one line. */
  summary: string;
  /** The evals whose matchers fire on it (generated words on the page). */
  matches: string[];
  /** Added: the prefix's last steps and the original outcome past the point, for the drawer. */
  lines: CaseLine[];
}

/**
 * A case as a list or a drawer may get it: its id, and what the view carries
 * of the rest (a module's case row gives the case's name, session, fork point,
 * who kept it and when, its marks and a probe it came from; no number within
 * its owner, no summary, no lines, no grade value).
 */
export type CaseRow = Pick<QualityCase, 'id' | 'owner'> & Partial<Omit<QualityCase, 'id' | 'owner'>> & { name?: string };

/** A run of an owner's cases under arms. */
export interface RunSummary {
  id: string;
  /** Its number within its owner (`run 3`). */
  number: number;
  owner: QualityOwner;
  /** confirm: a run of the confirmation cases (an experiment's Confirm). */
  kind: 'run' | 'confirm';
  /** The arms, the baseline first: `r2` (the base), `c2`, `c3`; a benchmark's revisions. */
  arms: string[];
  at: Iso;
  /** Who started it; absent where the view does not say. */
  by?: string;
  /** planned: written, not started yet. */
  status: 'planned' | 'running' | 'done' | 'failed' | 'cancelled';
  /** Replays done of all (cases × arms); absent where the view's run line does not count them. */
  progress?: { done: number; of: number };
  cost: number;
  /** The eval versions it was graded by, and whether they differ from the owner's previous run; absent where the view's run line does not say (a benchmark's run list). */
  evalVersions?: { eval: string; version: string }[];
  versionsChanged?: boolean;
  /** The verdict, an experiment's run: the best candidate, its weighted delta, better on k of n deciding evals; a benchmark's: the score per arm. */
  verdict?: { best: string; delta: number; better: number; of: number };
  scores?: { arm: string; score: number }[];
}

/** One cell of a run's grid: one case under one arm, its replay's grades, and the evals that fired on the original but not here. */
export interface RunCell {
  case: string;
  arm: string;
  grades: ReplayGrade[];
  didNotFire: string[];
  cost: number;
}

/**
 * A grade in a run's grid: the eval and its scalar, and what the view carries
 * of the rest (the run's view gives the eval, the value and where it starts;
 * the scalar is null where the grade could not be taken).
 */
export type GridGrade = Pick<ReplayGrade, 'eval'> & Partial<Omit<ReplayGrade, 'eval' | 'scalar'>> & { scalar: number | null };

/** One cell of the run's grid as the run's view gives it; failed where its replay did not finish, with the reason. */
export interface RunGridCell {
  case: string;
  arm: string;
  grades: GridGrade[];
  didNotFire: string[];
  cost: number;
  failed?: { reason?: string };
}

/** view/quality/runs/{run}: the run (the drawer leads with the footer, then the grid's first rows). */
export interface RunView {
  asOf: Iso;
  /** Its number, and whether its eval versions moved, absent where the view gives the run alone (not its owner's list). */
  run: Omit<RunSummary, 'number' | 'versionsChanged'> & { number?: number; versionsChanged?: boolean };
  /** The cases in the owner's order; all but the id absent where the view names the cases by id. */
  cases: (Pick<QualityCase, 'id'> & Partial<Pick<QualityCase, 'number' | 'role' | 'session' | 'summary'>>)[];
  cells: RunGridCell[];
  /** An experiment's: per arm the objective's score (weighted mean), its delta against the baseline, cost; ranked. A benchmark's: per arm its score and band (absent where the arm has no grade). */
  footer:
    | { kind: 'ranking'; arms: { arm: string; score: number; delta: number; cost: number; rank: number }[] }
    | { kind: 'scores'; bands: Bands; arms: { arm: string; score?: number; band?: Band; cost: number }[] };
  /** Evals that fired, of the times they fired on the originals (`fired on 9 of 12`). */
  fired: { fired: number; of: number };
}

/** view/quality/runs/{run}/{case}/{arm}: the cell (the drawer: the window around the first divergence, the grades under it). */
export interface CellView {
  asOf: Iso;
  /** The run; its number and arms absent where the view gives the cell's arm and baseline alone. */
  run: Pick<RunSummary, 'id' | 'owner'> & Partial<Pick<RunSummary, 'number' | 'arms'>>;
  /** The case; what the view's case row does not carry (its number, provenance, summary, lines) absent. */
  case: CaseRow;
  arm: string;
  baseline: string;
  /** The first step the two differ at; absent where they were not compared. */
  divergence?: number;
  /** Around the divergence: the baseline's replay, the arm's, and the original's (the left column's two readings). */
  columns: { baseline: CaseLine[]; arm: CaseLine[]; original: CaseLine[] };
  /** Each grade with its eval's line where the view gives it (a cell's grades carry no threshold). */
  grades: GridGrade[];
  /** The evals that fired on the original and not here; absent where the view does not list them (the run's grid does). */
  didNotFire?: string[];
  cost: number;
}

/* Experiments. */

/** A key the candidate's overlay sets, against the base's value (the minified diff). */
export interface OverlayChange {
  key: string;
  from?: string;
  to: string;
}

export interface Candidate {
  id: string;
  status: 'proposed' | 'run' | 'dropped' | 'promoted';
  at: Iso;
  /** Who wrote it; absent where the view does not say. */
  by?: string;
  /** Why, in its author's words; absent where it was given none. */
  note?: string;
  changes: OverlayChange[];
  /** The run numbers it was an arm of. */
  runs: number[];
  /** Its best weighted delta against the baseline over those runs. */
  best?: number;
}

/** A deciding eval: its weight in the objective, its line. */
export interface DecidingEval {
  eval: string;
  /** Its weight in the objective; absent where the experiment's objective gives none. */
  weight?: number;
  /** The eval's line and readable count; absent where the view names the eval and its weight alone (the experiment's). */
  threshold?: number;
  readableN?: number;
}

/** The experiment's stage, for the list and the hub: awaiting a run (the newest candidate never ran), a run to read, confirmed and ready, concluded. */
export type ExperimentStage = 'awaiting_run' | 'to_read' | 'ready' | 'concluded';

export interface ExperimentRow {
  id: string;
  question: string;
  base: string;
  stage: ExperimentStage;
  opened: Iso;
  /** Who opened it; absent where the view's row does not say. */
  by?: string;
  /** The newest live candidate, its key count, and how many were dropped before it. */
  current?: { id: string; keys: number };
  /** The live candidates; absent where the view's row gives the current one and the dropped count alone. */
  live?: number;
  dropped: number;
  /** The cases, tuning and held back to confirm; where the view gives the count alone, the total. */
  cases: { tuning?: number; confirmation?: number; total?: number };
  /** The latest run's verdict against the baseline; none: not run yet. Its number, time and cost absent where the view names the run alone. */
  latest?: { run?: string; number?: number; at?: Iso; best: string; delta: number; better: number; of: number; cost?: number };
  /** Confirmed: the confirmation cases graded, green on every deciding eval (when and whether green absent where the view says only that it ran). */
  confirmed?: { at?: Iso; green?: boolean };
  spend: number;
  conclusion?: { candidate?: string; revision?: string; at: Iso; outcome: 'promoted' | 'abandoned' };
}

export interface ExperimentsView {
  asOf: Iso;
  head: QualityHead;
  totals: { open: number; awaitingRun: number; ready: number; concluded: number };
  /** Newest first; concluded ones last, the page hides them by default. */
  experiments: ExperimentRow[];
}

/** One deciding eval × arm on a run: {mean, n} over its replays, the delta against the baseline's mean, and the measures the same way. */
export interface ScoreCell {
  arm: string;
  cell: MeanN | null;
  delta?: number;
  measures: { name: string; cell: MeanN | null }[];
}

export interface Scorecard {
  run: number;
  rows: { eval: string; cells: ScoreCell[] }[];
  /** Per arm, what its replays cost. */
  cost: { arm: string; cost: number }[];
}

export interface ExperimentView {
  asOf: Iso;
  head: QualityHead;
  experiment: ExperimentRow & {
    /** Its note; absent where the view carries the question alone. */
    note?: string;
    /**
     * The gather: the eval whose matcher it is (its when absent where the view
     * names the eval alone), its bounds in parts (days absent: no window), when
     * it last ran (absent: never), new matches since. Absent: it has no gather.
     */
    gather?: { eval: string; when?: When; bounds: { days?: number; revisions?: string[]; ingresses?: string[]; labels?: { key: string; value: string }[] }; lastAt?: Iso; newSince: number };
    decides: DecidingEval[];
    /** Added: the objective's cost term (a weighted score is lowered by this much per dollar per replay); absent where it has none. */
    costWeight?: number;
  };
  candidates: Candidate[];
  /** The latest run's scorecard (tuning cases), none until a run; the confirmation band apart, none until Confirm. */
  scorecard?: Scorecard;
  /** green absent where the view does not judge it (the eval's lines are not on the experiment's view). */
  confirmation?: Scorecard & { at: Iso; green?: boolean };
  /** Per deciding eval, per run (in order), the baseline's mean and the best candidate's. */
  lineage: { eval: string; points: { run: number; baseline: number; best: number; candidate: string }[] }[];
  runs: RunSummary[];
  /** The cases; absent where the view does not carry them (the experiment's cases are their own view). */
  cases?: QualityCase[];
  /**
   * Added: the gather's new matches not yet kept or skipped (the Cases page's
   * review); when it matched and its preview absent where the view names the
   * match by its session and position alone (then the slice's end is too).
   */
  matches: { id: string; session: { id: string; label: string }; slice: { from: number; to?: number }; at?: Iso; preview?: string; grade?: number }[];
}

/* Benchmarks. */

/** good ≥ the good band (green); acceptable ≥ the acceptable band (yellow); below (red). */
export type Band = 'good' | 'acceptable' | 'below';
export interface Bands {
  good: number;
  acceptable: number;
}

export interface BenchmarkCol {
  id: string;
  name: string;
  bands: Bands;
  /** Its case count; absent where the view (the heat map) does not carry it. */
  cases?: number;
}

export interface BenchmarksView {
  asOf: Iso;
  head: QualityHead;
  benchmarks: BenchmarkCol[];
  /** The revisions newest first, the serving one marked (with the ingresses that serve it). */
  revisions: { revision: string; release?: string; serving: string[] }[];
  /** A cell per benchmark × revision: none is not run. */
  cells: { benchmark: string; revision: string; state: 'not_run' | 'running' | 'done'; score?: number; band?: Band; run?: string }[];
}

export interface BenchmarkView {
  asOf: Iso;
  head: QualityHead;
  benchmark: BenchmarkCol & {
    /** Its note; absent where it has none. */
    note?: string;
    /** Runs on every new revision. */
    everyRevision: boolean;
    /** Who made it (last set it); absent where the view does not say. */
    by?: string;
    at: Iso;
  };
  /** The evals that fire on its cases, with their lines (absent where the view names the evals alone). */
  evals: { eval: string; threshold?: number; readableN?: number }[];
  /** The history by revision, newest first: the score, per eval {mean, n}, cost, the run that scored it; none: not run. The serving ingresses absent where the view does not mark them (the heat map does). */
  history: { revision: string; serving?: string[]; score?: number; band?: Band; perEval: { eval: string; cell: MeanN | null }[]; cost: number; run?: string }[];
  /** Its cases (a module's case rows: see CaseRow). */
  cases: CaseRow[];
  runs: RunSummary[];
}

/* Probes. */

export interface ProbeRow {
  id: string;
  /** Who probed; absent where the view does not say. */
  by?: string;
  at: Iso;
  status: 'running' | 'done' | 'failed';
  session: { id: string; label?: string };
  /** The step it forked at; where the view gives the ledger position instead, `position`. */
  step?: number;
  position?: number;
  revision: string;
  changes: OverlayChange[];
  /** What the change did, in a sentence (the author's reading, or the replay's reply); absent where the view's row does not carry the replay. */
  outcome?: string;
  /** Every eval that fired on the replay; absent as the outcome is. */
  grades?: ReplayGrade[];
  cost: number;
  /** What was kept from it: a case (into which owner), an experiment, nothing. */
  kept: { kind: 'case'; owner: QualityOwner; case: string } | { kind: 'experiment'; id: string; name: string } | null;
}

export interface ProbesView {
  asOf: Iso;
  head: QualityHead;
  /** Newest first. */
  probes: ProbeRow[];
  /** The owners a case may be kept into (Keep as case's one choice); absent where the view does not list them. */
  owners?: QualityOwner[];
}

/* The session's Quality (view/quality on the session). */

/** A match that was not graded, so its silence reads as policy: sampled out, clipped by a ceiling, or due on a trigger. */
export interface UngradedMatch {
  eval: string;
  slice: { from: number; to: number };
  monitor: string;
  reason: 'sampled_out' | 'clipped' | 'due';
  dueAt?: Iso;
}

/**
 * A case kept from the session: its id and owner, and what the view carries of
 * the rest (the module's session view gives the case's name, its slice and the
 * runs that replayed it, by id; the mock gives the whole case).
 */
export type SessionCase = Pick<QualityCase, 'id' | 'owner'> & Partial<Omit<QualityCase, 'id' | 'owner'>> & {
  /** The case's name; absent where the view gives its number instead. */
  name?: string;
  /** The runs that replayed it, oldest first, each with its number within its owner's runs; absent where the view gives the replays. */
  runs?: { id: string; number: number }[];
  /** The replays of it (run, owner, arm, the replay's mean); absent where the view gives the runs by id alone. */
  replays?: { run: string; number: number; owner: QualityOwner; arm: string; mean: number; at: Iso }[];
};

export interface SessionQualityView {
  asOf: Iso;
  /** Added: the session's head and labels, so the child page draws the session's full head (as view/ledger). */
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  /** Added: the step count, for the head's Stand (as view/ledger). */
  steps: { count: number };
  app: string;
  /** The grades on this session, newest first, each with its eval's line. */
  grades: (Grade & { threshold: number; reasoning?: string })[];
  ungraded: UngradedMatch[];
  /** The evals this session's app has (Grade now's one choice). */
  evals: string[];
  probes: ProbeRow[];
  /** The cases kept from it, each with the runs that replayed it. */
  cases: SessionCase[];
  /** The benchmarks and experiments holding its cases. */
  holders: QualityOwner[];
  /** On a replay session: the run it is a replay in (its number within its owner's runs, and the owner), the case it replays and the arm; the node's, from the session's marks. */
  replay?: SessionReplay;
}

/** What a replay session replays. */
export interface SessionReplay {
  run: string;
  runNumber: number;
  owner: { kind: 'probe' | 'experiment' | 'benchmark'; id: string };
  case: string;
  /** Its number within its owner's cases; none when the case is gone. */
  caseNumber?: number;
  arm: string;
  repeat?: string;
}

/** The routes a Quality page's verbs call (docs/2026-11-08-design-console-views.md §7: a monitor's on and off; the offline verbs). */
export const QUALITY_ROUTES = {
  monitorOn: 'quality.monitor.on',
  monitorOff: 'quality.monitor.off',
  experimentRun: 'quality.experiment.run',
  experimentConfirm: 'quality.experiment.confirm',
  experimentPromote: 'quality.experiment.promote',
  experimentAbandon: 'quality.experiment.abandon',
  candidateDrop: 'quality.candidate.drop',
  candidateRestore: 'quality.candidate.restore',
  experimentGather: 'quality.experiment.gather',
  matchKeep: 'quality.match.keep',
  matchSkip: 'quality.match.skip',
  benchmarkRun: 'quality.benchmark.run',
  probeKeep: 'quality.probe.keep',
  probeFormalize: 'quality.probe.formalize',
  gradeNow: 'quality.grade',
} as const;
