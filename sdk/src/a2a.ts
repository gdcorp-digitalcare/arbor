// Agent2Agent (docs/2026-11-07-design-a2a.md): the composition an app opts into to be an A2A agent, and the task
// behavior, the third behavior the library ships over the actor beside the loop and the relay.
//
//   const concierge = actor('concierge', { state: {} }).describe({ summary: 'Books travel' }).receive(...);
//   const booking = agent('booking', { instructions: '...' }).a2aTask({ onReply: 'input' });
//   const desk = a2a({ context: concierge, task: booking });
//   export default bundle({ app, roots: [...desk.roots], session: { roles, exposed: [...desk.exposed] } });
//
// The context agent is a singleton root, the conversation: it hears every task's start and transition
// as `task_event` messages over a peer edge from the task root. The task root is instanced by a key
// (`instance: 'key'`): the edge opens one instance per task, and its actor id is the task's id. The task
// behavior owns the task's lifecycle: its state is a value the actor shows beside its status, under
// `arbor.a2a.task` (the projection, read by the edge under the caller's membership), moved only by the
// behavior's calls; every move is an `a2a.status` entry on the task's own stream, every artifact an
// `a2a.artifact` entry, and the task actor ends at a terminal state. Nothing below the edge knows the
// protocol: the kernel stores the projection opaque, and the a2a ingress kind translates.

import { CANCEL_EVENT, isCancel } from './describe';
import { effectKey } from './emit';
import type { ActorCtx, ActorMessage } from './actor';
import type { Ctx, Json, JsonObject, Module, ToolDef, TurnResult } from './types';

/** The task's state (A2A 1.0 TaskState, lower-case as the protocol's JSON-RPC names them). */
export type TaskState = 'submitted' | 'working' | 'input-required' | 'auth-required' | 'completed' | 'failed' | 'rejected' | 'canceled';

/** The key of the actor's projection (and of its state) that holds the task (TaskRecord). */
export const TASK_STATE_KEY = 'arbor.a2a.task';
/** The outbox kinds the task behavior emits on the task's own stream. */
export const A2A_STATUS = 'a2a.status';
export const A2A_ARTIFACT = 'a2a.artifact';
/** Emitted when the task refuses a cancel (`onCancel` returned false): `{ reason? }`. */
export const A2A_CANCEL_REFUSED = 'a2a.cancel_refused';
/** The message kind a task sends its context agent at each transition and artifact (TaskEvent). */
export const TASK_EVENT = 'task_event';
/** The payload key a post carries the caller's message id under, for the behavior's dedupe. */
export const MESSAGE_ID_KEY = 'a2a.messageId';
/** The self-addressed wake that asks the model of an `onReply: 'tool'` agent to decide. */
const NUDGE = 'a2a.nudge';
const maxNudges = 2;
const maxSeen = 64;

/** The terminal states: the task actor ends at one. */
export const terminalStates: readonly TaskState[] = Object.freeze(['completed', 'failed', 'rejected', 'canceled']);
const liveStates: readonly TaskState[] = ['submitted', 'working', 'input-required', 'auth-required'];

/**
 * The transitions (docs/2026-11-07-design-a2a.md §4): to a state, the states it may come from. Anything else is
 * an illegal transition, thrown in the actor's code (`a2a/illegal-transition`), never fixed silently.
 */
export const taskTransitions: Readonly<Record<TaskState, readonly TaskState[]>> = Object.freeze({
  submitted: [],
  working: ['submitted', 'input-required', 'auth-required'],
  'input-required': ['working'],
  // a held call waits on a connection the caller authorizes (docs/2026-11-10-design-connections.md §6)
  'auth-required': ['working'],
  completed: ['working', 'input-required'],
  failed: liveStates,
  rejected: ['submitted', 'working'],
  canceled: liveStates,
});

/** One part of a task's message or artifact: text, structured data, or a reference by URL. */
export interface TaskPart {
  text?: string;
  data?: Json;
  url?: string;
  mediaType?: string;
}

/** What the task says with a transition (an input-required question, a failure's reason). */
export interface TaskMessage {
  parts: TaskPart[];
  /**
   * The held call the question is, when the task waits on one (a client tool's or an approval's), or
   * the connection it waits for the caller to authorize (auth-required: the connection and its URL).
   */
  call?: { callId: string; tool: string; reason: string; params?: Json; connection?: string; url?: string };
}

