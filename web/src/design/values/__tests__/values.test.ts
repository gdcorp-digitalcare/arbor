// The values' formatters, case by case. Times are built in local time, so the cases hold
// in any time zone; `now` is always passed.
import { describe, expect, it } from 'vitest';
import {
  dayBreaks, formatAbsolute, formatBytes, formatClock, formatDeadline, formatDuration, formatId, formatMoney, formatNum, formatPercent, formatRef, formatRelative, formatTokens, formatVersion, toDate,
} from '../format';
import { MAX_RINGS, arcPath, ringCap, ringGeometry } from '../Ring';
import { retryWords } from '../Retry';

const at = (h: number, m: number, s: number, ms = 0, day = 7, month = 10, year = 2026) => new Date(year, month, day, h, m, s, ms);

describe('Id', () => {
  it('is the first 8 characters', () => {
    expect(formatId('0ee431f0-8d2a-4c1e-9b7f-3a6c5d2e1f00')).toBe('0ee431f0');
    expect(formatId('b7c45e4d')).toBe('b7c45e4d');
    expect(formatId('91c0')).toBe('91c0');
    expect(formatId('0ee431f0-8d2a')).toBe('0ee431f0');
    expect(formatId('')).toBe('');
    expect(formatId('eu-1.0ee431f0-8d2a')).toBe('0ee431f0');
  });
});

describe('Ref', () => {
  it('cuts a digest to 8 of its hex and leaves any other reference whole', () => {
    expect(formatRef('sha256:9f2c1e07a1b2c3d4e5f60718293a4b5c')).toBe('sha256:9f2c1e07');
    expect(formatRef('sha256:9f2c1e07')).toBe('sha256:9f2c1e07');
    expect(formatRef('r2')).toBe('r2');
    expect(formatRef('0.1.0-dev.1')).toBe('0.1.0-dev.1');
    expect(formatRef('latest')).toBe('latest');
  });
});

describe('Time', () => {
  const now = at(16, 6, 20);

  it('clock: 16:03:20; precise: 16:04:17.389', () => {
    expect(formatClock(at(16, 3, 20))).toBe('16:03:20');
    expect(formatClock(at(16, 4, 17, 389), { precise: true })).toBe('16:04:17.389');
    expect(formatClock(at(9, 5, 7, 4), { precise: true })).toBe('09:05:07.004');
    expect(formatClock(at(16, 3, 20), { now })).toBe('16:03:20');
  });

  it('a day boundary adds the date before the clock; another year adds the year', () => {
    const justAfterMidnight = at(0, 0, 30, 0, 7);
    expect(formatClock(at(23, 59, 58, 0, 6), { now: justAfterMidnight })).toBe('Nov 6 23:59:58');
    expect(formatClock(at(23, 59, 58, 120, 6), { now: justAfterMidnight, precise: true })).toBe('Nov 6 23:59:58.120');
    expect(formatClock(at(0, 0, 2, 0, 7), { now: justAfterMidnight })).toBe('00:00:02');
    expect(formatClock(at(12, 0, 0, 0, 31, 11, 2025), { now })).toBe('Dec 31 2025 12:00:00');
  });

  it('dayBreaks: the day once where it changes; none when every row is on the reference day', () => {
    expect(dayBreaks([at(9, 0, 0), at(10, 0, 0), undefined], now)).toEqual([undefined, undefined, undefined]);
    expect(dayBreaks([at(9, 0, 0, 0, 5), at(10, 0, 0, 0, 5), undefined, at(1, 0, 0, 0, 6), at(2, 0, 0, 0, 7)], now))
      .toEqual(['Nov 5', undefined, undefined, 'Nov 6', 'Nov 7']);
    expect(dayBreaks([at(9, 0, 0, 0, 31, 11, 2025)], now)).toEqual(['Dec 31 2025']);
  });

  it('relative: in its largest whole unit, ahead or behind', () => {
    expect(formatRelative(at(16, 6, 20, 400), now)).toBe('now');
    expect(formatRelative(at(16, 6, 8), now)).toBe('12s ago');
    expect(formatRelative(at(16, 4, 20), now)).toBe('2m ago');
    expect(formatRelative(at(11, 6, 20), now)).toBe('5h ago');
    expect(formatRelative(at(21, 6, 20), now)).toBe('in 5h');
    expect(formatRelative(at(16, 6, 20, 0, 4), now)).toBe('3d ago');
  });

  it('the title is the full local form; not an instant is null', () => {
    expect(formatAbsolute(at(16, 4, 17, 389))).toBe('2026-11-07 16:04:17.389');
    expect(toDate('not a time')).toBeNull();
    expect(toDate(at(1, 2, 3).getTime())?.getSeconds()).toBe(3);
  });
});

