// The values' formatters: pure functions from a fact to the text the console
// shows for it, each with its examples in values/__tests__/values.test.ts.

/** An id's first 8 characters. */
const short = (id: string | undefined) => (id ?? '').slice(0, 8);

/** Micro-dollars as dollars: 4 places under a dollar, 2 from a dollar up. */
const dollars = (micros: number) => '$' + (micros / 1e6).toFixed(Math.abs(micros) >= 1e6 ? 2 : 4);

/**
 * A session, actor or call id as the console shortens it: the first 8
 * characters of the id after its placement (a minted id
 * is `<placement>.<uuid>`, docs/2026-11-07-design-placement.md; the placement is a fact
 * of its own on the head).
 */
export const formatId = (id: string): string => short(id.slice(id.lastIndexOf('.') + 1));

/** A session as a page names it: the caller's name for it (its label, the wire's external id), else `session <short id>`. */
export const sessionName = (s: { id: string; label?: string }): string => s.label ?? `session ${formatId(s.id)}`;

/**
 * Micro-dollars as the console shows spend: 4 places under a dollar, 2 from a
 * dollar up. A spent amount never reads as zero: a
 * non-zero amount under the smallest place shown ($0.0001, 100 micros) is
 * `<$0.0001`; true zero is `$0`.
 */
export function formatMoney(micros: number): string {
  if (micros === 0) return '$0';
  if (Math.abs(micros) < 100) return `${micros < 0 ? '-' : ''}<$0.0001`;
  return dollars(micros);
}

/** Bytes: `0 B`, `1.5 KB`, `3.4 MB`, `2.0 GB`. */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

/**
 * A token count: `993`, `1.8k`, `12k`, `1.2M`, `3.4B`. One decimal below ten of
 * a unit, none from ten up; from a billion it goes on to B rather than writing
 * `1200M`.
 */
export function formatTokens(n: number): string {
  const v = Math.abs(n);
  if (v >= 1e9) return `${(n / 1e9).toFixed(v >= 1e10 ? 0 : 1)}B`;
  if (v >= 1e6) return `${(n / 1e6).toFixed(v >= 1e7 ? 0 : 1)}M`;
  if (v >= 1e3) return `${(n / 1e3).toFixed(v >= 1e4 ? 0 : 1)}k`;
  return String(Math.round(n));
}

/** A plain count (calls, steps): whole, with a thin space between thousands (`12 345`). */
export const formatNum = (n: number): string => Math.round(n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ' ');

const pad = (n: number) => String(n).padStart(2, '0');

/**
 * Milliseconds as a span of time: `830ms`, `4.2s`, `42s`, `1m25s`, `2h 04m`,
 * `3d`, `3d 2h`. Two units at most, the second padded. A negative or non-finite
 * span is refused: null, which the value renders as a dash.
 */
