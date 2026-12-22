// A session's view follows by forward reads on the node (data/follow.ts): the
// ledger follow is the signal, the view is read forward from its own `newer`
// (`after` and `state`), on every signal while the node says it served the
// view by `fold` and at most once a second otherwise (`reference`, or nothing
// said: console ask S25), on while the node says `more`, never while the
// document is hidden; the five-second poll stays for a stream that is down, an
// ended session (no stream at all) and the mock. No session is long by its
// size any more: the path that served it says what a read costs. Driven here through the Ledger's newest page on a fake node
// (the served forward body, testdata/views/view.ledger.after.operator.json),
// on vitest's fake clock: nothing waits on the wall clock.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import afterJson from '../api/__fixtures__/view-ledger-after.json';
import type { WireSessionLedger } from '../api/journalWire';
import { FORWARD_EVERY_MS, useFollowedView } from '../follow';
import { ledgerFollow, ledgerLoaders } from '../ledger';
import { API_REFETCH_MS } from '../useView';
import { atLeastOf, forgetWrites, noteWrite } from '../atLeast';
import type { SessionLedgerRead } from '../ledgerViews';

const W = afterJson as unknown as WireSessionLedger;
const { app, id } = W.head;
/**
 * The path the fake node says served a read. The served body says `fold`; the
 * pacing tests below run on `reference` (what the once-a-second rule now
 * applies to) unless they say otherwise.
 */
const FOLD = { by: 'fold' } as const;
const REF = { by: 'reference', cause: 'oversized' } as const;
/** The newest page: steps 18 and 19, read up to position 50. */
const newestW = (over: Partial<WireSessionLedger> = {}): WireSessionLedger => ({ ...W, served: REF, rows: W.rows.slice(0, 2), turns: W.turns!.slice(0, 1), newer: { after: 50, state: 'S0' }, ...over });
/** The forward read from 50: step 19 sent again unchanged, then 20 to 23. */
const forwardW: WireSessionLedger = { ...W, served: REF, rows: W.rows.slice(1), newer: { after: 62, state: 'S1' } };
/** A forward read inside the node's floor: nothing, the cursor where it was. */
const stillW = (after: number, state: string, served: WireSessionLedger['served'] = REF): WireSessionLedger => ({ ...W, ...(served ? { served } : {}), rows: [], turns: [], newer: { after, state } });
/** A body from an older node: it says nothing of its path. */
const unsaid = (w: WireSessionLedger): WireSessionLedger => { const { served: _s, ...rest } = w; return rest; };

/** A node: the views as `serve` answers them, and the session's follow as a stream the test writes frames to. */
function fakeNode() {
  const urls: string[] = [];
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  const node = {
    urls,
    down: false,
    /** How long a forward read takes on the fake clock, ms. */
    latency: 0,
    /** Forward reads' starts and ends, in order (`s1`, `e1`, …). */
    log: [] as string[],
    serve: (url: string): WireSessionLedger => (url.includes('after=') ? stillW(50, 'S0') : newestW()),
    /** The forward reads asked for. */
    forward: () => urls.filter((u) => u.includes('/view/ledger') && u.includes('after=')),
    /** The newest page's reads (the first and the poll's). */
    newest: () => urls.filter((u) => u.includes('/view/ledger') && !u.includes('after=')),
    /** The follows opened. */
    follows: () => urls.filter((u) => u.includes('/ledger?follow=true')),
    frame(event: string, frameId?: string) {
      streams.at(-1)!.enqueue(new TextEncoder().encode(`event: ${event}\n${frameId ? `id: ${frameId}\n` : ''}data: {}\n\n`));
    },
    drop() { streams.at(-1)!.error(new TypeError('the connection dropped')); },
  };
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = String(input instanceof Request ? input.url : input);
    urls.push(url);
    if (url.includes('/ledger?follow=true')) {
      if (node.down) throw new TypeError('Failed to fetch');
      const body = new ReadableStream<Uint8Array>({
        start(c) {
          streams.push(c);
          init?.signal?.addEventListener('abort', () => { try { c.error(new DOMException('aborted', 'AbortError')); } catch { /* closed */ } });
        },
      });
      return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
    }
    if (url.includes('/view/ledger') && url.includes('after=') && node.latency > 0) {
      const n = node.log.filter((l) => l.startsWith('s')).length + 1;
      node.log.push(`s${n}`);
      await new Promise((r) => setTimeout(r, node.latency));
      node.log.push(`e${n}`);
    }
    return new Response(JSON.stringify(node.serve(url)), { status: 200, headers: { 'Content-Type': 'application/json' } });
  });
  return node;
}

