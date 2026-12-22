// The Bench mounts over the vendored kernel: the actor's state laid out as
// slips per station (the trays capped), set moving them by what changed (an
// arrival falls into the inbox, a step's start takes the bottom slip to the
// block, its end sends the replies, extra falls leave from the bottom), not
// live laying everything out in place, the station under the hand told to
// station, no words drawn, landing at once under reduced motion, and destroy
// leaving the svg empty and the stage unobserved. jsdom has no
// IntersectionObserver or matchMedia, and its frames are the wall clock's, so
// the kernel's loop is driven by hand: the stage is made visible through the
// observer's callback and each frame is run at a clock the test advances.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { HL } from '../hairline/hl';
import { BLOCK, CAP_IN, CAP_OUT, IN, OUT, benchCamera, benchFigure, type BenchStation } from '../benchFigure';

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

function mount(input: Parameters<typeof benchFigure>[0], station?: (n: BenchStation | null) => void) {
  const stage = document.createElement('div');
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const read = document.createElement('span');
  stage.append(svg);
  // the kernel maps a pointer across the stage's box to its 400 × 320: a stage of exactly that size maps one to one
  stage.getBoundingClientRect = () => ({ left: 0, top: 0, width: 400, height: 320, right: 400, bottom: 320, x: 0, y: 0, toJSON() {} }) as DOMRect;
  const fig = benchFigure(input)({ stage, svg, read, station });
  mounted.push(fig);
  /** The slips drawn in a station's group (inbox, block, outbox, moving). */
  const drawn = (part: string) => svg.querySelector(`[data-part="${part}"]`)!.childElementCount;
  /** Shows the stage to the loop, then runs it for `seconds` at 60 frames a second. */
  const run = (seconds: number) => {
    observers.at(-1)!.cb([{ target: stage, isIntersecting: true } as unknown as IntersectionObserverEntry], {} as IntersectionObserver);
    for (let i = 0; i < seconds * 60; i++) {
      clock += 1000 / 60;
      const due = frames; frames = [];
      due.forEach((f) => f(clock));
    }
  };
  return { stage, svg, read, fig, drawn, run };
}

const idle = { waiting: 0, working: false, sent: 4, step: 11 };

