/**
 * CoreSample: a session's ledger as an increment borer's core, mounted the way a
 * dendrochronologist mounts one. The core lies in the groove of a wooden mount,
 * oldest step at the left, the newest at the right where its cut face shows.
 * Each band round it is one step, as wide as that step cost; every tenth step
 * gets a pencil dot on the mount beside it, every fiftieth two, every hundredth
 * three, as a mounted core is marked. A held call is a small flag standing on
 * its band; a crash snapped the core there, a break with two rough faces. New
 * steps arrive at the cut face and the core slides left in its groove, the
 * oldest passing out where the sample was cut. The pointer is a loupe: it
 * magnifies the bands under it, the step under the lens bright, its flag or
 * break drawn on the unrolled strip.
 *
 * The input is the session's ledger, oldest first: each step's cost in
 * micro-dollars (the page's units), whether it held and whether it crashed. A
 * band is clamp(cost × WIDTH_PER_MICRO, MIN_W, MAX_W) world units wide. `set`
 * with the same steps and more after them appends the new ones and retargets the
 * slide spring, so they come in at the cut face and never jump; any other array
 * (shorter, or differing in a step it had) lays the bands out again where they
 * stand. Live (the default) the core slides on its spring; not live nothing
 * moves (a new ledger is drawn where it stands at once). The loop is not
 * ambient: it runs while the core slides and on a wake from the hand.
 *
 * The seed (a hash of the session's id, hash32 in standOf.ts) shapes the rough
 * faces of the breaks: a seeded generator keyed by the crashed step, so a face
 * keeps its shape as the core slides and both faces of one break are the same
 * fracture. (The approved drawing's noise, a sine of the face's x, was
 * deterministic but moved with the core, so a face shimmered as it slid.)
 *
 * Under prefers-reduced-motion (the kernel's reducedMotion()) the core is drawn
 * still: a new step lands at once, nothing slides in.
 *
 * Ported from the approved Hairline figure (core.js) over the vendored kernel,
 * in its classes only, so the colours are the container's (CoreSample.tsx
 * themes it through the same roles as the Stand). The pattern: a lens over the
 * object (the hit on the rest pose, the pointer's y on the core's axis plane).
 */
import { HL } from './hairline/hl';
import type { Pt, World } from './hairline/hairline';

const {
  Cam, clamp, fit, hull, open, poly, prism, proj, rings, seg, unproj,
  spring, stepS, disposer, mk, place, pointer, put, reflect, register, solid, facing, reducedMotion,
} = HL;

/** One step of the ledger: its cost in micro-dollars, whether it held a call, whether it crashed. */
export interface CoreStep { cost: number; held?: boolean; crashed?: boolean }
export interface CoreSampleInput {
  /** The session's steps, oldest first. */
  steps: ReadonlyArray<CoreStep>;
  /** Whether the ledger still grows: new steps slide in. Default true. */
  live?: boolean;
  /** Shapes the rough faces of the breaks (hash32 of the session's id). */
  seed?: number;
}
export interface CoreSampleContext {
  stage: HTMLElement;
  svg: SVGSVGElement;
  read: HTMLElement;
  /** Told the step under the loupe (its index into steps) on each change; null when the hand is off the core. */
  pick?: (index: number | null) => void;
}
/** A step in view: its index into steps, its band's span along the core (world x), and whether the window cuts it at the left (where the sample was cut) or the right (the cut face). */
export interface ShownStep { index: number; x0: number; x1: number; cutL: boolean; cutR: boolean }
export interface CoreSampleHandle {
  set(v: { steps: ReadonlyArray<CoreStep> }): void;
  /** Where the newest step's right edge sits, measured from the first step's left: now, and where it is sliding to. */
  slide(): { at: number; to: number };
  /** The steps whose bands are in the window, oldest first. */
  shown(): ShownStep[];
  destroy(): void;
}

