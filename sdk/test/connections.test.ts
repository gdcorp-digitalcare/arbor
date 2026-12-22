import { describe, expect, it } from 'vitest';
import { actor, bundle, type Bundle, type ConnectionName } from '../src/index';

// `uses.connections` (docs/2026-11-10-design-connections.md §2): the app's names for the authorizations it
// needs, each a recipe, the scopes, the holders; the keys inferred as a literal union.
describe('bundle({ uses: { connections } })', () => {
  const a = actor('a', { state: {} }).receive(async () => {});

  it('puts the declaration in the manifest, as a list of holders', () => {
    const b = bundle({
      app: 'support', roots: [a], session: { exposed: [a], roles: { user: { max: 1, principal: true }, admin: { max: 2 } }, partition: 'tenant' },
      inputs: { tenant: 'string' },
      uses: {
        connections: {
          jira: { provider: 'atlassian', scopes: ['read:jira-work', 'write:jira-work'] },
          github: { provider: 'github', scopes: ['repo'], as: 'app' },
          drive: { provider: 'google', as: ['participant', 'app'] },
          team: { provider: 'acme-sso', as: 'partition', role: 'admin' },
        },
      },
    });
    expect(b.manifest().uses?.['connections']).toEqual({
      drive: { provider: 'google', as: ['participant', 'app'] },
      github: { provider: 'github', scopes: ['repo'], as: ['app'] },
      jira: { provider: 'atlassian', scopes: ['read:jira-work', 'write:jira-work'] },
      team: { provider: 'acme-sso', as: ['partition'], role: 'admin' },
    });
    expect(b.connections).toEqual(['drive', 'github', 'jira', 'team']);
  });

  it('infers the names as a literal union', () => {
    const b = bundle({ app: 'x', roots: [a], session: { exposed: [a] }, uses: { connections: { jira: { provider: 'atlassian' }, repo: { provider: 'github' } } } });
    const ok: ConnectionName<typeof b> = 'jira';
    const also: ConnectionName<typeof b> = 'repo';
    // @ts-expect-error not a declared connection
    const no: ConnectionName<typeof b> = 'drive';
    const none = bundle({ app: 'y', roots: [a], session: { exposed: [a] } });
    // @ts-expect-error a bundle that declares none names none
    const never: ConnectionName<typeof none> = 'jira';
    const wide: Bundle = b;
    expect([ok, also, no, never, wide.app]).toHaveLength(5);
  });

  it('types the declaration', () => {
    // @ts-expect-error a holder is participant, app or partition
    const bad = { connections: { jira: { provider: 'atlassian', as: 'everyone' } } } satisfies Parameters<typeof bundle>[0]['uses'];
    // @ts-expect-error a connection names its provider
    const none = { connections: { jira: { scopes: ['x'] } } } satisfies Parameters<typeof bundle>[0]['uses'];
    expect([bad, none]).toHaveLength(2);
  });

  it('refuses what the declaration cannot be', () => {
    const make = (connections: unknown, session: object = { exposed: [a] }) => () => bundle({ app: 'x', roots: [a], session, uses: { connections } as never });
    expect(make([])).toThrow(/uses.connections is/);
    expect(make({ Jira: { provider: 'atlassian' } })).toThrow(/connection's name/);
    expect(make({ jira: {} })).toThrow(/provider names a recipe/);
    expect(make({ jira: { provider: 'atlassian', scopes: ['a b'] } })).toThrow(/not a scope/);
    expect(make({ jira: { provider: 'atlassian', scopes: ['a', 'a'] } })).toThrow(/twice/);
    expect(make({ jira: { provider: 'atlassian', as: 'everyone' } })).toThrow(/not a holder/);
    expect(make({ jira: { provider: 'atlassian', as: [] } })).toThrow(/as is/);
    expect(make({ jira: { provider: 'atlassian', as: 'partition' } })).toThrow(/names the role/);
    expect(make({ jira: { provider: 'atlassian', as: 'partition', role: 'user' } })).toThrow(/partitioned app/);
    expect(make({ jira: { provider: 'atlassian', as: 'partition', role: 'owner' } }, { exposed: [a], partition: 'tenant' })).toThrow(/not one of the bundle's roles/);
    expect(make({ jira: { provider: 'atlassian', role: 'user' } })).toThrow(/for a partition's connection/);
    expect(make({ jira: { provider: 'atlassian', secret: 'x' } })).toThrow(/unknown field/);
  });
});

// An endpoint's auth may name a declared connection (docs/2026-11-10-design-connections.md §5): the node adds
// its token as Authorization: Bearer; typed against the bundle's names, checked again at build.
describe('http: { auth: { connection } }', () => {
  const a = actor('a', { state: {} }).receive(async () => {});

  it('carries the connection to the manifest', () => {
    const b = bundle({
      app: 'support', roots: [a], session: { exposed: [a] },
      uses: { connections: { jira: { provider: 'atlassian' } } },
      http: { jira: { url: 'https://api.atlassian.com', auth: { connection: 'jira' } } },
    });
    expect(b.manifest().http).toEqual({ jira: { url: 'https://api.atlassian.com', auth: { connection: 'jira' } } });
  });

  it('accepts only declared names', () => {
    const ok = () => bundle({
      app: 'x', roots: [a], session: { exposed: [a] },
      uses: { connections: { jira: { provider: 'atlassian' } } },
      // @ts-expect-error github is not a declared connection
      http: { gh: { url: 'https://api.github.com', auth: { connection: 'github' } } },
    });
    expect(ok).toThrow(/github is not a connection the bundle declares/);
    const none = () => bundle({ app: 'y', roots: [a], session: { exposed: [a] }, http: { jira: { url: 'https://x.example', auth: { connection: 'jira' } } } });
    expect(none).toThrow(/not a connection the bundle declares/);
    const mixed = () => bundle({
      app: 'z', roots: [a], session: { exposed: [a] }, uses: { connections: { jira: { provider: 'atlassian' } } },
      http: { jira: { url: 'https://x.example', auth: { connection: 'jira', header: 'X-Key' } as never } },
    });
    expect(mixed).toThrow(/\{ connection \} alone/);
  });
});
