// `bundle({...})`: the app's forest. Agents are discovered from the roots
// through subagents and wiretaps; the result emits manifest v2
// (internal/domain/manifest.go) and binds agents to the host at run time.

import { checkAnnotations, type Describe } from './describe';
import { agentName, declaredLabels, instructionsPromptDecl, instructionsRef, modelDefaultsWire, modelRolePattern, type AgentDef, type ManifestModelDefaults } from './agent';
import { normalizeParticipants, validRoleName, type ParticipantRole, type ParticipantsDecl } from './participants';
import { mergePromptDecls, parsePromptDecl, type PromptDecl } from './prompts';
import { checkToolShape, wholeForest } from './modules/host';
import { normalizeMemory, type MemoryDecl } from './modules/memory';
import { normalizeArtifacts, type ArtifactsDecl } from './modules/artifacts';
import { normalizeUses } from './modules/resources';
import { connectionNamePattern, normalizeConnections, type ConnectionsDecl } from './connections';
import { normalizeSpecs, sameSpec, type LabelDecl, type LabelSpec, type VarDecl } from './modules/labels';
import { isActorDef, type ActorDef } from './actor';
import { isRelayDef, relayOf, type RelayKindDecl, type RelayKindMember } from './relay';
import { isWorkspaceDef } from './workspace';
import type { ActorActivation } from './actorRuntime';
import { activate, type Activation, type Host } from './runtime';
import { isSkillDef, skillPromptDecl, skillWire, type ManifestAgentSkill, type ManifestSkill, type SkillDef } from './skills';
import type { AgentRef, Duration, Json, JsonObject, JsonSchema, ToolAnnotations, ToolRetry } from './types';

export interface BundleDef {
  /** The app name; sessions and definition URNs carry it. */
  app: string;
  /**
   * The app in one line of plain text (at most 160 characters, no line break): what the console's
   * lists and the app's overview say of it. Optional: without it they read the About's (the
   * README's) first sentence.
   */
  summary?: string;
  /** Actors and agents booted at session start. Everything reachable from them is part of the bundle. */
  roots: Definition[];
  /**
   * How the app's sessions are made (docs/2026-11-06-design-exposure.md D2), once: the participant `roles` and
   * their seats, the `partition` (its input, mode and where its value comes from), and the roots the
   * outside may reach (`exposed`, each with the platform signals its clients are shown). A root not
   * exposed is internal: nothing that comes through an ingress posts to it or reads its outbox. A root's
   * own gate is `.participants([...])`: the roles whose posts it takes. A bundle exposes at least one
   * root (the linter's `session/none-exposed`; the publish refuses one that exposes none).
   */
  session?: SessionDecl;
  /** Labels the app accepts at session creation, beyond what agents declare. */
  labels?: LabelDecl;
  /**
   * Vars the agents read from settings (`fromVar()`, `ctx.session.vars`): a bare type (`'string'`) is
   * required — settings must set it — and `{ type, default, description? }` is optional: the default
   * runs unless settings override it.
   */
  vars?: VarDecl;
  /**
   * The model roles the agents run on (`agent(name, { model: 'fast' })`): role →
   * `{ description?, default? }`, where `default` is another role to fall back to. Settings map roles
   * to concrete models (`models: { fast: { model, api, base_url } }`); an unmapped role falls back to its
   * default role, then to the app's model, then to the node's, so the bundle runs on a node that maps none.
   */
  models?: Record<string, ModelRoleDecl>;
  /** Inputs the caller supplies at session creation. */
  inputs?: LabelDecl;
  /**
   * Prompts any agent loads at run time, as "source:id[@ref]" or `{ id, source, ref? }`, beyond what
   * agents declare with `.prompts()` and fromPrompt*() instructions. Every session pins all of them.
   */
  prompts?: (string | PromptDecl)[];
  /**
   * Skills the bundle declares beyond the ones its agents list (`.skills()` declares those). A skill
   * no agent lists is the linter's `skills/unused`.
   */
  skills?: SkillDef[];
  /**
   * The resource modules the app uses (docs/2026-10-04-design-resource.md §2): module → its declaration (what the
   * module takes; `null` or `{}` when it takes none). A node without one of them refuses the publish.
   * Each role grants the actions the modules add with `session: { roles: { <role>: { may: [...] } } }`; code
   * reaches a module with `ctx.use('<module>')`, and an agent also gets its tools.
   */
  uses?: BundleUses;
  /**
   * Edges between roots (docs/model.md §2.1): `{ from, to }` lets `from`'s row send to `to`'s, and
   * `{ between: [a, b] }` is both ways. Each end is a root of this bundle, singleton or instanced, as
   * its definition or its name: every row of `from` (the singleton's, or each instance's as it opens)
   * may send to every row of `to`, named `to` for a singleton, `'to[<key>]'` for one open instance and
   * `'to[*]'` for each. An edge grants sending only, never spawning or closing across roots; the
   * recipient wakes under its own wake policy and sees a message from the sender.
   */
  peers?: PeerDecl[];
  /**
   * The outbound HTTP endpoints the app calls through `arbor:http` (docs/scripting.md "Outbound HTTP"),
   * by name: where (`url`, or left to settings), how its credential rides (`auth`: a header with an
   * optional prefix, or a query parameter), further `hosts` an absolute URL may name, the `methods` it
   * may use, the header an unsafe call's idempotency key rides in, a default `timeout`. Never a secret:
   * the app's settings give the credential (`http.<name>.credential`) and may set the URL.
   */
  http?: Record<string, HttpEndpointDecl>;
  /**
   * The app's schedules (docs/scripting.md "Schedules"), by name: what each posts when it fires, a
   * `text` (a user message) or a `payload` with its `kind` (`user_msg`, the default, or
   * `client_event`); the `root` it posts to (required: a root of the bundle, its definition or its name,
   * exposed or not, since a schedule is Arbor's own; the linter's `schedules/no-root` and
   * `schedules/unknown-root`); and, for a partitioned
   * app, the `partition` it posts to (absent: the environment's setting names it). Never when: the
   * environment arms each with `schedule.<name>.spec` (a cron expression or `every 15m`, in UTC), and
   * a schedule with no spec does not fire. A firing is a post to the partition as the app's own
   * service identity (`app:<app>`); an app with no partition gets a new session each firing.
   */
  schedules?: Record<string, ScheduleDecl>;
}

/** `bundle({ session })`: how the app's sessions are made (domain.SessionDecl). */
export interface SessionDecl {
  /**
   * The participant roles of the app (docs/model.md §4 "Participants"): role → `{ max, principal?, join?, may? }`,
   * exactly one principal, `join` `self` (default) or `invite`. Absent: one implicit role, `user`, max 1,
   * principal. Settings say who holds each role (the role map, `role.<role>: [admits]`): an audience, or
   * `{ audience?, attrs? }` matching the audience and every attribute the authenticator exposed.
   */
  roles?: ParticipantsDecl;
  /**
   * The declared string input whose value is a session's partition (docs/model.md §2 "The hierarchy"):
   * a group of the app's sessions sharing a key, which partition-wide notes are shared across. Declaring
   * it makes the input required. `{ by, mode, from }` names the input, the partition's mode
   * (docs/model.md §2.1: `many`, the default, any number running and every open a new session; `one`,
   * at most one running, a post to the partition reaches it or opens it; `once`, one session ever) and
   * where an open's value comes from (`input`, the default, which only an operator or a service may
   * supply; `identity.subject`; `identity.attr:<name>`; `identity.partition`, the claim a BFF minted
   * into its token). The string alone is `{ by }`.
   */
  partition?: string | PartitionDecl;
  /**
   * The roots the outside may reach, in order, each its definition or its name, or `{ root, events }`
   * with the platform signals its clients are shown (fallback notices, retractions, tools' progress).
   * At least one.
   */
  exposed?: (Definition | string | ExposedDecl)[];
}

