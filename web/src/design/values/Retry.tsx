import { Alert, Icon, Pause } from '../icons';
import { cn } from '../cn';
import { formatRelative, toDate, type Instant } from './format';
import type { ActorRetry } from '../data/views';
import s from './Retry.module.css';

/**
 * A retry in words: `Retrying 2 of 5 · in 12s` while an attempt is pending
 * (`· due` once its time has come), `Retries exhausted` once they are spent.
 */
export function retryWords(retry: ActorRetry, now: Instant | undefined): string {
  if (retry.exhausted) return 'Retries exhausted';
  const at = retry.at === undefined ? null : toDate(retry.at);
  const n = now === undefined ? null : toDate(now);
  const when = at && n ? (at.getTime() > n.getTime() + 999 ? formatRelative(at, n) : 'due') : null;
  return `Retrying ${retry.attempt} of ${retry.of}${when ? ` · ${when}` : ''}`;
}

export interface RetryProps {
  retry: ActorRetry;
  /** The page's now, for the time to the next attempt; none: the words say no time. */
  now: Instant | undefined;
  size?: 'sm' | 'md';
}

/**
 * A value: an actor's retry as its state, in a Status's place and anatomy (the
 * mark carries the tone, the word the meaning): the pause in the warn ink
 * while an attempt is pending, the warning in the bad ink once the retries are
 * spent. The cause is the title.
 */
export function Retry({ retry, now, size = 'md' }: RetryProps) {
  return (
    <span className={cn(s.retry, s[size])} data-retry={retry.exhausted ? 'exhausted' : 'pending'} title={retry.reason}>
      <span className={s.mark}><Icon icon={retry.exhausted ? Alert : Pause} size={size === 'sm' ? 'xs' : 'sm'} /></span>
      {retryWords(retry, now)}
    </span>
  );
}
