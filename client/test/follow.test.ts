import { describe, expect, it } from 'vitest';
import { ArborError, connect, type Frame } from '../src/index.js';
import { BASE, collect, created, entry, envelope, fakeNode, frame, json, signal, sse, type Route } from './fake';

const TOKEN = 'tok-amy';

/**
 * A connected client on routes, its session opened, and the waits the
 * reconnect slept. The sleep is the test's: it records the wait and returns at
 * once (or runs opts.sleep), so no test waits on a timer.
 */
async function opened(routes: Route[], opts: { attempts?: number; sleep?: (ms: number, signal: AbortSignal) => Promise<void> } = {}) {
  const node = fakeNode([['POST', '/v1/apps/rpg/ingress/latest/sessions', () => json(201, created({ roots: { narrator: 'a1', dice: 'a2' } }))], ...routes]);
  const slept: number[] = [];
  const arbor = connect({
    url: BASE, token: TOKEN, fetch: node.fetch,
    sleep: async (ms, sig) => { slept.push(ms); await opts.sleep?.(ms, sig); },
    reconnect: { attempts: opts.attempts ?? 3, minDelayMs: 100, maxDelayMs: 400 },
  });
  const s = await arbor.sessions.open('rpg');
  return { node, s, slept };
}

const waiting = (pos: number, extra: Record<string, unknown> = {}) => entry(pos, {
  entry: 'emitted', agent: 'a2', kind: 'call_waiting',
  payload: { call_id: 'c1', tool: 'roll', reason: 'client', agent_id: 'a2', arguments: { sides: 6 }, to: { participant: 'p1' }, expires_at: '2026-10-10T13:00:00Z', ...extra },
});

