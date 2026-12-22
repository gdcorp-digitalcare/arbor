// The environment's views, as docs/2026-11-08-design-console-views.md §3 names them, under §1's
// conventions (cost in micro-dollars, instants as ISO strings, a list in its
// natural order with trouble as a count beside it: the page, not the view, puts
// the apps that need me first). Four views: views/home, the hub's numbers;
// views/attention, the failures that belong to no session (the outbound
// module's dead letters, a schedule failing every tick, an open provider
// breaker, a node's warning, a store unreachable), which no needs-me list
// reached before (docs/2026-11-09-proposal-console-model.md §7, item 5); views/apps, the Apps
// page's rows; views/nodes, the Nodes page's nodes, stores, placements and
// activity.
import type { Iso } from './views';
import type { AppNeedsMeItem, AppState } from './appViews';

/** healthy: every node heard and every store reachable; degraded: a node gone quiet or lost, or a store unreachable. */
export type EnvHealth = 'healthy' | 'degraded';

/**
 * A node as the hub lists it: up (heard), quiet (its heartbeat late), lost (its
 * leases taken). The node's own verdict is up or stale (the fleet listing's):
 * stale is the mock's quiet.
 */
export type EnvNodeState = 'up' | 'quiet' | 'stale' | 'lost';

/** views/home (docs/2026-11-08-design-console-views.md §3; the card, docs/2026-11-07-design-console-pages.md §3.1). */
export interface EnvHomeView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    /** The environment's name: the breadcrumb's first crumb, the rail's head, the page's title. */
    name: string;
    /** Added for the fact line: the version the nodes run (the newest, when they differ). */
    version: string;
    /** Added for the head's state word, from the nodes and the stores. */
    health: EnvHealth;
    /** Added for the fact line: the stores behind the environment, each with its backend and whether it answers. */
    stores: { kind: 'coordination' | 'ephemeral' | 'artifact'; backend: string; reachable: boolean }[];
    /** Added for the fact line (`up 4d 2h`): the oldest running node's start; none: no fresh node to say. */
    startedAt?: Iso;
  };
  /** Added for the band's list: one row per app, in the catalog's order (by name). */
  apps: EnvAppRow[];
  /** Live sessions across apps, and how many opened today. */
  /** `truncated`: the node read at most its bound of the day's sessions, so the day's figures are a floor. */
  sessions: { live: number; openedToday: number; truncated?: boolean };
  /** What waits on a human in the sessions, across apps, each naming its app and session; oldest first. */
  needsMe: EnvNeedsMeItem[];
  /** Spend today across apps, from the operator's midnight: the sum, yesterday to the same hour, the hours so far (index 0 is 00:00). */
  spendToday: { spent: number; prior: number; hourly: number[] };
  /** Turns today across apps and how many failed (the error rate). */
  turnsToday: { turns: number; failed: number };
  /** Steps committed today and the rate over the last minute (`arbor.meter.steps`). */
  steps: { today: number; perSecond: number };
  /** Added for the below-the-fold table: the nodes, by id. */
  nodes: EnvNodeRow[];
  /** Added for the below-the-fold list: the last publishes and ingress moves across apps, newest first. */
  recent: EnvRecentItem[];
  /** Whether the environment is new (no app yet): the getting-started state. */
  isNew: boolean;
}

/** One app as the hub's list shows it. */
export interface EnvAppRow {
  name: string;
  state: AppState;
  /** Its live sessions. */
  live: number;
  /** How many of needsMe are this app's (the page adds the attention items naming it). */
  needsMe: number;
  /** How many sessions those items are in: a session with two held calls is two items and one session. This is the figure that links to the Sessions list's needs filter. */
  needsMeSessions: number;
  /** Spend today, micro-dollars. */
  spentToday: number;
  /** The default ingress and the revision it resolves to. */
  ingress: string;
  revision: string;
}

/** A session's needs-me item, with the app it is in. */
export type EnvNeedsMeItem = AppNeedsMeItem & { app: string };

/** One node as the hub's table shows it. */
export interface EnvNodeRow {
  id: string;
  state: EnvNodeState;
  version: string;
  /** Distinct sessions it holds a lease in. */
  sessions: number;
  /** Last heard. */
  seen: Iso;
}

/** One change across apps: a release published, or an ingress moved to a revision. */
export interface EnvRecentItem {
  app: string;
  kind: 'publish' | 'deploy';
  /** For a deploy: the ingress that moved. */
  ingress?: string;
  revision: string;
  /** none: the node's change does not say (an ingress moved to a label). */
  release?: string;
  at: Iso;
  /** none: the node did not record who. */
  by?: string;
}

