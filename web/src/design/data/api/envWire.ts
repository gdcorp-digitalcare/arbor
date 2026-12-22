// The wire shapes of the environment's views, the spend views and the
// settings views, as the node serves them (usecase/app_spend.go,
// usecase/spend_views.go, usecase/env_apps.go, usecase/env_nodes.go,
// usecase/env_settings.go, usecase/app_settings_view.go): snake_case, money
// in micro-dollars, instants RFC 3339. Kept beside wire.ts, not in it, so the
// passes that wire these pages own their shapes.
import type { WireAttentionItem, WireEnvHome, WireNeedIn } from './wire';

/* Spend (usecase/spend_views.go, usecase/app_spend.go). */

export type WireSpendWindow = '24h' | '72h' | '7d' | '14d' | '1m';

export interface WireSpendStrip {
  window: WireSpendWindow;
  spent_micros: number;
  prior_micros: number;
}

export interface WireSpendRate {
  per_hour_micros: number;
  month_to_date_micros: number;
  month_projected_micros: number;
  last_month_micros: number;
}

export interface WireSpendSeries {
  key: string;
  label: string;
  buckets: number[];
  prior: number[];
}

export interface WireSpendChart {
  start: string;
  bucket_ms: number;
  series: WireSpendSeries[];
}

/** views/spend. */
export interface WireEnvSpend {
  env?: string;
  as_of: string;
  window: WireSpendWindow;
  strip: WireSpendStrip[];
  rate: WireSpendRate;
  unpriced: number;
  chart: WireSpendChart;
  apps: { name: string; spent_micros: number; prior_micros: number }[];
  /** `provider` the fleet's provider record the model config named (absent for a config that says everything itself, and on calls recorded before the record was kept); `api` the API that served it. */
  models: { provider?: string; api?: string; model: string; spent_micros: number; prior_micros: number }[];
  truncated?: boolean;
}

export interface WireSpendValue {
  value: number;
  prior: number;
}

/** A domain.Threshold. */
export interface WireThreshold {
  at: number;
  action: 'notify' | 'tell' | 'refuse' | 'stop';
}

/** A domain.Cap. */
export interface WireCap {
  counter: string;
  scope: 'actor' | 'subtree' | 'session';
  thresholds: WireThreshold[];
}

/** An app's view/spend. */
export interface WireAppSpend {
  as_of: string;
  head: { env?: string; name: string };
  window: WireSpendWindow;
  cut: 'actor' | 'model' | 'revision' | 'ingress' | 'partition' | 'quality';
  strip: WireSpendStrip[];
  rate: WireSpendRate;
  unit: { median_micros: WireSpendValue; p95_micros: WireSpendValue; per_turn_micros: WireSpendValue; sessions: WireSpendValue; turns: WireSpendValue };
  /** The quality module's spend, beside the total (its own sessions), never in it; a share is beside / (total + beside). The `cut=quality` rows are beside as well. */
  quality: { beside_micros: number; beside_prior_micros: number; components: { name: string; spent_micros: number; prior_micros: number }[] };
  /** The cap lines the window's sessions reached (domain.CapLine's kind: money, steps, counter, actor, subtree). */
  cap_hits: { lines: { kind: string; counter: string; actor?: string; limit: number; sessions: number }[]; sessions: number };
  /** What latest pins: domain.BudgetConfig, domain.StepsConfig, the session's caps and each actor definition's. */
  limits: {
    revision?: number;
    budget?: { session_micros?: number; soft_pct?: number; wrap_pct?: number; overage_pct?: number; on_exhausted?: string };
    steps?: { cap?: number; grace?: number };
    caps: WireCap[];
    actors: Record<string, WireCap[]>;
  };
  split: { model_micros: number; tool_micros: number };
  unpriced: number;
  chart: WireSpendChart;
  rows: { key: string; label: string; spent_micros: number; prior_micros: number; tokens_in: number; tokens_out: number; calls: number }[];
  tools: { name: string; calls: number; spent_micros: number }[];
  top: { id: string; external_id?: string; labels?: { key: string; value: string }[]; revision: number; actors: number; steps: number; spent_micros: number; capped: boolean; live: boolean; per_step_micros: number[] }[];
  truncated?: boolean;
}

/* views/home (usecase/env_views.go). */

/** views/home as served: wire.ts's shape, its head with the environment's name (the node's `--env-name`, when it has one). */
export type WireEnvHomeServed = Omit<WireEnvHome, 'head'> & { head: WireEnvHome['head'] & { name?: string } };

/* views/apps (usecase/env_apps.go). */

/** The head of views/apps, views/nodes and views/settings: the environment's name when the node has one. */
export interface WireEnvListHead {
  name?: string;
  version: string;
  health: 'healthy' | 'degraded';
}

