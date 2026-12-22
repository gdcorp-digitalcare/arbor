/*
 * The Bench on a page: one actor at work at its bench (benchFigure.ts), the
 * inbox's slips, the one on the block, the replies in the outbox, drawn in the
 * kit's ink on the kit's paper through the same roles as the Stand (its stage
 * takes Stand.module.css's .stage, the one module that themes the kernel). Its
 * size is one of the kit's figure heights (sm the narrow head's, lg the
 * head's, xl the narrow graph's) or, with none, its container's height, as the
 * Stand's is; always at the drawing's own proportion: the kernel's 400 × 320
 * box cut to the band the bench and a falling slip occupy (VIEW). The kernel
 * maps the pointer across its whole box, so the figure is handed the cut and
 * maps each point back into it before the hit.
 *
 * A new state retargets the mounted figure (set), never remounting it: the
 * slips move by what changed. A new seed or mode remounts. The station under
 * the hand is told to onStation ('inbox', 'block', 'outbox', null off them),
 * the newest onStation; the figure does nothing else with it.
 *
 * No read-out: the page says the numbers. The engine writes its caption to a
 * read element it needs, which is never put in the document. In an environment
 * with no frame loop or visibility observer (a test's jsdom) the box renders
 * and nothing is drawn.
 */
import { useEffect, useRef } from 'react';
import { HL } from './hairline/hl';
import { benchFigure, type BenchHandle, type BenchInput, type BenchStation } from './benchFigure';
import { cn } from '../cn';
import stand from './Stand.module.css';
import s from './Bench.module.css';

/**
 * The band of the kernel's box the figure occupies, in viewBox units: [x, y, width, height]. The figure fits its
 * bench around (200, 166) at scale 2.75: the bench's corners span x 46 to 354, a slip falling into the inbox starts
 * at about y 13 and the bench's fading reflection is gone by about 256. Bench.module.css's aspect-ratio is this
 * width / height.
 */
export const VIEW = [40, 8, 320, 248] as const;

export type BenchSize = 'sm' | 'lg' | 'xl';

export interface BenchProps extends BenchInput {
  /** One of the kit's figure heights; none, the container's height. */
  size?: BenchSize;
  /** Where the figure leads, if anywhere (it is then a link). */
  href?: string;
  /** The figure's accessible name. */
  label?: string;
  /** The station under the hand on each change; null when the hand leaves or is off the stations. */
  onStation?: (name: BenchStation | null) => void;
}

const canDraw = () => typeof window !== 'undefined' && 'IntersectionObserver' in window && typeof window.matchMedia === 'function' && typeof requestAnimationFrame === 'function';

export function Bench({ waiting, working, sent, step, live = true, seed = 1, size, href, label = 'The actor at its bench', onStation }: BenchProps) {
  const stage = useRef<HTMLDivElement>(null);
  const svg = useRef<SVGSVGElement>(null);
  const fig = useRef<BenchHandle | null>(null);
  /** The newest state, for a mount to start from without remounting on every change. */
  const latest = useRef({ waiting, working, sent, step });
  latest.current = { waiting, working, sent, step };
  const teller = useRef(onStation);
  teller.current = onStation;

  // mounts once per seed and mode; a new state retargets the mounted bench instead (below)
  useEffect(() => {
    if (!stage.current || !svg.current || !canDraw()) return;
    HL.inject(document);
    const read = document.createElement('span'); // the engine's read element, never shown
    const handle = benchFigure({ ...latest.current, live, seed }, VIEW)({
      stage: stage.current, svg: svg.current, read, station: (n) => teller.current?.(n),
    });
    fig.current = handle;
    return () => {
      handle.destroy();
      fig.current = null;
    };
  }, [seed, live]);

  useEffect(() => { fig.current?.set({ waiting, working, sent, step }); }, [waiting, working, sent, step]);

  const body = (
    <div ref={stage} className={cn(stand.stage, s.stage)} data-hairline="" role="img" aria-label={label}>
      <svg ref={svg} viewBox={VIEW.join(' ')} aria-hidden="true" />
    </div>
  );
  const box = cn(s.bench, size && s[size]);
  return href !== undefined ? <a className={cn(box, s.link)} href={href}>{body}</a> : <div className={box}>{body}</div>;
}
