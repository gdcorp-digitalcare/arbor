// Built-in capabilities whose whole job is to land config in the manifest:
// tools (read by the loop runner), wiretap, wake, clientEvents (read by the
// runtime). Agent methods construct these; apps do not import them.

import { agentName, isReservedToolName } from '../agent';
import { approvalToWire, checkInterrupted } from '../clienttool';
import type { AgentRef, Duration, Json, JsonObject, MessageKind, Module, ToolDef } from '../types';

// ---- tools ------------------------------------------------------------------

/**
 * How the resolved tools reach the model (docs/model.md §6, progressive loading). Past
 * `threshold` resolved tools the model is offered the platform tools, the `core` ones, the
 * ones it loaded, and `tool_search`/`tool_load`/`tool_unload` to change that set.
 */
export interface ToolsOptions {
  /** `'progressive'` (the default) defers tools past the threshold; `'all'` offers every tool on every call. */
  loading?: 'progressive' | 'all';
  /** How many resolved tools are offered whole before loading turns progressive. Default 24. */
  threshold?: number;
  /** Tools offered on every call whatever is loaded: names or selectors over the resolved set. */
  core?: string[];
  /** Bound on the loaded set; the least recently used leaves first. Default 32. */
  maxLoaded?: number;
}

const selectorPattern = /^(\*|[^\s*]+(\.\*)?)$/;

function checkSelector(where: string, s: unknown): string {
  if (typeof s !== 'string' || !selectorPattern.test(s)) {
    throw new Error(`${where}: ${JSON.stringify(s)} is not a tool selector (a name, prefix.*, or *)`);
  }
  return s;
}

/**
 * `.tools('dns.*', 'billing.lookup', { loading, threshold, core, maxLoaded })`: host tool
 * selectors the loop runner resolves; the last argument may be the loading options.
 */
export function toolsModule(args: (string | ToolsOptions)[]): Module {
  let opts: ToolsOptions = {};
  const last = args[args.length - 1];
  if (last !== null && typeof last === 'object' && !Array.isArray(last)) {
    opts = last;
    args = args.slice(0, -1);
  }
  if (args.length === 0) throw new Error('tools(): at least one selector is required');
  const config: JsonObject = { select: args.map((s) => checkSelector('tools()', s)) };
  for (const k of Object.keys(opts)) {
    if (!['loading', 'threshold', 'core', 'maxLoaded'].includes(k)) throw new Error(`tools(): unknown option ${JSON.stringify(k)}`);
  }
  if (opts.loading !== undefined) {
    if (opts.loading !== 'progressive' && opts.loading !== 'all') throw new Error(`tools(): loading must be 'progressive' or 'all', not ${JSON.stringify(opts.loading)}`);
    config['loading'] = opts.loading;
  }
  if (opts.threshold !== undefined) {
    if (!Number.isInteger(opts.threshold) || opts.threshold <= 0) throw new Error('tools(): threshold must be a positive integer');
    config['threshold'] = opts.threshold;
  }
  if (opts.core !== undefined) {
    if (!Array.isArray(opts.core)) throw new Error('tools(): core must be a list of tool names or selectors');
    config['core'] = opts.core.map((s) => checkSelector('tools() core', s));
  }
  if (opts.maxLoaded !== undefined) {
    if (!Number.isInteger(opts.maxLoaded) || opts.maxLoaded <= 0) throw new Error('tools(): maxLoaded must be a positive integer');
    config['max_loaded'] = opts.maxLoaded;
  }
  return { name: 'tools', config };
}

// ---- script tool ------------------------------------------------------------

const toolNamePattern = /^[a-zA-Z0-9_-]{1,64}$/;

/**
 * `.tool(def)`: one script tool without a module wrapper. Sugar for
 * `.use({ name: def.name, tools: [def] })`, so the manifest carries
 * `modules[def.name]` exactly as it would for any module without config.
 */
export function scriptToolModule(def: ToolDef<any>): Module {
  checkToolDef(def, 'tool()');
  return { name: def.name, tools: [def as ToolDef] };
}

