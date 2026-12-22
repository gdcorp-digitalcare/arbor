// The quality module's wire shapes (docs/2026-11-08-design-eval-v2.md, docs/2026-10-04-design-resource.md §7),
// its routes under /v1/apps/{app}/m/quality: the types the console's quality pages read,
// mirroring module/quality's JSON tags field for field (quality_console_test.go checks it). The
// console reads the views at /v1/admin/apps/{app}/view/quality/… (docs/2026-11-08-design-console-views.md §4.1).
// Types only: the console's pages adopt them (docs/console-handoff.md, 2026-11-08); the
// evals pages on infra/evals.ts read the retired evals module's routes until then.
import type { Intercept, Meter, Overlay } from './types';

export const QUALITY_MODULE = 'quality';

export type QualityFeedKind = 'recorded' | 'given' | 'simulated';
export type QualityUntilKind = 'steps' | 'reply' | 'turn' | 'rest' | 'close' | 'none';
export type QualityOutcome = 'met' | 'given_up' | 'limit' | 'until' | 'error';
export type QualityRunStatus = 'planned' | 'running' | 'done' | 'failed' | 'cancelled';
export type QualityCandidateStatus = 'proposed' | 'run' | 'dropped' | 'promoted';
export type QualityExperimentStatus = 'proposed' | 'testing' | 'concluded';
export type QualityConclusionOutcome = 'promoted' | 'abandoned';
export type QualityRunOwnerKind = 'probe' | 'experiment' | 'benchmark';
export type QualityGradeSourceKind = 'on_demand' | 'run' | 'probe' | 'monitor';
export type QualityRunKind = 'experiment' | 'holdout' | 'benchmark';
export type QualityBand = 'good' | 'acceptable' | 'poor';
export type QualityCellState = 'not_run' | 'running' | 'done';
export type QualityVerdictStatus = 'pass' | 'fail' | 'na';

/** A paged list: its items and the cursor of the next page (none: the last). */
export interface QualityPage<T> { items: T[]; next?: string }

/** Where a case's replay starts: a prefix (an archive file by digest), the session and position it was cut from, a fresh start's partition. App and partition of a cut case are where that session's ledger first came from (the node sets them). */
export interface QualityOrigin {
  prefix?: string;
  session?: string;
  at?: number;
  app?: string;
  partition?: string;
}

/** What a replay is fed past its point: a given feed's items, a simulated feed's user (persona, goal, turns, participant). */
export interface QualityFeed {
  kind: string;
  items?: unknown[];
  persona?: string;
  goal?: string;
  turns?: number;
  participant?: string;
}

/** How far past its point a replay goes. */
export interface QualityUntil {
  kind: string;
  steps?: number;
}

/** A base: a revision or a label. */
export interface QualityBase {
  revision?: number;
  label?: string;
}

/** A run's policy. */
export interface QualityPolicy {
  parallel?: number;
  keep?: boolean;
  fail_fast?: boolean;
  backstop?: number;
  repeat?: number;
  cell_timeout?: number;
}

/** A replay's simulated user. */
export interface QualitySimulated {
  session?: string;
  turns: number;
  outcome?: string;
  reason?: string;
  cost_micros: number;
}

/** A slice of a session: the steps a matcher fired over. */
export interface QualitySlice {
  from: number;
  to: number;
  fork: number;
  actors?: string[];
  partial?: boolean;
}

/** Where a case came from: a probe, the case it was copied from, or a grade. */
export interface QualitySource {
  probe?: string;
  case?: string;
  grade?: QualityGradeRef;
  hit?: QualityHitRef;
}

/** A hit of finding matches a case was kept from: the eval, the session, the slice. */
export interface QualityHitRef {
  eval?: string;
  session: string;
  from: number;
  to?: number;
}

/** A grade by its parts. */
export interface QualityGradeRef {
  eval: string;
  version: number;
  session: string;
  from: number;
}