describe('follow', () => {
  it('reads the outbox follow as typed frames', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [
      ': ping\n\n',
      entry(1, { entry: 'posted', agent: 'a1', kind: 'user_msg', payload: { text: 'I open the door' } }),
      frame('delta', { agent_id: 'a1', epoch: 3, text: 'The do' }),
      frame('delta', { agent_id: 'a1', epoch: 3, text: 'or creaks' }),
      frame('tool_progress', { agent_id: 'a2', epoch: 1, call_id: 'c0', tool: 'search', text: 'half way' }),
      entry(2, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: { text: 'The door creaks.' }, for: 'participant:p1' }),
      waiting(3),
      entry(4, { entry: 'fact', kind: 'participant_joined', payload: { participant: 'p2', role: 'player' } }),
      entry(5, { entry: 'emitted', agent: 'a1', kind: 'outcome', payload: { status: 'succeeded', end_reason: 'resolved' } }),
      entry(6, { entry: 'emitted', agent: 'a2', kind: 'call_settled', payload: { call_id: 'c1', tool: 'roll', reason: 'client', agent_id: 'a2', settled: 'answered' } }),
    ], 'hold')]]);
    const frames = await collect(s.follow(), 9);
    const [req] = node.to('GET', '/v1/apps/rpg/sessions/s1/outbox');
    expect(req!.query.get('follow')).toBe('true');
    expect(req!.query.get('after')).toBe('0');
    expect(req!.headers['accept']).toBe('text/event-stream');
    expect(req!.headers['authorization']).toBe('Bearer tok-amy');
    expect(frames).toEqual<Frame[]>([
      { type: 'posted', pos: 1, to: 'a1', root: 'narrator', kind: 'user_msg', payload: { text: 'I open the door' }, at: '2026-10-10T12:00:00Z' },
      { type: 'delta', from: 'a1', root: 'narrator', text: 'The do', reply: 'a1:3' },
      { type: 'delta', from: 'a1', root: 'narrator', text: 'or creaks', reply: 'a1:3' },
      { type: 'tool_progress', from: 'a2', root: 'dice', callId: 'c0', tool: 'search', text: 'half way' },
      { type: 'message', pos: 2, from: 'a1', root: 'narrator', kind: 'reply', payload: { text: 'The door creaks.' }, for: 'participant:p1', at: '2026-10-10T12:00:00Z' },
      { type: 'call_waiting', pos: 3, from: 'a2', root: 'dice', call: { callId: 'c1', tool: 'roll', reason: 'client', from: 'a2', root: 'dice', arguments: { sides: 6 }, to: { participant: 'p1' }, expiresAt: '2026-10-10T13:00:00Z' }, at: '2026-10-10T12:00:00Z' },
      { type: 'fact', pos: 4, kind: 'participant_joined', payload: { participant: 'p2', role: 'player' }, at: '2026-10-10T12:00:00Z' },
      { type: 'outcome', pos: 5, from: 'a1', root: 'narrator', outcome: { status: 'succeeded', end_reason: 'resolved' }, at: '2026-10-10T12:00:00Z' },
      { type: 'call_settled', pos: 6, from: 'a2', root: 'dice', callId: 'c1', tool: 'roll', reason: 'client', settled: 'answered', at: '2026-10-10T12:00:00Z' },
    ]);
  });

  it('marks an interrupted call held for approval', async () => {
    const { s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [
      waiting(3, { reason: 'approval', interrupted: true, prompt: 'roll was in flight when the node restarted' }),
    ], 'hold')]]);
    const [f] = await collect(s.follow(), 1);
    expect(f).toMatchObject({ type: 'call_waiting', call: { callId: 'c1', reason: 'approval', interrupted: true, prompt: 'roll was in flight when the node restarted' } });
  });

  it('parses frames split across chunks, multi-line data and CRLF', async () => {
    const whole = entry(7, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: { text: 'two\nlines' } });
    const { s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [
      whole.slice(0, 9), whole.slice(9, 30), whole.slice(30),
      'event: entry\r\nid: 8\r\ndata: {"pos":8,"entry":"emitted","agent":"a1",\r\ndata: "kind":"note","payload":1}\r\n\r\n',
      'event: unknown_kind\ndata: {}\n\n',
      'data: {"no":"event name"}\n\n',
      entry(9, { entry: 'emitted', agent: 'a1', kind: 'note', payload: 'last' }),
    ], 'hold')]]);
    const frames = await collect(s.follow(), 3);
    expect(frames).toHaveLength(3);
    expect(frames[0]).toMatchObject({ type: 'message', pos: 7, payload: { text: 'two\nlines' } });
    expect(frames[1]).toMatchObject({ type: 'message', pos: 8, kind: 'note', payload: 1 });
    expect(frames[2]).toMatchObject({ type: 'message', pos: 9, payload: 'last' });
  });

  it('follows one root by name: its tail, frames named by kind, ids {pos}-0', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/roots/dice/events', (r) => sse(r, [
      frame('reply', { text: 'Rolling' }, '4-0'),
      frame('delta', { text: 'ro' }),
      frame('tool_progress', { call_id: 'c0', tool: 'roll', text: 'shaking' }),
      frame('call_waiting', { call_id: 'c1', tool: 'roll', reason: 'client', agent_id: 'a2', arguments: { sides: 6 }, expires_at: 'e' }, '5-0'),
      frame('outcome', { status: 'failed', end_reason: 'crashed' }, '6-0'),
      frame('call_settled', { call_id: 'c1', tool: 'roll', reason: 'client', agent_id: 'a2', settled: 'timed_out' }, '7-0'),
      frame('gap', { first: '3-0' }),
    ], 'hold')]]);
    const frames = await collect(s.follow({ root: 'dice', from: '2-0' }), 7);
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/roots/dice/events')[0]!.query.get('cursor')).toBe('2-0');
    expect(frames).toEqual<Frame[]>([
      { type: 'message', pos: 4, root: 'dice', kind: 'reply', payload: { text: 'Rolling' } },
      { type: 'delta', root: 'dice', text: 'ro' },
      { type: 'tool_progress', root: 'dice', callId: 'c0', tool: 'roll', text: 'shaking' },
      { type: 'call_waiting', pos: 5, from: 'a2', root: 'dice', call: { callId: 'c1', tool: 'roll', reason: 'client', from: 'a2', root: 'dice', arguments: { sides: 6 }, expiresAt: 'e' } },
      { type: 'outcome', pos: 6, root: 'dice', outcome: { status: 'failed', end_reason: 'crashed' } },
      { type: 'call_settled', pos: 7, from: 'a2', root: 'dice', callId: 'c1', tool: 'roll', reason: 'client', settled: 'timed_out' },
      { type: 'gap', first: '3-0' },
    ]);
  });

  it('reconnects a dropped stream from the last id, with Last-Event-ID and a bounded backoff', async () => {
    let n = 0;
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => {
      n++;
      if (n === 1) return sse(r, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 }), entry(2, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 2 })], 'drop');
      if (n === 2) return envelope(503, 'unavailable.store', 'the store is down', { retryable: true });
      if (n === 3) return sse(r, [], 'drop');
      return sse(r, [entry(3, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 3 })], 'hold');
    }]], { attempts: 5 });
    const frames = await collect(s.follow(), 3);
    expect(frames.map((f) => (f as { pos: number }).pos)).toEqual([1, 2, 3]);
    const reqs = node.to('GET', '/v1/apps/rpg/sessions/s1/outbox');
    expect(reqs).toHaveLength(4);
    expect(reqs[0]!.headers['last-event-id']).toBeUndefined();
    for (const r of reqs.slice(1)) {
      expect(r.query.get('after')).toBe('2');
      expect(r.headers['last-event-id']).toBe('2');
    }
    expect(slept).toEqual([100, 200, 400]);
  });

  it('reconnects a root tail with its cursor', async () => {
    let n = 0;
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/roots/dice/events', (r) => {
      n++;
      if (n === 1) return sse(r, [frame('reply', { text: 'a' }, '9-0'), frame('delta', { text: 'b' })], 'drop');
      return sse(r, [frame('reply', { text: 'c' }, '10-0')], 'hold');
    }]]);
    const frames = await collect(s.follow({ root: 'dice' }), 3);
    expect(frames).toHaveLength(3);
    const again = node.to('GET', '/v1/apps/rpg/sessions/s1/roots/dice/events')[1]!;
    expect(again.query.get('cursor')).toBe('9-0');
    expect(again.headers['last-event-id']).toBe('9-0');
    expect(slept).toEqual([100]);
  });

  // Arbor's tails and outbox follows never end on purpose, and an edge may
  // end a cut stream cleanly (docs/uplink-protocol.md §3.4): any end is a cut
  it('a stream that ends cleanly is a cut: reconnected from the last position, no entry lost or repeated', async () => {
    let n = 0;
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => {
      n++;
      if (n === 1) return sse(r, [
        entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 }),
        // an outcome is a frame like any other, never the stream's end
        entry(2, { entry: 'emitted', agent: 'a1', kind: 'outcome', payload: { status: 'succeeded' } }),
      ], 'close');
      return sse(r, [entry(3, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 3 })], 'hold');
    }]]);
    const frames = await collect(s.follow(), 3);
    expect(frames.map((f) => (f as { pos: number }).pos)).toEqual([1, 2, 3]);
    const reqs = node.to('GET', '/v1/apps/rpg/sessions/s1/outbox');
    expect(reqs).toHaveLength(2);
    expect(reqs[1]!.query.get('after')).toBe('2');
    expect(reqs[1]!.headers['last-event-id']).toBe('2');
    expect(slept).toEqual([100]);
  });

  it('a root tail that ends cleanly is reconnected with its cursor', async () => {
    let n = 0;
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/roots/dice/events', (r) => {
      n++;
      if (n === 1) return sse(r, [frame('reply', { text: 'a' }, '9-0')], 'close');
      return sse(r, [frame('reply', { text: 'b' }, '10-0')], 'hold');
    }]]);
    const frames = await collect(s.follow({ root: 'dice', from: '8-0' }), 2);
    expect(frames.map((f) => (f as { pos: number }).pos)).toEqual([9, 10]);
    const again = node.to('GET', '/v1/apps/rpg/sessions/s1/roots/dice/events')[1]!;
    expect(again.query.get('cursor')).toBe('9-0');
    expect(again.headers['last-event-id']).toBe('9-0');
    expect(slept).toEqual([100]);
  });

  it('a stream that ends at once, again and again, backs off like failures and gives up after its attempts', async () => {
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [], 'close')]], { attempts: 3 });
    const err = (await collect(s.follow()).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('client.network');
    expect(err.retryable).toBe(true);
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(4);
    expect(slept).toEqual([100, 200, 400]);
  });

  it('only a stream that delivered something resets the backoff: an event, or the node\'s keep-alive', async () => {
    let n = 0;
    const one = (pos: number) => entry(pos, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: pos });
    const { s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => {
      n++;
      switch (n) {
        case 1: return sse(r, [one(1)], 'close'); // delivered: the next wait is the first
        case 2: return sse(r, [], 'close'); // nothing: the wait doubles
        case 3: return sse(r, [], 'drop'); // nothing, and an error: it doubles again
        case 4: return sse(r, [': ping\n\n'], 'close'); // the node's keep-alive: a live stream, cut
        case 5: return sse(r, [], 'close');
        default: return sse(r, [one(2)], 'hold');
      }
    }]], { attempts: 3 });
    const frames = await collect(s.follow(), 2);
    expect(frames.map((f) => (f as { pos: number }).pos)).toEqual([1, 2]);
    expect(slept).toEqual([100, 200, 400, 100, 200]);
  });

  it('the caller\'s abort during the backoff ends the follow, with no reconnect', async () => {
    const ac = new AbortController();
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 })], 'close')]], {
      // the backoff's wait: the caller aborts while it runs, and it ends with the signal
      sleep: (_ms, sig) => {
        ac.abort();
        return new Promise<void>((resolve) => { if (sig.aborted) resolve(); else sig.addEventListener('abort', () => resolve(), { once: true }); });
      },
    });
    const frames = await collect(s.follow({ signal: ac.signal }));
    expect(frames.map((f) => (f as { pos: number }).pos)).toEqual([1]);
    expect(slept).toEqual([100]);
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(1);
  });

  it('a refusal on the reconnect is thrown: a session purged while followed ends the follow', async () => {
    let n = 0;
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => {
      n++;
      if (n === 1) return sse(r, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 })], 'close');
      return envelope(404, 'not_found.session', 'no session s1');
    }]]);
    const got: Frame[] = [];
    const err = await (async () => { for await (const f of s.follow()) got.push(f); })().catch((e: unknown) => e) as ArborError;
    expect(got).toHaveLength(1);
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('not_found.session');
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(2);
    expect(slept).toEqual([100]);
  });

  it('gives up after its attempts with the last failure', async () => {
    const { s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [], 'drop')]], { attempts: 2 });
    const err = (await collect(s.follow()).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('client.network');
    expect(slept).toEqual([100, 200]);
  });

  it('a refusal is thrown, never retried', async () => {
    const { node, s, slept } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', () => envelope(403, 'auth.forbidden', 'no grant to read')]]);
    const err = (await collect(s.follow()).catch((e: unknown) => e)) as ArborError;
    expect(err).toBeInstanceOf(ArborError);
    expect(err.code).toBe('auth.forbidden');
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(1);
    expect(slept).toEqual([]);
  });

  it('ends quietly when the signal aborts', async () => {
    const ac = new AbortController();
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 })], 'hold')]]);
    const got: Frame[] = [];
    for await (const f of s.follow({ signal: ac.signal })) {
      got.push(f);
      ac.abort();
    }
    expect(got).toHaveLength(1);
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(1);
    expect(node.calls.at(-1)!.signal!.aborted).toBe(true);
  });

  it('an aborted signal before the start reads nothing', async () => {
    const ac = new AbortController();
    ac.abort();
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [], 'hold')]]);
    expect(await collect(s.follow({ signal: ac.signal }))).toEqual([]);
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/outbox')).toHaveLength(0);
  });

  it('breaking out of the loop closes the stream', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [entry(1, { entry: 'emitted', agent: 'a1', kind: 'reply', payload: 1 })], 'hold')]]);
    for await (const f of s.follow()) {
      expect(f.type).toBe('message');
      break;
    }
    expect(node.calls.at(-1)!.signal!.aborted).toBe(true);
  });
});

