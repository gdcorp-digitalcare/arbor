import { Text } from '../Text';
import { weightOf, type NumericProps } from './common';
import { formatNum, formatTokens } from './format';

export type TokensProps = NumericProps & (
  /** One count. */
  | { count: number; inOut?: never }
  /** Tokens in and out, `12k / 1.8k`, the slash muted. */
  | { inOut: readonly [number, number]; count?: never }
);

/** A value: a token count, `993`, `1.8k`, `12k`, `1.2M`; the exact count is in the title. */
export function Tokens(props: TokensProps) {
  const { tone = 'primary', size = 'sm', emphasis } = props;
  const weight = weightOf(emphasis);
  if (props.inOut) {
    const [tin, tout] = props.inOut;
    return (
      <Text size={size} tone={tone} weight={weight} tnum align="end" title={`${formatNum(tin)} in, ${formatNum(tout)} out`}>
        {formatTokens(tin)}<Text size={size} tone="tertiary"> / </Text>{formatTokens(tout)}
      </Text>
    );
  }
  return <Text size={size} tone={tone} weight={weight} tnum align="end" title={`${formatNum(props.count)} tokens`}>{formatTokens(props.count)}</Text>;
}
