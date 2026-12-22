// The API is at the root: call sites write /v1/…, the node is asked for
// exactly that (docs/model.md §16a "URL layout"). api.ts is the operator's
// door, so the paths here are operator routes (a participant's go through
// the client, infra/client.ts).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { API_BASE, ApiError, CONSOLE_BASE, api, apiUrl, streamBackoff, streamEvents } from './api';

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe('the API base', () => {
  it('is empty (the API is at the root), and the console is served at /ui/', () => {
    expect(API_BASE).toBe('');
    expect(apiUrl('/v1/admin/apps')).toBe('/v1/admin/apps');
    expect(CONSOLE_BASE).toBe('/ui/');
  });

  it('asks the node for the path as written, with the browser\'s token', async () => {
    localStorage.setItem('arbor.token', 'tok');
    const fetch = vi.fn(async (_url: string, _init?: RequestInit) => new Response('{"ok":true}', { status: 200, headers: { 'Content-Type': 'application/json' } }));
    vi.stubGlobal('fetch', fetch);
    expect(await api('/v1/admin/apps')).toEqual({ ok: true });
    expect(fetch.mock.calls[0]![0]).toBe('/v1/admin/apps');
    expect((fetch.mock.calls[0]![1]!.headers as Record<string, string>)['Authorization']).toBe('Bearer tok');
  });
});

describe('api', () => {
  it('throws the wire envelope', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 'auth.forbidden', reason: 'no', details: [], trace_id: 't1' }), { status: 403 })));
    const err = await api('/v1/admin/apps').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 403, code: 'auth.forbidden', message: 'no', traceId: 't1', needsToken: true });
  });

  it('answers undefined for a 204', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 204 })));
    expect(await api(`/v1/admin/recipes/${'x'}`, { method: 'DELETE' })).toBeUndefined();
  });
});

describe('streamEvents: a text/event-stream read with the operator\'s token', () => {
  /** A body that sends `chunks` and then ends, or stays open until the request aborts. */
  const body = (chunks: string[], open = false, signal?: AbortSignal) => new ReadableStream<Uint8Array>({
    start(c) {
      for (const x of chunks) c.enqueue(new TextEncoder().encode(x));
      if (!open) c.close();
      else signal?.addEventListener('abort', () => c.error(new DOMException('aborted', 'AbortError')));
    },
  });
  const sse = (chunks: string[], open = false, signal?: AbortSignal) => new Response(body(chunks, open, signal), { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  const [app, id] = ['a', 's'];
  const path = `/v1/apps/${app}/sessions/${id}/ledger?follow=true&after=4`;

  it('parses each frame (its name, its id, its data lines), skips a keep-alive, and sends the token', async () => {
    localStorage.setItem('arbor.token', 'tok');
    const ctl = new AbortController();
    const fetch = vi.fn(async (_url: string, init?: RequestInit) => sse([
      'event: session\ndata: {"a":1}\n\n: ping\n\n',
      'event: ledger\nid: 5\ndata: {"pos":5}\r\n\r',
      '\nevent: agent\ndata: line one\ndata: line two\n\n',
    ], true, init?.signal ?? undefined));
    vi.stubGlobal('fetch', fetch);
    const frames: unknown[] = [];
    const opens: boolean[] = [];
    const done = streamEvents(() => path, (f) => { frames.push(f); if (frames.length === 3) ctl.abort(); }, { signal: ctl.signal, onOpen: (o) => opens.push(o), backoff: async () => undefined });
    await done;
    expect(frames).toEqual([
      { event: 'session', data: '{"a":1}' },
      { event: 'ledger', id: '5', data: '{"pos":5}' },
      { event: 'agent', data: 'line one\nline two' },
    ]);
    expect(fetch.mock.calls[0]![0]).toBe(path);
    const headers = fetch.mock.calls[0]![1]!.headers as Record<string, string>;
    expect(headers['Authorization']).toBe('Bearer tok');
    expect(headers['Accept']).toBe('text/event-stream');
    // opened once, and told closed when the abort cut it
    expect(opens).toEqual([true, false]);
  });

  it('reconnects after the injected backoff when the stream ends or fails, asking the path again; the count starts over once it opens', async () => {
    const ctl = new AbortController();
    let n = 0;
    const fetch = vi.fn(async () => {
      n += 1;
      if (n === 1) throw new TypeError('Failed to fetch');
      if (n === 2) return new Response('{}', { status: 502 });
      if (n === 3) return sse(['event: ledger\nid: 9\ndata: {}\n\n']);
      ctl.abort();
      throw new DOMException('aborted', 'AbortError');
    });
    vi.stubGlobal('fetch', fetch);
    const waits: number[] = [];
    const opens: boolean[] = [];
    let at = 4;
    await streamEvents(() => `/v1/apps/${app}/sessions/${id}/ledger?follow=true&after=${at++}`, () => undefined, {
      signal: ctl.signal, onOpen: (o) => opens.push(o), backoff: async (attempt) => { waits.push(attempt); },
    });
    expect(waits).toEqual([1, 2, 1]);
    expect(opens).toEqual([true, false]);
    expect(fetch.mock.calls.map((c) => (c as unknown as [string])[0])).toEqual([4, 5, 6, 7].map((x) => `/v1/apps/${app}/sessions/${id}/ledger?follow=true&after=${x}`));
  });

  it('a body that is not an event stream (an error page, a JSON body) is not opened, and is retried', async () => {
    const ctl = new AbortController();
    const fetch = vi.fn(async () => new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } }));
    vi.stubGlobal('fetch', fetch);
    const opens: boolean[] = [];
    await streamEvents(() => path, () => undefined, { signal: ctl.signal, onOpen: (o) => opens.push(o), backoff: async (a) => { if (a === 2) ctl.abort(); } });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(opens).toEqual([]);
  });

  it('a refusal ends it without a retry; an abort ends it at once, even in a backoff', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"code":"auth.forbidden"}', { status: 403 })));
    const backoff = vi.fn(async () => undefined);
    await streamEvents(() => path, () => undefined, { signal: new AbortController().signal, backoff });
    expect(backoff).not.toHaveBeenCalled();

    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('Failed to fetch'); }));
    const ctl = new AbortController();
    const waiting = streamEvents(() => path, () => undefined, { signal: ctl.signal, backoff: streamBackoff });
    await Promise.resolve();
    ctl.abort();
    await waiting;
  });
});
