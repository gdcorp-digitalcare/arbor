// The activation glue: what the Go loader drives. It builds the hook ctx on
// top of the raw host functions, merges module extensions, composes module
// hooks with the developer's, runs the hook set in order around the host's
// loop, and exposes tool handlers.
//
// Everything crossing the host boundary is a JSON string, so neither side
// depends on how the other represents objects.

import { agentName, instructionsRef, modelDefaultsWire, type AgentDef } from './agent';
import { isActorDef, type ActorDef } from './actor';
import { activateActor, handleOf, senderOf, withdrawWith, type ActorActivation } from './actorRuntime';
import { principalOf, spawnFor } from './principal';
import { connectionsOf } from './connections';
import { presentToAgent, type DeliveredWire } from './present';
import { effectKey, emitWire } from './emit';
import { ownRelayEcho } from './relay';
import type { Bundle } from './bundle';
import { hostCallKey } from './modules/hostcall';
import { memoryOf } from './modules/memory';
import { moduleUse } from './modules/resources';
import { approvalToWire, type ApprovalToWire } from './clienttool';
import { inboxOf } from './inbox';
import type { ParticipantInfo } from './participants';
import type { AgentInfo, Answer, AnyMessage, ApprovalTo, ClientToolTo, Ctx, Duration, EmitOptions, Fact, Hold, HookName, Hooks, InstanceInfo, Interrupted, Json, JsonObject, JsonResult, JsonResultObject, JsonSchema, LogLevel, MessageKind, ModelFailure, Module, Outcome, SessionInfo, SpawnHandle, SpawnOptions, ToolDef, ToolRetry, TurnResult, WakeOptions } from './types';

/** What the host (Go) hands the bundle for one activation. */
export interface Host {
  /** JSON SessionInfo. */
  session: string;
  /** JSON AgentInfo. */
  agent: string;
  /** JSON ParticipantInfo[]: the session's present participants. Absent means none. */
  participants?: string;
  /** Stage a platform effect. Returns a JSON result (spawn returns {"id"}). Throws on invalid effects. */
  effect(kind: EffectKind, payload: string): string;
  /** Run an asynchronous host operation. Resolves to a JSON result. */
  call(op: HostOp, args: string): Promise<string>;
  log(level: LogLevel, msg: string, attrs: string): void;
  /** Append a transcript entry (JSON object) to the step's journal. */
  journal(entry: string): void;
}

export type EffectKind = 'emit' | 'send' | 'spawn' | 'wake' | 'terminate' | 'setState' | 'transition' | 'setLabel' | 'toolCost' | 'event' | 'progress' | 'extract' | 'hold' | 'callInfo' | 'callToken' | 'replay' | 'subscribe' | 'journalFirst' | 'heard' | 'close' | 'endSession' | 'inbox' | 'show' | 'summary' | 'withdraw';
export type HostOp = 'scratch.get' | 'scratch.set' | 'scratch.del' | 'llm.text' | 'loop' | 'loop.passes' | 'record' | 'ledger.head' | 'ledger.read' | 'module.call' | 'instances' | 'connection.need' | 'connection.status';

/** A tool as the host sees it: schema for the model, handler by name. */
export interface ToolInfo {
  name: string;
  description: string;
  params: JsonObject;
  /** domain.ToolAnnotations: set only when the tool declares one. */
  annotations?: { readOnly?: boolean; idempotent?: boolean; destructive?: boolean; interrupted?: Interrupted; needsApproval?: boolean; approvalTo?: ApprovalToWire };
  /** The tool comes only with a skill (`.skills()`): the loop offers it while the skill is loaded. */
  skillOnly?: boolean;
  /** `client`: a client tool (domain.LoopTool.RunsOnClient): never called here. */
  runs_on?: 'client';
  /** A client tool's addressee: 'speaker' (absent), {role}, {participant} or {arg}. */
  to?: ClientToolTo;
  /** A client tool's timeout. */
  timeout?: Duration;
  /** The tool's retry (domain.ToolRetry): set only when the tool declares one. */
  retry?: ToolRetry;
  /** The result's JSON Schema (domain.LoopTool.Output): set only when the tool declares one. */
  output?: JsonSchema;
  /** The hooks the tool declares around its handler (`beforeTool`, `afterTool`): set only when it declares one. */
  hooks?: ('before' | 'after')[];
  /** No handler: a mock tool, answered by the model (domain.LoopTool.Mock). */
  mock?: true;
}

