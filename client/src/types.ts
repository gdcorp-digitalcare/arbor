// The client's own shapes: what a participant's app reads and writes. Field
// names are camelCase; the wire's snake_case stays in wire.ts.

import type { ArborError, ErrorDetail } from './errors.js';
import type { TokenSource } from './http.js';

export interface ConnectOptions {
  /** the node's base URL: https://myarbor.com (the API is at /v1 under it); '' is the page's own origin (a UI the node serves) */
  url: string;
  /** the caller's bearer token; none for an anonymous caller */
  token?: TokenSource;
  /** fetch to use (tests, a server's own); the global one otherwise */
  fetch?: typeof fetch;
  /** the contract hash the app's package was generated from, sent on open (X-Arbor-Contract) */
  contract?: string;
  /** the wait between reconnects of a follow; a timer otherwise */
  sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
  /** how a follow reconnects a stream that ended (dropped or ended cleanly, both a cut): attempts in a row with nothing delivered, and the backoff's bounds (defaults 8, 250 ms, 8 s) */
  reconnect?: { attempts?: number; minDelayMs?: number; maxDelayMs?: number };
  /**
   * How a write the client keys (a send, a client event, an open, a partition send, an artifact write)
   * repeats itself when it cannot tell whether it applied: attempts in all (default 3), the wait before
   * the second (default 250 ms, doubling) and its bound (default 2 s). The wait is `sleep`.
   */
  retry?: { attempts?: number; minDelayMs?: number; maxDelayMs?: number };
}

export interface OpenOptions {
  /** the app's inputs (the bundle's `inputs`) */
  inputs?: Record<string, unknown>;
  labels?: Record<string, string>;
  /**
   * the caller's own key for the session: opening again with it answers the same session, to the caller who
   * opened it (and to an operator or a service holding `sessions:read_all`); anyone else is refused `conflict.duplicate`. An anonymous caller's is the
   * only thing that identifies them once their session token (24 hours) has expired: random (a UUID), kept by
   * the client, at least 32 characters, never a business key (shorter is `req.invalid.params`, field
   * `external_id`). An id starting `key:`, `a2a:` or `schedule:` is reserved and refused.
   */
  externalId?: string;
  /**
   * The open's Idempotency-Key (one is minted per call when none is given): a repeat of an open that
   * applied, its reply lost, answers the session the first one made (`existing`). With no externalId the node
   * derives the session's from the key, so it shows as `key:…`.
   */
  idempotencyKey?: string;
  /** the ingress the session comes through, by name (docs/2026-10-23-design-ingress.md §3.2); default latest */
  ingress?: string;
  /** the root the session talks to, by name (docs/2026-11-06-design-exposure.md D3): one the app exposes; default the first it exposes */
  root?: string;
  /** the session's budget in micro-dollars (0: the app's default) */
  budgetMicros?: number;
  /** the session's steps cap over the app's (docs/model.md §2.7): its entry root is told at cap, its actors held past the grace */
  steps?: { cap?: number; grace?: number };
  signal?: AbortSignal;
}

/** Something the node did not refuse but says (a contract_drift). */
export interface Warning {
  code: string;
  reason: string;
  details: ErrorDetail[];
}

export interface Participant {
  id: string;
  role: string;
  subject: string;
  audience: string;
  name?: string;
  joinedAt: string;
  leftAt?: string;
}

/** An instanced root's row: one per participant, role or label value. */
export interface RootInstance {
  key: string;
  id: string;
  status: string;
}

/** The caller's own view of a session: who they are in it, what they may do, and how they could join. */
export interface CallerView {
  participant?: { id: string; role: string };
  may: { post: boolean; tail: boolean; grant: boolean };
  join: { role: string; how: string }[];
  /** per instanced root, the key of the instance the caller reaches by its name (none: it reaches none) */
  instances: Record<string, string>;
}

/** What admits a caller to a role: an audience, or an attribute of the identity with the value it must carry. */
export type Admit = string | { attr: string; value: string };

