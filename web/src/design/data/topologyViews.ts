// view/topology (docs/2026-11-08-design-console-views.md §5; the card, docs/2026-11-07-design-console-pages.md
// §3.8.4): the session's tree with its edges, and per actor what it is doing.
// Its own file beside views.ts (the conventions are §1's, the same as
// views.ts: cost in micro-dollars, instants as ISO strings, a list in its
// natural order).
import type { Lane } from '../values/ActorName';
import type { StatusTone } from '../Status';
import type { ActorKind } from '../KindMark';
import type { ActorPrincipal, ActorRetry, ActorSays, BudgetMode, Iso, NeedsMeItem, OnExhausted, SessionHeadFacts, SpendCap } from './views';
import type { LedgerStepRead } from './ledgerViews';

export interface SessionTopologyView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  /**
   * The session's head (its name, id and state, and the fact line's app,
   * revision, release, ingress, partition, placement and age) and its labels,
   * which the head draws on every page of the session, and the figures the
   * totals and the Stand read. Not in §5's row, which lists the tree alone: a
   * child page of the session keeps the session's head, so its view carries
   * it rather than reading the overview beside it.
   */
  head: SessionHeadFacts;
  /** The labels a step set, in their declared order (the head's tags). */
  labels: { key: string; value: string }[];
  /** micro-dollars; cap none: no cap. */
  spend: { spent: number; cap?: number };
  /** The session's steps: the Stand grows as many trees. */
  steps: { count: number };
  /** Every actor, roots first in their spawn order, each child after its parent's earlier children (the tree's reading order is the page's). */
  actors: TopologyActor[];
  /** The edges beyond parent and child: `@root:<def>` peer bindings and subscriptions (a child's edge is its `parent`). */
  edges: TopologyEdge[];
  /**
   * Where the outside meets the session: the root its ingress addresses and
   * the ingress's name. An addition to §5's row (the console's): the graph
   * draws the ingress as a node above that root, the outside's traffic on it.
   */
  entry?: { actor: string; ingress: string };
  /**
   * The messages between two ends over the session so far, one direction a
   * row: how many, how many a minute, by kind. An addition to §5's row (the
   * console's): the graph's live overlay puts each on the edge between its
   * ends (or an edge of its own where nothing declared connects them).
   */
  flows: TopologyFlow[];
}

/** One direction of traffic: `from` sent `to` messages; null is the outside (a participant, through the ingress). */
export interface TopologyFlow {
  from: string | null;
  to: string | null;
  count: number;
  perMinute: number;
  /** count by message kind */
  kinds: Record<string, number>;
}

export interface TopologyActor {
  /** Its key in the session (data/api/words.ts keysOf): its name, or `stock (case-p8)` where the name repeats. */
  name: string;
  /** The definition it was spawned from (`case`); siblings of one definition draw as one group. */
  definition?: string;
  lane: Lane;
  kind: ActorKind;
  /** Declared with instances, one per key. */
  instanced: boolean;
  /** The parent's key; none: a root. */
  parent?: string;
  /** The state's tone, as Status draws it. */
  tone: StatusTone;
  /** The state in words. */
  state: string;
  /** Its current turn (`turn 5`) or what it waits on (`lookup_order, held for approval`); none: nothing to say (done, closed). */
  doing?: string;
  /**
   * What on it waits on a human, the same kinds as the overview's needs me;
   * none: nothing. An addition to §5's row (the console's): the state cell's
   * needs-me mark, so the tree need not read the overview.
   */
  needs?: 'held' | 'failed' | 'park';
  /** A retry wake pending after a provider outage, or the retries spent (the wire's `retry`, and the park's retry_exhausted); none: nothing to retry. */
  retry?: ActorRetry;
  /** What the agent says of itself: its status line, task, phase, the children it waits on, what its inbox refused; none: nothing. */
  says?: ActorSays;
  /** Who it acts for (the app, or a participant: a bound actor); none: the view does not say. */
  principal?: ActorPrincipal;
  /** micro-dollars, its own steps */
  own: number;
  /** micro-dollars, its own and its children's */
  inclusive: number;
  /** Tool calls it has made. */
  calls: number;
  tokens: { input: number; output: number };
  /** How many steps it has committed. An addition to §5's row (the console's). */
  steps: number;
  /**
   * Its inbox: messages waiting to be consumed; its outbox: messages it has
   * sent. An addition to §5's row (the console's). The node's view counts the
   * tail's traffic (`traffic.sent`, the outbox here) and not the inbox's
   * waiting messages: absent, the drawer omits it.
   */
  inbox?: number;
  outbox?: number;
  /** Its newest step and when, in the view's tail only (the node's `last`): none for an actor whose steps are all older. */
  lastStep?: number;
  lastAt?: Iso;
  /** When its last turn ran, from the whole ledger (`last_turn_at`): what the row says where its steps are older than the tail. */
  lastTurnAt?: Iso;
  /**
   * Its last five steps, newest first: the drawer's above-the-fold. An
   * addition to §5's row (the console's): the actor's own view carries its
   * whole ledger; the tree's drawer needs only these.
   */
  recent: TopologyStep[];
}

