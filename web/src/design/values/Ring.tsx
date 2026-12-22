import type { ReactNode } from 'react';
import { cn } from '../cn';
import { formatNum, formatPercent } from './format';
import { grainOf, ringPath } from './grain';
import s from './Ring.module.css';

/** The most rings drawn; past it the stroke thickens instead, so a long ledger reads darker, not wider. */
export const MAX_RINGS = 24;

/** The drawing's side in viewBox units, per size: one unit is one CSS pixel at that size, so a hairline is a hairline at both. */
const SIDE = { sm: 16, md: 40, lg: 64 } as const;

export interface RingGeometry {
  /** Each ring's radius, innermost first. */
  radii: number[];
  /** The rings' stroke width. */
  stroke: number;
}

/**
 * The mean spacing a drawing resolves, in units (pixels): more rings than this
 * allows and they blur into a grey disc, so they are binned (ringCap). It is
 * the resolution, not the floor: one ring may sit closer (MIN_GAP).
 */
export const MIN_SPACING = 2;

/**
 * The floor: the closest one ring sits to the last, in units. A free step is
 * still a hairline apart, so a run of cheap steps packs tight, as a run of lean
 * years does in wood, and leaves the radius to the steps the money went to.
 */
export const MIN_GAP = 1;

/** The widest one ring may be, as a share of the radius: one huge step is a wide year, not the whole disc. */
export const MAX_SHARE = 1 / 3;

/** The most rings a drawing of the given side resolves: MAX_RINGS, or fewer where they would sit closer than MIN_SPACING (9 at md, 3 at sm). */
export const ringCap = (side: number): number => Math.max(1, Math.min(MAX_RINGS, Math.floor((side / 2 - 0.5) / MIN_SPACING)));

/**
 * Costs binned into at most `bins` consecutive groups, oldest first: each
 * group's weight is the sum of its steps' costs, so the drawn rings still say
 * where the money went. Group j holds steps [floor(j·n/bins), floor((j+1)·n/bins)),
 * so the groups differ in size by at most one step. Fewer costs than bins are
 * returned as they are. Negative or non-finite costs count as free.
 */
export function binCosts(costs: readonly number[], bins: number): number[] {
  const clean = costs.map((c) => (Number.isFinite(c) && c > 0 ? c : 0));
  const n = clean.length;
  const k = Math.max(1, Math.floor(bins));
  if (n <= k) return clean;
  return Array.from({ length: k }, (_, j) => {
    let sum = 0;
    for (let i = Math.floor((j * n) / k); i < Math.floor(((j + 1) * n) / k); i++) sum += clean[i]!;
    return sum;
  });
}

/**
 * Lengths that fill `total`, one per weight: each is clamp(λ·weight, floor,
 * ceiling), with the one rate λ that makes them sum to the total (found by
 * bisection; the sum only grows with λ). So a length is proportional to its
 * weight wherever no bound binds, a free step sits at the floor, a huge one at
 * the ceiling, and the rest is scaled to fill what the bounded ones leave. The
 * floor wins where both cannot hold (every length is at least the floor, and
 * the ceiling yields). The ceiling is raised to total/n where fewer lengths
 * could not fill the total under it, the floor lowered to total/n where more
 * could not fit over it. All-zero weights share evenly; where the positive
 * weights at the ceiling still leave room, the free ones share it.
 */
export function spans(weights: readonly number[], total: number, floor: number, ceiling: number): number[] {
  const n = weights.length;
  if (n === 0) return [];
  const w = weights.map((x) => (Number.isFinite(x) && x > 0 ? x : 0));
  const lo = Math.min(floor, total / n);
  const hi = Math.max(ceiling, total / n);
  const zeros = w.filter((x) => x === 0).length;
  if (zeros === n) return w.map(() => total / n);
  if (zeros * lo + (n - zeros) * hi <= total) {
    const rest = (total - (n - zeros) * hi) / Math.max(1, zeros);
    return w.map((x) => (x > 0 ? hi : rest));
  }
  const at = (rate: number) => w.map((x) => Math.min(hi, Math.max(lo, rate * x)));
  const filled = (rate: number) => at(rate).reduce((a, b) => a + b, 0);
  let low = 0;
  let high = hi / Math.min(...w.filter((x) => x > 0));
  for (let i = 0; i < 200 && high - low > high * 1e-15; i++) {
    const mid = (low + high) / 2;
    if (filled(mid) < total) low = mid;
    else high = mid;
  }
  return at(high);
}

/**
 * The rings for a section on a drawing of the given side: one ring a step, up
 * to the drawing's cap (ringCap), out to the edge. Given costs (micro-dollars
 * per step, oldest first), their length is the step count and each ring's
 * width is its step's cost: proportional, no closer than MIN_GAP to the last
 * and no wider than MAX_SHARE of the radius (spans). Past the cap the
 * costs are binned (binCosts), each drawn ring as wide as its bin's sum.
 * Without costs the rings are even. The stroke is a fraction of the mean
 * spacing (never more than one unit); past the cap that fraction grows with
 * the log of the count, so the stroke carries the rest.
 */
