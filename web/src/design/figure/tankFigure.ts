/**
 * Tank: spend as water in a tank. A clear round tank stands on a plinth; the
 * water in it is what has been spent of the budget, the dashed line round the
 * wall is the budget, and past it the water runs over the front. A faucet
 * stands over the tank and drips: each drop falls, lands and sends a ripple
 * across the surface that dies down; the pointer disturbs the water too (a
 * ripple under it as it moves, a bigger one on a press).
 *
 * The input is the page's spend, in micro-dollars: spent of cap. The fill is
 * spent / cap; with no cap (null or 0) there is no budget to fill, so the tank
 * stands at NO_CAP_FILL with no budget line and can never run over. `set`
 * retargets the fill through springs (one on the fill, one on the level), so
 * a new spend rises to its level and never jumps. Live (the default) the
 * faucet drips; not live it is shut (spend that no longer flows), the water
 * still answering the pointer. The seed (a hash of the entity's id, hash32 in
 * standOf.ts) times the drips off the lip, so a tank is drawn the same way
 * each time and a test can assert the drawing.
 *
 * Under prefers-reduced-motion (the kernel's reducedMotion()) the tank is drawn
 * still: the water flat at its level, no drop falling, no ripple, no drips.
 *
 * Ported from the approved Hairline figure (tank.js) over the vendored kernel,
 * in its classes only, so the colours are the container's (Tank.tsx themes it
 * through the same roles as the Stand). The pattern: a field answered by a
 * wave (a spring per surface point), the hit test on the surface's rest plane,
 * a rest that is a filling tank.
 */
import { HL } from './hairline/hl';
import type { Pt, Sample } from './hairline/hairline';

const {
  Cam, circ, clamp, extremes, facing, fit, hull, open, poly, prism, proj, ringAt, rings, run, seg, unproj,
  spring, stepS, disposer, mk, place, pointer, put, reflect, register, solid, reducedMotion,
} = HL;

/** The spend the tank holds, in micro-dollars (the page's units): spent of cap, cap null when there is no budget. */
export interface Spend { spent: number; cap: number | null }
export interface TankInput extends Spend {
  /** Whether spend still flows: the faucet drips. Default true. */
  live?: boolean;
  /** Times the drips off the lip (hash32 of the entity's id). */
  seed?: number;
}
export interface TankContext { stage: HTMLElement; svg: SVGSVGElement; read: HTMLElement }
export interface TankHandle {
  set(v: Spend): void;
  /** The fill now and the fill it is moving to, and whether a budget line is drawn. */
  fill(): { at: number; to: number; budget: boolean };
  destroy(): void;
}

/** The fill a tank with no budget stands at: no cap means nothing to fill, so a plain third and a bit, and no line. */
export const NO_CAP_FILL = 0.35;
/** The most the tank shows over its budget: past 1.06 the overflow is already full, 1.2 bounds the springs. */
const MOST = 1.2;
/** The fill spend gives: spent / cap, held to [0, 1.2]; with no cap (null or 0), NO_CAP_FILL. */
export function fillOf({ spent, cap }: Spend): number {
  if (cap === null || !(cap > 0)) return NO_CAP_FILL;
  return clamp(spent / cap, 0, MOST);
}
const hasBudget = (cap: number | null) => cap !== null && cap > 0;

export const R = 42, H = 70, WALL = 1.6, PLINTH = 6, N = 48, K = 14; // the tank; N points round the surface, K rings across it
export const SPILL = 0.92; // the budget line's height as a share of the tank's
const FAUCET = { x: -10, y: -14, top: H + 30, arm: 42 }, DRIP = 1.7; // the spout's mouth over the water, and the seconds between drops

/** The water's height at a fill: up to the budget line at 1, proud of the rim past it. */
export const levelOf = (fill: number) => (fill > 1 ? H + 0.8 : clamp(fill, 0, 1) * H * SPILL);

const at = (ring: Sample[], cx: number, cy: number) => ring.map((q) => ({ ...q, u: q.u + cx, v: q.v + cy }));

