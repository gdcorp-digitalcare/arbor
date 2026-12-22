// The Tank mounts over the vendored kernel: the budget line only with a cap,
// the overflow only past it, set retargeting the fill on a spring, the drawing
// the same for the same seed, still under reduced motion, and destroy leaving
// the svg empty and the stage unobserved. jsdom has no IntersectionObserver or
// matchMedia, and its frames are the wall clock's, so the kernel's loop is
// driven by hand: the stage is made visible through the observer's callback
// and each frame is run at a clock the test advances.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { NO_CAP_FILL, fillOf, levelOf, tankFigure, H, SPILL } from '../tankFigure';

let observers: { cb: IntersectionObserverCallback; observed: Set<Element>; unobserve: ReturnType<typeof vi.fn>; disconnect: ReturnType<typeof vi.fn> }[] = [];
let frames: FrameRequestCallback[] = [];
let clock = 0;
let reduced = false;

beforeEach(() => {
  observers = []; frames = []; clock = 1000; reduced = false;
  vi.stubGlobal('IntersectionObserver', class {
    o: (typeof observers)[number];
    constructor(cb: IntersectionObserverCallback) {
      this.o = { cb, observed: new Set(), unobserve: vi.fn(), disconnect: vi.fn() };
      observers.push(this.o);
    }
    observe(el: Element) { this.o.observed.add(el); }
    unobserve(el: Element) { this.o.observed.delete(el); this.o.unobserve(el); }
    disconnect() { this.o.disconnect(); }
  });
  vi.stubGlobal('matchMedia', () => ({ matches: reduced, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => { frames.push(cb); return frames.length; });
  vi.stubGlobal('cancelAnimationFrame', () => { frames = []; });
  vi.spyOn(performance, 'now').mockImplementation(() => clock);
});
/** Every figure a test mounted, destroyed after it whatever it asserted, so a failure never leaves a board in the kernel's loop. */
let mounted: { destroy(): void }[] = [];
afterEach(() => { mounted.forEach((f) => f.destroy()); mounted = []; vi.restoreAllMocks(); vi.unstubAllGlobals(); });

function mount(input: Parameters<typeof tankFigure>[0]) {
  const stage = document.createElement('div');
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const read = document.createElement('span');
  stage.append(svg);
  const fig = tankFigure(input)({ stage, svg, read });
  mounted.push(fig);
  const part = (name: string) => svg.querySelector(`[data-part="${name}"]`)!;
  const parts = (name: string) => Array.from(svg.querySelectorAll(`[data-part="${name}"]`));
  /** Shows the stage to the loop, then runs it for `seconds` at 60 frames a second. */
  const run = (seconds: number) => {
    observers.at(-1)!.cb([{ target: stage, isIntersecting: true } as unknown as IntersectionObserverEntry], {} as IntersectionObserver);
    for (let i = 0; i < seconds * 60; i++) {
      clock += 1000 / 60;
      const due = frames; frames = [];
      due.forEach((f) => f(clock));
    }
  };
  return { stage, svg, read, fig, part, parts, run };
}
const cap = 1_000_000; // a dollar, in micro-dollars

describe('the fill', () => {
  it('is spent over cap, held to 1.2; with no cap (null or 0) the no-budget fill', () => {
    expect(fillOf({ spent: 350_000, cap })).toBeCloseTo(0.35);
    expect(fillOf({ spent: 1_060_000, cap })).toBeCloseTo(1.06);
    expect(fillOf({ spent: 9_000_000, cap })).toBe(1.2);
    expect(fillOf({ spent: 500_000, cap: null })).toBe(NO_CAP_FILL);
    expect(fillOf({ spent: 500_000, cap: 0 })).toBe(NO_CAP_FILL);
  });
  it('stands at the budget line at the cap and proud of the rim past it', () => {
    expect(levelOf(1)).toBeCloseTo(H * SPILL);
    expect(levelOf(1.06)).toBeGreaterThan(H);
  });
});

describe('the Tank', () => {
  it('draws the budget line only with a cap', () => {
    const withCap = mount({ spent: 350_000, cap });
    expect(withCap.part('budget').getAttribute('d')).not.toBe('');
    withCap.fig.destroy();
    for (const none of [null, 0]) {
      const t = mount({ spent: 350_000, cap: none });
      expect(t.part('budget').getAttribute('d')).toBe('');
      expect(t.fig.fill()).toEqual({ at: NO_CAP_FILL, to: NO_CAP_FILL, budget: false });
      t.fig.destroy();
    }
  });

  it('runs over only past the cap: the puddle and its sheets drawn over, nothing under or at it', () => {
    for (const share of [0.35, 0.95, 1]) {
      const t = mount({ spent: share * cap, cap });
      expect(t.part('puddle').getAttribute('d'), `at ${share}`).toBe('');
      t.run(2);
      expect(t.parts('drip').every((d) => d.getAttribute('display') === 'none'), `at ${share}`).toBe(true);
      t.fig.destroy();
    }
    const over = mount({ spent: 1.06 * cap, cap });
    const d = over.part('puddle').getAttribute('d')!;
    expect(d).not.toBe('');
    // the puddle's outline runs down the plinth's faces to the ground: many more points than the plate alone
    expect(d.split('L').length).toBeGreaterThan(64);
    over.run(1);
    expect(over.parts('drip').some((e) => e.getAttribute('display') !== 'none')).toBe(true);
    over.fig.destroy();
  });

  it('set retargets the fill, which rises on its spring rather than jumping', () => {
    const t = mount({ spent: 350_000, cap });
    const water = t.part('water').getAttribute('d');
    t.fig.set({ spent: 950_000, cap });
    expect(t.fig.fill().to).toBeCloseTo(0.95);
    expect(t.fig.fill().at).toBeCloseTo(0.35);
    t.run(1 / 30);
    const part = t.fig.fill().at;
    expect(part).toBeGreaterThan(0.35);
    expect(part).toBeLessThan(0.95);
    t.run(4);
    expect(t.fig.fill().at).toBeCloseTo(0.95, 2);
    expect(t.part('water').getAttribute('d')).not.toBe(water);
    // a cap taken away takes the line with it
    t.fig.set({ spent: 950_000, cap: null });
    expect(t.part('budget').getAttribute('d')).toBe('');
    expect(t.fig.fill().to).toBe(NO_CAP_FILL);
    t.fig.destroy();
  });

  it('the faucet drips, each drop landing as a ripple; shut when not live', () => {
    const t = mount({ spent: 500_000, cap });
    const flat = t.part('surface').getAttribute('d');
    let fell = false;
    for (let i = 0; i < 40 && !fell; i++) { t.run(0.1); fell = t.part('drop').getAttribute('display') !== 'none'; }
    expect(fell).toBe(true);
    t.run(1);
    expect(t.part('surface').getAttribute('d')).not.toBe(flat);
    t.fig.destroy();

    const shut = mount({ spent: 500_000, cap, live: false });
    for (let i = 0; i < 40; i++) { shut.run(0.1); expect(shut.part('drop').getAttribute('display')).toBe('none'); }
    shut.fig.destroy();
  });

  it('draws the same for the same seed', () => {
    const a = mount({ spent: 1_060_000, cap, seed: 7 });
    a.run(3);
    // the kernel numbers each fade mask from a counter of its own, so the ids are left out of the comparison
    const drawing = (svg: SVGSVGElement) => svg.innerHTML.replace(/hl-fd\d+/g, 'hl-fd');
    const drawn = drawing(a.svg);
    a.fig.destroy();
    clock = 1000;
    const b = mount({ spent: 1_060_000, cap, seed: 7 });
    b.run(3);
    expect(drawing(b.svg)).toBe(drawn);
    const other = mount({ spent: 1_060_000, cap, seed: 8 });
    clock = 1000;
    other.run(3);
    expect(drawing(other.svg)).not.toBe(drawn);
    other.fig.destroy();
    b.fig.destroy();
  });

  it('under reduced motion it is drawn still: no drop, no drip, a flat surface, the overflow still there', () => {
    reduced = true;
    const t = mount({ spent: 1_060_000, cap });
    const surface = t.part('surface').getAttribute('d');
    t.run(4);
    expect(t.part('drop').getAttribute('display')).toBe('none');
    expect(t.parts('drip').every((d) => d.getAttribute('display') === 'none')).toBe(true);
    expect(t.part('surface').getAttribute('d')).toBe(surface);
    expect(t.part('puddle').getAttribute('d')).not.toBe('');
    // a new spend lands at once
    t.fig.set({ spent: 400_000, cap });
    t.run(1 / 60);
    expect(t.fig.fill().at).toBeCloseTo(0.4);
    expect(t.part('puddle').getAttribute('d')).toBe('');
    t.fig.destroy();
  });

  it('destroy empties the svg and leaves the loop', () => {
    const t = mount({ spent: 350_000, cap });
    expect(t.svg.childNodes.length).toBeGreaterThan(0);
    const o = observers.at(-1)!;
    expect(o.observed.has(t.stage)).toBe(true);
    t.fig.destroy();
    expect(t.svg.childNodes).toHaveLength(0);
    expect(o.unobserve).toHaveBeenCalledWith(t.stage);
    expect(o.disconnect).toHaveBeenCalled();
  });
});
