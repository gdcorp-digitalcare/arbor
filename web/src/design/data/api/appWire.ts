// The app's views as the node sends them, the ones wire.ts does not carry yet
// (docs/console-handoff.md "Console views, third pass" §3, §5, §6): snake_case,
// instants RFC 3339, money in micro-dollars, optional parts absent. Each
// interface names the Go struct it is read from; where this file and the Go
// disagree, the Go wins. Where a wire.ts interface gained a field, the
// extension is declared here (wire.ts is kept as the first pass left it).
import type { WireAppOverview, WireConfigChange, WireConfigNode, WireConfiguration, WireIngressTarget, WireNeed, WireOutcome, WireReleaseRow, WireReleaseTree, WireReleases } from './wire';

/* ---- view/sessions (usecase.AppSessionsView) ---- */

/** usecase.AppSessionsRow. */
export interface WireAppSessionsRow {
  id: string;
  external_id?: string;
  /** The session's labels by key (usecase.SessionLabel); its `name` label is its name, by convention (handleOf). */
  labels: { key: string; value: string }[];
  /** The derived state: running, idle, waiting, parked, closed, archived. */
  state: 'running' | 'idle' | 'waiting' | 'parked' | 'closed' | 'archived';
  /** The kernel's status (domain.SessionStatus). */
  status: string;
  kind: 'live' | 'replay' | (string & {});
  /** domain.ForkOrigin: the session replayed and the position its prefix ends at; `step` the fork point as a step of its origin (absent on an archived fork). */
  forked_from?: { session: string; at: number; step?: number; as_of?: string };
  outcome?: WireOutcome;
  needs_me: WireNeed[];
  /** The three who joined last. */
  participants: { count: number; newest: string[] };
  partition?: string;
  ingress?: string;
  root?: string;
  revision: number;
  release: string;
  placement: string;
  spent_micros: number;
  budget_micros?: number;
  steps: number;
  created_at: string;
  last_activity_at?: string;
  closed_at?: string;
  archived_at?: string;
}

/** usecase.AppSessionsView: GET /v1/admin/apps/{app}/view/sessions. */
export interface WireAppSessions {
  as_of: string;
  head: {
    env?: string;
    name: string;
    state: 'serving' | 'paused' | 'unpublished';
    live?: { ingress: string; revision: number; release: string };
    retention: { archive_after_days?: number; purge_after_days?: number };
    since?: string;
  };
  counts: { running: number; idle: number; waiting: number; parked: number; closed: number; archived: number; needs_me: number };
  facets: { ingresses: string[]; revisions: number[]; partitions: string[] };
  placements: number;
  total: number;
  rows: WireAppSessionsRow[];
  next?: { after: string };
  truncated?: boolean;
  /** usecase.AppSessionsOpened; absent on a read by id. */
  opened?: {
    from: string;
    to: string;
    step_seconds: number;
    buckets: { at: string; counts: { running: number; idle: number; waiting: number; parked: number; closed: number; archived: number } }[];
    older: number;
    complete_from?: string;
  };
}

/* ---- view/deployments (usecase.AppDeployments) ---- */

/** usecase.DeployMove: a move, its target before and after (catalog.IngressTarget). */
export interface WireDeployMove {
  at: string;
  by?: string;
  from?: WireIngressTarget;
  to?: WireIngressTarget;
}

/** catalog.Ingress as a move's before or after holds it. */
export interface WireIngressRecord {
  app: string;
  name: string;
  target: WireIngressTarget;
  kind: string;
  public: boolean;
  note?: string;
  updated_by?: string;
  updated_at: string;
}

/** usecase.DeployIngress. */
export interface WireDeployIngress {
  name: string;
  note?: string;
  kind: string;
  public: boolean;
  system: boolean;
  target: { kind: string; routes: { via?: string; revision?: number; release?: string; weight?: number }[] };
  /** usecase.DeployRoot per root: `roles` the roles its gate takes in the revision the ingress resolves to now, with whom that revision admits (empty: that revision has no such root). */
  entrances: { all: boolean; roots: { name: string; kind: string; instanced: boolean; roles?: { role: string; admits: WireAdmit[] }[] }[] };
  outbound?: { kind: string; host?: string; dead_letters: number; since?: string; last_error?: string };
  traffic: { open: number; opened_today: number; steps_per_second: number };
  created?: WireDeployMove;
  moved?: WireDeployMove;
  /** catalog.IngressMove, as the catalog lists them. */
  log: { app: string; name: string; seq: number; before: WireIngressRecord | null; after: WireIngressRecord | null; by?: string; at: string }[];
  pending?: { to?: WireIngressTarget; removed?: boolean; staged_by?: string; staged_at: string };
  schedules: {
    name: string;
    /** A cron line, or `every <duration>`; absent while unarmed. */
    spec?: string;
    root?: string;
    overlap: string;
    paused: boolean;
    armed: boolean;
    next_at?: string;
    /** usecase.ScheduleFiring: outcome fired, skipped or failed. */
    last?: { tick: string; at: string; outcome: string; session_id?: string; opened?: boolean; error?: string };
    failing: number;
  }[];
}

