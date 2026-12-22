import { Text } from '../Text';
import { weightOf, type NumericProps } from './common';
import { formatBytes, formatNum } from './format';

export interface BytesProps extends NumericProps {
  /** A size in bytes. */
  bytes: number;
}

/** A value: a size, `0 B`, `1.5 KB`, `3.4 MB`, `2.0 GB` (infra/artifacts `fmtBytes`); the exact count is in the title. */
export function Bytes({ bytes, tone = 'primary', size = 'sm', emphasis }: BytesProps) {
  return <Text size={size} tone={tone} weight={weightOf(emphasis)} tnum align="end" title={`${formatNum(bytes)} bytes`}>{formatBytes(bytes)}</Text>;
}
