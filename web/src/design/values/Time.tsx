import { Text } from '../Text';
import { DASH, type InkTone, type ValueSize } from './common';
import { formatAbsolute, formatClock, formatRelative, toDate, type Instant } from './format';

interface TimeBase {
  /** The instant: a Date, an ISO string or epoch milliseconds. Not an instant renders a dash. */
  at: Instant;
  tone?: InkTone;
  size?: ValueSize;
}

export type TimeProps = TimeBase & (
  /** clock: `16:03:20`. precise: `16:04:17.389`, in the mono, for a ledger. `now` is the reader's day: an instant on another day has its date before the clock. */
  | { form?: 'clock' | 'precise'; now?: Instant }
  /** relative: `2m ago`, `in 5h`, against `now`, which is required so a story and a test are deterministic. */
  | { form: 'relative'; now: Instant }
);

/**
 * A value: an instant, as a `<time>` with its ISO form in `dateTime` and the
 * full local form in the title. Tabular numerals, so a column of times lines up.
 */
export function Time(props: TimeProps) {
  const { at, tone = 'tertiary', size = 'sm', form = 'clock' } = props;
  const d = toDate(at);
  if (!d) return <Text size={size} tone="tertiary">{DASH}</Text>;
  const now = props.now === undefined ? null : toDate(props.now);
  const text = form === 'relative' ? (now ? formatRelative(d, now) : DASH) : formatClock(d, { precise: form === 'precise', now });
  return (
    <time dateTime={d.toISOString()} title={formatAbsolute(d)}>
      <Text size={size} tone={tone} tnum mono={form === 'precise'}>{text}</Text>
    </time>
  );
}