/**
 * One of the task's artifacts. A stored one is an artifact of the app's artifacts module (`kind`,
 * `ref`): its name is the artifactId, and a participant reads it through the artifacts routes too.
 */
export interface TaskArtifact {
  artifactId: string;
  name?: string;
  kind?: string;
  ref?: string;
  parts: TaskPart[];
}

/** The task as the actor shows it (the projection's `arbor.a2a.task`). */
export interface TaskRecord {
  state: TaskState;
  message?: TaskMessage;
  artifacts: TaskArtifact[];
  /** A cancel arrived (the session's end then reads `canceled`, not `failed`). */
  cancelRequested?: boolean;
}

/** What the behavior keeps beside the shown record, in the actor's own state. */
interface TaskBook extends TaskRecord {
  seen?: string[];
  nudges?: number;
  artifactCount?: number;
}

/** A transition or an artifact, as the context agent hears it (a `task_event` message). */
export interface TaskEvent {
  /** The task's id: its actor's id. */
  task: string;
  state: TaskState;
  message?: TaskMessage;
  artifact?: TaskArtifact;
}

/** What may be given as an artifact: text or data inline, or content stored under a declared kind. */
export type TaskArtifactInput = string | { text: string; name?: string } | { data: Json; name?: string } | { kind: string; content: Json; name?: string };

/** The task's verbs (`ctx.task`), on an agent's hooks and tools and an actor's receive alike. */
export interface TaskApi {
  /** The task as of this point in the step. */
  readonly state: TaskState;
  readonly record: Readonly<TaskRecord>;
  /** Ask the caller: `working` → `input-required`; the next post moves it back to `working`. */
  needInput(message: string | TaskMessage): void;
  /** Done: `working` or `input-required` → `completed`, with these artifacts; then the actor ends. */
  complete(artifacts?: TaskArtifactInput[]): Promise<void>;
  /** Failed: any live state → `failed`; then the actor ends. */
  fail(reason: string): void;
  /** Not taken: `submitted` or `working` → `rejected`; then the actor ends. */
  reject(reason: string): void;
  /** Canceled: any live state → `canceled`; then the actor ends. */
  cancel(): void;
  /**
   * An artifact while `working` (the state is unchanged): stored through the artifacts module when
   * it names a `kind` the app declares (the task's definition lists it with `.artifacts([...], { write })`).
   * `append` adds the parts to the artifact of that id.
   */
  artifact(artifact: TaskArtifactInput, opts?: { append?: boolean; lastChunk?: boolean }): Promise<TaskArtifact>;
}

/** What `.a2aTask()` adds to the ctx. */
export interface TaskExt {
  task: TaskApi;
}

/** `.a2aTask()`'s options. */
export interface A2ATaskOptions<C = unknown> {
  /**
   * An agent's final reply (docs/2026-11-07-design-a2a.md §4): `'complete'` (the default) makes it the task's
   * artifact and completes the task; `'input'` makes it a question (`input-required`); `'tool'` gives
   * the model `complete_task` and `request_input`, and a reply with neither called is asked again.
   * An actor decides with `ctx.task` itself.
   */
  onReply?: 'complete' | 'input' | 'tool';
  /** Store a reply used as the task's artifact under this declared artifact kind (default: a text part, not stored). */
  replyArtifact?: string;
  /** A cancel arrived: return false to refuse it (the edge answers TaskNotCancelableError). Default: cancel. */
  onCancel?: (ctx: C) => boolean | void | Promise<boolean | void>;
}

/** The spec a task definition carries (`def.a2aTaskSpec`); the builder fills in the context. */
export interface A2ATaskSpec {
  readonly onReply: 'complete' | 'input' | 'tool';
  readonly replyArtifact?: string;
  readonly onCancel?: (ctx: never) => boolean | void | Promise<boolean | void>;
  /** The context root's name, set by `a2a()`. */
  readonly context?: string;
  /** The agent declares a typed reply. */
  readonly typed?: boolean;
}