/** A case: one owner (an experiment or a benchmark), holdout and regression its marks; immutable but for them. */
export interface QualityCase {
  id: string;
  app: string;
  name: string;
  experiment?: string;
  benchmark?: string;
  holdout?: boolean;
  regression?: boolean;
  origin: QualityOrigin;
  slice?: QualitySlice;
  grades?: QualityGrade[];
  intercepts?: Intercept[];
  scenario?: string;
  seed?: number;
  feed: QualityFeed;
  until: QualityUntil;
  source?: QualitySource;
  created_at: string;
  created_by?: string;
  /** The original as a judge read it when the case was cut (at most 64 KiB). */
  transcript?: string;
}

/** A case's marks, as PUT …/cases/{case} writes them (each absent: kept). */
export interface QualityCaseMarks {
  holdout?: boolean;
  regression?: boolean;
}

/** A benchmark's bands: good at or above good, acceptable at or above acceptable. */
export interface QualityBands {
  good: number;
  acceptable: number;
}

/** A benchmark: the standing owner of cases, scored per revision. */
export interface QualityBenchmark {
  app: string;
  name: string;
  note?: string;
  every_revision?: boolean;
  bands: QualityBands;
  updated_at: string;
  updated_by?: string;
}

/** An experiment's default holdout: the share held out and its seed. */
export interface QualityHoldoutPolicy {
  share?: number;
  seed?: number;
}

/** One eval's weight (and floor) in an objective. */
export interface QualityObjectiveTerm {
  eval: string;
  weight: number;
  floor?: number;
}

/** What an experiment's runs rank their arms by. */
export interface QualityObjective {
  evals: QualityObjectiveTerm[];
  cost_weight?: number;
}

/** A candidate's promote: when, by whom, from latest or tested. */
export interface QualityPromotion {
  at: string;
  by?: string;
  from: string;
}

/** A candidate: cN, an overlay on the experiment's base; proposed → run → dropped | promoted. */
export interface QualityCandidate {
  name: string;
  overlay: Overlay;
  note?: string;
  status: QualityCandidateStatus;
  created_at: string;
  created_by?: string;
  runs?: string[];
  dropped_at?: string;
  promoted?: QualityPromotion;
  /** a promote begun and not yet recorded (the server's retry state) */
  promoting?: QualityPromotion;
}

/** An experiment's saved find-matches query and when it last ran. */
export interface QualityGather {
  eval: string;
  window?: number;
  revision?: number;
  ingress?: string;
  labels?: Record<string, string>;
  open?: boolean;
  limit?: number;
  last_run?: string;
}

/** A match the experiment skipped. */
export interface QualityMatchRef {
  session: string;
  from: number;
}

/** How an experiment ended. */
export interface QualityConclusion {
  outcome: string;
  candidate?: string;
  note?: string;
  at: string;
  by?: string;
}

/** An experiment: a question, a base, candidates, its cases (owned), the evals it decides by. */
export interface QualityExperiment {
  id: string;
  app: string;
  question: string;
  base: number;
  candidates: QualityCandidate[];
  gather?: QualityGather;
  holdout: QualityHoldoutPolicy;
  skipped?: QualityMatchRef[];
  evals?: string[];
  objective?: QualityObjective;
  status: QualityExperimentStatus;
  conclusion?: QualityConclusion;
  rev: number;
  created_at: string;
  created_by?: string;
  updated_at: string;
}

/** A conclusion's answer: the experiment, and for a promote the draft staged, the base diff and the warnings. */
export interface QualityConcluded {
  experiment: QualityExperiment;
  draft?: unknown;
  base_diff?: QualityBaseDiff[];
  warnings?: QualityWarning[];
}

/** A key in which the tested base and the draft's base differ. */
export interface QualityBaseDiff {
  key: string;
  tested: unknown;
  latest: unknown;
}

/** A promote's warning. */
export interface QualityWarning {
  code: string;
  reason: string;
  details: Record<string, unknown>[];
}

/** What owns a run: a probe, an experiment or a benchmark, with its id. */
export interface QualityRunOwner {
  kind: string;
  id: string;
}

/** One arm of a run: a revision, with a candidate's overlay or a probe's change. */
export interface QualityArm {
  name: string;
  revision: number;
  candidate?: string;
  overlay?: Overlay;
}

/** A probe's point, inline on its run. */
export interface QualityProbePoint {
  case: QualityCase;
}

