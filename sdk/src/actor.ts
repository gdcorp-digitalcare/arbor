// Actors: the base unit (docs/core-model.md "An agent is an actor",
// docs/2026-10-04-design-kernel.md §9). An actor is a function over its state and a
// batch of messages; an agent is an actor whose function is the model loop.
//
//   export const counter = actor('counter', {
//     state: { n: 0 },
//     receive(ctx, batch) {
//       ctx.state.n += batch.length;
//       ctx.emit('count', { n: ctx.state.n });
//     },
//   });

import { defineActor, type InstanceMode, type PrincipalDecl } from './agent';
import type { Describe } from './describe';
import type { ArtifactsExt, ArtifactsOptions } from './modules/artifacts';
import type { ClientEventsConfig, WakeArg, WiretapOptions } from './modules/host';
import type { LabelDecl } from './modules/labels';
import type { Memory } from './modules/memory';
import type { ModuleHandle } from './modules/resources';
import type { SubagentTemplate, SubagentsExt } from './modules/subagents';
import type { ParticipantInfo } from './participants';
import type { ConnectionStatus, ConnectionsApi, DeclaredConnection } from './connections';
import type { RelaySpec } from './relay';
import type { A2ATaskOptions, A2ATaskSpec, TaskExt } from './a2a';
import type { AgentRef, CapReached, Duration, EmitOptions, InboxInfo, InstanceInfo, Json, JsonObject, JsonResult, KnownKind, LogLevel, Module, Outcome, PayloadOf, RefuseOptions, SessionInfo, Principal } from './types';

/**
 * An actor's address: its id. An actor sends only to addresses it holds (its own, its parent's, its
 * children's, any granted to it, and a root the bundle's `peers` lets it reach, also by name).
 */
export type Address = string;

/**
 * What `ctx.subscribe` watches: an address this actor holds, or one of the binding sources by kind.
 * The definition, forest and session sources need `@session` (the supervisor's).
 */
export type SubscribeSource =
  | Address
  | { readonly actor: Address; readonly descendants?: boolean }
  | { readonly definition: string | AgentRef; readonly descendants?: boolean }
  | { readonly forest: true; readonly descendants?: boolean }
  | { readonly session: true };

/**
 * Who a message came from (docs/core-model.md "Identity and access"): another actor (`actor`, its
 * address), a participant of the session (`participant`: its id, with the role it holds), or the
 * outside (`outside`: the client edge with no participant, an operator, or the kernel's own: a boot, a
 * terminate, a timer the actor did not set).
 */
export interface Sender {
  readonly principal: 'actor' | 'participant' | 'outside';
  /** The sending actor's address, for `actor`. */
  readonly actor?: Address;
  /** The sending actor's definition, for `actor`, where the host gives it (a relay's batch). */
  readonly definition?: string;
  /** The participant id, for `participant`. */
  readonly participant?: string;
  /** The participant's role, for `participant`. */
  readonly role?: string;
}

/** One message of a batch, as an actor sees it. */
export interface ActorMessage<T = Json> {
  /** The message's id. */
  readonly id: string;
  /** Its inbox sequence; 0 for a synthetic message. */
  readonly seq: number;
  /** What it is: `boot`, `terminate`, `user_msg`, `child_report`, a timer's type, an app's own type. */
  readonly type: string;
  readonly body: T;
  /** The sending actor's address; '' when it came from outside. */
  readonly from: Address;
  /** The principal it came from. */
  readonly sender: Sender;
  /** When it was due (RFC 3339). */
  readonly at: string;
  /**
   * The binding that brought it, for a delivered entry (docs/2026-10-04-design-kernel.md §5): made by a `spawn`
   * (a child's report), the `definition` (`.wiretap()`), or a `behavior` (`ctx.subscribe`); the
   * entry was an `outbox` entry or an `event` the source emitted (what a source heard is its `heard`
   * entry: `{type, from, sender, body}`). Absent for a message someone sent.
   */
  readonly via?: Via;
}

