// view/diagnostics (docs/2026-11-08-design-console-views.md §5; the card, docs/2026-11-07-design-console-pages.md
// §3.8.8): what the runtime did under the session, the telemetry. Its own file
// beside views.ts (the conventions are §1's: cost in micro-dollars, instants as
// ISO strings, a list in its natural order: turns, lines and exchanges oldest
// first; trouble is a count beside them, never a sort).
//
// §5's row carries: the turns as traces (actor, epoch, duration, steps, spans,
// error) with the span waterfall on demand; the logs filtered to the session
// with level and actor; the exchanges (outbound HTTP, model) with status and
// latency; the outbound deliveries with attempts and dead letters. What the
// page needed beyond that is marked "an addition" below, each with its reason;
// docs/2026-11-08-design-console-views.md §5 has the line.
import type { Lane } from '../values/ActorName';
import type { ActorKind } from '../KindMark';
import type { TraceSpan } from './ledgerViews';
import type { Iso, SessionHeadFacts } from './views';

export interface SessionDiagnosticsView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  /** The session's head, labels and step count (an addition, as the ledger's): the child page's full head and the Stand. */
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  steps: { count: number };
  /** The actors (the tree's reading order), for the rows' names and the logs' actor filter. An addition. */
  actors: { name: string; lane: Lane; kind: ActorKind; instanced: boolean }[];
  /** The card's counts above the tabs: turns, how many failed, the p95 turn duration (ms); and each tab's size. An addition (the card's above-the-fold). */
  counts: { turns: number; errors: number; p95: number; logs: number; exchanges: number; warnings: number };
  /** One a turn, in the order they started: the trace (`session.id` joins them). */
  traces: DiagTurn[];
  /** The session's log lines (`GET …/logs`: slog through the OTEL bridge, stamped with the facets), oldest first. */
  logs: DiagLog[];
  /** The recorded model and outbound HTTP exchanges, oldest first. */
  exchanges: DiagExchange[];
  /** The outbound module's deliveries for the session, one a target. */
  deliveries: DiagDelivery[];
  /** Where an exporter sends the traces, for *Open in trace tool*; none: no exporter configured, no link. An addition (the card's one verb). */
  exporter?: { name: string; traceUrl: string };
}

/** A turn's trace: its row, and its spans on demand (the mock carries them; a node would page them by trace id). */
export interface DiagTurn {
  traceId: string;
  actor: string;
  epoch: number;
  started: Iso;
  /** ms, the turn's root span */
  duration: number;
  /** The session-wide steps it committed, in order. */
  steps: number[];
  /** micro-dollars, its steps' sum: a trace shows latency, but the row carries the money as the ledger counts it. An addition (the brief's row). */
  cost: number;
  status: 'ok' | 'error';
  /** The error's words when it failed (`turn_crashed`'s reason, or the span's). */
  error?: string;
  /** The node that ran it (`node.id`). */
  node: string;
  /** The spans, the root first, each with its attributes (the facets and the operation's own). */
  spans: DiagSpan[];
}

export interface DiagSpan extends TraceSpan {
  /** The span's attributes as stamped: the facets (`session.id`, `agent.id`, `turn.epoch`, `turn.step`, …) and the operation's (`llm.*`, `tool.name`). */
  attributes: Record<string, string | number | boolean>;
}

export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

export interface DiagLog {
  /** The line's cursor id. */
  id: string;
  at: Iso;
  level: LogLevel;
  /** The actor whose turn wrote it (`agent.id`); none: the session's (the node's). */
  actor?: string;
  msg: string;
  epoch?: number;
  /** The session-wide step it belongs to, for the link to the Ledger. */
  step?: number;
  /** Where it came from: `runtime`, `loop`, `bundle` (the behavior's own `console`). */
  source: 'runtime' | 'loop' | 'bundle' | 'module';
  traceId?: string;
  attrs: Record<string, string>;
}

