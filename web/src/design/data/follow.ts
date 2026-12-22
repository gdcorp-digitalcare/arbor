// Following a session by forward reads (docs/console-handoff.md, the entries of
// 2026-11-14 to 2026-11-16 on `?after=`, `newer.state` and the floor): the
// session's ledger follow is the signal that something changed, and the view is
// read forward from the cursor it last served (`newer`), never built from the
// frames. The Ledger and the Activity follow this way on the node's source;
// the five-second poll (useView) stays where the forward read may not go:
// a stream that is down, an ended session, the mock. How often it reads
// forward follows the path the node says served the view's latest read
// (`served`, console ask S25): on every signal while `fold`, at most once a
// second otherwise (`reference`, or a node that does not say).
//
// The signal: GET /v1/apps/{app}/sessions/{id}/ledger?follow=true, through
// the operator's door (infra/api.ts streamEvents; the journal's route, its
// one action ledger.read), opened from the view's own cursor so the node does
// not replay what the page holds. One stream per session for every view on
// the page that follows it (the Activity's two reads), kept in this module as
// identity.ts keeps who the console acts as, and closed with the last.
import { useEffect, useRef, useState } from 'react';
import { useQueryClient, type QueryClient, type QueryKey, type UseQueryResult } from '@tanstack/react-query';
import { streamEvents } from '../../infra/api';
import { useSource, type Source } from './source';
import { useView, VIEW_KEY, type Loaders } from './useView';
import type { ServedPath } from './views';

/** At most one forward read of a view this often while it follows and the node does not say `fold`. */
export const FORWARD_EVERY_MS = 1000;

/** How many reads one forward read may go on for while the node says `more`, before it waits for the next frame. */
const MORE_READS = 20;

/** The frames that say the session moved: the follow's own. A model's text streaming (`delta`) and a tool's progress change neither view. */
const SIGNAL_FRAMES = new Set(['ledger', 'step', 'agent', 'session']);

/** Where a view's forward read starts: the node's `newer`. `state` is opaque, sent back as served. */
export interface ForwardCursor {
  after: number;
  state?: string;
  more?: boolean;
}

/** A session's follow: whether it is open now, and a subscription to its signal. */
export interface SessionSignal {
  open: boolean;
  /** `poke` runs on every frame that says the session moved, and when the stream (re)opens. */
  subscribe: (poke: () => void) => () => void;
}

interface Stream {
  refs: number;
  open: boolean;
  /** The last ledger frame's position. */
  last?: number;
  pokes: Set<() => void>;
  watchers: Set<() => void>;
  froms: Set<() => number | undefined>;
  ctl: AbortController;
}

const streams = new Map<string, Stream>();
const keyOf = (app: string, id: string) => `${app}\u0000${id}`;

/** The ledger follow of a session, resumed from the newest position its followers hold. */
export const followPath = (app: string, id: string, after: number) =>
  `/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/ledger?follow=true&after=${after}`;

function acquire(app: string, id: string, from: () => number | undefined): () => void {
  const k = keyOf(app, id);
  const was = streams.get(k);
  const s: Stream = was ?? { refs: 0, open: false, pokes: new Set(), watchers: new Set(), froms: new Set(), ctl: new AbortController() };
  s.refs += 1;
  s.froms.add(from);
  if (!was) {
    const made = s;
    streams.set(k, made);
    const after = () => Math.max(made.last ?? 0, ...[...made.froms].map((f) => f() ?? 0));
    const poke = () => { for (const p of [...made.pokes]) p(); };
    void streamEvents(() => followPath(app, id, after()), (f) => {
      if (!SIGNAL_FRAMES.has(f.event)) return;
      if (f.event === 'ledger' && f.id !== undefined && /^\d+$/.test(f.id)) made.last = Math.max(made.last ?? 0, Number(f.id));
      poke();
    }, {
      signal: made.ctl.signal,
      onOpen: (open) => {
        made.open = open;
        for (const w of [...made.watchers]) w();
        // a (re)connect: something may have changed while it was down
        if (open) poke();
      },
    });
  }
  const held = s;
  return () => {
    held.froms.delete(from);
    held.refs -= 1;
    if (held.refs === 0) {
      held.ctl.abort();
      if (streams.get(k) === held) streams.delete(k);
    }
  };
}

