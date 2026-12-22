// The connections module's and the secret plane's bodies mapped to the
// Settings sections' shapes (api/plane.ts). Fixtures:
//   connections-care.json   captured from the node (GET /v1/apps/care/connections, 2026-11-10): care declares no connection, so the list is empty
//   connections-held.json   hand-made in the handoff's shape ("Connections, N2": a holder's status), since no app on the node declares one
//   admin-recipes.json      captured from the node (GET /v1/admin/recipes, 2026-11-10): the shipped templates as a fresh node loads them
//   admin-secrets-env.json  captured from the node (GET /v1/admin/secrets?scope=env, 2026-11-10): a placeholder record put and rotated for the fixture
//   admin-secrets-care.json captured from the node (GET /v1/admin/secrets?scope=app/care&under=1, 2026-11-10): the app's and a participant's placeholder records
import { describe, expect, it } from 'vitest';
import secretsEnv from '../__fixtures__/admin-secrets-env.json';
import secretsCare from '../__fixtures__/admin-secrets-care.json';
import recipesJson from '../__fixtures__/admin-recipes.json';
import careConnections from '../__fixtures__/connections-care.json';
import heldConnections from '../__fixtures__/connections-held.json';
import { connectionsOf, recipeBody, recipeOf, recipesOf, secretPath, secretsOf } from '../plane';
import { CALLBACK_PATH, connectionState, isSecretReference, mayRegister, recipeState } from '../../planeViews';
import type { WireConnections, WireRecipes, WireSecrets } from '../planeWire';

describe('a holder\'s connections', () => {
  it('the node\'s answer for an app that declares none: an empty list, the caller\'s own', () => {
    expect(connectionsOf(careConnections as WireConnections)).toEqual({ app: 'care', holder: 'participant', connections: [] });
  });

  it('each connection with its state, scopes and times; a null scope list is none; never a token', () => {
    const v = connectionsOf(heldConnections as WireConnections);
    expect(v.connections.map((c) => [c.name, connectionState(c), c.scopes.length])).toEqual([['atlassian', 'connected', 2], ['github', 'expired', 1], ['calendar', 'not connected', 0]]);
    expect(v.connections[0]).toEqual({ name: 'atlassian', provider: 'atlassian', holder: 'participant:p1', connected: true, scopes: ['read:jira-work', 'write:jira-work'], obtainedAt: '2026-11-10T15:00:00Z', expiresAt: '2026-11-10T17:00:00Z', expired: false });
    expect(v.connections[2]).not.toHaveProperty('obtainedAt');
    expect(JSON.stringify(v)).not.toMatch(/token/i);
  });

  it('the client\'s answer maps the same', () => {
    const fromClient = connectionsOf({ app: 'care', holder: 'participant', connections: [{ name: 'a', provider: 'p', holder: 'participant:p1', connected: true, scopes: ['s'], obtainedAt: '2026-11-10T15:00:00Z', expired: false }] });
    expect(fromClient.connections[0]).toEqual({ name: 'a', provider: 'p', holder: 'participant:p1', connected: true, scopes: ['s'], obtainedAt: '2026-11-10T15:00:00Z', expired: false });
  });
});