/** Check `.a2aTask()`'s options and make the spec. */
export function taskSpec(opts: A2ATaskOptions<any> | undefined, where: string, typed: boolean): A2ATaskSpec {
  const o = opts ?? {};
  if (o === null || typeof o !== 'object' || Array.isArray(o)) throw new Error(`${where}: options are { onReply?, replyArtifact?, onCancel? }`);
  for (const k of Object.keys(o)) {
    if (k !== 'onReply' && k !== 'replyArtifact' && k !== 'onCancel') throw new Error(`${where}: unknown option ${JSON.stringify(k)}`);
  }
  const onReply = o.onReply ?? 'complete';
  if (onReply !== 'complete' && onReply !== 'input' && onReply !== 'tool') throw new Error(`${where}: onReply is 'complete', 'input' or 'tool'`);
  if (o.replyArtifact !== undefined && (typeof o.replyArtifact !== 'string' || !/^[a-z][a-z0-9_-]{0,31}$/.test(o.replyArtifact))) {
    throw new Error(`${where}: replyArtifact names an artifact kind`);
  }
  if (o.onCancel !== undefined && typeof o.onCancel !== 'function') throw new Error(`${where}: onCancel is a function`);
  return Object.freeze({ onReply, ...(o.replyArtifact ? { replyArtifact: o.replyArtifact } : {}), ...(o.onCancel ? { onCancel: o.onCancel as never } : {}), ...(typed ? { typed } : {}) });
}

/** The error an illegal transition throws. */
export class IllegalTransition extends Error {
  readonly code = 'a2a/illegal-transition';
  constructor(from: TaskState | undefined, to: TaskState) {
    super(`a2a/illegal-transition: a task may not move from ${from ?? '(none)'} to ${to}`);
  }
}

/** The state `to` after `from`, or a thrown IllegalTransition. Pure. */
export function nextState(from: TaskState | undefined, to: TaskState): TaskState {
  if (from === undefined ? to !== 'submitted' : !taskTransitions[to].includes(from)) throw new IllegalTransition(from, to);
  return to;
}

/** Whether a state is terminal. */
export function isTerminal(s: TaskState | undefined): boolean {
  return s !== undefined && terminalStates.includes(s);
}

/** A message given as text or a TaskMessage, as the record carries it. */
function messageOf(m: string | TaskMessage): TaskMessage {
  if (typeof m === 'string') return { parts: [{ text: m }] };
  if (m === null || typeof m !== 'object' || !Array.isArray(m.parts)) throw new Error('task: a message is text or { parts: [...] }');
  return JSON.parse(JSON.stringify(m)) as TaskMessage;
}

/** What one activation's task needs of its ctx: read and write the book, and the effects. */
interface TaskHost {
  self: string;
  /** The actor is already ending (a terminate in the batch): a terminal move ends nothing more. */
  ending?: boolean;
  read(): TaskBook | undefined;
  write(b: TaskBook): void;
  effect(kind: string, payload: Json): Json;
  emit(type: string, body: Json): void;
  /** The artifacts module's write, or undefined when the app declares none. */
  writeArtifact(kind: string, name: string, content: Json): Promise<{ ref: string; mime: string; name: string }>;
}

/** The record as shown: the book without what is the behavior's own. */
function shownOf(b: TaskBook): TaskRecord {
  const out: TaskRecord = { state: b.state, artifacts: b.artifacts ?? [] };
  if (b.message) out.message = b.message;
  if (b.cancelRequested) out.cancelRequested = true;
  return out;
}

/**
 * The task of one activation: the verbs over the book, each move persisted, shown, emitted and
 * reported to the context agent, and the actor ended at a terminal state.
 */