export const L = 150, R = 9; // the core's visible length and radius
const MOUNT: World = [84, 17, 4]; // the mount's half-size and height
/** A band's width bounds, in world units. */
export const MIN_W = 3.2, MAX_W = 14;
/**
 * A band's width per micro-dollar of cost: a typical step of a few hundred micro-dollars lands mid-range (344 µ$ is
 * the middle, 8.6), a step under 128 µ$ is the thinnest band, one over 560 µ$ the widest.
 */
export const WIDTH_PER_MICRO = 1 / 40;
/** A step's band width. */
export const widthOf = (cost: number) => clamp((Number.isFinite(cost) ? cost : 0) * WIDTH_PER_MICRO, MIN_W, MAX_W);
const VIEW_DIR: World = [0.612, 0.612, 0.5]; // the direction to the camera at Cam(45, 0.5)
const FACE = Math.atan2(VIEW_DIR[2], VIEW_DIR[1]); // the angle round the core whose normal looks straight at the camera
const LENS = 34, MAG = 1.25, STRIP = 0.5; // the loupe's radius on screen, how much it magnifies, the unrolled strip's half-height as a share of it
export const SNAP = 2.4; // the gap a break opens in the core
const XS = 1.5; // screen units per world unit along the core at this camera
const RING_N = 28; // points round a ring
/** The window on the core, along x: the sample was cut at X0, the cut face is at X1. */
const X0 = -L / 2 + 6, X1 = L / 2 - 4;

/** The figure's camera, fitted round the mount and the core's height in the kernel's whole box. */
export function coreCamera() {
  const C = Cam(45, 0.5, 1.9);
  fit(C, [[-MOUNT[0], -MOUNT[1], -MOUNT[2]], [MOUNT[0], MOUNT[1], -MOUNT[2]], [MOUNT[0], -MOUNT[1], -MOUNT[2]], [-MOUNT[0], MOUNT[1], -MOUNT[2]], [0, 0, 2 * R + 12]], 200, 166);
  return C;
}

