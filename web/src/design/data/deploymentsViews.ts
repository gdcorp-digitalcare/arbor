// An app's Deployments view (docs/2026-11-08-design-console-views.md §4 view/deployments; the
// card, docs/2026-11-07-design-console-pages.md §3.7.3), under §1's conventions: instants as ISO
// strings, the ingresses in their natural order (latest, the system's, first;
// then by when each was made) with trouble as a count beside each, never
// sorted by it. Kept apart from appViews.ts, whose Overview names the
// ingresses only for its Open a session form.
//
// The view's own fields are the §4 row's: per ingress its name, note, kind,
// public or private, the target drawn (a label, a revision or a split with
// weights) and what it resolves to now, configured against observed on a
// split, sessions through it, steps/s, created and last moved, its log. What
// the card or the model (docs/2026-11-09-proposal-console-model.md §3.8, §2.12, §5) asks beyond
// that is marked "added" below: the draft's pending move on the card it would
// change (the card's above the fold), the entrances it exposes and who may
// enter through them (the role map as structure, the page writes the
// sentence), its outbound target with the dead letters (2026-11-09-proposal-console-model.md
// §3.8's LEVEL? note and §7 item 24; the attention item routes here), and the
// schedules that fire through it (2026-10-23-design-ingress.md §3.7).
import type { ActorKind } from '../KindMark';
import type { AppState } from './appViews';
import type { Iso } from './views';

/** The protocol an ingress speaks (catalog.Ingress.Kind): plain HTTP, or A2A. */
export type IngressKind = 'http' | 'a2a';

/** What an ingress points at (catalog.IngressTarget.Kind): a label it follows, a fixed revision, or a split of weights. */
export type IngressTargetKind = 'label' | 'revision' | 'split';

/** The window the observed share and the traffic's "today" are read over. */
export type DeploymentsWindow = '24h';

/** The share a split's observed side may stray from its weight before the card marks it (the card's "told 50/50, getting 30/70"), as a fraction. */
export const SPLIT_TOLERANCE = 0.1;

/** view/deployments for an app. */
export interface DeploymentsView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    name: string;
    environment: string;
    state: AppState;
    /** The default ingress and the revision it resolves to: the fact line's `ingress latest → r2`; none: nothing published. */
    live?: { ingress: string; revision: string };
    /** Added for the fact line: how many revisions the app has (the right-hand side of every drawing). */
    revisions: number;
  };
  /** The window the observed shares are read over. */
  window: DeploymentsWindow;
  /** The ingresses, latest first, then by when each was made. */
  ingresses: DeploymentIngress[];
  /** Added (catalog.Role map, `role.<role>`): who each role admits, as structure; the page writes the sentence. */
  roles: RoleAdmits[];
  /** The node's public origin (--public-url, no trailing slash), what an ingress's address begins with; none: the node has none set. */
  origin?: string;
}

/** One ingress as the card draws it. */
export interface DeploymentIngress {
  name: string;
  /** What it is for, in the publisher's words (catalog.Ingress.Note); the card's heading line; empty: none written. */
  note: string;
  kind: IngressKind;
  /** Any caller its entrances admit may open through it; private, only an operator or a service. */
  public: boolean;
  /** Added: the system's `latest` (made with the first revision, never deleted). */
  system: boolean;
  /**
   * What it points at, resolved now: one route for a label or a revision, one
   * per share for a split. A label's route names it (`via`), so the drawing
   * reads `latest → latest → r2` and a move of the label shows as what it is.
   */
  target: { kind: IngressTargetKind; routes: IngressRoute[] };
  /** Added (catalog.Ingress.Gateways, the exposure): the roots it lets the outside reach, with the roles each serves; `all` when it exposes every one the revision declares. */
  entrances: { all: boolean; roots: IngressEntrance[] };
  /** Added (catalog.Ingress.Outbound, 2026-11-09-proposal-console-model.md §3.8 and §7 item 24): where its sessions' replies are pushed, and what failed to arrive; none: clients read the stream. */
  outbound?: IngressOutbound;
  traffic: IngressTraffic;
  /** When it was made and by whom (the log's first move); none: the log is empty. */
  created?: { at: Iso; by?: string };
  /**
   * Its last move (the log's newest): when, who, from what to what. For a
   * label target this is the label's move (a publish), which the label's own
   * row keeps without its author (2026-11-09-proposal-console-model.md §3.7's GAP): the view takes
   * the author from the publish.
   */
  moved?: { at: Iso; by?: string; from?: string; to: string };
  /** Every move, newest first (catalog.IngressMove): the ingress page's log; the card reads `created` and `moved`. */
  log: IngressMove[];
  /** Added (catalog.Draft.Ingresses, the card's above the fold): the move the draft holds for it, one line on its card; none: the draft does not touch it. */
  pending?: { to?: string; removed?: boolean; stagedBy?: string; stagedAt: Iso };
  /** Added (schedules module, 2026-10-23-design-ingress.md §3.7): the schedules armed to fire through it, in their declared order. */
  schedules: IngressSchedule[];
}

