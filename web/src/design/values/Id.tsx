import { Text } from '../Text';
import { DASH, type InkTone, type ValueSize } from './common';
import { formatId } from './format';

export interface IdProps {
  /** The session's, actor's or call's id. Absent or empty renders a dash. */
  id: string | undefined;
  /** Show the id whole, not its first 8 characters. */
  full?: boolean;
  tone?: InkTone;
  size?: ValueSize;
}

/**
 * A value: an id in the mono, its first 8 characters (formatId) with
 * the whole id in the title. Tertiary by nature; pass a tone where it is the
 * thing named.
 */
export function Id({ id, full, tone = 'tertiary', size = 'sm' }: IdProps) {
  if (!id) return <Text size={size} tone="tertiary">{DASH}</Text>;
  return <Text mono size={size} tone={tone} title={id}>{full ? id : formatId(id)}</Text>;
}
