/**
 * Stand: a forest growing along a river. An S-curve of water crosses a patch
 * of bare ground; trees break ground one after another in a random order on
 * its banks, thickest near the water and thinning away from it, never in it,
 * and grow to their heights: mostly firs, with broadleaves (a round crown on
 * a taller trunk) and narrow spruces among them, the mix set by the seed. The
 * pointer's x scrubs the growing, bare earth at the left and the full stand
 * at the right; with no hand on it the stand grows from nothing, holds, and
 * grows again. The value is how fast (1, the lap speed).
 *
 * No board, no stumps, no marks: only trees and the river's two banks. The
 * count and the seed are the figure's two inputs (standOf gives the session's
 * step count and a hash of its id), so every session grows its own stand and
 * grows it the same way each time. Live, the stand is grown to its full count
 * and `grow(n)` plants the trees a session's new steps add, each breaking
 * ground as it arrives (the console's head is live; the kit's story shows the
 * lap).
 *
 * Drawn over the vendored Hairline kernel (figure/hairline), in its classes
 * only, so the colours are the container's (Stand.module.css sets the
 * kernel's properties from the kit's roles). The pattern: scrub (a spring on
 * the time, since the pointer's x moves every frame), an ambient lap with no
 * hand, a rest that is the whole stand.
 */
import { HL } from './hairline/hl';
import type { Sample } from './hairline/hairline';

const {
  Cam, circ, clamp, facing, fit, hull, open, poly, prism, proj, ringAt, rings,
  spring, stepS, disposer, mk, pointer, put, register, solid,
} = HL;

/**
 * What the Stand grows: how many trees, and the seed that places them. Live,
 * the stand stands at its full count and never re-laps, and `grow(n)` plants
 * the trees a session's new steps add, each breaking ground as it arrives.
 */
export interface StandInput { count: number; seed: number; live?: boolean }
export interface StandContext { stage: HTMLElement; svg: SVGSVGElement; read: HTMLElement }
export interface StandHandle { set(v: number): void; grow(n: number): void; destroy(): void }

export type TreeKind = 'fir' | 'broadleaf' | 'spruce';
interface Tree { x: number; y: number; h: number; kind: TreeKind; wide: number; tiers: number; born: number; grow: number }

/** The patch and the spacing of its trees, in world units. */
export const W = 150, D = 100, GAP = 9;
const LAP = 12, HOLD = 5;
/** The river: an S across the patch, its centre line a sine of the width, RIVER_W wide, with a bank of BANK each side kept clear. */
export const RIVER_W = 16, BANK = 9, BEND = D / 4.5;
export const riverY = (x: number) => BEND * Math.sin((2 * Math.PI * x) / W);
const at = (ring: Sample[], cx: number, cy: number) => ring.map((q) => ({ ...q, u: q.u + cx, v: q.v + cy }));

