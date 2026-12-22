// The Quality views, both sources side by side, for useView.
//
// The API source: the quality module's views on the node (api/quality.ts:
// the hub, the evals' matrix, an eval, the monitors, a monitor, the
// experiments, the benchmarks' heat map, the probes, an eval's cell of the
// matrix, the experiment (its report and its cases view), a run, a run's
// cell, the benchmark). The session's quality is the session's own view
// (GET /v1/apps/{app}/sessions/{id}/view/quality).
import * as api from './api/quality';
import {
  benchmarkView, benchmarksView, cellView, evalGrades, evalView, evalsMatrix, experimentView, experimentsView, monitorView, monitorsView, probesView,
  qualityHub, runView, sessionQuality,
} from './mock/quality';
import type { Loaders } from './useView';
import type {
  BenchmarkView, BenchmarksView, CellView, EvalGradesView, EvalView, EvalsMatrixView, ExperimentView, ExperimentsView, MonitorView, MonitorsView, ProbesView,
  QualityHubView, QualityWindow, RunView, SessionQualityView,
} from './qualityViews';

export const qualityHubLoaders = (name: string): Loaders<QualityHubView> => ({
  mock: () => qualityHub(name),
  api: () => api.qualityHub(name),
});

export const evalsMatrixLoaders = (name: string, window: QualityWindow): Loaders<EvalsMatrixView> => ({
  mock: () => evalsMatrix(name, window),
  api: () => api.evalsMatrix(name, window),
});

export const evalGradesLoaders = (name: string, ev: string, revision: string, window: QualityWindow): Loaders<EvalGradesView> => ({
  mock: () => evalGrades(name, ev, revision, window),
  api: () => api.evalGrades(name, ev, revision, window),
});

export const evalLoaders = (name: string, ev: string): Loaders<EvalView> => ({
  mock: () => evalView(name, ev),
  api: () => api.evalView(name, ev),
});

export const monitorsLoaders = (name: string): Loaders<MonitorsView> => ({
  mock: () => monitorsView(name),
  api: () => api.monitorsView(name),
});

export const monitorLoaders = (name: string, id: string): Loaders<MonitorView> => ({
  mock: () => monitorView(name, id),
  api: () => api.monitorView(name, id),
});

export const experimentsLoaders = (name: string): Loaders<ExperimentsView> => ({
  mock: () => experimentsView(name),
  api: () => api.experimentsView(name),
});

export const experimentLoaders = (name: string, id: string): Loaders<ExperimentView> => ({
  mock: () => experimentView(name, id),
  api: () => api.experimentView(name, id),
});

export const runLoaders = (name: string, id: string): Loaders<RunView> => ({
  mock: () => runView(name, id),
  api: () => api.runView(name, id),
});

export const cellLoaders = (name: string, run: string, kase: string, arm: string): Loaders<CellView> => ({
  mock: () => cellView(name, run, kase, arm),
  api: () => api.cellView(name, run, kase, arm),
});

export const benchmarksLoaders = (name: string): Loaders<BenchmarksView> => ({
  mock: () => benchmarksView(name),
  api: () => api.benchmarksView(name),
});

export const benchmarkLoaders = (name: string, id: string): Loaders<BenchmarkView> => ({
  mock: () => benchmarkView(name, id),
  api: () => api.benchmarkView(name, id),
});

export const probesLoaders = (name: string): Loaders<ProbesView> => ({
  mock: () => probesView(name),
  api: () => api.probesView(name),
});

/** The session's Quality (docs/2026-11-08-design-console-views.md §5 `view/quality`, on the session). */
export const sessionQualityLoaders = (app: string, id: string): Loaders<SessionQualityView> => ({
  mock: () => sessionQuality(id),
  api: () => api.sessionQuality(app, id),
});
