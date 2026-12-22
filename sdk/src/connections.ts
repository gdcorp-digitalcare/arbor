// Connections (docs/2026-11-10-design-connections.md §2): the per-person authorizations an app needs to reach a
// downstream service as someone, declared by the app's own names under `bundle({ uses: { connections } })`.
// Each names a recipe (`provider`, how the provider authorizes: the environment's record), the
// `scopes` to ask for, and who holds the authorization (`as`). The tokens are the node's, kept in its
// secret plane and added at the egress; code never sees one.

import type { Json } from './types';

/**
 * Who holds a connection's authorization: `participant` (the person the actor acts for, its
 * principal; the default), `app` (one authorization for the whole app, by an admin), `partition`
 * (one per tenant, by a member of the declared `role`).
 */
export type ConnectionHolder = 'participant' | 'app' | 'partition';

/** The recipes Arbor ships; a deployment's own recipe is named as a string. */
export type ShippedRecipe = 'atlassian' | 'atlassian-mcp' | 'github' | 'google' | 'microsoft';

/** One declared connection (domain.ConnectionDecl). */
export interface ConnectionDecl {
  /** The recipe it authorizes through: a shipped one, or the environment's own by name. */
  provider: ShippedRecipe | (string & {});
  /** What to ask the provider for. */
  scopes?: string[];
  /** Who holds it, or several in order (the first with a live token is used): `participant` by default. */
  as?: ConnectionHolder | ConnectionHolder[];
  /** A partition's connection: the role whose members authorize it for their tenant. */
  role?: string;
}

/** `uses.connections`: the app's names, each a declared connection. */
export type ConnectionsDecl = Record<string, ConnectionDecl>;

/** A declared connection in wire form (domain.ConnectionDecl): `as` always a list when given. */
export interface ManifestConnection {
  provider: string;
  scopes?: string[];
  as?: ConnectionHolder[];
  role?: string;
}

/** A connection's name (domain.ConnectionNamePattern). */
export const connectionNamePattern = /^[a-z][a-z0-9_-]{0,31}$/;
const recipeNamePattern = /^[a-z][a-z0-9_-]{0,31}$/;
const holders: readonly ConnectionHolder[] = ['participant', 'app', 'partition'];

/**
 * `uses.connections` checked and put in wire form; `session` is the bundle's session declaration as
 * wired (its roles, its partition), what a partition's connection is checked against.
 */
export function normalizeConnections(app: string, decl: Json | undefined, session: { roles?: Record<string, unknown>; partition?: unknown } | undefined): Record<string, ManifestConnection> {
  const where = `bundle ${app}: uses.connections`;
  if (decl === null || decl === undefined) return {};
  if (typeof decl !== 'object' || Array.isArray(decl)) throw new Error(`${where} is { <name>: { provider, scopes?, as?, role? } }`);
  const out: Record<string, ManifestConnection> = {};
  for (const name of Object.keys(decl).sort()) {
    const at = `${where}.${name}`;
    if (!connectionNamePattern.test(name)) throw new Error(`${at}: a connection's name is a lower-case letter, then up to 31 of a-z, 0-9, _ or -`);
    const d = decl[name] as unknown as ConnectionDecl;
    if (d === null || typeof d !== 'object' || Array.isArray(d)) throw new Error(`${at} is { provider, scopes?, as?, role? }`);
    for (const k of Object.keys(d)) {
      if (k !== 'provider' && k !== 'scopes' && k !== 'as' && k !== 'role') throw new Error(`${at}: unknown field "${k}" (a connection is { provider, scopes, as, role })`);
    }
    if (typeof d.provider !== 'string' || !recipeNamePattern.test(d.provider)) {
      throw new Error(`${at}.provider names a recipe (atlassian, github, google, microsoft, or the environment's own): a lower-case letter, then up to 31 of a-z, 0-9, _ or -`);
    }
    const wire: ManifestConnection = { provider: d.provider };
    if (d.scopes !== undefined) {
      if (!Array.isArray(d.scopes)) throw new Error(`${at}.scopes is a list of scopes`);
      const seen = new Set<string>();
      for (const s of d.scopes) {
        if (typeof s !== 'string' || !/^[\x21\x23-\x5b\x5d-\x7e]+$/.test(s)) throw new Error(`${at}.scopes: ${JSON.stringify(s)} is not a scope (printable, no space or quote)`);
        if (seen.has(s)) throw new Error(`${at}.scopes: ${JSON.stringify(s)} is asked for twice`);
        seen.add(s);
      }
      if (d.scopes.length) wire.scopes = [...d.scopes];
    }
    if (d.as !== undefined) {
      const as = typeof d.as === 'string' ? [d.as] : d.as;
      if (!Array.isArray(as) || as.length === 0) throw new Error(`${at}.as is participant, app or partition, or a list of them`);
      const seen = new Set<string>();
      for (const h of as) {
        if (!holders.includes(h)) throw new Error(`${at}.as: ${JSON.stringify(h)} is not a holder (participant, app or partition)`);
        if (seen.has(h)) throw new Error(`${at}.as: ${h} is listed twice`);
        seen.add(h);
      }
      wire.as = [...as];
    }
    const partition = wire.as?.includes('partition') ?? false;
    if (partition) {
      if (typeof d.role !== 'string' || d.role === '') throw new Error(`${at}: a partition's connection names the role whose members authorize it (role)`);
      if (session?.partition === undefined) throw new Error(`${at}: a partition's connection needs a partitioned app (session.partition)`);
      const roles = session?.roles ?? { user: {} };
      if (!(d.role in roles)) throw new Error(`${at}.role: ${JSON.stringify(d.role)} is not one of the bundle's roles (${Object.keys(roles).join(', ')})`);
      wire.role = d.role;
    } else if (d.role !== undefined) {
      throw new Error(`${at}.role is for a partition's connection (as: 'partition')`);
    }
    out[name] = wire;
  }
  return out;
}