/** A role of the session: how many may hold it, how one comes to (self-join or invitation), and who it admits. */
export interface Role {
  max: number;
  principal: boolean;
  join: 'self' | 'invite' | (string & {});
  admits: Admit[];
}

/** An actor of the session as the caller may see it: a root, an instanced root's row, a child it spawned. */
export interface Actor {
  id: string;
  /** the actor that spawned it; none for a root */
  parentId?: string;
  /** the definition's agent name (`whisper`) */
  definition: string;
  definitionUrn: string;
  /** a child's short name; a root's is its definition's */
  name?: string;
  /** an instanced root's key (`p2`) */
  instanceKey?: string;
  status: 'initializing' | 'running' | 'parked' | 'closing' | 'closed' | (string & {});
  phase?: string;
  /** the modules it declares: `http` exposes a root to the session's callers */
  modules: string[];
  /** what a child was asked to do */
  summary?: string;
  /** what it shows of itself (its behavior's projection) */
  projection?: unknown;
  createdAt: string;
  closedAt?: string;
}

/** The row a root's name reaches for the caller (an instanced root's: the caller's own instance). */
export interface RootTarget {
  name: string;
  /** the root's route mode: singleton, participant, role or label:<key> */
  instance: string;
  /** the caller's key (an instanced root's); none for a singleton */
  key?: string;
  actor: Actor;
}

/** A session as the caller reads it. */
export interface SessionView {
  id: string;
  app: string;
  status: string;
  /** present only for the session's opener, operators and services holding `sessions:read_all`: another participant reads the session without it */
  externalId?: string;
  labels: Record<string, string>;
  /** the ingress the session was opened through (none: an operator's explicit open) */
  ingress?: string;
  createdAt: string;
  closedAt?: string;
  /** the entry root's name */
  entry?: string;
  /** the singleton roots' ids, by name */
  roots: Record<string, string>;
  instances: Record<string, RootInstance[]>;
  participants: Participant[];
  me: CallerView;
  /** every role, joined with what admits to it */
  roles: Record<string, Role>;
  /** the actors the caller may see */
  actors: Actor[];
  /** the app's partition the session is in (none: the app declares none) */
  partition?: string;
  /** the partition's mode: many, one or once (docs/model.md §2.1) */
  partitionMode?: PartitionMode;
  /** the session that continues this one, once it ended naming one (docs/model.md §2.1 "The successor") */
  successor?: string;
  /** the session this one continues */
  predecessor?: string;
}

/** How a partition's sessions run: many (any number, every post opens one), one (at most one running), once (one session ever). */
export type PartitionMode = 'many' | 'one' | 'once' | (string & {});

/** What a post to a partition takes: the message's artifacts, and what an open takes when the post opens a session. */
export interface PartitionSendOptions {
  /** the session's stored artifacts the message references (a session the post opens has none yet) */
  artifacts?: string[];
  /** the app's inputs for an open (the partition input is the address) */
  inputs?: Record<string, unknown>;
  labels?: Record<string, string>;
  /** the steps cap of a session the post opens, over the app's (docs/model.md §2.7); a post that reaches a running session ignores it */
  steps?: { cap?: number; grace?: number };
  /** the ingress the post comes through, by name; default latest */
  ingress?: string;
  /** the root the post goes to, by name (a running session's revision must have it, else conflict.partition_root); required: the path always names it */
  root: string;
  /** the post's Idempotency-Key (one is minted per call when none is given): one key, one session, one message, in every partition mode */
  idempotencyKey?: string;
  signal?: AbortSignal;
}

/** A partition as the node answers it: its mode, the running session a post reaches, and its counts. */
export interface PartitionState {
  app: string;
  partition: string;
  mode: PartitionMode;
  /** the running session a post reaches (the newest, under many); absent when none runs */
  runningSession?: string;
  /** the revision the running session runs, and the roots it exposes (a post to another is refused) */
  runningRevision?: number;
  roots?: string[];
  sessions: number;
  /** the sessions that ended (closing, closed, archived) */
  ended: number;
}