/** One exposed root with the platform signals its clients are shown (domain.ExposedRoot). */
export interface ExposedDecl {
  /** The root: its definition, or its name. */
  root: Definition | string;
  events?: ExposedEvents;
  /**
   * An opaque dictionary for an edge that needs tuning the core should not understand
   * (domain.ExposedRoot.Annotations): keys `<consumer>.<key>` (`a2a.skills`, `a2a.provider`), values
   * any JSON, at most 16 KiB together. The kernel stores it and never reads it; an Agent2Agent
   * ingress reads `a2a.*`. The escape hatch: `.describe()` on the root is the primary path.
   */
  annotations?: Record<string, Json>;
}

/** What an exposed root's clients are shown of the platform's signals (domain.EventExposure). */
export interface ExposedEvents {
  fallback?: boolean;
  retract?: boolean;
  tool_progress?: boolean;
}

/** The session declaration as the manifest carries it (domain.SessionDecl): roots by name. */
export interface ManifestSession {
  roles?: Record<string, ParticipantRole>;
  partition?: { by: string; mode?: PartitionMode; from?: string };
  exposed?: { root: string; events?: ExposedEvents; annotations?: Record<string, Json> }[];
}

/** One `bundle({ schedules })` schedule (domain.ScheduleDecl). */
export interface ScheduleDecl {
  description?: string;
  /** A user message with this text; or give a `payload` instead. */
  text?: string;
  /** The payload's kind: `user_msg` (the default) or `client_event`. */
  kind?: 'user_msg' | 'client_event';
  /** The message's payload, an object; or give a `text` instead. */
  payload?: JsonObject;
  /** The root it posts to: its definition or its name, a root of the bundle (required). */
  root: Definition | string;
  /** The partition it posts to (a partitioned app only); absent: the environment's setting names it. */
  partition?: string;
}

/** One `bundle({ http })` endpoint (domain.HTTPEndpointDecl). */
/** How a partition's sessions run (docs/model.md §2.1): how many at once, and whether another opens after a close. */
export type PartitionMode = 'many' | 'one' | 'once';

/**
 * The partition: the declared string input (`by`), the mode (many when absent) and where an open's
 * value comes from (`from`: `input` when absent, `identity.subject`, `identity.attr:<name>`,
 * `identity.partition`).
 */
export interface PartitionDecl {
  by: string;
  mode?: PartitionMode;
  from?: string;
}

const partitionModes: readonly PartitionMode[] = ['many', 'one', 'once'];
const partitionSources = /^(input|identity\.subject|identity\.partition|identity\.attr:.+)$/;

/** The partition as given (its input's name, or `{ by, mode, from }`) checked and spelled out. */
function normalizePartition(decl: string | PartitionDecl, where: string): PartitionDecl {
  if (typeof decl === 'string') {
    if (decl === '') throw new Error(`${where}: partition must name a declared input`);
    return { by: decl };
  }
  if (decl === null || typeof decl !== 'object' || Array.isArray(decl)) {
    throw new Error(`${where}: partition is an input's name or { by, mode, from }`);
  }
  for (const k of Object.keys(decl)) {
    if (k !== 'by' && k !== 'mode' && k !== 'from') throw new Error(`${where}: partition: unknown field "${k}" (partition is { by, mode, from })`);
  }
  if (typeof decl.by !== 'string' || decl.by === '') throw new Error(`${where}: partition must name a declared input (partition.by)`);
  if (decl.mode !== undefined && !partitionModes.includes(decl.mode)) {
    throw new Error(`${where}: partition.mode is one of many, one, once (got ${JSON.stringify(decl.mode)})`);
  }
  if (decl.from !== undefined && (typeof decl.from !== 'string' || !partitionSources.test(decl.from))) {
    throw new Error(`${where}: partition.from is input, identity.subject, identity.attr:<name> or identity.partition (got ${JSON.stringify(decl.from)})`);
  }
  return { by: decl.by, ...(decl.mode !== undefined ? { mode: decl.mode } : {}), ...(decl.from !== undefined ? { from: decl.from } : {}) };
}

/** What each exposed entry may set of the signals. */
const exposedEventKeys = ['fallback', 'retract', 'tool_progress'];

/**
 * The session declaration as given, checked and in wire form (roots by name). Throws on a shape the
 * manifest cannot carry; that an exposed name is a root, and an actor's participants name declared
 * roles, is the linter's (`session/not-a-root`, `participants/undeclared-role`), which places it.
 */
function sessionWire(app: string, decl: SessionDecl): { roles?: Record<string, ParticipantRole>; partition?: PartitionDecl; exposed: { root: string; events?: ExposedEvents; annotations?: Record<string, Json> }[] } {
  const where = `bundle ${app}: session`;
  if (decl === null || typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`${where} is { roles?, partition?, exposed }`);
  for (const k of Object.keys(decl)) {
    if (k !== 'roles' && k !== 'partition' && k !== 'exposed') throw new Error(`${where}: unknown field "${k}" (session is { roles, partition, exposed })`);
  }
  const roles = decl.roles === undefined ? undefined : normalizeParticipants(decl.roles, `${where}.roles`);
  const partition = decl.partition === undefined ? undefined : normalizePartition(decl.partition, where);
  if (decl.exposed !== undefined && !Array.isArray(decl.exposed)) throw new Error(`${where}.exposed is a list of roots (a definition, its name, or { root, events })`);
  const exposed = (decl.exposed ?? []).map((e, i) => {
    const at = `${where}.exposed[${i}]`;
    if (e === null || e === undefined) throw new Error(`${at}: a root, its name, or { root, events }`);
    if (typeof e === 'string' || isAgentDef(e)) return { root: agentName(e as Definition | string) };
    const x = e as ExposedDecl;
    if (typeof x !== 'object' || x.root === undefined || x.root === null) throw new Error(`${at}: a root, its name, or { root, events }`);
    for (const k of Object.keys(x)) {
      if (k !== 'root' && k !== 'events' && k !== 'annotations') throw new Error(`${at}: unknown field "${k}" (an exposed entry is { root, events, annotations })`);
    }
    const annotations = x.annotations === undefined ? undefined : checkAnnotations(x.annotations, at);
    const withAnn = annotations && Object.keys(annotations).length ? { annotations } : {};
    if (x.events === undefined) return { root: agentName(x.root), ...withAnn };
    if (x.events === null || typeof x.events !== 'object' || Array.isArray(x.events)) throw new Error(`${at}.events is { fallback?, retract?, tool_progress? }`);
    for (const [k, v] of Object.entries(x.events)) {
      if (!exposedEventKeys.includes(k)) throw new Error(`${at}.events: unknown signal "${k}" (fallback, retract, tool_progress)`);
      if (typeof v !== 'boolean') throw new Error(`${at}.events.${k} is true or false`);
    }
    return { root: agentName(x.root), events: { ...x.events }, ...withAnn };
  });
  return { ...(roles ? { roles } : {}), ...(partition ? { partition } : {}), exposed };
}

/**
 * The connections an endpoint's `auth` may name: the bundle's declared names, or any string when it
 * declares none (the build refuses an undeclared one then).
 */
export type EndpointConnection<C> = [Extract<keyof C, string>] extends [never] ? string : Extract<keyof C, string>;