export interface TopologyStep {
  step: number;
  at: Iso;
  /** What the step did, in the tail's words (`turn 5`, `called`, `failed:`). */
  head: string;
  detail: string;
  /** micro-dollars */
  cost: number;
  held?: boolean;
  bad?: boolean;
}

/** An edge the tree does not draw by nesting: `from` binds or subscribes to `to`. */
export interface TopologyEdge {
  kind: 'peer' | 'subscription';
  from: string;
  to: string;
  /** How it is addressed: the binding (`@root:archivist`) or the stream (`outbox`). */
  via: string;
}

/*
 * The node serves the actor's view (GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name},
 * docs/console-handoff.md "Console views, third pass" §2); a part it lacks
 * (its memory, its inbox's due times, its pending sends, its claim's since,
 * its wake policy) is optional here, and absent the page omits it.
 */

/*
 * view/topology/actors/{name} (docs/2026-11-08-design-console-views.md §5; the card,
 * docs/2026-11-07-design-console-pages.md §3.8.4, the actor child): the actor's full state, the
 * page where it lives (docs/2026-11-09-proposal-console-model.md §2.3–2.6, §2.8, §2.14–2.16, each
 * row whose Where names Actor). §5's row asks for its definition, current
 * state, inbox by kind, bindings, its own ledger with costs, its working
 * memory, its spend and the held call; what follows is that row with the
 * console's additions, each said where it is.
 */
