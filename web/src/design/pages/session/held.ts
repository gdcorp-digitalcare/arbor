// What a live list shows (the Ledger's and the Activity's): a snapshot held
// still while the reads go on (the owner, 2026-11-12: "I would prefer if
// nothing happens in the UI until you click that button"), or, with Follow on,
// every read as it arrives (a `tail -f`). The snapshot is taken again only by
// the reader: the indicator's click (apply), turning Follow on, and what the
// reader's own acts need (the first read, a filter, earlier pages, a link to
// something the snapshot does not hold: `reset` and `wants`).
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useQueryState } from '../../console/query';

export interface Held<V> {
  /** What the page draws. */
  shown: V;
  /** What the live read holds that the snapshot does not, in words (`3 new steps`); none when nothing is held. */
  newer?: string;
  /** Show what is held: the snapshot becomes the live read. */
  apply: () => void;
  /** How many times the reader applied: a page scrolls to the newest when it moves. */
  applied: number;
}

export function useHeld<V>(live: V, opts: {
  /** The reader's own context (the session, a filter, the earliest loaded): a change takes the live read. */
  reset: string;
  /** Follow on: every read is shown as it arrives. */
  follow: boolean;
  /** The reader asked for something only the live read holds (a deep link past the snapshot). */
  wants?: (shown: V, live: V) => boolean;
  /** What the live read adds, in words, or none when it adds nothing the page draws. */
  newer: (shown: V, live: V) => string | undefined;
}): Held<V> {
  const [snap, setSnap] = useState({ v: live, reset: opts.reset, applied: 0 });
  let cur = snap;
  if ((cur.v !== live || cur.reset !== opts.reset) && (opts.follow || cur.reset !== opts.reset || opts.wants?.(cur.v, live))) {
    // the reader's act: take the live read in this render (React re-renders at once, before anything is painted)
    cur = { v: live, reset: opts.reset, applied: cur.applied };
    setSnap(cur);
  }
  const newer = cur.v === live ? undefined : opts.newer(cur.v, live);
  return {
    shown: cur.v,
    ...(newer ? { newer } : {}),
    apply: () => setSnap({ v: live, reset: opts.reset, applied: cur.applied + 1 }),
    applied: cur.applied,
  };
}

/** `n thing` or `n things`. */
export const counted = (n: number, one: string, many: string) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`;

/** The query key of Follow: `?follow=on`; off by default. */
export const FOLLOW = 'follow';

/**
 * Follow in the URL, and how a list suspends it: any click in the list (a row,
 * a pip, a marble, a link or a button in a row) or focus moving into it turns
 * it off, as a scroll away from the end does (the page's own check).
 */
export function useFollow() {
  const q = useQueryState();
  const follow = q.get(FOLLOW) === 'on';
  const set = (on: boolean) => q.set({ [FOLLOW]: on ? 'on' : null }, { replace: true });
  const suspend = () => { if (new URLSearchParams(window.location.search).get(FOLLOW) === 'on') set(false); };
  return { follow, set, suspend, listProps: { onClickCapture: suspend, onFocusCapture: suspend } };
}

/**
 * Runs `pin` after every render while Follow is on, in the same frame as the
 * render (a layout effect: before the browser paints), and `toNewest` after
 * the reader applies what was held.
 */
export function usePinned(follow: boolean, applied: number, pin: () => void, toNewest: () => void = pin) {
  useLayoutEffect(() => { if (follow) pin(); });
  const last = useRef(applied);
  useEffect(() => {
    if (applied === last.current) return;
    last.current = applied;
    toNewest();
  }, [applied]);
}

/** The nearest ancestor that scrolls vertically, or none (the document does). */
export function scrollerOf(el: HTMLElement | null): HTMLElement | undefined {
  for (let p = el?.parentElement; p; p = p.parentElement) {
    const o = getComputedStyle(p).overflowY;
    if ((o === 'auto' || o === 'scroll') && p.scrollHeight > p.clientHeight) return p;
  }
  return undefined;
}

/** Calls `away` when a scroll anywhere (the document or a frame) leaves `atEnd` false, while `on`. */
export function useScrollAway(on: boolean, atEnd: () => boolean, away: () => void) {
  useEffect(() => {
    if (!on) return;
    const check = () => { if (!atEnd()) away(); };
    window.addEventListener('scroll', check, { capture: true, passive: true });
    return () => window.removeEventListener('scroll', check, { capture: true });
  }, [on]);
}