export function taskOf(host: TaskHost, spec: A2ATaskSpec): TaskApi & { boot(): void; move(to: TaskState, message?: TaskMessage): void; book(): TaskBook | undefined; save(b: TaskBook): void } {
  const book = (): TaskBook | undefined => host.read();
  const save = (b: TaskBook) => {
    host.write(b);
    host.effect('show', { key: TASK_STATE_KEY, value: shownOf(b) as unknown as Json });
  };
  const report = (ev: Omit<TaskEvent, 'task'>) => {
    if (!spec.context) return;
    host.effect('send', { to: spec.context, kind: TASK_EVENT, payload: { task: host.self, ...ev } as unknown as Json });
  };
  const move = (to: TaskState, message?: TaskMessage) => {
    const cur = book();
    const state = nextState(cur?.state, to);
    const next: TaskBook = { ...(cur ?? { artifacts: [] }), state, artifacts: cur?.artifacts ?? [] };
    if (message) next.message = message;
    else delete next.message;
    if (to === 'working') next.nudges = 0;
    save(next);
    // the step's summary: where the task's state moved
    host.effect('summary', { text: cur?.state ? `task ${cur.state} → ${state}` : `task ${state}` });
    const final = isTerminal(state);
    host.emit(A2A_STATUS, { state, ...(message ? { message: message as unknown as Json } : {}), final } as JsonObject);
    report({ state, ...(message ? { message } : {}) });
    if (final && !host.ending) host.effect('terminate', {});
  };
  const toArtifact = async (input: TaskArtifactInput): Promise<TaskArtifact> => {
    const cur = book()!;
    const n = (cur.artifactCount ?? 0) + 1;
    const fallback = `${host.self.replace(/[^A-Za-z0-9_.-]/g, '-')}-${n}`;
    cur.artifactCount = n;
    host.write(cur);
    if (typeof input === 'string') return { artifactId: fallback, parts: [{ text: input }] };
    if (input === null || typeof input !== 'object') throw new Error('task.artifact(): text, { text }, { data } or { kind, content }');
    const name = (input as { name?: string }).name ?? fallback;
    if ('kind' in input) {
      const w = await host.writeArtifact(input.kind, name, input.content);
      const part: TaskPart = typeof input.content === 'string' ? { text: input.content } : { data: input.content };
      part.mediaType = w.mime;
      return { artifactId: name, name, kind: input.kind, ref: w.ref, parts: [part] };
    }
    if ('text' in input) return { artifactId: name, ...(input.name ? { name } : {}), parts: [{ text: input.text }] };
    if ('data' in input) return { artifactId: name, ...(input.name ? { name } : {}), parts: [{ data: input.data }] };
    throw new Error('task.artifact(): text, { text }, { data } or { kind, content }');
  };
  const addArtifact = (a: TaskArtifact, append: boolean, lastChunk: boolean) => {
    const cur = book()!;
    const list = [...(cur.artifacts ?? [])];
    const at = list.findIndex((x) => x.artifactId === a.artifactId);
    if (append && at >= 0) list[at] = { ...list[at]!, parts: [...list[at]!.parts, ...a.parts] };
    else if (at >= 0) list[at] = a;
    else list.push(a);
    save({ ...cur, artifacts: list });
    host.emit(A2A_ARTIFACT, { artifact: a as unknown as Json, append, lastChunk } as JsonObject);
    report({ state: cur.state, artifact: a });
  };
  return {
    get state() {
      const b = book();
      if (!b) throw new Error('task: the task has not started (it starts at the boot)');
      return b.state;
    },
    get record() {
      const b = book();
      return Object.freeze(shownOf(b ?? { state: 'submitted', artifacts: [] }));
    },
    boot() {
      if (book()) return;
      move('submitted');
    },
    move,
    book,
    save,
    needInput(message) {
      move('input-required', messageOf(message));
    },
    async complete(artifacts) {
      nextState(book()?.state, 'completed'); // refuse before anything is written
      for (const input of artifacts ?? []) addArtifact(await toArtifact(input), false, true);
      move('completed');
    },
    fail(reason) {
      move('failed', messageOf(String(reason)));
    },
    reject(reason) {
      move('rejected', messageOf(String(reason)));
    },
    cancel() {
      move('canceled');
    },
    async artifact(input, opts) {
      const cur = book();
      if (cur?.state !== 'working') throw new IllegalTransition(cur?.state, 'working');
      const a = await toArtifact(input);
      addArtifact(a, opts?.append === true, opts?.lastChunk !== false);
      return a;
    },
  };
}

/** The message id a post carries, for the dedupe; undefined for none. */
function messageIdOf(payload: unknown): string | undefined {
  if (payload === null || typeof payload !== 'object') return undefined;
  const id = (payload as Record<string, unknown>)[MESSAGE_ID_KEY];
  return typeof id === 'string' && id !== '' ? id : undefined;
}

/**
 * The behavior's half of a batch, before the implementer's code sees it: a repeat of a message id it
 * took already is dropped, a cancel is the behavior's to apply, and a post moves the task to
 * `working`. Returns which of the batch the implementer's code sees and the cancels that came.
 */
