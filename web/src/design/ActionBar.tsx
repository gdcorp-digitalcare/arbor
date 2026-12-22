import type { ReactNode } from 'react';
import s from './ActionBar.module.css';

export interface ActionBarProps {
  /** What the verbs act on, as the group's accessible name ("Session actions"). */
  label: string;
  /** The verbs: Buttons (md), in the order a reader should meet them. */
  children: ReactNode;
}

/**
 * An atom: a row of verbs as one deliberate control, a toolbar. One hairline
 * box on the paper holds the buttons with no gaps between them; each button's
 * own edge is suppressed and a hairline divider sits between neighbours, so
 * the verbs read as segments of one bar. Its outer edge is the alignment edge
 * (it sits flush with the text above it). A danger verb keeps its ink inside.
 */
export function ActionBar({ label, children }: ActionBarProps) {
  return <div className={s.bar} role="group" aria-label={label}>{children}</div>;
}
