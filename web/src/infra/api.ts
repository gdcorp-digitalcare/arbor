// The operator's door to the node: fetch with the operator token and the wire
// envelope as a typed error. Everything a participant does goes through the
// other door, @arbor/client (infra/client.ts): ui/ui_test.go fails a
// participant route named anywhere in web/src, and reads this file's API_BASE.
import { readSSE } from '@arbor/client';
import { getToken } from './token';

/**
 * Arbor's API lives at the root (`httpapi.APIPrefix` in Go, docs/model.md
 * §16a "URL layout"): the API at /v1/…, this console at /ui/. Call sites
 * write API paths /v1/… exactly as the Go route table does, and nothing is
 * added: the base is empty. ui/ui_test.go checks every quoted /v1 literal in
 * src against the edge's routes, and that this constant is empty.
 */
export const API_BASE = '';
/** An API path (/v1/…) as a URL on the node: the path as is. */
export const apiUrl = (path: string) => `${API_BASE}${path}`;
/** Where this console is served: Vite's `base`, `/ui/` (the router's base is it without the trailing slash). */
export const CONSOLE_BASE = import.meta.env.BASE_URL;

export { getToken, setToken } from './token';

export class ApiError extends Error {
  code: string;
  status: number;
  details: unknown[];
  traceId?: string;
  constructor(status: number, env: { code?: string; reason?: string; details?: unknown[]; trace_id?: string } | null) {
    super(env?.reason ?? `HTTP ${status}`);
    this.status = status;
    this.code = env?.code ?? `http.${status}`;
    this.details = env?.details ?? [];
    this.traceId = env?.trace_id;
  }
  get needsToken() { return this.status === 401 || this.status === 403; }
}

// `token`, when given, is used in place of the browser's own
// (`getToken()`) for this one call — a tile posting or tailing as the
// participant it holds a token for, say, rather than as the operator. Pass
// `''` deliberately (a session token held by a tile) to mean "no
// Authorization header at all", distinct from omitting `token` (fall back
// to the browser's).
const authHeaders = (token?: string): Record<string, string> => {
  const t = token !== undefined ? token : getToken();
  return t ? { Authorization: `Bearer ${t}` } : {};
};

export interface ApiInit extends RequestInit { token?: string }

export async function api<T>(path: string, init: ApiInit = {}): Promise<T> {
  const { token, ...rest } = init;
  const res = await fetch(apiUrl(path), { ...rest, headers: { ...authHeaders(token), ...(rest.body ? { 'Content-Type': 'application/json' } : {}), ...(rest.headers ?? {}) } });
  if (!res.ok) {
    let env = null;
    try { env = await res.json(); } catch { /* not an envelope */ }
    throw new ApiError(res.status, env);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

/** One server-sent event: its name, its id when it has one, its data's lines joined. */
export interface StreamFrame { event: string; id?: string; data: string }

export interface StreamOptions {
  /** Ends the stream, and any wait before a reconnect. */
  signal: AbortSignal;
  /** Told true each time the stream opens (a reconnect too: something may have changed while it was down) and false when it drops. */
  onOpen?: (open: boolean) => void;
  /** The wait before the n-th reconnect in a row (from 1), ended early by the signal; injected so a test never waits. */
  backoff?: (attempt: number, signal: AbortSignal) => Promise<void>;
  token?: string;
}

/** The wait before a reconnect: one second, doubled each time, at most thirty. */
export const streamBackoff = (attempt: number, signal: AbortSignal) => new Promise<void>((resolve) => {
  const t = setTimeout(done, Math.min(1000 * 2 ** (attempt - 1), 30_000));
  function done() { clearTimeout(t); signal.removeEventListener('abort', done); resolve(); }
  signal.addEventListener('abort', done, { once: true });
});

/**
 * Reads a text/event-stream route with the operator's token (EventSource
 * cannot send one), calling `onFrame` per event, until the signal aborts.
 * `path` is asked again at every (re)connect, so the caller says where to
 * resume. A dropped stream, or one that ends, is reconnected after `backoff`;
 * a refusal (a 4xx but 408 and 429) does not change on a retry, so it ends
 * the stream closed.
 */
export async function streamEvents(path: () => string, onFrame: (f: StreamFrame) => void, opts: StreamOptions): Promise<void> {
  const { signal, onOpen, backoff = streamBackoff, token } = opts;
  let failures = 0;
  while (!signal.aborted) {
    let opened = false;
    try {
      const res = await fetch(apiUrl(path()), { headers: { ...authHeaders(token), Accept: 'text/event-stream' }, signal });
      if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) { await res.body?.cancel().catch(() => undefined); return; }
      if (!res.ok || !res.body || !(res.headers.get('Content-Type') ?? '').startsWith('text/event-stream')) throw new Error(`the stream did not open (HTTP ${res.status})`);
      opened = true;
      failures = 0;
      onOpen?.(true);
      for await (const ev of readSSE(res.body)) onFrame({ event: ev.event, ...(ev.id !== undefined ? { id: ev.id } : {}), data: ev.data });
    } catch { /* dropped, or aborted: the loop decides */ }
    if (opened) onOpen?.(false);
    if (signal.aborted) return;
    failures += 1;
    await backoff(failures, signal);
  }
}