/** Every view the probe was handed, in order: a change is a new object. */
let seen: SessionLedgerRead[] = [];

function Probe() {
  const q = useFollowedView(app, id, ['session.ledger', app, id], ledgerLoaders(app, id), ledgerFollow(app, id));
  if (q.data && seen.at(-1) !== q.data) seen.push(q.data);
  return <p data-testid="probe">{q.data ? `${q.data.rows.map((r) => r.step).join(',')}|${q.following ? 'following' : 'polling'}` : 'reading'}</p>;
}

function start(source: 'api' | 'mock' = 'api') {
  const { hook, searchHook } = memoryLocation({ path: `/?source=${source}` });
  return render(<QueryClientProvider client={new QueryClient()}><Router hook={hook} searchHook={searchHook}><Probe /></Router></QueryClientProvider>);
}
const probe = () => screen.getByTestId('probe').textContent;
const tick = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
let visibility: DocumentVisibilityState = 'visible';
const setVisibility = async (v: DocumentVisibilityState) => {
  visibility = v;
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')); await vi.advanceTimersByTimeAsync(0); });
};

/** Started, the stream open and its first read (a (re)connect is a "something may have changed") done, the throttle's second past. */
async function following(node: ReturnType<typeof fakeNode>) {
  start();
  await tick();
  await tick();
  expect(probe()).toBe('18,19|following');
  expect(node.follows()).toHaveLength(1);
  // the stream's opening is itself a signal: one read forward
  expect(node.forward()).toHaveLength(1);
  await tick(FORWARD_EVERY_MS);
}