/** A seeded random (Stand's), so the drips fall the same way each time. */
function random(seed: number) {
  let s = seed >>> 0 || 1;
  return () => { s = (s + 0x6D2B79F5) >>> 0; let t = Math.imul(s ^ (s >>> 15), 1 | s); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
}

/**
 * The Tank holding `spent` of `cap`: a figure's mount, `(ctx) → { set, fill, destroy }`. `view` is the viewBox the
 * svg shows ([x, y, width, height], the kernel's 400 × 320 box by default): the kernel maps the pointer across its
 * whole box, so a figure shown cut to a band maps the point back into the band before the hit test.
 */
export function tankFigure({ spent, cap, live = true, seed = 1 }: TankInput, view: readonly [number, number, number, number] = [0, 0, 400, 320]) {
  return function mount({ stage, svg, read }: TankContext): TankHandle {
    const bag = disposer();
    const rnd = random(seed);
    let budget = hasBudget(cap), tick = 0;
    /** The fill (drives the overflow) and the level (the water's height), each a spring so a new spend never jumps. */
    const fillS = spring(fillOf({ spent, cap }), { k: 40, c: 13 });
    const levelS = spring(levelOf(fillS.x), { k: 40, c: 13 });
    const fill = () => fillS.x;
    const level = () => levelS.x;

    const C = Cam(45, 0.5, 1.6);
    fit(C, [[-R - 8, -R - 8, -PLINTH], [R + 8, R + 8, -PLINTH], [R + 8, -R - 8, -PLINTH], [-R - 8, R + 8, -PLINTH], [FAUCET.x, FAUCET.y - FAUCET.arm, FAUCET.top + 3]], 200, 166);
    const P = proj(C), front = facing(C);

    const g = mk('g', {}, svg);
    // the plinth and the tank's wall: a clear tank, so the wall is an outline and the water shows through
    const [pr, pi] = rings(-R - 8, -R - 8, R + 8, R + 8, 6, 2);
    reflect(svg, g, P, front, pr, -PLINTH, 12);
    put(solid(g), prism(P, front, pr, pi, -PLINTH, 0));
    // the faucet stands behind the tank: its standpipe and arm are drawn before the tank, its mouth over the water after
    const f = FAUCET, fx = f.x, fy = f.y - f.arm;
    put(solid(g), prism(P, front, ...rings(fx - 2, fy - 2, fx + 2, fy + 2, 2, 0.6), -PLINTH, f.top));
    mk('path', { d: poly(hull(ringAt(P, at(circ(2, 8), fx, fy), f.top).concat(ringAt(P, at(circ(2, 8), f.x, f.y), f.top)))), class: 'sil' }, g);
    const outer = circ(R, 32), inner = circ(R - WALL, 32);
    const puddle = mk('path', { class: 'sil', 'data-part': 'puddle' }, g); // past the budget, the water pooled on the plinth round the foot: a plate, so it covers the plinth's lines
    const splashes = mk('path', { class: 'nf lo', 'data-part': 'splashes' }, g); // the rings where the drips land in it
    mk('path', { d: poly(ringAt(P, outer, 0)), class: 'nf lo' }, g); // the foot
    // the water: its body (the hull of the surface and the floor), then the surface as a mesh of rings so the ripple shows
    const body = mk('path', { class: 'sil', 'data-part': 'water' }, g);
    const meshRings = Array.from({ length: K }, () => mk('path', { class: 'nf lo' }, g));
    const surface = mk('path', { class: 'nf hi', 'data-part': 'surface' }, g);
    // the wall over the water: the rim, the two silhouette edges where the rim is widest on screen, and the budget line round it
    mk('path', { d: poly(ringAt(P, outer, H)), class: 'nf' }, g);
    const [l, r] = extremes(P, outer);
    mk('path', { d: seg(P(l.u, l.v, 0), P(l.u, l.v, H)) + seg(P(r.u, r.v, 0), P(r.u, r.v, H)), class: 'nf' }, g);
    const BUDGET_D = open(ringAt(P, run(outer, front), H * SPILL));
    const line = mk('path', { d: budget ? BUDGET_D : '', class: 'nf dash', 'data-part': 'budget' }, g);
    put(solid(g), prism(P, front, ...rings(f.x - 2, f.y - 2, f.x + 2, f.y + 2, 2, 0.6), f.top - 6, f.top));
    const drop = mk('circle', { r: 2.2, class: 'dot', display: 'none', 'data-part': 'drop' }, g);
    // past the budget the water stands proud of the rim and drips off its front lip
    const LIPS = [outer[4]!, outer[2]!, outer[6]!];
    const drips = LIPS.map((n, i) => ({ n, t: -0.4 * i, el: mk('circle', { r: 1.7, class: 'dot', display: 'none', 'data-part': 'drip' }, g) }));
    const landings: { x: number; y: number; age: number }[] = [];

    // the surface: a spring per point of a polar mesh, at rest on the water's level; a ripple sets their targets
    const pts: { k: number; i: number; x: number; y: number; z: ReturnType<typeof spring> }[] = [];
    for (let k = 0; k < K; k++) for (let i = 0; i < N; i++) {
      const rr = ((k + 1) / K) * (R - WALL), a = (i / N) * 2 * Math.PI;
      pts.push({ k, i, x: rr * Math.cos(a), y: rr * Math.sin(a), z: spring(0, { k: 60, c: 4, m: 1 }) });
    }
    /** The live ripples: each a ring spreading from where a drop or the hand struck, fading as it goes. */
    const ripples: { x: number; y: number; amp: number; age: number }[] = [];
    const SPEED = 22, WIDTH = 9;
    const splash = (x: number, y: number, amp: number) => { if (reducedMotion()) return; ripples.push({ x, y, amp, age: 0 }); B.wake(); };
    function rippleAt(p: { x: number; y: number }) {
      let z = 0;
      for (const rp of ripples) {
        const d = Math.hypot(p.x - rp.x, p.y - rp.y), off = d - rp.age * SPEED;
        z += rp.amp * Math.exp(-rp.age * 0.8) * Math.exp(-(off * off) / (2 * WIDTH * WIDTH)) * Math.cos(off * 0.7);
      }
      return z;
    }
    /** How freely a surface point moves: fully at the middle, hardly at the wall, so the water's silhouette stays a line. */
    const edge = (p: { k: number }) => 1 - Math.pow((p.k + 1) / K, 3) * 0.9;

    function draw() {
      const L = level(), rows: Pt[][] = [];
      for (let k = 0; k < K; k++) rows.push(pts.filter((p) => p.k === k).map((p) => P(p.x, p.y, L + p.z.x)));
      const top = rows[K - 1]!;
      meshRings.forEach((el, k) => el.setAttribute('d', k === K - 1 ? '' : poly(rows[k]!)));
      surface.setAttribute('d', poly(top));
      body.setAttribute('d', poly(hull(top.concat(ringAt(P, inner, 0)))));
      // past the line, the water pools on the plinth round the foot: a plate widening the further over, with lobes toward the
      // front, two of which reach the plinth's edge, run over it and pool again on whatever the plinth stands on
      const over = clamp((fill() - 1) / 0.06, 0, 1), EDGE = R + 8, LOBES: [number, number][] = [[0.16, 6], [Math.PI / 2 - 0.16, 5.4], [Math.PI / 4, 3]];
      const spilt = clamp((over - 0.3) / 0.7, 0, 1); // how much has gone over the edge
      if (over > 0) {
        const pool: { u: number; v: number }[] = [];
        for (let i = 0; i < 64; i++) {
          const a = (i / 64) * 2 * Math.PI;
          let rr = R + 3 + 3.5 * over + 0.5 * Math.sin(3 * a + tick * 0.3);
          for (const [la, Lb] of LOBES) { const da = Math.atan2(Math.sin(a - la), Math.cos(a - la)); rr += over * Lb * Math.exp(-(da * da) / (2 * 0.3 * 0.3)); }
          pool.push({ u: clamp(rr * Math.cos(a), -EDGE, EDGE), v: clamp(rr * Math.sin(a), -EDGE, EDGE) });
        }
        // one body of water: where a lobe reaches the edge, its outline leaves the plinth's top, runs down the face, round
        // the pool on the ground and back up, so there is no seam along the edge and the plinth's lines vanish under it
        const out2: Pt[] = [];
        const flat = (i: number) => { const q = pool[i]!; return q.u >= EDGE - 0.01 && q.v > 0 ? 'u' : q.v >= EDGE - 0.01 && q.u > 0 ? 'v' : null; };
        for (let i = 0; i < pool.length; i++) {
          const f0 = flat(i);
          if (!f0 || spilt <= 0 || flat((i + pool.length - 1) % pool.length) === f0) { if (!f0 || spilt <= 0) out2.push(P(pool[i]!.u, pool[i]!.v, 0.2)); continue; }
          let j = i; while (flat((j + 1) % pool.length) === f0) j++;
          const onU = f0 === 'u', face = (u: number, v: number): [number, number] => (onU ? [u, v] : [v, u]);
          const pj = pool[j % pool.length]!;
          const a0 = onU ? pool[i]!.v : pool[i]!.u, a1 = onU ? pj.v : pj.u; // along the face, first to last
          // the sheet narrows as it falls: a fifth wider at the plinth's edge than where it meets the ground, its sides
          // curving in a little on the way down
          const mid = (a0 + a1) / 2, half = Math.abs(a1 - a0) / 2, dir = Math.sign(a1 - a0), reachOut = 3 + 9 * spilt;
          const foot = half / 1.2, waist = (half + foot) / 2 - 0.3 * (half - foot);
          const side = (sign: number): [number, number, number][] => [[EDGE, mid + sign * half, 0], [EDGE + 0.2, mid + sign * waist, -PLINTH / 2], [EDGE + 0.4, mid + sign * foot, -PLINTH]];
          for (const [u, v, z] of side(-dir)) out2.push(P(...face(u, v), z));
          for (let k = 0; k <= 24; k++) {
            const ang = -dir * Math.PI / 2 + dir * (k / 24) * Math.PI, c = Math.cos(ang);
            const reach = reachOut * (1 + 0.4 * spilt * c * c) * (1 + 0.03 * Math.sin(3 * ang + tick * 0.4));
            out2.push(P(...face(EDGE + 0.4 + reach * c, mid + Math.sin(ang) * (foot + 4 * c)), -PLINTH + 0.15));
          }
          for (const [u, v, z] of side(dir).reverse()) out2.push(P(...face(u, v), z));
          i = j;
        }
        puddle.setAttribute('d', poly(out2));
      } else puddle.setAttribute('d', '');
      splashes.setAttribute('d', landings.map((rp) => poly(ringAt(P, at(circ(1 + 4 * rp.age, 12), rp.x, rp.y), 0.3))).join(''));
    }

    /** Still: the water flat at its level, nothing falling, no ring spreading. */
    function still() {
      falling = null;
      drop.setAttribute('display', 'none');
      for (const d of drips) { d.el.setAttribute('display', 'none'); d.t = -0.3; }
      ripples.length = 0;
      landings.length = 0;
      for (const p of pts) { p.z.t = 0; stepS(p.z, 0); }
    }

    // the drip: a drop leaves the mouth every DRIP seconds, falls to the water, and lands as a ripple
    let since = 0.4, falling: number | null = null;
    const B = register(stage, (dt) => {
      stepS(fillS, dt);
      stepS(levelS, dt);
      if (reducedMotion()) { still(); draw(); return false; } // still drawing; a wake (a new spend) draws it again
      tick += dt;
      if (live) {
        since += dt;
        if (falling === null && since >= DRIP) { falling = 0; since = 0; }
      }
      if (falling !== null) {
        falling += dt;
        const z = f.top - 6 - 0.5 * 420 * falling * falling;
        if (z <= level()) { falling = null; drop.setAttribute('display', 'none'); splash(f.x, f.y, 4.5); }
        else { drop.removeAttribute('display'); place(drop, P(f.x, f.y, z)); }
      }
      // the drips off the lip while the tank is over: each falls from the rim to the puddle and lands as a small ring there
      const overNow = fill() > 1;
      for (const d of drips) {
        if (!overNow) { d.el.setAttribute('display', 'none'); d.t = -0.3; continue; }
        d.t += dt;
        if (d.t < 0) continue;
        const z = H - 0.5 * 420 * d.t * d.t;
        if (z <= 0) { d.t = -(0.5 + 0.5 * rnd()); d.el.setAttribute('display', 'none'); landings.push({ x: d.n.u * 1.03, y: d.n.v * 1.03, age: 0 }); }
        else { d.el.removeAttribute('display'); place(d.el, P(d.n.u * 1.03, d.n.v * 1.03, z)); }
      }
      for (const rp of landings) rp.age += dt;
      while (landings.length && landings[0]!.age > 0.7) landings.shift();
      // the filling's slow swell, a low wave travelling round the rim, and over it every live ripple
      for (const rp of ripples) rp.age += dt;
      while (ripples.length && ripples[0]!.age > 4) ripples.shift();
      const swell = 0.45 * Math.sin(tick * 1.4);
      for (const p of pts) {
        p.z.t = (swell * Math.sin(Math.atan2(p.y, p.x) * 2 + tick) + rippleAt(p)) * edge(p);
        stepS(p.z, dt);
      }
      draw();
      return true; // ambient: the water never quite stills
    });
    bag.add(B.unregister);

    /** The hand on the water: a ripple from under it (a press a bigger one), and the read-out (the page hides it). */
    let lastHand = -1;
    const [vx, vy, vw, vh] = view;
    function ripple([px, py]: Pt, amp: number) {
      const [hx, hy] = unproj(C, vx + (px / 400) * vw, vy + (py / 320) * vh, level());
      if (Math.hypot(hx, hy) > R - WALL) { read.textContent = 'rest'; return; }
      if (amp > 2 || tick - lastHand > 0.12) { lastHand = tick; splash(hx, hy, amp); }
      read.textContent = budget ? `${Math.round(clamp(fill(), 0, MOST) * 100)}% of the budget` : 'no budget';
    }
    bag.add(pointer(stage, {
      move: (pt) => ripple(pt, 2),
      down: (pt) => ripple(pt, 4),
      leave: () => { read.textContent = 'rest'; B.wake(); },
    }));
    read.textContent = 'rest';
    bag.add(() => svg.replaceChildren());

    return {
      set: (v) => {
        budget = hasBudget(v.cap);
        line.setAttribute('d', budget ? BUDGET_D : '');
        fillS.t = fillOf(v);
        levelS.t = levelOf(fillS.t);
        B.wake();
      },
      fill: () => ({ at: fillS.x, to: fillS.t, budget }),
      destroy: bag.dispose,
    };
  };
}