describe('the Bench', () => {
  it('lays the state out at mount: waiting in the inbox, one on the block while working, sent in the outbox', () => {
    const t = mount({ waiting: 3, working: true, sent: 5, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 3, block: 1, outbox: 5, moving: 0 });
    expect([t.drawn('inbox'), t.drawn('block'), t.drawn('outbox'), t.drawn('moving')]).toEqual([3, 1, 5, 0]);
    expect(t.svg.querySelector('[data-part="cursor"]')!.getAttribute('display')).toBeNull();
    const i = mount(idle);
    expect(i.fig.counts()).toEqual({ inbox: 0, block: 0, outbox: 4, moving: 0 });
    expect(i.svg.querySelector('[data-part="cursor"]')!.getAttribute('display')).toBe('none');
  });

  it('caps the drawn trays; the numbers may run past them', () => {
    const t = mount({ waiting: 30, working: true, sent: 90, step: 400 });
    expect(t.fig.counts()).toEqual({ inbox: CAP_IN, block: 1, outbox: CAP_OUT, moving: 0 });
    t.fig.set({ waiting: 31, working: true, sent: 92, step: 400 });
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: CAP_IN, block: 1, outbox: CAP_OUT, moving: 0 });
  });

  it('a rise in waiting drops new slips into the inbox from above, landing on the stack', () => {
    const t = mount(idle);
    t.fig.set({ ...idle, waiting: 2 });
    expect(t.fig.counts()).toEqual({ inbox: 0, block: 0, outbox: 4, moving: 2 });
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 0, outbox: 4, moving: 0 });
    expect(frames).toHaveLength(0); // nothing moves, the block idle: the loop rests
  });

  it('a step: working takes the bottom slip to the block, its end sends the replies the outbox grew by', () => {
    const t = mount({ ...idle, waiting: 3 });
    t.fig.set({ waiting: 2, working: true, sent: 4, step: 12 }); // the fall is the same event: one slip moves
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 0, outbox: 4, moving: 1 });
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 1, outbox: 4, moving: 0 });
    expect(frames.length).toBeGreaterThan(0); // the point reads while the block works
    t.fig.set({ waiting: 2, working: false, sent: 6, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 0, outbox: 4, moving: 2 });
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 0, outbox: 6, moving: 0 });
    expect(t.svg.querySelector('[data-part="cursor"]')!.getAttribute('display')).toBe('none');
  });

  it('a step that sent nothing still sends one slip, so the motion reads; the oldest leave past the cap', () => {
    const t = mount({ waiting: 0, working: true, sent: CAP_OUT, step: 3 });
    t.fig.set({ waiting: 0, working: false, sent: CAP_OUT, step: 3 });
    expect(t.fig.counts().moving).toBe(1);
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: 0, block: 0, outbox: CAP_OUT, moving: 0 });
  });

  it('working with no fall in waiting drops a slip straight onto the block; extra falls leave from the bottom', () => {
    const t = mount({ ...idle, waiting: 5 });
    t.fig.set({ waiting: 5, working: true, sent: 4, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 5, block: 0, outbox: 4, moving: 1 });
    t.run(3);
    expect(t.fig.counts()).toEqual({ inbox: 5, block: 1, outbox: 4, moving: 0 });
    const bottom = t.svg.querySelector('[data-part="inbox"]')!.firstElementChild;
    t.fig.set({ waiting: 2, working: true, sent: 4, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 2, block: 1, outbox: 4, moving: 0 });
    expect(bottom!.isConnected).toBe(false);
  });

  it('a fall in sent lays the outbox out again in place', () => {
    const t = mount({ ...idle, sent: 5 });
    t.fig.set({ ...idle, sent: 2 });
    expect(t.fig.counts()).toEqual({ inbox: 0, block: 0, outbox: 2, moving: 0 });
  });

  it('not live, nothing moves: every change lands in place at once', () => {
    const t = mount({ ...idle, waiting: 3, live: false });
    t.fig.set({ waiting: 5, working: true, sent: 4, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 5, block: 1, outbox: 4, moving: 0 });
    t.fig.set({ waiting: 5, working: false, sent: 7, step: 13 });
    expect(t.fig.counts()).toEqual({ inbox: 5, block: 0, outbox: CAP_OUT, moving: 0 });
    t.run(1 / 60);
    expect(frames).toHaveLength(0);
  });

  it('under reduced motion it lands at once and the point stands', () => {
    reduced = true;
    const t = mount({ ...idle, waiting: 1 });
    t.fig.set({ waiting: 0, working: true, sent: 4, step: 12 });
    expect(t.fig.counts()).toEqual({ inbox: 0, block: 1, outbox: 4, moving: 0 });
    t.run(1 / 60);
    expect(frames).toHaveLength(0); // the block works, but the point stands: no frame loop runs on
  });

  it('tells station the station under the hand, on a change only, and null when the hand leaves', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const told: (BenchStation | null)[] = [];
    const t = mount({ waiting: 3, working: true, sent: 5, step: 12 }, (n) => told.push(n));
    const P = HL.proj(benchCamera());
    const at = (x: number) => { const [sx, sy] = P(x, 0, 2); t.stage.dispatchEvent(new MouseEvent('pointermove', { clientX: sx, clientY: sy })); };
    at(IN); at(IN + 1); at(BLOCK); at(OUT);
    expect(told).toEqual(['inbox', 'block', 'outbox']);
    expect(t.read.textContent).toBe('outbox · 5 sent');
    at(IN - 30); // the bench beyond the trays
    expect(told).toEqual(['inbox', 'block', 'outbox', null]);
    at(BLOCK);
    expect(t.read.textContent).toBe('step 12 · working');
    const leave = new MouseEvent('pointerleave');
    Object.defineProperty(leave, 'pointerType', { value: 'mouse' });
    t.stage.dispatchEvent(leave);
    vi.advanceTimersByTime(10);
    expect(told).toEqual(['inbox', 'block', 'outbox', null, 'block', null]);
  });

  it('draws no words', () => {
    const t = mount({ waiting: 4, working: true, sent: 3, step: 9 });
    t.fig.set({ waiting: 6, working: false, sent: 5, step: 10 });
    t.run(1);
    expect(t.svg.querySelectorAll('text')).toHaveLength(0);
    expect(t.svg.textContent).toBe('');
  });

  it('draws the same for the same seed; the seed shapes the arrivals only', () => {
    const drawing = (svg: SVGSVGElement) => svg.innerHTML.replace(/hl-fd\d+/g, 'hl-fd');
    const go = (seed: number) => { const t = mount({ ...idle, seed }); t.fig.set({ ...idle, waiting: 2 }); return t.svg; };
    const a = go(7), b = go(7), c = go(8);
    expect(drawing(b)).toBe(drawing(a));
    expect(drawing(c)).not.toBe(drawing(a));
    expect(drawing(mount({ ...idle, waiting: 2, seed: 7 }).svg)).toBe(drawing(mount({ ...idle, waiting: 2, seed: 8 }).svg));
  });

  it('destroy empties the svg and leaves the loop', () => {
    const t = mount(idle);
    expect(t.svg.childNodes.length).toBeGreaterThan(0);
    const o = observers.at(-1)!;
    expect(o.observed.has(t.stage)).toBe(true);
    t.fig.destroy();
    expect(t.svg.childNodes).toHaveLength(0);
    expect(o.unobserve).toHaveBeenCalledWith(t.stage);
    expect(o.disconnect).toHaveBeenCalled();
  });
});
