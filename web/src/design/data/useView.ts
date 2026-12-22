// A page's one read: its view, from whichever source is current (source.ts),
// cached per source and key, so switching sources never shows the other's
// data. The page hands both loaders and never knows which ran.
//
// Every view is read again on an interval, on either source, so a page is live
// (uptime, "seen 1s ago", CPU advance between visits): the mock every few
// seconds (it decides when something changed), the node a little slower; a
// session's Ledger and Activity on the node stop it while they follow the
// session by forward reads instead (data/follow.ts).
// react-query pauses the interval in a hidden tab. A read that failed with a
// refusal (the node refused who this browser is, the view is not built, the
// request is wrong, the thing is gone) is not read again on its own: a refusal
// does not change on a retry. Any other failure (the network, a node that is
// down) is read again at a backed-off interval. The refresh indicator in the
// bar (data/ViewRefresh.tsx) says which.
import { useQuery, type Query, type UseQueryResult } from '@tanstack/react-query';
import { envelopeOf } from './errors';
import { useSource, type Source } from './source';

export type Loaders<T> = Record<Source, () => Promise<T>>;

/** How often a mock view is read again. */
export const MOCK_REFETCH_MS = 3000;
/** How often a node's view is read again. */
export const API_REFETCH_MS = 5000;
/** How often a view whose last read failed (not by a refusal) is read again. */
export const FAILED_REFETCH_MS = 30_000;

/** The query key's head every view's key starts with (the refresh indicator finds the page's reads by it). */
export const VIEW_KEY = 'design.view';

/** Whether a failure is a refusal, which a retry would not change: auth, a bad request, not found, a view not built. */
export function isRefusal(e: unknown): boolean {
  if (e === null || e === undefined) return false;
  const { code } = envelopeOf(e);
  return /^(auth|req|not_found)\./.test(code) || code === 'unavailable.view_not_built';
}

/** The interval for a source after a read: none after a refusal, backed off after another failure. */
export function refetchMsOf(source: Source, error: unknown): number | false {
  if (error !== null && error !== undefined) return isRefusal(error) ? false : FAILED_REFETCH_MS;
  return source === 'mock' ? MOCK_REFETCH_MS : API_REFETCH_MS;
}

/**
 * `poll: false` stops the interval on the node's source while the page keeps
 * the view current another way (data/follow.ts: a session's Ledger and
 * Activity, read forward on its stream); the mock's interval never stops.
 */
export function useView<T>(key: readonly unknown[], loaders: Loaders<T>, opts: { poll?: boolean } = {}): UseQueryResult<T> & { source: Source } {
  const [source] = useSource();
  const poll = opts.poll !== false || source === 'mock';
  const q = useQuery({
    queryKey: [VIEW_KEY, source, ...key],
    queryFn: loaders[source],
    // a view's own refusal (unavailable.view_not_built) does not change on a retry
    retry: false,
    refetchInterval: (query: Query<T, Error, T, readonly unknown[]>) => (poll ? refetchMsOf(source, query.state.error) : false),
  });
  return Object.assign(q, { source });
}
