// Every failure the client reports is an ArborError: the node's error
// envelope ({code, reason, details, retryable, trace_id}) when it answered
// with one, http.<status> when it answered with something else, and
// client.<what> when the request never got an answer or the client itself
// refused (client.network, client.unknown_call, client.no_entry).

/** One detail of a failure: validation details name the field they are about. */
export interface ErrorDetail {
  field?: string;
  code?: string;
  message: string;
  value?: string;
}

export interface ArborErrorInit {
  code: string;
  reason: string;
  details?: ErrorDetail[];
  retryable?: boolean;
  traceId?: string;
  /** the HTTP status; 0 when there was no response */
  status?: number;
  cause?: unknown;
}

export class ArborError<T = unknown> extends Error {
  /** hierarchical and dot-separated: `auth.forbidden`, `not_found.session`, `http.502`, `client.network` */
  readonly code: string;
  /** what went wrong, in plain language */
  readonly reason: string;
  readonly details: ErrorDetail[];
  /** whether the same request may succeed if tried again */
  readonly retryable: boolean;
  /** the node's trace of the failed request, when it had one */
  readonly traceId?: string;
  /** the HTTP status; 0 when there was no response */
  readonly status: number;
  /**
   * The Idempotency-Key of a write that may have applied: the client repeated it under this key until it
   * gave up, and could not tell. Such an error is never `retryable` (calling the method again would
   * mint a new key, a second write); `retry()` is the repeat under this one.
   */
  readonly key?: string;
  /** Repeats the write under `key` (the same options, the caller's signal included): what the method returned, or an error again. */
  readonly retry?: () => Promise<T>;

  constructor(init: ArborErrorInit & { key?: string; retry?: () => Promise<T> }) {
    super(init.reason || init.code, init.cause === undefined ? undefined : { cause: init.cause });
    this.name = 'ArborError';
    this.code = init.code;
    this.reason = init.reason;
    this.details = init.details ?? [];
    this.retryable = init.retryable ?? false;
    if (init.traceId) this.traceId = init.traceId;
    this.status = init.status ?? 0;
    if (init.key !== undefined) this.key = init.key;
    if (init.retry) this.retry = init.retry;
  }

  /** This failure of a write sent with no key (no crypto to mint one): the outcome is unknown, so it is not marked for a bare repeat; no key, no retry(). */
  unkeyed(): ArborError {
    return new ArborError({ code: this.code, reason: this.reason, details: this.details, retryable: false, traceId: this.traceId, status: this.status, cause: this });
  }

  /** This failure of a write whose outcome is unknown: not retryable, with its key and the repeat under it. */
  keyed<U>(key: string, retry: () => Promise<U>): ArborError<U> {
    return new ArborError<U>({
      code: this.code, reason: this.reason, details: this.details, retryable: false, traceId: this.traceId, status: this.status, cause: this, key, retry,
    });
  }

  /** Whether the code is prefix or sits under it (`hasCode('auth')` holds for `auth.forbidden`). */
  hasCode(prefix: string): boolean {
    return this.code === prefix || this.code.startsWith(prefix + '.');
  }
}

/** A failed response as an ArborError: its envelope, or http.<status>. */
export async function errorOf(res: Response): Promise<ArborError> {
  let text = '';
  try { text = await res.text(); } catch { /* no body */ }
  let env: unknown;
  try { env = JSON.parse(text); } catch { /* not an envelope */ }
  if (isEnvelope(env)) {
    return new ArborError({
      code: env.code, reason: typeof env.reason === 'string' ? env.reason : '', details: Array.isArray(env.details) ? (env.details as ErrorDetail[]) : [],
      retryable: env.retryable === true, traceId: typeof env.trace_id === 'string' ? env.trace_id : undefined, status: res.status,
    });
  }
  return new ArborError({
    code: `http.${res.status}`, reason: `${res.status} ${res.statusText}`.trim(), status: res.status,
    retryable: res.status >= 500 || res.status === 429,
  });
}

function isEnvelope(v: unknown): v is { code: string; reason?: unknown; details?: unknown; retryable?: unknown; trace_id?: unknown } {
  return typeof v === 'object' && v !== null && typeof (v as { code?: unknown }).code === 'string';
}

/** A failure to reach the node (or a stream that broke) as client.network. */
export function networkError(cause: unknown): ArborError {
  if (cause instanceof ArborError) return cause;
  const reason = cause instanceof Error && cause.message ? cause.message : 'the node could not be reached';
  return new ArborError({ code: 'client.network', reason, retryable: true, status: 0, cause });
}
