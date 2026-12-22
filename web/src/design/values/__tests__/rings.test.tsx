// The section and the core: the spacing rule a ring's or a band's width follows
// (proportional to its step's cost, a floor, a ceiling, bins past what the
// drawing resolves), the grain's determinism and bounds, and the core's bands
// and marks, rendered.
import { describe, expect, it } from 'vitest';
import { render } from '@testing-library/react';
import { AMPLITUDES, grainOf, hashSeed, reach, ringPath, seededRandom, wobble } from '../grain';
import { MAX_RINGS, MAX_SHARE, MIN_GAP, MIN_SPACING, binCosts, ringCap, ringGeometry, spans } from '../Ring';
import { Core, coreGeometry, edgeStroke, stepX } from '../Core';
import { Ring } from '../Ring';

const sum = (xs: readonly number[]) => xs.reduce((a, b) => a + b, 0);
const gaps = (radii: number[]) => radii.map((r, i) => r - (radii[i - 1] ?? 0));

describe('spans: proportional, with a floor and a ceiling', () => {
  it('fills the total in proportion when no bound is crossed', () => {
    expect(spans([1, 2, 1], 20, 2, 10)).toEqual([5, 10, 5]);
    expect(spans([0, 0, 0, 0], 8, 1, 8)).toEqual([2, 2, 2, 2]);
  });

  it('a free step is still the floor apart; the rest is shared in proportion', () => {
    const w = spans([0, 1, 3], 20, 2, 20);
    expect(w[0]).toBe(2);
    expect(sum(w)).toBeCloseTo(20, 9);
    expect(w[2]! / w[1]!).toBeCloseTo(3, 9);
  });

  it('one huge step is held at the ceiling, and the rest fills what is left', () => {
    const w = spans([1, 1, 100, 1, 1], 30, 2, 10);
    expect(w[2]).toBe(10);
    expect(sum(w)).toBeCloseTo(30, 9);
    for (const i of [0, 1, 3, 4]) expect(w[i]).toBeCloseTo(5, 9);
  });

  it('the ceiling rises to total/n where fewer could not fill the total', () => {
    expect(spans([1, 5], 20, 2, 5)).toEqual([10, 10]);
    expect(spans([7], 20, 2, 5)).toEqual([20]);
  });

  it('every span stays within its bounds and the spans fill the total, whatever the weights', () => {
    const rnd = seededRandom('spans');
    for (let t = 0; t < 200; t++) {
      const n = 1 + Math.floor(rnd() * 9);
      const ws = Array.from({ length: n }, () => (rnd() < 0.3 ? 0 : rnd() < 0.1 ? rnd() * 1e6 : rnd() * 100));
      const w = spans(ws, 19.5, 2, Math.max(19.5 / 3, 19.5 / n));
      expect(sum(w)).toBeCloseTo(19.5, 6);
      for (const x of w) {
        expect(x).toBeGreaterThanOrEqual(2 - 1e-9);
        expect(x).toBeLessThanOrEqual(Math.max(19.5 / 3, 19.5 / n) + 1e-9);
      }
    }
  });
});

describe('binCosts', () => {
  it('returns fewer costs than bins as they are, free for a negative or missing cost', () => {
    expect(binCosts([3, -1, Number.NaN], 9)).toEqual([3, 0, 0]);
  });

  it('bins past the cap into consecutive groups of near-equal size, each the sum of its steps', () => {
    const costs = Array.from({ length: 300 }, (_, i) => i);
    const bins = binCosts(costs, 9);
    expect(bins).toHaveLength(9);
    expect(sum(bins)).toBe(sum(costs));
    expect(bins[0]).toBe(sum(costs.slice(0, 33)));
    expect(bins[8]).toBe(sum(costs.slice(266)));
  });
});

