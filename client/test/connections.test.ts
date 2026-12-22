// An app's connections through the client (docs/2026-11-10-design-connections.md §10 N2): the holder's status
// mapped from the wire, the authorize call's body and answer, the revoke's query and answer.
import { describe, expect, it } from 'vitest';
import { connect } from '../src/index.js';
import { BASE, fakeNode, json } from './fake';

describe('connections', () => {
  it('lists the caller\'s own: the wire in the client\'s words, no holder query by default', async () => {
    const node = fakeNode([['GET', '/v1/apps/care/connections', () => json(200, {
      app: 'care', holder: 'participant',
      connections: [
        { name: 'atlassian', provider: 'atlassian', holder: 'participant:ana', connected: true, scopes: ['read:jira-work'], obtained_at: '2026-11-10T10:00:00Z', expires_at: '2026-11-10T11:00:00Z', expired: false },
        { name: 'github', provider: 'github', holder: 'participant:ana', connected: false, scopes: null, expired: false },
      ],
    })]]);
    const got = await connect({ url: BASE, token: 't', fetch: node.fetch }).connections.list('care');
    expect(got).toEqual({
      app: 'care', holder: 'participant',
      connections: [
        { name: 'atlassian', provider: 'atlassian', holder: 'participant:ana', connected: true, scopes: ['read:jira-work'], obtainedAt: '2026-11-10T10:00:00Z', expiresAt: '2026-11-10T11:00:00Z', expired: false },
        { name: 'github', provider: 'github', holder: 'participant:ana', connected: false, scopes: [], expired: false },
      ],
    });
    expect(node.calls[0]!.query.has('holder')).toBe(false);
  });

  it('names the app\'s holder and a partition\'s session in the query', async () => {
    const node = fakeNode([['GET', '/v1/apps/care/connections', () => json(200, { app: 'care', holder: 'app', connections: [] })]]);
    await connect({ url: BASE, token: 't', fetch: node.fetch }).connections.list('care', { holder: 'app' });
    expect(node.calls[0]!.query.get('holder')).toBe('app');
  });

  it('authorizes: return_to and the session in the body, the link answered', async () => {
    const node = fakeNode([['POST', '/v1/apps/care/connections/atlassian/authorize', () => json(200, { url: 'https://auth.example/authorize?state=s1', state: 's1', expires_at: '2026-11-10T10:10:00Z' })]]);
    const got = await connect({ url: BASE, token: 't', fetch: node.fetch }).connections.authorize('care', 'atlassian', 'https://console.test/ui/next/sessions/s', { session: 'sess-1' });
    expect(got).toEqual({ url: 'https://auth.example/authorize?state=s1', state: 's1', expiresAt: '2026-11-10T10:10:00Z' });
    expect(JSON.parse(node.calls[0]!.body!)).toEqual({ return_to: 'https://console.test/ui/next/sessions/s', session: 'sess-1' });
  });

  it('revokes: a DELETE, whether the provider was told', async () => {
    const node = fakeNode([['DELETE', '/v1/apps/care/connections/atlassian', () => json(200, { name: 'atlassian', holder: 'participant:ana', at_provider: true })]]);
    const got = await connect({ url: BASE, token: 't', fetch: node.fetch }).connections.revoke('care', 'atlassian');
    expect(got).toEqual({ name: 'atlassian', holder: 'participant:ana', atProvider: true });
  });
});
