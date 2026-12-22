import { describe, expect, it } from 'vitest';
import { ArborError, connect } from '../src/index.js';
import { BASE, envelope, fakeNode, json } from './fake';

const TOKEN = 'tok-amy';

describe('partitions', () => {
  it('a post that seated the caller in the running session carries joined, and the handle is theirs; an instanced root carries instance', async () => {
    const node = fakeNode([['POST', '/v1/apps/cobuild/ingress/latest/partitions/proj-1/roots/aide/messages', () => json(202, {
      session_id: 's1', opened: false, app: 'cobuild', release: '1.0.0', partition: 'proj-1', partition_mode: 'one', message_id: 'm1', seq: 7, agent_id: 'a9',
      joined: { id: 'p2', role: 'player', subject: 'bo', audience: 'customer', joined_at: '2026-11-21T01:00:00Z' },
      instance: { key: 'p2', created: true },
    })]]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const res = await arbor.partitions.send('cobuild', 'proj-1', 'hi', { root: 'aide' });
    expect(res.opened).toBe(false);
    expect(res.joined?.id).toBe('p2');
    expect(res.joined?.role).toBe('player');
    expect(res.session.me?.id).toBe('p2');
    expect(res.instance).toEqual({ key: 'p2', created: true });
    expect(res.posted).toEqual({ messageId: 'm1', seq: 7, to: 'a9' });
  });

  it('a post to a singleton root by a seated caller carries neither joined nor instance', async () => {
    const node = fakeNode([['POST', '/v1/apps/cobuild/ingress/latest/partitions/proj-1/roots/table/messages', () => json(202, {
      session_id: 's1', opened: false, app: 'cobuild', release: '1.0.0', partition: 'proj-1', partition_mode: 'one', message_id: 'm2', seq: 8, agent_id: 'a1',
    })]]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch });
    const res = await arbor.partitions.send('cobuild', 'proj-1', 'hi', { root: 'table' });
    expect(res).not.toHaveProperty('joined');
    expect(res).not.toHaveProperty('instance');
  });

  it('sends to a partition: the post opens a session and the handle holds it', async () => {
    const node = fakeNode([
      ['POST', '/v1/apps/support/ingress/prod/partitions/acme/roots/web/messages', () => json(201, {
        session_id: 's1', opened: true, app: 'support', release: '1.0.0', revision: 2, ingress: 'prod', partition: 'acme', partition_mode: 'one',
        roots: { front: 'a1' }, participants: [{ id: 'p1', role: 'customer', subject: 'amy', audience: 'customer', joined_at: '2026-10-11T12:00:00Z' }],
        message_id: 'm1', seq: 4, agent_id: 'a1',
      })],
      ['POST', '/v1/apps/support/sessions/s1/roots/front/messages', () => json(202, { message_id: 'm2', seq: 5, agent_id: 'a1' })],
    ]);
    const arbor = connect({ url: BASE, token: TOKEN, fetch: node.fetch, contract: 'c1' });
    const res = await arbor.partitions.send('support', 'acme', 'hello', { artifacts: ['blob-1'], inputs: { tier: 'gold' }, labels: { k: 'v' }, ingress: 'prod', root: 'web' });
    const [req] = node.to('POST', '/v1/apps/support/ingress/prod/partitions/acme/roots/web/messages');
    expect(req!.headers['authorization']).toBe('Bearer tok-amy');
    expect(req!.headers['x-arbor-contract']).toBe('c1');
    expect(JSON.parse(req!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'hello', artifacts: ['blob-1'] }, params: { tier: 'gold' }, labels: { k: 'v' } });
    expect(res.opened).toBe(true);
    expect(res.session.ingress).toBe('prod');
    expect(res.session).not.toHaveProperty('gateway');
    expect(res.partition).toBe('acme');
    expect(res.mode).toBe('one');
    expect(res.posted).toEqual({ messageId: 'm1', seq: 4, to: 'a1' });
    expect(res.session.id).toBe('s1');
    expect(res.session.app).toBe('support');
    expect(res.session.roots).toEqual({ front: 'a1' });
    expect(res.session.me?.role).toBe('customer');
    await res.session.send('again');
    expect(node.to('POST', '/v1/apps/support/sessions/s1/roots/front/messages')).toHaveLength(1);
  });

  it('a post that reached the running session opened nothing; the key is a path segment', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/acme.eu%3A42/roots/desk/messages', () => json(202, {
      session_id: 's1', opened: false, app: 'support', release: '1.0.0', partition: 'acme.eu:42', partition_mode: 'once', message_id: 'm3', seq: 9, agent_id: 'a1',
    })]]);
    const res = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'acme.eu:42', 'more', { root: 'desk' });
    expect(JSON.parse(node.calls[0]!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'more' } });
    expect(res.opened).toBe(false);
    expect(res.session.id).toBe('s1');
    expect(res.session.roots).toEqual({});
  });

  it('a once partition that ended is an ArborError naming the session', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/order-7/roots/desk/messages', () => envelope(409, 'conflict.partition_closed', 'runs once',
      { details: [{ field: 'session_id', code: 'closed', message: 'the partition\'s one session', value: 's0' }] })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'order-7', 'x', { root: 'desk' }).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.hasCode('conflict.partition_closed')).toBe(true);
    expect(err.details[0]?.value).toBe('s0');
  });

  it('a post that reached a successor names the session it continues', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/acme/roots/desk/messages', () => json(202, {
      session_id: 's2', opened: false, app: 'support', release: '1.0.0', partition: 'acme', partition_mode: 'one', predecessor: 's1', message_id: 'm4', seq: 2, agent_id: 'a2',
    })]]);
    const res = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'acme', 'next chapter', { root: 'desk' });
    expect(res.session.id).toBe('s2');
    expect(res.predecessor).toBe('s1');
  });

  it('a partition held for a successor is a retryable ArborError naming the session it continues', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/acme/roots/desk/messages', () => envelope(409, 'conflict.partition_continuing', 'continuing',
      { retryable: true, details: [{ field: 'session_id', code: 'continuing', message: 'the session the successor continues', value: 's1' }] })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'acme', 'x', { root: 'desk' }).catch((e: unknown) => e)) as ArborError;
    expect(err.hasCode('conflict.partition_continuing')).toBe(true);
    expect(err.retryable).toBe(true);
    expect(err.details[0]?.value).toBe('s1');
  });

  it('reads a partition\'s state: its running session, the revision it runs and the roots it exposes', async () => {
    const node = fakeNode([['GET', '/v1/apps/support/partitions/acme', () => json(200, {
      app: 'support', partition: 'acme', mode: 'one', running_session: 's1', running_revision: 3, roots: ['a'], sessions: 3, ended: 2,
    })]]);
    const st = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.get('support', 'acme');
    expect(st).toEqual({ app: 'support', partition: 'acme', mode: 'one', runningSession: 's1', runningRevision: 3, roots: ['a'], sessions: 3, ended: 2 });
  });

  it('a post to a root the running session\'s revision lacks is an ArborError naming both', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/acme/roots/b/messages', () => envelope(409, 'conflict.partition_root', 'r3 has no root b',
      { details: [{ field: 'revision', code: 'running', message: 'the revision', value: 'r3' }, { field: 'root', code: 'not_defined', message: 'the root', value: 'b' }] })]]);
    const err = (await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'acme', 'x', { root: 'b' }).catch((e: unknown) => e)) as ArborError;
    expect(err.hasCode('conflict.partition_root')).toBe(true);
    expect(err.retryable).toBe(false);
    expect(err.details.map((d) => d.value)).toEqual(['r3', 'b']);
  });

  it('a session read carries its partition and mode', async () => {
    const node = fakeNode([['GET', '/v1/apps/support/sessions/s1', () => json(200, {
      session: { id: 's1', app: 'support', status: 'running', created_at: '2026-10-11T12:00:00Z', partition: 'acme', partition_mode: 'one',
        labels: { 'arbor.ingress': 'prod' } },
    })]]);
    const view = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('support', 's1').describe();
    expect(view.ingress).toBe('prod');
    expect(view).not.toHaveProperty('gateway');
    expect(view.partition).toBe('acme');
    expect(view.partitionMode).toBe('one');
    expect(view.successor).toBeUndefined();
  });

  it('a session read carries its successor and predecessor', async () => {
    const node = fakeNode([['GET', '/v1/apps/support/sessions/s2', () => json(200, {
      session: { id: 's2', app: 'support', status: 'closed', created_at: '2026-10-11T12:00:00Z', partition: 'acme', partition_mode: 'one', successor: 's3', predecessor: 's1' },
    })]]);
    const view = await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.get('support', 's2').describe();
    expect(view.successor).toBe('s3');
    expect(view.predecessor).toBe('s1');
  });

  it('an open takes the session\'s steps cap', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/sessions', () => json(201, { session_id: 's1', app: 'support', release: '1.0.0', roots: {} })]]);
    await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).sessions.open('support', { steps: { cap: 200, grace: 20 } });
    expect(JSON.parse(node.calls[0]!.body!)).toEqual({ steps: { cap: 200, grace: 20 } });
  });

  it('a partition post that opens takes the session\'s steps cap', async () => {
    const node = fakeNode([['POST', '/v1/apps/support/ingress/latest/partitions/acme/roots/web/messages', () => json(201, { session_id: 's1', app: 'support', release: '1.0.0', roots: {}, opened: true, partition: 'acme', agent_id: 'a1', message_id: 'm1', seq: 1 })]]);
    await connect({ url: BASE, token: TOKEN, fetch: node.fetch }).partitions.send('support', 'acme', 'hello', { root: 'web', steps: { cap: 200, grace: 20 } });
    expect(JSON.parse(node.calls[0]!.body!)).toEqual({ kind: 'user_msg', payload: { text: 'hello' }, steps: { cap: 200, grace: 20 } });
  });
});
