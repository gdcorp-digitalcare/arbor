// Agent definitions: immutable values built by `agent()` and refined by
// capability methods, each of which returns a new value. An agent is an
// actor (actor.ts) whose receive is the model loop: `agent()` and `actor()`
// share one definition core (`make` below), and the agent adds what only a
// loop reads (instructions, tools, skills, docs, context, prompts, hooks).

import { labelsModule, type LabelDecl, type LabelSpec } from './modules/labels';
import { checkModuleAllowList } from './modules/allow';
import { checkDescribe, type Describe } from './describe';
import { clientEventsModule, contextModule, docsModule, heardModule, runModule, scriptToolModule, toolsModule, type ClientEventsConfig, type ContextOptions, type DocsOptions, type RunOptions, type ToolsOptions, type WakeArg, type WiretapOptions, wakeModule, wiretapModule } from './modules/host';
import { artifactsModule, type ArtifactsExt, type ArtifactsOptions } from './modules/artifacts';
import { subagentsModule, type SubagentTemplate, type SubagentsExt } from './modules/subagents';
import { validRoleName } from './participants';
import { mergePromptDecls, parsePromptDecl, promptRefDecl, promptWire, type PromptDecl, type PromptRef } from './prompts';
import { normalizeSkillEntries, type AgentSkillRef, type SkillEntry, type SkillsOptions } from './skills';
import type { ServerTool } from './servertools';
import type { AgentRef, Ctx, Hooks, JsonObject, JsonSchema, MessageKind, Module, ToolDef, TypedReply } from './types';
import type { RelayHooks, RelaySpec } from './relay';
import { taskModule, taskReceive, taskSpec, wireTaskKey, type A2ATaskOptions, type A2ATaskSpec, type TaskExt } from './a2a';

/**
 * The platform's capability tools (docs/model.md §6): the runtime builds them from host modules
 * (`.subagents()`, `.labels()`, `.context()`, the supervisor) and resource modules (`memory`: `remember`,
 * `recall`, `forget`), and their guarantees live there, so no script tool may take one of these names. `supervisor.*` reserves the supervisor's whole
 * toolbelt. Mirrors domain.ReservedToolNames.
 */
export const reservedToolNames: readonly string[] = Object.freeze([
  'spawn', 'send', 'join', 'close', 'broadcast',
  'set_label', 'set_status',
  'end_session',
  'remember', 'recall', 'forget',
  'tool_search', 'tool_load', 'tool_unload',
  'skill_list', 'skill_load', 'skill_unload',
  'doc_search', 'doc_read',
  'search', 'read',
  'artifact_list', 'artifact_write', 'artifact_patch', 'artifact_delete', 'artifact_pin', 'artifact_unpin',
  'run',
  'supervisor.*',
]);

/** Whether a tool name is a platform capability tool's (reservedToolNames). */
export function isReservedToolName(name: string): boolean {
  return name.startsWith('supervisor.') || reservedToolNames.includes(name);
}

/** A model role name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-' (domain.ValidModelRoleName). */
export const modelRolePattern = /^[a-z][a-z0-9_-]{0,31}$/;

/**
 * A root's route mode (docs/model.md §4 "Route modes", domain.InstanceMode): `'singleton'`
 * (default: one row, made with the session) or one row per key, made on demand when first
 * addressed — `'participant'`, `'role'`, or `` `label:${key}` `` naming a label the bundle
 * declares — or `'key'`: one row per key chosen when the instance is opened
 * (`POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances`), an actor per ticket, per order,
 * per task.
 */
export type InstanceMode = 'singleton' | 'participant' | 'role' | 'key' | `label:${string}`;

/**
 * Who a root's rows act for (docs/2026-11-10-design-connections.md §1, domain.AgentDef.Principal): `'app'` (the
 * default: no participant's credentials) or `'opener'`, the participant whose arrival created the row
 * (the session's creator for a singleton root, the person whose instance it is for a root in
 * `participant` mode). A non-root's is its spawn's (`ctx.spawn(def, input, { for })`), so a non-root
 * that declares it is the linter's `principal/not-a-root`; a root shared by a role, a label or a key is
 * `principal/shared-instance`.
 */
export type PrincipalDecl = 'app' | 'opener';

/**
 * Shape check for `.instance()`: one of the fixed modes, or `label:<key>` with a non-empty key.
 * Whether the agent is a root (`instance/not-a-root`) and whether a named label is declared
 * (`instance/unknown-label`) are the linter's: the SDK does not yet know the bundle's roots or
 * labels when `.instance()` is called.
 */
function validInstanceMode(mode: string): boolean {
  if (mode === 'singleton' || mode === 'participant' || mode === 'role' || mode === 'key') return true;
  if (!mode.startsWith('label:')) return false;
  const key = mode.slice('label:'.length);
  return key !== '' && !/\s/.test(key);
}

/** A reference to a settings var; emitted as "var:<NAME>" and read from the session's pinned vars. */
export interface VarRef {
  readonly var: string;
}

export type Instructions = string | PromptRef | VarRef;

export function fromVar(name: string): VarRef {
  if (!name || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) {
    throw new Error(`fromVar(): ${JSON.stringify(name)} is not a var name (letters, digits, underscore)`);
  }
  return Object.freeze({ var: name });
}