export interface HttpEndpointDecl<N extends string = string> {
  /** The base URL: `https://`, or `http://` to a literal loopback for development. Absent: settings give it. */
  url?: string;
  description?: string;
  /**
   * How the credential rides: `{ header, prefix? }` or `{ query }`, its value the one settings give; or
   * `{ connection }`, a connection the bundle declares (uses.connections), whose token for the calling
   * actor's holder the node adds as `Authorization: Bearer` at send time (docs/scripting.md
   * "Connections"). Absent: no credential.
   */
  auth?: { header: string; prefix?: string } | { query: string } | { connection: N };
  /** Further hosts an absolute URL may name: exact, or `*.domain`. */
  hosts?: string[];
  /** The methods the endpoint allows; absent: all. */
  methods?: HttpMethod[];
  /** The header an unsafe call (POST, PUT, PATCH, DELETE) carries a stable key in (`Idempotency-Key`). */
  idempotency?: string;
  /** The endpoint's default timeout: a duration string or milliseconds. */
  timeout?: Duration;
}

/** A method an endpoint may allow. */
export type HttpMethod = 'GET' | 'HEAD' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'OPTIONS';

/** One `bundle({ peers })` entry: a directed edge, or `between` for both ways. */
export type PeerDecl = { from: Definition | string; to: Definition | string } | { between: [Definition | string, Definition | string] };

/** A peer edge on the wire (domain.PeerEdge). */
export interface ManifestPeerEdge {
  from: string;
  to: string;
}

/**
 * The coding module's declaration (docs/2026-11-09-design-coding-tools.md §1): `{}` (or `null`). It takes no
 * configuration: the repositories and the policy are the environment's `coding.*` keys.
 */
export type CodingDecl = Record<string, never>;

/** The console module's declaration: `{}` (or `null`); it has nothing to configure. */
export type ConsoleDecl = Record<string, never>;

/**
 * `bundle({ uses })`: the modules the app uses, each with its declaration, typed for every module
 * Arbor ships (docs/configuration-model.md §6). `memory` and `artifacts` take a configuration (memory's
 * groups may name definitions, which the manifest carries as names); `coding` and `console` take `{}`.
 * The outbound, schedules and quality modules are never declared here (an ingress names an outbound
 * target, `bundle({ schedules })` the schedules, and quality is the operator's), so the type refuses
 * them. A module a deployment adds is declared by its name with whatever JSON it takes.
 */
export interface BundleUses {
  /** The node's memory module (docs/2026-10-04-design-resource.md §3): `{}` (or `null`) for working memory alone. */
  memory?: MemoryDecl | null;
  /**
   * The node's artifacts module (docs/2026-10-04-design-resource.md §4): the kinds, `{ kinds: { sheet: {...} } }`;
   * `{}` for search and read over the shipped reference files alone. An agent lists the kinds it reads
   * and writes with `.artifacts()`; roles are granted `artifacts.read` / `artifacts.write` / `artifacts.create` (`:<kind>`).
   */
  artifacts?: ArtifactsDecl | null;
  /** The node's coding module (docs/2026-11-09-design-coding-tools.md): `{}` (or `null`). */
  coding?: CodingDecl | null;
  /** The node's console module: `{}` (or `null`). */
  console?: ConsoleDecl | null;
  /**
   * The connections the app needs (docs/2026-11-10-design-connections.md §2), by the app's own names: each a recipe
   * (`provider`), the `scopes` to ask for, who holds it (`as`: `participant`, the default; `app`;
   * `partition` with its `role`). `bundle()` infers the names as a literal union (`ConnectionName`).
   */
  connections?: ConnectionsDecl;
  /** Never declared: an ingress names its outbound target. */
  outbound?: never;
  /** Never declared: `bundle({ schedules })` declares the schedules. */
  schedules?: never;
  /** Never declared: the quality module is the operator's, always on. */
  quality?: never;
  [module: string]: Json | MemoryDecl | ArtifactsDecl | ConnectionsDecl | undefined;
}

/** A definition a bundle holds: an `actor()`, or an `agent()` (an actor whose receive is the loop). */
export type Definition = AgentDef<any> | ActorDef<any, any>;

/** One declared model role (domain.ModelRole). */
export interface ModelRoleDecl {
  description?: string;
  /** Another declared role this one falls back to when settings do not map it. */
  default?: string;
}

/** Manifest v2: what domain/manifest.go decodes. */
export interface Manifest {
  app: string;
  /** The app in one line (domain.Manifest.Summary). */
  summary?: string;
  roots: string[];
  /** How the app's sessions are made (domain.Manifest.Session). */
  session?: ManifestSession;
  agents: Record<string, ManifestAgent>;
  labels?: Record<string, LabelSpec>;
  vars?: Record<string, LabelSpec>;
  inputs?: Record<string, LabelSpec>;
  /** The model roles (domain.Manifest.Models). */
  models?: Record<string, ModelRoleDecl>;
  /** Every prompt the bundle uses, once per source and id (domain.PromptDecl). */
  prompts?: PromptDecl[];
  /** Prompts shipped as files (`prompts/<id>.md`): added by the build, never by the SDK. */
  prompt_files?: Record<string, string>;
  /** The bundle's skills (domain.Manifest.Skills). */
  skills?: Record<string, ManifestSkill>;
  /** Reference files shipped as `docs/**` (`.md`, `.txt`): added by the build, never by the SDK. */
  doc_files?: Record<string, string>;
  /** The resource modules the app uses, with their declarations (domain.Manifest.Uses). */
  uses?: Record<string, Json>;
  /** The edges between roots (domain.Manifest.Peers), `between` written as two. */
  peers?: ManifestPeerEdge[];
  /** The outbound HTTP endpoints (domain.Manifest.HTTP). */
  http?: Record<string, HttpEndpointDecl>;
  /** The schedules (domain.Manifest.Schedules). */
  schedules?: Record<string, ManifestSchedule>;
}

export interface ManifestAgent {
  /** `actor` for an `actor()` (domain.AgentDef.Kind); absent for an agent. */
  kind?: 'actor';
  instructions?: string;
  /** The model role (domain.AgentDef.Model). */
  model?: string;
  defaults?: ManifestModelDefaults;
  modules: Record<string, Json>;
  initial_state?: JsonObject;
  /** The roles this root admits (domain.ManifestAgent.Participants); absent means the principal role. */
  participants?: string[];
  /** This root's route mode (domain.AgentDef.Instance); absent means singleton. */
  instance?: string;
  /** Who this root acts for (domain.AgentDef.Principal); absent means the app. */
  principal?: 'app' | 'opener';
  /** The skills this agent may load (domain.AgentDef.Skills). */
  skills?: ManifestAgentSkill[];
  /** How many may be loaded at once (domain.AgentDef.MaxSkills); absent means 3. */
  max_skills?: number;
  /** A relay (`relay()`, domain.AgentDef.Relay): what the surfaces name; the kernel reads nothing from it. */
  relay?: true;
  /** A relay's kinds and their declared audiences (domain.AgentDef.RelayKinds), for the build's lint. */
  relay_kinds?: Record<string, RelayKindWire>;
  /** The SDK's workspace (`workspace`, domain.AgentDef.Workspace): what the surfaces name; the kernel reads nothing from it. */
  workspace?: true;
  /** This root may end its own session (domain.AgentDef.EndsSession); absent means it may not. */
  ends_session?: true;
  /** The client tools it offers, for the contract (domain.AgentDef.ClientTools); absent means none. */
  client_tools?: ManifestClientTool[];
  /** Each tool's retry by tool name, a skill's it may load included (domain.AgentDef.ToolRetry); absent means none declares one. */
  tool_retry?: Record<string, ToolRetry>;
  /** Each tool's output schema by tool name, a skill's it may load included (domain.AgentDef.ToolOutput); absent means none declares one. */
  tool_output?: Record<string, JsonSchema>;
  /** The annotations each tool declares (`ToolDef.annotations`), by name: checked at build (domain.AgentDef.ToolAnnotations). */
  tool_annotations?: Record<string, ToolAnnotations>;
  /** The mock tools: an output schema and no handler (domain.AgentDef.MockTools); absent means none. */
  mock_tools?: string[];
  /**
   * The agent's own tools (its modules', client tools among them, and its skills'), by name, each
   * with its parameters' names (domain.AgentDef.ToolParams): what the configuration's
   * `tool.<name>` keys may name. Absent means none.
   */
  tool_params?: Record<string, string[]>;
  /** The typed final reply (domain.AgentDef.Reply): its schema and retries; absent means the reply is text. */
  reply?: { schema: JsonSchema; retries: number };
  /** What it says of itself (`.describe()`, domain.AgentDef.Describe); absent when it says nothing. */
  describe?: Describe;
}