// ---- using a connection from code (docs/2026-11-10-design-connections.md §6) ------------------------------

/**
 * Where an app names its connections for the typing of `ctx.needConnection` and
 * `ctx.connections.status`: augment it with the declaration (or the names), and only declared names
 * type-check.
 *
 *   const connections = { jira: { provider: 'atlassian' } } as const satisfies ConnectionsDecl;
 *   declare module '@arbor/sdk' { interface Register { connections: typeof connections } }
 *
 * Unaugmented, any name type-checks and the host refuses an undeclared one.
 */
// eslint-disable-next-line @typescript-eslint/no-empty-interface
export interface Register {}

/** A connection's name as the app registers its connections (Register), or any string. */
export type DeclaredConnection = Register extends { connections: infer C } ? (C extends string ? C : Extract<keyof C, string>) : string;

/** How a connection stands for this actor (domain.ConnectionStatus): never a token. */
export interface ConnectionStatus {
  name: string;
  /** The holder the declaration's order picks: the first with a live token, else the first that may serve this actor. */
  holder: ConnectionHolder;
  connected: boolean;
  /** The holder authorized it once, and the provider refused its refresh: it holds again. */
  expired?: boolean;
  scopes?: string[];
  expires_at?: string;
}

/** `ctx.connections`: reading how a declared connection stands. */
export interface ConnectionsApi {
  /** How connection `name` stands for this actor's holder (the declaration's order); never a token. */
  status(name: DeclaredConnection): Promise<ConnectionStatus>;
}

/**
 * The failure `ctx.needConnection` (and an `arbor:http` call naming a connection) throws in a receive
 * or a hook when the holder has not connected it: `code` is `unavailable.connection_needed`, `url`
 * where the holder authorizes it (the flow's start, valid ten minutes). A tool handler's call holds
 * instead, and runs again once connected.
 */
export type ConnectionNeeded = Error & { code: 'unavailable.connection_needed'; reason: string; retryable: false; connection: string; url: string };

/** Whether e is a ConnectionNeeded. */
export function isConnectionNeeded(e: unknown): e is ConnectionNeeded {
  return typeof e === 'object' && e !== null && (e as { code?: unknown }).code === 'unavailable.connection_needed';
}

type HostCall = (op: 'connection.need' | 'connection.status', args: Json) => Promise<Json>;

/** `ctx.needConnection` and `ctx.connections` over the host's calls (both runtimes). */
export function connectionsOf(call: HostCall): { needConnection(name: DeclaredConnection): Promise<ConnectionStatus>; connections: ConnectionsApi } {
  const named = (name: unknown, what: string): string => {
    if (typeof name !== 'string' || !connectionNamePattern.test(name)) throw new Error(`${what}(name): name a connection the bundle declares (uses.connections)`);
    return name;
  };
  return {
    async needConnection(name) {
      return (await call('connection.need', { name: named(name, 'needConnection') })) as unknown as ConnectionStatus;
    },
    connections: Object.freeze({
      async status(name: DeclaredConnection) {
        return (await call('connection.status', { name: named(name, 'connections.status') })) as unknown as ConnectionStatus;
      },
    }),
  };
}