/** Who a call waits on: a participant, anyone in a role, or the operators. */
export interface CallAddressee {
  participant?: string;
  role?: string;
  operators?: boolean;
}

/** A call a root holds open until someone answers it: an approval, a client tool, external work. */
export interface WaitingCall {
  callId: string;
  tool: string;
  reason: 'approval' | 'client' | 'external' | (string & {});
  /** the id of the root (or exposed actor) holding the call */
  from: string;
  /** its name, when it is a root the session handle knows */
  root?: string;
  /** the call's arguments: present only for a caller who may answer it */
  arguments?: unknown;
  prompt?: string;
  /**
   * an approval asking whether to run again a call that was in flight when the node restarted
   * (its tool's interrupted setting is ask): answer `{ approved }`, or `{ result }` (null when not
   * known) if it had already completed
   */
  interrupted?: boolean;
  to?: CallAddressee;
  params?: unknown;
  correlation?: string;
  requestedAt?: string;
  expiresAt?: string;
}

/** An answer to a waiting call: a client tool's result or error, or an approval (an interrupted call's also its result). */
export type Answer =
  | { result: unknown; token?: string }
  | { error: string; token?: string }
  | { approved: boolean; note?: string };

export interface Posted {
  messageId: string;
  seq: number;
  /** the id of the actor the message reached */
  to: string;
  /** true when the node had stored the message already, under the same key: this call's answer is the first attempt's */
  repeated?: boolean;
}

/**
 * A message of the session as its sender (or an operator) reads it. A reply answers the message
 * when it is the root's first final reply past `consumedPos`, the position of the step that
 * consumed the message: never a reply of a turn that was already running when it was sent.
 */
export interface MessageRead {
  messageId: string;
  seq: number;
  /** the id of the actor it was sent to */
  to: string;
  kind: string;
  at: string;
  /** the position of the step that consumed it; undefined until a turn has */
  consumedPos?: number;
  /** true when its sender took it back instead of a turn consuming it */
  withdrawn?: boolean;
}

export interface Answered {
  messageId: string;
  seq: number;
}

/** One entry of the outbox: what a root sent out, what was posted to it, or a fact of the session. */
export interface OutboxEntry {
  pos: number;
  entry: 'emitted' | 'posted' | 'fact' | (string & {});
  /** an emitted entry's sender */
  from?: string;
  /** a posted entry's recipient */
  to?: string;
  /** the sender's or recipient's root name, when known */
  root?: string;
  kind: string;
  payload: unknown;
  /** an addressed entry's audience: participant:<id> or role:<role> */
  for?: string;
  at: string;
  /** a posted entry's speaker: who spoke, the server's (the payload carries no copy) */
  speaker?: { participant: string; role: string };
  /** a posted entry's message id: what `session.message(id)` reads it by */
  messageId?: string;
}

export interface OutboxPage {
  entries: OutboxEntry[];
  /** the position to read on from */
  next: number;
  /** the page was full: there may be more */
  more: boolean;
}

export interface FollowOptions {
  /** follow one root by name (its tail); the whole outbox otherwise */
  root?: string;
  /** where to start: an outbox position, or a root tail's last id ({pos}-0); the start otherwise */
  from?: number | string;
  /** how often the node looks for new entries, in ms (50 to 5000; the node's default otherwise): the whole outbox's follow only */
  pollMs?: number;
  signal?: AbortSignal;
}

export interface LedgerFollowOptions {
  /** where to start: a ledger position, the start otherwise */
  from?: number | string;
  /** how often the node looks for new rows, in ms (50 to 5000; the node's default otherwise) */
  pollMs?: number;
  signal?: AbortSignal;
}