describe('client tools', () => {
  it('answers a client call while following, with the handler result', async () => {
    const answered = signal();
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [waiting(1), answered.wait, entry(2, { entry: 'emitted', agent: 'a2', kind: 'reply', payload: { text: 'a 4' } })], 'hold')],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1', () => { answered.fire(); return json(202, { message_id: 'm1', seq: 3 }); }],
    ]);
    const asked: unknown[] = [];
    s.tools.on('roll', async (args, call) => { asked.push(args, call.callId); return { total: 4 }; });
    const frames = await collect(s.follow(), 2);
    expect(asked).toEqual([{ sides: 6 }, 'c1']);
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1')[0]!.body!)).toEqual({ result: { total: 4 } });
    expect(frames.map((f) => f.type)).toEqual(['call_waiting', 'message']);
  });

  it('a handler that throws answers with its error; a repeated signal is answered once', async () => {
    const answered = signal();
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [waiting(1), waiting(2), answered.wait, entry(3, { entry: 'emitted', agent: 'a2', kind: 'note', payload: 'answered' })], 'hold')],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1', () => { answered.fire(); return json(202, { message_id: 'm1', seq: 3 }); }],
    ]);
    s.tools.on('roll', () => { throw new Error('no dice on this device'); });
    await collect(s.follow(), 3);
    const posts = node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1');
    expect(posts).toHaveLength(1);
    expect(JSON.parse(posts[0]!.body!)).toEqual({ error: 'no dice on this device' });
  });

  it('leaves alone a call without a handler, another reason, or no arguments (not the caller to answer)', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [
      waiting(1, { tool: 'draw' }),
      waiting(2, { reason: 'approval' }),
      waiting(3, { arguments: undefined }),
    ], 'hold')]]);
    s.tools.on('roll', () => ({ total: 1 }));
    expect(await collect(s.follow(), 3)).toHaveLength(3);
    expect(node.calls.filter((c) => c.method === 'POST' && c.path.includes('/calls/'))).toHaveLength(0);
  });

  it('a refused answer is a tool_error frame, a conflict (answered elsewhere, no longer pending) included', async () => {
    const done = signal();
    let n = 0;
    const { s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [waiting(1), waiting(2, { call_id: 'c2' }), done.wait, ': ping\n\n'], 'hold')],
      ['POST', /\/v1\/apps\/rpg\/sessions\/s1\/agents\/a2\/calls\/c[12]/, (r) => {
        n++;
        if (n === 2) done.fire();
        return r.path.endsWith('/c1')
          ? envelope(409, 'conflict.no_pending_call', 'answered', { details: [{ field: 'call_id', code: 'already_answered', message: 'the call is answered' }] })
          : envelope(403, 'auth.forbidden', 'not the addressee');
      }],
    ]);
    s.tools.on('roll', () => ({ total: 2 }));
    // the two waiting calls, then both refusals
    const frames = await collect(s.follow(), 4);
    const errors = frames.filter((f) => f.type === 'tool_error') as { type: 'tool_error'; callId: string; tool: string; error: ArborError }[];
    expect(errors.map((e) => [e.callId, e.tool, e.error.code]).sort()).toEqual([
      ['c1', 'roll', 'conflict.no_pending_call'],
      ['c2', 'roll', 'auth.forbidden'],
    ]);
  });

  it('off removes a handler', async () => {
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [waiting(1)], 'hold')]]);
    const off = s.tools.on('roll', () => ({ total: 1 }));
    off();
    await collect(s.follow(), 1);
    expect(node.calls.filter((c) => c.method === 'POST' && c.path.includes('/calls/'))).toHaveLength(0);
  });

  it('a call seen while following is answered by the root that holds it', async () => {
    const { node, s } = await opened([
      ['GET', '/v1/apps/rpg/sessions/s1/outbox', (r) => sse(r, [waiting(1, { tool: 'draw' })], 'hold')],
      ['POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1', () => json(202, { message_id: 'm1', seq: 3 })],
    ]);
    await collect(s.follow(), 1);
    await s.answer('c1', { result: 'the queen' });
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/calls')).toHaveLength(0);
    expect(JSON.parse(node.to('POST', '/v1/apps/rpg/sessions/s1/agents/a2/calls/c1')[0]!.body!)).toEqual({ result: 'the queen' });
  });
});