/** The wire form of instructions: a literal, "prompt:<source>:<id>[@ref]", or "var:<NAME>". */
export function instructionsRef(i: Instructions | undefined): string | undefined {
  if (i === undefined) return undefined;
  if (typeof i === 'string') return i;
  if ('prompt' in i) return promptWire(i);
  return `var:${i.var}`;
}

/**
 * The bundle's layer of an agent's model config (domain/modelconfig.go): generation knobs
 * (temperature, max tokens, reasoning). Node flags are the base, then settings' app-wide `model`,
 * then settings' `models[role]` for the agent's model role, then these defaults, and settings'
 * per-agent tuning wins. Credentials and endpoints (api_key, base_url) are settings only; a bundle
 * carrying them is rejected at publish. `model` and `api` name a vendor and are still read, but the
 * linter warns (`models/endpoint-in-bundle`): name a role with `agent(name, { model: 'fast' })`.
 */
export interface ModelDefaults {
  model?: string;
  api?: 'anthropic' | 'chat' | 'responses';
  temperature?: number;
  topP?: number;
  maxTokens?: number;
  reasoning?: 'none' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';
  /**
   * How a typed reply (`.reply(schema)`) reaches the model: `'native'` (the provider's structured
   * output) or `'prompted'` (the schema in the instructions). Unset: the API's default.
   */
  structured?: 'native' | 'prompted';
  /**
   * Provider-specific request fields, passed to the provider as written and keyed by the API they
   * are for: `{ anthropic: { thinking: { type: 'adaptive' } } }`. A model takes only its own API's
   * entry, so a fallback on another API gets none of it. Each key replaces the whole top-level
   * field; the fields the provider builds itself (`model`, `messages`, `system`, `tools`,
   * `tool_choice`, `stream`, `input`, `instructions`) and a `${...}` or `secret:` reference are refused.
   */
  options?: ModelOptions;
  /**
   * The provider's own tools, run on its side, keyed by the API they are for and sent beside the
   * agent's own tools, never replacing them: `{ anthropic: [webSearch({ maxUses: 5 }), webFetch()] }`.
   * A model takes only its own API's list, and a layer that sets an API's list replaces the lower
   * layers' whole. The environment may refuse them (`capability.anthropic.server_tools`), and the
   * provider bills each use.
   */
  serverTools?: ServerTools;
}

/** A model's server tools, by API (`ModelDefaults.serverTools`). */
export type ServerTools = Partial<Record<'anthropic' | 'chat' | 'responses', ServerTool[]>>;

/** A model's request options, by API (`ModelDefaults.options`). */
export type ModelOptions = Partial<Record<'anthropic' | 'chat' | 'responses', Record<string, unknown>>>;

/** The wire form of ModelDefaults: snake_case keys, as the Go domain decodes them. */
export interface ManifestModelDefaults {
  model?: string;
  api?: 'anthropic' | 'chat' | 'responses';
  temperature?: number;
  top_p?: number;
  max_tokens?: number;
  reasoning?: 'none' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';
  structured?: 'native' | 'prompted';
  options?: Partial<Record<'anthropic' | 'chat' | 'responses', JsonObject>>;
  server_tools?: ServerTools;
}

/** ModelDefaults as the manifest spells them; undefined when there is nothing to emit. */
export function modelDefaultsWire(d: ModelDefaults | undefined): ManifestModelDefaults | undefined {
  if (!d) return undefined;
  const out: ManifestModelDefaults = {};
  if (d.model !== undefined) out.model = d.model;
  if (d.api !== undefined) out.api = d.api;
  if (d.temperature !== undefined) out.temperature = d.temperature;
  if (d.topP !== undefined) out.top_p = d.topP;
  if (d.maxTokens !== undefined) out.max_tokens = d.maxTokens;
  if (d.reasoning !== undefined) out.reasoning = d.reasoning;
  if (d.structured !== undefined) out.structured = d.structured;
  if (d.options !== undefined) out.options = d.options as ManifestModelDefaults['options'];
  if (d.serverTools !== undefined) out.server_tools = d.serverTools;
  return Object.keys(out).length ? out : undefined;
}

/**
 * A typed final reply (`.reply(schema, opts)`, domain.ReplyDecl): the JSON Schema of what the agent
 * finally says, an object schema, and how many further model calls a reply that breaks it may cost.
 */
export interface ReplyDecl {
  readonly schema: JsonSchema;
  readonly retries: number;
}

/** `.reply()`'s options. */
export interface ReplyOptions {
  /** Further model calls a reply that breaks the schema may cost, 0 to 5; default 2. */
  retries?: number;
}

/** The retries' default and bound (domain.DefaultReplyRetries, MaxReplyRetries). */
export const defaultReplyRetries = 2;
export const maxReplyRetries = 5;

/** What every agent has. Capabilities are methods on the definition. */
export interface AgentConfig {
  /**
   * System instructions. Without them the agent never runs the loop and its hooks do all the work:
   * that is an actor written the long way; write `actor(name, { state, receive })`.
   */
  instructions?: Instructions;
  /**
   * The model role the agent runs on (`'fast'`, `'smart'`), declared in `bundle({ models })`. Settings map
   * roles to concrete models; an unmapped role falls back to its declared default role, then to the app's
   * model, then to the node's. A bundle names roles, never endpoints or vendor model ids.
   */
  model?: string;
  /** Model defaults: the bundle's layer of the model config, pinned per session at creation. */
  defaults?: ModelDefaults;
  /** Durable state at spawn. Defaults to {}. */
  state?: JsonObject;
  /**
   * This root may end its own session from inside a turn (docs/model.md §7.5): hooks get
   * `ctx.endSession(outcome?)` and the model the `end_session` tool, and either terminates every live
   * actor of the session and closes it with the outcome. Off by default; a root's only (a non-root
   * declaring it is refused when the bundle is built).
   */
  endsSession?: boolean;
}