/** One row of the session's ledger (the node's own snake_case row, `payload` as written). */
export interface LedgerEntry {
  pos: number;
  entry: string;
  kind: string;
  from_agent?: string;
  to_agent?: string;
  seq?: number;
  payload: unknown;
  at: string;
  epoch?: number;
  /** set when `entry` is "step": the committed step itself (`agent_id`, `epoch`, `step`, `pos`, `entries`, `final`, `cost`, …), at the row's position */
  step?: object;
  fork_point?: boolean;
  speaker?: { participant: string; role: string };
}

/** What followLedger() yields: the node's frames of a ledger follow. */
export type LedgerFrame =
  /** the session row, again whenever its status or participants change */
  | { type: 'session'; session: Record<string, unknown> }
  /** an actor's row, again whenever it changes in what an observer cares about */
  | { type: 'agent'; agent: Record<string, unknown> }
  /** one ledger row, at its position (the resume cursor); a committed step is the `entry.step` of its "step" row, sent nowhere else */
  | { type: 'ledger'; pos: number; entry: LedgerEntry }
  /** streamed text of an exposed agent, from now on */
  | { type: 'delta'; from?: string; epoch?: number; text: string };

/** The session's end, as the entry root records it. */
export interface Outcome {
  status?: string;
  end_reason?: string;
  summary?: string;
  artifacts?: string[];
}

/** What follow() yields. */
export type Frame =
  /** something a root sent out (a reply, a status, an app's own kind) */
  | { type: 'message'; pos: number; from?: string; root?: string; kind: string; payload: unknown; for?: string; at?: string }
  /** a message posted to a root from outside (a user message, a client event) */
  | { type: 'posted'; pos: number; to?: string; root?: string; kind: string; payload: unknown; at?: string; speaker?: { participant: string; role: string }; messageId?: string }
  /** a fact of the session: a participant joined, left, was identified */
  | { type: 'fact'; pos: number; kind: string; payload: unknown; at?: string }
  /** a call waits on an answer */
  | { type: 'call_waiting'; pos: number; from?: string; root?: string; call: WaitingCall; at?: string }
  /** a call shown waiting is settled: `settled` is approved, denied, answered or timed_out */
  | { type: 'call_settled'; pos: number; from?: string; root?: string; callId: string; tool: string; reason: string; settled: string; at?: string }
  /** the session's outcome */
  | { type: 'outcome'; pos: number; from?: string; root?: string; outcome: Outcome; at?: string }
  /** streamed text of a reply being written; `reply` groups the deltas of one reply */
  | { type: 'delta'; from?: string; root?: string; text: string; reply?: string }
  /** a running tool's progress */
  | { type: 'tool_progress'; from?: string; root?: string; callId: string; tool: string; text: string }
  /** the stream no longer holds what came after the cursor; it resumes at first */
  | { type: 'gap'; first: string }
  /** a client tool's answer could not be delivered */
  | { type: 'tool_error'; callId: string; tool: string; error: ArborError };

/** A client tool's handler: its arguments in, its result out (a throw answers with the error). */
// args are the tool's own (any here; the generated package types them)
export type ToolHandler = (args: any, call: WaitingCall) => unknown | Promise<unknown>;

export interface Me {
  subject: string;
  audience: string;
  scopes: string[];
  /**
   * The caller's display name: a development token minted with a name, a managed identity's (its row's, as in
   * `identity.name`). For display only; absent when the identity has none.
   */
  name?: string;
  /** The token's partition claim: the one partition the caller stands in (a BFF bound it when it minted the token); absent for none. */
  partition?: string;
  /**
   * The caller's own attributes, each with its values (`{ groups: ['rpg-dm', 'players'] }`): the values an app's roles
   * admit on. Always present, `{}` when the caller has none. A managed identity's are its row's stored strings split
   * into their values, so it has both this and `identity.attributes`; a caller with no directory row has this alone.
   */
  attributes: Record<string, string[]>;
  /** A managed identity's own directory row: its name and its attributes as the stored strings (`'rpg-dm, players'`). Absent for a caller with no row. */
  identity?: { name: string; attributes: Record<string, string> };
  /** An outside identity's issuer URL (the node's `--identity-issuer`): where the token was signed in. Absent for the node's own callers. */
  issuer?: string;
  /** The apps an outside identity's token names (its `aud`). Absent for the node's own callers. */
  apps?: string[];
  /** The node runs in development mode (--dev): an operator may mint a participant's token there. Absent otherwise. */
  dev?: boolean;
  /** The node runs the identities plane (--auth users): invites answer. Absent otherwise. */
  users?: boolean;
}