/** A seeded random (Stand's), so a break's faces are drawn the same way each time. */
function random(seed: number) {
  let s = seed >>> 0 || 1;
  return () => { s = (s + 0x6D2B79F5) >>> 0; let t = Math.imul(s ^ (s >>> 15), 1 | s); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
}

const same = (a: CoreStep, b: CoreStep) => a.cost === b.cost && !!a.held === !!b.held && !!a.crashed === !!b.crashed;

interface Band { i: number; s: CoreStep; w: number }
interface Placed { b: Band; x0: number; x1: number; cutL: boolean; cutR: boolean }

/**
 * The CoreSample of a ledger: a figure's mount, `(ctx) → { set, slide, shown, destroy }`. `view` is the viewBox the
 * svg shows ([x, y, width, height], the kernel's 400 × 320 box by default): the kernel maps the pointer across its
 * whole box, so a figure shown cut to a band maps the point back into the band before the hit test.
 */
export function coreSampleFigure({ steps: initial, live = true, seed = 1 }: CoreSampleInput, view: readonly [number, number, number, number] = [0, 0, 400, 320]) {
  return function mount({ stage, svg, read, pick }: CoreSampleContext): CoreSampleHandle {
    const bag = disposer();
    let hand: { x: number; at: Pt } | null = null, shown = '', picked: number | null = null;

    const C = coreCamera();
    const P = proj(C), front = facing(C);
    const Pw = (p: World) => P(p[0], p[1], p[2]);

    const g = mk('g', {}, svg);
    // the mount: a bar with a groove the core lies in, its two edges drawn along the top
    const [mr, mi] = rings(-MOUNT[0], -MOUNT[1], MOUNT[0], MOUNT[1], 3, 1.4);
    reflect(svg, g, P, front, mr, -MOUNT[2], 10);
    put(solid(g), prism(P, front, mr, mi, -MOUNT[2], 0));
    const GX = MOUNT[0] - 5;
    mk('path', { d: seg(P(-GX, -R - 1, 0), P(GX, -R - 1, 0)) + seg(P(-GX, R + 1, 0), P(GX, R + 1, 0)), class: 'nf lo', 'data-part': 'groove' }, g);
    // the core: drawn in pieces where it snapped, each a body, its bands, its end faces
    const core = mk('g', {}, g);
    const flagsG = mk('g', {}, g);
    // the decade dots pencilled on the mount beside the core, on the near side of the groove, moving with it
    const dots = Array.from({ length: 12 }, () => mk('circle', { r: 1.1, class: 'dot m', display: 'none', 'data-part': 'dot' }, g));
    // the loupe: a lens over the hand that shows the core unrolled, the strip a reader draws from a core, magnified
    const lensG = mk('g', { display: 'none', 'data-part': 'loupe' }, g);
    const lensGlass = mk('ellipse', { rx: LENS, ry: LENS, class: 'sil' }, lensG);
    const lensEdges = mk('path', { class: 'nf' }, lensG), lensTenths = mk('path', { class: 'nf' }, lensG);
    const lensUnder = mk('path', { class: 'nf hi', 'data-part': 'loupe-under' }, lensG), lensMarks = mk('path', { class: 'sil hi' }, lensG);
    const lensRim = mk('path', { class: 'nf hi' }, lensG);

    // the steps: each a band of its cost's width, oldest first; the ledger grows at the right
    let bands: Band[] = [];
    const bandsOf = (from: ReadonlyArray<CoreStep>, start = 0): Band[] => from.slice(start).map((s, k) => ({ i: start + k, s: { ...s }, w: widthOf(s.cost) }));
    bands = bandsOf(initial);
    const total = () => bands.reduce((a, b) => a + b.w + (b.s.crashed ? SNAP : 0), 0);
    const right = spring(total(), { k: 40, c: 12, m: 1 }); // where the newest step's right edge sits, from the first step

    /** A break's fracture: per point of its ring, how far the face is bitten in and how far it stands proud, from the seed and the crashed step. */
    const fractures = new Map<number, { bite: number[]; jut: number[] }>();
    function fracture(crash: number) {
      let f = fractures.get(crash);
      if (!f) {
        const rnd = random((seed ^ Math.imul(crash + 1, 0x9E3779B1)) >>> 0);
        const bite = Array.from({ length: RING_N }, () => 0.08 + 0.1 * rnd());
        const jut = Array.from({ length: RING_N }, () => 0.9 * (rnd() * 2 - 1));
        f = { bite, jut };
        fractures.set(crash, f);
      }
      return f;
    }
    /** A circle round the core's axis in the plane x, as world points; a broken face when given the crashed step it broke after. */
    const ring = (x: number, crash: number | null = null): World[] => Array.from({ length: RING_N + 1 }, (_, i) => {
      const a = (i / RING_N) * 2 * Math.PI, f = crash === null ? null : fracture(crash), k = i % RING_N;
      const r = R * (1 - (f ? f.bite[k]! : 0));
      return [x + (f ? f.jut[k]! : 0), r * Math.cos(a), R + r * Math.sin(a)];
    });
    /** The half of a band that faces the camera, one arc from silhouette to silhouette. */
    const half = (x: number) => open(Array.from({ length: 21 }, (_, i) => { const a = FACE - Math.PI / 2 + (i / 20) * Math.PI; return P(x, R * Math.cos(a), R + R * Math.sin(a)); }));

    /** The bands in view, grouped into the pieces between breaks: each band with its x span on the core, clipped to the window. */
    function placed(): Placed[][] {
      const pieces: Placed[][] = [[]];
      let x = X1 - right.x;
      for (const b of bands) {
        const x0 = x, x1 = x + b.w;
        x = x1 + (b.s.crashed ? SNAP : 0);
        if (x1 >= X0 && x0 <= X1) pieces[pieces.length - 1]!.push({ b, x0: Math.max(x0, X0), x1: Math.min(x1, X1), cutL: x0 < X0, cutR: x1 > X1 });
        if (b.s.crashed && pieces[pieces.length - 1]!.length) pieces.push([]);
      }
      return pieces.filter((p) => p.length);
    }

    /** The core's drawing as [class, path, part] triples. */
    function corePaths(pieces: Placed[][]): [string, string, string][] {
      const out: [string, string, string][] = [];
      pieces.forEach((piece, k) => {
        const first = piece[0]!, last = piece[piece.length - 1]!;
        const xl = first.x0, xr = last.x1;
        const brokenL = k > 0 && !first.cutL, brokenR = !!last.b.s.crashed && !last.cutR;
        const rl = ring(xl, brokenL ? first.b.i - 1 : null), rr = ring(xr, brokenR ? last.b.i : null);
        out.push(['sil', poly(hull(rl.concat(rr).map(Pw))), 'body']);
        let d = '', dl = '';
        for (const q of piece) {
          if (q.x1 >= xr - 0.01) continue; // the piece's right edge is its face
          if ((q.b.i + 1) % 10 === 0) dl += half(q.x1); else d += half(q.x1);
        }
        out.push(['nf lo', d, 'bands'], ['nf', dl, 'tenths']);
        out.push(['nf', poly(rr.map(Pw)), brokenR ? 'break' : 'face']); // the right face: the cut, or a rough break
        if (brokenL) out.push(['nf lo', open(rl.filter(([, y, z]) => VIEW_DIR[1] * (y / R) + VIEW_DIR[2] * ((z - R) / R) > -0.2).map(Pw)), 'broken']);
      });
      return out;
    }

    const corePool: SVGPathElement[] = [], flagPool: SVGPathElement[] = [];
    function drawPaths(parent: Element, pool: SVGPathElement[], paths: [string, string, string][]) {
      while (pool.length < paths.length) pool.push(mk('path', {}, parent));
      pool.forEach((el, i) => {
        const p = paths[i];
        if (p) { el.setAttribute('class', p[0]); el.setAttribute('d', p[1]); el.setAttribute('data-part', p[2]); }
        else { el.setAttribute('d', ''); el.removeAttribute('data-part'); }
      });
    }

    function report(i: number | null) {
      if (i === picked) return;
      picked = i;
      pick?.(i);
    }
    const underOf = (inView: Placed[]) => (hand ? inView.find((q) => hand!.x >= q.x0 && hand!.x <= q.x1) ?? null : null);

    function draw() {
      const pieces = placed();
      drawPaths(core, corePool, corePaths(pieces));
      const inView = pieces.flat();
      // the flags on held steps, and the decade dots on the mount beside every tenth step's right edge
      const flags: [string, string, string][] = [];
      let di = 0;
      for (const q of inView) {
        const xm = (q.x0 + q.x1) / 2, n = q.b.i + 1;
        if (q.b.s.held) flags.push(['sil hi', seg(P(xm, 0, 2 * R), P(xm, 0, 2 * R + 7)) + poly([P(xm, 0, 2 * R + 7), P(xm + 4.5, 0, 2 * R + 5.6), P(xm, 0, 2 * R + 4.2)]), 'flag']);
        if (n % 10 === 0 && !q.cutR) {
          const many = n % 100 === 0 ? 3 : n % 50 === 0 ? 2 : 1;
          for (let k = 0; k < many && di < dots.length; k++, di++) { dots[di]!.removeAttribute('display'); place(dots[di]!, P(q.x1, R + 4 + k * 2.6, 0.2)); }
        }
      }
      for (; di < dots.length; di++) dots[di]!.setAttribute('display', 'none');
      drawPaths(flagsG, flagPool, flags);
      // the loupe over the hand: the bands under it unrolled into a strip and magnified, each edge a chord of the lens,
      // the step under the centre bright, its flag or break drawn on the strip
      const under = underOf(inView);
      if (hand) {
        const [cx, cy] = hand.at, hx0 = hand.x;
        lensG.removeAttribute('display');
        place(lensGlass, [cx, cy]);
        const H = LENS * STRIP, W = Math.sqrt(LENS * LENS - H * H);
        const sx = (x: number) => cx + (x - hx0) * XS * MAG, inGlass = (X: number) => Math.abs(X - cx) < W;
        let de = seg([cx - W, cy - H], [cx + W, cy - H]) + seg([cx - W, cy + H], [cx + W, cy + H]), dt10 = '', du = '', dm = '';
        for (const q of inView) {
          for (const [x, edge] of [[q.x0, 'l'], [q.x1, 'r']] as const) {
            const X = sx(x);
            if (!inGlass(X)) continue;
            const line = seg([X, cy - H], [X, cy + H]);
            if (q === under) du += line;
            else if (edge === 'r') { if ((q.b.i + 1) % 10 === 0) dt10 += line; else de += line; }
          }
          const X = sx((q.x0 + q.x1) / 2);
          if (!inGlass(X)) continue;
          if (q.b.s.held) dm += seg([X, cy - H], [X, cy - H - 9]) + poly([[X, cy - H - 9], [X + 5.5, cy - H - 7.2], [X, cy - H - 5.4]]);
          if (q.b.s.crashed) { const Xb = sx(q.x1 + SNAP / 2); if (inGlass(Xb)) de += open([[Xb - 2, cy - H], [Xb + 1.5, cy - H * 0.3], [Xb - 1.5, cy + H * 0.3], [Xb + 2, cy + H]]); }
        }
        lensEdges.setAttribute('d', de); lensTenths.setAttribute('d', dt10); lensUnder.setAttribute('d', du); lensMarks.setAttribute('d', dm);
        const ha = Math.PI * 0.3, rx = cx + Math.cos(ha) * LENS, ry = cy + Math.sin(ha) * LENS;
        lensRim.setAttribute('d', `M${cx + LENS} ${cy}A${LENS} ${LENS} 0 1 1 ${cx - LENS} ${cy}A${LENS} ${LENS} 0 1 1 ${cx + LENS} ${cy}` + seg([rx, ry], [rx + Math.cos(ha) * 16, ry + Math.sin(ha) * 16]));
      } else lensG.setAttribute('display', 'none');
      caption(under ? under.b : null);
      report(under ? under.b.i : null);
    }

    /** The read-out (the page hides it): which step is under the lens, what it cost, what happened. */
    function caption(b: Band | null) {
      const t = !hand ? 'rest' : !b ? `${bands.length} steps` : `step ${b.i + 1} · $${(b.s.cost / 1e6).toFixed(4)}${b.s.held ? ' · held' : ''}${b.s.crashed ? ' · crashed' : ''}`;
      if (t !== shown) { shown = t; read.textContent = t; }
    }

    const B = register(stage, (dt) => {
      if (!live) { right.x = right.t; right.v = 0; }
      const moving = stepS(right, dt); // under reduced motion the spring lands at once and says it is still
      draw();
      return moving && !reducedMotion();
    });
    bag.add(B.unregister);

    const [vx, vy, vw, vh] = view;
    /** The hand over the core, from a point in the kernel's whole box mapped back into the cut, on the core's axis plane. */
    function aim([px, py]: Pt) {
      const sx = vx + (px / 400) * vw, sy = vy + (py / 320) * vh;
      const [x, y] = unproj(C, sx, sy, R);
      hand = Math.abs(y) < 26 ? { x, at: [sx, sy] } : null;
      report(underOf(placed().flat())?.b.i ?? null);
      B.wake();
    }
    bag.add(pointer(stage, {
      move: (pt) => aim(pt),
      leave: () => { hand = null; report(null); B.wake(); },
    }));
    bag.add(() => svg.replaceChildren());

    return {
      set: ({ steps }) => {
        const grows = steps.length > bands.length && bands.every((b, i) => same(b.s, steps[i]!));
        if (grows) {
          bands = bands.concat(bandsOf(steps, bands.length));
          right.t = total();
        } else if (steps.length !== bands.length || !bands.every((b, i) => same(b.s, steps[i]!))) {
          bands = bandsOf(steps);
          right.x = right.t = total();
          right.v = 0;
        } else return;
        if (!live) { right.x = right.t; right.v = 0; }
        B.wake();
      },
      slide: () => ({ at: right.x, to: right.t }),
      shown: () => placed().flat().map((q) => ({ index: q.b.i, x0: q.x0, x1: q.x1, cutL: q.cutL, cutR: q.cutR })),
      destroy: bag.dispose,
    };
  };
}
