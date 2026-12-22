import { Text } from '../Text';
import { DASH, weightOf, type NumericProps } from './common';
import { formatDuration } from './format';

export interface DurationProps extends NumericProps {
  /** Milliseconds. A negative or non-finite span is refused: a dash, with the reason in the title. */
  ms: number;
}

/** A value: a span of time, `830ms`, `4.2s`, `1m25s`, `2h 04m`, `3d`. */
export function Duration({ ms, tone = 'primary', size = 'sm', emphasis }: DurationProps) {
  const text = formatDuration(ms);
  if (text === null) return <Text size={size} tone="tertiary" title={`not a duration (${ms} ms)`}>{DASH}</Text>;
  return <Text size={size} tone={tone} weight={weightOf(emphasis)} tnum align="end">{text}</Text>;
}