describe('Duration', () => {
  it.each([
    [0, '0ms'], [830, '830ms'], [999, '999ms'], [4250, '4.2s'], [42_000, '42s'], [85_000, '1m25s'], [65_000, '1m05s'],
    [2 * 3600_000 + 4 * 60_000, '2h 04m'], [3 * 86400_000, '3d'], [3 * 86400_000 + 2 * 3600_000, '3d 2h'],
  ])('%d ms is %s', (ms, text) => expect(formatDuration(ms)).toBe(text));

  it('a negative or non-finite duration is refused', () => {
    expect(formatDuration(-1)).toBeNull();
    expect(formatDuration(Number.NaN)).toBeNull();
    expect(formatDuration(Number.POSITIVE_INFINITY)).toBeNull();
  });
});

describe('Money', () => {
  it.each([
    [0, '$0'], [100, '$0.0001'], [2300, '$0.0023'], [100_000, '$0.1000'], [999_999, '$1.0000'], [1_000_000, '$1.00'], [12_340_000, '$12.34'],
  ])('%d micros is %s', (micros, text) => expect(formatMoney(micros)).toBe(text));

  it('a spent amount never reads as zero: under the smallest place shown it is <$0.0001; true zero is $0', () => {
    for (const m of [1, 48, 99]) expect(formatMoney(m)).toBe('<$0.0001');
    expect(formatMoney(-48)).toBe('-<$0.0001');
    expect(formatMoney(0)).toBe('$0');
  });

  it('from the smallest place shown up: 4 places under a dollar, 2 from a dollar, a sign kept', () => {
    expect([100, 2300, 999_999, 1_000_000, 123_456_789, -2300].map(formatMoney)).toEqual(['$0.0001', '$0.0023', '$1.0000', '$1.00', '$123.46', '$-0.0023']);
  });
});

describe('Tokens', () => {
  it.each([
    [0, '0'], [993, '993'], [1800, '1.8k'], [5000, '5.0k'], [12_000, '12k'], [1_200_000, '1.2M'], [34_000_000, '34M'], [3_400_000_000, '3.4B'],
  ])('%d is %s', (n, text) => expect(formatTokens(n)).toBe(text));

  it('below a billion: one decimal below ten of a unit, none from ten up', () => {
    expect([0, 7, 473, 993, 1000, 1499, 1800, 9999, 12_000, 999_000, 1_200_000, 45_000_000, 999_000_000].map(formatTokens))
      .toEqual(['0', '7', '473', '993', '1.0k', '1.5k', '1.8k', '10.0k', '12k', '999k', '1.2M', '45M', '999M']);
  });
});

describe('Bytes', () => {
  it.each([[0, '0 B'], [812, '812 B'], [1536, '1.5 KB'], [3.4 * 1024 * 1024, '3.4 MB'], [2 * 1024 ** 3, '2.0 GB']])('%d is %s', (n, text) => expect(formatBytes(n)).toBe(text));

  it('below a megabyte: bytes, then kilobytes with one decimal', () => {
    expect([0, 1, 1023, 1024, 1536, 500_000, 1024 * 1024 - 1].map(formatBytes)).toEqual(['0 B', '1 B', '1023 B', '1.0 KB', '1.5 KB', '488.3 KB', '1024.0 KB']);
  });
});