/**
 * An immutable agent definition. Every method returns a new definition;
 * `Ext` accumulates what attached capabilities add to the hook ctx, so
 * `.hooks()` is typed by everything attached before it.
 */
export interface AgentDef<Ext = {}> extends AgentRef {
  readonly name: string;
  /**
   * What the definition is: an agent is an actor whose receive is the model loop (docs/2026-10-04-design-kernel.md
   * §9). The SDK's `activate` runs `receive` for an `actor()` and the loop with these hooks around it for
   * an `agent()`.
   */
  readonly kind: 'agent';
  /** The agent's receive: the loop (`loopReceive`), the same for every agent; its hooks extend it. */
  readonly handler: typeof loopReceive;
  readonly config: Readonly<AgentConfig>;
  readonly modules: readonly Module<any>[];
  readonly hookSet: Readonly<Hooks<Ext>>;
  /** The prompts this agent declared with `.prompts()` (fromPrompt* instructions are not listed here). */
  readonly promptDecls: readonly PromptDecl[];
  /** The participant roles this root admits (`.participants()`); undefined means the bundle's principal role. */
  readonly participantRoles: readonly string[] | undefined;
  /** This root's route mode (`.instance()`); undefined means singleton. */
  readonly instanceMode: InstanceMode | undefined;
  /** Who this root acts for (`.principal()`); undefined means the app. */
  readonly principalDecl: PrincipalDecl | undefined;
  /** The skills this agent may load (`.skills()`), in order; empty without. */
  readonly skillRefs: readonly AgentSkillRef[];
  /** `.skills()`'s maxLoaded; undefined means the runtime's default (3). */
  readonly maxSkills: number | undefined;
  /** The typed final reply (`.reply()`); undefined: the reply is text. */
  readonly replyDecl: ReplyDecl | undefined;
  /** What it says of itself (`.describe()`); undefined: an edge falls back to its name. */
  readonly description: Describe | undefined;