/** What `loop` (the host op) resolves to. */
interface LoopReply {
  reply: string | null;
  /** A typed agent's reply value (`.reply(schema)`): what the loop held to the schema; `reply` is its JSON. */
  value?: Json;
  streamed: boolean;
  /** The loop ran and journaled the batch it was handed (absent: it did not: no instructions, no runner, a failure). */
  ran?: boolean;
  /**
   * The turn passed (docs/2026-10-04-design-agent.md decision 1): the batch did not complete what the agent waits
   * for (every joined child's report, every held call's answer); the loop consumed it, recorded what
   * arrived and made no model call. afterTurn does not run for a pass.
   */
  passed?: boolean;
  /** The agent's state after the loop ran (its own changes over what beforeTurn staged); absent when the loop did not run. */
  state?: Record<string, Json>;
  /** The host had an onModelFailure hook to offer the failure to: the model could not be reached. */
  failure?: ModelFailure;
}

/** Thrown through the turn when the model failed and no onModelFailure hook answered. */
const modelFailed = Symbol('arbor.modelFailed');

/** One bound agent definition. Every method the Go loader calls lives here. */
export interface Activation {
  /** An agent: the loop with its hooks around it. An actor's activation is `ActorActivation`. */
  readonly kind: 'agent';
  /** Wire-form instructions: a literal, "prompt:<id>", or "var:<NAME>". Empty = no loop. */
  readonly instructions: string;
  readonly defaults: JsonObject;
  /** Hook names that have at least one hook (module or developer). */
  readonly hooks: HookName[];
  /**
   * The agent's receive, as an actor's: run over a batch (JSON Message[]) once per step. It handles the
   * lifecycle messages itself (a batch holding a boot runs the boot hooks; one holding a terminate, the
   * terminate hooks) and runs the loop with its hooks around it over the rest. Resolves to JSON `{}`, or
   * `{"failed": true}` when the model could not be reached and no onModelFailure hook answered.
   */
  receive(messages: string): Promise<string>;
  /**
   * The report hook over messages the loop drained mid-turn (JSON Message[], as a receive's batch): a
   * child report that arrived while the turn ran, merged at a step boundary (docs/model.md §7.2). Runs
   * the report hooks when a child report is among them, as receive does for its batch; resolves to `{}`.
   * The host calls it only when a report hook is attached.
   */
  report(messages: string): Promise<string>;
  /** JSON ToolInfo[]. */
  tools(): string;
  /** Call a tool handler with JSON args; resolves to the JSON result. The hooks are the host's to call. */
  callTool(name: string, args: string): Promise<string>;
  /** A tool's `before` hook over the model's JSON args; resolves to the JSON args the handler (or its answer) gets. */
  beforeTool(name: string, args: string): Promise<string>;
  /** A tool's `after` hook over the JSON result and `before`'s JSON args; resolves to the JSON result the model reads. */
  afterTool(name: string, result: string, args: string): Promise<string>;
}

const answerTag = Symbol('arbor.answer');
const holdTag = Symbol('arbor.hold');

/** A hold as ctx builds it: the marker, and what the host records when a handler returns it. */
type HoldMarker = Hold & { [holdTag]: true; wire: Json };

function isHold(x: unknown): x is HoldMarker {
  return typeof x === 'object' && x !== null && (x as { [k: symbol]: unknown })[holdTag] === true;
}

function isAnswer(x: unknown): x is Answer {
  return typeof x === 'object' && x !== null && (x as { [k: symbol]: unknown })[answerTag] === true;
}

/** The turn's result when a hook answered in the loop's place: a typed agent's carries the value. */
function answered(a: Answer): TurnResult {
  const out: TurnResult = { reply: a.text, streamed: false, answered: true };
  if (a.value !== undefined) out.value = a.value;
  return out;
}

/**
 * Bind one definition to the host for one activation. An `actor()` runs its own receive
 * (actorRuntime.ts); an `agent()` is an actor whose receive is the loop, driven here: its hooks run
 * in order around the host's loop operation.
 */
export function activate(bundle: Bundle, def: AgentDef<any> | ActorDef<any, any>, host: Host): Activation | ActorActivation {
  if (isActorDef(def)) return activateActor(bundle, def, host);
  return activateAgent(bundle, def as AgentDef<any>, host);
}