/** A recorded exchange: a model call (`domain.Exchange`) or an outbound HTTP call (`domain.HTTPExchange`). */
export interface DiagExchange {
  /** The exchange's ref (`art_…`), as the step's cost record names it. */
  ref: string;
  kind: 'model' | 'http';
  at: Iso;
  actor: string;
  epoch: number;
  /** The session-wide step whose cost record names it. */
  step: number;
  /** A model call's: the model that answered, its provider, why it was called (`generate`). */
  model?: string;
  provider?: string;
  purpose?: string;
  /** An HTTP call's: the method, the host and path, the status code. */
  method?: string;
  url?: string;
  code?: number;
  /** ms */
  latency: number;
  tokens?: { input: number; output: number };
  /** micro-dollars */
  cost: number;
  status: 'ok' | 'error';
  error?: string;
  /** The request as sent and the response as received, credentials and redacted fields replaced by `[redacted]`. */
  request: unknown;
  response?: unknown;
  /** The paths the store redacted (a credential header, an encrypted payload): the drawer says what is hidden and why. */
  redacted: string[];
}

export interface DiagDelivery {
  /** The outbound target (`gateways[].outbound`'s name) and its host. */
  target: string;
  host: string;
  /** Entries pushed, those acknowledged, the attempts it took, those dead-lettered. */
  entries: number;
  delivered: number;
  attempts: number;
  deadLetters: number;
  lastAt?: Iso;
  /** The last failure's words, when one is retrying or dead. */
  lastError?: string;
}

/*
 * What the page reads: the shapes above as the node serves them
 * (GET /v1/apps/{app}/sessions/{id}/view/diagnostics, docs/console-handoff.md "Console
 * views, third pass" §1). The mock gives the whole shapes and is one of these;
 * the node's view lacks some parts (each named below), which the page leaves
 * out rather than drawing them empty or claiming them.
 */

/** How the node says a turn ended when not `ok`: the first six and `lost` are failures (`error` a span that ended in error, a park at max_retries); `shutdown` and `stopped` are not. */
export type TurnEnding = 'crash' | 'watchdog' | 'lease_lost' | 'stale' | 'error' | 'lost' | 'shutdown' | 'stopped';

/** The endings `counts.failed_turns` counts. */
export const FAILED_ENDINGS: readonly TurnEnding[] = ['crash', 'watchdog', 'lease_lost', 'stale', 'error', 'lost'];

/**
 * A turn's row; the node's carries the count of its spans, read on demand
 * (view/diagnostics/turns/{trace_id}), how it ended and its error's words. A
 * turn the ledger says ended without its final step and no span here shows
 * (`lost`, or another node's) has no trace id and no duration.
 */
export interface DiagTurnRead extends Omit<DiagTurn, 'spans' | 'node' | 'traceId' | 'duration'> {
  traceId?: string;
  duration?: number;
  /** How it ended, when not `ok` (the node's status word). */
  ending?: TurnEnding;
  spans?: DiagSpan[];
  /** How many spans its trace holds, where the spans are not in the row. */
  spanCount?: number;
  node?: string;
}

/** A log line; the node's names its source as it is stamped (`runtime`, `loop`, `script`), or none. */
export interface DiagLogRead extends Omit<DiagLog, 'source'> {
  source?: string;
}

/** An exchange; the node's lists a model call's model, tokens and cost, not its latency, status, request, response or redactions (one `exchange.get` each). */
export interface DiagExchangeRead extends Omit<DiagExchange, 'latency' | 'status' | 'request' | 'redacted'> {
  latency?: number;
  status?: DiagExchange['status'];
  request?: unknown;
  redacted?: string[];
}

/** A delivery; the node's names it by its ingress, its target as the URL pinned, and no count of entries pushed. */
export interface DiagDeliveryRead extends Omit<DiagDelivery, 'entries' | 'host'> {
  entries?: number;
  host?: string;
}

export interface SessionDiagnosticsRead extends Omit<SessionDiagnosticsView, 'traces' | 'logs' | 'exchanges' | 'deliveries'> {
  traces: DiagTurnRead[];
  logs: DiagLogRead[];
  exchanges: DiagExchangeRead[];
  deliveries: DiagDeliveryRead[];
}

/** A turn's spans, read on demand: the root first, each with its attributes. */
export interface TurnSpansView {
  traceId: string;
  spans: DiagSpan[];
}
