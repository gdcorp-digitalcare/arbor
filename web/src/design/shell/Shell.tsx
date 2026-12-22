/*
 * The shell: the console's one global layout, everything common to every page.
 * A page renders in its content slot and knows nothing of the bar or the rail;
 * it may read useShell() for the rail's current item and its collapse.
 *
 *   bar      across the top, sticky (a Bar)
 *   rail     on the left, as wide as --rail-width (set here from railWidth;
 *            --width-rail when none is given), or its strip when collapsed (a
 *            Rail; none at a level without one)
 *   content  the rest, padded --space-6 (--space-8 at the foot): a page that
 *            wants its panes edge to edge takes the padding back
 *
 * At 1440 and 1024: as above. At or under 768 (a container query on the
 * shell, named `shell`, so a narrow frame behaves as a narrow window): the
 * rail leaves the grid and becomes a drawer over the content with
 * --shadow-float, closed by default, opened by the bar's drawer toggle and
 * closed by Escape, the toggle again, or a choice in it; the content takes the
 * full width; the rail is drawn expanded there whatever its collapse. At or
 * under 390: the Breadcrumb shows its last segment with an up control (its own
 * query on the same container).
 */
import { useCallback, useEffect, useId, useMemo, useState, type CSSProperties, type ReactNode } from 'react';
import { cn } from '../cn';
import { ShellContext, type ShellFrame } from './context';
import s from './Shell.module.css';

export interface ShellProps {
  /** The top bar (a Bar). */
  bar: ReactNode;
  /** The rail (a Rail); none at a level without one. */
  rail?: ReactNode;
  /** The rail's width in px (useShellState's width); --width-rail when absent. */
  railWidth?: number;
  /** The rail is collapsed (useShellState's collapsed), told to the page through useShell(). */
  collapsed?: boolean;
  /** The rail's current item's label, told to the page through useShell(). */
  current?: string;
  /** For stories only: the shell takes its content's height instead of the viewport's, so a frame on the story page is as tall as what it shows. */
  contained?: boolean;
  /** The page. */
  children?: ReactNode;
}

export function Shell({ bar, rail, railWidth, collapsed = false, current, contained, children }: ShellProps) {
  const [drawerOpen, setDrawerOpen] = useState(false);
  const toggleDrawer = useCallback(() => setDrawerOpen((o) => !o), []);
  const hasRail = rail !== undefined && rail !== null && rail !== false;
  const railId = useId();

  useEffect(() => {
    if (!drawerOpen) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setDrawerOpen(false); };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [drawerOpen]);

  const frame = useMemo<ShellFrame>(() => ({ current, collapsed, hasRail, railId, drawerOpen, toggleDrawer }), [current, collapsed, hasRail, railId, drawerOpen, toggleDrawer]);
  const style = railWidth === undefined ? undefined : ({ '--rail-width': `${railWidth}px` }) as CSSProperties;

  return (
    <ShellContext.Provider value={frame}>
      <div className={cn(s.shell, contained && s.contained)} style={style}>
        <div className={cn(s.frame, !hasRail && s.bare)} data-drawer={drawerOpen ? 'open' : 'closed'}>
          <div className={s.bar}>{bar}</div>
          {hasRail && (
            <div
              className={s.rail}
              id={railId}
              onClick={(e) => { if ((e.target as HTMLElement).closest('a[href]')) setDrawerOpen(false); }}
            >
              {rail}
            </div>
          )}
          {hasRail && drawerOpen && <div className={s.scrim} aria-hidden onClick={() => setDrawerOpen(false)} />}
          <main className={s.content}>{children}</main>
        </div>
      </div>
    </ShellContext.Provider>
  );
}