/** How a delivered message came: its binding's maker, the kind of entry, the source's depth and definition. */
export interface Via {
  readonly made: 'spawn' | 'definition' | 'behavior';
  readonly entry: 'outbox' | 'event';
  /** The entry's session ledger position. */
  readonly pos?: number;
  /** How far below the watched actor the source is (0: the actor itself). */
  readonly depth?: number;
  /** The source's definition URN. */
  readonly sourceUrn?: string;
}

/** One entry of the actor's own ledger (docs/2026-10-04-design-kernel.md §2 "The ledger reader"). */
export interface LedgerEntry {
  /** The actor's own index, from 1. */
  readonly index: number;
  /** A message it consumed, a step's own record, or something it sent. */
  readonly kind: 'received' | 'recorded' | 'sent';
  /** The message's type, the outbox entry's or event's type, or `step`. */
  readonly type: string;
  readonly body: Json;
  readonly from: string;
  readonly to: string;
  /** When it was written (RFC 3339). */
  readonly at: string;
  /** The claim and step that committed it. */
  readonly epoch: number;
  readonly step: number;
}

/** The actor's own ledger, read from any index. Iterate with `for await`. */
export interface LedgerReader {
  /** The index of the newest entry; 0 when there is none. */
  head(): Promise<number>;
  /** Forward from `index` (inclusive; default 1) to the head. */
  from(index?: number): AsyncIterable<LedgerEntry>;
  /** Backward from `index` (inclusive; default the head) to 1. */
  back(index?: number): AsyncIterable<LedgerEntry>;
}

/** What `ctx.send` returns: the message's id, which `ctx.withdraw` takes back while it is pending. */
export type MessageHandle = string;

/** What `ctx.withdraw` did: true when the message left the inbox with this step. */
export interface Withdrawal {
  readonly withdrawn: boolean;
}

/** `ctx.send`'s options: when the addressee receives it. A message to oneself later is a timer. */
/** A recorded call's options (`ctx.call`). */
export interface CallOptions {
  /** What the call counts on the meter, by counter: whole numbers, checked against the caps before it runs. */
  meter?: Record<string, number>;
}

/** What a recorded call's `fn` is handed (`ctx.call(name, fn)`). */
export interface RecordedCall {
  /** The call's idempotency key: the same on a resumed turn over the same batch, another for the next call of the name. */
  readonly idempotencyKey: string;
  /**
   * `ctx.use`, bound to this call: a module call made through it is committed with this recorded call
   * whatever else is in flight. Use it, not `ctx.use`, when recorded calls overlap
   * (`Promise.all([ctx.call('a', (c) => c.use('x').call(...)), ctx.call('b', ...)])`).
   */
  use(name: string): ModuleHandle;
}

export interface SendOptions {
  /** An instant (a Date or an RFC 3339 string). */
  at?: Date | string;
  /** A delay from now (`'5m'`, or milliseconds). */
  in?: Duration;
}

export type { EmitOptions } from './types';

/** `ctx.spawn`'s options. */
export interface ActorSpawnOptions {
  /** A short handle among this actor's children (lowercase letters, digits, `-`, `_`); default `<definition>-<n>`. */
  name?: string;
  /** One line saying what the child is for. */
  summary?: string;
  /** Addresses this actor holds that the child holds too (a sibling's, a peer group's). */
  addresses?: Address[];
  /**
   * Who the child acts for (docs/2026-11-10-design-connections.md §1): `'app'`, or a present participant's id
   * (`'p2'`); default this actor's own principal. A participant who is not present throws
   * (`req.invalid.params`).
   */
  for?: string;
  /** The types of the child's outbox this actor wants delivered; default: its replies and its closing report. */
  wants?: string[];
  /**
   * The child speaks to the clients itself: its replies and emits go to its own outbox for whoever
   * listens to the session (its parent gets the types it `wants`), and its tokens stream to them, as a
   * root's do. It is exposed on this actor's surface (its stream's). Default false (the child's
   * replies are reports to this actor alone), but a relay's: a relay is a place people talk, so a
   * spawned one is exposed unless this says `false`.
   */
  expose?: boolean;
}

/** What `ctx.spawn` returns: the child's address (its id) and its name. */
export interface ChildHandle {
  readonly id: Address;
  readonly name: string;
}

