// follow(): a session's outbox (or one root's tail) as an async iterable of
// frames. A pump reads the stream into a queue, reconnecting from the last id
// it saw (the cursor the node reads, and Last-Event-ID beside it) with a
// bounded backoff; the iterator drains the queue. A client tool's call is
// answered while the follow runs, and a failure to deliver the answer is a
// frame of its own.
//
// The node never ends a tail or an outbox follow on purpose: neither has a
// terminal event, and the node ends one only when a read fails or it shuts
// down. An edge in between may end a cut stream cleanly (docs/uplink-protocol.md
// §3.4), so every end, clean or not, is a cut, reconnected like a dropped
// connection. A follow ends when the caller aborts or breaks off, on a
// failure that is not retryable (a refusal, a session gone), or after its
// attempts in a row.

import { ArborError, networkError } from './errors.js';
import { seg, type Transport } from './http.js';
import { readSSE } from './sse.js';
import type { Frame, FollowOptions, LedgerFollowOptions, LedgerFrame, WaitingCall } from './types.js';
import { ledgerFrame, outboxFrame, tailFrame, type RootNames } from './wire.js';

export interface Reconnect {
  attempts: number;
  minDelayMs: number;
  maxDelayMs: number;
}

/** What a follow needs of its session. */
export interface FollowHost {
  /** the session's app: its routes are under it */
  app: string;
  id: string;
  transport: Transport;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
  reconnect: Reconnect;
  names: RootNames;
  /** a call seen on the stream (the session remembers who holds it) */
  seen(call: WaitingCall): void;
  /** the task that answers call through a client tool, when this follow should */
  answer(call: WaitingCall): Promise<void> | undefined;
}

/** A timer's wait that ends early when the signal aborts. */
export function defaultSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve();
    const t = setTimeout(done, ms);
    function done() {
      clearTimeout(t);
      signal.removeEventListener('abort', done);
      resolve();
    }
    signal.addEventListener('abort', done, { once: true });
  });
}

/** An unbounded queue an async iterator drains: closed, or failed with an error. */
class Queue<T> {
  private items: T[] = [];
  private waiting?: { resolve: (r: IteratorResult<T>) => void; reject: (e: unknown) => void };
  private ended = false;
  private failure?: { error: unknown };

  push(x: T): void {
    if (this.ended) return;
    if (this.waiting) {
      const w = this.waiting;
      this.waiting = undefined;
      w.resolve({ value: x, done: false });
    } else this.items.push(x);
  }

  close(): void {
    if (this.ended) return;
    this.ended = true;
    this.settle();
  }

  fail(error: unknown): void {
    if (this.ended) return;
    this.ended = true;
    this.failure = { error };
    this.settle();
  }

  next(): Promise<IteratorResult<T>> {
    if (this.items.length) return Promise.resolve({ value: this.items.shift() as T, done: false });
    if (this.ended) return this.failure ? Promise.reject(this.failure.error) : Promise.resolve({ value: undefined, done: true });
    return new Promise((resolve, reject) => { this.waiting = { resolve, reject }; });
  }

  private settle(): void {
    if (!this.waiting || this.items.length) return;
    const w = this.waiting;
    this.waiting = undefined;
    if (this.failure) w.reject(this.failure.error);
    else w.resolve({ value: undefined, done: true });
  }
}

export async function* follow(host: FollowHost, opts: FollowOptions = {}): AsyncGenerator<Frame, void, undefined> {
  const root = opts.root;
  const base = `/v1/apps/${seg(host.app)}/sessions/${seg(host.id)}`;
  yield* run<Frame>(host, opts, {
    path: root === undefined ? `${base}/outbox` : `${base}/roots/${seg(root)}/events`,
    query: (last) => root === undefined
      ? { follow: true, after: last ?? 0, poll: opts.pollMs === undefined ? undefined : `${opts.pollMs}ms` }
      : { cursor: last },
    parse: (ev) => root === undefined ? outboxFrame(ev.event, ev.data, host.names) : tailFrame(ev.event, ev.id, ev.data, root, host.names),
    take: (f, queue) => {
      queue.push(f);
      if (f.type !== 'call_waiting') return;
      host.seen(f.call);
      const task = host.answer(f.call);
      if (!task) return;
      // A refusal of the answer is a frame of its own, a conflict included: the call was answered
      // already (by another tab, another participant), or is no longer pending, and the caller's
      // tool ran for nothing. The client's own repeat never reaches the node (the session answers
      // a call once), and the node accepts the answerer's repeat anyway, so no conflict is benign.
      void task.then(() => undefined, (e: unknown) => {
        const error = e instanceof ArborError ? e : networkError(e);
        queue.push({ type: 'tool_error', callId: f.call.callId, tool: f.call.tool, error });
      });
    },
  });
}

