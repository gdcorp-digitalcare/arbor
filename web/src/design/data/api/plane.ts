// The API source for the connections module and the secret plane on the
// Settings pages. Two doors (infra/api.ts, infra/client.ts):
//
//   the operator's   the recipes (GET /v1/admin/recipes, PUT and DELETE
//                    /v1/admin/recipes/{name}, POST …/{name}/register) and
//                    the secret plane (GET /v1/admin/secrets, PUT, POST
//                    …/rotate and DELETE /v1/admin/secrets/{scope}/{name}),
//                    all admin's: infra/api.ts with the stored token
//   the participant's an app's connections (the holder's list, the authorize
//                    link, the revoke): participant routes, so through
//                    @arbor/client's connections (client/src/client.ts), as
//                    ui/ui_test.go requires
//
// The wire (planeWire.ts) is mapped to the pages' shapes (planeViews.ts).
import { api } from '../../../infra/api';
import { arbor } from '../../../infra/client';
import type { ConnectionStatus, ConnectionsList } from '@arbor/client';
import {
  CALLBACK_PATH, type Connection, type ConnectionsView, type Recipe, type RecipePut, type RecipesView, type SecretRecord, type SecretsView,
} from '../planeViews';
import type { WireConnection, WireConnections, WireRecipe, WireRecipes, WireSecret, WireSecrets } from './planeWire';

export function recipeOf(w: WireRecipe): Recipe {
  return {
    name: w.name,
    kind: w.kind,
    ...(w.authorize_url ? { authorizeUrl: w.authorize_url } : {}),
    ...(w.token_url ? { tokenUrl: w.token_url } : {}),
    ...(w.revoke_url ? { revokeUrl: w.revoke_url } : {}),
    ...(w.client_id ? { clientId: w.client_id } : {}),
    ...(w.client_secret ? { clientSecret: w.client_secret } : {}),
    scopes: w.scopes ?? [],
    ...(w.pkce !== undefined ? { pkce: w.pkce } : {}),
    ...(w.token_auth ? { tokenAuth: w.token_auth } : {}),
    ...(w.authorize_params && Object.keys(w.authorize_params).length > 0 ? { authorizeParams: w.authorize_params } : {}),
    ...(w.url ? { url: w.url } : {}),
    ...(w.client ? { client: { clientId: w.client.client_id, ...(w.client.issuer ? { issuer: w.client.issuer } : {}), ...(w.client.registered_at ? { registeredAt: w.client.registered_at } : {}) } } : {}),
    shipped: !!w.shipped,
    ...(w.note ? { note: w.note } : {}),
    ...(w.updated_at ? { updatedAt: w.updated_at } : {}),
    ...(w.updated_by ? { updatedBy: w.updated_by } : {}),
    complete: w.complete,
  };
}

/** The recipes, and the callback URL a provider registers when the node has a public URL. */
export const recipesOf = (w: WireRecipes): RecipesView => ({ recipes: w.recipes.map(recipeOf), callback: { path: CALLBACK_PATH, ...(w.callback_url ? { url: w.callback_url } : {}) } });

/** A put's body: the record the node takes back, the read-only parts dropped, an unset part absent. */
export function recipeBody(p: RecipePut): Record<string, unknown> {
  return {
    kind: p.kind,
    ...(p.authorizeUrl ? { authorize_url: p.authorizeUrl } : {}),
    ...(p.tokenUrl ? { token_url: p.tokenUrl } : {}),
    ...(p.revokeUrl ? { revoke_url: p.revokeUrl } : {}),
    ...(p.clientId ? { client_id: p.clientId } : {}),
    ...(p.clientSecret ? { client_secret: p.clientSecret } : {}),
    ...(p.scopes.length > 0 ? { scopes: p.scopes } : {}),
    ...(p.pkce !== undefined ? { pkce: p.pkce } : {}),
    ...(p.tokenAuth ? { token_auth: p.tokenAuth } : {}),
    ...(p.authorizeParams && Object.keys(p.authorizeParams).length > 0 ? { authorize_params: p.authorizeParams } : {}),
    ...(p.url ? { url: p.url } : {}),
    ...(p.note ? { note: p.note } : {}),
  };
}