/** The actor itself, as its ctx describes it. */
export interface ActorInfo {
  readonly id: Address;
  readonly urn: string;
  readonly name: string;
  /** Empty for a root. */
  readonly parentId: string;
  readonly status: string;
  /**
   * The inbox control as of this point in the step (docs/model.md §2.2 "The inbox control"): the
   * roles whose user messages this actor does not take, a `refuse` or an `accept` made earlier in the
   * same step reflected; `refuse` is empty when it accepts everyone. The platform keeps it beside the
   * actor's state, never in `ctx.state`.
   */
  readonly inbox: InboxInfo;
}

/**
 * The context an actor's receive gets. Nothing is ambient in the sandbox: this object is the whole
 * platform API. Capabilities the definition declares (`.artifacts()`, `.subagents()`) add their
 * members (`ctx.artifacts`, `ctx.subagents`).
 */
export interface ActorCtx<S extends JsonObject = JsonObject> {
  /** The actor's state: a plain object; whatever it holds when receive returns is committed with the step. */
  state: S;
  /** This actor's address. */
  readonly self: Address;
  /** The parent's address; undefined for a root. */
  readonly parent: Address | undefined;
  readonly actor: ActorInfo;
  /** Who this actor acts for, fixed on its row at creation (docs/2026-11-10-design-connections.md §1). */
  readonly principal: Principal;
  /**
   * Ask for a declared connection ahead of any call (docs/2026-11-10-design-connections.md §6): resolves with its
   * status when this actor's holder has a live token. When it has none, a receive has no call to hold:
   * it throws a `ConnectionNeeded` (`isConnectionNeeded`) carrying the `url` the holder opens; tell
   * them, and the next message after they connect finds the token. An actor acting for the app asking
   * for a participant's connection throws `auth.forbidden.connection_principal`.
   */
  needConnection(name: DeclaredConnection): Promise<ConnectionStatus>;
  /** How the declared connections stand for this actor: `status(name)`, never a token. */
  readonly connections: ConnectionsApi;
  readonly session: SessionInfo;
  /** The session's present participants. */
  readonly participants: readonly ParticipantInfo[];
  /** The actor's own ledger. */
  readonly ledger: LedgerReader;
  /**
   * Send to an address this actor holds: an actor id, or a root this actor may reach by the bundle's
   * `peers` (docs/model.md §2.1). A root is named by its definition or its name for a singleton
   * (`bot`), as `'assistant[p2]'` for an instanced root's open instance of that key (none open throws
   * `conflict.not_addressable`: a send never opens an instance), or as `'assistant[*]'` for every open
   * instance: one send each, in creation order, and none when there are none. A send to one it does
   * not hold throws (`conflict.not_addressable`).
   *
   * Returns the message's id: a handle this actor may keep (in `ctx.state`) and hand to
   * `ctx.withdraw` while the message is pending, for a send to itself (a timer). A send to every
   * instance (`'assistant[*]'`) is several messages and returns `''`.
   */
  send(to: Address | AgentRef, type: string, body?: JsonResult, opts?: SendOptions): MessageHandle;
  /**
   * Take back a message this actor sent itself that is still pending (a timer not yet received),
   * by the handle `send` returned: it leaves the inbox with this step's commit and is never
   * delivered (docs/core-model.md "What a step commits"). `{ withdrawn: true }` when it did;
   * `{ withdrawn: false }` when there was nothing to take back (received already, withdrawn
   * already, a message to another actor, an unknown handle), which is no error, so a step that is
   * run again repeats it. A send to itself staged earlier in the same step is unstaged. A debounce:
   * each message withdraws the wake the last one set and sets a fresh one.
   */
  withdraw(handle: MessageHandle): Withdrawal;
  /**
   * The open instances of an instanced root this actor reaches by a peer edge, `{ id, key }` in
   * creation order: the members `send('<definition>[*]', ...)` reaches, for a behavior that chooses.
   * A root it holds no edge to throws (`conflict.not_addressable`).
   */
  instances(definition: string | AgentRef): Promise<InstanceInfo[]>;
  /** Emit to this actor's own outbox: whoever listens (its parent, the clients) receives it. */
  emit(type: string, body?: JsonResult, opts?: EmitOptions): void;
  /**
   * A recorded call: runs `fn`, commits its result as a step, and returns it. When an unfinished turn
   * is resumed (the node crashed after the call, or a cap's stop cut the turn there and was raised),
   * it returns the recorded result without running `fn` again. A call that crosses a cap's stop
   * does not return: the handler ends there, with nothing to catch, until the turn resumes. Record what is expensive, must not repeat, or must survive a crash. Calls are matched by
   * name in the order they are made: give calls made together distinct names.
   *
   * `opts.meter` declares what the call counts on the kernel's meter (`{ api_calls: 1 }`): before
   * `fn` runs, a cap that refuses one of those counters refuses the call (it throws
   * `conflict.cap_refused`); after, the counts are added with the recorded result.
   *
   * `fn` is handed the call's key (`{ idempotencyKey }`, as a tool handler's `ctx.idempotencyKey`):
   * built on the host from this actor, the batch's first message and the call's name and
   * occurrence, the same when the turn is resumed over the same batch, another for the next call of
   * the name and in a fork. Hand it to what you change outside (`headers: { 'Idempotency-Key': key }`);
   * a module call inside `fn` is already idempotent on it followed by its number.
   */
  call<T extends JsonResult | void>(name: string, fn: (call: RecordedCall) => T | Promise<T>, opts?: CallOptions): Promise<T>;
  /** Create a child from a definition in this bundle; this actor holds its address at once. */
  spawn(definition: string | AgentRef, input?: JsonResult, opts?: ActorSpawnOptions): ChildHandle;
  /**
   * Close a child of this actor and its whole subtree, committed with the step (the agent's `close`
   * tool, for an actor): its address, the handle `spawn` returned, or its name. A child already
   * closed is no error; an address that is not this actor's child is refused (`conflict.not_addressable`).
   */
  close(child: Address | ChildHandle): void;
  /**
   * Receive the outbox entries of `source`, of `types` (default: all), from now on. A source is an
   * address this actor holds (or `{ actor, descendants }` for it and everything spawned under it);
   * the definition, forest and session sources reach past the addresses an actor holds and need
   * `@session` (only a session's supervisor holds it): every root instance of a root definition
   * (`{ definition }`), every root of the session but this actor's own (`{ forest: true }`), each with
   * their subtrees when `descendants`, or the facts the kernel writes with no actor
   * (`{ session: true }`: participants joining, leaving, identified).
   */
  subscribe(source: SubscribeSource, types?: string[]): void;
  /** Set a session label; the key must be declared mutable by this actor's `.labels()`. */
  setLabel(key: string, value: string | boolean | number): void;
  /**
   * End the whole session, committed with this step (docs/model.md §7.5): the outcome is recorded
   * (status `succeeded` and end_reason `resolved` unless it says otherwise), every other live root and
   * this actor's children are terminated with their subtrees, and this actor closes; the session
   * closes when its last actor does. Only a root declared with `endsSession: true` may; anyone else
   * throws (`req.invalid`). `{ successor: { params, labels } }` names the session that continues this
   * one, opened by the kernel once this one has closed, in the same partition (docs/model.md §2.1).
   */
  endSession(outcome?: Partial<Outcome>): void;
  /**
   * Refuse the user messages of these roles while this actor stays open (docs/model.md §2.2 "The
   * inbox control"), committed with this step: a refused role's post comes back
   * `conflict.inbox_refused` with `opts.message` as its reason, and nothing lands. A second call adds
   * its roles; no roles refuses every role the app declares (expanded to the list now). A message from
   * another actor, a client event, a service and an operator are never refused. A role the app does
   * not declare throws (`req.invalid`). Returns the control as it now stands.
   */
  refuse(roles?: readonly string[], opts?: RefuseOptions): InboxInfo;
  /** Take these roles' user messages again, or everyone's with no roles, committed with this step. */
  accept(roles?: readonly string[]): InboxInfo;
  log(level: LogLevel, msg: string, attrs?: JsonObject): void;
  /**
   * The step's own one-line summary, for the console's ledger (`edited slug.go (+3 −1)`): the step's
   * `arbor.summary` note, at most 120 characters (cut), one a step, the last call winning. Plain
   * text; never a secret: whoever reads the ledger reads it.
   */
  summary(text: string): void;
  /** One model call outside any loop; record it with `ctx.call` when it must not repeat. */
  readonly llm: { text(prompt: string): Promise<string> };
  /**
   * A resource module the app declares in `bundle({ uses })` (docs/2026-10-04-design-resource.md):
   * `await ctx.use('counter').call('add', { by: 1 })`. A write is idempotent on the call's id: the
   * recorded call (`ctx.call`) it runs in, else the turn, with the call's number under it.
   */
  use(module: string): ModuleHandle;
  /**
   * The app's memory module (`bundle({ uses: { memory } })`), over `ctx.use('memory')`: read, write,
   * list and delete notes. A declared key is written at its declared scope; any other key is this
   * actor's working memory unless `scope` names one the declaration's `scopes` allows.
   */
  readonly memory: Memory;
}