function takeBatch<M>(task: ReturnType<typeof taskOf>, msgs: readonly M[], kindOf: (m: M) => string, bodyOf: (m: M) => unknown): { keep: M[]; cancels: M[] } {
  const keep: M[] = [];
  const cancels: M[] = [];
  for (const m of msgs) {
    const kind = kindOf(m);
    const body = bodyOf(m);
    if (kind === 'client_event' && isCancel(body)) {
      cancels.push(m);
      continue;
    }
    if (kind === 'user_msg' || (kind === 'client_event' && (body as { subtype?: unknown } | null)?.subtype === 'call_answer')) {
      const b = task.book();
      if (!b || isTerminal(b.state)) {
        keep.push(m);
        continue;
      }
      const id = kind === 'user_msg' ? messageIdOf(body) : undefined;
      if (id !== undefined) {
        const seen = b.seen ?? [];
        if (seen.includes(id)) continue; // a retried send lands once
        task.save({ ...b, seen: [...seen, id].slice(-maxSeen) });
      }
      const s = task.book()!.state;
      if (s === 'submitted' || s === 'input-required' || s === 'auth-required') task.move('working');
    }
    keep.push(m);
  }
  return { keep, cancels };
}

/** A cancel, applied: `onCancel` may refuse it; else the task is canceled. */
async function applyCancel(task: ReturnType<typeof taskOf>, spec: A2ATaskSpec, ctx: unknown, emit: (type: string, body: Json) => void): Promise<void> {
  const b = task.book();
  if (!b || isTerminal(b.state)) return;
  task.save({ ...b, cancelRequested: true });
  const ok = spec.onCancel ? await (spec.onCancel as (c: unknown) => boolean | void | Promise<boolean | void>)(ctx) : undefined;
  if (ok === false) {
    const cur = task.book()!;
    const { cancelRequested: _, ...rest } = cur;
    task.save(rest);
    emit(A2A_CANCEL_REFUSED, { state: cur.state });
    return;
  }
  if (!isTerminal(task.book()!.state)) task.cancel();
}

/** The end of the actor before a terminal state: `canceled` after a cancel, else `failed`. */
function endBeforeTerminal(task: ReturnType<typeof taskOf>): void {
  const b = task.book();
  if (!b || isTerminal(b.state)) return;
  if (b.cancelRequested) task.move('canceled');
  else task.move('failed', { parts: [{ text: 'the task ended before it finished' }] });
}

/** The artifacts module's write over a ctx's `use`. */
function artifactWriter(use: ((m: string) => { call(method: string, args: Json): Promise<Json> }) | undefined) {
  return async (kind: string, name: string, content: Json) => {
    if (!use) throw new Error('task.artifact(): the app declares no artifacts module (bundle({ uses: { artifacts: { kinds } } }))');
    const r = (await use('artifacts').call('write', { kind, name, content })) as { ref?: string; mime?: string; name?: string };
    return { ref: r.ref ?? `${kind}/${name}`, mime: r.mime ?? (typeof content === 'string' ? 'text/markdown' : 'application/json'), name: r.name ?? name };
  };
}

// ---- an actor ---------------------------------------------------------------------------------

/**
 * An actor's receive wrapped in the task behavior: the boot starts the task, the batch is the
 * behavior's first (takeBatch, the cancels), then the implementer's receive with `ctx.task`, then a
 * terminate before a terminal state ends it.
 */
export function taskReceive(inner: (ctx: any, batch: ActorMessage[]) => unknown, spec: A2ATaskSpec): (ctx: ActorCtx & TaskExt, batch: ActorMessage[]) => Promise<unknown> {
  return async (ctx, batch) => {
    const effect = (ctx as unknown as { [effectKey]: (kind: string, payload: Json) => Json })[effectKey];
    if (typeof effect !== 'function') throw new Error('a2a task: no host behind this ctx');
    const task = taskOf({
      self: ctx.self,
      ending: batch.some((m) => m.type === 'terminate'),
      read: () => ctx.state[TASK_STATE_KEY] as unknown as TaskBook | undefined,
      write: (b) => {
        (ctx.state as JsonObject)[TASK_STATE_KEY] = b as unknown as Json;
      },
      effect,
      emit: (type, body) => ctx.emit(type, body),
      writeArtifact: artifactWriter((ctx as unknown as { use?: never }).use),
    }, spec);
    Object.defineProperty(ctx, 'task', { value: task, enumerable: true, configurable: true });
    if (batch.some((m) => m.type === 'boot')) task.boot();
    const { keep, cancels } = takeBatch(task, batch, (m) => m.type, (m) => m.body);
    for (const _ of cancels) await applyCancel(task, spec, ctx, (t, b) => ctx.emit(t, b));
    const shown = keep.length > 0 ? await inner(ctx, keep) : undefined;
    if (batch.some((m) => m.type === 'terminate')) endBeforeTerminal(task);
    return shown;
  };
}

