// Core types of the Arbor SDK (docs/model.md §6, docs/scripting.md).

import type { ParticipantInfo, Speaker } from './participants';
import type { ModuleHandle } from './modules/resources';
import type { Memory } from './modules/memory';
import type { ConnectionStatus, ConnectionsApi, DeclaredConnection } from './connections';

/**
 * JSON-serializable values. Everything crossing the host boundary is Json. The rule, once: a value
 * Arbor hands the author (an argument, a payload, a state, a message's body) is `Json`, strict, so
 * what is read is what was written; a value the author hands Arbor to encode is `JsonResult`
 * (below). A new author-facing position follows the rule.
 */
export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };
export type JsonObject = { [key: string]: Json };
/**
 * A value the author hands Arbor to encode: Json whose object values may be `undefined`, at any
 * depth. The rule, once: what Arbor hands the author is `Json`; what the author hands Arbor to encode
 * is `JsonResult`. A function with two differently shaped returns (`{ error }` and `{ refunded,
 * amount }`) is typed by TypeScript as a union with each branch's missing keys as `?: undefined`,
 * which Json refuses. The host encodes the value as JSON, which leaves an undefined value out, so
 * `{ a: 1, b: undefined }` arrives as `{ "a": 1 }`. These positions are JsonResult: a tool handler's,
 * `before`'s and `after`'s returns, an actor's `receive` return, a relay's `summary` and the body its
 * `present` returns, a recorded call's (`ctx.call`) return, the payloads of `ctx.emit`, `ctx.send` and
 * `ctx.event`, `ctx.answer`'s value, a spawn's arguments (`ctx.spawn`), a wake's payload (`ctx.wake`), a module call's arguments, and `ctx.setState`'s patch and the
 * state its function returns. (In a `setState` patch an undefined key leaves that key as it is; `null`
 * is a value.)
 */
export type JsonResult = null | boolean | number | string | JsonResult[] | { [key: string]: JsonResult | undefined };
/** An object of `JsonResult`: what a patch, a tool's arguments or a typed answer is when the author hands it over. */
export type JsonResultObject = { [key: string]: JsonResult | undefined };

/** A JSON schema fragment. Tools declare their parameters with one. */
export type JsonSchema = JsonObject;

/** A Go duration string ("300ms", "5m", "1h30m") or a number of milliseconds. */
export type Duration = string | number;

export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

// ---- messages ---------------------------------------------------------------

/** Payload of a `wiretap` message: how the runtime renders a tap. */
export interface WiretapPayload {
  source: string;
  source_urn: string;
  depth: number;
  /** `event` for a ledger event tap (`.wiretap(src, { events })`); `kind` is then the event kind. */
  direction: 'in' | 'out' | 'event';
  kind: string;
  pos: number;
  payload: Json;
}

/**
 * Payload shape by message kind. Hooks narrow on `m.kind` and get the typed
 * payload with no cast. A module that delivers its own kind declares it by
 * augmenting this interface:
 *
 *   declare module '@arbor/sdk' { interface Payloads { ticket: { id: string } } }
 */
export interface Payloads {
  /** The spawn args (a child) or `{}` (a root). */
  boot: JsonObject;
  /**
   * A message a client posted. Who spoke is the message's `speaker` (Message.speaker), not the
   * payload's. `artifacts` are the refs of the session's artifacts the message references (docs/model.md §2.2
   * "A message that references artifacts"): checked by the node when posted, readable with
   * `ctx.artifacts`/the artifact tools where the bundle grants them.
   */
  user_msg: { text: string; artifacts?: string[] };
  /**
   * A child's reply. `exit_reason` is stamped by the runtime when the child ended. A typed child's
   * (`.reply(schema)`) carries its `value` beside the text, the text its JSON.
   */
  child_report: { text: string; value?: Json; exit_reason?: string };
  /** A child's abnormal or terminal transition (model.md §7.3a); a normal completion is a child_report. */
  child_event: {
    child: string;
    template: string;
    event: 'parked' | 'crashed' | 'stalled' | 'max_steps' | 'budget_exhausted' | 'closed';
    status: string;
    phase?: string;
    exit_reason?: string;
    spent_micros?: number;
    error?: string;
  };
  wiretap: WiretapPayload;
  /** A message from a parent, a child, or a peer in the same group (model.md §7.3b). */
  peer_msg: { text: string };
  /** A self-addressed timer: `kind` and `payload` are what `ctx.wake` staged. */
  wake: { kind?: string; payload?: Json };
  terminate: JsonObject;
  client_event: JsonObject;
  note: Json;
  /**
   * A cap's line was reached (docs/model.md §2.7): a child's, through its spawn binding, or, to the
   * session's entry root, a session cap's `tell` line (the steps cap's: wrap up and end the session,
   * naming a successor to go on, before its grace runs out and the session is held).
   */
  cap_reached: CapReached;
  /**
   * A message this actor sent came back (docs/model.md §2.2 "The bounce"): its addressee is closed,
   * so it will never read it. From the actor that did not take it; written by the kernel, never
   * sent by an actor.
   */
  undeliverable: Undeliverable;
}