/**
 * A session's ledger as it happens (GET /v1/apps/{app}/sessions/{id}/ledger?follow=true), for a caller
 * who reads the ledger (an operator, a role granted ledger.read). Reconnects as follow() does, from
 * the last `ledger` frame's position.
 */
export async function* followLedger(host: FollowHost, opts: LedgerFollowOptions = {}): AsyncGenerator<LedgerFrame, void, undefined> {
  yield* run<LedgerFrame>(host, opts, {
    path: `/v1/apps/${seg(host.app)}/sessions/${seg(host.id)}/ledger`,
    query: (last) => ({ follow: true, after: last ?? 0, poll: opts.pollMs === undefined ? undefined : `${opts.pollMs}ms` }),
    parse: (ev) => ledgerFrame(ev.event, ev.data),
    take: (f, queue) => queue.push(f),
  });
}

interface Stream<T> {
  path: string;
  /** the query of a connection, from the last id seen */
  query(last: string | undefined): Record<string, string | number | boolean | undefined>;
  parse(ev: { event: string; id?: string; data: unknown }): T | undefined;
  take(frame: T, queue: Queue<T>): void;
}

async function* run<T>(host: FollowHost, opts: { from?: number | string; signal?: AbortSignal }, spec: Stream<T>): AsyncGenerator<T, void, undefined> {
  if (opts.signal?.aborted) return;
  const ctl = new AbortController();
  const onAbort = () => ctl.abort();
  opts.signal?.addEventListener('abort', onAbort, { once: true });
  const queue = new Queue<T>();
  void pump(host, opts, ctl.signal, queue, spec);
  try {
    for (;;) {
      const r = await queue.next();
      if (r.done) return;
      yield r.value;
    }
  } finally {
    ctl.abort();
    opts.signal?.removeEventListener('abort', onAbort);
  }
}

async function pump<T>(host: FollowHost, opts: { from?: number | string }, signal: AbortSignal, queue: Queue<T>, spec: Stream<T>): Promise<void> {
  const path = spec.path;
  let last = opts.from === undefined ? undefined : String(opts.from);
  let resumed = false;
  let failures = 0;

  for (;;) {
    if (signal.aborted) return queue.close();
    let failure: ArborError;
    try {
      const query = spec.query(last);
      const res = await host.transport.send('GET', path, {
        query, accept: 'text/event-stream', signal,
        ...(resumed && last !== undefined ? { headers: { 'Last-Event-ID': last } } : {}),
      });
      if (!res.body) throw new ArborError({ code: 'client.network', reason: 'the stream has no body', retryable: true });
      // a stream that delivered something (an event, or the node's
      // keep-alive) was live: the backoff starts over. One that ends having
      // delivered nothing is backed off like any failure, so it never spins.
      const live = () => { failures = 0; };
      for await (const ev of readSSE(res.body, live)) {
        live();
        if (ev.id !== undefined) last = ev.id;
        let data: unknown;
        try { data = JSON.parse(ev.data); } catch { continue; }
        const f = spec.parse({ event: ev.event, id: ev.id, data });
        if (f) spec.take(f, queue);
      }
      // the stream ended with no word that it was done (it has none to say): a cut
      throw new ArborError({ code: 'client.network', reason: 'the stream ended', retryable: true });
    } catch (e) {
      if (signal.aborted) return queue.close();
      failure = e instanceof ArborError ? e : networkError(e);
    }
    failures++;
    if (!failure.retryable || failures > host.reconnect.attempts) return queue.fail(failure);
    const { minDelayMs, maxDelayMs } = host.reconnect;
    await host.sleep(Math.min(minDelayMs * 2 ** (failures - 1), maxDelayMs), signal);
    resumed = true;
  }
}
