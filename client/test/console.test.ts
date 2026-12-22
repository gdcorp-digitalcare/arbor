// What the operator console needed of the client when it moved onto it
// (docs/2026-10-10-design-application.md §9: the console is the proof the client is
// complete): a same-origin base, the session read's roles, actors and the
// caller's instances, a message to an actor by id, an answer at a holder the
// caller already knows, a root's row by name, the follow's poll, and the
// node's modules as it lists them.
import { describe, expect, it } from 'vitest';
import { ArborError, connect } from '../src/index.js';
import { BASE, collect, entry, envelope, fakeNode, json, sse } from './fake';

const TOKEN = 'tok-ops';

describe('a same-origin client', () => {
  // the console is served by the node it talks to: its URLs are the paths alone
  for (const url of ['', '/']) {
    it(`url ${JSON.stringify(url)} requests the API's own paths`, async () => {
      const seen: string[] = [];
      const fetchFn = (async (input: RequestInfo | URL) => {
        seen.push(String(input));
        return json(200, { subject: 'ops', audience: 'employee', scopes: [] });
      }) as typeof fetch;
      const arbor = connect({ url, token: () => TOKEN, fetch: fetchFn });
      expect(await arbor.me()).toEqual({ subject: 'ops', audience: 'employee', scopes: [] });
      await arbor.sessions.get('rpg', 's 1').outbox({ after: 2, limit: 5 });
      expect(seen).toEqual(['/v1/me', '/v1/apps/rpg/sessions/s%201/outbox?after=2&limit=5']);
    });
  }
});

const READ = {
  session: {
    id: 's1', app: 'rpg', status: 'running', labels: {}, entry_agent: 'a1', created_at: '2026-10-10T12:00:00Z',
    roots: { table: 'a1' }, instances: { whisper: [{ key: 'p1', agent_id: 'w1', status: 'running' }] },
    me: { participant: { id: 'p1', role: 'player' }, may: { post: true, tail: true, grant: true }, join: [], instances: { whisper: 'p1' } },
    roles: {
      player: { max: 4, join: 'self', admits: ['player', { attr: 'team', value: 'blue' }] },
      gm: { max: 1, principal: true, join: 'invite', admits: [] },
    },
  },
  agents: [
    { id: 'a1', definition: 'table', definition_urn: 'urn:table:1', modules: ['http'], status: 'running', created_at: '2026-10-10T12:00:00Z', projection: { phase: 'idle' }, epoch: 3 },
    { id: 'w1', definition: 'whisper', definition_urn: 'urn:whisper:1', instance_key: 'p1', modules: [], status: 'parked', phase: 'thinking', created_at: '2026-10-10T12:01:00Z' },
    { id: 'c1', parent_id: 'a1', definition_urn: 'urn:scout:1', name: 'north-door', summary: 'look at the door', modules: [], status: 'closed', created_at: '2026-10-10T12:02:00Z', closed_at: '2026-10-10T12:03:00Z' },
  ],
};

describe('describe', () => {
  it('reads the roles, the actors the caller may see, and the instance it reaches by each name', async () => {
    const node = fakeNode([['GET', '/v1/apps/rpg/sessions/s1', () => json(200, READ)]]);
    const v = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1').describe();
    expect(v.me.instances).toEqual({ whisper: 'p1' });
    expect(v.roles).toEqual({
      player: { max: 4, principal: false, join: 'self', admits: ['player', { attr: 'team', value: 'blue' }] },
      gm: { max: 1, principal: true, join: 'invite', admits: [] },
    });
    expect(v.actors).toEqual([
      { id: 'a1', definition: 'table', definitionUrn: 'urn:table:1', modules: ['http'], status: 'running', createdAt: '2026-10-10T12:00:00Z', projection: { phase: 'idle' } },
      { id: 'w1', definition: 'whisper', definitionUrn: 'urn:whisper:1', instanceKey: 'p1', modules: [], status: 'parked', phase: 'thinking', createdAt: '2026-10-10T12:01:00Z' },
      // no definition on the row: the URN's name
      { id: 'c1', parentId: 'a1', definition: 'scout', definitionUrn: 'urn:scout:1', name: 'north-door', summary: 'look at the door', modules: [], status: 'closed', createdAt: '2026-10-10T12:02:00Z', closedAt: '2026-10-10T12:03:00Z' },
    ]);
    expect(JSON.stringify(v.actors)).not.toContain('epoch');
  });
});

