// A view is read again on an interval on either source (the node's a little
// slower than the mock's), and not again after a refusal (it would not change
// on a retry); another failure is read again at a backed-off interval. The
// bar's indicator tells the page's reads as one.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Router } from 'wouter';
import { memoryLocation } from 'wouter/memory-location';
import { API_REFETCH_MS, FAILED_REFETCH_MS, MOCK_REFETCH_MS, isRefusal, refetchMsOf, useView } from '../useView';
import { readsOf } from '../ViewRefresh';
import { ViewError } from '../errors';

describe('the interval', () => {
  it('the mock every few seconds, the node a little slower; none after a refusal; backed off after another failure', () => {
    expect(refetchMsOf('mock', null)).toBe(MOCK_REFETCH_MS);
    expect(refetchMsOf('api', null)).toBe(API_REFETCH_MS);
    expect(API_REFETCH_MS).toBeGreaterThan(0);
    expect(refetchMsOf('api', new ViewError({ code: 'auth.unauthenticated', reason: 'no credentials' }))).toBe(false);
    expect(refetchMsOf('api', new ViewError({ code: 'unavailable.view_not_built', reason: 'not built' }))).toBe(false);
    expect(refetchMsOf('api', new ViewError({ code: 'not_found.session', reason: 'gone' }))).toBe(false);
    expect(refetchMsOf('api', new ViewError({ code: 'unavailable.store', reason: 'down', retryable: true }))).toBe(FAILED_REFETCH_MS);
    expect(refetchMsOf('api', new TypeError('Failed to fetch'))).toBe(FAILED_REFETCH_MS);
    expect([isRefusal(null), isRefusal(new ViewError({ code: 'req.invalid.params', reason: '' })), isRefusal(new ViewError({ code: 'internal.store', reason: '' }))]).toEqual([false, true, false]);
  });
});

describe('useView on the API source', () => {
  beforeEach(() => { vi.useFakeTimers({ shouldAdvanceTime: true }); });
  afterEach(() => { vi.useRealTimers(); });

  function Probe({ load }: { load: () => Promise<number> }) {
    const q = useView(['probe'], { mock: load, api: load });
    return <p>{q.isError ? 'failed' : q.data === undefined ? 'reading' : `read ${q.data}`}</p>;
  }

  function renderProbe(load: () => Promise<number>) {
    const { hook, searchHook } = memoryLocation({ path: '/?source=api' });
    const qc = new QueryClient();
    return render(<QueryClientProvider client={qc}><Router hook={hook} searchHook={searchHook}><Probe load={load} /></Router></QueryClientProvider>);
  }

  it('reads the view again on its interval, so the page is live on a node too', async () => {
    let n = 0;
    renderProbe(async () => ++n);
    expect(await screen.findByText('read 1')).toBeTruthy();
    await act(async () => { await vi.advanceTimersByTimeAsync(API_REFETCH_MS + 50); });
    expect(await screen.findByText('read 2')).toBeTruthy();
    await act(async () => { await vi.advanceTimersByTimeAsync(API_REFETCH_MS + 50); });
    expect(await screen.findByText('read 3')).toBeTruthy();
  });

  it('a refusal is not read again on its own', async () => {
    const load = vi.fn(async (): Promise<number> => { throw new ViewError({ code: 'auth.forbidden', reason: 'no scope' }); });
    renderProbe(load);
    expect(await screen.findByText('failed')).toBeTruthy();
    await act(async () => { await vi.advanceTimersByTimeAsync(API_REFETCH_MS * 4); });
    expect(load).toHaveBeenCalledTimes(1);
  });
});

describe('the indicator\'s reading of the page\'s reads', () => {
  const q = (state: Partial<{ dataUpdatedAt: number; errorUpdatedAt: number; fetchStatus: string; status: string; error: unknown }>, observers = 1) => ({
    state: { dataUpdatedAt: 0, errorUpdatedAt: 0, fetchStatus: 'idle', status: 'success', error: null, ...state },
    getObserversCount: () => observers,
  }) as unknown as Parameters<typeof readsOf>[0][number];

  it('the newest success; any read in flight; only the active reads', () => {
    expect(readsOf([q({ dataUpdatedAt: 100 }), q({ dataUpdatedAt: 300 }), q({ dataUpdatedAt: 900 }, 0)])).toEqual({ at: 300, reading: false, stopped: false });
    expect(readsOf([q({ dataUpdatedAt: 100, fetchStatus: 'fetching' })]).reading).toBe(true);
    expect(readsOf([])).toEqual({ reading: false, stopped: false });
  });

  it('a failure newer than the last success says Not updating with its reason, and whether reads stopped', () => {
    const refused = readsOf([q({ dataUpdatedAt: 100, errorUpdatedAt: 200, status: 'error', error: new ViewError({ code: 'auth.unauthenticated', reason: 'no credentials' }) })]);
    expect(refused).toMatchObject({ at: 100, failed: 'no credentials', stopped: true });
    const down = readsOf([q({ errorUpdatedAt: 200, status: 'error', error: new TypeError('Failed to fetch') })]);
    expect(down).toMatchObject({ failed: 'Failed to fetch', stopped: false });
    // a failure the next read healed is no failure
    expect(readsOf([q({ dataUpdatedAt: 300, errorUpdatedAt: 200, status: 'error' })]).failed).toBeUndefined();
  });
});
