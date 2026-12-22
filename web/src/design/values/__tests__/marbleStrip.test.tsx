// The marble strip on its plain data: a marble a tick (one kind of mark on one
// kind of line), each named with its hover title; a click selects what the
// tick names; an actor the page was told closed ends on the bar, even at the
// span's very end; a failure is the X; marbles that would overlap are one
// stacked marble with its count; the line is dashed while the actor waits on a
// person; the one-line legend; the cursor.
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { COUNT_AT, DIGIT, MarbleStrip, R, marbleKindOf, marblesOf, type StripLane } from '../MarbleStrip';

const T0 = Date.parse('2026-11-12T16:00:00Z');
const END = T0 + 60_000;
const lanes: StripLane[] = [
  {
    name: 'front', colourIndex: 1,
    waits: [{ from: T0 + 30_000, to: T0 + 45_000, key: 'a:1', label: 'held' }],
    ticks: [{ at: T0 + 10_000, kind: 'tool', key: 'x:1#0' }, { at: T0 + 30_000, kind: 'held', key: 'x:1#1' }],
  },
  { name: 'worker', colourIndex: 3, waits: [], ticks: [{ at: T0 + 40_000, kind: 'failed', key: 'x:2#0', label: 'boom' }], from: T0 + 15_000, closedAt: T0 + 50_000 },
];
const strip = () => screen.getByRole('region', { name: 'Core sample' });
const marbles = (c: HTMLElement) => Array.from(c.querySelectorAll<SVGGElement>('g[class*="marbleAt"]'));
const bars = (c: HTMLElement) => c.querySelectorAll('svg[role="group"] line[data-done]');