describe('followLedger', () => {
  it('reads the ledger follow as typed frames and resumes from the last ledger row', async () => {
    let n = 0;
    const seen: Record<string, unknown>[] = [];
    const { node, s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/ledger', (r) => {
      seen.push(Object.fromEntries(r.query));
      n++;
      if (n > 1) return sse(r, [frame('ledger', { pos: 3, entry: 'step', kind: 'step', payload: null, at: 'T' }, '3')], 'hold');
      return sse(r, [
        ': ping\n\n',
        frame('session', { id: 's1', status: 'open' }),
        frame('agent', { id: 'a1', status: 'running' }),
        frame('ledger', { pos: 1, entry: 'message', kind: 'user_msg', payload: { text: 'hi' }, at: 'T' }, '1'),
        frame('ledger', { pos: 2, entry: 'step', kind: 'step', payload: null, at: 'T', step: { agent_id: 'a1', epoch: 1, step: 1, pos: 2, final: false } }, '2'),
        frame('delta', { agent_id: 'a1', epoch: 1, text: 'The do' }),
      ], 'drop');
    }]]);
    const frames = await collect(s.followLedger({ pollMs: 100 }), 6);
    expect(frames.map((f) => f.type)).toEqual(['session', 'agent', 'ledger', 'ledger', 'delta', 'ledger']);
    expect(frames[0]).toMatchObject({ type: 'session', session: { id: 's1', status: 'open' } });
    expect(frames[2]).toMatchObject({ type: 'ledger', pos: 1, entry: { kind: 'user_msg', payload: { text: 'hi' } } });
    // rows alone: a step is read from its row, there is no step frame
    expect(frames[3]).toMatchObject({ type: 'ledger', pos: 2, entry: { entry: 'step', step: { agent_id: 'a1', epoch: 1, step: 1, pos: 2 } } });
    expect(frames[4]).toEqual({ type: 'delta', from: 'a1', epoch: 1, text: 'The do' });
    expect(frames[5]).toMatchObject({ type: 'ledger', pos: 3 });
    // the first connection starts at the start; the resume after the last ledger row seen
    expect(node.to('GET', '/v1/apps/rpg/sessions/s1/ledger')).toHaveLength(2);
    expect(seen[0]).toMatchObject({ follow: 'true', after: '0', poll: '100ms' });
    expect(seen[1]).toMatchObject({ after: '2' });
  });

  it('throws the refusal of a caller who may not read the ledger', async () => {
    const { s } = await opened([['GET', '/v1/apps/rpg/sessions/s1/ledger', () => envelope(403, 'auth.forbidden', 'not a ledger reader')]]);
    await expect(collect(s.followLedger())).rejects.toMatchObject({ code: 'auth.forbidden' });
  });
});