/* ---- view/revisions (usecase.RevisionsView) and view/compare (usecase.RevisionCompareView) ---- */

/** domain.Detail: a warning or a block of the draft's review. */
export interface WireDetail {
  field?: string;
  code?: string;
  message: string;
  value?: string;
}

/** usecase.RevisionsRow. */
export interface WireRevisionsRow {
  number: number;
  release: string;
  published_at: string;
  published_by?: string;
  note?: string;
  labels: string[];
  ingresses: string[];
  sessions: { pinned: number; running: number };
  changes: { added: number; changed: number; removed: number; release?: { from: string; to: string }; first?: boolean };
  warnings: number;
}

/** usecase.RevisionsDraft. */
export interface WireRevisionsDraft {
  base_revision: number;
  base_moved: boolean;
  /** Absent: its base revision's. */
  release?: string;
  next: number;
  staged_by?: string;
  staged_at: string;
  note?: string;
  changes: WireConfigChange[];
  warnings: WireDetail[];
  blocks: WireDetail[];
  ingress_moves: { ingress: string; from?: WireIngressTarget; to?: WireIngressTarget }[];
}

/** usecase.RevisionsView: GET /v1/admin/apps/{app}/view/revisions. */
export interface WireRevisions {
  /** The environment's name (`CatalogViews.WithEnv`). */
  env: string;
  as_of: string;
  app: string;
  draft?: WireRevisionsDraft;
  unpublished: { version: string; created_at: string; created_by?: string }[];
  /** Newest first. */
  revisions: WireRevisionsRow[];
  /** The keys of the configuration the search lands in: `draft` or `latest`. */
  keys: { in: string; keys: string[] };
  truncated?: boolean;
}

/** usecase.RevisionCompareView: GET /v1/admin/apps/{app}/view/compare?a=&b= (revision numbers only). */
export interface WireCompare {
  env: string;
  as_of: string;
  app: string;
  a: { revision: number; release: string };
  b: { revision: number; release: string };
  /** catalog.ConfigChange, credentials redacted; `[]` when nothing differs. */
  keys: WireConfigChange[];
  /** usecase.RevisionCompareFile; `[]` when the two run one release, or when no file differs. */
  files: { path: string; change: string; plus: number; minus: number; diff: string }[];
}

/* ---- The catalog views as they are now (wire.ts's first-pass shapes, extended) ---- */

/** catalog.ConfigNode with `origin`: the settings document the effective value comes from ("" omitted: the bundle's default, or none). */
export interface WireConfigNodeO extends Omit<WireConfigNode, 'fields'> {
  origin?: 'defaults' | 'environment' | 'overrides';
  fields?: WireConfigNodeO[];
}

/** usecase.ConfigurationView with `as_of`, `env` and its nodes' `origin`. */
export interface WireConfigurationO extends Omit<WireConfiguration, 'fields'> {
  env: string;
  as_of?: string;
  fields: WireConfigNodeO[];
}

/** usecase.ReleaseViewRow: `check` is usecase.CheckCounts, now tagged snake_case. */
export interface WireReleaseRowO extends Omit<WireReleaseRow, 'check'> {
  check: { blocking: number; warnings: number } | null;
}

/** usecase.ReleasesView with `as_of` and `env`. */
export interface WireReleasesO extends Omit<WireReleases, 'releases'> {
  env: string;
  as_of?: string;
  releases: WireReleaseRowO[];
}

/** usecase.ReleaseTreeView with `as_of` and `env`. */
export interface WireReleaseTreeO extends WireReleaseTree {
  env: string;
  as_of?: string;
}

/* ---- view/overview for an app, as it is now ---- */

/** usecase.AppOverview with the head's `env` and `sheet` (usecase.AppSheet: the capability sheet of what latest runs; absent: none to read). */
export interface WireAppOverviewS extends Omit<WireAppOverview, 'head'> {
  head: WireAppOverview['head'] & { env?: string };
  /** `actors` the sheet's actors in its order (usecase.AppSheetActor), `description` where the definition declares one. */
  sheet?: { release?: string; revision?: number; line: string; markdown: string; actors?: { name: string; kind: string; place: string; description?: string }[] };
}

/** domain.Admit: an audience alone as a bare string, else {audience?, attrs?}. */
export type WireAdmit = string | { audience?: string; attrs?: Record<string, string> };

/** usecase.AppDeployments: GET /v1/admin/apps/{app}/view/deployments. */
export interface WireAppDeployments {
  as_of: string;
  head: { env?: string; name: string; state: 'serving' | 'paused' | 'unpublished'; live?: { ingress: string; revision: number; release: string }; revisions: number };
  window: string;
  /** The node's public origin (--public-url); absent when unset. */
  origin?: string;
  ingresses: WireDeployIngress[];
  roles: { role: string; admits: WireAdmit[] }[];
}
