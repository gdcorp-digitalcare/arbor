// The `opened` of view/sessions (console ask A7) through the mapper, read on a
// body a real node served (testdata/views/view.sessions.operator.json, never
// edited here): the buckets as the page's shape, every field named by the page,
// and the cases the served body does not hold (a truncated read, a read by id).
import { describe, expect, it } from 'vitest';
import { appSessionsOf } from '../sessions';
import type { WireAppSessions } from '../appWire';
import { SESSIONS_STATES } from '../../sessionsViews';

const files = import.meta.glob<{ default: WireAppSessions }>('../../../../../../testdata/views/view.sessions.operator.json', { eager: true });
const served = Object.values(files)[0]!.default;

describe('view/sessions opened, as served', () => {
  it('finds the served body, and it carries opened', () => {
    expect(Object.keys(files)).toHaveLength(1);
    expect(served.opened).toBeTruthy();
  });

  it('maps the range, the step, every bucket (zeros included) and older onto the page\'s shape', () => {
    const w = served.opened!;
    const o = appSessionsOf(served).opened!;
    expect(o.from).toBe(w.from);
    expect(o.to).toBe(w.to);
    expect(o.stepSeconds).toBe(w.step_seconds);
    expect(o.older).toBe(w.older);
    expect(o.buckets).toHaveLength(w.buckets.length);
    o.buckets.forEach((b, i) => {
      expect(b.at).toBe(w.buckets[i]!.at);
      expect(Object.keys(b.counts).sort()).toEqual([...SESSIONS_STATES].sort());
      for (const st of SESSIONS_STATES) expect(b.counts[st]).toBe(w.buckets[i]!.counts[st]);
    });
    expect(o.completeFrom).toBeUndefined();
  });

  it('the buckets and older add up to the total of the counts', () => {
    const v = appSessionsOf(served);
    const o = v.opened!;
    const n = o.buckets.reduce((a, b) => a + SESSIONS_STATES.reduce((x, st) => x + b.counts[st], 0), 0) + o.older;
    expect(n).toBe(SESSIONS_STATES.reduce((a, st) => a + v.counts[st], 0));
  });

  it('carries complete_from when the view was truncated, and none otherwise', () => {
    const t = { ...served, truncated: true, opened: { ...served.opened!, complete_from: '2026-10-04T12:00:00Z' } };
    expect(appSessionsOf(t).opened!.completeFrom).toBe('2026-10-04T12:00:00Z');
  });

  it('a read by id has no opened, and the view has none', () => {
    const { opened: _, ...byId } = served;
    expect('opened' in appSessionsOf(byId as WireAppSessions)).toBe(false);
  });
});