/** What failed outside any session, by where the fact lives. */
export type KnownAttentionKind = 'webhook' | 'schedule' | 'provider' | 'node' | 'store' | 'tunable_drift' | 'unpriced';
/** A kind the node serves that this console does not know is still an item: a plain row with the kind's name. */
export type AttentionKind = KnownAttentionKind | (string & {});

/**
 * One item of views/attention: a failure no session's needs-me reaches.
 *   webhook   the outbound module: deliveries dead-lettered to an ingress's target (outbound_cursor's dead_letters)
 *   schedule  the schedules module: a schedule failing tick after tick (schedules_run's last outcome, schedules_firing)
 *   provider  the model gateway: a provider's circuit breaker open
 *   node      a node's reflection: a warning it raises about itself (dev_secret)
 *   store     a store the nodes cannot reach (coordination, ephemeral, artifact)
 *   tunable_drift  a fleet tunable some fresh node does not run (one item per key)
 *   unpriced  model calls the nodes counted with no price over the metrics' last six hours (`since` is that window's start)
 */
export interface AttentionItem {
  kind: AttentionKind;
  /** The app it breaks, when it is one app's (a webhook, a schedule); none: the environment's. */
  app?: string;
  /** Plain words, written by the view: "3 deliveries dead-lettered to billing-hook". */
  what: string;
  /** When it started failing. */
  since: Iso;
  /** How many times (deliveries, ticks, opens) when that is a tally. */
  count?: number;
  /**
   * The console page that owns it, as the console's own path (no prefix): `/nodes`, `/spend`,
   * `/settings/providers/anthropic`, `/apps/{app}/settings`, `/apps/{app}/deployments`.
   * Empty for a kind the console does not know: the row has nowhere to go.
   */
  routes: { open: string };
}

/** views/attention: the environment's failures outside any session, oldest first. */
export interface EnvAttentionView {
  asOf: Iso;
  items: AttentionItem[];
}

/* views/apps and views/nodes: the Apps page and the Nodes page (docs/2026-11-07-design-console-pages.md §3.2, §3.4). */

/** The environment's head as the level's pages below the hub draw it: the name and its health word, the version. */
export interface EnvHead {
  name: string;
  health: EnvHealth;
  version: string;
}

/**
 * views/apps (docs/2026-11-08-design-console-views.md §3; the card, docs/2026-11-07-design-console-pages.md §3.2):
 * one row per app in the catalog's order (by name); the page never reorders it
 * for trouble, which is a tally on the row. Asked for one app (`app`), the one
 * row with its items (the drawer's read).
 */
export interface EnvAppsView {
  asOf: Iso;
  /** Added for the page's head (the eyebrow's environment, its health word). */
  head: EnvHead;
  apps: EnvAppsRow[];
}

/** The query views/apps takes: one app by name, for its drawer. */
export interface EnvAppsQuery {
  app?: string;
}

/** An ingress as an app's row draws it: its name, protocol, whether it is public, the revision it resolves to now. */
export interface EnvAppIngress {
  name: string;
  kind: 'http' | 'a2a';
  public: boolean;
  /** None: it resolves to no revision yet (nothing published). */
  revision?: string;
}

/** One app as the Apps page lists it. */
export interface EnvAppsRow {
  name: string;
  /** Added: serving, or paused (every ingress paused). */
  state: AppState;
  /** The app's one-line summary, plain text (the bundle's declared one, else its About's first sentence); none: nothing to say. */
  summary?: string;
  /** What is live: the default ingress, the revision and release it resolves to, and that revision's publish (when, by whom); none: nothing is published. */
  live?: { ingress: string; revision: string; release: string; publishedAt: Iso; publishedBy?: string };
  /** Added: the last ingress move (the last deploy), when and by whom; none: never moved since its first publish. A move to a label names no revision. */
  lastDeploy?: { ingress: string; revision?: string; at: Iso; by?: string };
  /** Added: every ingress with the revision it resolves to (the card's ingress kinds are read off these). */
  ingresses: EnvAppIngress[];
  /** Added: the roots the live release declares, each with its kind (the KindMark), so a row says what the app runs. */
  roots: { name: string; kind: 'actor' | 'agent' | 'relay' | 'a2a'; instanced?: boolean }[];
  /** Open sessions now, and how many opened today. */
  sessions: { live: number; openedToday: number };
  /** Steps per second over the last minute (`arbor.meter.steps`, by `bundle.app`). */
  stepsPerSecond: number;
  /** Spend today, micro-dollars. */
  spentToday: number;
  /** Added: turns today and how many failed (the row's error rate). */
  turnsToday: { turns: number; failed: number };
  /**
   * The hazard tally (a count, never a list: an app can have hundreds): its
   * sessions' items by kind, and the failures outside sessions that name it by
   * kind (views/attention's webhook and schedule).
   */
  needsMe: { held: number; failed: number; parked: number; webhook: number; schedule: number; sessions: number };
  /** Only when one app is asked for (the drawer): the items behind the tally, oldest first. */
  items?: { sessions: AppNeedsMeItem[]; outside: AttentionItem[] };
}