/** A client tool as the manifest declares it (domain.ClientToolDecl). */
export interface ManifestClientTool {
  name: string;
  description: string;
  params: JsonSchema;
  /** The answer's schema, when the tool declares one. */
  output?: JsonSchema;
}

/** A validated bundle: what the entry exports and what the host drives. */
export interface Bundle<C extends string = string> {
  readonly app: string;
  /** The declared connections' names (uses.connections), sorted; `ConnectionName<typeof b>` is their union. */
  readonly connections: readonly C[];
  readonly roots: readonly string[];
  /** The roots the session declaration exposes, by name, in order. */
  readonly exposed: readonly string[];
  readonly agents: ReadonlyMap<string, AgentDef<any>>;
  /** Every skill the bundle declares or an agent lists, by name. */
  readonly skills: ReadonlyMap<string, SkillDef>;
  /** The definition of that name; throws when the bundle has none. */
  agent(name: string): AgentDef<any>;
  /** The declarative half of the bundle. */
  manifest(): Manifest;
  /**
   * Bind one definition to a host for one activation. Called by the Go loader, which reads the
   * activation's `kind`; not for app code. `K` only types the result (`activate<'actor'>(...)`).
   */
  activate<K extends 'agent' | 'actor' = 'agent'>(name: string, host: Host): K extends 'actor' ? ActorActivation : Activation;
}

/** The names a bundle declares under uses.connections, as a literal union (never when it declares none). */
export type ConnectionName<B> = B extends Bundle<infer C> ? (string extends C ? never : C) : never;

/**
 * Declare a bundle. Throws on structural mistakes so they surface at build time, not at session creation.
 * The names of `uses.connections` are inferred as a literal union (`ConnectionName<typeof b>`).
 */