/** The session's follow while `on` (the stream opened from `from`, the view's cursor); closed, and open false, while off. */
export function useSessionSignal(app: string, id: string, on: boolean, from: () => number | undefined): SessionSignal {
  const [open, setOpen] = useState(false);
  const fromRef = useRef(from);
  fromRef.current = from;
  useEffect(() => {
    if (!on) { setOpen(false); return; }
    const release = acquire(app, id, () => fromRef.current());
    const s = streams.get(keyOf(app, id))!;
    const watch = () => setOpen(s.open);
    s.watchers.add(watch);
    watch();
    return () => { s.watchers.delete(watch); release(); setOpen(false); };
  }, [app, id, on]);
  const subscribe = (poke: () => void) => {
    const s = streams.get(keyOf(app, id));
    if (!s) return () => undefined;
    s.pokes.add(poke);
    return () => { s.pokes.delete(poke); };
  };
  return { open: on && open, subscribe };
}

/** How a view follows by forward reads. */
export interface Forward<T> {
  /** Where the view's forward read starts; none: it cannot read forward. */
  cursor: (v: T) => ForwardCursor | undefined;
  /** The read from a cursor (`after` and `state` both). */
  read: (c: ForwardCursor) => Promise<T>;
  /** The view with a forward read applied: the view itself when nothing it holds changed. */
  apply: (held: T, page: T) => T;
  /** The path that served the view's latest read (a forward read's replaces the held one); none: not said. */
  served: (v: T) => ServedPath | undefined;
}

/**
 * Reads a view forward on its session's signal while `on`: one read at a time
 * and, unless its latest read was served by `fold`, at most one every
 * FORWARD_EVERY_MS (a signal inside the interval, or while a read is in
 * flight, schedules one trailing read, never more), read on at once while the
 * node says `more`, nothing while
 * the document is hidden and one read when it shows again. What a read brings
 * is applied to the view's query (setQueryData, so its read time moves even
 * when nothing changed: the page's `as of` stays true); a read whose cursor did
 * not move (the node's floor holding the view) changes nothing else. A read
 * that fails, or that finds the view read again meanwhile, is asked again on the
 * next signal.
 */
export function useForwardReads<T>(key: QueryKey, on: boolean, signal: SessionSignal, forward: Forward<T>): void {
  const qc = useQueryClient();
  const f = useRef(forward);
  f.current = forward;
  const s = useRef(signal);
  s.current = signal;
  const k = JSON.stringify(key);
  useEffect(() => {
    if (!on) return;
    return share(qc, key, k, { forward: () => f.current, signal: () => s.current });
  }, [on, k, signal.open]);
}

/** One reader of a view's key: where to read it forward and which signal wakes it. */
interface Sharer {
  forward: () => Forward<any>;
  signal: () => SessionSignal;
}

/** The forward read of one view key, run once for every reader of it. */
interface Runner {
  sharers: Set<Sharer>;
  /** The sharer whose signal the runner listens to (any of them: one session's stream). */
  owner?: Sharer;
  off?: () => void;
  poke: () => void;
  stop: () => void;
}

const runners = new WeakMap<QueryClient, Map<string, Runner>>();

/**
 * Joins the forward read of `key`, started by its first reader and stopped
 * with its last: readers of one key (the Activity's whole-session read and its
 * actor filter's, with no actor chosen) share one runner, so the node is asked
 * once per signal however many read the key. The runner listens to one
 * sharer's signal (all of one key follow one session's); when that one leaves
 * it listens to another's. Returns the way out.
 */