/** An `undeliverable` message: why, who did not take the message, and the message as it was sent. */
export interface Undeliverable {
  /** `closed` today; an open set, so a hook must not assume it is the only one. */
  reason: 'closed' | (string & {});
  /** The addressee: its id and its definition's name. */
  to: { id: string; definition: string };
  /** The original message's id, kind and payload. */
  id: string;
  kind: MessageKind;
  payload: Json;
}

/** A `cap_reached` message: which counter reached which line of whose cap, and the sum. */
export interface CapReached {
  /** `steps` for the steps cap; `cost_micros` for the budget; any counter a bundle counts. */
  counter: string;
  scope: 'actor' | 'subtree' | 'session';
  /** The cap's actor; absent for the session's. */
  actor?: string;
  /** The line. */
  at: number;
  /** The sum when the commit reached it. */
  spent: number;
  action: 'notify' | 'tell' | 'refuse' | 'stop';
  /** The runtime's per-turn step limit (the wake policy's max_steps), not a cap. */
  turn?: boolean;
}


/** Message kinds with a declared payload. */
export type KnownKind = keyof Payloads;

/** Any message kind; known ones keep autocomplete, others are plain strings. */
export type MessageKind = KnownKind | (string & {});

/** The payload type of one kind (Json for undeclared kinds). */
export type PayloadOf<K extends string> = K extends KnownKind ? Payloads[K] : Json;

/** One inbox message as a hook sees it. `Message<'user_msg'>` has `payload: { text }`. */
export interface Message<K extends string = KnownKind> {
  /** Inbox sequence; 0 for synthetic messages (wiretap taps). */
  seq: number;
  id: string;
  kind: K;
  /** Sending agent id; empty string when the client edge sent it. */
  from: string;
  payload: PayloadOf<K>;
  deliverAt: string;
  createdAt: string;
  traceContext: string;
  /**
   * Who spoke: stamped by the server from the poster's participant on a message a client posted
   * (docs/model.md §4 "Participants"), or the turn's speaker on a user message an actor forwarded;
   * absent when the poster is no participant (an operator).
   */
  speaker?: Speaker;
}

/** The discriminated union `ctx.messages` holds: narrow with `m.kind === '...'`. */
export type AnyMessage = { [K in KnownKind]: Message<K> }[KnownKind];

// ---- ctx --------------------------------------------------------------------

export interface SessionInfo {
  id: string;
  /** Raw session params as pinned at creation (`{vars, inputs}`). */
  params: JsonObject;
  /** Var values the settings supplied at session creation. */
  vars: Record<string, string>;
  /** Inputs the caller supplied at session creation. */
  inputs: JsonObject;
  labels: Record<string, string>;
}

/**
 * Who an actor acts for (docs/2026-11-10-design-connections.md §1): the app, or one participant of the session
 * by its id. Fixed on the actor's row at creation, never changed.
 */
export type Principal = { readonly kind: 'app' } | { readonly kind: 'participant'; readonly participant: string };

export interface AgentInfo {
  id: string;
  urn: string;
  name: string;
  /** Empty for roots. */
  parentId: string;
  status: 'initializing' | 'running' | 'closing' | 'closed';
  phase: string;
  /** Durable state as of the start of the turn; `setState` replaces it. */
  state: JsonObject;
  /**
   * The inbox control as of this point in the step (docs/model.md §2.2 "The inbox control"): the
   * roles whose user messages this agent does not take, with a `refuse` or an `accept` made earlier
   * in the same step reflected. Read-only; `refuse` is empty when it accepts everyone.
   */
  readonly inbox: InboxInfo;
}

/**
 * An actor's inbox control (docs/model.md §2.2 "The inbox control"), as `ctx.agent.inbox` and
 * `ctx.actor.inbox` read it.
 */
export interface InboxInfo {
  /** The roles whose user messages the actor does not take; empty when it accepts everyone. */
  readonly refuse: readonly string[];
  /** Why, for the record. */
  readonly reason?: string;
  /** The words a client may show a refused poster (the refusal's reason). */
  readonly message?: string;
  /** Who set it: the actor's own step (`self`) or an operator. Absent when it accepts everyone. */
  readonly by?: 'self' | 'operator';
  /** When it was set (RFC 3339). */
  readonly at?: string;
}

/** `ctx.refuse`'s options. */
export interface RefuseOptions {
  /** Why, for the record (one line). Kept when not given. */
  reason?: string;
  /** Words a client may show the refused poster (at most 500 characters). Kept when not given. */
  message?: string;
}

/** What `spawn` returns: the child's id is generated eagerly, and its name with it. */
export interface SpawnHandle {
  id: string;
  /** The child's name among this agent's children: the one asked for, or `<template>-<n>` (model.md §7.3a). */
  name: string;
}