/** An actor's receive: one call per activation, over the batch the kernel delivered. */
/**
 * An actor's receive: a function over its state (`ctx.state`) and a batch. What it returns is its
 * projection: what it shows of itself (any JSON), stored with the step and read without its state
 * (docs/core-model.md "What a step commits"); returning nothing keeps the previous one.
 */
export type Receive<S extends JsonObject, Ext> = (ctx: ActorCtx<S> & Ext, batch: ActorMessage[]) => void | JsonResult | Promise<void | JsonResult>;

/** What `actor()` takes. */
export interface ActorConfig<S extends JsonObject> {
  /** The state a new actor starts with. Default {}. */
  state?: S;
  /**
   * This root may end its own session from inside a turn with `ctx.endSession(outcome?)`
   * (docs/model.md §7.5): every live actor of the session is terminated and the session closes with
   * the outcome. Off by default; a root's only.
   */
  endsSession?: boolean;
  /** The receive. Optional here when it is given later with `.receive(fn)`, after the capabilities it uses. */
  receive?: Receive<S, {}>;
}

/**
 * An immutable actor definition. Every method returns a new definition; `Ext` accumulates what attached
 * capabilities add to the ctx, so `.receive(fn)` is typed by everything attached before it.
 */
export interface ActorDef<S extends JsonObject = JsonObject, Ext = {}> extends AgentRef {
  readonly kind: 'actor';
  readonly name: string;
  readonly config: Readonly<{ state?: S; endsSession?: boolean }>;
  readonly modules: readonly Module<any>[];
  /** The receive function, once given. */
  readonly handler: Receive<S, Ext> | undefined;
  readonly participantRoles: readonly string[] | undefined;
  readonly instanceMode: InstanceMode | undefined;
  /** Who this root acts for (`.principal()`); undefined means the app. */
  readonly principalDecl: PrincipalDecl | undefined;
  /** A relay's declaration and hooks (`relay()`, relay.ts); undefined for any other actor. */
  readonly relay?: RelaySpec;

