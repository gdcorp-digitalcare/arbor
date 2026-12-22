/*
 * The Stand on a page: a forest growing (standFigure.ts), drawn in the kit's
 * ink on the kit's paper, the whole figure a link (to the session's
 * Topology). It takes its size from its container (the head's slot gives a
 * height, a story's frame a width) at the drawing's own proportion; the
 * drawing is the kernel's 400 × 320 box cut, top and bottom only, to the band
 * the stand occupies (CROP), so no room goes to empty sky. The cut is
 * vertical only because the kernel maps the pointer across the whole box
 * width, and the Stand reads only the pointer's x.
 *
 * Live (a session being watched) the stand stands at its full count, and a
 * count that grows plants its new trees in the mounted figure (grow), never
 * remounting it; a new seed or mode, or a count that shrinks, remounts.
 *
 * No read-out: the engine writes its caption (the trees standing) to a read
 * element it needs, which is hidden and silent; the figure says nothing in
 * words. In an environment with no frame loop or visibility observer (a test's
 * jsdom) the box renders and nothing is drawn.
 */
import { useEffect, useRef, useState } from 'react';
import { HL } from './hairline/hl';
import { standFigure, type StandHandle, type StandInput } from './standFigure';
import s from './Stand.module.css';

/**
 * The band of the kernel's box the stand occupies, in viewBox units: [top, height]. The figure fits its patch and its
 * tallest tree around y 166 (standFigure's fit, at scale 2): the trees stand on bases from about 84 to 251, and a tall
 * one near the back rises to about 24 (only the tallest at the very back corner could go higher). Stand.module.css's
 * aspect-ratio is 400 / this height.
 */
export const CROP = [24, 232] as const;

export interface StandProps extends StandInput {
  /** Where the figure leads (the session's Topology). */
  href: string;
  /** The figure's accessible name. */
  label?: string;
}

const canDraw = () => typeof window !== 'undefined' && 'IntersectionObserver' in window && typeof window.matchMedia === 'function' && typeof requestAnimationFrame === 'function';

export function Stand({ count, seed, live = false, href, label = 'A stand of trees growing' }: StandProps) {
  const stage = useRef<HTMLDivElement>(null);
  const svg = useRef<SVGSVGElement>(null);
  const read = useRef<HTMLSpanElement>(null);
  /** The mounted figure and the count it stands at. */
  const fig = useRef<{ handle: StandHandle; count: number } | null>(null);
  /** The newest count, for a mount to start from without remounting on every change. */
  const latest = useRef(count);
  latest.current = count;
  /** Bumped to remount: a count that shrinks (a session's steps only grow, so this is a different stand). */
  const [generation, setGeneration] = useState(0);

  // mounts once per seed and mode; a new count grows the mounted stand instead (below)
  useEffect(() => {
    if (!stage.current || !svg.current || !read.current || !canDraw()) return;
    HL.inject(document);
    const out = read.current;
    const at = latest.current;
    const handle = standFigure({ count: at, seed, live })({ stage: stage.current, svg: svg.current, read: out }, 1);
    fig.current = { handle, count: at };
    return () => {
      handle.destroy();
      fig.current = null;
      out.textContent = '';
    };
  }, [seed, live, generation]);

  // a count that grows plants the new trees in the standing figure; one that shrinks remounts
  useEffect(() => {
    const f = fig.current;
    if (!f || count === f.count) return;
    if (count < f.count) { setGeneration((g) => g + 1); return; }
    f.handle.grow(count);
    f.count = count;
  }, [count]);

  return (
    <a className={s.stand} href={href}>
      <div ref={stage} className={s.stage} data-hairline="" role="img" aria-label={label}>
        <svg ref={svg} viewBox={`0 ${CROP[0]} 400 ${CROP[1]}`} aria-hidden="true" />
      </div>
      {/* the engine's read element: it writes its caption here; hidden, and silent to assistive technology */}
      <span ref={read} className={s.read} aria-hidden="true" />
    </a>
  );
}