export function bundle<const C extends ConnectionsDecl = {}>(
  def: Omit<BundleDef, 'http'> & { uses?: BundleUses & { connections?: C }; http?: Record<string, HttpEndpointDecl<EndpointConnection<C>>> },
): Bundle<Extract<keyof C, string>> {
  if (!def.app || /[\s:]/.test(def.app)) {
    throw new Error(`bundle app ${JSON.stringify(def.app)} must be non-empty and contain no whitespace or ':'`);
  }
  if (!def.roots?.length) throw new Error(`bundle ${def.app}: at least one root is required`);
  if (def.summary !== undefined) {
    if (typeof def.summary !== 'string' || /[\r\n]/.test(def.summary) || [...def.summary].length > 160) {
      throw new Error(`bundle ${def.app}: summary is one line of plain text, at most 160 characters`);
    }
  }

  const agents = discover(def.app, def.roots as AgentDef<any>[]);
  const roots = def.roots.map((r) => r.name);
  for (const a of agents.values()) {
    const d = a as Definition;
    if (isActorDef(d) && typeof d.handler !== 'function') {
      throw new Error(`bundle ${def.app}: actor ${d.name} has no receive; give one in actor(name, { receive }) or with .receive(fn)`);
    }
    if (!isActorDef(d)) {
      // every tool a module brings, not only the ones .tool() checked: a mock (no handler) needs
      // its output schema (docs/2026-10-21-design-eval.md §5.6)
      for (const t of [...a.modules.flatMap((m) => m.tools ?? []), ...a.skillRefs.flatMap((r) => r.skill.tools)]) {
        checkToolShape(t, `bundle ${def.app}: agent ${a.name}`);
      }
    }
  }
  const old = def as { entry?: unknown; gateways?: unknown; participants?: unknown; partition?: unknown };
  if (old.entry !== undefined || old.gateways !== undefined) {
    throw new Error(`bundle ${def.app}: gateways are gone; say which roots the outside reaches with session: { exposed: [root, ...] }, and who may post to a root with its .participants([...])`);
  }
  if (old.participants !== undefined) {
    throw new Error(`bundle ${def.app}: participants moved to session.roles (bundle({ session: { roles } }))`);
  }
  if (old.partition !== undefined) {
    throw new Error(`bundle ${def.app}: partition moved to session.partition (bundle({ session: { partition: { by, mode, from } } }))`);
  }
  const session = def.session === undefined ? undefined : sessionWire(def.app, def.session);

  const labels = def.labels ? normalizeSpecs(def.labels, 'labels') : {};
  for (const a of agents.values()) {
    for (const [k, spec] of Object.entries(declaredLabels(a))) {
      const prior = labels[k];
      if (prior && !sameSpec(prior, spec)) {
        throw new Error(`bundle ${def.app}: label ${JSON.stringify(k)} is declared twice with different specs (agent ${a.name})`);
      }
      labels[k] = spec;
    }
  }
  const vars = def.vars ? normalizeSpecs(def.vars, 'vars') : {};
  const inputs = def.inputs ? normalizeSpecs(def.inputs, 'inputs') : {};
  const models = normalizeModelRoles(def.app, def.models ?? {});
  for (const a of agents.values()) {
    const role = a.config.model;
    if (role !== undefined && !(role in models)) {
      throw new Error(`bundle ${def.app}: agent ${a.name} runs on model role ${JSON.stringify(role)}, which bundle.models does not declare`);
    }
  }

  const skills = collectSkills(def.app, def.skills, agents);

  // Every prompt the bundle uses: the bundle's own list, then each agent's fromPrompt*()
  // instructions and .prompts(), in discovery order, then the skills' prompts; one ref per source and id.
  const declared: PromptDecl[] = (def.prompts ?? []).map((p) => parsePromptDecl(p, `bundle ${def.app}: prompts`));
  for (const a of agents.values()) {
    const fromInstructions = instructionsPromptDecl(a.config.instructions);
    if (fromInstructions) declared.push(fromInstructions);
    declared.push(...a.promptDecls);
  }
  for (const sk of skills.values()) {
    const d = skillPromptDecl(sk);
    if (d) declared.push(d);
  }
  const prompts = mergePromptDecls(declared, `bundle ${def.app}`);

  const partition = session?.partition;
  if ((def as { artifacts?: unknown }).artifacts !== undefined) {
    throw new Error(`bundle ${def.app}: artifacts moved under uses.artifacts.kinds`);
  }
  if ((def as { groups?: unknown }).groups !== undefined) {
    throw new Error(`bundle ${def.app}: groups moved under uses.memory.groups`);
  }
  const uses = normalizeUses(def.app, def.uses === undefined ? undefined : usesWire(def.app, def.uses, agents));
  if (uses && 'connections' in uses) uses['connections'] = normalizeConnections(def.app, uses['connections'], session) as unknown as Json;
  const connections = Object.keys((uses?.['connections'] ?? {}) as object).sort();
  // a workspace's operations are the coding module's methods (docs/2026-11-09-design-coding-tools.md §1)
  for (const a of agents.values()) {
    if (isWorkspaceDef(a) && !(uses && 'coding' in uses)) throw new Error(`bundle ${def.app}: ${a.name} is a workspace, which needs the coding module: declare uses: { coding: {} }`);
  }
  const artifactKinds = (uses?.['artifacts'] as { kinds?: Record<string, Json> } | null | undefined)?.kinds;
  for (const a of agents.values()) {
    const m = a.modules.find((x) => x.name === 'artifacts');
    if (!m) continue;
    for (const k of (m.config as { kinds: string[] }).kinds) {
      if (!artifactKinds || !(k in artifactKinds)) {
        throw new Error(`bundle ${def.app}: agent ${a.name} lists artifact kind ${JSON.stringify(k)}, which uses.artifacts.kinds does not declare`);
      }
    }
  }
  for (const a of agents.values()) {
    if (a.config.endsSession && !roots.includes(a.name)) {
      throw new Error(`bundle ${def.app}: ${isActorDef(a) ? 'actor' : 'agent'} ${a.name} declares endsSession, but only a root may end its session; a child ends itself, its parent closes it`);
    }
  }
  for (const a of agents.values()) {
    if (a.participantRoles === undefined) continue;
    // a relay is a place people talk, a root or a child a parent spawns (exposed, docs/model.md §3)
    if (!roots.includes(a.name) && !isRelayDef(a)) {
      throw new Error(`bundle ${def.app}: agent ${a.name} declares .participants(), but only a root talks to participants`);
    }
    // A role the bundle does not declare is the linter's participants/undeclared-role (with its location).
  }

  for (const a of agents.values()) {
    const i = a.config.instructions;
    if (i !== undefined && typeof i !== 'string' && 'var' in i && !(i.var in vars)) {
      throw new Error(`bundle ${def.app}: agent ${a.name} reads var ${JSON.stringify(i.var)}, which bundle.vars does not declare`);
    }
    for (const m of a.modules) {
      for (const ref of m.refs ?? []) {
        if (agents.get(ref.name) !== ref) {
          throw new Error(`bundle ${def.app}: agent ${a.name} (${m.name}) wires to an agent named ${JSON.stringify(ref.name)} that is not the one in the bundle`);
        }
      }
      if (m.name === 'subagents') {
        for (const t of (m.config as { templates: { template: string }[] }).templates) {
          if (!agents.has(t.template)) {
            throw new Error(`bundle ${def.app}: agent ${a.name} names subagent template ${JSON.stringify(t.template)}, which is not in the bundle`);
          }
        }
      }
      if (m.name === 'wiretap') {
        const source = (m.config as { source: string }).source;
        if (source !== wholeForest && !agents.has(source)) {
          throw new Error(`bundle ${def.app}: agent ${a.name} wiretaps ${JSON.stringify(source)}, which is not in the bundle`);
        }
      }
    }
  }

  const peers = peerEdges(def.app, def.peers, roots);
  const relayTaps = relayWiring(def.app, agents, roots, peers);
  // an Agent2Agent task reports to its context agent over a peer edge (a2a.ts): the bundle adds it
  for (const a of agents.values()) {
    const ctxName = (a as { a2aTaskSpec?: { context?: string } }).a2aTaskSpec?.context;
    if (ctxName === undefined) continue;
    if (!roots.includes(a.name) || !roots.includes(ctxName)) throw new Error(`bundle ${def.app}: the task ${a.name} and its context agent ${ctxName} are both roots (roots: [...a2a({ context, task }).roots])`);
    if (!peers.some((e) => e.from === a.name && e.to === ctxName)) peers.push({ from: a.name, to: ctxName });
  }
  const http = def.http === undefined ? {} : httpEndpoints(def.app, def.http, connections);
  const schedules = def.schedules === undefined ? {} : scheduleDecls(def.app, def.schedules, partition !== undefined);

  const b: Bundle<Extract<keyof C, string>> = {
    app: def.app,
    connections: Object.freeze(connections as Extract<keyof C, string>[]),
    roots: Object.freeze(roots),
    exposed: Object.freeze((session?.exposed ?? []).map((e) => e.root)),
    agents,
    skills,
    agent(name) {
      const a = agents.get(name);
      if (!a) throw new Error(`bundle ${def.app}: no agent named ${JSON.stringify(name)}`);
      return a;
    },
    manifest() {
      // Key order mirrors internal/domain/manifest.go so the file reads the same way.
      const out: Manifest = { app: def.app, roots: [...roots], ...(session ? { session: JSON.parse(JSON.stringify(session)) as ManifestSession } : {}), agents: {} };
      for (const a of agents.values()) {
        const i = instructionsRef(a.config.instructions);
        const defaults = modelDefaultsWire(a.config.defaults);
        const entryDef: ManifestAgent = {
          ...(isActorDef(a) ? { kind: 'actor' as const } : {}),
          ...(relayOf(a) ? { relay: true as const, relay_kinds: relayKindsWire(relayOf(a)!.kinds) } : {}),
          ...(isWorkspaceDef(a) ? { workspace: true as const } : {}),
          ...(i ? { instructions: i } : {}),
          ...(a.config.model !== undefined ? { model: a.config.model } : {}),
          ...(defaults ? { defaults } : {}),
          modules: {},
          ...(a.config.state ? { initial_state: a.config.state } : {}),
          ...(a.participantRoles ? { participants: [...a.participantRoles] } : {}),
          ...(a.instanceMode && a.instanceMode !== 'singleton' ? { instance: a.instanceMode } : {}),
          ...(a.principalDecl !== undefined ? { principal: a.principalDecl } : {}),
          ...(a.skillRefs.length ? { skills: a.skillRefs.map((r) => (r.loaded ? { name: r.skill.name, loaded: true } : { name: r.skill.name })) } : {}),
          ...(a.maxSkills !== undefined ? { max_skills: a.maxSkills } : {}),
          ...(a.config.endsSession ? { ends_session: true as const } : {}),
        };
        for (const m of a.modules) entryDef.modules[m.name] = m.config ?? {};
        // a relay's reader hears what the relay re-emits: a wiretap onto it, its declared kinds
        const tap = relayTaps.get(a.name);
        if (tap) entryDef.modules['wiretap'] = { source: tap.source, outbound: [...tap.outbound] };
        const clientTools = a.modules.flatMap((m) => (m.tools ?? []).filter((t) => t.runsOn === 'client'));
        if (clientTools.length) {
          entryDef.client_tools = clientTools.map((t) => ({ name: t.name, description: t.description, params: t.params, ...(t.output !== undefined ? { output: t.output } : {}) }));
        }
        const retries: Record<string, ToolRetry> = {};
        const outputs: Record<string, JsonSchema> = {};
        const mocks: string[] = [];
        const annotations: Record<string, ToolAnnotations> = {};
        const toolParams: Record<string, string[]> = {};
        for (const t of [...a.modules.flatMap((m) => m.tools ?? []), ...a.skillRefs.flatMap((r) => r.skill.tools)]) {
          const props = (t.params as { properties?: unknown } | undefined)?.properties;
          const names = props && typeof props === 'object' ? Object.keys(props as object) : [];
          const have = toolParams[t.name] ?? [];
          for (const n of names) if (!have.includes(n)) have.push(n);
          toolParams[t.name] = have.sort();
          if (t.retry !== undefined && t.runsOn !== 'client') retries[t.name] = JSON.parse(JSON.stringify(t.retry)) as ToolRetry;
          if (t.output !== undefined) outputs[t.name] = JSON.parse(JSON.stringify(t.output)) as JsonSchema;
          if (t.annotations !== undefined) {
            // a client tool declares only what a resume does with its call
            const set = Object.fromEntries(
              Object.entries(t.annotations).filter(([k, v]) => (k === 'interrupted' ? v !== undefined : v === true && t.runsOn !== 'client')),
            ) as ToolAnnotations;
            if (Object.keys(set).length) annotations[t.name] = set;
          }
          if (t.runsOn !== 'client' && typeof t.handler !== 'function' && !mocks.includes(t.name)) mocks.push(t.name);
        }
        if (Object.keys(retries).length) entryDef.tool_retry = retries;
        if (Object.keys(outputs).length) entryDef.tool_output = outputs;
        if (Object.keys(annotations).length) entryDef.tool_annotations = annotations;
        if (mocks.length) entryDef.mock_tools = mocks;
        if (Object.keys(toolParams).length) entryDef.tool_params = toolParams;
        if ((a as { description?: Describe }).description) entryDef.describe = JSON.parse(JSON.stringify((a as { description?: Describe }).description)) as Describe;
        if (a.replyDecl) entryDef.reply = { schema: JSON.parse(JSON.stringify(a.replyDecl.schema)) as JsonSchema, retries: a.replyDecl.retries };
        out.agents[a.name] = entryDef;
      }
      if (def.summary !== undefined && def.summary.trim() !== '') out.summary = def.summary.trim();
      if (Object.keys(labels).length) out.labels = labels;
      if (Object.keys(vars).length) out.vars = vars;
      if (Object.keys(inputs).length) out.inputs = inputs;
      if (Object.keys(models).length) out.models = Object.fromEntries(Object.entries(models).map(([k, v]) => [k, { ...v }]));
      if (prompts.length) out.prompts = prompts.map((p) => ({ ...p }));
      if (skills.size) out.skills = Object.fromEntries([...skills.values()].map((sk) => [sk.name, skillWire(sk)]));
      if (uses) out.uses = JSON.parse(JSON.stringify(uses)) as Record<string, Json>;
      if (peers.length) out.peers = peers.map((e) => ({ ...e }));
      if (Object.keys(http).length) out.http = JSON.parse(JSON.stringify(http)) as Record<string, HttpEndpointDecl>;
      if (Object.keys(schedules).length) out.schedules = JSON.parse(JSON.stringify(schedules)) as Record<string, ManifestSchedule>;
      return out;
    },
    activate(name, host) {
      return activate(b, b.agent(name), host) as never;
    },
  };
  return Object.freeze(b);
}