/** A run: one row for every owner; a replay per case × arm. */
export interface QualityRun {
  id: string;
  app: string;
  label?: string;
  owner: QualityRunOwner;
  holdout?: boolean;
  cases: string[];
  arms: QualityArm[];
  policy: QualityPolicy;
  space?: string[];
  objective?: QualityObjective;
  evals?: Record<string, number>;
  resolutions?: Record<string, unknown>;
  status: QualityRunStatus;
  summary?: unknown;
  error?: string;
  created_at: string;
  created_by?: string;
  started_at?: string;
  done_at?: string;
  started_by?: string;
  node?: string;
  probe?: QualityProbePoint;
}

/** One repeat of a repeated cell. */
export interface QualityRepeat {
  index: number;
  seed: number;
  session?: string;
  point?: number;
  grades?: QualityGrade[];
  simulated?: QualitySimulated;
  meter?: Meter;
  until?: string;
  end_reason?: string;
  failed?: boolean;
  /** How far its replay advanced the fork's clock (ms) as the origin's time passed between inputs. */
  advanced_ms?: number;
  /** How many of the fork's messages (timers) that advance made due. */
  timers?: number;
}

/** The least and the most one replay cost. */
export interface QualityCostSpread {
  min: number;
  max: number;
}

/** One cell of a run: (run, case, arm), its grades, its compare, its meter. */
export interface QualityReplay {
  run: string;
  case: string;
  arm: string;
  session?: string;
  point?: number;
  grades?: QualityGrade[];
  compare?: unknown;
  meter?: Meter;
  until?: string;
  end_reason?: string;
  at: string;
  state?: string;
  fed?: number;
  failed?: boolean;
  simulated?: QualitySimulated;
  repeat?: number;
  repeats?: QualityRepeat[];
  cost_spread?: QualityCostSpread;
  /** The replay as a judge read it when graded (at most 64 KiB); outlives its session. */
  transcript?: string;
  /** How far its replay advanced the fork's clock (ms; the first repeat's) as the origin's time passed between inputs. */
  advanced_ms?: number;
  /** How many of the fork's messages (timers) that advance made due. */
  timers?: number;
}

/** A replay compared with the baseline arm's. */
export interface QualityComparison {
  baseline: string;
  rows: number;
  differ: number;
  first_difference: number;
  slots?: Record<string, number>;
}

/** A check's verdict. */
export interface QualityVerdict {
  name: string;
  slot: string;
  status: QualityVerdictStatus;
  step: number;
  pos?: number;
  reason: string;
  expected?: string;
  seen?: string;
}

/** The judge's part of a grade. */
export interface QualityJudgeGrade {
  agent: string;
  app: string;
  session?: string;
  scores?: Record<string, number>;
  reason?: string;
  cost_micros: number;
  error?: string;
  skipped?: boolean;
}

/** Which component took a grade: on_demand, a run (its kind) or a probe. */
export interface QualityGradeSource {
  kind: string;
  run?: string;
  run_kind?: string;
  probe?: string;
  monitor?: string;
}

/** A grade: an eval's word on a slice of a session. */
export interface QualityGrade {
  app: string;
  eval: string;
  version: number;
  session: string;
  slice: QualitySlice;
  checks?: QualityVerdict[];
  judge?: QualityJudgeGrade;
  value: number | null;
  measures?: Record<string, number>;
  cost_micros: number;
  error?: string;
  ingress?: string;
  revision?: number;
  arm?: string;
  run?: string;
  partition?: string;
  source: QualityGradeSource;
  matched_at: string;
  at: string;
}

/** A measure's mean and count. */
export interface QualityMeasure {
  count: number;
  mean: number;
}

/** GET /grades?by=revision|arm|source: one group's mean, count and cost. */
export interface QualityGradeAggregate {
  revision?: number;
  arm?: string;
  source?: string;
  bucket?: string;
  count: number;
  mean: number;
  ungraded?: number;
  cost_micros: number;
  measures?: Record<string, QualityMeasure>;
}

/** Fired on n of the of cases whose original the eval matched. */
export interface QualityFired {
  n: number;
  of: number;
}