/** The shape every script tool must have (`.tool()`, a skill's tools); throws naming where. */
export function checkToolDef(def: ToolDef<any>, where: string): void {
  if (!def || typeof def !== 'object') throw new Error(`${where}: a tool definition is required`);
  if (typeof def.name !== 'string' || !toolNamePattern.test(def.name)) {
    throw new Error(`${where}: ${JSON.stringify(def.name)} is not a tool name (1-64 of letters, digits, '_', '-')`);
  }
  if (typeof def.description !== 'string' || !def.description.trim()) {
    throw new Error(`${where}: ${JSON.stringify(def.name)} needs a description`);
  }
  if (!def.params || typeof def.params !== 'object' || Array.isArray(def.params) || def.params['type'] !== 'object') {
    throw new Error(`${where}: ${JSON.stringify(def.name)} params must be an object schema ({ type: 'object', ... })`);
  }
  checkToolShape(def, where);
  if (def.needsApproval !== undefined && typeof def.needsApproval !== 'boolean') {
    if (typeof def.needsApproval !== 'object' || def.needsApproval === null) throw new Error(`${where}: ${JSON.stringify(def.name)} needsApproval is true or { to }`);
    approvalToWire(def.needsApproval.to, `${where}: ${JSON.stringify(def.name)} needsApproval`);
  }
  if (isReservedToolName(def.name)) {
    throw new Error(`${where}: ${def.name} is a platform tool; the runtime gives it from its host module (docs/model.md §6), name your tool something else`);
  }
  if (def.retry !== undefined) checkToolRetry(def.retry, `${where}: ${JSON.stringify(def.name)}`);
  if (def.annotations !== undefined) checkToolAnnotations(def.annotations, `${where}: ${JSON.stringify(def.name)}`);
}

/** The annotations a script tool may declare (domain.ToolAnnotations' readOnly, idempotent, destructive, interrupted). */
const toolAnnotationKeys = ['readOnly', 'idempotent', 'destructive', 'interrupted'];

/**
 * A tool's annotations are `{ readOnly?, idempotent?, destructive?, interrupted? }`, the first
 * three booleans, never `readOnly` with `destructive`, and `interrupted` one of
 * `interruptedValues`; throws naming where. The turn's other flags (`needsApproval`, a
 * turn-ending tool) have their own surfaces.
 */
export function checkToolAnnotations(a: unknown, where: string): void {
  if (typeof a !== 'object' || a === null || Array.isArray(a)) throw new Error(`${where}: annotations is { readOnly?, idempotent?, destructive?, interrupted? }`);
  for (const [k, v] of Object.entries(a)) {
    if (!toolAnnotationKeys.includes(k)) {
      throw new Error(`${where}: unknown annotation ${JSON.stringify(k)} (a script tool declares readOnly, idempotent, destructive or interrupted)`);
    }
    if (k === 'interrupted') {
      checkInterrupted(v, where, 'annotations.interrupted');
      continue;
    }
    if (typeof v !== 'boolean') throw new Error(`${where}: annotations.${k} is true or false`);
  }
  const x = a as { readOnly?: boolean; destructive?: boolean };
  if (x.readOnly && x.destructive) throw new Error(`${where}: a tool cannot be both readOnly and destructive`);
}

/**
 * A tool's output schema, hooks and handler (docs/2026-10-21-design-eval.md §5.6): `output` is a JSON Schema
 * object, `before` and `after` are functions, and a tool with no handler (a mock) has an output
 * schema, since it is what the model answers against; throws naming where.
 */
export function checkToolShape(def: ToolDef<any>, where: string): void {
  const name = JSON.stringify(def.name);
  if (def.output !== undefined && (!def.output || typeof def.output !== 'object' || Array.isArray(def.output))) {
    throw new Error(`${where}: ${name} output must be a JSON Schema object`);
  }
  for (const hook of ['before', 'after'] as const) {
    if (def[hook] !== undefined && typeof def[hook] !== 'function') throw new Error(`${where}: ${name} ${hook} must be a function`);
  }
  if (def.handler !== undefined && typeof def.handler !== 'function') throw new Error(`${where}: ${name} handler must be a function`);
  if (def.handler === undefined && def.runsOn !== 'client' && def.output === undefined) {
    throw new Error(
      `${where}: ${name} needs a handler function, or an output schema to be a mock tool (answered by the model where the environment's tools.mock is generate)`,
    );
  }
}

