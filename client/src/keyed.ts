// A write the client may repeat (docs/model.md §7.2, "A key on a post"): a
// post, a client event, an open, a partition post, an artifact write. Each
// call mints one Idempotency-Key (or takes the caller's), and when it
// cannot tell whether the write applied (no answer, a timeout that was not
// the caller's own abort, a 5xx) it sends the same request again under the
// same key: the node answers the first write's message or session, so the
// repeat cannot make a second one. A failure that proves nothing applied (a
// 4xx refusal, a limit) is thrown at once, as for any other call.

import { ArborError } from './errors.js';

/** How a keyed write repeats itself (ConnectOptions.retry). */
export interface RetryOptions {
  /** attempts in all, the first included (default 3) */
  attempts?: number;
  /** the wait before the second attempt, doubled for each after it (default 250 ms) */
  minDelayMs?: number;
  /** the longest wait (default 2000 ms) */
  maxDelayMs?: number;
}

export interface RetryPolicy {
  attempts: number;
  minDelayMs: number;
  maxDelayMs: number;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
}

/** The header every keyed route reads. */
export const KEY_HEADER = 'Idempotency-Key';

/**
 * A fresh key, 128 random bits: crypto.randomUUID, else 32 hex characters from crypto.getRandomValues; undefined
 * with no crypto at all. Never a weaker source: on an anonymous open the key is a bearer secret.
 */
export function newKey(): string | undefined {
  const c = (globalThis as { crypto?: { randomUUID?: () => string; getRandomValues?: (a: Uint8Array) => Uint8Array } }).crypto;
  if (c?.randomUUID) return c.randomUUID();
  if (c?.getRandomValues) return Array.from(c.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, '0')).join('');
  return undefined;
}

/**
 * Whether a failure leaves "did it apply" unknown: no response at all
 * (a network error, a timeout, an abort), or a 5xx (unavailable or
 * internal: the node may have applied the write before it failed). A 4xx
 * (and a limit) says the write was refused.
 */
export function outcomeUnknown(e: ArborError): boolean {
  return e.status === 0 || e.status >= 500;
}

/**
 * Runs attempt(key) up to policy.attempts times while its failure leaves the outcome unknown, the same
 * key each time, with a doubling wait between. A refusal is thrown as it is. When the attempts are
 * spent, or the caller's own signal aborted, the error thrown is the last one, no longer `retryable`
 * (calling the method again would mint a new key), carrying the `key` and a `retry()` that runs the
 * whole thing again under it.
 */
export async function keyedWrite<T>(policy: RetryPolicy, key: string | undefined, signal: AbortSignal | undefined, attempt: (key: string | undefined) => Promise<T>): Promise<T> {
  const k = key ?? newKey();
  if (k === undefined) {
    // no crypto, no key of the caller's: the write goes without one, once. A repeat may duplicate, so a failure
    // that leaves the outcome unknown is not marked for a bare repeat either (retryable false, no key, no retry()).
    try {
      return await attempt(undefined);
    } catch (e) {
      throw e instanceof ArborError && outcomeUnknown(e) ? e.unkeyed() : e;
    }
  }
  const run = (): Promise<T> => keyedRun(policy, k, signal, attempt, run);
  return run();
}

async function keyedRun<T>(policy: RetryPolicy, key: string, signal: AbortSignal | undefined, attempt: (key: string | undefined) => Promise<T>, retry: () => Promise<T>): Promise<T> {
  const attempts = Math.max(1, policy.attempts);
  for (let n = 1; ; n++) {
    try {
      return await attempt(key);
    } catch (e) {
      if (!(e instanceof ArborError) || !outcomeUnknown(e)) throw e;
      if (n >= attempts || signal?.aborted) throw e.keyed(key, retry);
      const wait = Math.min(policy.maxDelayMs, policy.minDelayMs * 2 ** (n - 1));
      await policy.sleep(wait, signal ?? new AbortController().signal);
      if (signal?.aborted) throw e.keyed(key, retry);
    }
  }
}
