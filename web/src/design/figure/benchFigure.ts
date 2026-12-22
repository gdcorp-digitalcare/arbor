/**
 * Bench: one actor at work. A bench carries three stations in a row: the
 * inbox, a tray where messages wait as a stack of slips; the block, where the
 * actor works on one slip at a time, a point reading across it line by line;
 * and the outbox, a tray where its replies pile up to be taken. Messages
 * arrive from above and land in the inbox; the actor takes the bottom one,
 * works, and sends its replies. Nothing happens between steps: the block is
 * empty until the next slip is taken.
 *
 * The input is the actor's real state, not a rate: `waiting` slips in its
 * inbox, whether a step is `working`, `sent` slips in its outbox, the `step`
 * the block is on (the read-out's, which the page hides). The drawn stacks are
 * capped at CAP_IN and CAP_OUT; the numbers may run past them. `set` moves
 * slips by what changed:
 * - `working` turning true takes the bottom slip of the inbox to the block
 *   when `waiting` fell (the same event: that slip is one of the fall), or
 *   drops one onto the block from above when it did not (the message came and
 *   was taken between two reads) or the inbox is empty;
 * - `working` turning false consumes the slip on the block and sends
 *   `sent - previous sent` replies to the outbox, one when it did not grow, so
 *   the motion still reads; `sent` growing while the block works sends its
 *   replies from the block without consuming the slip;
 * - then the inbox moves to min(waiting, CAP_IN): new slips fall into it from
 *   above, extra ones leave from the bottom;
 * - `sent` falling (a different actor, a reset) lays the outbox out again.
 * Live (the default) slips move on springs and the point reads while the block
 * works; not live everything is laid out in place with no motion. The loop is
 * not ambient: it runs while a slip moves and while the block works.
 *
 * Nothing is random: the seed (hash32 of the actor's id, standOf.ts) drives a
 * seeded generator for the wobble a slip arrives with, and nothing else.
 *
 * Under prefers-reduced-motion (the kernel's reducedMotion()) the bench lands
 * at once: a slip is where it goes on the next frame, and the point stands.
 *
 * The station under the hand is told to `station` ('inbox', 'block',
 * 'outbox'; null off them or when the hand leaves) on each change.
 *
 * Ported from the approved Hairline figure (actor.js) over the vendored kernel,
 * in its classes only, so the colours are the container's (Bench.tsx themes it
 * through the same roles as the Stand). The pattern: discrete items on springs
 * (Riffle's), the hit on the bench's plane.
 */
import { HL } from './hairline/hl';
import type { Pt, Solid, Spring } from './hairline/hairline';

const {
  Cam, facing, fit, lerp, prism, proj, rings, unproj,
  spring, stepS, disposer, mk, place, pointer, put, reflect, register, solid, reducedMotion,
} = HL;

/** The actor's state the bench draws. */
export interface BenchState {
  /** Slips in the inbox. */
  waiting: number;
  /** Whether a step is running: a slip on the block. */
  working: boolean;
  /** Slips in the outbox. */
  sent: number;
  /** The step the block is on (the read-out's). */
  step: number;
}
export interface BenchInput extends BenchState {
  /** Whether the actor still runs: slips move. Default true. */
  live?: boolean;
  /** Shapes the wobble a slip arrives with (hash32 of the actor's id). */
  seed?: number;
}
export type BenchStation = 'inbox' | 'block' | 'outbox';
export interface BenchContext {
  stage: HTMLElement;
  svg: SVGSVGElement;
  read: HTMLElement;
  /** Told the station under the hand on each change; null off the stations or when the hand leaves. */
  station?: (name: BenchStation | null) => void;
}
/** The slips by where they are: resting in a station, or on their way. */
export interface BenchCounts { inbox: number; block: number; outbox: number; moving: number }
export interface BenchHandle {
  set(v: BenchState): void;
  /** The slips at each station now; moving counts a slip on its way to any of them. */
  counts(): BenchCounts;
  destroy(): void;
}

