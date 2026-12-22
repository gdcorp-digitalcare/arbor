import { Text } from '../Text';
import { DASH } from './common';
import { formatAbsolute, formatDeadline, toDate, type Instant } from './format';

/** Under this much time left, a deadline is drawn in the warn ink. */
export const DEADLINE_SOON_MS = 10 * 60_000;

export interface DeadlineProps {
  /** When it lapses. */
  at: Instant;
  /** The page's now, required so a story and a test are deterministic. */
  now: Instant;
  size?: 'xs' | 'sm';
}

/**
 * A value: a deadline against now, `expires in 4m` (`expired 2m ago` once
 * past), as a `<time>` with its full local form in the title. Quiet while
 * there is time; in the warn ink under ten minutes and once past, since then
 * the time left is the state.
 */
export function Deadline({ at, now, size = 'xs' }: DeadlineProps) {
  const d = toDate(at);
  const n = toDate(now);
  if (!d || !n) return <Text size={size} tone="tertiary">{DASH}</Text>;
  const soon = d.getTime() - n.getTime() < DEADLINE_SOON_MS;
  return (
    <time dateTime={d.toISOString()} title={formatAbsolute(d)} data-soon={soon || undefined}>
      <Text size={size} tone={soon ? 'warn' : 'tertiary'} weight={soon ? 'medium' : 'normal'} tnum>{formatDeadline(d, n)}</Text>
    </time>
  );
}
