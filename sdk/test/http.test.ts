import { describe, expect, it } from 'vitest';

import { actor, bundle } from '../src/index';
import type { HttpEndpointDecl } from '../src/index';

const front = actor('front', { receive() {} });

describe('bundle({ http }) (docs/scripting.md "Outbound HTTP")', () => {
  it('writes the declared endpoints into the manifest, after everything else', () => {
    const m = bundle({
      app: 'support',
      roots: [front],
      session: { exposed: [front] },
      http: {
        billing: { url: 'https://billing.example/api/v2', description: 'Billing', auth: { header: 'Authorization', prefix: 'Bearer ' }, methods: ['GET', 'POST'], idempotency: 'Idempotency-Key', timeout: '10s' },
        news: { url: 'https://api.nytimes.com/svc', hosts: ['www.nytimes.com', '*.nyt.com'], auth: { query: 'api-key' } },
        later: { description: 'the URL comes from settings' },
        local: { url: 'http://127.0.0.1:9000', timeout: 5000 },
      },
    }).manifest();
    expect(m.http).toEqual({
      billing: { url: 'https://billing.example/api/v2', description: 'Billing', auth: { header: 'Authorization', prefix: 'Bearer ' }, methods: ['GET', 'POST'], idempotency: 'Idempotency-Key', timeout: '10s' },
      news: { url: 'https://api.nytimes.com/svc', hosts: ['www.nytimes.com', '*.nyt.com'], auth: { query: 'api-key' } },
      later: { description: 'the URL comes from settings' },
      local: { url: 'http://127.0.0.1:9000', timeout: 5000 },
    });
    expect(Object.keys(m).slice(-1)).toEqual(['http']);
  });

  it('writes no http key without endpoints', () => {
    expect('http' in bundle({ app: 'support', roots: [front] , session: { exposed: [front] } }).manifest()).toBe(false);
    expect('http' in bundle({ app: 'support', roots: [front], session: { exposed: [front] }, http: {} }).manifest()).toBe(false);
  });

  it('throws on a declaration the manifest would refuse', () => {
    const refused: [string, Record<string, HttpEndpointDecl>][] = [
      ['an endpoint name is', { Billing: { url: 'https://x.example' } }],
      ['an endpoint is https://', { b: { url: 'http://billing.example' } }],
      ['is not a URL', { b: { url: 'billing.example' } }],
      ['user info', { b: { url: 'https://u:p@x.example' } }],
      ['a query or a fragment', { b: { url: 'https://x.example/a?k=v' } }],
      ['is not one of', { b: { url: 'https://x.example', methods: ['FETCH' as never] } }],
      ['is not a host name', { b: { url: 'https://x.example', hosts: ['https://y.example'] } }],
      ['is { header, prefix? } or { query }', { b: { url: 'https://x.example', auth: { header: 'X-Key', query: 'key' } as never } }],
      ['is not a header a credential may ride in', { b: { url: 'https://x.example', auth: { header: 'Cookie' } } }],
      ['prefix goes with a header', { b: { url: 'https://x.example', auth: { query: 'key', prefix: 'x' } as never } }],
      ['a positive duration', { b: { url: 'https://x.example', timeout: '0s' } }],
      ['a positive duration', { b: { url: 'https://x.example', timeout: 'soon' } }],
      ['is not a header a call may carry', { b: { url: 'https://x.example', idempotency: 'Host' } }],
    ];
    for (const [msg, http] of refused) {
      expect(() => bundle({ app: 'support', roots: [front], session: { exposed: [front] }, http }), JSON.stringify(http)).toThrow(msg);
    }
  });
});
