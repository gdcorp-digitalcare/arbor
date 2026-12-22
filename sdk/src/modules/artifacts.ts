// Named artifacts: the node's `artifacts` resource module (docs/2026-10-04-design-resource.md §4). An app declares
// the kinds once, `bundle({ uses: { artifacts: { kinds: { sheet: {...}, handout: {...} } } } })`, and
// grants what participants may do with them on its roles (`may: ['artifacts.read:sheet', 'artifacts.create:sheet', 'artifacts.write']`);
// `.artifacts(['sheet', 'handout'], { write: ['sheet'] })` lists the ones an agent reads (and pins and
// searches) and writes. The model gets artifact_list, the writes, artifact_pin/unpin, read and search;
// code gets `ctx.artifacts`, sugar over `ctx.use('artifacts').call(...)`.

import type { Ctx, Json, JsonObject, Module } from '../types';
import type { ModuleHandle } from './resources';

/** Which sessions see an instance: this one, every session of the partition, every session of the app. */
export type ArtifactAcross = 'session' | 'partition' | 'app';

/**
 * Which agents of those sessions see it: `self` (the writing agent), `subtree` (its spawn group), `all`,
 * or the definitions listed (an agent definition, or its name) — what a bundle group was.
 */
export type ArtifactAgents = 'self' | 'subtree' | 'all' | Array<string | { readonly name: string }>;

/**
 * One kind's declaration. A kind with a `schema` is structured: it holds one JSON value its schema
 * admits and is updated by JSON merge patch; otherwise it holds text (`mime`, default
 * `text/markdown`) replaced whole. `across` × `agents` says which sessions and which of their agents
 * see it (default session × all). Participants read, create and write it as their roles are granted
 * (`artifacts.read`, `artifacts.write`, `artifacts.create`, each optionally `:<kind>`): read reads every
 * instance; write creates, writes and deletes every instance; create creates one, which its creator owns,
 * and writes the ones the participant owns. Every kind's instances may have an owner (its creator, or the
 * participant an agent's write names), who reads its own whatever its role is granted. `search` makes
 * the kind searchable (`'hybrid'` runs lexical until embeddings land).
 */
export interface ArtifactKindDecl {
  description?: string;
  /** A JSON Schema of the supported subset: type, properties, required, additionalProperties, items, enum, const, minimum, maximum, minLength, maxLength, pattern, minItems, maxItems. */
  schema?: JsonObject;
  mime?: string;
  across?: ArtifactAcross;
  agents?: ArtifactAgents;
  search?: 'none' | 'lexical' | 'hybrid';
}

/** `uses.artifacts.kinds`: kind → declaration. */
export type ArtifactKinds = Record<string, ArtifactKindDecl>;

/** `uses.artifacts`: the kinds (none: search and read over the shipped reference files only). */
export interface ArtifactsDecl {
  kinds?: ArtifactKinds;
}

/** One version as hooks see it. */
export type ArtifactInfo = {
  /** `kind/name@version`. */
  ref: string;
  kind: string;
  name: string;
  version: number;
  bytes: number;
  mime: string;
  /** Who wrote this version: an agent id, a participant id, or `operator:<subject>`. */
  by: string;
  updatedAt: string;
};

/**
 * What a write answers: the version, and what the write did. `unchanged`: the write changed nothing,
 * nothing was stored or recorded, and the version is the current one. `replayed`: this call's id
 * wrote already (a retried step), and the version is what it wrote. `changed`: the fields of a
 * structured kind it changed, by path (nested objects to depth 3; arrays whole), at most ten;
 * `moreChanged` counts the rest.
 */
export type ArtifactWriteInfo = ArtifactInfo & {
  unchanged?: boolean;
  replayed?: boolean;
  changed?: Record<string, { from: Json; to: Json }>;
  moreChanged?: number;
};

/** `.artifacts()` options. */
export interface ArtifactsOptions {
  /** The listed kinds this agent may write (artifact_write, artifact_patch, artifact_delete, ctx.artifacts.put/patch). */
  write?: string[];
  /** How many artifacts it keeps pinned in its context at once (default 2). */
  maxPins?: number;
}

