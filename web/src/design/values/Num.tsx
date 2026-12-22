import { Text } from '../Text';
import { weightOf, type NumericProps } from './common';
import { formatNum } from './format';

export interface NumProps extends NumericProps {
  /** A plain count: calls, steps, actors. */
  value: number;
  /** What it counts, after it in the muted ink (`36 steps`); the caller writes the plural. */
  unit?: string;
}

/** A value: a plain number cell, whole, with thin spaces between thousands, and an optional unit. */
export function Num({ value, unit, tone = 'primary', size = 'sm', emphasis }: NumProps) {
  return (
    <Text size={size} tone={tone} weight={weightOf(emphasis)} tnum align="end">
      {formatNum(value)}
      {unit !== undefined && <Text size={size} tone="tertiary"> {unit}</Text>}
    </Text>
  );
}