/**
 * A tool's retry has the shape `{ attempts, backoff?: { initial?, max?, factor? }, deadline? }`;
 * throws naming where. The bounds (2 to 10 attempts, the durations' ranges) are checked at build
 * (domain.ToolRetry), where a duration is parsed.
 */
function checkToolRetry(retry: unknown, where: string): void {
  const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
  const isDuration = (v: unknown) => typeof v === 'string' || typeof v === 'number';
  if (!isObject(retry)) throw new Error(`${where}: retry is { attempts, backoff?, deadline? }`);
  for (const k of Object.keys(retry)) {
    if (k !== 'attempts' && k !== 'backoff' && k !== 'deadline') throw new Error(`${where}: unknown retry option ${JSON.stringify(k)}`);
  }
  if (!Number.isInteger(retry['attempts'])) throw new Error(`${where}: retry.attempts is a whole number, how many times the tool may run in all`);
  if (retry['deadline'] !== undefined && !isDuration(retry['deadline'])) throw new Error(`${where}: retry.deadline is a duration ('30s' or milliseconds)`);
  const b = retry['backoff'];
  if (b === undefined) return;
  if (!isObject(b)) throw new Error(`${where}: retry.backoff is { initial?, max?, factor? }`);
  for (const k of Object.keys(b)) {
    if (k !== 'initial' && k !== 'max' && k !== 'factor') throw new Error(`${where}: unknown retry.backoff option ${JSON.stringify(k)}`);
  }
  for (const k of ['initial', 'max'] as const) {
    if (b[k] !== undefined && !isDuration(b[k])) throw new Error(`${where}: retry.backoff.${k} is a duration ('1s' or milliseconds)`);
  }
  if (b['factor'] !== undefined && typeof b['factor'] !== 'number') throw new Error(`${where}: retry.backoff.factor is a number`);
}

// ---- docs -------------------------------------------------------------------

/**
 * `.docs({ search: true, paths? })` (docs/scripting.md "Reference files and search"): the model gets
 * `doc_search` and `doc_read` over the reference files the bundle ships (docs/**\/*.md, .txt), or
 * only those matching `paths` (`'docs/rules/**'`, `'docs/faq.md'`, a directory `'docs/rules'`).
 */
export interface DocsOptions {
  search: boolean;
  paths?: string[];
}

const docPatternRE = /^docs(\/[^/]+)*$/;

export function docsModule(opts: DocsOptions): Module {
  if (!opts || typeof opts !== 'object' || typeof opts.search !== 'boolean') throw new Error('docs(): { search: true, paths? } is required');
  for (const k of Object.keys(opts)) {
    if (k !== 'search' && k !== 'paths') throw new Error(`docs(): unknown option ${JSON.stringify(k)}`);
  }
  const config: JsonObject = { search: opts.search };
  if (opts.paths !== undefined) {
    if (!Array.isArray(opts.paths) || opts.paths.length === 0) throw new Error('docs(): paths is a list of at least one pattern');
    for (const p of opts.paths) {
      if (typeof p !== 'string' || !docPatternRE.test(p)) throw new Error(`docs(): ${JSON.stringify(p)} is not a docs path pattern (docs/..., e.g. 'docs/rules/**')`);
    }
    config['paths'] = [...opts.paths];
  }
  return { name: 'docs', host: 'docs', config };
}

// ---- wiretap ----------------------------------------------------------------

export interface WiretapOptions {
  /** Also tap everything spawned under the source. */
  descendants?: boolean;
  /** Inbound kinds to tap when the source processes them. Default: user_msg, child_report. */
  inbound?: MessageKind[];
  /** Outbound kinds to tap when the source emits them. Default: reply, child_report. */
  outbound?: string[];
  /**
   * Ledger event kinds to tap when the source records them (`park`, `cap_reached`,
   * `turn_crashed`, an extension's `tldr.toolset_loaded`). The tap arrives with
   * `direction: 'event'` and `kind` set to the event kind. Default: none.
   */
  events?: string[];
}

/** The source that taps every agent of the session (the forest) rather than one definition. */
export const wholeForest = '*';

/** A ledger event kind: lower snake case, dot-namespaced for an extension's own kinds. */
const eventKindRE = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$/;

/**
 * `.wiretap(front, {...})`: subscribe to another agent's ledger. `.wiretap('*', {...})` taps the
 * whole forest (every agent of the session); it names no definition, so the bundle looks
 * nothing up and discovers nothing through it.
 */