/** `ctx.spawn`'s options (model.md §7.3a). */
export interface SpawnOptions {
  /**
   * A short handle for the child, unique among this agent's children: lowercase letters, digits, `-` and `_`,
   * starting with a letter or digit, at most 32 characters (`dns-ttl`). Default `<template>-<n>`, n counting this
   * agent's children of the template, closed ones included. A name a sibling has throws.
   */
  name?: string;
  /** One line (at most 120 characters) saying what the child is for. Default: the first line of `args.task`. */
  summary?: string;
  /**
   * Who the child acts for (docs/2026-11-10-design-connections.md §1): `'app'`, or a present participant's id
   * (`'p2'`); default this agent's own principal. A participant who is not present throws
   * (`req.invalid.params`).
   */
  for?: string;
}

/**
 * `ctx.emit`'s options, an actor's and an agent's alike: who among the session's participants the
 * entry is for (docs/model.md §2.2). One participant by its id (`'p1'`, or `{ participant: 'p1' }`),
 * every participant holding a role (`{ role: 'employee' }`), or `'everyone'`. Default: everyone
 * listening, but for an actor that acts for a participant (`ctx.principal`, docs/2026-11-10-design-connections.md
 * §1), whose entries are for that participant unless they say `'everyone'` or name another audience.
 * An actor inside the forest (a parent, a listener's binding) receives the entry whatever it says.
 */
export interface EmitOptions {
  for?: 'everyone' | string | { readonly participant: string } | { readonly role: string };
}

export interface WakeOptions {
  in: Duration;
  kind?: MessageKind;
  payload?: JsonResult;
}

/** Something that names an agent definition: a definition or its name. */
export interface AgentRef {
  readonly name: string;
}

/**
 * One open instance of an instanced root (`ctx.instances`): its address and its key (the participant
 * id, role or label value it was opened for). A send reaches it by `id` or as `<definition>[<key>]`.
 * A plain object type, so a list of them is `Json` (an emit's or a state's).
 */
export type InstanceInfo = {
  readonly id: string;
  readonly key: string;
};

declare const answerTag: unique symbol;

/** What `ctx.answer(...)` returns; `beforeTurn` returns it to skip the loop. */
export interface Answer {
  readonly [answerTag]: true;
  readonly text: string;
  /** A typed agent's answer (`.reply(schema)`): the value; `text` is its JSON. */
  readonly value?: JsonObject;
}

declare const replyValueTag: unique symbol;

/**
 * What `.reply<T>(schema)` adds to an agent's hook ctx type: nothing at run time, only the reply's
 * type, so `afterTurn`'s `result.value` is `T` (ReplyValueOf).
 */
export interface TypedReply<T> {
  readonly [replyValueTag]: T;
}

/** The reply value's type of a hook ctx extension: `T` after `.reply<T>(schema)`, else any JSON. */
export type ReplyValueOf<Ext> = 0 extends 1 & Ext ? Json : Ext extends { readonly [replyValueTag]: infer T } ? T : Json;

/** What the loop (or a direct answer) produced; `afterTurn` receives it. */
export interface TurnResult<V = Json> {
  /**
   * The final text. Editable in `afterTurn` unless it already streamed. A typed agent's is the JSON
   * of `value`, and follows it: edit `value`, not the text.
   */
  reply?: string;
  /**
   * A typed agent's reply (`.reply(schema)`): the value the loop held to the schema, or the one
   * `ctx.answer` gave. `afterTurn` may replace it; the text follows, and a value that breaks the
   * schema fails the step when it is emitted. Undefined for an agent whose reply is text.
   */
  value?: V;
  /** True when the reply streamed to the client as it was produced; edits are ignored. */
  readonly streamed: boolean;
  /** True when `beforeTurn` answered and the loop did not run. */
  readonly answered: boolean;
}

/**
 * The scoped context every hook and tool handler receives. There is nothing
 * ambient in the sandbox: this object is the whole platform API.
 */
/**
 * A temporal fact triple (model.md §9 "Extraction", §14): the shape a long-term extraction
 * hands off to a memory service above the node, not prose. Customer facts supersede rather than
 * accumulate; `valid_from`/`valid_to` (ISO 8601) make "what was true when we last talked"
 * answerable (omitted = open-ended). `source` is the writer, `agent:<id>` or `operator`;
 * omitted defaults to this agent.
 */
export interface Fact {
  subject: string;
  predicate: string;
  object: string;
  valid_from?: string;
  valid_to?: string;
  source?: string;
}

/** The session's result, as the entry root states it. */
export interface Outcome {
  /** `closed` is a session the sweeper ended on `idle` or `max_lifetime`. */
  status: 'succeeded' | 'failed' | 'cancelled' | 'closed';
  /** Why it ended; `resolved` when the task was done. */
  end_reason?: 'resolved' | 'transferred' | 'closed_by_client' | 'idle' | 'max_lifetime' | 'terminated' | 'crashed';
  summary?: string;
  /** Artifact refs the result points at. */
  artifacts?: string[];
  /**
   * The session that continues this one (continue-as-new, docs/model.md §2.1 "The successor"): the
   * kernel opens it once this one has closed, in the same partition, on the same app and ingress,
   * pinned on the revision the ingress gives then. Nothing is copied: what the next session needs,
   * write to the partition's memory first. Refused under a `once` partition (`req.invalid.successor`).
   */
  successor?: Successor;
}

