// The quality module's views as the node sends them (GET
// /v1/admin/apps/{app}/view/quality/…, docs/console-handoff.md "Quality,
// second design (wave 3)" and "(wave 2)"): snake_case, instants RFC 3339,
// money in micro-dollars, a mean always with its count. Each interface names
// the Go struct (module/quality) it is read from; where this file and the Go
// disagree, the Go wins. The second wave's shapes are infra/quality.ts's
// (held field for field to the module by quality_console_test.go) and are
// re-exported here under the names the mappers use; the third wave's (the
// hub, the evals, the monitors, the session) are new here.
import type { WireSessionHead } from './wire';
import type {
  QualityBenchmarkPage, QualityCaseRow, QualityCellPage, QualityEval, QualityExperimentCases, QualityExperimentReport, QualityExperimentRow,
  QualityHeatmap, QualityMeanN, QualityPage, QualityProbeRow, QualityRunView, QualityCandidateView, QualityGradeSource, QualitySlice,
} from '../../../infra/quality';

export type {
  QualityCaseRow as WireCaseRow, QualityEval as WireEval,
  QualityExperimentCases as WireExperimentCases, QualityExperimentRow as WireExperimentRow,
  QualityMeanN as WireMeanN, QualityProbeRow as WireProbeRow,
  QualityCandidateView as WireCandidateView, QualityGradeSource as WireGradeSource, QualitySlice as WireSlice,
};

/**
 * The environment's name, at the top of every quality module view's body
 * since the backend's fix pass (the module's `Deps.Env`, written onto the
 * body): the Quality pages name the environment from it.
 */
export interface WireEnvBody {
  env: string;
}

export type WireBenchmarkPage = QualityBenchmarkPage & WireEnvBody;
export type WireCellPage = QualityCellPage & WireEnvBody;
export type WireExperimentReport = QualityExperimentReport & WireEnvBody;
export type WireHeatmap = QualityHeatmap & WireEnvBody;
export type WireRunView = QualityRunView & WireEnvBody;

/** quality.Window: a view's span and the equal span before it. */
export interface WireWindow {
  name: '24h' | '72h' | '7d' | '14d' | '1m';
  since: string;
  until: string;
  prior_since: string;
}

/** quality.LiveRevision: a revision an active ingress targets now. */
export interface WireLiveRevision {
  revision: number;
  ingresses: string[];
}

/** quality.QualityEvent: one item of the hub's events, its sentence the module's. */
export interface WireQualityEvent {
  component: 'eval' | 'monitor' | 'experiment' | 'benchmark' | 'probe';
  id: string;
  kind: 'below_threshold' | 'clipped' | 'due_growing' | 'off_with_dependents' | 'run_done' | 'holdout_done' | 'run_failed' | 'benchmark_red' | 'probe_done' | string;
  text: string;
  at: string;
}

/** quality.Hub (view/quality). */
export interface WireHub extends WireEnvBody {
  window: WireWindow;
  events: WireQualityEvent[];
  counts: {
    evals: { count: number; failing: number };
    monitors: { on: number; graded_week: number; clipped_week: number };
    experiments: { open: number; awaiting_run: number; ready: number };
    benchmarks: { revision: number; good: number; acceptable: number; poor: number; running: number; not_run: number };
    probes: { recent: number };
  };
  spend: { component: 'monitors' | 'experiment_runs' | 'holdout_runs' | 'benchmark_runs' | 'probes' | 'on_demand'; micros: number; prior_micros: number }[];
}

/** quality.EvalCell: one eval on one live revision. */
export interface WireEvalCell {
  revision: number;
  grade: QualityMeanN;
  cost_micros: number;
  tier: 'failing' | 'not_run' | 'passing';
}

/** quality.EvalRow: one row of the matrix. */
export interface WireEvalRow {
  eval: string;
  version: number;
  threshold: number;
  readable_n: number;
  monitors: string[];
  experiment_open: boolean;
  cells: WireEvalCell[];
}

