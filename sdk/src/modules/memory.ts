// Memory: the node's `memory` resource module (docs/2026-10-04-design-resource.md §3). An app declares it once,
// `bundle({ uses: { memory: { groups, notes, scopes } } })`; every agent of the app then gets the
// module's `remember`, `recall` and `forget` tools and the index of the notes it may see in its window,
// and code reaches it with `ctx.memory` (sugar over `ctx.use('memory').call(...)`).

import type { AgentRef, Json, JsonObject } from '../types';
import type { ModuleHandle } from './resources';

/** Which sessions see a note: this one, every session of the partition, every session of the app. */
export type MemoryAcross = 'session' | 'partition' | 'app';

/**
 * Which agents of those sessions see a note: the writing `actor` alone, every agent of its
 * `definition`, its `subtree` (the spawn group: its parent and the parent's children), `all`, or a
 * group the declaration names. `actor` and `subtree` cross no session.
 */
export type MemoryAmong = 'actor' | 'definition' | 'subtree' | 'all' | (string & {});

/** A scope as a string: `<across>/<among>` (`'session/actor'`, `'partition/narrator'`, `'app/all'`). */
export type MemoryScope = `${MemoryAcross}/${string}`;

/** One declared note key: where it is written and who sees it (defaults session and all), and a line for the index. */
export interface MemoryNoteDecl {
  /** Default `'session'`. */
  across?: MemoryAcross;
  /** Default `'all'`. `'actor'` and `'subtree'` only with across `'session'`. */
  among?: MemoryAmong;
  /** One line, at most 200 characters: what the note is for, shown in the index. */
  description?: string;
}

/**
 * `uses.memory`: the app's memory declaration. `{}` is working memory alone: every agent gets
 * `remember`, `recall` and `forget` over its own notes (session/actor).
 */
export interface MemoryDecl {
  /**
   * Named sets of definitions: a note declared `among: '<group>'` is seen by every agent built from a
   * listed definition (instances included). Members are definitions or their names; every one must be
   * in the bundle.
   */
  groups?: Record<string, (AgentRef | string)[]>;
  /** Declared keys: a declared key is always written at its declared scope. */
  notes?: Record<string, MemoryNoteDecl>;
  /**
   * Scopes beyond session/actor an undeclared key may be remembered at (`['session/definition',
   * 'app/all']`). The supervisor's app notes need `'app/all'`.
   */
  scopes?: MemoryScope[];
}

/** `uses.memory` as the manifest carries it: groups as definition names. */
export interface ManifestMemoryDecl {
  groups?: Record<string, string[]>;
  notes?: Record<string, MemoryNoteDecl>;
  scopes?: string[];
}

/** One note as the memory module returns it. */
export type MemoryNote = {
  key: string;
  text: string;
  description?: string;
  /** `<across>/<among>`. */
  scope: string;
  across: MemoryAcross;
  among: MemoryAmong;
  /** The actor, definition or subtree root it belongs to, when its scope has one. */
  owner?: string;
  partition?: string;
  session?: string;
  /** Whether the key is declared in `uses.memory.notes`. */
  declared: boolean;
  /** Who wrote it last: an actor, an operator, a participant. */
  by?: string;
  version: number;
  updated_at: string;
};

/**
 * What `memory.write` returns: `written` is false when the note already had that text. A call id
 * that already wrote answers what its first call answered, and writes nothing again.
 */
export type MemoryWriteResult = {
  key: string;
  scope: string;
  version: number;
  written: boolean;
};

/** What `memory.delete` returns: `deleted` is false when there was nothing to delete. */
export type MemoryDeleteResult = {
  key: string;
  scope: string;
  deleted: boolean;
};

/**
 * `ctx.memory`: the app's memory module (docs/2026-10-04-design-resource.md §3), over
 * `ctx.use('memory').call(...)`. A declared key is written at its declared scope; any other key is
 * the actor's working memory (session/actor) unless `scope` names one the declaration's `scopes`
 * allows. Every write is idempotent on its call id (by default the tool call or turn it runs in,
 * numbered; `opts.id` names it). An app that does not declare `uses.memory` is refused by the node.
 */
export interface Memory {
  /** One note this actor may see; undefined when there is none. */
  read(key: string, opts?: { scope?: string }): Promise<MemoryNote | undefined>;
  /** The text of `read(key, opts)`; undefined when there is no note. */
  text(key: string, opts?: { scope?: string }): Promise<string | undefined>;
  /** Create or replace a note. */
  write(key: string, text: string, opts?: { description?: string; scope?: string; id?: string }): Promise<MemoryWriteResult>;
  /** The notes this actor may see (at one scope with `scope`). */
  list(opts?: { scope?: string }): Promise<MemoryNote[]>;
  /** Remove a note. */
  delete(key: string, opts?: { scope?: string; id?: string }): Promise<MemoryDeleteResult>;
}

