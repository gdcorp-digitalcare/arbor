// The connections module's and the secret plane's reads and writes, both
// sources side by side (useView reads the loaders; a section picks the writes
// by the current source, so the mock's verbs change the mock's state and the
// API's call the node).
import * as apiPlane from './api/plane';
import * as mockPlane from './mock/plane';
import type { Source } from './source';
import type { Loaders } from './useView';
import type { ConnectionsView, Recipe, RecipePut, RecipesView, SecretRecord, SecretsView } from './planeViews';

export const recipesLoaders: Loaders<RecipesView> = { mock: () => mockPlane.recipes(), api: () => apiPlane.recipes() };

export const connectionsLoaders = (app: string): Loaders<ConnectionsView> => ({ mock: () => mockPlane.connections(app), api: () => apiPlane.connections(app) });

export const secretsLoaders = (scope: string, under: boolean): Loaders<SecretsView> => ({
  mock: () => mockPlane.secrets(scope, under),
  api: () => apiPlane.secrets(scope, under),
});

/** Whose connection an authorize or a revoke is about. */
export interface HolderOptions {
  holder?: 'participant' | 'app' | 'partition';
  session?: string;
}

/** The writes a Settings section or a held call's Connect makes. */
export interface PlaneWrites {
  putRecipe(name: string, p: RecipePut): Promise<Recipe>;
  deleteRecipe(name: string): Promise<void>;
  registerRecipe(name: string, clientId?: string): Promise<Recipe>;
  putSecret(scope: string, name: string, value: string): Promise<SecretRecord>;
  rotateSecret(scope: string, name: string, value: string): Promise<SecretRecord>;
  deleteSecret(scope: string, name: string): Promise<void>;
  authorize(app: string, name: string, returnTo: string, opts?: HolderOptions): Promise<{ url: string; expiresAt: string }>;
  revoke(app: string, name: string, opts?: HolderOptions): Promise<{ name: string; holder: string; atProvider: boolean }>;
}

const pick = (m: typeof apiPlane | typeof mockPlane): PlaneWrites => ({
  putRecipe: m.putRecipe, deleteRecipe: m.deleteRecipe, registerRecipe: m.registerRecipe,
  putSecret: m.putSecret, rotateSecret: m.rotateSecret, deleteSecret: m.deleteSecret,
  authorize: m.authorize, revoke: m.revoke,
});

export const planeWrites: Record<Source, PlaneWrites> = { mock: pick(mockPlane), api: pick(apiPlane) };