function activateAgent(bundle: Bundle, agent: AgentDef<any>, host: Host): Activation {
  const session = JSON.parse(host.session) as SessionInfo;
  const info = JSON.parse(host.agent) as AgentInfo;
  const modules: readonly Module<any>[] = agent.modules;
  const tools = new Map<string, ToolDef<any>>();
  for (const m of modules) {
    for (const t of m.tools ?? []) {
      if (tools.has(t.name)) throw new Error(`agent ${agent.name}: tool ${JSON.stringify(t.name)} is declared by two modules`);
      tools.set(t.name, t);
    }
  }
  // A skill's tools that are not base tools: offered only while the skill is loaded (the loop
  // decides; the host hands them over marked).
  const skillOnly = new Set<string>();
  for (const r of agent.skillRefs) {
    for (const t of r.skill.tools) {
      if (tools.has(t.name)) continue;
      tools.set(t.name, t);
      skillOnly.add(t.name);
    }
  }
  // Module hooks in attachment order, then the developer's.
  const layers: Hooks<any>[] = [...modules.map((m) => m.hooks ?? {}), agent.hookSet];
  const hooksOf = <H extends HookName>(name: H): NonNullable<Hooks<any>[H]>[] =>
    layers.map((l) => l[name]).filter((h): h is NonNullable<Hooks<any>[H]> => h !== undefined);
  const hookNames: HookName[] = ['boot', 'beforeTurn', 'afterTurn', 'turn', 'report', 'terminate', 'onModelFailure'];
  const present = hookNames.filter((h) => hooksOf(h).length > 0);

  // The ctx of the current run; tool calls from the loop share it so they
  // see the same batch and state.
  let current: Ctx | undefined;
  // a typed reply (`.reply(schema)`): answers are values, and the reply is { text, value }
  const typed = agent.replyDecl !== undefined;
  const build = (messages: AnyMessage[]): Ctx => {
    const ctx = baseCtx(bundle, host, session, info, messages, typed ? agent.name : undefined);
    for (const m of modules) {
      if (m.extend) Object.assign(ctx, m.extend(ctx));
    }
    current = ctx;
    return ctx;
  };
  const journal = (entry: JsonObject) => host.journal(JSON.stringify(entry));
  const call = async (op: HostOp, args: JsonResult): Promise<Json> => JSON.parse(await host.call(op, JSON.stringify(args))) as Json;

  const runEvent = async (name: 'boot' | 'report' | 'terminate', ctx: Ctx) => {
    for (const h of hooksOf(name)) await h(ctx);
    if (hooksOf(name).length > 0) journal({ role: 'hook', name });
  };

  // whether the loop ran (and journaled the batch it was handed) in this receive, and whether it passed
  let loopRan = false;
  let loopPassed = false;
  const runTurn = async (ctx: Ctx): Promise<boolean> => {
    // a report hook runs on every report, a pass's too: a report arrived
    if (ctx.messages.some((m) => m.kind === 'child_report')) await runEvent('report', ctx);

    // A pass (docs/2026-10-04-design-agent.md decision 1: the batch does not complete what the agent waits
    // for, a joined child's report or a held call's answer) is no turn of the agent's: the loop
    // consumes and records the batch, and none of a turn's hooks runs (beforeTurn, turn,
    // afterTurn). The host says so before they would (domain.TurnPasses); asked only when one
    // is attached.
    // The host also says whether the batch completes the agent's held calls (domain.TurnSettles):
    // a beforeTurn that answers such a turn has the loop settle them first, so the answer is
    // applied and not only journaled (defect pass P2).
    const asked =
      hooksOf('beforeTurn').length > 0 || hooksOf('turn').length > 0
        ? ((await call('loop.passes', { messages: ctx.messages as unknown as Json })) as { passes?: boolean; settles?: boolean })
        : {};
    const passing = asked.passes === true;

    let answer: Answer | undefined;
    for (const h of passing ? [] : hooksOf('beforeTurn')) {
      const r = await h(ctx);
      if (r === undefined) continue;
      if (!isAnswer(r)) throw new Error(`agent ${agent.name}: beforeTurn must return nothing or ctx.answer(text), got ${typeof r}`);
      answer = r;
      break;
    }
    if (!passing && hooksOf('beforeTurn').length > 0) journal({ role: 'hook', name: 'beforeTurn', answered: answer !== undefined });

    let result: TurnResult;
    if (answer) {
      if (asked.settles === true) {
        const r = (await call('loop', { messages: ctx.messages as unknown as Json, settle: true })) as unknown as LoopReply;
        if (r.ran) loopRan = true;
        if (r.state) info.state = r.state;
      }
      result = answered(answer);
    } else {
      const loop = async (): Promise<TurnResult> => {
        const r = (await call('loop', { messages: ctx.messages as unknown as Json })) as unknown as LoopReply;
        if (r.ran) loopRan = true;
        if (r.passed) loopPassed = true;
        // The loop's state (approval records, loaded tools) is the current state
        // now: afterTurn reads it and a setState there builds on it, not over it.
        if (r.state) info.state = r.state;
        if (r.failure) {
          // the model could not be reached: the hook may answer in its place (§8)
          let answer: Answer | undefined;
          for (const h of hooksOf('onModelFailure')) {
            const a = await h(ctx, r.failure);
            if (a === undefined) continue;
            if (!isAnswer(a)) throw new Error(`agent ${agent.name}: onModelFailure must return nothing or ctx.answer(text), got ${typeof a}`);
            answer = a;
            break;
          }
          if (hooksOf('onModelFailure').length > 0) journal({ role: 'hook', name: 'onModelFailure', answered: answer !== undefined });
          if (!answer) throw { [modelFailed]: true, failure: r.failure };
          return answered(answer);
        }
        const out: TurnResult = { reply: r.reply ?? undefined, streamed: r.streamed, answered: false };
        if (r.value !== undefined && r.value !== null) out.value = r.value;
        return out;
      };
      // turn hooks nest: the first attached is outermost; the developer's is innermost.
      const next = (passing ? [] : hooksOf('turn')).reduceRight<() => Promise<TurnResult>>((inner, h) => async () => {
        const r = await h(ctx, inner);
        if (!r || typeof r !== 'object') throw new Error(`agent ${agent.name}: turn hook must return the result of next()`);
        return r;
      }, loop);
      result = await next();
      if (!passing && hooksOf('turn').length > 0) journal({ role: 'hook', name: 'turn' });
    }

    // a pass is not a turn of the agent's: nothing was said, so nothing comes after it
    if (loopPassed) return false;
    const streamedReply = result.reply;
    const valueBefore = JSON.stringify(result.value);
    for (const h of hooksOf('afterTurn')) await h(ctx, result);
    if (hooksOf('afterTurn').length > 0) journal({ role: 'hook', name: 'afterTurn' });
    if (typed) {
      // The text follows the value: a value afterTurn replaced (or changed in place) is the reply,
      // its JSON the text; an edit of the text alone does not stand. The host holds the value to
      // the schema when it is emitted (a value that breaks it fails the step).
      const after = JSON.stringify(result.value);
      let text = streamedReply;
      if (after !== valueBefore) text = after;
      else if (result.reply !== streamedReply) host.log('warn', 'afterTurn changed the text of a typed reply; the text follows its value: edit result.value', '{}');
      if (result.value !== undefined || (text !== undefined && text !== null && text !== '')) {
        const payload: { [k: string]: Json } = { text: text ?? '' };
        if (result.value !== undefined) payload['value'] = result.value;
        ctx.emit('reply', payload);
      }
      return result.answered;
    }
    let reply = result.reply;
    if (result.streamed && reply !== streamedReply) {
      host.log('warn', 'afterTurn changed a reply that already streamed; the streamed text stands', '{}');
      reply = streamedReply;
    }
    if (reply !== undefined && reply !== null && reply !== '') ctx.emit('reply', { text: reply });
    return result.answered;
  };

  return {
    kind: 'agent',
    instructions: instructionsRef(agent.config.instructions) ?? '',
    defaults: (modelDefaultsWire(agent.config.defaults) ?? {}) as JsonObject,
    hooks: present,
    async receive(messagesJSON) {
      // The batch, as the host hands it over: a message the unfinished turn this one resumes had
      // already consumed is marked resumed (the loop continues from its journal, so it is not new).
      const delivered = JSON.parse(messagesJSON) as DeliveredWire[];
      // A member never hears its own words back (docs/model.md §3 "The relay"): a relay's re-emission
      // of what this agent sent is consumed here, unseen by its hooks, its loop and its window. A batch
      // that held nothing else runs nothing.
      const wire = delivered.filter((m) => !ownRelayEcho(bundle, info.id, m));
      if (delivered.length > 0 && wire.length === 0) return '{}';
      // An agent that others listen to emits what it heard (docs/2026-10-04-design-agent.md 3d): each inbound
      // message of a kind it declares (.heard(), or a listener's .wiretap() inbound kinds) is a
      // `heard` entry for no participant, with this step. A resumed turn's batch emits again: the
      // step that would have carried it was not committed.
      const heard = new Set((info as AgentInfo & { heard?: string[] }).heard ?? []);
      for (const m of wire) {
        if (!heard.has(m.kind)) continue;
        host.effect('heard', JSON.stringify({ type: m.kind, from: m.from, sender: senderOf(m), body: m.payload ?? null }));
      }
      // The hooks and the loop read a delivery as they did before bindings (present.ts).
      const all = wire.map((m) => presentToAgent(m)) as unknown as (AnyMessage & { resumed?: boolean })[];
      const fresh = all.filter((m) => !m.resumed);
      const isBoot = (m: AnyMessage) => m.kind === 'boot';
      // the messages this receive journals itself, by their place in the batch: what no loop saw
      const unseen = (keep: (m: AnyMessage) => boolean) => all.flatMap((m, i) => (!m.resumed && keep(m) ? [i] : []));
      let journalAt: number[];
      loopRan = false;
      loopPassed = false;
      if (all.some((m) => m.kind === 'terminate')) {
        // a batch holding a terminate closes the agent: its terminate hooks run, the loop does not
        await runEvent('terminate', build(fresh));
        journalAt = unseen(() => true);
      } else {
        const boots = all.filter(isBoot);
        if (boots.length > 0) await runEvent('boot', build(fresh.filter(isBoot)));
        // a boot that carries a task (a spawned child's) is also the agent's first turn
        const tasked = boots.some(hasTask);
        // a batch with nothing new is a resumed turn: the loop continues from its journal
        if (tasked || all.length === 0 || all.some((m) => !isBoot(m))) {
          try {
            await runTurn(build(fresh.filter((m) => tasked || !isBoot(m))));
          } catch (e) {
            if (typeof e === 'object' && e !== null && (e as { [modelFailed]?: boolean })[modelFailed]) {
              return JSON.stringify({ failed: true });
            }
            throw e;
          }
        }
        journalAt = unseen((m) => !loopRan || (isBoot(m) && !tasked));
      }
      // journaled as the agent read them (a delivery presented as before bindings)
      if (journalAt.length > 0) {
        host.effect('journalFirst', JSON.stringify({ at: journalAt, as: journalAt.map((i) => ({ kind: all[i]!.kind, payload: all[i]!.payload ?? null })) }));
      }
      return '{}';
    },
    async report(messagesJSON) {
      // what the loop drained mid-turn, read as a receive reads its batch
      const delivered = JSON.parse(messagesJSON) as DeliveredWire[];
      const all = delivered.filter((m) => !ownRelayEcho(bundle, info.id, m)).map((m) => presentToAgent(m)) as unknown as AnyMessage[];
      if (!all.some((m) => m.kind === 'child_report')) return '{}';
      // the turn's own ctx stays the one its tools share
      const turn = current;
      try {
        await runEvent('report', build(all));
      } finally {
        current = turn;
      }
      return '{}';
    },
    tools() {
      const out: ToolInfo[] = [];
      for (const t of tools.values()) {
        const info: ToolInfo = { name: t.name, description: t.description, params: t.params };
        for (const k of ['readOnly', 'idempotent', 'destructive'] as const) {
          if (t.annotations?.[k]) info.annotations = { ...info.annotations, [k]: true };
        }
        if (t.annotations?.interrupted !== undefined) info.annotations = { ...info.annotations, interrupted: t.annotations.interrupted };
        if (t.needsApproval) {
          info.annotations = { ...info.annotations, needsApproval: true };
          if (typeof t.needsApproval === 'object') info.annotations.approvalTo = approvalToWire(t.needsApproval.to, `tool ${t.name}: needsApproval`);
        }
        if (t.runsOn === 'client') {
          info.runs_on = 'client';
          if (t.to !== undefined && t.to !== 'speaker') info.to = t.to;
          if (t.timeout !== undefined) info.timeout = t.timeout;
        }
        if (t.retry !== undefined) info.retry = t.retry;
        if (t.output !== undefined) info.output = t.output;
        const hooks = (['before', 'after'] as const).filter((h) => typeof t[h] === 'function');
        if (hooks.length) info.hooks = hooks;
        if (t.runsOn !== 'client' && typeof t.handler !== 'function') info.mock = true;
        if (skillOnly.has(t.name)) info.skillOnly = true;
        out.push(info);
      }
      return JSON.stringify(out);
    },
    async callTool(name, argsJSON) {
      const t = toolNamed(name);
      if (t.runsOn === 'client') throw new Error(`agent ${agent.name}: ${name} is a client tool; the client answers its calls`);
      if (typeof t.handler !== 'function') throw new Error(`agent ${agent.name}: ${name} is a mock tool; the model answers its calls`);
      const ctx = current ?? build([]);
      const result = await t.handler(JSON.parse(argsJSON) as JsonObject, ctx);
      if (isHold(result)) {
        // held, not finished (docs/model.md §7.3c): recorded on this call's scope
        host.effect('hold', JSON.stringify(result.wire));
        return 'null';
      }
      return JSON.stringify(result === undefined ? null : result);
    },
    async beforeTool(name, argsJSON) {
      const t = toolNamed(name);
      if (typeof t.before !== 'function') throw new Error(`agent ${agent.name}: ${name} has no before hook`);
      const args = await t.before(JSON.parse(argsJSON) as JsonObject, current ?? build([]));
      if (isHold(args)) throw new Error(`tool ${name}: before returns the arguments; only the handler holds a call`);
      if (args === null || typeof args !== 'object' || Array.isArray(args)) throw new Error(`tool ${name}: before returns the arguments, an object`);
      return JSON.stringify(args);
    },
    async afterTool(name, resultJSON, argsJSON) {
      const t = toolNamed(name);
      if (typeof t.after !== 'function') throw new Error(`agent ${agent.name}: ${name} has no after hook`);
      const result = await t.after(JSON.parse(resultJSON) as Json, JSON.parse(argsJSON) as JsonObject, current ?? build([]));
      if (isHold(result)) throw new Error(`tool ${name}: after returns the result; only the handler holds a call`);
      return JSON.stringify(result === undefined ? null : result);
    },
  };

  function toolNamed(name: string): ToolDef<any> {
    const t = tools.get(name);
    if (!t) throw new Error(`agent ${agent.name}: no tool named ${JSON.stringify(name)}`);
    return t;
  }
}