/** A store's health as the nodes see it: ok (it answers), unreachable (since when), unknown (no probe exists yet: docs/2026-11-08-design-console-views.md §6). */
export type StoreHealth = 'ok' | 'unknown' | 'unreachable';

/** The three stores a node is made of (docs/model.md: the coordination store, the ephemeral store, the artifact store). */
export type StoreKind = 'coordination' | 'ephemeral' | 'artifact';

/** A store's health with when it changed (an unreachable store's since). */
export interface StoreReach {
  kind: StoreKind;
  health: StoreHealth;
  since?: Iso;
}

/**
 * views/nodes (docs/2026-11-08-design-console-views.md §3; the card, docs/2026-11-07-design-console-pages.md
 * §3.4): the nodes by id, the stores behind them, the placements and the
 * merged activity window.
 */
export interface EnvNodesView {
  asOf: Iso;
  /** Added for the page's head. */
  head: EnvHead;
  nodes: EnvNodeDetail[];
  /** Added: the stores the environment runs on, each once. */
  stores: EnvStore[];
  /** Added: the placements and the store each lives in. */
  placements: EnvPlacement[];
  /** The nodes' runtime events merged, newest first, each tagged by its node (`nodes/{id}/events`: a short rolling window). */
  events: EnvNodeEvent[];
  /** The stream backlog at the newest sweep, once for the fleet; none: no node's last sweep found any. */
  backlog?: EnvBacklog;
}

/**
 * A node as either source gives it. The node's process carries its peak
 * resident set (`max_rss_bytes`, getrusage's, every Unix) beside the current
 * one, which a Mac node never reads (no current resident set without cgo).
 */
export interface EnvNodeRead extends Omit<EnvNodeDetail, 'process'> {
  process: EnvNodeDetail['process'] & { maxRss?: number };
}

/** The Nodes view as either source gives it. */
export interface EnvNodesRead extends Omit<EnvNodesView, 'nodes'> {
  nodes: EnvNodeRead[];
}

/** One node, from its reflection (`domain.NodeReflection`, `usecase.NodeStatus`). */
export interface EnvNodeDetail {
  id: string;
  /** up: heard; quiet: its heartbeat late (`Stale`); lost: its leases taken. */
  state: EnvNodeState;
  version: { version: string; commit?: string; builtAt?: string; provider?: string };
  hostname: string;
  startedAt: Iso;
  /** Last heard: the reflection's `Seen`. */
  seen: Iso;
  /** Its leases by what the resident is doing (`Residents[].State`: turn, idle, held). */
  residents: { turn: number; idle: number; held: number };
  /** Distinct sessions among the residents. */
  sessions: number;
  /** Added: the placements its residents' sessions are in (read off their ids' prefixes). */
  placements: string[];
  /** Added: steps per second over the last minute on this node (`arbor.meter.steps`, by `node.id`). */
  stepsPerSecond: number;
  /** The process now (`arbor.process.*`): CPU as a fraction of one core, resident memory in bytes (none where the node cannot read it), the Go heap, goroutines. */
  process: { cpu: number; rss?: number; heap?: number; goroutines: number };
  /** Added for the drawer: the process over its last reflections, oldest first (one a reflect interval); none: the node keeps only the latest. */
  series?: { at: Iso; cpu: number; rss: number }[];
  /** What it keeps (`arbor.node.storage_bytes`): database and blobs, by backend; bytes absent where the node cannot measure it (postgres, s3). */
  storage: { kind: 'database' | 'blobs'; backend: string; bytes?: number }[];
  /** Added: each store as this node reaches it. */
  stores: StoreReach[];
  /** What the node warns about itself (`Warnings`: `dev_secret`), each a code and the reason. */
  warnings: { code: string; reason: string }[];
  /** Leases lost in the last hour (`arbor.runtime.lease.lost`): a node losing leases is marked with the quiet ones. */
  leasesLost: number;
  /**
   * The node's model circuits that are not closed (`NodeReflection.Circuits`):
   * a model on a provider whose calls failed enough that the node's breaker
   * stopped them for a while. `key` is the breaker's (an endpoint and the
   * model, `<endpoint>|<model>`), `model` read off it; state open (stopped),
   * half_open (trying again), throttled (slowed); since it left closed.
   */
  circuits?: NodeCircuit[];
  /** The follows its edge has open now, by kind (`domain.NodeFollowers`); none: the node keeps no account. */
  followers?: { outbox: number; ledger: number; tail: number };
  /** The sessions' assembled views it keeps (`books`): held, their estimated bytes, the bound in bytes; evictions and oversized (views too large to keep) since it started; none: the node says nothing. */
  books?: {
    held: number; bytes: number; evictions: number; oversized: number; budget: number;
    /** Folds that could not continue and began again from a session's first row; absent: not said. */
    restarts?: number;
    /** The fold walked again from a session's first row, by cause; absent: not said. */
    rebuilds?: { late: number; inconsistent: number };
    /** Reads the node assembled whole, by cause; absent: not said. */
    reference?: { openWrite: number; olderHead: number; broken: number; filtered: number; grades: number; oversized: number };
  };
}

