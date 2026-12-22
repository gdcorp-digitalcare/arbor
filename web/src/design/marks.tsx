// The two icons of our own beyond Ring and Core (values/): the hazard tag and
// the id tag. The hazard tag is a line glyph on Tabler's 24-unit grid, so it
// sits beside a Tabler icon and goes wherever one goes (`<Icon icon={HazardTag} />`).
// Strokes are the current colour; the warn tone is named only through
// marks.module.css. Every other action or state uses an established symbol
// from icons.ts.
import { forwardRef, useEffect, useRef, useState, type ComponentPropsWithoutRef, type ReactNode } from 'react';
import { cn } from './cn';
import { Check, Copy, Icon, type IconGlyph } from './icons';
import { formatId } from './values/format';
import { Tooltip } from './Tooltip';
import s from './marks.module.css';

/** What a Tabler icon takes: size, stroke, color, title and the svg's own attributes (aria-*, focusable). */
export type GlyphProps = ComponentPropsWithoutRef<IconGlyph>;

/**
 * A glyph from its drawing, as a component shaped like a Tabler icon: a
 * 24-unit viewBox at `size` pixels, round caps and joins, the stroke at
 * `stroke` (1.5 by default, the plate's hairline; the Icon atom passes 1.5).
 * `color` sets the current colour, which every stroke and named fill reads. A
 * caller's className and style are dropped: a glyph is restyled through its
 * parent's colour, never directly.
 */
function glyph(name: string, drawing: ReactNode): IconGlyph {
  const G = forwardRef<SVGSVGElement, GlyphProps>(function Glyph(props, ref) {
    const { size = 24, stroke = 1.5, color = 'currentColor', title, children, ...rest } = props;
    delete (rest as { className?: string }).className;
    delete (rest as { style?: unknown }).style;
    return (
      <svg
        ref={ref}
        xmlns="http://www.w3.org/2000/svg"
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={stroke}
        strokeLinecap="round"
        strokeLinejoin="round"
        color={color === 'currentColor' ? undefined : color}
        className={s.glyph}
        data-mark={name}
        {...rest}
      >
        {title && <title>{title}</title>}
        {drawing}
        {children}
      </svg>
    );
  });
  G.displayName = name;
  return G as IconGlyph;
}

/**
 * What needs a human (a held call, a park, a failure): the risk-assessment
 * tag. A tag with its eyelet, a warning triangle inside in the warn tone.
 */
export const HazardTag = glyph('HazardTag', (
  <>
    <path d="M8.5 5.5H19a2 2 0 0 1 2 2v9a2 2 0 0 1 -2 2H8.5L3.5 12Z" />
    <circle cx="7.5" cy="12" r="1" />
    <path d="M15 8.5L18.5 15.5H11.5Z" className={s.warn} />
  </>
));

export interface TreeBranchProps {
  /**
   * For each ancestor below the root, outermost first: whether a later sibling of
   * it follows (its vertical runs on through this row). Empty for a root's child.
   */
  ancestors?: readonly boolean[];
  /** The last of its siblings: its vertical stops at its arm. */
  last: boolean;
}

/** Where a branch's vertical runs, in a column's 24 units: under the parent's mark. */
const STEM = 7;

/**
 * A mark: a tree's connector for one row, drawn, a column of --space-6 a level.
 * The ancestors' columns carry their vertical through the row where a later
 * sibling of theirs follows; the row's own column carries a vertical from its
 * top to its arm (a last child) or through (a middle one) and the arm out to
 * the column's edge, --space-1 short of the row's mark. The verticals of
 * consecutive rows meet, so the tree reads as one drawing. Hidden from
 * assistive technology: the tree's order says it.
 */
export function TreeBranch({ ancestors = [], last }: TreeBranchProps) {
  return (
    <span className={s.branch} aria-hidden="true" data-depth={ancestors.length + 1}>
      {ancestors.map((on, i) => (
        <svg key={i} className={s.branchCol} viewBox="0 0 24 24" preserveAspectRatio="none" data-continued={on || undefined}>
          {on && <path d={`M${STEM} -1V25`} />}
        </svg>
      ))}
      <svg className={s.branchCol} viewBox="0 0 24 24" preserveAspectRatio="none" data-last={last || undefined}>
        <path d={`M${STEM} -1V${last ? 12 : 25}M${STEM} 12H24`} />
      </svg>
    </span>
  );
}

export interface IdTagProps {
  /** The session's or actor's id. Absent or empty renders nothing. */
  id: string | undefined;
  /** Show the id whole, not its first 8 characters. */
  full?: boolean;
  /** sm: in a row (--space-5 high); md: beside a page title (--control-sm). */
  size?: 'sm' | 'md';
  /** Click to copy the whole id (default); false for a static tag (a dense table). Static anyway where there is no clipboard. */
  copy?: boolean;
  /** false: the copy button alone, no stamped id, where the id is already shown beside it (a title that is the fallback `session <short id>`). */
  stamp?: boolean;
}

/** How long the copied check shows, in ms. */
export const COPIED_MS = 1500;

/**
 * A value: an id as the thing's identity, not a cell. The stamped aluminium
 * tag an arborist nails to a tree: a plate with an eyelet at one end and the
 * id stamped in the mono, cut as Id cuts it (its first 8 characters, the whole
 * id in its tooltip). It is a copy control: a click anywhere on it copies the
 * whole id, the small copy glyph at its end turning to a check for a moment.
 */
export function IdTag({ id, full, size = 'sm', copy = true, stamp: stamped = true }: IdTagProps) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  if (!id) return null;
  const stamp = stamped ? <><span className={s.eyelet} aria-hidden="true" /><span className={s.stamp}>{full ? id : formatId(id)}</span></> : null;
  const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
  if (!copy || !clipboard) return <Tooltip label={id}><span className={cn(s.tag, s[size])}>{stamp}</span></Tooltip>;
  const onClick = () => {
    void clipboard.writeText(id).then(() => {
      setCopied(true);
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), COPIED_MS);
    }, () => {});
  };
  return (
    <Tooltip label={id}>
      <button type="button" className={cn(s.tag, s[size], s.copy, !stamped && s.bare)} aria-label={copied ? `Copied ${id}` : `Copy ${id}`} onClick={onClick} data-copied={copied || undefined}>
        {stamp}
        <span className={s.copyIcon}><Icon icon={copied ? Check : Copy} size="xs" /></span>
      </button>
    </Tooltip>
  );
}
