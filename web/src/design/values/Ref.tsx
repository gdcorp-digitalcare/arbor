import { Text } from '../Text';
import { weightOf, type Emphasis, type InkTone, type ValueSize } from './common';
import { formatRef } from './format';

export interface RefProps {
  /** What kind of reference it is (`code`, `build`), shown before it in the muted ink. */
  kind?: string;
  /** The reference: a revision (`r2`), a release (`0.1.0-dev.1`), a digest (`sha256:9f2c…`, cut to 8 of its hex), a label (`latest`). */
  children: string;
  tone?: InkTone;
  size?: ValueSize;
  emphasis?: Emphasis;
}

/**
 * A value: a reference the catalog uses, in the mono; a digest is cut and its whole form is in the title.
 *
 * When to use it: a ref is mono where the value is a column in a table, a tag,
 * or something to copy (an id tag, a code block). Inside a sentence it is not a
 * Ref: it is the sentence's own face at medium weight (`Text weight="medium"`,
 * the sentence's size and ink), so `release 0.1.0-dev.1` reads as one phrase
 * and the value does not jump out larger and tighter than the words around it.
 */
export function Ref({ kind, children, tone = 'primary', size = 'sm', emphasis }: RefProps) {
  const shown = formatRef(children);
  return (
    <Text mono size={size} tone={tone} weight={weightOf(emphasis)} title={shown === children ? undefined : children}>
      {kind !== undefined && <Text mono size={size} tone="tertiary">{kind} </Text>}
      {shown}
    </Text>
  );
}
