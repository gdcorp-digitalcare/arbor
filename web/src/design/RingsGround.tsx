/*
 * An atom: a ground texture, a cut round of a log whose pith is its parent's
 * bottom-left corner, filling the whole parent, in currentColor at the
 * ground's opacity. The parent must be positioned and isolate (it sits at
 * z-index -1 behind the parent's content); translucent surfaces on top let it
 * through. Two sources:
 *
 *   drawn      concentric arcs at uneven spacing (the fixed pattern of GAPS,
 *              repeated outward, so it is a drawing, not a grid), stroked at
 *              --border-1. The arcs run until the radius passes the viewBox's
 *              diagonal and the svg is sliced from the bottom-left (xMinYMax
 *              slice), so whatever the parent's shape it is covered to its far
 *              corner; the rings scale with the parent's width.
 *   engraving  the owner's engraved round (shell/ringsArt.ts, traced), filled.
 *              Its centre sits at the parent's bottom-left and its radius,
 *              to the bark, a little past the parent's far corner, so the
 *              parent shows the round's upper-right quadrant with its bark at
 *              the far edge; measured with a ResizeObserver, so it holds at any
 *              size. At --ground-opacity-engraving (it is denser than the arcs).
 */
import { useEffect, useRef, useState, type CSSProperties } from 'react';
import { RINGS_ART_BOX, RINGS_ART_CENTRE, RINGS_ART_D, RINGS_ART_RADIUS, RINGS_ART_TRANSFORM } from './shell/ringsArt';
import s from './RingsGround.module.css';

/** The box the rings are drawn in: 100 wide, as tall as a tall rail (240 by 960). */
const W = 100;
const H = 400;

/** The gaps between rings, outward from the pith, in viewBox units; repeated with a small drift so the outer rings are not a copy of the inner. */
const GAPS = [4.5, 5.5, 6, 5, 7, 6.5, 5.5, 8, 7, 6, 7.5, 8.5, 7, 9];

/** Every ring's radius, until one passes the viewBox's diagonal. */
export function ringRadii(width = W, height = H): number[] {
  const reach = Math.hypot(width, height);
  const radii: number[] = [];
  let r = 0;
  for (let i = 0; r <= reach; i++) {
    const lap = Math.floor(i / GAPS.length);
    r += GAPS[i % GAPS.length]! * (1 + 0.04 * ((lap * 5) % 3));
    radii.push(r);
  }
  return radii;
}

const RADII = ringRadii();

/**
 * The round's radius in a box: 1.8 × the width (a rail of 240 shows a round of
 * about 430), or 0.55 × the height when the box is squat, so a whole quadrant
 * with its bark fits and the rings read as rings. A radius to the far corner
 * (tried first) magnified the heartwood until the bands were wider than a nav
 * row (owner, 2026-11-09: "zoom out; I want to see more of the ring").
 */
const radiusIn = (width: number, height: number) => Math.max(1.8 * width, 0.55 * height);
/** The centre sits a little below and left of the corner, so the knots are not pinned to it. */
const OFF = 0.15;

/** Where the engraving goes in a box of width × height: its drawn size and the offset that puts its centre near the bottom-left. */
export function engravingPlace(width: number, height: number): { size: number; left: number; top: number } {
  const radius = radiusIn(width, height);
  const scale = radius / RINGS_ART_RADIUS;
  return { size: RINGS_ART_BOX * scale, left: -RINGS_ART_CENTRE.x * scale - OFF * radius, top: height - RINGS_ART_CENTRE.y * scale + OFF * radius };
}

export interface RingsGroundProps {
  /** drawn: the concentric arcs (the default); engraving: the owner's engraved round. */
  source?: 'drawn' | 'engraving';
}

export function RingsGround({ source = 'drawn' }: RingsGroundProps) {
  if (source === 'engraving') return <Engraving />;
  return (
    <svg className={s.ground} viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="xMinYMax slice" aria-hidden="true" focusable="false">
      {RADII.map((r) => (
        <path key={r} d={`M 0 ${H - r} A ${r} ${r} 0 0 1 ${r} ${H}`} />
      ))}
    </svg>
  );
}

function Engraving() {
  const box = useRef<HTMLSpanElement>(null);
  const [at, setAt] = useState<{ size: number; left: number; top: number } | null>(null);
  useEffect(() => {
    const el = box.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const place = () => {
      const r = el.getBoundingClientRect();
      if (r.width > 0 && r.height > 0) setAt(engravingPlace(r.width, r.height));
    };
    const seen = new ResizeObserver(place);
    seen.observe(el);
    place();
    return () => seen.disconnect();
  }, []);
  return (
    <span ref={box} className={s.engraving} aria-hidden="true">
      {at && (
        <svg
          className={s.art}
          viewBox={`0 0 ${RINGS_ART_BOX} ${RINGS_ART_BOX}`}
          focusable="false"
          style={({ '--art-size': `${at.size}px`, '--art-left': `${at.left}px`, '--art-top': `${at.top}px` }) as CSSProperties}
        >
          <g transform={RINGS_ART_TRANSFORM}><path d={RINGS_ART_D} /></g>
        </svg>
      )}
    </span>
  );
}