  /**
   * Prompts this agent loads at run time (`loadPrompt` from `arbor:prompt`), as "source:id[@ref]"
   * (`'store:dm_intro@stable'`, `'file:rules'`) or `{ id, source, ref? }`: declared so every session
   * pins them at creation. Calling again adds to the list.
   */
  prompts(...specs: (string | PromptDecl)[]): AgentDef<Ext>;
  /**
   * Host tools the model may call, by selector ('dns.*', 'billing.lookup'). The last argument
   * may be loading options: past `threshold` (24) resolved tools loading turns progressive, and
   * the model finds and loads the rest with `tool_search`/`tool_load` (`loading: 'all'` opts out).
   */
  tools(...selectors: string[]): AgentDef<Ext>;
  tools(...args: [...selectors: string[], options: ToolsOptions]): AgentDef<Ext>;
  /**
   * A script tool the model may call; runs in the sandbox with the hook ctx. Sugar for
   * `.use({ name: def.name, tools: [def] })`. Chain it once per tool; names must be distinct.
   */
  tool<E = {}>(def: ToolDef<Ext & E>): AgentDef<Ext>;
  /** Children this agent may spawn: the runtime gives the model spawn, send, join and close; hooks get `ctx.subagents`. */
  subagents(...templates: (AgentRef | SubagentTemplate)[]): AgentDef<Ext & SubagentsExt>;
  /**
   * Observe another agent's ledger (or, with `'*'`, every agent of the session); taps arrive as
   * `wiretap` messages. `events` taps ledger event kinds (`park`, `turn_crashed`) as well as messages.
   */
  wiretap(source: AgentDef<any> | string, opts?: WiretapOptions): AgentDef<Ext>;
  /**
   * Emit each inbound message of these kinds this agent consumes as a `heard` entry for no
   * participant, so a listener hears what it heard by binding to its outbox. A listener's
   * `.wiretap(this, { inbound })` declares the same for its inbound kinds; this is for a listener the
   * bundle does not see (a subscription made at run time).
   */
  heard(kinds: MessageKind[]): AgentDef<Ext>;
  /** Labels this agent declares; mutable ones give the model the runtime's `set_label`. */
  labels(decl: LabelDecl): AgentDef<Ext>;
  /** Wake policy: a preset ('chat', 'voice'), a config, or a named policy. */
  wake(policy: WakeArg): AgentDef<Ext>;
  /** Receive client events of the listed subtypes as inbox messages. */
  clientEvents(config: ClientEventsConfig): AgentDef<Ext>;
  /**
   * The window and how it folds (§9). Memory (`remember`, `recall`, `forget`, notes) is the app's
   * memory module: `bundle({ uses: { memory: {...} } })`.
   */
  context(opts?: ContextOptions): AgentDef<Ext>;
  /**
   * The run tool (docs/scripting.md "The run tool"): the model may answer with a short JavaScript
   * program, the body of an async function, that calls its tools as `await tools.<name>(args)` and
   * returns what it found; a batch of calls, a loop over pages or a filter over results is then one
   * response, and only what the program returns enters the window. Every call the program makes
   * goes through the loop as a call of a response does (hooks, guardrails, approvals, the meter)
   * and is a step of its own, so a crash resumes the program where it stood. The program reaches
   * the tools only: no ctx, no send, no spawn. Off unless declared. Call once.
   */
  run(opts?: RunOptions): AgentDef<Ext>;
  /** Attach a module (a capability with the Module contract). */
  use<E>(module: Module<E>): AgentDef<Ext & E>;
  /**
   * The participant roles that talk to this root (docs/model.md §4 "Participants"): names from the
   * bundle's `participants`. Default: the principal role alone. It gives hooks `ctx.participants`
   * and, with more than one role, prefixes each user message the model sees with its speaker's role
   * (`[staff Sam] …`). It grants nothing: admission stays in settings. Call once.
   */
  participants(roles: string[]): AgentDef<Ext>;
  /**
   * This root's route mode (docs/model.md §4 "Route modes"): `'singleton'` (default, one row made
   * with the session) or one row per key, made on demand when first addressed — `'participant'`,
   * `'role'`, or `` `label:${key}` `` naming a label the bundle declares. Only a root has instances
   * (a non-root is the linter's `instance/not-a-root`); a label the bundle does not declare is
   * `instance/unknown-label`. Call once.
   */
  instance(mode: InstanceMode): AgentDef<Ext>;
  /**
   * Who this root acts for (docs/2026-11-10-design-connections.md §1): `'app'` (the default) or `'opener'`, the
   * participant whose arrival created it, fixed on its row at creation. A bound agent's replies and
   * emits are for its principal unless they say `for: 'everyone'`, and a participant's connection is
   * used only by an actor that acts for that participant. A root's concern: a non-root's principal is
   * its spawn's (`principal/not-a-root`). Call once.
   */
  principal(p: PrincipalDecl): AgentDef<Ext>;
  /**
   * The skills this agent MAY load (docs/scripting.md "Skills"): each a context fragment (a declared
   * prompt) plus tools. None is loaded at start unless listed `{ skill, loaded: true }`; the model
   * loads and unloads them with `skill_list`, `skill_load` and `skill_unload`. A loaded skill's
   * prompt is a labelled block of the dynamic tail and its tools join the agent's tools. At most
   * `maxLoaded` (3) are loaded at once. Call once.
   */
  skills(entries: SkillEntry[], opts?: SkillsOptions): AgentDef<Ext>;
  /**
   * Search the reference files the bundle ships (docs/**\/*.md, .txt; docs/scripting.md "Reference
   * files and search"): with `{ search: true }` the model gets `search` and `read`, over every file or
   * the ones `paths` names (`'docs/rules/**'`). Call once.
   */
  docs(opts: DocsOptions): AgentDef<Ext>;
  /**
   * The named-artifact kinds this agent reads (docs/scripting.md "Artifacts"): kinds the bundle
   * declares in `bundle({ artifacts })`. The model gets `artifact_list`, `artifact_pin`/`artifact_unpin`,
   * `read` and (for searchable kinds) `search`; with `write`, `artifact_write`, `artifact_patch` and
   * `artifact_delete` over those kinds. Hooks get `ctx.artifacts`. Call once.
   */
  artifacts(kinds: string[], opts?: ArtifactsOptions): AgentDef<Ext & ArtifactsExt>;
  /**
   * A typed final reply (docs/scripting.md "A typed reply"): the JSON Schema of what the agent
   * finally says, an object schema of the node's subset. Every model call of the agent's turn asks
   * for it (the provider's structured output, or the instructions), nothing streams, and the final
   * reply is held to it: one that breaks it is asked again, `retries` (2) times at most, and past
   * them the turn fails (`model.invalid_reply`). The reply is `{ text, value }`: hooks read
   * `result.value` in `afterTurn` (typed `T`), answer with `ctx.answer(value)`, and a parent's
   * `report` hook reads the child's `value`. Call once.
   */
  reply<T = JsonObject>(schema: JsonSchema, opts?: ReplyOptions): AgentDef<Ext & TypedReply<T>>;
  /**
   * What this definition says of itself to the edges that meet it (docs/scripting.md "Describe and
   * annotations"): a one-line summary, a description, tags and example requests. An Agent2Agent
   * card's skill, the generated client package's documentation and the console read it; the kernel
   * does not. Call once.
   */
  describe(d: Describe): AgentDef<Ext>;
  /**
   * This agent is an Agent2Agent task (docs/2026-11-07-design-a2a.md §4): the task behavior around its loop,
   * `ctx.task` in its hooks and tools, and what its final reply means (`onReply`). Wire it with its
   * context agent through `a2a({ context, task })`. Call once.
   */
  a2aTask(opts?: A2ATaskOptions<Ctx & Ext & TaskExt>): AgentDef<Ext & TaskExt>;
  /** The task behavior's spec (`.a2aTask()`); undefined for any other agent. */
  readonly a2aTaskSpec: A2ATaskSpec | undefined;
  /** Lifecycle hooks. Calling again merges by hook name. */
  hooks(hooks: Hooks<Ext>): AgentDef<Ext>;
}

/**
 * An agent's receive: the model loop, with the agent's hooks (`beforeTurn`, `afterTurn`, `turn`,
 * `onModelFailure`, ...) around it. It is a marker, the same for every agent: the host runs the loop on
 * the node, and the SDK's runtime drives the hooks around it (runtime.ts `activateAgent`).
 */
export const loopReceive: unique symbol = Symbol.for('arbor.loop') as never;