/** The next session's inputs (the partition input is this session's partition, whatever they say) and labels. */
export interface Successor {
  params?: JsonObject;
  labels?: Record<string, string>;
}

/** A tool handler's ctx: a `Ctx` whose `idempotencyKey` is always a `string` (a hook's is null). */
export type ToolCtx = Ctx & { readonly idempotencyKey: string };

export interface Ctx {
  /**
   * A resource module the app declares in `bundle({ uses })` (docs/2026-10-04-design-resource.md):
   * `await ctx.use('counter').call('add', { by: 1 })`. From a tool handler a write is idempotent on the
   * tool call. The module's own tools reach the model with nothing to write.
   */
  use(module: string): ModuleHandle;
  /**
   * The app's memory module (`bundle({ uses: { memory } })`), over `ctx.use('memory')`: read, write,
   * list and delete notes. A declared key is written at its declared scope; any other key is this
   * agent's working memory unless `scope` names one the declaration's `scopes` allows. From a tool
   * handler a write is idempotent on the tool call.
   */
  readonly memory: Memory;
  readonly session: SessionInfo;
  readonly agent: AgentInfo;
  /** Who this agent acts for, fixed on its row at creation (docs/2026-11-10-design-connections.md §1). */
  readonly principal: Principal;
  /**
   * Ask for a declared connection ahead of any call (docs/2026-11-10-design-connections.md §6): resolves with its
   * status when this agent's holder has a live token. When it has none, in a tool handler the call
   * holds (a client hold addressed to the holder with the connection and its authorize URL; the
   * callback answers it and the handler runs again), so `await ctx.needConnection('jira')` first thing
   * in a handler is the onboarding; in a hook, which has no call to hold, it throws a
   * `ConnectionNeeded` (`isConnectionNeeded`) carrying the `url`. An agent acting for the app asking for
   * a participant's connection throws `auth.forbidden.connection_principal`: the work belongs to the
   * participant's actor.
   */
  needConnection(name: DeclaredConnection): Promise<ConnectionStatus>;
  /** How the declared connections stand for this agent: `status(name)`, never a token. */
  readonly connections: ConnectionsApi;
  /**
   * The session's present participants (docs/model.md §4 "Participants"): id, role, and name when
   * the session has one. A participant who left is not listed. Joins and leaves reach a root that
   * admits the role as `client_event` messages (`participant_joined`, `participant_left`,
   * `participant_identified`) when it subscribes to them with `.clientEvents()`.
   */
  readonly participants: readonly ParticipantInfo[];
  /** The batch this turn is processing. `beforeTurn` may replace or filter it; the loop sees the result. */
  messages: AnyMessage[];

