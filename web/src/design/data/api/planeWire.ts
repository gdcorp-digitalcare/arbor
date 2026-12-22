// The connections module's and the secret plane's bodies as the node sends
// them (docs/console-handoff.md "Connections, N2", "Connections, N3" and "The
// configuration model's C3"): snake_case, instants RFC 3339, optional parts
// absent. Each interface names the Go struct it is read from; where this file
// and the Go disagree, the Go wins and this file is wrong. The mappers are
// api/plane.ts.

/** domain.ConnectionClient: what an mcp recipe's registration found. */
export interface WireRecipeClient {
  client_id: string;
  issuer?: string;
  authorize_url?: string;
  token_url?: string;
  revoke_url?: string;
  registration_url?: string;
  registered_at?: string;
}

/** usecase.RecipeView: a catalog.ConnectionRecipe with whether it is complete. A recipe holds no secret: client_secret is a reference. */
export interface WireRecipe {
  name: string;
  kind: 'oauth2' | 'mcp' | (string & {});
  authorize_url?: string;
  token_url?: string;
  revoke_url?: string;
  client_id?: string;
  client_secret?: string;
  scopes?: string[];
  pkce?: boolean;
  token_auth?: 'basic' | 'post' | (string & {});
  authorize_params?: Record<string, string>;
  url?: string;
  client?: WireRecipeClient;
  shipped?: boolean;
  note?: string;
  updated_at?: string;
  updated_by?: string;
  complete: boolean;
}

/** GET /v1/admin/recipes. */
export interface WireRecipes {
  recipes: WireRecipe[];
  /** The node's public origin and /v1/connections/callback, what a provider registers; absent without --public-url. */
  callback_url?: string;
}

/** usecase.ConnectionView: a declared connection as its holder holds it. Never a token. */
export interface WireConnection {
  name: string;
  provider: string;
  holder: string;
  connected: boolean;
  scopes: string[] | null;
  obtained_at?: string;
  expires_at?: string;
  expired: boolean;
}

/** usecase.ConnectionsView: the holder's connections of an app (through @arbor/client's connections.list). */
export interface WireConnections {
  app: string;
  holder: string;
  connections: WireConnection[] | null;
}

/** A secret's record, never its value (the secret plane's SecretRecord). */
export interface WireSecret {
  scope: string;
  name: string;
  version: number;
  created_at: string;
  created_by?: string;
  rotated_at?: string;
  rotated_by?: string;
  previous_version?: number;
  previous_until?: string;
}

/** GET /v1/admin/secrets[?scope=…&under=1]. */
export interface WireSecrets {
  secrets: WireSecret[];
}
