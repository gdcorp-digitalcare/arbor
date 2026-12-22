// A fake node for the client's tests: fetch answered from a route list,
// every request recorded, JSON envelopes and SSE streams built by hand.

export interface Recorded {
  method: string;
  url: string;
  path: string;
  query: URLSearchParams;
  headers: Record<string, string>;
  body?: string;
  bytes?: Uint8Array;
  signal?: AbortSignal;
}

export type Handler = (req: Recorded) => Response | Promise<Response>;
export type Route = [method: string, path: string | RegExp, handler: Handler];

export interface FakeNode {
  fetch: typeof fetch;
  calls: Recorded[];
  /** the recorded requests to method + path (exact) */
  to(method: string, path: string): Recorded[];
}

export const BASE = 'https://arbor.test';

export function fakeNode(routes: Route[]): FakeNode {
  const calls: Recorded[] = [];
  const fetchFn = async (input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const headers: Record<string, string> = {};
    new Headers(init.headers).forEach((v, k) => { headers[k] = v; });
    let body: string | undefined;
    let bytes: Uint8Array | undefined;
    if (typeof init.body === 'string') body = init.body;
    else if (init.body instanceof Uint8Array) bytes = init.body;
    else if (init.body instanceof ArrayBuffer) bytes = new Uint8Array(init.body);
    else if (init.body instanceof Blob) bytes = new Uint8Array(await init.body.arrayBuffer());
    const req: Recorded = { method: init.method ?? 'GET', url: url.toString(), path: url.pathname, query: url.searchParams, headers, body, bytes, signal: init.signal ?? undefined };
    calls.push(req);
    for (const [method, path, handler] of routes) {
      if (method !== req.method) continue;
      if (typeof path === 'string' ? path === req.path : path.test(req.path)) return handler(req);
    }
    return json(404, { code: 'not_found.route', reason: `no route ${req.method} ${req.path}`, details: [], retryable: false, trace_id: '' });
  };
  return {
    fetch: fetchFn as typeof fetch,
    calls,
    to: (method, path) => calls.filter((c) => c.method === method && c.path === path),
  };
}

export const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } });

export const envelope = (status: number, code: string, reason: string, extra: Record<string, unknown> = {}) =>
  json(status, { code, reason, details: [], retryable: false, trace_id: 'trace-1', ...extra });

/** One SSE frame as the edge writes it (httpapi.SSE.Frame). */
export function frame(event: string, data: unknown, id?: string): string {
  const text = typeof data === 'string' ? data : JSON.stringify(data);
  return `event: ${event}\n${id ? `id: ${id}\n` : ''}${text.split('\n').map((l) => `data: ${l}\n`).join('')}\n`;
}

/** A part of a stream: text to send, or a wait before the next part. */
export type Part = string | (() => Promise<void>);

/**
 * A text/event-stream response: the parts in order, then the end (`end:
 * 'close'`), a dropped connection (`'drop'`), or held open until the
 * request's signal aborts (`'hold'`).
 */
export function sse(req: Recorded, parts: Part[], end: 'close' | 'drop' | 'hold' = 'close'): Response {
  const enc = new TextEncoder();
  const rest = [...parts];
  let done = false;
  // pulled, so a drop comes only after every part was read (an error
  // discards what a stream still queues, where a real connection's bytes
  // were read); an abort errors it at once, as fetch's body does
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const abort = () => { if (!done) { done = true; controller.error(new DOMException('aborted', 'AbortError')); } };
      if (req.signal?.aborted) return abort();
      req.signal?.addEventListener('abort', abort, { once: true });
    },
    async pull(controller) {
      for (;;) {
        if (done) return;
        const p = rest.shift();
        if (p === undefined) break;
        if (typeof p === 'string') return controller.enqueue(enc.encode(p));
        await p();
      }
      if (done) return;
      if (end === 'close') { done = true; controller.close(); }
      else if (end === 'drop') { done = true; controller.error(new TypeError('network connection lost')); }
      else await new Promise<void>(() => { /* held until the abort errors it */ });
    },
  }, { highWaterMark: 0 });
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
}

/** A promise and its resolver, to order a stream after a request. */
export function signal(): { wait: () => Promise<void>; fire: () => void } {
  let fire!: () => void;
  const p = new Promise<void>((r) => { fire = r; });
  return { wait: () => p, fire };
}

/** The outbox read's entry frame (httpapi/outbox.go): id is the position. */
export const entry = (pos: number, e: Record<string, unknown>) =>
  frame('entry', { pos, at: '2026-10-10T12:00:00Z', payload: null, ...e }, String(pos));

export async function collect<T>(it: AsyncIterable<T>, max = 100): Promise<T[]> {
  const out: T[] = [];
  for await (const x of it) {
    out.push(x);
    if (out.length >= max) break;
  }
  return out;
}

/** A created session as the edge answers it (httpapi createSessionResponse). */
export const created = (extra: Record<string, unknown> = {}) => ({
  session_id: 's1', app: 'rpg', release: '1.0.0', revision: 3, roots: { narrator: 'a1' },
  participants: [{ id: 'p1', role: 'player', subject: 'amy', audience: 'player', joined_at: '2026-10-10T12:00:00Z' }],
  ...extra,
});