describe('MarbleStrip', () => {
  it('a marble a tick, each named with its hover title; a click selects its key', () => {
    const onSelect = vi.fn();
    const { container } = render(<MarbleStrip lanes={lanes} start={T0} end={END} onSelect={onSelect} />);
    expect(marbles(container)).toHaveLength(3);
    for (const m of marbles(container)) expect(m.querySelector('title')!.textContent).toBe(m.getAttribute('aria-label'));
    fireEvent.click(within(strip()).getByRole('img', { name: /^front: tool call at / }));
    fireEvent.click(within(strip()).getByRole('img', { name: /^worker: failure at .* \(boom\)$/ }));
    expect(onSelect.mock.calls).toEqual([['x:1#0'], ['x:2#0']]);
  });

  it('one kind of mark with two variations: the lane\'s marble, a hollow one where a person is needed, the X for a failure', () => {
    expect((['tool', 'spawn', 'reply', 'held', 'failed'] as const).map(marbleKindOf)).toEqual(['event', 'event', 'event', 'person', 'failure']);
    const { container } = render(<MarbleStrip lanes={lanes} start={T0} end={END} />);
    const kinds = marbles(container).map((m) => m.querySelector<SVGElement>('[data-kind]')!);
    expect(kinds.map((k) => [k.tagName, k.dataset.kind])).toEqual([['circle', 'event'], ['circle', 'person'], ['path', 'failure']]);
    expect(kinds[0]!.getAttribute('r')).toBe(String(R));
    // the X: two crossing strokes
    expect(kinds[2]!.getAttribute('d')!.match(/M/g)).toHaveLength(2);
  });

  it('an actor the page says closed ends on the short vertical bar, even at the span\'s end; one with no close has none', () => {
    const { container, rerender } = render(<MarbleStrip lanes={lanes} start={T0} end={END} />);
    expect(bars(container)).toHaveLength(1);
    const bar = bars(container)[0]!;
    expect(bar.closest('g')!.textContent).toContain('worker');
    expect(bar.getAttribute('y1')).not.toBe(bar.getAttribute('y2'));
    expect(bar.getAttribute('x1')).toBe(bar.getAttribute('x2'));
    // closed exactly where the loaded span ends: still the bar, at the line's end
    const atEnd: StripLane[] = [{ ...lanes[1]!, closedAt: END }];
    rerender(<MarbleStrip lanes={atEnd} start={T0} end={END} />);
    expect(bars(container)).toHaveLength(1);
    const line = container.querySelector('svg[role="group"] line[class*="line"]')!;
    expect(bars(container)[0]!.getAttribute('x1')).toBe(line.getAttribute('x2'));
  });

  it('marbles that would overlap are one stacked marble with their count, drawn as the weightiest, named for each, selecting the one it is drawn as', () => {
    const x = (t: number) => (t - T0) / 1000;
    const ms = marblesOf([
      { at: T0, kind: 'tool', key: 'a' }, { at: T0 + 2_000, kind: 'failed', key: 'b' }, { at: T0 + 4_000, kind: 'held', key: 'c' },
      { at: T0 + 30_000, kind: 'tool', key: 'd' },
    ], x);
    expect(ms.map((m) => [m.ticks.length, m.kind, m.shown.key])).toEqual([[3, 'failure', 'b'], [1, 'event', 'd']]);
    // no two drawn marbles (or a count and the marble after it) touch
    const dense = Array.from({ length: 40 }, (_, i) => ({ at: T0 + i * 700, kind: 'tool' as const, key: `k${i}` }));
    const drawn = marblesOf(dense, x);
    expect(drawn.reduce((n, m) => n + m.ticks.length, 0)).toBe(40);
    for (let i = 1; i < drawn.length; i++) {
      const p = drawn[i - 1]!;
      const right = p.x + R + (p.ticks.length > 1 ? COUNT_AT + String(p.ticks.length).length * DIGIT : 0);
      expect(drawn[i]!.x - R, `marble ${i}`).toBeGreaterThanOrEqual(right);
    }

    const onSelect = vi.fn();
    const stacked: StripLane[] = [{ name: 'front', colourIndex: 1, waits: [], ticks: [{ at: T0 + 1_000, kind: 'tool', key: 'x:1#0' }, { at: T0 + 1_000, kind: 'failed', key: 'x:1#1', label: 'boom' }] }];
    const { container } = render(<MarbleStrip lanes={stacked} start={T0} end={END} onSelect={onSelect} />);
    const [m] = marbles(container);
    expect(marbles(container)).toHaveLength(1);
    expect(m!.dataset.stack).toBe('2');
    expect(m!.textContent).toContain('2');
    expect(m!.getAttribute('aria-label')).toMatch(/^front: 2 events at .*: tool call at .*; failure at .* \(boom\)$/);
    fireEvent.click(m!);
    expect(onSelect.mock.calls).toEqual([['x:1#1']]);
  });

  it('the line is dashed while the actor waits on a person, named and selectable; the solid line stops and starts again around it', () => {
    const onSelect = vi.fn();
    const { container } = render(<MarbleStrip lanes={lanes} start={T0} end={END} onSelect={onSelect} endWord="now" />);
    expect(container.querySelectorAll('svg[role="group"] g[class*="waitAt"]')).toHaveLength(1);
    fireEvent.click(within(strip()).getByRole('img', { name: /^front waiting on a person, .* to .* \(held\)$/ }));
    expect(onSelect.mock.calls).toEqual([['a:1']]);
    const front = container.querySelector('svg[role="group"] g[data-lane="1"]')!;
    expect(front.querySelectorAll(':scope > line[class*="line"]')).toHaveLength(2);
  });

  it('the legend is one short line: a marble, the hollow one, the X, the dashed wait, the bar', () => {
    render(<MarbleStrip lanes={lanes} start={T0} end={END} />);
    expect(within(within(strip()).getByRole('list', { name: 'Legend' })).getAllByRole('listitem').map((x) => x.textContent))
      .toEqual(['event', 'needs a person', 'failed', 'waiting', 'closed']);
  });

  it('draws the cursor only inside its span', () => {
    const { container, rerender } = render(<MarbleStrip lanes={lanes} start={T0} end={END} cursor={T0 + 5_000} />);
    expect(container.querySelectorAll('line[class*="cursor"]')).toHaveLength(1);
    rerender(<MarbleStrip lanes={lanes} start={T0} end={END} cursor={T0 + 90_000} />);
    expect(container.querySelectorAll('line[class*="cursor"]')).toHaveLength(0);
  });
});
