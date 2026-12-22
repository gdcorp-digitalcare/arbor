// The CoreSample mounts over the vendored kernel: a body per piece between
// breaks, a dot per tenth step in view (two at a fiftieth, three at a
// hundredth), a flag per held step in view, a rough face per crash in view; set
// with more steps retargeting the slide, the step under the loupe told to pick,
// no words drawn, still under reduced motion, and destroy leaving the svg empty
// and the stage unobserved. jsdom has no IntersectionObserver or matchMedia, and
// its frames are the wall clock's, so the kernel's loop is driven by hand: the
// stage is made visible through the observer's callback and each frame is run
// at a clock the test advances.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { HL } from '../hairline/hl';
import { MAX_W, MIN_W, R, coreCamera, coreSampleFigure, widthOf, type CoreStep } from '../coreSampleFigure';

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
afterEach(() => { mounted.forEach((f) => f.destroy()); mounted = []; vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

function mount(input: Parameters<typeof coreSampleFigure>[0], pick?: (i: number | null) => void) {
  const stage = document.createElement('div');
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const read = document.createElement('span');
  stage.append(svg);
  // the kernel maps a pointer across the stage's box to its 400 × 320: a stage of exactly that size maps one to one
  stage.getBoundingClientRect = () => ({ left: 0, top: 0, width: 400, height: 320, right: 400, bottom: 320, x: 0, y: 0, toJSON() {} }) as DOMRect;
  const fig = coreSampleFigure(input)({ stage, svg, read, pick });
  mounted.push(fig);
  /** The drawn elements of a part (a path with nothing to draw has an empty d; a dot not shown is display none). */
  const parts = (name: string) => Array.from(svg.querySelectorAll(`[data-part="${name}"]`)).filter((e) => e.getAttribute('d') !== '' && e.getAttribute('display') !== 'none');
  /** Shows the stage to the loop, then runs it for `seconds` at 60 frames a second. */
  const run = (seconds: number) => {
    observers.at(-1)!.cb([{ target: stage, isIntersecting: true } as unknown as IntersectionObserverEntry], {} as IntersectionObserver);
    for (let i = 0; i < seconds * 60; i++) {
      clock += 1000 / 60;
      const due = frames; frames = [];
      due.forEach((f) => f(clock));
    }
  };
  return { stage, svg, read, fig, parts, run };
}

/** A ledger of n steps: costs round a few hundred micro-dollars, held and crashed where asked. */
function ledger(n: number, { held = [] as number[], crashed = [] as number[] } = {}): CoreStep[] {
  return Array.from({ length: n }, (_, i) => ({ cost: 180 + ((i * 97) % 260), held: held.includes(i), crashed: crashed.includes(i) }));
}
/** The dots the shown steps call for: one at a tenth, two at a fiftieth, three at a hundredth, none where the cut face cuts it. */
const dotsFor = (shown: { index: number; cutR: boolean }[]) => shown.reduce((a, q) => {
  const n = q.index + 1;
  return a + (n % 10 !== 0 || q.cutR ? 0 : n % 100 === 0 ? 3 : n % 50 === 0 ? 2 : 1);
}, 0);

describe('a band', () => {
  it('is its cost in micro-dollars over 40, held between the thinnest and the widest', () => {
    expect(widthOf(300)).toBeCloseTo(7.5);
    expect(widthOf(10)).toBe(MIN_W);
    expect(widthOf(5000)).toBe(MAX_W);
    expect(widthOf(Number.NaN)).toBe(MIN_W);
  });
});

describe('the CoreSample', () => {
  it('draws one body for 34 unbroken steps, a dot per tenth in view, a flag per held step in view', () => {
    const t = mount({ steps: ledger(34, { held: [5, 27, 31] }) });
    const shown = t.fig.shown();
    expect(shown.at(-1)!.index).toBe(33);
    expect(shown[0]!.index).toBeGreaterThan(0); // 34 steps run past where the sample was cut
    expect(shown[0]!.cutL).toBe(true);
    expect(t.parts('body')).toHaveLength(1);
    expect(t.parts('break')).toHaveLength(0);
    expect(t.parts('face')).toHaveLength(1);
    const tenths = shown.filter((q) => (q.index + 1) % 10 === 0 && !q.cutR);
    expect(tenths.length).toBeGreaterThan(0);
    expect(t.parts('dot')).toHaveLength(dotsFor(shown));
    const inView = new Set(shown.map((q) => q.index));
    expect(t.parts('flag')).toHaveLength([5, 27, 31].filter((i) => inView.has(i)).length);
    expect(t.parts('flag').length).toBeGreaterThan(0);
    expect(t.parts('flag').every((e) => e.getAttribute('class') === 'sil hi')).toBe(true);
    expect(t.parts('tenths')).toHaveLength(1);
  });

  it('snaps at a crashed step in view: a body each side, the break a rough face', () => {
    const t = mount({ steps: ledger(34, { crashed: [27] }) });
    const shown = t.fig.shown().map((q) => q.index);
    expect(shown).toContain(27);
    expect(t.parts('body')).toHaveLength(2);
    expect(t.parts('break')).toHaveLength(1);
    expect(t.parts('broken')).toHaveLength(1);
    expect(t.parts('face')).toHaveLength(1); // the newest piece ends at the cut face
  });

  it('marks fifty with two dots and a hundred with three', () => {
    const t = mount({ steps: ledger(52) });
    const shown = t.fig.shown();
    expect(shown.some((q) => q.index === 49 && !q.cutR)).toBe(true);
    expect(t.parts('dot')).toHaveLength(dotsFor(shown));
    const h = mount({ steps: ledger(104) });
    expect(h.fig.shown().some((q) => q.index === 99)).toBe(true);
    expect(h.parts('dot')).toHaveLength(dotsFor(h.fig.shown()));
    expect(dotsFor(h.fig.shown())).toBeGreaterThanOrEqual(3);
  });

  it('set with more steps grows the slide target, not where the core stands, and they slide in', () => {
    const t = mount({ steps: ledger(34) });
    const before = t.fig.slide();
    expect(before.at).toBe(before.to);
    const more = ledger(36);
    t.fig.set({ steps: more });
    const grown = before.to + widthOf(more[34]!.cost) + widthOf(more[35]!.cost);
    expect(t.fig.slide().to).toBeCloseTo(grown);
    expect(t.fig.slide().at).toBe(before.at);
    // the new steps are not yet at the cut face
    expect(t.fig.shown().at(-1)!.index).toBeLessThan(35);
    t.run(1 / 30);
    const mid = t.fig.slide().at;
    expect(mid).toBeGreaterThan(before.at);
    expect(mid).toBeLessThan(grown);
    t.run(4);
    expect(t.fig.slide().at).toBeCloseTo(grown, 2);
    expect(t.fig.shown().at(-1)!.index).toBe(35);
  });

  it('set with a shorter or different ledger lays the bands out again where they stand', () => {
    const t = mount({ steps: ledger(34) });
    const short = ledger(12);
    t.fig.set({ steps: short });
    const total = short.reduce((a, s) => a + widthOf(s.cost), 0);
    expect(t.fig.slide()).toEqual({ at: total, to: total });
    expect(t.fig.shown().map((q) => q.index)).toEqual(Array.from({ length: 12 }, (_, i) => i));
    const changed = ledger(12, { crashed: [4] });
    t.fig.set({ steps: changed });
    expect(t.fig.slide().at).toBeCloseTo(total + 2.4);
    t.run(1 / 60);
    expect(t.parts('body')).toHaveLength(2);
  });

  it('not live, nothing moves: new steps stand at the cut face at once', () => {
    const t = mount({ steps: ledger(34), live: false });
    t.fig.set({ steps: ledger(36) });
    t.run(1 / 60);
    const { at, to } = t.fig.slide();
    expect(at).toBe(to);
    expect(frames).toHaveLength(0);
  });

  it('tells pick the step under the loupe, and null when the hand leaves', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const picks: (number | null)[] = [];
    const t = mount({ steps: ledger(34, { held: [30] }) }, (i) => picks.push(i));
    const q = t.fig.shown().find((s) => s.index === 30)!;
    const [sx, sy] = HL.proj(coreCamera())((q.x0 + q.x1) / 2, 0, R);
    t.stage.dispatchEvent(new MouseEvent('pointermove', { clientX: sx, clientY: sy }));
    expect(picks).toEqual([30]);
    t.run(1 / 60);
    expect(picks).toEqual([30]); // told on a change only
    expect(t.parts('loupe')).toHaveLength(1);
    expect(t.parts('loupe-under')).toHaveLength(1);
    expect(t.read.textContent).toMatch(/^step 31 · \$0\.\d{4} · held$/);
    // well off the core's axis: no step
    t.stage.dispatchEvent(new MouseEvent('pointermove', { clientX: sx, clientY: sy - 120 }));
    expect(picks).toEqual([30, null]);
    t.stage.dispatchEvent(new MouseEvent('pointermove', { clientX: sx, clientY: sy }));
    const leave = new MouseEvent('pointerleave');
    Object.defineProperty(leave, 'pointerType', { value: 'mouse' });
    t.stage.dispatchEvent(leave);
    vi.advanceTimersByTime(10);
    expect(picks).toEqual([30, null, 30, null]);
    t.run(1 / 60);
    expect(t.svg.querySelector('[data-part="loupe"]')!.getAttribute('display')).toBe('none');
  });

  it('draws no words', () => {
    const t = mount({ steps: ledger(60, { held: [44, 51], crashed: [48] }) });
    t.run(1);
    expect(t.svg.querySelectorAll('text')).toHaveLength(0);
    expect(t.svg.textContent).toBe('');
  });

  it('draws the same for the same seed; the seed shapes the rough faces only', () => {
    const steps = ledger(40, { crashed: [33] });
    const drawing = (svg: SVGSVGElement) => svg.innerHTML.replace(/hl-fd\d+/g, 'hl-fd');
    const a = mount({ steps, seed: 7 });
    const b = mount({ steps, seed: 7 });
    const c = mount({ steps, seed: 8 });
    expect(drawing(b.svg)).toBe(drawing(a.svg));
    expect(drawing(c.svg)).not.toBe(drawing(a.svg));
    const smooth = ledger(40);
    expect(drawing(mount({ steps: smooth, seed: 7 }).svg)).toBe(drawing(mount({ steps: smooth, seed: 8 }).svg));
  });

  it('under reduced motion it is drawn still: a new step lands at once and the loop stops', () => {
    reduced = true;
    const t = mount({ steps: ledger(34, { held: [31] }) });
    expect(t.parts('body')).toHaveLength(1);
    expect(t.parts('flag')).toHaveLength(1);
    t.fig.set({ steps: ledger(36) });
    expect(frames.length).toBeGreaterThan(0); // the wake asks for one frame
    t.run(1 / 60);
    const { at, to } = t.fig.slide();
    expect(at).toBe(to);
    expect(t.fig.shown().at(-1)!.index).toBe(35);
    expect(frames).toHaveLength(0); // the tick said still: no frame loop runs on
  });

  it('destroy empties the svg and leaves the loop', () => {
    const t = mount({ steps: ledger(12) });
    expect(t.svg.childNodes.length).toBeGreaterThan(0);
    const o = observers.at(-1)!;
    expect(o.observed.has(t.stage)).toBe(true);
    t.fig.destroy();
    expect(t.svg.childNodes).toHaveLength(0);
    expect(o.unobserve).toHaveBeenCalledWith(t.stage);
    expect(o.disconnect).toHaveBeenCalled();
  });
});