/** Whether a boot carries a task for the agent: a spawned child's does, a root's is empty. */
function hasTask(m: AnyMessage): boolean {
  const p = m.payload as unknown;
  if (typeof p !== 'object' || p === null || Array.isArray(p)) return false;
  const task = (p as { task?: unknown }).task;
  return typeof task === 'string' && task.trim() !== '';
}

/** An extension event kind: dotted lower snake case segments, at least two (domain.ValidEventKind). */
const eventKindRE = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;
/** domain.MaxEventPayloadBytes. */
const maxEventPayloadBytes = 64 * 1024;
/** domain.MaxFactsPerExtract. */
const maxFactsPerExtract = 100;
/** domain.MaxFactFieldChars. */
const maxFactFieldChars = 400;

function utf8Length(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) n += 1;
    else if (c < 0x800) n += 2;
    else if (c >= 0xd800 && c <= 0xdbff) {
      n += 4;
      i++;
    } else n += 3;
  }
  return n;
}

/** typed is the agent's name when it declares a typed reply (`.reply(schema)`): its answers are values. */
function baseCtx(bundle: Bundle, host: Host, session: SessionInfo, agent: AgentInfo, messages: AnyMessage[], typed?: string): Ctx {
  const participants = Object.freeze(((host.participants ? JSON.parse(host.participants) : []) as ParticipantInfo[]).map((p) => Object.freeze({ ...p })));
  const effect = (kind: EffectKind, payload: JsonResult): Json => JSON.parse(host.effect(kind, JSON.stringify(payload))) as Json;
  const call = async (op: HostOp, args: JsonResult): Promise<Json> => JSON.parse(await host.call(op, JSON.stringify(args))) as Json;
  // an agent's hooks and tools run in no recorded call of their own: a tool call names itself (the host)
  const use = moduleUse(call, () => '');
  // the inbox control: the getter asks the host, so a verb earlier in the step is reflected
  const inbox = inboxOf(effect as never);
  Object.defineProperty(agent, 'inbox', { get: () => inbox.read(), enumerable: true, configurable: true });

  const conns = connectionsOf(call);
  const ctx: Ctx = {
    session,
    agent,
    principal: principalOf(agent),
    participants,
    messages,
    needConnection: conns.needConnection,
    connections: conns.connections,
    answer(reply: string | JsonResultObject): Answer {
      if (typed !== undefined) {
        // a typed agent's answer is its value; the host holds it to the schema when it is emitted
        if (reply === null || typeof reply !== 'object' || Array.isArray(reply)) {
          throw new Error(`answer(value): agent ${typed} declares a typed reply: answer with its value, an object, not text`);
        }
        const value = JSON.parse(JSON.stringify(reply)) as JsonObject;
        return Object.freeze({ [answerTag]: true, text: JSON.stringify(value), value }) as unknown as Answer;
      }
      if (typeof reply !== 'string') throw new Error('answer(text): text must be a string; only an agent that declares .reply(schema) answers with a value');
      return Object.freeze({ [answerTag]: true, text: reply }) as unknown as Answer;
    },
    emit(kind: string, payload: JsonResult, opts?: EmitOptions) {
      effect('emit', opts === undefined ? { kind, payload } : emitWire(kind, payload, opts));
    },
    send(to: string, kind: MessageKind, payload: JsonResult) {
      return handleOf(effect('send', { to, kind, payload }));
    },
    withdraw(handle: string) {
      return withdrawWith(effect as (kind: string, payload: Json) => Json, handle);
    },
    async instances(definition) {
      const name = agentName(definition);
      if (typeof name !== 'string' || name === '') throw new Error('instances(definition): name an instanced root');
      return (await call('instances', { definition: name })) as unknown as InstanceInfo[];
    },
    spawn(template, args: JsonResult, opts?: SpawnOptions): SpawnHandle {
      const name = agentName(template);
      bundle.agent(name); // throws early on an unknown template
      const payload: { [k: string]: JsonResult } = { template: name, args };
      if (opts?.name !== undefined) payload['name'] = opts.name;
      if (opts?.summary !== undefined) payload['summary'] = opts.summary;
      if (opts?.for !== undefined) payload['for'] = spawnFor(opts.for);
      return effect('spawn', payload) as unknown as SpawnHandle;
    },
    wake(opts: WakeOptions) {
      return handleOf(effect('wake', { in: opts.in, kind: opts.kind ?? 'wake', payload: opts.payload ?? null }));
    },
    terminate(childId?: string) {
      // A child goes with its whole subtree; the host records the intent as
      // a terminate effect {agent, subtree: true} (see docs/scripting.md).
      effect('terminate', childId === undefined ? {} : { agent: childId, subtree: true });
    },
    setState(patch) {
      // a patch is a shallow merge: a key the patch holds undefined is left as it is (the host's
      // encoding would drop it from the new state, which would delete it); null is a value
      // (and a function's whole state is held to what the host encodes: no undefined key stays)
      const merged = typeof patch === 'function' ? patch(agent.state) : { ...agent.state, ...Object.fromEntries(Object.entries(patch).filter(([, v]) => v !== undefined)) };
      const next = JSON.parse(JSON.stringify(merged)) as JsonObject;
      agent.state = next;
      effect('setState', { state: next });
    },
    transition(phase: string) {
      agent.phase = phase;
      effect('transition', { phase });
    },
    setLabel(key: string, value: string | boolean | number) {
      effect('setLabel', { key, value: String(value) });
      session.labels[key] = String(value);
    },
    cost(micros: number, opts?: { name?: string; source?: string }) {
      if (!Number.isInteger(micros) || micros < 0) throw new Error('cost(micros): a whole number of micro-dollars, 0 or more');
      const payload: { [k: string]: Json } = { micros };
      if (opts?.name !== undefined) payload['name'] = opts.name;
      if (opts?.source !== undefined) payload['source'] = opts.source;
      effect('toolCost', payload);
    },
    event(kind: string, payload: JsonResult) {
      if (typeof kind !== 'string' || !eventKindRE.test(kind)) {
        throw new Error(`event(kind): ${JSON.stringify(kind)} must be namespaced lower snake case, e.g. ext.thing_happened`);
      }
      const body = JSON.stringify(payload === undefined ? {} : payload);
      if (body === undefined) throw new Error(`event(${kind}): payload must be a JSON value`);
      if (utf8Length(body) > maxEventPayloadBytes) throw new Error(`event(${kind}): payload is ${utf8Length(body)} bytes; at most ${maxEventPayloadBytes}`);
      host.effect('event', JSON.stringify({ kind, payload: JSON.parse(body) as Json }));
    },
    progress(text: string) {
      if (typeof text !== 'string') throw new Error('progress(text): text must be a string');
      effect('progress', { text });
    },
    summary(text: string) {
      if (typeof text !== 'string') throw new Error('summary(text): text must be a string');
      effect('summary', { text });
    },
    get approved() {
      const info = effect('callInfo', {}) as { approved: { by: string; note: string } | null };
      return info.approved ?? null;
    },
    get idempotencyKey() {
      const info = effect('callInfo', {}) as { idempotency_key?: string | null };
      return info.idempotency_key ?? null;
    },
    needsApproval(reason: string, opts?: { to?: ApprovalTo }): Hold {
      if (typeof reason !== 'string' || reason.trim() === '') throw new Error('needsApproval(reason): say why the call needs approval');
      const wire: { [k: string]: Json } = { reason: 'approval', prompt: reason };
      if (opts?.to !== undefined) wire['to'] = approvalToWire(opts.to, 'needsApproval(reason, { to })');
      return Object.freeze({ [holdTag]: true, reason: 'approval', wire }) as unknown as Hold;
    },
    pending(opts: { correlation: string; timeout?: Duration }): Hold {
      if (!opts || typeof opts.correlation !== 'string' || opts.correlation.trim() === '') throw new Error('pending({ correlation }): correlation names the job');
      const wire: { [k: string]: Json } = { reason: 'external', correlation: opts.correlation };
      if (opts.timeout !== undefined) wire['timeout'] = opts.timeout;
      return Object.freeze({ [holdTag]: true, reason: 'external', wire }) as unknown as Hold;
    },
    completionToken(): string {
      return (effect('callToken', {}) as { token: string }).token;
    },
    extract(facts: Fact[]) {
      if (!Array.isArray(facts) || facts.length === 0) throw new Error('extract(facts): at least one fact is required');
      if (facts.length > maxFactsPerExtract) throw new Error(`extract(facts): at most ${maxFactsPerExtract} facts per call; got ${facts.length}`);
      for (const f of facts) {
        if (!f || typeof f.subject !== 'string' || f.subject.trim() === '') throw new Error('extract(facts): subject is required');
        if (typeof f.predicate !== 'string' || f.predicate.trim() === '') throw new Error('extract(facts): predicate is required');
        for (const [k, v] of Object.entries(f)) {
          if (typeof v === 'string' && v.length > maxFactFieldChars) {
            throw new Error(`extract(facts): ${k} is ${v.length} chars; at most ${maxFactFieldChars}`);
          }
        }
      }
      effect('extract', { facts } as unknown as Json);
    },
    outcome(result: Outcome) {
      // an outcome is an outbox row even from an agent nobody tails: the host routes the kind
      effect('emit', { kind: 'outcome', payload: { end_reason: 'resolved', ...result } as unknown as Json });
    },
    endSession(outcome?: Partial<Outcome>) {
      if (outcome !== undefined && (outcome === null || typeof outcome !== 'object' || Array.isArray(outcome))) throw new Error('endSession(outcome): outcome is { status?, end_reason?, summary?, artifacts?, successor? }');
      // the host checks the declaration and fills in the outcome (domain.EndSessionOutcome)
      effect('endSession', outcome === undefined ? {} : { outcome: outcome as unknown as Json });
    },
    refuse: inbox.refuse,
    accept: inbox.accept,
    scratch: {
      async get(key: string) {
        const r = (await call('scratch.get', { key })) as { found: boolean; value: Json };
        return r.found ? r.value : undefined;
      },
      async set(key: string, value: Json, opts?: { ttl?: Duration }) {
        await call('scratch.set', { key, value, ttl: opts?.ttl ?? null });
      },
      async del(key: string) {
        await call('scratch.del', { key });
      },
    },
    log(level: LogLevel, msg: string, attrs?: JsonObject) {
      host.log(level, msg, JSON.stringify(attrs ?? {}));
    },
    llm: {
      async text(prompt: string) {
        const r = (await call('llm.text', { prompt })) as { text: string };
        return r.text;
      },
    },
    use,
    memory: memoryOf(use),
  };
  // Host operations for capability modules (ctx.artifacts); not part of the public ctx.
  Object.defineProperty(ctx, hostCallKey, { value: call, enumerable: false });
  // The raw effect, for a behavior the library ships (a2a.ts).
  Object.defineProperty(ctx, effectKey, { value: effect, enumerable: false });
  return ctx;
}