describe('Ring with costs', () => {
  it('without costs the rings stay even, as before', () => {
    const even = ringGeometry(6, 40);
    for (const g of gaps(even.radii)) expect(g).toBeCloseTo(19.5 / 6, 2);
    expect(ringGeometry(6, 40, [5, 5, 5, 5, 5, 5]).radii).toEqual(even.radii);
  });

  it("costs' length is the count, and each ring is as wide as its step's cost, out to the edge", () => {
    const g = ringGeometry(0, 40, [100, 200, 100, 100, 100, 100]);
    expect(g.radii).toHaveLength(6);
    expect(g.radii.at(-1)).toBe(19.5);
    const [a, b, c] = gaps(g.radii);
    expect(b! / a!).toBeCloseTo(2, 2);
    expect(c).toBeCloseTo(a!, 2);
  });

  it('three rings under a ceiling of a third are even, whatever their costs', () => {
    expect(ringGeometry(0, 40, [100, 200, 100]).radii).toEqual([6.5, 13, 19.5]);
  });

  it('a free step is still a hairline (MIN_GAP) from the last; one huge step takes no more than a third of the radius', () => {
    const free = gaps(ringGeometry(0, 40, [0, 500, 0, 500, 500, 500]).radii);
    expect(free[0]).toBeCloseTo(MIN_GAP, 2);
    expect(free[2]).toBeCloseTo(MIN_GAP, 2);
    expect(free[1]).toBeCloseTo((19.5 - 2 * MIN_GAP) / 4, 2);
    // Where the costly rings at the ceiling still leave room, the free ones share it: the disc is always filled.
    const room = gaps(ringGeometry(0, 40, [0, 500, 0, 500]).radii);
    expect(room).toEqual([3.25, 6.5, 3.25, 6.5]);
    const huge = gaps(ringGeometry(0, 40, [10, 10, 10, 10_000, 10, 10]).radii);
    expect(Math.max(...huge)).toBeCloseTo(19.5 * MAX_SHARE, 2);
    expect(Math.min(...huge)).toBeGreaterThanOrEqual(MIN_GAP - 1e-3);
  });

  it('past the cap the costs are binned, so the drawn rings say where the money went; the stroke still carries the count', () => {
    const front = Array.from({ length: 300 }, (_, i) => (i < 34 ? 1000 : 10));
    const g = ringGeometry(0, 40, front);
    expect(g.radii).toHaveLength(ringCap(40));
    const w = gaps(g.radii);
    // 300 steps into md's nine rings, ~33 a bin: the first bin (all expensive) is held at the ceiling, the second
    // (one expensive step and the rest cheap) next widest, the cheap bins packed tight but over the floor.
    expect(w[0]).toBeCloseTo(19.5 * MAX_SHARE, 2);
    expect(w[1]).toBeGreaterThan(w[2]! * 3);
    for (const x of w.slice(2)) {
      expect(x).toBeGreaterThanOrEqual(MIN_GAP - 1e-3);
      expect(x).toBeLessThan(MIN_SPACING);
    }
    const late = gaps(ringGeometry(0, 1000, Array.from({ length: 300 }, (_, i) => (i >= 270 ? 1000 : 10))).radii);
    expect(late).toHaveLength(MAX_RINGS);
    expect(Math.max(...late)).toBeCloseTo(late.at(-1)!, 2);
    expect(late.at(-1)!).toBeGreaterThan(late[0]! * 4);
    expect(g.stroke).toBeGreaterThan(ringGeometry(9, 40).stroke);
    expect(g.stroke).toBeLessThanOrEqual(Math.min(...w) * 0.6 + 1e-3);
    expect(ringGeometry(300, 40).stroke).toBe(1);
  });

  it('renders a ring a step, circles without a seed and closed paths with one', () => {
    const plain = render(<Ring costs={[1, 2, 3]} size="md" />).container;
    expect(plain.querySelectorAll('circle')).toHaveLength(3);
    expect(plain.querySelector('svg')!.getAttribute('aria-label')).toBe('3 steps');
    const seeded = render(<Ring costs={[1, 2, 3]} size="md" seed="actor-1" />).container;
    expect(seeded.querySelectorAll('circle')).toHaveLength(0);
    expect(seeded.querySelectorAll('path')).toHaveLength(3);
    expect(seeded.querySelector('path')!.getAttribute('d')).toMatch(/Z$/);
  });

  it('the lg fraction draws its children inside, on a --space-16 drawing', () => {
    const { container } = render(<Ring fraction={0.5} size="lg"><span>$0.0500</span></Ring>);
    expect(container.querySelector('svg')!.getAttribute('viewBox')).toBe('0 0 64 64');
    expect(container.querySelector('path')!.getAttribute('stroke-width')).toBe('2');
    expect(container.textContent).toContain('$0.0500');
  });
});

describe('the grain', () => {
  it('is deterministic for a seed and differs between seeds', () => {
    expect(hashSeed('actor-1')).toBe(hashSeed('actor-1'));
    const a = seededRandom('actor-1');
    const b = seededRandom('actor-1');
    for (let i = 0; i < 10; i++) expect(a()).toBe(b());
    expect(grainOf('actor-1')).toEqual(grainOf('actor-1'));
    expect(grainOf('actor-1').phases).not.toEqual(grainOf('actor-2').phases);
    expect(ringPath(grainOf('actor-1'), 20, 12, 3, 19.5)).toBe(ringPath(grainOf('actor-1'), 20, 12, 3, 19.5));
  });

  it('draws in [0, 1)', () => {
    const r = seededRandom(42);
    for (let i = 0; i < 1000; i++) {
      const x = r();
      expect(x).toBeGreaterThanOrEqual(0);
      expect(x).toBeLessThan(1);
    }
  });

  it('wobbles a few percent of the radius at most, and an outer ring stays inside the drawing', () => {
    expect(reach({ phases: [], amps: AMPLITUDES })).toBeCloseTo(0.08, 9);
    const g = grainOf('bounds');
    for (let t = 0; t < Math.PI * 2; t += 0.01) {
      for (const ring of [0, 5, 23]) expect(Math.abs(wobble(g, t, ring) - 1)).toBeLessThanOrEqual(reach(g) + 1e-12);
    }
    const pts = [...ringPath(g, 20, 19.5, 8, 19.5).matchAll(/(-?[\d.]+) (-?[\d.]+)/g)].map((m) => Math.hypot(+m[1]! - 20, +m[2]! - 20));
    expect(Math.max(...pts)).toBeLessThanOrEqual(19.5 + 0.01);
    expect(Math.min(...pts)).toBeGreaterThan(19.5 * (1 - 0.08) / 1.08 - 0.01);
  });

  it('is coherent ring to ring: two neighbouring rings never cross', () => {
    const g = grainOf('coherent');
    for (let t = 0; t < Math.PI * 2; t += 0.05) {
      const inner = 10 * wobble(g, t, 4);
      const outer = 12 * wobble(g, t, 5);
      expect(outer).toBeGreaterThan(inner);
    }
  });
});