export function ringGeometry(steps: number, side: number, costs?: readonly number[]): RingGeometry {
  const count = costs ? costs.length : Math.max(0, Math.floor(steps));
  const cap = ringCap(side);
  const n = Math.min(cap, count);
  if (n === 0) return { radii: [], stroke: 0 };
  const outer = side / 2 - 0.5;
  const widths = spans(costs ? binCosts(costs, cap) : Array<number>(n).fill(1), outer, MIN_GAP, outer * MAX_SHARE);
  let r = 0;
  const radii = widths.map((w, i) => (i === n - 1 ? outer : +(r += w).toFixed(3)));
  const over = count > cap ? Math.min(1, Math.log(count / cap) / Math.log(32)) : 0;
  const share = 0.25 + 0.5 * over;
  // Never more than STROKE_IN_GAP of the tightest gap, so a packed run stays lines and does not fill into a band.
  const tightest = Math.min(...widths);
  return { radii, stroke: +Math.min(1, (outer / n) * share, tightest * STROKE_IN_GAP).toFixed(3) };
}

/** The most of a gap a ring's stroke may take: past it two packed rings read as one dark band. */
const STROKE_IN_GAP = 0.6;

/** The arc's stroke per size: the ring's hairline at sm, about twice it at md and lg. */
const ARC_STROKE = { sm: 1, md: 2, lg: 2 } as const;

/** The radius of the fraction's track and arc: the outer ring, inset so the widest arc stroke stays inside the drawing. */
export const trackRadius = (side: number): number => side / 2 - 1;

/**
 * The arc of a fraction (clamped to 0…1) along the outer ring of a drawing of
 * the given side, from twelve o'clock clockwise, as an open stroke path; null
 * at 0, the whole circle at 1. No fill: it is drawn as a stroke over the track.
 */
export function arcPath(fraction: number, side: number): string | null {
  const f = Math.max(0, Math.min(1, Number.isFinite(fraction) ? fraction : 0));
  if (f === 0) return null;
  const c = side / 2;
  const r = trackRadius(side);
  if (f >= 1) return `M ${c} ${c - r} A ${r} ${r} 0 1 1 ${c} ${c + r} A ${r} ${r} 0 1 1 ${c} ${c - r}`;
  const a = f * 2 * Math.PI;
  const x = +(c + r * Math.sin(a)).toFixed(3);
  const y = +(c - r * Math.cos(a)).toFixed(3);
  return `M ${c} ${c - r} A ${r} ${r} 0 ${f > 0.5 ? 1 : 0} 1 ${x} ${y}`;
}

/** What both forms take. */
interface RingCommon {
  /** The label after the mark (a figure, a count); inside the ring for the lg fraction. */
  children?: ReactNode;
}

/** An actor's or a session's steps: one ring a step, as a tree's cross-section. */
interface RingSteps extends RingCommon {
  /** sm: an inline mark (--icon-md); md: beside a figure (--control-lg). */
  size?: 'sm' | 'md';
  /** Micro-dollars per step, oldest first: each ring as wide as its step's cost (a wide ring is an expensive step). */
  costs?: readonly number[];
  /** What gives the section its grain (an actor's id): irregular rings, the same for the same seed. No seed, no wobble. */
  seed?: string;
  fraction?: never;
}

/** A share of a whole (spend over its cap): an accent stroke along a hairline track, from twelve o'clock; the inside empty. */
interface RingFraction extends RingCommon {
  /** sm and md: the label beside; lg (--space-16): the label inside, centred (a figure with its cap beneath). */
  size?: 'sm' | 'md' | 'lg';
  fraction: number;
  steps?: never;
  costs?: never;
  seed?: never;
}

/** The steps form takes a count, or costs whose length is the count. */
export type RingProps = (RingSteps & ({ steps: number } | { steps?: number; costs: readonly number[] })) | RingFraction;

/**
 * A value: a figure drawn as a tree's cross-section, the kit's own motif (an
 * actor advances by steps; its ledger is its rings). Hairlines in the ink and
 * no fill anywhere; a ring's width is its step's cost, and a seed gives the
 * section its grain. A fraction is an accent stroke on the outer ring; at lg
 * its figure sits inside. The figure is in its accessible name.
 */
export function Ring(props: RingProps) {
  const { size = 'sm', children } = props;
  const side = SIDE[size];
  const c = side / 2;
  const outer = side / 2 - 0.5;
  const isFraction = props.fraction !== undefined;
  const count = isFraction ? 0 : props.costs ? props.costs.length : props.steps ?? 0;
  const name = isFraction ? `${formatPercent(Math.max(0, props.fraction!))} of the cap` : `${formatNum(count)} steps`;
  const rings = isFraction ? null : ringGeometry(count, side, props.costs);
  const grain = !isFraction && props.seed ? grainOf(props.seed) : null;
  const arc = isFraction ? arcPath(props.fraction!, side) : null;
  return (
    <span className={cn(s.ring, s[size])}>
      <svg viewBox={`0 0 ${side} ${side}`} role="img" aria-label={name} className={s.mark}>
        <title>{name}</title>
        {isFraction && <circle cx={c} cy={c} r={trackRadius(side)} strokeWidth={1} className={s.outline} />}
        {!isFraction && rings!.radii.length === 0 && <circle cx={c} cy={c} r={outer} strokeWidth={1} className={s.outline} />}
        {arc && <path d={arc} strokeWidth={ARC_STROKE[size]} className={s.arc} />}
        {rings?.radii.map((r, i) =>
          grain
            ? <path key={i} d={ringPath(grain, c, r, i, outer)} strokeWidth={rings.stroke} className={s.growth} />
            : <circle key={i} cx={c} cy={c} r={r} strokeWidth={rings.stroke} className={s.growth} />,
        )}
      </svg>
      {children !== undefined && <span className={size === 'lg' ? s.inside : s.label}>{children}</span>}
    </span>
  );
}