export const IN = -42, BLOCK = 0, OUT = 42; // the stations' x along the bench
const TRAY = [11, 8.5] as const, SLIP = [8, 5.5] as const, THICK = 1.3, LIFT = 14; // half-sizes
export const BLOCK_H = 7;
/** The most slips each tray draws; the counts may run past them. */
export const CAP_IN = 8, CAP_OUT = 6;
const READ = 1.6; // seconds the point takes to read across a slip
const HIT = [14, 11] as const; // the half-size of a station's footprint under the hand
const DROP = 34; // the height a new slip falls from

/** The figure's camera, fitted round the bench and a slip falling in, in the kernel's whole box. */
export function benchCamera() {
  const C = Cam(45, 0.5, 2.75);
  fit(C, [[IN - 22, -20, -5], [OUT + 22, 20, -5], [OUT + 22, -20, -5], [IN - 22, 20, -5], [BLOCK, 0, 30]], 200, 166);
  return C;
}

/** A seeded random (Stand's), so a slip arrives with the same wobble each time. */
function random(seed: number) {
  let s = seed >>> 0 || 1;
  return () => { s = (s + 0x6D2B79F5) >>> 0; let t = Math.imul(s ^ (s >>> 15), 1 | s); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
}

type SlipState = 'arriving' | 'queued' | 'taking' | 'working' | 'reply' | 'sent';
interface Slip { el: Solid; x: Spring; y: Spring; z: Spring; state: SlipState; delay: number }

const counted = (n: number) => (Number.isFinite(n) ? Math.max(0, Math.floor(n)) : 0);

/**
 * The Bench of an actor: a figure's mount, `(ctx) → { set, counts, destroy }`. `view` is the viewBox the svg shows
 * ([x, y, width, height], the kernel's 400 × 320 box by default): the kernel maps the pointer across its whole box, so
 * a figure shown cut to a band maps the point back into the band before the hit test.
 */
export function benchFigure({ live = true, seed = 1, ...initial }: BenchInput, view: readonly [number, number, number, number] = [0, 0, 400, 320]) {
  return function mount({ stage, svg, read, station: tell }: BenchContext): BenchHandle {
    const bag = disposer();
    const rnd = random(seed);
    let now: BenchState = { waiting: counted(initial.waiting), working: !!initial.working, sent: counted(initial.sent), step: counted(initial.step) };
    let hand: BenchStation | 'bench' | null = null, told: BenchStation | null = null, shown = '', reading = 0;

    const C = benchCamera();
    const P = proj(C), front = facing(C);

    const g = mk('g', {}, svg);
    // the bench, then the three stations far to near: the inbox tray, the block, the outbox tray
    const [br, bi] = rings(IN - 20, -17, OUT + 20, 17, 5, 1.6);
    reflect(svg, g, P, front, br, -4, 10);
    put(solid(g), prism(P, front, br, bi, -4, 0));
    const tray = (x: number) => put(solid(g), prism(P, front, ...rings(x - TRAY[0], -TRAY[1], x + TRAY[0], TRAY[1], 2.5, 1.8), 0, 2.6));
    tray(IN);
    const slipsIn = mk('g', { 'data-part': 'inbox' }, g);
    put(solid(g), prism(P, front, ...rings(BLOCK - 10, -8, BLOCK + 10, 8, 2.5, 1), 0, BLOCK_H));
    const slipsBlock = mk('g', { 'data-part': 'block' }, g);
    tray(OUT);
    const slipsOut = mk('g', { 'data-part': 'outbox' }, g);
    const moving = mk('g', { 'data-part': 'moving' }, g);
    const cursor = mk('circle', { r: 1.6, class: 'dot', display: 'none', 'data-part': 'cursor' }, g);

    // a slip: a thin rounded tablet on three springs, in one of the stations or on its way between them
    let slips: Slip[] = [];
    const springs = () => ({ k: 70, c: 13, m: 1 });
    function slip(x: number, y: number, z: number, state: SlipState, cls = ''): Slip {
      const el = solid(moving);
      el.sil.setAttribute('class', cls ? `sil ${cls}` : 'sil');
      const s: Slip = { el, x: spring(x, springs()), y: spring(y, springs()), z: spring(z, springs()), state, delay: 0 };
      slips.push(s);
      return s;
    }
    const remove = (s: Slip) => { slips = slips.filter((q) => q !== s); s.el.g.remove(); };
    const home = (s: Slip, parent: Element) => parent.appendChild(s.el.g);
    const homeOf = (state: SlipState) => (state === 'queued' ? slipsIn : state === 'working' ? slipsBlock : state === 'sent' ? slipsOut : moving);
    const settle = (s: Slip, x: number, y: number, z: number, state: SlipState) => { s.x.t = x; s.y.t = y; s.z.t = z; s.state = state; home(s, moving); };
    const landed = (s: Slip) => Math.abs(s.x.x - s.x.t) < 0.4 && Math.abs(s.y.x - s.y.t) < 0.4 && Math.abs(s.z.x - s.z.t) < 0.4;
    const of = (...states: SlipState[]) => slips.filter((s) => states.includes(s.state));
    const stackZ = (i: number) => 1 + i * THICK;

    /** A slip that has arrived where it was going: it rests in its station. */
    function land(s: Slip) {
      s.x.x = s.x.t; s.y.x = s.y.t; s.z.x = s.z.t; s.x.v = s.y.v = s.z.v = 0; s.delay = 0;
      if (s.state === 'arriving') s.state = 'queued';
      else if (s.state === 'taking') s.state = 'working';
      else if (s.state === 'reply') { s.state = 'sent'; s.el.sil.setAttribute('class', 'sil'); }
      home(s, homeOf(s.state));
    }
    /** The trays keep their stacks from the bottom up, the outbox no taller than its cap (the oldest leave). */
    function restack() {
      of('queued', 'arriving').forEach((s, i) => { s.z.t = stackZ(i); });
      const out = of('sent', 'reply');
      while (out.length > CAP_OUT) remove(out.shift()!);
      out.forEach((s, i) => { s.z.t = stackZ(i); });
    }

    /** A message arrives: a slip falls from above onto the inbox's stack, with a little wobble. */
    const arrive = () => {
      const q = of('queued', 'arriving').length;
      const s = slip(IN + (rnd() - 0.5) * 2, (rnd() - 0.5) * 2, DROP, 'arriving');
      s.x.t = IN; s.y.t = 0; s.z.t = stackZ(q);
    };
    /** The step begins: the bottom slip of the inbox goes to the block, or, when none came from it, one drops onto the block. */
    function take(fromInbox: boolean) {
      const q = of('queued', 'arriving');
      const s = fromInbox && q.length ? q[0]! : slip(BLOCK + (rnd() - 0.5) * 2, (rnd() - 0.5) * 2, DROP, 'taking');
      if (s.state !== 'taking') s.z.x += LIFT * 0.6;
      settle(s, BLOCK, 0, BLOCK_H, 'taking');
      reading = 0;
    }
    /** Replies leave the block for the outbox, the first bright until it lands, one after another. */
    function reply(n: number) {
      const base = of('sent', 'reply').length;
      for (let i = 0; i < Math.min(n, CAP_OUT); i++) {
        const r = slip(BLOCK, 0, BLOCK_H + LIFT + i * 3, 'reply', i === 0 ? 'hi' : '');
        r.x.t = OUT; r.y.t = 0; r.z.t = stackZ(base + i); r.delay = 0.18 * i;
      }
      restack();
    }

    /** The rest pose: the state laid out in place. */
    function layout(v: BenchState) {
      slips.forEach((s) => s.el.g.remove());
      slips = [];
      for (let i = 0; i < Math.min(v.waiting, CAP_IN); i++) home(slip(IN, 0, stackZ(i), 'queued'), slipsIn);
      if (v.working) home(slip(BLOCK, 0, BLOCK_H, 'working'), slipsBlock);
      for (let i = 0; i < Math.min(v.sent, CAP_OUT); i++) home(slip(OUT, 0, stackZ(i), 'sent'), slipsOut);
    }
    layout(now);

    /** The state moves: the slips that move, as the head comment says. */
    function apply(next: BenchState) {
      const prev = now;
      now = next;
      if (next.sent < prev.sent) {
        of('sent', 'reply').forEach(remove);
        for (let i = 0; i < Math.min(next.sent, CAP_OUT); i++) home(slip(OUT, 0, stackZ(i), 'sent'), slipsOut);
      }
      const grew = Math.max(0, next.sent - prev.sent);
      if (prev.working && !next.working) {
        of('working', 'taking').forEach(remove);
        reply(Math.max(1, grew));
      } else if (grew > 0) reply(grew);
      if (!prev.working && next.working) take(next.waiting < prev.waiting);
      // the inbox to min(waiting, CAP_IN): new slips fall in from above, extra ones leave from the bottom
      const target = Math.min(next.waiting, CAP_IN);
      let q = of('queued', 'arriving');
      while (q.length > target) { remove(q[0]!); q = q.slice(1); }
      for (let n = q.length; n < target; n++) arrive();
      restack();
      if (!live || reducedMotion()) slips.forEach(land);
    }

    function draw() {
      for (const s of slips) {
        const [hx, hy] = SLIP, x = s.x.x, y = s.y.x, z = s.z.x;
        put(s.el, prism(P, front, ...rings(x - hx, y - hy, x + hx, y + hy, 1.6, 0.6), z, z + THICK));
      }
      // the point reading across the slip on the block, line by line, while the actor works
      if (of('working').length) {
        const u = ((reading % READ) / READ) * 3, line = Math.min(Math.floor(u), 2), along = u - line;
        cursor.removeAttribute('display');
        place(cursor, P(BLOCK + lerp(-5.5, 5.5, along), lerp(-3, 3, line / 2), BLOCK_H + THICK + 0.6));
      } else cursor.setAttribute('display', 'none');
    }

    /** The read-out (the page hides it): the station under the hand and its count. */
    function caption() {
      const t = hand === null ? 'rest'
        : hand === 'inbox' ? `inbox · ${now.waiting} waiting`
          : hand === 'block' ? `step ${now.step} · ${now.working ? 'working' : 'idle'}`
            : hand === 'outbox' ? `outbox · ${now.sent} sent`
              : `${now.waiting} waiting · ${now.sent} sent`;
      if (t !== shown) { shown = t; read.textContent = t; }
    }

    const B = register(stage, (dt) => {
      const still = !live || reducedMotion();
      let busy = false;
      for (const s of slips.slice()) {
        if (still) { if (s.state !== 'queued' && s.state !== 'working' && s.state !== 'sent') land(s); continue; }
        if (s.delay > 0) { s.delay -= dt; busy = true; continue; }
        const m = [stepS(s.x, dt), stepS(s.y, dt), stepS(s.z, dt)].some(Boolean);
        if (s.state === 'arriving' || s.state === 'taking' || s.state === 'reply') {
          if (landed(s)) land(s);
          else busy = true;
        }
        busy = busy || m;
      }
      const working = of('working').length > 0;
      if (working && !still) reading += dt;
      draw();
      caption();
      return busy || (working && !still);
    });
    bag.add(B.unregister);

    const [vx, vy, vw, vh] = view;
    /** Which station is under the hand, on the bench's plane, from a point in the kernel's whole box mapped back into the cut. */
    function stationAt([px, py]: Pt): BenchStation | 'bench' {
      const sx = vx + (px / 400) * vw, sy = vy + (py / 320) * vh;
      const [x, y] = unproj(C, sx, sy, 2);
      if (Math.abs(y) > HIT[1]) return 'bench';
      for (const [name, cx] of [['inbox', IN], ['block', BLOCK], ['outbox', OUT]] as const) if (Math.abs(x - cx) < HIT[0]) return name;
      return 'bench';
    }
    function aim(h: BenchStation | 'bench' | null) {
      hand = h;
      const t = h === null || h === 'bench' ? null : h;
      if (t !== told) { told = t; tell?.(t); }
      caption();
    }
    bag.add(pointer(stage, {
      move: (pt) => aim(stationAt(pt)),
      leave: () => aim(null),
    }));
    bag.add(() => svg.replaceChildren());

    return {
      set: (v) => {
        const next = { waiting: counted(v.waiting), working: !!v.working, sent: counted(v.sent), step: counted(v.step) };
        if (next.waiting === now.waiting && next.working === now.working && next.sent === now.sent && next.step === now.step) return;
        apply(next);
        draw();
        caption();
        B.wake();
      },
      counts: () => ({ inbox: of('queued').length, block: of('working').length, outbox: of('sent').length, moving: of('arriving', 'taking', 'reply').length }),
      destroy: bag.dispose,
    };
  };
}