function share(qc: QueryClient, key: QueryKey, k: string, me: Sharer): () => void {
  let held = runners.get(qc);
  if (!held) runners.set(qc, (held = new Map()));
  const map = held;
  let run = map.get(k);
  if (!run) {
    const made = start(qc, key, () => { if (map.get(k) === made) map.delete(k); });
    run = made;
    map.set(k, made);
  }
  const r = run;
  r.sharers.add(me);
  const listen = () => {
    r.off?.();
    r.owner = [...r.sharers][0];
    r.off = r.owner?.signal().subscribe(r.poke);
  };
  if (!r.owner) {
    listen();
    // the stream has just opened (or opened again): something may have changed while it was not
    r.poke();
  }
  return () => {
    r.sharers.delete(me);
    if (r.sharers.size === 0) { r.stop(); return; }
    if (r.owner === me) listen();
  };
}

function start(qc: QueryClient, key: QueryKey, forget: () => void): Runner {
  const sharers = new Set<Sharer>();
  let dead = false;
  let busy = false;
  let pending = false;
  let last = Number.NEGATIVE_INFINITY;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const r: Runner = { sharers, poke: () => poke(), stop: () => undefined };
  const how = () => (r.owner ?? [...sharers][0])?.forward();
  const hidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden';
  const run = async () => {
    busy = true;
    last = Date.now();
    try {
      for (let i = 0; i < MORE_READS && !dead; i++) {
        const f = how();
        const held = qc.getQueryData<unknown>(key);
        const c = held === undefined || !f ? undefined : f.cursor(held);
        if (!f || held === undefined || !c) break;
        const page = await f.read(c);
        if (dead) return;
        if (qc.getQueryData<unknown>(key) !== held) { pending = true; break; }
        const next = f.apply(held, page);
        qc.setQueryData<unknown>(key, next);
        const now = f.cursor(next);
        if (!f.cursor(page)?.more || !now || now.after === c.after) break;
      }
    } catch { /* the next signal asks again */ }
    busy = false;
    if (pending && !dead) { pending = false; poke(); }
  };
  function poke() {
    if (dead) return;
    if (busy) { pending = true; return; }
    if (hidden()) return;
    // the spacing follows the latest read's path: a fold read is cheap, anything else (or nothing said) a whole assembly
    const f = how();
    const held = qc.getQueryData<unknown>(key);
    const every = f && held !== undefined && f.served(held)?.by === 'fold' ? 0 : FORWARD_EVERY_MS;
    const wait = last + every - Date.now();
    if (wait <= 0) { void run(); return; }
    timer ??= setTimeout(() => { timer = undefined; poke(); }, wait);
  }
  const shown = () => { if (!hidden()) poke(); };
  document.addEventListener('visibilitychange', shown);
  r.stop = () => {
    dead = true;
    r.off?.();
    document.removeEventListener('visibilitychange', shown);
    if (timer !== undefined) clearTimeout(timer);
    forget();
  };
  return r;
}

/** How a page's view follows: its forward read, and the rule that keeps the poll. */
export interface Followed<T> extends Forward<T> {
  /** The session has ended (closed, archived): no stream is opened. */
  ended: (v: T) => boolean;
}

/** Whether a view on a source may follow by forward reads: the node's, a session not ended, with a cursor. */
export function mayFollow<T>(source: Source, v: T | undefined, how: Pick<Followed<T>, 'ended' | 'cursor'>): boolean {
  return source === 'api' && v !== undefined && !how.ended(v) && how.cursor(v) !== undefined;
}

/**
 * A view of a session (useView) that, on the node's source, follows by
 * forward reads while the session's stream is open (no poll then), and polls
 * as ever otherwise: an ended session, a stream that cannot open
 * or is reconnecting, the mock. `following` says which.
 */
export function useFollowedView<T>(app: string, id: string, key: readonly unknown[], loaders: Loaders<T>, how: Followed<T>): UseQueryResult<T> & { source: Source; following: boolean } {
  const [source] = useSource();
  const qc = useQueryClient();
  const full = [VIEW_KEY, source, ...key];
  const want = mayFollow(source, qc.getQueryData<T>(full), how);
  const signal = useSessionSignal(app, id, want, () => {
    const v = qc.getQueryData<T>(full);
    return v === undefined ? undefined : how.cursor(v)?.after;
  });
  const following = want && signal.open;
  const q = useView(key, loaders, { poll: !following });
  useForwardReads(full, following, signal, how);
  return Object.assign(q, { following });
}