/** One eval × arm in a run's summary: mean, count, unfired (didn't fire). */
export interface QualityEvalSummary {
  eval: string;
  version?: number;
  count: number;
  mean: number;
  ungraded?: number;
  cost_micros: number;
  measures?: Record<string, QualityMeasure>;
  fired?: QualityFired;
  unfired: number;
}

/** One arm's totals: its score (the mean of every grade), its cost, per eval its aggregate. */
export interface QualityArmSummary {
  arm: string;
  candidate?: string;
  revision: number;
  baseline?: boolean;
  cells: number;
  done: number;
  failed: number;
  cost_micros: number;
  cost_spread?: QualityCostSpread;
  judge_micros?: number;
  user_micros?: number;
  steps: number;
  score?: number;
  graded?: number;
  evals: QualityEvalSummary[];
  objective?: number;
  rank?: number;
  below_floor?: boolean;
}

/** A grade as a cell's summary lists it. */
export interface QualityGradeBrief {
  eval: string;
  value: number | null;
  from: number;
  error?: string;
}

/** One cell in a run's summary. */
export interface QualityReplaySummary {
  case: string;
  arm: string;
  grades: QualityGradeBrief[];
  compare?: QualityComparison;
  until?: string;
  end_reason?: string;
  failed?: boolean;
}

/** A run's summary. */
export interface QualitySummary {
  cells: number;
  done: number;
  arms: QualityArmSummary[];
  replays: QualityReplaySummary[];
  ranked?: string[];
  evals?: Record<string, number>;
  resolutions?: Record<string, unknown>;
}

/** One deciding eval × arm in the report: mean, count, delta, measures, unfired. */
export interface QualityGridCell {
  eval: string;
  arm: string;
  grade: QualityMeanN;
  delta?: number;
  measures?: Record<string, QualityMeasure>;
  fired?: QualityFired;
  unfired: number;
}

/** One arm's cost and rank in a run. */
export interface QualityArmCost {
  arm: string;
  candidate?: string;
  cost_micros: number;
  objective?: number;
  rank?: number;
}

/** One run's grid. */
export interface QualityReportRun {
  run: string;
  at?: string;
  evals?: Record<string, number>;
  grid: QualityGridCell[];
  arms: QualityArmCost[];
}

/** A run and the eval versions it was graded by. */
export interface QualityRunRulers {
  run: string;
  holdout?: boolean;
  status: QualityRunStatus;
  created_at: string;
  created_by?: string;
  cost_micros: number;
  evals?: Record<string, number>;
  differs?: boolean;
}

/** Per deciding eval and tuning run, the best candidate's mean. */
export interface QualityLineagePoint {
  eval: string;
  run: string;
  candidate: string;
  best: QualityMeanN;
  base?: QualityMeanN;
}

/** A candidate with the runs that included it and its best delta. */
export interface QualityCandidateView {
  name: string;
  overlay: Overlay;
  note?: string;
  status: QualityCandidateStatus;
  created_at: string;
  created_by?: string;
  runs?: string[];
  dropped_at?: string;
  promoted?: QualityPromotion;
  /** a promote begun and not yet recorded (the server's retry state) */
  promoting?: QualityPromotion;
  keys: string[];
  best_delta?: number;
}

/** GET /experiments/{id}/report: the experiment read whole. */
export interface QualityExperimentReport {
  experiment: QualityExperiment;
  latest?: QualityReportRun;
  holdout: QualityReportRun[];
  runs: QualityRunRulers[];
  rulers_differ?: boolean;
  lineage: QualityLineagePoint[];
  candidates: QualityCandidateView[];
  new_matches: number;
}

/** An experiment row's current candidate: its name, status and keys. */
export interface QualityCurrentView {
  name: string;
  status: QualityCandidateStatus;
  keys: string[];
}

/** An experiment row's latest verdict. */
export interface QualityRowVerdict {
  run: string;
  candidate: string;
  better: number;
  of: number;
  mean_delta: number;
}