export function wiretapModule(source: string | AgentRef, opts: WiretapOptions = {}): Module {
  const name = agentName(source);
  if (!name) throw new Error('wiretap(): source is required');
  const config: JsonObject = { source: name };
  if (opts.descendants !== undefined) config['descendants'] = opts.descendants;
  if (opts.events !== undefined) {
    if (!Array.isArray(opts.events)) throw new Error('wiretap(): events must be a list of ledger event kinds');
    for (const k of opts.events) {
      if (typeof k !== 'string' || !eventKindRE.test(k)) {
        throw new Error(`wiretap(): ${JSON.stringify(k)} is not a ledger event kind (${eventKindRE.source})`);
      }
    }
    config['events'] = [...opts.events];
  }
  if (opts.inbound !== undefined) config['inbound'] = [...opts.inbound];
  if (opts.outbound !== undefined) config['outbound'] = [...opts.outbound];
  return {
    name: 'wiretap',
    host: 'wiretap',
    config,
    delivers: ['wiretap'],
    refs: typeof source === 'string' ? [] : [source],
  };
}

// ---- heard ------------------------------------------------------------------

/**
 * `.heard(['user_msg'])`: emit each inbound message of these kinds the agent consumes as a `heard`
 * entry for no participant (`{type, from, sender, body}`), so a listener binds to its outbox like
 * any other source's (docs/2026-10-04-design-agent.md 3d: a binding watches what its source emits, never what it
 * received). A listener's `.wiretap(this, { inbound })` asks for its inbound kinds the same way; the
 * agent emits the union (domain.Manifest.HeardKinds).
 */
export function heardModule(kinds: MessageKind[]): Module {
  if (!Array.isArray(kinds) || kinds.length === 0) throw new Error('heard(): at least one message kind is required');
  for (const k of kinds) {
    if (typeof k !== 'string' || k.trim() === '') throw new Error(`heard(): ${JSON.stringify(k)} is not a message kind`);
  }
  return { name: 'heard', host: 'heard', config: { kinds: [...kinds] } };
}

// ---- wake -------------------------------------------------------------------

export interface WakeConfig {
  debounce?: Duration;
  debounceInitial?: Duration;
  debounceAfterTurns?: number;
  idleCheck?: Duration;
  mergeMidTurn?: boolean;
  maxSteps?: number;
  /** Only these kinds wake the agent; the rest queue and are delivered with the next waking one. Boot, terminate and the agent's own timer wakes always wake. */
  on?: MessageKind[];
  /**
   * Fan-in: activate at `count` due messages, or when the oldest has waited `within`, whichever comes first.
   * `within` is required: a count alone would hold messages that never fill it (the build refuses it).
   */
  batch?: { count?: number; within: Duration };
  /**
   * What a message that becomes due while a turn runs does to it (model.md §7.2a).
   * `steer` (default): it merges at the next step boundary. `redirect`: it cancels the model
   * call in flight (nothing of it is kept) and the call is made again with it; a tool is
   * never killed (a redirect while one runs is steer), and past `maxRedirects` it is steer.
   * Needs `mergeMidTurn`. `interrupt`: it cancels the turn (the call and running tools) and
   * starts the next one; while the agent has live children it is steer.
   */
  onNewMessage?: NewMessagePolicy;
  /** Redirects one turn may make before new messages steer; default 3. */
  maxRedirects?: number;
  /**
   * `client_event` subtypes that wake the agent on their own, past `on` and `batch` (the
   * debounce still applies): `immediate: ['end_evening']`. An answer to a held call (approval,
   * client tool, external work) needs no listing: it always wakes the agent at once.
   */
  immediate?: string[];
}

export type NewMessagePolicy = 'steer' | 'redirect' | 'interrupt';
const newMessagePolicies: readonly NewMessagePolicy[] = ['steer', 'redirect', 'interrupt'];

/** A named runtime wake policy (join, interrupt escalation, ...) with its options. */
export interface WakePolicy {
  policy: string;
  options?: JsonObject;
}

export type WakePreset = 'chat' | 'voice';
export type WakeArg = WakePreset | WakeConfig | WakePolicy;

