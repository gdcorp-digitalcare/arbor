// The Activity page's pages: the newest kept current (data/follow.ts: on the
// node, read forward on the session's stream while it is open and the session
// is not ended, else read again on the view's interval), the older ones read once each as the reader asks for them (Load
// earlier activities, a deep link to an activity before the loaded ones), all
// merged into one view (data/activity.ts mergeActivityPages). The node pages
// by activities, newest last, its cursor `before_activity`; the mock pages the
// same way. A filter to one actor is its own read, its own pages.
import { useCallback, useMemo, useRef, useState } from 'react';
import { useQueries } from '@tanstack/react-query';
import { activityFollow, activityLoaders, activityPageLoaders, mergeActivityPages } from '../../data/activity';
import { useFollowedView } from '../../data/follow';
import { useSource } from '../../data/source';
import { VIEW_KEY } from '../../data/useView';
import { readLate } from './AsOf';
import type { Activity, ActivityCursor, SessionActivityView } from '../../data/activityViews';

export interface ActivityPages {
  /** The pages read so far, as one view. */
  view: SessionActivityView;
  /** Activities before the loaded ones remain: the cursor the next older read takes. */
  next?: ActivityCursor;
  loading: boolean;
  failed?: string;
  /** Read the next older page (once; a second call while it reads does nothing). */
  loadEarlier: () => void;
  /** How many older pages the reader asked for have been read: a held page takes the live read when it moves. */
  earlier: number;
}

export function useActivityPages(app: string, id: string, actor?: string): { pending: boolean; error?: unknown; source: ReturnType<typeof useSource>[0]; pages?: ActivityPages } {
  const newest = useFollowedView(app, id, ['session.activity', app, id, actor ?? ''], activityLoaders(app, id, actor), activityFollow(app, id, actor));
  const [source] = useSource();
  const [cursors, setCursors] = useState<{ key: string; at: ActivityCursor[] }>({ key: '', at: [] });
  const key = `${source}|${app}|${id}|${actor ?? ''}`;
  const at = cursors.key === key ? cursors.at : [];
  const older = useQueries({
    queries: at.map((c) => ({
      queryKey: [VIEW_KEY, source, 'session.activity.page', app, id, actor ?? '', c.beforeActivity],
      queryFn: activityPageLoaders(app, id, c, actor)[source],
      retry: false,
      staleTime: Number.POSITIVE_INFINITY,
    })),
  });
  const loaded = older.map((q) => q.data).filter((d): d is SessionActivityView => d !== undefined);
  const olderKey = older.map((q) => q.dataUpdatedAt).join(',');
  // every activity any read has held, so a refresh never drops what the reader loaded (the Ledger's `seen`)
  const seen = useRef<{ key: string; rows: Map<string, Activity> }>({ key, rows: new Map() });
  if (seen.current.key !== key) seen.current = { key, rows: new Map() };
  // when a read of the node's came back older than it was built: the page says so (AsOf); a current view carries nothing, so it keeps its identity
  const readAt = readLate(newest.data?.asOf, source, newest.dataUpdatedAt);
  const view = useMemo(
    () => (newest.data ? { ...mergeActivityPages(newest.data, loaded, seen.current.rows), ...(readAt !== undefined ? { readAt } : {}) } : undefined),
    [newest.data, olderKey, key, readAt],
  );
  const loading = older.some((q) => q.isPending);
  const failedQ = older.find((q) => q.isError);
  const next = view?.older;
  const loadEarlier = useCallback(() => {
    if (!next) return;
    setCursors((cs) => {
      const list = cs.key === key ? cs.at : [];
      return list.some((c) => c.beforeActivity === next.beforeActivity) ? cs : { key, at: [...list, next] };
    });
  }, [next?.beforeActivity, key]);
  if (newest.isPending) return { pending: true, source };
  if (newest.isError || !view) return { pending: false, error: newest.error, source };
  return {
    pending: false, source,
    pages: {
      view, loading, loadEarlier, earlier: loaded.length,
      ...(next ? { next } : {}),
      ...(failedQ ? { failed: failedQ.error instanceof Error ? failedQ.error.message : 'the read failed' } : {}),
    },
  };
}
