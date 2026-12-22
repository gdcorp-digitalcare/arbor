import { afterEach, describe, expect, it, vi } from 'vitest';
import { ArborError, connect } from '../src/index.js';
import { BASE, envelope, fakeNode, json, type Recorded, type Route } from './fake';

const TOKEN = 'tok-amy';
const MESSAGES = '/v1/apps/support/sessions/s1/roots/front/messages';
const OPEN = '/v1/apps/support/ingress/latest/sessions';
const PARTITION = '/v1/apps/support/ingress/latest/partitions/acme/roots/web/messages';
const ITEM = '/v1/apps/support/m/artifacts/items/lore/mill';

/**
 * A node that keeps the first write of every key it is sent and answers a
 * key again with that write, marked repeated: what the node's door does.
 * `lose` says how many attempts' replies are lost, the first one applying:
 * the connection drops (fetch rejects), or the node answers a 503.
 */
function keyedNode(lose: { network?: number; unavailable?: number } = {}, extra: Route[] = []) {
  const applied = new Map<string, { n: number }>();
  let n = 0;
  let net = lose.network ?? 0;
  let unavail = lose.unavailable ?? 0;
  const apply = (req: Recorded, make: (n: number, repeated: boolean) => Response): Response => {
    const key = req.headers['idempotency-key'];
    let first = true;
    if (key) {
      const seen = applied.get(key);
      if (seen) { first = false; n = seen.n; } else { n++; applied.set(key, { n }); }
    } else {
      n++;
    }
    if (net > 0) { net--; throw new TypeError('fetch failed'); }
    if (unavail > 0) { unavail--; return envelope(503, 'unavailable.store', 'the store did not answer', { retryable: true }); }
    return make(n, !first);
  };
  const node = fakeNode([
    ['POST', MESSAGES, (req) => apply(req, (k, rep) => json(202, { message_id: `key:${k}`, seq: 10 + k, agent_id: 'a1', ...(rep ? { repeated: true } : {}) }))],
    ['POST', OPEN, (req) => apply(req, (k, rep) => json(rep ? 200 : 201, { session_id: `s${k}`, app: 'support', roots: { front: 'a1' }, external_id: `key:${req.headers['idempotency-key']}` }))],
    ['POST', PARTITION, (req) => apply(req, (k, rep) => json(201, { session_id: `s${k}`, opened: true, app: 'support', partition: 'acme', message_id: `key:${k}`, seq: 4, agent_id: 'a1', ...(rep ? { repeated: true } : {}) }))],
    ['PUT', ITEM, (req) => apply(req, (k) => json(200, { artifact: { name: 'mill', version: k } }))],
    ...extra,
  ]);
  return { node, writes: () => n, keys: (path: string, method = 'POST') => node.to(method, path).map((c) => c.headers['idempotency-key']) };
}

function client(node: ReturnType<typeof fakeNode>, slept: number[] = []) {
  return connect({ url: BASE, token: TOKEN, fetch: node.fetch, sleep: async (ms) => { slept.push(ms); } });
}