/** The configs the presets expand to. */
export const wakePresets: Readonly<
  Record<WakePreset, Required<Omit<WakeConfig, 'idleCheck' | 'on' | 'batch' | 'maxRedirects' | 'onNewMessage' | 'immediate'>> & Pick<WakeConfig, 'onNewMessage'>>
> = Object.freeze({
  /** Fast first reply (to a user message or the boot; events alone always linger the debounce), then a short linger so a burst of messages becomes one turn; a message mid-turn steers (the default). */
  chat: { debounce: '300ms', debounceInitial: '0ms', debounceAfterTurns: 1, mergeMidTurn: true, maxSteps: 25 },
  /** No linger at all: every utterance is its own turn, and one spoken over the model's answer redirects it. */
  voice: { debounce: '0ms', debounceInitial: '0ms', debounceAfterTurns: 0, mergeMidTurn: true, maxSteps: 25, onNewMessage: 'redirect' },
});

/** `.wake('chat' | config | { policy, options })`. */
export function wakeModule(arg: WakeArg): Module {
  let config: JsonObject;
  if (typeof arg === 'string') {
    const preset = wakePresets[arg];
    if (!preset) throw new Error(`wake(): unknown preset ${JSON.stringify(arg)}; known: ${Object.keys(wakePresets).join(', ')}`);
    config = { ...preset };
  } else if ('policy' in arg) {
    if (!arg.policy) throw new Error('wake(): policy name is required');
    config = { policy: arg.policy, ...(arg.options ?? {}) };
  } else {
    const c = arg as WakeConfig;
    if (c.batch !== undefined) {
      const { count, within } = c.batch;
      if ((count === undefined || !Number.isInteger(count) || count <= 0) && within === undefined) {
        throw new Error('wake(): batch needs a positive count, a within duration, or both');
      }
      if (count !== undefined && (!Number.isInteger(count) || count <= 0)) throw new Error('wake(): batch.count must be a positive integer');
      if (within === undefined) {
        throw new Error('wake(): batch.count needs a within duration: a batch that never fills would hold its messages for good');
      }
    }
    if (c.on !== undefined && (!Array.isArray(c.on) || c.on.length === 0)) throw new Error('wake(): on must list at least one message kind');
    if (c.onNewMessage !== undefined && !newMessagePolicies.includes(c.onNewMessage)) {
      throw new Error(`wake(): onNewMessage must be one of ${newMessagePolicies.join(', ')}`);
    }
    if (c.maxRedirects !== undefined && (!Number.isInteger(c.maxRedirects) || c.maxRedirects <= 0)) {
      throw new Error('wake(): maxRedirects must be a positive integer');
    }
    if (c.immediate !== undefined && (!Array.isArray(c.immediate) || c.immediate.some((x) => typeof x !== 'string' || x === ''))) {
      throw new Error('wake(): immediate lists client_event subtypes (non-empty strings)');
    }
    config = { ...(arg as JsonObject) };
  }
  return { name: 'wake', host: 'wake', config };
}

// ---- context ----------------------------------------------------------------

/**
 * `.context({...})`: the context module (docs/model.md §9): the window and how it folds. Memory (the
 * `remember`, `recall` and `forget` tools, notes) is the app's `memory` module, declared once with
 * `bundle({ uses: { memory: {...} } })`, not an agent option.
 */
export interface ContextOptions {
  /** Bound on the recall table; the runtime's default (50) otherwise. */
  maxMemory?: number;
  /** The model summaries run on when the window overflows (a cheap one); the agent's own policy otherwise. */
  maintenance?: string;
  /** How many items beyond the window accumulate before they are folded into a summary; half the window otherwise. */
  compactAfter?: number;
  /** `false` drops what leaves the window instead of summarizing it. */
  compaction?: boolean;
  /** Which context strategy folds the window (model.md §9); a name the node is composed with, or `"default"`. */
  strategy?: string;
  /** Token budget of one request: past it (the usage-anchored estimate) the window folds; 0 = item counts only. */
  maxInputTokens?: number;
  /** Share of `maxInputTokens` a token-triggered fold aims to leave; default 0.6. */
  foldTo?: number;
  /** Largest child report admitted whole; a longer one becomes a placeholder and a `report:` entry. Default 4000; negative = no cap. */
  childReportMaxChars?: number;
}

