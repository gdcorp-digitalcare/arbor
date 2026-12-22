// The vendored kernel loads as a module and the Stand mounts over it: the
// trees planted no closer than their gap, the same for the same seed, a group
// a tree, the rest caption, and destroy leaves the svg empty. jsdom has no
// IntersectionObserver or matchMedia, so the kernel's frame loop gets inert
// ones (the loop's ticks are not under test).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { HL } from '../hairline/hl';
import { BANK, GAP, RIVER_W, plant, riverY, standFigure } from '../standFigure';

beforeEach(() => {
  vi.stubGlobal('IntersectionObserver', class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => { vi.unstubAllGlobals(); });

describe('the vendored kernel', () => {
  it('exports the helpers the Stand draws with', () => {
    for (const k of ['Cam', 'fit', 'proj', 'facing', 'circ', 'rings', 'prism', 'ringAt', 'hull', 'poly', 'open', 'clamp', 'spring', 'stepS', 'mk', 'solid', 'put', 'register', 'pointer', 'disposer', 'inject'] as const) {
      expect(typeof HL[k], k).toBe('function');
    }
  });
});

describe('the Stand', () => {
  it('plants the count, no two closer than the gap, the same for the same seed', () => {
    const trees = plant(64, 7).trees;
    expect(trees).toHaveLength(64);
    for (const [i, a] of trees.entries()) for (const b of trees.slice(i + 1)) expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThanOrEqual(GAP);
    expect(plant(64, 7).trees).toEqual(trees);
    expect(plant(64, 8).trees).not.toEqual(trees);
  });

  it('the tallest stands at least 40 and carries three sections; the canopy has one to three', () => {
    for (const seed of [1, 7, 12345, 0xdeadbeef]) {
      const trees = plant(48, seed).trees;
      const top = trees.reduce((a, b) => (b.h > a.h ? b : a));
      expect(top.h).toBeGreaterThanOrEqual(40);
      expect(top.tiers).toBe(3);
      expect(top.kind).toBe('fir');
      for (const t of trees) expect([1, 2, 3]).toContain(t.tiers);
      // spruces are narrow and tiered, never one section
      for (const t of trees.filter((x) => x.kind === 'spruce')) expect(t.tiers).toBeGreaterThanOrEqual(2);
    }
  });

  it('plants no tree in the water or on the bank margin', () => {
    for (const seed of [1, 7, 12345, 0xdeadbeef]) {
      for (const t of plant(48, seed).trees) expect(Math.abs(t.y - riverY(t.x))).toBeGreaterThanOrEqual(RIVER_W / 2 + BANK);
    }
  });

  it('mixes the kinds by the seed: mostly firs, some broadleaves and spruces', () => {
    const kinds = plant(64, 7).trees.map((t) => t.kind);
    expect(kinds.filter((k) => k === 'fir').length).toBeGreaterThan(kinds.length / 2);
    expect(kinds).toContain('broadleaf');
    expect(kinds).toContain('spruce');
    for (const seed of [1, 1234, 98765]) {
      const ks = plant(48, seed).trees.map((t) => t.kind);
      expect(ks.every((k) => k === 'fir' || k === 'broadleaf' || k === 'spruce')).toBe(true);
    }
  });

  it('draws a group a tree, captions rest, and destroy empties the svg', () => {
    const stage = document.createElement('div');
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    const read = document.createElement('span');
    stage.append(svg);
    const fig = standFigure({ count: 36, seed: 7 })({ stage, svg, read }, 1);
    expect(svg.querySelector(':scope > g')!.children).toHaveLength(36 + 2); // the two banks, then a group a tree
    expect(read.textContent).toBe('rest');
    fig.destroy();
    expect(svg.childNodes).toHaveLength(0);
  });

  it('a stand grown in parts stands where the stand grown at once does', () => {
    const whole = plant(64, 7).trees;
    const parts = plant(40, 7);
    parts.more(24);
    expect(parts.trees.map((t) => [t.x, t.y])).toEqual(whole.map((t) => [t.x, t.y]));
  });

  it('trees planted at a given moment break ground then, and still stand where the stand grown at once has them', () => {
    const whole = plant(64, 7).trees;
    const parts = plant(40, 7);
    parts.more(24, 1.5);
    expect(parts.trees.map((t) => [t.x, t.y])).toEqual(whole.map((t) => [t.x, t.y]));
    expect(parts.trees.slice(40).every((t) => t.born === 1.5)).toBe(true);
  });

  it('live, grow(n) adds the new trees into the drawing, and never takes any away', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    const fig = standFigure({ count: 30, seed: 7, live: true })({ stage: document.createElement('div'), svg, read: document.createElement('span') }, 1);
    const groups = () => svg.querySelector(':scope > g')!.children.length - 2; // less the two banks
    expect(groups()).toBe(30);
    fig.grow(33);
    expect(groups()).toBe(33);
    fig.grow(31);
    expect(groups()).toBe(33);
    fig.destroy();
  });
});