interface State {
  kind: 'agent' | 'actor';
  /** An actor's receive function (actor.ts); unset for an agent, whose receive is the loop. */
  handler?: unknown;
  name: string;
  config: AgentConfig;
  modules: readonly Module<any>[];
  hookSet: Hooks<any>;
  prompts: readonly PromptDecl[];
  participants?: readonly string[];
  instance?: InstanceMode;
  principal?: PrincipalDecl;
  skills?: readonly AgentSkillRef[];
  maxSkills?: number;
  reply?: ReplyDecl;
  describe?: Describe;
  /** A relay's declaration and hooks (relay.ts); its handler is the relay's receive. */
  relay?: RelaySpec;
  /** The task behavior (`.a2aTask()`, a2a.ts). */
  a2aTask?: A2ATaskSpec;
}

/**
 * Declare an agent: an actor whose receive is the model loop (docs/2026-10-04-design-kernel.md §9). The result is
 * frozen; refine it with its methods. Its hooks extend the loop. For a function over state and
 * messages, with no model deciding, use `actor()`.
 */
export function agent(name: string, config: AgentConfig = {}): AgentDef<{}> {
  if (!name || /[\s:]/.test(name)) {
    throw new Error(`agent name ${JSON.stringify(name)} must be non-empty and contain no whitespace or ':'`);
  }
  const i: unknown = config.instructions;
  if (i !== undefined && typeof i !== 'string' && (typeof i !== 'object' || i === null || (!('prompt' in i) && !('var' in i)))) {
    throw new Error(`agent ${name}: instructions must be a string, fromPrompt(id) or fromVar(name)`);
  }
  if (config.model !== undefined && (typeof config.model !== 'string' || !modelRolePattern.test(config.model))) {
    throw new Error(`agent ${name}: model ${JSON.stringify(config.model)} is not a model role name (a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'); declare roles in bundle({ models })`);
  }
  if (config.endsSession !== undefined && typeof config.endsSession !== 'boolean') {
    throw new Error(`agent ${name}: endsSession is true or false`);
  }
  return make({ kind: 'agent', name, config: { ...config }, modules: [], hookSet: {}, prompts: [] });
}

/** A definition name: non-empty, no whitespace or ':' (definition URNs are `<app>:<name>:<version>`). */
export function checkDefinitionName(what: string, name: string): void {
  if (!name || typeof name !== 'string' || /[\s:]/.test(name)) {
    throw new Error(`${what} name ${JSON.stringify(name)} must be non-empty and contain no whitespace or ':'`);
  }
}

/**
 * The definition core `actor()` and `agent()` share: name, initial state, modules (capabilities), the
 * participant roles and route mode of a root. An actor carries its own receive; an agent's is the loop.
 * Not for app code: use `actor()` or `agent()`.
 */
export function defineActor(name: string, state: JsonObject | undefined, handler: unknown, endsSession?: boolean, relay?: RelaySpec): unknown {
  checkDefinitionName('actor', name);
  const config: AgentConfig = state === undefined ? {} : { state };
  if (endsSession) config.endsSession = true;
  return make({ kind: 'actor', handler, name, config, modules: [], hookSet: {}, prompts: [], ...(relay ? { relay } : {}) });
}

/** A new definition from an existing one with config overrides (templates extend this way, never by subclassing). */
export function extend<Ext>(def: AgentDef<Ext>, overrides: Partial<AgentConfig> & { name?: string }): AgentDef<Ext> {
  const { name, ...config } = overrides;
  const next = name ?? def.name;
  if (!next || /[\s:]/.test(next)) {
    throw new Error(`agent name ${JSON.stringify(next)} must be non-empty and contain no whitespace or ':'`);
  }
  return make({ kind: 'agent', name: next, config: { ...def.config, ...config }, modules: def.modules.filter((m) => m.name !== 'a2a-task'), hookSet: def.hookSet as Hooks<any>, prompts: def.promptDecls, participants: def.participantRoles, instance: def.instanceMode,
    ...(def.principalDecl !== undefined ? { principal: def.principalDecl } : {}),
    skills: def.skillRefs.length ? def.skillRefs : undefined, maxSkills: def.maxSkills, reply: def.replyDecl, describe: def.description, ...(def.a2aTaskSpec ? { a2aTask: def.a2aTaskSpec } : {}) });
}

// The builder's methods live once, on the two classes below, and read the definition's state from
// `this[stateKey]`; a chained call makes one new frozen object (its data fields and that state), not a
// fresh set of closures. The fields stay own properties (the bundle and the runtime read them by name),
// the methods are on the prototype. Arrays are copied on write, never mutated.
const stateKey: unique symbol = Symbol('arbor.agent.state') as never;

type AnyDef = { [stateKey]: State };

function attachTo(s: State, m: Module<any>): unknown {
  if (!m || typeof m !== 'object') throw new Error(`${s.kind} ${s.name}: a module is an object`);
  if (!m.name) throw new Error(`${s.kind} ${s.name}: module has no name`);
  checkModuleAllowList(m, `${s.kind} ${s.name}`);
  if (s.modules.some((x) => x.name === m.name)) {
    throw new Error(`${s.kind} ${s.name}: module ${JSON.stringify(m.name)} is attached twice`);
  }
  if (s.kind === 'actor' && (m.tools?.length || m.hooks)) {
    throw new Error(`actor ${s.name}: module ${JSON.stringify(m.name)} brings tools or hooks, which only an agent's loop runs; an actor's receive does the work itself`);
  }
  for (const t of m.tools ?? []) {
    if (isReservedToolName(t.name)) {
      throw new Error(`${s.kind} ${s.name}: ${t.name} is a platform tool; the runtime gives it from its host module (docs/model.md §6), name your tool something else`);
    }
  }
  return make({ ...s, modules: Object.freeze([...s.modules, m]) });
}

