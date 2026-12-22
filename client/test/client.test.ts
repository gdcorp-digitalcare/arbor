import { describe, expect, it } from 'vitest';
import { ArborError, connect } from '../src/index.js';
import { BASE, created, envelope, fakeNode, json } from './fake';

const TOKEN = 'tok-amy';

describe('errors', () => {
  it('reads the error envelope as an ArborError', async () => {
    const node = fakeNode([['GET', '/v1/me', () => json(403, {
      code: 'auth.forbidden.scope', reason: 'no scope', details: [{ field: 'scope', code: 'missing', message: 'sessions:read' }], retryable: false, trace_id: 't-9',
    })]]);
    const err = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ArborError);
    const a = err as ArborError;
    expect(a.code).toBe('auth.forbidden.scope');
    expect(a.reason).toBe('no scope');
    expect(a.message).toBe('no scope');
    expect(a.status).toBe(403);
    expect(a.traceId).toBe('t-9');
    expect(a.retryable).toBe(false);
    expect(a.details).toEqual([{ field: 'scope', code: 'missing', message: 'sessions:read' }]);
    expect(a.hasCode('auth')).toBe(true);
    expect(a.hasCode('auth.forbidden')).toBe(true);
    expect(a.hasCode('auth.forb')).toBe(false);
    expect(a.hasCode('not_found')).toBe(false);
  });

  it('a 401 is auth.unauthenticated', async () => {
    const node = fakeNode([['GET', '/v1/me', () => envelope(401, 'auth.unauthenticated', 'token expired')]]);
    const err = (await connect({ url: BASE, token: 'old', fetch: node.fetch }).me().catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.status).toBe(401);
    expect(err.hasCode('auth.unauthenticated')).toBe(true);
  });

  it('a failure that is not an envelope is http.<status>', async () => {
    const node = fakeNode([['GET', '/v1/me', () => new Response('<html>bad gateway</html>', { status: 502, headers: { 'Content-Type': 'text/html' } })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me().catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('http.502');
    expect(err.status).toBe(502);
    expect(err.details).toEqual([]);
    expect(err.retryable).toBe(true);
  });

  it('a budget reached is an envelope limit.budget, 402, not retryable', async () => {
    const node = fakeNode([['GET', '/v1/me', () => envelope(402, 'limit.budget', 'the month\'s budget is spent')]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me().catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('limit.budget');
    expect(err.status).toBe(402);
    expect(err.retryable).toBe(false);
    expect(err.hasCode('limit')).toBe(true);
  });

  it('a rate limit is an envelope limit.rate, 429, retryable', async () => {
    const node = fakeNode([['GET', '/v1/me', () => json(429, { code: 'limit.rate', reason: 'too many requests', details: [], retryable: true, trace_id: 't-1' })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me().catch((e: unknown) => e)) as ArborError;
    expect(err.code).toBe('limit.rate');
    expect(err.status).toBe(429);
    expect(err.retryable).toBe(true);
  });

  it('a 402 with no envelope is http.402 and not retryable', async () => {
    const node = fakeNode([['GET', '/v1/me', () => new Response('pay up', { status: 402, headers: { 'Content-Type': 'text/plain' } })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me().catch((e: unknown) => e)) as ArborError;
    expect(err.code).toBe('http.402');
    expect(err.status).toBe(402);
    expect(err.retryable).toBe(false);
  });

  it('a network failure is client.network', async () => {
    const failing = (async () => { throw new TypeError('fetch failed'); }) as unknown as typeof fetch;
    const err = (await connect({ url: BASE, token: TOKEN, fetch: failing }).me().catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('client.network');
    expect(err.status).toBe(0);
    expect(err.retryable).toBe(true);
    expect(err.cause).toBeInstanceOf(TypeError);
  });
});

describe('sessions', () => {
  it('opens a session: the body, the bearer, the contract, the handle', async () => {
    const node = fakeNode([['POST', '/v1/apps/rpg/ingress/prod/sessions', () => json(201, created({
      external_id: 'camp-1', ingress: 'prod',
      warnings: [{ code: 'contract_drift', reason: 'regenerate', details: [{ field: 'contract', code: 'served', message: 'the contract this session runs', value: 'abc' }] }],
    }))]]);
    const arbor = connect({ url: BASE + '/', token: TOKEN, fetch: node.fetch, contract: 'old-hash' });
    const s = await arbor.sessions.open('rpg', { inputs: { campaign: 'axes' }, labels: { table: 'one' }, externalId: 'camp-1', ingress: 'prod', root: 'table', budgetMicros: 20_000_000 });
    const [req] = node.to('POST', '/v1/apps/rpg/ingress/prod/sessions');
    expect(req!.headers['authorization']).toBe('Bearer tok-amy');
    expect(req!.headers['content-type']).toBe('application/json');
    expect(req!.headers['x-arbor-contract']).toBe('old-hash');
    expect(JSON.parse(req!.body!)).toEqual({ root: 'table', params: { campaign: 'axes' }, labels: { table: 'one' }, external_id: 'camp-1', budget_micros: 20_000_000 });
    expect(s.id).toBe('s1');
    expect(s.ingress).toBe('prod');
    expect(s).not.toHaveProperty('gateway');
    expect(s.app).toBe('rpg');
    expect(s.externalId).toBe('camp-1');
    expect(s.roots).toEqual({ narrator: 'a1' });
    expect(s.me).toEqual({ id: 'p1', role: 'player', subject: 'amy', audience: 'player', joinedAt: '2026-10-10T12:00:00Z' });
    expect(s.token).toBeUndefined();
    expect(s.existing).toBe(false);
    expect(s.warnings).toEqual([{ code: 'contract_drift', reason: 'regenerate', details: [{ field: 'contract', code: 'served', message: 'the contract this session runs', value: 'abc' }] }]);
  });

  it('sends no contract header without a contract, and an empty body when given nothing: latest and the first exposed root, one request', async () => {
    const node = fakeNode([['POST', '/v1/apps/rpg/ingress/latest/sessions', () => json(200, created())]]);
    const s = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.open('rpg');
    const [req] = node.calls;
    expect(req!.headers['x-arbor-contract']).toBeUndefined();
    expect(JSON.parse(req!.body!)).toEqual({});
    expect(s.warnings).toEqual([]);
    expect(s.existing).toBe(true);
    expect(node.calls).toHaveLength(1);
  });

  it('a partition post naming no root is req.invalid.params before any request: the path always names it', async () => {
    const node = fakeNode([]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    for (const call of [
      () => (arbor.partitions.send as (app: string, p: string, text: string, opts?: unknown) => Promise<unknown>)('rpg', 'acme', 'hi'),
      () => (arbor.partitions.send as (app: string, p: string, text: string, opts?: unknown) => Promise<unknown>)('rpg', 'acme', 'hi', { ingress: 'prod' }),
    ]) {
      const err = (await call().catch((e: unknown) => e)) as ArborError;
      expect(err).toBeInstanceOf(ArborError);
      expect(err.hasCode('req.invalid.params')).toBe(true);
      expect(err.details[0]?.field).toBe('root');
      expect(err.details[0]?.code).toBe('required');
    }
    expect(node.calls).toHaveLength(0);
  });

  it('an anonymous open holds the minted session token and uses it for the session', async () => {
    const node = fakeNode([
      ['POST', '/v1/apps/rpg/ingress/latest/sessions', () => json(201, created({ token: 'sess-tok' }))],
      ['POST', '/v1/apps/rpg/sessions/s1/roots/narrator/messages', () => json(202, { message_id: 'm1', seq: 1, agent_id: 'a1' })],
    ]);
    const arbor = connect({ url: BASE, fetch: node.fetch });
    const s = await arbor.sessions.open('rpg');
    expect(node.calls[0]!.headers['authorization']).toBeUndefined();
    expect(s.token).toBe('sess-tok');
    await s.send('hi');
    expect(node.calls[1]!.headers['authorization']).toBe('Bearer sess-tok');
  });

  it('get is a handle without a request; describe reads the session as the caller does', async () => {
    const node = fakeNode([['GET', '/v1/apps/rpg/sessions/s9', () => json(200, {
      session: {
        id: 's9', app: 'rpg', release: '1.0.0', revision: 3, status: 'running', labels: { table: 'one' }, external_id: 'camp-9',
        entry_agent: 'a1', created_at: '2026-10-10T12:00:00Z', roots: { narrator: 'a1', scribe: 'a2' },
        instances: { seat: [{ key: 'p1', agent_id: 'a7', status: 'running' }] },
        participants: [{ id: 'p1', role: 'player', subject: 'amy', audience: 'player', name: 'Amy', joined_at: '2026-10-10T12:00:00Z' },
          { id: 'p2', role: 'player', subject: 'isha', audience: 'player', joined_at: '2026-10-10T12:01:00Z', left_at: '2026-10-10T13:00:00Z' }],
        me: { participant: { id: 'p1', role: 'player' }, may: { post: true, tail: true, grant: false }, join: [{ role: 'gm', how: 'invite' }] },
      },
      agents: [{ id: 'a1', definition_urn: 'urn:narrator:1', modules: ['http'], status: 'running', created_at: '2026-10-10T12:00:00Z', epoch: 4, turn_count: 9, lease_holder: 'node-1' }],
    })]]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const s = arbor.sessions.get('rpg', 's9');
    expect(node.calls).toHaveLength(0);
    expect(s.id).toBe('s9');
    const v = await s.describe();
    expect(v).toEqual({
      id: 's9', app: 'rpg', status: 'running', labels: { table: 'one' }, externalId: 'camp-9', createdAt: '2026-10-10T12:00:00Z',
      entry: 'narrator', roots: { narrator: 'a1', scribe: 'a2' }, instances: { seat: [{ key: 'p1', id: 'a7', status: 'running' }] },
      participants: [{ id: 'p1', role: 'player', subject: 'amy', audience: 'player', name: 'Amy', joinedAt: '2026-10-10T12:00:00Z' },
        { id: 'p2', role: 'player', subject: 'isha', audience: 'player', joinedAt: '2026-10-10T12:01:00Z', leftAt: '2026-10-10T13:00:00Z' }],
      me: { participant: { id: 'p1', role: 'player' }, may: { post: true, tail: true, grant: false }, join: [{ role: 'gm', how: 'invite' }], instances: {} },
      roles: {},
      actors: [{ id: 'a1', definition: 'narrator', definitionUrn: 'urn:narrator:1', status: 'running', modules: ['http'], createdAt: '2026-10-10T12:00:00Z' }],
    });
    const text = JSON.stringify(v);
    for (const word of ['release', 'revision', 'epoch', 'ledger', 'agents', 'lease', 'turn_count']) expect(text).not.toContain(word);
    expect(s.roots).toEqual({ narrator: 'a1', scribe: 'a2' });
  });

  it('a handle may carry its own token', async () => {
    const node = fakeNode([['DELETE', '/v1/apps/rpg/sessions/s2', () => json(202, { terminated: 2 })]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('rpg', 's2', { token: 'sess-2' });
    expect(await s.close()).toEqual({ terminated: 2 });
    expect(node.calls[0]!.headers['authorization']).toBe('Bearer sess-2');
  });
});

describe('a session', () => {
  const opened = async (routes: Parameters<typeof fakeNode>[0], roots: Record<string, string> = { narrator: 'a1' }) => {
    const node = fakeNode([['POST', '/v1/apps/rpg/ingress/latest/sessions', () => json(201, created({ roots }))], ...routes]);
    const s = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.open('rpg');
    return { node, s };
  };

  it('sends a user message to the entry root, or to the root named', async () => {
    const { node, s } = await opened([
      ['POST', '/v1/apps/rpg/sessions/s1/roots/narrator/messages', () => json(202, { message_id: 'm1', seq: 4, agent_id: 'a1' })],
      ['POST', '/v1/apps/rpg/sessions/s1/roots/seat/messages', () => json(202, { message_id: 'm2', seq: 5, agent_id: 'a7' })],
    ]);
    expect(await s.send('I open the door')).toEqual({ messageId: 'm1', seq: 4, to: 'a1' });
    expect(JSON.parse(node.calls[1]!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'I open the door' } });
    expect(await s.send('mine', { root: 'seat' })).toEqual({ messageId: 'm2', seq: 5, to: 'a7' });
  });

  it('sends a user message that references the session artifacts it stored', async () => {
    const { node, s } = await opened([
      ['POST', '/v1/apps/rpg/sessions/s1/artifacts', () => json(201, { ref: 'art_1', mime: 'text/plain', bytes: 9 })],
      ['POST', '/v1/apps/rpg/sessions/s1/roots/narrator/messages', () => json(202, { message_id: 'm1', seq: 4, agent_id: 'a1' })],
    ]);
    const stored = await s.artifacts.put('the brief', { mime: 'text/plain' });
    await s.send('read this', { artifacts: [stored.ref] });
    expect(JSON.parse(node.calls[2]!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'read this', artifacts: ['art_1'] } });
    await s.send('no refs', { artifacts: [] });
    expect(JSON.parse(node.calls[3]!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'no refs' } });
  });

  it('finds the entry root by reading the session when it has several', async () => {
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1', () => json(200, { session: { id: 's1', app: 'rpg', status: 'running', labels: {}, entry_agent: 'a2', created_at: 't', roots: { narrator: 'a1', front: 'a2' }, participants: [], me: { participant: null, may: { post: true, tail: true, grant: false }, join: [] } }, agents: [] })],
      ['POST', '/v1/apps/rpg/sessions/s1/roots/front/messages', () => json(202, { message_id: 'm1', seq: 1, agent_id: 'a2' })],
    ], { narrator: 'a1', front: 'a2' });
    await s.send('hello');
    await s.send('again');
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1')).toHaveLength(1);
    expect(node.to('POST', '/v1/apps/rpg/sessions/s1/roots/front/messages')).toHaveLength(2);
  });

  it('emits a client event: a client_event whose subtype is the name', async () => {
    const { node, s } = await opened([['POST', '/v1/apps/rpg/sessions/s1/roots/narrator/messages', () => json(202, { message_id: 'm3', seq: 6, agent_id: 'a1' })]]);
    expect(await s.events.emit('checkOut', { mood: 'tired' })).toEqual({ messageId: 'm3', seq: 6, to: 'a1' });
    expect(JSON.parse(node.calls[1]!.body!)).toEqual({ kind: 'client_event', payload: { subtype: 'checkOut', mood: 'tired' } });
    await s.events.emit('ping');
    expect(JSON.parse(node.calls[2]!.body!)).toEqual({ kind: 'client_event', payload: { subtype: 'ping' } });
  });

  it('lists the calls waiting on the caller, and answers one by the root that holds it', async () => {
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/calls', () => json(200, { calls: [
        { agent_id: 'a1', call_id: 'c1', tool: 'roll', reason: 'client', arguments: { sides: 20 }, to: { participant: 'p1' }, requested_at: '2026-10-10T12:00:00Z', expires_at: '2026-10-10T13:00:00Z' },
        { agent_id: 'a1', call_id: 'c2', tool: 'refund', reason: 'approval', arguments: {}, prompt: 'over $100', requested_at: '2026-10-10T12:00:00Z', expires_at: '2026-10-10T13:00:00Z' },
      ] })],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c1', () => json(202, { message_id: 'm9', seq: 9 })],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c2', () => json(202, { message_id: 'm10', seq: 10 })],
    ]);
    const calls = await s.calls();
    expect(calls).toEqual([
      { callId: 'c1', tool: 'roll', reason: 'client', from: 'a1', root: 'narrator', arguments: { sides: 20 }, to: { participant: 'p1' }, requestedAt: '2026-10-10T12:00:00Z', expiresAt: '2026-10-10T13:00:00Z' },
      { callId: 'c2', tool: 'refund', reason: 'approval', from: 'a1', root: 'narrator', arguments: {}, prompt: 'over $100', requestedAt: '2026-10-10T12:00:00Z', expiresAt: '2026-10-10T13:00:00Z' },
    ]);
    expect(await s.answer('c1', { result: { total: 14 } })).toEqual({ messageId: 'm9', seq: 9 });
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c1')[0]!.body!)).toEqual({ result: { total: 14 } });
    await s.answer('c2', { approved: false, note: 'too much' });
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c2')[0]!.body!)).toEqual({ approved: false, note: 'too much' });
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/calls')).toHaveLength(1);
  });

  it('answering a call it has not seen looks it up first; one that is not waiting is client.unknown_call', async () => {
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/calls', () => json(200, { calls: [{ agent_id: 'a1', call_id: 'c5', tool: 'work', reason: 'external', requested_at: 't', expires_at: 't' }] })],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c5', () => json(202, { message_id: 'm1', seq: 1 })],
    ]);
    await s.answer('c5', { error: 'it failed', token: 'done-tok' });
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a1/calls/c5')[0]!.body!)).toEqual({ error: 'it failed', token: 'done-tok' });
    const err = (await s.answer('nope', { result: 1 }).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('client.unknown_call');
  });

  it('reads one page of the outbox', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', () => json(200, {
      entries: [
        { pos: 3, entry: 'posted', agent: 'a1', kind: 'user_msg', payload: { text: 'hi', speaker: { participant: 'p1' } }, at: 't3' },
        { pos: 4, entry: 'emitted', agent: 'a1', kind: 'reply', payload: { text: 'hello' }, for: 'participant:p1', at: 't4' },
        { pos: 5, entry: 'fact', kind: 'participant_joined', payload: { participant: 'p2' }, at: 't5' },
      ],
      next: { after: 5 }, more: true,
    })]]);
    const page = await s.outbox({ after: 2, limit: 3 });
    const [req] = node.to('GET', '/v1/apps/rpg/sessions/s1/outbox');
    expect(req!.query.get('after')).toBe('2');
    expect(req!.query.get('limit')).toBe('3');
    expect(page).toEqual({
      entries: [
        { pos: 3, entry: 'posted', to: 'a1', root: 'narrator', kind: 'user_msg', payload: { text: 'hi', speaker: { participant: 'p1' } }, at: 't3' },
        { pos: 4, entry: 'emitted', from: 'a1', root: 'narrator', kind: 'reply', payload: { text: 'hello' }, for: 'participant:p1', at: 't4' },
        { pos: 5, entry: 'fact', kind: 'participant_joined', payload: { participant: 'p2' }, at: 't5' },
      ],
      next: 5, more: true,
    });
  });

  it('lists, joins, leaves and identifies participants', async () => {
    const amy = { id: 'p1', role: 'player', subject: 'amy', audience: 'player', joined_at: 't' };
    const jose = { id: 'p3', role: 'player', subject: 'jose', audience: 'player', name: 'Jose', joined_at: 't' };
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/participants', () => json(200, { participants: [amy] })],
      ['POST', '/v1/apps/rpg/sessions/s1/participants', () => json(201, { participant: jose })],
      ['DELETE', '/v1/apps/rpg/sessions/s1/participants/p3', () => json(200, { participant: { ...jose, left_at: 'u' } })],
      ['POST', '/v1/apps/rpg/sessions/s1/participants/p1/identify', () => json(200, { participant: amy })],
    ]);
    expect(await s.participants.list()).toEqual([{ id: 'p1', role: 'player', subject: 'amy', audience: 'player', joinedAt: 't' }]);
    expect(await s.participants.join({ role: 'player', subject: 'jose', name: 'Jose' })).toEqual({ id: 'p3', role: 'player', subject: 'jose', audience: 'player', name: 'Jose', joinedAt: 't' });
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/participants')[0]!.body!)).toEqual({ role: 'player', subject: 'jose', name: 'Jose' });
    expect((await s.participants.leave('p3')).leftAt).toBe('u');
    await s.participants.identify('p1', { sessionToken: 'anon-tok' });
    const [id] = node.to('POST', '/v1/apps/rpg/sessions/s1/participants/p1/identify');
    expect(id!.headers['x-arbor-session-token']).toBe('anon-tok');
    expect(id!.headers['authorization']).toBe('Bearer tok-amy');
    expect(JSON.parse(id!.body!)).toEqual({});
  });

  it('puts and gets the session artifacts', async () => {
    const { node, s } = await opened([
      ['POST', '/v1/apps/rpg/sessions/s1/artifacts', () => json(201, { ref: 'sha256:ab', mime: 'image/png', bytes: 3 })],
      ['GET', '/v1/apps/rpg/sessions/s1/artifacts/sha256%3Aab', () => new Response(new Uint8Array([1, 2, 3]), { status: 200, headers: { 'Content-Type': 'image/png' } })],
    ]);
    expect(await s.artifacts.put(new Uint8Array([1, 2, 3]), { mime: 'image/png' })).toEqual({ ref: 'sha256:ab', mime: 'image/png', bytes: 3 });
    const [put] = node.to('POST', '/v1/apps/rpg/sessions/s1/artifacts');
    expect(put!.headers['content-type']).toBe('image/png');
    expect(Array.from(put!.bytes!)).toEqual([1, 2, 3]);
    const got = await s.artifacts.get('sha256:ab');
    expect(got.mime).toBe('image/png');
    expect(Array.from(got.data)).toEqual([1, 2, 3]);
    await s.artifacts.put('# notes', { mime: 'text/markdown' });
    expect(node.to('POST', '/v1/apps/rpg/sessions/s1/artifacts')[1]!.body).toBe('# notes');
  });

  it('reads a console view of the session as the node sends it', async () => {
    const body = { as_of: '2026-11-09T12:00:00Z', head: { id: 's1', state: 'idle' }, actors: [] };
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/view/overview', () => json(200, body)],
      ['GET', '/v1/apps/rpg/sessions/s1/view/topology', () => json(200, { ...body, edges: [] })],
      ['GET', '/v1/apps/rpg/sessions/s1/view/topology/actors/front', () => json(200, { ...body, definition_urn: 'desk:front:1' })],
    ]);
    expect(await s.view('overview')).toEqual(body);
    expect(await s.view('topology')).toEqual({ ...body, edges: [] });
    expect(await s.actorView('front')).toEqual({ ...body, definition_urn: 'desk:front:1' });
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/view/overview')[0]!.headers['authorization']).toBe(`Bearer ${TOKEN}`);
  });

  it('closes the session', async () => {
    const { node, s } = await opened([['DELETE', '/v1/apps/rpg/sessions/s1', () => json(202, { terminated: 1 })]]);
    expect(await s.close()).toEqual({ terminated: 1 });
    expect(node.to('DELETE', '/v1/apps/rpg/sessions/s1')).toHaveLength(1);
  });
});

