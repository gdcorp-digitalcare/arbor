/**
 * The grain: what makes a ring irregular, the way wood is. A ring is a closed
 * curve whose radius is scaled by a few low harmonics (`wobble`), the same
 * phases for every ring of a section with a small drift ring to ring, so the
 * irregularity is coherent across rings (a lobe on one ring is a lobe on the
 * next). A seed (an actor's id) picks the phases and where the pith sits, so
 * every section has its own grain and keeps it across renders.
 *
 * Pure, with no imports: `web/scripts/make-rings.mjs` imports `wobble` from
 * here for the ground texture, so the two never drift.
 */

/** The harmonics' amplitudes, as a share of the radius: the first is the ring's lobe, the rest its ripple. They sum to 0.08. */
export const AMPLITUDES: readonly number[] = [0.035, 0.02, 0.012, 0.008, 0.005];

/** The phase each ring adds to every harmonic, in radians: enough that the grain turns slowly outward, never enough that rings cross. */
export const RING_DRIFT = 0.03;

/** How far the pith sits from the centre, as a share of the outer radius: real sections are eccentric, wider on one side. */
export const PITH_OFFSET = 0.12;

/** A string's 32-bit FNV-1a hash: the seed's number. */
export function hashSeed(seed: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

/** A seeded PRNG (mulberry32): the same seed gives the same draws, each in [0, 1). */
export function seededRandom(seed: string | number): () => number {
  let a = (typeof seed === 'string' ? hashSeed(seed) : seed) >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** What `wobble` reads: one phase and one amplitude per harmonic. */
export interface Harmonics {
  phases: readonly number[];
  amps: readonly number[];
}

/** A section's grain: its harmonics and where its pith sits, as a share of the outer radius in x and y (|pith| = PITH_OFFSET). */
export interface Grain extends Harmonics {
  pith: { x: number; y: number };
}

/** The grain a seed gives: a phase per harmonic and a direction for the pith, all drawn from the seed. */
export function grainOf(seed: string): Grain {
  const rnd = seededRandom(seed);
  const phases = AMPLITUDES.map(() => rnd() * Math.PI * 2);
  const dir = rnd() * Math.PI * 2;
  return { phases, amps: AMPLITUDES, pith: { x: Math.cos(dir) * PITH_OFFSET, y: Math.sin(dir) * PITH_OFFSET } };
}

/**
 * The factor a ring's radius is scaled by at angle `t` (radians) on ring
 * `ring` (0 innermost): 1 plus the harmonics. Always within 1 ± the sum of the
 * amplitudes.
 */
export function wobble(h: Harmonics, t: number, ring: number): number {
  let k = 1;
  for (let i = 0; i < h.amps.length; i++) k += h.amps[i]! * Math.sin((i + 1) * t + h.phases[i]! + ring * RING_DRIFT);
  return k;
}

/** The largest |wobble - 1| a set of harmonics can reach: the sum of the amplitudes. */
export const reach = (h: Harmonics): number => h.amps.reduce((a, b) => a + Math.abs(b), 0);

const n3 = (v: number) => +v.toFixed(2);

/**
 * A ring of radius `r` on a section centred at (c, c) whose outer radius is
 * `outer`, as a closed path of `points` segments. The ring is scaled down by
 * the grain's reach so the outer ring never leaves the drawing, and its centre
 * is pulled toward the pith by how far in it is (the outer ring stays
 * centred, the innermost sits nearest the pith), as a real section's are.
 */
export function ringPath(grain: Grain, c: number, r: number, ring: number, outer: number, points = 64): string {
  const fit = 1 / (1 + reach(grain));
  const inward = 1 - r / outer;
  const cx = c + grain.pith.x * outer * inward;
  const cy = c + grain.pith.y * outer * inward;
  let d = '';
  for (let s = 0; s < points; s++) {
    const t = (s / points) * Math.PI * 2;
    const k = r * wobble(grain, t, ring) * fit;
    d += `${s ? 'L' : 'M'}${n3(cx + Math.sin(t) * k)} ${n3(cy - Math.cos(t) * k)}`;
  }
  return `${d}Z`;
}