export const memoryAcross: readonly MemoryAcross[] = Object.freeze(['session', 'partition', 'app']);

/** The fixed `among` values; anything else is a group name. */
const fixedAmong = ['actor', 'definition', 'subtree', 'all'];

/** A group's name: a lower-case letter, then up to 31 of a-z, 0-9 and _; none of actor, definition, subtree, all. */
export const groupNameRE = /^[a-z][a-z0-9_]{0,31}$/;

/** Whether a name may name a group. */
export function validGroupName(name: string): boolean {
  return groupNameRE.test(name) && !fixedAmong.includes(name);
}

/** A note key: 1–128 characters, no whitespace or '/'. */
export function validNoteKey(key: string): boolean {
  return typeof key === 'string' && key.length >= 1 && key.length <= 128 && !/[\s\x00-\x1f\x7f/]/.test(key);
}

const maxDescription = 200;

/** Check one across/among pair; returns an error message or undefined. */
function checkCell(across: unknown, among: unknown, groups: Record<string, string[]>): string | undefined {
  if (across !== undefined && !memoryAcross.includes(across as MemoryAcross)) {
    return `unknown across ${JSON.stringify(across)}; want ${memoryAcross.join(', ')}`;
  }
  if (among !== undefined) {
    if (typeof among !== 'string' || !(fixedAmong.includes(among) || groupNameRE.test(among))) {
      return `unknown among ${JSON.stringify(among)}; want actor, definition, subtree, all, or a group name`;
    }
    if (!fixedAmong.includes(among) && !(among in groups)) return `among group ${JSON.stringify(among)}, which uses.memory.groups does not declare`;
    if ((among === 'actor' || among === 'subtree') && across !== undefined && across !== 'session') {
      return `among ${among} names agents of one session; it cannot cross a ${String(across)}`;
    }
  }
  return undefined;
}

/**
 * Validate `uses.memory` and return its manifest form, groups as definition names. `agents`, when
 * given, is the bundle's definitions: a group member the bundle does not have throws. Throws with a
 * message naming the field.
 */