describe('addressing an actor by its id', () => {
  const posted = () => json(202, { message_id: 'm1', seq: 4, agent_id: 'w2' });

  it('send and emit go to the actor `to` names, not a root', async () => {
    const node = fakeNode([['POST', '/v1/apps/rpg/sessions/s1/agents/w2/messages', posted]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1');
    expect(await s.send('hello', { to: 'w2' })).toEqual({ messageId: 'm1', seq: 4, to: 'w2' });
    await s.events.emit('wave', { hand: 'left' }, { to: 'w2' });
    const [msg, ev] = node.to('POST', '/v1/apps/rpg/sessions/s1/agents/w2/messages');
    expect(JSON.parse(msg!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'hello' } });
    expect(JSON.parse(ev!.body!)).toEqual({ kind: 'client_event', payload: { hand: 'left', subtype: 'wave' } });
    // no read of the session to find an entry root
    expect(node.calls).toHaveLength(2);
  });
});

describe('answer at a known holder', () => {
  it('posts to the holder `from` names without listing the calls', async () => {
    const node = fakeNode([['POST', '/v1/apps/rpg/sessions/s1/agents/a9/calls/c7', () => json(202, { message_id: 'm2', seq: 8 })]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1');
    expect(await s.answer('c7', { approved: false, note: 'not now' }, { from: 'a9' })).toEqual({ messageId: 'm2', seq: 8 });
    expect(node.calls.map((c) => `${c.method} ${c.path}`)).toEqual(['POST /v1/apps/rpg/sessions/s1/agents/a9/calls/c7']);
    expect(JSON.parse(node.calls[0]!.body!)).toEqual({ approved: false, note: 'not now' });
  });

  it("the node's refusal is the caller's to read (an operator not addressed is forbidden there, not client.unknown_call)", async () => {
    const node = fakeNode([['POST', '/v1/apps/rpg/sessions/s1/agents/a9/calls/c7', () => envelope(403, 'auth.forbidden', 'not the addressee')]]);
    const err = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1').answer('c7', { result: 1 }, { from: 'a9' }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ArborError);
    expect((err as ArborError).code).toBe('auth.forbidden');
  });
});

describe("a root's row by name", () => {
  it("answers the caller's row: the root's mode, the key, the actor", async () => {
    const node = fakeNode([['GET', '/v1/apps/rpg/sessions/s1/roots/whisper', () => json(200, {
      name: 'whisper', instance: 'participant', key: 'p1',
      agent: { id: 'w1', definition: 'whisper', definition_urn: 'urn:whisper:1', instance_key: 'p1', modules: [], status: 'running', created_at: '2026-10-10T12:01:00Z' },
    })]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1');
    expect(await s.root('whisper')).toEqual({
      name: 'whisper', instance: 'participant', key: 'p1',
      actor: { id: 'w1', definition: 'whisper', definitionUrn: 'urn:whisper:1', instanceKey: 'p1', modules: [], status: 'running', createdAt: '2026-10-10T12:01:00Z' },
    });
  });

  it('is undefined while the caller has no instance yet; any other failure is thrown', async () => {
    const node = fakeNode([
      ['GET', '/v1/apps/rpg/sessions/s1/roots/whisper', () => envelope(404, 'not_found.instance', 'no instance yet')],
      ['GET', '/v1/apps/rpg/sessions/s1/roots/oracle', () => envelope(403, 'auth.forbidden', 'no')],
    ]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1');
    expect(await s.root('whisper')).toBeUndefined();
    const err = await s.root('oracle').catch((e: unknown) => e);
    expect((err as ArborError).code).toBe('auth.forbidden');
  });
});

describe("the follow's poll", () => {
  it("asks the node to look every pollMs, and leaves the node's default otherwise", async () => {
    const node = fakeNode([['GET', '/v1/apps/rpg/sessions/s1/outbox', (req) => sse(req, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: { text: 'hi' } })], 'hold')]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's1');
    await collect(s.follow({ pollMs: 100, from: 0 }), 1);
    await collect(s.follow(), 1);
    const [fast, plain] = node.to('GET', '/v1/apps/rpg/sessions/s1/outbox');
    expect(fast!.query.get('poll')).toBe('100ms');
    expect(plain!.query.has('poll')).toBe(false);
  });
});

describe('capabilities', () => {
  it('lists each module with its actions and views', async () => {
    const caps = {
      capabilities: { metrics: { scope: 'admin:read', enabled: true }, dev: { scope: '', enabled: true } },
      auth: { chain: ['local'], tiers: [], audiences: ['employee'] },
      modules: [{ name: 'memory', actions: [{ name: 'memory.read', description: 'read notes' }], views: [{ name: 'notes', kind: 'list', route: '/notes', columns: ['key'] }] }],
    };
    const node = fakeNode([['GET', '/v1/capabilities', () => json(200, caps)]]);
    const got = await connect({ url: BASE, fetch: node.fetch }).capabilities();
    expect(got.modules[0]!.views[0]!.route).toBe('/notes');
    expect(got).toEqual(caps);
  });
});
