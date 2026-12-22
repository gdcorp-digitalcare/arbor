import { describe, expect, it } from 'vitest';

import { agent, bundle, webFetch, webSearch } from '../src/index';

describe('server tools', () => {
  it('webSearch and webFetch are versionless, with camelCase options written snake_case', () => {
    expect(webSearch()).toEqual({ type: 'web_search' });
    expect(webFetch()).toEqual({ type: 'web_fetch' });
    expect(webSearch({ maxUses: 5, allowedDomains: ['a.test'], userLocation: { type: 'approximate', city: 'Reno', country: 'US' } })).toEqual({
      type: 'web_search',
      max_uses: 5,
      allowed_domains: ['a.test'],
      user_location: { type: 'approximate', city: 'Reno', country: 'US' },
    });
    expect(webSearch({ blockedDomains: ['b.test'] })).toEqual({ type: 'web_search', blocked_domains: ['b.test'] });
    expect(webFetch({ maxUses: 2, maxContentTokens: 4000, citations: { enabled: true }, allowedDomains: ['a.test'] })).toEqual({
      type: 'web_fetch',
      max_uses: 2,
      max_content_tokens: 4000,
      citations: { enabled: true },
      allowed_domains: ['a.test'],
    });
  });

  it('an explicit type with a version wins; an unset option is left out', () => {
    expect(webSearch({ type: 'web_search_20250305', maxUses: undefined })).toEqual({ type: 'web_search_20250305' });
    expect(webFetch({ type: 'web_fetch_20250910', maxUses: 1 })).toEqual({ type: 'web_fetch_20250910', max_uses: 1 });
  });

  it('an option the tool does not have is refused', () => {
    // @ts-expect-error not an option of web search
    expect(() => webSearch({ maxContentTokens: 1 })).toThrow(/no option/);
  });

  it('the manifest carries them as server_tools, by API, after options', () => {
    const a = agent('a', {
      defaults: { model: 'fast', api: 'anthropic', options: { anthropic: { top_k: 5 } }, serverTools: { anthropic: [webSearch({ maxUses: 5 }), webFetch()] } },
    });
    const m = bundle({ app: 'x', roots: [a], session: { exposed: [a] } }).manifest();
    expect(m.agents['a']?.defaults).toEqual({
      model: 'fast',
      api: 'anthropic',
      options: { anthropic: { top_k: 5 } },
      server_tools: { anthropic: [{ type: 'web_search', max_uses: 5 }, { type: 'web_fetch' }] },
    });
    expect(Object.keys(m.agents['a']?.defaults ?? {})).toEqual(['model', 'api', 'options', 'server_tools']);
  });
});