/**
 * Every skill by name: the bundle's own list, then each agent's, in discovery order. Two different
 * skills of one name throw; so does a skill tool named like a different tool of an agent listing it
 * (the same tool object in both is allowed: the linter warns, `skills/tool-in-base`).
 */
function collectSkills(app: string, own: SkillDef[] | undefined, agents: Map<string, AgentDef<any>>): Map<string, SkillDef> {
  const out = new Map<string, SkillDef>();
  const add = (sk: SkillDef, where: string) => {
    if (!isSkillDef(sk)) throw new Error(`bundle ${app}: ${where}: skills are made with skill(...)`);
    const prior = out.get(sk.name);
    if (prior && prior !== sk) throw new Error(`bundle ${app}: two different skills are named ${JSON.stringify(sk.name)} (${where})`);
    out.set(sk.name, sk);
  };
  if (own !== undefined) {
    if (!Array.isArray(own)) throw new Error(`bundle ${app}: skills is a list of skill(...)`);
    for (const sk of own) add(sk, 'bundle skills');
  }
  for (const a of agents.values()) {
    const base = new Map<string, unknown>();
    for (const m of a.modules) for (const t of m.tools ?? []) base.set(t.name, t);
    for (const r of a.skillRefs) {
      add(r.skill, `agent ${a.name}`);
      for (const t of r.skill.tools) {
        if (base.has(t.name) && base.get(t.name) !== t) {
          throw new Error(`bundle ${app}: agent ${a.name} has a tool ${JSON.stringify(t.name)} and skill ${r.skill.name} brings a different tool of that name`);
        }
      }
    }
  }
  return out;
}

/** `uses` in wire form: `uses.memory` validated, its groups as names; the other modules' declarations as given. */
function usesWire(app: string, uses: BundleUses, agents: ReadonlyMap<string, AgentDef<any>>): Record<string, Json> {
  if (uses === null || typeof uses !== 'object' || Array.isArray(uses)) return uses as never; // normalizeUses says what is wrong
  const out: Record<string, Json> = {};
  for (const [name, decl] of Object.entries(uses)) {
    if (name === 'memory' && decl !== null) out[name] = normalizeMemory(app, decl, agents) as unknown as Json;
    else if (name === 'artifacts') out[name] = normalizeArtifacts(app, decl as ArtifactsDecl | null, agents) as unknown as Json;
    else out[name] = decl as Json;
  }
  return out;
}

/**
 * The declared edges between roots as `{from, to}`, `between` expanded into two. Either end may be a
 * singleton or an instanced root. Throws on an end that is not a root of this bundle, an edge to
 * itself, an edge declared twice.
 */
function peerEdges(app: string, decl: PeerDecl[] | undefined, roots: readonly string[]): ManifestPeerEdge[] {
  if (decl === undefined) return [];
  if (!Array.isArray(decl)) throw new Error(`bundle ${app}: peers is a list of { from, to } or { between: [a, b] }`);
  const out: ManifestPeerEdge[] = [];
  const end = (ref: unknown, i: number): string => {
    const name = typeof ref === 'string' ? ref : typeof ref === 'object' && ref !== null && typeof (ref as { name?: unknown }).name === 'string' ? (ref as { name: string }).name : '';
    if (!name || !roots.includes(name)) {
      throw new Error(`bundle ${app}: peers[${i}]: ${JSON.stringify(name || ref)} is not a root of this bundle; an edge joins two roots`);
    }
    return name;
  };
  decl.forEach((p, i) => {
    const d = p as { from?: unknown; to?: unknown; between?: unknown };
    let pairs: [string, string][];
    if (d !== null && typeof d === 'object' && 'between' in d && d.from === undefined && d.to === undefined) {
      if (!Array.isArray(d.between) || d.between.length !== 2) throw new Error(`bundle ${app}: peers[${i}] is { from, to } or { between: [a, b] }`);
      const [a, b] = [end(d.between[0], i), end(d.between[1], i)];
      pairs = [[a, b], [b, a]];
    } else if (d !== null && typeof d === 'object' && d.from !== undefined && d.to !== undefined && !('between' in d)) {
      pairs = [[end(d.from, i), end(d.to, i)]];
    } else {
      throw new Error(`bundle ${app}: peers[${i}] is { from, to } or { between: [a, b] }`);
    }
    for (const [from, to] of pairs) {
      if (from === to) throw new Error(`bundle ${app}: peers[${i}]: an edge from ${from} to itself (a root already holds its own address)`);
      if (out.some((e) => e.from === from && e.to === to)) throw new Error(`bundle ${app}: peers[${i}]: the edge from ${from} to ${to} is declared twice`);
      out.push({ from, to });
    }
  });
  return out;
}

