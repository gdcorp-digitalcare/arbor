import type { ReactNode } from 'react';
import { cn } from './cn';
import s from './Layout.module.css';

/** A step of the space scale (tokens.css --space-*). */
export type Gap = '0' | '05' | '1' | '15' | '2' | '3' | '4' | '5' | '6' | '8' | '10' | '12' | '16';
export type Align = 'start' | 'center' | 'end' | 'baseline' | 'stretch';
export type Justify = 'start' | 'center' | 'end' | 'between';
type LayoutElement = 'div' | 'section' | 'ul' | 'li' | 'header' | 'footer';

export interface StackProps {
  gap?: Gap;
  align?: Align;
  justify?: Justify;
  as?: LayoutElement;
  id?: string;
  'aria-label'?: string;
  'aria-labelledby'?: string;
  children?: ReactNode;
}

/**
 * An atom: things one above the other with a gap from the space scale. Put more
 * space around a group than inside it (UI-Mental-Model §2.2): a Stack of groups
 * takes a larger gap than the Stacks inside it.
 */
export function Stack({ gap = '4', align, justify, as: As = 'div', children, ...rest }: StackProps) {
  return <As {...rest} className={cn(s.stack, s[`gap-${gap}`], align && s[`align-${align}`], justify && s[`justify-${justify}`])}>{children}</As>;
}

export interface RowProps extends StackProps {
  /** Let the items wrap onto more lines when they do not fit. */
  wrap?: boolean;
}

/** An atom: things side by side, centred on their line unless `align` says otherwise. Mixed sizes align on the baseline. */
export function Row({ gap = '2', align, justify, wrap, as: As = 'div', children, ...rest }: RowProps) {
  return <As {...rest} className={cn(s.row, s[`gap-${gap}`], align && s[`align-${align}`], justify && s[`justify-${justify}`], wrap && s.wrap)}>{children}</As>;
}
