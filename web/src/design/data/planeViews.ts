// What the Settings pages read of the connections module and the secret plane
// (docs/console-handoff.md "Connections, N2", "Connections, N3", "The
// configuration model's C3"; docs/2026-11-10-design-connections.md §3, §4): the
// environment's recipes, a holder's connections of an app, the secrets'
// records at a scope. None of these is a composed view: each page section
// reads the module's own route, the mock or the node answering the same
// shapes (mock/plane.ts, api/plane.ts). A value is never here: the wire has
// none (a recipe's client secret is a reference, a secret is its record, a
// connection its status).
import { CONNECTIONS_CALLBACK_PATH } from '@arbor/client';
import type { Iso } from './views';

/** A provider recipe: how a provider authorizes (oauth2: its endpoints and the client registered there; mcp: its server and the node's registration). */
export interface Recipe {
  name: string;
  kind: 'oauth2' | 'mcp' | (string & {});
  authorizeUrl?: string;
  tokenUrl?: string;
  revokeUrl?: string;
  clientId?: string;
  /** A reference (`secret:<name>`, `${NAME}`), shown as written; never a value. */
  clientSecret?: string;
  /** What the provider offers, as the admin lists it; empty: any. */
  scopes: string[];
  /** Whether the flow sends a PKCE challenge; none: yes (the node's default). */
  pkce?: boolean;
  tokenAuth?: string;
  authorizeParams?: Record<string, string>;
  /** An mcp recipe's server. */
  url?: string;
  /** What the node's registration found (an mcp recipe's): written by the module, never by a put. */
  client?: { clientId: string; issuer?: string; registeredAt?: Iso };
  /** A template the node shipped and loaded; an admin's put clears it. */
  shipped: boolean;
  note?: string;
  updatedAt?: Iso;
  updatedBy?: string;
  /** It can run a flow: a shipped template is incomplete until the admin puts the client registered at the provider. */
  complete: boolean;
}

/** The environment's recipes, by name, and where a provider sends the browser back. */
export interface RecipesView {
  recipes: Recipe[];
  /**
   * The callback a provider is registered with: its path on every node, and
   * the whole URL (the recipes listing's `callback_url`: the node's public
   * origin and the path) when the node has a public URL; without one (the
   * authorize answers 503 unavailable.public_url) the page says what goes
   * before the path.
   */
  callback: { path: string; url?: string };
}

/** What a put of a recipe takes: the record without the read-only parts (client, shipped, updated, complete). */
export type RecipePut = Omit<Recipe, 'client' | 'shipped' | 'updatedAt' | 'updatedBy' | 'complete' | 'name'>;

/** One declared connection as its holder holds it: never a token. */
export interface Connection {
  name: string;
  provider: string;
  holder: string;
  connected: boolean;
  scopes: string[];
  obtainedAt?: Iso;
  expiresAt?: Iso;
  expired: boolean;
}

/** The signed-in person's connections of an app (or the app's own). */
export interface ConnectionsView {
  app: string;
  /** `participant` (the caller's own), `app`, `partition`. */
  holder: string;
  connections: Connection[];
}

/** A secret's record at its scope: never its value. */
export interface SecretRecord {
  /** `env`, `app/<app>`, `app/<app>/partition/<key>`, `app/<app>/participant/<subject>`. */
  scope: string;
  name: string;
  version: number;
  createdAt: Iso;
  createdBy?: string;
  rotatedAt?: Iso;
  rotatedBy?: string;
  /** After a rotate, the version still readable until `previousUntil` (the node's grace window). */
  previousVersion?: number;
  previousUntil?: Iso;
}

/** The records at a scope (and, `under`, every scope below it). */
export interface SecretsView {
  scope: string;
  under: boolean;
  secrets: SecretRecord[];
}

/** The callback's path on every node (the connections module's public route, which only a provider calls: named by @arbor/client). */
export const CALLBACK_PATH = CONNECTIONS_CALLBACK_PATH;

/** A secret's name: the plane's pattern. */
export const SECRET_NAME = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;

/** Whether a client secret is a reference the node resolves, never a literal: `secret:<name>` or `${NAME}`. */
export const isSecretReference = (v: string): boolean => /^secret:[A-Za-z0-9_][A-Za-z0-9_./-]*$/.test(v) || /^\$\{[A-Za-z_][A-Za-z0-9_]*\}$/.test(v);

/** A connection's state in words: connected, expired, not connected. */
export function connectionState(c: Pick<Connection, 'connected' | 'expired'>): 'connected' | 'expired' | 'not connected' {
  if (c.expired) return 'expired';
  return c.connected ? 'connected' : 'not connected';
}

/** A recipe's state in words: ready, a template to complete, incomplete. */
export function recipeState(r: Pick<Recipe, 'complete' | 'shipped'>): 'ready' | 'shipped template' | 'incomplete' {
  if (r.complete) return 'ready';
  return r.shipped ? 'shipped template' : 'incomplete';
}

/** A recipe Register applies to: an mcp recipe the node has not registered with yet. */
export const mayRegister = (r: Pick<Recipe, 'kind' | 'client'>): boolean => r.kind === 'mcp' && !r.client;

/** The scopes a secret listing reads: the environment's alone, or an app's and every scope under it. */
export const ENV_SCOPE = 'env';
export const appScope = (app: string) => `app/${app}`;
