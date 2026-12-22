// The bar's refresh indicator over the page's reads: every view the page has
// mounted on the current source (the query cache's active `design.view`
// queries, the shell's own among them), told as one. Its time is the newest
// successful read; a read in flight turns its glyph; a failed read (the newest
// of the failures, where it is newer than the last success) says "Not
// updating" with the reason, and whether reads stopped (a refusal, useView.ts)
// or keep trying. A click reads every one of them again now.
import { useCallback, useEffect, useState } from 'react';
import { useQueryClient, type Query, type QueryClient } from '@tanstack/react-query';
import { RefreshMark, useNow } from '../RefreshMark';
import { envelopeOf } from './errors';
import { useSource, type Source } from './source';
import { VIEW_KEY, isRefusal } from './useView';

/** What the indicator says, from the page's reads. */
export interface ReadsState {
  at?: number;
  reading: boolean;
  failed?: string;
  stopped: boolean;
}

/** The page's reads, told as one: the newest success, any read in flight, the newest failure newer than every success. */
export function readsOf(queries: readonly Pick<Query, 'state' | 'getObserversCount'>[]): ReadsState {
  const active = queries.filter((q) => q.getObserversCount() > 0);
  let at: number | undefined;
  let reading = false;
  let failure: { at: number; error: unknown } | undefined;
  for (const q of active) {
    const st = q.state;
    if (st.dataUpdatedAt > 0) at = Math.max(at ?? 0, st.dataUpdatedAt);
    if (st.fetchStatus === 'fetching') reading = true;
    if (st.status === 'error' && st.errorUpdatedAt > st.dataUpdatedAt && (!failure || st.errorUpdatedAt > failure.at)) failure = { at: st.errorUpdatedAt, error: st.error };
  }
  if (!failure) return { ...(at !== undefined ? { at } : {}), reading, stopped: false };
  const { reason, code } = envelopeOf(failure.error);
  return { ...(at !== undefined ? { at } : {}), reading, failed: reason || code, stopped: isRefusal(failure.error) };
}

const viewQueries = (qc: QueryClient, source: Source) => qc.getQueryCache().findAll({ queryKey: [VIEW_KEY, source] });

export function ViewRefresh() {
  const qc = useQueryClient();
  const [source] = useSource();
  const [state, setState] = useState<ReadsState>(() => readsOf(viewQueries(qc, source)));
  const now = useNow(1000);
  useEffect(() => {
    let dead = false;
    const read = () => setState(readsOf(viewQueries(qc, source)));
    read();
    // the views' events only: another query's reader (who am I) mounting mid-render must not set this one's state.
    // A view mounting builds its query during its own render and the cache says so at once, so the state is set a
    // microtask later, never inside that render (React: a component updated while another renders).
    const off = qc.getQueryCache().subscribe((e) => {
      if (e.query.queryKey[0] === VIEW_KEY) queueMicrotask(() => { if (!dead) read(); });
    });
    return () => { dead = true; off(); };
  }, [qc, source]);
  const refresh = useCallback(() => { void qc.refetchQueries({ queryKey: [VIEW_KEY, source], type: 'active' }); }, [qc, source]);
  return <RefreshMark {...state} now={now} onRefresh={refresh} />;
}
