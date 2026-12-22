// The console views as the node sends them (docs/console-handoff.md "Console
// views of 2026-11-09"): snake_case, instants RFC 3339, money in micro-dollars
// (`*_micros`), optional parts absent rather than null. Each interface names
// the Go struct it is read from; where this file and the Go disagree, the Go
// wins and this file is wrong. The mappers beside it (words.ts, env.ts,
// session.ts, topology.ts, app.ts) turn these into the pages' views.

/** domain.NodeStore: a store as a node probed it. */
export interface WireNodeStore {
  kind: 'coordination' | 'ephemeral' | 'artifact';
  backend: string;
  reachable: boolean;
  since?: string;
  errors?: number;
  last_error?: string;
  checked_at?: string;
}

/** catalog.IngressTarget: a label, a revision, or a split of them. */
export interface WireIngressTarget {
  kind: string;
  label?: string;
  revision?: number;
  split?: { revision?: number; label?: string; weight: number }[];
}

/** domain.CallAddressee: who a held call waits on. */
export interface WireAddressee {
  participant?: string;
  role?: string;
  operators?: boolean;
}

/** usecase.SessionNeed: what waits on a human in a session (held, failed, park). */
export interface WireNeed {
  kind: 'held' | 'failed' | 'park';
  agent: string;
  actor: string;
  call_id?: string;
  tool?: string;
  /** held: approval | client | external; park and failed: the park's reason. */
  reason?: string;
  arguments?: Record<string, unknown>;
  params?: Record<string, unknown>;
  prompt?: string;
  /**
   * held, an approval: the call was in flight when its node restarted and
   * whether it took effect is unknown, so the runtime, not the tool, asks
   * whether to run it again (`prompt` says so); it also takes `{result}`
   * without `approved` (docs/console-handoff.md "A call in flight at a
   * crash"). On every list built from a session's needs (`usecase.needsOf`),
   * omitted when false.
   */
  interrupted?: boolean;
  to?: WireAddressee;
  requested_at?: string;
  expires_at?: string;
  may_answer?: boolean;
  /** held: `answered` once an answer was taken and the agent has not yet consumed it; absent is `waiting` (the node will add it). */
  state?: 'waiting' | 'answered';
  /** held, a connection's hold (reason client, prompt `connect <name>`): the declared connection it waits on. */
  connection?: string;
  /** held, a connection's hold: the authorize link, valid ten minutes from the hold; absent for a reader who may not answer. */
  url?: string;
  /** held: the session step whose notes staged the hold (filled since the fix pass); failed: none. */
  session_step?: number;
  error?: string;
  /** failed: the turn's step. */
  step?: number;
  at?: string;
  retry_attempt?: number;
  routes: Record<string, string>;
}

/** usecase.SessionNeedIn: a need with its session and app. */
export interface WireNeedIn extends WireNeed {
  session: string;
  external_id?: string;
  /** The session's labels as the sessions list shows them (`arbor.ingress` among them), by key. */
  labels?: { key: string; value: string }[];
  app: string;
}

/** usecase.DayFigures: the day's spend, turns and steps. */
export interface WireDayFigures {
  spend_today: { spent_micros: number; prior_micros: number; hourly: number[] };
  turns_today: { turns: number; failed: number };
  steps: { today: number; per_second: number };
}

/** usecase.EnvChange: a publish or an ingress move. */
export interface WireChange {
  app: string;
  kind: 'publish' | 'deploy';
  ingress?: string;
  target?: WireIngressTarget;
  revision?: number;
  release?: string;
  at: string;
  by?: string;
}

/** usecase.EnvHome: GET /v1/admin/views/home. */
export interface WireEnvHome extends WireDayFigures {
  as_of: string;
  head: { version: string; health: 'healthy' | 'degraded'; stores: WireNodeStore[]; started_at?: string };
  apps: { name: string; state: 'serving' | 'unpublished'; live: number; needs_me: number; needs_me_sessions: number; spent_today_micros: number; ingress: string; revision?: number; release?: string }[];
  sessions: { live: number; opened_today: number; truncated?: boolean };
  needs_me: WireNeedIn[];
  nodes: { id: string; state: 'up' | 'stale'; version: string; sessions: number; claims: number; seen: string; started_at: string }[];
  recent: WireChange[];
  new: boolean;
}

/** usecase.AttentionItem: one failure outside any session, its fields by kind. */
export interface WireAttentionItem {
  /** A kind this console does not know draws as a plain row (words.ts attentionOf). */
  kind: 'webhook' | 'schedule' | 'provider' | 'node' | 'store' | 'tunable_drift' | 'unpriced' | (string & {});
  app?: string;
  since: string;
  count?: number;
  last_at?: string;
  last_error?: string;
  ingress?: string;
  sessions?: number;
  last_status?: number;
  schedule?: string;
  circuit?: string;
  state?: string;
  nodes?: string[];
  code?: string;
  reason?: string;
  store?: string;
  backend?: string;
  /** tunable_drift: the tunable; `value`, `set` and `by` are the fleet's put when there is one; `values` is each node's value. */
  key?: string;
  value?: string;
  set?: boolean;
  by?: string;
  values?: Record<string, string>;
  /** unpriced: the calls by provider record and model, most first. */
  models?: { provider: string; model: string; count: number }[];
}

