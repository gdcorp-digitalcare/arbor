// The views the console's pages read: one projection per page, as
// docs/2026-11-08-design-console-views.md names them (§1's conventions: cost in micro-dollars as
// the meter keeps them, instants as ISO strings as the wire carries them, a
// list in its natural order with trouble as a count beside it). The mock and
// the API sources both answer these shapes; a page reads nothing else.
import type { Lane } from '../values/ActorName';
import type { StatusTone } from '../Status';
import type { ActorKind } from '../KindMark';

/** An instant on the wire: ISO 8601. */
export type Iso = string;

/**
 * Which path served a view's read, and so what the next read costs the node
 * (view/ledger and view/activity, console ask S25): `fold` is cheap, `reference`
 * a whole assembly (`cause`: oversized, grades, filtered, open_write,
 * older_head, broken). Absent on a node that does not say, and on the mock.
 */
export interface ServedPath {
  by: 'fold' | 'reference';
  cause?: string;
}

/**
 * A route a verb would call, by its name in the route table (httpapi/server.go),
 * so a page wires the shape before the mutation. Names, not paths: a quoted API
 * path in web/src is checked against the route table by go test ./ui/, and the
 * participant ones must go through @arbor/client.
 */
export type VerbRoute = 'call.answer' | 'agent.unpark' | 'caps.set' | 'sessions.terminate' | 'sessions.archive';

/** The node's word (usecase.SessionHead.state): waiting is running with a call held on a human; closing is on its way to closed. */
export type SessionState = 'running' | 'waiting' | 'idle' | 'parked' | 'closing' | 'closed' | 'archived';

/** live: real traffic; replay: a session an eval made by replaying another's prefix (the wire's `kind`). */
export type SessionKind = 'live' | 'replay';

/**
 * How a closed session ended (domain.Outcome, the `outcome` ledger event): the
 * wire's words. `status` succeeded, failed, cancelled or closed; `reason` the
 * end reason (resolved, transferred, closed_by_client, idle, max_lifetime,
 * terminated, crashed); `summary` the root's own one-line account.
 */
export interface SessionOutcome {
  status: 'succeeded' | 'failed' | 'cancelled' | 'closed' | (string & {});
  reason?: string;
  summary?: string;
}

/** Where the pool stands against its soft and hard lines (domain.BudgetMode, the costs view's `mode`). */
export type BudgetMode = 'normal' | 'conserve' | 'wrap_up' | 'exhausted';
/** What an exhausted session does with a new message (domain.BudgetConfig.OnExhausted): finish runs one last tool-less turn; refuse turns it away at the door. */
export type OnExhausted = 'finish' | 'refuse' | (string & {});

/**
 * One cap on the session or an actor, read against its counter: money (the
 * cost counter, micro-dollars), steps, or an actor's or subtree's allowance
 * (money, scoped to the actor named). `limit` is the hard line, `soft` the
 * conserve line, `wrapUp` the wrap-up line where the budget draws one.
 */
export interface SpendCap {
  kind: 'money' | 'steps' | 'counter' | 'actor' | 'subtree';
  /** A counter cap's counter (the wire's `counter` on a session cap on another counter). */
  counter?: string;
  /** The actor an actor or subtree cap is on. */
  scope?: string;
  limit: number;
  used: number;
  soft?: number;
  wrapUp?: number;
}

/**
 * A retry wake pending on an actor (the wire's `retry`: a provider outage
 * staged a self-addressed wake; the actor is running, between attempts), or,
 * exhausted, the park that spent lifetime.retry_wakes.
 */
export interface ActorRetry {
  /** When the next attempt is due; none once the retries are spent (the wire has no due_at then). */
  at?: Iso;
  attempt: number;
  /** lifetime.retry_wakes: how many attempts it gets. */
  of: number;
  exhausted: boolean;
  /** The cause in plain words. */
  reason: string;
}

/**
 * What the agent says of itself (its projection: domain.AgentProjection, and
 * its state's join): its own status line, what it was made for, its phase,
 * the children it waits on, and what its inbox control turned away.
 */
export interface ActorSays {
  status?: string;
  summary?: string;
  phase?: string;
  waitingOn?: string[];
  /** How many messages its inbox control refused, and the role it last refused. */
  refused?: { count: number; last: string };
}

/** view/overview (docs/2026-11-08-design-console-views.md §5; the card, docs/2026-11-07-design-console-pages.md §3.8.3). */
/**
 * What the session's head draws on every page of the session (SessionHead.tsx):
 * its title, the fact line's values and its state. A child page's view
 * carries these in its own head, so it never reads the overview beside it.
 */