export function contextModule(opts: ContextOptions = {}): Module {
  for (const gone of ['remember', 'inherit', 'maxFactChars']) {
    if (gone in opts) throw new Error(`context(): ${gone} is gone; memory is the app's memory module: declare bundle({ uses: { memory: {...} } })`);
  }
  const config: JsonObject = {};
  if (opts.maxMemory !== undefined) {
    if (!Number.isInteger(opts.maxMemory) || opts.maxMemory <= 0) throw new Error('context(): maxMemory must be a positive integer');
    config['max_memory'] = opts.maxMemory;
  }
  if (opts.maintenance !== undefined) {
    if (!opts.maintenance || /\s/.test(opts.maintenance)) throw new Error('context(): maintenance must be a model name');
    config['maintenance'] = opts.maintenance;
  }
  if (opts.compactAfter !== undefined) {
    if (!Number.isInteger(opts.compactAfter) || opts.compactAfter <= 0) throw new Error('context(): compactAfter must be a positive integer');
    config['compact_after'] = opts.compactAfter;
  }
  if (opts.compaction === false) config['no_compaction'] = true;
  if (opts.strategy !== undefined) {
    if (!opts.strategy) throw new Error('context(): strategy must be a non-empty name');
    config['strategy'] = opts.strategy;
  }
  if (opts.maxInputTokens !== undefined) {
    if (!Number.isInteger(opts.maxInputTokens) || opts.maxInputTokens < 0) throw new Error('context(): maxInputTokens must be a non-negative integer');
    config['max_input_tokens'] = opts.maxInputTokens;
  }
  if (opts.foldTo !== undefined) {
    if (typeof opts.foldTo !== 'number' || !(opts.foldTo > 0) || opts.foldTo > 1) throw new Error('context(): foldTo must be in (0, 1]');
    config['fold_to'] = opts.foldTo;
  }
  if (opts.childReportMaxChars !== undefined) {
    if (!Number.isInteger(opts.childReportMaxChars)) throw new Error('context(): childReportMaxChars must be an integer');
    config['child_report_max_chars'] = opts.childReportMaxChars;
  }
  return { name: 'context', host: 'context', config };
}

// ---- run ----------------------------------------------------------------------

/**
 * `.run({...})`: the run tool (docs/scripting.md "The run tool"): the model may answer with a short
 * JavaScript program that calls its tools (`await tools.billing.lookup({ id })`), so a batch of
 * calls, a loop over pages or a filter over results is one response, and what the program returns
 * is all the model reads of it. Every call the program makes is a step of its own.
 */
export interface RunOptions {
  /** How many tool calls one program may make (default 50, at most 500); past it the next call throws. */
  maxCalls?: number;
  /** The program's wall clock (default `'60s'`, at most `'10m'`); past it the program is stopped and the call fails. */
  timeout?: Duration;
}

export function runModule(opts: RunOptions = {}): Module {
  if (typeof opts !== 'object' || opts === null || Array.isArray(opts)) throw new Error('run(): options are { maxCalls?, timeout? }');
  for (const k of Object.keys(opts)) {
    if (k !== 'maxCalls' && k !== 'timeout') throw new Error(`run(): unknown option ${JSON.stringify(k)}`);
  }
  const config: JsonObject = {};
  if (opts.maxCalls !== undefined) {
    if (!Number.isInteger(opts.maxCalls) || opts.maxCalls <= 0 || opts.maxCalls > 500) throw new Error('run(): maxCalls is a whole number from 1 to 500');
    config['max_calls'] = opts.maxCalls;
  }
  if (opts.timeout !== undefined) {
    if (typeof opts.timeout !== 'string' && typeof opts.timeout !== 'number') throw new Error("run(): timeout is a duration ('30s', '2m')");
    config['timeout'] = opts.timeout;
  }
  return { name: 'run', host: 'run', config };
}

// ---- clientEvents -----------------------------------------------------------

export interface ClientEventsConfig {
  /** client_event subtypes promoted to inbox delivery. */
  subtypes: string[];
}

export function clientEventsModule(config: ClientEventsConfig): Module {
  if (!config.subtypes?.length) throw new Error('clientEvents(): at least one subtype is required');
  return { name: 'clientEvents', host: 'clientEvents', config: { subtypes: [...config.subtypes] } as Json, delivers: ['client_event'] };
}