/**
 * The relays' readers and writers wired as the bundle's own (docs/model.md §3 "The relay"): each
 * reader a wiretap onto its relay for the relay's declared kinds (returned by reader name), each
 * writer a peer edge to its relay (added to peers unless declared). A wiretap watches a root and a
 * peer edge joins two roots, so a relay with readers is a root and a writer and its relay are both
 * roots; a reader taps one source, so it reads one relay and declares no `.wiretap()` of its own.
 */
function relayWiring(app: string, agents: ReadonlyMap<string, AgentDef<any>>, roots: readonly string[], peers: ManifestPeerEdge[]): Map<string, { source: string; outbound: string[] }> {
  const taps = new Map<string, { source: string; outbound: string[] }>();
  for (const a of agents.values()) {
    const spec = relayOf(a);
    if (!spec) continue;
    const where = `bundle ${app}: relay ${a.name}`;
    for (const ref of [...spec.readers, ...spec.writers]) {
      if (agents.get(ref.name) !== ref) throw new Error(`${where} wires to a definition named ${JSON.stringify(ref.name)} that is not the one in the bundle`);
    }
    for (const r of spec.readers) {
      if (!roots.includes(a.name)) throw new Error(`${where} has readers, so it is a root: a reader's wiretap watches a root`);
      const reader = agents.get(r.name)!;
      if (reader.modules.some((m) => m.name === 'wiretap')) throw new Error(`${where}: reader ${r.name} declares a .wiretap() of its own; a reader taps one source, the relay`);
      const prior = taps.get(r.name);
      if (prior) throw new Error(`${where}: ${r.name} already reads relay ${prior.source}; a reader reads one relay`);
      taps.set(r.name, { source: a.name, outbound: Object.keys(spec.kinds) });
    }
    for (const w of spec.writers) {
      if (!roots.includes(a.name) || !roots.includes(w.name)) throw new Error(`${where}: writer ${w.name} reaches the relay by a peer edge, which joins two roots; make both roots`);
      if (!peers.some((e) => e.from === w.name && e.to === a.name)) peers.push({ from: w.name, to: a.name });
    }
  }
  return taps;
}

/** A relay kind on the manifest (domain.RelayKind): its declared audience, always a list; absent, everyone. */
export interface RelayKindWire {
  for?: RelayKindMember[];
}

/** A relay's kinds as the manifest carries them (domain.RelayKind): a declared audience is always a list. */
function relayKindsWire(kinds: Readonly<Record<string, RelayKindDecl>>): Record<string, RelayKindWire> {
  return Object.fromEntries(Object.entries(kinds).map(([k, d]) => {
    if (d.for === undefined) return [k, {}];
    const members = (Array.isArray(d.for) ? d.for : [d.for]) as readonly RelayKindMember[];
    return [k, { for: members.map((x) => ({ ...x })) }];
  }));
}

const httpNamePattern = /^[a-z][a-z0-9_]{0,31}$/;
const httpMethods: readonly HttpMethod[] = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS'];
const headerToken = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
const refusedHeaders = ['host', 'content-length', 'connection', 'transfer-encoding', 'cookie'];
const hostPattern = /^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$/;
const durationPattern = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

/** A literal loopback host: localhost, 127.0.0.0/8, ::1. */
function loopbackHost(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, '').toLowerCase();
  return h === 'localhost' || h === '::1' || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h);
}

/**
 * Validate `bundle({ http })` as domain.ValidateManifest does: names, an https URL (http only to a
 * literal loopback) with no user info, query or fragment, host patterns, methods, one way for the
 * credential to ride, a positive timeout. Returns the declarations as the manifest carries them.
 */