/** What `.artifacts()` adds to the ctx: `ctx.artifacts`, over `ctx.use('artifacts')`. */
export interface ArtifactsExt {
  artifacts: {
    /** The content (a JSON value for a structured kind, else text) of `kind/name` at its latest version, or `version`; undefined when there is none or it was deleted. */
    get(kind: string, name: string, opts?: { version?: number }): Promise<{ content: Json; info: ArtifactInfo } | undefined>;
    /** The instances this actor sees (of `kind`, every listed kind by default), newest first. */
    list(opts?: { kind?: string; prefix?: string }): Promise<ArtifactInfo[]>;
    /** Every version of `kind/name`, oldest first (a deletion included). */
    versions(kind: string, name: string): Promise<ArtifactInfo[]>;
    /**
     * Write `kind/name` whole as its next version. `ifVersion` refuses the write when someone wrote
     * since (0: the name must be new); `owner` names the owning participant (`p2`) of a new instance,
     * of any kind (ignored on one that exists: an owner is never moved). Idempotent on the call's id (a retried step writes once); recorded as an
     * `artifact_written` entry on this actor's outbox with this step.
     */
    put(kind: string, name: string, content: Json, opts?: { ifVersion?: number; owner?: string; id?: string }): Promise<ArtifactWriteInfo>;
    /** Apply a JSON merge patch to a structured artifact (null removes a field; arrays are replaced whole). */
    patch(kind: string, name: string, patch: JsonObject, opts?: { ifVersion?: number; id?: string }): Promise<ArtifactWriteInfo>;
    /** Delete `kind/name` (its history is kept). */
    delete(kind: string, name: string, opts?: { ifVersion?: number; id?: string }): Promise<ArtifactWriteInfo>;
    /** Search the searchable kinds this actor lists (and, with `.docs({ search: true })`, the reference files). */
    search(query: string, opts?: { kinds?: string[]; limit?: number }): Promise<ArtifactHit[]>;
  };
}

/** One search result: a section of a source (`docs` or a kind). */
export type ArtifactHit = { source: string; ref: string; section?: string; snippet: string; score: number };

/** A kind's name: a lower-case letter then up to 31 of a-z, 0-9, _ and -; never `docs`. */
export const artifactKindRE = /^[a-z][a-z0-9_-]{0,31}$/;

const kindKeys = new Set(['description', 'schema', 'mime', 'across', 'agents', 'search']);
const definitionRE = /^[A-Za-z0-9_-]{1,64}$/;

/**
 * Validate `uses.artifacts` and return its manifest form (`agents` lists as definition names); throws
 * naming the kind. `agents` (the bundle's definitions by name) checks a listed definition exists.
 */
export function normalizeArtifacts(app: string, decl: ArtifactsDecl | null, agents?: ReadonlyMap<string, unknown>): JsonObject {
  const where = `bundle ${app}: uses.artifacts`;
  if (decl === null) return {};
  if (typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`${where} is { kinds?: { <kind>: { ... } } }`);
  for (const key of Object.keys(decl)) if (key !== 'kinds') throw new Error(`${where}: unknown option ${JSON.stringify(key)} (the declaration takes kinds)`);
  const kinds = decl.kinds;
  if (kinds === undefined) return {};
  if (!kinds || typeof kinds !== 'object' || Array.isArray(kinds)) throw new Error(`${where}.kinds is { <kind>: { ... } }`);
  const out: Record<string, JsonObject> = {};
  for (const [kind, k] of Object.entries(kinds)) {
    const at = `${where}.kinds.${kind}`;
    if (!artifactKindRE.test(kind) || kind === 'docs') throw new Error(`${at}: a kind is a lower-case letter then up to 31 of a-z, 0-9, _ and -, and not docs`);
    if (!k || typeof k !== 'object' || Array.isArray(k)) throw new Error(`${at}: a kind is declared with an object ({} for a text kind)`);
    for (const key of Object.keys(k)) {
      if (key === 'participants') throw new Error(`${at}: participants is gone: grant artifacts.read / artifacts.write / artifacts.create (optionally :${kind}) to roles with may`);
      if (key === 'owner') throw new Error(`${at}: owner is gone: on every kind, whoever creates an instance owns it; grant artifacts.create (optionally :${kind}) to the roles that make their own`);
      if (!kindKeys.has(key)) throw new Error(`${at}: unknown option ${JSON.stringify(key)}`);
    }
    const w: JsonObject = {};
    if (k.description !== undefined) w['description'] = String(k.description);
    if (k.schema !== undefined) {
      if (!k.schema || typeof k.schema !== 'object' || Array.isArray(k.schema)) throw new Error(`${at}: schema is a JSON Schema object`);
      w['schema'] = k.schema;
    }
    if (k.mime !== undefined) w['mime'] = String(k.mime);
    if (k.across !== undefined) {
      if (!['session', 'partition', 'app'].includes(k.across)) throw new Error(`${at}: across is session, partition or app`);
      w['across'] = k.across;
    }
    if (k.agents !== undefined) {
      const a = k.agents;
      if (Array.isArray(a)) {
        const names = a.map((d) => (typeof d === 'string' ? d : d && typeof d === 'object' && typeof d.name === 'string' ? d.name : ''));
        for (const n of names) {
          if (!definitionRE.test(n)) throw new Error(`${at}: agents lists definitions (an agent, or its name)`);
          if (agents && !agents.has(n)) throw new Error(`${at}: agents lists ${JSON.stringify(n)}, which is not a definition of this bundle`);
        }
        w['agents'] = names;
      } else {
        if (a !== 'self' && a !== 'subtree' && a !== 'all') throw new Error(`${at}: agents is self, subtree, all or a list of definitions (a bundle group is now that list)`);
        if ((a === 'self' || a === 'subtree') && k.across !== undefined && k.across !== 'session') throw new Error(`${at}: agents ${a} names agents of one session; it cannot cross a ${k.across}`);
        w['agents'] = a;
      }
    }
    if (k.search !== undefined) {
      if (!['none', 'lexical', 'hybrid'].includes(k.search)) throw new Error(`${at}: search is none, lexical or hybrid`);
      w['search'] = k.search;
    }
    out[kind] = w;
  }
  return { kinds: out };
}