function withTool(s: State, t: ToolDef<any>): unknown {
  const m = scriptToolModule(t);
  if (s.modules.some((x) => x.name === m.name || x.tools?.some((other) => other.name === m.name))) {
    throw new Error(`tool ${JSON.stringify(m.name)} is already defined on agent ${JSON.stringify(s.name)}`);
  }
  return attachTo(s, m);
}

function withPrompts(s: State, specs: (string | PromptDecl)[]): unknown {
  if (!specs.length) throw new Error(`${s.kind} ${s.name}: .prompts() needs at least one prompt`);
  const next = [...s.prompts];
  for (const spec of specs) next.push(parsePromptDecl(spec, `${s.kind} ${s.name}: .prompts()`));
  return make({ ...s, prompts: Object.freeze(mergePromptDecls(next, `${s.kind} ${s.name}`)) });
}

function withParticipants(s: State, roles: string[]): unknown {
  if (s.participants !== undefined) throw new Error(`${s.kind} ${s.name}: .participants() is called twice; list every role once`);
  if (!Array.isArray(roles) || roles.length === 0) throw new Error(`${s.kind} ${s.name}: .participants() needs at least one role`);
  const seen = new Set<string>();
  for (const r of roles) {
    if (!validRoleName(r)) throw new Error(`${s.kind} ${s.name}: .participants(): ${JSON.stringify(r)} is not a valid role name`);
    if (seen.has(r)) throw new Error(`${s.kind} ${s.name}: .participants(): role ${JSON.stringify(r)} is listed twice`);
    seen.add(r);
  }
  return make({ ...s, participants: Object.freeze([...roles]) });
}

function withInstance(s: State, mode: InstanceMode): unknown {
  if (s.instance !== undefined) throw new Error(`${s.kind} ${s.name}: .instance() is called twice`);
  if (typeof mode !== 'string' || !validInstanceMode(mode)) {
    throw new Error(`${s.kind} ${s.name}: .instance(${JSON.stringify(mode)}) must be 'singleton', 'participant', 'role', 'key' or 'label:<key>'`);
  }
  return make({ ...s, instance: mode });
}

function withPrincipal(s: State, p: PrincipalDecl): unknown {
  if (s.principal !== undefined) throw new Error(`${s.kind} ${s.name}: .principal() is called twice`);
  if (p !== 'app' && p !== 'opener') throw new Error(`${s.kind} ${s.name}: .principal(${JSON.stringify(p)}) must be 'app' or 'opener'`);
  return make({ ...s, principal: p });
}

function withSkills(s: State, entries: SkillEntry[], opts?: SkillsOptions): unknown {
  if (s.skills !== undefined) throw new Error(`${s.kind} ${s.name}: .skills() is called twice; list every skill once`);
  const refs = normalizeSkillEntries(entries, `${s.kind} ${s.name}`);
  let max: number | undefined;
  if (opts !== undefined) {
    if (!opts || typeof opts !== 'object') throw new Error(`${s.kind} ${s.name}: .skills() options are { maxLoaded? }`);
    for (const k of Object.keys(opts)) {
      if (k !== 'maxLoaded') throw new Error(`${s.kind} ${s.name}: .skills(): unknown option ${JSON.stringify(k)}`);
    }
    if (opts.maxLoaded !== undefined) {
      if (!Number.isInteger(opts.maxLoaded) || opts.maxLoaded <= 0) throw new Error(`${s.kind} ${s.name}: .skills(): maxLoaded must be a positive integer`);
      max = opts.maxLoaded;
    }
  }
  const loadedAtStart = refs.filter((r) => r.loaded).length;
  if (loadedAtStart > (max ?? 3)) throw new Error(`${s.kind} ${s.name}: .skills(): ${loadedAtStart} skills are loaded at start, more than maxLoaded (${max ?? 3})`);
  return make({ ...s, skills: Object.freeze(refs), maxSkills: max });
}

function withReply(s: State, schema: JsonSchema, opts?: ReplyOptions): unknown {
  const at = `${s.kind} ${s.name}: .reply()`;
  if (s.reply !== undefined) throw new Error(`${at} is called twice; declare the reply's schema once`);
  if (!schema || typeof schema !== 'object' || Array.isArray(schema)) throw new Error(`${at}: the schema is a JSON Schema object`);
  if ((schema as JsonObject)['type'] !== 'object') throw new Error(`${at}: the reply is one JSON object, so its schema's root is { type: 'object' }`);
  let retries = defaultReplyRetries;
  if (opts !== undefined) {
    if (!opts || typeof opts !== 'object') throw new Error(`${at}: options are { retries? }`);
    for (const k of Object.keys(opts)) {
      if (k !== 'retries') throw new Error(`${at}: unknown option ${JSON.stringify(k)}`);
    }
    if (opts.retries !== undefined) {
      if (!Number.isInteger(opts.retries) || opts.retries < 0 || opts.retries > maxReplyRetries) {
        throw new Error(`${at}: retries is how many further model calls a reply that breaks the schema may cost, 0 to ${maxReplyRetries}`);
      }
      retries = opts.retries;
    }
  }
  const decl: ReplyDecl = Object.freeze({ schema: JSON.parse(JSON.stringify(schema)) as JsonSchema, retries });
  return make({ ...s, reply: decl });
}

