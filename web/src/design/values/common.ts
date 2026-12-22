import type { TextSize, TextWeight } from '../Text';

/** A value has no colour of its own: it is set in one of the three inks. Its secondary part (a unit, a kind, a cap) is always the muted ink. */
export type InkTone = 'primary' | 'secondary' | 'tertiary';

/** The sizes a value is set at: a hint, a cell, text that is read, a figure. */
export type ValueSize = Extract<TextSize, 'xs' | 'sm' | 'base' | 'xl'>;

/** A value's emphasis, through Text's weight: true is a figure's (heavy), `medium` a status bar's. */
export type Emphasis = boolean | 'medium';

export const weightOf = (e: Emphasis | undefined, rest: TextWeight = 'normal'): TextWeight =>
  e === true ? 'heavy' : e === 'medium' ? 'medium' : rest;

/**
 * What every numeric value takes. A numeric value is set with tabular numerals
 * and aligned to the end, so a column of them lines up on its last digit; the
 * table's cell is aligned to the end too (a number column is right-aligned).
 */
export interface NumericProps {
  tone?: InkTone;
  size?: ValueSize;
  emphasis?: Emphasis;
}

/** What a value renders when it has no fact to show: a dash in the muted ink. */
export const DASH = '—';