/** quality.EvalsMatrix (view/quality/evals). */
export interface WireEvalsMatrix extends WireEnvBody {
  window: WireWindow;
  revisions: WireLiveRevision[];
  rows: WireEvalRow[];
  unmonitored: string[];
}

/** match.Condition: exactly one field set. */
export interface WireCondition {
  actor_ran?: { definition: string };
  tool_called?: { name: string };
  message_arrived?: { kind: string; root: string };
  cap_fired?: Record<string, never>;
  session_closed?: Record<string, never>;
  label_set?: { key: string; value?: string };
  and?: WireCondition[];
  or?: WireCondition[];
  not?: WireCondition;
}

/** match.Matcher. */
export interface WireMatcher {
  when: WireCondition;
  once?: boolean;
  window?: { extend?: 'subtree' | 'steps' | 'close' | ''; steps?: number };
  context?: { turns?: number; actor?: boolean };
}

/** check.Check: one deterministic assertion over a slot. */
export interface WireCheck {
  slot: string;
  name?: string;
  actor?: string;
  not?: boolean;
  kind?: string;
  from?: string;
  call?: string;
  args?: unknown;
  text?: string;
  to?: string;
  match?: string;
  once?: boolean;
  path?: string;
  equals?: unknown;
  hash?: string;
  counter?: string;
  max?: number;
}

/** quality.Trigger: domain.Duration is a Go duration string (`24h0m0s`). */
export interface WireTrigger {
  kind: 'on_match' | 'after' | 'quiet' | 'at_close';
  duration?: string;
}

/** quality.Sample. */
export interface WireSample {
  rate: number;
  ceiling?: number;
}

/** quality.Monitor. */
export interface WireMonitor {
  app: string;
  id: string;
  name?: string;
  note?: string;
  on: boolean;
  filter: { ingress?: string; revision?: number; partition?: string; labels?: Record<string, string> };
  sample: WireSample;
  evals: string[];
  trigger: WireTrigger;
  created_at: string;
  created_by?: string;
  updated_at: string;
}

/** quality.GradeRow: a grade as a page lists it. */
export interface WireGradeRow {
  session: string;
  revision?: number;
  ingress?: string;
  version: number;
  slice: QualitySlice;
  value: number | null;
  measures?: Record<string, number>;
  cost_micros: number;
  source: QualityGradeSource;
  matched_at: string;
  key: string;
}

/** quality.TrendPoint. */
export interface WireTrendPoint {
  revision: number;
  bucket: string;
  grade: QualityMeanN;
  cost_micros: number;
  measures?: Record<string, QualityMeanN>;
}

/** quality.VersionTick. */
export interface WireVersionTick {
  version: number;
  at: string;
  by?: string;
  changed: string[];
  in_window: boolean;
  matcher: WireMatcher;
  threshold: number;
}

/** quality.EvalPage (view/quality/evals/{eval}); the eval's matcher and checks typed as the module writes them. */
export interface WireEvalPage extends WireEnvBody {
  eval: Omit<QualityEval, 'matcher' | 'checks'> & { matcher: WireMatcher; checks?: WireCheck[] };
  window: WireWindow;
  /** domain.Duration: a Go duration string. */
  bucket: string;
  revisions: WireLiveRevision[];
  trend: WireTrendPoint[];
  versions: WireVersionTick[];
  week: { micros: number; prior_micros: number };
  monitors: { id: string; on: boolean; sample: WireSample; trigger: WireTrigger }[];
  experiments: { id: string; question: string; status: string; decides: boolean; gathers: boolean }[];
  benchmarks: string[];
  recent: QualityPage<WireGradeRow>;
}

/** quality.Counts + the grades' figures: quality.Tally. */
export interface WireTally {
  matched: number;
  clipped: number;
  sampled_out: number;
  due: number;
  graded: number;
  spend_micros: number;
}

