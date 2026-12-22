// Reads of one view key share one forward read (data/follow.ts useForwardReads):
// the Activity page reads view/activity twice when no actor is chosen (the
// whole session's and the actor filter's, one key), and a signal must still
// ask the node once; a chosen actor is another key and reads its own. Driven on
// a fake node and vitest's fake clock, as follow.test.tsx.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import fixture from '../api/__fixtures__/view-activity-after.json';
import { activityFollow, activityLoaders } from '../activity';
import { FORWARD_EVERY_MS, useFollowedView } from '../follow';
import { forgetWrites } from '../atLeast';

const W = fixture as unknown as { head: { app: string; id: string } };
const { app, id } = W.head;

function fakeNode() {
  const urls: string[] = [];
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = String(input instanceof Request ? input.url : input);
    urls.push(url);
    if (url.includes('/ledger?follow=true')) {
      const body = new ReadableStream<Uint8Array>({
        start(c) {
          streams.push(c);
          init?.signal?.addEventListener('abort', () => { try { c.error(new DOMException('aborted', 'AbortError')); } catch { /* closed */ } });
        },
      });
      return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
    }
    return new Response(JSON.stringify(fixture), { status: 200, headers: { 'Content-Type': 'application/json' } });
  });
  return {
    forward: (actor?: string) => urls.filter((u) => u.includes('/view/activity') && u.includes('after=') && (actor ? u.includes(`actor=${actor}`) : !u.includes('actor='))),
    frame: () => streams.at(-1)!.enqueue(new TextEncoder().encode('event: ledger\nid: 99\ndata: {}\n\n')),
  };
}

function Reader({ actor }: { actor?: string }) {
  useFollowedView(app, id, ['session.activity', app, id, actor ?? ''], activityLoaders(app, id, actor), activityFollow(app, id, actor));
  return null;
}

const tick = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

function start(readers: (string | undefined)[]) {
  const { hook, searchHook } = memoryLocation({ path: '/?source=api' });
  const qc = new QueryClient();
  const tree = (rs: (string | undefined)[]) => (
    <QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}>{rs.map((a, i) => <Reader key={i} actor={a} />)}</Router></QueryClientProvider>
  );
  const r = render(tree(readers));
  return { again: (rs: (string | undefined)[]) => r.rerender(tree(rs)) };
}

beforeEach(() => { vi.useFakeTimers(); forgetWrites(); });
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

describe('one forward read per view key', () => {
  it('two readers of one key (the Activity with no actor) ask the node once per signal; a third changes nothing', async () => {
    const node = fakeNode();
    start([undefined, undefined, undefined]);
    await tick(); await tick(); await tick(FORWARD_EVERY_MS);
    const before = node.forward().length;
    node.frame();
    await tick();
    expect(node.forward()).toHaveLength(before + 1);
    await tick(FORWARD_EVERY_MS);
    node.frame();
    await tick();
    expect(node.forward()).toHaveLength(before + 2);
  });

  it('a chosen actor is another key: each reads its own URL once per signal', async () => {
    const node = fakeNode();
    start([undefined, 'ana']);
    await tick(); await tick(); await tick(FORWARD_EVERY_MS);
    const whole = node.forward().length;
    const ana = node.forward('ana').length;
    node.frame();
    await tick();
    expect(node.forward()).toHaveLength(whole + 1);
    expect(node.forward('ana')).toHaveLength(ana + 1);
  });

  it('unmounting one of two sharers does not stop the other', async () => {
    const node = fakeNode();
    const s = start([undefined, undefined]);
    await tick(); await tick(); await tick(FORWARD_EVERY_MS);
    s.again([undefined]);
    await tick(); await tick(FORWARD_EVERY_MS);
    const before = node.forward().length;
    node.frame();
    await tick();
    expect(node.forward()).toHaveLength(before + 1);
    s.again([undefined, undefined]);
    await tick(FORWARD_EVERY_MS);
    const mid = node.forward().length;
    node.frame();
    await tick();
    expect(node.forward()).toHaveLength(mid + 1);
  });
});
