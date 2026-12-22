// The mock source for the connections module and the secret plane on the
// Settings pages (data/planeViews.ts), at the session fixture's moment.
//
// The recipes: the node's shipped templates as a fresh node loads them (the
// three oauth2 ones incomplete, the mcp one with no registration yet), and one
// the admin completed (github, its client secret a reference). The app's
// connections, for the signed-in person: atlassian connected, github expired,
// google never connected. The secrets: one at the environment (rotated, its
// previous version still readable), two at the app and one under a
// participant of it.
//
// The writes change this state and log the route they stand in for, so the
// sections answer a put, a rotate, a delete, a connect and a revoke on the
// mock as they will on the node. resetPlaneMock puts it back (tests).
import { SESSION } from '../../story/pages/session-fixture';
import {
  CALLBACK_PATH, appScope, type Connection, type ConnectionsView, type Recipe, type RecipePut, type RecipesView, type SecretRecord, type SecretsView,
} from '../planeViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const at = (agoMs: number) => new Date(SESSION.now.getTime() - agoMs).toISOString();

/** The mock node's public URL (the node's views carry none; the mock shows what the line reads when one is known). */
export const MOCK_PUBLIC_URL = 'https://arbor.example';

function baseRecipes(): Recipe[] {
  return [
    {
      name: 'atlassian', kind: 'oauth2', authorizeUrl: 'https://auth.atlassian.com/authorize', tokenUrl: 'https://auth.atlassian.com/oauth/token',
      scopes: ['read:jira-work', 'write:jira-work', 'read:me', 'offline_access'], tokenAuth: 'post', authorizeParams: { audience: 'api.atlassian.com', prompt: 'consent' },
      shipped: true, note: 'Atlassian Cloud (Jira, Confluence) REST APIs: register an OAuth 2.0 (3LO) app at developer.atlassian.com', complete: false,
    },
    { name: 'atlassian-mcp', kind: 'mcp', url: 'https://mcp.atlassian.com/v2/mcp', scopes: [], shipped: true, note: "Atlassian's remote MCP server (Jira, Confluence)", complete: true },
    {
      name: 'github', kind: 'oauth2', authorizeUrl: 'https://github.com/login/oauth/authorize', tokenUrl: 'https://github.com/login/oauth/access_token',
      clientId: 'Iv1.8a61f9b3a7aba766', clientSecret: 'secret:github-client', scopes: ['repo', 'read:user'], tokenAuth: 'post',
      shipped: false, updatedAt: at(3 * DAY), updatedBy: 'richard', complete: true,
    },
    {
      name: 'google', kind: 'oauth2', authorizeUrl: 'https://accounts.google.com/o/oauth2/v2/auth', tokenUrl: 'https://oauth2.googleapis.com/token', revokeUrl: 'https://oauth2.googleapis.com/revoke',
      scopes: ['openid', 'email', 'https://www.googleapis.com/auth/calendar.readonly'], tokenAuth: 'post', authorizeParams: { access_type: 'offline', prompt: 'consent' },
      shipped: true, note: 'Google: create an OAuth client (web application) in the Google Cloud console', complete: false,
    },
  ];
}

function baseConnections(): Connection[] {
  return [
    { name: 'atlassian', provider: 'atlassian', holder: 'participant', connected: true, scopes: ['read:jira-work', 'write:jira-work'], obtainedAt: at(2 * HOUR), expiresAt: new Date(SESSION.now.getTime() + 40 * MINUTE).toISOString(), expired: false },
    { name: 'github', provider: 'github', holder: 'participant', connected: true, scopes: ['repo'], obtainedAt: at(9 * DAY), expiresAt: at(DAY), expired: true },
    { name: 'calendar', provider: 'google', holder: 'participant', connected: false, scopes: ['https://www.googleapis.com/auth/calendar.readonly'], expired: false },
  ];
}

function baseSecrets(app = 'support'): SecretRecord[] {
  return [
    { scope: 'env', name: 'CF_AIG_TOKEN', version: 3, createdAt: at(40 * DAY), createdBy: 'richard', rotatedAt: at(2 * MINUTE), rotatedBy: 'richard', previousVersion: 2, previousUntil: new Date(SESSION.now.getTime() + 3 * MINUTE).toISOString() },
    { scope: 'env', name: 'github-client', version: 1, createdAt: at(3 * DAY), createdBy: 'richard' },
    { scope: appScope(app), name: 'carrier-api-key', version: 1, createdAt: at(12 * DAY), createdBy: 'richard' },
    { scope: appScope(app), name: 'webhook.signing', version: 2, createdAt: at(20 * DAY), createdBy: 'ana', rotatedAt: at(6 * DAY), rotatedBy: 'richard' },
    { scope: `${appScope(app)}/participant/ana`, name: 'notes-token', version: 1, createdAt: at(HOUR), createdBy: 'service:connections' },
  ];
}

let state = { recipes: baseRecipes(), connections: baseConnections(), secrets: baseSecrets() };

/** Puts the mock back as it began (tests). */
export function resetPlaneMock(): void {
  state = { recipes: baseRecipes(), connections: baseConnections(), secrets: baseSecrets() };
}