export function connectionOf(w: WireConnection | ConnectionStatus): Connection {
  const obtained = 'obtained_at' in w ? w.obtained_at : (w as ConnectionStatus).obtainedAt;
  const expires = 'expires_at' in w ? w.expires_at : (w as ConnectionStatus).expiresAt;
  return {
    name: w.name, provider: w.provider, holder: w.holder, connected: w.connected, scopes: w.scopes ?? [],
    ...(obtained ? { obtainedAt: obtained } : {}), ...(expires ? { expiresAt: expires } : {}), expired: w.expired,
  };
}

/** The holder's list, from the wire (a fixture) or from the client's answer. */
export const connectionsOf = (w: WireConnections | ConnectionsList): ConnectionsView => ({
  app: w.app, holder: w.holder, connections: (w.connections ?? []).map(connectionOf),
});

export function secretOf(w: WireSecret): SecretRecord {
  return {
    scope: w.scope, name: w.name, version: w.version, createdAt: w.created_at,
    ...(w.created_by ? { createdBy: w.created_by } : {}),
    ...(w.rotated_at ? { rotatedAt: w.rotated_at } : {}),
    ...(w.rotated_by ? { rotatedBy: w.rotated_by } : {}),
    ...(w.previous_version ? { previousVersion: w.previous_version } : {}),
    ...(w.previous_until ? { previousUntil: w.previous_until } : {}),
  };
}

export const secretsOf = (w: WireSecrets, scope: string, under: boolean): SecretsView => ({ scope, under, secrets: w.secrets.map(secretOf) });

/* The reads. */

export async function recipes(): Promise<RecipesView> {
  return recipesOf(await api<WireRecipes>('/v1/admin/recipes'));
}

/** The caller's own connections of the app (`holder` app: the app's, an operator's). */
export async function connections(app: string, holder?: 'app'): Promise<ConnectionsView> {
  return connectionsOf(await arbor.connections.list(app, holder ? { holder } : {}));
}

export async function secrets(scope: string, under: boolean): Promise<SecretsView> {
  const q = new URLSearchParams({ scope, ...(under ? { under: '1' } : {}) });
  return secretsOf(await api<WireSecrets>(`/v1/admin/secrets?${q.toString()}`), scope, under);
}

/* The writes. */

/** The secret's path under the plane's routes: its scope's segments, then its name (each segment escaped, the slashes kept). */
export const secretPath = (scope: string, name: string, then?: 'rotate') =>
  [...scope.split('/'), name, ...(then ? [then] : [])].map(encodeURIComponent).join('/');

export async function putRecipe(name: string, p: RecipePut): Promise<Recipe> {
  return recipeOf(await api<WireRecipe>(`/v1/admin/recipes/${encodeURIComponent(name)}`, { method: 'PUT', body: JSON.stringify(recipeBody(p)) }));
}

export async function deleteRecipe(name: string): Promise<void> {
  await api<void>(`/v1/admin/recipes/${encodeURIComponent(name)}`, { method: 'DELETE' });
}

export async function registerRecipe(name: string, clientId?: string): Promise<Recipe> {
  return recipeOf(await api<WireRecipe>(`/v1/admin/recipes/${encodeURIComponent(name)}/register`, { method: 'POST', body: JSON.stringify(clientId ? { client_id: clientId } : {}) }));
}

export async function putSecret(scope: string, name: string, value: string): Promise<SecretRecord> {
  return secretOf(await api<WireSecret>(`/v1/admin/secrets/${secretPath(scope, name)}`, { method: 'PUT', body: JSON.stringify({ value }) }));
}

export async function rotateSecret(scope: string, name: string, value: string): Promise<SecretRecord> {
  return secretOf(await api<WireSecret>(`/v1/admin/secrets/${secretPath(scope, name, 'rotate')}`, { method: 'POST', body: JSON.stringify({ value }) }));
}

export async function deleteSecret(scope: string, name: string): Promise<void> {
  await api<void>(`/v1/admin/secrets/${secretPath(scope, name)}`, { method: 'DELETE' });
}

/** A fresh authorize link (through @arbor/client): `returnTo` the console's page, absolute. */
export async function authorize(app: string, name: string, returnTo: string, opts: { holder?: 'participant' | 'app' | 'partition'; session?: string } = {}): Promise<{ url: string; expiresAt: string }> {
  const a = await arbor.connections.authorize(app, name, returnTo, opts);
  return { url: a.url, expiresAt: a.expiresAt };
}

export async function revoke(app: string, name: string, opts: { holder?: 'participant' | 'app' | 'partition'; session?: string } = {}): Promise<{ name: string; holder: string; atProvider: boolean }> {
  return arbor.connections.revoke(app, name, opts);
}