// ---- an agent ---------------------------------------------------------------------------------

/** The per-turn intents the two tools record for afterTurn (on the turn's ctx). */
const intentKey: unique symbol = Symbol.for('arbor.a2a.intent') as never;
/** The turn the behavior answered itself (nothing for the model): afterTurn emits no reply. */
const skippedKey: unique symbol = Symbol.for('arbor.a2a.skipped') as never;
type Intent = { complete?: { result?: string }; input?: { question: string } };

function agentTask(ctx: Ctx, spec: A2ATaskSpec): ReturnType<typeof taskOf> {
  const effect = (ctx as unknown as { [effectKey]: (kind: string, payload: Json) => Json })[effectKey];
  if (typeof effect !== 'function') throw new Error('a2a task: no host behind this ctx');
  return taskOf({
    self: ctx.agent.id,
    ending: ctx.messages.some((m) => m.kind === 'terminate'),
    read: () => ctx.agent.state[TASK_STATE_KEY] as unknown as TaskBook | undefined,
    write: (b) => ctx.setState({ [TASK_STATE_KEY]: b as unknown as Json }),
    effect,
    emit: (type, body) => ctx.emit(type, body),
    writeArtifact: artifactWriter(ctx.use as never),
  }, spec);
}

/** The held calls of the agent's state aimed at the caller (not the operators'). */
type HeldCallWire = { call_id: string; tool: string; reason: string; prompt?: string; arguments?: Json; params?: Json; to?: { operators?: boolean }; connection?: string; url?: string };

function heldAny(state: JsonObject): boolean {
  const arbor = state['arbor'] as { held?: { calls?: unknown[] } } | undefined;
  return (arbor?.held?.calls ?? []).length > 0;
}

function heldForCaller(state: JsonObject): HeldCallWire[] {
  const arbor = state['arbor'] as { held?: { calls?: unknown[] } } | undefined;
  const calls = (arbor?.held?.calls ?? []) as HeldCallWire[];
  return calls.filter((c) => !c.to?.operators);
}

