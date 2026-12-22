import type { ReactNode } from 'react';
import { cn } from './cn';
import { Label } from './Text';
import s from './Panel.module.css';

export interface PanelProps {
  /** What the block holds, set as a label (a section's title is tertiary). */
  title?: string;
  /**
   * The block's name for assistive technology, which makes it a named region:
   * for a panel whose own content says what it is (a figure's label) and so
   * takes no title.
   */
  label?: string;
  /** Actions on the block, right of the title (secondary or tertiary buttons). */
  actions?: ReactNode;
  /**
   * panel: a surface told from the page as the theme tells it (a ruled sheet or
   * a tone); well: a recessed tone, for content set apart inside a page (a
   * reply, a code block); none: no surface, only the grouping.
   */
  surface?: 'panel' | 'well' | 'none';
  padding?: 'sm' | 'md';
  children?: ReactNode;
}

/**
 * An atom: a block that groups related content. Reach for space first and a
 * Panel second (UI-Mental-Model §2.1): a page of panels is a page of boxes.
 */
export function Panel({ title, label, actions, surface = 'panel', padding = 'md', children }: PanelProps) {
  return (
    <section className={cn(s.panel, s[`surface-${surface}`], s[`pad-${padding}`])} aria-label={label}>
      {(title !== undefined || actions !== undefined) && (
        <div className={s.head}>
          {title !== undefined ? <Label as="h2">{title}</Label> : <span />}
          {actions}
        </div>
      )}
      {children}
    </section>
  );
}