  /**
   * Answer this turn directly and skip the loop: `return ctx.answer('...')` from `beforeTurn` (or
   * `onModelFailure`). A typed agent (`.reply(schema)`) answers with the value, an object, never
   * text; an agent whose reply is text answers with text.
   */
  answer(reply: string | JsonResultObject): Answer;
  /**
   * Hooks only: the agent speaking. Stage an outbox event (exposed agent) or a child_report
   * (child). `reply` is `emit('reply', {text})`. The platform's own kinds (`error`, `status`,
   * `call_waiting`, `call_settled`, `approval_required`, `retract`, `fallback`, `tool_progress`) throw. Inside a tool handler it
   * throws: a tool returns a result, records an event (`event`) or reports progress
   * (`progress`); only the agent speaks to clients.
   */
  emit(kind: string, payload: JsonResult, opts?: EmitOptions): void;
  /**
   * Stage a message to a parent, a child, or a root a peer edge reaches (docs/model.md §2.1). `to` is
   * an agent id, the alias `'parent'`, a singleton root's name (`'bot'`), one instance of an instanced
   * root (`'assistant[p2]'`: its open instance of that key; none open throws
   * `conflict.not_addressable`, a send never opens one), or every open instance (`'assistant[*]'`:
   * one message each, in creation order; none is no message and no error).
   */
  send(to: string, kind: MessageKind, payload: JsonResult): string;
  /**
   * The open instances of an instanced root this agent reaches by a peer edge, `{ id, key }` in
   * creation order: the members `send('<definition>[*]', ...)` reaches, for a hook that chooses.
   */
  instances(definition: string | AgentRef): Promise<InstanceInfo[]>;
  /** Stage a child spawn from a template in this bundle, optionally with a name and a summary. */
  spawn(template: string | AgentRef, args: JsonResult, opts?: SpawnOptions): SpawnHandle;
  /**
   * Stage a self-addressed timer message. Returns its handle (the message's id), which
   * `withdraw` takes back while it is pending.
   */
  wake(opts: WakeOptions): string;
  /**
   * Take back a message this agent sent itself (a `wake`, a `send` to its own id) that is still
   * pending, by the handle `wake` or `send` returned: it leaves the inbox with the step and is
   * never delivered. `{ withdrawn: false }` when there was nothing to take back (received,
   * withdrawn already, another actor's, unknown), which is no error. From a hook or a tool
   * handler; a debounce is a wake withdrawn by each interrupting message and set again.
   */
  withdraw(handle: string): { readonly withdrawn: boolean };
  /** Stage termination: of a child and everything under it (by id), or of this agent (no argument). */
  terminate(childId?: string): void;
  /**
   * Replace durable state at commit: a patch is shallow-merged (an undefined key leaves that key as it is, `null` is a
   * value, a nested object replaces the old one whole), a function maps the current state to the whole new one.
   */
  setState(patch: JsonResultObject | ((state: JsonObject) => JsonResultObject)): void;
  /** Set the author-defined phase (a facet) at commit. */
  transition(phase: string): void;
  /** Stage a label change. The key must be declared mutable by this agent's `.labels()`. */
  setLabel(key: string, value: string | boolean | number): void;
  /**
   * What this cost, in micro-dollars (a million to the dollar). From a tool handler it attributes
   * to the call (recorded against it in the step's cost record; a tool that says nothing is
   * priced from the sheet by name, or left unpriced). From a hook it is its own `ext` cost record
   * on the step (`opts.name`, or `'hook'` otherwise; `opts.source` default `'reported'`). Either
   * way it rolls into the agent's and the session's spend like any call.
   */
  cost(micros: number, opts?: { name?: string; source?: string }): void;
  /**
   * Record a state transition of your own extension, not a log line: you must be able to
   * rebuild your state from your events. `kind` is namespaced lower snake case with at least
   * one dot (`tldr.toolset_loaded`; platform kinds have none, so they cannot be forged);
   * `payload` is a JSON value of at most 64 KB. The event commits with the step (from a tool
   * handler, with the step that journals the call's result) and lands in the session's ledger.
   * Throws on a bad kind or payload, and nothing is staged.
   */
  event(kind: string, payload: JsonResult): void;
  /**
   * Tool handlers only: what the call is doing ("searching…"), for whoever watches the agent
   * now. An ephemeral `tool_progress` frame on the agent's live stream: never journaled, never
   * in the ledger or the outbox. Best-effort: at most one frame per call per 250 ms, the text cut
   * at 200 characters, and only on a surface that passes progress on. Throws from a hook.
   */
  progress(text: string): void;
  /**
   * The step's own one-line summary, for the console's ledger (`ran npm test: 14 passed`): the step's
   * `arbor.summary` note, at most 120 characters (cut), one a step, the last call winning. From a
   * tool handler it lands on the step that journals the call's result; from a hook, on the step the
   * hook's effects commit with. Plain text; never a secret: whoever reads the ledger reads it.
   */
  summary(text: string): void;
  /**
   * Tool handlers only: the approval this call carries, or null (docs/model.md §7.3c). Set on the
   * invocation that follows a person's yes to `ctx.needsApproval()` (or to a `needsApproval`
   * tool); null everywhere else, hooks included.
   */
  readonly approved: { by: string; note: string } | null;
  /**
   * This call's idempotency key (docs/model.md §3.3), the call's id as the
   * model response recorded it. The same call run again carries the same key (an approval's
   * re-invocation, the attempts of a `retry`, the resume rule's rerun of a call the node died
   * under); another call, or a fork's run, another. Hand it to what the handler changes outside
   * (`headers: { 'Idempotency-Key': ctx.idempotencyKey }`) so a repeat is harmless. Typed `string`
   * in a tool handler (`ToolCtx`), never null there; `string | null` here, null in a hook.
   */
  readonly idempotencyKey: string | null;
  /**
   * Tool handlers only: hold the call for a person's approval. `return ctx.needsApproval('refund
   * over $100')`: the client gets `call_waiting` (reason `approval`, the reason as `prompt`); on
   * approve the handler runs again with the same arguments and `ctx.approved` set; on deny the
   * call's result is an error with the note. Asking again once approved is an error result.
   * Nothing the handler staged before returning the hold lands. `{ to }` names who answers (a
   * role, a participant, or `'operators'`; default: the operators in an app that declares
   * participants, anyone who may post in one that declares none); everyone else reads that the
   * call waits, on which tool and for whom, never its arguments.
   */
  needsApproval(reason: string, opts?: { to?: ApprovalTo }): Hold;
  /**
   * Tool handlers only: hold the call for long-running work the handler started (§7.5).
   * `return ctx.pending({ correlation: jobId, timeout: '30m' })`: the completion arrives later as
   * the call's result (`POST …/calls/{call_id}` `{result}` or `{error}`, by a service or operator
   * identity, or by whoever holds `ctx.completionToken()`); past `timeout` (default 1h) the call
   * fails with a timeout the model reads. Unlike `needsApproval`, the handler never runs again, so
   * what it staged before the hold (a send, a spawn, a label) lands with the step that holds the
   * call: `ctx.send(worker, 'job', { token: ctx.completionToken() })` hands the work to another actor.
   */
  pending(opts: { correlation: string; timeout?: Duration }): Hold;
  /** Tool handlers only: this call's completion token, for the job it starts: its holder may answer the call. */
  completionToken(): string;
  /**
   * Record temporal fact triples as a `memory_extracted` ledger event (model.md §9 "Extraction",
   * §14): the handoff point for long-term extraction. Callable from any hook, documented for
   * `terminate` (the dying breath). Arbor records nothing on its own — no default extraction
   * model call — a memory service above the node subscribes to the event. At most 100 facts per call;
   * each field at most 400 characters; `subject` and `predicate` are required.
   */
  extract(facts: Fact[]): void;
  /**
   * State the session's result (model.md §7.5a): one outcome event per session, recorded in the
   * ledger whoever emits it. Call it from the entry root before `terminate()`; a session that
   * closes without one gets an outcome derived from how it ended. `arbor run` exits by its status.
   */
  outcome(result: Outcome): void;
  /**
   * End the whole session, committed with this step (docs/model.md §7.5): the outcome is recorded
   * (status `succeeded` and end_reason `resolved` unless it says otherwise; a hook that already called
   * `outcome()` in this step may leave it out), every other live root and this agent's children are
   * terminated with their subtrees, and this agent closes; the session closes when its last actor does.
   * Only a root declared with `endsSession: true` may; anyone else throws (`req.invalid`). The model's
   * way is the `end_session` tool, offered to such a root alone. `terminate()` ends this agent and, in
   * the same commit, its live descendants (docs/model.md §2.8). `successor` names the session that continues this one (docs/model.md §2.1).
   */
  endSession(outcome?: Partial<Outcome>): void;
  /**
   * Refuse the user messages of these roles while this agent stays open (docs/model.md §2.2 "The
   * inbox control"), committed with this step: a refused role's post comes back
   * `conflict.inbox_refused` with `opts.message` as its reason, and nothing lands. A second call adds
   * its roles; no roles refuses every role the app declares (expanded to the list now). A client
   * event, a child's report and a peer's send still land; a service and an operator are not roles and
   * are never refused. A role the app does not declare throws (`req.invalid`). Hooks only: from a tool
   * handler it throws. Returns the control as it now stands, as `ctx.agent.inbox` reads it.
   */
  refuse(roles?: readonly string[], opts?: RefuseOptions): InboxInfo;
  /** Take these roles' user messages again, or everyone's with no roles, committed with this step. Hooks only. */
  accept(roles?: readonly string[]): InboxInfo;