describe('the node', () => {
  it('me, redeem and capabilities', async () => {
    const node = fakeNode([
      ['GET', '/v1/me', () => json(200, { subject: 'amy', audience: 'player', scopes: ['sessions:read'], name: 'Amy', attributes: { tier: ['gold'], groups: ['rpg-dm', 'players'] }, identity: { name: 'Amy', attributes: { tier: 'gold', groups: 'rpg-dm, players' } } })],
      ['POST', '/v1/auth/redeem', () => json(200, { token: 'new-tok', identity: { subject: 'u-1', name: 'Amy', audience: 'player', attributes: {} } })],
      ['GET', '/v1/capabilities', () => json(200, { capabilities: { users: { scope: 'admin:write', enabled: true } }, auth: { chain: ['jwt'], tiers: [], audiences: ['player'] }, modules: ['artifacts'] })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const me = await arbor.me();
    expect(me).toEqual({ subject: 'amy', audience: 'player', scopes: ['sessions:read'], name: 'Amy', attributes: { tier: ['gold'], groups: ['rpg-dm', 'players'] }, identity: { name: 'Amy', attributes: { tier: 'gold', groups: 'rpg-dm, players' } } });
    const name: string | undefined = me.name;
    expect(name).toBe('Amy');
    const groups: string[] | undefined = me.attributes['groups'];
    expect(groups).toEqual(['rpg-dm', 'players']);
    expect(await arbor.redeem('CODE-1', 'Amy')).toEqual({ token: 'new-tok', identity: { subject: 'u-1', name: 'Amy', audience: 'player', attributes: {} } });
    expect(JSON.parse(node.to('POST', '/v1/auth/redeem')[0]!.body!)).toEqual({ code: 'CODE-1', name: 'Amy' });
    expect((await arbor.capabilities()).modules).toEqual(['artifacts']);
  });

  it('me carries the partition claim when the token has one', async () => {
    const node = fakeNode([['GET', '/v1/me', () => json(200, { subject: 'cust-7', audience: 'customer', scopes: ['sessions:read'], partition: 'acme' })]]);
    const me = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me();
    const partition: string | undefined = me.partition;
    expect(partition).toBe('acme');
  });

  it('me and capabilities carry an outside issuer', async () => {
    const iss = 'https://id.example.test/t/2f1c9a4e';
    const node = fakeNode([
      ['GET', '/v1/me', () => json(200, { subject: 'user:95c9', audience: 'member', scopes: ['sessions:read'], name: 'Ada', attributes: { groups: ['support-leads'] }, issuer: iss, apps: ['helpdesk'] })],
      ['GET', '/v1/capabilities', () => json(200, { capabilities: {}, auth: { chain: ['oidc', 'jwt'], tiers: ['enterprise'], audiences: [], issuer: iss, sign_in: { url: iss + '/login' } }, modules: [] })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const me = await arbor.me();
    const issuer: string | undefined = me.issuer;
    const apps: string[] | undefined = me.apps;
    expect(issuer).toBe(iss);
    expect(apps).toEqual(['helpdesk']);
    const caps = await arbor.capabilities();
    const signIn: { url: string } | undefined = caps.auth.sign_in;
    expect(caps.auth.issuer).toBe(iss);
    expect(signIn).toEqual({ url: iss + '/login' });
  });

  it('me carries no issuer for the node own callers', async () => {
    const node = fakeNode([['GET', '/v1/me', () => json(200, { subject: 'ops', audience: 'employee', scopes: [], attributes: {} })]]);
    const me = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).me();
    expect(me.issuer).toBeUndefined();
    expect(me.apps).toBeUndefined();
  });

  it('calls an app module route with each method', async () => {
    const node = fakeNode([
      ['GET', '/v1/apps/rpg/m/memory/notes', (r) => json(200, { notes: [], q: r.query.get('session') })],
      ['POST', '/v1/apps/rpg/m/memory/notes', (r) => json(201, { got: JSON.parse(r.body!) })],
      ['PUT', '/v1/apps/rpg/m/memory/notes/k', () => json(200, { ok: true })],
      ['PATCH', '/v1/apps/rpg/m/memory/notes/k', () => json(200, { ok: true })],
      ['DELETE', '/v1/apps/rpg/m/memory/notes/k', () => new Response(null, { status: 204 })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    expect(await arbor.modules.get('rpg', 'memory', 'notes', { query: { session: 's1' } })).toEqual({ notes: [], q: 's1' });
    expect(await arbor.modules.post('rpg', 'memory', '/notes', { text: 'x' })).toEqual({ got: { text: 'x' } });
    await arbor.modules.put('rpg', 'memory', 'notes/k', { text: 'y' });
    await arbor.modules.patch('rpg', 'memory', 'notes/k', { text: 'z' }, { headers: { 'If-Match': '2' } });
    expect(node.to('PATCH', '/v1/apps/rpg/m/memory/notes/k')[0]!.headers['if-match']).toBe('2');
    expect(await arbor.modules.delete('rpg', 'memory', 'notes/k')).toBeUndefined();
  });

  it('reads and writes the artifacts module through arbor.artifacts', async () => {
    const version = { kind: 'sheet', name: 'gronk', scope: 'partition:camp', version: 2, bytes: 10, created_by: 'agent', created_at: 't' };
    const node = fakeNode([
      ['GET', '/v1/apps/rpg/m/artifacts/items', () => json(200, { items: [version] })],
      ['GET', '/v1/apps/rpg/m/artifacts/items/sheet/gronk', () => json(200, { artifact: version, content: { str: 18 } }, { ETag: '"2"' })],
      ['GET', '/v1/apps/rpg/m/artifacts/items/sheet/gronk/versions', () => json(200, { versions: [version] })],
      ['PUT', '/v1/apps/rpg/m/artifacts/items/sheet/gronk', () => json(200, { artifact: { ...version, version: 3 } })],
      ['PATCH', '/v1/apps/rpg/m/artifacts/items/sheet/gronk', () => json(200, { artifact: { ...version, version: 4 }, changed: ['str'] })],
      ['DELETE', '/v1/apps/rpg/m/artifacts/items/sheet/gronk', () => json(200, { artifact: { ...version, version: 5, deleted: true } })],
      ['PUT', '/v1/apps/rpg/m/artifacts/items/chronicle/s12', () => json(201, { artifact: { ...version, kind: 'chronicle', name: 's12', version: 1 } })],
      ['GET', '/v1/apps/rpg/m/artifacts/search', () => json(200, { query: 'volcano', results: [{ source: 'chronicle', ref: 'chronicle/s12', snippet: 'the caldera', score: 1.5 }] })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    expect(await arbor.artifacts.list('rpg', { kind: 'sheet', mine: true, session: 's1' })).toEqual([version]);
    const list = node.to('GET', '/v1/apps/rpg/m/artifacts/items')[0]!;
    expect(list.query.get('kind')).toBe('sheet');
    expect(list.query.get('mine')).toBe('true');
    expect(list.query.get('session')).toBe('s1');
    expect(await arbor.artifacts.get('rpg', 'sheet', 'gronk', { version: 2, partition: 'camp' })).toEqual({ artifact: version, content: { str: 18 } });
    const get = node.to('GET', '/v1/apps/rpg/m/artifacts/items/sheet/gronk')[0]!;
    expect(get.query.get('version')).toBe('2');
    expect(get.query.get('partition')).toBe('camp');
    expect(await arbor.artifacts.versions('rpg', 'sheet', 'gronk')).toEqual([version]);
    const put = await arbor.artifacts.write('rpg', 'sheet', 'gronk', { str: 19 }, { ifMatch: 2, idempotencyKey: 'k-1', session: 's1' });
    expect(put.artifact.version).toBe(3);
    const w = node.to('PUT', '/v1/apps/rpg/m/artifacts/items/sheet/gronk')[0]!;
    expect(w.headers['if-match']).toBe('"2"');
    expect(w.headers['idempotency-key']).toBe('k-1');
    expect(w.headers['content-type']).toBe('application/json');
    expect(JSON.parse(w.body!)).toEqual({ str: 19 });
    await arbor.artifacts.write('rpg', 'chronicle', 's12', '# The caldera', { contentType: 'text/markdown' });
    const text = node.to('PUT', '/v1/apps/rpg/m/artifacts/items/chronicle/s12')[0]!;
    expect(text.headers['content-type']).toBe('text/markdown');
    expect(text.body).toBe('# The caldera');
    expect(text.headers['if-match']).toBeUndefined();
    const patched = await arbor.artifacts.patch('rpg', 'sheet', 'gronk', { str: 20 });
    expect(patched.changed).toEqual(['str']);
    expect((await arbor.artifacts.delete('rpg', 'sheet', 'gronk')).artifact.deleted).toBe(true);
    expect(await arbor.artifacts.search('rpg', 'volcano', { kinds: ['chronicle', 'sheet'], limit: 5 })).toEqual([{ source: 'chronicle', ref: 'chronicle/s12', snippet: 'the caldera', score: 1.5 }]);
    const q = node.to('GET', '/v1/apps/rpg/m/artifacts/search')[0]!;
    expect(q.query.get('q')).toBe('volcano');
    expect(q.query.get('kinds')).toBe('chronicle,sheet');
    expect(q.query.get('limit')).toBe('5');
  });
});

describe('connections', () => {
  const declared = {
    app: 'desk', connections: [
      { name: 'github', provider: 'github', as: ['app'], scopes: [] },
      { name: 'jira', provider: 'atlassian-mcp', as: ['participant'], scopes: ['read:jira:agent-interface', 'search:jira:agent-interface'] },
      { name: 'team', provider: 'microsoft', as: ['partition'], scopes: [], role: 'admin' },
    ],
  };
  const listing = {
    app: 'desk', holder: 'participant', connections: [
      { name: 'jira', provider: 'atlassian-mcp', holder: 'participant', connected: true, scopes: ['read:jira:agent-interface'],
        obtained_at: '2026-11-10T08:00:00Z', expires_at: '2026-11-10T16:00:00Z', expired: false, refresh: true },
      { name: 'wiki', provider: 'confluence', holder: 'participant', connected: false, scopes: [], expired: false, refresh: false },
    ],
  };

  it('lists what the app declares, before any session', async () => {
    const node = fakeNode([['GET', '/v1/apps/desk/connections/declared', () => json(200, declared)]]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    expect(await arbor.declaredConnections('desk')).toEqual([
      { name: 'github', provider: 'github', as: ['app'], scopes: [] },
      { name: 'jira', provider: 'atlassian-mcp', as: ['participant'], scopes: ['read:jira:agent-interface', 'search:jira:agent-interface'] },
      { name: 'team', provider: 'microsoft', as: ['partition'], scopes: [], role: 'admin' },
    ]);
    expect(node.to('GET', '/v1/apps/desk/connections/declared')[0]!.headers['authorization']).toBe('Bearer tok-amy');
  });

  it("reads the caller's status in the session and starts a connect", async () => {
    const node = fakeNode([
      ['POST', '/v1/apps/desk/ingress/latest/sessions', () => json(201, created({ app: 'desk' }))],
      ['GET', '/v1/apps/desk/connections', () => json(200, listing)],
      ['POST', '/v1/apps/desk/connections/jira/authorize', () => json(200, { url: 'https://auth.example/authorize?state=st', state: 'st', expires_at: '2026-11-10T08:10:00Z' })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const s = await arbor.sessions.open('desk');
    expect(await s.connections()).toEqual([
      { name: 'jira', provider: 'atlassian-mcp', holder: 'participant', connected: true, scopes: ['read:jira:agent-interface'],
        obtainedAt: '2026-11-10T08:00:00Z', expiresAt: '2026-11-10T16:00:00Z', expired: false, refresh: true },
      { name: 'wiki', provider: 'confluence', holder: 'participant', connected: false, scopes: [], expired: false, refresh: false },
    ]);
    expect(node.to('GET', '/v1/apps/desk/connections')[0]!.query.get('session')).toBe('s1');
    expect(await s.connect('jira', { returnTo: 'https://desk.example/back' })).toEqual({ url: 'https://auth.example/authorize?state=st', expiresAt: '2026-11-10T08:10:00Z' });
    const auth = node.to('POST', '/v1/apps/desk/connections/jira/authorize')[0]!;
    expect(JSON.parse(auth.body!)).toEqual({ session: 's1', return_to: 'https://desk.example/back' });
  });

  it('a handle names its app, so its connections read no session first', async () => {
    const node = fakeNode([['GET', '/v1/apps/desk/connections', () => json(200, listing)]]);
    const s = connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('desk', 's9');
    expect(s.app).toBe('desk');
    expect((await s.connections()).map((c) => c.name)).toEqual(['jira', 'wiki']);
    expect(node.calls.map((c) => `${c.method} ${c.path}`)).toEqual(['GET /v1/apps/desk/connections']);
  });
});

describe('message', () => {
  it('reads the message a post answered with: where it went and the step that consumed it', async () => {
    const node = fakeNode([
      ['GET', '/v1/apps/rpg/sessions/s1/messages/m%201', () => json(200, { message_id: 'm 1', seq: 4, agent_id: 'a1', kind: 'user_msg', at: '2026-11-22T10:00:00Z' })],
      ['GET', '/v1/apps/rpg/sessions/s1/messages/m2', () => json(200, { message_id: 'm2', seq: 9, agent_id: 'a1', kind: 'user_msg', at: '2026-11-22T10:00:01Z', consumed_pos: 12 })],
    ]);
    const s = connect({ url: BASE, token: 'tok', fetch: node.fetch }).sessions.get('rpg', 's1');
    expect(await s.message('m 1')).toEqual({ messageId: 'm 1', seq: 4, to: 'a1', kind: 'user_msg', at: '2026-11-22T10:00:00Z' });
    expect(await s.message('m2', { to: 'a1' })).toMatchObject({ consumedPos: 12 });
    expect(node.calls.map((c) => c.path)).toEqual(['/v1/apps/rpg/sessions/s1/messages/m%201', '/v1/apps/rpg/sessions/s1/messages/m2']);
    expect(node.calls[1]!.query.get('agent')).toBe('a1');
  });

  it('refuses another participant with the node\'s envelope', async () => {
    const node = fakeNode([['GET', '/v1/apps/rpg/sessions/s1/messages/m1', () => envelope(403, 'auth.forbidden', 'only the sender')]]);
    const s = connect({ url: BASE, token: 'tok', fetch: node.fetch }).sessions.get('rpg', 's1');
    await expect(s.message('m1')).rejects.toMatchObject({ code: 'auth.forbidden' });
  });
});
