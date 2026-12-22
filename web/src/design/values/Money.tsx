import { Text } from '../Text';
import { weightOf, type NumericProps } from './common';
import { formatMoney } from './format';

export interface MoneyProps extends NumericProps {
  /** Micro-dollars (a meter's cost_micros). */
  micros: number;
  /** The cap it is spent against, in micro-dollars: `of $0.1000` after it in the muted ink (at the cell's size; a figure's cap at sm). */
  cap?: number;
}

/**
 * A value: money, as formatMoney writes it (`$0.0023`, `$12.34`).
 * `emphasis` makes it a figure (the inspector's spend) at the figure's weight;
 * set it at `xl` there.
 */
export function Money({ micros, cap, tone = 'primary', size = 'sm', emphasis }: MoneyProps) {
  return (
    <Text size={size} tone={tone} weight={weightOf(emphasis)} tnum align="end">
      {formatMoney(micros)}
      {cap !== undefined && <Text size={size === 'xl' ? 'sm' : size} tone="tertiary" tnum> of {formatMoney(cap)}</Text>}
    </Text>
  );
}