/** usecase.EnvAttention: GET /v1/admin/views/attention. */
export interface WireEnvAttention {
  as_of: string;
  items: WireAttentionItem[];
}

/** domain.Outcome: how a closed session ended. */
export interface WireOutcome {
  status: string;
  end_reason: string;
  summary?: string;
  artifacts?: string[];
}

/** usecase.SessionHead. */
export interface WireSessionHead {
  id: string;
  /** The environment's name (the node's --env-name), when it has one. */
  env?: string;
  external_id?: string;
  app: string;
  release: string;
  revision?: number;
  ingress?: string;
  partition?: { name: string; mode: 'one' | 'many' | 'once' };
  placement: string;
  status: string;
  state: 'running' | 'waiting' | 'idle' | 'parked' | 'closing' | 'closed' | 'archived';
  kind: 'live' | 'replay' | (string & {});
  created_at: string;
  closed_at?: string;
  elapsed_ms: number;
  last_activity_at?: string;
  forked_from?: { session: string; at: number; step?: number };
  outcome?: WireOutcome;
  successor?: string;
  /** How far the session's clock is advanced past the node's (Sessions.AdvanceClock: a fork's, a replay's, a --dev node's); absent at zero. */
  clock_offset_ms?: number;
}

/** domain.CapLine. */
export interface WireCapLine {
  kind: 'money' | 'steps' | 'counter' | 'actor' | 'subtree';
  counter: string;
  scope?: string;
  limit: number;
  used: number;
  soft?: number;
  wrap_up?: number;
  thresholds: { at: number; action: string }[];
}

/** usecase.SessionSpend (a ledger reader's). */
export interface WireSessionSpend {
  spent_micros: number;
  budget_micros?: number;
  series: number[];
  mode: 'normal' | 'conserve' | 'wrap_up' | 'exhausted';
  on_exhausted: string;
  cap_lines: WireCapLine[];
}

/** usecase.SessionSteps (a ledger reader's). */
export interface WireSessionSteps {
  count: number;
  turn?: { agent: string; actor: string; epoch: number; step: number; session_step: number; receiving: boolean };
}

/** usecase.SessionActor: an actor as the overview's mini topology and the topology list it. */
export interface WireActor {
  id: string;
  name: string;
  definition: string;
  kind: 'agent' | 'actor' | 'relay' | (string & {});
  instance_key?: string;
  instanced: boolean;
  parent_id?: string;
  status: 'initializing' | 'running' | 'parked' | 'closing' | 'closed' | (string & {});
  receiving: boolean;
  epoch: number;
  needs?: 'held' | 'failed' | 'park';
  /** The held tools' names; always present (`[]`) since the fix pass. */
  held: string[];
  retry?: { attempt: number; of: number; exhausted?: boolean; reason?: string; due_at?: string };
  says?: { status?: string; summary?: string; phase?: string; waiting_on?: string[]; refused?: { count: number; role: string; at: string } };
  spend?: { own_micros: number; inclusive_micros: number; calls: number; tokens_in: number; tokens_out: number; steps: number };
  last?: { session_step: number; at: string };
  recent?: { session_step: number; epoch: number; step: number; final: boolean; at: string; cost_micros: number; consumed: number }[];
  traffic?: { sent: number; received: number };
  /** domain.ActorPrincipal: who it acts for, fixed at its creation; a participant's id (never its subject). */
  principal?: { kind: 'app' } | { kind: 'participant'; participant: string };
  created_at: string;
  last_turn_at?: string;
}

/** usecase.SessionActivity: one row of the ledger's tail. */
export interface WireActivity {
  pos: number;
  at: string;
  entry: 'message' | 'processed' | 'outbox' | 'event' | 'step' | (string & {});
  kind?: string;
  from_agent?: string;
  to_agent?: string;
  epoch?: number;
  step?: number;
  session_step?: number;
  cost_micros?: number;
  final?: boolean;
  mark?: 'held' | 'failed' | 'park' | 'cap' | 'refusal';
}

/** usecase.SessionOverview: GET /v1/apps/{app}/sessions/{id}/view/overview. */
export interface WireSessionOverview {
  as_of: string;
  head: WireSessionHead;
  labels: { key: string; value: string }[];
  spend?: WireSessionSpend;
  steps?: WireSessionSteps;
  needs_me: WireNeed[];
  errors?: { count: number; since?: string };
  participants: { id: string; subject: string; audience: string; role: string; name?: string; joined_at: string; left_at?: string; last_active_at?: string; you?: boolean }[];
  actors: WireActor[];
  activity: WireActivity[];
}