function withDescribe(s: State, d: Describe): unknown {
  const at = `${s.kind} ${s.name}: .describe()`;
  if (s.describe !== undefined) throw new Error(`${at} is called twice; describe a definition once`);
  return make({ ...s, describe: Object.freeze(checkDescribe(d, at)) });
}

function withA2ATask(s: State, opts?: A2ATaskOptions<any>): unknown {
  const at = `${s.kind} ${s.name}: .a2aTask()`;
  if (s.a2aTask !== undefined) throw new Error(`${at} is called twice`);
  if (s.relay) throw new Error(`${at}: a relay is no task`);
  return make({ ...s, a2aTask: taskSpec(opts, at, s.reply !== undefined) });
}

// a2a(): the task told its context, instanced by a key, admitting the context's roles
function withWiredTask(s: State, spec: A2ATaskSpec, roles: readonly string[] | undefined): unknown {
  return make({ ...s, a2aTask: spec, instance: 'key', ...(roles !== undefined ? { participants: Object.freeze([...roles]) } : {}) });
}

function stateOf(self: unknown): State {
  return (self as AnyDef)[stateKey];
}

/** An agent definition: the fields the bundle reads, and the builder's methods on the prototype. */
class AgentImpl {
  [stateKey]: State;
  readonly kind = 'agent' as const;
  readonly handler = loopReceive;
  readonly name: string;
  readonly config: Readonly<AgentConfig>;
  readonly modules: readonly Module<any>[];
  readonly hookSet: Readonly<Hooks<any>>;
  readonly promptDecls: readonly PromptDecl[];
  readonly participantRoles: readonly string[] | undefined;
  readonly instanceMode: InstanceMode | undefined;
  readonly principalDecl: PrincipalDecl | undefined;
  readonly skillRefs: readonly AgentSkillRef[];
  readonly maxSkills: number | undefined;
  readonly replyDecl: ReplyDecl | undefined;
  readonly description: Describe | undefined;
  readonly a2aTaskSpec: A2ATaskSpec | undefined;

  constructor(s: State) {
    this[stateKey] = s;
    this.name = s.name;
    this.config = Object.freeze({ ...s.config });
    this.modules = Object.freeze([...s.modules, ...(s.a2aTask ? [taskModule({ ...s.a2aTask, typed: s.reply !== undefined })] : [])]);
    this.hookSet = Object.freeze({ ...s.hookSet });
    this.promptDecls = Object.freeze(s.prompts.map((d) => Object.freeze({ ...d })));
    this.participantRoles = s.participants;
    this.instanceMode = s.instance;
    this.principalDecl = s.principal;
    this.skillRefs = s.skills ?? emptySkillRefs;
    this.maxSkills = s.maxSkills;
    this.replyDecl = s.reply;
    this.description = s.describe;
    this.a2aTaskSpec = s.a2aTask;
    Object.freeze(this);
  }
  prompts(...specs: (string | PromptDecl)[]) { return withPrompts(stateOf(this), specs); }
  tools(...args: (string | ToolsOptions)[]) { return attachTo(stateOf(this), toolsModule(args)); }
  tool(t: ToolDef<any>) { return withTool(stateOf(this), t); }
  subagents(...templates: (AgentRef | SubagentTemplate)[]) { return attachTo(stateOf(this), subagentsModule(templates)); }
  wiretap(source: AgentRef | string, opts?: WiretapOptions) { return attachTo(stateOf(this), wiretapModule(source, opts)); }
  heard(kinds: any) { return attachTo(stateOf(this), heardModule(kinds)); }
  labels(decl: LabelDecl) { return attachTo(stateOf(this), labelsModule(decl)); }
  wake(policy: WakeArg) { return attachTo(stateOf(this), wakeModule(policy)); }
  clientEvents(config: ClientEventsConfig) { return attachTo(stateOf(this), clientEventsModule(config)); }
  context(opts?: ContextOptions) { return attachTo(stateOf(this), contextModule(opts)); }
  run(opts?: RunOptions) { return attachTo(stateOf(this), runModule(opts)); }
  use(m: Module<any>) { return attachTo(stateOf(this), m); }
  participants(roles: string[]) { return withParticipants(stateOf(this), roles); }
  instance(mode: InstanceMode) { return withInstance(stateOf(this), mode); }
  principal(p: PrincipalDecl) { return withPrincipal(stateOf(this), p); }
  skills(entries: SkillEntry[], opts?: SkillsOptions) { return withSkills(stateOf(this), entries, opts); }
  docs(opts: DocsOptions) { return attachTo(stateOf(this), docsModule(opts)); }
  artifacts(kinds: string[], opts?: ArtifactsOptions) { return attachTo(stateOf(this), artifactsModule(kinds, opts)); }
  reply(schema: JsonSchema, opts?: ReplyOptions) { return withReply(stateOf(this), schema, opts); }
  describe(d: Describe) { return withDescribe(stateOf(this), d); }
  a2aTask(opts?: A2ATaskOptions<any>) { return withA2ATask(stateOf(this), opts); }
  hooks(hooks: Hooks<any>) {
    const s = stateOf(this);
    return make({ ...s, hookSet: { ...s.hookSet, ...hooks } });
  }
  [wireTaskKey](spec: A2ATaskSpec, roles: readonly string[] | undefined) { return withWiredTask(stateOf(this), spec, roles); }
}

