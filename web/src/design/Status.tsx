import type { ReactNode } from 'react';
import { cn } from './cn';
import s from './Status.module.css';

export type StatusTone = 'neutral' | 'live' | 'ok' | 'warn' | 'bad';

export interface StatusProps {
  /** live: running now (the ink's dot); ok: a healthy steady state (the pale green dot); neutral: at rest, drawn as a ring. */
  tone: StatusTone;
  /**
   * The dot pulses: something is changing right now that the operator should
   * notice (a session running a turn, a node that just went unhealthy, a deploy
   * in progress). Off by default: a steady state (serving, up, healthy) is a
   * steady dot and its word, since a mark on every row differentiates nothing.
   */
  pulse?: boolean;
  size?: 'sm' | 'md';
  /** The word for the state ("Running", "Waiting on approval"). */
  children: ReactNode;
}

/**
 * An atom: a state as a dot and a word. The dot carries the colour and the word
 * carries the meaning, so the word is never coloured and colour never carries
 * the meaning alone. Use it wherever a session or an actor's state is shown.
 */
export function Status({ tone, size = 'md', pulse = false, children }: StatusProps) {
  return (
    <span className={cn(s.status, s[size], s[tone], pulse && s.pulse)} data-pulse={pulse || undefined}>
      <span className={s.dot} aria-hidden="true" />
      {children}
    </span>
  );
}