/** One route of a target: the label it follows (none: a fixed revision), the revision it gives now and that revision's release; on a split, its weight and observed share. */
export interface IngressRoute {
  via?: string;
  revision: string;
  /** none: the revision has no release the view resolved. */
  release?: string;
  /** A split's configured weight, as a fraction (0.5 for 50). */
  weight?: number;
  /** A split's observed share of the sessions opened through the ingress over the window, as a fraction; from telemetry (`session.ingress` × `bundle.revision`); none: nothing opened yet. */
  observed?: number;
}

/** One root an ingress exposes: its name, its kind (and whether it is instanced), the roles it serves. */
export interface IngressEntrance {
  root: string;
  kind: ActorKind;
  instanced?: boolean;
  /**
   * The roles its gate takes in the revision the ingress resolves to now, each with whom that revision admits
   * (view/deployments `entrances.roots[].roles`); empty: no role speaks to it; none: the view names none per root.
   */
  roles?: RoleAdmits[];
}

/** A role and who it admits (domain.Admit: OR across the list, AND within one). */
export interface RoleAdmits {
  role: string;
  admits: { audience?: string; attrs?: Record<string, string> }[];
}

/** Where an ingress's replies are pushed (domain.OutboundTarget) and its dead letters (the outbound module, across sessions). */
export interface IngressOutbound {
  /** The target's name in settings; none: the view names its kind instead. */
  target?: string;
  /** The target's kind (domain.OutboundTarget.Kind: webhook). */
  kind?: string;
  /** The host it posts to (the URL's host only: the path may carry a credential). */
  host?: string;
  /** The last delivery's error. */
  lastError?: string;
  /** Deliveries given up on (a 4xx, or retries spent) and not yet replayed; 0: none. */
  deadLetters: number;
  /** When the oldest of them was given up on. */
  since?: Iso;
}

/** The traffic through an ingress, from telemetry and the sessions' `arbor.ingress` label. */
export interface IngressTraffic {
  /** Live sessions opened through it, open now. */
  open: number;
  /** Sessions opened through it since the operator's midnight. */
  openedToday: number;
  /** Steps per second through its sessions over the last minute (`arbor.meter.steps` by `session.ingress`). */
  stepsPerSecond: number;
}

/**
 * One move of an ingress (catalog.IngressMove): before and after as the
 * revision or the split it gave (`r1`, `r2 50 · r3 50`), none before for the
 * one that made it. A label-following ingress logs the label's moves too, as
 * the revision the label named.
 */
export interface IngressMove {
  seq: number;
  at: Iso;
  /** none: the catalog kept no author. */
  by?: string;
  before?: string;
  after: string;
  note?: string;
}

/** A schedule armed to fire through an ingress (schedules module: the run and its firings). */
export interface IngressSchedule {
  name: string;
  /** The spec in its own words, in UTC: a cron line, or an interval (`15m`). */
  spec: { cron: string } | { every: string };
  /** The root its post addresses (the declaration's entrance). */
  root: string;
  paused: boolean;
  /** The next tick; none while paused. */
  next?: Iso;
  /** The last firing and how it went; none: it has not fired. */
  last?: { at: Iso; outcome: 'ok' | 'failed'; error?: string };
  /** How many ticks in a row have failed, the last among them; 0 when the last went through. */
  failing: number;
}