/** quality.MonitorsView (view/quality/monitors). */
export interface WireMonitors extends WireEnvBody {
  items: { monitor: WireMonitor; week: WireTally; due_now: number }[];
  next?: string;
  unmonitored: string[];
}

/** quality.Match: one moment a monitor's eval found. */
export interface WireMatch {
  app: string;
  monitor: string;
  eval: string;
  version: number;
  session: string;
  revision?: number;
  ingress?: string;
  slice: QualitySlice;
  matched_at: string;
  trigger: WireTrigger;
  status: 'due' | 'graded' | 'sampled_out' | 'clipped' | 'failed' | 'dropped';
  due_at?: string;
  reason?: string;
  decided_at?: string;
  value?: number;
  cost_micros: number;
  error?: string;
  attempts?: number;
}

/** quality.MonitorPage (view/quality/monitors/{id}). */
export interface WireMonitorPage extends WireEnvBody {
  monitor: WireMonitor;
  days: (WireTally & { day: string })[];
  evals: { eval: string; grade: QualityMeanN; cost_micros: number }[];
  due: WireMatch[];
  recent: QualityPage<WireGradeRow>;
}

/** quality.SessionGrade: the grade with its eval's line (threshold, readable n). */
export interface WireSessionGrade {
  /** The grade's key (quality.Grade.Key): what view/activity's judged act names it by (`grade.id`, `refs.grade`). */
  id: string;
  eval: string;
  version: number;
  threshold: number;
  readable_n: number;
  slice: QualitySlice;
  value: number | null;
  measures?: Record<string, number>;
  reason?: string;
  error?: string;
  monitor?: string;
  source: QualityGradeSource;
  cost_micros: number;
  matched_at: string;
}

/** quality.SessionQuality (view/quality/sessions/{id}); grades oldest first. */
export interface WireSessionQuality {
  session: string;
  /** The app's evals by name (Grade now's choice). */
  evals: string[];
  grades: WireSessionGrade[];
  not_graded: WireMatch[];
  due: WireMatch[];
  probes: QualityProbeRow[];
  /** quality.SessionCase: `number` its place in its owner's cases; `runs` each with its place in its owner's runs, oldest first. */
  cases: { case: string; number: number; name: string; slice?: QualitySlice; experiment?: string; benchmark?: string; runs: { id: string; number: number }[] }[];
  /** quality.SessionReplay: on a replay session (the session's view/quality reads its marks), the run, its owner, the case and the arm it replays. */
  replay?: { run: string; run_number: number; owner: { kind: 'probe' | 'experiment' | 'benchmark'; id: string }; case: string; case_number?: number; arm: string; repeat?: string };
}

/** The listings that page (writePage): `{items, next?}`. */
export type WirePage<T> = QualityPage<T>;
export type WireExperimentRows = QualityPage<QualityExperimentRow> & WireEnvBody;
export type WireCandidates = QualityPage<QualityCandidateView>;
export type WireProbes = QualityPage<QualityProbeRow> & WireEnvBody;

/** usecase.SessionQualityView (GET /v1/apps/{app}/sessions/{id}/view/quality): the session's head beside the module's body. */
export interface WireSessionQualityView {
  as_of: string;
  head: WireSessionHead;
  labels: { key: string; value: string }[];
  steps: { count: number };
  quality: WireSessionQuality;
}

/** quality.MatrixGrade: a grade row with its checks counted, and whether its window could not close. */
export interface WireMatrixGrade extends WireGradeRow {
  checks: { passed: number; failed: string[] };
  partial?: boolean;
}

/** quality.CellGrades (view/quality/evals/{eval}/grades?revision=): one eval's monitors' grades on one live revision, newest first, paged. */
export interface WireCellGrades extends WireEnvBody {
  as_of: string;
  eval: string;
  version: number;
  revision: number;
  window: WireWindow;
  threshold: number;
  readable_n: number;
  cell: QualityMeanN;
  items: WireMatrixGrade[];
  next?: string;
}