/** One model circuit a node's breaker holds other than closed. */
export interface NodeCircuit {
  key: string;
  model: string;
  state: string;
  since: Iso;
}

/** A store the environment runs on. */
export interface EnvStore {
  kind: StoreKind;
  backend: string;
  /** Its address with any credential redacted (`postgres://[redacted]@db.local:5432/arbor`); none: the view does not give it. */
  address?: string;
  health: StoreHealth;
  /** When its health last changed (an unreachable store's since); none: not known. */
  since?: Iso;
  /** Its size where a node measures it; none: unmeasured. */
  bytes?: number;
}

/**
 * A placement (docs/2026-11-07-design-placement.md): the key a placer gives a session
 * before its id is minted, and the store that holds it. The placer is a
 * function, so the view cannot state its rule: it says which placer it is
 * (the default, by app, or the deployment's own) and the apps whose sessions
 * it has seen there, and the console writes the sentence.
 */
export interface EnvPlacement {
  name: string;
  /** The store it lives in, as the stores list names it (its kind and address); none: the view does not say. */
  store?: { kind: StoreKind; address: string };
  /** Live sessions placed here. */
  sessions: number;
  /** None: the view does not say which placer. */
  placer?: 'by-app' | 'custom';
  /** The apps whose sessions are placed here. */
  apps: string[];
  /** The nodes whose residents' sessions are placed here. */
  nodes?: string[];
}

/**
 * One runtime event of a node (`domain.NodeEvent`). Its kind is the node's own
 * word, kept whatever it is: the page has words for the kinds it knows
 * (pages/environment/Nodes.tsx, EVENT_WORD) and shows any other by its name
 * with its fields, so a kind a newer node sends is seen the day it is sent.
 */
export interface EnvNodeEvent {
  at: Iso;
  node: string;
  kind: string;
  /** Its fields by facet name (`bundle.app`, `session.id`, `agent.id`, `turn.epoch`, `steps`). */
  fields: Record<string, string>;
}

/**
 * The stream backlog (`domain.NodeBacklog`): the outbox rows a stream binding
 * has yet to append to its stream, older than the sweep's repump age, as one
 * node's last sweep read them before it re-pumped them. It is the coordination
 * store's, so every node of a fleet reports the same rows: the view shows it
 * once, from the node whose sweep is newest (`from`). Absent: no node's last
 * sweep found any, or no node has swept yet; never a zero.
 */
export interface EnvBacklog {
  /** The node whose reflection it is read from. */
  from: string;
  sweptAt: Iso;
  /** The age bound it read with: rows created before it; none: not given. */
  olderThan?: Iso;
  rows: number;
  /** The read reached its limit: more may wait. */
  capped: boolean;
  oldestAt: Iso;
  /** Per session its rows and its oldest, the oldest first, at most eight. */
  sessions: { id: string; rows: number; oldestAt: Iso }[];
  /** The sessions past the eight, counted. */
  sessionsLeftOut: number;
}