const log = (route: string, args: Record<string, unknown>) => console.info(`[console] mock → ${route}`, args);
const now = () => SESSION.now.toISOString();

/* The reads. */

export const recipesView = (): RecipesView => ({ recipes: state.recipes.map((r) => ({ ...r })), callback: { path: CALLBACK_PATH, url: MOCK_PUBLIC_URL + CALLBACK_PATH } });
export const connectionsView = (app: string): ConnectionsView => ({ app, holder: 'participant', connections: state.connections.map((c) => ({ ...c })) });

/** The records at a scope; `under`, every scope below it too. An app's name other than the mock's stands in for it. */
export function secretsView(scope: string, under: boolean): SecretsView {
  const own = (s: string) => s === scope || (under && s.startsWith(`${scope}/`));
  const rescoped = state.secrets.map((r) => (scope.startsWith('app/') ? { ...r, scope: r.scope.replace(/^app\/[^/]+/, scope.split('/').slice(0, 2).join('/')) } : { ...r }));
  return { scope, under, secrets: rescoped.filter((r) => own(r.scope)) };
}

export async function recipes(): Promise<RecipesView> { return recipesView(); }
export async function connections(app: string): Promise<ConnectionsView> { return connectionsView(app); }
export async function secrets(scope: string, under: boolean): Promise<SecretsView> { return secretsView(scope, under); }

/* The writes. */

export async function putRecipe(name: string, p: RecipePut): Promise<Recipe> {
  log('recipes.put', { name, ...p });
  const r: Recipe = { ...p, name, shipped: false, updatedAt: now(), updatedBy: 'you', complete: p.kind === 'mcp' ? !!p.url : !!(p.clientId && p.authorizeUrl && p.tokenUrl) };
  state.recipes = [...state.recipes.filter((x) => x.name !== name), r].sort((a, b) => a.name.localeCompare(b.name));
  return r;
}

export async function deleteRecipe(name: string): Promise<void> {
  log('recipes.delete', { name });
  state.recipes = state.recipes.filter((r) => r.name !== name);
}

export async function registerRecipe(name: string, clientId?: string): Promise<Recipe> {
  log('recipes.register', { name, ...(clientId ? { client_id: clientId } : {}) });
  const r = state.recipes.find((x) => x.name === name);
  if (!r) throw new Error(`no recipe ${name}`);
  const done: Recipe = { ...r, client: { clientId: clientId ?? `mock-${name}`, issuer: r.url ? new URL(r.url).origin : undefined, registeredAt: now() }, complete: true };
  state.recipes = state.recipes.map((x) => (x.name === name ? done : x));
  return done;
}

function record(scope: string, name: string): SecretRecord | undefined {
  return state.secrets.find((r) => r.scope === scope && r.name === name);
}

export async function putSecret(scope: string, name: string, _value: string): Promise<SecretRecord> {
  log('secrets.put', { scope, name, value: '(not logged)' });
  const old = record(scope, name);
  const r: SecretRecord = { scope, name, version: (old?.version ?? 0) + 1, createdAt: old?.createdAt ?? now(), createdBy: old?.createdBy ?? 'you' };
  state.secrets = [...state.secrets.filter((x) => x !== old), r];
  return r;
}

export async function rotateSecret(scope: string, name: string, _value: string): Promise<SecretRecord> {
  log('secrets.rotate', { scope, name, value: '(not logged)' });
  const old = record(scope, name);
  if (!old) throw new Error(`secret ${name} not found at ${scope}`);
  const r: SecretRecord = { ...old, version: old.version + 1, rotatedAt: now(), rotatedBy: 'you', previousVersion: old.version, previousUntil: new Date(SESSION.now.getTime() + 5 * MINUTE).toISOString() };
  state.secrets = state.secrets.map((x) => (x === old ? r : x));
  return r;
}

export async function deleteSecret(scope: string, name: string): Promise<void> {
  log('secrets.delete', { scope, name });
  state.secrets = state.secrets.filter((r) => !(r.scope === scope && r.name === name));
}

/** A fresh authorize link: the mock's stands in for the provider's page (a reserved domain, nothing answers it). */
export async function authorize(app: string, name: string, returnTo: string, opts: { holder?: string; session?: string } = {}): Promise<{ url: string; expiresAt: string }> {
  log('connections.authorize', { app, name, return_to: returnTo, ...opts });
  return { url: `https://auth.example/authorize?connection=${encodeURIComponent(name)}&state=mock`, expiresAt: new Date(Date.now() + 10 * MINUTE).toISOString() };
}

export async function revoke(app: string, name: string, opts: { holder?: string; session?: string } = {}): Promise<{ name: string; holder: string; atProvider: boolean }> {
  log('connections.revoke', { app, name, ...opts });
  state.connections = state.connections.map((c) => (c.name === name ? { name: c.name, provider: c.provider, holder: c.holder, connected: false, scopes: c.scopes, expired: false } : c));
  return { name, holder: 'participant', atProvider: true };
}
