/*
 * The CoreSample on a page: a session's ledger as a mounted borer's core
 * (coreSampleFigure.ts), the 3-D cousin of the flat Core strip
 * (values/Core.tsx), drawn in the kit's ink on the kit's paper through the
 * same roles as the Stand (its stage takes Stand.module.css's .stage, the one
 * module that themes the kernel). Its size is one of the kit's figure heights
 * (sm the narrow head's, lg the head's, xl the narrow graph's) or, with none,
 * its container's height, as the Stand's is; always at the drawing's own
 * proportion: the kernel's 400 × 320 box cut to the band the mount and the
 * core occupy (VIEW). The kernel maps the pointer across its whole box, so the
 * figure is handed the cut and maps each point back into it before the hit.
 *
 * New steps retarget the mounted figure (set), never remounting it: appended
 * steps slide in at the cut face. A new seed or mode remounts. The step under
 * the loupe is told to onPick (its index into steps, null off the core), so a
 * page can light the row; the newest onPick is called, never a stale one.
 *
 * No read-out: the page says the numbers. The engine writes its caption to a
 * read element it needs, which is never put in the document. In an environment
 * with no frame loop or visibility observer (a test's jsdom) the box renders
 * and nothing is drawn.
 */
import { useEffect, useRef } from 'react';
import { HL } from './hairline/hl';
import { coreSampleFigure, type CoreSampleHandle, type CoreSampleInput } from './coreSampleFigure';
import { cn } from '../cn';
import stand from './Stand.module.css';
import s from './CoreSample.module.css';

/**
 * The band of the kernel's box the figure occupies, in viewBox units: [x, y, width, height]. The figure fits its
 * mount around (200, 166) at scale 1.9: the mount spans x 64 to 336, the core's far end stands at about y 75 and the
 * mount's fading reflection ends at about 250; the margin round that leaves the loupe room over the core's ends
 * (it may still be cut where the hand strays past them). CoreSample.module.css's aspect-ratio is this width / height.
 */
export const VIEW = [56, 44, 288, 212] as const;

export type CoreSampleSize = 'sm' | 'lg' | 'xl';

export interface CoreSampleProps extends CoreSampleInput {
  /** One of the kit's figure heights; none, the container's height. */
  size?: CoreSampleSize;
  /** Where the figure leads, if anywhere (it is then a link). */
  href?: string;
  /** The figure's accessible name. */
  label?: string;
  /** The step under the loupe, as its index into steps, on each change; null when the hand leaves or is off the core. */
  onPick?: (index: number | null) => void;
}

const canDraw = () => typeof window !== 'undefined' && 'IntersectionObserver' in window && typeof window.matchMedia === 'function' && typeof requestAnimationFrame === 'function';

export function CoreSample({ steps, live = true, seed = 1, size, href, label = 'The ledger as a core sample', onPick }: CoreSampleProps) {
  const stage = useRef<HTMLDivElement>(null);
  const svg = useRef<SVGSVGElement>(null);
  const fig = useRef<CoreSampleHandle | null>(null);
  /** The newest steps, for a mount to start from without remounting on every change. */
  const latest = useRef(steps);
  latest.current = steps;
  const picker = useRef(onPick);
  picker.current = onPick;

  // mounts once per seed and mode; new steps retarget the mounted core instead (below)
  useEffect(() => {
    if (!stage.current || !svg.current || !canDraw()) return;
    HL.inject(document);
    const read = document.createElement('span'); // the engine's read element, never shown
    const handle = coreSampleFigure({ steps: latest.current, live, seed }, VIEW)({
      stage: stage.current, svg: svg.current, read, pick: (i) => picker.current?.(i),
    });
    fig.current = handle;
    return () => {
      handle.destroy();
      fig.current = null;
    };
  }, [seed, live]);

  useEffect(() => { fig.current?.set({ steps }); }, [steps]);

  const body = (
    <div ref={stage} className={cn(stand.stage, s.stage)} data-hairline="" role="img" aria-label={label}>
      <svg ref={svg} viewBox={VIEW.join(' ')} aria-hidden="true" />
    </div>
  );
  const box = cn(s.core, size && s[size]);
  return href !== undefined ? <a className={cn(box, s.link)} href={href}>{body}</a> : <div className={box}>{body}</div>;
}