describe('Core', () => {
  it('is one band a step, even without costs, edge to edge', () => {
    const g = coreGeometry(36, 480);
    expect(g.bands).toHaveLength(36);
    expect(g.bands[0]!.x0).toBe(0);
    expect(g.bands.at(-1)!.x1).toBe(480);
    for (const b of g.bands) expect(b.x1 - b.x0).toBeCloseTo(480 / 36, 2);
    expect(g.bands[19]).toMatchObject({ from: 20, to: 20 });
  });

  it("each band is as wide as its step's cost, with Ring's floor and a ceiling of a third of the strip", () => {
    const g = coreGeometry(0, 300, [10, 20, 0, 100_000, 10]);
    const w = g.bands.map((b) => b.x1 - b.x0);
    expect(w[1]! / w[0]!).toBeCloseTo(2, 2);
    expect(w[2]).toBeCloseTo(MIN_GAP, 2);
    expect(w[3]).toBeCloseTo(100, 2);
    expect(sum(w)).toBeCloseTo(300, 6);
  });

  it('bins past what the width resolves (bands under two units), each band the sum of its steps', () => {
    const costs = Array.from({ length: 300 }, () => 5);
    const g = coreGeometry(0, 200, costs);
    expect(g.bands).toHaveLength(100);
    expect(g.bands[0]).toMatchObject({ from: 1, to: 3 });
    expect(g.bands.at(-1)).toMatchObject({ to: 300 });
    for (const b of g.bands) expect(b.x1 - b.x0).toBeGreaterThanOrEqual(MIN_SPACING - 1e-3);
  });

  it('every tenth step ends in latewood, a heavier line; a packed run stays thin lines', () => {
    const g = coreGeometry(36, 480);
    expect(g.latewood.flatMap((l, i) => (l ? [i + 1] : []))).toEqual([10, 20, 30]);
    expect(edgeStroke(g, 9)).toBe(1.1);
    expect(edgeStroke(g, 10)).toBe(0.6);
    const packed = coreGeometry(0, 40, [1000, 0, 0, 0, 0, 0, 0, 0, 0, 1000, 1000, 1000]);
    expect(packed.bands[3]!.x1 - packed.bands[3]!.x0).toBeCloseTo(MIN_GAP, 3);
    expect(edgeStroke(packed, 3)).toBeCloseTo(0.35 * MIN_GAP, 3);
    expect(edgeStroke(packed, 11)).toBe(0);
  });

  it('places a mark under the band of its step, and none past either end', () => {
    const g = coreGeometry(36, 360);
    expect(stepX(g, 1)).toBe(5);
    expect(stepX(g, 20)).toBe(195);
    expect(stepX(g, 36)).toBe(355);
    expect(stepX(g, 0)).toBeNull();
    expect(stepX(g, 37)).toBeNull();
    const binned = coreGeometry(300, 200);
    expect(stepX(binned, 299)).toBe(stepX(binned, 300));
  });

  it('renders the strip at its width, a hairline between bands, marks in their state at their step, and the caption', () => {
    const costs = Array.from({ length: 36 }, () => 10);
    const marks = [{ at: 20, tone: 'warn' }, { at: 32, tone: 'bad' }, { at: 36, tone: 'accent' }] as const;
    const { container } = render(<Core costs={costs} size="md" marks={marks}>36 steps</Core>);
    const svg = container.querySelector('svg')!;
    expect(svg.getAttribute('viewBox')).toBe('0 0 480 32');
    expect(svg.getAttribute('aria-label')).toBe('36 steps');
    const g = coreGeometry(36, 480, costs);
    for (const m of marks) {
      const d = container.querySelector(`[data-at="${m.at}"]`)!.getAttribute('d')!;
      expect(d.startsWith(`M${stepX(g, m.at)} `)).toBe(true);
    }
    expect(container.querySelectorAll('path:not([data-at])')).toHaveLength(35);
    expect(container.textContent).toContain('36 steps');
  });

  it('its edges are straight vertical lines', () => {
    const edges = Array.from(render(<Core steps={12} />).container.querySelectorAll('path:not([data-at])'));
    expect(edges.length).toBeGreaterThan(0);
    for (const e of edges) expect(e.getAttribute('d')).toMatch(/^M[\d.]+ [\d.]+V[\d.]+$/);
  });
});