export type SessionHeadFacts = Pick<SessionOverviewView['head'], 'id' | 'label' | 'state' | 'app' | 'release' | 'revision' | 'ingress' | 'partition' | 'placement' | 'opened' | 'elapsed' | 'kind' | 'replayOf' | 'outcome' | 'clockOffset'>;

export interface SessionOverviewView {
  /** When the node read it: the page's "now" for every relative time. */
  asOf: Iso;
  head: {
    id: string;
    /** The caller's name for it (the wire's `external_id`: a session has no name of its own); none: the page names it by its id. */
    label?: string;
    /** The environment's name, the breadcrumb's first crumb. */
    environment: string;
    app: string;
    /** The code release (semver). */
    release: string;
    revision: string;
    ingress: string;
    /** The partition it is in; none: the app's sessions are not partitioned. */
    partition?: { name: string; mode: 'one' | 'many' | 'once' };
    /** Where the placer put it: the placement of `<placement>.<uuid>`, and the store kind. */
    placement: string;
    opened: Iso;
    /** ms since opened (closed: until closed). */
    elapsed: number;
    lastActivity: Iso;
    state: SessionState;
    kind: SessionKind;
    /** A replay's origin: the session it replays and the step its prefix ends at (the wire's forked_from on a replay). */
    /** ms the session's clock runs ahead of the node's (an advanced fork's, replay's or dev session's); none: it runs on the node's. */
    clockOffset?: number;
    replayOf?: { session: string; step: number };
    /** How it ended; null while it is open. */
    outcome?: SessionOutcome | null;
  };
  spend: {
    /** micro-dollars */
    spent: number;
    /** micro-dollars; none: no cap */
    cap?: number;
    /** Spend so far after each step, oldest first, in micro-dollars: the small line under spent of cap. */
    series: number[];
    /** How the loop is behaving because of money. */
    mode: BudgetMode;
    onExhausted: OnExhausted;
    /** Every cap on the session (money, steps) and on its actors, each with what it has used. */
    caps: SpendCap[];
  };
  steps: {
    count: number;
    /** The turn in progress or the last one, and the step it reached. */
    turn?: { actor: string; number: number; step: number };
  };
  /** What is waiting on a human: held calls, failed actors, parks; each with the routes it admits. */
  needsMe: NeedsMeItem[];
  /** Errors in the window (failed turns, refused calls). */
  errors: number;
  participants: {
    identity: string;
    audience: string;
    /** The actor they are joined at. */
    seat: string;
    joinedAt: Iso;
    /** Their last message or call in this session; none: nothing of theirs in the view's tail. */
    lastActiveAt?: Iso;
    /** When they left; none: present. */
    leftAt?: Iso;
    /** Whether their last activity is within the session's live window (the node's; the mock's: under 15 minutes before asOf). */
    active: boolean;
    you?: boolean;
  }[];
  /** The labels a step set, in their declared order. */
  labels: { key: string; value: string }[];
  /** How many evals graded this session (monitors touched it); 0: none; absent: the node's view does not carry it (the quality module's views own it). */
  gradedBy?: number;
  miniTopology: TopologyNode[];
  recentActivity: ActivityItem[];
  /** Absent: the node's view does not carry them (the memory and artifacts modules' views own them). */
  memory?: { notes: number };
  documents?: { count: number };
}

/** The needs someone can act on: a held call the node says is answered already is not one. */
export const waitingOn = <T extends { kind: string; state?: 'waiting' | 'answered' }>(needs: readonly T[]): T[] =>
  needs.filter((n) => !(n.kind === 'held' && n.state === 'answered'));