/** usecase.SessionTopology: GET /v1/apps/{app}/sessions/{id}/view/topology. */
export interface WireSessionTopology {
  as_of: string;
  head: WireSessionHead;
  labels: { key: string; value: string }[];
  spend?: WireSessionSpend;
  steps?: WireSessionSteps;
  actors: WireActor[];
  edges: { kind: 'peer' | 'subscription'; from: string; to: string; via: string }[];
  entry?: { agent: string; ingress?: string };
  /** `from` and `to` are actor ids, "" the outside. */
  flows: { from: string; to: string; count: number; per_minute: number; kinds: Record<string, number> }[];
}

/** usecase.AppOverview: GET /v1/admin/apps/{app}/view/overview. */
export interface WireAppOverview extends WireDayFigures {
  as_of: string;
  head: {
    name: string;
    /** The app's short summary (usecase.AppSummaryOf): the bundle's declared one, else its About's first sentence. */
    summary?: string;
    state: 'serving' | 'unpublished';
    live?: { ingress: string; revision: number; release: string; published_at: string; published_by?: string };
    revisions: number;
    releases: number;
    since?: string;
  };
  ingresses: { name: string; kind: string; target: WireIngressTarget; public: boolean }[];
  roots: string[];
  sessions: {
    count: number;
    opened_today: number;
    truncated?: boolean;
    // labels: the session's labels by key (usecase.AppSessionRow.Labels); its `name` label is its name, by convention
    rows: { id: string; external_id?: string; labels: { key: string; value: string }[]; state: 'running' | 'waiting' | 'idle' | 'parked'; waiting: number; participants: number; spent_micros: number; created_at: string; last_activity_at?: string }[];
  };
  needs_me: WireNeedIn[];
  deployments: WireChange[];
  draft?: { version: number; changes: number; staged_by?: string; staged_at: string };
}

/* ---- The catalog views (docs/console-handoff.md "Catalog views for the console"):
 * /v1/admin/apps/{app}/view/configuration, …/releases, …/release-tree. None
 * carries an as_of. Values are JSON as the configuration holds them,
 * credentials redacted. ---- */

/** A JSON value as a configuration holds it. */
export type WireValue = string | number | boolean | null | WireValue[] | { [k: string]: WireValue };

/** catalog.ConfigNode: one node of the settings schema instantiated over a configuration. */
export interface WireConfigNode {
  /** The concrete flat key (`actor.front.model.model`). */
  key: string;
  /** The schema path it fills (`actor.*.model.model`). */
  path: string;
  /** Absent on a map's entry the schema types by its values (`role.user`, `var.X`). */
  type?: string;
  home: 'any' | 'environment';
  /** A leaf's values, each null when unset; an object (fields set) carries none. */
  default?: WireValue;
  override?: WireValue;
  effective?: WireValue;
  /** The draft's value on a key it changes (null: it removes the key), with changed. */
  pending?: WireValue;
  changed?: boolean;
  fields?: WireConfigNode[];
}

/** catalog.ConfigChange: one key two configurations differ on. */
export interface WireConfigChange {
  key: string;
  change: 'added' | 'removed' | 'changed';
  from: WireValue;
  to: WireValue;
}

/** usecase.ConfigurationView: GET …/view/configuration[?revision=N | ?draft=true]. */
export interface WireConfiguration {
  app: string;
  /** null for the draft. */
  revision: number | null;
  release: string;
  settings_version: number;
  /** usecase.DraftHead, with ?draft=true only; its release "" = its base revision's. */
  draft?: { version: number; base_revision: number; release: string; note: string };
  /** The revision before (null: none, or the draft). */
  previous: number | null;
  fields: WireConfigNode[];
  /** Against previous (a revision) or the live configuration (the draft). */
  diff: WireConfigChange[];
}

/** usecase.ReleaseViewRow. */
export interface WireReleaseRow {
  version: string;
  digest: string;
  note: string;
  created_at: string;
  created_by: string;
  /** The revisions pinning it, ascending. */
  revisions: number[];
  labels: string[];
  unpublished: boolean;
  /**
   * usecase.CheckCounts, null past the newest 20. The Go struct has no json
   * tags, so its fields go out capitalised (the handoff writes them
   * `{blocking, warnings}`).
   */
  check: { Blocking: number; Warnings: number } | null;
}

/** usecase.ReleasesView: GET …/view/releases, highest version first. */
export interface WireReleases {
  app: string;
  releases: WireReleaseRow[];
}

/** catalog.SourceNode: a directory (children, size the sum of theirs) or a file. */
export interface WireSourceNode {
  name: string;
  path: string;
  kind: 'dir' | 'ts' | 'md' | 'yaml' | 'other';
  size: number;
  children?: WireSourceNode[];
}

/** usecase.ReleaseTreeView: GET …/view/release-tree[?release=V]. */
export interface WireReleaseTree {
  app: string;
  release: string;
  digest: string;
  entry: string;
  files: number;
  size: number;
  tree: WireSourceNode[];
}
