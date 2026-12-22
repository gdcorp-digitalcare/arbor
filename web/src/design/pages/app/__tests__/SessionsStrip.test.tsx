// The Sessions strip draws the node's `opened` (console ask A7): a bar per
// served bucket, the older sessions in words, the buckets before complete_from
// as incomplete, and nothing when the view carries no opened.
import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { SessionsStrip, bucketWords } from '../SessionsStrip';
import type { SessionsOpened, SessionsState } from '../../../data/sessionsViews';

const asOf = '2026-11-12T12:00:00.000Z';
const none: Record<SessionsState, number> = { running: 0, idle: 0, waiting: 0, parked: 0, closed: 0, archived: 0 };
const at = (h: number) => new Date(Date.parse('2026-11-12T08:00:00.000Z') + h * 3_600_000).toISOString();
/** Five hourly buckets from 08:00; counts per bucket by state, the last partial. */
const opened = (counts: Partial<Record<SessionsState, number>>[], extra: Partial<SessionsOpened> = {}): SessionsOpened => ({
  from: at(0), to: '2026-11-12T12:30:00.000Z', stepSeconds: 3600, older: 0,
  buckets: counts.map((c, i) => ({ at: at(i), counts: { ...none, ...c } })),
  ...extra,
});
const FIVE = [{ running: 1 }, {}, { idle: 2, closed: 1 }, { waiting: 1 }, { running: 2 }];

const strip = () => screen.getByRole('region', { name: 'Sessions by when they opened' });
const bars = () => within(strip()).getAllByRole('img');

describe('the strip on the served buckets', () => {
  it('draws a bar for every bucket that holds sessions, each named by its span and its count by state', () => {
    render(<SessionsStrip opened={opened(FIVE)} asOf={asOf} />);
    expect(bars().map((b) => b.getAttribute('aria-label'))).toEqual([
      expect.stringMatching(/: 1 opened, 1 Running$/),
      expect.stringMatching(/: 3 opened, 2 Idle, 1 Closed$/),
      expect.stringMatching(/: 1 opened, 1 Waiting$/),
      expect.stringMatching(/: 2 opened, 2 Running$/),
    ]);
    for (const b of bars()) expect(b.querySelector('title')!.textContent).toBe(b.getAttribute('aria-label'));
    expect(within(strip()).getByText('Opened · 7 sessions')).toBeTruthy();
  });

  it('the legend lists the states the buckets carry, and the bars come from the buckets, not from any rows', () => {
    render(<SessionsStrip opened={opened(FIVE)} asOf={asOf} />);
    const words = within(within(strip()).getByRole('list', { name: 'Legend' })).getAllByRole('listitem').map((i) => i.textContent);
    expect(words).toEqual(['Running3', 'Waiting1', 'Idle2', 'Closed1']);
  });

  it('says in words how many opened earlier, never as a bar', () => {
    render(<SessionsStrip opened={opened(FIVE, { older: 12 })} asOf={asOf} />);
    expect(within(strip()).getByText('12 opened earlier')).toBeTruthy();
    expect(bars()).toHaveLength(4);
    expect(within(strip()).getByText('Opened · 19 sessions')).toBeTruthy();
  });

  it('says nothing about older when none', () => {
    render(<SessionsStrip opened={opened(FIVE)} asOf={asOf} />);
    expect(within(strip()).queryByText(/opened earlier/)).toBeNull();
  });

  it('draws the buckets before complete_from as incomplete, empty ones too, with words for it', () => {
    render(<SessionsStrip opened={opened(FIVE, { completeFrom: at(2) })} asOf={asOf} />);
    const all = bars();
    // buckets 0 and 1 are incomplete (1 holds nothing, and is still drawn), 2 to 4 complete
    expect(all).toHaveLength(5);
    expect(all.map((b) => b.getAttribute('data-incomplete'))).toEqual(['true', 'true', null, null, null]);
    expect(all[0]!.getAttribute('aria-label')).toMatch(/incomplete/i);
    expect(all[1]!.getAttribute('aria-label')).toMatch(/incomplete/i);
    expect(all[2]!.getAttribute('aria-label')).not.toMatch(/incomplete/i);
    for (const b of all) expect(b.querySelector('title')!.textContent).toBe(b.getAttribute('aria-label'));
    expect(within(strip()).getByText(/earlier sessions are incomplete/i)).toBeTruthy();
  });

  it('a bucket that holds complete_from is incomplete too', () => {
    render(<SessionsStrip opened={opened(FIVE, { completeFrom: '2026-11-12T10:30:00.000Z' })} asOf={asOf} />);
    expect(bars().map((b) => b.getAttribute('data-incomplete'))).toEqual(['true', 'true', 'true', null, null]);
  });

  it('draws no strip when the view carries no opened (a read by id)', () => {
    render(<SessionsStrip asOf={asOf} />);
    expect(screen.queryByRole('region', { name: 'Sessions by when they opened' })).toBeNull();
  });

  it('draws an empty strip as a line with no bars when every bucket is empty', () => {
    render(<SessionsStrip opened={opened([{}, {}])} asOf={asOf} />);
    expect(within(strip()).queryAllByRole('img')).toHaveLength(0);
    expect(within(strip()).getByText('Opened · 0 sessions')).toBeTruthy();
  });
});

describe('bucketWords', () => {
  it('names the span with the step, the last bucket ending at the range\'s end', () => {
    const o = opened(FIVE);
    expect(bucketWords(o, 4)).toMatch(/^Nov 12, \d+:00 [AP]M – \d+:30 [AP]M: 2 opened, 2 Running$/);
  });
});