export interface SessionActorView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  /** The session's head, labels and step count: the page keeps the session's head and its Stand (as view/topology does). An addition to §5's row. */
  head: SessionHeadFacts;
  labels: { key: string; value: string }[];
  steps: { count: number };
  /**
   * The actor as the tree's row reads it (view/topology's TopologyActor): the
   * drawer's above-the-fold, so the drawer and the page read one shape. An
   * addition to §5's row.
   */
  actor: TopologyActor;
  /** Its address (`Agent.ID`), for copying. */
  id: string;
  /** Which declared actor it is (`Agent.DefinitionURN`). */
  definition: string;
  /** The step that spawned it (0: there from the session's boot), and when. An addition to §5's row (2026-11-09-proposal-console-model.md §2.3 `CreatedAt`). */
  spawned: { step?: number; at: Iso };
  /** Turns it has taken, and how many crashed and resumed (`Agent.TurnCount`, `Agent.FailedTurns`). An addition to §5's row. */
  turns: { count: number; failed?: number };
  /**
   * What on it waits on a human, as the overview's needs me gives each item:
   * the held call (prompt, deadline, arguments, answer schema), a failure, a
   * park. An addition to §5's row's "the held call it holds": the park and
   * the failure too (2026-11-09-proposal-console-model.md §2.6).
   */
  needs?: NeedsMeItem[];
  /**
   * Its money: its own spend after each of its steps (the series, oldest
   * first, ending at its own), the caps on it (`Agent.Caps`: its actor and
   * subtree caps, each with its use and its soft and wrap-up lines; empty:
   * none of its own), and the session's money cap and budget mode, which bind
   * it too (2026-11-09-proposal-console-model.md §2.15, §2.16). An addition to §5's row's "its
   * spend".
   */
  spend: { series?: number[]; caps: SpendCap[]; session?: SpendCap; mode: BudgetMode; onExhausted: OnExhausted };
  /**
   * Its inbox: each message waiting, oldest first, with its sender and kind,
   * and when it is due where that is later than now (`Message.DeliverAt`: a
   * timer, so due and scheduled are told apart, 2026-11-09-proposal-console-model.md §2.8 GAP);
   * the roles its door turns away now (its inbox control) and what it has
   * refused, by role. An addition to §5's row's "inbox by kind": the messages.
   */
  inbox?: { waiting: InboxMessage[]; refuses: string[]; refused: InboxRefused[] };
  /**
   * Its outbox: how many it has sent, by kind, and the sends committed but not
   * yet delivered (a timer, `Send.At` later than now). An addition to §5's
   * row (2026-11-09-proposal-console-model.md §2.7 `Send.At`).
   */
  outbox?: { sent: number; byKind: Record<string, number>; pending?: OutboxPending[] };
  /**
   * Who it can send to and who hears it: its parent (and what the parent hears
   * from it, `ChildSpec.Report`), its children, and the peer bindings and
   * subscriptions that touch it (view/topology's edges, filtered to it).
   */
  bindings: { parent?: { name: string; report?: string[] }; children: string[]; edges: TopologyEdge[] };
  /** The other actors it names (its parent, children, peers) with their lanes and kinds, so the page draws their names as the tree does. */
  others: Pick<TopologyActor, 'name' | 'lane' | 'kind' | 'instanced'>[];
  /**
   * Its claim: the node that holds it (`Agent.LeaseHolder`), the turn
   * (`Agent.Epoch`) and since when; `open` false: between turns, the last
   * claim's. An addition to §5's row (2026-11-09-proposal-console-model.md §2.3 GAP).
   */
  claim?: { node: string; epoch: number; since?: Iso; open: boolean };
  /**
   * Its lifetime configuration (`Agent.Modules`: the wake policy, lifetime):
   * the wake policy in the module's words, the retry wakes a provider outage
   * gets, the idle limit (ms) and the hard end (`Agent.MaxLifetimeAt`), and
   * what a crash does in words (the node's `on_crash`, `max_retries`; the node
   * gives no wake policy). An addition to §5's row's "definition"
   * (2026-11-09-proposal-console-model.md §2.3 GAPs).
   */
  lifetime?: { wake?: string; retryWakes: number; idleMs?: number; maxLifetimeAt?: Iso; crash?: string };
  /** The working memory it wrote (the memory module's notes): key, text, the step that wrote it. */
  memory?: { key: string; text: string; step: number }[];
  /** Its last committed state (`Agent.State`), the step that wrote it and the release that wrote it (`Agent.StateRelease`). */
  state?: { step?: number; release?: string; doc: unknown };
  /**
   * Its own ledger: every step's cost, oldest first (the core's bands, its
   * steps numbered 1… in its own order), the core's marks (a held call, a
   * failure) by that number, and its last twenty steps as the Ledger's rows,
   * oldest first.
   */
  ledger?: { costs: number[]; marks: { at: number; tone: 'warn' | 'bad' }[]; rows: LedgerStepRead[] };
}

/**
 * The actor's page as either source gives it. The node's actor view names
 * every actor of the session by id (`names`), with no tree order or kind, so
 * the actors it names carry their names alone (the page draws them unlaned);
 * a ledger reader's view counts who it sent to and heard from in the tail
 * (`correspondents`), most messages first.
 */
export interface SessionActorRead extends Omit<SessionActorView, 'others'> {
  others: (Pick<TopologyActor, 'name'> & Partial<Pick<TopologyActor, 'lane' | 'kind' | 'instanced'>>)[];
  correspondents?: { sentTo: Correspondent[]; heardFrom: Correspondent[] };
}

/** An actor it exchanged messages with in the tail, and how many. */
export interface Correspondent {
  name: string;
  messages: number;
}

/**
 * What the door refused: by role (the mock's), or, as the node keeps it, the
 * count of all it refused and the role of the last (`last`).
 */
export interface InboxRefused {
  role: string;
  count: number;
  lastAt: Iso;
  /** `count` is every role's and `role` the last refused message's. */
  last?: boolean;
}

/** A message waiting in the inbox. */
export interface InboxMessage {
  seq: number;
  kind: string;
  /** The sending actor; null: from outside (a participant, the kernel). */
  from: string | null;
  speaker?: string;
  /** When it was written. */
  at: Iso;
  /** When it is due, where that is later than now: a scheduled message. */
  dueAt?: Iso;
}

/** A send committed but not yet delivered. */
export interface OutboxPending {
  kind: string;
  /** The addressee; null: the outside. */
  to: string | null;
  /** The step that sent it. */
  step: number;
  /** When it is delivered (a timer). */
  dueAt: Iso;
}