export interface WireEnvAppsRow {
  name: string;
  state: 'serving' | 'paused' | 'unpublished';
  /** The app's short summary (usecase.AppSummaryOf): the bundle's declared one, else its About's first sentence, plain text. */
  summary?: string;
  live?: { ingress: string; revision: number; release: string; published_at: string; published_by?: string };
  /** The last ingress move; a move to a label names no revision. */
  last_deploy?: { ingress: string; revision?: number; at: string; by?: string };
  ingresses: { name: string; kind: string; public: boolean; revision?: number }[];
  roots: { name: string; kind: string; instanced: boolean }[];
  sessions: { live: number; opened_today: number };
  steps_per_second: number;
  spent_today_micros: number;
  turns_today: { turns: number; failed: number };
  /** held, failed, parked, webhook and schedule count items; `sessions` the sessions with at least one need. */
  needs_me: { held: number; failed: number; parked: number; webhook: number; schedule: number; sessions: number };
  /** With `?app=`: the items behind the tally. */
  items?: { sessions: WireNeedIn[]; outside: WireAttentionItem[] };
}

export interface WireEnvApps {
  as_of: string;
  head: WireEnvListHead;
  apps: WireEnvAppsRow[];
}

/* views/nodes (usecase/env_nodes.go). */

/** A domain.NodeStore: a store as one node reaches it. */
export interface WireNodeStore {
  kind: 'coordination' | 'ephemeral' | 'artifact';
  backend: string;
  reachable: boolean;
  since: string;
  errors?: number;
  checked_at?: string;
  last_error?: string;
}

export interface WireEnvNodesRow {
  id: string;
  /** up | stale */
  state: 'up' | 'stale';
  version: { version: string; commit?: string; built_at?: string; provider?: string };
  hostname: string;
  started_at: string;
  seen: string;
  residents: { turn: number; idle: number; held: number };
  claims: number;
  sessions: number;
  placements: string[];
  /** cpu: a share of one core over the reflection's five-minute window. */
  /** `rss_bytes` where the platform reads the resident set now (Linux; never a Mac node); `max_rss_bytes` its peak (getrusage, every Unix). */
  process: { cpu: number; rss_bytes?: number; max_rss_bytes?: number; heap_bytes: number; goroutines: number };
  storage: { kind: 'database' | 'blobs'; backend: string; bytes?: number }[];
  stores: WireNodeStore[];
  warnings: { code: string; reason: string; since?: string }[];
  circuits: { key: string; state: string; since: string }[];
  steps_per_second: number;
  leases_lost_1h: number;
  /** The stream backlog the node's last sweep read; absent until a sweep found rows, and again once one finds none. */
  backlog?: WireNodeBacklog;
  /** The follows its edge has open, by kind; absent on a node whose edge keeps no account. */
  followers?: { outbox: number; ledger: number; tail: number };
  /** The sessions' assembled views the node keeps (`books`); absent on a node that keeps none. */
  books?: WireNodeBooks;
}

/** `held` sessions' views kept, their estimated `bytes`, the `budget` in bytes; `evictions` and `oversized` count since the node started. */
export interface WireNodeBooks {
  held: number; bytes: number; evictions: number; oversized: number; budget: number;
  /** Folds that could not continue and folded a session's rows again from the first; absent on a build before it. */
  restarts?: number;
  /** The fold walked again from a session's first row, by cause; absent on a build before it. */
  rebuilds?: { late: number; inconsistent: number };
  /** Reads served by the slow path, by cause; absent on a build before it. */
  reference?: WireBooksReference;
}
export interface WireBooksReference { open_write: number; older_head: number; broken: number; filtered: number; grades: number; oversized: number }

export interface WireEnvNodes {
  as_of: string;
  head: WireEnvListHead;
  nodes: WireEnvNodesRow[];
  /** Once each, from the freshest node. */
  stores: { kind: 'coordination' | 'ephemeral' | 'artifact'; backend: string; reachable: boolean; since: string; bytes?: number }[];
  placements: { name: string; sessions: number; apps: string[]; nodes: string[] }[];
  /** Merged, newest first. */
  events: { id: string; at: string; node: string; kind: string; fields: Record<string, string> }[];
}

/** domain.NodeBacklog (the shape GET /v1/admin/nodes serves too): the stream backlog a node's last sweep read. */
export interface WireNodeBacklog {
  swept_at: string;
  older_than?: string;
  rows: number;
  capped?: boolean;
  oldest_at: string;
  sessions: { session_id: string; rows: number; oldest_at: string }[];
  sessions_left_out: number;
}

/* views/settings (usecase/env_settings.go). */

/** A domain.ModelPrice: dollars per million tokens, each part optional. */
export interface WireModelPrice {
  input?: number;
  output?: number;
  cache_read?: number;
  cache_write?: number;
}

/** An admin put: `what` is provider:<name>, price_sheet or tunable:<key>. */
export interface WireSettingsPut {
  at: string;
  by?: string;
  what: string;
}

/** A model circuit not closed on the fresh nodes. */
export interface WireEnvCircuit {
  key: string;
  model: string;
  state: string;
  since: string;
  nodes: string[];
}