export type NeedsMeItem =
  | {
    kind: 'held';
    actor: string;
    /** The actor's id as the node names it: an answer names the holder with it, since the node lists an operator no waiting calls to find it in. None on the mock. */
    agent?: string;
    lane?: Lane;
    callId: string;
    call: string;
    /** The call's arguments as recorded. */
    args: Record<string, unknown>;
    /** approval: a tool waiting for a human's yes or no; client: a client tool waiting for its answer. */
    reason: 'approval' | 'client';
    /** The step that holds it; none: the node's held call does not say. */
    step?: number;
    since: Iso;
    /** Whether this caller may answer it. */
    mayAnswer: boolean;
    /**
     * Whether an answer to it was taken and the agent has not yet consumed it
     * (the node serves it on held needs once it does; absent is `waiting`). An
     * answered need shows `ANSWERED_WORDS` in place of its verbs and is not
     * counted as waiting on anyone.
     */
    state?: 'waiting' | 'answered';
    /**
     * The JSON Schema of the answer: the client tool's declared result (or an
     * approval's), so the answer drawer checks the operator's answer as they
     * type. The view must carry it (docs/2026-11-08-design-console-views.md §5 view/overview,
     * an addition to its held call: the tool's declared params and result).
     */
    schema?: Record<string, unknown>;
    /** When it times out unanswered. */
    expiresAt?: Iso;
    /** What the tool asked, in its own words (the call's held prompt): the sentence the approver needs. */
    prompt?: string;
    /**
     * An approval the runtime asks, not the tool: the call was in flight when
     * its node restarted and whether it took effect is unknown (`prompt` says
     * so). Answered run it again (approved), leave it (denied), or with its
     * result when the person knows it already ran (`{result}`, no approved).
     */
    interrupted?: true;
    /** Who it waits on, in words: `role gm`, `participant p1`, `the operators`. */
    to?: string;
    /**
     * A connection's hold (docs/console-handoff.md "Connections, N3"): the
     * declared connection the call waits on a person to connect. The console
     * never answers it: Connect opens `url`, the node's callback answers the
     * call itself; Decline fails it through the answer route.
     */
    connection?: string;
    /** The authorize link (valid ten minutes from `since`); none: this reader may not answer, so no Connect. */
    url?: string;
    /** Whose connection it is, from `to`: a participant's, a partition's (a role), the app's (the operators). */
    holder?: 'participant' | 'partition' | 'app';
    routes: { answer: VerbRoute };
  }
  | {
    kind: 'failed';
    actor: string;
    /** The actor's id as the node names it; none on the mock. */
    agent?: string;
    lane?: Lane;
    step: number;
    reason: string;
    at: Iso;
  }
  | {
    kind: 'park';
    actor: string;
    /** The actor's id as the node names it; none on the mock. */
    agent?: string;
    lane?: Lane;
    /** cap exhausted, retries out, on_exhausted */
    reason: string;
    since: Iso;
    routes: { unpark: VerbRoute; caps: VerbRoute };
  };

/**
 * Who an actor acts for, fixed at its creation (docs/2026-11-10-design-connections.md §1,
 * the handoff's "Principals"): the app, or a participant of the session (a
 * bound actor: its calls use that person's connections, its replies are for
 * them). `name` is the participant's name from the session's participants,
 * when the view carries them (never the subject: the actor's row has none).
 */
export type ActorPrincipal = { kind: 'app' } | { kind: 'participant'; participant: string; name?: string };

export interface TopologyNode {
  name: string;
  lane: Lane;
  /** The state's tone, as Status draws it. */
  tone: StatusTone;
  /** The state in words. */
  state: string;
  /** micro-dollars, its own steps */
  own: number;
  /** micro-dollars, its own and its children's */
  inclusive: number;
  /** The step the actor was spawned at; none: unknown. */
  firstStep?: number;
  /** What kind of actor it is: a plain actor, an agent (an LLM loop), a relay, an A2A actor. */
  kind: ActorKind;
  /** Declared with instances, one per key. */
  instanced: boolean;
  /** Its newest step and when, in the view's tail only (the node's `last`). */
  lastStep?: number;
  lastAt?: Iso;
  /** When its last turn ran, from the whole ledger: what it says where its steps are older than the tail. */
  lastTurnAt?: Iso;
  /** The parent's name; none: a root. */
  parent?: string;
  /** A retry pending (or spent); none: nothing to retry. */
  retry?: ActorRetry;
  /** What the agent says of itself; none: it says nothing (a plain actor). */
  says?: ActorSays;
  /** Who it acts for; none: the view does not say (the app's, as every actor before principals). */
  principal?: ActorPrincipal;
}

/** One line of the ledger's tail across actors (the fixture's ACTIVITY shape). */
export interface ActivityItem {
  /** A step row's step across the session; none: the row is not a step's (a message, an outbox entry). */
  step?: number;
  /** The row's ledger position (the node's `pos`); none in the mock. */
  pos?: number;
  at: Iso;
  actor: string;
  lane: Lane;
  head: string;
  detail: string;
  held?: boolean;
  bad?: boolean;
}

/**
 * The routes the overview's verbs call, by name, with what each is:
 *   call.answer         POST   /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}  (through @arbor/client: session.answer)
 *   agent.unpark        POST   /v1/apps/{app}/sessions/{id}/agents/{agent}/unpark           (an operator's)
 *   caps.set            PUT    /v1/apps/{app}/sessions/{id}/caps                            (an operator's)
 *   sessions.terminate  DELETE /v1/apps/{app}/sessions/{id}                                 (through @arbor/client: session.close)
 *   sessions.archive    POST   /v1/admin/sessions/{id}/archive                   (an operator's)
 */
export const OVERVIEW_ROUTES = {
  answer: 'call.answer',
  unpark: 'agent.unpark',
  caps: 'caps.set',
  terminate: 'sessions.terminate',
  archive: 'sessions.archive',
} as const satisfies Record<string, VerbRoute>;