/** A seeded random, so a stand is the same each time it is drawn. */
function random(seed: number) {
  let s = seed >>> 0 || 1;
  return () => { s = (s + 0x6D2B79F5) >>> 0; let t = Math.imul(s ^ (s >>> 15), 1 | s); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
}
/** The trees: positions thrown onto the patch no closer than GAP, each with its height, its width, its tiers of canopy and the moment it breaks ground. */
export function plant(count: number, seed: number): { trees: Tree[]; more: (n: number, born?: number) => void } {
  const rnd = random(seed), trees: Tree[] = [];
  /** Plants n more trees, drawing on from the same random, so a stand grown in parts is the stand grown at once. */
  const more = (n: number, born?: number) => {
    for (let tries = 0, want = trees.length + n; trees.length < want && tries < n * 60; tries++) {
      const x = (rnd() - 0.5) * W, y = (rnd() - 0.5) * D;
      // never in the water or on the bank's margin; thickest within reach of the bank, thinner further off
      const off = Math.abs(y - riverY(x)) - RIVER_W / 2;
      if (off < BANK) continue;
      if (off > 26 && rnd() > 0.3) continue;
      if (trees.some((t) => Math.hypot(t.x - x, t.y - y) < GAP)) continue;
      // the bank's trees stay low so the water shows between them; the tall ones stand back from it
      const h = (14 + rnd() * rnd() * 34) * (0.55 + 0.45 * Math.min(off / 28, 1)), k = rnd(), kind: TreeKind = k < 0.22 ? 'broadleaf' : k < 0.38 ? 'spruce' : 'fir', wide = 0.72 + rnd() * 0.66;
      // every draw is made whether or not a birth is given, so a stand grown in parts lands where one grown at once does
      const b = rnd() * 0.85, grow = 0.12 + rnd() * 0.25;
      const t: Tree = { x, y, h, kind, wide, tiers: 1, born: born ?? b, grow };
      t.tiers = t.kind === 'spruce' ? (t.h > 30 ? 3 : 2) : t.h > 42 ? 3 : t.h > 28 ? 2 : 1;
      trees.push(t);
    }
  };
  more(count);
  if (trees.length === 0) return { trees, more };
  // the tallest stands clear of the rest, and carries the third section of canopy
  const top = trees.reduce((a, b) => (b.h > a.h ? b : a));
  top.h = Math.max(top.h, 40); top.kind = 'fir'; top.tiers = 3;
  return { trees, more };
}
/** How tall tree t stands at share s of the growing: nothing before it is born, a quick sprout, then an eased rise to its height. */
function heightAt(t: Tree, s: number) {
  if (s < t.born) return 0;
  const u = clamp((s - t.born) / t.grow, 0, 1);
  return t.h * (1 - (1 - u) * (1 - u));
}

/** The Stand of `count` trees placed by `seed`: a figure's mount, `(ctx, value) → { set, destroy }`. */
export function standFigure({ count, seed, live: LIVE = false }: StandInput) {
  return function mount({ stage, svg, read }: StandContext, value: number): StandHandle {
    const bag = disposer();
    let speed = value, lap = 0, hand: number | null = null, shown = '';
    const time = spring(0);
    const { trees, more } = plant(count, seed);
    const tallest = Math.max(0, ...trees.map((t) => t.h));

    const C = Cam(45, 0.5, 2.0);
    fit(C, [[-W / 2, -D / 2, 0], [W / 2, D / 2, 0], [W / 2, -D / 2, 0], [-W / 2, D / 2, 0], [0, 0, tallest]], 200, 166);
    const P = proj(C), front = facing(C);

    const g = mk('g', {}, svg);
    // the river first, under everything: its two banks as quiet lines, the water left as bare paper
    for (const side of [-1, 1]) {
      const pts = [];
      for (let i = 0; i <= 40; i++) { const x = -W / 2 + (W * i) / 40; pts.push(P(x, riverY(x) + (side * RIVER_W) / 2, 0)); }
      mk('path', { d: open(pts), class: 'nf lo' }, g);
    }
    // each tree, back to front: a trunk and its tiers of crown; a tree planted later is slotted into the paint order by its depth
    type El = { t: Tree; grp: SVGGElement; trunk: ReturnType<typeof solid>; crown: SVGPathElement[]; crease: SVGPathElement; last: number };
    const els: El[] = [];
    const place = (t: Tree) => {
      const grp = mk('g', { display: 'none' }, g);
      const e: El = { t, grp, trunk: solid(grp), crown: [0, 1, 2].map(() => mk('path', { class: 'sil' }, grp)), crease: mk('path', { class: 'nf lo' }, grp), last: NaN };
      const after = els.find((o) => o.t.x + o.t.y > t.x + t.y);
      if (after) { g.insertBefore(grp, after.grp); els.splice(els.indexOf(after), 0, e); } else els.push(e);
    };
    trees.slice().sort((p, q) => p.x + p.y - q.x - q.y).forEach(place);
    const cone = (cx: number, cy: number, r0: number, z0: number, r1: number, z1: number) =>
      poly(hull(ringAt(P, at(circ(r0, 10), cx, cy), z0).concat(ringAt(P, at(circ(r1, 6), cx, cy), z1))));

    function draw(e: El, s: number) {
      const { t } = e, h = heightAt(t, s);
      if (h === e.last) return;
      e.last = h;
      if (h <= 0.05) { e.grp.setAttribute('display', 'none'); return; }
      e.grp.removeAttribute('display');
      const broad = t.kind === 'broadleaf', r = (2.4 + h * 0.19) * t.wide * (t.kind === 'spruce' ? 0.6 : broad ? 0.9 : 1), tr = 0.9 + h * 0.012, n = t.tiers;
      put(e.trunk, prism(P, front, ...rings(t.x - tr, t.y - tr, t.x + tr, t.y + tr, tr, 0.4), 0, broad ? h * 0.45 : h * 0.3));
      if (broad) {
        // a round crown: the hull of four rings up the trunk, widest below the middle, and the widest as its one crease
        const ring = (rr: number, z: number) => ringAt(P, at(circ(rr, 10), t.x, t.y), z);
        e.crown[0]!.setAttribute('d', poly(hull([...ring(r * 0.45, h * 0.4), ...ring(r, h * 0.62), ...ring(r * 0.8, h * 0.84), ...ring(r * 0.3, h)])));
        e.crown[1]!.setAttribute('d', ''); e.crown[2]!.setAttribute('d', '');
        e.crease.setAttribute('d', poly(ring(r * 0.92, h * 0.64)));
        return;
      }
      e.crease.setAttribute('d', '');
      // the canopy in n sections, each a cone whose foot sits inside the one below, the top one coming to the point
      e.crown.forEach((el, i) => {
        if (i >= n) { el.setAttribute('d', ''); return; }
        const z0 = h * (0.26 + (0.5 * i) / n), z1 = i === n - 1 ? h : h * (0.26 + (0.5 * (i + 1)) / n + 0.14);
        const r0 = r * (1 - (0.3 * i) / Math.max(1, n - 1) * (n > 1 ? 1 : 0)), r1 = i === n - 1 ? 0.4 : r * (1 - (0.3 * (i + 1)) / (n - 1)) * 0.78;
        el.setAttribute('d', cone(t.x, t.y, r0, z0, r1, z1));
      });
    }

    // the patch's extent on screen, for the scrub: bare earth at its left edge, the full stand at its right
    const xs = [P(-W / 2, -D / 2, 0), P(W / 2, -D / 2, 0), P(-W / 2, D / 2, 0), P(W / 2, D / 2, 0)].map((p) => p[0]);
    const x0 = Math.min(...xs) + 10, x1 = Math.max(...xs) - 10;

    function caption(s: number) {
      const n = trees.filter((t) => s >= t.born).length;
      const text = hand === null ? 'rest' : `${n} ${n === 1 ? 'tree' : 'trees'}`;
      if (text !== shown) { shown = text; read.textContent = text; }
    }
    // live: the stand stands at its full count and its clock keeps running past 1, so a tree planted later still grows
    let now = 1;
    if (LIVE) { lap = LAP; time.x = 1; }
    const B = register(stage, (dt) => {
      if (hand === null && LIVE) { now += dt * speed / LAP; time.t = now; }
      else if (hand === null) {
        lap = (lap + dt * speed) % (LAP + HOLD);
        time.t = clamp(lap / LAP, 0, 1);
        if (lap < dt * speed * 1.5) time.x = 0; // the lap begins again from bare earth, not shrinking back
      } else time.t = hand;
      stepS(time, dt);
      const s = LIVE && hand === null ? time.x : clamp(time.x, 0, 1);
      els.forEach((e) => draw(e, s));
      caption(s);
      return true; // ambient: the stand keeps growing while the page shows it
    });
    bag.add(B.unregister);

    bag.add(pointer(stage, {
      move: ([x]) => { hand = clamp((x - x0) / (x1 - x0), 0, 1); B.wake(); },
      leave: () => { hand = null; lap = clamp(time.x, 0, 1) * LAP; B.wake(); },
    }));
    bag.add(() => svg.replaceChildren());

    /** Grows the stand to n trees: the new ones break ground now, at the current moment of the growing. */
    function grow(n: number) {
      const before = trees.length;
      if (n <= before) return;
      more(n - before, LIVE ? now : clamp(time.x, 0, 1) - 0.001);
      trees.slice(before).forEach(place);
      B.wake();
    }
    return { set: (v) => { speed = v; }, grow, destroy: bag.dispose };
  };
}
