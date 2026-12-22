import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { cn } from '../cn';
import { Label } from '../Text';
import { formatNum } from './format';
import { MAX_SHARE, MIN_GAP, MIN_SPACING, binCosts, spans } from './Ring';
import s from './Core.module.css';

/** The strip's height and its parts per size, in viewBox units (one a CSS pixel): the bands on top, the marks' lane beneath. */
const STRIP = {
  sm: { height: 24, band: 16, mark: 5 },
  md: { height: 32, band: 22, mark: 6 },
} as const;

/** The width drawn before the strip is measured (and in a test, where nothing is laid out). */
const UNMEASURED = 480;

/** Every tenth step's latewood is a heavier line, as a section's every ninth ring is. */
const LATEWOOD_EVERY = 10;

export interface CoreBand {
  /** The band's left and right edges, in units. */
  x0: number;
  x1: number;
  /** The steps it holds, 1-based and inclusive (one step unless binned). */
  from: number;
  to: number;
}

export interface CoreGeometry {
  bands: CoreBand[];
  /** Per band, whether the line after it is latewood (it holds a tenth step, and holds fewer than ten). */
  latewood: boolean[];
}

/**
 * The bands of a core of `count` steps across `width` units, oldest at the
 * left. Given costs (micro-dollars per step; their length is the count) each
 * band is as wide as its step's cost, with Ring's rule: no narrower than
 * MIN_GAP, no wider than MAX_SHARE of the strip (spans); without, even.
 * Past what the width resolves (bands under MIN_SPACING) the steps are binned
 * into floor(width / MIN_SPACING) consecutive groups, each as wide as its
 * group's sum, as Ring bins.
 */
export function coreGeometry(count: number, width: number, costs?: readonly number[]): CoreGeometry {
  const n = Math.max(0, Math.floor(costs ? costs.length : count));
  if (n === 0 || width <= 0) return { bands: [], latewood: [] };
  const k = Math.max(1, Math.min(n, Math.floor(width / MIN_SPACING)));
  const from = (j: number) => Math.floor((j * n) / k);
  const to = (j: number) => Math.floor(((j + 1) * n) / k);
  const weights = Array.from({ length: k }, (_, j) => (costs ? binCosts(costs.slice(from(j), to(j)), 1)[0]! : to(j) - from(j)));
  const widths = spans(weights, width, MIN_GAP, width * MAX_SHARE);
  let x = 0;
  const bands = widths.map((w, j) => {
    const x0 = x;
    x = j === k - 1 ? width : x + w;
    return { x0: +x0.toFixed(3), x1: +x.toFixed(3), from: from(j) + 1, to: to(j) };
  });
  const latewood = bands.map((b) => b.to - b.from + 1 < LATEWOOD_EVERY && Math.floor(b.to / LATEWOOD_EVERY) > Math.floor((b.from - 1) / LATEWOOD_EVERY));
  return { bands, latewood };
}

/** The x of a step's band's centre (1-based), or null past either end. */
export function stepX(g: CoreGeometry, at: number): number | null {
  const b = g.bands.find((band) => at >= band.from && at <= band.to);
  return b ? +((b.x0 + b.x1) / 2).toFixed(3) : null;
}

/**
 * The stroke of the line after band i: a hairline (0.6), latewood heavier
 * (1.1), and never more than EDGE_IN_GAP of the narrower band beside it, so a
 * packed run of cheap steps stays a run of lines and does not fill to grey.
 */
export function edgeStroke(g: CoreGeometry, i: number): number {
  const a = g.bands[i];
  const b = g.bands[i + 1];
  if (!a || !b) return 0;
  const narrow = Math.min(a.x1 - a.x0, b.x1 - b.x0);
  return +Math.min(g.latewood[i] ? 1.1 : 0.6, narrow * EDGE_IN_GAP).toFixed(3);
}

/** The most of a band an edge's stroke may take. */
const EDGE_IN_GAP = 0.35;

/** A band edge at x from top to bottom: a straight line. A core is read as a strip of
    straight bands; bending them to look like wood was tried and read as noise (the ring keeps the grain). */
function edgePath(x: number, top: number, bottom: number): string {
  return `M${x} ${top}V${bottom}`;
}

/** A mark's shape under its step's band: a triangle (warn), a diamond (bad), a tick (accent). */
function markPath(tone: CoreMark['tone'], x: number, y: number, m: number): string {
  const h = m / 2;
  if (tone === 'warn') return `M${x} ${y}L${x + h} ${y + m}L${x - h} ${y + m}Z`;
  if (tone === 'bad') return `M${x} ${y}L${x + h} ${y + h}L${x} ${y + m}L${x - h} ${y + h}Z`;
  return `M${x} ${y}V${y + m}`;
}

export interface CoreMark {
  /** The step it marks, 1-based. */
  at: number;
  /** warn: a held call (a triangle); bad: a failure (a diamond); accent: the current step (a tick). */
  tone: 'warn' | 'bad' | 'accent';
}

export interface CoreProps {
  /** sm: --control-sm high; md: --control-md. The strip is always its container's width. */
  size?: 'sm' | 'md';
  /** The step count; with costs, their length is the count. */
  steps?: number;
  /** Micro-dollars per step, oldest first: each band as wide as its step's cost. */
  costs?: readonly number[];
  /** Steps to mark under their band, in the state's colour. */
  marks?: readonly CoreMark[];
  /** The caption after the strip, as a label ("36 steps · $0.0023"). */
  children?: ReactNode;
}

/**
 * A value: a session's ledger as an increment borer's core, a strip with one
 * band a step, oldest at the left, each band as wide as its step's cost.
 * Hairlines in the ink, every tenth a heavier latewood line, an outline in the
 * strong rule; no fill but the marks, in their state's colour. Its step count
 * is in its accessible name.
 */
export function Core({ size = 'sm', steps, costs, marks = [], children }: CoreProps) {
  const ref = useRef<HTMLSpanElement>(null);
  const [measured, setMeasured] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setMeasured(Math.round(el.clientWidth));
    read();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const width = measured > 0 ? measured : UNMEASURED;
  const { height, band, mark } = STRIP[size];
  const count = costs ? costs.length : steps ?? 0;
  const g = coreGeometry(count, width, costs);
  const name = `${formatNum(count)} ${count === 1 ? 'step' : 'steps'}`;
  const top = 0.5;
  const bottom = band - 0.5;
  return (
    <span className={cn(s.core, s[size])}>
      <span ref={ref} className={s.frame}>
        <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={name} className={s.strip}>
          <title>{name}</title>
          <rect x={0.5} y={top} width={Math.max(0, width - 1)} height={bottom - top} rx={1.5} strokeWidth={1} className={s.outline} />
          {g.bands.slice(0, -1).map((b, i) => (
            <path key={i} d={edgePath(b.x1, top, bottom)} strokeWidth={edgeStroke(g, i)} className={s.edge} />
          ))}
          {marks.map((m, i) => {
            const x = stepX(g, m.at);
            return x === null ? null : <path key={i} d={markPath(m.tone, x, band + 2, mark)} strokeWidth={1.5} className={s[m.tone]} data-at={m.at} />;
          })}
        </svg>
      </span>
      {children !== undefined && <Label as="div">{children}</Label>}
    </span>
  );
}