function httpEndpoints(app: string, decl: Record<string, HttpEndpointDecl>, connections: readonly string[]): Record<string, HttpEndpointDecl> {
  if (decl === null || typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`bundle ${app}: http is { <name>: { url, auth?, hosts?, methods?, idempotency?, timeout? } }`);
  const out: Record<string, HttpEndpointDecl> = {};
  for (const [name, d] of Object.entries(decl)) {
    const where = `bundle ${app}: http.${name}`;
    if (!httpNamePattern.test(name)) throw new Error(`${where}: an endpoint name is a lower-case letter, then up to 31 of a-z, 0-9 or _`);
    if (d === null || typeof d !== 'object' || Array.isArray(d)) throw new Error(`${where} is { url, auth?, hosts?, methods?, idempotency?, timeout? }`);
    if (d.url !== undefined) {
      // the sandbox has no URL global: read the parts by hand
      const u = typeof d.url === 'string' ? /^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/([^/?#]*)([^?#]*)([?#].*)?$/.exec(d.url) : null;
      if (!u) throw new Error(`${where}.url: ${JSON.stringify(d.url)} is not a URL`);
      const [, scheme, authority, , rest] = u as unknown as [string, string, string, string, string | undefined];
      if (authority.includes('@')) throw new Error(`${where}.url carries user info; the credential belongs in settings`);
      const host = authority.startsWith('[') ? authority.slice(0, authority.indexOf(']') + 1) : authority.replace(/:\d*$/, '');
      if (!host) throw new Error(`${where}.url: ${JSON.stringify(d.url)} has no host`);
      if (scheme.toLowerCase() !== 'https' && !(scheme.toLowerCase() === 'http' && loopbackHost(host))) {
        throw new Error(`${where}.url: an endpoint is https:// (http:// only to a literal loopback, for development)`);
      }
      if (rest !== undefined) throw new Error(`${where}.url has a query or a fragment; a call gives its query`);
    }
    if (d.description !== undefined && typeof d.description !== 'string') throw new Error(`${where}.description must be a string`);
    if (d.auth !== undefined && (d.auth as { connection?: unknown }).connection !== undefined) {
      const a = d.auth as { connection?: unknown };
      if (Object.keys(a).length !== 1) throw new Error(`${where}.auth is { connection } alone: the connection's token rides as Authorization: Bearer`);
      if (typeof a.connection !== 'string' || !connectionNamePattern.test(a.connection)) throw new Error(`${where}.auth.connection: ${JSON.stringify(a.connection)} is not a connection's name`);
      if (!connections.includes(a.connection)) throw new Error(`${where}.auth.connection: ${a.connection} is not a connection the bundle declares (uses.connections)`);
    } else if (d.auth !== undefined) {
      const a = d.auth as { header?: unknown; prefix?: unknown; query?: unknown };
      const header = typeof a.header === 'string' && a.header !== '';
      const query = typeof a.query === 'string' && a.query !== '';
      if (header === query) throw new Error(`${where}.auth is { header, prefix? } or { query }, or { connection }`);
      if (header && (!headerToken.test(a.header as string) || refusedHeaders.includes((a.header as string).toLowerCase()))) {
        throw new Error(`${where}.auth.header: ${JSON.stringify(a.header)} is not a header a credential may ride in`);
      }
      if (query && a.prefix !== undefined) throw new Error(`${where}.auth.prefix goes with a header`);
      if (a.prefix !== undefined && typeof a.prefix !== 'string') throw new Error(`${where}.auth.prefix must be a string`);
    }
    for (const [i, h] of (d.hosts ?? []).entries()) {
      if (typeof h !== 'string' || !hostPattern.test(h)) throw new Error(`${where}.hosts[${i}]: ${JSON.stringify(h)} is not a host name or *.domain`);
    }
    for (const [i, m] of (d.methods ?? []).entries()) {
      if (!httpMethods.includes(m)) throw new Error(`${where}.methods[${i}]: ${JSON.stringify(m)} is not one of ${httpMethods.join(', ')}`);
    }
    if (d.idempotency !== undefined && (!headerToken.test(d.idempotency) || refusedHeaders.includes(d.idempotency.toLowerCase()))) {
      throw new Error(`${where}.idempotency: ${JSON.stringify(d.idempotency)} is not a header a call may carry`);
    }
    if (d.timeout !== undefined) {
      const ok = typeof d.timeout === 'number' ? d.timeout > 0 : durationPattern.test(d.timeout) && !/^0+(\.0+)?[a-zµ]+$/.test(d.timeout);
      if (!ok) throw new Error(`${where}.timeout: a positive duration ("10s") or milliseconds`);
    }
    out[name] = {
      ...(d.url !== undefined ? { url: d.url } : {}),
      ...(d.description !== undefined ? { description: d.description } : {}),
      ...(d.auth !== undefined ? { auth: { ...d.auth } } : {}),
      ...(d.hosts?.length ? { hosts: [...d.hosts] } : {}),
      ...(d.methods?.length ? { methods: [...d.methods] } : {}),
      ...(d.idempotency !== undefined ? { idempotency: d.idempotency } : {}),
      ...(d.timeout !== undefined ? { timeout: d.timeout } : {}),
    };
  }
  return out;
}

const scheduleNamePattern = /^[a-z][a-z0-9_-]{0,31}$/;
const partitionPattern = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;

/** One schedule as the manifest carries it (domain.ScheduleDecl): the root by name. */
export interface ManifestSchedule extends Omit<ScheduleDecl, 'root'> {
  root?: string;
}

/**
 * Validate `bundle({ schedules })` as domain.ParseManifest does: names, a text or a payload (an object)
 * and not both, a kind only with a payload, a partition only on a partitioned app. A schedule naming no
 * root is left to the linter (`schedules/no-root`, with its line) and refused at publish; the type
 * requires it.
 * Returns the declarations as the manifest carries them (the root by name).
 */
function scheduleDecls(app: string, decl: Record<string, ScheduleDecl>, partitioned: boolean): Record<string, ManifestSchedule> {
  if (decl === null || typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`bundle ${app}: schedules is { <name>: { text | payload, kind?, root, partition? } }`);
  const out: Record<string, ManifestSchedule> = {};
  for (const [name, d] of Object.entries(decl)) {
    const where = `bundle ${app}: schedules.${name}`;
    if (!scheduleNamePattern.test(name)) throw new Error(`${where}: a schedule name is a lower-case letter, then up to 31 of a-z, 0-9, _ or -`);
    if (d === null || typeof d !== 'object' || Array.isArray(d)) throw new Error(`${where} is { text | payload, kind?, root, partition? }`);
    if ((d as { gateway?: unknown }).gateway !== undefined) throw new Error(`${where}.gateway is gone: a schedule names the root it posts to (root)`);
    const hasText = d.text !== undefined && d.text !== '';
    if (d.text !== undefined && typeof d.text !== 'string') throw new Error(`${where}.text must be a string`);
    if (hasText && d.payload !== undefined) throw new Error(`${where}: a schedule posts a text or a payload, not both`);
    if (!hasText && d.payload === undefined) throw new Error(`${where}: a schedule posts something: a text, or a payload (with a kind)`);
    if (d.payload !== undefined && (d.payload === null || typeof d.payload !== 'object' || Array.isArray(d.payload))) {
      throw new Error(`${where}: a schedule's payload is an object`);
    }
    if (d.kind !== undefined) {
      if (hasText) throw new Error(`${where}.kind: a text is a user message; a kind goes with a payload`);
      if (d.kind !== 'user_msg' && d.kind !== 'client_event') throw new Error(`${where}.kind is user_msg or client_event (got ${JSON.stringify(d.kind)})`);
    }
    if (d.root !== undefined && d.root !== null && typeof d.root !== 'string' && !isAgentDef(d.root)) {
      throw new Error(`${where}.root: a root of the bundle, its definition or its name`);
    }
    if (d.partition !== undefined) {
      if (!partitioned) throw new Error(`${where}.partition: the app declares no partition; its schedules post to the app`);
      if (typeof d.partition !== 'string' || !partitionPattern.test(d.partition)) throw new Error(`${where}.partition: a partition is ${partitionPattern.source}`);
    }
    if (d.description !== undefined && typeof d.description !== 'string') throw new Error(`${where}.description must be a string`);
    // a plain JS bundle may still omit the root: the manifest then carries none, which the linter
    // reports (schedules/no-root) and the publish refuses
    out[name] = {
      ...(d.description !== undefined ? { description: d.description } : {}),
      ...(hasText ? { text: d.text } : {}),
      ...(d.kind !== undefined ? { kind: d.kind } : {}),
      ...(d.payload !== undefined ? { payload: JSON.parse(JSON.stringify(d.payload)) as JsonObject } : {}),
      ...(d.root !== undefined && d.root !== null ? { root: agentName(d.root) } : {}),
      ...(d.partition !== undefined ? { partition: d.partition } : {}),
    };
  }
  return out;
}

/** Validate the declared model roles: names, a default that names another declared role, no cycle. */
function normalizeModelRoles(app: string, decl: Record<string, ModelRoleDecl>): Record<string, ModelRoleDecl> {
  const out: Record<string, ModelRoleDecl> = {};
  for (const [name, r] of Object.entries(decl)) {
    if (!modelRolePattern.test(name)) {
      throw new Error(`bundle ${app}: models: ${JSON.stringify(name)} is not a model role name (a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-')`);
    }
    if (r === null || typeof r !== 'object') throw new Error(`bundle ${app}: models.${name} is { description?, default? }`);
    if (r.description !== undefined && typeof r.description !== 'string') throw new Error(`bundle ${app}: models.${name}.description must be a string`);
    out[name] = { ...(r.description !== undefined ? { description: r.description } : {}), ...(r.default !== undefined ? { default: r.default } : {}) };
  }
  for (const [name, r] of Object.entries(out)) {
    if (r.default === undefined) continue;
    if (r.default === name || !(r.default in out)) {
      throw new Error(`bundle ${app}: model role ${name} falls back to ${JSON.stringify(r.default)}, which is not another declared role`);
    }
    const seen = new Set([name]);
    for (let cur: string | undefined = r.default; cur !== undefined; cur = out[cur]?.default) {
      if (seen.has(cur)) throw new Error(`bundle ${app}: model role ${name} falls back in a cycle through ${cur}`);
      seen.add(cur);
    }
  }
  return out;
}

/** Every definition reachable from the roots through module refs, by name. Two definitions with one name is an error. */
function discover(app: string, roots: AgentDef<any>[]): Map<string, AgentDef<any>> {
  const byName = new Map<string, AgentDef<any>>();
  const queue: AgentDef<any>[] = [...roots];
  while (queue.length) {
    const a = queue.shift()!;
    if (!isAgentDef(a)) throw new Error(`bundle ${app}: roots and references must be actor or agent definitions (got ${JSON.stringify(a)})`);
    const prior = byName.get(a.name);
    if (prior === a) continue;
    if (prior) throw new Error(`bundle ${app}: two different agents are named ${JSON.stringify(a.name)}`);
    byName.set(a.name, a);
    for (const m of a.modules) {
      for (const ref of m.refs ?? []) queue.push(ref as AgentDef<any>);
    }
    const spec = relayOf(a);
    if (spec) for (const ref of [...spec.readers, ...spec.writers]) queue.push(ref as AgentDef<any>);
  }
  return byName;
}

function isAgentDef(x: unknown): x is AgentDef<any> {
  return typeof x === 'object' && x !== null && typeof (x as AgentRef).name === 'string' && Array.isArray((x as AgentDef<any>).modules);
}
