// "as of 16:04:32": the line a Ledger or an Activity shows when its view is not
// live. The node may serve either up to ten seconds old on a long session (the
// book it has in hand, with the `as_of` it was built at), so a view read more
// than two seconds after it was built says when it was built; a current view
// says nothing. The read's time is the query's (`readAt`, set by the page's
// reads on the node's source), not a new clock.
import { Text, Tooltip } from '../..';
import { formatClock } from '../../values/format';
import type { Source } from '../../data/source';

/** How much older than its read a view may be before the page says so, in ms. */
export const STALE_MS = 2000;

/** The read's time when the view was built more than STALE_MS before it, on the node's source; else none. */
export function readLate(asOf: string | undefined, source: Source, readAt: number): number | undefined {
  if (source !== 'api' || asOf === undefined || readAt <= 0) return undefined;
  return readAt - Date.parse(asOf) > STALE_MS ? readAt : undefined;
}

export function AsOf({ view }: { view: { asOf: string; readAt?: number } }) {
  if (view.readAt === undefined || !(view.readAt - Date.parse(view.asOf) > STALE_MS)) return null;
  return (
    <Tooltip label="The node serves this view a few seconds old on a long session; it is not live.">
      <span tabIndex={0}><Text size="xs" tone="tertiary" tnum>as of {formatClock(new Date(view.asOf))}</Text></span>
    </Tooltip>
  );
}
