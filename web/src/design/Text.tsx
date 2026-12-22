import type { ReactNode } from 'react';
import { cn } from './cn';
import s from './Text.module.css';

export type TextSize = '2xs' | 'xs' | 'sm' | 'base' | 'md' | 'lg' | 'xl' | '2xl' | '3xl';
/** The three inks (primary, secondary, tertiary), the accent and the three states. */
export type TextTone = 'primary' | 'secondary' | 'tertiary' | 'accent' | 'ok' | 'warn' | 'bad';
export type TextWeight = 'normal' | 'medium' | 'heavy';

export interface TextProps {
  as?: 'span' | 'p' | 'div';
  /** sm is the console's own text (a cell, a control); base is text that is read (a message). */
  size?: TextSize;
  tone?: TextTone;
  weight?: TextWeight;
  /** The mono family: ids, digests, times. */
  mono?: boolean;
  /** Tabular numerals, so digits line up in a column. */
  tnum?: boolean;
  /** One line, cut with an ellipsis. */
  truncate?: boolean;
  align?: 'start' | 'end';
  id?: string;
  title?: string;
  children?: ReactNode;
}

/**
 * An atom: a run of text in a size, a tone and a weight from the scale. Use it
 * for any text that is not a label, a title or a figure. Emphasise with weight
 * and tone before size (UI-Mental-Model §1.2).
 */
export function Text({ as: As = 'span', size = 'sm', tone = 'primary', weight = 'normal', mono, tnum, truncate, align, id, title, children }: TextProps) {
  return (
    <As
      id={id}
      title={title}
      className={cn(s.text, s[`size-${size}`], s[`tone-${tone}`], s[`weight-${weight}`], mono && s.mono, tnum && s.tnum, truncate && s.truncate, align && s[`align-${align}`])}
    >
      {children}
    </As>
  );
}

export interface LabelProps {
  as?: 'span' | 'div' | 'h2' | 'h3';
  id?: string;
  children?: ReactNode;
}

/**
 * An atom: the tertiary label of a thing (a section's title, a column head, a
 * fact's name). Set as the theme sets labels, in the muted ink. A section's
 * title is a label for its content, so it is small (§1.6); pass `as="h2"` to
 * keep the document's outline.
 */
export function Label({ as: As = 'span', id, children }: LabelProps) {
  return <As id={id} className={s.label}>{children}</As>;
}

export interface TitleProps {
  /** page: the page's one title (an h1). section: a block's title where a label is too quiet (an h2). */
  level: 'page' | 'section';
  id?: string;
  children?: ReactNode;
}

/** An atom: a title. A page has one `level="page"`; most sections use a Label instead. */
export function Title({ level, id, children }: TitleProps) {
  const As = level === 'page' ? 'h1' : 'h2';
  return <As id={id} className={cn(s.title, s[`title-${level}`])}>{children}</As>;
}

export interface FigureProps {
  /** The number. */
  value: ReactNode;
  /** What it counts, as a label above it. */
  label?: string;
  /** Secondary text beside the value, on its baseline ("of $0.10 budget"). */
  sub?: ReactNode;
  /** md for a figure among others; lg for the one that is the point of the page; sm for the others beside an lg, so it stays first; xl for the one figure a page exaggerates (a session's cost). */
  size?: 'sm' | 'md' | 'lg' | 'xl';
  /** A state's ink for a count that is trouble (waiting actors warn, failed ones bad); the page sets it only when the count is not zero. */
  tone?: 'warn' | 'bad';
}

/** An atom: a number that is the point of a block (a spend, a count), with its label above. */
export function Figure({ value, label, sub, size = 'md', tone }: FigureProps) {
  return (
    <div className={s.figure} data-tone={tone}>
      {label !== undefined && <Label>{label}</Label>}
      <div className={s['figure-line']}>
        <span className={cn(s['figure-value'], s[`figure-${size}`], tone && s[`figure-${tone}`])}>{value}</span>
        {sub !== undefined && <span className={s['figure-sub']}>{sub}</span>}
      </div>
    </div>
  );
}