describe('the recipes', () => {
  const v = recipesOf(recipesJson as WireRecipes);

  it('the callback: its path, and the whole URL only where the node serves one (this node had no public URL)', () => {
    expect(v.callback.url).toBeUndefined();
    const url = `https://arbor.example${v.callback.path}`;
    expect(recipesOf({ ...(recipesJson as WireRecipes), callback_url: url }).callback.url).toBe(url);
  });

  it('the node\'s shipped templates: oauth2 ones to complete, the mcp one ready with no registration', () => {
    expect(v.recipes.map((r) => [r.name, r.kind, recipeState(r), mayRegister(r)])).toEqual([
      ['atlassian', 'oauth2', 'shipped template', false],
      ['atlassian-mcp', 'mcp', 'ready', true],
      ['github', 'oauth2', 'shipped template', false],
      ['google', 'oauth2', 'shipped template', false],
      ['microsoft', 'oauth2', 'shipped template', false],
    ]);
    expect(v.recipes[0]).toMatchObject({ authorizeUrl: 'https://auth.atlassian.com/authorize', tokenAuth: 'post', authorizeParams: { audience: 'api.atlassian.com', prompt: 'consent' }, shipped: true });
    expect(v.recipes[0]).not.toHaveProperty('clientSecret');
    expect(v.recipes[1]).toMatchObject({ url: 'https://mcp.atlassian.com/v2/mcp', scopes: [] });
  });

  it('the callback is the module\'s path; the node\'s views name no public URL', () => {
    expect(v.callback).toEqual({ path: CALLBACK_PATH });
    // named through @arbor/client (a participant's route: ui/ui_test.go refuses its literal here)
    expect(CALLBACK_PATH).toMatch(/^\/v1\/connections\/callback$/);
  });

  it('a registration found by the node is the recipe\'s client', () => {
    const r = recipeOf({ name: 'x', kind: 'mcp', url: 'https://m.example/mcp', client: { client_id: 'c-1', issuer: 'https://m.example', registered_at: '2026-11-10T10:00:00Z' }, complete: true });
    expect(r.client).toEqual({ clientId: 'c-1', issuer: 'https://m.example', registeredAt: '2026-11-10T10:00:00Z' });
    expect(mayRegister(r)).toBe(false);
  });

  it('a put\'s body: the record back with the read-only parts dropped, the secret a reference', () => {
    const r = v.recipes[0]!;
    const { name: _n, client: _c, shipped: _s, updatedAt: _u, updatedBy: _b, complete: _x, ...put } = r;
    expect(recipeBody({ ...put, clientId: 'c1', clientSecret: 'secret:atlassian-client' })).toEqual({
      kind: 'oauth2', authorize_url: 'https://auth.atlassian.com/authorize', token_url: 'https://auth.atlassian.com/oauth/token', client_id: 'c1', client_secret: 'secret:atlassian-client',
      scopes: r.scopes, token_auth: 'post', authorize_params: { audience: 'api.atlassian.com', prompt: 'consent' }, note: r.note,
    });
  });

  it('a client secret is a reference or refused', () => {
    expect(isSecretReference('secret:github-client')).toBe(true);
    expect(isSecretReference('secret:env/github-client')).toBe(true);
    expect(isSecretReference('${GITHUB_SECRET}')).toBe(true);
    expect(isSecretReference('gho_abc123')).toBe(false);
    expect(isSecretReference('')).toBe(false);
  });

  it('a secret\'s path keeps its scope\'s slashes and escapes each segment', () => {
    expect(secretPath('env', 'CF_TOKEN')).toBe('env/CF_TOKEN');
    expect(secretPath('app/care/participant/a b', 'k', 'rotate')).toBe('app/care/participant/a%20b/k/rotate');
  });
});

describe('the secret plane', () => {
  it('the environment\'s: a record rotated, its previous version and until when; never a value', () => {
    const v = secretsOf(secretsEnv as WireSecrets, 'env', false);
    expect(v.scope).toBe('env');
    expect(v.under).toBe(false);
    expect(v.secrets).toHaveLength(1);
    expect(v.secrets[0]).toMatchObject({ scope: 'env', name: 'CONSOLE_FIXTURE', version: 2, createdBy: 'richard', rotatedBy: 'richard', previousVersion: 1 });
    expect(v.secrets[0]!.previousUntil).toBeTruthy();
    expect(JSON.stringify(v)).not.toMatch(/value|placeholder/);
  });

  it('an app\'s and under it: the app\'s scope and a participant\'s', () => {
    const v = secretsOf(secretsCare as WireSecrets, 'app/care', true);
    expect(v.secrets.map((r) => [r.scope, r.name, r.version])).toEqual([['app/care', 'orders-api-key', 1], ['app/care/participant/ana', 'notes-token', 1]]);
    expect(v.secrets[0]).not.toHaveProperty('rotatedAt');
  });
});
