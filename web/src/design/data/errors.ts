// A view's failure in the API's envelope (docs/model.md §4: code, reason,
// details, retryable), raised by a source that cannot answer, so a page asks
// it the same questions it asks a node's error (infra/errors.ts).
export class ViewError extends Error {
  readonly code: string;
  readonly reason: string;
  readonly details: unknown[];
  readonly retryable: boolean;
  /** No response: the source answered without the network. */
  readonly status = 0;
  constructor(init: { code: string; reason: string; details?: unknown[]; retryable?: boolean }) {
    super(init.reason);
    this.name = 'ViewError';
    this.code = init.code;
    this.reason = init.reason;
    this.details = init.details ?? [];
    this.retryable = init.retryable ?? false;
  }
}

/** The envelope's code and reason of any failure a view's loader throws: a ViewError, a node's (ApiError, ArborError), or anything else. */
export function envelopeOf(e: unknown): { code: string; reason: string } {
  if (e && typeof e === 'object' && 'code' in e && typeof (e as { code: unknown }).code === 'string') {
    const { code, reason, message } = e as { code: string; reason?: unknown; message?: unknown };
    return { code, reason: typeof reason === 'string' && reason ? reason : typeof message === 'string' ? message : '' };
  }
  return { code: 'internal.unknown', reason: e instanceof Error ? e.message : String(e) };
}

/** The view is not built on the node yet (unavailable.view_not_built). */
export const viewNotBuilt = (view: string) => new ViewError({
  code: 'unavailable.view_not_built',
  reason: `the ${view} view is not built yet; use ?source=mock`,
});