  /** The receive, typed by the capabilities attached so far. Replaces one given in the config. */
  receive(fn: Receive<S, Ext>): ActorDef<S, Ext>;
  /** Definitions this actor may spawn (and their peer groups, report rules). */
  subagents(...templates: (AgentRef | SubagentTemplate)[]): ActorDef<S, Ext & SubagentsExt>;
  /** Receive another definition's messages and outbox (today's wiretap; bindings underneath). */
  wiretap(source: AgentRef | string, opts?: WiretapOptions): ActorDef<S, Ext>;
  /** Labels this actor declares; mutable ones it may set with `ctx.setLabel`. */
  labels(decl: LabelDecl): ActorDef<S, Ext>;
  /** When the kernel wakes it and with what batch: a preset, a config, or a named policy. */
  wake(policy: WakeArg): ActorDef<S, Ext>;
  /** Client events of these subtypes arrive as messages. */
  clientEvents(config: ClientEventsConfig): ActorDef<S, Ext>;
  /** Named-artifact kinds this actor reads (and, with `write`, writes); `ctx.artifacts`. */
  artifacts(kinds: string[], opts?: ArtifactsOptions): ActorDef<S, Ext & ArtifactsExt>;
  /** A module without tools or hooks (those are an agent's). */
  use<E>(module: Module<E>): ActorDef<S, Ext & E>;
  /** The participant roles that talk to this root. */
  participants(roles: string[]): ActorDef<S, Ext>;
  /** This root's route mode. */
  instance(mode: InstanceMode): ActorDef<S, Ext>;
  /** Who this root acts for: `'app'` (the default) or `'opener'` (docs/2026-11-10-design-connections.md §1). Call once. */
  principal(p: PrincipalDecl): ActorDef<S, Ext>;
  /** What it says of itself (`.describe()`); undefined: an edge falls back to its name. */
  readonly description: Describe | undefined;
  /** What this actor says of itself to the edges that meet it (a card, the generated package, the console). Call once. */
  describe(d: Describe): ActorDef<S, Ext>;
  /**
   * This actor is an Agent2Agent task (docs/2026-11-07-design-a2a.md §4): the task behavior around its receive
   * (`ctx.task`; the boot starts the task, a post moves it to working, a cancel is the behavior's).
   * Wire it with its context agent through `a2a({ context, task })`. Call once.
   */
  a2aTask(opts?: A2ATaskOptions<ActorCtx<S> & Ext & TaskExt>): ActorDef<S, Ext & TaskExt>;
  /** The task behavior's spec (`.a2aTask()`); undefined for any other actor. */
  readonly a2aTaskSpec: A2ATaskSpec | undefined;
}