/** GET /experiments: one row of the listing. */
export interface QualityExperimentRow {
  id: string;
  question: string;
  base: number;
  status: QualityExperimentStatus;
  conclusion?: QualityConclusion;
  created_at: string;
  current?: QualityCurrentView;
  dropped: number;
  cases: number;
  latest?: QualityRowVerdict;
  confirmed?: boolean;
  cost_micros: number;
}

/** One eval on one revision in a benchmark's history. */
export interface QualityBenchmarkReading {
  eval: string;
  grade: QualityMeanN;
  cost_micros: number;
}

/** GET /benchmarks/{name}/history: one revision's point. */
export interface QualityBenchmarkPoint {
  run: string;
  revision: number;
  at: string;
  status: QualityRunStatus;
  score: QualityMeanN | null;
  band?: string;
  evals: QualityBenchmarkReading[];
  cost_micros: number;
}

/** A benchmark on one revision: state, score, band. */
export interface QualityHeatCell {
  revision: number;
  state: string;
  run?: string;
  score?: QualityMeanN;
  band?: string;
}

/** One benchmark's row of the heat map. */
export interface QualityHeatRow {
  benchmark: string;
  note?: string;
  every_revision?: boolean;
  bands: QualityBands;
  cells: QualityHeatCell[];
}

/** GET /benchmarks/heatmap?revisions=N: benchmarks × the last revisions. */
export interface QualityHeatmap {
  revisions: QualityHeatRevision[];
  serving: number;
  rows: QualityHeatRow[];
  newest: QualityHeatProfile;
}

/** An eval's judge. */
export interface QualityEvalJudge {
  agent: string;
  rubric?: string;
  score?: string;
}

/** A version of an eval: a matcher, checks, a judge. */
export interface QualityEval {
  app: string;
  name: string;
  version: number;
  note?: string;
  matcher: Record<string, unknown>;
  checks?: unknown[];
  judge?: QualityEvalJudge;
  rule: string;
  threshold: number;
  readable_n: number;
  created_at: string;
  created_by?: string;
}

/** A probe on the wire: its run, its replay and the base's. */
export interface QualityProbeAnswer {
  probe: QualityRun;
  replay?: QualityReplay;
  base?: QualityReplay;
}

/** A formalize's answer. */
export interface QualityFormalized {
  experiment: QualityExperiment;
  case: QualityCase;
}

/** A mean with its count: a view never gives a mean alone. */
export interface QualityMeanN {
  mean: number;
  n: number;
}

/** One column of the heat map, the serving revision marked. */
export interface QualityHeatRevision {
  revision: number;
  serving?: boolean;
}

/** A revision's benchmark cells counted by band and state. */
export interface QualityHeatProfile {
  revision: number;
  good: number;
  acceptable: number;
  poor: number;
  running: number;
  not_run: number;
}

/** GET view/experiments/{id}/cases: the cases (paged), the gather's new matches, its last run. */
export interface QualityExperimentCases {
  items: QualityCaseRow[];
  next?: string;
  matches: QualityMatchRef[];
  gather_last_run?: string;
}

/** A case as a cases page lists it. */
export interface QualityCaseRow {
  id: string;
  name: string;
  created_at: string;
  created_by?: string;
  session?: string;
  at?: number;
  prefix?: string;
  slice?: QualitySlice;
  source?: QualitySource;
  holdout?: boolean;
  regression?: boolean;
  feed: string;
  number: number;
  grades: QualityCaseGrade[];
}

/** One of a case's original grades on its row: passed is its value against the eval's threshold now. */
export interface QualityCaseGrade {
  eval: string;
  version: number;
  value: number | null;
  passed?: boolean;
}

/** GET view/benchmarks/{name}: the benchmark, its cases, its history, its runs. */
export interface QualityBenchmarkPage {
  benchmark: QualityBenchmark;
  cases: QualityCaseRow[];
  tally: QualityCaseTally;
  history: QualityBenchmarkPoint[];
  runs: QualityRunHead[];
}

/** A benchmark's cases counted by their marks. */
export interface QualityCaseTally {
  tuning: number;
  holdout: number;
  regression: number;
}

