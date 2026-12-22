/*
 * The Tank on a page: spend as water in a clear tank (tankFigure.ts), drawn in
 * the kit's ink on the kit's paper through the same roles as the Stand (its
 * stage takes Stand.module.css's .stage, the one module that themes the
 * kernel). Its size is one of the kit's figure heights (sm the narrow head's,
 * lg the head's, xl the narrow graph's) or, with none, its container's height,
 * as the Stand's is; always at the drawing's own proportion: the kernel's
 * 400 × 320 box cut on both sides to the band the tank occupies (VIEW). The
 * kernel maps the pointer across its whole box, so the figure is handed the
 * cut and maps each point back into it before the hit test.
 *
 * A new spend retargets the mounted figure (set), never remounting it: the
 * water rises or falls to its level on a spring. A new seed or mode remounts.
 *
 * No read-out: the page says the numbers. The engine writes its caption to a
 * read element it needs, which is never put in the document. In an environment
 * with no frame loop or visibility observer (a test's jsdom) the box renders
 * and nothing is drawn.
 */
import { useEffect, useRef } from 'react';
import { HL } from './hairline/hl';
import { tankFigure, type TankHandle, type TankInput } from './tankFigure';
import { cn } from '../cn';
import stand from './Stand.module.css';
import s from './Tank.module.css';

/**
 * The band of the kernel's box the tank occupies, in viewBox units: [x, y, width, height]. The figure fits its plinth
 * and its faucet around (200, 166) at scale 1.6: the faucet's top is at about y 46, the plinth's fading reflection
 * ends at about 303, and the plinth's corners (and the overflow's pools, which stay inside them on screen) span x 91
 * to 309. Tank.module.css's aspect-ratio is this width / height.
 */
export const VIEW = [84, 40, 232, 264] as const;

export type TankSize = 'sm' | 'lg' | 'xl';

export interface TankProps extends TankInput {
  /** One of the kit's figure heights; none, the container's height. */
  size?: TankSize;
  /** Where the figure leads, if anywhere (it is then a link). */
  href?: string;
  /** The figure's accessible name. */
  label?: string;
}

const canDraw = () => typeof window !== 'undefined' && 'IntersectionObserver' in window && typeof window.matchMedia === 'function' && typeof requestAnimationFrame === 'function';

export function Tank({ spent, cap, live = true, seed = 1, size, href, label = 'Spend as water in a tank' }: TankProps) {
  const stage = useRef<HTMLDivElement>(null);
  const svg = useRef<SVGSVGElement>(null);
  const fig = useRef<TankHandle | null>(null);
  /** The newest spend, for a mount to start from without remounting on every change. */
  const latest = useRef({ spent, cap });
  latest.current = { spent, cap };

  // mounts once per seed and mode; a new spend retargets the mounted tank instead (below)
  useEffect(() => {
    if (!stage.current || !svg.current || !canDraw()) return;
    HL.inject(document);
    const read = document.createElement('span'); // the engine's read element, never shown
    const handle = tankFigure({ ...latest.current, live, seed }, VIEW)({ stage: stage.current, svg: svg.current, read });
    fig.current = handle;
    return () => {
      handle.destroy();
      fig.current = null;
    };
  }, [seed, live]);

  useEffect(() => { fig.current?.set({ spent, cap }); }, [spent, cap]);

  const body = (
    <div ref={stage} className={cn(stand.stage, s.stage)} data-hairline="" role="img" aria-label={label}>
      <svg ref={svg} viewBox={VIEW.join(' ')} aria-hidden="true" />
    </div>
  );
  const box = cn(s.tank, size && s[size]);
  return href !== undefined ? <a className={cn(box, s.link)} href={href}>{body}</a> : <div className={box}>{body}</div>;
}