const emptySkillRefs: readonly AgentSkillRef[] = Object.freeze([]);
const emptyHooks: Readonly<Hooks<any>> = Object.freeze({});
const emptyPromptDecls: readonly PromptDecl[] = Object.freeze([]);

/**
 * An actor definition: the shared core (name, state, modules, roots' participants and route mode) and
 * the capability methods that make sense without a loop. The loop's own (`tools`, `tool`, `skills`,
 * `docs`, `context`, `prompts`, `hooks`) are an agent's.
 */
class ActorImpl {
  [stateKey]: State;
  readonly kind = 'actor' as const;
  readonly name: string;
  readonly config: Readonly<AgentConfig>;
  readonly modules: readonly Module<any>[];
  readonly handler: unknown;
  readonly a2aTaskSpec: A2ATaskSpec | undefined;
  // What the bundle reads off every definition; an actor declares none of the agent's.
  readonly hookSet = emptyHooks;
  readonly promptDecls = emptyPromptDecls;
  readonly participantRoles: readonly string[] | undefined;
  readonly instanceMode: InstanceMode | undefined;
  readonly principalDecl: PrincipalDecl | undefined;
  readonly skillRefs = emptySkillRefs;
  readonly maxSkills = undefined;
  readonly replyDecl = undefined;
  readonly description: Describe | undefined;
  readonly relay?: RelaySpec;
  readonly hooks?: (hooks: RelayHooks<any>) => unknown;

  constructor(s: State) {
    this[stateKey] = s;
    this.name = s.name;
    this.config = Object.freeze({ ...s.config });
    this.modules = Object.freeze([...s.modules]);
    // the task behavior (a2a.ts) wraps the receive it is given
    this.handler = s.a2aTask && typeof s.handler === 'function' ? taskReceive(s.handler as never, s.a2aTask) : s.handler;
    this.a2aTaskSpec = s.a2aTask;
    this.participantRoles = s.participants;
    this.instanceMode = s.instance;
    this.principalDecl = s.principal;
    this.description = s.describe;
    if (s.relay) {
      // a relay (relay.ts): its spec, and its hooks, which make a new receive
      const spec = s.relay;
      this.relay = spec;
      this.hooks = (hooks: RelayHooks<any>) => {
        const next = spec.rehook(hooks);
        return make({ ...s, relay: next.spec, handler: next.handler });
      };
    }
    Object.freeze(this);
  }
  a2aTask(opts?: A2ATaskOptions<any>) { return withA2ATask(stateOf(this), opts); }
  describe(d: Describe) { return withDescribe(stateOf(this), d); }
  subagents(...templates: (AgentRef | SubagentTemplate)[]) { return attachTo(stateOf(this), subagentsModule(templates)); }
  wiretap(source: AgentRef | string, opts?: WiretapOptions) { return attachTo(stateOf(this), wiretapModule(source, opts)); }
  labels(decl: LabelDecl) { return attachTo(stateOf(this), labelsModule(decl)); }
  wake(policy: WakeArg) { return attachTo(stateOf(this), wakeModule(policy)); }
  clientEvents(config: ClientEventsConfig) { return attachTo(stateOf(this), clientEventsModule(config)); }
  artifacts(kinds: string[], opts?: ArtifactsOptions) { return attachTo(stateOf(this), artifactsModule(kinds, opts)); }
  use(m: Module<any>) { return attachTo(stateOf(this), m); }
  participants(roles: string[]) { return withParticipants(stateOf(this), roles); }
  instance(mode: InstanceMode) { return withInstance(stateOf(this), mode); }
  principal(p: PrincipalDecl) { return withPrincipal(stateOf(this), p); }
  receive(fn: unknown) {
    const s = stateOf(this);
    if (s.relay) throw new Error(`relay ${s.name}: a relay's receive is the SDK's; shape what it does with .hooks()`);
    if (typeof fn !== 'function') throw new Error(`actor ${s.name}: .receive() takes the receive function, (ctx, batch) => ...`);
    return make({ ...s, handler: fn });
  }
  [wireTaskKey](spec: A2ATaskSpec, roles: readonly string[] | undefined) { return withWiredTask(stateOf(this), spec, roles); }
}

function make<Ext>(s: State): AgentDef<Ext> {
  return (s.kind === 'actor' ? new ActorImpl(s) : new AgentImpl(s)) as unknown as AgentDef<Ext>;
}

/** The declaration fromPrompt*() instructions make, if any (the deprecated prompt() makes none). */
export function instructionsPromptDecl(i: Instructions | undefined): PromptDecl | undefined {
  if (i === undefined || typeof i === 'string' || !('prompt' in i)) return undefined;
  return promptRefDecl(i);
}

/** Resolve a reference to a definition name. */
export function agentName(ref: string | AgentRef): string {
  return typeof ref === 'string' ? ref : ref.name;
}

/** The label specs an agent declares through `.labels()`, if any. */
export function declaredLabels(def: AgentDef<any>): Record<string, LabelSpec> {
  const m = def.modules.find((x) => x.name === 'labels');
  return m ? ((m.config as unknown as { keys: Record<string, LabelSpec> }).keys ?? {}) : {};
}