  /** Per-agent ephemeral scratch space (Redis-backed, TTL). Not durable state. */
  readonly scratch: {
    get(key: string): Promise<Json | undefined>;
    set(key: string, value: Json, opts?: { ttl?: Duration }): Promise<void>;
    del(key: string): Promise<void>;
  };
  log(level: LogLevel, msg: string, attrs?: JsonObject): void;
  /** Host-provided model access. A stub until the node installs a real one. */
  readonly llm: {
    text(prompt: string): Promise<string>;
  };
}

// ---- hooks ------------------------------------------------------------------

type MaybePromise<T> = T | Promise<T>;

/** Why the model could not be reached: the gateway exhausted every candidate of the agent's policy (docs/model.md §8). */
export interface ModelFailure {
  /** The platform's error code, e.g. `unavailable`; `limit.budget` when the model's budget is spent, `limit.rate` when its endpoint is rate limiting. */
  code: string;
  /** Why, in plain words: for a limit, the provider's own message. */
  reason: string;
  /** Whether the same call may succeed later. */
  retryable: boolean;
  /** The model's class of failure: `transient`, `rate_limited`, `budget`, `auth`, `invalid`, ... */
  class?: string;
  /** The provider's own error code, e.g. `limit.budget`, `insufficient_quota`, `rate_limit_exceeded`. */
  provider_code?: string;
}

/** The hook set (docs/model.md §6). `Ext` is what attached capabilities add to ctx. */
export interface Hooks<Ext = {}> {
  /** The boot turn: greet, seed state. No loop runs. */
  boot?: (ctx: Ctx & Ext) => MaybePromise<void>;
  /** Before the loop: transform `ctx.messages`, or `return ctx.answer(text)` to skip the loop. */
  beforeTurn?: (ctx: Ctx & Ext) => MaybePromise<void | Answer>;
  /** After the loop, before commit: edit `result.reply` (when not streamed), stage effects, set state. */
  // (method syntax: a definition's hooks are kept as Hooks<any>, and its reply's type must not
  // make them unassignable there)
  afterTurn?(ctx: Ctx & Ext, result: TurnResult<ReplyValueOf<Ext>>): MaybePromise<void>;
  /** Around the loop: `next()` runs the default loop and returns its result. Rare. */
  turn?(ctx: Ctx & Ext, next: () => Promise<TurnResult<ReplyValueOf<Ext>>>): MaybePromise<TurnResult<ReplyValueOf<Ext>>>;
  /**
   * A child report is in the batch: deterministic fan-out without asking the model. It runs for every
   * child report, the turn's batch's and one that arrives while the turn runs (merged into the loop at
   * the next step boundary): then `ctx.messages` holds what was merged, before the model reads it.
   */
  report?: (ctx: Ctx & Ext) => MaybePromise<void>;
  /** The dying breath: extraction, outcome events. No loop. */
  terminate?: (ctx: Ctx & Ext) => MaybePromise<void>;
  /**
   * The gateway exhausted every candidate: `return ctx.answer(text)` to reply in the model's place
   * and commit the step; return nothing to let the failure stand (the crash policy decides what
   * happens to the agent). Effects staged here commit either way only when an answer is given.
   */
  onModelFailure?: (ctx: Ctx & Ext, failure: ModelFailure) => MaybePromise<void | Answer>;
}