/** A run as a list shows it. */
export interface QualityRunHead {
  id: string;
  owner: QualityRunOwner;
  label?: string;
  holdout?: boolean;
  arms: string[];
  status: QualityRunStatus;
  created_at: string;
  created_by?: string;
  cells: number;
  done: number;
  cost_micros: number;
}

/** GET view/runs/{run}: the head, the grid of cases × arms, the footer. */
export interface QualityRunView {
  head: QualityRunViewHead;
  cases: string[];
  arms: QualityArm[];
  cells: QualityRunCell[];
  footer: QualityRunFooter;
}

/** A run's head. */
export interface QualityRunViewHead {
  id: string;
  owner: QualityRunOwner;
  label?: string;
  holdout?: boolean;
  status: QualityRunStatus;
  created_at: string;
  created_by?: string;
  started_at?: string;
  started_by?: string;
  done_at?: string;
  progress: QualityRunProgress;
  evals?: Record<string, number>;
  cost_micros: number;
  error?: string;
}

/** A run's cells counted. */
export interface QualityRunProgress {
  cells: number;
  done: number;
  failed: number;
}

/** One case × arm: its grades and what did not fire. */
export interface QualityRunCell {
  case: string;
  arm: string;
  state: string;
  failed?: boolean;
  grades: QualityGradeBrief[];
  unfired: string[];
  until?: string;
  end_reason?: string;
  cost_micros: number;
}

/** The run's word by owner. */
export interface QualityRunFooter {
  owner: string;
  arms: QualityFooterArm[];
  ranked?: string[];
  bands?: QualityBands;
}

/** One arm in the footer: score, band, cost, rank. */
export interface QualityFooterArm {
  arm: string;
  candidate?: string;
  revision: number;
  baseline?: boolean;
  score?: QualityMeanN;
  band?: string;
  cost_micros: number;
  objective?: number;
  rank?: number;
  below_floor?: boolean;
}

/** GET view/runs/{run}/{case}/{arm}: the cell. */
export interface QualityCellPage {
  head: QualityRunViewHead;
  case: QualityCaseRow;
  arm: QualityArm;
  baseline: string;
  replay: QualityReplay;
  transcripts: QualityTranscripts;
  first_divergence?: number;
  compare?: QualityComparison;
  grades: QualityCellGrade[];
  diff: QualityStepDiff[];
}

/** A cell's three readings (null: the session is gone). */
export interface QualityTranscripts {
  arm: QualityTranscript | null;
  baseline: QualityTranscript | null;
  original: QualityTranscript | null;
}

/** A session's steps past a point; text is what the row kept, all there is once gone. */
export interface QualityTranscript {
  session: string;
  point: number;
  steps: QualityStepView[];
  text?: string;
  gone?: boolean;
}

/** One committed step: its four slots as lines. */
export interface QualityStepView {
  actor: string;
  step: number;
  pos: number;
  consumed: string[];
  recorded: string[];
  sent: string[];
  state?: string;
  summary?: string;
  intercepted?: string[];
  cost_micros: number;
}

/** A grade as the cell shows it. */
export interface QualityCellGrade {
  eval: string;
  version: number;
  value: number | null;
  from: number;
  to: number;
  measures?: Record<string, number>;
  checks: QualityCheckRow[];
  judge?: QualityJudgeGrade;
  error?: string;
  cost_micros: number;
}

/** One check's verdict: expected, seen. */
export interface QualityCheckRow {
  name: string;
  reason: string;
  expected: string;
  slot: string;
  status: QualityVerdictStatus;
  seen?: string;
  step?: number;
  pos?: number;
}

/** One row of the step-by-step diff. */
export interface QualityStepDiff {
  index: number;
  arm: QualityStepView | null;
  baseline: QualityStepView | null;
  differ: string[];
}

/** GET view/probes: one probe. */
export interface QualityProbeRow {
  id: string;
  created_at: string;
  created_by?: string;
  session: string;
  at: number;
  revision: number;
  keys: string[];
  overlay?: Overlay;
  base?: boolean;
  status: QualityRunStatus;
  cost_micros: number;
  kept: QualityKeptCase[];
}

/** A case kept from a probe, with its owner. */
export interface QualityKeptCase {
  case: string;
  experiment?: string;
  benchmark?: string;
}