describe('Num', () => {
  it('is whole, with a thin space between thousands', () => {
    expect(formatNum(36)).toBe('36');
    expect(formatNum(0)).toBe('0');
    expect(formatNum(12_345)).toBe('12 345');
    expect([5, 999, 1000, 1_234_567].map(formatNum)).toEqual(['5', '999', '1 000', '1 234 567']);
  });

  it('a share as a percent with one decimal', () => {
    expect(formatPercent(0.023)).toBe('2.3%');
    expect(formatPercent(1)).toBe('100.0%');
  });

  it('formatVersion: a pseudo-version as its tag and the commit\'s first 8, a tag whole', () => {
    expect(formatVersion('v0.1.1-0.20261109221945-919ad6df644b')).toBe('v0.1.1 · 919ad6df');
    expect(formatVersion('v0.0.0-20261109221945-919ad6df644b')).toBe('v0.0.0 · 919ad6df');
    expect(formatVersion('v0.2.0')).toBe('v0.2.0');
    expect(formatVersion('0.1.0-dev.1')).toBe('0.1.0-dev.1');
  });
});

describe('Ring', () => {
  it('draws one ring a step, out to the edge, up to what the size resolves and never past 24', () => {
    expect(ringCap(40)).toBe(9);
    expect(ringCap(16)).toBe(3);
    expect(ringCap(1000)).toBe(MAX_RINGS);
    expect(ringGeometry(0, 40).radii).toEqual([]);
    expect(ringGeometry(1, 40).radii).toEqual([19.5]);
    expect(ringGeometry(6, 40).radii).toHaveLength(6);
    expect(ringGeometry(24, 40).radii).toHaveLength(9);
    expect(ringGeometry(300, 1000).radii).toHaveLength(MAX_RINGS);
    expect(ringGeometry(24, 40).radii.at(-1)).toBe(19.5);
  });

  it('past the cap the stroke carries the rest, and never passes one unit', () => {
    const at9 = ringGeometry(9, 40).stroke;
    const at24 = ringGeometry(24, 40).stroke;
    const at300 = ringGeometry(300, 40).stroke;
    expect(at24).toBeGreaterThan(at9);
    expect(at300).toBeGreaterThan(at24);
    expect(ringGeometry(1, 40).stroke).toBe(1);
    expect(ringGeometry(1_000_000, 40).stroke).toBeLessThanOrEqual(1);
  });

  it("a fraction's arc: an open stroke along the outer ring from twelve o'clock; none at 0, the whole circle at 1, clamped", () => {
    expect(arcPath(0, 40)).toBeNull();
    expect(arcPath(0.5, 40)).toBe('M 20 1 A 19 19 0 0 1 20 39');
    expect(arcPath(0.75, 40)).toContain(' 0 1 1 ');
    expect(arcPath(0.023, 40)).toMatch(/^M 20 1 A 19 19 0 0 1 /);
    expect(arcPath(1, 40)).toBe('M 20 1 A 19 19 0 1 1 20 39 A 19 19 0 1 1 20 1');
    expect(arcPath(1, 40)).toBe(arcPath(3, 40));
    expect(arcPath(-1, 40)).toBeNull();
    for (const f of [0.023, 0.5, 1]) expect(arcPath(f, 40)).not.toMatch(/[LZ]/);
  });
});

describe('Deadline and Retry', () => {
  it('a deadline: expires in its largest whole unit, expired once past', () => {
    const now = at(16, 4, 45);
    expect(formatDeadline(at(16, 8, 55), now)).toBe('expires in 4m');
    expect(formatDeadline(at(16, 5, 0), now)).toBe('expires in 15s');
    expect(formatDeadline(at(16, 2, 45), now)).toBe('expired 2m ago');
  });

  it('a retry: its attempt of its allowance and the time to it, due once it has come; spent, exhausted', () => {
    const now = at(16, 4, 45);
    const r = { at: at(16, 4, 57).toISOString(), attempt: 2, of: 5, exhausted: false, reason: 'the provider answered 503' };
    expect(retryWords(r, now)).toBe('Retrying 2 of 5 · in 12s');
    expect(retryWords({ ...r, at: at(16, 4, 45, 500).toISOString() }, now)).toBe('Retrying 2 of 5 · due');
    expect(retryWords({ ...r, exhausted: true }, now)).toBe('Retries exhausted');
  });
});