export type HookName = keyof Hooks;

/**
 * What a tool handler returns instead of a result when its call cannot finish now (docs/model.md
 * §7.3c): `return ctx.needsApproval(reason)` or `return ctx.pending({ correlation })`. Opaque.
 */
export interface Hold {
  readonly reason: 'approval' | 'external';
}

/** Who answers a client tool's call: the speaker who woke the turn (default), anyone holding a role, or one participant. */
/**
 * Who answers a client tool's call: the speaker who woke the turn, anyone holding a role, a fixed
 * participant, or per call the participant (id or display name) the named argument carries.
 */
export type ClientToolTo = 'speaker' | { role: string } | { participant: string } | { arg: string };

/**
 * Who answers an approval (docs/model.md §7.3c "Who answers an approval"): the operators (an
 * employee or the service), anyone holding a role, or one participant. Unnamed, an app that
 * declares participants asks the operators, and an app that declares none asks anyone who may post.
 */
export type ApprovalTo = 'operators' | { role: string } | { participant: string };

/** A tool the model may call. Handlers run in the sandbox and may stage effects through ctx. */
export interface ToolDef<Ext = {}> {
  name: string;
  description: string;
  params: JsonSchema;
  /**
   * The result's JSON Schema (the node's subset, as for an artifact kind's): every result is
   * validated against it, the handler's and every answer that stands in for it (a fork's record
   * or stub, a client's answer, a mock's generated one), and a result that breaks it is a tool
   * error the model reads (`tool.invalid_output`, not retryable), never the garbage. Author it
   * as JSON Schema; a Zod schema converts on your side, as for `params`. Required of a mock tool
   * (no `handler`).
   */
  output?: JsonSchema;
  /**
   * Runs before the handler with the model's arguments and returns the arguments the handler (or
   * whatever answers in its place) gets: defaults, normalization. Behavior code under `receive`'s
   * rule: deterministic given its inputs, its host calls part of the tool call. It runs again
   * whenever the call's result is settled (a held call's answer, a replay), so it computes; it
   * keeps no state.
   */
  before?: (args: JsonObject, ctx: Ctx & Ext) => JsonResultObject | Promise<JsonResultObject>;
  /**
   * The call runs only after a person approves it (docs/model.md §7.3c): the turn pauses at the
   * call, the client gets a `call_waiting` signal (reason `approval`), and the agent resumes on the
   * answer (`POST /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call_id}` `{approved, note?}`),
   * its timeout, or a terminate. To ask only sometimes, leave this off and
   * `return ctx.needsApproval(reason)` from the handler. `{ to }` names who answers (a role, a
   * participant, or `'operators'`); without it an app that declares participants asks the
   * operators, and an app that declares none asks anyone who may post.
   */
  needsApproval?: boolean | { to: ApprovalTo };
  /**
   * What a call of the tool does to the world (docs/model.md §3.3, domain.ToolAnnotations), and
   * what the resume rule does with a call that was in flight when the node died (`interrupted`,
   * see `Interrupted`). By default a `readOnly` (it changes nothing) or `idempotent` (running it
   * again with the same `ctx.idempotencyKey` does no more than running it once) tool's call runs
   * again under the same key, destructive or not; any other reads "outcome unknown" and is not
   * run again. `interrupted: 'ask'` or `'park'` asks a person instead. A fork runs a read-only
   * tool live where it has no record, and never runs a destructive one. `readOnly` and
   * `destructive` cannot both be true. Absent: the tool is treated as mutative.
   */
  annotations?: ToolAnnotations;
  /** `'client'`: a client tool (`clientTool()`): the platform never runs it; the client's answer is its result. */
  runsOn?: 'client';
  /** A client tool's addressee (default `'speaker'`). */
  to?: ClientToolTo;
  /** A client tool's wait before its call fails with a timeout (default 1h). */
  timeout?: Duration;
  /**
   * Try the call again when it fails with a retryable error (docs/2026-10-04-design-agent.md "Retry on a
   * tool"): a `ToolError` thrown with `retryable: true`, or a host module's error that says so (an
   * `HttpError`'s timeout or refused connection). The attempts happen inside the one recorded call,
   * before the step commits; the call's result carries them. Absent: the tool runs once.
   */
  retry?: ToolRetry;
  /**
   * The tool's effects and parsing: what it reaches outside (`arbor:http`, a module) and how it reads
   * the reply. It is the unit an answer stands in for (a replay's record, a stub, a mock), so keep
   * the tool's state out of it: state goes in `after`, which runs over the real result and every
   * stand-in alike. Absent: a mock tool, answered by the model in JSON mode against `output`
   * where the environment's `tools.mock` is `generate` (a dev node); a revision with one is
   * refused where it is `refuse` (the default, production).
   */
  handler?: (args: JsonObject, ctx: ToolCtx & Ext) => JsonResult | Hold | Promise<JsonResult | Hold>;
  /**
   * Runs after the handler (or the answer in its place), once the result is held to `output`,
   * with that result and `before`'s arguments; returns the result the model reads. This is where
   * the tool's state management goes (`ctx.setState`, `ctx.event`): it runs over a mock's answer
   * exactly as over the real one, so the agent's state is derived the same way. Behavior code
   * under `receive`'s rule, as `before` is. It never runs over an error.
   */
  after?: (result: Json, args: JsonObject, ctx: Ctx & Ext) => JsonResult | Promise<JsonResult>;
}

