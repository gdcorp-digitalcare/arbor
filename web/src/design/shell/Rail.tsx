/*
 * The rail: the current level's only. Its head the parent's one line ("in
 * support · 3 live sessions") with the collapse control at its right end; its
 * nav as text, the current item on the translucent --current-surface row with the 2px accent
 * bar; its foot pushed to the bottom, holding the global context, not the
 * level's figures (the page's own cards carry those): the ThemeSwitch today,
 * the signed-in identity later; the grip on its right edge;
 * the RingsGround behind it all, filling the rail from its bottom-left corner
 * from under the head band (which keeps the plain paper) at the ground's faint
 * opacity, showing through the current and hovered rows' translucent tints.
 *
 * Width: --rail-width (the Shell sets it from the width it is given), held to
 * [minWidth, maxWidth] by the drag. The grip is a separator: a pointer drag
 * reports the new width through onResize; the arrow keys move it by 16, Home
 * and End to the minimum and the maximum, Enter collapses or expands.
 *
 * Collapsed: a --space-6 strip holding only the toggle; the page may name the
 * current item in its header (useShell()).
 *
 * Inside the Shell's drawer (at or under 768) it is drawn expanded whatever its
 * collapse, without the toggle or the grip.
 */
import { useRef, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react';
import { cn } from '../cn';
import { Icon } from '../icons';
import { ChevronLeft, ChevronRight } from '../icons';
import { Count } from '../Tag';
import { ThemeSwitch } from '../ThemeSwitch';
import { RingsGround } from '../RingsGround';
import { RAIL_MAX, RAIL_MIN, RAIL_STEP, clampWidth } from './state';
import s from './Rail.module.css';

/** A level's vital: a name and its value, toned when it is a state (the Bar's, while the rail is collapsed). */
export interface Vital { name: string; value: string; tone?: 'ok' | 'warn' | 'bad' }

export interface RailItem {
  label: string;
  href: string;
  current?: boolean;
  count?: number;
  /** The count is what needs a person: in the hazard's ink. */
  hazard?: boolean;
}

export interface RailProps {
  /** The parent's one line. */
  head?: ReactNode;
  items: RailItem[];
  collapsed: boolean;
  onToggle: () => void;
  /** The rail's width in px, as the Shell is given it (for the grip's value and the drag). */
  width: number;
  onResize: (width: number) => void;
  minWidth?: number;
  maxWidth?: number;
  /** The nav's accessible name ("Session"). */
  label?: string;
  /** More of the level under the nav (a page's facts, set as label-above-value pairs at the rail's width); hidden while collapsed. */
  children?: ReactNode;
  /** The ground's texture: the owner's engraved round (the default) or the drawn arcs. */
  ground?: 'drawn' | 'engraving';
}

export function Rail({ head, items, collapsed, onToggle, width, onResize, minWidth = RAIL_MIN, maxWidth = RAIL_MAX, label = 'Level', children, ground = 'engraving' }: RailProps) {
  const toggleLabel = collapsed ? 'Expand the rail' : 'Collapse the rail';
  return (
    <div className={cn(s.rail, collapsed && s.collapsed)}>
      {/* the rings start under the head band, which keeps the plain paper; they still run from the rail's bottom-left to its far corner */}
      {!collapsed && <div className={s.ground}><RingsGround source={ground} /></div>}
      <div className={s.head}>
        <div className={s.headText}>{head}</div>
        <button type="button" className={s.toggle} aria-label={toggleLabel} title={toggleLabel} aria-expanded={!collapsed} onClick={onToggle}>
          <Icon icon={collapsed ? ChevronRight : ChevronLeft} size="sm" />
        </button>
      </div>
      <nav className={s.nav} aria-label={`${label} navigation`}>
        <ul className={s.list}>
          {items.map((it) => (
            <li key={it.href + it.label}>
              <a href={it.href} className={cn(s.item, it.current && s.current)} aria-current={it.current ? 'page' : undefined}>
                <span className={s.itemLabel}>{it.label}</span>
                {it.count !== undefined && <Count tone={it.hazard ? 'warn' : 'neutral'}>{it.count}</Count>}
              </a>
            </li>
          ))}
        </ul>
      </nav>
      {children !== undefined && children !== null && <div className={s.extra}>{children}</div>}
      <div className={s.foot}><ThemeSwitch /></div>
      {!collapsed && <Grip width={width} min={minWidth} max={maxWidth} onResize={onResize} onToggle={onToggle} />}
    </div>
  );
}

function Grip({ width, min, max, onResize, onToggle }: { width: number; min: number; max: number; onResize: (w: number) => void; onToggle: () => void }) {
  // the drag's listeners outlive the render that added them: they call the newest handler
  const latest = useRef(onResize);
  latest.current = onResize;
  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    const startX = e.clientX;
    const startW = width;
    const el = e.currentTarget;
    const move = (ev: PointerEvent) => latest.current(clampWidth(startW + ev.clientX - startX, min, max));
    const up = () => {
      document.removeEventListener('pointermove', move);
      document.removeEventListener('pointerup', up);
      el.removeAttribute('data-dragging');
    };
    el.setAttribute('data-dragging', '');
    document.addEventListener('pointermove', move);
    document.addEventListener('pointerup', up);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const to = e.key === 'ArrowRight' ? width + RAIL_STEP
      : e.key === 'ArrowLeft' ? width - RAIL_STEP
      : e.key === 'Home' ? min
      : e.key === 'End' ? max
      : undefined;
    if (e.key === 'Enter') { e.preventDefault(); onToggle(); return; }
    if (to === undefined) return;
    e.preventDefault();
    onResize(clampWidth(to, min, max));
  };
  return (
    <div
      className={s.grip}
      role="separator"
      aria-orientation="vertical"
      aria-label="Resize the rail"
      aria-valuenow={width}
      aria-valuemin={min}
      aria-valuemax={max}
      tabIndex={0}
      onPointerDown={onPointerDown}
      onKeyDown={onKeyDown}
    />
  );
}