beforeEach(() => {
  vi.useFakeTimers();
  forgetWrites();
  seen = [];
  visibility = 'visible';
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('the signal and the forward read', () => {
  it('the follow is opened from the view\'s own cursor; a frame leads to one forward read sending `after` and `state`, and what it brings is applied', async () => {
    const node = fakeNode();
    await following(node);
    expect(node.follows()[0]).toBe(`/v1/apps/${app}/sessions/${id}/ledger?follow=true&after=50`);
    const before = node.forward().length;
    node.serve = (url) => (url.includes('after=') ? forwardW : newestW());
    node.frame('ledger', '53');
    await tick();
    expect(node.forward()).toHaveLength(before + 1);
    expect(node.forward().at(-1)).toBe(`/v1/apps/${app}/sessions/${id}/view/ledger?limit=200&after=50&state=S0`);
    expect(probe()).toBe('18,19,20,21,22,23|following');
    // the next read starts from what that read served
    await tick(FORWARD_EVERY_MS);
    node.frame('agent');
    await tick();
    expect(node.forward().at(-1)).toMatch(/&after=62&state=S1$/);
  });

  it('on the reference path ten frames in a second lead to two reads at most: one at once, one trailing', async () => {
    const node = fakeNode();
    await following(node);
    const before = node.forward().length;
    for (let i = 0; i < 10; i++) {
      node.frame('ledger', String(51 + i));
      await tick(90);
    }
    expect(node.forward()).toHaveLength(before + 1);
    await tick(FORWARD_EVERY_MS);
    expect(node.forward()).toHaveLength(before + 2);
    await tick(FORWARD_EVERY_MS * 3);
    expect(node.forward()).toHaveLength(before + 2);
  });

  it('a model\'s streaming text (`delta`) is no signal', async () => {
    const node = fakeNode();
    await following(node);
    const before = node.forward().length;
    node.frame('delta');
    await tick(FORWARD_EVERY_MS * 2);
    expect(node.forward()).toHaveLength(before);
  });

  it('`more: true` reads on from the cut at once', async () => {
    const node = fakeNode();
    await following(node);
    node.serve = (url) => {
      if (url.includes('after=50')) return { ...W, rows: W.rows.slice(1, 3), turns: W.turns!.slice(0, 1), newer: { after: 53, state: 'S1', more: true } };
      if (url.includes('after=53')) return { ...W, rows: W.rows.slice(3), newer: { after: 62, state: 'S1' } };
      return newestW();
    };
    const before = node.forward().length;
    node.frame('ledger', '62');
    await tick();
    expect(node.forward().slice(before).map((u) => u.replace(/^.*limit=200&/, ''))).toEqual(['after=50&state=S0', 'after=53&state=S1']);
    expect(probe()).toBe('18,19,20,21,22,23|following');
  });

  it('a read whose cursor did not move (the node\'s floor) changes nothing: the view is the same object', async () => {
    const node = fakeNode();
    await following(node);
    const views = seen.length;
    node.frame('ledger', '51');
    await tick();
    expect(node.forward().at(-1)).toMatch(/after=50&state=S0$/);
    expect(seen).toHaveLength(views);
    expect(probe()).toBe('18,19|following');
  });

  it('nothing is read while the document is hidden, and one read when it shows again', async () => {
    const node = fakeNode();
    await following(node);
    await setVisibility('hidden');
    const before = node.forward().length;
    node.frame('ledger', '51');
    node.frame('agent');
    await tick(API_REFETCH_MS * 2);
    expect(node.forward()).toHaveLength(before);
    expect(node.newest()).toHaveLength(1);
    await setVisibility('visible');
    await tick();
    expect(node.forward()).toHaveLength(before + 1);
    await tick(FORWARD_EVERY_MS * 2);
    expect(node.forward()).toHaveLength(before + 1);
  });

  it('while it follows, the newest page is not polled', async () => {
    const node = fakeNode();
    await following(node);
    await tick(API_REFETCH_MS * 3);
    expect(node.newest()).toHaveLength(1);
  });
});

describe('the path that served the view sets the pace (S25)', () => {
  it('a fold view reads forward on each of three signals 100 ms apart, one read at a time: the second starts after the first resolves', async () => {
    const node = fakeNode();
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', FOLD) : newestW({ served: FOLD }));
    await following(node);
    node.latency = 150;
    node.log.length = 0;
    const before = node.forward().length;
    for (let i = 0; i < 3; i++) {
      node.frame('ledger', String(51 + i));
      await tick(100);
    }
    await tick(1000);
    expect(node.forward()).toHaveLength(before + 3);
    expect(node.log).toEqual(['s1', 'e1', 's2', 'e2', 's3', 'e3']);
    // nothing queued behind them
    await tick(FORWARD_EVERY_MS * 3);
    expect(node.forward()).toHaveLength(before + 3);
  });

  it('a reference view makes at most two forward reads in a second for ten signals, whatever its cause', async () => {
    for (const served of [REF, { by: 'reference' } as const, { by: 'reference', cause: 'grades' } as const]) {
      const node = fakeNode();
      node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', served) : newestW({ served }));
      const r = start();
      await tick(); await tick(); await tick(FORWARD_EVERY_MS);
      const before = node.forward().length;
      for (let i = 0; i < 10; i++) { node.frame('ledger', String(51 + i)); await tick(90); }
      expect(node.forward().length - before).toBeLessThanOrEqual(2);
      expect(node.forward().length - before).toBe(1);
      r.unmount();
      vi.restoreAllMocks();
    }
  });

  it('a view whose node says nothing of its path (an older node) is paced as reference', async () => {
    const node = fakeNode();
    node.serve = (url) => unsaid(url.includes('after=') ? stillW(50, 'S0') : newestW());
    await following(node);
    const before = node.forward().length;
    for (let i = 0; i < 10; i++) { node.frame('ledger', String(51 + i)); await tick(90); }
    expect(node.forward()).toHaveLength(before + 1);
    await tick(FORWARD_EVERY_MS);
    expect(node.forward()).toHaveLength(before + 2);
  });

  it('a view that turns from fold to reference on a forward read is spaced from then on, and back again when it turns fold', async () => {
    const node = fakeNode();
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', FOLD) : newestW({ served: FOLD }));
    await following(node);
    // folded: two signals, two reads
    const b0 = node.forward().length;
    node.frame('ledger', '51'); await tick(10);
    node.frame('ledger', '52'); await tick(10);
    expect(node.forward()).toHaveLength(b0 + 2);
    // the next read says the session turned oversized
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', REF) : newestW({ served: REF }));
    node.frame('ledger', '53'); await tick(10);
    const b1 = node.forward().length;
    expect(b1).toBe(b0 + 3);
    for (let i = 0; i < 5; i++) { node.frame('ledger', String(54 + i)); await tick(100); }
    expect(node.forward()).toHaveLength(b1);
    await tick(FORWARD_EVERY_MS);
    expect(node.forward()).toHaveLength(b1 + 1);
    // and it turns cheap again: the held `reference` spaces the read that finds out, then it is free
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', FOLD) : newestW({ served: FOLD }));
    await tick(FORWARD_EVERY_MS);
    node.frame('ledger', '70'); await tick(10);
    const b2 = node.forward().length;
    node.frame('ledger', '71'); await tick(10);
    node.frame('ledger', '72'); await tick(10);
    expect(node.forward()).toHaveLength(b2 + 2);
  });

  it('a session of 10,000 steps served by fold follows and does not poll (no size makes a session long)', async () => {
    const node = fakeNode();
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0', FOLD) : newestW({ served: FOLD, steps: { count: 10_000 } }));
    start();
    await tick(); await tick();
    expect(probe()).toBe('18,19|following');
    expect(node.follows()).toHaveLength(1);
    const before = node.forward().length;
    await tick(API_REFETCH_MS * 3);
    expect(node.newest()).toHaveLength(1);
    node.frame('ledger', '51'); await tick();
    expect(node.forward()).toHaveLength(before + 1);
  });

  it('a 10,000-step session served by reference follows too, at one read a second, with no poll', async () => {
    const node = fakeNode();
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0') : newestW({ steps: { count: 10_000 } }));
    start();
    await tick(); await tick(); await tick(FORWARD_EVERY_MS);
    expect(probe()).toBe('18,19|following');
    await tick(API_REFETCH_MS * 2);
    expect(node.newest()).toHaveLength(1);
  });
});

describe('where the poll stays', () => {
  it('a dropped stream falls back to the poll while it reconnects, and the follow takes over again when it is back', async () => {
    const node = fakeNode();
    await following(node);
    node.down = true;
    node.drop();
    await tick();
    expect(probe()).toBe('18,19|polling');
    await tick(API_REFETCH_MS + 10);
    expect(node.newest()).toHaveLength(2);
    node.down = false;
    await tick(30_000);
    expect(probe()).toBe('18,19|following');
    const polls = node.newest().length;
    // it reopens from the newest position the page holds
    expect(node.follows().at(-1)).toMatch(/after=50$/);
    await tick(API_REFETCH_MS * 2);
    expect(node.newest()).toHaveLength(polls);
  });

  it('a stream that cannot be opened at all: the poll, as ever', async () => {
    const node = fakeNode();
    node.down = true;
    start();
    await tick();
    expect(probe()).toBe('18,19|polling');
    await tick(API_REFETCH_MS + 10);
    expect(node.newest()).toHaveLength(2);
    expect(node.forward()).toHaveLength(0);
  });

  it('an ended session (closed, archived) opens no stream', async () => {
    for (const state of ['closed', 'archived'] as const) {
      const node = fakeNode();
      node.serve = () => newestW({ head: { ...W.head, state } });
      const r = start();
      await tick();
      await tick(API_REFETCH_MS + 10);
      expect(node.follows()).toHaveLength(0);
      expect(node.forward()).toHaveLength(0);
      r.unmount();
      vi.restoreAllMocks();
    }
  });

  it('the mock is untouched: no stream, no forward read, its own interval', async () => {
    const node = fakeNode();
    start('mock');
    await tick();
    await tick(API_REFETCH_MS * 2);
    expect(node.urls).toEqual([]);
    expect(probe()).toMatch(/\|polling$/);
  });
});

describe('the viewer\'s own write (`at_least`)', () => {
  it('is sent on the newest page, its poll and the forward reads after a write\'s `seq`, and no longer once a read\'s head has reached it', async () => {
    const node = fakeNode();
    noteWrite(app, id, 55);
    // the newest page reaches 50, the first forward read too (the floor), the next 62
    node.serve = (url) => (url.includes('after=') ? stillW(50, 'S0') : newestW());
    start();
    await tick();
    await tick();
    expect(node.newest()[0]).toMatch(/\/view\/ledger\?limit=200&at_least=55$/);
    expect(node.forward()[0]).toMatch(/&after=50&state=S0&at_least=55$/);
    expect(atLeastOf(app, id)).toBe(55);
    node.serve = (url) => (url.includes('after=') ? forwardW : newestW());
    await tick(FORWARD_EVERY_MS);
    node.frame('ledger', '56');
    await tick();
    expect(node.forward().at(-1)).toMatch(/&after=50&state=S0&at_least=55$/);
    expect(atLeastOf(app, id)).toBeUndefined();
    await tick(FORWARD_EVERY_MS);
    node.frame('agent');
    await tick();
    expect(node.forward().at(-1)).toMatch(/&after=62&state=S1$/);
  });

  it('the poll of a stream that is down sends it too', async () => {
    const node = fakeNode();
    noteWrite(app, id, 70);
    node.down = true;
    start();
    await tick();
    await tick(API_REFETCH_MS + 10);
    expect(node.newest().map((u) => u.replace(/^.*\?/, ''))).toEqual(['limit=200&at_least=70', 'limit=200&at_least=70']);
  });
});