export function formatDuration(ms: number): string | null {
  if (!Number.isFinite(ms) || ms < 0) return null;
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const totalSec = Math.floor(ms / 1000);
  if (totalSec < 10) return `${(Math.floor(ms / 100) / 10).toFixed(1)}s`;
  if (totalSec < 60) return `${totalSec}s`;
  const min = Math.floor(totalSec / 60);
  if (min < 60) return `${min}m${pad(totalSec % 60)}s`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ${pad(min % 60)}m`;
  const day = Math.floor(hr / 24);
  return hr % 24 === 0 ? `${day}d` : `${day}d ${hr % 24}h`;
}

/** An instant as the value takes it: a Date, an ISO string or epoch milliseconds. */
export type Instant = Date | string | number;

/** The instant as a Date, or null when it is not one. */
export function toDate(at: Instant): Date | null {
  const d = at instanceof Date ? at : new Date(at);
  return Number.isNaN(d.getTime()) ? null : d;
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const sameDay = (a: Date, b: Date) => a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();

/** `Nov 6`, or `Nov 6 2025` in another year than the reference's. */
function formatDay(d: Date, ref: Date | null): string {
  const day = `${MONTHS[d.getMonth()]} ${d.getDate()}`;
  return ref && ref.getFullYear() !== d.getFullYear() ? `${day} ${d.getFullYear()}` : day;
}

/**
 * Where a table says the day, once: for each row's instant, the day it falls on (`Nov 11`, the year when it is not
 * the reference's) where it differs from the row before's (the first dated row always, unless every dated row is on
 * the reference's day: then none, so today's rows carry no day). Undated rows get none and do not break a day.
 * Days are local, as the clock is.
 */
export function dayBreaks(ats: readonly (Instant | undefined)[], asOf: Instant): (string | undefined)[] {
  const ref = toDate(asOf);
  const ds = ats.map((a) => (a === undefined ? null : toDate(a)));
  if (ds.every((d) => d === null || (ref !== null && sameDay(d, ref)))) return ds.map(() => undefined);
  let prev: Date | null = null;
  return ds.map((d) => {
    if (!d) return undefined;
    const out = prev && sameDay(prev, d) ? undefined : formatDay(d, ref);
    prev = d;
    return out;
  });
}

/** `16:03:20`, local time, 24-hour. */
const clockOf = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;

/**
 * An instant on a clock (`16:03:20`), or precisely (`16:04:17.389`, for a
 * ledger), in local time. Given the reader's day (`now`), an instant on another
 * day has its date before the clock (`Nov 6 23:59:58`); without one the clock
 * stands alone.
 */
export function formatClock(at: Date, opts: { precise?: boolean; now?: Date | null } = {}): string {
  const clock = opts.precise ? `${clockOf(at)}.${String(at.getMilliseconds()).padStart(3, '0')}` : clockOf(at);
  return opts.now && !sameDay(at, opts.now) ? `${formatDay(at, opts.now)} ${clock}` : clock;
}

/** The full form for a title: `2026-11-07 16:04:17.389`, local time. */
export const formatAbsolute = (d: Date): string =>
  `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${clockOf(d)}.${String(d.getMilliseconds()).padStart(3, '0')}`;

/**
 * An instant against now, in its largest whole unit: `now` (under a second),
 * `12s ago`, `2m ago`, `5h ago`, `3d ago`; ahead of now, `in 5h`.
 */
export function formatRelative(at: Date, now: Date): string {
  const diff = now.getTime() - at.getTime();
  const sec = Math.floor(Math.abs(diff) / 1000);
  if (sec < 1) return 'now';
  const span = sec < 60 ? `${sec}s` : sec < 3600 ? `${Math.floor(sec / 60)}m` : sec < 86400 ? `${Math.floor(sec / 3600)}h` : `${Math.floor(sec / 86400)}d`;
  return diff >= 0 ? `${span} ago` : `in ${span}`;
}

/** A deadline against now: `expires in 4m`, or once past, `expired 2m ago`. */
export function formatDeadline(at: Date, now: Date): string {
  return at.getTime() > now.getTime() ? `expires ${formatRelative(at, now)}` : `expired ${formatRelative(at, now)}`;
}

/** A digest (`sha256:…`) cut to its algorithm and the first 8 of its hex, as the console names a build; any other reference whole. */
export function formatRef(ref: string): string {
  const m = /^([a-z0-9]+):([0-9a-f]{9,})$/.exec(ref);
  return m ? `${m[1]}:${m[2]!.slice(0, 8)}` : ref;
}

/**
 * A build version short enough for the rail's head: a Go pseudo-version
 * (`v0.1.1-0.20261109221945-919ad6df644b`) as its tag and the commit's first 8
 * hex (`v0.1.1 · 919ad6df`); a plain tag (`v0.2.0`) or anything else whole.
 */
export function formatVersion(v: string): string {
  const m = /^(.+?)-(?:0\.)?\d{14}-([0-9a-f]{12})$/.exec(v);
  return m ? `${m[1]} · ${m[2]!.slice(0, 8)}` : v;
}

/** A share of a whole as a percent with one decimal: `2.3%`. */
export const formatPercent = (fraction: number): string => `${(fraction * 100).toFixed(1)}%`;