/** Declare an actor: a function over its state and a batch of messages. */
export function actor<S extends JsonObject = JsonObject>(name: string, config: ActorConfig<S> = {}): ActorDef<S, {}> {
  if (config === null || typeof config !== 'object') throw new Error(`actor ${name}: config is { state?, receive? }`);
  for (const k of Object.keys(config)) {
    if (k !== 'state' && k !== 'receive' && k !== 'endsSession') throw new Error(`actor ${name}: unknown config ${JSON.stringify(k)} (an actor takes state, receive and endsSession; instructions and tools make an agent())`);
  }
  if (config.state !== undefined && (config.state === null || typeof config.state !== 'object' || Array.isArray(config.state))) {
    throw new Error(`actor ${name}: state must be a plain object`);
  }
  if (config.receive !== undefined && typeof config.receive !== 'function') throw new Error(`actor ${name}: receive must be a function`);
  if (config.endsSession !== undefined && typeof config.endsSession !== 'boolean') throw new Error(`actor ${name}: endsSession is true or false`);
  return defineActor(name, config.state, config.receive, config.endsSession) as ActorDef<S, {}>;
}

/**
 * Narrow a message by its type: `if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: m.body.text })`.
 * The platform's types (`user_msg`, `child_report`, `boot`, ...) get their declared body; an app's own
 * type is Json.
 */
export function isMessage<K extends KnownKind>(m: ActorMessage<unknown>, type: K): m is ActorMessage<PayloadOf<K>> & { readonly type: K };
export function isMessage(m: ActorMessage<unknown>, type: string): boolean;
export function isMessage(m: ActorMessage<unknown>, type: string): boolean {
  return m.type === type;
}

/**
 * Whether a message is the steps cap's notice to the session's entry root (docs/model.md §2.7): the
 * session reached its steps cap; save what the next session needs and end it naming a successor
 * (`ctx.endSession({ successor })`) before the grace runs out and the session is held.
 */
export function isStepsCap(m: ActorMessage<unknown>): m is ActorMessage<CapReached> & { readonly type: 'cap_reached' } {
  if (m.type !== 'cap_reached') return false;
  const b = m.body as Partial<CapReached> | undefined;
  return b?.counter === 'steps' && b?.scope === 'session' && b?.action === 'tell';
}

/** Whether a definition is an actor (`actor()`), not an agent. */
export function isActorDef(x: unknown): x is ActorDef<any, any> {
  return typeof x === 'object' && x !== null && (x as { kind?: unknown }).kind === 'actor';
}
