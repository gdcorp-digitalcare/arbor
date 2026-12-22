import { useEffect, useState } from 'react';
import { cn } from './cn';
import { Icon, Refresh } from './icons';
import s from './RefreshMark.module.css';

export interface RefreshMarkProps {
  /** When the page's views were last read successfully (ms since the epoch); none: not read yet. */
  at?: number;
  /** The clock it is told against (ms); a ticking one (useNow) so the words advance between reads. */
  now: number;
  /** A read is in flight: the glyph turns. */
  reading?: boolean;
  /** The last read failed: why, in words. The mark says "Not updating" with it. */
  failed?: string;
  /** Reads are stopped (a refusal does not change on a retry), not merely failing for a while. */
  stopped?: boolean;
  /** Read again now. */
  onRefresh: () => void;
}

/** How long ago, in the mark's words: `just now`, `4s ago`, `2 min ago`, `1 h ago`. */
export function agoWords(at: number, now: number): string {
  const sec = Math.max(0, Math.floor((now - at) / 1000));
  if (sec < 2) return 'just now';
  if (sec < 60) return `${sec}s ago`;
  if (sec < 3600) return `${Math.floor(sec / 60)} min ago`;
  return `${Math.floor(sec / 3600)} h ago`;
}

/**
 * An atom: a quiet refresh indicator, one per page, in the bar. It says when
 * the page's views were last read ("Updated 4s ago", ticking), turns its glyph
 * once on each read (and while a read is in flight; still under reduced
 * motion, where the words carry it), says "Not updating" with the reason when
 * the reads fail, and is a button: a click reads again now.
 */
export function RefreshMark({ at, now, reading = false, failed, stopped = false, onRefresh }: RefreshMarkProps) {
  // the turn on each read: the glyph is keyed by the read's time, so a new read re-mounts it and its one turn plays
  const words = failed
    ? 'Not updating'
    : at === undefined ? 'Reading…' : `Updated ${agoWords(at, now)}`;
  const title = failed
    ? `Not updating: ${failed}${stopped ? '. It will not try again on its own; click to read again.' : '. It tries again every 30 s; click to read again now.'}`
    : 'Read the page again now';
  return (
    <button
      type="button"
      className={cn(s.mark, failed && s.failed)}
      onClick={onRefresh}
      title={title}
      aria-label={failed ? `Not updating: ${failed}. Read again now` : `${words}. Read again now`}
      data-reading={reading || undefined}
    >
      <span key={at ?? 0} className={cn(s.glyph, at !== undefined && s.turn, reading && s.spin)} aria-hidden="true"><Icon icon={Refresh} size="xs" /></span>
      <span className={s.words}>{words}</span>
    </button>
  );
}

/** A clock that ticks every `ms` (a second by default), for words that advance between reads. */
export function useNow(ms = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms);
    return () => clearInterval(t);
  }, [ms]);
  return now;
}