/** usecase.EnvProvider: catalog.Provider redacted, its models with their sheet prices, and its circuits. */
export interface WireEnvProvider {
  name: string;
  api: string;
  base_url?: string;
  /** The key as its reference, or redacted. */
  api_key?: string;
  /** Header names to their values, redacted. */
  headers?: Record<string, string>;
  note?: string;
  models: { id: string; offered: boolean; price?: WireModelPrice; note?: string; reasoning?: string; sheet_price?: WireModelPrice }[];
  /** "" when it listed (or none ran), unavailable when the endpoint cannot list. */
  listing?: string;
  listed_at?: string;
  updated_at?: string;
  updated_by?: string;
  circuits: WireEnvCircuit[];
}

export interface WireEnvIdentity {
  subject: string;
  name?: string;
  audience: string;
  attributes?: Record<string, string>;
  created_by?: string;
  created_at: string;
  invited_at: string;
  redeemed_at?: string;
  revoked_at?: string;
}

export interface WireEnvTunable {
  key: string;
  type: 'duration' | 'int' | 'bool' | 'string' | 'enum';
  default: string;
  description: string;
  enum?: string[];
  live: boolean;
  /** The set value; "" when unset. */
  value: string;
  set: boolean;
  updated_at?: string;
  by?: string;
  /** Each fresh node's value now. */
  nodes: Record<string, string>;
  drift: boolean;
}

export interface WireEnvSettings {
  as_of: string;
  head: WireEnvListHead;
  /** `public_url` the node's public origin (--public-url); absent when unset. */
  source: { files: string[]; booted_at?: string; changed?: WireSettingsPut; public_url?: string };
  providers: WireEnvProvider[];
  circuits: WireEnvCircuit[];
  prices: { version: string; put?: WireSettingsPut; built_in: boolean; rows: { provider: string; model: string; price?: WireModelPrice; from: 'sheet' | 'built-in' | 'provider' | 'unpriced' }[] };
  access: {
    operator_audiences: string[];
    audiences: { audience: string; scopes: string[]; operator: boolean; from: 'default' | 'flag' | 'reserved' }[];
    issuer: { built_in: boolean; chain: string[]; tiers: string[] };
    identities: WireEnvIdentity[];
    invites: WireEnvIdentity[];
  };
  tunables: { writable: boolean; rows: WireEnvTunable[] };
  reference: { modules: { name: string; kind: string }[]; features: string[]; http_allow: string[]; schema_keys: number };
}

/* An app's view/settings (usecase/app_settings_view.go). */

/** A catalog.CapabilityReading: a module the release declares, or one the settings name, against the policy. */
export interface WireCapabilityReading {
  name: string;
  /** Present when the release declares it. */
  kind?: 'resource' | 'host';
  declared: boolean;
  /** The policy's: granted (a capability key grants it), unset (no key), refused (the key refuses it). */
  state: 'granted' | 'unset' | 'refused';
  /** domain.CapabilityPolicy as JSON: true, false, {hosts}, {scopes, apps}; null when unset. */
  policy: boolean | { hosts?: string[]; scopes?: string[]; apps?: string[] } | null;
  /** A declared module's check: ok, absent (this node has none), refused. */
  check?: 'ok' | 'absent' | 'refused';
  detail?: string;
}

/** The schedules module's ScheduleFiring. */
export interface WireScheduleFiring {
  tick: string;
  at: string;
  /** domain's fired, skipped, failed. */
  outcome: 'fired' | 'skipped' | 'failed';
  session_id?: string;
  opened?: boolean;
  error?: string;
}

/** usecase.ScheduleView. */
export interface WireSchedule {
  name: string;
  description?: string;
  /** A five-field cron line or `every <duration>`; absent: not armed. */
  spec?: string;
  partition?: string;
  partition_source?: string;
  overlap: 'skip' | 'allow';
  paused: boolean;
  armed: boolean;
  reason?: string;
  root?: string;
  ingress?: string;
  kind: string;
  next_run?: string;
  attempts?: number;
  last_run?: WireScheduleFiring;
  /** Newest first. */
  firings: WireScheduleFiring[];
}

export interface WireAppSettings {
  env: string;
  as_of: string;
  app: string;
  state: 'serving' | 'paused' | 'unpublished';
  live?: { ingress: string; revision: number; release: string };
  latest?: { revision: number; published_at: string; published_by?: string };
  /** Absent when the app has no environment document (the catalog's not_found). */
  document?: { version: number; updated_at: string; updated_by?: string };
  keys: { key: string; value: unknown; pinned?: unknown; default?: unknown; origin: 'environment' | 'override'; set_by?: string; since: string }[];
  /** The view/capabilities body; absent when nothing is published. */
  capabilities?: { as_of: string; app: string; release: string; revision: number | null; against: string; settings_version: number; capabilities: WireCapabilityReading[] };
  schedules: WireSchedule[];
}