export interface Redeemed {
  token: string;
  identity: { subject: string; name: string; audience: string; attributes: Record<string, string> };
}

/** A resource module the node offers: the actions it adds and the views it shows. */
export interface ModuleInfo {
  name: string;
  actions: { name: string; description?: string }[];
  views: { name: string; title?: string; kind: string; route?: string; columns?: string[] }[];
}

/** Who holds a connection's authorization (docs/2026-11-10-design-connections.md §2). */
export type ConnectionHolder = 'participant' | 'app' | 'partition';

/**
 * A connection the app declares (`uses.connections`): its recipe, who holds it (in order: the first
 * with a live token is used), the scopes it asks for, the role that authorizes a partition's. What a
 * front end renders its connect buttons from, before any call holds.
 */
export interface DeclaredConnection {
  name: string;
  provider: string;
  as: ConnectionHolder[];
  scopes: string[];
  role?: string;
}

/**
 * A declared connection as its holder stands (`GET /v1/apps/{app}/connections`): connected or not,
 * the scopes granted, when obtained and expiring, whether it expired (authorize again), whether a
 * refresh token is held (the node renews the token itself). Never a token.
 */
export interface ConnectionStatus {
  name: string;
  provider: string;
  /** the holder kind as the node names it (`participant`, `app`, `partition`), or a holder's own spelling */
  holder: string;
  connected: boolean;
  scopes: string[];
  obtainedAt?: string;
  expiresAt?: string;
  expired: boolean;
  /** whether a refresh token is held (never the token); absent from a node that does not say */
  refresh?: boolean;
}

/** Where the person goes to connect: the provider's URL, good once until expiresAt. */
export interface ConnectionAuthorization {
  url: string;
  expiresAt: string;
}

export interface Capabilities {
  /** each feature the node turns on, and the coarse scope that gates it ('': not scope-gated) */
  capabilities: Record<string, { scope: string; enabled: boolean }>;
  auth: {
    chain: string[];
    tiers: string[];
    audiences: string[];
    /** The outside issuer's URL when the node trusts one (`--identity-issuer`; the chain then holds `oidc`, the tiers `enterprise`); absent otherwise. */
    issuer?: string;
    /**
     * The page a person signs in at, when the deployment offers one: a page a client may open; the node never redirects
     * to it and never adds a return address. Absent: this deployment offers no sign-in page.
     */
    sign_in?: { url: string };
  };
  modules: ModuleInfo[];
}

/** A stored blob of the session. */
export interface StoredArtifact {
  ref: string;
  mime: string;
  bytes: number;
}

/** One version of a named artifact (the artifacts module). */
export interface ArtifactVersion {
  kind: string;
  name: string;
  scope: string;
  partition?: string;
  version: number;
  ref?: string;
  bytes: number;
  mime?: string;
  yours?: boolean;
  created_by: string;
  posted_by?: string;
  by_you?: boolean;
  by_role?: string;
  session_id?: string;
  patch?: unknown;
  created_at: string;
  deleted?: boolean;
}

export interface ArtifactWrite {
  artifact: ArtifactVersion;
  unchanged?: boolean;
  replayed?: boolean;
  changed?: string[];
  more_changed?: number;
}

export interface SearchHit {
  source: string;
  ref: string;
  section?: string;
  snippet: string;
  score: number;
}

/** Which scope a module route reads: a session's, a partition's, or the app's (neither). */
export interface ScopeOptions {
  session?: string;
  partition?: string;
  signal?: AbortSignal;
}