describe('a write the client may repeat', () => {
  it('a send mints one key per call, and another call another', async () => {
    const { node, keys } = keyedNode();
    const s = client(node).sessions.get('support', 's1');
    const a = await s.send('hi', { root: 'front' });
    const b = await s.send('hi', { root: 'front' });
    const [k1, k2] = keys(MESSAGES);
    expect(k1).toMatch(/^[\x21-\x7e]{1,256}$/);
    expect(k2).toMatch(/^[\x21-\x7e]{1,256}$/);
    expect(k1).not.toBe(k2);
    expect(a.messageId).not.toBe(b.messageId);
    expect(a.repeated).toBeUndefined();
  });

  it('a key of the caller is the one sent, again and again', async () => {
    const { node, keys } = keyedNode({ network: 1 });
    const s = client(node).sessions.get('support', 's1');
    const posted = await s.send('hi', { root: 'front', idempotencyKey: 'mine-1' });
    expect(keys(MESSAGES)).toEqual(['mine-1', 'mine-1']);
    expect(posted.repeated).toBe(true);
  });

  it('a send whose reply was lost is repeated under the same key and lands once', async () => {
    const slept: number[] = [];
    const { node, keys, writes } = keyedNode({ network: 1 });
    const s = client(node, slept).sessions.get('support', 's1');
    const posted = await s.send('hi', { root: 'front' });
    const sent = keys(MESSAGES);
    expect(sent).toHaveLength(2);
    expect(sent[0]).toBeTruthy();
    expect(sent[1]).toBe(sent[0]);
    expect(writes()).toBe(1);
    expect(posted).toEqual({ messageId: 'key:1', seq: 11, to: 'a1', repeated: true });
    expect(slept).toHaveLength(1);
    expect(slept[0]).toBeGreaterThan(0);
  });

  it('a 5xx envelope is repeated, a refusal is not', async () => {
    const { node, keys } = keyedNode({ unavailable: 2 });
    const s = client(node).sessions.get('support', 's1');
    const posted = await s.send('hi', { root: 'front' });
    expect(keys(MESSAGES)).toHaveLength(3);
    expect(new Set(keys(MESSAGES)).size).toBe(1);
    expect(posted.repeated).toBe(true);

    for (const [status, code] of [[400, 'req.invalid.params'], [403, 'auth.forbidden'], [404, 'not_found.session'], [409, 'conflict.idempotency_key'], [409, 'conflict.session_closing'], [429, 'limit.rate']] as const) {
      const refused = fakeNode([['POST', MESSAGES, () => envelope(status, code, 'refused')]]);
      const slept: number[] = [];
      const err = (await client(refused, slept).sessions.get('support', 's1').send('hi', { root: 'front' }).catch((e: unknown) => e)) as ArborError;
      expect(err.code).toBe(code);
      expect(refused.calls, code).toHaveLength(1);
      expect(slept).toHaveLength(0);
      expect(err.key, 'a refusal proves nothing applied: nothing to repeat').toBeUndefined();
      expect(err.retry).toBeUndefined();
    }
  });

  it('gives up after three attempts, with an error that is not retryable and repeats under its key', async () => {
    const slept: number[] = [];
    const { node, keys, writes } = keyedNode({ network: 3 });
    const s = client(node, slept).sessions.get('support', 's1');
    const err = (await s.send('hi', { root: 'front' }).catch((e: unknown) => e)) as ArborError<unknown>;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('client.network');
    expect(keys(MESSAGES)).toHaveLength(3);
    expect(slept).toHaveLength(2);
    expect(err.retryable, 'a bare repeat by calling the method again would mint a new key').toBe(false);
    expect(err.key).toBe(keys(MESSAGES)[0]);
    expect(typeof err.retry).toBe('function');
    expect(writes()).toBe(1);

    // the caller's loop on retryable cannot make a second message
    let loops = 0;
    for (let e: ArborError | undefined = err; e?.retryable && loops < 5; loops++) {
      e = await s.send('hi', { root: 'front' }).then(() => undefined, (x: ArborError) => x);
    }
    expect(loops).toBe(0);

    // retry() repeats under the same key and lands on the first write
    const posted = (await err.retry!()) as { messageId: string; repeated?: boolean };
    expect(posted.messageId).toBe('key:1');
    expect(posted.repeated).toBe(true);
    expect(new Set(keys(MESSAGES)).size).toBe(1);
    expect(writes()).toBe(1);
  });

  it('the obvious loop on retryable never sends a second message when the first applied and its reply was lost', async () => {
    // a node that drops the first reply of every attempt it has not seen a key for twice
    const { node, writes } = keyedNode({ network: 1 });
    const s = client(node).sessions.get('support', 's1');
    let posted;
    for (let tries = 0; tries < 5 && !posted; tries++) {
      try { posted = await s.send('hi', { root: 'front' }); } catch (e) { if (!(e instanceof ArborError) || !e.retryable) throw e; }
    }
    expect(posted).toBeDefined();
    expect(writes()).toBe(1);
  });

  it('the caller\'s own abort is not repeated', async () => {
    const { node } = keyedNode();
    const ctl = new AbortController();
    const aborting = fakeNode([['POST', MESSAGES, (req) => {
      ctl.abort();
      return Promise.reject(Object.assign(new Error('aborted'), { name: 'AbortError', signal: req.signal }));
    }]]);
    void node;
    const err = (await client(aborting).sessions.get('support', 's1').send('hi', { root: 'front', signal: ctl.signal }).catch((e: unknown) => e)) as ArborError;
    expect(aborting.calls).toHaveLength(1);
    expect(err).toBeInstanceOf(ArborError);
    expect(err.retryable).toBe(false);
    expect(err.key).toBeTruthy();
  });

  it('a timeout that is not the caller\'s abort is repeated', async () => {
    let calls = 0;
    const node = fakeNode([['POST', MESSAGES, () => {
      calls++;
      if (calls === 1) return Promise.reject(Object.assign(new Error('The operation timed out'), { name: 'TimeoutError' }));
      return json(202, { message_id: 'key:1', seq: 3, agent_id: 'a1', repeated: true });
    }]]);
    const posted = await client(node).sessions.get('support', 's1').send('hi', { root: 'front' });
    expect(posted.repeated).toBe(true);
    expect(node.calls).toHaveLength(2);
  });

  it('a client event is keyed as a message is', async () => {
    const { node, keys } = keyedNode({ network: 1 });
    const s = client(node).sessions.get('support', 's1');
    const posted = await s.events.emit('ping', { n: 1 }, { root: 'front' });
    expect(new Set(keys(MESSAGES)).size).toBe(1);
    expect(keys(MESSAGES)).toHaveLength(2);
    expect(posted.repeated).toBe(true);
  });

  it('an open sends its key and keeps the caller\'s externalId', async () => {
    const { node, keys, writes } = keyedNode({ network: 1 });
    const s = await client(node).sessions.open('support');
    expect(keys(OPEN)).toHaveLength(2);
    expect(new Set(keys(OPEN)).size).toBe(1);
    expect(writes()).toBe(1);
    expect(s.existing, 'the retry answered the session the first made: 200').toBe(true);
    const { node: n2 } = keyedNode();
    await client(n2).sessions.open('support', { externalId: 'ticket-9', idempotencyKey: 'k-9' });
    const [req] = n2.to('POST', OPEN);
    expect(JSON.parse(req!.body!).external_id).toBe('ticket-9');
    expect(req!.headers['idempotency-key']).toBe('k-9');
  });

  it('a partition send is keyed and repeated', async () => {
    const { node, keys, writes } = keyedNode({ unavailable: 1 });
    const res = await client(node).partitions.send('support', 'acme', 'hello', { root: 'web' });
    expect(keys(PARTITION)).toHaveLength(2);
    expect(new Set(keys(PARTITION)).size).toBe(1);
    expect(writes()).toBe(1);
    expect(res.posted.repeated).toBe(true);
  });

  it('an artifact write is keyed (one per call unless the caller names one) and repeated', async () => {
    const { node, keys } = keyedNode({ network: 1 });
    const arbor = client(node);
    await arbor.artifacts.write('support', 'lore', 'mill', { text: 'x' });
    expect(keys(ITEM, 'PUT')).toHaveLength(2);
    expect(new Set(keys(ITEM, 'PUT')).size).toBe(1);
    await arbor.artifacts.write('support', 'lore', 'mill', { text: 'y' }, { idempotencyKey: 'mine' });
    expect(keys(ITEM, 'PUT').at(-1)).toBe('mine');
  });

  it('a read is not keyed and not repeated', async () => {
    const node = fakeNode([['GET', '/v1/me', () => envelope(503, 'unavailable.store', 'down', { retryable: true })]]);
    await client(node).me().catch(() => undefined);
    expect(node.calls).toHaveLength(1);
    expect(node.calls[0]!.headers['idempotency-key']).toBeUndefined();
  });
});

describe('the key\'s source', () => {
  afterEach(() => { vi.unstubAllGlobals(); });

  it('with only getRandomValues the key is 32 hex characters', async () => {
    vi.stubGlobal('crypto', { getRandomValues: (a: Uint8Array) => { a.fill(171); return a; } });
    const { node, keys } = keyedNode();
    await client(node).sessions.get('support', 's1').send('hi', { root: 'front' });
    expect(keys(MESSAGES)).toEqual(['ab'.repeat(16)]);
  });

  it('with no crypto at all the write goes without a key, once, and its failure is not marked for a bare repeat', async () => {
    vi.stubGlobal('crypto', undefined);
    const { node, keys } = keyedNode({ network: 3 });
    const s = client(node).sessions.get('support', 's1');
    const err = (await s.send('hi', { root: 'front' }).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(node.calls).toHaveLength(1);
    expect(keys(MESSAGES)).toEqual([undefined]);
    expect(err.retryable, 'no key: a repeat may duplicate').toBe(false);
    expect(err.key).toBeUndefined();
    expect(err.retry).toBeUndefined();
  });
});
