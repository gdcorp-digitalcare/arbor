import type { ReactNode } from 'react';
import { cn } from './cn';
import s from './Tag.module.css';

export type TagTone = 'neutral' | 'accent' | 'ok' | 'warn' | 'bad';

export interface TagProps {
  /** What the value is ("ingress"), shown before it in the muted ink with its colon (`ingress: latest`). */
  name?: string;
  tone?: TagTone;
  mono?: boolean;
  /** The value. */
  children: ReactNode;
}

/**
 * An atom: a quiet token of metadata (a label on a session, an ingress, a
 * kind). Tertiary: it sits beside the thing it describes and does not compete
 * with it. A state is a Status, not a Tag.
 */
export function Tag({ name, tone = 'neutral', mono, children }: TagProps) {
  return (
    <span className={cn(s.tag, s[tone], mono && s.mono)}>
      {/* the colon is the name's, in its quiet ink, so the value reads alone */}
      {name !== undefined && <span className={s.name}>{name}:</span>}
      <span>{children}</span>
    </span>
  );
}

export interface CountProps {
  /** accent: a count that asks for attention (unread, waiting on you); warn: one in the hazard's ink (what needs a person). */
  tone?: 'neutral' | 'accent' | 'warn';
  children: ReactNode;
}

/** An atom: a small number pill beside a tab or a heading (how many). */
export function Count({ tone = 'neutral', children }: CountProps) {
  return <span className={cn(s.count, tone === 'accent' && s['count-accent'], tone === 'warn' && s['count-warn'])}>{children}</span>;
}
