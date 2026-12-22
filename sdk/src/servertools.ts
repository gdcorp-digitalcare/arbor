// A provider's own tools (domain.ModelConfig.ServerTools, docs/2026-11-22-design-model-options.md §3):
// tools the provider runs on its side, declared by the API they are for in `ModelDefaults.serverTools`.
// Each is one of the provider's tool objects as the API spells it (snake_case); these helpers write
// the common ones from camelCase options.

import type { JsonObject } from './types';

/**
 * One of a provider's own tool objects, as the API spells it: `{ type: 'web_search', max_uses: 5 }`.
 * A `type` without a version (`web_search`, `web_fetch`) takes the version the agent's model
 * supports, chosen by the node's provider at the call; one that names a version is sent as written.
 */
export type ServerTool = JsonObject & { type: string };

/** Where web search may take the user to be, to localize its results. */
export interface UserLocation {
  type?: 'approximate';
  city?: string;
  region?: string;
  country?: string;
  timezone?: string;
}

/** The options both web tools take. */
interface WebToolOptions {
  /** The most uses of the tool in one request. */
  maxUses?: number;
  /** Only these domains (a list of hosts); not together with `blockedDomains`. */
  allowedDomains?: string[];
  /** Never these domains (a list of hosts); not together with `allowedDomains`. */
  blockedDomains?: string[];
  /** An explicit type, versioned (`'web_search_20250305'`), wins over the node's choice for the model. */
  type?: string;
}

/** `webSearch()`'s options. */
export interface WebSearchOptions extends WebToolOptions {
  userLocation?: UserLocation;
}

/** `webFetch()`'s options. */
export interface WebFetchOptions extends WebToolOptions {
  /** Whether the fetched pages are cited in the reply. */
  citations?: { enabled: boolean };
  /** The most tokens of one page that reach the model. */
  maxContentTokens?: number;
}

/**
 * The provider's web search, as a server tool: `agent('a', { defaults: { serverTools: { anthropic:
 * [webSearch({ maxUses: 5 })] } } })`. Its `type` is `'web_search'` unless an explicit versioned one
 * is given; the node's provider picks the version for the agent's model, which settings may choose
 * and this file never sees. The provider bills each search.
 */
export function webSearch(opts: WebSearchOptions = {}): ServerTool {
  return serverTool('web_search', opts, { userLocation: 'user_location' });
}

/** The provider's web fetch, as a server tool (see `webSearch`). The fetched pages' tokens are input tokens. */
export function webFetch(opts: WebFetchOptions = {}): ServerTool {
  return serverTool('web_fetch', opts, { maxContentTokens: 'max_content_tokens' });
}

const common: Record<string, string> = { maxUses: 'max_uses', allowedDomains: 'allowed_domains', blockedDomains: 'blocked_domains' };

function serverTool(type: string, opts: object, own: Record<string, string>): ServerTool {
  const wire: Record<string, string> = { ...common, ...own, citations: 'citations' };
  const out: ServerTool = { type: (opts as WebToolOptions).type ?? type };
  for (const [key, value] of Object.entries(opts)) {
    if (key === 'type' || value === undefined) continue;
    const name = wire[key];
    if (name === undefined) throw new Error(`serverTools: ${type} has no option ${key}`);
    out[name] = value as JsonObject[string];
  }
  return out;
}