/** The task behavior as an agent's module: hooks around the loop, `ctx.task`, and under `onReply: 'tool'` its two tools. */
export function taskModule(spec: A2ATaskSpec): Module<TaskExt> {
  const tools: ToolDef<TaskExt>[] = spec.onReply !== 'tool' ? [] : [
    {
      name: 'complete_task',
      description: 'The task is done: say so with its result. Call this instead of replying when you have finished what was asked.',
      params: { type: 'object', properties: { result: { type: 'string', description: 'The result, for the caller.' } }, required: ['result'] },
      handler: (args, ctx) => {
        ((ctx as unknown as { [intentKey]?: Intent })[intentKey] ??= {}).complete = { result: String(args['result'] ?? '') };
        return { ok: true, note: 'The task completes when this turn ends: reply briefly or not at all.' };
      },
    },
    {
      name: 'request_input',
      description: 'You need something from the caller before you can go on: ask it here instead of replying.',
      params: { type: 'object', properties: { question: { type: 'string', description: 'What you need to know.' } }, required: ['question'] },
      handler: (args, ctx) => {
        ((ctx as unknown as { [intentKey]?: Intent })[intentKey] ??= {}).input = { question: String(args['question'] ?? '') };
        return { ok: true, note: 'The caller is asked when this turn ends.' };
      },
    },
  ];
  const tasks = new WeakMap<object, ReturnType<typeof taskOf>>();
  const taskFor = (ctx: Ctx) => {
    let t = tasks.get(ctx);
    if (!t) tasks.set(ctx, (t = agentTask(ctx, spec)));
    return t;
  };
  const skip = (ctx: Ctx) => {
    (ctx as unknown as { [skippedKey]?: boolean })[skippedKey] = true;
    return spec.typed ? ctx.answer({}) : ctx.answer('');
  };
  return {
    name: 'a2a-task',
    config: { on_reply: spec.onReply, ...(spec.replyArtifact ? { reply_artifact: spec.replyArtifact } : {}), ...(spec.context ? { context: spec.context } : {}) },
    tools,
    extend: (ctx) => ({ task: taskFor(ctx) }),
    hooks: {
      boot: (ctx) => {
        taskFor(ctx).boot();
      },
      beforeTurn: async (ctx) => {
        const task = taskFor(ctx);
        if (!task.book()) task.boot();
        const msgs = ctx.messages as unknown as { kind: string; payload: unknown }[];
        const hadNudge = msgs.some((m) => m.kind === NUDGE || (m.kind === 'wake' && (m.payload as { kind?: string } | null)?.kind === NUDGE));
        const { keep, cancels } = takeBatch(task, msgs, (m) => m.kind, (m) => m.payload);
        for (const _ of cancels) await applyCancel(task, spec, ctx, (t, b) => ctx.emit(t, b));
        // the batch the loop runs over, less what was the behavior's (a cancel, a repeat)
        msgs.splice(0, msgs.length, ...keep);
        if (isTerminal(task.book()?.state)) return skip(ctx);
        if (keep.length === 0 && !hadNudge) return skip(ctx);
        return undefined;
      },
      afterTurn: async (ctx, result: TurnResult) => {
        if ((ctx as unknown as { [skippedKey]?: boolean })[skippedKey]) {
          result.reply = undefined;
          result.value = undefined;
          return;
        }
        const task = taskFor(ctx);
        const b = task.book();
        if (!b || b.state !== 'working') return; // the agent's code moved it this turn
        const held = heldForCaller(ctx.agent.state);
        const auth = held.find((c) => c.connection !== undefined && c.url !== undefined);
        if (auth) {
          // a connection the caller authorizes: the protocol's auth-required, the URL its part; the
          // callback answers the call, and the answer moves the task back to working
          task.move('auth-required', {
            parts: [{ text: `connect ${auth.connection}` }, { url: auth.url! }],
            call: { callId: auth.call_id, tool: auth.tool, reason: auth.reason, connection: auth.connection!, url: auth.url! },
          });
          return;
        }
        if (held.length > 0) {
          const c = held[0]!;
          const text = c.prompt ?? `${c.tool}${c.arguments !== undefined ? ' ' + JSON.stringify(c.arguments) : ''}`;
          task.needInput({ parts: [{ text }], call: { callId: c.call_id, tool: c.tool, reason: c.reason, ...(c.params !== undefined ? { params: c.params } : {}) } });
          return;
        }
        // a call held for someone else (the operators: an approval, the app's connection): the task
        // goes on working until it is answered, never finished by a turn that is waiting
        if (heldAny(ctx.agent.state)) return;
        const reply = result.value !== undefined ? JSON.stringify(result.value) : result.reply ?? '';
        const intent = (ctx as unknown as { [intentKey]?: Intent })[intentKey];
        const completeWith = async (text: string) => {
          if (result.value !== undefined) return task.complete([spec.replyArtifact ? { kind: spec.replyArtifact, content: result.value as Json } : { data: result.value as Json }]);
          return task.complete(text === '' ? [] : [spec.replyArtifact ? { kind: spec.replyArtifact, content: text } : text]);
        };
        switch (spec.onReply) {
          case 'complete':
            return completeWith(reply);
          case 'input':
            return task.needInput(reply);
          case 'tool': {
            if (intent?.complete) return completeWith(intent.complete.result || reply);
            if (intent?.input) return task.needInput(intent.input.question);
            const nudges = b.nudges ?? 0;
            if (nudges >= maxNudges) return task.needInput(reply);
            task.save({ ...task.book()!, nudges: nudges + 1 });
            // the reply is held: the model is asked again to decide (docs/2026-11-07-design-a2a.md §4)
            ctx.wake({ in: 0, kind: NUDGE, payload: { note: 'Your reply did not finish or pause the task. Call complete_task with the result, or request_input with your question.' } });
            return;
          }
        }
      },
      terminate: (ctx) => {
        endBeforeTerminal(taskFor(ctx));
      },
    },
  };
}

// ---- the builder ------------------------------------------------------------------------------