export function normalizeMemory(app: string, decl: unknown, agents?: ReadonlyMap<string, AgentRef>): ManifestMemoryDecl {
  const where = `bundle ${app}: uses.memory`;
  if (decl === null || decl === undefined) return {};
  if (typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`${where} is { groups?, notes?, scopes? } ({} for working memory alone)`);
  for (const k of Object.keys(decl)) {
    if (k !== 'groups' && k !== 'notes' && k !== 'scopes') throw new Error(`${where}: unknown field ${JSON.stringify(k)} (want groups, notes, scopes)`);
  }
  const d = decl as { groups?: unknown; notes?: unknown; scopes?: unknown };
  const out: ManifestMemoryDecl = {};

  const groups: Record<string, string[]> = {};
  if (d.groups !== undefined) {
    if (!d.groups || typeof d.groups !== 'object' || Array.isArray(d.groups)) throw new Error(`${where}.groups is { name: [agents] }`);
    for (const [name, members] of Object.entries(d.groups as Record<string, unknown>)) {
      if (!validGroupName(name)) {
        throw new Error(`${where}.groups: ${JSON.stringify(name)} is not a group name (a lower-case letter, then up to 31 of a-z, 0-9 or '_'; not actor, definition, subtree or all)`);
      }
      if (!Array.isArray(members) || members.length === 0) throw new Error(`${where}.groups.${name} lists at least one agent`);
      groups[name] = members.map((m: unknown) => {
        const n = typeof m === 'string' ? m : m && typeof m === 'object' && typeof (m as AgentRef).name === 'string' ? (m as AgentRef).name : undefined;
        if (n === undefined || n === '') throw new Error(`${where}.groups.${name}: members are agent definitions or their names`);
        if (agents && !agents.has(n)) throw new Error(`${where}.groups.${name}: ${JSON.stringify(n)} is not an agent of the bundle`);
        if (agents && typeof m !== 'string' && agents.get(n) !== m) throw new Error(`${where}.groups.${name}: the agent named ${JSON.stringify(n)} is not the one in the bundle`);
        return n;
      });
    }
    out.groups = groups;
  }

  if (d.notes !== undefined) {
    if (!d.notes || typeof d.notes !== 'object' || Array.isArray(d.notes)) throw new Error(`${where}.notes is { key: { across?, among?, description? } }`);
    const notes: Record<string, MemoryNoteDecl> = {};
    for (const [key, v] of Object.entries(d.notes as Record<string, unknown>)) {
      if (!validNoteKey(key)) throw new Error(`${where}.notes: ${JSON.stringify(key)} is not a note key (1 to 128 characters, no whitespace or '/')`);
      if (!v || typeof v !== 'object' || Array.isArray(v)) throw new Error(`${where}.notes.${key} is { across?, among?, description? }`);
      const o = v as Record<string, unknown>;
      for (const k of Object.keys(o)) {
        if (k !== 'across' && k !== 'among' && k !== 'description') throw new Error(`${where}.notes.${key}: unknown field ${JSON.stringify(k)} (want across, among, description)`);
      }
      const bad = checkCell(o['across'], o['among'], groups);
      if (bad) throw new Error(`${where}.notes.${key}: ${bad}`);
      const desc = o['description'];
      if (desc !== undefined && (typeof desc !== 'string' || /[\r\n]/.test(desc) || desc.length > maxDescription)) {
        throw new Error(`${where}.notes.${key}: description is one line of at most ${maxDescription} characters`);
      }
      const spec: MemoryNoteDecl = {};
      if (o['across'] !== undefined) spec.across = o['across'] as MemoryAcross;
      if (o['among'] !== undefined) spec.among = o['among'] as string;
      if (desc !== undefined) spec.description = desc as string;
      notes[key] = spec;
    }
    out.notes = notes;
  }

  if (d.scopes !== undefined) {
    if (!Array.isArray(d.scopes)) throw new Error(`${where}.scopes is a list of "<across>/<among>"`);
    const scopes: string[] = [];
    for (const s of d.scopes as unknown[]) {
      if (typeof s !== 'string' || s.split('/').length !== 2) throw new Error(`${where}.scopes: ${JSON.stringify(s)} is not "<across>/<among>"`);
      const [across, among] = s.split('/');
      const bad = checkCell(across, among, groups);
      if (bad) throw new Error(`${where}.scopes: ${JSON.stringify(s)}: ${bad}`);
      if (!scopes.includes(s)) scopes.push(s);
    }
    out.scopes = scopes;
  }
  return out;
}

/** `ctx.memory` over a ctx's `use`. */
export function memoryOf(use: (module: string) => ModuleHandle): Memory {
  const call = <T extends Json>(method: string, args: JsonObject, id?: string): Promise<T> =>
    use('memory').call<T>(method, args, id === undefined ? undefined : { id });
  const checkKey = (what: string, key: unknown) => {
    if (typeof key !== 'string' || key === '') throw new Error(`memory.${what}(key): key is a non-empty string`);
  };
  const withScope = (args: JsonObject, opts?: { scope?: string }): JsonObject => {
    if (opts?.scope !== undefined) {
      if (typeof opts.scope !== 'string' || opts.scope === '') throw new Error('memory: scope is "<across>/<among>"');
      args['scope'] = opts.scope;
    }
    return args;
  };
  const read = async (key: string, opts?: { scope?: string }): Promise<MemoryNote | undefined> => {
    checkKey('read', key);
    const r = (await call('read', withScope({ key }, opts))) as unknown as { found: boolean } & MemoryNote;
    if (!r || !r.found) return undefined;
    const { found: _found, ...note } = r;
    return note as MemoryNote;
  };
  return Object.freeze({
    read,
    async text(key: string, opts?: { scope?: string }) {
      return (await read(key, opts))?.text;
    },
    async write(key: string, text: string, opts?: { description?: string; scope?: string; id?: string }) {
      checkKey('write', key);
      if (typeof text !== 'string') throw new Error(`memory.write(${JSON.stringify(key)}): text must be a string`);
      const args: JsonObject = { key, text };
      if (opts?.description !== undefined) {
        if (typeof opts.description !== 'string') throw new Error(`memory.write(${JSON.stringify(key)}): description must be a string`);
        args['description'] = opts.description;
      }
      return (await call('write', withScope(args, opts), opts?.id)) as unknown as MemoryWriteResult;
    },
    async list(opts?: { scope?: string }) {
      const r = (await call('list', withScope({}, opts))) as unknown as { notes?: MemoryNote[] };
      return r?.notes ?? [];
    },
    async delete(key: string, opts?: { scope?: string; id?: string }) {
      checkKey('delete', key);
      return (await call('delete', withScope({ key }, opts), opts?.id)) as unknown as MemoryDeleteResult;
    },
  });
}