/** A script tool's annotations (`ToolDef.annotations`): what a call does, which the resume rule reads. */
export interface ToolAnnotations {
  /** The call changes nothing: run again after a crash, and live in a fork without a record. */
  readOnly?: boolean;
  /** A repeat under the same `ctx.idempotencyKey` does no more than the first call: run again after a crash. */
  idempotent?: boolean;
  /** The call does what cannot be undone: a fork never runs it. On its own it changes nothing after a crash (the call reads `unknown`). */
  destructive?: boolean;
  /**
   * What the resume rule does with a call of the tool that was in flight when the node died (see
   * `Interrupted`). Absent: `replay` for a `readOnly` or `idempotent` tool, destructive or not;
   * `unknown` for any other.
   */
  interrupted?: Interrupted;
}

/**
 * What the resume rule does with a call found in flight after a crash: started, no result
 * recorded (docs/model.md §3.1 "Resume", domain.InterruptPolicy).
 *
 * - `replay`: run it again, under the same call id and `ctx.idempotencyKey` (a client tool's call
 *   is held for the client again).
 * - `unknown`: do not run it; the model reads that the call was interrupted, may or may not have
 *   taken effect, and should be checked before it is repeated.
 * - `ask`: hold it as an approval (the addressee and timeout the tool's `needsApproval` would
 *   have): approved runs it again under the same key, denied or timed out reads `unknown`, and a
 *   `{ result }` answer says it had already completed.
 * - `park`: park the actor (`parked_resume`) until an operator unparks it; the turn after the
 *   unpark reads the call `unknown`.
 *
 * The default needs nobody. Arbor hands every call a stable `ctx.idempotencyKey`: pass it to the
 * service the tool changes so a repeat is harmless, declare the tool `idempotent`, and a crash
 * costs nothing. Choose `ask` or `park` only when a repeat is harmful and cannot be made safe.
 */
export type Interrupted = 'replay' | 'unknown' | 'ask' | 'park';

/**
 * A tool's retry (domain.ToolRetry): `attempts` in all, the first included (2 to 10); the wait
 * before each later attempt, `backoff.initial` (default 1s) growing by `backoff.factor` (default 2,
 * 1 to 10) to `backoff.max` (default 30s, at most 5m); and a `deadline` over every attempt and wait
 * together (default 2m, at most 10m): an attempt still running then is cancelled, and none begins
 * past it.
 */
export interface ToolRetry {
  attempts: number;
  backoff?: { initial?: Duration; max?: Duration; factor?: number };
  deadline?: Duration;
}

/** What `clientTool()` takes: a tool the client runs. */
export interface ClientToolDef {
  name: string;
  description: string;
  params: JsonSchema;
  /** Who answers: the speaker who woke the turn (default; anyone on the surface when none spoke), a role, or a participant. */
  to?: ClientToolTo;
  /** How long the client has before the call fails with a timeout the model reads (default 1h). */
  timeout?: Duration;
  /** The answer's JSON Schema: the client's result is held to it (`tool.invalid_output` otherwise). */
  output?: JsonSchema;
  /**
   * What a resume does with a call whose hold was lost with its step (`Interrupted`; default
   * `replay`: held for the client again).
   */
  interrupted?: Interrupted;
}

/** The fixed set of modules whose config the runtime reads from the agent row. */
export type HostModuleName = 'wake' | 'wiretap' | 'subagents' | 'clientEvents' | 'labels' | 'context' | 'supervisor' | 'docs' | 'artifacts' | 'heard' | 'run';

/**
 * The module contract (docs/model.md §6). A capability contributes up to
 * four things: config the runtime reads, tools, hook context, and hooks.
 * Built-in capabilities are agent methods; `.use()` accepts anything with
 * this shape.
 */
export interface Module<Ext = {}> {
  name: string;
  /** Serialized to the manifest as agents[name].modules[module.name]. */
  config?: Json;
  /** Set only for the fixed set the runtime understands. */
  host?: HostModuleName;
  tools?: ToolDef<Ext>[];
  /** Additive, typed hook context. Called once per activation. */
  extend?: (ctx: Ctx) => Ext;
  /** Composed with the developer's hooks: event hooks run first, `turn` wraps outermost. */
  hooks?: Hooks<Ext>;
  /** Inbox kinds this module produces. Informational. */
  delivers?: MessageKind[];
  /** Agent definitions this module wires to; the bundle discovers them from here. */
  refs?: readonly AgentRef[];
}