export function artifactsModule(kinds: string[], opts?: ArtifactsOptions): Module<ArtifactsExt> {
  if (!Array.isArray(kinds) || kinds.length === 0) throw new Error('artifacts(): list at least one kind');
  const seen = new Set<string>();
  for (const k of kinds) {
    if (typeof k !== 'string' || !artifactKindRE.test(k) || k === 'docs') throw new Error(`artifacts(): ${JSON.stringify(k)} is not an artifact kind`);
    if (seen.has(k)) throw new Error(`artifacts(): kind ${JSON.stringify(k)} is listed twice`);
    seen.add(k);
  }
  const config: JsonObject = { kinds: [...kinds] };
  if (opts !== undefined) {
    if (!opts || typeof opts !== 'object') throw new Error('artifacts(): options are { write?, maxPins? }');
    for (const key of Object.keys(opts)) if (key !== 'write' && key !== 'maxPins') throw new Error(`artifacts(): unknown option ${JSON.stringify(key)}`);
    if (opts.write !== undefined) {
      if (!Array.isArray(opts.write)) throw new Error('artifacts(): write is a list of kinds');
      for (const k of opts.write) if (!seen.has(k)) throw new Error(`artifacts(): writes ${JSON.stringify(k)}, which it does not list`);
      config['write'] = [...opts.write];
    }
    if (opts.maxPins !== undefined) {
      if (!Number.isInteger(opts.maxPins) || opts.maxPins <= 0) throw new Error('artifacts(): maxPins is a positive integer');
      config['max_pins'] = opts.maxPins;
    }
  }
  return {
    name: 'artifacts',
    host: 'artifacts',
    config,
    extend: (ctx: Ctx): ArtifactsExt => {
      const call = async <T>(method: string, args: Json, id?: string): Promise<T> => {
        const use = (ctx as unknown as { use?: (m: string) => ModuleHandle }).use;
        if (!use) throw new Error('artifacts: no host behind this ctx');
        return (await use('artifacts').call(method, args, id === undefined ? undefined : { id })) as unknown as T;
      };
      const writeOpts = (o?: { ifVersion?: number; owner?: string }): JsonObject => ({
        ...(o?.ifVersion !== undefined ? { ifVersion: o.ifVersion } : {}),
        ...(o?.owner ? { owner: o.owner } : {}),
      });
      return {
        artifacts: {
          async get(kind, name, o) {
            const r = await call<{ found: boolean; content?: Json; info?: ArtifactInfo }>('get', { kind, name, ...(o?.version ? { version: o.version } : {}) });
            return r.found && r.info ? { content: r.content ?? null, info: r.info } : undefined;
          },
          async list(o) {
            const r = await call<{ artifacts?: ArtifactInfo[] }>('list', { kind: o?.kind ?? '', prefix: o?.prefix ?? '' });
            return r.artifacts ?? [];
          },
          async versions(kind, name) {
            const r = await call<{ versions?: ArtifactInfo[] }>('versions', { kind, name });
            return r.versions ?? [];
          },
          async put(kind, name, content, o) {
            return call<ArtifactWriteInfo>('write', { kind, name, content, ...writeOpts(o) }, o?.id);
          },
          async patch(kind, name, patch, o) {
            return call<ArtifactWriteInfo>('patch', { kind, name, patch, ...writeOpts(o) }, o?.id);
          },
          async delete(kind, name, o) {
            return call<ArtifactWriteInfo>('delete', { kind, name, ...writeOpts(o) }, o?.id);
          },
          async search(query, o) {
            const r = await call<{ results?: ArtifactHit[] }>('search', { query, ...(o?.kinds ? { kinds: o.kinds } : {}), ...(o?.limit ? { limit: o.limit } : {}) });
            return r.results ?? [];
          },
        },
      };
    },
  };
}
