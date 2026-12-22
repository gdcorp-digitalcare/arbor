// The one door to the node: fetch with a bearer token, a JSON body or raw
// bytes, the error envelope as an ArborError. Paths are the node's, /v1/…,
// written whole at every call site.

import { errorOf, networkError } from './errors.js';
import { keyedWrite, KEY_HEADER, type RetryPolicy } from './keyed.js';

/** A bearer token, or a function that gives the current one (a refreshed token). */
export type TokenSource = string | (() => string | undefined | Promise<string | undefined>);

export type Query = Record<string, string | number | boolean | undefined>;

export interface RequestOptions {
  query?: Query;
  /** a JSON body (sent as application/json) */
  json?: unknown;
  /** a raw body, sent with contentType */
  body?: string | Uint8Array | ArrayBuffer | Blob;
  contentType?: string;
  headers?: Record<string, string>;
  accept?: string;
  signal?: AbortSignal;
}

export class Transport {
  readonly base: string;
  private readonly token: TokenSource | undefined;
  private readonly fetchFn: typeof fetch;
  private readonly policy: RetryPolicy;

  constructor(url: string, token: TokenSource | undefined, fetchFn: typeof fetch | undefined, policy: RetryPolicy) {
    this.base = url.replace(/\/+$/, '');
    this.token = token;
    this.policy = policy;
    // unbound, a browser's fetch throws "Illegal invocation"
    this.fetchFn = fetchFn ?? ((input, init) => globalThis.fetch(input, init));
  }

  /** The same node, as another token (a session's own). */
  withToken(token: TokenSource | undefined): Transport {
    return new Transport(this.base, token, this.fetchFn, this.policy);
  }

  /** The response to a request, when it succeeded; an ArborError otherwise. */
  async send(method: string, path: string, opts: RequestOptions = {}): Promise<Response> {
    const headers: Record<string, string> = {};
    const tok = typeof this.token === 'function' ? await this.token() : this.token;
    if (tok) headers['Authorization'] = `Bearer ${tok}`;
    if (opts.accept) headers['Accept'] = opts.accept;
    let body: BodyInit | undefined;
    if (opts.json !== undefined) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(opts.json);
    } else if (opts.body !== undefined) {
      if (opts.contentType) headers['Content-Type'] = opts.contentType;
      body = opts.body as BodyInit;
    }
    Object.assign(headers, opts.headers);
    let res: Response;
    try {
      res = await this.fetchFn(this.url(path, opts.query), { method, headers, body, signal: opts.signal });
    } catch (e) {
      throw networkError(e);
    }
    if (!res.ok) throw await errorOf(res);
    return res;
  }

  /**
   * A write under an Idempotency-Key (src/keyed.ts): the caller's key or a fresh one, sent as the header
   * with each attempt of `attempt`, which runs the request and reads what it needs of the answer. It
   * is repeated, under the same key, while a failure leaves it unknown whether the write applied.
   */
  keyed<T>(opts: { key?: string; signal?: AbortSignal }, attempt: (headers: Record<string, string>) => Promise<T>): Promise<T> {
    return keyedWrite(this.policy, opts.key, opts.signal, (key) => attempt(key === undefined ? {} : { [KEY_HEADER]: key }));
  }

  /** A request whose answer is JSON (undefined for a 204). */
  async json<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
    const res = await this.send(method, path, opts);
    if (res.status === 204) return undefined as T;
    const text = await res.text().catch((e: unknown) => { throw networkError(e); });
    if (text === '') return undefined as T;
    return JSON.parse(text) as T;
  }

  url(path: string, query?: Query): string {
    let u = this.base + path;
    if (query) {
      const q = new URLSearchParams();
      for (const [k, v] of Object.entries(query)) if (v !== undefined) q.set(k, String(v));
      const s = q.toString();
      if (s) u += (u.includes('?') ? '&' : '?') + s;
    }
    return u;
  }
}

/** A path segment, escaped. */
export const seg = (s: string) => encodeURIComponent(s);