/** What `a2a()` returns: the two roots wired, their exposed entries and the peer edge. */
export interface A2AComposition<C, T> {
  readonly context: C;
  readonly task: T;
  /** `[context, task]`, for `bundle({ roots })`. */
  readonly roots: readonly [C, T];
  /** The two exposed entries with the builder's annotations, for `session.exposed`. */
  readonly exposed: readonly { root: C | T; annotations: Record<string, Json> }[];
  /** The edge from the task root to the context root (the bundle adds it itself; listed for a reader). */
  readonly peers: readonly { from: T; to: C }[];
}

/** A definition the builder can wire: what it reads and the hooks it re-makes the task with. */
interface Wirable {
  readonly name: string;
  readonly instanceMode: string | undefined;
  readonly participantRoles: readonly string[] | undefined;
  readonly a2aTaskSpec?: A2ATaskSpec;
}

/**
 * The composition (docs/2026-11-07-design-a2a.md §2.1): the context root a singleton, exposed with
 * `a2a.role: context` and `a2a.task: <task>`; the task root instanced by a key, exposed with
 * `a2a.role: task`, its behavior told its context, a peer edge from it to the context, and both
 * admitting the same roles. `annotations` adds the implementer's (`a2a.skills`, `a2a.provider`,
 * `a2a.documentationUrl`, `a2a.iconUrl`) to the context's entry.
 */
export function a2a<C extends Wirable, T extends Wirable>(parts: { context: C; task: T; annotations?: Record<string, Json> }): A2AComposition<C, T> {
  if (parts === null || typeof parts !== 'object') throw new Error('a2a(): { context, task }');
  const { context, task } = parts;
  if (!context || !task || typeof context.name !== 'string' || typeof task.name !== 'string') throw new Error('a2a(): { context, task } are two definitions');
  if (context.name === task.name) throw new Error('a2a(): the context and the task are two definitions');
  if (context.instanceMode !== undefined && context.instanceMode !== 'singleton') {
    throw new Error(`a2a(): the context agent ${context.name} is a singleton root (it declares .instance(${JSON.stringify(context.instanceMode)}))`);
  }
  if (context.a2aTaskSpec) throw new Error(`a2a(): ${context.name} is a task (.a2aTask()); the context agent is not`);
  const spec = task.a2aTaskSpec;
  if (!spec) throw new Error(`a2a(): the task ${task.name} declares no task behavior: call .a2aTask() on it`);
  if (task.instanceMode !== undefined && task.instanceMode !== 'key') {
    throw new Error(`a2a(): the task ${task.name} is instanced by a key; drop its .instance(${JSON.stringify(task.instanceMode)})`);
  }
  const roles = context.participantRoles;
  if (task.participantRoles !== undefined && JSON.stringify(task.participantRoles) !== JSON.stringify(roles)) {
    throw new Error(`a2a(): the context and the task admit the same roles; drop the task's .participants() (the builder gives it the context's)`);
  }
  for (const k of Object.keys(parts.annotations ?? {})) {
    if (!k.startsWith('a2a.') || k === 'a2a.role' || k === 'a2a.task') throw new Error(`a2a(): annotations are the implementer's a2a.* (a2a.skills, a2a.provider, ...); ${JSON.stringify(k)} is not one`);
  }
  const rewire = (task as unknown as { [wireTaskKey]?: (s: A2ATaskSpec, roles: readonly string[] | undefined) => T })[wireTaskKey];
  if (typeof rewire !== 'function') throw new Error(`a2a(): ${task.name} cannot be wired (not a definition from agent() or actor())`);
  const wired = rewire.call(task, { ...spec, context: context.name }, roles);
  return Object.freeze({
    context,
    task: wired,
    roots: Object.freeze([context, wired] as [C, T]),
    exposed: Object.freeze([
      { root: context, annotations: { ...(parts.annotations ?? {}), 'a2a.role': 'context', 'a2a.task': task.name } },
      { root: wired, annotations: { 'a2a.role': 'task' } },
    ]),
    peers: Object.freeze([{ from: wired, to: context }]),
  });
}

/** The non-enumerable key of a definition's re-make with a task spec (agent.ts). Not for app code. */
export const wireTaskKey: unique symbol = Symbol.for('arbor.a2a.wireTask') as never;

export { CANCEL_EVENT };
